package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodechild"
)

// G57: /ws/herdr while Node is idle on a machine with no herdr, handed
// over once Node is ready.
func TestG57HerdrSocketIdle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("named pipes: Node answers")
	}
	root, err := os.MkdirTemp("/tmp", "g57s") // short: sun_path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	home := filepath.Join(root, "home")
	os.MkdirAll(home, 0o755)
	env := map[string]string{"HOME": home}
	e := herdr.IdleEnv{Env: func(k string) string { return env[k] }, Home: home, Host: "h"}
	data := t.TempDir()
	os.MkdirAll(filepath.Join(data, "herdr"), 0o755)
	os.WriteFile(filepath.Join(data, "herdr", "pinned-tabs.json"), []byte(`["w1:t1"]`), 0o644)
	s := &Server{Child: nodechild.New(nodechild.Config{Lazy: true})}
	s.herdrSvc = &herdr.Service{DataDir: data, Idle: func(context.Context) (herdr.IdleEnv, bool) { return e, s.nodeIdle() }}

	ready := make(chan struct{})
	old := herdrWSHandover
	herdrWSHandover = func(_ *Server, ctx context.Context) error {
		select {
		case <-ready:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() { herdrWSHandover = old }()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.herdrSocketIdle(w, r) {
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer hs.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := "ws" + hs.URL[len("http"):]
	nodes := func(path string) {
		t.Helper()
		_, resp, err := websocket.Dial(ctx, url+path, nil)
		if err == nil || resp == nil || resp.StatusCode != http.StatusTeapot {
			t.Fatalf("%s: not Node's: %v %v", path, err, resp)
		}
	}
	nodes("/ws/herdr/chat?pane=p")
	nodes("/ws/herdrx")
	nodes("/ws/herdr?client=%zz") // a query URLSearchParams reads its own way

	c, _, err := websocket.Dial(ctx, url+"/ws/herdr?client=desktop&delta=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for range 6 {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := jsonx.Parse(b)
		o, _ := jsonx.AsObject(v)
		typ, _ := o.Val("type").(string)
		types = append(types, typ)
		switch typ {
		case "herdr":
			if o.Val("online") != false || !strings.HasPrefix(o.Val("reason").(string), "No herdr socket at ~") {
				t.Fatalf("herdr %s", b)
			}
		case "pins":
			if string(b) != `{"type":"pins","tabs":["w1:t1"],"workspaces":[]}` {
				t.Fatalf("pins %s", b)
			}
		case "groups":
			if string(b) != `{"type":"groups","groups":{}}` {
				t.Fatalf("groups %s", b)
			}
		case "later":
			if string(b) != `{"type":"later","tabs":{}}` {
				t.Fatalf("later %s", b)
			}
		}
	}
	if got := strings.Join(types, " "); got != "herdr pins groups later archived migrate" {
		t.Fatalf("frames %s", got)
	}
	if _, err := os.Stat(filepath.Join(data, "herdr", "phone-seen")); err == nil {
		t.Fatal("the desktop marked the phone seen")
	}
	// Node reads nothing the client sends; the socket stays open.
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"x"}`)); err != nil {
		t.Fatal(err)
	}
	close(ready)
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusServiceRestart {
		t.Fatalf("handover: %v", err)
	}

	// A phone (no ?client=desktop) marks the phone seen, as markPhoneSeen.
	c, _, err = websocket.Dial(ctx, url+"/ws/herdr?delta=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Read(ctx)
	c.CloseNow()
	if _, err := os.Stat(filepath.Join(data, "herdr", "phone-seen")); err != nil {
		t.Fatal("phone not marked seen")
	}

	t.Setenv("ALMA_NODE_GEN_LAZY_HERDRWS", "1")
	nodes("/ws/herdr")
	t.Setenv("ALMA_NODE_GEN_LAZY_HERDRWS", "")
	os.MkdirAll(filepath.Join(home, ".local", "state", "herdr-core"), 0o755) // herdr may be there
	nodes("/ws/herdr")
	os.RemoveAll(filepath.Join(home, ".local"))
	s.Child.Demand("test")
	nodes("/ws/herdr")
}

func TestG57RawQuery(t *testing.T) {
	for uri, want := range map[string]string{
		"/ws/herdr":              "",
		"/ws/herdr?a=1&b=2":      "a=1&b=2",
		"/ws/herdr?a=1#x":        "a=1",
		"/ws/herdr#x?client=d":   "",
		"/ws/herdr?client=d?e=f": "client=d?e=f",
	} {
		if got := rawQuery(uri); got != want {
			t.Errorf("%s: %q, want %q", uri, got, want)
		}
	}
}
