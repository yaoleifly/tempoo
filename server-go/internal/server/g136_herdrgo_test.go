package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// g136Old is the old herdr for the runtime: one socket, one snapshot, and
// the calls it was made.
type g136Old struct {
	mu   sync.Mutex
	got  []string
	snap *jsonx.Object
}

func (o *g136Old) Socket() string   { return "/x/herdr.sock" }
func (o *g136Old) SetSocket(string) {}
func (o *g136Old) Sockets() []string {
	return []string{"/x/herdr.sock"}
}
func (o *g136Old) Snapshot(context.Context) (*jsonx.Object, error) { return o.snap.Clone(), nil }
func (o *g136Old) Subscribe(func(string, *jsonx.Object), func(error)) func() {
	return func() {}
}

func (o *g136Old) Call(method string, params any, _ time.Duration) (any, error) {
	o.mu.Lock()
	o.got = append(o.got, method+" "+jsonx.MarshalString(params))
	o.mu.Unlock()
	switch method {
	case "pane.read":
		if strings.Contains(jsonx.MarshalString(params), `"w1:p9"`) {
			return nil, &herdr.RPCError{Code: "pane_not_found", Message: "no such pane"}
		}
		v, _ := jsonx.Parse([]byte(`{"read":{"text":"$ hi"}}`))
		return v, nil
	case "pane.send_text":
		v, _ := jsonx.Parse([]byte(`{"ok":true}`))
		return v, nil
	}
	return nil, errors.New("connect ENOENT")
}

func (o *g136Old) calls() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.got, "\n")
}

// G136: with ALMA_GO_HERDR=1 the runtime is the Service's hooks and serves
// handleHerdrSocket's sockets; Node is told to leave herdr alone.
func TestG136HerdrGo(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(data, "herdr"), 0o755)
	os.WriteFile(filepath.Join(data, "herdr", "pinned-tabs.json"), []byte(`["w1:t1"]`), 0o644)
	os.WriteFile(filepath.Join(data, "herdr", "thread-groups.json"), []byte(`{"w1:t1":{"id":"grp_alpha","name":"Alpha"}}`), 0o644)
	laterUntil := time.Now().Add(2 * time.Hour).UnixMilli()
	os.WriteFile(filepath.Join(data, "herdr", "later-tabs.json"), []byte(`{"w1:t1":`+jsonx.MarshalString(float64(laterUntil))+`}`), 0o644)
	doneAt := jsonx.MarshalString(float64(time.Now().Add(-time.Hour).UnixMilli()))
	os.WriteFile(filepath.Join(data, "herdr", "done-tabs.json"), []byte(`{"w1:t1":`+doneAt+`,"w1:t2":`+doneAt+`}`), 0o644)
	snap, _ := jsonx.Parse([]byte(`{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":null,"cwd":"/w1"},{"pane_id":"w1:p2","tab_id":"w1:t2","workspace_id":"w1","agent":"claude","agent_status":"idle","cwd":"/w1"}]}`))
	old := &g136Old{snap: snap.(*jsonx.Object)}
	opts := herdr.RuntimeOptions{
		DataDir:         filepath.Join(data, "herdr"),
		Old:             old,
		NoCore:          true,
		Hub:             herdr.HerdrHubOptions{Present: func(p string) bool { return p == "/x/herdr.sock" }},
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            func(...string) string { return "" },
		ClaudeProcesses: func(context.Context) []string { return nil },
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o herdr.SessionNamersOptions) herdr.SessionNamersOptions { return o },
	}

	// Off: nothing changes.
	off := &Server{}
	off.herdrSvc = &herdr.Service{DataDir: data}
	if off.herdrGoRuntime(opts) != nil || off.herdrGoNodeEnv() != nil || off.herdrSvc.Runtime != nil {
		t.Fatal("built without the gate")
	}

	t.Setenv(herdrGoKey, "1")
	s := &Server{}
	s.herdrSvc = &herdr.Service{DataDir: data, Idle: func(context.Context) (herdr.IdleEnv, bool) { return herdr.IdleEnv{}, true }}
	rt := s.herdrGoRuntime(opts)
	if rt == nil || s.herdrSvc.Runtime != rt || s.herdrSvc.Idle != nil || s.herdrSvc.RPC == nil || s.herdrSvc.Hub == nil || s.herdrSvc.SweepSleep == nil {
		t.Fatal("hooks not on the runtime")
	}
	rt.Calls.Pause = func(int) {}
	rt.Calls.Ps = func() string { return "" }
	rt.Calls.Kill = func(float64, string) {}
	s.herdrRT = rt
	if env := strings.Join(s.herdrNodeEnv(), " "); env != "ALMA_GO_HERDR=1" {
		t.Fatal(env)
	}
	s.herdrGoStart(context.Background()) // no database: no core start
	t.Cleanup(rt.Stop)
	for d := time.Now().Add(5 * time.Second); !rt.Hub.Online() && time.Now().Before(d); {
		time.Sleep(10 * time.Millisecond)
	}
	if !rt.Hub.Online() {
		t.Fatal("hub not online")
	}

	// The Service's calls are the runtime's.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// The runtime keeps checkpoints, so a rewind is answered here, not
	// left to Node (whose herdr routes are off: a 404).
	if _, err := rt.RewindInfo(ctx, "w1:p1"); err != nil {
		t.Fatal("rewind left to Node:", err)
	}
	p, _ := jsonx.Parse([]byte(`{"pane_id":"w1:p1","text":"hi"}`))
	ans, found, err := s.herdrSvc.RPC(ctx, "pane.send_text", p, true)
	if err != nil || !found || ans.Status != 200 || ans.Body != `{"result":{"ok":true}}` {
		t.Fatal(ans, found, err)
	}
	if cwd, _, _ := s.herdrSvc.PaneCwd(ctx, "w1:p1"); cwd != "/w1" {
		t.Fatal(cwd)
	}

	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.herdrSocketGo(w, r) {
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer hs.Close()
	url := "ws" + hs.URL[len("http"):]
	for _, path := range []string{"/ws/herdrx", "/ws/herdr?client=%zz", "/ws/remote"} {
		_, resp, err := websocket.Dial(ctx, url+path, nil)
		if err == nil || resp == nil || resp.StatusCode != http.StatusTeapot {
			t.Fatalf("%s: taken: %v", path, err)
		}
	}
	read := func(c *websocket.Conn) *jsonx.Object {
		t.Helper()
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v, err := jsonx.Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		return v.(*jsonx.Object)
	}

	// /ws/herdr: what serveEvents sends on connect, the pins among it.
	ev, _, err := websocket.Dial(ctx, url+"/ws/herdr?client=desktop", nil)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for !strings.Contains(strings.Join(types, " "), "archived") {
		m := read(ev)
		types = append(types, jsonx.ToString(m.Val("type")))
		if m.Val("type") == "pins" && m.String() != `{"type":"pins","tabs":["w1:t1"],"workspaces":[]}` {
			t.Fatal(m)
		}
		if m.Val("type") == "groups" && m.String() != `{"type":"groups","groups":{"w1:t1":{"id":"grp_alpha","name":"Alpha"}}}` {
			t.Fatal(m)
		}
		if m.Val("type") == "later" && m.String() != `{"type":"later","tabs":{"w1:t1":`+jsonx.MarshalString(float64(laterUntil))+`}}` {
			t.Fatal(m)
		}
		if m.Val("type") == "done" && m.String() != `{"type":"done","tabs":{"w1:t1":`+doneAt+`,"w1:t2":`+doneAt+`}}` {
			t.Fatal(m)
		}
	}
	if !strings.Contains(strings.Join(types, " "), "done") {
		t.Fatal(types)
	}
	if !strings.Contains(strings.Join(types, " "), "pins") || !strings.Contains(strings.Join(types, " "), "groups") || !strings.Contains(strings.Join(types, " "), "later") {
		t.Fatal(types)
	}
	// The pins a client sets reach the socket.
	if err := s.herdrSvc.PinsChanged(ctx, []string{"w2:t1"}, []string{"w2"}); err != nil {
		t.Fatal(err)
	}
	for {
		m := read(ev)
		if m.Val("type") == "pins" {
			if m.String() != `{"type":"pins","tabs":["w2:t1"],"workspaces":["w2"]}` {
				t.Fatal(m)
			}
			break
		}
	}
	// The groups a client sets reach the socket too.
	if err := s.herdrSvc.GroupsChanged(ctx, map[string]herdr.ThreadGroup{"w2:t1": {ID: "grp_beta", Name: "Beta"}}); err != nil {
		t.Fatal(err)
	}
	for {
		m := read(ev)
		if m.Val("type") == "groups" {
			if m.String() != `{"type":"groups","groups":{"w2:t1":{"id":"grp_beta","name":"Beta"}}}` {
				t.Fatal(m)
			}
			break
		}
	}
	// The later tabs a client sets reach the socket too.
	laterNext := time.Now().Add(3 * time.Hour).UnixMilli()
	if err := s.herdrSvc.LaterChanged(ctx, map[string]int64{"w2:t1": laterNext}); err != nil {
		t.Fatal(err)
	}
	for {
		m := read(ev)
		if m.Val("type") == "later" {
			if m.String() != `{"type":"later","tabs":{"w2:t1":`+jsonx.MarshalString(float64(laterNext))+`}}` {
				t.Fatal(m)
			}
			break
		}
	}
	// A message sent to a chat marked Done brings it back, and only it.
	rt.Calls.Prompted("w1:p2", "one more thing")
	for {
		m := read(ev)
		if m.Val("type") == "done" {
			if m.String() != `{"type":"done","tabs":{"w1:t1":`+doneAt+`}}` {
				t.Fatal(m)
			}
			break
		}
	}
	ev.Close(websocket.StatusNormalClosure, "")

	// /ws/herdr/screen: no pane, 4400.
	sc, _, err := websocket.Dial(ctx, url+"/ws/herdr/screen", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := sc.Read(ctx); websocket.CloseStatus(err) != 4400 {
		t.Fatal(err)
	}
	// A pane: its screen, and binary messages are passed by.
	sc, _, err = websocket.Dial(ctx, url+"/ws/herdr/screen?pane=w1:p1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := read(sc); m.Val("type") != "screen" || !strings.Contains(m.String(), `"text":"$ hi"`) {
		t.Fatal(m)
	}
	if err := sc.Write(ctx, websocket.MessageBinary, []byte{1, 2}); err != nil {
		t.Fatal(err)
	}
	if err := sc.Write(ctx, websocket.MessageText, []byte(`{"type":"size","cols":80,"rows":24}`)); err != nil {
		t.Fatal(err)
	}
	sc.Close(websocket.StatusNormalClosure, "")
	// A pane that is gone: the closed message goes out before the close.
	sc, _, err = websocket.Dial(ctx, url+"/ws/herdr/screen?pane=w1:p9", nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := read(sc); m.String() != `{"type":"closed","reason":"pane_not_found"}` {
		t.Fatal(m)
	}
	if _, _, err := sc.Read(ctx); websocket.CloseStatus(err) != 4404 {
		t.Fatal(err)
	}

	// /ws/herdr/chat: a pane with no agent has no transcript to stream.
	ch, _, err := websocket.Dial(ctx, url+"/ws/herdr/chat?pane=w1:p1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ch.Read(ctx); websocket.CloseStatus(err) != 4404 {
		t.Fatal(err)
	}
	if !strings.Contains(old.calls(), `pane.send_text {"pane_id":"w1:p1","text":"hi"}`) {
		t.Fatal(old.calls())
	}
}

// Node leaves herdr to Go under the same variable.
func TestG136HerdrGoNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "herdr", "index.ts"))
	if err != nil {
		t.Skip(err)
	}
	if !strings.Contains(string(src), "if (process.env.ALMA_GO_HERDR === '1') {\n        goHerdrOptions = options;\n        return;\n    }") {
		t.Fatal("registerHerdrRoutes builds its service with herdr on Go")
	}
}

type g136RepairSetup struct {
	repaired chan struct{}
}

func (g *g136RepairSetup) State() herdr.SetupState { return herdr.SetupState{Phase: "ready"} }
func (g *g136RepairSetup) Binary() string          { return "/usr/local/bin/herdr-core" }
func (g *g136RepairSetup) Install() bool           { return true }
func (g *g136RepairSetup) Start() bool             { return true }
func (g *g136RepairSetup) RepairLostSession() bool {
	select {
	case g.repaired <- struct{}{}:
	default:
	}
	return true
}

func TestG136HerdrGoRepairsLostSessionWhenCoreOnline(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	db := routetest.DB(t, `CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);`)
	_, _ = db.Exec(`INSERT INTO app_settings (id, settings_data) VALUES ('default', '{}')`)
	snap, _ := jsonx.Parse([]byte(`{"panes":[]}`))
	core := &g136Old{snap: snap.(*jsonx.Object)}
	setup := &g136RepairSetup{repaired: make(chan struct{}, 1)}
	t.Setenv(herdrGoKey, "1")
	s := &Server{db: db}
	s.herdrSvc = &herdr.Service{DataDir: data}
	rt := s.herdrGoRuntime(herdr.RuntimeOptions{
		DataDir:         filepath.Join(data, "herdr"),
		Old:             &g136Old{snap: snap.(*jsonx.Object)},
		Core:            core,
		Setup:           setup,
		Hub:             herdr.HerdrHubOptions{Present: func(p string) bool { return p == "/x/herdr.sock" }},
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            func(...string) string { return "" },
		ClaudeProcesses: func(context.Context) []string { return nil },
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o herdr.SessionNamersOptions) herdr.SessionNamersOptions { return o },
	})
	s.herdrRT = rt
	s.herdrGoStart(context.Background())
	t.Cleanup(rt.Stop)
	select {
	case <-setup.repaired:
	case <-time.After(5 * time.Second):
		t.Fatal("expected RepairLostSession to be called when Core is online at boot")
	}
}
