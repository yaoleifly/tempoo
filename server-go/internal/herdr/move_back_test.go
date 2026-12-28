package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// backRig is migRig over a golden case that moves a Herdr Core chat back
// into the herdr TUI, its data dir for the two marker files.
func backRig(t *testing.T) (r *migRig, o MigrationOptions, stay, auto string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/migrate-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, cv := range asList(ccGet(doc, "cases")) {
		c := objOf(cv)
		if c.Val("name") == "a Herdr Core chat moves back into the herdr TUI" {
			r = &migRig{snaps: asList(c.Val("snaps")), core: true}
			dir := t.TempDir()
			stay, auto = filepath.Join(dir, "stay"), filepath.Join(dir, "auto")
			o = r.options(c, &fakeMigSetup{}, auto)
			o.StayFile = stay
			return r, o, stay, auto
		}
	}
	t.Fatal("no case")
	return
}

func moveEnds(t *testing.T, m *Migration) {
	t.Helper()
	for d := time.Now().Add(10 * time.Second); m.Running(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(d) {
			t.Fatal("still running")
		}
	}
}

func hasFile(p string) bool { _, err := os.Stat(p); return err == nil }

// Everything back into the herdr TUI in one go (X: @darkodeve), and nothing
// asks to move it into Herdr Core again, a restart of Alma included.
func TestAllToTui(t *testing.T) {
	r, o, stay, auto := backRig(t)
	if err := os.WriteFile(auto, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewMigration(o)
	if got := js(m.Message()); got != `{"type":"migrate","legacy":0,"core":"running","on_core":1,"auto":true}` {
		t.Fatalf("before: %s", got)
	}
	if err := m.AllToTui(); err != nil {
		t.Fatal(err)
	}
	// Told at once that it runs.
	r.mu.Lock()
	first := ""
	for _, s := range r.sent {
		if first == "" && strings.Contains(s, `"back"`) {
			first = s
		}
	}
	r.mu.Unlock()
	if !strings.Contains(first, `"stay":true,"back":{"running":true,"total":1,"done":0,"moved":0,"skipped":[]}`) {
		t.Fatalf("first: %s", first)
	}
	moveEnds(t, m)
	if strings.Join(r.moved, ",") != "hc:p2>p8" {
		t.Fatalf("moved: %v", r.moved)
	}
	got := js(m.Message())
	if !strings.Contains(got, `"back":{"running":false,"total":1,"done":1,"moved":1,"skipped":[]`) || !strings.Contains(got, `"finished_at":1000000000000`) || strings.Contains(got, `"state"`) {
		t.Fatalf("after: %s", got)
	}
	// The automatic move would take them straight back.
	if m.Auto() || hasFile(auto) || !hasFile(stay) {
		t.Fatalf("auto %v, auto file %v, stay file %v", m.Auto(), hasFile(auto), hasFile(stay))
	}
	if got := js(NewMigration(o).Message()); !strings.Contains(got, `"stay":true`) || strings.Contains(got, `"back"`) {
		t.Fatalf("restarted: %s", got)
	}
	// Asked for Herdr Core again.
	r.mu.Lock()
	r.snaps, r.at = []any{obj("workspaces", []any{}, "tabs", []any{}, "panes", []any{})}, 0
	r.mu.Unlock()
	m.Begin(nil)
	moveEnds(t, m)
	if got := js(m.Message()); hasFile(stay) || strings.Contains(got, `"stay"`) || strings.Contains(got, `"back"`) {
		t.Fatalf("into Herdr Core: %s, stay file %v", got, hasFile(stay))
	}
}

// One chat moved back by its own menu is not a wish to leave Herdr Core.
func TestMoveToTuiOne(t *testing.T) {
	r, o, stay, _ := backRig(t)
	m := NewMigration(o)
	done, err := m.MoveToTui([]string{"hc:p2"})
	if err != nil || done.Moved != 1 || strings.Join(r.moved, ",") != "hc:p2>p8" {
		t.Fatalf("%+v %v %v", done, err, r.moved)
	}
	if got := js(m.Message()); hasFile(stay) || strings.Contains(got, `"stay"`) || strings.Contains(got, `"back"`) {
		t.Fatalf("%s, stay file %v", got, hasFile(stay))
	}
}

// What can't go back: another computer's terminals, and chats on a further
// account, whose sessions the herdr TUI would look for in the wrong folder.
func TestBackPlan(t *testing.T) {
	snap := jobj(t, `{"workspaces":[{"workspace_id":"hc:w1","label":"a"},{"workspace_id":"hc:box/w2","label":"b"},{"workspace_id":"w3","label":"c"}],
		"tabs":[{"tab_id":"hc:t1","workspace_id":"hc:w1"},{"tab_id":"hc:t2","workspace_id":"hc:w1"},{"tab_id":"hc:box/t3","workspace_id":"hc:box/w2"},{"tab_id":"t4","workspace_id":"w3"}],
		"panes":[{"pane_id":"hc:p1","tab_id":"hc:t1","workspace_id":"hc:w1","agent":"claude"},
			{"pane_id":"hc:p2","tab_id":"hc:t2","workspace_id":"hc:w1","agent":"claude","agent_status":"idle","agent_session":{"value":"s-1"},"account":{"id":"work","name":"Work"}},
			{"pane_id":"hc:box/p3","tab_id":"hc:box/t3","workspace_id":"hc:box/w2"},
			{"pane_id":"p4","tab_id":"t4","workspace_id":"w3"}]}`)
	ids := func(plan []MoveWorkspace) string {
		out := []string{}
		for _, w := range plan {
			for _, p := range w.Panes {
				out = append(out, p.PaneID)
			}
		}
		return strings.Join(out, ",")
	}
	if got := ids(BackPlan(snap, nil)); got != "hc:p1" || BackCount(snap) != 1 {
		t.Fatalf("all: %q, %d", got, BackCount(snap))
	}
	// Asked for by name: the account's chat is refused with a reason, the
	// other computer's is not there to move.
	only := map[string]bool{"hc:p2": true, "hc:box/p3": true}
	if got := ids(BackPlan(snap, only)); got != "hc:p2" {
		t.Fatalf("picked: %q", got)
	}
	var calls []string
	d := MigrateDeps{Snapshot: func() any { return snap }}
	d.Call = func(method string, _ any, _ time.Duration) (any, error) {
		calls = append(calls, method)
		return obj("ok", true), nil
	}
	d.Pause = func(int) {}
	done := MigrateTo(d, BackPlan(snap, only), "herdr")
	if done.Moved != 0 || len(done.Skipped) != 1 || done.Skipped[0].Reason != "account" || len(calls) != 0 {
		t.Fatalf("%s, calls %v", js(done.JS()), calls)
	}
	if got := BackCount(jobj(t, `{"panes":[]}`)) + BackCount(nil); got != 0 {
		t.Fatal(got)
	}
}

// With the herdr TUI closed there is nowhere to go, so nothing is offered;
// one that is asked for is answered with why.
func TestAllToTuiRefusals(t *testing.T) {
	r, o, stay, _ := backRig(t)
	tui := true
	o.Backends = func() (bool, bool) { return tui, true }
	m := NewMigration(o)
	tui = false
	if got := js(m.Message()); strings.Contains(got, "on_core") {
		t.Fatal(got)
	}
	code := func(err error) string {
		if re, ok := err.(*RPCError); ok {
			return re.Code
		}
		return "none"
	}
	if got := code(m.AllToTui()); got != "herdr_unavailable" {
		t.Fatal(got)
	}
	tui = true
	r.snaps = []any{obj("panes", []any{})}
	if got := code(m.AllToTui()); got != "not_found" || hasFile(stay) {
		t.Fatal(got, hasFile(stay))
	}
	// New workspaces open in the herdr TUI: its chats are where the user
	// wants them.
	o.TuiFirst = func() bool { return true }
	if got := js(NewMigration(o).Message()); !strings.Contains(got, `"stay":true`) {
		t.Fatal(got)
	}
}

func TestAllToTuiRoute(t *testing.T) {
	r, o, _, _ := backRig(t)
	rt := &Runtime{Migration: NewMigration(o)}
	reg := router.New("")
	s := &Service{Hub: newHub().hub, Runtime: rt}
	s.Register(reg)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/move-to-tui", `{}`, 400), `{"error":{"code":"bad_request","message":"pane_ids is required"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/move-to-tui", `{"all":"yes"}`, 400), `{"error":{"code":"bad_request","message":"pane_ids is required"}}`)
	if got := js(routetest.Obj(t, reg, "POST", "/api/herdr/move-to-tui", `{"all":true}`, 200)); !strings.Contains(got, `"type":"migrate"`) || !strings.Contains(got, `"back":{"running":`) {
		t.Fatal(got)
	}
	moveEnds(t, rt.Migration)
	if strings.Join(r.moved, ",") != "hc:p2>p8" {
		t.Fatal(r.moved)
	}
	r.mu.Lock()
	r.snaps, r.at = []any{obj("panes", []any{})}, 0
	r.mu.Unlock()
	routetest.Obj(t, reg, "POST", "/api/herdr/move-to-tui", `{"all":true}`, 404)
}
