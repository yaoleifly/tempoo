// Package legion is electron/legion (docs/legion.md): squads of units
// that a commander conversation sends on an operation. core.go is
// core.ts: the rules that need no I/O (ranks, callsigns, the scaffold that
// turns a scanned project into a default squad, and the texts a commander
// is handed).
package legion

import (
	"bytes"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	roles        = []string{"cmd", "eng", "rev", "sco"}
	agents       = []string{"alma", "claude", "codex", "pi", "omp", "agy", "opencode"}
	codingAgents = []string{"claude", "codex", "pi", "omp", "agy", "opencode"}
	formations   = []string{"relay", "pincer", "race", "cover"}
	templates    = []string{"standard", "light", "assault"}
)

var agentLabels = map[string]string{"alma": "Alma", "claude": "Claude Code", "codex": "Codex", "pi": "pi", "omp": "omp", "agy": "agy", "opencode": "OpenCode"}

func isLocalBase(s string) bool {
	t := jsonx.TrimJS(s)
	return strings.EqualFold(t, "local") || strings.EqualFold(t, "this") || strings.EqualFold(t, "here")
}

var roleLabels = map[string]string{"cmd": "commander", "eng": "engineer", "rev": "reviewer", "sco": "scout"}
var formationOf = map[string]string{"standard": "pincer", "light": "cover", "assault": "race"}

var callsignWords = []string{
	"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel", "india", "juliett", "kilo", "lima", "mike",
	"november", "oscar", "papa", "quebec", "romeo", "sierra", "tango", "uniform", "victor", "whiskey", "xray", "yankee", "zulu",
}

func oneOf(v any, list []string) bool {
	s, ok := v.(string)
	return ok && slices.Contains(list, s)
}

func isRole(v any) bool      { return oneOf(v, roles) }
func isAgent(v any) bool     { return oneOf(v, agents) }
func isFormation(v any) bool { return oneOf(v, formations) }
func isTemplate(v any) bool  { return oneOf(v, templates) }

// label is AGENT_LABELS / ROLE_LABELS as a template prints a missing key.
func label(m map[string]string, k string) string {
	if l, ok := m[k]; ok {
		return l
	}
	return "undefined"
}

// Obj is a JSON object kept in key order (Record<string, …> fields whose
// order a text or the UI reads).
type Obj struct{ *jsonx.Object }

func newObj() *Obj { return &Obj{jsonx.NewObject()} }

func (o Obj) MarshalJSON() ([]byte, error) {
	if o.Object == nil {
		return []byte("{}"), nil
	}
	return jsonx.Marshal(o.Object), nil
}

func (o *Obj) UnmarshalJSON(b []byte) error {
	v, err := jsonx.Parse(b)
	if err != nil {
		return err
	}
	if x, ok := jsonx.AsObject(v); ok {
		o.Object = x
	} else {
		o.Object = jsonx.NewObject()
	}
	return nil
}

// num is o[k] as a number, 0 when unset (`o[k] ?? 0`).
func (o *Obj) num(k string) float64 {
	if o == nil || o.Object == nil {
		return 0
	}
	if f, ok := o.Val(k).(float64); ok {
		return f
	}
	if i, ok := o.Val(k).(int); ok {
		return float64(i)
	}
	return 0
}

func (o *Obj) has(k string) bool { return o != nil && o.Object != nil && o.Has(k) }

func (o *Obj) set(k string, v any) {
	if o.Object == nil {
		o.Object = jsonx.NewObject()
	}
	o.Set(k, v)
}

// Stats is a unit's record.
type Stats struct {
	Ops     float64  `json:"ops"`
	Wins    float64  `json:"wins"`
	Reworks float64  `json:"reworks"`
	Minutes float64  `json:"minutes"`
	Cost    *float64 `json:"cost,omitempty"`
}

func (s Stats) cost() float64 {
	if s.Cost == nil {
		return 0
	}
	return *s.Cost
}

type Computer struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Lesson struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
	OpID string `json:"opId"`
}

type PendingPerk struct {
	Rank    int          `json:"rank"`
	OpID    string       `json:"opId"`
	Options []PerkOption `json:"options"`
}

type Origin struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
}

// Unit is one member of the roster.
type Unit struct {
	ID          string       `json:"id"`
	Callsign    string       `json:"callsign"`
	Role        string       `json:"role"`
	Agent       string       `json:"agent"`
	Model       string       `json:"model,omitempty"`
	Effort      string       `json:"effort,omitempty"` // in its agent's own terms (alma lead spawn --effort); "" is the agent's default
	Computer    *Computer    `json:"computer,omitempty"`
	Notes       []string     `json:"notes"`
	Stats       Stats        `json:"stats"`
	Skills      []string     `json:"skills,omitempty"`
	Abilities   []Ability    `json:"abilities,omitempty"`
	Lessons     []Lesson     `json:"lessons,omitempty"`
	PendingPerk *PendingPerk `json:"pendingPerk,omitempty"`
	History     []Served     `json:"history,omitempty"`
	Origin      *Origin      `json:"origin,omitempty"`
	CreatedAt   int64        `json:"createdAt"`
}

type Objective struct {
	Goal string `json:"goal,omitempty"` // natural-language acceptance criterion
	Cmd  string `json:"cmd,omitempty"`  // optional shell command (auto-resolved by LLM or explicit)
	Dir  string `json:"dir,omitempty"`
}

// Orders are a squad's standing orders. A stored one missing a field
// reads as DEFAULT_ORDERS has it ({...DEFAULT_ORDERS, ...s.orders}).
type Orders struct {
	Budget                float64 `json:"budget"`
	TimeLimit             float64 `json:"timeLimit"`
	AskOnlyForPermissions bool    `json:"askOnlyForPermissions"`
	Worktrees             bool    `json:"worktrees"`
	NoPushMain            bool    `json:"noPushMain"`
	Base                  string  `json:"base"`
	MaxRework             float64 `json:"maxRework"`
	OverBudget            string  `json:"overBudget"`
	Reports               string  `json:"reports"`
	OnFail                string  `json:"onFail"`
	ConfirmBrief          bool    `json:"confirmBrief"`
}

var defaultOrders = Orders{
	Budget: 20, TimeLimit: 60, AskOnlyForPermissions: true, Worktrees: true, NoPushMain: true,
	Base: "auto", MaxRework: 3, OverBudget: "pause", Reports: "rounds", OnFail: "continue", ConfirmBrief: true,
}

func (o *Orders) UnmarshalJSON(b []byte) error {
	type plain Orders
	p := plain(defaultOrders)
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*o = Orders(p)
	return nil
}

type Slot struct {
	UnitID string  `json:"unitId"`
	Area   *string `json:"area,omitempty"`
	Why    string  `json:"why,omitempty"`
}

type ScanSummary struct {
	Name       string   `json:"name"`
	Regions    int      `json:"regions"`
	Agents     []string `json:"agents"`
	Computers  int      `json:"computers"`
	Objectives int      `json:"objectives"`
}

type Scaffold struct {
	Template string      `json:"template"`
	Recruits []string    `json:"recruits"`
	Scan     ScanSummary `json:"scan"`
}

type Squad struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Cwd        string      `json:"cwd"`
	ProjectID  *string     `json:"projectId"`
	Formation  string      `json:"formation"`
	Slots      []Slot      `json:"slots"`
	Orders     Orders      `json:"orders"`
	Objectives []Objective `json:"objectives"`
	Signoff    bool        `json:"signoff,omitempty"`
	Scaffold   *Scaffold   `json:"scaffold,omitempty"`
	CreatedAt  int64       `json:"createdAt"`
	UpdatedAt  int64       `json:"updatedAt"`
}

type ObjectiveRun struct {
	Goal string `json:"goal,omitempty"`
	Cmd  string `json:"cmd"`
	Dir  string `json:"dir"`
	OK   bool   `json:"ok"`
	Code *int   `json:"code"`
	Ms   int64  `json:"ms"`
	Tail string `json:"tail"`
}

type Debrief struct {
	At   int64          `json:"at"`
	Runs []ObjectiveRun `json:"runs"`
}

type Scouting struct {
	Files float64 `json:"files"`
	Ms    int64   `json:"ms"`
	At    int64   `json:"at"`
	By    string  `json:"by"`
}

type Changes struct {
	Files    int      `json:"files"`
	Branches []string `json:"branches"`
}

// Op is one operation. Members, Rounds, Conflicts, Asks and Feed are nil
// for an operation from before the battle (Node left them out).
type Op struct {
	ID          string      `json:"id"`
	SquadID     string      `json:"squadId"`
	Task        string      `json:"task"`
	Lead        string      `json:"lead"`
	State       string      `json:"state"`
	StartedAt   int64       `json:"startedAt"`
	EndedAt     *int64      `json:"endedAt,omitempty"`
	Debriefs    []Debrief   `json:"debriefs"`
	Reworks     Obj         `json:"reworks"`
	Promotions  *Obj        `json:"promotions,omitempty"`
	Mvp         string      `json:"mvp,omitempty"`
	Summary     string      `json:"summary,omitempty"`
	Phase       string      `json:"phase,omitempty"`
	ScoutOnly   bool        `json:"scoutOnly,omitempty"`
	Board       *Board      `json:"board,omitempty"`
	Members     []*Member   `json:"members"`
	Rounds      []*Round    `json:"rounds"`
	Round       int         `json:"round,omitempty"`
	Conflicts   []*Conflict `json:"conflicts"`
	Asks        []*Ask      `json:"asks"`
	Feed        []FeedItem  `json:"feed"`
	Paused      bool        `json:"paused,omitempty"`
	Estimate    *Estimate   `json:"estimate,omitempty"`
	Cost        float64     `json:"cost"`
	Scouting    *Scouting   `json:"scouting,omitempty"`
	MvpWhy      []string    `json:"mvpWhy,omitempty"`
	Changes     *Changes    `json:"changes,omitempty"`
	SignedOff   bool        `json:"signedOff,omitempty"`
	BudgetAsked bool        `json:"budgetAsked,omitempty"`
	LeadCost    float64     `json:"leadCost,omitempty"`
	// PausedWhy is what paused it: budget, halt, the user's stop (whyStop),
	// or the user ("").
	PausedWhy string `json:"pausedWhy,omitempty"`
	// Halted are those stopped in the middle of their work (stop.go).
	Halted []*Halt `json:"halted,omitempty"`
	Stall  *Stall  `json:"stall,omitempty"`
}

// Ask is a question for the user.
type Ask struct {
	ID         string   `json:"id"`
	From       string   `json:"from"`
	Text       string   `json:"text"`
	Options    []string `json:"options"`
	At         int64    `json:"at"`
	Answer     *string  `json:"answer,omitempty"`
	AnsweredAt *int64   `json:"answeredAt,omitempty"`
	Auto       bool     `json:"auto,omitempty"`
	Kind       string   `json:"kind,omitempty"`
}

type FeedItem struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	Who  string `json:"who,omitempty"`
	Text string `json:"text"`
	Ask  string `json:"ask,omitempty"`
	Data *Obj   `json:"data,omitempty"`
}

func emptyStats() Stats { return Stats{} }

// ── Ranks ────────────────────────────────────────────────────────────

var rankWins = []float64{0, 1, 3, 6, 10, 15, 22, 30}
var rankNames = []string{"Recruit", "Corporal", "Sergeant", "Second Lieutenant", "Lieutenant", "Captain", "Major", "Colonel"}

const rankRate = 0.8

func rankName(l int) string {
	if l >= 0 && l < len(rankNames) {
		return rankNames[l]
	}
	return "undefined"
}

func rankOf(s Stats) int {
	lvl := 0
	for i := 1; i < len(rankWins); i++ {
		if s.Wins < rankWins[i] {
			break
		}
		if i >= 4 && rate(s) < rankRate {
			break
		}
		lvl = i
	}
	return lvl
}

func rate(s Stats) float64 {
	if s.Ops != 0 {
		return s.Wins / s.Ops
	}
	return 0
}

// ── Callsigns ────────────────────────────────────────────────────────

func nextCallsign(taken []string) string {
	used := map[string]bool{}
	for _, t := range taken {
		used[strings.ToLower(t)] = true
	}
	for round := 1; ; round++ {
		for _, w := range callsignWords {
			c := w
			if round != 1 {
				c = w + "-" + strconv.Itoa(round)
			}
			if !used[c] {
				return c
			}
		}
	}
}

// callsignRE: letters of any language (a callsign is the user's to choose),
// but no space, slash or colon: it goes into commands, folder and branch
// names, and conflict choices (choiceRE).
var callsignRE = lazyre.New(`^\p{L}[\p{L}\p{M}\p{N}-]{0,23}$`)

func titleCase(s string) string {
	b := []rune(s)
	for i, c := range b {
		if i == 0 || b[i-1] == '-' {
			b[i] = unicode.ToUpper(c)
		}
	}
	return string(b)
}

// ── The scaffold ─────────────────────────────────────────────────────

type Region struct {
	Dir   string `json:"dir"`
	Kind  string `json:"kind"`
	Test  string `json:"test,omitempty"`
	Churn int    `json:"churn"`
}

type HostComputer struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	State string `json:"state"`
}

// Scan is what a folder holds, the scaffold's input.
type Scan struct {
	Name      string
	Regions   []*Region
	Agents    []string
	Computers []HostComputer
}

var noTest = lazyre.New(`no test specified`)

// regionOf is one manifest in a folder (files = the names in it) as a
// region kind and its test command; ok false for none.
func regionOf(files map[string]bool, pkg any) (kind, test string, ok bool) {
	if files["go.mod"] {
		return "go", "go test ./...", true
	}
	if files["Cargo.toml"] {
		return "rust", "cargo test", true
	}
	if files["gradlew"] || files["build.gradle"] || files["build.gradle.kts"] || files["settings.gradle.kts"] {
		if files["gradlew"] {
			return "gradle", "./gradlew test", true
		}
		return "gradle", "gradle test", true
	}
	xcode := files["project.yml"] || files["Package.swift"]
	for f := range files {
		if strings.HasSuffix(f, ".xcodeproj") || strings.HasSuffix(f, ".xcworkspace") {
			xcode = true
		}
	}
	if xcode {
		if files["Package.swift"] {
			return "xcode", "swift test", true
		}
		return "xcode", "", true
	}
	if files["package.json"] {
		pm := "npm"
		switch {
		case files["pnpm-lock.yaml"]:
			pm = "pnpm"
		case files["bun.lock"] || files["bun.lockb"]:
			pm = "bun"
		case files["yarn.lock"]:
			pm = "yarn"
		}
		field := func(o any, k string) any {
			if x, ok := jsonx.AsObject(o); ok {
				return x.Val(k)
			}
			return nil
		}
		script := field(field(pkg, "scripts"), "test")
		real := jsonx.Truthy(script) && !noTest.MatchString(jsonx.ToString(script))
		v := field(field(pkg, "devDependencies"), "vitest")
		if v == nil {
			v = field(field(pkg, "dependencies"), "vitest")
		}
		switch {
		case real:
			test = pm + " test"
		case jsonx.Truthy(v):
			if pm == "npm" {
				test = "npx vitest run"
			} else {
				test = pm + " exec vitest run"
			}
		}
		return "node", test, true
	}
	if files["pyproject.toml"] || files["setup.py"] {
		return "python", "pytest", true
	}
	if files["Makefile"] {
		return "make", "", true
	}
	return "", "", false
}

var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "third_party": true, "dist": true, "build": true, "out": true, "target": true,
	"Pods": true, "DerivedData": true, "coverage": true, "tmp": true, "docs": true, "website": true, "scripts": true,
	"assets": true, "public": true, "bin": true,
}

// churnByDir is files changed per top-level folder, from git log --name-only.
func churnByDir(gitLog string) map[string]int {
	out := map[string]int{}
	for _, line := range strings.Split(gitLog, "\n") {
		f := jsonx.TrimJS(line)
		if f == "" {
			continue
		}
		top := ""
		if slash := strings.IndexByte(f, '/'); slash > 0 {
			top = f[:slash]
		}
		out[top]++
	}
	return out
}

type plannedSlot struct {
	Role  string
	Agent string
	Area  *string
	Why   string
	Kind  string
}

const maxEngineers = 3

func engineerRegions(scan *Scan) []*Region {
	var real, sub []*Region
	for _, r := range scan.Regions {
		if r.Kind != "dir" || r.Churn > 0 {
			real = append(real, r)
			if r.Dir != "" {
				sub = append(sub, r)
			}
		}
	}
	pool := real
	if len(sub) >= 2 {
		pool = sub
	}
	pool = slices.Clone(pool)
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].Churn != pool[j].Churn {
			return pool[i].Churn > pool[j].Churn
		}
		return localeLess(pool[i].Dir, pool[j].Dir)
	})
	if len(pool) > maxEngineers {
		pool = pool[:maxEngineers]
	}
	return pool
}

func agentPool(scan *Scan) []string {
	var pool []string
	for _, a := range codingAgents {
		if slices.Contains(scan.Agents, a) {
			pool = append(pool, a)
		}
	}
	if len(pool) == 0 {
		return []string{"alma"}
	}
	return pool
}

func regionWhy(r *Region) string {
	var parts []string
	if r.Dir != "" {
		parts = append(parts, r.Dir)
	} else {
		parts = append(parts, "whole project")
	}
	if r.Test != "" {
		parts = append(parts, r.Test)
	}
	return strings.Join(parts, " · ")
}

func strp(s string) *string { return &s }

// planSlots is the slots a template wants, before anyone fills them.
func planSlots(scan *Scan, template string) []plannedSlot {
	pool := agentPool(scan)
	eng := engineerRegions(scan)
	at := func(i int) string { return pool[i%len(pool)] }
	cmd := plannedSlot{Role: "cmd", Agent: "alma", Why: "splits the task, briefs the squad"}
	testCount := 0
	for _, r := range scan.Regions {
		if r.Test != "" {
			testCount++
		}
	}
	reviewer := func(firstEng string) plannedSlot {
		a := firstEng
		for _, x := range pool {
			if x != firstEng {
				a = x
				break
			}
		}
		why := "reviews every diff, signs off or sends back"
		if testCount == 1 {
			why = "runs the objective, signs off or sends back"
		} else if testCount > 1 {
			why = "runs " + strconv.Itoa(testCount) + " objectives, signs off or sends back"
		}
		return plannedSlot{Role: "rev", Agent: a, Why: why}
	}
	switch template {
	case "light":
		return []plannedSlot{cmd, {Role: "eng", Agent: at(0), Area: strp(""), Why: "whole project"}, reviewer(at(0))}
	case "assault":
		out := []plannedSlot{cmd}
		for i, k := range []string{"A", "B", "C"} {
			out = append(out, plannedSlot{Role: "eng", Agent: at(i), Area: strp(""), Why: "same task · " + k})
		}
		r := reviewer(out[1].Agent)
		r.Why = "picks the best of three"
		return append(out, r)
	}
	if len(eng) == 0 {
		eng = []*Region{{Dir: "", Kind: "dir"}}
	}
	var engs []plannedSlot
	for i, r := range eng {
		engs = append(engs, plannedSlot{Role: "eng", Agent: at(i), Area: strp(r.Dir), Why: regionWhy(r), Kind: r.Kind})
	}
	scoutAgent := at(0)
	if slices.Contains(pool, "claude") {
		scoutAgent = "claude"
	}
	out := []plannedSlot{cmd, {Role: "sco", Agent: scoutAgent, Why: "reads first, maps the code"}}
	out = append(out, engs...)
	return append(out, reviewer(engs[0].Agent))
}

// objectivesOf is every region's test as the squad's objectives, root first.
func objectivesOf(scan *Scan) []Objective {
	var rs []*Region
	for _, r := range scan.Regions {
		if r.Test != "" {
			rs = append(rs, r)
		}
	}
	sort.SliceStable(rs, func(i, j int) bool {
		a, b := rs[i].Dir, rs[j].Dir
		if a == "" || b == "" {
			return a == "" && b != ""
		}
		return localeLess(a, b)
	})
	out := []Objective{}
	for _, r := range rs {
		out = append(out, Objective{Cmd: r.Test, Dir: r.Dir})
	}
	return out
}

// staff fills planned slots: a veteran of the role not already taken (same
// agent first, then best rank, then oldest) or else a fresh recruit.
func staff(plan []plannedSlot, roster []*Unit, mk func(role, agent, callsign string) *Unit) ([]Slot, []*Unit) {
	used := map[string]bool{}
	var recruits []*Unit
	slots := []Slot{}
	taken := func() []string {
		var out []string
		for _, u := range roster {
			out = append(out, u.Callsign)
		}
		for _, u := range recruits {
			out = append(out, u.Callsign)
		}
		return out
	}
	for _, p := range plan {
		var vets []*Unit
		for _, u := range roster {
			if u.Role == p.Role && !used[u.ID] {
				vets = append(vets, u)
			}
		}
		sort.SliceStable(vets, func(i, j int) bool {
			a, b := vets[i], vets[j]
			if (a.Agent == p.Agent) != (b.Agent == p.Agent) {
				return a.Agent == p.Agent
			}
			if ra, rb := rankOf(a.Stats), rankOf(b.Stats); ra != rb {
				return ra > rb
			}
			return a.CreatedAt < b.CreatedAt
		})
		var u *Unit
		if len(vets) > 0 {
			u = vets[0]
		} else {
			u = mk(p.Role, p.Agent, nextCallsign(taken()))
			recruits = append(recruits, u)
		}
		used[u.ID] = true
		s := Slot{UnitID: u.ID, Why: p.Why}
		if p.Area != nil {
			s.Area = strp(*p.Area)
		}
		slots = append(slots, s)
	}
	return slots, recruits
}

func squadName(project string, taken []string) string {
	if project == "" {
		project = "new"
	}
	base := project + " squad"
	if !slices.Contains(taken, base) {
		return base
	}
	for i := 2; ; i++ {
		if n := base + " " + strconv.Itoa(i); !slices.Contains(taken, n) {
			return n
		}
	}
}

// ── Outcome ──────────────────────────────────────────────────────────

func passed(runs []ObjectiveRun) bool {
	if len(runs) == 0 {
		return false
	}
	for _, r := range runs {
		if !r.OK {
			return false
		}
	}
	return true
}

// applyOutcome applies an ended op to its units' stats; returns who went up
// a rank (callsign → level), in the units' order.
func applyOutcome(units []*Unit, op *Op, won bool, minutes float64) *Obj {
	promoted := newObj()
	for _, u := range units {
		before := rankOf(u.Stats)
		// An operation stopped by hand is neither won nor lost: it leaves
		// the win rate alone.
		if op.State != "ended" {
			u.Stats.Ops++
		}
		if won {
			u.Stats.Wins++
		}
		u.Stats.Reworks += op.Reworks.num(u.Callsign)
		u.Stats.Minutes += minutes
		if after := rankOf(u.Stats); after > before {
			promoted.set(u.Callsign, after)
		}
	}
	return promoted
}

// mvpOf is the engineer with no rework, else the fewest; ties to the first.
func mvpOf(units []*Unit, op *Op) string {
	var engs []*Unit
	for _, u := range units {
		if u.Role == "eng" {
			engs = append(engs, u)
		}
	}
	if len(engs) == 0 {
		return ""
	}
	sort.SliceStable(engs, func(i, j int) bool { return op.Reworks.num(engs[i].Callsign) < op.Reworks.num(engs[j].Callsign) })
	return engs[0].Callsign
}

// ── The commander's brief ────────────────────────────────────────────

var formationPlay = map[string]string{
	"relay":  "Relay: one engineer at a time. Each starts when the one before has finished and been checked; hand the next one what the last one left.",
	"pincer": "Pincer: split the task by area and start every engineer at once, each on its own area. When they are all done, the reviewer checks the whole.",
	"race":   "Race: give every engineer the same task at once, each in its own worktree. When they are done, the reviewer compares the attempts and you keep the best one.",
	"cover":  "Cover: the engineer does one step, the reviewer checks it, then the next step. Never two steps unchecked.",
}

type commandUnit struct {
	unit *Unit
	slot Slot
}

func objectiveLine(cmd, dir string) string {
	if dir != "" {
		return "(cd " + dir + " && " + cmd + ")"
	}
	return cmd
}

func fmtNum(f float64) string { return jsonx.FormatNumber(f) }

// almaLed is whether an Alma chat commands. Its shell runs no git, so a
// member lands the work there.
func almaLed(ref string) bool { return strings.HasPrefix(ref, "alma:") }

func bullets(list []string) string { return "- " + strings.Join(list, "\n- ") }

// standingOrders are a squad's orders as its commander reads them.
func standingOrders(o Orders, almaLed bool) []string {
	land, merge := "you land", "you merge"
	if almaLed {
		land, merge = "you have one of them land", "you have a member merge"
	}
	var rules []string
	if o.Worktrees {
		rules = append(rules, "Every engineer works in a git worktree of its own (`git worktree add ../<repo>-<callsign> -b legion/<callsign>`), never in the shared checkout; "+land+" the branches.")
	}
	if o.NoPushMain {
		rules = append(rules, "Nobody pushes to main; "+merge+" when the objectives are green.")
	}
	if o.AskOnlyForPermissions {
		rules = append(rules, "Ask the user only for permissions and decisions only they can make; decide everything else yourself.")
	}
	over := ""
	switch o.OverBudget {
	case "pause":
		over = " Going over budget pauses the squad and asks the user."
	case "ask":
		over = " Ask the user before going over budget."
	}
	rules = append(rules, "Budget about $"+fmtNum(o.Budget)+"; time limit "+fmtNum(o.TimeLimit)+" minutes."+over)
	rules = append(rules, "The reviewer sends one member's work back at most "+fmtNum(o.MaxRework)+" times; after that, ask the user.")
	if o.OnFail == "halt" {
		rules = append(rules, "If one member fails, halt everyone and tell the user.")
	} else {
		rules = append(rules, "If one member fails, the others carry on.")
	}
	if o.Reports == "rounds" {
		rules = append(rules, "Tell the user only when a round ends and when you need them; the battle panel shows the rest.")
	} else {
		rules = append(rules, "Tell the user about every step.")
	}
	return rules
}

// memberOrders are the orders that bind a member itself.
func memberOrders(o Orders, m *Member) []string {
	var rules []string
	if o.Worktrees && m.Role == "eng" {
		rules = append(rules, "Work in a git worktree of your own (if you are not in one yet: `git worktree add ../<repo>-"+m.Callsign+" -b legion/"+m.Callsign+"`), never in the shared checkout.")
	}
	if o.NoPushMain {
		rules = append(rules, "Never push to main or merge into it unless your piece says to land the work.")
	}
	if o.AskOnlyForPermissions {
		rules = append(rules, "Ask only for permissions and decisions only the user can make; decide everything else yourself, and carry your piece through to the end.")
	}
	return rules
}

var legionOpCloseRe = lazyre.New(`(?i)</legion-op\b`)

func neutralizeLegionTag(text string) string {
	return legionOpCloseRe.ReplaceAllStringFunc(text, func(m string) string {
		return "&lt;" + m[1:]
	})
}

func commanderCarried(u *Unit) string {
	var lines []string
	for _, n := range u.Notes {
		lines = append(lines, neutralizeLegionTag(n))
	}
	for _, a := range u.Abilities {
		lines = append(lines, neutralizeLegionTag(a.Text))
	}
	ls := u.Lessons
	if len(ls) > 3 {
		ls = ls[len(ls)-3:]
	}
	for _, l := range ls {
		lines = append(lines, neutralizeLegionTag("Last time: "+l.Text))
	}
	var skills []string
	for _, s := range u.Skills {
		skills = append(skills, neutralizeLegionTag(s))
	}
	if len(lines) == 0 && len(skills) == 0 {
		return ""
	}
	out := []string{"Your role for this operation: commander " + titleCase(u.Callsign) + "."}
	if len(lines) > 0 {
		var b bytes.Buffer
		b.WriteString("Your standing notes, abilities and lessons:")
		for _, l := range lines {
			b.WriteString("\n- " + l)
		}
		out = append(out, b.String())
	}
	if len(skills) > 0 {
		out = append(out, "Skills for you as commander: "+strings.Join(skills, ", ")+".")
	}
	return strings.Join(out, "\n\n")
}

// commanderBrief is the commander's orders for one operation.
func commanderBrief(op *Op, squad *Squad, members []commandUnit, almaLed bool) string {
	o := squad.Orders
	var cmd *Unit
	var others []commandUnit
	for _, m := range members {
		if m.unit.Role == "cmd" {
			if cmd == nil {
				cmd = m.unit
			}
		} else {
			others = append(others, m)
		}
	}
	var lines []string
	var scout *commandUnit
	for i, m := range others {
		u := m.unit
		if scout == nil && u.Role == "sco" {
			scout = &others[i]
		}
		where := ""
		if u.Computer != nil {
			where = " on " + u.Computer.Label
		}
		area := ""
		if m.slot.Area != nil && *m.slot.Area != "" {
			area = ", owns " + *m.slot.Area
		} else if m.slot.Area != nil && u.Role == "eng" {
			area = ", the whole project"
		}
		carry := slices.Clone(u.Notes)
		for _, a := range u.Abilities {
			carry = append(carry, a.Text)
		}
		ls := u.Lessons
		if len(ls) > 3 {
			ls = ls[len(ls)-3:]
		}
		for _, l := range ls {
			carry = append(carry, "lesson: "+l.Text)
		}
		extra := ""
		if len(carry) > 0 {
			extra += "\n    carries: " + strings.Join(carry, " / ")
		}
		if len(u.Skills) > 0 {
			extra += "\n    skills: " + strings.Join(u.Skills, ", ") + " (name them in its brief)"
		}
		model := ""
		if u.Model != "" {
			model = " · " + u.Model
		}
		if u.Effort != "" {
			model += " · " + u.Effort + " effort"
		}
		lines = append(lines, "- "+titleCase(u.Callsign)+" — "+label(roleLabels, u.Role)+", "+label(agentLabels, u.Agent)+model+where+area+extra)
	}
	roster := strings.Join(lines, "\n")
	if roster == "" {
		roster = "- (no members: do the task with lead threads of your own choosing)"
	}
	rules := standingOrders(o, almaLed)
	var objectives []string
	for _, x := range squad.Objectives {
		switch {
		case x.Goal != "" && x.Cmd != "":
			objectives = append(objectives, "- "+x.Goal+" (`"+objectiveLine(x.Cmd, x.Dir)+"`)")
		case x.Goal != "":
			objectives = append(objectives, "- "+x.Goal)
		default:
			objectives = append(objectives, "- `"+objectiveLine(x.Cmd, x.Dir)+"`")
		}
	}
	if squad.Signoff {
		objectives = append(objectives, "- the reviewer signs off (`alma legion debrief --signoff` once it has)")
	}
	var steps []string
	if scout != nil {
		steps = append(steps, "Scout. Start "+titleCase(scout.unit.Callsign)+" first: `alma legion spawn "+scout.unit.Callsign+" \"<what to map>\" --file - <<'EOF'` … `EOF`. It reads and reports; it changes nothing. When it reports, record what it read: `alma legion scout --files <n> --dir <folder> --dir <folder> …`.")
	}
	plan := "Plan. File the rounds as JSON: `alma legion plan --file - <<'EOF'` {\"rounds\":[{\"title\":\"Define the interfaces\",\"tasks\":[{\"callsign\":\"<callsign>\",\"what\":\"<its piece>\",\"area\":\"<folder>\",\"est\":<minutes>}]}, …], \"conflicts\":[{\"path\":\"<file or glob>\",\"callsigns\":[\"<a>\",\"<b>\"]}]} `EOF`. Name every file that several members will touch as a conflict."
	if o.ConfirmBrief {
		plan += " The user sees the briefing and confirms it: wait for the message that says go (it carries their choice for each conflict). That go is asked for once: when the plan changes later, file it again and carry on without waiting."
	}
	if op.ScoutOnly {
		plan += " This operation is scouting only: once the plan is filed, stop; nobody else starts."
	}
	steps = append(steps, plan)
	if !op.ScoutOnly {
		steps = append(steps,
			"Rounds. `alma legion round` starts the next round. Start each of its members with `alma legion spawn <callsign> \"<its piece>\" --file - <<'EOF'` … `EOF` (it uses that unit's agent, model and computer, and links the thread to the operation; titles are \"<Callsign>: <its piece>\"). Or in one call: `alma legion go` starts the next round and spawns all its members, each with its task's \"brief\" from the plan when it has one, else its \"what\" (`alma legion go --plan - <<'EOF'` … `EOF` files the plan first).",
			"As work lands: `alma legion take <callsign> <folder> --tests 38/38` when an area is changed and its tests pass; `alma legion report <callsign> \"<one line>\" [--dir <folder> --progress 0.5]` for progress worth telling.")
	}
	steps = append(steps,
		"When only the user can decide: `alma legion ask <callsign> \"<question>\" --option \"<a>\" --option \"<b>\"`. The answer comes back to you as a message; keep the rest moving meanwhile. If the user answers in this conversation instead, close the question with `alma legion answered <id> \"<their answer>\"`.",
		"A rework: send it back (`alma lead send <n>`) and record it with `alma legion lesson <callsign> \"<what to do differently>\"`; the lesson goes with that unit into every later operation.")
	if !op.ScoutOnly {
		steps = append(steps, "Debrief. When the work is in, `alma legion debrief`. It runs the objectives and prints what failed. Send failures back to their owners, then debrief again. If the task cannot be done, `alma legion debrief --end \"<why>\" --lost` ends it as lost; if the user calls it off, `--end \"<why>\"` alone stops it, neither won nor lost. Then tell the user the result in two or three lines.")
	}
	var b strings.Builder
	b.WriteString("<legion-op id=\"" + op.ID + "\">\n")
	b.WriteString("You command the squad \"" + squad.Name + "\" (formation: " + squad.Formation + ") in " + squad.Cwd + ".\n\n")
	b.WriteString("Task: " + op.Task)
	if cmd != nil {
		if extra := commanderCarried(cmd); extra != "" {
			b.WriteString("\n\n" + extra)
		}
	}
	b.WriteString("\n\nYour squad — each one runs with exactly its agent, model and computer:\n" + roster + "\n\n")
	b.WriteString("How this squad fights — " + label(formationPlay, squad.Formation) + "\n\n")
	b.WriteString("How the operation runs (every `alma legion` command here applies to this operation):\n")
	for i, s := range steps {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strconv.Itoa(i+1) + ". " + s)
	}
	b.WriteString("\n\nStanding orders:\n" + bullets(rules))
	b.WriteString("\n\nObjectives — the operation is won only when these pass:\n")
	if len(objectives) > 0 {
		b.WriteString(strings.Join(objectives, "\n"))
	} else {
		b.WriteString("- none set: the reviewer signs off instead (`alma legion debrief --signoff`)")
	}
	b.WriteString("\n</legion-op>")
	return b.String()
}

// jsRound is Math.round.
func jsRound(x float64) float64 {
	f := float64(int64(x))
	if x < 0 && f != x {
		f--
	}
	if x-f >= 0.5 {
		f++
	}
	return f
}

func round2(n float64) float64 { return jsRound(n*100) / 100 }

// debriefText is what a debrief prints.
func debriefText(op *Op, runs []ObjectiveRun, promoted *Obj, mvp string) string {
	var lines, tails []string
	failed := 0
	for _, r := range runs {
		line := "✓ "
		if !r.OK {
			line = "✗ "
		}
		label := objectiveLine(r.Cmd, r.Dir)
		if r.Goal != "" {
			label = r.Goal
			if r.Cmd != "" && r.Cmd != "true" {
				label += " (" + objectiveLine(r.Cmd, r.Dir) + ")"
			}
		}
		line += label
		if !r.OK {
			code := "timeout"
			if r.Code != nil {
				code = strconv.Itoa(*r.Code)
			}
			line += " (exit " + code + ")"
			failed++
			tails = append(tails, "--- "+label+" ---\n"+r.Tail)
		}
		line += " · " + fmtNum(jsRound(float64(r.Ms)/1000)) + "s"
		lines = append(lines, line)
	}
	var head string
	switch {
	case op.State == "won":
		head = "Operation " + op.ID + " won."
	case op.State == "lost":
		head = "Operation " + op.ID + " ended as lost."
	case op.State == "ended":
		head = "Operation " + op.ID + " ended by hand (not counted as lost)."
	case len(runs) > 0:
		head = "Operation " + op.ID + ": " + strconv.Itoa(failed) + " of " + strconv.Itoa(len(runs)) + " objectives failed."
	default:
		head = "Operation " + op.ID + ": no objectives to run."
	}
	var promo []string
	if promoted != nil && promoted.Object != nil {
		for _, c := range promoted.Keys() {
			promo = append(promo, titleCase(c)+" → "+rankName(int(promoted.num(c))))
		}
	}
	parts := []string{head, strings.Join(lines, "\n"), strings.Join(tails, "\n\n")}
	if mvp != "" && op.State == "won" {
		parts = append(parts, "MVP: "+titleCase(mvp))
	}
	if len(promo) > 0 {
		parts = append(parts, "Promoted: "+strings.Join(promo, ", "))
	}
	if op.State == "active" && failed > 0 {
		parts = append(parts, "Send each failure back to its owner, then debrief again.")
	}
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n\n")
}

// carried is what a unit carries into a thread it is started in.
func carried(u *Unit) string {
	lines := slices.Clone(u.Notes)
	for _, a := range u.Abilities {
		lines = append(lines, a.Text)
	}
	ls := u.Lessons
	if len(ls) > 3 {
		ls = ls[len(ls)-3:]
	}
	for _, l := range ls {
		lines = append(lines, "Last time: "+l.Text)
	}
	var out []string
	if len(lines) > 0 {
		var b bytes.Buffer
		b.WriteString("You are " + titleCase(u.Callsign) + ". You carry:")
		for _, l := range lines {
			b.WriteString("\n- " + l)
		}
		out = append(out, b.String())
	}
	if len(u.Skills) > 0 {
		out = append(out, "Use these skills: "+strings.Join(u.Skills, ", ")+".")
	}
	return strings.Join(out, "\n\n")
}

// ── JS string helpers ────────────────────────────────────────────────

// str is `typeof v === 'string' && v.trim() ? v.trim() : undefined`.
func str(v any) string {
	if s, ok := v.(string); ok {
		return jsonx.TrimJS(s)
	}
	return ""
}

// cut is s.slice(0, n) in UTF-16 units.
func cut(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

// tailOf is s.slice(-n) in UTF-16 units.
func tailOf(s string, n int) string {
	if len(utf16.Encode([]rune(s))) <= n {
		return s
	}
	rs := []rune(s)
	units := 0
	for i := len(rs) - 1; i >= 0; i-- {
		w := 1
		if rs[i] > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return string(rs[i+1:])
		}
		units += w
	}
	return s
}

// firstLine is s.split('\n')[0].
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func primary(c byte) int {
	switch {
	case c == '_':
		return 1
	case c == '-':
		return 2
	case c == '.':
		return 3
	case c >= '0' && c <= '9':
		return 10 + int(c-'0')
	case c >= 'A' && c <= 'Z':
		return 30 + int(c-'A')
	}
	return 30 + int(c-'a')
}

// localeLess is a.localeCompare(b) < 0 for folder names: primary weights
// first, then case (lowercase first) left to right.
func localeLess(a, b string) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if pa, pb := primary(a[i]), primary(b[i]); pa != pb {
			return pa < pb
		}
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	for i := 0; i < len(a); i++ {
		la, lb := a[i] >= 'a' && a[i] <= 'z', b[i] >= 'a' && b[i] <= 'z'
		if la != lb {
			return la
		}
	}
	return false
}
