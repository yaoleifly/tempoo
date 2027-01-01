package server

// G162: boards on Go. Node's BoardService (electron/board) started each
// card's herdr chat, followed it to Review and ran the board's To do, so
// a board with a card In progress kept Node awake and every `alma board …`
// call went through it. Where herdr is Go's (G136), the board service is
// too (internal/board): its routes are served here, it follows its chats
// on the herdr runtime, and Node, started with ALMA_GO_BOARDS=1, builds
// none. ALMA_NODE_BOARDS=1 leaves boards to Node.

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/autopilot"
	"github.com/yetone/alma/server-go/internal/board"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/swarm"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/titlequotes"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

const (
	boardsGoKey   = "ALMA_GO_BOARDS"   // told to Node: build no BoardService
	boardsNodeKey = "ALMA_NODE_BOARDS" // kill switch: 1 leaves boards to Node
)

// boardNameSystem is nameBoardCard's instructions.
const boardNameSystem = `You name tasks on a kanban board. Given what the task is, answer with a short title for its card (3-8 words) that says what is to be done.
The title MUST be in the same language as the task.
Do NOT use quotes around the title. Do NOT include any explanation, just output the title.`

// boardNameTimeout bounds the call; the service gives up on it sooner.
const boardNameTimeout = 30 * time.Second

// boardGoRegister builds the board service when herdr is Go's, and serves
// its routes (over G151's idle reader of GET /api/boards).
func (s *Server) boardGoRegister(r *router.Registry) {
	if s.herdrRT == nil || s.herdrSvc == nil || os.Getenv(boardsNodeKey) == "1" {
		return
	}
	dir := s.cfg.DataDir
	if dir == "" {
		dir = store.DataDir()
	}
	st := &providers.Streamer{DB: s.DB}
	if s.Bridge != nil {
		st.ResolveSystemProxy = s.systemProxy
	}
	gen := &toolgen.Service{DB: s.DB, Net: st}
	ask := s.herdrAsk(gen, boardNameSystem, boardNameTimeout)
	s.boards = board.New(board.Options{
		File: filepath.Join(dir, "boards.json"),
		Host: func() board.Host { return boardHost{s, s.herdrRT, s.herdrSvc} },
		NameCard: func(_ context.Context, details string) (string, error) {
			text, err := ask(slice16G162(details, 2000) + threadshttp.TitleLanguageHint([]string{details}))
			if err != nil {
				return "", err
			}
			return jsonx.TrimJS(titlequotes.UnquoteTitle(text)), nil
		},
		Changed: func(id string) {
			if s.Threads == nil {
				return
			}
			data := jsonx.NewObject()
			if id != "" {
				data.Set("boardId", id)
			}
			if err := s.Threads.Broadcast(context.Background(), "board_changed", data, nil); err != nil {
				log.Printf("[board] broadcast %v", err)
			}
		},
		RunChanged: func(boardID, cardID, kind, etag string) {
			if s.Threads == nil {
				return
			}
			data := jsonx.NewObject()
			data.Set("boardId", boardID)
			data.Set("cardId", cardID)
			data.Set("kind", kind)
			data.Set("etag", etag)
			if err := s.Threads.Broadcast(context.Background(), "board_run_changed", data, nil); err != nil {
				log.Printf("[board] run broadcast %v", err)
			}
		},
		Review: func(ctx context.Context, systemPrompt, userPrompt, _ string) (string, error) {
			return s.herdrAskCtx(ctx, gen, systemPrompt, 90*time.Second, userPrompt)
		},
		Notify: func(ctx context.Context, boardID, cardID, title, body string, urgent bool) {
			if s.Push == nil {
				return
			}
			db := s.DB()
			if db == nil {
				return
			}
			if has, err := mobilepush.HasDevices(ctx, db); err != nil || !has {
				return
			}
			if !urgent && s.atDesk() {
				return
			}
			kind := "reply"
			if urgent {
				kind = "question"
			}
			_, err := s.Push.Notify(ctx, mobilepush.Content{
				Title: title,
				Body:  body,
				Kind:  kind,
				Data:  [][2]string{{"boardId", boardID}, {"cardId", cardID}},
			})
			if err != nil {
				log.Printf("[board] autopilot notify: %v", err)
			}
		},
	})
	s.boards.Register(r, herdr.Group)
}

// boardGoNodeEnv tells the Node child to leave boards to Go.
func (s *Server) boardGoNodeEnv() []string {
	if s.boards == nil {
		return nil
	}
	return []string{boardsGoKey + "=1"}
}

// slice16G162 is String.prototype.slice(0, n).
func slice16G162(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

// boardHost is boardHerdrHost over the herdr runtime.
type boardHost struct {
	s   *Server
	rt  *herdr.Runtime
	svc *herdr.Service
}

func (h boardHost) Online() bool { return h.rt.Hub.Online() }

// Workspaces is herdr's workspaces and their folders: where boards kept in
// a project are looked for.
func (h boardHost) Workspaces() []board.Workspace {
	var out []board.Workspace
	for _, w := range herdr.WorkspaceFolders(h.rt.Hub.CurrentSnapshot()) {
		out = append(out, board.Workspace{ID: w.ID, Label: w.Label, Folder: w.Folder, Repo: w.Repo})
	}
	return out
}

func (h boardHost) EnsureOnline() {
	op := jsonx.NewObject()
	op.Set("op", "ensureOnline")
	h.svc.BoardOp(context.Background(), op)
}

func (h boardHost) Panes() map[string]*board.Pane {
	src := (swarmHost{h.rt, h.svc}).Panes()
	if src == nil {
		return nil // no snapshot: unknown, as Node's panes() is null
	}
	labels := map[string]string{}
	for _, w := range herdr.WorkspaceFolders(h.rt.Hub.CurrentSnapshot()) {
		labels[w.ID] = w.Label
	}
	out := make(map[string]*board.Pane, len(src))
	for id, p := range src {
		bp := &board.Pane{PaneID: p.PaneID, WorkspaceID: p.WorkspaceID, Workspace: labels[p.WorkspaceID], AgentStatus: p.AgentStatus, TurnTitle: p.TurnTitle, TerminalTitleStripped: p.TerminalTitleStripped}
		if p.Agent != nil {
			bp.Agent = *p.Agent
		}
		out[id] = bp
	}
	return out
}

func (h boardHost) Join(on func(board.HubEvent)) func() {
	_, leave := h.rt.Hub.Join(func(msg *jsonx.Object) {
		switch msg.Val("type") {
		case "status":
			ch, _ := jsonx.AsObject(msg.Val("change"))
			if ch == nil {
				return
			}
			str := func(k string) string { x, _ := ch.Val(k).(string); return x }
			on(board.HubEvent{Status: true, PaneID: str("pane_id"), From: str("from"), To: str("to")})
		case "snapshot":
			on(board.HubEvent{})
		}
	})
	return leave
}

// boardRPC is boardErr with the board's own RPCError.
func boardRPC(res *jsonx.Object) error {
	err := boardErr(res)
	var e *swarm.RPCError
	if errors.As(err, &e) {
		return &board.RPCError{Code: e.Code, Message: e.Message}
	}
	return err
}

func (h boardHost) Start(body *jsonx.Object, followTask string) (board.Started, error) {
	op := jsonx.NewObject()
	op.Set("op", "start")
	op.Set("body", body)
	op.Set("followTask", followTask)
	res := h.svc.BoardOp(context.Background(), op)
	if err := boardRPC(res); err != nil {
		return board.Started{}, err
	}
	var out board.Started
	if v, ok := jsonx.AsObject(res.Val("value")); ok {
		out.PaneID, _ = v.Val("pane_id").(string)
		out.WorkspaceID, _ = v.Val("workspace_id").(string)
		out.Workspace, _ = v.Val("workspace").(string)
		out.Agent, _ = v.Val("agent").(string)
		out.Branch, _ = v.Val("branch").(string)
		out.Cwd, _ = v.Val("cwd").(string)
	}
	return out, nil
}

func (h boardHost) Interrupt(pane string) error {
	op := jsonx.NewObject()
	op.Set("op", "interrupt")
	op.Set("pane", pane)
	return boardRPC(h.svc.BoardOp(context.Background(), op))
}

func (h boardHost) PaneProgress(pane string) *autopilot.ToolProgress {
	op := jsonx.NewObject()
	op.Set("op", "progress")
	op.Set("pane", pane)
	res := h.svc.BoardOp(context.Background(), op)
	v, ok := jsonx.AsObject(res.Val("value"))
	if !ok || v == nil {
		return nil
	}
	tool, _ := v.Val("tool").(string)
	if tool == "" {
		return nil
	}
	target, _ := v.Val("target").(string)
	step, _ := v.Val("step").(float64)
	return &autopilot.ToolProgress{Tool: tool, Target: target, Step: int(step)}
}

func (h boardHost) Accounts(agent string) []board.AccountInfo {
	op := jsonx.NewObject()
	op.Set("op", "accounts")
	if agent != "" {
		op.Set("agent", agent)
	}
	res := h.svc.BoardOp(context.Background(), op)
	list, _ := res.Val("value").([]any)
	out := make([]board.AccountInfo, 0, len(list))
	for _, x := range list {
		o, ok := jsonx.AsObject(x)
		if !ok {
			continue
		}
		id, _ := o.Val("id").(string)
		name, _ := o.Val("name").(string)
		ag, _ := o.Val("agent").(string)
		dir, _ := o.Val("dir").(string)
		if id != "" {
			out = append(out, board.AccountInfo{ID: id, Name: name, Agent: ag, Dir: dir})
		}
	}
	return out
}

func (h boardHost) LastReply(pane string) (string, error) {
	op := jsonx.NewObject()
	op.Set("op", "lastReply")
	op.Set("pane", pane)
	res := h.svc.BoardOp(context.Background(), op)
	if err := boardRPC(res); err != nil {
		return "", err
	}
	t, _ := res.Val("value").(string)
	return t, nil
}

func (h boardHost) MainThread() string {
	a := h.s.personalAgentNow()
	if a == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return a.MainThreadID(ctx)
}

func (h boardHost) Archive(pane string) error {
	_, err := h.rt.ArchivePane(pane)
	return err
}
