package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// g141Rig is a server with a personal agent whose main conversation is
// "main", and the ops its host sent Node.
type g141Rig struct {
	s    *Server
	mu   sync.Mutex
	ops  []string
	data string
}

func (g *g141Rig) sent() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.ops, "\n")
}

func (g *g141Rig) waitFor(t *testing.T, want string) string {
	t.Helper()
	for d := time.Now().Add(10 * time.Second); time.Now().Before(d); time.Sleep(10 * time.Millisecond) {
		for _, op := range strings.Split(g.sent(), "\n") {
			if strings.Contains(op, want) {
				return op
			}
		}
	}
	t.Fatalf("no op with %q in\n%s", want, g.sent())
	return ""
}

func newG141Rig(t *testing.T, started bool) *g141Rig {
	t.Helper()
	db := routetest.DB(t, crystalReadsSchema)
	g := &g141Rig{s: &Server{db: db}, data: t.TempDir()}
	g.s.cfg.DataDir = g.data
	crThread(t, db, "main", false, user("Please fix the login bug"), `{"role":"assistant","parts":[{"type":"text","text":"On it, a herdr chat is working."}]}`)
	mustExec(t, db, `UPDATE chat_threads SET model = 'p:m' WHERE id = 'main'`)
	for id, meta := range map[string]string{
		"run-own":   `{"personalRun":{"id":"r1","parentThreadId":"main"}}`,
		"run-plain": `{"personalRun":{"id":"r2"}}`,
		"run-null":  `{"personalRun":{"id":"r3","parentThreadId":null}}`,
		"run-other": `{"personalRun":{"id":"r4","parentThreadId":"elsewhere"}}`,
		"chat":      `{}`,
	} {
		mustExec(t, db, `INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, id, id, meta, crTS, crTS)
	}
	h := &personal.NodeHost{DB: g.s.DB, Call: func(_ context.Context, body any, _ bool) (any, error) {
		b := body.(*jsonx.Object)
		g.mu.Lock()
		g.ops = append(g.ops, b.String())
		g.mu.Unlock()
		switch b.Val("op") {
		case "createThread":
			return "run-new", nil
		case "conversationFile":
			return "/node/masked.md", nil
		case "threadModel", "defaultModel":
			return "p:m", nil
		}
		return nil, nil
	}}
	g.s.Personal = &personal.Service{Node: h}
	if started {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"settings":{"threadId":"main"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		g.s.Personal.Agent = personal.New(dir, h)
	}
	return g
}

// G141: with herdr on Go, the personal agent's coding tasks are followed:
// followerOf, onTaskStopped (the conversation written for the agent, the
// stop handed to it) and onFollowedChange, as server.ts gave Node's service.
func TestG141HerdrFollow(t *testing.T) {
	g := newG141Rig(t, true)
	var o herdr.RuntimeOptions
	var hub herdr.RuntimeHubOptions
	g.s.herdrFollow(&o, &hub)
	if o.OnTaskStopped == nil || o.OnFollowedChange == nil || !hub.Follows || hub.FollowerOf == nil {
		t.Fatal("hooks not set")
	}

	// followerOf: the main conversation, and the work it dispatched.
	for thread, want := range map[string]string{
		"main": "main", "run-own": "main", "run-plain": "main", "run-null": "main",
		"run-other": "", "chat": "", "gone": "",
	} {
		got, ok := hub.FollowerOf(thread)
		if got != want || ok != (want != "") {
			t.Errorf("followerOf(%s) = %q %v, want %q", thread, got, ok, want)
		}
	}

	// onFollowedChange: the agent's clients refetch.
	o.OnFollowedChange()
	g.waitFor(t, `"op":"stateChanged"`)

	// onTaskStopped: the main conversation, written here, and the stop's brief.
	w, _ := jsonx.Parse([]byte(`{"paneId":"w1:p2","threadId":"main","task":"fix the login bug","workspace":"Alma","workspaceId":"w1","agent":"claude","startedAt":1000,"projectId":"ws-1","stops":0}`))
	stop := herdr.TaskStop{Watch: w.(*jsonx.Object), Status: "done", LastReply: "Fixed and tested."}
	o.OnTaskStopped(stop)
	created := g.waitFor(t, `"op":"createThread"`)
	if !strings.Contains(created, `"title":"herdr · Alma"`) || !strings.Contains(created, `"projectId":"ws-1"`) {
		t.Fatal(created)
	}
	turn := g.waitFor(t, `"op":"startTurn"`)
	brief := herdr.StopBrief(stop)
	if !strings.Contains(turn, jsonx.MarshalString(brief)[1:20]) {
		t.Fatalf("no brief in %s", turn)
	}
	files, _ := filepath.Glob(filepath.Join(g.data, "conversation-snapshots", "main-*.md"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	if inJSON := jsonx.MarshalString(files[0]); !strings.Contains(turn, "The main conversation so far is saved at "+inJSON[1:len(inJSON)-1]) {
		t.Fatalf("no conversation file in %s", turn)
	}
	body, _ := os.ReadFile(files[0])
	if !strings.HasPrefix(string(body), "# Conversation main\n\nOldest first; the latest message is at the end.\n\n## user") ||
		!strings.Contains(string(body), "Please fix the login bug\n\n## assistant") {
		t.Fatal(string(body))
	}
	if strings.Contains(g.sent(), `"op":"conversationFile"`) {
		t.Fatal("asked Node for the file")
	}

	// A conversation with a credential in it is written here, masked (G260).
	mustExec(t, g.s.DB(), `UPDATE chat_messages SET message = ? WHERE id = 'main-0'`, user("my key is sk-ant-"+"abcdefghijklmnopqrstu"))
	f := g.s.herdrContextFile(context.Background(), "main")
	masked, _ := os.ReadFile(f)
	if !strings.Contains(string(masked), "my key is sk-ant-…[redacted 28 chars; write {{alma-secret:59adfb9fc3}} in a tool argument to use the real value]") || strings.Contains(string(masked), "mnopqrstu") {
		t.Fatalf("%s: %s", f, masked)
	}
	if strings.Contains(g.sent(), `"op":"conversationFile"`) {
		t.Fatal(g.sent())
	}
	// No thread, no messages: no file (null).
	if f := g.s.herdrContextFile(context.Background(), "gone"); f != "" {
		t.Fatal(f)
	}
}

// Before the agent is started nothing follows, and a stop is dropped.
func TestG141HerdrFollowNoAgent(t *testing.T) {
	g := newG141Rig(t, false)
	var o herdr.RuntimeOptions
	var hub herdr.RuntimeHubOptions
	g.s.herdrFollow(&o, &hub)
	if !hub.Follows {
		t.Fatal("follows is !!onTaskStopped")
	}
	if f, ok := hub.FollowerOf("main"); ok || f != "" {
		t.Fatal(f)
	}
	w, _ := jsonx.Parse([]byte(`{"paneId":"w1:p2","threadId":"main","task":"x","workspace":"Alma"}`))
	g.s.herdrTaskStopped(herdr.TaskStop{Watch: w.(*jsonx.Object), Status: "done"})
	o.OnFollowedChange()
	if g.sent() != "" {
		t.Fatal(g.sent())
	}
	if _, err := os.Stat(filepath.Join(g.data, "conversation-snapshots")); !os.IsNotExist(err) {
		t.Fatal("wrote the conversation", err)
	}
	// Hooks a caller brings are kept.
	o2 := herdr.RuntimeOptions{OnTaskStopped: func(herdr.TaskStop) {}}
	hub2 := herdr.RuntimeHubOptions{FollowerOf: func(string) (string, bool) { return "x", true }}
	g.s.herdrFollow(&o2, &hub2)
	if f, _ := hub2.FollowerOf("y"); f != "x" {
		t.Fatal(f)
	}
}

// server.ts's hooks, as ported.
func TestG141HerdrFollowNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "server.ts"))
	if err != nil {
		t.Skip(err)
	}
	for _, want := range []string{
		"return run && (run.parentThreadId ?? main) === main ? main : null;",
		"const contextFile = writeConversationFile(\n                    conversationSnapshotDir(),\n                    stop.watch.threadId,\n                    databaseService.getActivePathMessages(stop.watch.threadId)\n                );\n                void agent.herdrStopped(stop, contextFile);",
		"onFollowedChange: () => this.personalAgent?.notifyChanged(),",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("server.ts lost %q", want)
		}
	}
}

// Non-default Bots (1:1 DM, branched botChat, bot-owned dispatched runs, and
// Bot Room lanes) also follow their Herdr chats and receive follow-up stops
// under their own Bot identity.
func TestG141BotAndRoomHerdrFollow(t *testing.T) {
	g := newG141Rig(t, true)
	for id, meta := range map[string]string{
		"bot-dm":       `{"botDm":{"botId":"bot_dev","slug":"dev"}}`,
		"bot-chat":     `{"botChat":{"botId":"bot_dev"}}`,
		"bot-lane":     `{"botLane":{"botId":"bot_dev","roomThreadId":"room-1"}}`,
		"room-1":       `{"botRoom":{"botIds":["alma","bot_dev"]}}`,
		"bot-dm-run":   `{"personalRun":{"id":"r5","botId":"bot_dev","parentThreadId":"bot-dm"}}`,
		"bot-room-run": `{"personalRun":{"id":"r6","botId":"bot_dev","roomThreadId":"room-1","parentThreadId":"room-1"}}`,
	} {
		mustExec(t, g.s.DB(), `INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, id, id, meta, crTS, crTS)
	}
	var o herdr.RuntimeOptions
	var hub herdr.RuntimeHubOptions
	g.s.herdrFollow(&o, &hub)
	if hub.FollowerMeta == nil {
		t.Fatal("FollowerMeta not set")
	}

	type wantMeta struct {
		follower, botID, roomID string
		ok                      bool
	}
	for thread, want := range map[string]wantMeta{
		"main":         {"main", "", "", true},
		"bot-dm":       {"bot-dm", "bot_dev", "", true},
		"bot-chat":     {"bot-chat", "bot_dev", "", true},
		"bot-lane":     {"room-1", "bot_dev", "room-1", true},
		"bot-dm-run":   {"bot-dm", "bot_dev", "", true},
		"bot-room-run": {"room-1", "bot_dev", "room-1", true},
		"chat":         {"", "", "", false},
	} {
		f, b, r, ok := hub.FollowerMeta(thread)
		if f != want.follower || b != want.botID || r != want.roomID || ok != want.ok {
			t.Errorf("FollowerMeta(%s) = (%q, %q, %q, %v), want %+v", thread, f, b, r, ok, want)
		}
	}

	// Stopping a Bot Room watched chat dispatches the follow-up with botId + roomThreadId.
	w, _ := jsonx.Parse([]byte(`{"paneId":"w1:p8","threadId":"room-1","botId":"bot_dev","roomThreadId":"room-1","task":"Fix room bug","workspace":"Alma","workspaceId":"w1","agent":"codex","startedAt":1000,"stops":0}`))
	o.OnTaskStopped(herdr.TaskStop{Watch: w.(*jsonx.Object), Status: "done", LastReply: "Merged."})
	created := g.waitFor(t, `"botId":"bot_dev"`)
	if !strings.Contains(created, `"roomThreadId":"room-1"`) {
		t.Fatalf("expected roomThreadId in created follow-up: %s", created)
	}
}
