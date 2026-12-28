package app

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestHdsMigrateShown(t *testing.T) {
	for _, c := range []struct {
		m      herdr.Migration
		closed bool
		want   bool
	}{
		{herdr.Migration{}, false, false},
		{herdr.Migration{Known: true, Legacy: 3, Core: "unsupported"}, false, false},
		{herdr.Migration{Known: true, Legacy: 3, Core: "missing"}, false, true},
		{herdr.Migration{Known: true, Legacy: 3, Core: "running"}, true, false},
		{herdr.Migration{Known: true, Core: "running"}, false, false},
		{herdr.Migration{Known: true, Core: "running", Started: true, Running: true}, true, false},
		{herdr.Migration{Known: true, Legacy: 4, Core: "running", Auto: true}, false, true},
		{herdr.Migration{Known: true, Core: "running", Started: true, Finished: true}, false, true},
		{herdr.Migration{Known: true, Legacy: 3, Core: "running", Stay: true}, false, false},
		{herdr.Migration{Known: true, Core: "running", OnCore: 3}, false, false},
		{herdr.Migration{Known: true, Core: "running", OnCore: 3, Stay: true, Back: herdr.MoveBack{Started: true, Running: true}}, false, true},
		{herdr.Migration{Known: true, Legacy: 3, Core: "running", Stay: true, Back: herdr.MoveBack{Started: true, Finished: true}}, false, true},
		{herdr.Migration{Known: true, Legacy: 3, Core: "running", Stay: true, Back: herdr.MoveBack{Started: true, Finished: true}}, true, false},
	} {
		if got := hdsMigrateShown(c.m, c.closed); got != c.want {
			t.Errorf("%+v closed=%v: %v", c.m, c.closed, got)
		}
	}
}

// TestHdsMigrateShot renders the note before, while and after a move
// into $HDS_SHOTS (skipped without it).
func TestHdsMigrateShot(t *testing.T) {
	dir := os.Getenv("HDS_SHOTS")
	if dir == "" {
		t.Skip("HDS_SHOTS unset")
	}
	states := map[string]herdr.Migration{
		"prompt": {Known: true, Legacy: 12, Core: "running"},
		"moving": {Known: true, Legacy: 7, Core: "running", Started: true, Running: true, Total: 12, Done: 5, Current: "Fix the dock terminal"},
		"done": {Known: true, Legacy: 2, Core: "running", Started: true, Finished: true, Total: 12, Done: 12, Moved: 10, Skipped: []herdr.MigrateSkipped{
			{PaneID: "w1:p3", Title: "Port the server to Go", Reason: "busy"},
			{PaneID: "w1:p9", Title: "pnpm dev", Reason: "running"},
		}},
		"waiting": {Known: true, Legacy: 5, Core: "running", Started: true, Finished: true, Auto: true, Total: 8, Done: 8, Moved: 3},
		"stuck": {Known: true, Legacy: 1, Core: "running", Started: true, Finished: true, Auto: true, Stuck: []herdr.MigrateSkipped{
			{PaneID: "w1:p1", Title: "agy chat", Reason: "unsupported"},
		}},
		"all": {Known: true, Core: "running", Started: true, Finished: true, Auto: true, Total: 1, Done: 1, Moved: 1},
	}
	for _, dark := range []bool{false, true} {
		p, mode := theme.Light(), "light"
		if dark {
			p, mode = theme.Dark(), "dark"
		}
		for name, m := range states {
			a := &App{ctx: context.Background()}
			a.hds.migrateClosed = map[string]bool{"h1": false}
			sel := hdsSel{Store: &herdr.Store{}, Host: &herdr.Host{ID: "h1", Label: "hq"}, State: herdr.State{Migration: m}}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).FillWidth().FillHeight().Padding(8).Background(p.Background).Children(func() {
					a.hdsMigrateNote(c, p, sel)
				})
			}, 280, 220)
			for i := 0; i < 30; i++ {
				tt.Frame()
			}
			var buf bytes.Buffer
			_ = png.Encode(&buf, tt.Image())
			_ = os.WriteFile(dir+"/migrate-"+mode+"-"+name+".png", buf.Bytes(), 0o644)
		}
	}
}

// TestHdsMigrateTitle: once asked, the note says how many will still move
// by themselves, then which can't, then that every chat is there.
func TestHdsMigrateTitle(t *testing.T) {
	cases := []struct {
		m    herdr.Migration
		want int
	}{
		{herdr.Migration{Auto: true, Legacy: 5}, 5},
		{herdr.Migration{Auto: true, Legacy: 5, Stuck: []herdr.MigrateSkipped{{PaneID: "a"}, {PaneID: "b"}}}, 3},
		{herdr.Migration{Auto: true, Legacy: 1, Stuck: []herdr.MigrateSkipped{{PaneID: "a"}}}, 0},
		{herdr.Migration{Legacy: 5}, 0},
	}
	for _, c := range cases {
		if got := c.m.Waiting(); got != c.want {
			t.Errorf("%+v: waiting %d, want %d", c.m, got, c.want)
		}
	}
}

// A chat that stayed is named with its workspace, so the user can find it.
func TestHdsMigrateLineText(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "wP", Label: "hunch"}},
		Panes:      []herdr.Pane{{ID: "wP:p1", WorkspaceID: "wP"}},
	}
	sk := herdr.MigrateSkipped{PaneID: "wP:p1", Title: "User says hi", Reason: "unsupported"}
	if got := hdsMigrateLineText(snap, sk); got != "hunch · User says hi · can't reopen its session" {
		t.Fatalf("line = %q", got)
	}
	sk.PaneID = "gone"
	if got := hdsMigrateLineText(snap, sk); got != "User says hi · can't reopen its session" {
		t.Fatalf("line without its pane = %q", got)
	}
}
