//go:build e2e

package app

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func hdsManyWorkspacesSnapshot(s string) string {
	var snap map[string]any
	if err := json.Unmarshal([]byte(s), &snap); err != nil {
		panic(err)
	}
	wss, _ := snap["workspaces"].([]any)
	tabs, _ := snap["tabs"].([]any)
	panes, _ := snap["panes"].([]any)
	for i := 1; i <= 15; i++ {
		ws := fmt.Sprintf("wm%02d", i)
		tab := fmt.Sprintf("tm%02d", i)
		pane := fmt.Sprintf("pm%02d", i)
		label := fmt.Sprintf("proj-%02d", i)
		status := "idle"
		if i == 14 {
			status = "blocked" // hidden beyond the 10-chip fold
		} else if i == 3 {
			status = "working"
		}
		wss = append(wss, map[string]any{"workspace_id": ws, "label": label, "tab_count": 1, "folder": "/Users/me/work/" + label})
		tabs = append(tabs, map[string]any{"tab_id": tab, "workspace_id": ws, "number": 1, "label": "claude", "agent_status": status})
		panes = append(panes, map[string]any{
			"pane_id": pane, "workspace_id": ws, "tab_id": tab, "cwd": "/Users/me/work/" + label,
			"agent": "claude", "agent_status": status, "terminal_title_stripped": "Task " + label,
			"agent_session": map[string]any{"agent": "claude", "kind": "session", "value": "s-" + pane},
		})
	}
	snap["workspaces"], snap["tabs"], snap["panes"] = wss, tabs, panes
	b, _ := json.Marshal(snap)
	return string(b)
}

func testE2EHdsManyWorkspacesFoldAndDropdown(t *testing.T, dark bool) {
	scheme := "light"
	if dark {
		scheme = "dark"
	}
	hdcE2ESnapshot = hdsManyWorkspacesSnapshot
	t.Cleanup(func() { hdcE2ESnapshot = nil })
	e := hdcE2ESetup(t, dark)
	tt := e.tt
	a := e.a
	tt.Frame()
	e.until(t, "many workspaces loaded", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && len(sel.State.Snapshot.Workspaces) >= 16
	})
	e.idle(300 * time.Millisecond)

	// 1. Chips fold cleanly at hdsWsChipsFolded (9) instead of filling the sidebar.
	a.post(func() { a.hdsSetWsStyle(hdsWsChips) })
	e.idle(600 * time.Millisecond)
	if !tt.HasText("+8") {
		t.Fatalf("expected +8 overflow chip for 17 entries (All + 16 spaces): %q", tt.Texts())
	}
	if a.hds.barBottom > 220 {
		t.Fatalf("folded chips bar too tall: barBottom=%.1f", a.hds.barBottom)
	}
	shot(t, tt, "hds-many-chips-folded-"+scheme)

	// 2. Clicking the overflow chip opens the searchable workspace picker; typing + Enter picks a hidden space.
	if err := tt.Click("8 more"); err != nil {
		t.Fatal(err)
	}
	e.idle(250 * time.Millisecond)
	if !a.hds.wsDropMenu {
		t.Fatal("overflow workspace menu did not open")
	}
	shot(t, tt, "hds-many-chips-overflow-open-"+scheme)
	if !tt.HasText("Switch to dropdown") {
		t.Fatalf("expected 'Switch to dropdown' option in overflow menu: %q", tt.Texts())
	}
	// First Escape clears filter text without closing; typing again and Enter selects the workspace.
	tt.Type("zzz")
	e.idle(100 * time.Millisecond)
	if !tt.HasText("No matching workspaces") {
		t.Fatalf("expected empty search state: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	e.idle(100 * time.Millisecond)
	if !a.hds.wsDropMenu || a.hds.wsDropQ != "" {
		t.Fatalf("first Escape should clear query and keep menu open: open=%v q=%q", a.hds.wsDropMenu, a.hds.wsDropQ)
	}
	tt.Type("proj-14")
	e.idle(100 * time.Millisecond)
	if !tt.HasText("proj-14") {
		t.Fatalf("filtered menu missing proj-14: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	e.idle(250 * time.Millisecond)
	sel := a.hdsSelected()
	if got := a.hdsProject(sel.Host.ID); got != "wm14" {
		t.Fatalf("selected project = %q, want wm14", got)
	}
	if a.hds.wsDropMenu {
		t.Fatal("overflow workspace menu did not close after Enter")
	}
	// Picked hidden workspace is promoted into the visible chips strip.
	if !tt.HasText("proj-14") {
		t.Fatalf("selected hidden workspace proj-14 not visible in folded chips: %q", tt.Texts())
	}

	// 3. One-click switch to Dropdown style from the overflow menu.
	if err := tt.Click("8 more"); err != nil {
		t.Fatal(err)
	}
	e.idle(250 * time.Millisecond)
	if err := tt.Click("Switch to dropdown"); err != nil {
		t.Fatal(err)
	}
	e.idle(250 * time.Millisecond)
	if a.hds.wsStyle != hdsWsDropdown {
		t.Fatalf("wsStyle = %q, want %q", a.hds.wsStyle, hdsWsDropdown)
	}
	var saved string
	artPrefGet(hdsWsStylePref, &saved)
	if saved != hdsWsDropdown {
		t.Fatalf("saved wsStyle = %q, want %q", saved, hdsWsDropdown)
	}
	if a.hds.barBottom > 120 {
		t.Fatalf("dropdown workspace bar too tall: barBottom=%.1f", a.hds.barBottom)
	}
	shot(t, tt, "hds-many-dropdown-closed-"+scheme)

	// 4. Dropdown trigger opens searchable popover; picking All resets filter to all workspaces.
	if err := tt.Click("proj-14"); err != nil {
		t.Fatal(err)
	}
	e.idle(250 * time.Millisecond)
	if !a.hds.wsDropMenu {
		t.Fatal("dropdown popover did not open")
	}
	shot(t, tt, "hds-many-dropdown-open-"+scheme)
	tt.Type("all")
	e.idle(100 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	e.idle(250 * time.Millisecond)
	if got := a.hdsProject(sel.Host.ID); got != "" {
		t.Fatalf("selected project after picking All = %q, want empty", got)
	}
	if !tt.HasText("All workspaces") {
		t.Fatalf("dropdown trigger did not return to All workspaces: %q", tt.Texts())
	}

	// 5. The filter icon's menu goes back to Chips.
	hdsTestGroupMenu(t, tt, func() { e.idle(400 * time.Millisecond) })
	if !tt.HasText("Workspace style") || !tt.HasText("Dropdown") {
		t.Fatalf("no Workspace style / Dropdown in the menu: %q", tt.Texts())
	}
	if err := tt.Click("Chips"); err != nil {
		t.Fatal(err)
	}
	e.idle(250 * time.Millisecond)
	if a.hds.wsStyle != hdsWsChips {
		t.Fatalf("wsStyle after picking Chips = %q, want %q", a.hds.wsStyle, hdsWsChips)
	}
}

func TestE2EHdsManyWorkspacesFoldAndDropdownLight(t *testing.T) {
	testE2EHdsManyWorkspacesFoldAndDropdown(t, false)
}

func TestE2EHdsManyWorkspacesFoldAndDropdownDark(t *testing.T) {
	testE2EHdsManyWorkspacesFoldAndDropdown(t, true)
}
