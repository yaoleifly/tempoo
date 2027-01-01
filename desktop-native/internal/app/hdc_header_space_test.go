package app

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A herdr header starts with the mark its project's rows wear in the
// sidebar: the logo, else the letter, and nothing for a project that isn't
// there any more or is another computer's.
func TestHdcHeaderProjectMark(t *testing.T) {
	origGOOS := gwmGOOS
	gwmGOOS = "darwin"
	defer func() { gwmGOOS = origGOOS }()

	space := func(id, label string) map[string]any {
		return map[string]any{"workspace_id": id, "label": label, "tab_count": 1}
	}
	tab := func(id, ws string) map[string]any {
		return map[string]any{"tab_id": id, "workspace_id": ws, "number": 1, "label": "claude"}
	}
	pane := func(id, ws, tab string) map[string]any {
		return map[string]any{"pane_id": id, "workspace_id": ws, "tab_id": tab, "agent": "claude", "agent_status": "idle"}
	}
	srv := hdsEmptyPageFake(t, true, map[string]any{
		"version":    "1",
		"workspaces": []any{space("w1", "logoed"), space("w2", "plain")},
		"tabs":       []any{tab("t1", "w1"), tab("t2", "w2")},
		"panes":      []any{pane("p1", "w1", "t1"), pane("p2", "w2", "t2")},
	})
	a := hdsEmptyPageApp(t, srv)
	a.post = func(fn func()) { fn() }
	a.cv.barStart = 22
	host := hdsEmptyWait(t, a, func(sel hdsSel) bool {
		return sel.Store != nil && sel.State.Live && sel.State.HerdrOnline && len(sel.State.Snapshot.Workspaces) == 2
	})
	h := a.hdsIconHostOf(host.Host.ID)
	h.off = true // the logos are set here, not asked for
	h.byWs = map[string]string{"w1": "data:image/png;base64," + base64.StdEncoding.EncodeToString(hdsAlmaPNG)}

	const winW, winH = 900, 120
	p := theme.Dark()
	backend := herdr.NewChatBackend(host.Host.ID, srv.URL)
	// name draws a header and gives where the project's name starts, and
	// whether anything is painted before it.
	name := func(label string, header func(c *ui.Context)) (x float32, painted bool) {
		t.Helper()
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(topBarH, 0, 0, 0).Children(func() { header(c) })
		}, winW, winH)
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q in the header: %q", label, tt.Texts())
		}
		// Only the mark's near half: a past chat's back arrow ends before it.
		painted, _ = hdcBoxHasInk(tt.Image(), winW, winH, ui.Rect{X: r.X - 12.5, Y: r.Y, W: 7, H: r.H}, p.Background)
		return r.X, painted
	}
	live := func(hostID, ws, label string) func(c *ui.Context) {
		sel := &hdcSel{HostID: hostID, HostName: "HQ", Backend: backend, Pane: herdr.ChatPane{ID: "p-" + ws, WorkspaceID: ws, WorkspaceLabel: label, Title: "Fix it"}}
		return func(c *ui.Context) {
			_, ps := a.hdcSync(sel)
			a.hdcHeader(c, p, sel, ps, a.hdcRestartOf(sel), false, "chat", nil, "/Users/me")
		}
	}
	lazy := func(ws, label string) func(c *ui.Context) {
		return func(c *ui.Context) {
			a.hdsLazyHeader(c, p, a.hdsSelected(), &hdsCreating{id: "p-lazy", agent: "claude"}, herdr.ChatPane{ID: "p-lazy", WorkspaceID: ws, WorkspaceLabel: label, Agent: "claude"})
		}
	}
	past := func(ws, label string) func(c *ui.Context) {
		pv := &hdsArchPreview{chat: herdr.ArchivedChat{ID: "a1", WorkspaceID: ws, Workspace: label, Title: "Old chat", Agent: "claude"}, ps: &hdcPaneSt{key: "local:a1"}}
		return func(c *ui.Context) { a.hdsArchivePreviewHeader(c, p, a.hdsSelected(), pv) }
	}

	if l := a.hdsWsLookOf(a.hdsSelected(), "w1"); l.img == nil {
		t.Fatalf("w1 has no logo: %+v", l)
	}
	id := host.Host.ID
	for _, k := range []struct {
		what         string
		with, letter func(c *ui.Context)
		gone         func(c *ui.Context)
	}{
		{"chat", live(id, "w1", "logoed"), live(id, "w2", "plain"), live(id, "w9", "gone")},
		{"new chat", lazy("w1", "logoed"), lazy("w2", "plain"), lazy("w9", "gone")},
		{"past chat", past("w1", "logoed"), past("w2", "plain"), past("w9", "gone")},
	} {
		bare, ink := name("gone", k.gone)
		if ink {
			t.Errorf("%s: a project that is gone has a mark", k.what)
		}
		for label, draw := range map[string]func(c *ui.Context){"logoed": k.with, "plain": k.letter} {
			x, ink := name(label, draw)
			if !ink {
				t.Errorf("%s: nothing painted before %q", k.what, label)
			}
			if d := x - bare; d < hdcHeaderSpaceW-1 || d > hdcHeaderSpaceW+1 {
				t.Errorf("%s: %q moved %.1f for its mark, want %.1f", k.what, label, d, float32(hdcHeaderSpaceW))
			}
		}
	}
	// A past chat whose space was opened again under a new id.
	if _, ink := name("plain", past("w7", "plain")); !ink {
		t.Error("a past chat's project, found by its name, has no mark")
	}
	if _, ink := name("logoed", live("elsewhere", "w1", "logoed")); ink {
		t.Error("the header wears another computer's project")
	}
}
