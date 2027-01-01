package app

import (
	"bytes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A sidebar widened to its widest leaves the composer narrow: its toolbar
// gives up the model's label, then the tools' room, but the context gauge
// stays whole beside the model button, neither under nor over it
// (Discord: WSFcloud). $ALMA_CMP_SHOTS keeps the screenshots.
func TestComposerToolbarNarrowKeepsGauge(t *testing.T) {
	dir := os.Getenv("ALMA_CMP_SHOTS")
	for _, w := range []int{1180, 1100, 1040, 1000, 960, 920, 880} {
		a, tt := narrowApp(t, w, false)
		a.sb.width, a.sb.widthSaved = 480, 480
		a.ctxUsage["t1"] = &api.ContextUsage{UsagePercent: 81, TotalTokens: 103700, ContextWindow: 128000}
		a.ctxKey = "t1|" + a.pickModel()
		// The thread works in a worktree: its branch names the project chip.
		wsID := "wt1"
		a.states["t1"].data.WorkspaceID = &wsID
		ws := a.cmpWs()
		ws.at = time.Now()
		ws.list = []api.CmpWorkspace{{ID: wsID, Name: "alma", Path: "/Users/me/.cache/wt/fix-composer-toolbar-gauge", IsWorktree: true}}
		narrowSettle(tt)
		if dir != "" {
			var buf bytes.Buffer
			if err := png.Encode(&buf, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("toolbar-%d.png", w)), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		send := narrowFind(t, tt, "Send message")
		btn := narrowFind(t, tt, "Model: "+narrowModel)
		pct := narrowFind(t, tt, "81%") // the percent shows from 70% (F1)
		t.Logf("w %d: send %+v model %+v gauge %+v", w, send, btn, pct)
		if pct.X < btn.X+btn.W-0.5 {
			t.Errorf("w %d: the gauge %+v overlaps the model button %+v", w, pct, btn)
		}
		if pct.X+pct.W > send.X {
			t.Errorf("w %d: the gauge %+v runs into the buttons on the right (Send %+v)", w, pct, send)
		}
		if btn.W < 29 {
			t.Errorf("w %d: the model button %+v lost its logo", w, btn)
		}
		if lbl, ok := tt.Find(narrowModel); ok && lbl.X+lbl.W > btn.X+btn.W+0.5 {
			t.Errorf("w %d: the model's label %+v runs past its button %+v", w, lbl, btn)
		}
	}
}
