package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A finished turn's chrome: Worked for is a divider before the closing
// answer, and a run of tools is one muted line with one icon (no strip of
// phase chips), which still opens the rail.
func TestF1TurnChrome(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, ts := tfScene(t) // turnfold_test.go
	tt := ui.NewTester(a.View, 1100, 820)
	rfFrames(tt, 30)

	wf, ok := tt.Find("Worked for 43s")
	if !ok {
		t.Fatalf("no Worked for in %q", tt.Texts())
	}
	answer, ok := tt.Find("Fixed: Get now takes the lock, and the test passes 200 runs in a row.")
	if !ok {
		t.Fatalf("no answer in %q", tt.Texts())
	}
	if wf.Y+wf.H > answer.Y {
		t.Errorf("Worked for (y %.1f) is not above the closing answer (y %.1f)", wf.Y, answer.Y)
	}
	mid, ok := tt.Find("The test races the janitor. Running it under -race:")
	if !ok || mid.Y > wf.Y {
		t.Errorf("Worked for (y %.1f) is above the turn's middle text (%v, y %.1f)", wf.Y, ok, mid.Y)
	}
	// centred on the column: about as far from the answer's left as the
	// answer's right is from its right
	if l := wf.X - answer.X; l < 100 {
		t.Errorf("Worked for sits %.1fpt in from the text, not centred", l)
	}
	for _, k := range []string{"thinking phase", "exploring phase", "running phase", "making phase", "generic phase"} {
		if _, ok := tt.Find(k); ok {
			t.Errorf("the header still draws a %q chip", k)
		}
	}
	m := &ts.data.Messages[1]
	d := a.msgDerive(m, false)
	if at := msgWorkedAt(d, false, false); at != len(d.groups)-1 {
		t.Errorf("msgWorkedAt = %d, want the last group %d", at, len(d.groups)-1)
	}
	if msgWorkedAt(d, true, false) != -1 || msgWorkedAt(d, false, true) != -1 {
		t.Errorf("Worked for shows while streaming or while background agents run")
	}
	// The line still opens the rail.
	if err := tt.Click("Expand activity"); err != nil {
		t.Fatalf("expand: %v; %q", err, tt.Texts())
	}
	rfFrames(tt, 20)
	if !tt.HasText("cache_test.go") || !tt.HasText(tfThought1) {
		t.Errorf("the rail did not open: %q", tt.Texts())
	}
}

// The composer's More menu holds what is not reached for on every message,
// and each item still opens its card.
func TestF1ComposerMore(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	a, _ := liveApp()
	tt := ui.NewTester(a.View, 1200, 700)
	rfFrames(tt, 10)
	if _, ok := tt.Find("Keep this thread working"); ok {
		t.Errorf("Keep this thread working is still in the toolbar")
	}
	for _, k := range []string{"Add files and more", "Send message"} {
		if _, ok := tt.Find(k); !ok {
			t.Errorf("no %q in the toolbar: %q", k, tt.Texts())
		}
	}
	open := func() {
		t.Helper()
		if err := tt.Click("Add files and more"); err != nil {
			t.Fatalf("more: %v", err)
		}
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
		if !a.cmp.moreP.open {
			t.Fatalf("More did not open")
		}
	}
	open()
	for _, k := range []string{"Keep this thread working", "Incognito Mode"} {
		if _, ok := tt.Find(k); !ok {
			t.Errorf("no %q in More: %q", k, tt.Texts())
		}
	}
	if err := tt.Click("Keep this thread working"); err != nil {
		t.Fatalf("goal item: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.cmp.moreP.open || !a.cmp.goalP.open {
		t.Errorf("after the goal item: more %v, goal %v", a.cmp.moreP.open, a.cmp.goalP.open)
	}
	tt.Key(0, ui.KeyEscape)
	rfFrames(tt, 5)
	// A second press on the trigger closes the menu again.
	open()
	if err := tt.Click("Add files and more"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.cmp.moreP.open {
		t.Errorf("a second press left More open")
	}
}
