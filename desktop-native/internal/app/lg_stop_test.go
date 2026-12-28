package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// lgStopServer is lgOpServer with the operation's Stop and Pause.
type lgStopServer struct{ lgOpServer }

func (f *lgStopServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.lgOpServer.ServeHTTP(&lgStopWriter{ResponseWriter: w, f: f, path: r.URL.Path}, r)
}

// lgStopWriter answers what lgOpServer does not know.
type lgStopWriter struct {
	http.ResponseWriter
	f    *lgStopServer
	path string
	done bool
}

func (w *lgStopWriter) WriteHeader(code int) {
	op := &w.f.view.Op
	switch w.path {
	case "/api/legion/stop":
		op.Paused, op.PausedWhy = true, "stop"
		op.Feed = append(op.Feed, api.LegionFeedItem{At: time.Now().UnixMilli(), Kind: "pause", Data: map[string]any{"paused": 1, "stop": 1}})
	case "/api/legion/pause":
		op.Paused, op.PausedWhy = w.f.bodies[w.path]["paused"] == true, ""
	default:
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.done = true
	_ = json.NewEncoder(w.ResponseWriter).Encode(w.f.view)
}

func (w *lgStopWriter) Write(b []byte) (int, error) {
	if w.done {
		return len(b), nil
	}
	return w.ResponseWriter.Write(b)
}

func lgStopApp(t *testing.T) (*App, *lgStopServer, chan func()) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fs := &lgStopServer{lgOpServer{view: lgOpFixture(time.Now()), bodies: map[string]map[string]any{}}}
	_ = json.Unmarshal([]byte(lgFakeSquad), &fs.squad)
	fs.squad["scaffold"] = nil
	fs.battle()
	srv := httptest.NewServer(fs)
	t.Cleanup(srv.Close)
	a := New()
	t.Cleanup(a.cancel)
	posted := make(chan func(), 256)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	return a, fs, posted
}

func (f *lgStopServer) body(path string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[path]
}

// Stop ends everybody's work; then only Resume is there (X: @GoodMan_Lee:
// a stopped Legion job had to be stopped member by member).
func TestLegionStop(t *testing.T) {
	for _, lang := range []string{"en", "zh", "ru"} {
		for _, dark := range []bool{false, true} {
			if dark && lang != "zh" {
				continue
			}
			fxWithLang(t, lang)
			a, fs, posted := lgStopApp(t)
			p := theme.Light()
			if dark {
				p = theme.Dark()
			}
			a.current = "t9"
			// As wide as the dock beside a chat is at its narrowest.
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Width(360).Height(900).Background(p.Background).Children(func() { a.lgDockTab(c, p) })
			}, 360, 900)
			tt.SetScale(2)
			tt.SetDark(dark)
			w := map[string][5]string{
				"en": {"Stop all", "Pause all", "Resume", "Stopped", "The squad was stopped"},
				"zh": {"全队停止", "全队暂停", "继续", "已停止", "全队已停止"},
				"ru": {"Остановить всё", "Приостановить всё", "Продолжить", "Остановлено", "Отряд остановлен"},
			}[lang]
			name := lang
			if dark {
				name += "-dark"
			}
			lgRunUntil(t, tt, posted, "the battle", func() bool {
				_, ok := tt.Find(w[1])
				return tt.HasText(w[0]) && ok
			})
			artThumbShot(t, tt, "legion-stop-1-"+name)
			for _, s := range w[:2] {
				if r, ok := tt.Find(s); !ok || r.X < 0 || r.X+r.W > 360 {
					t.Errorf("%s: %q is cut off: %+v", lang, s, r)
				}
			}
			// Paused by the user, there are both: Resume and Stop.
			if err := tt.Click(w[1]); err != nil {
				t.Fatal(err)
			}
			lgRunUntil(t, tt, posted, "paused", func() bool { return tt.HasText(w[2]) })
			if b := fs.body("/api/legion/pause"); b["paused"] != true {
				t.Fatalf("pause body = %v", b)
			}
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			artThumbShot(t, tt, "legion-stop-3-"+name)
			if err := tt.Click(w[0]); err != nil {
				t.Fatal(err)
			}
			lgRunUntil(t, tt, posted, "stopped", func() bool { return tt.HasText(w[3]) })
			if b := fs.body("/api/legion/stop"); b["op"] != "op1" {
				t.Fatalf("stop body = %v", b)
			}
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			artThumbShot(t, tt, "legion-stop-2-"+name)
			_, stop := tt.Find(w[0])
			_, pause := tt.Find(w[1])
			if stop || pause || !strings.Contains(strings.Join(tt.Texts(), "\n"), w[4]) {
				t.Fatalf("stopped:\n%s", strings.Join(tt.Texts(), "\n"))
			}
			if err := tt.Click(w[2]); err != nil {
				t.Fatal(err)
			}
			lgRunUntil(t, tt, posted, "going on", func() bool { return tt.HasText(w[0]) })
			if b := fs.body("/api/legion/pause"); b["paused"] != false {
				t.Fatalf("resume body = %v", b)
			}
		}
	}
}

// Stopped while it was planned, the briefing says so and can be resumed.
func TestLegionStoppedBriefing(t *testing.T) {
	fxWithLang(t, "en")
	a, fs, posted := lgStopApp(t)
	fs.view.Op.Phase, fs.view.Op.Paused, fs.view.Op.PausedWhy = "briefing", true, "stop"
	a.current = "t9"
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(360).Height(900).Background(p.Background).Children(func() { a.lgDockTab(c, p) })
	}, 360, 900)
	tt.SetScale(2)
	lgRunUntil(t, tt, posted, "the briefing", func() bool { return tt.HasText("Stopped") && tt.HasText("Resume") && tt.HasText("Go") })
	artThumbShot(t, tt, "legion-stop-brief")
}

// The Stop of an agent's chat stops the squad that chat commands, and only
// that: a member's own Stop is its own.
func TestLegionStopsWithItsCommandersPane(t *testing.T) {
	a, fs, posted := lgStopApp(t)
	fs.view.Op.Lead = "herdr:p1"
	tt := ui.NewTester(func(c *ui.Context) { ui.Box(c) }, 10, 10)
	sel := func(pane string) *hdcSel { return &hdcSel{HostID: herdr.LocalHostID, Pane: herdr.ChatPane{ID: pane}} }
	for _, pane := range []string{"p1", "p2"} {
		lgRunUntil(t, tt, posted, "the operation", func() bool { return a.lgOpWant("ref:herdr:"+pane) != nil })
	}
	a.lgStopWithLead(sel("p2"))(true)
	if b := fs.body("/api/legion/stop"); b != nil {
		t.Fatalf("a member's stop stopped the squad: %v", b)
	}
	done := make(chan struct{})
	stop := a.lgStopWithLead(sel("p1"))
	go func() { defer close(done); stop(true) }()
	lgRunUntil(t, tt, posted, "the squad stopped", func() bool { v := a.lgOpWant("ref:herdr:p1"); return v != nil && v.Op.Stopped() })
	<-done
	if b := fs.body("/api/legion/stop"); b["op"] != "op1" || b["leadStopped"] != true {
		t.Fatalf("stop body = %v", b)
	}
}

// A stop that only makes way for the next turn says so; the Stop button's
// does not.
func TestStopSaysWhenItGoesOn(t *testing.T) {
	r := newUx34AgentRig(t, false)
	a := r.a
	a.generating["th1"] = true
	a.cmpSendNow("th1")
	r.until("the stop before the next turn", func() bool { return len(r.sent("stop_generation", "th1")) == 1 })
	if got := r.sent("stop_generation", "th1")[0]["goesOn"]; got != true {
		t.Fatalf("send now: goesOn %v", got)
	}
	a.stop("th1")
	r.until("the user's stop", func() bool { return len(r.sent("stop_generation", "th1")) == 2 })
	if got, ok := r.sent("stop_generation", "th1")[1]["goesOn"]; ok {
		t.Fatalf("Stop: goesOn %v", got)
	}
}
