package iabhost

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, enable_artifacts INTEGER, artifact_workspace_id TEXT, workspace_id TEXT);
INSERT INTO chat_threads VALUES ('t 1', 1, 'aw', 'w'), ('t2', 0, 'aw', 'w2');`

// fakeNode is Node's bridge branch: the welcome, then it records what it
// is sent and can push frames down.
type fakeNode struct {
	srv  *httptest.Server
	mu   sync.Mutex
	got  []string
	conn *websocket.Conn
	sec  string
}

func newFakeNode(t *testing.T) *fakeNode {
	n := &fakeNode{}
	n.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		n.sec = r.Header.Get("X-Test-Secret")
		n.mu.Unlock()
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		n.mu.Lock()
		n.conn = c
		n.mu.Unlock()
		_ = c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"welcome","version":1,"engine":"E"}`))
		for {
			_, d, err := c.Read(context.Background())
			if err != nil {
				return
			}
			n.mu.Lock()
			n.got = append(n.got, string(d))
			n.mu.Unlock()
		}
	}))
	t.Cleanup(n.srv.Close)
	return n
}

func (n *fakeNode) frames() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.got...)
}

type rig struct {
	t    *testing.T
	hub  *Hub
	srv  *httptest.Server
	node *fakeNode
	reg  *router.Registry
}

func newRig(t *testing.T, settings *jsonx.Object, phones bool) *rig {
	db := routetest.DB(t, schema)
	n := newFakeNode(t)
	h := New(Config{
		DB:       func() *sql.DB { return db },
		Settings: func(context.Context) (*jsonx.Object, error) { return settings, nil },
		Upstream: func(ctx context.Context) (*websocket.Conn, error) {
			c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(n.srv.URL, "http"), &websocket.DialOptions{HTTPHeader: http.Header{"X-Test-Secret": {"s"}}})
			return c, err
		},
		IsPhone: func(r *http.Request) bool { return phones && r.Header.Get("X-Phone") == "1" },
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.EscapedPath()
		if p == HostPath {
			h.ServeHost(w, r)
			return
		}
		thread, ok := DecodeComponent(strings.TrimPrefix(p, PhonePrefix))
		if !ok {
			http.Error(w, "bad", 400)
			return
		}
		h.ServePhone(w, r, thread)
	}))
	t.Cleanup(srv.Close)
	reg := router.New("")
	Register(reg, h)
	return &rig{t: t, hub: h, srv: srv, node: n, reg: reg}
}

func (r *rig) dial(path string, phone bool) *websocket.Conn {
	r.t.Helper()
	hd := http.Header{}
	if phone {
		hd.Set("X-Phone", "1")
	}
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(r.srv.URL, "http")+path, &websocket.DialOptions{HTTPHeader: hd})
	if err != nil {
		r.t.Fatal(err)
	}
	c.SetReadLimit(-1)
	r.t.Cleanup(func() { c.CloseNow() })
	return c
}

func read(t *testing.T, c *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, d, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return string(d)
}

func write(t *testing.T, c *websocket.Conn, s string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageText, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, got, w string) {
	t.Helper()
	if got != w {
		t.Fatalf("got  %s\nwant %s", got, w)
	}
}

func eventually(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func closeStatus(t *testing.T, c *websocket.Conn) (websocket.StatusCode, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				return ce.Code, ce.Reason
			}
			t.Fatal(err)
		}
	}
}

func TestB66HostRequestsAndTargets(t *testing.T) {
	r := newRig(t, nil, false)
	if s, b := r.hub.Request(context.Background(), "click", nil); s != 503 || jsonx.MarshalString(b) != `{"error":"No in-app browser host is connected."}` {
		t.Fatal(s, jsonx.MarshalString(b))
	}
	want(t, jsonx.MarshalString(routetest.Obj(t, r.reg, "POST", "/api/iab/click", `{}`, 200)), `{"success":false,"error":"No in-app browser is open. Open the artifact Preview panel first."}`)
	want(t, jsonx.MarshalString(routetest.Obj(t, r.reg, "POST", "/api/iab/navigate", `{}`, 500)), `{"error":"No in-app browser is open. Open the artifact Preview panel first."}`)
	want(t, jsonx.MarshalString(routetest.Obj(t, r.reg, "GET", "/api/iab/host", "", 200)), `{"connected":false,"targets":[],"live":true}`)

	host := r.dial(HostPath, false)
	want(t, read(t, host), `{"type":"welcome","version":1,"engine":"E"}`)
	write(t, host, `{"type":"hello","targets":[{"workspaceId":"aw","url":"u"},{"x":1},null,"s",{"workspaceId":3}]}`)
	eventually(t, func() bool { return len(r.hub.Targets()) == 1 })
	want(t, jsonx.MarshalString(routetest.Obj(t, r.reg, "GET", "/api/iab/host", "", 200)), `{"connected":true,"targets":[{"workspaceId":"aw","url":"u"}],"live":true}`)
	// Node's bridge sees the host's targets, and answers to what it asked.
	eventually(t, func() bool { return len(r.node.frames()) == 1 })
	want(t, r.node.frames()[0], `{"type":"hello","targets":[{"workspaceId":"aw","url":"u"},{"x":1},null,"s",{"workspaceId":3}]}`)
	r.node.mu.Lock()
	_ = r.node.conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"request","id":"n1","op":"herdr-computers","body":{}}`))
	r.node.mu.Unlock()
	want(t, read(t, host), `{"type":"request","id":"n1","op":"herdr-computers","body":{}}`)
	write(t, host, `{"type":"response","id":"n1","status":200,"body":[]}`)
	eventually(t, func() bool { return len(r.node.frames()) == 2 })
	want(t, r.node.frames()[1], `{"type":"response","id":"n1","status":200,"body":[]}`)

	type res struct {
		code int
		body string
		err  error
	}
	do := func(method, target, body string) chan res {
		ch := make(chan res, 1)
		go func() {
			w, err := routetest.Do(t, r.reg, method, target, body)
			ch <- res{w.Code, strings.TrimSpace(w.Body.String()), err}
		}()
		return ch
	}
	// The thread maps to its workspace: navigate always, others when the host has a tab there.
	ch := do("POST", "/api/iab/navigate", `{"thread":"t2","url":"x"}`)
	want(t, read(t, host), `{"type":"request","id":"r1","op":"navigate","body":{"thread":"t2","url":"x","workspace":"w2"}}`)
	write(t, host, `{"type":"response","id":"r1","status":418,"body":{"ok":1}}`)
	if g := <-ch; g.err != nil || g.code != 418 || g.body != `{"ok":1}` {
		t.Fatal(g)
	}
	ch = do("POST", "/api/iab/click", `{"thread":"t2","workspace":""}`)
	want(t, read(t, host), `{"type":"request","id":"r2","op":"click","body":{"thread":"t2","workspace":""}}`)
	write(t, host, `{"type":"response","id":"r2","status":99.5}`)
	if g := <-ch; g.code != 200 || g.body != `{}` {
		t.Fatal(g)
	}
	ch = do("PUT", "/api/iab/click", `{"thread":"t 1","workspace":0}`)
	want(t, read(t, host), `{"type":"request","id":"r3","op":"click","body":{"thread":"t 1","workspace":"aw"}}`)
	write(t, host, `{"type":"response","id":"r3","status":200,"body":null}`)
	<-ch
	ch = do("GET", "/api/iab/status", "")
	want(t, read(t, host), `{"type":"request","id":"r4","op":"status","body":{}}`)
	write(t, host, `[1]`)
	write(t, host, `nope`)
	write(t, host, `{"type":"response","id":"r4","status":204,"body":"x"}`)
	if g := <-ch; g.code != 204 || g.body != "" {
		t.Fatal(g)
	}
	for _, c := range []struct{ m, u, b string }{
		{"POST", "/api/iab/click/", `{}`},
		{"POST", "/api/iab/Click", `{}`},
		{"POST", "/api/iab/click", `[1]`},
		{"GET", "/api/iab/status", `{}`},
	} {
		if _, err := routetest.Do(t, r.reg, c.m, c.u, c.b); !errors.Is(err, httpx.ErrDefer) {
			t.Fatal(c, err)
		}
	}
	ch = do("POST", "/API/IAB/click", "")
	want(t, read(t, host), `{"type":"request","id":"r5","op":"click","body":{}}`)

	// rtc_bridge frames go up to Node, Node's frames come down.
	write(t, host, `{"type":"rtc_bridge","m":{"t":"ready"}}`)
	eventually(t, func() bool { return len(r.node.frames()) == 3 })
	want(t, r.node.frames()[2], `{"type":"rtc_bridge","m":{"t":"ready"}}`)
	r.node.mu.Lock()
	_ = r.node.conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"rtc_bridge","m":{"t":"offer"}}`))
	r.node.mu.Unlock()
	want(t, read(t, host), `{"type":"rtc_bridge","m":{"t":"offer"}}`)

	// A newer host replaces this one; the pending request waits for an answer.
	host2 := r.dial(HostPath, false)
	if code, reason := closeStatus(t, host); code != 4000 || reason != "replaced by a newer host" {
		t.Fatal(code, reason)
	}
	want(t, read(t, host2), `{"type":"welcome","version":1,"engine":"E"}`)
	if len(r.hub.Targets()) != 0 {
		t.Fatal("targets reset")
	}
	ch2 := do("POST", "/api/iab/back", "")
	want(t, read(t, host2), `{"type":"request","id":"r6","op":"back","body":{}}`)
	host2.Close(websocket.StatusNormalClosure, "")
	for _, c := range []chan res{ch2, ch} {
		if g := <-c; g.code != 503 || g.body != `{"error":"The in-app browser host disconnected."}` {
			t.Fatal(g)
		}
	}
	eventually(t, func() bool { return !r.hub.Connected() })
}

func TestB66RequestTimeout(t *testing.T) {
	old := requestTimeout
	requestTimeout = 50 * time.Millisecond
	defer func() { requestTimeout = old }()
	r := newRig(t, nil, false)
	host := r.dial(HostPath, false)
	read(t, host)
	eventually(t, r.hub.Connected)
	s, b := r.hub.Request(context.Background(), "read", jsonx.NewObject())
	if s != 504 || jsonx.MarshalString(b) != `{"error":"In-app browser host did not answer read in time."}` {
		t.Fatal(s, jsonx.MarshalString(b))
	}
}

func TestB66PhoneRelay(t *testing.T) {
	var turnMu sync.Mutex
	var turnAuth []string
	turn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turnMu.Lock()
		turnAuth = append(turnAuth, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		turnMu.Unlock()
		w.Write([]byte(`{"iceServers":[{"urls":"turn:a","username":"u","credential":"c"},{"urls":""},null,"x"],"ttl":"120"}`))
	}))
	defer turn.Close()
	st, _ := jsonx.Parse([]byte(`{"mobileRelay":{"serverUrl":"` + turn.URL + `//","registrationKey":"k"}}`))
	so, _ := jsonx.AsObject(st)
	r := newRig(t, so, true)

	host := r.dial(HostPath, false)
	read(t, host)
	ph := r.dial("/ws/iab/t%201", true)
	want(t, read(t, host), `{"type":"live_open","sid":"l1","threadId":"t 1","workspaceId":"aw"}`)
	ph2 := r.dial("/ws/iab/nope", false)
	want(t, read(t, host), `{"type":"live_open","sid":"l2","threadId":"nope","workspaceId":""}`)

	write(t, ph, `{"type":"input", "x" : 1}`)
	want(t, read(t, host), `{"type":"live","sid":"l1","msg":{"type":"input","x":1}}`)
	write(t, ph, `[2]`)
	want(t, read(t, host), `{"type":"live","sid":"l1","msg":[2]}`)
	write(t, ph, `7`)
	write(t, ph, `{"type":"rtc_start","relayOnly":true}`)
	want(t, read(t, host), `{"type":"live","sid":"l1","msg":{"type":"rtc_start","relayOnly":true,"iceServers":[{"urls":"turn:a","username":"u","credential":"c"}]}}`)
	write(t, ph, `{"type":["rtc_start"],"relayOnly":1}`)
	want(t, read(t, host), `{"type":"live","sid":"l1","msg":{"type":"rtc_start","relayOnly":false,"iceServers":[{"urls":"turn:a","username":"u","credential":"c"}]}}`)
	turnMu.Lock()
	if strings.Join(turnAuth, "|") != "POST /turn Bearer k" {
		t.Fatal(turnAuth)
	}
	turnMu.Unlock()

	write(t, host, `{"type":"live","sid":"l1","msg":{"type":"tabs","tabs":[]}}`)
	want(t, read(t, ph), `{"type":"tabs","tabs":[]}`)
	write(t, host, `{"type":"live","sid":"l9","msg":{}}`)
	write(t, host, `{"type":"live","sid":"l2","msg":"str"}`)
	write(t, host, `{"type":"live","sid":"l2","msg":{"type":"frame","d":1}}`)
	want(t, read(t, ph2), `{"type":"frame","d":1}`)

	// A host that comes back re-opens every phone, in order.
	host2 := r.dial(HostPath, false)
	closeStatus(t, host)
	want(t, read(t, host2), `{"type":"welcome","version":1,"engine":"E"}`)
	want(t, read(t, host2), `{"type":"live_open","sid":"l1","threadId":"t 1","workspaceId":"aw"}`)
	want(t, read(t, host2), `{"type":"live_open","sid":"l2","threadId":"nope","workspaceId":""}`)
	ph2.Close(websocket.StatusNormalClosure, "")
	want(t, read(t, host2), `{"type":"live_close","sid":"l2"}`)

	// Removing a paired phone closes the phones' sockets only.
	r.hub.ClosePhones(4001, "phone removed")
	if code, reason := closeStatus(t, ph); code != 4001 || reason != "phone removed" {
		t.Fatal(code, reason)
	}
	want(t, read(t, host2), `{"type":"live_close","sid":"l1"}`)
	if !r.hub.Connected() {
		t.Fatal("host is not a phone")
	}
}

func TestB66HostGoneTellsPhones(t *testing.T) {
	r := newRig(t, nil, false)
	host := r.dial(HostPath, false)
	read(t, host)
	ph := r.dial("/ws/iab/t2", false)
	read(t, host)
	host.Close(websocket.StatusNormalClosure, "")
	want(t, read(t, ph), `{"type":"status","bound":false}`)
	want(t, read(t, ph), `{"type":"tabs","tabs":[],"activeId":""}`)
}

func TestB66TurnFallbacks(t *testing.T) {
	for body, want := range map[string]int{
		`{"iceServers":[],"ttl":5}`: 0,
		`null`:                      0,
		`nope`:                      0,
		`{"iceServers":[{"urls":["a"]}],"ttl":0}`: 1,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
		st, _ := jsonx.Parse([]byte(`{"mobileRelay":{"serverUrl":"` + srv.URL + `"}}`))
		so, _ := jsonx.AsObject(st)
		h := New(Config{Settings: func(context.Context) (*jsonx.Object, error) { return so, nil }})
		got := h.iceServers()
		if len(got) != want || got == nil {
			t.Errorf("%s: %v", body, got)
		}
		if want == 1 {
			if _, ok := h.cachedIceServers(); !ok || h.turn.expiresAt-nowMS() < 2_800_000 {
				t.Errorf("ttl 0 is an hour: %v", h.turn.expiresAt-nowMS())
			}
		}
		srv.Close()
	}
	if a, k := relayTarget(nil); a != "" || k != "" {
		t.Fatal(a, k)
	}
	st, _ := jsonx.Parse([]byte(`{"mobileRelay":{"serverUrl":"https://alma-relay.yetoneful.workers.dev/"}}`))
	so, _ := jsonx.AsObject(st)
	if a, _ := relayTarget(so); a != DefaultRelayURL {
		t.Fatal(a)
	}
}

func TestB66DecodeComponent(t *testing.T) {
	for in, w := range map[string]string{"a%20b": "a b", "a+b": "a+b", "%E4%BD%A0": "你", "%2F": "/"} {
		if g, ok := DecodeComponent(in); !ok || g != w {
			t.Errorf("%q: %q", in, g)
		}
	}
	for _, in := range []string{"%", "%zz", "%FF", "%C0%80"} {
		if _, ok := DecodeComponent(in); ok {
			t.Errorf("%q: decodeURIComponent throws", in)
		}
	}
}

func TestB67NoBrowser(t *testing.T) {
	for _, c := range []struct {
		ws   any
		want string
	}{
		{nil, "No in-app browser is open. Open the artifact Preview panel first."},
		{"", "No in-app browser is open. Open the artifact Preview panel first."},
		{float64(0), "No in-app browser is open. Open the artifact Preview panel first."},
		{false, "No in-app browser is open. Open the artifact Preview panel first."},
		{"w1", "No in-app browser bound for workspace w1. Open the Preview panel first."},
		{float64(5), "No in-app browser bound for workspace 5. Open the Preview panel first."},
		{[]any{"a", nil, 2.0}, "No in-app browser bound for workspace a,,2. Open the Preview panel first."},
	} {
		if got := noBrowser(c.ws); got != c.want {
			t.Errorf("%v: %q", c.ws, got)
		}
	}
}

func TestB98NavigateNoHost(t *testing.T) {
	st, _ := jsonx.Parse([]byte(`{"browser":{"environments":[{"id":"work","name":"Work"},{"id":"bad id","name":"X"}]}}`))
	so, _ := jsonx.AsObject(st)
	r := newRig(t, so, false)
	for _, c := range []struct {
		path, body, want string
		status           int
	}{
		{"/api/iab/navigate", `{"url":"https://x","env":" nope "}`, `{"error":"No browser environment named \"nope\". Environments: \"default\", \"Work\"."}`, 400},
		{"/api/iab/navigate", `{"env":"WORK","workspace":"w9"}`, `{"error":"No in-app browser bound for workspace w9. Open the Preview panel first."}`, 500},
		{"/api/iab/navigate", `{"env":"default","thread":"t 1"}`, `{"error":"No in-app browser bound for workspace aw. Open the Preview panel first."}`, 500},
		{"/api/iab/navigate", `{"thread":"t2","workspace":""}`, `{"error":"No in-app browser bound for workspace w2. Open the Preview panel first."}`, 500},
		{"/api/iab/navigate", `{"thread":"t2","workspace":"own"}`, `{"error":"No in-app browser bound for workspace own. Open the Preview panel first."}`, 500},
		{"/api/iab/navigate", `{"thread":"missing"}`, `{"error":"No in-app browser is open. Open the artifact Preview panel first."}`, 500},
		{"/api/iab/NAVIGATE", `{"thread":"t2"}`, `{"error":"No in-app browser is open. Open the artifact Preview panel first."}`, 500},
		{"/api/iab/navigate", `{"env":"   "}`, `{"error":"No in-app browser is open. Open the artifact Preview panel first."}`, 500},
	} {
		w, err := routetest.Do(t, r.reg, "POST", c.path, c.body)
		if err != nil || w.Code != c.status || strings.TrimSpace(w.Body.String()) != c.want {
			t.Errorf("%s %s: %v %d %s", c.path, c.body, err, w.Code, w.Body.String())
		}
	}
	// G23: no route takes GET navigate; the /api catch-all's 404.
	if w, err := routetest.Do(t, r.reg, "GET", "/api/iab/navigate", ""); err != nil || w.Code != 404 || strings.TrimSpace(w.Body.String()) != `{"error":"Route not found","path":"/api/iab/navigate"}` {
		t.Errorf("GET navigate: %v %d %s", err, w.Code, w.Body.String())
	}
}

type fakeLocal struct {
	targets []any
	asked   []string
}

func (f *fakeLocal) Targets() []any { return f.targets }

func (f *fakeLocal) Request(_ context.Context, op string, body any) (int, any) {
	f.asked = append(f.asked, op+" "+jsonx.MarshalString(body))
	out := jsonx.NewObject()
	out.Set("own", op)
	return 200, out
}

// A server without the desktop app has a browser of its own: /api/iab goes
// there while no app is connected, and to the app's as soon as one is.
func TestLocalBrowser(t *testing.T) {
	st, _ := jsonx.Parse([]byte(`{"browser":{"environments":[{"id":"work","name":"Work"}]}}`))
	so, _ := jsonx.AsObject(st)
	r := newRig(t, so, false)
	page := jsonx.NewObject()
	page.Set("workspaceId", "w2")
	own := &fakeLocal{targets: []any{page}}
	r.hub.cfg.Local = own
	for _, c := range []struct {
		method, path, body, want, asked string
		status                          int
	}{
		{"GET", "/api/iab/status", "", `{"own":"status"}`, "status {}", 200},
		{"POST", "/api/iab/navigate", `{"url":"https://x","thread":"t2"}`, `{"own":"navigate"}`, `navigate {"url":"https://x","thread":"t2","workspace":"w2"}`, 200},
		{"POST", "/api/iab/click", `{"selector":"#a","workspace":"w2"}`, `{"own":"click"}`, `click {"selector":"#a","workspace":"w2"}`, 200},
		{"POST", "/api/iab/navigate", `{"url":"https://x","env":"nope"}`, `{"error":"No browser environment named \"nope\". Environments: \"default\", \"Work\"."}`, "", 400},
		{"POST", "/api/iab/navigate", `{"url":"https://x","env":"work"}`, `{"error":"The server's own browser has one profile and no other environments. Leave --env out, or connect the Alma desktop app."}`, "", 400},
	} {
		own.asked = nil
		w, err := routetest.Do(t, r.reg, c.method, c.path, c.body)
		if err != nil || w.Code != c.status || strings.TrimSpace(w.Body.String()) != c.want {
			t.Errorf("%s %s %s: %v %d %s", c.method, c.path, c.body, err, w.Code, w.Body.String())
		}
		if got := strings.Join(own.asked, "|"); got != c.asked {
			t.Errorf("%s asked the browser %s", c.path, got)
		}
	}
	host := r.dial(HostPath, false)
	want(t, read(t, host), `{"type":"welcome","version":1,"engine":"E"}`)
	eventually(t, r.hub.Connected)
	own.asked = nil
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = routetest.Do(t, r.reg, "POST", "/api/iab/click", `{"selector":"#a"}`)
	}()
	if got := read(t, host); !strings.Contains(got, `"click"`) {
		t.Fatal(got)
	}
	host.CloseNow()
	<-done
	if len(own.asked) != 0 {
		t.Fatalf("the app is here, and the server's browser was asked %v", own.asked)
	}
}
