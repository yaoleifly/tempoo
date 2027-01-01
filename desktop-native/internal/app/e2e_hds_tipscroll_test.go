//go:build e2e

package app

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// TestE2EHdsTipScroll: the sidebar scrolls while the pointer rests on a
// row's title and the row's tip (its folder) shows.
func TestE2EHdsTipScroll(t *testing.T) {
	hdcE2ESnapshot = func(string) string {
		type pane struct {
			PaneID    string         `json:"pane_id"`
			Workspace string         `json:"workspace_id"`
			Tab       string         `json:"tab_id"`
			Cwd       string         `json:"cwd"`
			Agent     string         `json:"agent"`
			Title     string         `json:"terminal_title_stripped"`
			Turn      string         `json:"turn_title,omitempty"`
			Status    string         `json:"agent_status"`
			Session   map[string]any `json:"agent_session"`
		}
		var tabs []map[string]any
		var panes []pane
		for i := 1; i <= 40; i++ {
			tabs = append(tabs, map[string]any{"tab_id": fmt.Sprintf("t%d", i), "workspace_id": "w1", "number": i, "label": fmt.Sprintf("Conversation number %d", i), "agent_status": "idle"})
			p := pane{PaneID: fmt.Sprintf("p%d", i), Workspace: "w1", Tab: fmt.Sprintf("t%d", i), Cwd: "/Users/me/workspace/projects/alma", Agent: "claude",
				Title: "claude", Status: "idle", Session: map[string]any{"agent": "claude", "kind": "id", "value": fmt.Sprintf("s%d", i)}}
			if i%2 == 0 {
				p.Turn = fmt.Sprintf("A second line for row %d", i)
			}
			panes = append(panes, p)
		}
		b, _ := json.Marshal(map[string]any{"version": "0.5.0", "workspaces": []map[string]any{{"workspace_id": "w1", "label": "alma", "tab_count": 40}}, "tabs": tabs, "panes": panes})
		return string(b)
	}
	t.Cleanup(func() { hdcE2ESnapshot = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.until(t, "rows", func() bool { return tt.HasText("Conversation number 12") })
	// Down a way first, so there is room to come back up.
	for i := 0; i < 30; i++ {
		tt.Scroll(150, 600, 0, 12)
		e.idle(16 * time.Millisecond)
	}
	e.idle(1500 * time.Millisecond)
	r := e.find(t, "Conversation number 24")
	x, y := r.X+20, r.Y+r.H/2
	tt.Move(x, y)
	e.idle(1500 * time.Millisecond)
	shot(t, tt, "tipscroll-hover")
	if !tt.HasText("A second line for row 24 · ~/workspace/projects/alma") {
		t.Fatalf("the row's tip didn't show; texts: %v", tt.Texts())
	}
	// Back up: the row comes down under the pointer, and its tip above it
	// with it.
	y0 := e.a.hds.navScroll.Y
	for i := 0; i < 40; i++ {
		tt.Scroll(x, y, 0, -6)
		e.idle(16 * time.Millisecond)
	}
	e.idle(300 * time.Millisecond)
	shot(t, tt, "tipscroll-after")
	t.Logf("Y %v -> %v", y0, e.a.hds.navScroll.Y)
	if y0-e.a.hds.navScroll.Y < 200 {
		t.Fatalf("the sidebar stopped scrolling up under the row's tip (Y %v -> %v)", y0, e.a.hds.navScroll.Y)
	}
}
