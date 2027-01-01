package legion

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// ── helpers ──────────────────────────────────────────────────────────

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func arr(v ...any) []any { return v }

// js is v as JSON reads it back: what a client sees.
func js(t *testing.T, v any) any {
	t.Helper()
	var out any
	if err := json.Unmarshal(jsonx.Marshal(v), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// at walks a.b.0.c through decoded JSON.
func at(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// jstr is decoded JSON as text, keys sorted.
func jstr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func list(v any) []any { l, _ := v.([]any); return l }

func find(v any, key string, want any) any {
	for _, e := range list(v) {
		if at(e, key) == want {
			return e
		}
	}
	return nil
}

func must(t *testing.T, v any, err error) any {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return js(t, v)
}

func wantErr(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), sub) {
		t.Fatalf("want error with %q, got %v", sub, err)
	}
}

func noGit(context.Context, string, ...string) (string, error) {
	return "", errors.New("not a git repository")
}

func noKill(int) {}

// project makes shop/ with a Go server and a node web.
func project(t *testing.T) (dir, proj string) {
	t.Setenv("SHELL", "/bin/sh")
	dir = t.TempDir()
	proj = filepath.Join(dir, "shop")
	for _, d := range []string{"server", "web", "node_modules/x"} {
		if err := os.MkdirAll(filepath.Join(proj, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"server/go.mod":               "module x\n",
		"web/package.json":            `{"scripts":{"test":"vitest run"}}`,
		"node_modules/x/package.json": "{}",
	}
	for p, c := range files {
		if err := os.WriteFile(filepath.Join(proj, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, proj
}

type leadCall struct{ ref, goal string }

// rig is the battle test's host: Lead's children, what was spawned, sent
// and told, pushes and spend.
type rig struct {
	t        *testing.T
	dir      string
	proj     string
	now      atomic.Int64
	mu       sync.Mutex
	leads    []leadCall
	sentAlma []string
	children []*LeadChild
	spawned  []*jsonx.Object
	sentTo   [][2]string
	told     [][2]string
	busy     atomic.Bool
	sendErr  atomic.Bool
	lead     *atomic.Value // the commander's state; nil: not watched
	pushes   [][2]string
	threads  []string // the projects chats were started in
	costs    map[string]float64
	local    *jsonx.Object
	svc      *Service
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, costs: map[string]float64{}}
	r.dir, r.proj = project(t)
	r.now.Store(1_000_000)
	r.svc = r.open("legion.json")
	return r
}

func (r *rig) open(name string) *Service {
	p := &Project{ID: "p1", Name: "shop", Cwd: r.proj}
	h := Host{
		Project: func(id string) *Project {
			if id == "p1" {
				return p
			}
			return nil
		},
		ProjectAt: func(cwd string) *Project {
			if cwd == r.proj {
				return p
			}
			return nil
		},
		InstalledAgents: func(context.Context) ([]string, error) { return []string{"claude", "codex"}, nil },
		Computers:       func(context.Context) ([]HostComputer, error) { return nil, nil },
		CreateThread: func(_ context.Context, _, projectID, _, _ string) (string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.threads = append(r.threads, projectID)
			return "T1", nil
		},
		ProjectForFolder: func(_ context.Context, folder string) string { return "of:" + filepath.Base(folder) },
		SendAlma: func(_ context.Context, threadID, text, _, _ string) (int, any) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.sentAlma = append(r.sentAlma, text)
			return 200, jsonx.NewObject()
		},
		StartLead: func(_ context.Context, ref, goal, _ string, _ bool) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.leads = append(r.leads, leadCall{ref, goal})
			return nil
		},
		LeadStatus: func(context.Context, string) ([]LeadChild, bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			out := make([]LeadChild, len(r.children))
			for i, c := range r.children {
				out[i] = *c
			}
			return out, true
		},
		LeadSpawn: func(_ context.Context, b *jsonx.Object) (Spawned, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.spawned = append(r.spawned, b)
			n := len(r.children) + 1
			c := &LeadChild{Ref: "herdr:p" + strconv.Itoa(n), N: n, Title: jsonx.ToString(b.Val("title")), State: "starting"}
			r.children = append(r.children, c)
			return Spawned{Ref: c.Ref, N: c.N, Title: c.Title, State: c.State}, nil
		},
		LeadSend: func(_ context.Context, _, child, text string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.sendErr.Load() {
				return errors.New("the member is gone")
			}
			r.sentTo = append(r.sentTo, [2]string{child, text})
			return nil
		},
		Tell: func(_ context.Context, ref, text string) (bool, error) {
			if r.busy.Load() {
				return false, nil
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			r.told = append(r.told, [2]string{ref, text})
			return true, nil
		},
		Notify: func(_, title, body string, _ *jsonx.Object) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.pushes = append(r.pushes, [2]string{title, body})
		},
		CostOf: func(_ context.Context, ref string, _ int64) (*float64, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if c, ok := r.costs[ref]; ok {
				return &c, nil
			}
			return nil, nil
		},
		Changes: func(context.Context, string) (*Changes, error) {
			return &Changes{Files: 7, Branches: []string{"legion/bravo"}}, nil
		},
	}
	if r.lead != nil {
		h.LeadState = func(context.Context, string) (string, bool) {
			st, _ := r.lead.Load().(string)
			return st, st != ""
		}
	}
	if r.local != nil {
		local := r.local
		h.LocalBase = func(context.Context) (*jsonx.Object, error) { return local, nil }
	}
	s := New(Options{File: filepath.Join(r.dir, name), Host: h, Now: r.now.Load, Tick: time.Hour, Kill: noKill, Git: noGit})
	t := r.t
	t.Cleanup(s.Stop)
	return s
}

func (r *rig) child(i int) *LeadChild {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.children[i]
}

func (r *rig) setChild(i int, state string, reply *string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.children[i].State = state
	r.children[i].LastReply = reply
}

func (r *rig) lastTold() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.told) == 0 {
		return ""
	}
	return r.told[len(r.told)-1][1]
}

func (r *rig) tick() {
	r.now.Add(60_000)
	r.svc.Tick(context.Background())
}

func (r *rig) op(id string) any {
	v, err := r.svc.OpOf(obj("op", id))
	return must(r.t, v, err)
}

func (r *rig) units() []any { return list(at(js(r.t, r.svc.Roster()), "units")) }

func (r *rig) unitBy(callsign string) any { return find(r.units(), "callsign", callsign) }

func (r *rig) scaffold(b *jsonx.Object) any {
	v, err := r.svc.Scaffold(context.Background(), b)
	return must(r.t, v, err)
}

// ── core ─────────────────────────────────────────────────────────────

func TestRanks(t *testing.T) {
	for _, c := range []struct {
		ops, wins float64
		want      int
	}{{0, 0, 0}, {1, 1, 1}, {6, 6, 3}, {10, 10, 4}, {20, 10, 3}, {30, 30, 7}} {
		if got := rankOf(Stats{Ops: c.ops, Wins: c.wins}); got != c.want {
			t.Fatalf("rankOf(%v/%v) = %d, want %d", c.wins, c.ops, got, c.want)
		}
	}
}

func TestNextCallsign(t *testing.T) {
	if nextCallsign(nil) != "alpha" || nextCallsign([]string{"alpha", "Bravo"}) != "charlie" {
		t.Fatal("first free")
	}
	all := strings.Fields("alpha bravo charlie delta echo foxtrot golf hotel india juliett kilo lima mike november oscar papa quebec romeo sierra tango uniform victor whiskey xray yankee zulu")
	if got := nextCallsign(all); got != "alpha-2" {
		t.Fatal(got)
	}
}

func TestRegionOf(t *testing.T) {
	set := func(n ...string) map[string]bool {
		m := map[string]bool{}
		for _, x := range n {
			m[x] = true
		}
		return m
	}
	parse := func(s string) any { v, _ := jsonx.Parse([]byte(s)); return v }
	cases := []struct {
		files      map[string]bool
		pkg        any
		kind, test string
		ok         bool
	}{
		{set("go.mod"), nil, "go", "go test ./...", true},
		{set("package.json", "pnpm-lock.yaml"), parse(`{"devDependencies":{"vitest":"1"}}`), "node", "pnpm exec vitest run", true},
		{set("package.json"), parse(`{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`), "node", "", true},
		{set("package.json"), parse(`{"scripts":{"test":"jest"}}`), "node", "npm test", true},
		{set("gradlew", "build.gradle.kts"), nil, "gradle", "./gradlew test", true},
		{set("project.yml"), nil, "xcode", "", true},
		{set("README.md"), nil, "", "", false},
	}
	for i, c := range cases {
		kind, test, ok := regionOf(c.files, c.pkg)
		if kind != c.kind || test != c.test || ok != c.ok {
			t.Fatalf("case %d: %q %q %v", i, kind, test, ok)
		}
	}
}

func TestChurnByDir(t *testing.T) {
	m := churnByDir("\nserver/a.go\nserver/b.go\n\napp/x.ts\nREADME.md\n")
	if m["server"] != 2 || m["app"] != 1 || m[""] != 1 {
		t.Fatal(m)
	}
}

var shopScan = &Scan{
	Name: "shop",
	Regions: []*Region{
		{Dir: "", Kind: "node", Test: "pnpm test", Churn: 3},
		{Dir: "server", Kind: "go", Test: "go test ./...", Churn: 40},
		{Dir: "web", Kind: "node", Test: "pnpm test", Churn: 25},
		{Dir: "ios", Kind: "xcode", Churn: 5},
		{Dir: "old", Kind: "go", Test: "go test ./...", Churn: 0},
	},
	Agents: []string{"claude", "codex"},
}

func roleList(p []plannedSlot) string {
	var out []string
	for _, x := range p {
		out = append(out, x.Role)
	}
	return strings.Join(out, ",")
}

func TestPlanSlots(t *testing.T) {
	plan := planSlots(shopScan, "standard")
	if roleList(plan) != "cmd,sco,eng,eng,eng,rev" {
		t.Fatal(roleList(plan))
	}
	var areas, agents []string
	for _, p := range plan {
		if p.Role == "eng" {
			areas = append(areas, *p.Area)
			agents = append(agents, p.Agent)
		}
		if p.Role == "rev" && p.Agent != "codex" {
			t.Fatal("reviewer on another agent")
		}
	}
	if strings.Join(areas, ",") != "server,web,ios" || strings.Join(agents, ",") != "claude,codex,claude" || plan[0].Agent != "alma" {
		t.Fatal(areas, agents, plan[0].Agent)
	}
	if roleList(planSlots(shopScan, "light")) != "cmd,eng,rev" {
		t.Fatal("light")
	}
	a := planSlots(shopScan, "assault")
	if roleList(a) != "cmd,eng,eng,eng,rev" {
		t.Fatal(roleList(a))
	}
	for _, p := range a {
		if p.Role == "eng" && p.Area != nil && *p.Area != "" {
			t.Fatal("assault engineers own no area")
		}
	}
	none := *shopScan
	none.Agents = nil
	for _, p := range planSlots(&none, "light") {
		if p.Agent != "alma" {
			t.Fatal("with no coding agent everyone is Alma")
		}
	}
}

func testUnit(id, callsign, role string, st Stats) *Unit {
	return &Unit{ID: id, Callsign: callsign, Role: role, Agent: "claude", Notes: []string{}, Stats: st}
}

func TestStaff(t *testing.T) {
	vet := testUnit("v", "bravo", "eng", Stats{Ops: 3, Wins: 3})
	green := testUnit("g", "charlie", "eng", Stats{})
	n := 0
	slots, recruits := staff(planSlots(shopScan, "light"), []*Unit{green, vet}, func(role, agent, callsign string) *Unit {
		u := testUnit("r"+strconv.Itoa(n), callsign, role, Stats{})
		u.Agent = agent
		n++
		return u
	})
	if slots[1].UnitID != "v" {
		t.Fatal(slots[1])
	}
	var rs, cs []string
	for _, u := range recruits {
		rs = append(rs, u.Role)
		cs = append(cs, u.Callsign)
	}
	if strings.Join(rs, ",") != "cmd,rev" || strings.Join(cs, ",") != "alpha,delta" {
		t.Fatal(rs, cs)
	}
}

func TestApplyOutcome(t *testing.T) {
	u := testUnit("u", "bravo", "eng", Stats{})
	op := &Op{Reworks: Obj{obj("bravo", 1.0)}}
	got := applyOutcome([]*Unit{u}, op, true, 12)
	if string(jsonx.Marshal(got.Object)) != `{"bravo":1}` {
		t.Fatal(string(jsonx.Marshal(got.Object)))
	}
	if u.Stats.Ops != 1 || u.Stats.Wins != 1 || u.Stats.Reworks != 1 || u.Stats.Minutes != 12 {
		t.Fatal(u.Stats)
	}
}

func TestCommanderBrief(t *testing.T) {
	cmd := testUnit("a", "alpha", "cmd", Stats{})
	cmd.Agent = "alma"
	eng := testUnit("b", "bravo", "eng", Stats{})
	eng.Agent, eng.Model = "codex", "gpt-5"
	text := commanderBrief(
		&Op{ID: "op_1", SquadID: "s", Task: "Add dark mode", State: "active"},
		&Squad{ID: "s", Name: "shop squad", Cwd: "/code/shop", Formation: "pincer", Orders: defaultOrders, Objectives: []Objective{{Cmd: "go test ./...", Dir: "server"}}},
		[]commandUnit{{unit: cmd, slot: Slot{UnitID: "a"}}, {unit: eng, slot: Slot{UnitID: "b", Area: strp("server")}}},
		false,
	)
	for _, want := range []string{"Task: Add dark mode", `<legion-op id="op_1">`, "alma legion spawn <callsign>", "alma legion plan --file -", "Bravo — engineer, Codex · gpt-5, owns server", "`(cd server && go test ./...)`", "alma legion debrief"} {
		if !strings.Contains(text, want) {
			t.Fatalf("brief lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Alpha —") {
		t.Fatal("the commander is not its own member")
	}
}

// ── battle helpers ───────────────────────────────────────────────────

func hexDist(c Cell) int {
	a := func(x int) int {
		if x < 0 {
			return -x
		}
		return x
	}
	return (a(c.Q) + a(c.R) + a(c.Q+c.R)) / 2
}

func TestBoard(t *testing.T) {
	regions := []*Region{{Dir: "server", Kind: "go", Churn: 40}, {Dir: "web", Kind: "node", Churn: 10}, {Dir: "", Kind: "dir", Churn: 3}}
	b := layoutBoard(regions, []Objective{{Cmd: "go test ./...", Dir: "server"}}, true)
	if len(b.Regions) != 2 || b.Regions[0].Dir != "server" || b.Regions[1].Dir != "web" {
		t.Fatal(b.Regions)
	}
	seen := map[Cell]bool{}
	for _, r := range b.Regions {
		for _, c := range r.Cells {
			if seen[c] {
				t.Fatal("cells overlap")
			}
			seen[c] = true
		}
	}
	if len(b.Regions[0].Cells) <= len(b.Regions[1].Cells) {
		t.Fatal("busiest is biggest")
	}
	min := 99
	for _, c := range b.Regions[0].Cells {
		min = mini(min, hexDist(c))
	}
	if min != 0 || b.Regions[0].Objective != "go test ./..." || !b.Regions[0].Scouted || !b.Regions[1].Scouted {
		t.Fatal(min, b.Regions[0])
	}
	for _, r := range layoutBoard(regions, nil, false).Regions {
		if r.Scouted {
			t.Fatal("unscouted")
		}
	}
	deep := layoutBoard(append(slices.Clone(regions), &Region{Dir: "server/api", Kind: "go", Churn: 5}), nil, true)
	if regionFor(deep, "./server/api/x.go").Dir != "server/api" || regionFor(deep, "server/main.go").Dir != "server" || regionFor(deep, "docs/x.md") != nil {
		t.Fatal("regionFor")
	}
}

func mini(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestParsePlan(t *testing.T) {
	raw, _ := jsonx.Parse([]byte(`{"rounds":[{"title":"One","tasks":[{"callsign":"Bravo","what":"types","est":12.4}]}],"conflicts":[{"path":"a.ts","callsigns":["bravo","charlie"]},{"path":"b.ts","callsigns":["bravo"]}]}`))
	p, err := parsePlan(raw, []string{"bravo", "charlie"})
	if err != nil {
		t.Fatal(err)
	}
	if got := jstr(js(t, p.Rounds)); got != `[{"tasks":[{"callsign":"bravo","est":12,"what":"types"}],"title":"One"}]` {
		t.Fatal(got)
	}
	if got := jstr(js(t, p.Conflicts)); got != `[{"callsigns":["bravo","charlie"],"id":"c1","path":"a.ts"}]` {
		t.Fatal(got)
	}
	stranger, _ := jsonx.Parse([]byte(`{"rounds":[{"tasks":[{"callsign":"zulu","what":"x"}]}]}`))
	var pe *PlanError
	if _, err := parsePlan(stranger, []string{"bravo"}); !errors.As(err, &pe) {
		t.Fatal(err)
	}
	if _, err := parsePlan(jsonx.NewObject(), []string{"bravo"}); err == nil || !strings.Contains(err.Error(), "rounds") {
		t.Fatal(err)
	}
}

func testMember(callsign string) *Member {
	return &Member{Callsign: callsign, UnitID: "u_" + callsign, Role: "eng", Agent: "claude", State: "pending", Segments: []Segment{}}
}

func TestMemberTimeline(t *testing.T) {
	m := testMember("bravo")
	stepMember(m, "working", 0)
	stepMember(m, "needs_you", 60_000)
	m.Reworking = true
	stepMember(m, "working", 120_000)
	stepMember(m, "done", 240_000)
	var kinds []string
	for _, s := range m.Segments {
		kinds = append(kinds, s.Kind)
	}
	if strings.Join(kinds, ",") != "work,wait,rework" || minutesIn(m, 240_000) != 3 || minutesIn(m, 240_000, "wait") != 1 {
		t.Fatal(kinds, minutesIn(m, 240_000), minutesIn(m, 240_000, "wait"))
	}
}

func TestMvp(t *testing.T) {
	seg := func(to int64) []Segment { return []Segment{{Kind: "work", From: 0, To: &to}} }
	a, b, c := testMember("alpha"), testMember("bravo"), testMember("charlie")
	a.Segments, a.Cost = seg(600_000), 2
	b.Segments, b.Cost = seg(300_000), 1
	c.Segments, c.Cost, c.Reworked = seg(100_000), 0.5, true
	mvp := mvpFrom([]*Member{a, b, c}, 1_000_000)
	if mvp == nil || mvp.Callsign != "bravo" || !slices.Contains(mvp.Why, "first_pass") {
		t.Fatal(mvp)
	}
	if mvpFrom(nil, 0) != nil {
		t.Fatal("no members, no MVP")
	}
}

func TestPickBase(t *testing.T) {
	f := func(x float64) *float64 { return &x }
	base := func(id string, local bool, load float64, tools ...string) *Base {
		return &Base{ID: id, Label: id, State: "online", Local: local, Slots: 4, Load: f(load), Tools: tools}
	}
	hq := base("", true, 0.9, "go", "node")
	mac1 := base("mac1", false, 0.1, "go", "node", "xcode")
	id := func(b *Base) string {
		if b == nil {
			return "<nil>"
		}
		return b.ID
	}
	full := *mac1
	full.Busy = 4
	for i, c := range []struct{ got, want string }{
		{id(pickBase("xcode", []*Base{hq, mac1}, nil)), "mac1"},
		{id(pickBase("xcode", []*Base{hq}, nil)), "<nil>"},
		{id(pickBase("go", []*Base{hq, mac1}, nil)), "mac1"},
		{id(pickBase("go", []*Base{hq, &full}, nil)), ""},
		{id(pickBase("go", []*Base{hq, mac1}, map[string]int{"mac1": 4})), ""},
	} {
		if c.got != c.want {
			t.Fatalf("case %d: %q, want %q", i, c.got, c.want)
		}
	}
	if slotsFor(f(4)) != 2 || slotsFor(f(18)) != 8 || slotsFor(nil) != 4 {
		t.Fatal("slots")
	}
}

// ── the service ──────────────────────────────────────────────────────

func TestScaffoldAndUndo(t *testing.T) {
	r := newRig(t)
	s := r.scaffold(obj("projectId", "p1"))
	if at(s, "name") != "shop squad" || at(s, "formation") != "pincer" {
		t.Fatal(s)
	}
	var rs, areas []string
	for _, sl := range list(at(s, "slots")) {
		rs = append(rs, at(sl, "unit.role").(string))
		if a, _ := at(sl, "area").(string); a != "" {
			areas = append(areas, a)
		}
		if at(sl, "recruit") != true {
			t.Fatal("every slot is a recruit")
		}
	}
	sort.Strings(areas)
	if strings.Join(rs, ",") != "cmd,sco,eng,eng,rev" || strings.Join(areas, ",") != "server,web" {
		t.Fatal(rs, areas)
	}
	if got := jstr(at(s, "objectives")); got != `[{"cmd":"go test ./...","dir":"server"},{"cmd":"npm test","dir":"web"}]` {
		t.Fatal(got)
	}
	if len(r.units()) != 5 {
		t.Fatal(len(r.units()))
	}
	// It survives a restart.
	if again := js(t, r.open("legion.json").Squads(jsonx.NewObject())); len(list(at(again, "squads"))) != 1 {
		t.Fatal(again)
	}
	light := r.scaffold(obj("squad", at(s, "id"), "template", "light"))
	if at(light, "formation") != "cover" || len(list(at(light, "slots"))) != 3 || len(r.units()) != 3 {
		t.Fatal(light)
	}
	u, err := r.svc.Undo(obj("squad", at(s, "id")))
	undone := must(t, u, err)
	var removed []string
	for _, x := range list(at(undone, "removed")) {
		removed = append(removed, x.(string))
	}
	sort.Strings(removed)
	if strings.Join(removed, ",") != "alpha,bravo,charlie" {
		t.Fatal(removed)
	}
	if len(list(at(js(t, r.svc.Squads(jsonx.NewObject())), "squads"))) != 0 || len(r.units()) != 0 {
		t.Fatal("undo takes it all back")
	}
}

func TestSecondScaffoldUsesVeterans(t *testing.T) {
	r := newRig(t)
	a := r.scaffold(obj("cwd", r.proj, "template", "light"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(a, "id"), "name", "mine")); err != nil {
		t.Fatal(err)
	}
	b := r.scaffold(obj("cwd", r.proj, "template", "light"))
	for _, sl := range list(at(b, "slots")) {
		if at(sl, "recruit") == true {
			t.Fatal("veterans, not recruits")
		}
	}
	if at(b, "name") != "shop squad" {
		t.Fatal(at(b, "name"))
	}
	if _, err := r.svc.Undo(obj("squad", at(b, "id"))); err != nil {
		t.Fatal(err)
	}
	if len(r.units()) != 3 {
		t.Fatal(len(r.units()))
	}
	_, err := r.svc.Undo(obj("squad", at(a, "id")))
	wantErr(t, err, "fresh scaffold")
}

// Two projects, one squad: a chat in the other project must not get it (X:
// @0x0000001b). A folder in the project, a link to it and a git worktree of
// it are the project.
func TestSquadOfAnotherProjectIsNotTaken(t *testing.T) {
	r := newRig(t)
	s := r.scaffold(obj("projectId", "p1"))
	id, name, cwd := at(s, "id"), at(s, "name").(string), at(s, "cwd").(string)
	other := filepath.Join(r.dir, "blog")
	tree := filepath.Join(r.dir, "shop-fix")
	near := cwd + "-old"
	for _, d := range []string{other, near, filepath.Join(tree, "server"), filepath.Join(cwd, ".git", "worktrees", "shop-fix")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+filepath.Join(cwd, ".git", "worktrees", "shop-fix")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{other, near, r.dir} {
		_, err := r.svc.Squad(obj("cwd", d))
		wantErr(t, err, "no squad for "+d)
		wantErr(t, err, name)
		_, err = r.svc.Deploy(context.Background(), obj("cwd", d, "task", "Write a post", "lead", "alma:t1"))
		wantErr(t, err, "no squad for "+d)
	}
	if n := len(list(at(must(t, func() any { v, _ := r.svc.Ops(obj()); return v }(), nil), "ops"))); n != 0 {
		t.Fatalf("%d operations started", n)
	}
	in := []string{cwd, filepath.Join(cwd, "server"), tree, filepath.Join(tree, "server")}
	link := filepath.Join(r.dir, "link")
	if os.Symlink(cwd, link) == nil {
		in = append(in, link, filepath.Join(link, "web"))
	}
	for _, d := range in {
		v, err := r.svc.Squad(obj("cwd", d))
		if at(must(t, v, err), "id") != id {
			t.Fatalf("%s: another squad", d)
		}
	}
	// By name from anywhere, and the only one for a caller that is nowhere.
	v, err := r.svc.Squad(obj("cwd", other, "squad", name))
	if at(must(t, v, err), "id") != id {
		t.Fatal("not by name")
	}
	v, err = r.svc.Squad(obj())
	if at(must(t, v, err), "id") != id {
		t.Fatal("not the only one")
	}
	// The other project gets its own.
	b := r.scaffold(obj("cwd", other))
	v, err = r.svc.Squad(obj("cwd", other))
	if at(b, "id") == id || at(must(t, v, err), "id") != at(b, "id") {
		t.Fatal("the other project has no squad of its own")
	}
}

func TestDeployAndWin(t *testing.T) {
	r := newRig(t)
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	id := at(s, "id")
	if _, err := r.svc.UpdateSquad(obj("squad", id, "objectives", arr("true", obj("cmd", "test -f go.mod", "dir", "server")))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(context.Background(), obj("squad", id, "task", "Ship it"))
	d := must(t, v, err)
	if at(d, "lead") != "alma:T1" || len(r.leads) != 1 || r.leads[0] != (leadCall{"alma:T1", "Ship it"}) {
		t.Fatal(at(d, "lead"), r.leads)
	}
	opID := at(d, "op.id").(string)
	if len(r.sentAlma) != 1 || !strings.Contains(r.sentAlma[0], `<legion-op id="`+opID+`">`) {
		t.Fatal(r.sentAlma)
	}
	_, err = r.svc.Deploy(context.Background(), obj("squad", id, "task", "again"))
	wantErr(t, err, "already in operation")

	v, err = r.svc.Debrief(context.Background(), obj("op", opID, "rework", "bravo"))
	res := must(t, v, err)
	for _, run := range list(at(res, "runs")) {
		if at(run, "ok") != true {
			t.Fatal(run)
		}
	}
	if at(res, "op.state") != "won" || at(res, "op.mvp") != "bravo" || !strings.Contains(at(res, "text").(string), "won") {
		t.Fatal(res)
	}
	promos := at(res, "op.promotions").(map[string]any)
	if len(promos) != 3 {
		t.Fatal(promos)
	}
	for _, p := range promos {
		if p != 1.0 {
			t.Fatal(promos)
		}
	}
	for _, u := range r.units() {
		if at(u, "rankName") != "Corporal" {
			t.Fatal(u)
		}
	}
}

func TestFailingObjectiveThenEnd(t *testing.T) {
	r := newRig(t)
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "objectives", arr("echo boom; exit 3"))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(context.Background(), obj("squad", at(s, "id"), "task", "Fix it", "lead", "herdr:hc:t1", "self", true))
	d := must(t, v, err)
	if len(r.sentAlma) != 0 || !strings.Contains(at(d, "brief").(string), "Task: Fix it") {
		t.Fatal(d)
	}
	v, err = r.svc.Debrief(context.Background(), obj("lead", "herdr:hc:t1"))
	res := must(t, v, err)
	if at(res, "op.state") != "active" || at(res, "runs.0.ok") != false || at(res, "runs.0.code") != 3.0 {
		t.Fatal(res)
	}
	if !strings.Contains(at(res, "runs.0.tail").(string), "boom") || !strings.Contains(at(res, "text").(string), "1 of 1 objectives failed") {
		t.Fatal(res)
	}
	v, err = r.svc.Debrief(context.Background(), obj("op", at(d, "op.id"), "end", "blocked on API keys", "lost", true))
	if end := must(t, v, err); at(end, "op.state") != "lost" || !strings.Contains(at(end, "text").(string), "ended as lost") {
		t.Fatal(end)
	}
	for _, u := range r.units() {
		if at(u, "stats.ops") != 1.0 || at(u, "stats.wins") != 0.0 {
			t.Fatal(u)
		}
	}
	// --end alone: stopped by hand, neither won nor lost; the record is untouched.
	v, err = r.svc.Deploy(context.Background(), obj("squad", at(s, "id"), "task", "Try again", "lead", "herdr:hc:t1", "self", true))
	d = must(t, v, err)
	v, err = r.svc.Debrief(context.Background(), obj("op", at(d, "op.id"), "end", "plan changed"))
	if end := must(t, v, err); at(end, "op.state") != "ended" || !strings.Contains(at(end, "text").(string), "not counted as lost") {
		t.Fatal(end)
	}
	for _, u := range r.units() {
		if at(u, "stats.ops") != 1.0 || at(u, "stats.wins") != 0.0 {
			t.Fatal(u)
		}
	}
}

func TestObjectiveTimeoutKills(t *testing.T) {
	r := newRig(t)
	var killed atomic.Int64
	r.svc.opts.ObjectiveTimeout = 50 * time.Millisecond
	r.svc.opts.Kill = func(pid int) {
		killed.Store(int64(pid))
		killObjective(pid) // our own child, started just now
	}
	run := r.svc.runObjective(r.proj, Objective{Cmd: "sleep 5"})
	if killed.Load() == 0 || run.OK || run.Code != nil {
		t.Fatal(run)
	}
	missing := r.svc.runObjective(r.proj, Objective{Cmd: "true", Dir: "nope"})
	if missing.OK || missing.Code == nil || *missing.Code != 127 {
		t.Fatal(missing)
	}
}

func TestObjectivesStayInside(t *testing.T) {
	r := newRig(t)
	s := r.scaffold(obj("projectId", "p1"))
	_, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "objectives", arr(obj("cmd", "ls", "dir", "../x"))))
	wantErr(t, err, "inside the project")
}

var battlePlan = `{"rounds":[{"title":"Interfaces","tasks":[{"callsign":"charlie","what":"API types","area":"server","est":10}]},{"title":"Build","tasks":[{"callsign":"charlie","what":"handlers","area":"server"},{"callsign":"delta","what":"pages","area":"web"}]}],"conflicts":[{"path":"shared/types.ts","callsigns":["charlie","delta"]}]}`

func TestBattle(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "objectives", arr("true"))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
	d := must(t, v, err)
	opID := at(d, "op.id").(string)
	var cs, dirs []string
	for _, m := range list(at(d, "op.members")) {
		cs = append(cs, at(m, "callsign").(string))
	}
	for _, reg := range list(at(d, "op.board.regions")) {
		dirs = append(dirs, at(reg, "dir").(string))
		if at(reg, "scouted") == true {
			t.Fatal("not scouted yet")
		}
	}
	sort.Strings(dirs)
	if at(d, "op.phase") != "briefing" || strings.Join(cs, ",") != "bravo,charlie,delta,echo" || strings.Join(dirs, ",") != "server,web" {
		t.Fatal(at(d, "op.phase"), cs, dirs)
	}

	// Only the scout may start before the go.
	_, err = r.svc.Spawn(ctx, obj("op", opID, "callsign", "charlie", "text", "go"))
	wantErr(t, err, "briefing is not confirmed")
	v, err = r.svc.Spawn(ctx, obj("op", opID, "callsign", "bravo", "text", "Map the code"))
	if sc := must(t, v, err); at(sc, "n") != 1.0 || at(sc, "callsign") != "bravo" || at(sc, "title") != "Bravo: Map the code" {
		t.Fatal(sc)
	}
	if b := r.spawned[0]; b.Val("lead") != "alma:T1" || b.Val("agent") != "claude" || b.Val("cwd") != r.proj || b.Val("newWorkspace") != true {
		t.Fatal(string(jsonx.Marshal(b)))
	}
	if _, err := r.svc.Scouted(obj("op", opID, "files", 120.0, "dirs", arr("server"))); err != nil {
		t.Fatal(err)
	}
	if at(find(at(r.op(opID), "op.board.regions"), "dir", "server"), "scouted") != true {
		t.Fatal("server scouted")
	}

	v, err = r.svc.Plan(obj("op", opID, "plan", battlePlan))
	p := must(t, v, err)
	if at(p, "wait") != true || len(list(at(p, "op.rounds"))) != 2 || at(p, "op.estimate.minutes").(float64) <= 10 {
		t.Fatal(p)
	}
	if r.pushes[len(r.pushes)-1][0] != "shop squad" {
		t.Fatal(r.pushes)
	}
	_, err = r.svc.NextRound(obj("op", opID))
	wantErr(t, err, "briefing")

	// The user picks an owner for the conflict and says go; the commander hears it.
	_, err = r.svc.Confirm(obj("op", opID, "choices", obj("c1", "owner:zulu")))
	wantErr(t, err, "not a choice")
	v, err = r.svc.Confirm(obj("op", opID, "choices", obj("c1", "owner:charlie")))
	if g := must(t, v, err); at(g, "op.phase") != "battle" {
		t.Fatal(g)
	}
	r.svc.FlushTells(ctx)
	if told := r.lastTold(); !strings.Contains(told, "GO") || !strings.Contains(told, "shared/types.ts: only Charlie changes it") {
		t.Fatal(told)
	}

	v, err = r.svc.NextRound(obj("op", opID))
	if rd := must(t, v, err); at(rd, "round") != 1.0 || at(rd, "title") != "Interfaces" {
		t.Fatal(rd)
	}
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", "charlie", "text", "API types")); err != nil {
		t.Fatal(err)
	}
	if got := jsonx.ToString(r.spawned[len(r.spawned)-1].Val("brief")); !strings.Contains(got, `alma legion report "<one line>"`) {
		t.Fatalf("spawn brief lacks direct report hint: %q", got)
	}
	// Member can report directly from its own ref without --op or callsign,
	// and cannot impersonate another member or run commander-only commands.
	if _, err := r.svc.Report(obj("ref", "herdr:p2", "text", "Halfway through API types", "dir", "server", "progress", 0.5)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Report(obj("lead", "herdr:p2", "callsign", "Charlie", "text", "Schema done")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Report(obj("op", opID, "ref", "herdr:p2", "text", "Tests written")); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.Report(obj("ref", "herdr:p2", "callsign", "delta", "text", "spoof"))
	wantErr(t, err, "report only for your own callsign")
	_, err = r.svc.Report(obj("op", opID, "ref", "herdr:p2", "callsign", "delta", "text", "spoof"))
	wantErr(t, err, "report only for your own callsign")
	_, err = r.svc.Take(obj("lead", "herdr:p2", "callsign", "charlie", "dir", "server"))
	wantErr(t, err, "which operation")
	if pr := at(r.op(opID), "progress.charlie"); pr != 0.5 {
		t.Fatalf("progress.charlie = %v, want 0.5", pr)
	}
	// Commander can still report on behalf of any member with ref + --op.
	if _, err := r.svc.Report(obj("op", opID, "ref", "alma:T1", "callsign", "charlie", "text", "Commander relay")); err != nil {
		t.Fatal(err)
	}
	feed := list(at(r.op(opID), "op.feed"))
	if last := feed[len(feed)-1]; at(last, "kind") != "report" || at(last, "who") != "charlie" || at(last, "text") != "Commander relay" {
		t.Fatalf("unexpected last feed item: %v", last)
	}
	_, err = r.svc.Spawn(ctx, obj("op", opID, "callsign", "charlie", "text", "again"))
	wantErr(t, err, "already at work")

	// Lead reports the children's states: working, then waiting on the user.
	r.setChild(1, "working", nil)
	r.tick()
	o := r.op(opID)
	if at(find(at(o, "op.members"), "callsign", "charlie"), "state") != "working" || at(find(at(o, "op.board.regions"), "dir", "server"), "state") != "active" {
		t.Fatal(o)
	}
	q := "Which auth header?"
	r.setChild(1, "needs_you", &q)
	r.tick()
	o = r.op(opID)
	ask := find(at(o, "op.asks"), "auto", true)
	if at(ask, "from") != "charlie" || at(ask, "text") != q || r.pushes[len(r.pushes)-1][1] != q {
		t.Fatal(ask, r.pushes)
	}
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", at(ask, "id"), "answer", "Bearer")); err != nil {
		t.Fatal(err)
	}
	if last := r.sentTo[len(r.sentTo)-1]; last != [2]string{"herdr:p2", "Bearer"} {
		t.Fatal(last)
	}
	r.setChild(1, "working", nil)
	r.tick()

	// Spend from Lead; the commander's own counts too.
	r.mu.Lock()
	r.costs["herdr:p2"] = 1.25
	r.costs["alma:T1"] = 0.5
	r.mu.Unlock()
	r.tick()
	if c := at(r.op(opID), "op.cost"); c != 1.75 {
		t.Fatal(c)
	}

	if _, err := r.svc.Take(obj("op", opID, "callsign", "charlie", "dir", "server", "tests", "38/38")); err != nil {
		t.Fatal(err)
	}
	if pr := at(r.op(opID), "progress.charlie"); pr != 1.0 {
		t.Fatal(pr)
	}
	if _, err := r.svc.Lesson(obj("op", opID, "callsign", "charlie", "text", "Run go vet before handing in")); err != nil {
		t.Fatal(err)
	}
	if l := at(r.unitBy("charlie"), "lessons.0.text"); l != "Run go vet before handing in" {
		t.Fatal(l)
	}

	r.setChild(1, "done", nil)
	r.now.Add(9 * 60_000)
	r.tick()
	v, err = r.svc.Debrief(ctx, obj("op", opID))
	res := must(t, v, err)
	if at(res, "op.state") != "won" || at(res, "op.mvp") != "charlie" {
		t.Fatal(at(res, "op.state"), at(res, "op.mvp"))
	}
	if got := jstr(at(res, "op.changes")); got != `{"branches":["legion/bravo"],"files":7}` {
		t.Fatal(got)
	}
	charlie := r.unitBy("charlie")
	if len(list(at(charlie, "history"))) != 1 || at(charlie, "history.0.won") != true || at(charlie, "history.0.cost") != 1.25 || at(charlie, "history.0.reworks") != 1.0 {
		t.Fatal(at(charlie, "history"))
	}
	if at(charlie, "stats.cost") != 1.25 || len(list(at(charlie, "pendingPerk.options"))) == 0 {
		t.Fatal(charlie)
	}
	v, err = r.svc.Perk(obj("unit", "charlie", "choice", at(charlie, "pendingPerk.options.0.id")))
	picked := must(t, v, err)
	if len(list(at(picked, "abilities"))) != 1 || at(picked, "pendingPerk") != nil {
		t.Fatal(picked)
	}
	// The commander gets its share of the bill.
	if c := at(find(r.units(), "role", "cmd"), "history.0.cost"); c != 0.5 {
		t.Fatal(c)
	}
	// The battle is over: nothing to watch.
	r.svc.mu.Lock()
	running := r.svc.timer != nil
	r.svc.mu.Unlock()
	r.tick()
	r.svc.mu.Lock()
	stopped := r.svc.timer == nil
	r.svc.mu.Unlock()
	if !running || !stopped {
		t.Fatal("the watch stops with the last operation", running, stopped)
	}
}

// After the go nobody is asked for a second one: a plan filed again goes on
// from the round under way (X: @Gordo_Cheung).
func TestPlanAgainAfterTheGo(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1"))
	v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
	opID := at(must(t, v, err), "op.id").(string)
	file := func(plan string) any {
		t.Helper()
		v, err := r.svc.Plan(obj("op", opID, "plan", plan))
		return must(t, v, err)
	}
	next := func() any {
		t.Helper()
		v, err := r.svc.NextRound(obj("op", opID))
		return must(t, v, err)
	}
	// Before the go a new plan still waits for it.
	for range 2 {
		if p := file(battlePlan); at(p, "wait") != true || at(p, "changed") != nil {
			t.Fatal(p)
		}
	}
	if v, err := r.svc.Confirm(obj("op", opID, "choices", obj("c1", "owner:charlie"))); err != nil {
		t.Fatal(v, err)
	}
	pushed := len(r.pushes)

	// `alma legion go --plan` files the plan it waited with once more.
	if p := file(battlePlan); at(p, "wait") != false || at(p, "next") != "Interfaces" || at(p, "op.phase") != "battle" ||
		at(p, "op.conflicts.0.choice") != "owner:charlie" {
		t.Fatal(p)
	}
	if rd := next(); at(rd, "title") != "Interfaces" {
		t.Fatal(rd)
	}
	started := at(r.op(opID), "op.rounds.0.startedAt")

	// Only what is left, with a round more; the started one stays.
	p := file(`{"rounds":[{"title":"Build","tasks":[{"callsign":"delta","what":"pages, dark too","area":"web"}]},{"title":"Polish","tasks":[{"callsign":"charlie","what":"errors"}]}],"conflicts":[{"path":"web/theme.css","callsigns":["charlie","delta"]},{"path":"shared/types.ts","callsigns":["delta","charlie"]}]}`)
	if at(p, "wait") != false || at(p, "changed") != true || at(p, "next") != "Build" || len(list(at(p, "op.rounds"))) != 3 ||
		at(p, "op.round") != 1.0 || started == nil || at(p, "op.rounds.0.startedAt") != started {
		t.Fatal(p)
	}
	if at(p, "op.conflicts.0.choice") != nil || at(p, "op.conflicts.1.choice") != "owner:charlie" {
		t.Fatal(at(p, "op.conflicts"))
	}
	if rd := next(); at(rd, "round") != 2.0 || at(rd, "title") != "Build" || at(rd, "tasks.0.what") != "pages, dark too" {
		t.Fatal(rd)
	}
	// The whole plan again, started rounds and all.
	p = file(`{"rounds":[{"title":"interfaces","tasks":[{"callsign":"charlie","what":"API types"}]},{"title":"Build","tasks":[{"callsign":"delta","what":"pages"}]},{"title":"Release","tasks":[{"callsign":"charlie","what":"notes"}]}]}`)
	if at(p, "next") != "Release" || len(list(at(p, "op.rounds"))) != 3 || at(p, "op.rounds.0.endedAt") == nil {
		t.Fatal(p)
	}
	// Nothing new in it: the commander is told so, not sent into an error.
	if p = file(`{"rounds":[{"title":"Build","tasks":[{"callsign":"delta","what":"pages"}]}]}`); at(p, "changed") != true || at(p, "next") != nil {
		t.Fatal(p)
	}
	if len(r.pushes) != pushed {
		t.Fatal("the user was called for a go they gave", r.pushes[pushed:])
	}
}

func TestReplanned(t *testing.T) {
	round := func(title, who, what string) *Round {
		return &Round{Title: title, Tasks: []PlanTask{{Callsign: who, What: what}}}
	}
	titles := func(rs []*Round) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Title+":"+r.Tasks[0].What)
		}
		return strings.Join(out, " ")
	}
	old := []*Round{round("Round 1", "bravo", "a"), round("Round 2", "bravo", "b"), round("Round 3", "bravo", "c")}
	for _, c := range []struct {
		started int
		plan    []*Round
		want    string
	}{
		{0, []*Round{round("X", "bravo", "x")}, "X:x"},
		// Rounds without a title are named by their place, which says nothing.
		{2, []*Round{round("Round 1", "bravo", "c2")}, "Round 1:a Round 2:b Round 1:c2"},
		{2, []*Round{round("Round 1", "bravo", "a"), round("Round 2", "bravo", "b"), round("Round 3", "bravo", "c2")}, "Round 1:a Round 2:b Round 3:c2"},
		{2, []*Round{round("Round 1", "bravo", "b"), round("Round 2", "bravo", "d")}, "Round 1:a Round 1:b Round 2:d"},
		{9, nil, "Round 1:a Round 2:b Round 3:c"},
	} {
		if got := titles(replanned(old, c.started, c.plan)); got != c.want {
			t.Errorf("%d started: %s, want %s", c.started, got, c.want)
		}
	}
	if titles(old) != "Round 1:a Round 2:b Round 3:c" {
		t.Error("the old plan was written to", titles(old))
	}
}

func TestBusyCommanderGetsOneMessage(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
	d := must(t, v, err)
	opID := at(d, "op.id")
	if at(d, "op.phase") != "battle" {
		t.Fatal(at(d, "op.phase"))
	}
	r.busy.Store(true)
	if _, err := r.svc.Pause(obj("op", opID, "paused", true)); err != nil {
		t.Fatal(err)
	}
	_, err = r.svc.Spawn(ctx, obj("op", opID, "callsign", "bravo", "text", "x"))
	wantErr(t, err, "paused")
	if _, err := r.svc.Pause(obj("op", opID, "paused", false)); err != nil {
		t.Fatal(err)
	}
	r.svc.FlushTells(ctx)
	if len(r.told) != 0 || len(r.svc.PendingTells("alma:T1")) != 2 {
		t.Fatal(r.told, r.svc.PendingTells("alma:T1"))
	}
	r.busy.Store(false)
	r.svc.FlushTells(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.told) != 1 || !strings.Contains(r.told[0][1], "paused") || !strings.Contains(r.told[0][1], "lifted") {
		t.Fatal(r.told)
	}
}

func TestOverBudget(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("budget", 1.0, "confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
	opID := at(must(t, v, err), "op.id").(string)
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", "bravo", "text", "work")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.costs["herdr:p1"] = 2
	r.mu.Unlock()
	r.tick()
	o := r.op(opID)
	ask := find(at(o, "op.asks"), "kind", "budget")
	if at(o, "op.paused") != true || jstr(at(ask, "options")) != `["raise","end"]` {
		t.Fatal(o)
	}
	if at(ask, "text") != "Over budget: $2.00 of $1." {
		t.Fatal(at(ask, "text"))
	}
	if _, err := r.svc.Answer(ctx, obj("op", opID, "ask", at(ask, "id"), "answer", "raise")); err != nil {
		t.Fatal(err)
	}
	o = r.op(opID)
	if at(o, "op.paused") == true || at(o, "squad.orders.budget") != 3.0 {
		t.Fatal(at(o, "op.paused"), at(o, "squad.orders.budget"))
	}
}

func TestSwapReinforceWithdraw(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1"))
	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	sv, err := r.svc.Recruit(obj("role", "eng", "agent", "codex"))
	spare := must(t, sv, err)
	v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
	d := must(t, v, err)
	opID := at(d, "op.id")
	if at(d, "op.phase") != "briefing" { // a scout means a briefing
		t.Fatal(at(d, "op.phase"))
	}
	planObj, _ := jsonx.Parse([]byte(battlePlan))
	if _, err := r.svc.Plan(obj("op", opID, "plan", planObj)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Swap(obj("op", opID, "callsign", "charlie", "model", "opus")); err != nil {
		t.Fatal(err)
	}
	if m := at(find(at(r.op(opID.(string)), "op.members"), "callsign", "charlie"), "model"); m != "opus" {
		t.Fatal(m)
	}
	if _, err := r.svc.Swap(obj("op", opID, "callsign", "delta", "unit", at(spare, "callsign"))); err != nil {
		t.Fatal(err)
	}
	o := r.op(opID.(string))
	if at(find(at(o, "op.members"), "callsign", "delta"), "state") != "withdrawn" || find(at(o, "op.rounds.1.tasks"), "callsign", at(spare, "callsign")) == nil {
		t.Fatal(o)
	}
	if _, err := r.svc.Reinforce(obj("op", opID, "callsign", "charlie")); err != nil {
		t.Fatal(err)
	}
	helper := find(at(r.op(opID.(string)), "op.members"), "reinforces", "charlie")
	if helper == nil {
		t.Fatal("no reinforcement")
	}
	if _, err := r.svc.Withdraw(ctx, obj("op", opID, "callsign", at(helper, "callsign"))); err != nil {
		t.Fatal(err)
	}
	if st := at(find(at(r.op(opID.(string)), "op.members"), "callsign", at(helper, "callsign")), "state"); st != "withdrawn" {
		t.Fatal(st)
	}
}

func TestExportImportUnit(t *testing.T) {
	r := newRig(t)
	r.scaffold(obj("projectId", "p1", "template", "light"))
	fv, err := r.svc.ExportUnit(obj("unit", "bravo"))
	if err != nil {
		t.Fatal(err)
	}
	file := fv.(*jsonx.Object)
	if file.Val("legionUnit") != 1 || file.Has("id") {
		t.Fatal(string(jsonx.Marshal(file)))
	}
	// The file goes through JSON, as it does between computers.
	parsed, _ := jsonx.Parse(jsonx.Marshal(file))
	v, err := r.svc.ImportUnit(obj("unit", parsed))
	u := must(t, v, err)
	if at(u, "callsign") == "bravo" || at(u, "role") != "eng" {
		t.Fatal(u)
	}
	_, err = r.svc.ImportUnit(obj("unit", obj("callsign", "x")))
	wantErr(t, err, "not a Legion unit")
}

func TestBases(t *testing.T) {
	r := newRig(t)
	r.local = obj("label", "HQ", "cores", 16.0, "load", 0.2, "memUsed", 1.0, "memTotal", 2.0, "tools", arr("go"))
	b := js(t, r.open("l2.json").Bases(context.Background()))
	if at(b, "bases.0.label") != "HQ" || at(b, "bases.0.local") != true || at(b, "bases.0.cores") != 16.0 || jstr(at(b, "bases.0.tools")) != `["go"]` {
		t.Fatal(b)
	}
	if at(b, "bases.0.slots").(float64) <= 1 {
		t.Fatal(at(b, "bases.0.slots"))
	}
}

func TestRoutes(t *testing.T) {
	r := newRig(t)
	reg := router.New("")
	r.svc.Register(reg, "herdr")
	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rt := reg.Lookup(req)
		if rt == nil {
			t.Fatalf("no route %s %s", method, path)
		}
		rec := httptest.NewRecorder()
		if err := rt.Handler(rec, req, []byte(body), false); err != nil {
			t.Fatal(err)
		}
		return rec.Code, rec.Body.String()
	}
	if code, b := do("POST", "/api/legion/scaffold", `{"projectId":"p1","template":"light"}`); code != 201 || !strings.Contains(b, `"name":"shop squad"`) {
		t.Fatalf("scaffold: %d %s", code, b)
	}
	if code, b := do("GET", "/api/legion/roster", ""); code != 200 || !strings.Contains(b, `"units"`) {
		t.Fatalf("roster: %d %s", code, b)
	}
	if code, b := do("POST", "/api/legion/deploy", `{"task":"Ship it"}`); code != 201 || !strings.Contains(b, `"lead":"alma:T1"`) {
		t.Fatalf("deploy: %d %s", code, b)
	}
	if code, b := do("GET", "/api/legion/op?lead=alma:T1", ""); code != 200 || !strings.Contains(b, `"progress"`) {
		t.Fatalf("op: %d %s", code, b)
	}
	if code, b := do("GET", "/api/legion/op?op=nope", ""); code != 404 || b != `{"error":"no operation here"}` {
		t.Fatalf("no op: %d %s", code, b)
	}
	if code, b := do("POST", "/api/legion/followup", `{"lead":"alma:T1","kind":"x"}`); code != 400 || !strings.Contains(b, "merge or retro") {
		t.Fatalf("followup: %d %s", code, b)
	}
	if code, _ := do("POST", "/api/legion/deploy", `{bad`); code != 400 {
		t.Fatalf("bad JSON: %d", code)
	}
	if code, b := do("GET", "/api/legion/active", ""); code != 200 || !strings.Contains(b, `"ops":[{`) {
		t.Fatalf("active: %d %s", code, b)
	}
	if code, b := do("GET", "/api/legion/bases", ""); code != 200 || !strings.Contains(b, `"label":"This computer"`) {
		t.Fatalf("bases: %d %s", code, b)
	}
}

func TestOldOperationGetsAMap(t *testing.T) {
	r := newRig(t)
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	v, err := r.svc.Deploy(context.Background(), obj("squad", at(s, "id"), "task", "Ship it"))
	opID := at(must(t, v, err), "op.id").(string)
	r.svc.mu.Lock()
	op := r.svc.st.Ops[0]
	owners := map[string]string{}
	for _, reg := range op.Board.Regions {
		owners[reg.Dir] = ""
	}
	op.Members[0].Area = "web"
	owners["web"] = op.Members[0].Callsign
	op.Board = nil // as a build before the battle map saved it
	r.svc.save()
	r.svc.mu.Unlock()
	r.svc.Stop()

	r.svc = r.open("legion.json")
	r.svc.Start()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.svc.mu.Lock()
		b := r.svc.st.Ops[0].Board
		r.svc.mu.Unlock()
		if b != nil && len(b.Regions) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no map")
		}
		time.Sleep(10 * time.Millisecond)
	}
	regions := list(at(r.op(opID), "op.board.regions"))
	if len(regions) != len(owners) {
		t.Fatal(regions, owners)
	}
	for _, reg := range regions {
		owner, _ := at(reg, "owner").(string)
		dir, _ := at(reg, "dir").(string)
		if want := owners[dir]; owner != want {
			t.Fatal(reg, owners)
		}
	}
}

func TestRecruitAndUpdateValidateAgentAndSupportOmp(t *testing.T) {
	r := newRig(t)
	v, err := r.svc.Recruit(obj("role", "eng", "agent", "omp", "callsign", "omega"))
	if err != nil {
		t.Fatalf("recruit omp: %v", err)
	}
	u := js(t, v)
	if at(u, "agent") != "omp" {
		t.Fatalf("agent = %v, want omp", at(u, "agent"))
	}
	if _, err := r.svc.Recruit(obj("role", "eng", "agent", "bogus")); err == nil {
		t.Fatal("expected error for unknown agent on recruit")
	}
	if _, err := r.svc.UpdateUnit(obj("unit", "omega", "agent", "bogus")); err == nil {
		t.Fatal("expected error for unknown agent on update")
	}
	if _, err := r.svc.Recruit(obj("role", "wizard", "agent", "omp")); err == nil {
		t.Fatal("expected error for unknown role on recruit")
	}
}

// A callsign may be written in any language (X: KoKoQwQ46); what a chat's
// title, a command or a choice would read as something else is refused.
func TestCallsignsInAnyLanguage(t *testing.T) {
	r := newRig(t)
	v, err := r.svc.Recruit(obj("role", "eng", "agent", "claude", "callsign", " 小明 "))
	if u := must(t, v, err); at(u, "callsign") != "小明" {
		t.Fatalf("recruited as %v", at(u, "callsign"))
	}
	v, err = r.svc.Recruit(obj("role", "eng", "agent", "claude", "callsign", "Éloïse-2"))
	if u := must(t, v, err); at(u, "callsign") != "éloïse-2" {
		t.Fatalf("recruited as %v", at(u, "callsign"))
	}
	v, err = r.svc.UpdateUnit(obj("unit", "éloïse-2", "callsign", "たろう"))
	if u := must(t, v, err); at(u, "callsign") != "たろう" {
		t.Fatalf("renamed to %v", at(u, "callsign"))
	}
	_, err = r.svc.UpdateUnit(obj("unit", "たろう", "callsign", "小明"))
	wantErr(t, err, "小明 is already on the roster")
	_, err = r.svc.Recruit(obj("role", "eng", "agent", "claude", "callsign", "小明"))
	wantErr(t, err, "小明 is already on the roster")
	for _, bad := range []string{"小 明", "小/明", "小:明", "-明", "1号", "\"明\"", "明\n明", strings.Repeat("明", 25)} {
		_, err = r.svc.Recruit(obj("role", "eng", "agent", "claude", "callsign", bad))
		wantErr(t, err, "a callsign is up to 24 letters")
		_, err = r.svc.UpdateUnit(obj("unit", "たろう", "callsign", bad))
		wantErr(t, err, "a callsign is up to 24 letters")
	}
	c := &Conflict{ID: "c1", Path: "a.ts", Callsigns: []string{"小明", "たろう"}}
	for v, want := range map[string]bool{"owner:小明": true, "first:たろう": true, "owner:小红": false, "owner:小明:x": false, "ignore": true} {
		if isConflictChoice(v, c) != want {
			t.Errorf("isConflictChoice(%q) = %v", v, !want)
		}
	}
	if c.Choice = "owner:小明"; conflictOrder(c) != "a.ts: only 小明 changes it; the others ask 小明 for what they need there." {
		t.Error(conflictOrder(c))
	}
}

func TestOrdersBaseLocalOverridesStaleUnitComputerAndPlanLocalClearsBase(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	// Attach a stale remote computer to a non-commander unit.
	var engCallsign string
	for _, sl := range list(at(s, "slots")) {
		if at(sl, "unit.role") != "cmd" {
			engCallsign = at(sl, "unit.callsign").(string)
			break
		}
	}
	if _, err := r.svc.UpdateUnit(obj("unit", engCallsign, "computer", obj("id", "c1", "label", "RemoteBox"))); err != nil {
		t.Fatal(err)
	}
	// Pinning squad orders.base to "local" normalizes to "here" and keeps members local on deploy.
	uv, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("base", "local", "confirmBrief", false)))
	updated := must(t, uv, err)
	if at(updated, "orders.base") != "here" {
		t.Fatalf("orders.base = %v, want here", at(updated, "orders.base"))
	}
	dv, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Local probe", "lead", "herdr:hc:t1", "self", true))
	d := must(t, dv, err)
	opID := at(d, "op.id")
	for _, m := range list(at(d, "op.members")) {
		if b, _ := at(m, "base").(string); b != "" {
			t.Fatalf("member %v got base %q despite orders.base=local", at(m, "callsign"), b)
		}
	}
	// Plan setting a remote base then overriding with "local" clears m.Base cleanly.
	plan1 := obj("rounds", arr(obj("title", "R1", "tasks", arr(obj("callsign", engCallsign, "what", "check", "base", "RemoteBox")))))
	pv1, err := r.svc.Plan(obj("op", opID, "plan", plan1))
	p1 := must(t, pv1, err)
	if got, _ := at(p1, "op.members.0.base").(string); got != "RemoteBox" {
		t.Fatalf("plan1 base = %q, want RemoteBox", got)
	}
	plan2 := obj("rounds", arr(obj("title", "R1", "tasks", arr(obj("callsign", engCallsign, "what", "check", "base", "local")))))
	pv2, err := r.svc.Plan(obj("op", opID, "plan", plan2))
	p2 := must(t, pv2, err)
	if got, _ := at(p2, "op.members.0.base").(string); got != "" {
		t.Fatalf("plan2 base = %q, want empty (local)", got)
	}
}

// A soldier keeps its own model and thinking effort and is spawned with them;
// changing its agent drops an effort the new agent may not take (Discord: jym).
func TestUnitEffortIsKeptAndSpawned(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	var eng string
	for _, sl := range list(at(s, "slots")) {
		if at(sl, "unit.role") != "cmd" {
			eng = at(sl, "unit.callsign").(string)
			break
		}
	}
	uv, err := r.svc.UpdateUnit(obj("unit", eng, "agent", "codex", "model", "gpt-5", "effort", "high"))
	u := must(t, uv, err)
	if at(u, "model") != "gpt-5" || at(u, "effort") != "high" {
		t.Fatalf("unit = %v", u)
	}
	rv, err := r.svc.Recruit(obj("role", "eng", "agent", "claude", "callsign", "kilo", "model", "opus", "effort", "max"))
	if k := must(t, rv, err); at(k, "effort") != "max" {
		t.Fatalf("recruit effort = %v", at(k, "effort"))
	}
	kv, err := r.svc.UpdateUnit(obj("unit", "kilo", "agent", "pi"))
	if k := must(t, kv, err); at(k, "effort") != nil {
		t.Fatalf("effort after agent change = %v, want none", at(k, "effort"))
	}
	kv, err = r.svc.UpdateUnit(obj("unit", "kilo", "effort", "low"))
	if k := must(t, kv, err); at(k, "effort") != "low" {
		t.Fatalf("effort = %v, want low", at(k, "effort"))
	}
	kv, err = r.svc.UpdateUnit(obj("unit", "kilo", "effort", ""))
	if k := must(t, kv, err); at(k, "effort") != nil {
		t.Fatalf("cleared effort = %v", at(k, "effort"))
	}

	if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	dv, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Effort probe", "lead", "herdr:hc:t1", "self", true))
	d := must(t, dv, err)
	opID := at(d, "op.id")
	found := false
	for _, m := range list(at(d, "op.members")) {
		if at(m, "callsign") == eng {
			found = true
			if at(m, "effort") != "high" || at(m, "model") != "gpt-5" {
				t.Fatalf("member = %v", m)
			}
		}
	}
	if !found {
		t.Fatalf("no member %s", eng)
	}
	plan := obj("rounds", arr(obj("title", "R1", "tasks", arr(obj("callsign", eng, "what", "probe")))))
	if _, err := r.svc.Plan(obj("op", opID, "plan", plan)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Spawn(ctx, obj("op", opID, "callsign", eng, "text", "probe")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	b := r.spawned[len(r.spawned)-1]
	r.mu.Unlock()
	if jsonx.ToString(b.Val("effort")) != "high" || jsonx.ToString(b.Val("model")) != "gpt-5" || jsonx.ToString(b.Val("agent")) != "codex" {
		t.Fatalf("spawn body effort=%v model=%v agent=%v", b.Val("effort"), b.Val("model"), b.Val("agent"))
	}
}

// A squad of a folder that is no project: its Alma members work in the
// folder's project, not in the default workspace (X: @Gordo_Cheung).
func TestAlmaMembersInTheFoldersProject(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	dir := filepath.Join(r.dir, "notes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   *jsonx.Object
		want string
	}{{obj("projectId", "p1"), "p1"}, {obj("cwd", dir), "of:notes"}} {
		s := r.scaffold(c.at)
		if _, err := r.svc.UpdateSquad(obj("squad", at(s, "id"), "orders", obj("confirmBrief", false))); err != nil {
			t.Fatal(err)
		}
		for _, sl := range list(at(s, "slots")) {
			if _, err := r.svc.UpdateUnit(obj("unit", at(sl, "unitId"), "agent", "alma")); err != nil {
				t.Fatal(err)
			}
		}
		v, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Ship it"))
		d := must(t, v, err)
		r.mu.Lock()
		got := r.threads
		r.threads = nil
		r.mu.Unlock()
		if len(got) != 1 || got[0] != c.want {
			t.Fatalf("the commander's chat is in %q, want %q", got, c.want)
		}
		scout := ""
		for _, m := range list(at(d, "op.members")) {
			if at(m, "role") == "sco" {
				scout, _ = at(m, "callsign").(string)
			}
		}
		if _, err := r.svc.Spawn(ctx, obj("op", at(d, "op.id"), "callsign", scout, "text", "Look around")); err != nil {
			t.Fatal(err)
		}
		r.mu.Lock()
		sent := r.spawned[len(r.spawned)-1]
		r.mu.Unlock()
		if sent.Val("agent") != "alma" || sent.Val("projectId") != c.want {
			t.Fatalf("the member started as %v in %v, want %q", sent.Val("agent"), sent.Val("projectId"), c.want)
		}
	}
}

func TestOpencodeAgentInRecruitUpdateScaffoldAndSpawn(t *testing.T) {
	r := newRig(t)
	h := r.svc.host
	h.InstalledAgents = func(context.Context) ([]string, error) { return []string{"omp", "opencode"}, nil }
	s2 := New(Options{File: filepath.Join(r.dir, "opencode.json"), Host: h, Now: r.now.Load, Tick: time.Hour, Kill: noKill, Git: noGit})
	t.Cleanup(s2.Stop)

	rv, err := s2.Recruit(obj("role", "eng", "agent", "opencode", "callsign", "omega", "model", "anthropic/claude-sonnet-5-5"))
	if err != nil {
		t.Fatalf("recruit opencode: %v", err)
	}
	u := js(t, rv)
	if at(u, "agent") != "opencode" || at(u, "model") != "anthropic/claude-sonnet-5-5" {
		t.Fatalf("recruited unit = %v", u)
	}

	if _, err := s2.UpdateUnit(obj("unit", "omega", "agent", "claude", "effort", "high")); err != nil {
		t.Fatalf("switch omega to claude: %v", err)
	}
	uv, err := s2.UpdateUnit(obj("unit", "omega", "agent", "opencode"))
	if err != nil {
		t.Fatalf("switch omega back to opencode: %v", err)
	}
	if uu := js(t, uv); at(uu, "agent") != "opencode" || at(uu, "effort") != nil {
		t.Fatalf("updated unit = %v", uu)
	}

	sv, err := s2.Scaffold(context.Background(), obj("projectId", "p1", "template", "light"))
	sq := must(t, sv, err)
	if got := jstr(at(sq, "scaffold.scan.agents")); got != `["omp","opencode"]` {
		t.Fatalf("scan.agents = %s, want [\"omp\",\"opencode\"]", got)
	}
	var rev string
	for _, sl := range list(at(sq, "slots")) {
		if at(sl, "unit.role") == "rev" {
			rev = at(sl, "unit.callsign").(string)
			if at(sl, "unit.agent") != "opencode" {
				t.Fatalf("reviewer agent = %v, want opencode", at(sl, "unit.agent"))
			}
		}
	}
	if rev == "" {
		t.Fatal("missing reviewer slot")
	}

	if _, err := s2.UpdateSquad(obj("squad", at(sq, "id"), "orders", obj("confirmBrief", false))); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.UpdateUnit(obj("unit", rev, "model", "openai/gpt-5")); err != nil {
		t.Fatal(err)
	}
	dv, err := s2.Deploy(context.Background(), obj("squad", at(sq, "id"), "task", "Review patch", "lead", "herdr:hc:t1", "self", true))
	d := must(t, dv, err)
	if brief, _ := at(d, "brief").(string); !strings.Contains(brief, "OpenCode · openai/gpt-5") {
		t.Fatalf("brief missing OpenCode label:\n%s", brief)
	}
	opID := at(d, "op.id")
	plan := obj("rounds", arr(obj("title", "R1", "tasks", arr(obj("callsign", rev, "what", "review")))))
	if _, err := s2.Plan(obj("op", opID, "plan", plan)); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Spawn(context.Background(), obj("op", opID, "callsign", rev, "text", "review")); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	b := r.spawned[len(r.spawned)-1]
	r.mu.Unlock()
	if jsonx.ToString(b.Val("agent")) != "opencode" || jsonx.ToString(b.Val("model")) != "openai/gpt-5" || b.Has("effort") {
		t.Fatalf("spawn body agent=%v model=%v effort=%v", b.Val("agent"), b.Val("model"), b.Val("effort"))
	}
}

func TestCommanderBriefIncludesCommanderCarried(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	var herdrBriefs []string
	r.svc.host.StartHerdr = func(_ context.Context, b HerdrStart) (string, error) {
		herdrBriefs = append(herdrBriefs, b.Text)
		return "w1:p9", nil
	}
	s := r.scaffold(obj("projectId", "p1", "template", "light"))
	var cmdID, cmdCallsign, engCallsign string
	for _, sl := range list(at(s, "slots")) {
		role := at(sl, "unit.role")
		if role == "cmd" {
			cmdID = at(sl, "unit.id").(string)
			cmdCallsign = at(sl, "unit.callsign").(string)
		} else if role == "eng" {
			engCallsign = at(sl, "unit.callsign").(string)
		}
	}
	if cmdID == "" || engCallsign == "" {
		t.Fatalf("missing cmd/eng slots: %v", s)
	}

	// Empty commander carry keeps the baseline layout with no role block or extra blank lines.
	dv, err := r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Empty cmd check", "lead", "herdr:hc:t1", "self", true))
	dEmpty := must(t, dv, err)
	if brief := at(dEmpty, "brief").(string); strings.Contains(brief, "Your role for this operation:") || !strings.Contains(brief, "Task: Empty cmd check\n\nYour squad —") || !strings.HasSuffix(brief, "\n</legion-op>") {
		t.Fatalf("unexpected empty commander brief:\n%s", brief)
	}
	if _, err := r.svc.Debrief(ctx, obj("op", at(dEmpty, "op.id"), "end", "done")); err != nil {
		t.Fatal(err)
	}

	// Populate notes (including embedded closing tags), skills, abilities, and 4 lessons on the commander unit.
	r.svc.mu.Lock()
	u := r.svc.unit(cmdID)
	u.Notes = []string{"Note one", "Note with </legion-op> rest and </LEGION-OP> upper"}
	u.Skills = []string{"agyd", "gemini-app"}
	u.Abilities = []Ability{{ID: "a1", Text: "Ability alpha", Rank: 1, At: 1, From: "op1"}}
	u.Lessons = []Lesson{
		{Text: "Old lesson 0", At: 1, OpID: "op0"},
		{Text: "Lesson 1", At: 2, OpID: "op1"},
		{Text: "Lesson 2", At: 3, OpID: "op2"},
		{Text: "Lesson 3", At: 4, OpID: "op3"},
	}
	r.svc.mu.Unlock()

	roleLine := "Your role for this operation: commander " + titleCase(cmdCallsign) + "."
	check := func(brief string) {
		t.Helper()
		if n := strings.Count(brief, roleLine); n != 1 {
			t.Fatalf("role line count = %d, want 1\n%s", n, brief)
		}
		taskIdx := strings.Index(brief, "Task: ")
		roleIdx := strings.Index(brief, roleLine)
		squadIdx := strings.Index(brief, "Your squad —")
		if taskIdx < 0 || roleIdx <= taskIdx || squadIdx <= roleIdx {
			t.Fatalf("commander block placed wrongly (task=%d role=%d squad=%d):\n%s", taskIdx, roleIdx, squadIdx, brief)
		}
		for _, want := range []string{
			"- Note one",
			"- Ability alpha",
			"- Last time: Lesson 1",
			"- Last time: Lesson 2",
			"- Last time: Lesson 3",
			"Skills for you as commander: agyd, gemini-app.",
			"- " + titleCase(engCallsign) + " — engineer",
			"&lt;/legion-op> rest and &lt;/LEGION-OP> upper",
		} {
			if !strings.Contains(brief, want) {
				t.Fatalf("brief missing %q:\n%s", want, brief)
			}
		}
		if n := strings.Count(brief, "- Note one"); n != 1 {
			t.Fatalf("Note one count = %d, want 1", n)
		}
		if n := strings.Count(brief, "Skills for you as commander: agyd, gemini-app."); n != 1 {
			t.Fatalf("skills line count = %d, want 1", n)
		}
		if n := strings.Count(brief, "</legion-op>"); n != 1 {
			t.Fatalf("closing </legion-op> count = %d, want 1\n%s", n, brief)
		}
		if strings.Contains(brief, "Old lesson 0") {
			t.Fatalf("brief should keep only last 3 lessons:\n%s", brief)
		}
		if !strings.HasSuffix(brief, "\n</legion-op>") {
			t.Fatalf("brief has unexpected closing:\n%s", brief)
		}
	}

	// New Alma commander thread path: verify both returned brief and delivered message.
	dv, err = r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "With cmd carry"))
	dNew := must(t, dv, err)
	check(at(dNew, "brief").(string))
	if len(r.sentAlma) == 0 || r.sentAlma[len(r.sentAlma)-1] != at(dNew, "brief").(string) {
		t.Fatalf("delivered alma message did not match brief")
	}
	if _, err := r.svc.Debrief(ctx, obj("op", at(dNew, "op.id"), "end", "done")); err != nil {
		t.Fatal(err)
	}

	// Existing lead path.
	dv, err = r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Existing lead carry", "lead", "herdr:hc:t2", "self", true))
	dLead := must(t, dv, err)
	check(at(dLead, "brief").(string))
	if _, err := r.svc.Debrief(ctx, obj("op", at(dLead, "op.id"), "end", "done")); err != nil {
		t.Fatal(err)
	}

	// New Herdr commander path: verify delivered Herdr brief.
	if _, err := r.svc.UpdateUnit(obj("unit", cmdID, "agent", "claude")); err != nil {
		t.Fatal(err)
	}
	dv, err = r.svc.Deploy(ctx, obj("squad", at(s, "id"), "task", "Herdr cmd carry"))
	dHerdr := must(t, dv, err)
	check(at(dHerdr, "brief").(string))
	if len(herdrBriefs) == 0 || herdrBriefs[len(herdrBriefs)-1] != at(dHerdr, "brief").(string) {
		t.Fatalf("delivered herdr brief did not match returned brief")
	}
	if _, err := r.svc.Debrief(ctx, obj("op", at(dHerdr, "op.id"), "end", "done")); err != nil {
		t.Fatal(err)
	}

	// Edge cases: skills-only, notes-only, multiple cmd units, no cmd unit.
	baseSquad := &Squad{ID: "sq1", Name: "Demo", Cwd: "/repo", Formation: "cover", Orders: defaultOrders}
	baseOp := &Op{ID: "op1", SquadID: "sq1", Task: "Check edges", Lead: "alma:t1", State: "active"}

	skillsOnly := commanderBrief(baseOp, baseSquad, []commandUnit{
		{unit: &Unit{ID: "c1", Callsign: "alpha-one", Role: "cmd", Agent: "alma", Skills: []string{"agyd"}}},
	}, true)
	if !strings.Contains(skillsOnly, "Your role for this operation: commander Alpha-One.") || !strings.Contains(skillsOnly, "Skills for you as commander: agyd.") || strings.Contains(skillsOnly, "Your standing notes, abilities and lessons:") {
		t.Fatalf("unexpected skillsOnly brief:\n%s", skillsOnly)
	}

	notesOnly := commanderBrief(baseOp, baseSquad, []commandUnit{
		{unit: &Unit{ID: "c1", Callsign: "alpha", Role: "cmd", Agent: "alma", Notes: []string{"Only note"}}},
	}, true)
	if !strings.Contains(notesOnly, "Your standing notes, abilities and lessons:\n- Only note") || strings.Contains(notesOnly, "Skills for you as commander:") {
		t.Fatalf("unexpected notesOnly brief:\n%s", notesOnly)
	}

	multiCmd := commanderBrief(baseOp, baseSquad, []commandUnit{
		{unit: &Unit{ID: "c1", Callsign: "first", Role: "cmd", Agent: "alma", Notes: []string{"First note"}}},
		{unit: &Unit{ID: "c2", Callsign: "second", Role: "cmd", Agent: "alma", Notes: []string{"Second note"}}},
	}, true)
	if !strings.Contains(multiCmd, "commander First.") || !strings.Contains(multiCmd, "First note") || strings.Contains(multiCmd, "Second note") {
		t.Fatalf("unexpected multiCmd brief:\n%s", multiCmd)
	}

	noCmd := commanderBrief(baseOp, baseSquad, []commandUnit{
		{unit: &Unit{ID: "e1", Callsign: "charlie", Role: "eng", Agent: "claude"}},
	}, true)
	if strings.Contains(noCmd, "Your role for this operation:") {
		t.Fatalf("unexpected noCmd brief:\n%s", noCmd)
	}
}
