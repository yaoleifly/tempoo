//go:build e2e

package app

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// fa2SupMD is the assistant reply both sides render (fa2-out/supmd).
const fa2SupMD = "## Adding a provider\n\nOpen **Settings → Providers** and click `Add`. Then:\n\n1. Pick a provider type\n2. Paste the API key\n\n- Keys stay on this device\n- Models load automatically\n\n> Tip: you can test the connection first.\n\n```bash\nalma providers list --json\n```\n\n---\n\nSee [the docs](https://alma.now) for more."

// TestE2EFa2NumStep: type="number" fields step as Chromium does: on the
// step grid with the field's step, clamped, and an empty field starts
// from 0 moved into range.
func TestE2EFa2NumStep(t *testing.T) {
	p := theme.Light()
	// NumberField step 10 (Network LLM timeouts), min 0, max 3600.
	var txt string
	val := math.NaN()
	tt := x2Tester(func(c *ui.Context) {
		ui.Column(c).Padding(20, 20).Background(p.Background).Grow(1).Children(func() {
			in := ui.TextInputBase(c.Key("n"), &txt).Width(160).Height(26)
			fa2NumberStep(in, 0, 3600, 10, false, func(n float64) { val = n })
		})
	}, 360, 200, false)
	tt.ClickAt(60, 33)
	x2Settle(tt)
	tt.Type("37")
	x2Settle(tt)
	tt.Key(0, ui.KeyUp)
	x2Settle(tt)
	if val != 40 || txt != "40" {
		t.Errorf("37 ArrowUp step 10: %v %q, want 40", val, txt)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	x2Settle(tt)
	if val != 20 {
		t.Errorf("ArrowDown twice: %v, want 20", val)
	}
	txt = "3600"
	x2Settle(tt)
	val = -1
	tt.Key(0, ui.KeyUp)
	x2Settle(tt)
	if val != -1 || txt != "3600" {
		t.Errorf("ArrowUp at max: %v %q, want no step", val, txt)
	}

	// g3 NumberField with an Activity Recorder step (snapshotDebounceMs 100).
	d := g3NumDraft{step: fa2ActivityStep["snapshotDebounceMs"]}
	av := 2048.0
	at := x2Tester(func(c *ui.Context) {
		ui.Column(c).Padding(20, 20).Background(p.Background).Grow(1).Children(func() {
			if v, ok := g3NumberInputStyled(c.Key("n"), p, &d, av, 0, 10000, true, false, func(e ui.Element) { e.Width(160) }); ok {
				av = v
			}
		})
	}, 360, 200, false)
	at.ClickAt(34, 36)
	x2Settle(at)
	at.Key(0, ui.KeyUp)
	x2Settle(at)
	if av != 2100 {
		t.Errorf("activity ArrowUp step 100 from 2048: %v, want 2100", av)
	}
	at.Key(0, ui.KeyDown)
	x2Settle(at)
	if av != 2000 {
		t.Errorf("activity ArrowDown: %v, want 2000", av)
	}
	shot(t, tt, "fa2-numstep")
}

// TestE2EFa2ProvNumbers: the model options dialog's token and price
// inputs take only number text and step (step 1; min 0 step any).
func TestE2EFa2ProvNumbers(t *testing.T) {
	p := theme.Light()
	a := New()
	d := &provOptsDlg{open: true, caps: map[string]any{}, auto: map[string]any{}, priceText: map[string]string{}}
	tt := x2Tester(func(c *ui.Context) {
		ui.Column(c).Padding(20, 20).Background(p.Background).Width(560).Children(func() {
			a.provOptsCaps(c, p, d)
		})
	}, 600, 520, false)
	field := func(label string) (float32, float32) {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q; texts: %v", label, tt.Texts())
		}
		return r.X + 20, r.Y + r.H + 3.25 + 13
	}
	x, y := field("Context window")
	tt.ClickAt(x, y)
	x2Settle(tt)
	tt.Type("12ab8k")
	x2Settle(tt)
	if d.ctxText != "128" || d.caps["contextWindow"] != float64(128) {
		t.Errorf("typed 12ab8k: %q %v, want 128", d.ctxText, d.caps["contextWindow"])
	}
	tt.Key(0, ui.KeyUp)
	x2Settle(tt)
	if d.ctxText != "129" || d.caps["contextWindow"] != float64(129) {
		t.Errorf("ArrowUp: %q %v, want 129", d.ctxText, d.caps["contextWindow"])
	}
	x, y = field("Input")
	tt.ClickAt(x, y)
	x2Settle(tt)
	tt.Key(0, ui.KeyDown)
	x2Settle(tt)
	// Chromium: an empty field starts at 0, already the min.
	if pr := provMap(d.caps["pricing"]); pr["input"] != float64(0) || d.priceText["input"] != "0" {
		t.Errorf("empty price ArrowDown at min 0: %v %q, want 0", d.caps["pricing"], d.priceText["input"])
	}
	tt.Type(".5")
	x2Settle(tt)
	tt.Key(0, ui.KeyUp)
	x2Settle(tt)
	if pr := provMap(d.caps["pricing"]); pr["input"] != 1.5 {
		t.Errorf("price 0.5 ArrowUp (step any): %v, want 1.5", d.caps["pricing"])
	}
	shot(t, tt, "fa2-prov-numbers")
}

// TestE2EFa2SupportMd: the support dialog's markdown is the .support-md
// look (flat headings, light code, no syntax colours) in both themes.
func TestE2EFa2SupportMd(t *testing.T) {
	h := w7Start(t, false)
	for _, mode := range []string{"light", "dark"} {
		h.theme(mode)
		h.tab("about")
		st := pageState[aboutPage](&h.a.sw, "about")
		if !st.supportOpen {
			if err := h.tt.Click("Start a chat"); err != nil {
				t.Fatalf("support: %v", err)
			}
		}
		h.settle(1500 * time.Millisecond)
		st.sup.items = []supItem{{role: "user", text: "How do I add a provider?"}, {role: "assistant", text: fa2SupMD}}
		st.sup.input = ""
		h.settle(800 * time.Millisecond)
		h.tt.Move(1, 1)
		h.settle(300 * time.Millisecond)
		if !h.tt.HasText("Adding a provider") {
			t.Errorf("%s: heading not rendered", mode)
		}
		if h.tt.HasText("```") {
			t.Errorf("%s: fence shown raw", mode)
		}
		name := "fa2-sup-md"
		if mode == "dark" {
			name = "dark-" + name
		}
		shot(t, h.tt, name)
	}
}
