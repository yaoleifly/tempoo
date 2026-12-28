package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestDeriveKeptUntilItChanges: asking for a reply's groups again gives the
// ones kept, for next to nothing however long the reply, and everything
// they hang on still makes them anew.
func TestDeriveKeptUntilItChanges(t *testing.T) {
	a := New()
	m := longRun("m", 200, false)
	d := a.msgDerive(&m, false)
	if a.msgDerive(&m, false) != d {
		t.Fatal("nothing changed, yet the groups were made again")
	}
	// The three small ones are msgMeta's answers, a few bytes each.
	if n := testing.AllocsPerRun(50, func() { a.msgDerive(&m, false) }); n > 4 {
		t.Errorf("%v allocations to find nothing changed, want at most 4", n)
	}
	next := func(what string, streaming bool, f func()) {
		t.Helper()
		f()
		e := a.msgDerive(&m, streaming)
		if e == d {
			t.Errorf("%s: the old groups were kept", what)
		}
		d = e
	}
	next("the turn runs", true, func() {})
	next("the turn ends", false, func() {})
	next("a call's state", false, func() { m.Message.Parts[7].State = "output-error" })
	next("a part more", false, func() { m.Message.Parts = append(m.Message.Parts, api.Part{Type: "text", Text: "x"}) })
	meta := func(js string) func() {
		return func() { m.Message.Metadata = json.RawMessage(js) }
	}
	next("a late stopped mark", false, meta(`{"stopped":true}`))
	next("a compaction inside", false, meta(`{"stopped":true,"compactedPartsBefore":9}`))
	next("a file sent", false, meta(`{"stopped":true,"compactedPartsBefore":9,"endResources":[{"path":"/w/a.pdf"}]}`))

	// Two replies in turn write the same buffer.
	o := longRun("o", 30, false)
	do := a.msgDerive(&o, false)
	if a.msgDerive(&m, false) != d || a.msgDerive(&o, false) != do {
		t.Error("two replies in sight lose each other's groups")
	}
}

// TestLongRunFrameIsFlat: a frame of a 300 step reply allocates about what
// one of 30 steps does: what has scrolled away costs its place, not its words.
func TestLongRunFrameIsFlat(t *testing.T) {
	for _, mode := range []string{"live", "folded", "timeline"} {
		kb := func(n int) float64 {
			a := New()
			a.BenchLoad(2)
			if mode != "live" {
				a.BenchEndStream()
			}
			passes := 0
			tt := ui.NewTester(func(c *ui.Context) { passes++; a.View(c) }, 1440, 900)
			tt.Frame()
			ts := a.state("bench")
			k := len(ts.data.Messages) - 1
			ts.data.Messages = append(append([]api.Message{}, ts.data.Messages[:k]...), longRun("a-new", n, mode == "live"))
			ts.list.ScrollToEnd()
			tt.Frame()
			if mode == "timeline" {
				for _, st := range a.msgState().segs {
					st.timeline = true
				}
			}
			for i := 0; i < 6; i++ {
				tt.Advance(300 * time.Millisecond)
				tt.Frame()
			}
			r := testing.Benchmark(func(b *testing.B) {
				passes = 0
				for i := 0; i < b.N; i++ {
					tt.Advance(33 * time.Millisecond)
					tt.Frame()
				}
			})
			return float64(r.MemBytes) / 1024 / float64(max(passes, 1))
		}
		short, long := kb(30), kb(300)
		t.Logf("%s: %.0f KB a frame at 30 steps, %.0f KB at 300", mode, short, long)
		if long > short*2 {
			t.Errorf("%s: a frame of a 300 step reply allocates %.0f KB, one of 30 steps %.0f KB", mode, long, short)
		}
	}
}

// TestPhaseKeys: a phase's kept keys are the ones its state was always
// filed under, and are made again when the phase sits elsewhere.
func TestPhaseKeys(t *testing.T) {
	ph := &msgPhase{kind: "running", items: []int{4, 6}}
	k := ph.keysFor("m-activity-3", 2)
	r := k.row(ph, 1)
	if k.wrap != any("ph2") || k.cull != "m-activity-3-ph-2" || r.open != "m-activity-3-row-6" || r.key != any(r.open) || r.close != r.open+"/closed" {
		t.Errorf("keys %+v, row %+v", k, r)
	}
	if ph.keysFor("m-activity-3", 2) != k {
		t.Error("made again for the same place")
	}
	if l := ph.keysFor("m-activity-3", 5); l.cull != "m-activity-3-ph-5" {
		t.Errorf("moved: %q", l.cull)
	}
	if th := (&msgPhase{kind: "thinking"}).keysFor("s", 0); th.wrap != any("think0") || th.cull != "s-think-0" {
		t.Errorf("thinking: %+v", th)
	}
}

// TestSummaryKeyFollowsCalls: a run's summary is filed under its calls' ids,
// so other ids under the same group ask for another.
func TestSummaryKeyFollowsCalls(t *testing.T) {
	a := New()
	m := longRun("m", 40, false)
	g := &a.msgDerive(&m, false).groups[0]
	a.tgsAlmaFor(&m, g, false)
	ids := func() (out []string) {
		for _, ph := range g.phases {
			for _, i := range ph.items {
				if pt := &m.Message.Parts[i]; pt.IsTool() {
					out = append(out, pt.ToolCallID)
				}
			}
		}
		return
	}
	first := g.tgsKey
	if first == "" || first != tgsSegmentKey("alma", ids()) {
		t.Fatalf("key %q", first)
	}
	if n := testing.AllocsPerRun(50, func() { a.tgsAlmaFor(&m, g, false) }); n > 0 {
		t.Errorf("%v allocations with the same calls, want none", n)
	}
	for i := range m.Message.Parts {
		if m.Message.Parts[i].ToolCallID == "t20" {
			m.Message.Parts[i].ToolCallID = "other"
		}
	}
	a.tgsAlmaFor(&m, g, false)
	if g.tgsKey == first || g.tgsKey != tgsSegmentKey("alma", ids()) {
		t.Errorf("a call's id changed: key %q, want %q", g.tgsKey, tgsSegmentKey("alma", ids()))
	}
	g.phases = g.phases[:3] // fewer calls than before
	a.tgsAlmaFor(&m, g, false)
	if g.tgsKey != tgsSegmentKey("alma", ids()) {
		t.Errorf("fewer calls: key %q, want %q", g.tgsKey, tgsSegmentKey("alma", ids()))
	}
}

// TestLeftFollowsWorkspace: what a reply left is worked out once, and again
// when its relative paths mean other files.
func TestLeftFollowsWorkspace(t *testing.T) {
	d := &msgDerived{resources: []msgResource{{path: "notes/a.pdf"}, {path: "/w/notes/a.pdf"}, {path: "b.go", derived: true, edited: true}}}
	l := w5LeftOf(d, "/w")
	if len(l.cards) != 1 || l.cards[0].path != "/w/notes/a.pdf" || len(l.files) != 1 || l.files[0].path != "/w/b.go" {
		t.Fatalf("%+v", l)
	}
	if w5LeftOf(d, "/w") != l {
		t.Error("worked out again for the same workspace")
	}
	if o := w5LeftOf(d, "/v"); len(o.cards) != 2 || o.files[0].path != "/v/b.go" {
		t.Errorf("in another workspace: %+v", o)
	}
}

// TestCanonCallID: only a doubled call's suffix goes.
func TestCanonCallID(t *testing.T) {
	for id, want := range map[string]string{"": "", "toolu_1": "toolu_1", "a_dup_2": "a", "a_dup_12": "a", "a_dup_x": "a_dup_x", "a_dup_1b": "a_dup_1b", "a_dup_1_dup_2": "a_dup_1"} {
		if got := msgCanonCallID(id); got != want {
			t.Errorf("%q: %q, want %q", id, got, want)
		}
	}
	long := strings.Repeat("x", 20) + fmt.Sprint(1)
	if n := testing.AllocsPerRun(50, func() { msgCanonCallID(long) }); n > 0 {
		t.Errorf("%v allocations for a plain id", n)
	}
}
