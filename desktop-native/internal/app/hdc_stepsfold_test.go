package app

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcStepRunKeys are the ps.open keys of the chat's runs of steps.
func hdcStepRunKeys(ps *hdcPaneSt) (keys []string) {
	for _, g := range hdcStepGroups(ps.citeItems) {
		for i := range g {
			if g[i].Kind == herdr.KindTool {
				keys = append(keys, "steps:"+g[0].ID)
				break
			}
		}
	}
	return keys
}

// A run the agent is on shows its last steps; a click on its line folds it
// to that line, where it used to leave them there (X: @elespitter). The next
// one opens all of it, and the choice stays as the run settles.
func TestHdcStepsFold(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	const n = 6
	items := []herdr.ChatItem{{ID: "u1", Kind: herdr.KindUser, Text: "Check it", Time: t0}}
	for i := range n {
		items = append(items, herdr.ChatItem{ID: fmt.Sprint("t", i), Kind: herdr.KindTool, Time: t0.Add(time.Duration(i+1) * time.Second),
			Tool: &herdr.ToolCall{ID: fmt.Sprint("c", i), Name: "Bash", Summary: fmt.Sprintf("echo step-%d", i), Done: true, Result: "ok"}})
	}
	type rig struct {
		tt      *ui.Tester
		ps      *hdcPaneSt
		settled bool
	}
	build := func(mode string, readOnly bool) *rig {
		a := &App{}
		a.settingsTree = map[string]any{"ui": map[string]any{"toolCardDefaultExpand": mode}}
		r := &rig{ps: &hdcPaneSt{open: map[string]bool{}, readOnly: readOnly, sel: &hdcSel{Pane: herdr.ChatPane{AgentStatus: "working"}}, citeItems: items}}
		r.tt = ui.NewTester(func(c *ui.Context) {
			p := theme.For(true)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
				a.hdcStepsGroup(c, p, r.ps, items[1:], r.settled, 0)
			})
		}, 560, 420)
		r.tt.SetScale(2)
		r.tt.SetDark(true)
		rfFrames(r.tt, 60)
		return r
	}
	// rows is how many of the run's steps show: 0 the line, 4 the last few.
	rows := func(r *rig) (k int) {
		rfFrames(r.tt, 90)
		for i := range n {
			if rect, ok := r.tt.Find(fmt.Sprintf("echo step-%d", i)); ok && rect.H > 0 {
				k++
			}
		}
		return k
	}
	line := "Ran 6 commands"
	click := func(r *rig) {
		t.Helper()
		if err := r.tt.Click(line); err != nil {
			t.Fatalf("%v: %v", err, r.tt.Texts())
		}
	}
	for _, tc := range []struct {
		mode string
		live int // shown while the agent is on it, before any click
		done int // and once it is through
	}{{"auto", hdcStepsLiveTail, 0}, {"", hdcStepsLiveTail, 0}, {"always", n, n}, {"never", 0, 0}} {
		r := build(tc.mode, false)
		if got := rows(r); got != tc.live {
			t.Errorf("%q live: %d steps show, want %d (%v)", tc.mode, got, tc.live, r.tt.Texts())
		}
		if tc.mode == "auto" {
			rfSave(t, r.tt, "herdr-steps-live-tail-dark")
		}
		if tc.live > 0 {
			click(r)
			if got := rows(r); got != 0 {
				t.Errorf("%q live, folded: %d steps still show (%v)", tc.mode, got, r.tt.Texts())
			}
			if tc.mode == "auto" {
				rfSave(t, r.tt, "herdr-steps-live-folded-dark")
			}
			r.settled, r.ps.sel.Pane.AgentStatus = true, "done"
			if got := rows(r); got != 0 {
				t.Errorf("%q folded, then settled: %d steps show", tc.mode, got)
			}
			r.settled, r.ps.sel.Pane.AgentStatus = false, "working"
			rfFrames(r.tt, 10)
		}
		click(r)
		if got := rows(r); got != n {
			t.Errorf("%q live, unfolded: %d steps show, want all %d", tc.mode, got, n)
		}
		r.settled, r.ps.sel.Pane.AgentStatus = true, "done"
		if got := rows(r); got != n {
			t.Errorf("%q unfolded, then settled: %d steps show, want all %d", tc.mode, got, n)
		}
		r = build(tc.mode, false)
		r.settled, r.ps.sel.Pane.AgentStatus = true, "done"
		if got := rows(r); got != tc.done {
			t.Errorf("%q settled: %d steps show, want %d", tc.mode, got, tc.done)
		}
	}
	r := build("always", true)
	r.settled = true
	if got := rows(r); got != 0 {
		t.Errorf("read-only preview: %d steps show, want the line", got)
	}
}

// Fold thinking keeps the thoughts of an opened run folded, each to its own
// line; off, they open with the run.
func TestHdcStepsFoldThinking(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	t0 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	items := []herdr.ChatItem{
		{ID: "k0", Kind: herdr.KindThinking, Text: "Weighing it up", Time: t0},
		{ID: "t0", Kind: herdr.KindTool, Time: t0.Add(3 * time.Second), Tool: &herdr.ToolCall{ID: "c0", Name: "Bash", Summary: "echo hi", Done: true, Result: "ok"}},
	}
	for _, fold := range []bool{false, true} {
		a := &App{}
		a.settingsTree = map[string]any{"chat": map[string]any{"autoCollapseReasoning": fold}}
		ps := &hdcPaneSt{open: map[string]bool{"steps:k0": true}, sel: &hdcSel{Pane: herdr.ChatPane{AgentStatus: "done"}}, citeItems: items}
		tt := ui.NewTester(func(c *ui.Context) {
			p := theme.For(true)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Children(func() { a.hdcStepsGroup(c, p, ps, items, true, 0) })
		}, 560, 300)
		shown := func() bool {
			rfFrames(tt, 90)
			r, ok := tt.Find("Weighing it up")
			return ok && r.H > 0
		}
		if got := shown(); got == fold {
			t.Errorf("Fold thinking %v: the thought's text shows %v", fold, got)
		}
		if err := tt.Click("Thought"); err != nil {
			t.Fatalf("%v: %v", err, tt.Texts())
		}
		if got := shown(); got != fold {
			t.Errorf("Fold thinking %v, clicked: the thought's text shows %v", fold, got)
		}
	}
}
