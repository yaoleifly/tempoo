package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestSbProjBuildIncrementalMatchesFull(t *testing.T) {
	makeApp := func() *App {
		a, _ := liveApp()
		a.sbInit()
		ws := make([]api.Workspace, 6)
		for i := range ws {
			ws[i] = api.Workspace{ID: fmt.Sprintf("ws-%d", i), Name: fmt.Sprintf("Proj %d", i), Path: fmt.Sprintf("/tmp/p%d", i)}
		}
		a.sb.workspaces = ws
		a.sb.wsAsked = true
		a.sb.projCollapsed["ws-1"] = true // collapsed group
		a.sb.projRevealed["ws-2"] = true  // expanded group
		now := time.Now().UTC()
		threads := make([]api.Thread, 0, 90)
		for g := range ws {
			for j := 0; j < 15; j++ {
				id := fmt.Sprintf("t-%d-%02d", g, j)
				wsID := ws[g].ID
				threads = append(threads, api.Thread{
					ID:          id,
					Title:       "Chat " + id,
					WorkspaceID: &wsID,
					UpdatedAt:   now.Add(-time.Duration(j) * time.Minute).Format(time.RFC3339),
				})
			}
		}
		a.threads = threads
		a.sbTouch()
		return a
	}

	inc := makeApp()
	full := makeApp()

	// Switch across folded (ws-0), collapsed (ws-1), expanded (ws-2), folded tail (ws-3).
	seq := []string{"t-0-00", "t-0-12", "t-1-10", "t-2-14", "t-3-11", "t-2-03", "t-1-00", ""}
	for _, cur := range seq {
		inc.current = cur
		inc.sbProjBuild()

		full.current = cur
		full.sb.projHasBase = false
		full.sb.projItems = nil
		full.sbProjBuild()

		if len(inc.sb.projItems) != len(full.sb.projItems) {
			t.Fatalf("cur=%q: item len got %d, want %d", cur, len(inc.sb.projItems), len(full.sb.projItems))
		}
		for i := range full.sb.projItems {
			g, w := inc.sb.projItems[i], full.sb.projItems[i]
			if g.key != w.key || g.kind != w.kind || g.g != w.g || g.ti != w.ti || g.hidden != w.hidden || g.last != w.last {
				t.Fatalf("cur=%q item[%d] mismatch:\n got=%+v\nwant=%+v", cur, i, g, w)
			}
		}
	}
}
