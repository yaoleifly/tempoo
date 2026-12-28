//go:build e2e

package app

// The herdr chat pane's bars and dialogs against the fake herdr host, as in
// the Electron reference (p1-out/hdc2-ref.mjs): the restart bar after a
// failed restart, the prompt banner over a blocked Claude, and the
// annotate dialog over an attached screenshot.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

type hdc2Extra struct {
	Pane         json.RawMessage `json:"pane"`
	Tab          json.RawMessage `json:"tab"`
	Screen       string          `json:"screen"`
	ChatFrom     string          `json:"chatFrom"`
	UploadPath   string          `json:"uploadPath"`
	RestartError json.RawMessage `json:"restartError"`
}

// hdc2LoadFixture is hdc_fixtures.json plus hdc2_extra.json's blocked pane.
func hdc2LoadFixture(t *testing.T) (*hdcFixture, *hdc2Extra) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "hdc_fixtures.json"))
	if err != nil {
		t.Fatal(err)
	}
	xb, err := os.ReadFile(filepath.Join("testdata", "hdc2_extra.json"))
	if err != nil {
		t.Fatal(err)
	}
	var x hdc2Extra
	if err := json.Unmarshal(xb, &x); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	snap := m["snapshot"].(map[string]any)
	var pane, tab any
	json.Unmarshal(x.Pane, &pane)
	json.Unmarshal(x.Tab, &tab)
	snap["panes"] = append(snap["panes"].([]any), pane)
	snap["tabs"] = append(snap["tabs"].([]any), tab)
	b, _ := json.Marshal(m)
	var fx hdcFixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	fx.Screens["p3"] = x.Screen
	fx.Chats["p3"] = fx.Chats[x.ChatFrom]
	if hdcE2EFixture != nil {
		hdcE2EFixture(&fx)
	}
	return &fx, &x
}

func hdc2E2ESetup(t *testing.T, dark bool) (*hdcE2E, *ui.Tester, map[string]*hdcSel) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fx, x := hdc2LoadFixture(t)
	shotPNG, err := os.ReadFile(filepath.Join("testdata", "hdc2_shot.png"))
	if err != nil {
		t.Fatal(err)
	}
	srv := hdcFakeHerdr(t, fx, func(mux *http.ServeMux) {
		json1 := func(w http.ResponseWriter, v any) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(v)
		}
		mux.HandleFunc("/api/herdr/upload", func(w http.ResponseWriter, r *http.Request) {
			json1(w, map[string]any{"path": x.UploadPath})
		})
		mux.HandleFunc("/api/herdr/restart-agent", func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond) // the quitting phase shows first
			json1(w, map[string]any{"error": x.RestartError})
		})
		mux.HandleFunc("/api/herdr/file", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Write(shotPNG)
		})
	})
	b := herdr.NewChatBackend("local", srv.URL)
	store := herdr.NewStore(&herdr.Backend{HostID: "local", Base: srv.URL, HTTP: http.DefaultClient})
	e := &hdcE2E{cur: "p2"}
	sels := map[string]*hdcSel{}
	hdcTestSelect = func(a *App) *hdcSel {
		s := sels[e.cur]
		if s == nil {
			cp := fx.pane(e.cur)
			s = &hdcSel{HostID: "local", HostName: "This Mac", Backend: b, Pane: cp, Store: store,
				Raw: herdr.Pane{ID: cp.ID, WorkspaceID: cp.WorkspaceID, TabID: cp.TabID, Cwd: cp.Cwd, Agent: cp.Agent, Title: cp.Title,
					AgentStatus: herdr.AgentStatus(cp.AgentStatus), SessionAgent: cp.SessionAgent, SessionKind: cp.SessionKind, SessionID: cp.SessionID, Scrollback: -1}}
			sels[e.cur] = s
		}
		return s
	}
	t.Cleanup(func() { hdcTestSelect = nil })
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		pl := a.palette(c)
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			ui.Column(c.Key("hdc-e2e-main")).Fill().Padding(39, 0, 0, 266).Children(func() {
				a.hdcPane(c, pl)
			})
		})
	}
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	tt.SetDark(dark)
	lt := ui.NewTester(a.gwLightboxView, 1000, 700) // the annotate window
	lt.SetScale(2)
	lt.SetDark(dark)
	t.Cleanup(a.Close)
	if base := os.Getenv("ALMA_E2E_URL"); base != "" {
		a.Connect(base)
	}
	e.a, e.tt, e.p = a, tt, p
	return e, lt, sels
}

func testE2EHdc2(t *testing.T, dark bool) {
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	e, lt, sels := hdc2E2ESetup(t, dark)
	tt := e.tt

	// The restart bar: Claude wouldn't quit.
	e.until(t, "idle transcript", func() bool { return e.offers("Run the tests") })
	sel := sels["p2"]
	sel.Store.RestartAgent(sel.Raw, "")
	e.until(t, "restart failed", func() bool {
		return tt.HasText("Timed out waiting for Claude to exit. Check the terminal before retrying.")
	})
	tt.Move(640, 5)
	e.idle(900 * time.Millisecond)
	shot(t, tt, "restart-"+scheme)
	// p1: the restart bar is kept, as the ref's: Electron's store holds it
	// for p2 across the visit to p3 (attached / annotate show it).
	e.idle(600 * time.Millisecond)

	// The prompt banner over a blocked Claude.
	e.cur = "p3"
	tt.Frame()
	e.until(t, "prompt banner", func() bool { return tt.HasText("Do you want to proceed?") })
	tt.Move(640, 5)
	e.idle(900 * time.Millisecond)
	shot(t, tt, "prompt-"+scheme)

	// The annotate dialog over an attached screenshot.
	e.cur = "p2"
	tt.Frame()
	e.idle(600 * time.Millisecond)
	st := e.a.hdcSt()
	ps := st.panes["local:p2"]
	if ps == nil {
		t.Fatal("no pane state for local:p2")
	}
	d := st.draft("local:p2")
	abs, _ := filepath.Abs(filepath.Join("testdata", "hdc2_shot.png"))
	e.a.hdcAttachPaths(ps, d, []string{abs})
	e.until(t, "uploaded", func() bool { return len(d.atts) == 1 && d.atts[0].path != "" && d.atts[0].thumb != nil })
	tt.Move(640, 5)
	e.idle(900 * time.Millisecond) // p1: the thumbnail is drawn (the ref waits 1.5s)
	shot(t, tt, "attached-"+scheme)
	// p1: the thumbnail opens Composer's AnnotateDialog in the window (as
	// origin's Composer.tsx and hdc_composer.go do), not the lightbox.
	e.a.e1AnnotateAtt(ps, d.atts[0])
	e.until(t, "annotate dialog", func() bool { return tt.HasText("Annotate image") })
	tt.Move(640, 5)
	e.idle(1200 * time.Millisecond)
	shot(t, tt, "annotate-"+scheme)
	_ = lt
}

func TestE2EHdc2Light(t *testing.T) { testE2EHdc2(t, false) }
func TestE2EHdc2Dark(t *testing.T)  { testE2EHdc2(t, true) }
