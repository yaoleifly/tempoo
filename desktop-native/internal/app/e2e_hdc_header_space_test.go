//go:build e2e

package app

// The chat's header wears its project's mark before the name, as the rows
// beside it do: the logo, or the letter.

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestE2EHdcHeaderProjectMark(t *testing.T) {
	for _, dark := range []bool{true, false} {
		scheme := map[bool]string{false: "light", true: "dark"}[dark]
		png := func(b []byte) string { return `"data:image/png;base64,` + base64.StdEncoding.EncodeToString(b) + `"` }
		hdcE2ERealSel = true
		hdcE2ESnapshot = hdsWsStyleSnapshot
		hdcFakeWsIcons = `{"icons":{"w1":` + png(hdsAlmaPNG) + `,"w2":` + png(hdsHerdrPNG) + `},"custom":[]}`
		t.Cleanup(func() { hdcE2ERealSel, hdcE2ESnapshot, hdcFakeWsIcons = false, nil, "" })
		e := hdcE2ESetup(t, dark)
		e.a.hdsSetProject("local", "")
		e.until(t, "the logos", func() bool {
			h := e.a.hds.wsIcons["local"]
			return h != nil && len(h.byWs) == 2
		})
		e.tt.Move(640, 5)
		for _, k := range []struct{ pane, ws, what string }{{"p1", "w1", "logo"}, {"p12", "w4", "letter"}} {
			e.cur = k.pane
			e.idle(800 * time.Millisecond)
			l := e.a.hdsWsLookOf(e.a.hdsSelected(), k.ws)
			if (l.img != nil) != (k.what == "logo") || l.letter == "" {
				t.Fatalf("%s stands for %+v, want its %s", k.ws, l, k.what)
			}
			shot(t, e.tt, "hdc-header-space-"+k.what+"-"+scheme)
		}
	}
}
