package legion

// battle.go is battle.ts: the operation rules that need no I/O (the hex
// board a project becomes, the commander's plan, each member's timeline,
// the debrief's MVP and the abilities a promotion offers, which base a
// unit goes to, and who has fought well together).

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ── The board ────────────────────────────────────────────────────────

// Cell is an axial hex coordinate (pointy top).
type Cell struct {
	Q int `json:"q"`
	R int `json:"r"`
}

type BoardRegion struct {
	Dir       string  `json:"dir"`
	Kind      string  `json:"kind"`
	Churn     int     `json:"churn"`
	Cells     []Cell  `json:"cells"`
	Scouted   bool    `json:"scouted"`
	Owner     string  `json:"owner,omitempty"`
	State     string  `json:"state"`
	Progress  float64 `json:"progress"`
	Objective string  `json:"objective,omitempty"`
	Tests     string  `json:"tests,omitempty"`
}

type Board struct {
	Regions []*BoardRegion `json:"regions"`
}

var hexDirs = []Cell{{1, 0}, {1, -1}, {0, -1}, {-1, 0}, {-1, 1}, {0, 1}}

func (c Cell) add(d Cell) Cell { return Cell{c.Q + d.Q, c.R + d.R} }

// cellsFor is the cells a region gets: busier folders are bigger, 1..7.
func cellsFor(churn int) int {
	return 1 + min(6, int(math.Floor(math.Log2(1+math.Max(0, float64(churn)))/1.5)))
}

// spiral is the hexes in spiral order around the origin, ring by ring.
func spiral(rings int) []Cell {
	out := []Cell{{0, 0}}
	for k := 1; k <= rings; k++ {
		c := Cell{hexDirs[4].Q * k, hexDirs[4].R * k}
		for side := range 6 {
			for range k {
				out = append(out, c)
				c = c.add(hexDirs[side])
			}
		}
	}
	return out
}

// layoutBoard lays regions out as compact blobs of hexes, the busiest at
// the centre; the same regions always make the same board.
func layoutBoard(regions []*Region, objectives []Objective, scouted bool) *Board {
	var order []*Region
	for _, r := range regions {
		if r.Dir != "" || len(regions) == 1 {
			order = append(order, r)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Churn != b.Churn {
			return a.Churn > b.Churn
		}
		return localeLess(a.Dir, b.Dir)
	})
	if len(order) > 14 {
		order = order[:14]
	}
	total := 0
	for _, r := range order {
		total += cellsFor(r.Churn)
	}
	sp := spiral(int(math.Ceil(math.Sqrt(float64(total)))) + 4)
	rank := make(map[Cell]int, len(sp))
	for i, c := range sp {
		rank[c] = i
	}
	used := map[Cell]bool{}
	score := func(c Cell) int {
		if i, ok := rank[c]; ok {
			return i
		}
		return 1e9
	}
	out := &Board{Regions: []*BoardRegion{}}
	for _, r := range order {
		want := cellsFor(r.Churn)
		var cells []Cell
		seed, found := Cell{}, false
		for _, c := range sp {
			if used[c] {
				continue
			}
			near := len(used) == 0
			for _, d := range hexDirs {
				if used[c.add(d)] {
					near = true
					break
				}
			}
			if near {
				seed, found = c, true
				break
			}
		}
		if !found {
			break
		}
		cells = append(cells, seed)
		used[seed] = true
		touching := func(n Cell) int {
			t := 0
			for _, e := range hexDirs {
				if slices.Contains(cells, n.add(e)) {
					t++
				}
			}
			return t
		}
		for len(cells) < want {
			var best *Cell
			for _, c := range cells {
				for _, d := range hexDirs {
					n := c.add(d)
					if _, ok := rank[n]; used[n] || !ok {
						continue
					}
					if best == nil {
						b := n
						best = &b
						continue
					}
					touch, bt := touching(n), touching(*best)
					if touch > bt || (touch == bt && score(n) < score(*best)) {
						b := n
						best = &b
					}
				}
			}
			if best == nil {
				break
			}
			cells = append(cells, *best)
			used[*best] = true
		}
		br := &BoardRegion{Dir: r.Dir, Kind: r.Kind, Churn: r.Churn, Cells: cells, Scouted: scouted, State: "idle"}
		for _, o := range objectives {
			if o.Dir == r.Dir {
				br.Objective = o.Cmd
				break
			}
		}
		out.Regions = append(out.Regions, br)
	}
	return out
}

var leadDot = lazyre.New(`^\./?`)
var trailSlash = lazyre.New(`/+$`)

// regionFor is the board region a path falls in (longest folder match).
func regionFor(board *Board, p string) *BoardRegion {
	if board == nil {
		return nil
	}
	clean := trailSlash.ReplaceAllString(leadDot.ReplaceAllString(p, ""), "")
	var best *BoardRegion
	for _, r := range board.Regions {
		if r.Dir == "" || clean == r.Dir || strings.HasPrefix(clean, r.Dir+"/") {
			if best == nil || len(r.Dir) > len(best.Dir) {
				best = r
			}
		}
	}
	return best
}

// ── Members and their timelines ──────────────────────────────────────

type Segment struct {
	Kind string `json:"kind"`
	From int64  `json:"from"`
	To   *int64 `json:"to,omitempty"`
}

// Member is one unit in an operation.
type Member struct {
	Callsign   string    `json:"callsign"`
	UnitID     string    `json:"unitId"`
	Role       string    `json:"role"`
	Agent      string    `json:"agent"`
	Model      string    `json:"model,omitempty"`
	Effort     string    `json:"effort,omitempty"`
	Ref        string    `json:"ref,omitempty"`
	N          int       `json:"n,omitempty"`
	State      string    `json:"state"`
	Area       string    `json:"area,omitempty"`
	Base       string    `json:"base,omitempty"`
	Round      int       `json:"round,omitempty"`
	Segments   []Segment `json:"segments"`
	Cost       float64   `json:"cost"`
	Reworking  bool      `json:"reworking,omitempty"`
	Reworked   bool      `json:"reworked,omitempty"`
	Reinforces string    `json:"reinforces,omitempty"`
	// QuietTold is the stretch of work the commander was told is too quiet.
	QuietTold string `json:"quietTold,omitempty"`
}

var liveKind = map[string]string{"starting": "work", "working": "work", "needs_you": "wait"}

// stepMember moves a member to a new state at now, closing and opening
// timeline segments.
func stepMember(m *Member, state string, now int64) bool {
	if m.State == state {
		return false
	}
	var open *Segment
	if len(m.Segments) > 0 {
		open = &m.Segments[len(m.Segments)-1]
	}
	live := liveKind[state]
	kind := live
	if live == "work" && m.Reworking {
		kind = "rework"
	}
	if open != nil && open.To == nil && open.Kind != kind {
		t := now
		open.To = &t
	}
	if kind != "" && (open == nil || open.To != nil || open.Kind != kind) {
		m.Segments = append(m.Segments, Segment{Kind: kind, From: now})
	}
	if live == "" && m.Reworking && (state == "done" || state == "idle") {
		m.Reworking = false
	}
	m.State = state
	return true
}

// minutesIn is the minutes a member spent in segments of the kinds (open
// ones up to now); no kinds is work and rework.
func minutesIn(m *Member, now int64, kinds ...string) float64 {
	if len(kinds) == 0 {
		kinds = []string{"work", "rework"}
	}
	var n int64
	for _, s := range m.Segments {
		if !slices.Contains(kinds, s.Kind) {
			continue
		}
		to := now
		if s.To != nil {
			to = *s.To
		}
		n += to - s.From
	}
	return float64(n) / 60_000
}

// progressOf is a member's share of its regions taken (0..1); done members
// without regions count as 1.
func progressOf(m *Member, board *Board) float64 {
	var sum float64
	n := 0
	if board != nil {
		for _, r := range board.Regions {
			if r.Owner == m.Callsign {
				sum += r.Progress
				n++
			}
		}
	}
	if n > 0 {
		return sum / float64(n)
	}
	if m.State == "done" {
		return 1
	}
	return 0
}

// ── The plan ─────────────────────────────────────────────────────────

type PlanTask struct {
	Callsign string `json:"callsign"`
	What     string `json:"what"`
	Area     string `json:"area,omitempty"`
	Base     string `json:"base,omitempty"`
	Est      int    `json:"est,omitempty"`
	// Brief is the whole piece as the member gets it; What is its name.
	Brief string `json:"brief,omitempty"`
}

type Round struct {
	Title     string     `json:"title"`
	Tasks     []PlanTask `json:"tasks"`
	MaxRework *int       `json:"maxRework,omitempty"`
	StartedAt *int64     `json:"startedAt,omitempty"`
	EndedAt   *int64     `json:"endedAt,omitempty"`
}

type Conflict struct {
	ID        string   `json:"id"`
	Path      string   `json:"path"`
	Callsigns []string `json:"callsigns"`
	Choice    string   `json:"choice,omitempty"`
}

type Estimate struct {
	Minutes float64 `json:"minutes"`
	Cost    float64 `json:"cost"`
	Spread  float64 `json:"spread"`
}

// givenEstimate is a plan's Partial<Estimate>.
type givenEstimate struct {
	Minutes, Cost *float64
}

// PlanError is a plan the commander has to fix.
type PlanError struct{ Msg string }

func (e *PlanError) Error() string { return e.Msg }

type parsedPlan struct {
	Rounds    []*Round
	Conflicts []*Conflict
	Estimate  *givenEstimate
}

// parsePlan reads a commander's plan: {rounds: [{title, tasks: [{callsign,
// what, area?, base?, est?}], maxRework?}], conflicts?: [{path,
// callsigns}], estimate?: {minutes, cost}}. Callsigns must be the squad's.
func parsePlan(raw any, callsigns []string) (*parsedPlan, error) {
	o, ok := jsonx.AsObject(raw)
	if !ok {
		o = jsonx.NewObject()
	}
	cs := func(v any) (string, error) {
		c := ""
		if v != nil {
			c = strings.ToLower(jsonx.TrimJS(jsonx.ToString(v)))
		}
		if !slices.Contains(callsigns, c) {
			name := c
			if name == "" {
				name = "(none)"
			}
			titles := make([]string, len(callsigns))
			for i, x := range callsigns {
				titles[i] = titleCase(x)
			}
			return "", &PlanError{name + " is not in this squad (" + strings.Join(titles, ", ") + ")"}
		}
		return c, nil
	}
	s := func(v any, n int) string {
		if x, ok := v.(string); ok {
			return cut(jsonx.TrimJS(x), n)
		}
		return ""
	}
	field := func(v any, k string) any {
		if x, ok := jsonx.AsObject(v); ok {
			return x.Val(k)
		}
		return nil
	}
	rl, _ := o.Val("rounds").([]any)
	if len(rl) == 0 {
		return nil, &PlanError{"a plan has rounds: [{title, tasks: [{callsign, what}]}]"}
	}
	if len(rl) > 8 {
		rl = rl[:8]
	}
	out := &parsedPlan{Rounds: []*Round{}, Conflicts: []*Conflict{}}
	for i, r := range rl {
		tl, _ := field(r, "tasks").([]any)
		if len(tl) > 12 {
			tl = tl[:12]
		}
		round := &Round{Tasks: []PlanTask{}}
		for _, t := range tl {
			c, err := cs(field(t, "callsign"))
			if err != nil {
				return nil, err
			}
			task := PlanTask{Callsign: c, What: s(field(t, "what"), 2000), Brief: s(field(t, "brief"), 20_000), Area: s(field(t, "area"), 200), Base: s(field(t, "base"), 80)}
			if est, ok := field(t, "est").(float64); ok && est > 0 {
				task.Est = int(jsRound(est))
			}
			round.Tasks = append(round.Tasks, task)
		}
		if m, ok := field(r, "maxRework").(float64); ok && m >= 0 {
			v := int(math.Min(9, jsRound(m)))
			round.MaxRework = &v
		}
		round.Title = s(field(r, "title"), 120)
		if round.Title == "" {
			round.Title = "Round " + strconv.Itoa(i+1)
		}
		out.Rounds = append(out.Rounds, round)
	}
	cl, _ := o.Val("conflicts").([]any)
	if len(cl) > 8 {
		cl = cl[:8]
	}
	for i, c := range cl {
		p := s(field(c, "path"), 200)
		wl, _ := field(c, "callsigns").([]any)
		var who []string
		for _, w := range wl {
			x, err := cs(w)
			if err != nil {
				return nil, err
			}
			who = append(who, x)
		}
		if p != "" && len(who) > 1 {
			var uniq []string
			for _, w := range who {
				if !slices.Contains(uniq, w) {
					uniq = append(uniq, w)
				}
			}
			out.Conflicts = append(out.Conflicts, &Conflict{ID: "c" + strconv.Itoa(i+1), Path: p, Callsigns: uniq})
		}
	}
	if e, ok := jsonx.AsObject(o.Val("estimate")); ok {
		num := func(v any) *float64 {
			if f, ok := v.(float64); ok && !math.IsInf(f, 0) && !math.IsNaN(f) && f >= 0 {
				return &f
			}
			return nil
		}
		out.Estimate = &givenEstimate{Minutes: num(e.Val("minutes")), Cost: num(e.Val("cost"))}
	}
	return out, nil
}

// replanned is the rounds of an operation whose plan is filed again after
// its first started rounds: those stay as they are, with the new words for
// them, and the rest of the new plan comes next. A plan may name the
// started rounds again, or only what is left.
func replanned(old []*Round, started int, plan []*Round) []*Round {
	started = min(started, len(old))
	out := slices.Clone(old[:started])
	for i := 0; i < started && len(plan) > 0; i++ {
		if !sameRound(out[i], plan[0]) {
			continue
		}
		r := *plan[0]
		r.StartedAt, r.EndedAt = out[i].StartedAt, out[i].EndedAt
		out[i] = &r
		plan = plan[1:]
	}
	return append(out, plan...)
}

// sameRound is whether a round of a new plan is one that has started: it
// has its title, or the very same work. "Round 2" is no title: parsePlan
// gives it to a round without one, by its place.
func sameRound(a, b *Round) bool {
	if strings.EqualFold(a.Title, b.Title) && !unnamedRE.MatchString(a.Title) {
		return true
	}
	return len(a.Tasks) > 0 && slices.EqualFunc(a.Tasks, b.Tasks, func(x, y PlanTask) bool {
		return x.Callsign == y.Callsign && x.What == y.What
	})
}

var unnamedRE = lazyre.New(`(?i)^round \d+$`)

// keepChoices is a new plan's conflicts with what the user already chose
// for the same files.
func keepChoices(old, plan []*Conflict) []*Conflict {
	for _, c := range plan {
		for _, o := range old {
			if o.Path == c.Path && o.Choice != "" && isConflictChoice(o.Choice, c) {
				c.Choice = o.Choice
			}
		}
	}
	return plan
}

var choiceRE = lazyre.New(`^(owner|first):([\p{L}\p{M}\p{N}-]+)$`)

func isConflictChoice(v any, c *Conflict) bool {
	if v == "ignore" {
		return true
	}
	s, ok := v.(string)
	if !ok {
		return false
	}
	m := choiceRE.FindStringSubmatch(s)
	return m != nil && slices.Contains(c.Callsigns, m[2])
}

// conflictOrder is what a conflict choice means, for the commander.
func conflictOrder(c *Conflict) string {
	choice := c.Choice
	if choice == "" {
		choice = "ignore"
	}
	how, who, _ := strings.Cut(choice, ":")
	if i := strings.IndexByte(who, ':'); i >= 0 {
		who = who[:i]
	}
	switch how {
	case "owner":
		return c.Path + ": only " + titleCase(who) + " changes it; the others ask " + titleCase(who) + " for what they need there."
	case "first":
		return c.Path + ": " + titleCase(who) + " changes it first, in round 1; the others start on it after."
	}
	return c.Path + ": left as it is; whoever lands second merges."
}

// ── Records ──────────────────────────────────────────────────────────

// Served is one operation in a unit's history (battle.ts' Service).
type Served struct {
	OpID    string   `json:"opId"`
	At      int64    `json:"at"`
	Won     bool     `json:"won"`
	Ended   bool     `json:"ended,omitempty"` // stopped by hand: neither won nor lost
	Minutes float64  `json:"minutes"`
	Cost    float64  `json:"cost"`
	Reworks float64  `json:"reworks"`
	With    []string `json:"with"`
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	sort.Float64s(s)
	m := len(s) >> 1
	if len(s)%2 == 1 {
		return s[m]
	}
	return (s[m-1] + s[m]) / 2
}

const (
	defaultMin  = 15
	defaultCost = 0.6
)

// usual is the minutes and dollars a unit usually takes (its median), or
// the defaults.
func usual(u *Unit) (minutes, cost float64) {
	h := u.History
	if len(h) == 0 {
		return defaultMin, defaultCost
	}
	ms := make([]float64, len(h))
	cs := make([]float64, len(h))
	for i, x := range h {
		ms[i], cs[i] = x.Minutes, x.Cost
	}
	cost = median(cs)
	if cost == 0 || math.IsNaN(cost) {
		cost = defaultCost
	}
	return median(ms), cost
}

// estimate is an operation's estimate: per round the slowest task (the
// units' usual times when the plan has none), and every member's usual cost.
func estimate(rounds []*Round, units []*Unit, given *givenEstimate) Estimate {
	by := map[string]*Unit{}
	for _, u := range units {
		by[u.Callsign] = u
	}
	minutes := 0.0
	for _, r := range rounds {
		slowest := 0.0
		for _, t := range r.Tasks {
			m := float64(defaultMin)
			switch {
			case t.Est != 0:
				m = float64(t.Est)
			case by[t.Callsign] != nil:
				m, _ = usual(by[t.Callsign])
			}
			slowest = math.Max(slowest, m)
		}
		minutes += slowest
	}
	var inPlan []string
	for _, r := range rounds {
		for _, t := range r.Tasks {
			if !slices.Contains(inPlan, t.Callsign) {
				inPlan = append(inPlan, t.Callsign)
			}
		}
	}
	cost := 0.0
	for _, c := range inPlan {
		if u := by[c]; u != nil {
			_, uc := usual(u)
			cost += uc
		} else {
			cost += defaultCost
		}
	}
	m := minutes
	if m == 0 {
		m = defaultMin
	}
	m = jsRound(m)
	c := jsRound(cost*100) / 100
	if given != nil && given.Minutes != nil {
		m = *given.Minutes
	}
	if given != nil && given.Cost != nil {
		c = *given.Cost
	}
	return Estimate{Minutes: m, Cost: c, Spread: jsRound(c*0.3*100) / 100}
}

type Support struct {
	Callsign string  `json:"callsign"`
	Ops      float64 `json:"ops"`
	Wins     float64 `json:"wins"`
}

// supportOf is who a unit fought beside: per callsign, operations together
// and how many were won.
func supportOf(u *Unit) []Support {
	var out []Support
	idx := map[string]int{}
	for _, h := range u.History {
		if h.Ended {
			continue
		}
		for _, c := range h.With {
			i, ok := idx[c]
			if !ok {
				i = len(out)
				idx[c] = i
				out = append(out, Support{Callsign: c})
			}
			out[i].Ops++
			if h.Won {
				out[i].Wins++
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Ops != out[j].Ops {
			return out[i].Ops > out[j].Ops
		}
		return out[i].Wins > out[j].Wins
	})
	if out == nil {
		out = []Support{}
	}
	return out
}

// isLink is two units that won together often enough to work better side
// by side.
func isLink(s Support) bool { return s.Ops >= 2 && s.Wins/s.Ops >= 0.75 }

type Mvp struct {
	Callsign string
	Why      []string
}

// mvpFrom is the MVP from what happened: engineers that passed without
// rework first, then the fastest, then the cheapest.
func mvpFrom(members []*Member, now int64) *Mvp {
	var engs []*Member
	for _, m := range members {
		if m.Role == "eng" && m.State != "withdrawn" && len(m.Segments) > 0 {
			engs = append(engs, m)
		}
	}
	if len(engs) == 0 {
		return nil
	}
	mins := map[string]float64{}
	fastest, cheapest := math.Inf(1), math.Inf(1)
	for _, m := range engs {
		mins[m.Callsign] = minutesIn(m, now)
		fastest = math.Min(fastest, mins[m.Callsign])
		cheapest = math.Min(cheapest, m.Cost)
	}
	sorted := slices.Clone(engs)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.Reworked != b.Reworked {
			return !a.Reworked
		}
		if mins[a.Callsign] != mins[b.Callsign] {
			return mins[a.Callsign] < mins[b.Callsign]
		}
		return a.Cost < b.Cost
	})
	best := sorted[0]
	why := []string{}
	if !best.Reworked {
		why = append(why, "first_pass")
	}
	if mins[best.Callsign] == fastest && len(engs) > 1 {
		why = append(why, "fastest")
	}
	if best.Cost == cheapest && len(engs) > 1 && cheapest > 0 {
		why = append(why, "cheapest")
	}
	return &Mvp{Callsign: best.Callsign, Why: why}
}

// ── Abilities ────────────────────────────────────────────────────────

type Ability struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Rank int    `json:"rank"`
	At   int64  `json:"at"`
	From string `json:"from"`
}

type PerkOption struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	From string `json:"from"`
}

type perk struct{ id, text, when string }

// perks is what a promotion can teach, by role; each is a standing
// instruction carried into every brief.
var perks = map[string][]perk{
	"eng": {
		{"tests-first", "Runs its area’s tests before handing in, and says how many passed.", "rework"},
		{"small-diffs", "Keeps each commit to one concern; no drive-by changes.", "clean"},
		{"read-neighbours", "Reads the interfaces it calls before changing them.", "rework"},
		{"ask-with-options", "When stuck, asks once with two options instead of stopping.", "wait"},
		{"steps", "Splits the work into steps it can check one by one.", "fast"},
		{"notes", "Leaves a three-line note of what changed and why.", ""},
		{"migrations", "Ships a migration with every schema change.", ""},
	},
	"rev": {
		{"run-all", "Runs every objective itself, not just the changed ones.", ""},
		{"one-list", "Sends back one list of everything wrong, not one issue at a time.", "rework"},
		{"diff-first", "Reads the whole diff before running anything.", "clean"},
		{"edge-cases", "Checks empty, huge and unicode input on every changed path.", ""},
	},
	"sco": {
		{"map-tests", "Lists each area’s test command and how long it takes.", "fast"},
		{"hot-files", "Names the files several members will touch.", "rework"},
		{"entry-points", "Starts the map from the entry points, not the folder tree.", ""},
	},
	"cmd": {
		{"contracts-first", "Fixes the shared interfaces in round 1, before anyone builds on them.", "rework"},
		{"fewer-asks", "Batches questions for the user into one request.", "wait"},
		{"budget-check", "Checks spend at every round and trims the plan before going over.", ""},
		{"parallel", "Starts every member that does not depend on another at once.", "fast"},
	},
}

// perkOptions is the two abilities a promotion offers: ones the unit does
// not have yet, those that fit what happened in this operation first.
func perkOptions(u *Unit, member *Member, op *Op, now int64, loc *time.Location) []PerkOption {
	have := map[string]bool{}
	for _, a := range u.Abilities {
		have[a.ID] = true
	}
	var pool []perk
	for _, p := range perks[u.Role] {
		if !have[p.id] {
			pool = append(pool, p)
		}
	}
	happened := map[string]bool{}
	if member != nil && member.Reworked {
		happened["rework"] = true
	} else {
		happened["clean"] = true
	}
	if member != nil {
		for _, s := range member.Segments {
			if s.Kind == "wait" {
				happened["wait"] = true
				break
			}
		}
		if um, _ := usual(u); minutesIn(member, now) < um {
			happened["fast"] = true
		}
	}
	fits := func(p perk) bool { return p.when != "" && happened[p.when] }
	sort.SliceStable(pool, func(i, j int) bool { return fits(pool[i]) && !fits(pool[j]) })
	at := now
	if op.EndedAt != nil {
		at = *op.EndedAt
	}
	day := time.UnixMilli(at).In(loc)
	from := fmt.Sprintf("%02d-%02d · %s", int(day.Month()), day.Day(), cut(firstLine(op.Task), 48))
	out := []PerkOption{}
	for i, p := range pool {
		if i == 2 {
			break
		}
		out = append(out, PerkOption{ID: p.id, Text: p.text, From: from})
	}
	return out
}

// ── Bases ────────────────────────────────────────────────────────────

// Base is a computer agents can run on. Raw is what it reported, the
// fields set over it (its JSON).
type Base struct {
	ID    string
	Label string
	State string
	Local bool
	Cores *float64
	Load  *float64
	Tools []string // nil: not reported
	Slots int
	Busy  int
	Raw   *jsonx.Object
}

func (b *Base) MarshalJSON() ([]byte, error) {
	o := jsonx.NewObject()
	if b.Raw != nil {
		o = b.Raw.Clone()
	}
	o.Set("label", b.Label)
	o.Set("id", b.ID)
	o.Set("state", b.State)
	o.Set("local", b.Local)
	o.Set("slots", b.Slots)
	o.Set("busy", b.Busy)
	return jsonx.Marshal(o), nil
}

// baseOf reads what a computer reported (sysinfo) into a base.
func baseOf(raw *jsonx.Object) *Base {
	b := &Base{Raw: raw}
	if raw == nil {
		return b
	}
	if f, ok := raw.Val("cores").(float64); ok {
		b.Cores = &f
	}
	if f, ok := raw.Val("load").(float64); ok {
		b.Load = &f
	}
	if l, ok := raw.Val("tools").([]any); ok {
		b.Tools = []string{}
		for _, t := range l {
			if s, ok := t.(string); ok {
				b.Tools = append(b.Tools, s)
			}
		}
	}
	if s, ok := raw.Val("label").(string); ok {
		b.Label = s
	}
	return b
}

var toolFor = map[string]string{"go": "go", "node": "node", "xcode": "xcode", "gradle": "gradle", "rust": "rust", "python": "python"}

// slotsFor is the concurrent agents a machine of this size runs well.
func slotsFor(cores *float64) int {
	c := 8.0
	if cores != nil {
		c = *cores
	}
	return int(math.Max(2, math.Min(8, math.Floor(c/2))))
}

// pickBase is a base for work of a kind: one that has its toolchain first
// (Xcode work only where Xcode is), then the idlest; nil when none fits.
func pickBase(kind string, bases []*Base, taken map[string]int) *Base {
	tool := toolFor[kind]
	var up []*Base
	for _, b := range bases {
		if b.State == "online" || b.Local {
			up = append(up, b)
		}
	}
	fit, known := up, up
	if tool != "" {
		fit, known = nil, nil
		for _, b := range up {
			if b.Tools == nil || slices.Contains(b.Tools, tool) {
				fit = append(fit, b)
			}
			if slices.Contains(b.Tools, tool) {
				known = append(known, b)
			}
		}
	}
	pool := known
	if len(known) == 0 {
		pool = fit
		if tool == "xcode" {
			pool = nil
		}
	}
	free := func(b *Base) int { return b.Slots - b.Busy - taken[b.ID] }
	idle := func(b *Base) float64 {
		l := 0.5
		if b.Load != nil {
			l = *b.Load
		}
		return l - float64(free(b))/float64(max(1, b.Slots))
	}
	var open []*Base
	for _, b := range pool {
		if free(b) > 0 {
			open = append(open, b)
		}
	}
	sort.SliceStable(open, func(i, j int) bool {
		a, b := open[i], open[j]
		if ia, ib := idle(a), idle(b); ia != ib {
			return ia < ib
		}
		return a.Local && !b.Local
	})
	if len(open) == 0 {
		return nil
	}
	return open[0]
}

// ── Squad record ─────────────────────────────────────────────────────

type SquadRecord struct {
	Wins   int    `json:"wins"`
	Losses int    `json:"losses"`
	Last   *int64 `json:"last"`
}

func squadRecord(ops []*Op, squad *Squad) SquadRecord {
	var rec SquadRecord
	for _, o := range ops {
		if o.SquadID != squad.ID || o.State == "active" {
			continue
		}
		switch o.State {
		case "won":
			rec.Wins++
		case "lost":
			rec.Losses++
		}
		at := o.StartedAt
		if o.EndedAt != nil {
			at = *o.EndedAt
		}
		last := int64(0)
		if rec.Last != nil {
			last = *rec.Last
		}
		v := max(last, at)
		rec.Last = &v
	}
	return rec
}
