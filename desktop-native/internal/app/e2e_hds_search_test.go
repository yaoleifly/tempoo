//go:build e2e

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// palE2ERows is the panel's rows as "heading/title".
func palE2ERows(a *App) []string {
	var out []string
	for _, g := range a.pal.groups {
		for _, r := range g.rows {
			if r.kind == palAgent {
				out = append(out, g.heading+"/"+r.agent.title)
			} else {
				out = append(out, g.heading+"/"+r.value)
			}
		}
	}
	return out
}

// TestE2EHdsSearch: on the herdr side the sidebar's search is the panel
// Alma's side has. It leads with the agents' chats, says so when nothing is
// found, opens the chat picked, and Esc closes it.
func TestE2EHdsSearch(t *testing.T) {
	hdcE2EOverlay = func(a *App, c *ui.Context, p *theme.Palette) { a.commandPalette(c, p) }
	t.Cleanup(func() { hdcE2EOverlay = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.until(t, "chat list", func() bool { return tt.HasText("review") })
	if !e.a.palHerdrSide() {
		t.Fatal("not on the herdr side")
	}

	e.a.openPalette()
	e.idle(600 * time.Millisecond)
	shot(t, tt, "hds-search-empty")
	if rows := palE2ERows(e.a); len(rows) == 0 || !strings.HasPrefix(rows[0], "Recent agent chats/") {
		t.Fatalf("the empty panel does not lead with recent agent chats: %v", rows)
	}

	tt.Type("revi")
	e.idle(900 * time.Millisecond)
	shot(t, tt, "hds-search-found")
	rows := palE2ERows(e.a)
	if len(rows) == 0 || !strings.HasPrefix(rows[0], "Agent chats/") {
		t.Fatalf("revi: %v", rows)
	}
	if e.a.pal.sel != e.a.pal.order[0] {
		t.Fatalf("selected %q, want the first row %q", e.a.pal.sel, e.a.pal.order[0])
	}

	tt.Type("zzz")
	e.idle(900 * time.Millisecond)
	shot(t, tt, "hds-search-none")
	if rows := palE2ERows(e.a); len(rows) != 0 || !tt.HasText(palT().noResults) {
		t.Fatalf("revizzz: %v, texts %v", rows, tt.Texts())
	}

	tt.Key(0, ui.KeyEscape)
	e.idle(300 * time.Millisecond)
	if e.a.pal.open {
		t.Fatal("Esc did not close the panel")
	}

	e.a.openPalette()
	e.idle(300 * time.Millisecond)
	tt.Type("revi")
	e.idle(400 * time.Millisecond)
	want := e.a.pal.rows[e.a.pal.sel].agent
	tt.Key(0, ui.KeyEnter)
	// The harness puts its own chat back on the next post.
	if route := herdr.PaneRoute(want.host, want.pane); e.a.pal.open || e.a.cvRoute() != route {
		t.Fatalf("Enter opened %q, want %q (open %v)", e.a.cvRoute(), route, e.a.pal.open)
	}
}
