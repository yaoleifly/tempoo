package app

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Consecutive thinking and step tool calls between messages fold into one
// activity run (mirroring Alma Chat's ActivitySegment) so a long multi-step
// turn does not flood the chat with dozens of stacked "Thought · 1 other step"
// lines, while a standalone thinking with no tools stays on its own.
func TestHdcThinkingIsNotFoldedIntoTheCalls(t *testing.T) {
	tool := func(id string) herdr.ChatItem {
		return herdr.ChatItem{ID: id, Kind: herdr.KindTool, Tool: &herdr.ToolCall{ID: "k" + id, Name: "bash", Done: true}}
	}
	turn := []herdr.ChatItem{
		{ID: "u0", Kind: herdr.KindUser},
		{ID: "k0", Kind: herdr.KindThinking, Text: "first"},
		tool("t0"), tool("t1"),
		{ID: "k1", Kind: herdr.KindThinking, Text: "then"},
		tool("t2"),
		{ID: "a0", Kind: herdr.KindAssistant},
		{ID: "k2", Kind: herdr.KindThinking, Text: "last"},
	}
	var got [][]string
	for _, g := range hdcStepGroups(turn) {
		var ids []string
		for _, it := range g {
			ids = append(ids, it.ID)
		}
		got = append(got, ids)
	}
	want := [][]string{{"u0"}, {"k0", "t0", "t1", "k1", "t2"}, {"a0"}, {"k2"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

// Thinking items and tool rows inside an expanded steps rail (and live
// thinking before expanding) share the same left edge so interleaved steps do
// not zig-zag horizontally.
func TestHdcStepsRailLeftAlignment(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	items := []herdr.ChatItem{
		{ID: "u1", Kind: herdr.KindUser, Text: "Find the setting", Time: t0},
		{ID: "t1", Kind: herdr.KindTool, Time: t0.Add(2 * time.Second), Tool: &herdr.ToolCall{ID: "c1", Name: "Glob", Summary: "*", Done: true}},
		{ID: "k1", Kind: herdr.KindThinking, Text: "Checking the desktop native paths first.", Time: t0.Add(11 * time.Second)},
		{ID: "t2", Kind: herdr.KindTool, Time: t0.Add(12 * time.Second), Tool: &herdr.ToolCall{ID: "c2", Name: "Read", Summary: "desktop-native/internal/app/hdc_items.go", Done: true}},
		{ID: "k2", Kind: herdr.KindThinking, Text: "Comparing tool row inset against thinking body.", Time: t0.Add(21 * time.Second)},
		{ID: "t3", Kind: herdr.KindTool, Time: t0.Add(22 * time.Second), Tool: &herdr.ToolCall{ID: "c3", Name: "Grep", Summary: "hdcStepsGroup", Done: true, IsError: true}},
	}
	steps := items[1:]
	a := &App{}

	// 1) Expanded steps rail: Thought label, thinking body, and tool icon all
	// start at the exact same X.
	ps := &hdcPaneSt{
		open:      map[string]bool{"steps:t1": true},
		sel:       &hdcSel{Pane: herdr.ChatPane{AgentStatus: "done"}},
		citeItems: items,
	}
	view := func(c *ui.Context) {
		p := theme.For(true)
		c.SetTheme(p.UI())
		ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
			a.hdcStepsGroup(c, p, ps, steps, true, 0)
		})
	}
	tt := ui.NewTester(view, 540, 320)
	tt.SetScale(2)
	tt.SetDark(true)
	rfFrames(tt, 30)

	thoughtLbl, ok := tt.Find("Thought for 9s")
	if !ok {
		t.Fatalf("missing Thought for 9s label; texts: %v", tt.Texts())
	}
	thoughtBody, ok := tt.Find("Checking the desktop native paths first.")
	if !ok {
		t.Fatalf("missing thinking body; texts: %v", tt.Texts())
	}
	toolName, ok := tt.Find("Read")
	if !ok {
		t.Fatalf("missing Read tool row; texts: %v", tt.Texts())
	}
	// Inside hdcToolCard, the 11.375px icon + 6.5px gap precede the tool name.
	toolIconX := toolName.X - (11.375 + 6.5)
	if math.Abs(float64(thoughtLbl.X-toolIconX)) > 0.5 {
		t.Fatalf("Thought label X=%.2f != tool icon X=%.2f (Read name X=%.2f)", thoughtLbl.X, toolIconX, toolName.X)
	}
	if math.Abs(float64(thoughtBody.X-toolIconX)) > 0.5 {
		t.Fatalf("thinking body X=%.2f != tool icon X=%.2f", thoughtBody.X, toolIconX)
	}
	// Hover Read row to inspect visual hover fill spacing as well.
	tt.Move(toolName.X+10, toolName.Y+toolName.H/2)
	rfFrames(tt, 15)
	rfSave(t, tt, "herdr-steps-rail-align-dark")

	// 2) Unexpanded live thinking aligns with the same rail content X.
	liveItems := []herdr.ChatItem{
		items[0],
		items[1],
		{ID: "k-live", Kind: herdr.KindThinking, Text: "Live reasoning under the steps rail.", Time: t0.Add(10 * time.Second)},
	}
	psLive := &hdcPaneSt{
		open:      map[string]bool{},
		sel:       &hdcSel{Pane: herdr.ChatPane{AgentStatus: "working"}},
		citeItems: liveItems,
	}
	liveView := func(c *ui.Context) {
		p := theme.For(true)
		c.SetTheme(p.UI())
		ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
			a.hdcStepsGroup(c, p, psLive, liveItems[1:], false, 0)
		})
	}
	ttLive := ui.NewTester(liveView, 540, 180)
	ttLive.SetScale(2)
	ttLive.SetDark(true)
	rfFrames(ttLive, 15)
	liveBody, ok := ttLive.Find("Live reasoning under the steps rail.")
	if !ok {
		t.Fatalf("missing live thinking body; texts: %v", ttLive.Texts())
	}
	if math.Abs(float64(liveBody.X-toolIconX)) > 0.5 {
		t.Fatalf("live thinking body X=%.2f != expanded rail content X=%.2f", liveBody.X, toolIconX)
	}
	rfSave(t, ttLive, "herdr-steps-rail-live-dark")
}

// Expanding a Herdr steps group keeps the outer group toggle working while
// allowing each Thought segment inside (both middle thoughts and a single
// leading thought at index 0) to collapse and re-expand independently without
// collapsing sibling thoughts or surrounding Bash commands and their outputs
// (Discord: xy).
func TestHdcStepsGroupPerThoughtCollapse(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	t.Run("multiple_thoughts_interleaved_with_bash", func(t *testing.T) {
		items := []herdr.ChatItem{
			{ID: "u1", Kind: herdr.KindUser, Text: "Compare the outputs", Time: t0},
			{ID: "k1", Kind: herdr.KindThinking, Text: "First thought before checking git status.", Time: t0.Add(7 * time.Second)},
			{ID: "t1", Kind: herdr.KindTool, Time: t0.Add(9 * time.Second), Tool: &herdr.ToolCall{
				ID: "c1", Name: "Bash", Summary: "git status", Done: true,
				Input:  map[string]any{"command": "git status"},
				Result: "bash-output-before",
			}},
			{ID: "k2", Kind: herdr.KindThinking, Text: "Middle long thought to collapse while comparing commands.", Time: t0.Add(13 * time.Second)},
			{ID: "t2", Kind: herdr.KindTool, Time: t0.Add(15 * time.Second), Tool: &herdr.ToolCall{
				ID: "c2", Name: "Bash", Summary: "git diff --stat", Done: true,
				Input:  map[string]any{"command": "git diff --stat"},
				Result: "bash-output-after",
			}},
		}
		steps := items[1:]
		a := &App{}
		ps := &hdcPaneSt{
			open:      map[string]bool{"tool:c1": true, "tool:c2": true},
			sel:       &hdcSel{Pane: herdr.ChatPane{AgentStatus: "done"}},
			citeItems: items,
		}
		view := func(c *ui.Context) {
			p := theme.For(true)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
				a.hdcStepsGroup(c, p, ps, steps, true, 0)
			})
		}
		tt := ui.NewTester(view, 560, 520)
		tt.SetScale(2)
		tt.SetDark(true)
		rfFrames(tt, 30)

		// Initially folded to one outer summary line (7s + 4s = 11s, 2 commands).
		outerLabel := "Thought for 11s · Ran 2 commands"
		if !tt.HasText(outerLabel) {
			t.Fatalf("missing outer group header %q; texts: %v", outerLabel, tt.Texts())
		}
		if tt.HasText("First thought before checking git status.") || tt.HasText("bash-output-before") {
			t.Fatalf("steps group should start collapsed; texts: %v", tt.Texts())
		}

		// Expand the outer group: both thoughts and both expanded Bash outputs show.
		if err := tt.Click(outerLabel); err != nil {
			t.Fatalf("click outer group: %v; texts: %v", err, tt.Texts())
		}
		rfFrames(tt, 90)
		for _, want := range []string{
			"Thought for 7s",
			"First thought before checking git status.",
			"bash-output-before",
			"Thought for 4s",
			"Middle long thought to collapse while comparing commands.",
			"bash-output-after",
		} {
			if !tt.HasText(want) {
				t.Fatalf("expanded group missing %q; texts: %v", want, tt.Texts())
			}
		}

		// Click the middle "Thought for 4s" header: only k2 collapses while
		// k1 and both Bash tool rows + outputs stay open.
		if err := tt.Click("Thought for 4s"); err != nil {
			t.Fatalf("click middle thought header: %v; texts: %v", err, tt.Texts())
		}
		rfFrames(tt, 90)
		if tt.HasText("Middle long thought to collapse while comparing commands.") {
			t.Fatalf("middle thought body stayed visible after collapsing; texts: %v", tt.Texts())
		}
		for _, still := range []string{
			"Thought for 4s",
			"Thought for 7s",
			"First thought before checking git status.",
			"bash-output-before",
			"bash-output-after",
		} {
			if !tt.HasText(still) {
				t.Fatalf("collapsing middle thought hid %q; texts: %v", still, tt.Texts())
			}
		}
		// Only what was clicked is kept as chosen: k1 shows by default.
		_, k1 := ps.open["think:k1"]
		if k2, chosen := ps.open["think:k2"]; !ps.open["steps:k1"] || k1 || !chosen || k2 {
			t.Fatalf("unexpected open state after collapsing k2: %v", ps.open)
		}
		rfSave(t, tt, "herdr-steps-middle-thought-collapsed-dark")

		// Outer group collapse/re-expand preserves the per-thought collapsed state.
		if err := tt.Click(outerLabel); err != nil {
			t.Fatalf("collapse outer group: %v", err)
		}
		rfFrames(tt, 90)
		if tt.HasText("First thought before checking git status.") || tt.HasText("bash-output-before") {
			t.Fatalf("outer group did not collapse; texts: %v", tt.Texts())
		}
		if err := tt.Click(outerLabel); err != nil {
			t.Fatalf("re-expand outer group: %v", err)
		}
		rfFrames(tt, 90)
		if tt.HasText("Middle long thought to collapse while comparing commands.") {
			t.Fatalf("collapsed middle thought unexpectedly reopened with outer group; texts: %v", tt.Texts())
		}
		if !tt.HasText("First thought before checking git status.") || !tt.HasText("bash-output-before") || !tt.HasText("bash-output-after") {
			t.Fatalf("re-expanded outer group missing sibling content; texts: %v", tt.Texts())
		}

		// Click "Thought for 4s" again: middle thought body expands back.
		if err := tt.Click("Thought for 4s"); err != nil {
			t.Fatalf("re-expand middle thought: %v", err)
		}
		rfFrames(tt, 90)
		if !tt.HasText("Middle long thought to collapse while comparing commands.") {
			t.Fatalf("middle thought body did not re-expand; texts: %v", tt.Texts())
		}
	})

	t.Run("single_leading_thought_at_index_zero", func(t *testing.T) {
		items := []herdr.ChatItem{
			{ID: "u1", Kind: herdr.KindUser, Text: "Run checks", Time: t0},
			{ID: "k0", Kind: herdr.KindThinking, Text: "Long leading reasoning block before the command.", Time: t0.Add(5 * time.Second)},
			{ID: "t0", Kind: herdr.KindTool, Time: t0.Add(7 * time.Second), Tool: &herdr.ToolCall{
				ID: "c0", Name: "Bash", Summary: "go test ./...", Done: true,
				Input:  map[string]any{"command": "go test ./..."},
				Result: "single-thought-bash-output",
			}},
		}
		steps := items[1:]
		a := &App{}
		ps := &hdcPaneSt{
			open:      map[string]bool{"steps:k0": true, "tool:c0": true},
			sel:       &hdcSel{Pane: herdr.ChatPane{AgentStatus: "done"}},
			citeItems: items,
		}
		view := func(c *ui.Context) {
			p := theme.For(true)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
				a.hdcStepsGroup(c, p, ps, steps, true, 0)
			})
		}
		tt := ui.NewTester(view, 560, 360)
		tt.SetScale(2)
		tt.SetDark(true)
		rfFrames(tt, 30)

		// Even with thoughtCount == 1 and i == 0, the leading thought has a
		// clickable "Thought for 5s" header aligned with the tool icon.
		lbl, ok := tt.Find("Thought for 5s")
		if !ok {
			t.Fatalf("single leading thought missing Thought for 5s header; texts: %v", tt.Texts())
		}
		toolName, ok := tt.Find("Bash")
		if !ok {
			t.Fatalf("missing Bash tool row; texts: %v", tt.Texts())
		}
		toolIconX := toolName.X - (11.375 + 6.5)
		if math.Abs(float64(lbl.X-toolIconX)) > 0.5 {
			t.Fatalf("leading thought header X=%.2f != tool icon X=%.2f", lbl.X, toolIconX)
		}
		if !tt.HasText("Long leading reasoning block before the command.") || !tt.HasText("single-thought-bash-output") {
			t.Fatalf("missing leading thought body or tool output; texts: %v", tt.Texts())
		}

		// Click the leading thought's own header (by bounds, distinct from the
		// outer "Thought for 5s · Ran 1 command" header) to collapse only k0.
		tt.ClickAt(lbl.X+lbl.W/2, lbl.Y+lbl.H/2)
		rfFrames(tt, 90)
		if tt.HasText("Long leading reasoning block before the command.") {
			t.Fatalf("single leading thought did not collapse; texts: %v", tt.Texts())
		}
		if !tt.HasText("single-thought-bash-output") || !ps.open["steps:k0"] || ps.open["think:k0"] {
			t.Fatalf("collapsing leading thought affected outer group or Bash output; open=%v texts=%v", ps.open, tt.Texts())
		}

		// Click it again to re-expand k0.
		lbl, ok = tt.Find("Thought for 5s")
		if !ok {
			t.Fatalf("collapsed leading thought lost its header; texts: %v", tt.Texts())
		}
		tt.ClickAt(lbl.X+lbl.W/2, lbl.Y+lbl.H/2)
		rfFrames(tt, 90)
		if !tt.HasText("Long leading reasoning block before the command.") {
			t.Fatalf("single leading thought did not re-expand; texts: %v", tt.Texts())
		}
	})

	t.Run("live_thinking_inside_expanded_group", func(t *testing.T) {
		items := []herdr.ChatItem{
			{ID: "u1", Kind: herdr.KindUser, Text: "Investigate", Time: t0},
			{ID: "t1", Kind: herdr.KindTool, Time: t0.Add(2 * time.Second), Tool: &herdr.ToolCall{
				ID: "c1", Name: "Bash", Summary: "ls -la", Done: true,
				Input:  map[string]any{"command": "ls -la"},
				Result: "live-group-tool-output",
			}},
			{ID: "k-live", Kind: herdr.KindThinking, Text: "Streaming reasoning while inspecting command output.", Time: t0.Add(6 * time.Second)},
		}
		steps := items[1:]
		a := &App{}
		ps := &hdcPaneSt{
			open:      map[string]bool{"steps:t1": true, "tool:c1": true},
			sel:       &hdcSel{Pane: herdr.ChatPane{AgentStatus: "working"}},
			citeItems: items,
		}
		view := func(c *ui.Context) {
			p := theme.For(true)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
				a.hdcStepsGroup(c, p, ps, steps, false, 0)
			})
		}
		tt := ui.NewTester(view, 560, 360)
		tt.SetScale(2)
		tt.SetDark(true)
		rfFrames(tt, 30)

		// Both the outer live header and the inner live thinking header say
		// "Thinking"; click the inner (lower Y) one to fold only the thought.
		rects := tt.FindAll("Thinking")
		if len(rects) < 2 {
			t.Fatalf("expected outer and inner Thinking headers, got %d; texts: %v", len(rects), tt.Texts())
		}
		inner := rects[len(rects)-1]
		if !tt.HasText("Streaming reasoning while inspecting command output.") || !tt.HasText("live-group-tool-output") {
			t.Fatalf("missing live thought or tool output; texts: %v", tt.Texts())
		}
		tt.ClickAt(inner.X+inner.W/2, inner.Y+inner.H/2)
		rfFrames(tt, 90)
		if tt.HasText("Streaming reasoning while inspecting command output.") {
			t.Fatalf("live thinking inside expanded group did not collapse; texts: %v", tt.Texts())
		}
		if !tt.HasText("live-group-tool-output") || !ps.open["steps:t1"] || ps.open["think:k-live"] {
			t.Fatalf("collapsing live thinking affected outer group or tool output; open=%v texts=%v", ps.open, tt.Texts())
		}

		rects = tt.FindAll("Thinking")
		if len(rects) < 2 {
			t.Fatalf("collapsed live thinking lost its header; texts: %v", tt.Texts())
		}
		inner = rects[len(rects)-1]
		tt.ClickAt(inner.X+inner.W/2, inner.Y+inner.H/2)
		rfFrames(tt, 90)
		if !tt.HasText("Streaming reasoning while inspecting command output.") {
			t.Fatalf("live thinking inside expanded group did not re-expand; texts: %v", tt.Texts())
		}
	})
}

// An active working turn whose tools are all done between model steps (typical
// of omp's sequential tool calls) keeps a spinner and a live tail of the last
// few steps visible instead of collapsing the whole viewport into a static
// wrench summary line, and formats thought durations >= 60s as minutes+seconds.
func TestHdcStepsGroupOmpLiveTailAndFormatting(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)

	if got := hdcThoughtFor(618); got != "Thought for 10m 18s" {
		t.Fatalf("hdcThoughtFor(618) = %q, want %q", got, "Thought for 10m 18s")
	}
	if got := hdcThoughtFor(45); got != "Thought for 45s" {
		t.Fatalf("hdcThoughtFor(45) = %q, want %q", got, "Thought for 45s")
	}

	t0 := time.Date(2026, 12, 16, 7, 37, 37, 0, time.UTC)
	items := []herdr.ChatItem{
		{ID: "u1", Kind: herdr.KindUser, Text: "Inspect OMP GUI rendering", Time: t0},
		{ID: "t1", Kind: herdr.KindTool, Time: t0.Add(5 * time.Second), Tool: &herdr.ToolCall{ID: "c1", Name: "Read", Summary: "README.md", Done: true}},
		{ID: "t2", Kind: herdr.KindTool, Time: t0.Add(15 * time.Second), Tool: &herdr.ToolCall{ID: "c2", Name: "Grep", Summary: "hdcStepsGroup", Done: true}},
		{ID: "k1", Kind: herdr.KindThinking, Text: "Reviewing desktop live tail layout before editing.", Time: t0.Add(25 * time.Second)},
		{ID: "t3", Kind: herdr.KindTool, Time: t0.Add(30 * time.Second), Tool: &herdr.ToolCall{ID: "c3", Name: "Bash", Summary: "Run desktop herdr unit tests", Done: true, Input: map[string]any{"command": "go test ./internal/herdr/..."}}},
		{ID: "t4", Kind: herdr.KindTool, Time: t0.Add(40 * time.Second), Tool: &herdr.ToolCall{ID: "c4", Name: "eval", Summary: "Inspect session usage records", Done: true, Input: map[string]any{"language": "py", "code": "print(len(entries))"}}},
		{ID: "t5", Kind: herdr.KindTool, Time: t0.Add(50 * time.Second), Tool: &herdr.ToolCall{ID: "c5", Name: "Edit", Summary: "desktop-native/internal/app/hdc_items.go", Done: true}},
	}
	steps := items[1:]
	a := &App{}
	ps := &hdcPaneSt{
		open:      map[string]bool{},
		sel:       &hdcSel{Pane: herdr.ChatPane{Agent: "omp", AgentStatus: "working"}},
		citeItems: items,
	}
	settled := false
	for _, dark := range []bool{true, false} {
		ps.open = map[string]bool{}
		settled = false
		view := func(c *ui.Context) {
			p := theme.For(dark)
			c.SetTheme(p.UI())
			ui.Column(c).Fill().Padding(19.5).Background(p.Background).Children(func() {
				a.hdcStepsGroup(c, p, ps, steps, settled, 0)
			})
		}
		tt := ui.NewTester(view, 580, 260)
		tt.SetScale(2)
		tt.SetDark(dark)
		rfFrames(tt, 20)

		// Live tail shows the last 4 steps (k1 collapsed header, t3, t4, t5) and hides earlier t1/t2.
		for _, want := range []string{
			"Thought for 10s",
			"Run desktop herdr unit tests",
			"Inspect session usage records",
			"desktop-native/internal/app/hdc_items.go",
		} {
			if !tt.HasText(want) {
				t.Fatalf("dark=%v live tail missing %q; texts: %v", dark, want, tt.Texts())
			}
		}
		if tt.HasText("README.md") || tt.HasText("Reviewing desktop live tail layout before editing.") {
			t.Fatalf("dark=%v live tail should keep earlier steps and finished thought body collapsed; texts: %v", dark, tt.Texts())
		}
		// Live preview must not pollute expanded think:k1 state.
		if _, leaked := ps.open["think:k1"]; leaked {
			t.Fatalf("live tail polluted ps.open[think:k1]: %v", ps.open)
		}
		mode := "dark"
		if !dark {
			mode = "light"
		}
		rfSave(t, tt, "herdr-omp-live-tail-"+mode)

		// Once settled, the live tail folds cleanly into one summary line, and
		// expanding it shows k1's body open by default.
		settled = true
		ps.sel.Pane.AgentStatus = "done"
		rfFrames(tt, 20)
		if tt.HasText("Run desktop herdr unit tests") || tt.HasText("desktop-native/internal/app/hdc_items.go") {
			t.Fatalf("dark=%v settled group kept live tail visible; texts: %v", dark, tt.Texts())
		}
		settledLabel := "Thought for 10s · Ran 1 command, edited 1 file, read 1 file, searched once, Inspect session usage records"
		if err := tt.Click(settledLabel); err != nil {
			t.Fatalf("dark=%v click settled group: %v; texts: %v", dark, err, tt.Texts())
		}
		rfFrames(tt, 60)
		if !tt.HasText("Reviewing desktop live tail layout before editing.") || !tt.HasText("README.md") {
			t.Fatalf("dark=%v expanded settled group missing full content; texts: %v", dark, tt.Texts())
		}
		ps.sel.Pane.AgentStatus = "working"
	}
}
