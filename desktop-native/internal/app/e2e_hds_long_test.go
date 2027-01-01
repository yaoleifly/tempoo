//go:build e2e

package app

// A long agents list (40 chats over four projects and three months):
// Needs you capped at three, the settled chats split by time, the queue
// pill once Needs you has scrolled away, the time × project scrubber clicked
// open, where a click on a cell lands, and a search that also matched what the
// chats said.

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsLongTitles: what each chat is about, newest first.
var hdsLongTitles = []string{
	"Fix the sidebar toggle", "Approve the schema migration", "Answer the release question", "Review the relay patch",
	"Port the store to Go", "Profile the cold start",
	"Write the release notes", "Bump the Android SDK",
	"Refactor the hosts list", "Tidy the composer menu", "Retry flaky uploads", "Draw the queue pill",
	"Look into flaky tests", "Move prefs to SQLite", "Audit the push tokens", "Speed up the thread list",
	"Trim the bundle", "Translate the onboarding", "Fix the dark-mode chips", "Rework the scrubber grid",
	"Split the settings page", "Cache the avatars", "Read-aloud voices", "Clean the e2e fixtures",
	"Add the Linux tray", "Window snapping on KDE", "Ship the docs search", "Rename the projects API",
	"Fix the pricing table", "Hero image for the blog", "Update the changelog page", "Redirect old docs links",
	"First pass at the Go server", "Migrate the relay keys", "Sketch the agents view", "Port the ledger tests",
	"Draft the 1.0 notes", "Bootstrap the website", "Set up the monorepo", "Pick a license",
}

// hdsLongAges: how long ago each chat last moved.
var hdsLongAges = func() []time.Duration {
	h := time.Hour
	d := 24 * h
	return []time.Duration{
		5 * time.Minute, 20 * time.Minute, 40 * time.Minute, 2 * h,
		3 * time.Minute, 9 * time.Minute,
		30 * time.Minute, 50 * time.Minute,
		h, 3 * h, 5 * h, 8 * h,
		d + 2*h, d + 5*h, d + 9*h, 2*d + h,
		2*d + 6*h, 3 * d, 3*d + 4*h, 4 * d,
		5 * d, 5*d + 3*h, 6 * d, 8 * d,
		11 * d, 14 * d, 17 * d, 22 * d,
		27 * d, 33 * d, 38 * d, 45 * d,
		52 * d, 60 * d, 68 * d, 75 * d,
		82 * d, 90 * d, 0, 0,
	}
}()

var hdsLongSpaces = []string{"w1", "w1", "w2", "w1", "w1", "w2", "w3", "w2", "w1", "w1", "w2", "w1", "w2", "w1", "w3", "w1",
	"w1", "w4", "w1", "w1", "w1", "w2", "w4", "w1", "w2", "w2", "w4", "w1", "w3", "w3", "w3", "w4",
	"w1", "w2", "w1", "w1", "w2", "w3", "w4", "w3"}

func hdsLongFixture(now time.Time, settled bool) map[string]any {
	ws := map[string]string{"w1": "alma", "w2": "herdr", "w3": "website", "w4": "docs"}
	var tabs, panes []any
	num := map[string]int{}
	for i, title := range hdsLongTitles {
		w := hdsLongSpaces[i]
		num[w]++
		tid, pid := fmt.Sprintf("t%d", i+1), fmt.Sprintf("p%d", i+1)
		status := "idle"
		switch {
		case i < 4:
			status = "blocked"
		case i < 6:
			status = "working"
		case i < 8:
			status = "working"
			if settled {
				status = "done"
			}
		}
		tabs = append(tabs, map[string]any{"tab_id": tid, "workspace_id": w, "number": num[w], "label": ""})
		pane := map[string]any{"pane_id": pid, "tab_id": tid, "workspace_id": w, "cwd": "/Users/me/code/" + ws[w], "agent": "claude",
			"agent_status": status, "terminal_title_stripped": title, "turn_title": "",
			"agent_session": map[string]any{"agent": "claude", "kind": "session", "value": "s-" + pid}}
		if age := hdsLongAges[i]; age > 0 {
			pane["last_active"] = now.Add(-age).Truncate(time.Minute).UnixMilli()
		}
		panes = append(panes, pane)
	}
	var spaces []any
	for _, w := range []string{"w1", "w2", "w3", "w4"} {
		spaces = append(spaces, map[string]any{"workspace_id": w, "label": ws[w], "tab_count": num[w]})
	}
	return map[string]any{"version": "1", "workspaces": spaces, "tabs": tabs, "panes": panes}
}

// hdsLongFake serves the long fixture, and /api/herdr/search finding
// "migration" in two chats whose names don't say it.
func hdsLongFake(t *testing.T, now time.Time) string {
	t.Helper()
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			js(w, map[string]any{"online": true})
		case strings.HasSuffix(r.URL.Path, "/mutes"):
			js(w, map[string]any{"workspaces": []any{}, "tabs": []any{}})
		case strings.HasSuffix(r.URL.Path, "/search"):
			var hits []any
			if q := strings.ToLower(r.URL.Query().Get("q")); strings.Contains("migration", q) && len(q) >= 2 {
				hits = []any{
					map[string]any{"pane": "p14", "snippet": "…the prefs table needs a migration before the move; I'll add one that copies the old JSON into SQLite and keeps it as a backup…"},
					map[string]any{"pane": "p33", "snippet": "…a migration path for the old Node server: the Go one reads the same SQLite file…"},
					map[string]any{"pane": "p2", "snippet": "…approve the schema migration for the threads table…"},
				}
			}
			js(w, map[string]any{"hits": hits})
		case strings.HasSuffix(r.URL.Path, "/rpc"):
			js(w, map[string]any{"result": map[string]any{}})
		default:
			js(w, map[string]any{})
		}
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		send := func(v any) {
			b, _ := json.Marshal(v)
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		send(map[string]any{"type": "herdr", "online": true})
		send(map[string]any{"type": "snapshot", "snapshot": hdsLongFixture(now, false)})
		go func() {
			time.Sleep(1200 * time.Millisecond)
			send(map[string]any{"type": "snapshot", "snapshot": hdsLongFixture(now, true)})
		}()
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestE2EHdsLong(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) { hdsLongE2E(t, dark, name) })
	}
}

func hdsLongE2E(t *testing.T, dark bool, scheme string) {
	now := time.Now()
	fake := hdsLongFake(t, now)
	a, p, tt := hdtE2E(t, 820, 680, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Width(280).FillHeight().Background(pal.Sidebar).Children(func() {
			a.hdsHeader(c, pal, sel)
			a.hdsNav(c, pal, sel)
		})
		ui.Box(c).Width(1).FillHeight().Background(pal.Border)
		ui.Box(c).Grow(1).FillHeight()
		a.commandPalette(c, pal)
	})
	tt.SetDark(dark)
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.hdsConnect(fake)
	for end := time.Now().Add(10 * time.Second); ; {
		hdtSettle(p, tt, 100*time.Millisecond)
		if a.hds.reg != nil {
			sel := a.hdsSelected()
			if pn := sel.State.Snapshot.FindPane("p7"); sel.State.Live && pn != nil && pn.AgentStatus == herdr.StatusDone {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("herdr never reached the second snapshot")
		}
	}
	hdtSettle(p, tt, 1200*time.Millisecond)
	away := func() { tt.Move(810, 670); hdtSettle(p, tt, 300*time.Millisecond) }
	away()
	has := func(s string) bool { return exact0(tt, s) }

	// Needs you shows three of four, and a row for the rest.
	shown := 0
	for _, s := range hdsLongTitles[:4] {
		if tt.HasText(s) {
			shown++
		}
	}
	if shown != 3 || !has("1 more") {
		t.Fatalf("Needs you not capped (%d shown): %q", shown, tt.Texts())
	}
	for _, s := range []string{"Today", "Yesterday", "Previous 7 days", "Earlier"} {
		if !has(s) {
			t.Fatalf("no %q section: %q", s, tt.Texts())
		}
	}
	// Earlier starts folded.
	if tt.HasText("Pick a license") {
		t.Fatalf("Earlier open: %q", tt.Texts())
	}
	if !a.hds.scrub.on {
		t.Fatal("no scrubber on a 30-chat settled list")
	}
	shot(t, tt, "hds-long-top-"+scheme)

	// Scrolled past Needs you, the queue pill shows.
	tt.Scroll(140, 400, 0, 500)
	hdtSettle(p, tt, 600*time.Millisecond)
	if !a.hds.trayGone {
		t.Fatalf("pill not shown at scroll %v", a.hds.navScroll.Y)
	}
	shot(t, tt, "hds-long-pill-"+scheme)

	// Click the scrubber, then point at the second column (the busiest
	// project), down in the months.
	hb := a.hds.scrub.handle
	if hb.W == 0 {
		t.Fatal("no scrubber handle")
	}
	hx, hy := hb.X+hb.W/2, hb.Y+hb.H/2
	tt.ClickAt(hx, hy)
	hdtSettle(p, tt, 500*time.Millisecond)
	if !a.hds.scrub.open || a.hds.scrub.row != -1 {
		t.Fatalf("clicked: open %v, row %d", a.hds.scrub.open, a.hds.scrub.row)
	}
	shot(t, tt, "hds-long-scrub-open-"+scheme)
	f := a.hds.scrub.frame
	tx := f.X + hdsScrubColX(1) + hdsScrubColW/2
	ty := f.Y + hdsScrubPad + hdsScrubHead(a.hds.scrub.grid) + a.hds.scrub.rowH*(float32(len(a.hds.scrub.grid.Rows))-1.5)
	for i := 1; i <= 8; i++ {
		k := float32(i) / 8
		tt.Move(hx+(tx-hx)*k, hy+(ty-hy)*k)
		hdtSettle(p, tt, 30*time.Millisecond)
	}
	hdtSettle(p, tt, 400*time.Millisecond)
	if !a.hds.scrub.open || a.hds.scrub.row < 0 || a.hds.scrub.col != 1 {
		t.Fatalf("scrubber not on a cell: open %v row %d col %d", a.hds.scrub.open, a.hds.scrub.row, a.hds.scrub.col)
	}
	g := a.hds.scrub.grid
	want := g.First[a.hds.scrub.row][a.hds.scrub.col]
	space := g.Cols[a.hds.scrub.col].Space
	shot(t, tt, "hds-long-scrub-"+scheme)
	tt.ClickAt(tx, ty)
	hdtSettle(p, tt, 1500*time.Millisecond)
	away()
	if got := a.hdsProject(herdr.LocalHostID); got != space {
		t.Fatalf("landed in project %q, want %q", got, space)
	}
	cv := hdsLongConv(a, want)
	if cv == "" || !tt.HasText(cv) {
		t.Fatalf("landed chat %q (%s) not in view: %q", cv, want, tt.Texts())
	}
	shot(t, tt, "hds-long-landed-"+scheme)

	// Inside one project the times are the only column: no header, and
	// the counts sit in the rows rather than in a bubble.
	if g := a.hds.scrub.grid; !a.hds.scrub.on || len(g.Cols) != 1 {
		t.Fatalf("one project's scrubber: on %v, %d columns", a.hds.scrub.on, len(g.Cols))
	}
	hb = a.hds.scrub.handle
	hx, hy = hb.X+hb.W/2, hb.Y+hb.H/2
	tt.ClickAt(hx, hy)
	hdtSettle(p, tt, 120*time.Millisecond)
	f = a.hds.scrub.frame
	tx, ty = f.X+40, f.Y+hdsScrubPad+a.hds.scrub.rowH*1.5
	for i := 1; i <= 6; i++ {
		k := float32(i) / 6
		tt.Move(hx+(tx-hx)*k, hy+(ty-hy)*k)
		hdtSettle(p, tt, 30*time.Millisecond)
	}
	hdtSettle(p, tt, 400*time.Millisecond)
	if !a.hds.scrub.open || a.hds.scrub.row < 0 || a.hds.scrub.col != 0 {
		t.Fatalf("one-column scrubber not on a row: open %v row %d col %d", a.hds.scrub.open, a.hds.scrub.row, a.hds.scrub.col)
	}
	shot(t, tt, "hds-long-scrub1-"+scheme)
	tt.ClickAt(tx, ty)
	hdtSettle(p, tt, 1200*time.Millisecond)
	away()

	// Back to all projects; search: "migration" by name, then by content.
	a.hdsSetProject(herdr.LocalHostID, "")
	a.openPalette()
	a.pal.query = "migration"
	tt.Frame()
	tt.Advance(palDebounce + 16*time.Millisecond) // the typing pause, on the window's clock
	p.until(t, "the computers' answer", 30*time.Second, tt, func() bool {
		return a.pal.agentAsk.q == "migration" && a.pal.agentAsk.left == 0
	})
	hdtSettle(p, tt, 200*time.Millisecond)
	away()
	// By name first; what was only said has the last group, its words shown.
	rows := strings.Join(palE2ERows(a), "\n")
	i, j, k := strings.Index(rows, "\nAgent chats/Approve the schema migration"), strings.Index(rows, "In agent chats/Move prefs to SQLite"), strings.Index(rows, "In agent chats/First pass at the Go server")
	if strings.HasPrefix(rows, "Agent chats/Approve") {
		i = 0
	}
	if i < 0 || j < i || k < i {
		t.Fatalf("migration found:\n%s", rows)
	}
	shot(t, tt, "hds-long-search-"+scheme)
}

// hdsLongConv is the title of the chat with row id id.
func hdsLongConv(a *App, id string) string {
	sel := a.hdsSelected()
	act := sel.Activity.State()
	for _, cv := range herdr.Conversations(sel.State.Snapshot, &act, "") {
		if cv.RowID() == id {
			return cv.Title
		}
	}
	return ""
}
