package app

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// addMenuSeed is a chat with no message yet, its model a reasoning one.
func addMenuSeed(t *testing.T, w, h int) (*App, *threadState, *ui.Tester, func(time.Duration)) {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	t.Cleanup(cmpPrefsW.wg.Wait)
	a, ts := liveApp()
	a.post = func(func()) {}
	a.cmpInit()
	a.cmp.models = []api.CmpModel{{ProviderID: "c", ProviderName: "Mine", ProviderType: "custom", ID: "m", Name: "Some Model",
		Capabilities: api.CmpCaps{FunctionCalling: true, Reasoning: true}}}
	ts.data.Model = "c:m"
	a.cmpWs().at = time.Now()
	tt := ui.NewTester(a.View, w, h)
	run := func(d time.Duration) {
		for ; d > 0; d -= 8 * time.Millisecond {
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	run(300 * time.Millisecond)
	return a, ts, tt, run
}

func addMenuRect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no %q: %q", label, tt.Texts())
	}
	return r
}

// One + stands for the paperclip and the … menu, and the project has a button
// beside it (X: @LockUrLep): the model comes before how hard it thinks, and
// the menu has no row for what the row shows already.
func TestComposerAddMenu(t *testing.T) {
	a, ts, tt, run := addMenuSeed(t, 1200, 800)
	for _, l := range []string{"Attach files", "More options"} {
		if permHas(tt, l) {
			t.Errorf("%q still has a button of its own", l)
		}
	}
	add, proj, model, think := addMenuRect(t, tt, "Add files and more"), addMenuRect(t, tt, "Select project"),
		addMenuRect(t, tt, "Model: Some Model"), addMenuRect(t, tt, "Reasoning")
	if !(add.X < proj.X && proj.X < model.X && model.X < think.X) {
		t.Errorf("order: + %.0f, project %.0f, model %.0f, reasoning %.0f", add.X, proj.X, model.X, think.X)
	}
	permShot(t, tt, "add-row")
	permClick(t, tt, "Add files and more")
	run(300 * time.Millisecond)
	files, goal, tools := addMenuRect(t, tt, "Attach files"), addMenuRect(t, tt, "Keep this thread working"), addMenuRect(t, tt, "Tools & Skills")
	if !(files.Y < goal.Y && goal.Y < tools.Y) {
		t.Errorf("rows: files %.0f, goal %.0f, tools %.0f", files.Y, goal.Y, tools.Y)
	}
	if gap := goal.Y - files.Y - files.H; gap > 4 {
		t.Errorf("%.1f between the first two rows: a separator?", gap)
	}
	if permHas(tt, "Permission mode") {
		t.Error("the menu repeats the permission mode")
	}
	if r := addMenuRect(t, tt, "Select project"); r != proj {
		t.Errorf("the project is at %v, its button at %v", r, proj)
	}
	permShot(t, tt, "add-menu")
	tt.Key(0, ui.KeyEscape)
	run(300 * time.Millisecond)

	// Its card opens as the others do: resting on it, and by a click.
	w := a.cmpWs()
	tt.Move(cmpCardsCenter(proj))
	run(400 * time.Millisecond)
	if !w.p.open {
		t.Fatal("resting on the folder did not open its card")
	}
	permShot(t, tt, "add-project")
	tt.Key(0, ui.KeyEscape)
	run(400 * time.Millisecond)
	if w.p.open {
		t.Fatal("Escape left the card")
	}
	tt.Move(600, 200)
	run(100 * time.Millisecond)

	// A picked project has its name beside the folder, in the same place.
	cmpSeedProject(a, ts)
	tt.Invalidate()
	run(100 * time.Millisecond)
	chip := addMenuRect(t, tt, "Select project")
	if chip.X != proj.X || chip.W <= proj.W || !permHas(tt, "proj") {
		t.Errorf("the project's chip is at %v, the folder was at %v", chip, proj)
	}
	permShot(t, tt, "add-chip")
	tt.Move(cmpCardsCenter(chip))
	run(400 * time.Millisecond)
	if !w.p.open {
		t.Fatal("hovering the chip did not open its card")
	}
}

// ⌘⇧X opens the project's card with no project picked, too.
func TestComposerProjectShortcutNoChip(t *testing.T) {
	a, _, tt, run := addMenuSeed(t, 1200, 800)
	a.ux17ToggleWorkspace()
	tt.Invalidate()
	run(300 * time.Millisecond)
	w := a.cmpWs()
	if !w.p.open || !w.p.pres.was {
		t.Fatalf("open %v, shown %v", w.p.open, w.p.pres.was)
	}
	a.ux17ToggleWorkspace()
	tt.Invalidate()
	run(400 * time.Millisecond)
	if w.p.open || w.p.pres.was {
		t.Fatalf("again: open %v, shown %v", w.p.open, w.p.pres.was)
	}
}

// What a row of the + menu opens stands in the menu's place from its first
// frame and stays: it used to fade in over the fading menu, go out whole as
// the menu's panel went and fade in again (X: @LockUrLep).
func TestComposerMenuCardDoesNotFlicker(t *testing.T) {
	for row, title := range map[string]string{
		"Keep this thread working": "Work until a condition holds",
		"Tools & Skills":           "Bash",
	} {
		t.Run(row, func(t *testing.T) {
			_, _, tt, run := addMenuSeed(t, 1200, 800)
			permClick(t, tt, "Add files and more")
			run(400 * time.Millisecond)
			permClick(t, tt, row)
			tt.Frame()
			var frames []*image.RGBA
			for range 60 {
				tt.Advance(8 * time.Millisecond)
				tt.Frame()
				if permHas(tt, "Incognito Mode") {
					t.Fatal("the menu is still there")
				}
				frames = append(frames, tt.Image())
			}
			r := addMenuRect(t, tt, title)
			last := frames[len(frames)-1]
			scale := float32(last.Bounds().Dx()) / 1200
			box := image.Rect(int(r.X*scale), int(r.Y*scale), int((r.X+r.W)*scale), int((r.Y+r.H)*scale))
			for i, f := range frames {
				if d := maxDiff(f, last, box); d > 24 {
					t.Fatalf("%d ms after the click %q is %d of 255 off how it ends", 8*(i+1), title, d)
				}
			}
		})
	}
}

// maxDiff is the largest difference of a channel of a and b in box.
func maxDiff(a, b *image.RGBA, box image.Rectangle) int {
	most := 0
	for y := box.Min.Y; y < box.Max.Y; y++ {
		for x := box.Min.X; x < box.Max.X; x++ {
			i, j := a.PixOffset(x, y), b.PixOffset(x, y)
			for k := range 3 {
				d := int(a.Pix[i+k]) - int(b.Pix[j+k])
				most = max(most, d, -d)
			}
		}
	}
	return most
}
