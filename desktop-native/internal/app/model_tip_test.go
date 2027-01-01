package app

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The model field of a sub-agent cuts a long name off: hovered, it says
// the whole name, whose it is and its id (Discord: Blues).
func TestAgentModelFieldSaysItsModel(t *testing.T) {
	a := New()
	p := theme.Light()
	long := "Claude Opus 5.6 Thinking (1M context, priority tier)"
	st := &agState{modelsAsked: true, models: []chModelOpt{
		{value: "p1:claude-opus-5-6", label: long, modelID: "claude-opus-5-6", providerName: "Magpie · Claude group", reasoning: true},
		{value: "p2:claude-opus-5-6", label: long, modelID: "claude-opus-5-6", providerName: "Anthropic", reasoning: true},
	}}
	sel := agProfile{model: "p1:claude-opus-5-6"}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(160, 40, 40, 40).Width(520).Children(func() {
			a.agModelRows(c, p, st, sel, func(func(*agProfile)) {})
		})
	}, 600, 600)
	run := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	run(2)
	// The field is at the right end of its row.
	row, ok := tt.Find("Model")
	if !ok {
		t.Fatalf("no Model row in %q", tt.Texts())
	}
	x, y := float32(520-40-sgCardPadX-sTextW/2), row.Y+row.H/2
	if tt.HasText("Magpie · Claude group") {
		t.Fatalf("the provider shows before the hover: %q", tt.Texts())
	}
	tt.Move(x, y)
	run(40)
	for _, s := range []string{"Magpie · Claude group", "claude-opus-5-6"} {
		if !tt.HasText(s) {
			t.Errorf("no %q in the bubble: %q", s, tt.Texts())
		}
	}
	if f := os.Getenv("MODELTIP_SHOT"); f != "" {
		_ = os.WriteFile(f+"-tip.png", glPNG(t, tt.Image()), 0o644)
	}
	tt.ClickAt(x, y)
	run(40)
	if !tt.HasText("Anthropic") {
		t.Errorf("the list isn't open: %q", tt.Texts())
	}
	if f := os.Getenv("MODELTIP_SHOT"); f != "" {
		_ = os.WriteFile(f+"-list.png", glPNG(t, tt.Image()), 0o644)
	}

	// Following the conversation's model, there is nothing more to say.
	sel, st.pick = agProfile{}, chModelPick{}
	tt.Move(5, 5)
	run(40)
	tt.Move(x, y)
	run(40)
	if tt.HasText("claude-opus-5-6") {
		t.Errorf("a bubble for no model: %q", tt.Texts())
	}
}
