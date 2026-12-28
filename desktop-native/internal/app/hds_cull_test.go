package app

import (
	"bytes"
	"fmt"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/herdr/herdrsynth"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsCullList is the Agents list over a snapshot the test changes.
type hdsCullList struct {
	a      *App
	tt     *ui.Tester
	raw    map[string]any
	sel    hdsSel
	margin float32
}

func newHdsCullList(t *testing.T, panes int, margin float32) *hdsCullList {
	// The workspace picked below is kept in the prefs: the next list would
	// start with it, and have no rows to fade in.
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	// The feed's agents last moved on a fixed day: a week later they are in
	// Earlier, which starts folded, and the list has next to no rows.
	hdsPrefFlag("alma.herdr.earlierFolded", false)
	f := herdrsynth.Feed{Panes: panes, Spaces: 6, Working: 4}
	l := &hdsCullList{raw: hdsWire[map[string]any](f.Snapshot()), margin: margin}
	ps := l.raw["panes"].([]any)
	// Every seventh agent runs in the tab of the one before, started by it.
	for i := 7; i < len(ps); i += 7 {
		kid, lead := ps[i].(map[string]any), ps[i-1].(map[string]any)
		kid["tab_id"], kid["workspace_id"], kid["parent_pane_id"] = lead["tab_id"], lead["workspace_id"], lead["pane_id"]
	}
	store := herdr.NewStore(&herdr.Backend{HostID: herdr.LocalHostID})
	l.a, _ = tlApp(4, 0)
	p := theme.Dark()
	l.sel = hdsSel{Host: &herdr.Host{ID: herdr.LocalHostID}, Store: store, Activity: herdr.NewActivity(store, nil),
		State: herdr.State{Connected: true, Live: true, HerdrOnline: true, Available: herdr.AvailYes, Snapshot: herdr.ParseSnapshot(l.raw), Seq: 1}}
	l.tt = ui.NewTester(func(c *ui.Context) {
		l.a.ux3Begin()
		ui.Column(c).Size(280, 700).Background(p.Sidebar).Children(func() { l.a.hdsNav(c, p, l.sel) })
		l.a.hdsSplitGhost(c)
	}, 280, 700)
	l.tt.SetAccessibility(false) // a tester has a screen reader on
	// The working dots turn by the clock: two lists never agree on them.
	l.tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	l.do(func(l *hdsCullList) {
		l.tt.Frame()
		if err := l.tt.Click("All"); err != nil { // every workspace's
			t.Fatal(err)
		}
		l.settle()
	})
	return l
}

func (l *hdsCullList) do(fn func(l *hdsCullList)) {
	was := hdsCullMargin
	hdsCullMargin = l.margin
	defer func() { hdsCullMargin = was }()
	fn(l)
}

func (l *hdsCullList) changed() {
	l.sel.State.Snapshot = herdr.ParseSnapshot(hdsWire[map[string]any](l.raw))
	l.sel.State.Seq++
	l.settle()
}

// settle draws the change and lets its motion end: a row built whole fades
// out where an empty one, out of sight, is just gone.
func (l *hdsCullList) settle() {
	l.tt.Invalidate()
	l.tt.Frame()
	l.tt.Advance(time.Second)
	l.tt.Frame()
}

func (l *hdsCullList) pane(i int) map[string]any { return l.raw["panes"].([]any)[i].(map[string]any) }

// TestHdsCullLooksTheSame drives two lists alike, one built whole: they
// look the same after every step, and at once as they scroll.
func TestHdsCullLooksTheSame(t *testing.T) {
	const panes = 110
	whole, culled := newHdsCullList(t, panes, 1e9), newHdsCullList(t, panes, hdsCullMargin)
	both := func(step string, fn func(l *hdsCullList)) {
		t.Helper()
		whole.do(fn)
		culled.do(fn)
		if a, b := whole.tt.Image(), culled.tt.Image(); !bytes.Equal(a.Pix, b.Pix) {
			n := 0
			for i := 0; i < len(a.Pix); i += 4 {
				if !bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
					n++
				}
			}
			for i, l := range []*hdsCullList{whole, culled} {
				if d := os.Getenv("SHOTS"); d != "" {
					f, _ := os.Create(filepath.Join(d, fmt.Sprintf("cull%d.png", i)))
					_ = png.Encode(f, l.tt.Image())
					f.Close()
				}
			}
			t.Fatalf("%s: %d pixels differ from the list built whole", step, n)
		}
		// The pointer's row fades back before the next step.
		whole.do((*hdsCullList).settle)
		culled.do((*hdsCullList).settle)
	}
	both("start", func(l *hdsCullList) { l.tt.Frame() })
	if whole.a.hds.cull.stubs != 0 {
		t.Fatalf("the list built whole left %d units empty", whole.a.hds.cull.stubs)
	}
	if n, all := culled.a.hds.cull.stubs, len(culled.a.hds.cull.seq); n < all/2 {
		t.Fatalf("%d of %d units left empty", n, all)
	}
	r := rand.New(rand.NewSource(1))
	statuses := []string{"working", "blocked", "done", "idle"}
	for i := range 60 {
		switch k := r.Intn(12); {
		case k < 6:
			dy := float32(r.Intn(1600) - 700)
			both(fmt.Sprintf("%d scroll %.0f", i, dy), func(l *hdsCullList) { l.tt.Scroll(140, 400, 0, dy) })
		case k < 9:
			n, s := r.Intn(panes), statuses[r.Intn(4)]
			both(fmt.Sprintf("%d pane %d is %s", i, n, s), func(l *hdsCullList) { l.pane(n)["agent_status"] = s; l.changed() })
		case k < 10:
			// An agent joins another's tab, or leaves for its own.
			n := 1 + r.Intn(panes-1)
			both(fmt.Sprintf("%d pane %d moves", i, n), func(l *hdsCullList) {
				p, lead := l.pane(n), l.pane(n-1)
				if p["parent_pane_id"] != nil {
					delete(p, "parent_pane_id")
					p["tab_id"] = fmt.Sprintf("b%d", n)
				} else {
					p["tab_id"], p["workspace_id"], p["parent_pane_id"] = lead["tab_id"], lead["workspace_id"], lead["pane_id"]
				}
				l.changed()
			})
		case k < 11:
			y := float32(200 + r.Intn(450))
			both(fmt.Sprintf("%d pointer at %.0f", i, y), func(l *hdsCullList) { l.tt.Move(120, y) })
		default:
			n := r.Intn(panes)
			both(fmt.Sprintf("%d fold pane %d", i, n), func(l *hdsCullList) {
				l.a.hdsToggleParentFolded(herdr.LocalHostID, l.sel.State.Snapshot.Panes[n].TabID)
				l.settle()
			})
		}
	}
	if culled.a.hds.cull.stubs == 0 {
		t.Fatal("no unit is left empty at the end")
	}
}

// TestHdsCullNeedsWholeRows: a screen reader's list, a search and a jump
// have every row.
func TestHdsCullNeedsWholeRows(t *testing.T) {
	l := newHdsCullList(t, 160, hdsCullMargin)
	l.tt.Frame()
	if l.a.hds.cull.stubs == 0 {
		t.Fatal("no unit is left empty")
	}
	l.tt.SetAccessibility(true)
	l.tt.Invalidate()
	l.tt.Frame()
	if n := l.a.hds.cull.stubs; n != 0 {
		t.Fatalf("a screen reader's list leaves %d units empty", n)
	}
}
