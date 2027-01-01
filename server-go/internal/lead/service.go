package lead

// service.go is lead.ts' LeadService: who leads what (kept in leads.json),
// the leads' threads, and lead mode. watch.go follows the threads and
// tells their leads when they stop; handoff.go links and hands off.
//
// One mutex guards the state. It is held over the host's quick reads
// (Thread, the herdr snapshot, DefaultAgent) and never over a call that
// waits on something else (a turn, another computer, herdr typing): those
// are lead.ts' await points, where other requests may run.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Error is LeadError: a refusal with its HTTP status.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func errf(status int, format string, a ...any) error {
	return &Error{status, fmt.Sprintf(format, a...)}
}

// RPCError is HerdrRpcError: herdr's own refusal (herdr_unavailable when
// Alma's server could not reach it).
type RPCError struct {
	Code    string
	Message string
}

func (e *RPCError) Error() string { return e.Message }

// Thread is an Alma chat as a lead sees it; "" fields are null.
type Thread struct {
	ID, Title, ProjectID, Cwd string
	// Effort is its reasoning effort ("" when unknown).
	Effort string
}

// Efforts are the reasoning efforts alma lead spawn --effort takes for Alma chats.
var Efforts = []string{"off", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

func isEffort(e string) bool {
	for _, x := range Efforts {
		if x == e {
			return true
		}
	}
	return false
}

type herdrEffortSpec struct {
	efforts []string
	args    func(string) []string
}

// herdrAgentEfforts mirrors herdr/agent_models.go agentLaunches so `alma lead spawn --agent <coding> --effort <e>`
// forwards each agent's native effort flag instead of silently dropping it (Discord: youngw).
var herdrAgentEfforts = map[string]herdrEffortSpec{
	"claude":    {[]string{"low", "medium", "high", "xhigh", "max"}, func(e string) []string { return []string{"--effort", e} }},
	"codex":     {[]string{"low", "medium", "high", "xhigh"}, func(e string) []string { return []string{"-c", "model_reasoning_effort=" + e} }},
	"pi":        {[]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}, func(e string) []string { return []string{"--thinking", e} }},
	"omp":       {[]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}, func(e string) []string { return []string{"--thinking", e} }},
	"agy":       {[]string{"low", "medium", "high", "xhigh", "max"}, func(e string) []string { return []string{"--effort", e} }},
	"grok":      {[]string{"low", "medium", "high", "xhigh"}, func(e string) []string { return []string{"--reasoning-effort", e} }},
	"codebuddy": {[]string{"minimal", "low", "medium", "high", "xhigh", "max"}, func(e string) []string { return []string{"--effort", e} }},
}

const herdrEffortSupportedList = "alma, claude, codex, pi, omp, agy, grok, codebuddy"

func resolveLeadEffort(agent, effort string) ([]string, error) {
	if effort == "" {
		return nil, nil
	}
	if agent == "alma" {
		if !isEffort(effort) {
			return nil, errf(400, "effort is %s", strings.Join(Efforts, ", "))
		}
		return nil, nil
	}
	spec, ok := herdrAgentEfforts[agent]
	if !ok {
		return nil, errf(400, "--effort is not supported for --agent %s (supported: %s)", agent, herdrEffortSupportedList)
	}
	if !containsStr(spec.efforts, effort) {
		return nil, errf(400, "effort for %s is %s", agent, strings.Join(spec.efforts, ", "))
	}
	return spec.args(effort), nil
}

func containsStr(list []string, target string) bool {
	for _, x := range list {
		if x == target {
			return true
		}
	}
	return false
}

// AlmaStatus is run-status: its state, last reply (nil for none), and
// whether anything answered yet.
type AlmaStatus struct {
	State    string
	Reply    *string
	Answered bool
}

// Pane is a herdr chat in the snapshot; "" fields are null.
type Pane struct {
	ID, WorkspaceID, Agent, AgentStatus, TurnTitle, Cwd string
	// BlockedKind is why a blocked pane is blocked ("disconnected", …).
	BlockedKind string
}

// threadStatus is the pane's status as its thread's: an agent that quit
// to a shell (disconnected) has stopped, it does not need the user, so a
// finished thread whose agent went away is not reported again
// (Discord: lzyleo.).
func (p *Pane) threadStatus() string {
	if p.AgentStatus == "blocked" && p.BlockedKind == "disconnected" {
		return "idle"
	}
	return p.AgentStatus
}

// ComputerState is another computer as computers.ts lists it.
type ComputerState struct {
	ID, Label, State string
}

// Herdr is the part of BoardHerdrHost a lead uses.
type Herdr interface {
	Online() bool
	// Panes is the snapshot's panes; nil when it has none.
	Panes() []Pane
	EnsureOnline(ctx context.Context) bool
	// Start is task.ts' start: a chat opened (or typed into, with pane)
	// with the text; its pane id.
	Start(ctx context.Context, body *jsonx.Object) (string, error)
	// LastReply is the chat's last reply; nil for none.
	LastReply(ctx context.Context, pane string) (*string, error)
}

// Host is LeadHost: what the service needs of the rest of Alma. Changed
// must not block or call back into the service.
type Host interface {
	// Thread is an Alma chat's title and project; nil when it is gone.
	Thread(ctx context.Context, id string) *Thread
	// CreateThread makes an Alma chat; effort != "": its reasoning effort.
	CreateThread(ctx context.Context, title, projectID, model, effort string) (string, error)
	// SendAlma is alma thread send's path: a turn in the chat with text as
	// its user message, at effort when not "". The body is the route's answer.
	SendAlma(ctx context.Context, id, text, fromThreadID, model, effort string) (int, any)
	AlmaStatus(ctx context.Context, id string) *AlmaStatus
	WaitsOnUser(ctx context.Context, id string) (bool, error)
	// AlmaMessages is the chat's latest lines; nil when it is gone.
	AlmaMessages(ctx context.Context, id string, limit int) []Message
	// LeadTurn is a turn of an Alma lead with the report as its message:
	// started, busy (mid-turn) or failed.
	LeadTurn(ctx context.Context, id, text string) (string, error)
	// Notice is a notice line in an Alma chat (no model call); best effort.
	Notice(ctx context.Context, id, text string)
	// Herdr is nil when herdr is not available here.
	Herdr() Herdr
	// HerdrMessages is a herdr chat's latest lines; nil for none.
	HerdrMessages(ctx context.Context, pane string, limit int) ([]Message, error)
	// HerdrSessionFile is the session file a herdr chat here is read from; "" for none.
	HerdrSessionFile(ctx context.Context, pane string) (string, error)
	Computers(ctx context.Context) ([]ComputerState, error)
	// Remote is /api/herdr/<path> on another computer's Alma.
	Remote(ctx context.Context, computerID, method, path string, body any) (int, any, error)
	InstalledAgents(ctx context.Context) ([]string, error)
	DefaultAgent(ctx context.Context) string
	// Summarize is the tool model's handoff summary of a transcript; "" for none.
	Summarize(ctx context.Context, transcript string) (string, error)
	Changed(refs []string)
}

// ChildLinker is an optional Host extension that persists metadata.leadParentId
// on an Alma child thread when linked to an Alma lead (spawn, attach, handoff).
type ChildLinker interface {
	LinkLeadChild(ctx context.Context, childThreadID, leadThreadID string)
}

// OrderKeeper is an optional Host extension: what a conversation has been
// told to keep to for as long as it leads (a Legion operation's standing
// orders), "" for nothing. The first message said it once, and a long
// conversation is cut down to a summary that leaves it out.
type OrderKeeper interface {
	OrdersFor(ref string) string
}

// ordersFor asks the host; never under s.mu.
func (s *Service) ordersFor(ref string) string {
	if k, ok := s.host().(OrderKeeper); ok {
		return k.OrdersFor(ref)
	}
	return ""
}

// ChildArchiver is an optional Host extension: an Alma child's own archive
// state follows `alma lead archive` (by is the lead's ref). It is called
// without the service's lock held.
type ChildArchiver interface {
	ArchiveLeadChild(ctx context.Context, childThreadID, by string, archived bool)
}

// LeadThreadCreator is an optional Host extension that stamps metadata.leadParentId
// on the newly created Alma thread before thread_created is broadcast, and preserves
// uncategorized (no-project) placement when the lead itself has no workspace.
type LeadThreadCreator interface {
	CreateLeadThread(ctx context.Context, title, projectID, model, effort, leadParentID string, preserveNoProject, isolated bool) (string, error)
}

// FolderProjector is an optional Host extension: the project for a folder on
// this computer, "" when it has none. A Herdr task handed off to Alma goes on
// in it.
type FolderProjector interface {
	ProjectForFolder(ctx context.Context, folder string) string
}

// AlmaStatusOpt is an optional Host extension that lets Lead omit reply
// extraction (?reply=1) when a thread is already working or already settled
// with a cached reply.
type AlmaStatusOpt interface {
	AlmaStatusOpt(ctx context.Context, id string, includeReply bool) *AlmaStatus
}

// Options is LeadServiceOptions.
type Options struct {
	File string
	Host Host
	Now  func() int64
	Tick time.Duration
	// APIURL is this Alma's API URL, which a herdr lead's tool-call hook
	// asks. Without it herdr chats have no lead mode gate.
	APIURL func() string
	// HookDir is where the hook and the lead-mode markers live (default:
	// beside File).
	HookDir string
	// HookHome is the home whose Claude Code and Codex get the hook
	// (default: the user's); NoHooks installs none.
	HookHome string
	NoHooks  bool
	hookEnv  *hookEnv
	// Home is this computer's home, for folders sent to another computer
	// (default: the user's).
	Home string
	// Sleep waits between wait's looks (default: a timer).
	Sleep func(ctx context.Context, d time.Duration) error
}

const (
	tickDefault              = 5 * time.Second
	coalesceMs               = 8_000
	freshMs                  = 90_000
	settledPollMs            = 5 * 60_000
	settledLeadWindowMs      = 24 * 60 * 60_000
	settledPollBatch         = 2
	waitMaxMs                = 280_000
	handoffsMax              = 2_000
	childrenMax              = 60
	replyMax                 = 600
	reportMax                = 6_000
	computersTTL             = 60_000
	remoteChatTTL            = 3_000
	remoteAgentsTTL          = 60_000
	remoteAgentsTimeout      = 7 * time.Second
	remoteAgentsOtherTimeout = 2500 * time.Millisecond
)

func finishedClass(s string) string {
	if s == "done" || s == "idle" {
		return "finished"
	}
	return s
}

type childRec struct {
	Ref      string
	Agent    string
	Computer *Computer
	Title    string
	Origin   string
	Brief    string
	N        int
	Created  int64
	Archived bool
	Isolated bool
	// LastState is the state last seen; ReportedState the state last
	// handed to the lead ("" = armed: the next stop is told).
	LastState, ReportedState string
	// Owed: the stop in ReportedState waits to be told. Kept, as the queue
	// itself is not: a restart in between lost the report, and the lead
	// waited for a thread that was long done.
	Owed bool
	// Pulls are the pull requests that are its own, Phase where its work
	// stood when it stopped (pull.go).
	Pulls []*pullRec
	Phase string
	watch *pullWatch
}

type leadRec struct {
	Ref, Title, Goal string
	Active           bool
	Held             bool // the user stopped it with everybody in it (hold.go)
	Created, Updated int64
	Children         []*childRec
	// LastN is the highest number a deleted thread had: none gets it again.
	LastN int
}

type handoffRec struct {
	From, To, Agent, FromAgent string
	Computer                   *Computer
	Title, FromTitle, Note     string
	At                         int64
}

type liveRec struct {
	State string
	// LastReply is what the cards show (replyMax); Report is the same reply
	// for the lead (reportMax), which has to see how it ends.
	LastReply, Report *string
	Updated           int64
	Title             string
	// Ask is what a thread that needs the user waits for (ask.go), as read
	// at askAt.
	Ask   *Ask
	askAt int64
}

type pendRec struct {
	refs  []string
	since int64
}

func (p *pendRec) has(ref string) bool {
	for _, r := range p.refs {
		if r == ref {
			return true
		}
	}
	return false
}

func (p *pendRec) drop(ref string) {
	out := p.refs[:0]
	for _, r := range p.refs {
		if r != ref {
			out = append(out, r)
		}
	}
	p.refs = out
}

// orderedStrings is a JS Map of strings: insertion-ordered.
type orderedStrings struct {
	keys []string
	m    map[string]string
}

func (o *orderedStrings) get(k string) (string, bool) { v, ok := o.m[k]; return v, ok }

func (o *orderedStrings) set(k, v string) {
	if o.m == nil {
		o.m = map[string]string{}
	}
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
}

func (o *orderedStrings) del(k string) {
	if _, ok := o.m[k]; !ok {
		return
	}
	delete(o.m, k)
	for i, x := range o.keys {
		if x == k {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
}

type remoteChat struct {
	workspaceID, agent, status, title, cwd string
}

type remoteCache struct {
	at    int64
	chats map[string]remoteChat // nil = unknown
}

type remoteAgentsCache struct {
	at     int64
	all    bool     // remote answered {"installed": null}
	agents []string // installed coding agents when !all
}

// Service is LeadService.
type Service struct {
	o Options

	mu       sync.Mutex
	order    []string
	leads    map[string]*leadRec
	handoffs []*handoffRec
	// pendingNotes is the lead mode notes waiting for a herdr chat to be
	// idle (ref → text).
	pendingNotes    orderedStrings
	hooksInstalled  bool
	hooksRepaired   bool
	markersSynced   bool
	syncedMarkerURL string
	syncedMarkers   map[string]string
	live            map[string]*liveRec
	// freshAt is when a herdr thread was last asked to start or given a
	// message.
	freshAt map[string]int64
	// answeredAt is when the user last answered a thread from the panel.
	answeredAt   map[string]int64
	prs          map[string]*prLook
	seenAt       map[string]int64 // when a lead was last looked at (pull.go)
	pullsBusy    bool
	pullsWG      sync.WaitGroup
	startedAt    int64
	lastPolled   map[string]int64
	woken        map[string]bool
	pendOrder    []string
	pending      map[string]*pendRec
	failed       map[string]*failRec
	ticking      bool
	notesDone    chan struct{}
	compAt       int64
	compList     []ComputerState
	compSet      bool
	remote       map[string]*remoteCache
	remoteAgents map[string]*remoteAgentsCache
	stopTick     chan struct{}
	// fileAt is leads.json as last read or written here (syncFile).
	fileAt fileStamp
}

// New loads the store.
func New(o Options) *Service {
	s := &Service{
		o:            o,
		leads:        map[string]*leadRec{},
		live:         map[string]*liveRec{},
		freshAt:      map[string]int64{},
		answeredAt:   map[string]int64{},
		prs:          map[string]*prLook{},
		seenAt:       map[string]int64{},
		lastPolled:   map[string]int64{},
		woken:        map[string]bool{},
		pending:      map[string]*pendRec{},
		failed:       map[string]*failRec{},
		remote:       map[string]*remoteCache{},
		remoteAgents: map[string]*remoteAgentsCache{},
	}
	s.startedAt = s.now()
	s.load()
	return s
}

func (s *Service) now() int64 {
	if s.o.Now != nil {
		return s.o.Now()
	}
	return time.Now().UnixMilli()
}

func (s *Service) host() Host { return s.o.Host }

// ── Store ────────────────────────────────────────────────────────

func str(v any) string { s, _ := v.(string); return s }

func num(v any) float64 { f, _ := v.(float64); return f }

func computerFrom(v any) *Computer {
	o, ok := v.(*jsonx.Object)
	if !ok {
		return nil
	}
	return &Computer{ID: str(o.Val("id")), Label: str(o.Val("label"))}
}

func (s *Service) load() {
	st := statFile(s.o.File)
	b, err := os.ReadFile(s.o.File)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("[lead] load: %v", err)
		}
		s.fileAt = st
		return
	}
	s.fileAt = st
	parseStore(b, s)
}

// fileStamp is a file's identity as far as a change goes.
type fileStamp struct {
	mod  time.Time
	size int64
	ok   bool
}

func statFile(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{fi.ModTime(), fi.Size(), true}
}

// Leads.json is read once, at start, and written whole on each change. A
// second server on the same data folder (0.4.2950's update started one on
// 23002 beside the daemon on 23001: bot@telestargate) wrote leads this one
// never saw — `alma lead` talked to one, the window to the other — and its
// next save dropped them. So before the state is used, a leads.json that
// changed since it was last read or written here is read again, and what
// it has that this one has not — leads, their threads, handoffs — is added.
// Added only: what this one changed itself (a thread's state, say) is
// never taken back by an older copy.

// lock takes s.mu, with leads.json's changes from elsewhere in.
func (s *Service) lock() {
	s.mu.Lock()
	s.syncFile()
}

// syncFile merges leads.json when another process changed it; s.mu held.
func (s *Service) syncFile() {
	if s.o.File == "" {
		return
	}
	st := statFile(s.o.File)
	if st == s.fileAt || !st.ok {
		return
	}
	b, err := os.ReadFile(s.o.File)
	if err != nil {
		return
	}
	s.fileAt = st
	var in Service
	in.leads = map[string]*leadRec{}
	if !parseStore(b, &in) {
		return
	}
	added := 0
	for _, k := range in.order {
		l := in.leads[k]
		have := s.leads[k]
		if have == nil {
			s.order = append(s.order, k)
			s.leads[k] = l
			added++
			continue
		}
		known := make(map[string]bool, len(have.Children))
		for _, c := range have.Children {
			known[c.Ref] = true
		}
		for _, c := range l.Children {
			if !known[c.Ref] {
				have.Children = append(have.Children, c)
				added++
			}
		}
	}
	type hkey struct {
		from, to string
		at       int64
	}
	seen := make(map[hkey]bool, len(s.handoffs))
	for _, h := range s.handoffs {
		seen[hkey{h.From, h.To, h.At}] = true
	}
	for _, h := range in.handoffs {
		if !seen[hkey{h.From, h.To, h.At}] {
			s.handoffs = append(s.handoffs, h)
			added++
		}
	}
	if added > 0 {
		log.Printf("[lead] leads.json was changed by another process: %d new entries read", added)
	}
}

// parseStore reads leads.json into s's order, leads and handoffs.
func parseStore(b []byte, s *Service) bool {
	v, err := jsonx.Parse(b)
	if err != nil {
		log.Printf("[lead] load: %v", err)
		return false
	}
	raw, ok := v.(*jsonx.Object)
	if !ok {
		return false
	}
	leads, ok := raw.Val("leads").(*jsonx.Object)
	if !ok {
		return false
	}
	v1 := num(raw.Val("version")) != 2
	for _, k := range leads.Keys() {
		lo, ok := leads.Val(k).(*jsonx.Object)
		if !ok {
			continue
		}
		l := &leadRec{Ref: str(lo.Val("ref")), Title: str(lo.Val("title")), Goal: str(lo.Val("goal")), Active: lo.Val("active") == true, Held: lo.Val("held") == true,
			Created: int64(num(lo.Val("createdAt"))), Updated: int64(num(lo.Val("updatedAt"))), LastN: int(num(lo.Val("lastN")))}
		if l.Ref == "" {
			l.Ref = k
		}
		kids, _ := lo.Val("children").([]any)
		for _, cv := range kids {
			co, ok := cv.(*jsonx.Object)
			if !ok {
				continue
			}
			reported := str(co.Val("reportedState"))
			if co.Val("owed") == true {
				reported = "" // not told before the restart: told now
			}
			l.Children = append(l.Children, &childRec{Ref: str(co.Val("ref")), Agent: str(co.Val("agent")), Computer: computerFrom(co.Val("computer")),
				Title: str(co.Val("title")), Origin: str(co.Val("origin")), Brief: str(co.Val("brief")), N: int(num(co.Val("n"))),
				Created: int64(num(co.Val("createdAt"))), Archived: co.Val("archived") == true, Isolated: co.Val("isolated") == true,
				LastState: str(co.Val("lastState")), ReportedState: reported,
				Pulls: pullRecsFrom(co.Val("pulls")), Phase: str(co.Val("phase"))})
		}
		// Version 1 marked every lead active, herdr chats included, before a herdr chat had lead mode.
		if v1 && strings.HasPrefix(l.Ref, "herdr:") {
			l.Active = false
		}
		s.order = append(s.order, k)
		s.leads[k] = l
	}
	hs, _ := raw.Val("handoffs").([]any)
	for _, hv := range hs {
		ho, ok := hv.(*jsonx.Object)
		if !ok {
			continue
		}
		s.handoffs = append(s.handoffs, &handoffRec{From: str(ho.Val("from")), To: str(ho.Val("to")), Agent: str(ho.Val("agent")),
			FromAgent: str(ho.Val("fromAgent")), Computer: computerFrom(ho.Val("computer")), Title: str(ho.Val("title")),
			FromTitle: str(ho.Val("fromTitle")), Note: str(ho.Val("note")), At: int64(num(ho.Val("at")))})
	}
	return true
}

func (c *childRec) json() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("ref", c.Ref)
	o.Set("agent", c.Agent)
	o.Set("computer", c.Computer.json())
	o.Set("title", c.Title)
	o.Set("origin", c.Origin)
	o.Set("brief", c.Brief)
	o.Set("n", c.N)
	o.Set("createdAt", c.Created)
	o.Set("archived", c.Archived)
	if c.Isolated {
		o.Set("isolated", true)
	}
	o.Set("lastState", c.LastState)
	o.Set("reportedState", c.ReportedState)
	if c.Owed {
		o.Set("owed", true)
	}
	if len(c.Pulls) > 0 {
		ps := make([]any, len(c.Pulls))
		for i, r := range c.Pulls {
			ps[i] = r.json()
		}
		o.Set("pulls", ps)
	}
	if c.Phase != "" {
		o.Set("phase", c.Phase)
	}
	return o
}

func (s *Service) storeJSON() *jsonx.Object {
	leads := jsonx.NewObject()
	for _, k := range s.order {
		l := s.leads[k]
		o := jsonx.NewObject()
		o.Set("ref", l.Ref)
		o.Set("title", l.Title)
		o.Set("goal", l.Goal)
		o.Set("active", l.Active)
		if l.Held {
			o.Set("held", true)
		}
		if l.LastN > 0 {
			o.Set("lastN", l.LastN)
		}
		o.Set("createdAt", l.Created)
		o.Set("updatedAt", l.Updated)
		kids := make([]any, len(l.Children))
		for i, c := range l.Children {
			kids[i] = c.json()
		}
		o.Set("children", kids)
		leads.Set(k, o)
	}
	hs := make([]any, len(s.handoffs))
	for i, h := range s.handoffs {
		o := jsonx.NewObject()
		o.Set("from", h.From)
		o.Set("to", h.To)
		o.Set("agent", h.Agent)
		o.Set("fromAgent", h.FromAgent)
		o.Set("computer", h.Computer.json())
		o.Set("title", h.Title)
		o.Set("fromTitle", h.FromTitle)
		o.Set("note", h.Note)
		o.Set("at", h.At)
		hs[i] = o
	}
	out := jsonx.NewObject()
	out.Set("version", 2)
	out.Set("leads", leads)
	out.Set("handoffs", hs)
	return out
}

// save writes the store; s.mu held.
func (s *Service) save() {
	err := func() error {
		if err := os.MkdirAll(filepath.Dir(s.o.File), 0o755); err != nil {
			return err
		}
		tmp := s.o.File + "." + strconv.Itoa(os.Getpid()) + ".tmp"
		if err := os.WriteFile(tmp, jsonx.MarshalIndent(s.storeJSON(), " "), 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, s.o.File); err != nil {
			return err
		}
		s.fileAt = statFile(s.o.File) // its own write is not a change from elsewhere
		return nil
	}()
	if err != nil {
		log.Printf("[lead] save: %v", err)
	}
}

func (s *Service) changed(refs ...string) {
	defer func() { _ = recover() }() // a broadcast is best effort
	s.host().Changed(refs)
}

// Start begins the sweeps (idempotent).
func (s *Service) Start() {
	s.lock()
	if s.stopTick != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.stopTick = stop
	s.syncHerdrLeadMode()
	s.mu.Unlock()
	d := s.o.Tick
	if d <= 0 {
		d = tickDefault
	}
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.Sweep(context.Background())
			}
		}
	}()
}

// Stop ends the sweeps.
func (s *Service) Stop() {
	s.lock()
	defer s.mu.Unlock()
	if s.stopTick != nil {
		close(s.stopTick)
		s.stopTick = nil
	}
}

// ── References ───────────────────────────────────────────────────

func (s *Service) ref(v any, what string) (string, *Ref, error) {
	p := ParseRef(v)
	if p == nil {
		return "", nil, errf(400, "%s must be alma:<threadId>, herdr:<pane> or herdr:<computerId>/<pane>", what)
	}
	return jsonx.TrimJS(v.(string)), p, nil
}

func (s *Service) computers(ctx context.Context) []ComputerState {
	s.lock()
	if s.compSet && s.now()-s.compAt < computersTTL {
		list := s.compList
		s.mu.Unlock()
		return list
	}
	s.mu.Unlock()
	list, err := s.host().Computers(ctx)
	s.lock()
	defer s.mu.Unlock()
	if err != nil {
		return s.compList
	}
	s.compAt, s.compList, s.compSet = s.now(), list, true
	return list
}

func (s *Service) findComputer(ctx context.Context, q any) (*Computer, error) {
	qs, ok := q.(string)
	if !ok {
		return nil, nil
	}
	trimmed := jsonx.TrimJS(qs)
	if trimmed == "" || strings.EqualFold(trimmed, "local") || strings.EqualFold(trimmed, "this") || strings.EqualFold(trimmed, "here") {
		return nil, nil
	}
	all := s.computers(ctx)
	t := jsonx.TrimJS(qs)
	lower := strings.ToLower(t)
	var partial []ComputerState
	for _, c := range all {
		if strings.Contains(strings.ToLower(c.Label), lower) {
			partial = append(partial, c)
		}
	}
	var hit *ComputerState
	for i := range all {
		if all[i].ID == t {
			hit = &all[i]
			break
		}
	}
	if hit == nil {
		for i := range all {
			if strings.ToLower(all[i].Label) == lower {
				hit = &all[i]
				break
			}
		}
	}
	if hit == nil && len(partial) == 1 {
		hit = &partial[0]
	}
	if hit == nil {
		return nil, errf(404, "no computer matches \"%s\" (alma herdr computers lists them)", t)
	}
	return &Computer{ID: hit.ID, Label: hit.Label}, nil
}

// computerLabel is a computer by id, labelled from the cache; s.mu held.
func (s *Service) computerLabel(id string) *Computer {
	for _, c := range s.compList {
		if c.ID == id {
			return &Computer{ID: id, Label: c.Label}
		}
	}
	return &Computer{ID: id, Label: id}
}

func (s *Service) remoteComputerOf(ref string) *Computer {
	if p := ParseRef(ref); p != nil && p.Kind == "herdr" && p.ComputerID != "" {
		return s.computerLabel(p.ComputerID)
	}
	return nil
}

// snapPanes is herdr's chats here by pane; nil when herdr is offline or
// has no snapshot. It needs no lock.
func (s *Service) snapPanes() map[string]*Pane {
	h := s.host().Herdr()
	if h == nil || !h.Online() {
		return nil
	}
	ps := h.Panes()
	if ps == nil {
		return nil
	}
	out := make(map[string]*Pane, len(ps))
	for i := range ps {
		out[ps[i].ID] = &ps[i]
	}
	return out
}

type desc struct {
	title, agent, cwd, workspaceID, projectID string
}

// describe is a conversation's title, agent and folder, as well as can be
// told without waiting on another computer; s.mu held. Callers that can
// wait should use describeRef so a chat on another computer is read too.
func (s *Service) describe(ctx context.Context, p *Ref) desc {
	if p.Kind == "alma" {
		t := s.host().Thread(ctx, p.ThreadID)
		if t == nil {
			return desc{title: "Chat", agent: "alma"}
		}
		title := t.Title
		if title == "" {
			title = "Chat"
		}
		return desc{title: title, agent: "alma", cwd: t.Cwd, projectID: t.ProjectID}
	}
	if p.ComputerID != "" {
		if c := s.remote[p.ComputerID]; c != nil {
			if chat, ok := c.chats[p.Pane]; ok {
				agent := "claude"
				if IsAgent(chat.agent) {
					agent = chat.agent
				}
				title := chat.title
				if title == "" {
					title = AgentLabel(agent)
				}
				return desc{title: title, agent: agent, cwd: chat.cwd, workspaceID: chat.workspaceID}
			}
		}
		return desc{title: "Chat", agent: "claude"}
	}
	pane := s.snapPanes()[p.Pane]
	agent := "claude"
	if pane != nil && IsAgent(pane.Agent) {
		agent = pane.Agent
	}
	d := desc{title: AgentLabel(agent), agent: agent}
	if pane != nil {
		if pane.TurnTitle != "" {
			d.title = pane.TurnTitle
		}
		d.cwd = pane.Cwd
		d.workspaceID = pane.WorkspaceID
	}
	return d
}

// describeRef is describe after warming the remote computer's chat list
// when p is a herdr chat on another computer; s.mu must not be held.
func (s *Service) describeRef(ctx context.Context, p *Ref) desc {
	if p.Kind == "herdr" && p.ComputerID != "" {
		s.remotePanes(ctx, p.ComputerID)
	}
	s.lock()
	defer s.mu.Unlock()
	return s.describe(ctx, p)
}

// ── Leads ────────────────────────────────────────────────────────

// ensureLead is the lead for ref, made (not in lead mode) when there is
// none; s.mu held.
func (s *Service) ensureLead(ctx context.Context, ref string, p *Ref, title string) *leadRec {
	l := s.leads[ref]
	if l == nil {
		if title == "" {
			title = s.describe(ctx, p).title
		}
		// Lead mode is switched on only by start; a chat that just starts threads keeps its tools.
		l = &leadRec{Ref: ref, Title: title, Created: s.now(), Updated: s.now()}
		s.leads[ref] = l
		s.order = append(s.order, ref)
	}
	return l
}

func (s *Service) followTitle(ctx context.Context, ref, title string) string {
	if p := ParseRef(ref); p != nil && p.Kind == "alma" {
		if t := s.host().Thread(ctx, p.ThreadID); t != nil && t.Title != "" {
			return t.Title
		}
	}
	return title
}

// info is LeadInfo; s.mu held.
func (s *Service) info(ctx context.Context, l *leadRec) *jsonx.Object {
	var comp *Computer
	if p := ParseRef(l.Ref); p != nil && p.Kind == "herdr" && p.ComputerID != "" {
		comp = s.computerLabel(p.ComputerID)
	}
	o := jsonx.NewObject()
	o.Set("ref", l.Ref)
	// An Alma chat's title follows the chat.
	o.Set("title", s.followTitle(ctx, l.Ref, l.Title))
	o.Set("goal", l.Goal)
	o.Set("active", l.Active)
	o.Set("createdAt", l.Created)
	o.Set("open", openOf(l.Ref, comp))
	return o
}

// IsLeadThread is whether an Alma chat is in lead mode (its turns get the
// lead's tools and instructions).
func (s *Service) IsLeadThread(threadID string) bool {
	s.lock()
	defer s.mu.Unlock()
	l := s.leads[AlmaRef(threadID)]
	return l != nil && l.Active
}

// AlmaChildren returns all direct Alma child thread IDs belonging to an Alma
// lead (including lead-panel-archived children), for status cascade and nesting.
func (s *Service) AlmaChildren(leadThreadID string) []string {
	s.lock()
	defer s.mu.Unlock()
	l := s.leads[AlmaRef(leadThreadID)]
	if l == nil {
		return nil
	}
	var out []string
	for _, c := range l.Children {
		if p := ParseRef(c.Ref); p != nil && p.Kind == "alma" && p.ThreadID != "" {
			out = append(out, p.ThreadID)
		}
	}
	return out
}

// AllAlmaPairs returns every [leadThreadID, childThreadID] Alma pair recorded
// in leads.json, used to backfill metadata.leadParentId into SQLite on startup.
func (s *Service) AllAlmaPairs() [][2]string {
	s.lock()
	defer s.mu.Unlock()
	var out [][2]string
	for _, k := range s.order {
		l := s.leads[k]
		lp := ParseRef(l.Ref)
		if lp == nil || lp.Kind != "alma" {
			continue
		}
		for _, c := range l.Children {
			if cp := ParseRef(c.Ref); cp != nil && cp.Kind == "alma" && cp.ThreadID != "" && cp.ThreadID != lp.ThreadID {
				out = append(out, [2]string{lp.ThreadID, cp.ThreadID})
			}
		}
	}
	return out
}

// HerdrPairs puts the pane of each herdr thread still on a lead's list in out
// with the lead's pane, both on this computer.
func (s *Service) HerdrPairs(out map[string]string) {
	s.lock()
	defer s.mu.Unlock()
	for _, k := range s.order {
		l := s.leads[k]
		lp := ParseRef(l.Ref)
		if lp == nil || lp.Kind != "herdr" || lp.ComputerID != "" {
			continue
		}
		for _, c := range l.Children {
			if cp := ParseRef(c.Ref); !c.Archived && cp != nil && cp.Kind == "herdr" && cp.ComputerID == "" && cp.Pane != lp.Pane {
				out[cp.Pane] = lp.Pane
			}
		}
	}
}

// IsAlmaChild reports whether threadID is an Alma child belonging to any Lead
// recorded in leads.json (excluding self-references).
func (s *Service) IsAlmaChild(threadID string) bool {
	if threadID == "" {
		return false
	}
	s.lock()
	defer s.mu.Unlock()
	target := AlmaRef(threadID)
	for _, k := range s.order {
		l := s.leads[k]
		if l == nil || l.Ref == target {
			continue
		}
		for _, c := range l.Children {
			if c.Ref == target {
				return true
			}
		}
	}
	return false
}

// IsChild reports whether ref (alma:<thread>, herdr:<pane> or
// herdr:<computer>/<pane>) is a child of any lead recorded in leads.json,
// archived or not, but not of itself. Nested leads count: a lead that is
// another lead's child is a child too; only the top lead is not.
func (s *Service) IsChild(ref string) bool {
	target := canonicalRef(ref)
	if target == "" {
		return false
	}
	s.lock()
	defer s.mu.Unlock()
	for _, k := range s.order {
		l := s.leads[k]
		if l == nil || canonicalRef(l.Ref) == target {
			continue
		}
		for _, c := range l.Children {
			if canonicalRef(c.Ref) == target {
				return true
			}
		}
	}
	return false
}

// IsChildInFile is IsChild over the leads.json at path, read now: for a
// server whose leads are Node's (ALMA_NODE_LEADS=1).
func IsChildInFile(path, ref string) bool {
	s := &Service{o: Options{File: path}, leads: map[string]*leadRec{}}
	s.load()
	return s.IsChild(ref)
}

// canonicalRef is ref in the one spelling ParseRef reads it as ("" when
// it is not a ref): alma://thread/<id> and alma:<id> are the same chat.
func canonicalRef(ref string) string {
	r := ParseRef(ref)
	if r == nil {
		return ""
	}
	if r.Kind == "alma" {
		return AlmaRef(r.ThreadID)
	}
	return HerdrRef(r.Pane, r.ComputerID)
}

// ContextFor is the lead's standing instructions for its next turn; false
// for a chat that does not lead.
func (s *Service) ContextFor(threadID string) (string, bool) {
	if !s.IsLeadThread(threadID) {
		return "", false
	}
	rule := s.pullRule(context.Background()) // reads the settings: not under the lock
	if o := s.ordersFor(AlmaRef(threadID)); o != "" {
		rule += "\n" + o
	}
	s.lock()
	defer s.mu.Unlock()
	l := s.leads[AlmaRef(threadID)]
	if l == nil || !l.Active {
		return "", false
	}
	kids := make([]contextChild, len(l.Children))
	for i, c := range l.Children {
		comp := ""
		if c.Computer != nil {
			comp = c.Computer.Label
		}
		kids[i] = contextChild{n: c.N, title: c.Title, agent: c.Agent, computer: comp, state: s.stateOr(c, "idle"), archived: c.Archived, isolated: c.Isolated}
		if p := c.pullNow(); p != nil {
			kids[i].pull = pullWords(p)
		}
	}
	return leadContext(l.Ref, l.Goal, rule, kids), true
}

// stateOr is a child's live state, else the last seen, else def; s.mu held.
func (s *Service) stateOr(c *childRec, def string) string {
	if lv := s.live[c.Ref]; lv != nil {
		return lv.State
	}
	if c.LastState != "" {
		return c.LastState
	}
	return def
}

// StartLead puts a conversation in lead mode.
func (s *Service) StartLead(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	ref, p, err := s.ref(b.Val("ref"), "ref")
	if err != nil {
		return nil, err
	}
	if p.Kind == "alma" && s.host().Thread(ctx, p.ThreadID) == nil {
		return nil, errf(404, "Thread not found")
	}
	if p.Kind == "herdr" && p.ComputerID != "" {
		return nil, errf(400, "a chat on another computer is put in lead mode by that computer's Alma")
	}
	s.lock()
	defer s.mu.Unlock()
	title := ""
	if t, ok := b.Val("title").(string); ok {
		title = jsonx.TrimJS(t)
	}
	l := s.ensureLead(ctx, ref, p, title)
	was := l.Active
	l.Active = true
	if g, ok := b.Val("goal").(string); ok && jsonx.TrimJS(g) != "" {
		l.Goal = slice16(jsonx.TrimJS(g), 4000)
	}
	l.Updated = s.now()
	s.save()
	if p.Kind == "herdr" && !was {
		s.herdrLeadModeChanged(ref, true, b.Val("self") == true)
	}
	s.changed(ref)
	return s.info(ctx, l), nil
}

// StopLead is lead mode off: the chat has all its tools again; its threads
// stay listed and keep reporting.
func (s *Service) StopLead(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	ref, p, err := s.ref(b.Val("ref"), "ref")
	if err != nil {
		return nil, err
	}
	s.lock()
	defer s.mu.Unlock()
	l := s.leads[ref]
	if l == nil {
		return nil, errf(404, "not a lead")
	}
	was := l.Active
	l.Active = false
	l.Updated = s.now()
	s.save()
	if p.Kind == "herdr" && was {
		s.herdrLeadModeChanged(ref, false, b.Val("self") == true)
	}
	s.changed(ref)
	return s.info(ctx, l), nil
}

// ── Lead mode in herdr chats (hook.go) ───────────────────────────

func (s *Service) hookDir() string {
	if s.o.HookDir != "" {
		return s.o.HookDir
	}
	return filepath.Dir(s.o.File)
}

// syncHerdrLeadMode gives the local herdr chats in lead mode markers; the
// hook is installed once one is. s.mu held.
func (s *Service) syncHerdrLeadMode() {
	if s.o.APIURL == nil {
		return
	}
	url := s.o.APIURL()
	if url == "" {
		return
	}
	want := map[string]string{}
	for _, k := range s.order {
		l := s.leads[k]
		if !l.Active {
			continue
		}
		if p := ParseRef(l.Ref); p != nil && p.Kind == "herdr" && p.ComputerID == "" {
			want[p.Pane] = url
		}
	}
	if s.markersSynced && s.syncedMarkerURL == url && maps.Equal(s.syncedMarkers, want) {
		return
	}
	if !s.o.NoHooks {
		home := s.o.HookHome
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if len(want) > 0 && !s.hooksInstalled {
			if _, err := installHooks(s.hookDir(), home, s.o.hookEnv); err != nil {
				log.Printf("[lead] lead mode markers: %v", err)
				return
			}
			s.hooksInstalled = true
			s.hooksRepaired = true
		} else if len(want) == 0 && !s.hooksRepaired {
			if _, err := repairHooks(s.hookDir(), home, s.o.hookEnv); err != nil {
				log.Printf("[lead] lead mode markers: %v", err)
				return
			}
			s.hooksRepaired = true
		}
	}
	if err := syncPaneMarkers(s.hookDir(), want); err != nil {
		log.Printf("[lead] lead mode markers: %v", err)
		return
	}
	s.markersSynced = true
	s.syncedMarkerURL = url
	s.syncedMarkers = want
}

// herdrLeadModeChanged tells a herdr chat its lead mode changed; s.mu held.
func (s *Service) herdrLeadModeChanged(ref string, on, self bool) {
	s.syncHerdrLeadMode()
	if self {
		return
	}
	// On then off before the chat heard either: it needs neither.
	if _, ok := s.pendingNotes.get(ref); ok {
		s.pendingNotes.del(ref)
	} else {
		s.pendingNotes.set(ref, ModeNote(on))
	}
	go s.deliverNotes(context.Background())
}

// deliverNotes is one delivery at a time: a sweep during startLead's send
// must not type the note twice.
func (s *Service) deliverNotes(ctx context.Context) {
	s.lock()
	if ch := s.notesDone; ch != nil {
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return
	}
	ch := make(chan struct{})
	s.notesDone = ch
	keys := append([]string(nil), s.pendingNotes.keys...)
	s.mu.Unlock()
	defer func() {
		s.lock()
		s.notesDone = nil
		s.mu.Unlock()
		close(ch)
	}()
	for _, ref := range keys {
		s.lock()
		text, ok := s.pendingNotes.get(ref)
		if l := s.leads[ref]; ok && l == nil {
			s.pendingNotes.del(ref)
			ok = false
		} else if ok && l.Held {
			ok = false // waits until the user lets it go on
		}
		s.mu.Unlock()
		if !ok {
			continue
		}
		if s.tellLead(ctx, ref, text) {
			s.lock()
			if cur, ok := s.pendingNotes.get(ref); ok && cur == text {
				s.pendingNotes.del(ref)
			}
			s.mu.Unlock()
		}
	}
}

// Gate is the PreToolUse hook's question for a herdr chat (pane on this
// computer): "" when the call may run, else why not. Only a chat in lead
// mode is limited.
func (s *Service) Gate(pane string, payload any) string {
	if pane == "" {
		return ""
	}
	s.lock()
	l := s.leads[HerdrRef(pane, "")]
	on := l != nil && l.Active
	s.mu.Unlock()
	if !on {
		return ""
	}
	return HookRefusal(payload)
}

// SetGoal sets (or clears) a lead's goal.
func (s *Service) SetGoal(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	ref, p, err := s.ref(b.Val("ref"), "ref")
	if err != nil {
		return nil, err
	}
	s.lock()
	defer s.mu.Unlock()
	l := s.ensureLead(ctx, ref, p, "")
	l.Goal = ""
	if g, ok := b.Val("goal").(string); ok {
		l.Goal = slice16(jsonx.TrimJS(g), 4000)
	}
	l.Updated = s.now()
	s.save()
	s.changed(ref)
	return s.info(ctx, l), nil
}

// All is every lead that leads or has threads, latest first.
func (s *Service) All(ctx context.Context) *jsonx.Object {
	s.lock()
	defer s.mu.Unlock()
	var ls []*leadRec
	for _, k := range s.order {
		l := s.leads[k]
		keep := l.Active
		for _, c := range l.Children {
			keep = keep || !c.Archived
		}
		if keep {
			ls = append(ls, l)
		}
	}
	stableSort(ls, func(a, b *leadRec) bool { return a.Updated > b.Updated })
	out := make([]any, 0, len(ls))
	for _, l := range ls {
		o := s.info(ctx, l)
		var kids []*childRec
		total, working, needs, done := 0, 0, 0, 0
		for _, c := range l.Children {
			if c.Archived {
				continue
			}
			kids = append(kids, c)
			total++
			if s.phaseNow(c) == phaseCIFailed {
				needs++
				continue
			}
			switch s.stateOr(c, "idle") {
			case "working", "starting":
				working++
			case "needs_you":
				needs++
			case "done", "idle":
				done++
			}
		}
		counts := jsonx.NewObject()
		counts.Set("total", total)
		counts.Set("working", working)
		counts.Set("needs_you", needs)
		counts.Set("done", done)
		o.Set("counts", counts)
		// The threads' refs, oldest first: a sidebar files them under the lead.
		stableSort(kids, func(a, b *childRec) bool { return a.N < b.N })
		refs := make([]any, len(kids))
		items := make([]any, len(kids))
		for i, c := range kids {
			refs[i] = c.Ref
			kind := "alma"
			if p := ParseRef(c.Ref); p != nil {
				kind = p.Kind
			}
			it := jsonx.NewObject()
			it.Set("ref", c.Ref)
			it.Set("n", c.N)
			it.Set("agent", c.Agent)
			it.Set("kind", kind)
			it.Set("title", s.followTitle(ctx, c.Ref, c.Title))
			it.Set("state", s.stateOr(c, "idle"))
			if ph := s.phaseNow(c); ph != "" {
				it.Set("phase", ph)
			}
			it.Set("open", openOf(c.Ref, c.Computer))
			items[i] = it
		}
		o.Set("children", refs)
		o.Set("childItems", items)
		out = append(out, o)
	}
	r := jsonx.NewObject()
	r.Set("leads", out)
	r.Set("childThreads", s.childThreadsLocked())
	return r
}

// childThreadsLocked is every Alma chat some lead has as a thread, archived
// ones and those of a lead All no longer lists included. A client keeps
// these out of its unread list; from `leads` alone, a thread handed over or
// archived, or one of a lead at rest, was a chat of the user's own again
// (postmortem 627).
func (s *Service) childThreadsLocked() []any {
	out, seen := []any{}, map[string]bool{}
	for _, k := range s.order {
		l := s.leads[k]
		for _, c := range l.Children {
			p := ParseRef(c.Ref)
			if p == nil || p.Kind != "alma" || p.ThreadID == "" || c.Ref == l.Ref || seen[p.ThreadID] {
				continue
			}
			seen[p.ThreadID] = true
			out = append(out, p.ThreadID)
		}
	}
	return out
}

// ── Children ─────────────────────────────────────────────────────

// view is ChildView; s.mu held.
func (s *Service) view(ctx context.Context, c *childRec) *jsonx.Object {
	lv := s.live[c.Ref]
	kind := "alma"
	if p := ParseRef(c.Ref); p != nil {
		kind = p.Kind
	}
	o := jsonx.NewObject()
	o.Set("ref", c.Ref)
	o.Set("n", c.N)
	o.Set("agent", c.Agent)
	o.Set("kind", kind)
	o.Set("computer", c.Computer.json())
	o.Set("title", s.followTitle(ctx, c.Ref, c.Title))
	o.Set("origin", c.Origin)
	o.Set("state", s.stateOr(c, "starting"))
	var reply any
	updated := c.Created
	if lv != nil {
		if lv.LastReply != nil {
			reply = *lv.LastReply
		}
		updated = lv.Updated
	}
	o.Set("lastReply", reply)
	if lv != nil && lv.Ask != nil {
		o.Set("ask", lv.Ask.json())
	}
	if ph := s.phaseNow(c); ph != "" {
		o.Set("phase", ph)
	}
	if p := c.pullNow(); p != nil {
		o.Set("pr", p.PR)
	}
	o.Set("updatedAt", updated)
	o.Set("archived", c.Archived)
	if c.Isolated {
		o.Set("isolated", true)
	}
	o.Set("open", openOf(c.Ref, c.Computer))
	if _, ok := s.host().(ChildDeleter); ok {
		o.Set("deletable", true) // an older server has no /api/lead/delete
	}
	return o
}

var childNum = lazyre.New(`^#?(\d+)$`)

// childOf is a lead's thread by ref or #n; s.mu held.
func (s *Service) childOf(l *leadRec, v any) (*childRec, error) {
	q := ""
	switch x := v.(type) {
	case string:
		q = jsonx.TrimJS(x)
	case float64:
		q = "#" + jsonx.FormatNumber(x)
	}
	if m := childNum.FindStringSubmatch(q); m != nil {
		n := jsonx.StringToNumber(m[1])
		for _, c := range l.Children {
			if float64(c.N) == n {
				return c, nil
			}
		}
	} else {
		for _, c := range l.Children {
			if c.Ref == q {
				return c, nil
			}
		}
	}
	if q == "" {
		q = "(none)"
	}
	return nil, errf(404, "no thread %s in this lead", q)
}

// leadFor is the lead a request is about: lead, else the lead that has
// the child among its threads; s.mu held.
func (s *Service) leadFor(b *jsonx.Object, childKey string) (*leadRec, error) {
	if b.Has("lead") {
		ref, _, err := s.ref(b.Val("lead"), "lead")
		if err != nil {
			return nil, err
		}
		l := s.leads[ref]
		if l == nil {
			return nil, errf(404, "not a lead (alma lead start)")
		}
		return l, nil
	}
	refs, ok := b.Val(childKey).([]any)
	if !ok {
		refs = []any{b.Val(childKey)}
	}
	for _, r := range refs {
		rs, ok := r.(string)
		if !ok {
			continue
		}
		rs = jsonx.TrimJS(rs)
		for _, k := range s.order {
			for _, c := range s.leads[k].Children {
				if c.Ref == rs {
					return s.leads[k], nil
				}
			}
		}
	}
	return nil, errf(400, "lead required")
}

func nextN(l *leadRec) int {
	n := l.LastN
	for _, c := range l.Children {
		n = max(n, c.N)
	}
	return n + 1
}

// addChild puts a thread under a lead (or brings an archived one back);
// s.mu held.
func (s *Service) addChild(l *leadRec, c *childRec, reported string) (*childRec, error) {
	for _, x := range l.Children {
		if x.Ref == c.Ref {
			x.Archived = false
			return x, nil
		}
	}
	live := 0
	for _, x := range l.Children {
		if !x.Archived {
			live++
		}
	}
	if live >= childrenMax {
		return nil, errf(409, "a lead holds at most %d threads; archive finished ones", childrenMax)
	}
	// A thread joins one lead at a time.
	for _, k := range s.order {
		other := s.leads[k]
		if other == l {
			continue
		}
		kept := other.Children[:0:0]
		for _, x := range other.Children {
			if x.Ref != c.Ref {
				kept = append(kept, x)
			}
		}
		other.Children = kept
	}
	c.N = nextN(l)
	c.Created = s.now()
	c.Archived = false
	c.LastState = ""
	c.ReportedState = reported
	l.Children = append(l.Children, c)
	l.Updated = s.now()
	return c, nil
}

func trimmed(v any) string {
	if s, ok := v.(string); ok {
		return jsonx.TrimJS(s)
	}
	return ""
}

// errorOf is an answer's error as text, "" for none.
func errorOf(body any) string {
	o, ok := body.(*jsonx.Object)
	if !ok {
		return ""
	}
	switch e := o.Val("error").(type) {
	case nil:
		return ""
	case string:
		return e
	case *jsonx.Object:
		if m, ok := e.Val("message").(string); ok {
			return m
		}
	}
	return jsonx.ToString(o.Val("error"))
}

func orHTTP(msg string, status int) string {
	if msg != "" {
		return msg
	}
	return "HTTP " + strconv.Itoa(status)
}

// Spawn starts a thread of a lead.
func (s *Service) Spawn(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	leadRef, leadP, err := s.ref(b.Val("lead"), "lead")
	if err != nil {
		return nil, err
	}
	title := slice16(trimmed(b.Val("title")), 200)
	brief := trimmed(b.Val("brief"))
	if title == "" {
		return nil, errf(400, "title required")
	}
	if brief == "" {
		return nil, errf(400, "brief required")
	}
	s.lock()
	l := s.ensureLead(ctx, leadRef, leadP, "")
	err = l.refuseHeld(b)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	computer, err := s.findComputer(ctx, b.Val("computer"))
	if err != nil {
		return nil, err
	}
	leadDesc := s.describeRef(ctx, leadP)
	cwd, workspace := trimmed(b.Val("cwd")), trimmed(b.Val("workspace"))
	isolated := b.Val("isolated") == true
	var agent string
	if b.Has("agent") {
		if !IsAgent(b.Val("agent")) {
			return nil, errf(400, "agent is alma, claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy")
		}
		agent = b.Val("agent").(string)
	} else if isolated && cwd == "" && workspace == "" && computer == nil {
		agent = "alma"
	} else if cwd != "" || workspace != "" || computer != nil || leadP.Kind == "herdr" {
		agent = s.host().DefaultAgent(ctx)
	} else {
		agent = "alma"
	}
	if agent == "alma" && computer != nil {
		return nil, errf(400, "an Alma chat runs on this computer; --computer is for coding agents")
	}
	if isolated && agent != "alma" {
		return nil, errf(400, "--isolated is only supported for Alma chats (--agent alma)")
	}
	s.lock()
	text := childBrief(str(s.info(ctx, l).Val("title")), leadRef, title, brief, nextN(l), isolated)
	s.mu.Unlock()
	model := trimmed(b.Val("model"))
	effort := trimmed(b.Val("effort"))
	if effort == "" {
		effort = trimmed(b.Val("reasoningEffort"))
	}
	herdrEffortArgs, err := resolveLeadEffort(agent, effort)
	if err != nil {
		return nil, err
	}
	if agent == "alma" {
		explicitProject := trimmed(b.Val("projectId"))
		projectID := explicitProject
		if projectID == "" && !isolated {
			projectID = leadDesc.projectID
		}
		// The lead chat's reasoning effort, unless --effort says otherwise
		// (children ran at the default medium under a high lead; Discord:
		// theearlywinter).
		if effort == "" && leadP.Kind == "alma" {
			if t := s.host().Thread(ctx, leadP.ThreadID); t != nil {
				effort = t.Effort
			}
		}
		leadParentID := ""
		preserveNoProject := isolated && projectID == ""
		if leadP.Kind == "alma" {
			leadParentID = leadP.ThreadID
			if !isolated {
				preserveNoProject = explicitProject == "" && leadDesc.projectID == ""
			}
		}
		var threadID string
		var err error
		if creator, ok := s.host().(LeadThreadCreator); ok {
			threadID, err = creator.CreateLeadThread(ctx, title, projectID, model, effort, leadParentID, preserveNoProject, isolated)
		} else {
			threadID, err = s.host().CreateThread(ctx, title, projectID, model, effort)
			if err == nil && leadParentID != "" {
				if linker, ok := s.host().(ChildLinker); ok {
					linker.LinkLeadChild(ctx, threadID, leadParentID)
				}
			}
		}
		if err != nil {
			return nil, err
		}
		ref := AlmaRef(threadID)
		s.lock()
		child, err := s.addChild(l, &childRec{Ref: ref, Agent: agent, Title: title, Origin: "spawn", Brief: brief, Isolated: isolated}, "")
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		s.save()
		s.mu.Unlock()
		from := ""
		if leadP.Kind == "alma" && !isolated {
			from = leadP.ThreadID
		}
		status, body := s.host().SendAlma(ctx, threadID, text, from, model, effort)
		s.lock()
		defer s.mu.Unlock()
		if status >= 400 {
			msg := orHTTP(errorOf(body), status)
			s.live[ref] = &liveRec{State: "error", LastReply: &msg, Updated: s.now()}
			s.changed(leadRef)
			return nil, errf(status, "the thread was made (%s) but its first turn did not start: %s", ref, msg)
		}
		s.live[ref] = &liveRec{State: "starting", Updated: s.now()}
		s.changed(leadRef, ref)
		return s.view(ctx, child), nil
	}
	fromCompID, toCompID := "", ""
	if leadP.Kind == "herdr" {
		fromCompID = leadP.ComputerID
	}
	if computer != nil {
		toCompID = computer.ID
	}
	sameComputer := fromCompID == toCompID
	where := cwd
	if where == "" && workspace == "" && (sameComputer || fromCompID == "") {
		where = leadDesc.cwd
	}
	newWorkspace := b.Val("newWorkspace") == true || b.Val("new_workspace") == true
	body := jsonx.NewObject()
	body.Set("text", text)
	body.Set("agent", agent)
	body.Set("title", title)
	if where != "" {
		body.Set("cwd", where)
	}
	if workspace != "" {
		body.Set("workspace", workspace)
	}
	if sameComputer && leadDesc.workspaceID != "" {
		body.Set("caller_workspace", leadDesc.workspaceID)
	}
	// A herdr lead's thread on its own computer starts as its lead's
	// child in Herdr Core: the snapshot then says whose it is, so the
	// agents list nests it under the lead even where this computer's
	// leads.json is not read, as on a Mac viewing this one
	// (bot@telestargate).
	if sameComputer && leadP.Kind == "herdr" && leadP.Pane != "" {
		body.Set("parent_pane", leadP.Pane)
	}
	if newWorkspace {
		body.Set("new_workspace", true)
	}
	var spawnArgs []any
	if model != "" {
		spawnArgs = append(spawnArgs, "--model", model)
	}
	for _, a := range herdrEffortArgs {
		spawnArgs = append(spawnArgs, a)
	}
	if len(spawnArgs) > 0 {
		body.Set("args", spawnArgs)
	}
	pane, err := s.startHerdr(ctx, computer, body, !sameComputer)
	if err != nil {
		return nil, err
	}
	ref := HerdrRef(pane, toCompID)
	s.lock()
	defer s.mu.Unlock()
	child, err := s.addChild(l, &childRec{Ref: ref, Agent: agent, Computer: computer, Title: title, Origin: "spawn", Brief: brief}, "")
	if err != nil {
		return nil, err
	}
	s.freshAt[ref] = s.now()
	s.live[ref] = &liveRec{State: "starting", Updated: s.now()}
	s.save()
	s.changed(leadRef, ref)
	return s.view(ctx, child), nil
}

var paneInMsg = lazyre.New(`--pane ([^` + jsWS + `\x60]+)`)

func (s *Service) home() string {
	if s.o.Home != "" {
		return s.o.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

// startHerdr opens a herdr chat with the body's text here or on computer;
// its pane id. translateLocalCwd turns a folder under this computer's home
// into ~/… for another computer; false when the folder already belongs to
// computer (e.g. handing off on that same computer).
func (s *Service) startHerdr(ctx context.Context, computer *Computer, body *jsonx.Object, translateLocalCwd bool) (string, error) {
	if computer != nil {
		if cwd, _ := body.Val("cwd").(string); cwd != "" && translateLocalCwd {
			body = jsonx.DeepClone(body).(*jsonx.Object)
			body.Set("cwd", remoteCwd(cwd, s.home()))
		}
		status, rb, err := s.host().Remote(ctx, computer.ID, "POST", "task", body)
		if err != nil {
			return "", err
		}
		o, _ := rb.(*jsonx.Object)
		if o != nil {
			if res, ok := o.Val("result").(*jsonx.Object); ok {
				if pane, _ := res.Val("pane_id").(string); pane != "" {
					return pane, nil
				}
			}
		}
		msg := ""
		if o != nil {
			if e, ok := o.Val("error").(*jsonx.Object); ok && e.Val("message") != nil {
				msg = jsonx.ToString(e.Val("message"))
			}
		}
		msg = orHTTP(msg, status)
		if m := paneInMsg.FindStringSubmatch(msg); m != nil {
			return m[1], nil
		}
		if status < 400 {
			status = 502
		}
		return "", errf(status, "%s: %s", computer.Label, msg)
	}
	h := s.host().Herdr()
	if h == nil {
		return "", errf(503, "herdr is not available on this computer")
	}
	if !h.EnsureOnline(ctx) {
		return "", errf(503, "herdr is not running")
	}
	before := s.snapPanes()
	pane, err := h.Start(ctx, body)
	if err == nil {
		return pane, nil
	}
	msg := err.Error()
	// A chat that opened but stopped at its trust or sign-in screen is
	// still the thread: it needs the user.
	if m := paneInMsg.FindStringSubmatch(msg); m != nil {
		return m[1], nil
	}
	agent, _ := body.Val("agent").(string)
	var opened []string
	if h := s.host().Herdr(); h != nil && h.Online() {
		for _, p := range h.Panes() {
			if _, was := before[p.ID]; !was && (p.Agent == "" || p.Agent == agent) {
				opened = append(opened, p.ID)
			}
		}
	}
	if len(opened) == 1 {
		return opened[0], nil
	}
	return "", errf(502, "%s", msg)
}

// Send is a follow-up to a thread.
func (s *Service) Send(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	return s.send(ctx, b, true)
}

// send is Send; asked is whether the lead or the user sends it, not Alma
// itself (fixPulls).
func (s *Service) send(ctx context.Context, b *jsonx.Object, asked bool) (*jsonx.Object, error) {
	text := trimmed(b.Val("text"))
	if text == "" {
		return nil, errf(400, "text required")
	}
	explicitEffort := trimmed(b.Val("effort"))
	if explicitEffort == "" {
		explicitEffort = trimmed(b.Val("reasoningEffort"))
	}
	s.lock()
	l, err := s.leadFor(b, "child")
	if err == nil {
		err = l.refuseHeld(b)
	}
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	c, err := s.childOf(l, b.Val("child"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	p, leadP := ParseRef(c.Ref), ParseRef(l.Ref)
	if p == nil {
		s.mu.Unlock()
		return nil, errf(400, "child must be alma:<threadId>, herdr:<pane> or herdr:<computerId>/<pane>")
	}
	if p.Kind == "alma" {
		if explicitEffort != "" && !isEffort(explicitEffort) {
			s.mu.Unlock()
			return nil, errf(400, "effort is %s", strings.Join(Efforts, ", "))
		}
	} else if explicitEffort != "" {
		agentName := c.Agent
		s.mu.Unlock()
		return nil, errf(400, "--effort cannot be changed on an existing %s chat; pass --effort on alma lead spawn / alma lead handoff or use the agent's own command", agentName)
	}
	c.ReportedState = ""
	s.mu.Unlock()
	working := func() {
		c.backToWork()
		if asked {
			// Told what to do about its CI, maybe: it may try again.
			for _, r := range c.Pulls {
				r.GaveUp, r.Told = false, false
			}
		}
		lv := s.live[c.Ref]
		next := &liveRec{State: "working", Updated: s.now()}
		if lv != nil {
			next.LastReply, next.Report, next.Title = lv.LastReply, lv.Report, lv.Title
		}
		s.live[c.Ref] = next
	}
	if p.Kind == "alma" {
		from := ""
		if leadP != nil && leadP.Kind == "alma" && !c.Isolated {
			from = leadP.ThreadID
		}
		// Explicit --effort overrides for this turn; otherwise preserve the child's own effort.
		effort := explicitEffort
		if effort == "" {
			if t := s.host().Thread(ctx, p.ThreadID); t != nil {
				effort = t.Effort
			}
		}
		status, body := s.host().SendAlma(ctx, p.ThreadID, text, from, "", effort)
		if status >= 400 {
			return nil, errf(status, "%s", orHTTP(errorOf(body), status))
		}
		s.lock()
		working()
		l.Updated = s.now()
		s.save()
		s.changed(l.Ref, c.Ref)
		s.mu.Unlock()
		out := jsonx.NewObject()
		out.Set("ok", true)
		if o, ok := body.(*jsonx.Object); ok && jsonx.Truthy(o.Val("steered")) {
			out.Set("steered", true)
			if explicitEffort != "" {
				if ig, ok := o.Val("ignored").([]any); ok && len(ig) > 0 {
					out.Set("ignored", ig)
				} else {
					out.Set("ignored", []any{"reasoningEffort"})
				}
				if w, ok := o.Val("warning").(string); ok && w != "" {
					out.Set("warning", w)
				} else {
					out.Set("warning", "Thread is mid-turn (steered); reasoningEffort ignored for the active turn")
				}
			}
		}
		return out, nil
	}
	if p.ComputerID != "" {
		rb := jsonx.NewObject()
		rb.Set("text", text)
		rb.Set("pane", p.Pane)
		status, body, err := s.host().Remote(ctx, p.ComputerID, "POST", "task", rb)
		if err != nil {
			return nil, err
		}
		o, _ := body.(*jsonx.Object)
		var e any
		if o != nil {
			e = o.Val("error")
		}
		if status >= 400 || jsonx.Truthy(e) {
			msg := ""
			if eo, ok := e.(*jsonx.Object); ok && eo.Val("message") != nil {
				msg = jsonx.ToString(eo.Val("message"))
			}
			code := status
			if code < 400 {
				code = 409
			}
			return nil, errf(code, "%s", orHTTP(msg, status))
		}
	} else {
		h := s.host().Herdr()
		if h == nil || !h.EnsureOnline(ctx) {
			return nil, errf(503, "herdr is not running")
		}
		panes := s.snapPanes()
		if panes != nil && panes[p.Pane] == nil {
			return nil, errf(404, "that chat is closed")
		}
		if pn := panes[p.Pane]; pn != nil && pn.AgentStatus == "working" {
			return nil, errf(409, "that chat is mid-turn; wait for it (alma lead wait) and send again")
		}
		sb := jsonx.NewObject()
		sb.Set("text", text)
		sb.Set("pane", p.Pane)
		if _, err := h.Start(ctx, sb); err != nil {
			return nil, errf(502, "%s", err.Error())
		}
	}
	s.lock()
	defer s.mu.Unlock()
	s.freshAt[c.Ref] = s.now()
	working()
	l.Updated = s.now()
	s.save()
	s.changed(l.Ref, c.Ref)
	out := jsonx.NewObject()
	out.Set("ok", true)
	return out, nil
}

// hasAncestor walks from the proposed child to the proposed lead. Include
// archived links, as IsChild does. Legacy stores may have aliases, multiple
// parents or even cycles. Both arguments are canonical refs. s.mu held.
func (s *Service) hasAncestor(node, target string) bool {
	children := make(map[string][]*childRec, len(s.leads))
	for _, l := range s.leads {
		if ref := canonicalRef(l.Ref); ref != "" {
			children[ref] = append(children[ref], l.Children...)
		}
	}
	seen := map[string]bool{target: true}
	queue := []string{target}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range children[cur] {
			ref := canonicalRef(c.Ref)
			if ref == node {
				return true
			}
			if ref != "" && !seen[ref] {
				seen[ref] = true
				queue = append(queue, ref)
			}
		}
	}
	return false
}

// Attach puts a conversation that exists under a lead.
func (s *Service) Attach(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	leadRef, leadP, err := s.ref(b.Val("lead"), "lead")
	if err != nil {
		return nil, err
	}
	ref, p, err := s.ref(b.Val("child"), "child")
	if err != nil {
		return nil, err
	}
	leadCanon, childCanon := canonicalRef(leadRef), canonicalRef(ref)
	if childCanon == leadCanon {
		return nil, errf(400, "a lead cannot lead itself")
	}
	s.lock()
	if s.hasAncestor(leadCanon, childCanon) {
		s.mu.Unlock()
		return nil, errf(400, "a lead cannot attach an ancestor")
	}
	s.mu.Unlock()
	d := s.describeRef(ctx, p)
	s.refreshOne(ctx, ref, p, nil, false, "")
	s.lock()
	defer s.mu.Unlock()
	// Another attach may have changed the graph during the host calls.
	if s.hasAncestor(leadCanon, childCanon) {
		return nil, errf(400, "a lead cannot attach an ancestor")
	}
	l := s.ensureLead(ctx, leadRef, leadP, "")
	var computer *Computer
	if p.Kind == "herdr" && p.ComputerID != "" {
		computer = s.computerLabel(p.ComputerID)
	}
	state := "idle"
	if lv := s.live[ref]; lv != nil {
		state = lv.State
	}
	// What it is doing now is not news to the lead: only the next stop is.
	reported := ""
	if isStopped(state) {
		reported = state
	}
	child, err := s.addChild(l, &childRec{Ref: ref, Agent: d.agent, Computer: computer, Title: d.title, Origin: "attach"}, reported)
	if err != nil {
		return nil, err
	}
	child.LastState = state
	s.lastPolled[ref] = s.now()
	s.save()
	if leadP.Kind == "alma" && p.Kind == "alma" {
		if linker, ok := s.host().(ChildLinker); ok {
			s.mu.Unlock()
			linker.LinkLeadChild(ctx, p.ThreadID, leadP.ThreadID)
			s.lock()
		}
	}
	s.changed(leadRef, ref)
	return s.view(ctx, child), nil
}

// Archive hides (or brings back) a thread.
func (s *Service) Archive(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
	s.lock()
	l, err := s.leadFor(b, "child")
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	c, err := s.childOf(l, b.Val("child"))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	c.Archived = !b.Has("archived") || b.Val("archived") == true
	if !c.Archived {
		s.woken[c.Ref] = true
	}
	l.Updated = s.now()
	s.save()
	leadRef, childRef, archived := l.Ref, c.Ref, c.Archived
	s.mu.Unlock()
	// The chat itself follows (Discord: bastijr), outside the lock: the
	// host writes the database and broadcasts.
	if p := ParseRef(childRef); p != nil && p.Kind == "alma" {
		if ar, ok := s.host().(ChildArchiver); ok {
			ar.ArchiveLeadChild(ctx, p.ThreadID, leadRef, archived)
		}
	}
	s.lock()
	defer s.mu.Unlock()
	s.changed(leadRef, childRef)
	return s.view(ctx, c), nil
}

// Status is one line per thread, for alma lead status.
func (s *Service) Status(ctx context.Context, q *jsonx.Object) (*jsonx.Object, error) {
	v := q.Val("ref")
	if v == nil {
		v = q.Val("lead")
	}
	ref, _, err := s.ref(v, "lead")
	if err != nil {
		return nil, err
	}
	s.lock()
	defer s.mu.Unlock()
	l := s.leads[ref]
	if l == nil {
		return nil, errf(404, "not a lead (alma lead start)")
	}
	kids := make([]any, len(l.Children))
	for i, c := range l.Children {
		kids[i] = s.view(ctx, c)
	}
	out := jsonx.NewObject()
	out.Set("lead", s.info(ctx, l))
	out.Set("children", kids)
	return out, nil
}

func stableSort[T any](xs []T, less func(a, b T) bool) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && less(xs[j], xs[j-1]); j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// encodeURIComponent is JavaScript's.
func encodeURIComponent(v string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		if isIdent(c) || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}
