//go:build e2e

package app

import (
	"strings"
	"testing"
	"time"
)

// TestE2EHdcPRAlign: a row's #N sits on its title's line, whatever the
// row's accessory (a dot, the spinner, the time) and whether it is the
// open one; a merged PR's badge is the quiet lavender.
func TestE2EHdcPRAlign(t *testing.T) {
	old := hdcFakePRs
	hdcFakePRs = strings.Replace(old, `"number":808`, `"number":477`, 1)
	hdcFakePRs = strings.Replace(hdcFakePRs, `"state":"OPEN","draft":false,"branch":"settings"`, `"state":"MERGED","draft":false,"branch":"settings"`, 1)
	// A second line under each title: the rows whose badge slipped.
	hdcE2ESnapshot = func(s string) string {
		return strings.ReplaceAll(s, `"agent_status"`, `"turn_title":"Why are all of these 477","agent_status"`)
	}
	t.Cleanup(func() { hdcFakePRs, hdcE2ESnapshot = old, nil })
	for _, dark := range []bool{false, true} {
		e := hdcE2ESetup(t, dark)
		tt := e.tt
		e.until(t, "PRs", func() bool { return e.a.hdcHasPRs() })
		for _, cur := range []string{"p1", "p2"} {
			e.cur = cur
			tt.Frame()
			e.idle(900 * time.Millisecond)
			name := map[bool]string{false: "light", true: "dark"}[dark]
			for n, row := range map[string]string{"#812": "claude", "#477": "review"} {
				e.overRow(t, row)
				shot(t, tt, "pr-align-"+name+"-"+cur+"-"+row)
				b := e.find(t, n)
				var title *struct{ y, h float32 }
				for _, s := range []string{"claude", "review"} {
					for _, r := range tt.FindAll(s) {
						if r.X > b.X || r.X > 266 {
							continue
						}
						if r.Y+r.H < b.Y-6 || r.Y > b.Y+b.H {
							continue
						}
						if title == nil || r.H < title.h { // the text, not the row labelled with it
							title = &struct{ y, h float32 }{r.Y, r.H}
						}
					}
				}
				if title == nil {
					t.Fatalf("%s: no title beside it", n)
				}
				d := (b.Y + b.H/2) - (title.y + title.h/2)
				t.Logf("%s on %s (%s): badge mid %.2f, title mid %.2f", n, cur, name, b.Y+b.H/2, title.y+title.h/2)
				if d > 1 || d < -1 {
					t.Errorf("%s on %s (%s): badge is %.2f off its title's line", n, cur, name, d)
				}
			}
		}
		e.a.Close()
	}
}
