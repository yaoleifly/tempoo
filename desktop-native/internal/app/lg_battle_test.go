package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// lgOpServer is /api/legion with squad sq1 in operation op1, which moves
// from the briefing to the battle on confirm and to its debrief on demand.
type lgOpServer struct {
	mu     sync.Mutex
	view   api.LegionOpView
	bodies map[string]map[string]any
	squad  map[string]any
}

func lgOpFixture(now time.Time) api.LegionOpView {
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	cells := func(q0, r0, n int) []api.LegionCell {
		out := []api.LegionCell{}
		for i := 0; i < n; i++ {
			out = append(out, api.LegionCell{Q: q0 + i%3, R: r0 + i/3})
		}
		return out
	}
	return api.LegionOpView{
		Op: api.LegionOp{
			ID: "op1", SquadID: "sq1", Task: "Legion on desktop, iOS and Android", Lead: "alma:t9", State: "active",
			StartedAt: ms(9 * time.Minute), Reworks: map[string]int{}, Phase: "briefing",
			Board: &api.LegionBoard{Regions: []api.LegionRegion{
				{Dir: "desktop-native", Cells: cells(0, 0, 6), Scouted: true, Owner: "bolt", State: "idle", Objective: "go test ./..."},
				{Dir: "electron", Cells: cells(3, 0, 5), Scouted: true, Owner: "cleo", State: "idle"},
				{Dir: "ios-native", Cells: cells(0, 2, 4), Scouted: false, State: "idle"},
			}},
			Members: []api.LegionMember{
				{Callsign: "ada", UnitID: "u1", Role: "cmd", Agent: "claude", Model: "opus", Ref: "alma:t9", State: "done", Segments: []api.LegionSegment{{Kind: "work", From: ms(9 * time.Minute), To: ms(7 * time.Minute)}}, Cost: .31},
				{Callsign: "bolt", UnitID: "u2", Role: "eng", Agent: "codex", Ref: "alma:t10", N: 2, State: "working", Area: "desktop-native", Base: "mac1", Round: 2, Segments: []api.LegionSegment{{Kind: "work", From: ms(7 * time.Minute)}}, Cost: .58},
				{Callsign: "cleo", UnitID: "u3", Role: "eng", Agent: "claude", Model: "sonnet", Ref: "alma:t11", N: 3, State: "needs_you", Area: "electron", Base: "HQ", Round: 2, Segments: []api.LegionSegment{{Kind: "work", From: ms(7 * time.Minute), To: ms(2 * time.Minute)}, {Kind: "wait", From: ms(2 * time.Minute)}}, Cost: .53},
				{Callsign: "dune", UnitID: "u4", Role: "rev", Agent: "alma", State: "pending", Round: 3, Segments: []api.LegionSegment{}},
			},
			Rounds: []api.LegionRound{
				{Title: "Fix the interface", Tasks: []api.LegionTask{{Callsign: "ada", What: "/api/legion/* and docs/legion.md", Est: 6}}},
				{Title: "Three lines at once", Tasks: []api.LegionTask{{Callsign: "bolt", What: "the battle panel", Area: "desktop-native", Base: "mac1", Est: 20}, {Callsign: "cleo", What: "the server", Area: "electron", Base: "HQ", Est: 20}}},
				{Title: "Review", MaxRework: 3, Tasks: []api.LegionTask{{Callsign: "dune", What: "run the objectives, sign or send back", Est: 10}}},
			},
			Conflicts: []api.LegionConflict{{ID: "c1", Path: "shared/locales/*.json", Callsigns: []string{"bolt", "cleo"}}},
			Estimate:  &api.LegionEstimate{Minutes: 45, Cost: 3.2, Spread: 1},
			Scouting:  &api.LegionScouting{Files: 41, Ms: 134000, By: "ada"},
		},
		Squad: api.LegionOpSquad{ID: "sq1", Name: "alma", Formation: "pincer",
			Orders:     api.LegionOrders{Budget: 5, TimeLimit: 60, AskOnlyForPermissions: true, Worktrees: true, NoPushMain: true},
			Objectives: []api.LegionObjective{{Cmd: "go test ./...", Dir: "desktop-native"}, {Cmd: "pnpm typecheck"}}},
		Progress: map[string]float64{"bolt": .4, "cleo": .7},
	}
}

func (f *lgOpServer) battle() {
	now := time.Now()
	op := &f.view.Op
	op.Phase, op.Round, op.Cost = "battle", 2, 1.42
	op.Rounds[0].StartedAt, op.Rounds[0].EndedAt = now.Add(-8*time.Minute).UnixMilli(), now.Add(-7*time.Minute).UnixMilli()
	op.Rounds[1].StartedAt = now.Add(-7 * time.Minute).UnixMilli()
	op.Conflicts[0].Choice = "owner:bolt"
	op.Board.Regions[1].State, op.Board.Regions[1].Progress = "active", .7
	op.Board.Regions[0].State = "taken"
	op.Asks = []api.LegionAsk{{ID: "a1", From: "cleo", Text: "Add a widget target to project.yml?", Options: []string{"Yes", "No, use the existing target"}, At: now.Add(-2 * time.Minute).UnixMilli()}}
	op.Feed = []api.LegionFeedItem{
		{At: now.Add(-2 * time.Minute).UnixMilli(), Kind: "ask", Who: "cleo", Text: "Add a widget target to project.yml?", Ask: "a1"},
		{At: now.Add(-4 * time.Minute).UnixMilli(), Kind: "take", Who: "bolt", Text: "", Data: map[string]any{"dir": "desktop-native"}},
		{At: now.Add(-7 * time.Minute).UnixMilli(), Kind: "say", Who: "ada", Text: "The interface is fixed; locales go to Bolt alone."},
	}
}

func (f *lgOpServer) debrief() {
	now := time.Now()
	op := &f.view.Op
	code := 0
	op.State, op.EndedAt, op.Cost = "won", now.UnixMilli(), 3.62
	op.Asks[0].Answer, op.Asks[0].AnsweredAt = "Yes", now.Add(-time.Minute).UnixMilli()
	op.Debriefs = []api.LegionDebrief{{At: now.UnixMilli(), Runs: []api.LegionRun{{Cmd: "go test ./...", Dir: "desktop-native", OK: true, Code: &code, Ms: 41000, Tail: "ok  412 passed"}, {Cmd: "pnpm typecheck", OK: true, Code: &code, Ms: 9000}}}}
	op.MVP, op.MVPWhy = "cleo", []string{"first pass", "fastest"}
	op.Promotions = map[string]int{"bolt": 5}
	op.Changes = &api.LegionChanges{Files: 63, Branches: []string{"legion/bolt", "legion/cleo", "legion/dune"}}
	op.SignedOff = true
	for i := range op.Members {
		m := &op.Members[i]
		m.State = "done"
		for j := range m.Segments {
			if m.Segments[j].To == 0 {
				m.Segments[j].To = now.UnixMilli()
			}
		}
	}
	op.Members[3].Segments = []api.LegionSegment{{Kind: "work", From: now.Add(-4 * time.Minute).UnixMilli(), To: now.Add(-3 * time.Minute).UnixMilli()}, {Kind: "rework", From: now.Add(-3 * time.Minute).UnixMilli(), To: now.Add(-time.Minute).UnixMilli()}}
	op.Members[3].Reworked = true
	for i := range op.Board.Regions {
		op.Board.Regions[i].State, op.Board.Regions[i].Scouted = "taken", true
	}
}

func (f *lgOpServer) units() []any {
	var out []any
	for _, sl := range f.squad["slots"].([]any) {
		u := sl.(map[string]any)["unit"].(map[string]any)
		if u["callsign"] == "bolt" {
			u["skills"] = []string{"go-test", "worktree", "mygo-e2e"}
			u["stats"] = map[string]any{"ops": 47, "wins": 43, "reworks": 3, "minutes": 560}
			u["record"] = map[string]any{"rate": .91, "reworkRate": .06, "medianMinutes": 12, "costPerOp": .82}
			u["computer"] = map[string]any{"id": "mac1", "label": "mac1"}
			u["abilities"] = []any{
				map[string]any{"id": "ab1", "text": "Go tests in this repo run through wsl-run, never the full suite on HQ", "rank": 2},
				map[string]any{"id": "ab2", "text": "When a list row's height changes, update the e2e baselines too", "rank": 3},
			}
			u["lessons"] = []any{map[string]any{"text": "Change en / ja / zh together when touching UI text", "at": time.Now().Add(-48 * time.Hour).UnixMilli(), "opId": "op0"}}
			u["support"] = []any{map[string]any{"callsign": "cleo", "ops": 21, "wins": 19, "link": true}, map[string]any{"callsign": "dune", "ops": 9, "wins": 9, "link": false}}
			u["pendingPerk"] = map[string]any{"rank": 5, "opId": "op1", "options": []any{
				map[string]any{"id": "p1", "text": "Run the e2e screenshot diff before committing"},
				map[string]any{"id": "p2", "text": "Change the three locales together"},
			}}
		}
		out = append(out, u)
	}
	return out
}

func (f *lgOpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var body map[string]any
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		f.bodies[r.URL.Path] = body
	}
	enc := json.NewEncoder(w)
	switch r.URL.Path {
	case "/api/legion/squads":
		s := f.squad
		if f.view.Op.State == "active" {
			s["activeOp"], s["lastOp"] = f.view.Op, nil
		} else {
			s["activeOp"], s["lastOp"] = nil, f.view.Op
		}
		_ = enc.Encode(map[string]any{"squads": []any{s}})
	case "/api/legion/roster":
		_ = enc.Encode(map[string]any{"units": f.units()})
	case "/api/legion/op":
		_ = enc.Encode(f.view)
	case "/api/legion/confirm":
		f.battle()
		_ = enc.Encode(f.view)
	case "/api/legion/answer":
		for i := range f.view.Op.Asks {
			if q := &f.view.Op.Asks[i]; q.ID == body["ask"] {
				q.Answer, _ = body["answer"].(string)
				q.AnsweredAt = time.Now().UnixMilli()
			}
		}
		_ = enc.Encode(f.view)
	case "/api/legion/squad/update":
		if v, ok := body["formation"].(string); ok {
			f.squad["formation"] = v
		}
		_ = enc.Encode(f.squad)
	case "/api/legion/unit/update":
		_ = enc.Encode(f.units()[1])
	case "/api/legion/bases":
		_ = enc.Encode(api.LegionBases{WeekCost: 41.8,
			Bases: []api.LegionBase{
				{ID: "local", Label: "HQ", Local: true, Cores: 12, Load: .28, MemUsed: 10 << 30, MemTotal: 36 << 30, Slots: 3, Busy: 1, Tools: []string{"go", "node"}},
				{ID: "mac1", Label: "mac1", Cores: 18, Load: .91, MemUsed: 40 << 30, MemTotal: 64 << 30, Slots: 4, Busy: 3, Tools: []string{"Xcode 27.2", "go"}},
				{ID: "xiaomi", Label: "windows-pc", Cores: 16, Load: .22, Slots: 4, Tools: []string{"win-run", "wsl-run"}},
			},
			Ops: []api.LegionBaseOp{
				{ID: "op1", Task: "Legion on desktop, iOS and Android", State: "active", Bases: []string{"local", "mac1"}, Cost: 1.42},
				{ID: "op0", Task: "CosyVoice first-sentence latency", State: "won", At: time.Now().Add(-24 * time.Hour).UnixMilli(), Bases: []string{"mac1"}, Cost: 2.1},
			}})
	default:
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":"not found"}`))
	}
}

// TestLegionBattle walks an operation: the briefing (rounds, the board,
// a conflict) and Go; the battle (members, a question answered in the
// feed); the debrief (objectives run, the timeline, MVP, a promotion);
// then the barracks with a unit's card, the bases, and the squad editor.
func TestLegionBattle(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fs := &lgOpServer{view: lgOpFixture(time.Now()), bodies: map[string]map[string]any{}}
	_ = json.Unmarshal([]byte(lgFakeSquad), &fs.squad)
	fs.squad["scaffold"] = nil
	srv := httptest.NewServer(fs)
	defer srv.Close()

	a := New()
	defer a.cancel()
	posted := make(chan func(), 256)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sb.workspaces = []api.Workspace{{ID: "p1", Path: "/x/alma", Name: "alma"}}
	a.lg().place = "p1"
	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(900).Height(1300).Background(p.Background).Children(func() {
			a.lgPage(c, p)
		})
	}, 900, 1300)
	tt.SetScale(2)
	texts := func() string { return strings.Join(tt.Texts(), "\n") }
	run := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatalf("timed out waiting for %s\n%s", what, texts())
			case <-time.After(5 * time.Millisecond):
			}
			tt.Frame()
		}
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	}
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644)
		}
	}
	want := func(where string, list ...string) {
		t.Helper()
		got := texts()
		for _, w := range list {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q in\n%s", where, w, got)
			}
		}
	}
	body := func(path string) map[string]any {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return fs.bodies[path]
	}

	// 04 The briefing.
	tt.Frame()
	run("the briefing", func() bool { return tt.HasText("Briefing") })
	want("briefing", "To confirm", "Fix the interface", "Three lines at once", "shared/locales/*.json", "Leave it", "Go", "Retreat", "$3.20")
	shot("legion-brief.png")
	if err := tt.Click("Go"); err != nil {
		t.Fatal(err)
	}
	run("the battle", func() bool {
		return body("/api/legion/confirm") != nil && tt.HasText("Add a widget target to project.yml?")
	})
	if b := body("/api/legion/confirm"); b["op"] != "op1" {
		t.Fatalf("confirm body = %v", b)
	}

	// 05 The battle.
	want("battle", "Asking", "Pause all", "$1.42")
	shot("legion-battle.png")
	if err := tt.Click("Yes"); err != nil {
		t.Fatal(err)
	}
	run("the answer", func() bool { return body("/api/legion/answer") != nil })
	if b := body("/api/legion/answer"); b["ask"] != "a1" || b["answer"] != "Yes" {
		t.Fatalf("answer body = %v", b)
	}

	// 06 The debrief.
	fs.mu.Lock()
	fs.debrief()
	fs.mu.Unlock()
	a.lgOnEvent(api.Event{Type: "legion_changed"})
	run("the debrief", func() bool {
		s := a.lg().squad()
		return tt.HasText("Operation won") && s != nil && s.ActiveOp == nil && tt.HasText("Relay")
	})
	want("debrief", "go test ./...", "MVP", "Merge and release", "View changes", "Retrospective", "63 files")
	shot("legion-debrief.png")

	// 03 The squad editor, under the debrief.
	want("editor", "Formation", "Standing orders", "Time limit", "The reviewer signs off", "Advanced")
	if err := tt.Click("Relay"); err != nil {
		t.Fatal(err)
	}
	run("the formation", func() bool { return body("/api/legion/squad/update") != nil })
	if b := body("/api/legion/squad/update"); b["formation"] != "relay" {
		t.Fatalf("squad body = %v", b)
	}
	a.lgx().advanced = true
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	want("advanced", "Reviewer sends back at most", "Over budget", "When one line fails")
	shot("legion-editor.png")

	// 01 The barracks.
	if err := tt.Click("Barracks"); err != nil {
		t.Fatal(err)
	}
	run("the barracks", func() bool { return a.lgx().view == lgViewBarracks && tt.HasText("Recruit") })
	want("barracks", "Bolt", "Cleo", "43/47 won", "Import")
	shot("legion-barracks.png")
	if err := tt.Click("Bolt"); err != nil {
		t.Fatal(err)
	}
	run("Bolt's card", func() bool { return tt.HasText("Abilities") })
	want("unit", "91%", "6%", "12m", "$0.82", "Agent", "Kit", "go-test", "Support", "21 together", "Lessons", "Pick", "Export", "Dismiss")
	shot("legion-unit.png")
	// Pick on the card's promotion opens the choice in its place, on top
	// and here in the Barracks (Discord: 莫扬Moyang: it opened behind the
	// card, and only where a battle was drawn).
	if err := tt.Click("Pick"); err != nil {
		t.Fatal(err)
	}
	run("the ability choice", func() bool { return tt.HasText("Pick one ability; it goes on every operation.") })
	for i := 0; i < 4 && tt.HasText("Dismiss"); i++ {
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
	}
	if tt.HasText("Dismiss") {
		t.Fatal("the unit's card stayed open under the ability choice")
	}
	if a.lgx().unit != "" || a.lgb().perk == "" {
		t.Fatalf("unit = %q, perk = %q", a.lgx().unit, a.lgb().perk)
	}
	shot("legion-perk.png")
	a.lgb().perk = ""
	for i := 0; i < 4 && tt.HasText("Pick one ability; it goes on every operation."); i++ {
		tt.Frame()
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
	}
	if tt.HasText("Pick one ability; it goes on every operation.") {
		t.Fatal("the ability choice did not close")
	}

	// 08 The bases.
	if err := tt.Click("Bases"); err != nil {
		t.Fatal(err)
	}
	run("the bases", func() bool { return tt.HasText("mac1") && tt.HasText("Command post") })
	want("bases", "3 bases", "$41.80", "Load 91%", "18 cores", "64 GB", "CosyVoice first-sentence latency")
	shot("legion-bases.png")
}

// The squad bar shows in a chat that fights in an operation, and ⌘0 goes
// back to the commander from a member's chat.
func TestLegionSquadBarAndCommander(t *testing.T) {
	fs := &lgOpServer{view: lgOpFixture(time.Now()), bodies: map[string]map[string]any{}}
	_ = json.Unmarshal([]byte(lgFakeSquad), &fs.squad)
	fs.battle()
	srv := httptest.NewServer(fs)
	defer srv.Close()
	a := New()
	defer a.cancel()
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.current = "t11" // Cleo's chat
	p := theme.Light()
	shown := false
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(760).Height(80).Background(p.Background).Children(func() {
			shown = a.lgSquadBar(c, p, "alma:t11", 0)
		})
	}, 760, 80)
	tt.SetScale(2)
	deadline := time.After(5 * time.Second)
	for tt.Frame(); !shown || !tt.HasText("alma"); tt.Frame() {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatalf("no squad bar:\n%s", strings.Join(tt.Texts(), "\n"))
		case <-time.After(5 * time.Millisecond):
		}
	}
	got := strings.Join(tt.Texts(), "\n")
	for _, w := range []string{"Round 2/3", "1 asking", "$1.42", "Commander"} {
		if !strings.Contains(got, w) {
			t.Errorf("squad bar: missing %q in\n%s", w, got)
		}
	}
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		var b bytes.Buffer
		_ = png.Encode(&b, tt.Image())
		_ = os.WriteFile(filepath.Join(dir, "legion-bar.png"), b.Bytes(), 0o644)
	}
	if !a.lgToCommander() || a.cvRoute() != "t9" {
		t.Fatalf("⌘0 went to %q", a.cvRoute())
	}
}

// What waits on the user is found at once: on top of the battle and of
// the briefing, with a field when there are no options, and the squad
// bar's button leads there. A member's approval given in its chat closes
// its question without an answer, and that one is gone (X: @GoodMan_Lee).
func TestLegionAsksAreFound(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fs := &lgOpServer{view: lgOpFixture(time.Now()), bodies: map[string]map[string]any{}}
	_ = json.Unmarshal([]byte(lgFakeSquad), &fs.squad)
	at := time.Now().Add(-time.Minute).UnixMilli()
	free := api.LegionAsk{ID: "a2", From: "ada", Text: "Which database should it use?", At: at}
	fs.view.Op.Asks = []api.LegionAsk{free}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	a := New()
	defer a.cancel()
	posted := make(chan func(), 256)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.current = "t9" // the commander's chat
	p, ref := theme.Light(), "alma:t9"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(760).Height(700).Background(p.Background).Children(func() {
			a.lgSquadBar(c, p, ref, 0)
			ui.Scroll(c.Key("battle")).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c.Key("battle-in")).FillWidth().Padding(12, 14).Children(func() {
					if v := a.lgOpWant("ref:" + ref); v != nil {
						a.lgBattle(c, p, v)
					}
				})
			})
		})
	}, 760, 700)
	tt.SetScale(2)
	shot := func(name string) {
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o644)
		}
	}
	body := func() map[string]any {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return fs.bodies["/api/legion/answer"]
	}
	set := func(battle bool, asks ...api.LegionAsk) {
		t.Helper()
		fs.mu.Lock()
		if battle && fs.view.Op.Phase == "briefing" {
			fs.battle()
		}
		fs.view.Op.Asks = asks
		delete(fs.bodies, "/api/legion/answer")
		fs.mu.Unlock()
		a.lgOnEvent(api.Event{Type: "legion_changed"})
		lgRunUntil(t, tt, posted, "the change", func() bool {
			v := a.lgOpWant("ref:" + ref)
			if v == nil || battle == (v.Op.Phase == "briefing") || len(v.Op.Asks) != len(asks) {
				return false
			}
			for i, q := range v.Op.Asks {
				if q.ID != asks[i].ID || q.AnsweredAt != asks[i].AnsweredAt {
					return false
				}
			}
			return true
		})
	}
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v in\n%s", err, strings.Join(tt.Texts(), "\n"))
		}
		tt.Advance(300 * time.Millisecond)
		tt.Frame()
	}
	above := func(first, then string) {
		t.Helper()
		x, ok := tt.Find(first)
		y, ok2 := tt.Find(then)
		if !ok || !ok2 || x.Y >= y.Y {
			t.Fatalf("%q %v is not above %q %v", first, x, then, y)
		}
	}

	// The briefing: the commander's question, answered in one's own words.
	tt.Frame()
	lgRunUntil(t, tt, posted, "the briefing's question", func() bool { return tt.HasText(free.Text) && tt.HasText("1 asking") })
	above(free.Text, "Fix the interface")
	if tt.HasText("Open chat") {
		t.Fatal("the commander's question has nothing to confirm in a chat")
	}
	shot("legion-ask-brief.png")
	click("Answer in your own words…")
	tt.Type("SQLite, one file")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	lgRunUntil(t, tt, posted, "the answer", func() bool { return body() != nil && !tt.HasText(free.Text) })
	if b := body(); b["ask"] != "a2" || b["answer"] != "SQLite, one file" {
		t.Fatalf("answer body = %v", b)
	}
	// Then the plan is what waits.
	if !tt.HasText("To confirm") || tt.HasText("1 asking") {
		t.Fatal("the bar does not say the plan is to be confirmed", tt.Texts())
	}

	// The battle: options, and words of one's own on request.
	pick := api.LegionAsk{ID: "a3", From: "bolt", Text: "Keep the old endpoint?", Options: []string{"Yes", "No"}, At: at}
	set(true, pick)
	above(pick.Text, "Open commander")
	if tt.HasText("Answer in your own words…") {
		t.Fatal("options first")
	}
	click("Other…")
	tt.Type("Until 0.5")
	tt.Frame()
	shot("legion-ask-other.png")
	click("Send")
	lgRunUntil(t, tt, posted, "the own answer", func() bool { return body() != nil })
	if b := body(); b["answer"] != "Until 0.5" {
		t.Fatalf("answer body = %v", b)
	}

	// Answered in the conversation: closed here.
	set(true, api.LegionAsk{ID: "a4", From: "ada", Text: "Ship it today?", At: at})
	click("Already answered in the chat")
	lgRunUntil(t, tt, posted, "the closing", func() bool { return body() != nil && !tt.HasText("Ship it today?") })
	if b := body(); b["dismiss"] != true || b["answer"] != nil {
		t.Fatalf("close body = %v", b)
	}

	// The budget is raised or ended, never put in words.
	set(true, api.LegionAsk{ID: "a5", From: "ada", Kind: "budget", Text: "Over the budget", Options: []string{"raise", "end"}, At: at})
	if tt.HasText("Other…") || tt.HasText("Already answered in the chat") || !tt.HasText("Raise the budget") {
		t.Fatal("the budget's answers", tt.Texts())
	}

	// A member that waits for an approval: the button opens its chat.
	wait := api.LegionAsk{ID: "a6", From: "cleo", Auto: true, Text: "Run go test ./...?", At: at}
	set(true, wait)
	if tt.HasText("Answer in your own words…") || !tt.HasText("Open chat") {
		t.Fatal("an approval is given in the member's chat", tt.Texts())
	}
	shot("legion-ask-member.png")
	click("Cleo asks")
	if a.cvRoute() != "t11" {
		t.Fatalf("Cleo's question opened %q", a.cvRoute())
	}
	ref = "alma:t11"
	lgRunUntil(t, tt, posted, "Cleo's chat", func() bool { return tt.HasText("Commander") || tt.HasText(wait.Text) })
	if tt.HasText("Cleo asks") {
		t.Fatal("the approval is on screen already")
	}
	ref = "alma:t9"
	// Given there: the question closed itself, without an answer.
	wait.AnsweredAt = time.Now().UnixMilli()
	set(true, wait)
	if tt.HasText("Cleo asks") || tt.HasText("1 asking") || tt.HasText(wait.Text) {
		t.Fatal("a question that is over still asks", tt.Texts())
	}

	// Two at once: the battle opens at them.
	wait.AnsweredAt = 0
	set(true, wait, pick)
	click("2 asking")
	if a.artS().tab != artTabLegion || !a.artS().open {
		t.Fatal("the battle did not open")
	}
}

// A plan filed again numbers its conflicts anew: a pick stays with its
// files, and one that is no choice there any more isn't sent.
func TestLgConflictPickStaysWithItsFiles(t *testing.T) {
	old := api.LegionConflict{ID: "c1", Path: "web/theme.css", Callsigns: []string{"bravo", "charlie"}}
	u := &lgOpUI{choices: map[string]string{lgConflictKey(old): "owner:bravo"}}
	if got := lgConflictPick(u, old); got != "owner:bravo" {
		t.Error("the pick is gone:", got)
	}
	if got := lgConflictPick(u, api.LegionConflict{ID: "c1", Path: "go.mod", Callsigns: old.Callsigns, Choice: "ignore"}); got != "ignore" {
		t.Error("the pick for other files counts here:", got)
	}
	if got := lgConflictPick(u, api.LegionConflict{ID: "c1", Path: old.Path, Callsigns: []string{"charlie", "delta"}}); got == "owner:bravo" {
		t.Error("bravo has no part in it any more:", got)
	}
}
