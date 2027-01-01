package app

import (
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// ltMenuRig is a chat of two replies, with a server that keeps what is
// saved and translates nothing.
type ltMenuRig struct {
	t     *testing.T
	a     *App
	tt    *ui.Tester
	mu    sync.Mutex
	saved []map[string]any
}

const (
	ltMenuFirst = "The first reply stands high in the window."
	ltMenuLast  = "The last reply stands low, over the composer."
)

func newLtMenuRig(t *testing.T, lt map[string]any) *ltMenuRig {
	r := &ltMenuRig{t: t}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPut || req.URL.Path != "/api/settings" {
			w.WriteHeader(404)
			return
		}
		var in map[string]map[string]any
		_ = json.NewDecoder(req.Body).Decode(&in)
		r.mu.Lock()
		r.saved = append(r.saved, in["liveTranslation"])
		r.mu.Unlock()
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	r.a, _ = liveApp()
	r.a.client = api.NewClient(srv.URL)
	r.a.settingsTree = map[string]any{"liveTranslation": lt}
	r.a.handleEvent(ev("message_added", mustMsg("u1", "user", "why does it jump", 0)))
	r.a.handleEvent(ev("message_added", mustMsg("a1", "assistant", ltMenuFirst, 1)))
	r.a.handleEvent(ev("message_added", mustMsg("u2", "user", "and the other one?", 2)))
	r.a.handleEvent(ev("message_added", mustMsg("a2", "assistant", ltMenuLast, 3)))
	r.tt = ui.NewTester(r.a.View, 1100, 620)
	r.run(600 * time.Millisecond)
	return r
}

func (r *ltMenuRig) run(d time.Duration) {
	for end := time.Duration(0); end < d; end += 16 * time.Millisecond {
		r.tt.Advance(16 * time.Millisecond)
		r.tt.Frame()
	}
}

// button is the translate button under the reply that says text.
func (r *ltMenuRig) button(text string) ui.Rect {
	r.t.Helper()
	at, ok := r.tt.Find(text)
	if !ok {
		r.t.Fatalf("%q is not on screen: %q", text, r.tt.Texts())
	}
	r.tt.Move(at.X+at.W/2, at.Y+at.H/2)
	r.run(300 * time.Millisecond)
	var best ui.Rect
	for _, mode := range []string{ltOriginal, ltTranslation, ltBilingual} {
		for _, b := range r.tt.FindAll(i18n.T("liveTranslate.title", "Live translation") + ": " + ltModeLabel(mode)) {
			if b.Y >= at.Y && (best.W == 0 || b.Y < best.Y) {
				best = b
			}
		}
	}
	if best.W == 0 {
		r.t.Fatalf("no translate button under %q: %q", text, r.tt.Texts())
	}
	return best
}

func (r *ltMenuRig) click(b ui.Rect) {
	r.tt.Move(b.X+b.W/2, b.Y+b.H/2)
	r.run(64 * time.Millisecond)
	r.tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
	r.run(400 * time.Millisecond)
}

func (r *ltMenuRig) pick(label string) {
	r.t.Helper()
	b, ok := r.tt.Find(label)
	if !ok {
		r.t.Fatalf("the menu has no %q: %q", label, r.tt.Texts())
	}
	r.click(b)
}

func (r *ltMenuRig) shows() bool {
	return r.tt.HasText(i18n.T("liveTranslate.target", "Translate into"))
}

// lastSaved waits for the n-th save and returns it.
func (r *ltMenuRig) lastSaved(n int) map[string]any {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r.mu.Lock()
		got := r.saved
		r.mu.Unlock()
		if len(got) >= n {
			if len(got) > n {
				r.t.Fatalf("%d saves, want %d: %v", len(got), n, got)
			}
			return got[n-1]
		}
	}
	r.t.Fatalf("save %d never came", n)
	return nil
}

func (r *ltMenuRig) shot(name string) {
	dir := os.Getenv("ALMA_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, r.tt.Image()); err != nil {
		r.t.Fatal(err)
	}
}

// The translate button opens a menu and changes nothing itself; a choice is
// applied and saved, and the menu closes.
func TestTranslateMenuModes(t *testing.T) {
	r := newLtMenuRig(t, map[string]any{"target": "zh-Hans"})
	r.click(r.button(ltMenuLast))
	if !r.a.ltMenuOpen("a2") || r.a.ltMenuOpen("a1") || !r.shows() {
		t.Fatalf("the menu is not open under the last reply: %+v", r.a.lt().menu)
	}
	if m := r.a.ltMode(); m != ltOriginal {
		t.Fatalf("opening the menu set the mode to %s", m)
	}
	r.pick(ltModeLabel(ltBilingual))
	if got, want := r.lastSaved(1), map[string]any{"mode": ltBilingual}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %v, want %v", got, want)
	}
	if r.a.ltMode() != ltBilingual || r.shows() {
		t.Fatalf("after the choice: mode %s, menu shown %v", r.a.ltMode(), r.shows())
	}
	// The one that is on already: the menu closes and nothing is saved.
	r.click(r.button(ltMenuFirst))
	r.pick(ltModeLabel(ltBilingual))
	if r.shows() {
		t.Fatal("the menu stayed open")
	}
	r.lastSaved(1)
}

// It closes on a second click of the button, on Escape and on a press
// elsewhere, and moves to another reply whose button is clicked.
func TestTranslateMenuCloses(t *testing.T) {
	r := newLtMenuRig(t, map[string]any{"target": "zh-Hans"})
	b := r.button(ltMenuFirst)
	r.click(b)
	if !r.a.ltMenuOpen("a1") {
		t.Fatal("the menu did not open")
	}
	r.click(b)
	if r.shows() {
		t.Fatal("a second click left it open")
	}
	r.click(r.button(ltMenuFirst))
	r.tt.Key(0, ui.KeyEscape)
	r.run(400 * time.Millisecond)
	if r.shows() {
		t.Fatal("Escape left it open")
	}
	r.click(r.button(ltMenuFirst))
	r.click(ui.Rect{X: 1000, Y: 300, W: 2, H: 2})
	if r.shows() {
		t.Fatal("a press elsewhere left it open")
	}
	r.click(r.button(ltMenuFirst))
	r.click(r.button(ltMenuLast))
	if !r.a.ltMenuOpen("a2") || !r.shows() {
		t.Fatal("the other reply's button did not open its own")
	}
	// Its reply gone from the screen, it is not left waiting.
	r.a.current = ""
	r.run(200 * time.Millisecond)
	if m := r.a.lt().menu; m.open || m.key != "" {
		t.Fatalf("still open with its reply gone: %+v", m)
	}
}

// The languages open beside it; one picked while replies show as written
// turns translation on, and is never the source too.
func TestTranslateMenuTarget(t *testing.T) {
	r := newLtMenuRig(t, map[string]any{"source": "ja", "target": "zh-Hans"})
	target := i18n.T("liveTranslate.target", "Translate into")
	r.click(r.button(ltMenuLast))
	b, _ := r.tt.Find(target)
	r.tt.Move(b.X+b.W/2, b.Y+b.H/2)
	r.run(400 * time.Millisecond)
	for _, o := range ltTargets {
		if !r.tt.HasText(o.label) {
			t.Fatalf("no %s among the languages: %q", o.label, r.tt.Texts())
		}
	}
	r.pick("日本語")
	want := map[string]any{"target": "ja", "mode": ltBilingual, "source": ltAuto}
	if got := r.lastSaved(1); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %v, want %v", got, want)
	}
	if src, dst := r.a.ltLangs(); src != ltAuto || dst != "ja" || r.a.ltMode() != ltBilingual || r.shows() {
		t.Fatalf("after the choice: %s > %s, %s, menu shown %v", src, dst, r.a.ltMode(), r.shows())
	}
	// With translation on, the language alone changes.
	r.click(r.button(ltMenuLast))
	r.pick(target)
	r.pick("English")
	if got, want := r.lastSaved(2), map[string]any{"target": "en"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %v, want %v", got, want)
	}
}

// Whatever the reply's place, the menu is whole inside the window and off
// its button.
func TestTranslateMenuPlace(t *testing.T) {
	const w, h = ltMenuW, 122
	for _, at := range []ui.Rect{{X: 300, Y: 40, W: 26, H: 26}, {X: 300, Y: 560, W: 26, H: 26}, {X: 1080, Y: 300, W: 26, H: 26}} {
		x, y, ox, oy := ltMenuPlace(1100, 620, at, w, h)
		if x < 0 || y < 0 || x+w > 1100 || y+h > 620 {
			t.Errorf("%v: (%v, %v) leaves the window", at, x, y)
		}
		if y < at.Y+at.H && y+h > at.Y {
			t.Errorf("%v: (%v, %v) covers the button", at, x, y)
		}
		if up := y < at.Y; up != (oy == 1) || ox < 0 || ox > 1 {
			t.Errorf("%v: grows from (%v, %v)", at, ox, oy)
		}
	}
}

// ALMA_SHOTS: the whole window, light and dark, with the languages open.
func TestTranslateMenuShots(t *testing.T) {
	if os.Getenv("ALMA_SHOTS") == "" {
		t.Skip("ALMA_SHOTS not set")
	}
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []string{"en", "zh", "ru"} {
		i18n.SetLanguage(lang)
		for _, dark := range []bool{false, true} {
			r := newLtMenuRig(t, map[string]any{"mode": ltBilingual, "target": "zh-Hans"})
			r.tt.SetScale(2)
			r.tt.SetDark(dark)
			name := fmt.Sprintf("lt-menu-%s-%s", lang, map[bool]string{false: "light", true: "dark"}[dark])
			r.click(r.button(ltMenuFirst))
			r.shot(name + "-down")
			r.tt.Key(0, ui.KeyEscape)
			r.run(400 * time.Millisecond)
			r.click(r.button(ltMenuLast))
			b, _ := r.tt.Find(i18n.T("liveTranslate.target", "Translate into"))
			r.tt.Move(b.X+b.W/2, b.Y+b.H/2)
			r.run(500 * time.Millisecond)
			r.shot(name + "-up-languages")
		}
	}
}
