package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// cmpCardsSeed is a composer whose toolbar has four hover cards side by
// side: Project, Tools & Skills (a tool picked by hand), Reasoning and
// Aspect ratio.
func cmpCardsSeed(t *testing.T) (*App, *ui.Tester, map[string]ui.Rect, func(time.Duration)) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	t.Cleanup(cmpPrefsW.wg.Wait)
	a, ts := liveApp()
	a.post = func(func()) {}
	a.cmpInit()
	a.cmp.models = []api.CmpModel{{ProviderID: "c", ProviderName: "Mine", ProviderType: "custom", ID: "m", Name: "M",
		Capabilities: api.CmpCaps{FunctionCalling: true, Reasoning: true, ImageOutput: true}}}
	ts.data.Model = "c:m"
	a.cmp.tools["t1"] = &cmpSel{ids: []string{"Bash"}}
	cmpSeedProject(a, ts) // its chip shows once one is picked
	tt := ui.NewTester(a.View, 1200, 800)
	// run steps the frame clock 8ms at a time, as a 120Hz display does.
	run := func(d time.Duration) {
		for d > 0 {
			s := min(d, 8*time.Millisecond)
			tt.Advance(s)
			tt.Frame()
			d -= s
		}
	}
	run(300 * time.Millisecond)
	trig := map[string]ui.Rect{}
	for _, l := range []string{"Select project", "Tools & Skills", "Reasoning", "Aspect ratio"} {
		r, ok := tt.Find(l)
		if !ok {
			t.Fatalf("no %q trigger: %q", l, tt.Texts())
		}
		trig[l] = r
	}
	return a, tt, trig, run
}

// cmpSeedProject gives the chat t1 the project "proj".
func cmpSeedProject(a *App, ts *threadState) {
	w, id := a.cmpWs(), "p1"
	w.list = []api.CmpWorkspace{{ID: id, Path: "/r/proj", Name: "proj"}, {ID: "p2", Path: "/r/other", Name: "other"}}
	w.at = time.Now()
	ts.data.Thread.WorkspaceID = &id
}

// cmpCardsBuilt names the hover cards built in the last frame: open, or
// playing their exit.
func cmpCardsBuilt(a *App) []string {
	var out []string
	for _, c := range []struct {
		name string
		h    *cmpHover
	}{{"project", &a.cmpWs().p}, {"tools", &a.cmp.capsP}, {"reasoning", &a.cmp.effortP}, {"aspect", &a.cmp.aspectP}} {
		if c.h.pres.was || c.h.pres.leaving {
			out = append(out, c.name)
		}
	}
	return out
}

func cmpCardsCenter(r ui.Rect) (float32, float32) { return r.X + r.W/2, r.Y + r.H/2 }

// A pointer run across the composer's toolbar never stacks its cards
// (X: @Xezn_w): one is up at a time, at every frame, and the one a
// sibling takes over from goes at once instead of fading out under it.
func TestCmpCardsOneAtATime(t *testing.T) {
	a, tt, trig, run := cmpCardsSeed(t)
	one := func(when string, d time.Duration) {
		t.Helper()
		for d > 0 {
			run(8 * time.Millisecond)
			d -= 8 * time.Millisecond
			if b := cmpCardsBuilt(a); len(b) > 1 {
				t.Fatalf("%s: %d cards on screen at once: %v", when, len(b), b)
			}
		}
	}
	tt.Move(cmpCardsCenter(trig["Reasoning"]))
	one("resting on Reasoning", 200*time.Millisecond)
	if !a.cmp.effortP.open {
		t.Fatal("resting on Reasoning did not open its card")
	}
	tt.Move(cmpCardsCenter(trig["Aspect ratio"]))
	one("moving to Aspect ratio", 300*time.Millisecond)
	if !a.cmp.aspectP.open || a.cmp.effortP.open {
		t.Fatalf("after resting on Aspect ratio: aspect %v, reasoning %v", a.cmp.aspectP.open, a.cmp.effortP.open)
	}
	// A quick sweep, a trigger every 24ms, back and forth.
	order := []string{"Reasoning", "Tools & Skills", "Select project", "Tools & Skills", "Reasoning", "Aspect ratio", "Reasoning", "Tools & Skills", "Select project"}
	opened := map[string]bool{}
	for _, l := range order {
		tt.Move(cmpCardsCenter(trig[l]))
		one("sweeping over "+l, 24*time.Millisecond)
		for _, b := range cmpCardsBuilt(a) {
			opened[b] = true
		}
	}
	delete(opened, "aspect") // the one open when the sweep began
	if len(opened) != 0 {
		t.Fatalf("a quick sweep opened %v on the way", opened)
	}
	one("resting on Project", 250*time.Millisecond)
	if b := cmpCardsBuilt(a); len(b) != 1 || b[0] != "project" {
		t.Fatalf("resting on Project after the sweep: %v", b)
	}
}

// A click on a trigger opens its card at once and never closes it; Escape
// does, and it stays closed while the pointer stays.
func TestCmpCardsClickOpens(t *testing.T) {
	a, tt, trig, run := cmpCardsSeed(t)
	for _, l := range []string{"Reasoning", "Tools & Skills"} {
		h := &a.cmp.effortP
		if l == "Tools & Skills" {
			h = &a.cmp.capsP
		}
		x, y := cmpCardsCenter(trig[l])
		tt.Move(x, y)
		run(16 * time.Millisecond)
		tt.ClickAt(x, y)
		run(16 * time.Millisecond)
		if !h.open {
			t.Fatalf("%s: a click did not open the card at once", l)
		}
		run(200 * time.Millisecond)
		tt.ClickAt(x, y)
		run(200 * time.Millisecond)
		if !h.open || !h.pres.was {
			t.Fatalf("%s: a second click closed the card", l)
		}
		tt.Key(0, ui.KeyEscape)
		run(400 * time.Millisecond)
		if h.open {
			t.Fatalf("%s: Escape left the card open, or it opened again under the pointer", l)
		}
		tt.Move(x, y-200)
		run(200 * time.Millisecond)
		tt.Move(x, y)
		run(200 * time.Millisecond)
		if !h.open {
			t.Fatalf("%s: the card did not open again once the pointer came back", l)
		}
		tt.Move(x, y-400)
		run(400 * time.Millisecond)
	}
}

// Heading from the open card's trigger toward the card, across a
// sibling's trigger, keeps the card: the sibling waits until the pointer
// rests, cmpCardAimHold at most.
func TestCmpCardsAimHolds(t *testing.T) {
	a, tt, trig, run := cmpCardsSeed(t)
	r, asp := trig["Reasoning"], trig["Aspect ratio"]
	tt.Move(cmpCardsCenter(r))
	run(200 * time.Millisecond)
	if !a.cmp.effortP.open {
		t.Fatal("Reasoning's card did not open")
	}
	card := a.cmp.effortP.rect
	if card.Y+card.H > r.Y || card.X+card.W < asp.X+asp.W {
		t.Fatalf("the card %+v is not over its trigger %+v reaching past Aspect ratio %+v", card, r, asp)
	}
	tt.Move(r.X+r.W-2, r.Y+r.H/2)
	run(16 * time.Millisecond)
	tt.Move(asp.X+4, asp.Y+2) // up and to the right, toward the card
	run(150 * time.Millisecond)
	if !a.cmp.effortP.open || a.cmp.aspectP.open {
		t.Fatalf("aiming at Reasoning's card: reasoning %v, aspect %v", a.cmp.effortP.open, a.cmp.aspectP.open)
	}
	run(250 * time.Millisecond)
	if !a.cmp.aspectP.open || a.cmp.effortP.open {
		t.Fatalf("resting on Aspect ratio: aspect %v, reasoning %v", a.cmp.aspectP.open, a.cmp.effortP.open)
	}
	// Straight across, level with the triggers, is no aim: the sibling
	// takes over after cmpCardSwitchDelay.
	tt.Move(asp.X+asp.W/2, asp.Y+asp.H/2)
	run(16 * time.Millisecond)
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	run(cmpCardSwitchDelay + 40*time.Millisecond)
	if !a.cmp.effortP.open || a.cmp.aspectP.open {
		t.Fatalf("moving straight back to Reasoning: reasoning %v, aspect %v", a.cmp.effortP.open, a.cmp.aspectP.open)
	}
}

// While a click menu holds the composer (More here), no hover card opens
// over it.
func TestCmpCardsClickMenuHolds(t *testing.T) {
	a, tt, trig, run := cmpCardsSeed(t)
	if err := tt.Click("Add files and more"); err != nil {
		t.Fatal(err)
	}
	run(100 * time.Millisecond)
	if !a.cmp.moreP.open {
		t.Fatal("More did not open")
	}
	tt.Move(cmpCardsCenter(trig["Reasoning"]))
	run(300 * time.Millisecond)
	if a.cmp.effortP.open || a.cmp.effortP.pres.was {
		t.Fatal("Reasoning's card opened over the More menu")
	}
}

// A sidebar submenu replaced by its sibling goes at once; one closed with
// none after it still plays its exit (TestM1SubMenuExit).
func TestM1SubMenuSiblingCut(t *testing.T) {
	a, _ := liveApp()
	a.sidebarMode = "gtd"
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	a.sbOpenMenu("t1", 80, 120)
	a.sb.subOpen = "status"
	for i := 0; i < 6; i++ {
		tt.Frame()
		tt.Advance(100 * time.Millisecond)
	}
	a.sb.subOpen = "snooze"
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	tt.Frame()
	if st := m1Subs["sb"]; st == nil || st.ghost != "" || st.key != "snooze" {
		t.Fatalf("switching submenus left %+v", st)
	}
}

// menuPop turns round where it is: a menu closed half-way in leaves from
// there, and one opened again on its way out goes back from there.
func TestMenuPopInterrupts(t *testing.T) {
	var pres presence
	open := true
	var vals []float32
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(400, 400).Children(func() {
			if !pres.shown(open) {
				return
			}
			b := ui.Box(c.Key("pop")).Size(100, 100).Background(ui.RGBA(0, 0, 0, 1))
			vals = append(vals, pres.menuPop(b, open, 0, -slide, 0, 0))
		})
	}, 400, 400)
	tt.Frame()
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	mid := vals[len(vals)-1]
	if mid <= 0 || mid >= 1 {
		t.Fatalf("40ms into its enter the menu is at %v", mid)
	}
	open = false
	tt.Advance(8 * time.Millisecond)
	tt.Frame()
	// It turns round where it is, its speed carried a little way on.
	if v := vals[len(vals)-1]; v < mid-.3 || v > mid+.15 {
		t.Fatalf("closed half-way in, it jumped from %v to %v", mid, v)
	}
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	low := vals[len(vals)-1]
	if low >= mid || low <= 0 {
		t.Fatalf("40ms into its exit from %v it is at %v", mid, low)
	}
	open = true
	tt.Advance(8 * time.Millisecond)
	tt.Frame()
	if v := vals[len(vals)-1]; v < low-.15 || v > low+.3 {
		t.Fatalf("opened again on its way out (%v), it went to %v: its enter replayed from 0?", low, v)
	}
	if menuEnterDur >= 300*time.Millisecond || menuExitDur >= menuEnterDur {
		t.Fatalf("menu motion %v in, %v out: under 300ms, exits quicker", menuEnterDur, menuExitDur)
	}
}
