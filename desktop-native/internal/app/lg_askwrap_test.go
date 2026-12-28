package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A member's question whose options are sentences keeps them inside its
// card, wrapped, in a narrow column (Discord: 毛丁).
func TestLegionAskCardLongOptionsStayInside(t *testing.T) {
	a := New()
	defer a.cancel()
	p := theme.Light()
	long := []string{
		"按原分辨率 Actor 做 60 行的切片对比，与终版逐帧核对",
		"保留当前方案，独立复核，不开新实验",
		"先出协议 v1.2 变更草案再定",
	}
	short := []string{"Yes", "No"}
	if !lgAskLongOptions(api.LegionAsk{Options: long}) || lgAskLongOptions(api.LegionAsk{Options: short}) {
		t.Fatal("lgAskLongOptions: want long for sentences, short for Yes/No")
	}
	v := &api.LegionOpView{}
	q := api.LegionAsk{ID: "a1", From: "cleo", Text: "选哪个？", Options: long}
	const w = 240
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(w).Height(600).Background(p.Background).Children(func() {
			a.lgAskCard(c, p, v, &lgOpUI{choices: map[string]string{}, words: map[string]*string{}}, q)
		})
	}, 400, 600)
	tt.SetScale(2)
	tt.Frame()
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "lg-ask-long.png"), b.Bytes(), 0o644)
	}
	for _, o := range long {
		r, ok := tt.Find(o)
		if !ok {
			t.Fatalf("no option %q in %q", o, tt.Texts())
		}
		if r.X+r.W > w {
			t.Errorf("option %q ends at %.1f, past the %d-wide card", o, r.X+r.W, w)
		}
	}
	r, _ := tt.Find(long[0])
	if r.H < 30 {
		t.Errorf("the long option did not wrap: %+v", r)
	}
}
