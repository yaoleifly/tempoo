package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// ux34AgentRig is a whole window on the herdr page, against a fake server
// with two agents: Claude Code in p1 (session s-p1) and Codex in p2 (s-p2).
type ux34AgentRig struct {
	t  *testing.T
	a  *App
	tt *ui.Tester
	ch chan func()

	mu      sync.Mutex
	record  string           // what /api/herdr/chat/context says
	hold    chan struct{}    // a read waits for it, when set
	created []map[string]any // POST /api/threads
	frames  []map[string]any // the thread socket's, {type, data}
	rpcs    []string         // what the agents were told
	paths   []string         // every request, for a wait that ran out
	chats   map[string][]any // the messages of the threads made, by id

	// ux34_side_home_test.go: another computer, whose server answers under
	// ux34FarPath, what its threads' ids start with, and its side chats
	// (nil: it is too old to list them).
	far   *ux34AgentRig
	ids   string
	sides []any
}

func (r *ux34AgentRig) serve(w http.ResponseWriter, q *http.Request) {
	if at, ok := strings.CutPrefix(q.URL.Path, ux34FarPath); ok && r.far != nil {
		q.URL.Path = at
		r.far.serve(w, q)
		return
	}
	js := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	socket := func(hello []any, got func(m map[string]any, reply func(any))) {
		c, err := websocket.Accept(w, q, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		say := func(v any) {
			b, _ := json.Marshal(v)
			_ = c.Write(q.Context(), websocket.MessageText, b)
		}
		for _, v := range hello {
			say(v)
		}
		for {
			_, b, err := c.Read(q.Context())
			if err != nil {
				return
			}
			var m map[string]any
			if got != nil && json.Unmarshal(b, &m) == nil {
				got(m, say)
			}
		}
	}
	r.mu.Lock()
	r.paths = append(r.paths, q.URL.Path)
	r.mu.Unlock()
	pane := q.URL.Query().Get("pane")
	switch p := q.URL.Path; {
	case p == "/ws/herdr":
		socket([]any{map[string]any{"type": "herdr", "online": true}, map[string]any{"type": "snapshot", "snapshot": ux34AgentSnapshot()}}, nil)
	case strings.HasPrefix(p, "/ws/herdr"):
		socket(nil, nil)
	case p == "/ws/threads":
		socket(nil, func(m map[string]any, reply func(any)) {
			r.mu.Lock()
			r.frames = append(r.frames, m)
			r.mu.Unlock()
			// A question taken is said back, as the server does. One that
			// never is has the app read the thread again (watchOptimistic).
			if d, _ := m["data"].(map[string]any); m["type"] == "generate_response" {
				id, _ := d["threadId"].(string)
				reply(map[string]any{"type": "message_added", "data": r.keep(id, d["userMessage"], d["userMessageMetadata"])})
			}
		})
	case p == "/api/side-chats" && r.sides != nil:
		js(r.sides)
	case p == "/api/models" && r.ids != "":
		js(map[string]any{"data": []any{map[string]any{"providerId": "q", "id": "far", "name": "Far Model"}}})
	case p == "/api/settings" && r.ids != "":
		js(map[string]any{"chat": map[string]any{"defaultModel": "q:far"}})
	case p == "/api/herdr/chat/context":
		r.mu.Lock()
		text, hold := r.record, r.hold
		r.mu.Unlock()
		if hold != nil {
			select {
			case <-hold:
			case <-q.Context().Done():
				return
			}
		}
		if text == "" {
			js(map[string]any{"error": map[string]any{"message": "no session"}})
			return
		}
		js(map[string]any{"session_id": "s-" + pane, "text": text + " [" + pane + " files=" + q.URL.Query().Get("files") + "]", "items": 2})
	case p == "/api/herdr/chat":
		at := time.Now().Add(-4 * time.Minute)
		items := []any{
			map[string]any{"id": "u-" + pane, "kind": "user", "text": "Move the composer drafts into SQLite.", "time": at.Format(time.RFC3339)},
			map[string]any{"id": "a-" + pane, "kind": "assistant", "time": at.Add(time.Minute).Format(time.RFC3339),
				"text": "Done. Drafts now live in one `drafts` table, written behind a lock.\n\n- The old JSON file is read once and kept\n- Writes are batched every 300 ms\n- `go test ./internal/drafts` passes"},
		}
		js(map[string]any{"session_id": "s-" + pane, "page": map[string]any{"start": 0, "end": len(items), "items": items}})
	case p == "/api/herdr/info":
		js(map[string]any{"online": true})
	case p == "/api/herdr/mutes":
		js(map[string]any{"workspaces": []any{}, "tabs": []any{}})
	case p == "/api/herdr/rpc":
		var body map[string]any
		_ = json.NewDecoder(q.Body).Decode(&body)
		b, _ := json.Marshal(body)
		r.mu.Lock()
		r.rpcs = append(r.rpcs, string(b))
		r.mu.Unlock()
		js(map[string]any{"result": map[string]any{"read": map[string]any{"text": ""}}})
	case strings.HasPrefix(p, "/api/herdr/"):
		js(map[string]any{})
	case p == "/api/workspaces/resolve-path":
		js(map[string]any{"id": "ws-alma", "path": "/code/alma"})
	case p == "/api/threads" && q.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(q.Body).Decode(&body)
		r.mu.Lock()
		r.created = append(r.created, body)
		id := fmt.Sprintf("%sside-%d", r.ids, len(r.created))
		if r.chats == nil {
			r.chats = map[string][]any{}
		}
		r.chats[id] = []any{}
		r.mu.Unlock()
		js(map[string]any{"id": id, "title": body["title"], "model": body["model"], "metadata": map[string]any{"sideChat": body["sideChat"]}})
	case p == "/api/threads":
		js([]any{})
	case r.chat(strings.TrimPrefix(p, "/api/threads/")) != nil && q.Method == http.MethodGet:
		id := strings.TrimPrefix(p, "/api/threads/")
		js(map[string]any{"id": id, "messages": r.chat(id)})
	case strings.HasSuffix(p, "/files"):
		js(map[string]any{"files": []any{}})
	default:
		http.NotFound(w, q)
	}
}

// keep is a question put in the thread at id, as it is kept.
func (r *ux34AgentRig) keep(id string, message, metadata any) any {
	m := map[string]any{"id": fmt.Sprintf("%s-m%d", id, len(r.chat(id))+1), "threadId": id, "message": message, "metadata": metadata}
	r.put(id, m)
	return m
}

// put adds a message to the thread at id, on the computer that has it.
func (r *ux34AgentRig) put(id string, m any) {
	if r.far != nil && strings.HasPrefix(id, r.far.ids) {
		r = r.far
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.chats[id] != nil {
		r.chats[id] = append(r.chats[id], m)
	}
}

// chat is the messages of the thread at id, nil for one never made.
func (r *ux34AgentRig) chat(id string) []any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.chats[id])
}

func ux34AgentSnapshot() map[string]any {
	pane := func(n int, agent, status, title string) map[string]any {
		return map[string]any{"pane_id": fmt.Sprintf("p%d", n), "tab_id": fmt.Sprintf("t%d", n), "workspace_id": "w1", "cwd": "/code/alma",
			"agent": agent, "agent_status": status, "terminal_title_stripped": title,
			"agent_session": map[string]any{"agent": agent, "kind": "id", "value": fmt.Sprintf("s-p%d", n)}}
	}
	return map[string]any{
		"version":    "1",
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "alma", "tab_count": 2}},
		"tabs": []any{
			map[string]any{"tab_id": "t1", "workspace_id": "w1", "number": 1, "label": ""},
			map[string]any{"tab_id": "t2", "workspace_id": "w1", "number": 2, "label": ""},
		},
		"panes": []any{pane(1, "claude", "working", "Move the drafts into SQLite"), pane(2, "codex", "idle", "Port the store to Go")},
	}
}

func newUx34AgentRig(t *testing.T, dark bool) *ux34AgentRig { return newUx34RigWith(t, dark, nil) }

// newUx34RigWith is newUx34AgentRig with another computer remembered, when
// far is set; the page shows the agent there.
func newUx34RigWith(t *testing.T, dark bool, far *ux34AgentRig) *ux34AgentRig {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	ux34Sides = map[string]*ux34Side{}
	t.Cleanup(func() {
		ux34Sides = nil
		clear(ux34Busy)
		clear(ux34Prompt)
	})
	r := &ux34AgentRig{t: t, ch: make(chan func(), 4096), record: "The drafts moved.", far: far}
	srv := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(srv.Close)

	a := New()
	t.Cleanup(a.Close)
	a.post = func(fn func()) { r.ch <- fn }
	a.threadsReady, a.connected = true, true
	a.client = api.NewClient(srv.URL)
	a.socket = &api.Socket{URL: a.client.WSURL("/ws/threads")}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go a.socket.Run(ctx)
	a.models = []api.Model{{ProviderID: "p", ID: "m1", Name: "Model One"}}
	a.cmpInit()
	mode := map[bool]string{true: "dark", false: "light"}[dark]
	a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}, "chat": map[string]any{"defaultModel": "p:m1"}}
	a.themeSetting = mode
	var remote herdr.Remote = noDisplayRemote(nil)
	host := herdr.LocalHostID
	if far != nil {
		remote, host = rcFakeRemote{[]herdr.RemoteHost{{ID: "pc", Label: "mac-mini"}}}, "pc"
		base := bdRemoteBase
		bdRemoteBase = func(id string) string { return srv.URL + strings.TrimSuffix(ux34FarPath, "pc") + id }
		t.Cleanup(func() { bdRemoteBase = base })
	}
	a.hds.reg = herdr.NewRegistry(srv.URL, remote, hdsPrefs{})
	a.hds.reg.Refresh()
	a.hds.watched = map[string]bool{}
	a.hds.reg.Subscribe(func() { a.update(func() {}) }) // reads the computers, as hdsConnect's does
	t.Cleanup(a.hds.reg.Close)
	r.a, r.tt = a, ui.NewTester(a.View, 1440, 860)
	r.tt.SetScale(2)
	r.tt.SetDark(dark)
	a.hdsOpenPane(host, "p1")
	r.until("the agent's chat", func() bool { return r.tt.HasText("Writes are batched every 300 ms") && a.socket.Session() != 0 })
	return r
}

// until draws frames and runs posted work until ok holds.
func (r *ux34AgentRig) until(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		r.frame()
		if ok() {
			return
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.Fatalf("timed out: %s; on screen: %q; asked: %q; herdr: %+v", what, r.tt.Texts(), r.paths, r.a.hdsSelected().State)
}

func (r *ux34AgentRig) frame() {
	for {
		select {
		case fn := <-r.ch:
			fn()
			continue
		default:
		}
		break
	}
	r.tt.Advance(16 * time.Millisecond)
	if r.a.sideHd != "" || r.a.current != "" || !r.a.artHdMode() {
		r.t.Fatalf("a frame left the herdr page: sideHd %q, current %q", r.a.sideHd, r.a.current)
	}
}

// sent are the data of the frames of one type for one thread.
func (r *ux34AgentRig) sent(typ, thread string) (out []map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, f := range r.frames {
		if d, _ := f["data"].(map[string]any); f["type"] == typ && d["threadId"] == thread {
			out = append(out, d)
		}
	}
	return out
}

// answer has the thread's turn come in and end.
func (r *ux34AgentRig) answer(thread, question, text string) { r.answerIn(r.a, thread, question, text) }

func (r *ux34AgentRig) answerIn(a *App, thread, question, text string) {
	add := func(m api.Message) {
		m.ThreadID = thread
		r.put(thread, m)
		b, _ := json.Marshal(m)
		a.handleEvent(api.Event{Type: "message_added", Data: b})
	}
	a.handleEvent(ev("thread_generating", map[string]any{"id": thread, "isGenerating": true}))
	if question != "" {
		add(ux34Msg(thread+"-u", "user", question))
	}
	add(ux34Msg(thread+"-a", "assistant", text))
	a.handleEvent(ev("thread_generating", map[string]any{"id": thread, "isGenerating": false}))
}

func (r *ux34AgentRig) say(text string) {
	r.mu.Lock()
	r.record = text
	r.mu.Unlock()
}

// Two side chats beside an agent's session: each question carries the session
// as it stands then, neither reaches the agent, and one brought back waits in
// the agent's composer.
func TestUx34AgentSideChats(t *testing.T) {
	r := newUx34AgentRig(t, false)
	a := r.a
	parent := a.ux34Parent()
	if parent != "agent:"+herdr.LocalHostID+":s-p1" {
		t.Fatalf("parent = %q", parent)
	}
	a.ux34Open(parent, "")
	r.until("a blank side chat", func() bool { return r.tt.HasText("Ask about this session without interrupting Claude") })
	if got := a.ux34Tabs(parent); len(got) != 1 || !ux34IsDraftKey(got[0]) {
		t.Fatalf("tabs: %q", got)
	}

	a.ux34Open(parent, "Why is there a lock?")
	r.until("the first question", func() bool { return len(r.sent("generate_response", "side-1")) == 1 })
	r.mu.Lock()
	made := r.created[0]
	r.mu.Unlock()
	about, _ := made["sideChat"].(map[string]any)
	if about["session"] != "s-p1" || about["pane"] != "p1" || about["host"] != herdr.LocalHostID || made["workspaceId"] != "ws-alma" || made["title"] != "Why is there a lock?" {
		t.Fatalf("created with %v", made)
	}
	f := r.sent("generate_response", "side-1")[0]
	if f["ephemeralContext"] != "The drafts moved. [p1 files=1]" || f["readOnly"] != true {
		t.Fatalf("sent %v", f)
	}
	r.answer("side-1", "", "So two windows can't write the same draft at once.")
	r.until("the first answer", func() bool { return r.tt.HasText("So two windows can't write the same draft at once.") })
	if a.threadByID("side-1") != nil {
		t.Error("the side chat is in the thread list")
	}

	// The session went on: the second one, and the next question in the
	// first, see it as it is now.
	r.say("The lock is gone.")
	a.ux34NewBlank(parent)
	a.ux34Open(parent, "Is it safe on Windows?")
	r.until("the second question", func() bool { return len(r.sent("generate_response", "side-2")) == 1 })
	if f := r.sent("generate_response", "side-2")[0]; f["ephemeralContext"] != "The lock is gone. [p1 files=1]" {
		t.Fatalf("sent %v", f)
	}
	if got := a.ux34Tabs(parent); !slices.Equal(got, []string{"side-1", "side-2"}) {
		t.Fatalf("tabs: %q", got)
	}
	r.answer("side-2", "", "Yes: SQLite locks the file there too.")
	r.until("the second answer", func() bool { return r.tt.HasText("Yes: SQLite locks the file there too.") })

	// The other agent has its own; back here both are open still.
	a.hdsOpenPane(herdr.LocalHostID, "p2")
	a.artOpen(artTabSideChat)
	r.until("Codex's side chats", func() bool {
		return a.ux34Parent() == "agent:"+herdr.LocalHostID+":s-p2" && r.tt.HasText("Ask about this session without interrupting Codex")
	})
	a.hdsOpenPane(herdr.LocalHostID, "p1")
	r.until("this session's side chats again", func() bool { return r.tt.HasText("Yes: SQLite locks the file there too.") })

	// The agent's own composer: /side asks here too, and tells it nothing.
	ps := a.hdcSt().panes[herdr.LocalHostID+":p1"]
	d := a.hdcSt().draft(herdr.LocalHostID + ":p1")
	d.text = "/side What is left to do?"
	a.hdcSubmit(ps, d, func(string) { t.Error("/side went to the agent") })
	if d.text != "" {
		t.Errorf("the composer kept %q", d.text)
	}
	r.until("the third question", func() bool { return len(r.sent("generate_response", "side-3")) == 1 })
	d.text = "/btw what is left"
	if a.ux34AgentTurn(ps, d) {
		t.Error("/btw is Claude Code's own")
	}
	d.text = ""

	// Brought back: a quote in the composer, and its tab closed.
	a.ux34SetActiveSide(parent, "side-2")
	a.ux34BringBack("side-2")
	r.frame()
	if len(d.cites) != 1 || !strings.Contains(d.cites[0].ct.Text, "SQLite locks the file") || !strings.Contains(d.cites[0].ct.Text, "Is it safe on Windows?") {
		t.Fatalf("brought back: %+v", d.cites)
	}
	if got := a.ux34Tabs(parent); !slices.Equal(got, []string{"side-1", "side-3"}) || !a.artS().open {
		t.Fatalf("after bringing back: %q, open %v", got, a.artS().open)
	}

	// Alma's rewind reopens the agent on a new session: they go with it.
	a.ux34SessionMoved(herdr.LocalHostID, "s-p1", "s-new")
	next := "agent:" + herdr.LocalHostID + ":s-new"
	if got := a.ux34Tabs(next); !slices.Equal(got, []string{"side-1", "side-3"}) || ux34Of("side-2").Parent != next || ux34Of("side-1").Agent.Session != "s-new" {
		t.Fatalf("after a rewind: %q, %+v", got, ux34Of("side-2"))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.rpcs {
		if strings.Contains(c, "Windows") || strings.Contains(c, "lock?") || strings.Contains(c, "left") {
			t.Errorf("the agent was told %s", c)
		}
	}
}

// A stop pressed while the session is still being read goes after the
// question, never before it; and a session that cannot be read says so.
func TestUx34AgentStopWaitsItsTurn(t *testing.T) {
	r := newUx34AgentRig(t, false)
	a := r.a
	parent := a.ux34Parent()
	a.ux34Open(parent, "Why is there a lock?")
	r.until("the first question", func() bool { return len(r.sent("generate_response", "side-1")) == 1 })
	r.answer("side-1", "", "For two windows.")
	r.frame()

	hold := make(chan struct{})
	r.mu.Lock()
	r.hold = hold
	r.mu.Unlock()
	defer close(hold)
	ask := a.ux34Sender("side-1", a.socket, "generate_response", map[string]any{"threadId": "side-1", "n": 2})
	stop := a.ux34Sender("side-1", a.socket, "stop_generation", map[string]any{"threadId": "side-1"})
	done := make(chan error, 2)
	go func() { done <- stop() }()
	go func() { done <- ask() }()
	for range 2 {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the stop waited for the whole read")
		}
	}
	r.until("both frames", func() bool {
		return len(r.sent("generate_response", "side-1")) == 2 && len(r.sent("stop_generation", "side-1")) == 1
	})
	r.mu.Lock()
	last := r.frames[len(r.frames)-1]["type"]
	r.mu.Unlock()
	if last != "stop_generation" {
		t.Fatalf("the last frame is %v", last)
	}
	if got, _ := r.sent("generate_response", "side-1")[1]["ephemeralContext"].(string); !strings.Contains(got, "could not be read just now") || !strings.Contains(got, "The drafts moved.") {
		t.Fatalf("context of an unread session: %q", got)
	}
	if got := ux34Unread(&ux34Agent{Agent: "Codex", Title: "Port", Cwd: "/x"}, ""); !strings.Contains(got, "cannot see it right now") || !strings.Contains(got, `Codex, "Port", in the folder /x`) {
		t.Fatalf("never read: %q", got)
	}
}

// About a session on another computer there is nothing to read here, nor to
// run; asking again keeps a side question to reading (it lost that before).
func TestUx34AgentTools(t *testing.T) {
	ux34Sides = map[string]*ux34Side{
		"far":  {Parent: "agent:mini:s1", Agent: &ux34Agent{Host: "mini", Pane: "p", Session: "s1", Agent: "Codex", Away: true}},
		"near": {Parent: "agent:local:s2", Agent: &ux34Agent{Host: "local", Pane: "p", Session: "s2", Agent: "Codex", Cwd: "/code"}},
		"s1":   {Parent: "t1"},
	}
	defer func() { ux34Sides = nil }()
	a, _ := liveApp()
	got := func(key string) map[string]any {
		pl := map[string]any{}
		a.ux34Restrict(key, pl)
		return pl
	}
	if pl := got("far"); pl["noTools"] != true || pl["readOnly"] != nil || a.ux34CanRun("far") {
		t.Errorf("another computer's: %v", pl)
	}
	for _, k := range []string{"near", "s1"} {
		if pl := got(k); pl["readOnly"] != true || pl["noTools"] != nil {
			t.Errorf("%s: %v", k, pl)
		}
	}
	if pl := got("t1"); len(pl) != 0 {
		t.Errorf("a main chat: %v", pl)
	}
	a.current = ux34DraftKey("agent:local:s2")
	if p := a.cmpSkillsWorkspacePath(); p != "/code" {
		t.Errorf("a blank one's folder = %q", p)
	}
	a.current = ux34DraftKey("agent:mini:s1")
	if p := a.cmpSkillsWorkspacePath(); p != "" {
		t.Errorf("another computer's folder = %q", p)
	}
	ts := a.state("s1")
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "s1", Model: "p:m1"}, Messages: []api.Message{ux34Msg("u", "user", "q"), ux34Msg("a", "assistant", "x")}}
	if pl := a.w4RegenPayload("s1"); pl["readOnly"] != true {
		t.Errorf("asked again: %v", pl)
	}
}

// $ALMA_FEAT_SHOTS saves the whole window in every language.
func TestUx34AgentShots(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	for _, lang := range []string{"en", "zh", "ja", "ru", "ko"} {
		t.Run(lang, func(t *testing.T) {
			i18n.SetLanguage(lang)
			r := newUx34AgentRig(t, lang == "zh" || lang == "ru")
			a := r.a
			parent := a.ux34Parent()
			a.ux34Open(parent, "")
			r.until("a blank side chat", func() bool {
				return r.tt.HasText(i18n.T("chat.sideChat.emptySubtitleAgent", "", "agent", "Claude"))
			})
			featShot(t, r.tt, "agent-blank-"+lang)
			for i, q := range [][2]string{
				{"Why is there a lock?", "Because two windows can type into the same chat.\n\nEach one batches its writes, so without the lock the older batch could land last and bring back text you had deleted."},
				{"Is it safe on Windows?", "Yes. SQLite takes a file lock there too, and `drafts.db` is opened once per process."},
			} {
				id := fmt.Sprintf("side-%d", i+1)
				if i > 0 {
					a.ux34NewBlank(parent)
				}
				a.ux34Open(parent, q[0])
				r.until("question "+id, func() bool { return len(r.sent("generate_response", id)) == 1 })
				r.answer(id, "", q[1])
			}
			for range 30 {
				r.frame()
			}
			featShot(t, r.tt, "agent-two-"+lang)
			if lang == "en" {
				a.ux34BringBack("side-1")
				for range 30 {
					r.frame()
				}
				featShot(t, r.tt, "agent-back-"+lang)
			}
		})
	}
}

// Words picked in the agent's reply are asked about beside it, quoted, and
// the "/" list offers the side chat.
func TestUx34AgentAskSelection(t *testing.T) {
	r := newUx34AgentRig(t, false)
	a, tt := r.a, r.tt
	const words = "Writes are batched every 300 ms"
	r.until("the reply", func() bool { return tt.HasText(words) })
	for range 30 {
		r.frame() // the conversation settles on its end
	}
	var b ui.Rect
	for _, s := range tt.Texts() {
		if strings.HasSuffix(s, words) { // after its bullet
			b, _ = tt.Find(s)
		}
	}
	y := b.Y + b.H/2
	tt.Press(b.X+30, y)
	for x := b.X + 30; x <= b.X+300; x += 20 {
		tt.Move(x, y)
	}
	tt.Release(b.X+300, y)
	r.until("the pill", func() bool { return tt.HasText("Ask in side chat") })
	featShot(t, tt, "agent-pick-en")
	tt.Click("Ask in side chat")
	r.until("the side chat", func() bool { return len(a.ux34Tabs(a.ux34Parent())) == 1 })
	key := a.ux34Tabs(a.ux34Parent())[0]
	if rt := a.n3aS().pending[key]; rt == nil || len(rt.allCites()) != 1 || !strings.Contains(rt.allCites()[0].Text, "batched every") {
		t.Fatalf("quoted in %q: %+v", key, rt)
	}
	for range 30 {
		r.frame()
	}
	featShot(t, tt, "agent-picked-en")
	a.hdcSt().draft("local:p1").text = "/si"
	for range 30 {
		r.frame()
	}
	featShot(t, tt, "agent-slash-en")
}

// Continuing a side chat (the error banner's Continue or Enter on an empty
// composer) goes through sendTo: it must keep the side chat's readOnly /
// noTools limits, its own model and the session's ephemeralContext, not send
// an unrestricted turn with __auto__ tools and the main window's model.
func TestUx34SideContinueKeepsLimits(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	ux34Sides = map[string]*ux34Side{
		"near": {Parent: "t1", Agent: &ux34Agent{Host: "local", Pane: "p1", Session: "s1", Agent: "Codex", Cwd: "/code"}},
		"far":  {Parent: "t1", Agent: &ux34Agent{Host: "mini", Pane: "p2", Session: "s2", Agent: "Codex", Away: true}},
	}
	defer func() { ux34Sides = nil }()

	frames := make(chan map[string]any, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		c, err := websocket.Accept(w, q, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			_, b, err := c.Read(q.Context())
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(b, &m) == nil && m["type"] == "generate_response" {
				if d, ok := m["data"].(map[string]any); ok {
					frames <- d
				}
			}
		}
	}))
	defer srv.Close()

	a := New()
	defer a.Close()
	a.socket = &api.Socket{URL: "ws" + strings.TrimPrefix(srv.URL, "http")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.socket.Run(ctx)
	for end := time.Now().Add(5 * time.Second); a.socket.Session() == 0; {
		if time.Now().After(end) {
			t.Fatal("the socket never connected")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// A different thread is open in the main window with another model.
	a.current = "t1"
	a.draftModel = "p:main-model"
	a.models = []api.Model{{ProviderID: "p", ID: "main-model"}, {ProviderID: "p", ID: "side-model"}}
	tsNear := a.state("near")
	tsNear.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "near", Model: "p:side-model"}, Messages: []api.Message{
		{ID: "u1", ThreadID: "near", Message: api.UIMessage{ID: "u1", Role: "user"}},
		{ID: "a1", ThreadID: "near", Message: api.UIMessage{ID: "a1", Role: "assistant"}},
	}}
	tsNear.lastError = "stream failed"
	a.generating = map[string]bool{}

	next := func() map[string]any {
		select {
		case pl := <-frames:
			return pl
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for generate_response")
			return nil
		}
	}

	if !a.ux64EnterContinue("near", "") {
		t.Fatal("Enter on an empty composer of a failed side chat did not continue")
	}
	pl := next()
	if pl["readOnly"] != true || pl["noTools"] != nil {
		t.Errorf("continued local side chat limits: %v", pl)
	}
	if b, _ := json.Marshal(pl["tools"]); string(b) != `["Read","Grep","Glob"]` {
		t.Errorf("continued local side chat tools: %s", b)
	}
	if b, _ := json.Marshal(pl["enabledMCPServerIds"]); string(b) != `[]` {
		t.Errorf("continued local side chat MCP: %s", b)
	}
	if pl["model"] != "p:side-model" {
		t.Errorf("continued local side chat model: %v", pl["model"])
	}
	if s, _ := pl["ephemeralContext"].(string); !strings.Contains(s, "Side chat about a coding agent's session") {
		t.Errorf("continued local side chat missing ephemeralContext: %v", pl["ephemeralContext"])
	}

	// The error banner's Continue button calls sendTo directly.
	a.sendTo("far", "Continue")
	pl = next()
	if pl["noTools"] != true || pl["readOnly"] != nil {
		t.Errorf("continued away side chat limits: %v", pl)
	}
	if b, _ := json.Marshal(pl["tools"]); string(b) != `[]` {
		t.Errorf("continued away side chat tools: %s", b)
	}
	if s, _ := pl["ephemeralContext"].(string); s == "" {
		t.Errorf("continued away side chat missing ephemeralContext: %v", pl["ephemeralContext"])
	}
}
