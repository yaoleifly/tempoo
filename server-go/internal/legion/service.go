package legion

// service.go is legion.ts' LegionService: the store, its views, the
// scaffold and editing. ops.go has operations and the battle.
//
// One mutex guards the store. It is held through each synchronous stretch
// and let go around every host call and objective, where legion.ts awaits:
// state may change there in Node too.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/autopilot"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Error is a LegionError: a message and its HTTP status.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func lerr(status int, msg string) error { return &Error{status, msg} }

// Project is a LegionProject: a local Alma project.
type Project struct {
	ID, Name, Cwd string
}

// HerdrStart is what startHerdr opens a herdr chat with.
type HerdrStart struct {
	Text, Agent, Title, Cwd string
	Args                    []string
	NewWorkspace            bool
	Effort                  string // reasoningEffort: the agent's own effort flag
}

// LeadChild is one of a lead's threads, as LeadService.status tells.
type LeadChild struct {
	Ref       string
	N         int
	Title     string
	State     string
	LastReply *string
}

// Spawned is a thread LeadService.spawn started.
type Spawned struct {
	Ref   string `json:"ref"`
	N     int    `json:"n"`
	Title string `json:"title"`
	State string `json:"state"`
}

// Host is LegionHost. A nil func is a method the host lacks.
type Host struct {
	Project   func(id string) *Project
	ProjectAt func(cwd string) *Project
	// ProjectForFolder is the project an Alma chat about a folder goes in,
	// made when the folder has none; "" for none.
	ProjectForFolder func(ctx context.Context, folder string) string
	InstalledAgents  func(ctx context.Context) ([]string, error)
	Computers        func(ctx context.Context) ([]HostComputer, error)
	CreateThread     func(ctx context.Context, title, projectID, model, effort string) (string, error)
	SendAlma         func(ctx context.Context, threadID, text, model, effort string) (int, any)
	StartHerdr       func(ctx context.Context, b HerdrStart) (string, error)
	StartLead        func(ctx context.Context, ref, goal, title string, self bool) error
	Changed          func()
	LeadStatus       func(ctx context.Context, ref string) ([]LeadChild, bool)
	LeadSpawn        func(ctx context.Context, b *jsonx.Object) (Spawned, error)
	LeadSend         func(ctx context.Context, lead, child, text string) error
	Tell             func(ctx context.Context, ref, text string) (bool, error)
	// LeadState is what the commander's conversation is doing now, as a
	// thread state ("working", "idle", "needs_you", …); ok false when that is
	// not known (a computer that is away). Nil: commanders are not watched.
	LeadState func(ctx context.Context, ref string) (state string, ok bool)
	// StopTurn ends the turn a conversation is in, as its Stop button does;
	// nothing for one at rest. HoldLead keeps a commander from being woken
	// (lead.Hold) until LetLeadGo; known names the threads whose stop it
	// needn't hear of. All three may be nil.
	StopTurn   func(ctx context.Context, ref string) error
	HoldLead   func(ref string)
	LetLeadGo  func(ref string, known func(childRef string) bool)
	Notify     func(ref, title, body string, data *jsonx.Object)
	CostOf     func(ctx context.Context, ref string, since int64) (*float64, error)
	LocalBase  func(ctx context.Context) (*jsonx.Object, error)
	RemoteBase func(ctx context.Context, computerID string) (*jsonx.Object, error)
	Changes    func(ctx context.Context, cwd string) (*Changes, error)
}

// Options is LegionServiceOptions.
type Options struct {
	File string
	Host Host
	Now  func() int64
	// ObjectiveTimeout is how long one objective may run.
	ObjectiveTimeout time.Duration
	// Tick is how often active operations are checked.
	Tick time.Duration
	// Kill ends a timed-out objective (its process group); tests fake it.
	Kill func(pid int)
	// Git runs git in a folder (gitChurn); tests fake it.
	Git func(ctx context.Context, cwd string, args ...string) (string, error)
	// AskLLM lets Legion resolve natural-language objectives into verified host checks.
	AskLLM autopilot.LLMAskFn
}

const (
	objectiveTimeout = 15 * time.Minute
	tailMax          = 4000
	maxOps           = 200
	tickEvery        = 4 * time.Second
	costMs           = 30_000
	feedMax          = 200
	historyMax       = 40
)

type store struct {
	Version int      `json:"version"`
	Units   []*Unit  `json:"units"`
	Squads  []*Squad `json:"squads"`
	Ops     []*Op    `json:"ops"`
	// Tells wait for their commanders; on disk, so a restart keeps them.
	Tells []queuedTell `json:"tells,omitempty"`
}

// queuedTell is a message waiting for a commander whose conversation is
// busy. It is kept in legion.json: a restart must not lose the briefing or
// the user's answer (postmortem 609).
type queuedTell struct {
	Op   string `json:"op,omitempty"`
	Ref  string `json:"ref"`
	Text string `json:"text"`
	At   int64  `json:"at"`
	// User: the user's own words to the commander. They reach one the user
	// stopped too; the rest waits until the operation goes on.
	User bool `json:"user,omitempty"`
}

// Service is LegionService.
type Service struct {
	opts Options
	host Host

	mu       sync.Mutex
	st       store
	broken   bool
	ticking  bool
	lastCost int64
	timer    chan struct{}
	tellTick chan struct{}
	// tellsDirty is whether st.Tells differs from the file's.
	tellsDirty bool
	closed     bool
	bg         sync.WaitGroup

	flushMu sync.Mutex

	// watched and debriefing are by operation, under mu: what the watch
	// saw, and whose objectives are running.
	watched    map[string]*watching
	debriefing map[string]bool

	stopAgain time.Duration // stop.go; a test makes it short
}

// New loads the store; Start watches active operations.
func New(o Options) *Service {
	if o.ObjectiveTimeout <= 0 {
		o.ObjectiveTimeout = objectiveTimeout
	}
	if o.Tick <= 0 {
		o.Tick = tickEvery
	}
	if o.Kill == nil {
		o.Kill = killObjective
	}
	if o.Git == nil {
		o.Git = runGit
	}
	s := &Service{opts: o, host: o.Host, watched: map[string]*watching{}, debriefing: map[string]bool{}, stopAgain: stopAgain}
	s.st = store{Version: 1, Units: []*Unit{}, Squads: []*Squad{}, Ops: []*Op{}}
	s.load()
	return s
}

func (s *Service) now() int64 {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return time.Now().UnixMilli()
}

// unlocked runs f with the store's lock let go (an await in legion.ts).
func (s *Service) unlocked(f func()) {
	s.mu.Unlock()
	defer s.mu.Lock()
	f()
}

// goBg runs f in the background; mu is held.
func (s *Service) goBg(f func()) {
	if s.closed {
		return
	}
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		f()
	}()
}

func newID(p string) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return p + "_" + hex.EncodeToString(b)
}

// ── Store ────────────────────────────────────────────────────────────

func (s *Service) load() {
	text, err := os.ReadFile(s.opts.File)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("[legion] load: %v", err)
		}
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(text, &raw); err != nil {
		if _, perr := jsonx.Parse(text); perr != nil {
			log.Printf("[legion] load: %v", perr)
		}
		return
	}
	if raw == nil {
		return
	}
	isArray := func(m json.RawMessage) bool {
		t := bytes.TrimSpace(m)
		return len(t) > 0 && t[0] == '['
	}
	// Valid JSON Go cannot type is kept as it is: never written over.
	fail := func(what string, err error) {
		log.Printf("[legion] load %s: %v (the file is left as it is)", what, err)
		s.broken = true
	}
	st := store{Version: 1, Units: []*Unit{}, Squads: []*Squad{}, Ops: []*Op{}}
	if m := raw["units"]; isArray(m) {
		if err := json.Unmarshal(m, &st.Units); err != nil {
			fail("units", err)
			return
		}
	}
	if m := raw["squads"]; isArray(m) {
		if err := json.Unmarshal(m, &st.Squads); err != nil {
			fail("squads", err)
			return
		}
	}
	if m := raw["ops"]; isArray(m) {
		if err := json.Unmarshal(m, &st.Ops); err != nil {
			fail("ops", err)
			return
		}
	}
	if m := raw["tells"]; isArray(m) {
		if err := json.Unmarshal(m, &st.Tells); err != nil {
			fail("tells", err)
			return
		}
	}
	st.Units = slices.DeleteFunc(st.Units, func(u *Unit) bool { return u == nil })
	st.Squads = slices.DeleteFunc(st.Squads, func(x *Squad) bool { return x == nil })
	st.Ops = slices.DeleteFunc(st.Ops, func(o *Op) bool { return o == nil })
	for _, u := range st.Units {
		if u.Notes == nil {
			u.Notes = []string{}
		}
	}
	for _, x := range st.Squads {
		if x.Slots == nil {
			x.Slots = []Slot{}
		}
		if x.Objectives == nil {
			x.Objectives = []Objective{}
		}
	}
	for _, o := range st.Ops {
		if o.Debriefs == nil {
			o.Debriefs = []Debrief{}
		}
		if o.Reworks.Object == nil {
			o.Reworks.Object = jsonx.NewObject()
		}
	}
	s.st = st
}

func (s *Service) save() {
	if s.broken {
		log.Printf("[legion] save: skipped, %s could not be read", s.opts.File)
	} else if err := s.write(); err != nil {
		log.Printf("[legion] save: %v", err)
	}
	if s.host.Changed != nil {
		s.host.Changed()
	}
}

func (s *Service) write() error {
	if err := os.MkdirAll(filepath.Dir(s.opts.File), 0o755); err != nil {
		return err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(&s.st); err != nil {
		return err
	}
	tmp := s.opts.File + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, bytes.TrimRight(b.Bytes(), "\n"), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.opts.File); err != nil {
		return err
	}
	s.tellsDirty = false
	return nil
}

// ── Views ────────────────────────────────────────────────────────────

type unitRecord struct {
	Rate          float64 `json:"rate"`
	ReworkRate    float64 `json:"reworkRate"`
	MedianMinutes float64 `json:"medianMinutes"`
	CostPerOp     float64 `json:"costPerOp"`
}

type supportView struct {
	Support
	Link bool `json:"link"`
}

// UnitView is a unit with its rank, squads and record.
type UnitView struct {
	*Unit
	Rank     int           `json:"rank"`
	RankName string        `json:"rankName"`
	Squads   []string      `json:"squads"`
	Record   unitRecord    `json:"record"`
	Support  []supportView `json:"support"`
	Busy     bool          `json:"busy"`
}

type slotView struct {
	Slot
	Unit    *UnitView `json:"unit"`
	Recruit bool      `json:"recruit"`
}

// SquadView is a squad with its units, operations and record.
type SquadView struct {
	*Squad
	Slots    []slotView  `json:"slots"`
	ActiveOp *Op         `json:"activeOp"`
	LastOp   *Op         `json:"lastOp"`
	Record   SquadRecord `json:"record"`
	Links    []int       `json:"links"`
}

type opSquad struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Formation  string      `json:"formation"`
	Cwd        string      `json:"cwd"`
	Orders     Orders      `json:"orders"`
	Signoff    bool        `json:"signoff"`
	Objectives []Objective `json:"objectives"`
}

// OpView is an operation with what a battle panel needs around it.
type OpView struct {
	Op       *Op     `json:"op"`
	Squad    opSquad `json:"squad"`
	Progress Obj     `json:"progress"`
	// Say is for the commander that ran the command (Pause).
	Say string `json:"say,omitempty"`
}

func (s *Service) unitView(u *Unit) *UnitView {
	rank := rankOf(u.Stats)
	st := u.Stats
	v := &UnitView{Unit: u, Rank: rank, RankName: rankName(rank), Squads: []string{}, Support: []supportView{}}
	for _, x := range s.st.Squads {
		if slices.ContainsFunc(x.Slots, func(sl Slot) bool { return sl.UnitID == u.ID }) {
			v.Squads = append(v.Squads, x.ID)
		}
	}
	mins := make([]float64, len(u.History))
	for i, h := range u.History {
		mins[i] = h.Minutes
	}
	v.Record.MedianMinutes = jsRound(median(mins))
	if st.Ops != 0 {
		v.Record.Rate = st.Wins / st.Ops
		v.Record.ReworkRate = st.Reworks / st.Ops
		v.Record.CostPerOp = jsRound(st.cost()/st.Ops*100) / 100
	}
	for _, x := range supportOf(u) {
		v.Support = append(v.Support, supportView{x, isLink(x)})
	}
	for _, o := range s.st.Ops {
		if o.State == "active" && slices.ContainsFunc(o.Members, func(m *Member) bool { return m.UnitID == u.ID && m.State != "withdrawn" }) {
			v.Busy = true
			break
		}
	}
	return v
}

func (s *Service) squadView(x *Squad) *SquadView {
	var ops []*Op
	for _, o := range s.st.Ops {
		if o.SquadID == x.ID {
			ops = append(ops, o)
		}
	}
	recruits := map[string]bool{}
	if x.Scaffold != nil {
		for _, id := range x.Scaffold.Recruits {
			recruits[id] = true
		}
	}
	v := &SquadView{Squad: x, Slots: []slotView{}, Record: squadRecord(ops, x), Links: []int{}}
	for _, sl := range x.Slots {
		sv := slotView{Slot: sl, Recruit: recruits[sl.UnitID]}
		if u := s.unit(sl.UnitID); u != nil {
			sv.Unit = s.unitView(u)
		}
		v.Slots = append(v.Slots, sv)
	}
	var ended []*Op
	for _, o := range ops {
		if o.State == "active" {
			if v.ActiveOp == nil {
				v.ActiveOp = o
			}
		} else {
			ended = append(ended, o)
		}
	}
	endedAt := func(o *Op) int64 {
		if o.EndedAt != nil {
			return *o.EndedAt
		}
		return 0
	}
	sort.SliceStable(ended, func(i, j int) bool { return endedAt(ended[i]) > endedAt(ended[j]) })
	if len(ended) > 0 {
		v.LastOp = ended[0]
	}
	for i, sl := range x.Slots {
		a := s.unit(sl.UnitID)
		if a == nil || i+1 >= len(x.Slots) {
			continue
		}
		b := s.unit(x.Slots[i+1].UnitID)
		if b == nil {
			continue
		}
		for _, sup := range supportOf(a) {
			if sup.Callsign == b.Callsign {
				if isLink(sup) {
					v.Links = append(v.Links, i)
				}
				break
			}
		}
	}
	return v
}

func (s *Service) opView(op *Op) *OpView {
	v := &OpView{Op: op, Progress: Obj{jsonx.NewObject()}}
	for _, m := range op.Members {
		v.Progress.Set(m.Callsign, progressOf(m, op.Board))
	}
	if x := s.squadOf(op); x != nil {
		v.Squad = opSquad{ID: x.ID, Name: x.Name, Formation: x.Formation, Cwd: x.Cwd, Orders: x.Orders, Signoff: x.Signoff, Objectives: x.Objectives}
	} else {
		v.Squad = opSquad{ID: op.SquadID, Formation: "relay", Orders: defaultOrders}
	}
	if v.Squad.Objectives == nil {
		v.Squad.Objectives = []Objective{}
	}
	return v
}

func (s *Service) unit(id string) *Unit {
	for _, u := range s.st.Units {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (s *Service) squadOf(op *Op) *Squad {
	for _, x := range s.st.Squads {
		if x.ID == op.SquadID {
			return x
		}
	}
	return nil
}

// findUnit is a unit by id or callsign.
func (s *Service) findUnit(v any) (*Unit, error) {
	k := strings.ToLower(str(v))
	if k != "" {
		for _, u := range s.st.Units {
			if u.ID == k || u.Callsign == k {
				return u, nil
			}
		}
	}
	return nil, lerr(404, strings.TrimSpace("no unit "+k))
}

// findSquad is a squad by id or name; with none given, the one for cwd. The
// only squad there is stands in for a caller that says nothing of where it
// is, never for one in another project: a chat in B that ran `alma legion
// deploy` became the commander of A's squad, its members at work in A's
// folder and their reports in B's chat (X: @0x0000001b).
func (s *Service) findSquad(v any, cwd string) (*Squad, error) {
	k := str(v)
	all := s.st.Squads
	if k != "" {
		for _, x := range all {
			if x.ID == k {
				return x, nil
			}
		}
		for _, x := range all {
			if strings.EqualFold(x.Name, k) {
				return x, nil
			}
		}
		return nil, lerr(404, "no squad "+k)
	}
	if cwd != "" {
		if x := squadAt(all, cwd); x != nil {
			return x, nil
		}
		return nil, lerr(404, noSquadHere(all, cwd))
	}
	if len(all) == 1 {
		return all[0], nil
	}
	return nil, lerr(404, "which squad? (pass --squad)")
}

func (s *Service) findOp(v any, lead string) (*Op, error) {
	k := str(v)
	var found *Op
	if k != "" {
		for _, o := range s.st.Ops {
			if o.ID == k {
				found = o
				break
			}
		}
	} else if lead != "" {
		for _, o := range s.st.Ops {
			if o.Lead == lead && (found == nil || o.StartedAt > found.StartedAt) {
				found = o
			}
		}
	}
	if found == nil {
		if k != "" {
			return nil, lerr(404, "no operation "+k)
		}
		return nil, lerr(404, "which operation? (pass --op)")
	}
	return found, nil
}

// coalesce is `a ?? b`: the first key with a value.
func coalesce(o *jsonx.Object, keys ...string) any {
	for _, k := range keys {
		if v := o.Val(k); v != nil {
			return v
		}
	}
	return nil
}

// Roster is every unit, best rank first.
func (s *Service) Roster() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*UnitView, 0, len(s.st.Units))
	for _, u := range s.st.Units {
		out = append(out, s.unitView(u))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Rank != out[j].Rank {
			return out[i].Rank > out[j].Rank
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return map[string]any{"units": out}
}

// Squads lists squads, by project or folder.
func (s *Service) Squads(q *jsonx.Object) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	cwd, pid := str(q.Val("cwd")), str(q.Val("projectId"))
	out := []*SquadView{}
	for _, x := range s.st.Squads {
		if pid != "" && (x.ProjectID == nil || *x.ProjectID != pid) {
			continue
		}
		if cwd != "" && x.Cwd != cwd {
			continue
		}
		out = append(out, s.squadView(x))
	}
	return map[string]any{"squads": out}
}

// Squad is one squad.
func (s *Service) Squad(q *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, err := s.findSquad(coalesce(q, "squad", "id"), str(q.Val("cwd")))
	if err != nil {
		return nil, err
	}
	return s.squadView(x), nil
}

// Ops is the newest 50 operations, of one squad or all.
func (s *Service) Ops(q *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.st.Ops
	if k := str(q.Val("squad")); k != "" {
		x, err := s.findSquad(k, "")
		if err != nil {
			return nil, err
		}
		list = nil
		for _, o := range s.st.Ops {
			if o.SquadID == x.ID {
				list = append(list, o)
			}
		}
	}
	out := slices.Clone(list)
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	if len(out) > 50 {
		out = out[:50]
	}
	if out == nil {
		out = []*Op{}
	}
	return map[string]any{"ops": out}, nil
}

// ── Scaffold ─────────────────────────────────────────────────────────

type place struct {
	cwd       string
	projectID *string
	name      string
}

// where is where a body points: a project id, or a folder.
func (s *Service) where(b *jsonx.Object) (place, error) {
	if pid := str(b.Val("projectId")); pid != "" {
		var p *Project
		if s.host.Project != nil {
			p = s.host.Project(pid)
		}
		if p == nil {
			return place{}, lerr(404, "project not found")
		}
		if p.Cwd == "" {
			return place{}, lerr(400, "this project has no folder on this computer")
		}
		return place{p.Cwd, strp(p.ID), p.Name}, nil
	}
	cwd := str(b.Val("cwd"))
	if cwd == "" {
		return place{}, lerr(400, "cwd or projectId required")
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = filepath.Clean(cwd)
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return place{}, lerr(400, abs+" is not a folder")
	}
	var p *Project
	if s.host.ProjectAt != nil {
		p = s.host.ProjectAt(abs)
	}
	at := place{cwd: abs, name: filepath.Base(abs)}
	if p != nil {
		at.projectID = strp(p.ID)
		if p.Name != "" {
			at.name = p.Name
		}
	}
	return at, nil
}

// scan reads a folder: its regions (root and first level), their tests and
// how busy each was this month. It touches no store: call it unlocked.
func (s *Service) scan(ctx context.Context, cwd, name string) *Scan {
	churn := s.gitChurn(ctx, cwd)
	look := func(dir string) *Region {
		abs := filepath.Join(cwd, dir)
		entries, err := os.ReadDir(abs)
		if err != nil {
			return nil
		}
		files := map[string]bool{}
		for _, e := range entries {
			files[e.Name()] = true
		}
		var pkg any
		if files["package.json"] {
			if text, err := os.ReadFile(filepath.Join(abs, "package.json")); err == nil {
				if v, err := jsonx.Parse(text); err == nil {
					pkg = v
				}
			}
		}
		kind, test, ok := regionOf(files, pkg)
		if !ok {
			return nil
		}
		r := &Region{Dir: dir, Kind: kind, Test: test}
		if dir != "" {
			r.Churn = churn[dir]
		}
		return r
	}
	sc := &Scan{Name: name, Regions: []*Region{}, Agents: []string{}, Computers: []HostComputer{}}
	root := look("")
	if root != nil {
		sc.Regions = append(sc.Regions, root)
	}
	entries, _ := os.ReadDir(cwd)
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() || strings.HasPrefix(n, ".") || skipDirs[n] {
			continue
		}
		if r := look(n); r != nil {
			sc.Regions = append(sc.Regions, r)
		} else if churn[n] > 0 {
			sc.Regions = append(sc.Regions, &Region{Dir: n, Kind: "dir", Churn: churn[n]})
		}
	}
	if root != nil && len(sc.Regions) > 1 {
		root.Churn = churn[""]
	}
	if s.host.InstalledAgents != nil {
		if list, err := s.host.InstalledAgents(ctx); err == nil {
			for _, a := range list {
				if isAgent(a) {
					sc.Agents = append(sc.Agents, a)
				}
			}
		}
	}
	if s.host.Computers != nil {
		if list, err := s.host.Computers(ctx); err == nil && list != nil {
			sc.Computers = list
		}
	}
	return sc
}

// gitChurn is files changed per top-level folder in the last 30 days;
// empty outside git.
func (s *Service) gitChurn(ctx context.Context, cwd string) map[string]int {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := s.opts.Git(ctx, cwd, "log", "--since=30.days", "--name-only", "--pretty=format:", "--no-renames", "-n", "2000")
	if err != nil || len(out) > 16<<20 {
		return map[string]int{}
	}
	return churnByDir(out)
}

func runGit(ctx context.Context, cwd string, args ...string) (string, error) {
	c := exec.CommandContext(ctx, "git", args...)
	c.Dir = cwd
	out, err := c.Output()
	return string(out), err
}

func (s *Service) newUnit(role, agent, callsign string) *Unit {
	return &Unit{ID: newID("u"), Callsign: callsign, Role: role, Agent: agent, Notes: []string{}, Stats: emptyStats(), CreatedAt: s.now()}
}

func (s *Service) callsigns() []string {
	out := make([]string, len(s.st.Units))
	for i, u := range s.st.Units {
		out[i] = u.Callsign
	}
	return out
}

func (s *Service) squadNames() []string {
	out := make([]string, len(s.st.Squads))
	for i, x := range s.st.Squads {
		out[i] = x.Name
	}
	return out
}

// Scaffold reads the project and makes a squad for it: veterans where the
// roster has them, recruits for the rest. With squad it re-templates that
// fresh scaffold in place.
func (s *Service) Scaffold(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	template := "standard"
	if isTemplate(b.Val("template")) {
		template = b.Val("template").(string)
	}
	var squad *Squad
	if str(b.Val("squad")) != "" {
		x, err := s.findSquad(b.Val("squad"), "")
		if err != nil {
			return nil, err
		}
		if x.Scaffold == nil {
			return nil, lerr(409, "this squad has been changed by hand; its template is fixed")
		}
		if s.activeOp(x.ID) != nil {
			return nil, lerr(409, "this squad is in an operation")
		}
		squad = x
	}
	var at place
	if squad != nil {
		at = place{squad.Cwd, squad.ProjectID, squad.Scaffold.Scan.Name}
	} else {
		var err error
		if at, err = s.where(b); err != nil {
			return nil, err
		}
	}
	var sc *Scan
	s.unlocked(func() { sc = s.scan(ctx, at.cwd, at.name) })
	if squad != nil {
		s.dropRecruits(squad)
	}
	plan := planSlots(sc, template)
	slots, recruits := staff(plan, s.st.Units, s.newUnit)
	s.st.Units = append(s.st.Units, recruits...)
	objectives := objectivesOf(sc)
	if objectives == nil {
		objectives = []Objective{}
	}
	ids := make([]string, len(recruits))
	for i, u := range recruits {
		ids[i] = u.ID
	}
	summary := ScanSummary{Name: sc.Name, Regions: len(sc.Regions), Agents: sc.Agents, Computers: len(sc.Computers), Objectives: len(objectives)}
	now := s.now()
	scaffold := &Scaffold{Template: template, Recruits: ids, Scan: summary}
	if squad != nil {
		squad.Formation = formationOf[template]
		squad.Slots = slots
		squad.Objectives = objectives
		squad.Scaffold = scaffold
		squad.UpdatedAt = now
	} else {
		name := str(b.Val("name"))
		if name == "" {
			name = squadName(sc.Name, s.squadNames())
		}
		squad = &Squad{
			ID: newID("sq"), Name: name, Cwd: at.cwd, ProjectID: at.projectID, Formation: formationOf[template],
			Slots: slots, Orders: defaultOrders, Objectives: objectives, Scaffold: scaffold, CreatedAt: now, UpdatedAt: now,
		}
		s.st.Squads = append(s.st.Squads, squad)
	}
	s.save()
	return s.squadView(squad), nil
}

// dropRecruits removes a scaffold's recruits that serve nowhere else and
// never fought.
func (s *Service) dropRecruits(x *Squad) {
	ids := map[string]bool{}
	if x.Scaffold != nil {
		for _, id := range x.Scaffold.Recruits {
			ids[id] = true
		}
	}
	s.st.Units = slices.DeleteFunc(s.st.Units, func(u *Unit) bool {
		if !ids[u.ID] || u.Stats.Ops > 0 {
			return false
		}
		for _, o := range s.st.Squads {
			if o.ID != x.ID && slices.ContainsFunc(o.Slots, func(sl Slot) bool { return sl.UnitID == u.ID }) {
				return false
			}
		}
		return true
	})
}

// Undo removes a fresh scaffold: the squad and its recruits; veterans stay.
func (s *Service) Undo(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, err := s.findSquad(b.Val("squad"), "")
	if err != nil {
		return nil, err
	}
	if x.Scaffold == nil {
		return nil, lerr(409, "only a fresh scaffold can be undone; use delete")
	}
	if s.activeOp(x.ID) != nil {
		return nil, lerr(409, "this squad is in an operation")
	}
	before := s.callsigns()
	s.dropRecruits(x)
	s.st.Squads = slices.DeleteFunc(s.st.Squads, func(o *Squad) bool { return o.ID == x.ID })
	s.save()
	after := s.callsigns()
	removed := []string{}
	for _, c := range before {
		if !slices.Contains(after, c) && !slices.Contains(removed, c) {
			removed = append(removed, c)
		}
	}
	return map[string]any{"ok": true, "removed": removed}, nil
}

// ── Editing ──────────────────────────────────────────────────────────

// touched: once edited by hand, the squad is the user's (its recruits stay).
func (s *Service) touched(x *Squad) {
	x.Scaffold = nil
	x.UpdatedAt = s.now()
}

// CreateSquad is an empty squad for a folder or project.
func (s *Service) CreateSquad(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, err := s.where(b)
	if err != nil {
		return nil, err
	}
	now := s.now()
	name := str(b.Val("name"))
	if name == "" {
		name = squadName(at.name, s.squadNames())
	}
	formation := "relay"
	if isFormation(b.Val("formation")) {
		formation = b.Val("formation").(string)
	}
	x := &Squad{
		ID: newID("sq"), Name: name, Cwd: at.cwd, ProjectID: at.projectID, Formation: formation,
		Slots: []Slot{}, Orders: defaultOrders, Objectives: []Objective{}, CreatedAt: now, UpdatedAt: now,
	}
	s.st.Squads = append(s.st.Squads, x)
	s.save()
	return s.squadView(x), nil
}

// UpdateSquad edits a squad's name, formation, orders, objectives, sign-off
// and slots.
func (s *Service) UpdateSquad(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, err := s.findSquad(b.Val("squad"), "")
	if err != nil {
		return nil, err
	}
	if n := str(b.Val("name")); n != "" {
		x.Name = cut(n, 80)
	}
	if isFormation(b.Val("formation")) {
		x.Formation = b.Val("formation").(string)
	}
	if o, ok := jsonx.AsObject(b.Val("orders")); ok {
		was := x.Orders
		x.Orders = ordersOf(mergeOrders(x.Orders, o))
		s.ordersChanged(x, was)
	} else if _, ok := b.Val("orders").([]any); ok {
		x.Orders = ordersOf(mergeOrders(x.Orders, jsonx.NewObject()))
	}
	if list, ok := b.Val("objectives").([]any); ok {
		objs, err := objectivesFrom(list)
		if err != nil {
			return nil, err
		}
		x.Objectives = objs
	}
	if v, ok := b.Val("signoff").(bool); ok {
		x.Signoff = v
	}
	if list, ok := b.Val("slots").([]any); ok {
		slots := []Slot{}
		for _, e := range list {
			o, _ := jsonx.AsObject(e)
			var key any
			if o != nil {
				key = coalesce(o, "unitId", "callsign")
			}
			u, err := s.findUnit(key)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(slots, func(sl Slot) bool { return sl.UnitID == u.ID }) {
				continue
			}
			sl := Slot{UnitID: u.ID}
			if a, ok := o.Val("area").(string); ok && o != nil {
				sl.Area = strp(jsonx.TrimJS(a))
			}
			slots = append(slots, sl)
		}
		x.Slots = slots
	}
	s.touched(x)
	s.save()
	return s.squadView(x), nil
}

// mergeOrders is {...orders, ...b}.
func mergeOrders(o Orders, b *jsonx.Object) *jsonx.Object {
	raw, _ := json.Marshal(o)
	v, _ := jsonx.Parse(raw)
	out, ok := jsonx.AsObject(v)
	if !ok {
		out = jsonx.NewObject()
	}
	for _, k := range b.Keys() {
		out.Set(k, b.Val(k))
	}
	return out
}

// DeleteSquad removes a squad not in an operation.
func (s *Service) DeleteSquad(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	x, err := s.findSquad(b.Val("squad"), "")
	if err != nil {
		return nil, err
	}
	if s.activeOp(x.ID) != nil {
		return nil, lerr(409, "this squad is in an operation")
	}
	s.st.Squads = slices.DeleteFunc(s.st.Squads, func(o *Squad) bool { return o.ID == x.ID })
	s.save()
	return map[string]any{"ok": true}, nil
}

// strsOf is (v as unknown[]).map(str).filter(Boolean).slice(0, n).
func strsOf(list []any, n int) []string {
	out := []string{}
	for _, e := range list {
		if x := str(e); x != "" {
			out = append(out, x)
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// Recruit is a new unit; with squad, it joins that squad too.
func (s *Service) Recruit(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	role := "eng"
	if rv := str(b.Val("role")); rv != "" {
		if !isRole(rv) {
			return nil, lerr(400, "unknown role "+rv+"; supported: "+strings.Join(roles, ", "))
		}
		role = rv
	}
	agent := "claude"
	if av := str(b.Val("agent")); av != "" {
		if !isAgent(av) {
			return nil, lerr(400, "unknown agent "+av+"; supported: "+strings.Join(agents, ", "))
		}
		agent = av
	} else if role == "cmd" {
		agent = "alma"
	}
	taken := s.callsigns()
	callsign := strings.ToLower(str(b.Val("callsign")))
	if callsign == "" {
		callsign = nextCallsign(taken)
	}
	if !callsignRE.MatchString(callsign) {
		return nil, lerr(400, "a callsign is up to 24 letters, digits and dashes, starting with a letter")
	}
	if slices.Contains(taken, callsign) {
		return nil, lerr(409, titleCase(callsign)+" is already on the roster")
	}
	u := s.newUnit(role, agent, callsign)
	if m := str(b.Val("model")); m != "" {
		u.Model = m
	}
	if e := str(b.Val("effort")); e != "" {
		u.Effort = e
	}
	if list, ok := b.Val("notes").([]any); ok {
		u.Notes = strsOf(list, 12)
	}
	if list, ok := b.Val("skills").([]any); ok {
		u.Skills = strsOf(list, 12)
	}
	if ref := str(b.Val("fromRef")); ref != "" {
		u.Origin = &Origin{Ref: ref, Title: cut(str(b.Val("fromTitle")), 120)}
	}
	if c, ok := jsonx.AsObject(b.Val("computer")); ok {
		id, ok1 := c.Val("id").(string)
		lb, ok2 := c.Val("label").(string)
		if ok1 && ok2 {
			u.Computer = &Computer{ID: id, Label: lb}
		}
	}
	s.st.Units = append(s.st.Units, u)
	if str(b.Val("squad")) != "" {
		x, err := s.findSquad(b.Val("squad"), "")
		if err != nil {
			return nil, err
		}
		sl := Slot{UnitID: u.ID}
		if a, ok := b.Val("area").(string); ok {
			sl.Area = strp(jsonx.TrimJS(a))
		}
		x.Slots = append(x.Slots, sl)
		s.touched(x)
	}
	s.save()
	return s.unitView(u), nil
}

// UpdateUnit edits a unit.
func (s *Service) UpdateUnit(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.findUnit(b.Val("unit"))
	if err != nil {
		return nil, err
	}
	if rv := str(b.Val("role")); rv != "" {
		if !isRole(rv) {
			return nil, lerr(400, "unknown role "+rv+"; supported: "+strings.Join(roles, ", "))
		}
		u.Role = rv
	}
	if av := str(b.Val("agent")); av != "" {
		if !isAgent(av) {
			return nil, lerr(400, "unknown agent "+av+"; supported: "+strings.Join(agents, ", "))
		}
		// Efforts are each agent's own words: another agent starts at its default.
		if av != u.Agent && !b.Has("effort") {
			u.Effort = ""
		}
		u.Agent = av
	}
	if b.Has("model") {
		u.Model = str(b.Val("model"))
	}
	if b.Has("effort") {
		u.Effort = str(b.Val("effort"))
	}
	if b.Has("computer") {
		u.Computer = nil
		if c, ok := jsonx.AsObject(b.Val("computer")); ok {
			id, ok1 := c.Val("id").(string)
			lb, ok2 := c.Val("label").(string)
			if ok1 && ok2 {
				u.Computer = &Computer{ID: id, Label: lb}
			}
		}
	}
	if list, ok := b.Val("notes").([]any); ok {
		u.Notes = strsOf(list, 12)
	}
	if list, ok := b.Val("skills").([]any); ok {
		u.Skills = strsOf(list, 12)
	}
	if c := strings.ToLower(str(b.Val("callsign"))); c != "" {
		if !callsignRE.MatchString(c) {
			return nil, lerr(400, "a callsign is up to 24 letters, digits and dashes, starting with a letter")
		}
		for _, x := range s.st.Units {
			if x.ID != u.ID && x.Callsign == c {
				return nil, lerr(409, titleCase(c)+" is already on the roster")
			}
		}
		u.Callsign = c
	}
	for _, x := range s.st.Squads {
		if x.Scaffold != nil && slices.ContainsFunc(x.Slots, func(sl Slot) bool { return sl.UnitID == u.ID }) {
			s.touched(x)
		}
	}
	s.save()
	return s.unitView(u), nil
}

// Dismiss takes a unit off the roster and out of every squad.
func (s *Service) Dismiss(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.findUnit(b.Val("unit"))
	if err != nil {
		return nil, err
	}
	for _, x := range s.st.Squads {
		if !slices.ContainsFunc(x.Slots, func(sl Slot) bool { return sl.UnitID == u.ID }) {
			continue
		}
		if s.activeOp(x.ID) != nil {
			return nil, lerr(409, titleCase(u.Callsign)+" is in an operation")
		}
		x.Slots = slices.DeleteFunc(x.Slots, func(sl Slot) bool { return sl.UnitID == u.ID })
		s.touched(x)
	}
	s.st.Units = slices.DeleteFunc(s.st.Units, func(x *Unit) bool { return x.ID == u.ID })
	s.save()
	return map[string]any{"ok": true}, nil
}

// ── Standing orders and objectives ───────────────────────────────────

// ordersOf reads standing orders, each field its default when not valid.
func ordersOf(o *jsonx.Object) Orders {
	num := func(k string, d, mx float64) float64 {
		if f, ok := o.Val(k).(float64); ok && f > 0 && !isInf(f) {
			return min(f, mx)
		}
		return d
	}
	boolOf := func(k string, d bool) bool {
		if v, ok := o.Val(k).(bool); ok {
			return v
		}
		return d
	}
	one := func(k string, all []string, d string) string {
		if v, ok := o.Val(k).(string); ok && slices.Contains(all, v) {
			return v
		}
		return d
	}
	D := defaultOrders
	out := Orders{
		Budget:                num("budget", D.Budget, 10_000),
		TimeLimit:             jsRound(num("timeLimit", D.TimeLimit, 7*24*60)),
		AskOnlyForPermissions: boolOf("askOnlyForPermissions", D.AskOnlyForPermissions),
		Worktrees:             boolOf("worktrees", D.Worktrees),
		NoPushMain:            boolOf("noPushMain", D.NoPushMain),
		Base:                  D.Base,
		MaxRework:             D.MaxRework,
		OverBudget:            one("overBudget", []string{"pause", "ask", "continue"}, D.OverBudget),
		Reports:               one("reports", []string{"rounds", "all"}, D.Reports),
		OnFail:                one("onFail", []string{"continue", "halt"}, D.OnFail),
		ConfirmBrief:          boolOf("confirmBrief", D.ConfirmBrief),
	}
	if v, ok := o.Val("base").(string); ok {
		// "" / "local" / "this" / "here" all mean this computer (kept as "here",
		// never falling back to auto: yetone/alma-releases#951, Discord: jym).
		out.Base = cut(jsonx.TrimJS(v), 80)
		if out.Base == "" || isLocalBase(out.Base) {
			out.Base = "here"
		} else if strings.EqualFold(out.Base, "auto") {
			out.Base = "auto"
		}
	}
	if f, ok := o.Val("maxRework").(float64); ok && f >= 0 {
		out.MaxRework = min(9, jsRound(f))
	}
	return out
}

func isInf(f float64) bool { return f > 1e308 || f < -1e308 }

// looksLikeShellCommand distinguishes an explicit shell command (e.g. `go test ./...`,
// `pnpm test`, `true`, `exit 1`, `./check.sh`) from a natural-language goal description.
func looksLikeShellCommand(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r > 127 {
			return false
		}
	}
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "/") || strings.ContainsAny(s, "|;&><`$=") {
		return true
	}
	first := strings.Fields(s)[0]
	known := map[string]bool{
		"go": true, "pnpm": true, "npm": true, "yarn": true, "bun": true, "npx": true,
		"cargo": true, "pytest": true, "uv": true, "python": true, "python3": true,
		"make": true, "just": true, "swift": true, "xcodebuild": true, "gradle": true,
		"mvn": true, "dotnet": true, "ctest": true, "cmake": true, "node": true, "tsx": true,
		"vitest": true, "jest": true, "tsc": true, "eslint": true, "ruff": true, "mypy": true,
		"sh": true, "bash": true, "zsh": true, "cmd": true, "pwsh": true,
		"true": true, "false": true, "exit": true, "test": true, "echo": true, "cat": true,
		"grep": true, "rg": true, "git": true, "sleep": true, "curl": true, "alma": true,
	}
	return known[first] || strings.HasSuffix(first, ".sh") || strings.HasSuffix(first, "gradlew")
}

// objectivesFrom reads objectives: a natural-language goal, a shell command,
// or {goal, cmd, dir}; the folder stays inside the project.
func objectivesFrom(list []any) ([]Objective, error) {
	out := []Objective{}
	for _, x := range list {
		var goal, cmd, dir string
		if t, ok := x.(string); ok {
			raw := str(t)
			if looksLikeShellCommand(raw) {
				cmd = raw
			} else {
				goal = raw
			}
		} else if o, ok := jsonx.AsObject(x); ok {
			goal = str(o.Val("goal"))
			cmd = str(o.Val("cmd"))
			dir = str(o.Val("dir"))
			if goal == "" && cmd != "" && !looksLikeShellCommand(cmd) {
				goal, cmd = cmd, ""
			}
		} else if m, ok := x.(map[string]any); ok {
			goal = str(m["goal"])
			cmd = str(m["cmd"])
			dir = str(m["dir"])
			if goal == "" && cmd != "" && !looksLikeShellCommand(cmd) {
				goal, cmd = cmd, ""
			}
		}
		if goal == "" && cmd == "" {
			continue
		}
		if dir == "." {
			dir = ""
		} else if strings.HasPrefix(dir, "./") {
			dir = dir[2:]
		}
		parts := strings.FieldsFunc(dir, func(r rune) bool { return r == '/' || r == '\\' })
		if slices.Contains(parts, "..") || filepath.IsAbs(dir) || strings.HasPrefix(dir, "/") {
			return nil, lerr(400, "an objective's folder stays inside the project: "+dir)
		}
		out = append(out, Objective{Goal: cut(goal, 500), Cmd: cut(cmd, 500), Dir: dir})
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out, nil
}

// memberState is a child's Lead state as a member's.
func memberState(st string) string {
	switch st {
	case "starting", "working", "needs_you", "done", "idle", "error", "stopped", "missing":
		return st
	}
	return "working"
}
