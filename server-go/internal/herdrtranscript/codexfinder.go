package herdrtranscript

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// codex-session.ts's CodexSessionFinder: names the session of a Codex pane
// when herdr can't. Ported line for line; see codex-session.ts for why each
// rule is there.

// CodexPane is codex-session.ts's Pane: "" stands for a null or missing
// cwd, agent and agent_status.
type CodexPane struct {
	PaneID  string
	Cwd     string
	Agent   string
	Session *CodexPaneSession
	Status  string
	// Title is its terminal's, where Codex names the thread it shows
	// (codextitle.go); Node has none.
	Title string
}

// CodexPaneSession is a pane's agent_session.
type CodexPaneSession struct{ Agent, Value string }

func (p CodexPane) session() string {
	if p.Session == nil {
		return ""
	}
	return p.Session.Value
}

func busyStatus(s string) bool { return s == "working" || s == "blocked" }

// CodexSessionMiss is why a Codex pane's chat can't be shown yet.
type CodexSessionMiss struct {
	Cwd           string
	Since         float64
	Searched      []string
	Thread        string
	ThreadStarted float64
	Rivals        []string
}

// JSON is the miss as Node builds it.
func (m *CodexSessionMiss) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("cwd", m.Cwd)
	o.Set("since", m.Since)
	searched := make([]any, len(m.Searched))
	for i, s := range m.Searched {
		searched[i] = s
	}
	o.Set("searched", searched)
	if m.Thread != "" {
		o.Set("thread", m.Thread)
		o.Set("thread_started", m.ThreadStarted)
		rivals := make([]any, len(m.Rivals))
		for i, s := range m.Rivals {
			rivals[i] = s
		}
		o.Set("rivals", rivals)
	}
	return o
}

const (
	codexOpenedMs       = 20_000
	codexFreshMs        = 30_000
	codexLeadMs         = 60_000
	codexProcessSlackMs = 1_000
	// codexResumeSettleMs: how soon after `codex resume <id>` starts its
	// first screen may look like a fresh chat (the banner over an empty
	// composer, before the thread's turns come back).
	codexResumeSettleMs = 30_000
	codexProcessTTLMs   = 5_000
	codexWrittenTTLMs   = 30_000
	codexFollowMs       = 2_000
	codexMoveMs         = 30_000
	codexToldTTLMs      = 60 * 60_000
	codexToldLeadMs     = 10 * 60_000
	codexAskChars       = 160
	dayMs               = 86_400_000
)

// RolloutStat is a rollout file's stat.
type RolloutStat struct {
	MtimeMs float64
	Size    int64
}

// RolloutFiles is where the finder reads Codex's rollouts: this computer's
// disk, or what a look at another machine's brought back.
type RolloutFiles struct {
	Join func(parts ...string) string
	// List is the names in a folder; none when it can't be read.
	List func(dir string) []string
	Stat func(file string) (RolloutStat, bool)
	// Meta is the thread a rollout's first line describes; nil when it
	// can't be read, pending while that is still being asked for.
	Meta func(file string) (r *Rollout, pending bool)
	// FirstAsk is what the person first asked in it; nil for none read.
	FirstAsk func(file string) (string, bool)
	// statDir is List and Stat of a folder's rollouts in one go; nil, or
	// ok=false, lists and stats.
	statDir func(dir string) ([]dirStat, bool)
	local   bool
}

// dirStat is a rollout in a folder and its Stat.
type dirStat struct {
	name string
	st   RolloutStat
	ok   bool
}

// LocalRolloutFiles reads this computer's disk.
var LocalRolloutFiles = &RolloutFiles{
	Join: func(parts ...string) string { return filepath.Join(parts...) },
	List: func(dir string) []string {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		out := make([]string, len(ents))
		for i, e := range ents {
			out[i] = e.Name()
		}
		return out
	},
	Stat: func(file string) (RolloutStat, bool) {
		st, err := os.Stat(file)
		if err != nil {
			return RolloutStat{}, false
		}
		return RolloutStat{MtimeMs: mtimeMs(st), Size: st.Size()}, true
	},
	Meta:     func(file string) (*Rollout, bool) { return ReadMeta(file), false },
	FirstAsk: ReadFirstAsk,
	statDir:  statRollouts,
	local:    true,
}

var (
	toldMu sync.Mutex
	told   = map[string]toldAsk{}
)

type toldAsk struct {
	ask []uint16
	at  float64
}

// NoteCodexPrompt is noteCodexPrompt: what Alma typed into a new Codex
// pane as its first message, and when (ms).
func NoteCodexPrompt(paneID, text string, at float64) {
	toldMu.Lock()
	defer toldMu.Unlock()
	for id, t := range told {
		if at-t.at > codexToldTTLMs {
			delete(told, id)
		}
	}
	ask := askKey(text)
	if _, had := told[paneID]; len(ask) > 0 && !had {
		told[paneID] = toldAsk{ask, at}
	}
}

// ForgetCodexPrompts is forgetCodexPrompts, for tests.
func ForgetCodexPrompts() {
	toldMu.Lock()
	told = map[string]toldAsk{}
	toldMu.Unlock()
}

// CodexPromptNoted is whether NoteCodexPrompt holds a first message for
// the pane, for tests.
func CodexPromptNoted(paneID string) bool {
	_, ok := toldOf(paneID)
	return ok
}

func toldOf(paneID string) (toldAsk, bool) {
	toldMu.Lock()
	defer toldMu.Unlock()
	t, ok := told[paneID]
	return t, ok
}

var reJSSpaces = lazyre.New(jsS + `+`)

// askKey is askKey, in UTF-16 units as JS slices it.
func askKey(text string) []uint16 {
	u := utf16.Encode([]rune(jsonx.TrimJS(reJSSpaces.ReplaceAllString(text, " "))))
	if len(u) > codexAskChars {
		u = u[:codexAskChars]
	}
	return u
}

func sameAsk(first string, ok bool, ask []uint16) bool {
	if !ok || first == "" {
		return false
	}
	a := askKey(first)
	n := min(len(a), len(ask))
	if n < min(12, len(ask)) {
		return false
	}
	for i := 0; i < n; i++ {
		if a[i] != ask[i] {
			return false
		}
	}
	return true
}

// CodexSessionFinderDeps is the constructor's arguments.
type CodexSessionFinderDeps struct {
	Home string
	// Now is the clock in ms.
	Now func() float64
	// Processes is the Codex processes running now.
	Processes func() ([]CodexProcess, error)
	// Threads is Codex's registry; nil for none.
	Threads func() ([]CodexThread, error)
	// Files defaults to LocalRolloutFiles.
	Files *RolloutFiles
	// Homes is the Codex home folders.
	Homes func() []string
	// Zone is the local time the day folders go by.
	Zone *time.Location
}

type metaEntry struct {
	r    *Rollout
	size int64
}

type askEntry struct {
	ask   string
	isAsk bool
	size  int64
}

type rolloutCache struct {
	at, since float64
	list      []Rollout
}

type codexLeft struct {
	sessionID string
	at        float64
}

// CodexSessionFinder is CodexSessionFinder. Find is called by one poll at
// a time.
type CodexSessionFinder struct {
	d         CodexSessionFinderDeps
	firstSeen *omap[float64]
	metas     map[string]metaEntry
	reported  map[string]bool
	renamed   *omap[string]
	watching  *omap[float64]
	procs     *struct {
		at   float64
		list []CodexProcess
	}
	writtenCache *rolloutCache
	registry     *struct {
		at   float64
		list []CodexThread
	}
	named         *omap[string]
	why           *omap[*CodexSessionMiss]
	asks          map[string]askEntry
	leftMu        sync.Mutex
	left          map[string]codexLeft
	staleRollouts map[string]map[string]bool
	leftClearedID []string
}

// NewCodexSessionFinder is new CodexSessionFinder(...), its defaults filled.
func NewCodexSessionFinder(d CodexSessionFinderDeps) *CodexSessionFinder {
	osHome, _ := os.UserHomeDir()
	if d.Home == "" {
		d.Home = osHome
	}
	if d.Now == nil {
		d.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	if d.Processes == nil {
		d.Processes = func() ([]CodexProcess, error) { return CodexProcessesNow(), nil }
	}
	if d.Files == nil {
		d.Files = LocalRolloutFiles
	}
	home := d.Home
	if d.Threads == nil {
		d.Threads = func() ([]CodexThread, error) {
			return CodexThreadsIn(CodexHomes(home, osHome, os.Getenv("CODEX_HOME"), SeenCodexHomes())), nil
		}
	}
	if d.Homes == nil {
		if d.Files.local {
			d.Homes = func() []string { return CodexHomes(home, osHome, os.Getenv("CODEX_HOME"), SeenCodexHomes()) }
		} else {
			files := d.Files
			d.Homes = func() []string { return []string{files.Join(home, ".codex")} }
		}
	}
	if d.Zone == nil {
		d.Zone = time.Local
	}
	return &CodexSessionFinder{
		d:         d,
		firstSeen: newOmap[float64](),
		metas:     map[string]metaEntry{},
		reported:  map[string]bool{},
		renamed:   newOmap[string](),
		watching:  newOmap[float64](),
		named:     newOmap[string](),
		why:       newOmap[*CodexSessionMiss](),
		asks:          map[string]askEntry{},
		left:          map[string]codexLeft{},
		staleRollouts: map[string]map[string]bool{},
	}
}

// Find is find(panes, mayRename, hooked, held): the sessions to report for
// this snapshot's panes. nil mayRename allows all, nil hooked is none.
func (f *CodexSessionFinder) Find(panes []CodexPane, mayRename, hooked func(paneID string) bool, held map[string]bool) []Named {
	if mayRename == nil {
		mayRename = func(string) bool { return true }
	}
	if hooked == nil {
		hooked = func(string) bool { return false }
	}
	t := f.d.Now()
	fixed, out := f.unhook(panes, hooked, t)
	back := f.stillWritten(fixed, t)
	if len(back) > 0 {
		fixed = append([]CodexPane(nil), fixed...)
		for i, p := range fixed {
			if id, ok := back[p.PaneID]; ok {
				fixed[i].Session = &CodexPaneSession{Agent: "codex", Value: id}
				out = append(out, Named{PaneID: p.PaneID, SessionID: id})
			}
		}
	}
	found := f.match(fixed, mayRename, t, held)
	for _, n := range found {
		if hooked(n.PaneID) {
			f.named.set(n.PaneID, n.SessionID)
		}
	}
	return append(out, found...)
}

// Explain is explain(paneId): nil when it has a thread or was never looked at.
func (f *CodexSessionFinder) Explain(paneID string) *CodexSessionMiss {
	m, _ := f.why.get(paneID)
	return m
}

// NoteLeft records that paneID explicitly left sessionID (e.g. via /new or
// /clear) at timestamp at (ms). While waiting for the new rollout, sessionID
// is kept claimed so the pane will not re-attach to it, and only rollouts
// begun at or after at are considered for paneID (Discord: xy).
func (f *CodexSessionFinder) NoteLeft(paneID, sessionID string, at float64) {
	if f == nil || paneID == "" {
		return
	}
	if at <= 0 {
		at = f.d.Now()
	}
	f.leftMu.Lock()
	f.left[paneID] = codexLeft{sessionID: sessionID, at: at}
	if sessionID != "" {
		if f.staleRollouts[paneID] == nil {
			f.staleRollouts[paneID] = map[string]bool{}
		}
		f.staleRollouts[paneID][sessionID] = true
	}
	f.leftClearedID = append(f.leftClearedID, paneID)
	f.leftMu.Unlock()
}

// codexLeftWrittenMs is how long after a pane was noted leaving its thread
// a write to that thread's rollout still counts as the leaving's own.
const codexLeftWrittenMs = 5_000

// stillWritten gives back the thread a pane was noted leaving (NoteLeft)
// when that thread's rollout is written well after: its Codex never left
// it. The screen read as a fresh /new was an answer scrolled past its
// turn's first row, or a Windows console cleared on a resize, and the
// pane's chat was gone for good (Discord: lingran).
func (f *CodexSessionFinder) stillWritten(panes []CodexPane, t float64) map[string]string {
	type leftPane struct {
		pane, session string
		at            float64
	}
	var cands []leftPane
	shown := map[string]bool{}
	f.leftMu.Lock()
	for _, p := range panes {
		if v := p.session(); v != "" {
			shown[v] = true
			continue
		}
		if p.Agent != "codex" {
			continue
		}
		if l, ok := f.left[p.PaneID]; ok && l.sessionID != "" {
			cands = append(cands, leftPane{p.PaneID, l.sessionID, l.at})
		}
	}
	f.leftMu.Unlock()
	if len(cands) == 0 {
		return nil
	}
	since := cands[0].at
	for _, c := range cands[1:] {
		since = math.Min(since, c.at)
	}
	written := map[string]float64{}
	for _, r := range f.written(since+codexLeftWrittenMs, t) {
		written[r.ID] = math.Max(written[r.ID], r.Written)
	}
	var out map[string]string
	for _, c := range cands {
		if shown[c.session] || written[c.session] < c.at+codexLeftWrittenMs {
			continue
		}
		f.leftMu.Lock()
		if l, ok := f.left[c.pane]; ok && l.sessionID == c.session {
			delete(f.left, c.pane)
		}
		if st := f.staleRollouts[c.pane]; st != nil {
			delete(st, c.session)
		}
		f.leftMu.Unlock()
		if out == nil {
			out = map[string]string{}
		}
		out[c.pane] = c.session
		shown[c.session] = true
	}
	return out
}

func (f *CodexSessionFinder) isStaleRollout(paneID, sessionID string) bool {
	if f == nil || paneID == "" || sessionID == "" {
		return false
	}
	f.leftMu.Lock()
	ok := f.staleRollouts[paneID][sessionID]
	f.leftMu.Unlock()
	return ok
}

func (f *CodexSessionFinder) clearStaleRollouts(paneID string) {
	if f == nil || paneID == "" {
		return
	}
	f.leftMu.Lock()
	delete(f.staleRollouts, paneID)
	f.leftMu.Unlock()
}

// LeftSession reports whether paneID explicitly left sessionID (e.g. via /new
// or /clear) and has not been bound to a replacement rollout yet. When
// sessionID is "", any recorded departure matches.
func (f *CodexSessionFinder) LeftSession(paneID, sessionID string) bool {
	if f == nil || paneID == "" {
		return false
	}
	f.leftMu.Lock()
	l, ok := f.left[paneID]
	f.leftMu.Unlock()
	return ok && (sessionID == "" || l.sessionID == sessionID)
}

// forgetResumeBanner drops a pane's left record for the very thread its
// Codex was started on (`codex resume <id>`) when the leaving was noted
// within moments of that start: the banner a resumed Codex draws before its
// turns come back, taken for /new. A woken tab was held off its own thread
// for good, its chat saying no_agent_session (Discord: wawaa).
func (f *CodexSessionFinder) forgetResumeBanner(own *omap[CodexProcess], shown, held, claimed map[string]bool) {
	f.leftMu.Lock()
	defer f.leftMu.Unlock()
	for _, p := range own.vals() {
		l, ok := f.left[p.PaneID]
		if p.Resume == "" || !ok || l.sessionID != p.Resume {
			continue
		}
		if l.at < p.Started-codexProcessSlackMs || l.at > p.Started+codexResumeSettleMs {
			continue
		}
		delete(f.left, p.PaneID)
		if s := f.staleRollouts[p.PaneID]; s != nil {
			delete(s, p.Resume)
		}
		other := false
		for _, o := range f.left {
			other = other || o.sessionID == p.Resume
		}
		if !shown[p.Resume] && !held[p.Resume] && !other {
			delete(claimed, p.Resume)
		}
	}
}

func (f *CodexSessionFinder) leftOf(paneID string) (codexLeft, bool) {
	f.leftMu.Lock()
	l, ok := f.left[paneID]
	f.leftMu.Unlock()
	return l, ok
}

func (f *CodexSessionFinder) deleteLeftIfOther(paneID, sessionID string) {
	f.leftMu.Lock()
	if l, ok := f.left[paneID]; ok && sessionID != l.sessionID {
		delete(f.left, paneID)
	}
	f.leftMu.Unlock()
}

func findPane(list []CodexPane, id string) (CodexPane, bool) {
	for _, p := range list {
		if p.PaneID == id {
			return p, true
		}
	}
	return CodexPane{}, false
}

func minOf(vals []float64) float64 {
	m := math.Inf(1)
	for _, v := range vals {
		m = math.Min(m, v)
	}
	return m
}

func (f *CodexSessionFinder) match(panes []CodexPane, mayRename func(string) bool, t float64, held map[string]bool) []Named {
	liveCodex := map[string]string{}
	for _, p := range panes {
		if p.Agent == "codex" {
			liveCodex[p.PaneID] = p.session()
		}
	}
	f.leftMu.Lock()
	if len(f.leftClearedID) > 0 {
		for _, id := range f.leftClearedID {
			f.renamed.del(id)
		}
		f.leftClearedID = nil
		f.writtenCache = nil
	}
	for id, l := range f.left {
		cur, ok := liveCodex[id]
		if !ok || (cur != "" && cur != l.sessionID) {
			delete(f.left, id)
		}
	}
	for id := range f.staleRollouts {
		if _, ok := liveCodex[id]; !ok {
			delete(f.staleRollouts, id)
		}
	}
	var leftClaimed []string
	for _, l := range f.left {
		if l.sessionID != "" {
			leftClaimed = append(leftClaimed, l.sessionID)
		}
	}
	f.leftMu.Unlock()
	switched := f.switched(panes, mayRename, t, held, leftClaimed)
	var waiting []CodexPane
	ids := map[string]bool{}
	for _, p := range panes {
		if p.Agent == "codex" && p.session() == "" && p.Cwd != "" {
			waiting = append(waiting, p)
			ids[p.PaneID] = true
		}
	}
	f.firstSeen.keep(ids)
	f.why.keep(ids)
	if len(waiting) == 0 {
		return switched
	}
	for _, p := range waiting {
		minSeen := t
		l, hasLeft := f.leftOf(p.PaneID)
		if hasLeft && l.at > minSeen {
			minSeen = l.at
		}
		if cur, has := f.firstSeen.get(p.PaneID); !has {
			f.firstSeen.set(p.PaneID, minSeen)
		} else if hasLeft && cur < l.at {
			f.firstSeen.set(p.PaneID, l.at)
		}
	}

	shown := map[string]bool{}
	claimed := map[string]bool{}
	for _, p := range panes {
		if v := p.session(); v != "" {
			shown[v] = true
			claimed[v] = true
		}
	}
	for _, id := range leftClaimed {
		claimed[id] = true
	}
	for id := range held {
		claimed[id] = true
	}
	own := f.processesOf(ids, t)
	f.forgetResumeBanner(own, shown, held, claimed)
	registry := f.threadsAt(t)
	registered := registrySet(registry)
	stale := map[string]bool{}
	for _, p := range own.vals() {
		if p.Rollout == "" {
			continue
		}
		if open := f.meta(p.Rollout); registered != nil && open != nil && !registered[open.ID] && open.Started < p.Started-codexProcessSlackMs {
			stale[p.PaneID] = true
		}
	}
	starts := f.firstSeen.vals()
	for _, p := range own.vals() {
		starts = append(starts, p.Started)
	}
	since := minOf(starts) - codexLeadMs
	var rollouts []Rollout
	for _, r := range f.recent(since) {
		if !claimed[r.ID] && !f.reported[r.ID] {
			rollouts = append(rollouts, r)
		}
	}
	var out []Named
	given := map[string]bool{}
	cwdOf := func(paneID string) (string, bool) {
		p, ok := findPane(waiting, paneID)
		return p.Cwd, ok
	}
	firstSeenOr := func(id string) float64 {
		if v, ok := f.firstSeen.get(id); ok {
			return v
		}
		return t
	}
	couldBegin := func(q CodexPane, r Rollout) bool {
		if given[q.PaneID] || !sameFolder(q.Cwd, r.Cwd) {
			return false
		}
		l, hasLeft := f.leftOf(q.PaneID)
		if hasLeft && r.Started < l.at-codexProcessSlackMs {
			return false
		}
		proc, ok := own.get(q.PaneID)
		if !ok {
			return r.Started >= firstSeenOr(q.PaneID)-codexLeadMs
		}
		if !hasLeft && (proc.Resume != "" || proc.Resumed) {
			return false
		}
		if proc.Rollout != "" && !stale[q.PaneID] {
			if m := f.meta(proc.Rollout); m != nil && !m.Side && (!hasLeft || m.ID != l.sessionID) && !f.isStaleRollout(q.PaneID, m.ID) {
				return false
			}
		}
		return r.Started >= proc.Started-codexProcessSlackMs
	}
	startOf := func(q CodexPane) float64 {
		s := firstSeenOr(q.PaneID)
		if p, ok := own.get(q.PaneID); ok {
			s = p.Started
		}
		if l, ok := f.leftOf(q.PaneID); ok && l.at > s {
			return l.at
		}
		return s
	}
	rivalsOf := func(paneID string, r Rollout) []CodexPane {
		var out []CodexPane
		for _, q := range waiting {
			if q.PaneID != paneID && couldBegin(q, r) {
				out = append(out, q)
			}
		}
		return out
	}
	alone := func(paneID string, r Rollout) bool {
		rivals := rivalsOf(paneID, r)
		if len(rivals) == 0 {
			return true
		}
		me, ok := findPane(waiting, paneID)
		if !ok {
			return false
		}
		allIdle := true
		for _, q := range rivals {
			if busyStatus(q.Status) {
				return false
			}
			if q.Status != "idle" {
				allIdle = false
			}
		}
		at := r.Started
		if r.HasWritten {
			at = r.Written
		}
		if busyStatus(me.Status) && allIdle && at >= t-codexFreshMs {
			return true
		}
		s := startOf(me)
		if !(r.Started >= s-codexProcessSlackMs && r.Started <= s+codexOpenedMs) {
			return false
		}
		for _, q := range rivals {
			if !(startOf(q) < r.Started-codexOpenedMs) {
				return false
			}
		}
		return true
	}
	give := func(paneID, sessionID string) {
		f.reported[sessionID] = true
		claimed[sessionID] = true
		given[paneID] = true
		f.deleteLeftIfOther(paneID, sessionID)
		out = append(out, Named{PaneID: paneID, SessionID: sessionID})
	}

	for _, p := range waiting {
		t0, ok := toldOf(p.PaneID)
		if !ok || given[p.PaneID] {
			continue
		}
		var hits []Rollout
		for _, r := range rollouts {
			if sameFolder(r.Cwd, p.Cwd) && !claimed[r.ID] && r.Started >= t0.at-codexToldLeadMs {
				if a, ok := f.firstAsk(r); sameAsk(a, ok, t0.ask) {
					hits = append(hits, r)
				}
			}
		}
		if len(hits) == 1 {
			give(p.PaneID, hits[0].ID)
		}
	}

	resumeTaken := func(id string) bool {
		if shown[id] {
			return true
		}
		for _, o := range out {
			if o.SessionID == id {
				return true
			}
		}
		return false
	}
	for more := true; more; {
		before := len(out)
		f.matchProcesses(own, stale, rollouts, registry, claimed, resumeTaken, given, cwdOf, alone, give, t)
		more = len(out) > before
	}

	type fit struct {
		paneID string
		list   []Rollout
	}
	var fits []fit
	for _, p := range waiting {
		if own.has(p.PaneID) {
			continue
		}
		seen := firstSeenOr(p.PaneID)
		var list []Rollout
		for _, r := range rollouts {
			if sameFolder(r.Cwd, p.Cwd) && r.Started >= seen-codexLeadMs && !claimed[r.ID] {
				list = append(list, r)
			}
		}
		fits = append(fits, fit{p.PaneID, list})
	}
	for _, ft := range fits {
		if len(ft.list) != 1 || !alone(ft.paneID, ft.list[0]) {
			continue
		}
		give(ft.paneID, ft.list[0].ID)
	}
	f.matchWorking(waiting, own, claimed, given, startOf, give, t)
	// A thread opened from Codex's own list of sessions, of whatever folder.
	for _, p := range waiting {
		if given[p.PaneID] {
			continue
		}
		if th := f.titled(p, startOf(p), registry, t); th != nil && !claimed[th.ID] {
			give(p.PaneID, th.ID)
		}
	}

	for _, p := range waiting {
		if given[p.PaneID] || p.Cwd == "" {
			f.why.del(p.PaneID)
			continue
		}
		var mine []Rollout
		for _, r := range rollouts {
			if sameFolder(r.Cwd, p.Cwd) && r.Started >= startOf(p)-codexLeadMs {
				mine = append(mine, r)
			}
		}
		sort.SliceStable(mine, func(i, j int) bool { return mine[i].Started < mine[j].Started })
		miss := &CodexSessionMiss{Cwd: p.Cwd, Since: startOf(p), Searched: []string{}}
		for _, h := range f.d.Homes() {
			miss.Searched = append(miss.Searched, f.d.Files.Join(h, "sessions"))
		}
		for _, r := range mine {
			if rivals := rivalsOf(p.PaneID, r); len(rivals) > 0 {
				miss.Thread, miss.ThreadStarted = r.ID, r.Started
				miss.Rivals = []string{}
				for _, q := range rivalsOf(p.PaneID, r) {
					miss.Rivals = append(miss.Rivals, q.PaneID)
				}
				break
			}
		}
		f.why.set(p.PaneID, miss)
	}
	return append(switched, out...)
}

// matchWorking gives a working Codex pane no process speaks for (Windows,
// where none is read) the one thread of its folder that began before the
// pane was first seen and is being written now. A Codex already running
// when this server first looked (Alma restarted or updated under it), or
// one whose fence a misread screen moved, began its thread before that
// fence, so the fits above never see it, and its chat said "no new Codex
// session in this folder" while it worked on (X: @lingran7031). Another
// pane waiting in the folder, or the thread wanted by two, keeps it unsaid.
func (f *CodexSessionFinder) matchWorking(
	waiting []CodexPane,
	own *omap[CodexProcess],
	claimed, given map[string]bool,
	startOf func(CodexPane) float64,
	give func(string, string),
	t float64,
) {
	type option struct {
		paneID string
		list   []Rollout
	}
	var options []option
	for _, p := range waiting {
		if given[p.PaneID] || own.has(p.PaneID) || !busyStatus(p.Status) {
			continue
		}
		rival := false
		for _, q := range waiting {
			if q.PaneID != p.PaneID && !given[q.PaneID] && sameFolder(q.Cwd, p.Cwd) {
				rival = true
				break
			}
		}
		if rival {
			continue
		}
		s := startOf(p)
		if told, ok := toldOf(p.PaneID); ok && told.at >= s-codexLeadMs {
			continue // Alma started this Codex: its thread is a new one
		}
		var list []Rollout
		fresh := false
		for _, r := range f.written(s, t) {
			if !r.TUI || !sameFolder(r.Cwd, p.Cwd) || claimed[r.ID] {
				continue
			}
			if r.Started >= s-codexLeadMs {
				fresh = true // one begun since: the fits' to give, not this
			} else if r.Written >= s && r.Written >= t-codexFreshMs {
				list = append(list, r)
			}
		}
		if fresh {
			continue
		}
		options = append(options, option{p.PaneID, list})
	}
	for _, o := range options {
		if len(o.list) != 1 {
			continue
		}
		r := o.list[0]
		elsewhere := false
		for _, other := range options {
			if other.paneID == o.paneID {
				continue
			}
			for _, x := range other.list {
				elsewhere = elsewhere || x.ID == r.ID
			}
		}
		if elsewhere || claimed[r.ID] {
			continue
		}
		give(o.paneID, r.ID)
	}
}

func registrySet(registry []CodexThread) map[string]bool {
	if registry == nil {
		return nil
	}
	m := map[string]bool{}
	for _, r := range registry {
		m[r.ID] = true
	}
	return m
}

func (f *CodexSessionFinder) matchProcesses(
	own *omap[CodexProcess],
	stale map[string]bool,
	rollouts []Rollout,
	registry []CodexThread,
	claimed map[string]bool,
	resumeTaken func(string) bool,
	given map[string]bool,
	cwdOf func(string) (string, bool),
	alone func(string, Rollout) bool,
	give func(string, string),
	t float64,
) {
	var pending []CodexProcess
	for _, p := range own.vals() {
		if !given[p.PaneID] {
			pending = append(pending, p)
		}
	}
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].Started > pending[j].Started })
	for _, p := range pending {
		l, hasLeft := f.leftOf(p.PaneID)
		var open *Rollout
		if p.Rollout != "" && !stale[p.PaneID] {
			open = f.meta(p.Rollout)
		}
		if open != nil && ((hasLeft && open.ID == l.sessionID) || f.isStaleRollout(p.PaneID, open.ID)) {
			open = nil
		}
		if open != nil && !open.Side {
			f.clearStaleRollouts(p.PaneID)
			if !claimed[open.ID] {
				give(p.PaneID, open.ID)
			} else {
				given[p.PaneID] = true
			}
			continue
		}
		if p.Resume != "" && (!hasLeft || p.Resume != l.sessionID) {
			if !resumeTaken(p.Resume) {
				give(p.PaneID, p.Resume)
			} else {
				given[p.PaneID] = true
			}
			continue
		}
		if p.Resumed && !hasLeft {
			continue
		}
		cwd, has := cwdOf(p.PaneID)
		minStart := p.Started - codexProcessSlackMs
		if hasLeft && l.at-codexProcessSlackMs > minStart {
			minStart = l.at - codexProcessSlackMs
		}
		var first *Rollout
		for i, r := range rollouts {
			if r.TUI && has && sameFolder(r.Cwd, cwd) && r.Started >= minStart && !claimed[r.ID] {
				if first == nil || r.Started < first.Started {
					first = &rollouts[i]
				}
			}
		}
		if first != nil && alone(p.PaneID, *first) {
			give(p.PaneID, first.ID)
		}
	}

	var resumed []CodexProcess
	for _, p := range own.vals() {
		if !given[p.PaneID] && (p.Resumed || (p.Resume == "" && (p.Rollout == "" || stale[p.PaneID]))) {
			resumed = append(resumed, p)
		}
	}
	if len(resumed) == 0 {
		return
	}
	var written []Rollout
	if registry != nil {
		for _, r := range registry {
			if !r.Archived && !r.Side {
				written = append(written, Rollout{ID: r.ID, Cwd: r.Cwd, Started: r.Created, Written: r.Updated, HasWritten: true})
			}
		}
	} else {
		starts := make([]float64, len(resumed))
		for i, p := range resumed {
			starts[i] = p.Started
		}
		written = f.written(minOf(starts)-codexProcessSlackMs, t)
	}
	type option struct {
		paneID string
		list   []Rollout
	}
	options := make([]option, 0, len(resumed))
	for _, p := range resumed {
		cwd, has := cwdOf(p.PaneID)
		var list []Rollout
		for _, r := range written {
			if has && sameFolder(r.Cwd, cwd) && r.Started < p.Started && r.Written >= p.Started-codexProcessSlackMs && !claimed[r.ID] {
				list = append(list, r)
			}
		}
		options = append(options, option{p.PaneID, list})
	}
	for _, o := range options {
		if len(o.list) != 1 {
			continue
		}
		r := o.list[0]
		elsewhere := false
		for _, other := range options {
			if other.paneID == o.paneID {
				continue
			}
			for _, x := range other.list {
				if x.ID == r.ID {
					elsewhere = true
				}
			}
		}
		if elsewhere || !alone(o.paneID, r) {
			continue
		}
		give(o.paneID, r.ID)
	}
}

func (f *CodexSessionFinder) unhook(panes []CodexPane, hooked func(string) bool, t float64) ([]CodexPane, []Named) {
	var out []Named
	ids := map[string]bool{}
	for _, p := range panes {
		ids[p.PaneID] = true
	}
	f.named.keep(ids)
	daemons := map[string]bool{}
	for _, p := range f.processList(t) {
		if p.Daemon {
			daemons[p.PaneID] = true
		}
	}
	if len(daemons) == 0 {
		return panes, out
	}
	fixed := make([]CodexPane, len(panes))
	for i, p := range panes {
		fixed[i] = p
		v := p.session()
		if v == "" || !daemons[p.PaneID] || !hooked(p.PaneID) {
			continue
		}
		if p.Agent != "codex" {
			if p.Session.Agent == "codex" {
				fixed[i].Session = nil
			}
			continue
		}
		mine, hasMine := f.named.get(p.PaneID)
		if hasMine && v == mine {
			continue
		}
		r := f.thread(v, t)
		if r == nil {
			continue
		}
		if !f.foreign(p, *r, panes, t) {
			f.named.set(p.PaneID, v)
			continue
		}
		if !hasMine || mine == "" {
			fixed[i].Session = nil
			continue
		}
		out = append(out, Named{PaneID: p.PaneID, SessionID: mine})
		s := *p.Session
		s.Value = mine
		fixed[i].Session = &s
	}
	return fixed, out
}

func (f *CodexSessionFinder) foreign(p CodexPane, r Rollout, panes []CodexPane, t float64) bool {
	var others []CodexPane
	ids := map[string]bool{}
	for _, q := range panes {
		if q.PaneID != p.PaneID && q.Agent == "codex" {
			others = append(others, q)
			ids[q.PaneID] = true
		}
	}
	for _, q := range others {
		if q.session() == r.ID {
			return true
		}
	}
	own := f.processesOf(ids, t)
	for _, q := range others {
		if !sameFolder(q.Cwd, r.Cwd) || q.session() != "" {
			continue
		}
		if proc, ok := own.get(q.PaneID); ok {
			if proc.Resume != "" {
				if proc.Resume == r.ID {
					return true
				}
				continue
			}
			if proc.Resumed {
				continue
			}
			var open *Rollout
			if proc.Rollout != "" {
				open = f.meta(proc.Rollout)
			}
			if open != nil && !open.Side {
				if open.ID == r.ID {
					return true
				}
				continue
			}
			if r.Started < proc.Started-codexProcessSlackMs {
				continue
			}
		} else {
			seen, has := f.firstSeen.get(q.PaneID)
			if !has {
				seen = t
			}
			if r.Started < seen-codexLeadMs {
				continue
			}
		}
		if !(sameFolder(p.Cwd, r.Cwd) && p.Status == "working" && q.Status != "working") {
			return true
		}
	}
	return false
}

func (f *CodexSessionFinder) thread(id string, t float64) *Rollout {
	for _, k := range f.threadsAt(t) {
		if k.ID == id {
			return &Rollout{ID: id, Cwd: k.Cwd, Started: k.Created, TUI: true, Side: k.Side}
		}
	}
	for _, r := range f.recentAll(t - 2*dayMs) {
		if r.ID == id {
			return &r
		}
	}
	return nil
}

func (f *CodexSessionFinder) switched(panes []CodexPane, mayRename func(string) bool, t float64, held map[string]bool, leftClaimed []string) []Named {
	var named []CodexPane
	ids := map[string]bool{}
	for _, p := range panes {
		if p.Agent == "codex" && p.session() != "" && mayRename(p.PaneID) {
			named = append(named, p)
			ids[p.PaneID] = true
		}
	}
	f.watching.keep(ids)
	f.renamed.keep(ids)
	if len(named) == 0 {
		return nil
	}
	for _, p := range named {
		if !f.watching.has(p.PaneID) {
			f.watching.set(p.PaneID, t)
		}
	}
	own := f.processesOf(ids, t)
	claimed := map[string]bool{}
	for _, p := range panes {
		if v := p.session(); v != "" {
			claimed[v] = true
		}
	}
	for _, id := range leftClaimed {
		claimed[id] = true
	}
	for id := range held {
		claimed[id] = true
	}
	registry := f.threadsAt(t)
	registered := registrySet(registry)
	// A thread a Codex outside herdr has open is that one's: Codex Desktop at
	// work in the folder took the pane's chat over until the pane's own
	// rollout was next written (#170).
	external := map[string]bool{}
	for _, p := range f.processList(t) {
		if p.External {
			if r := f.meta(p.Rollout); r != nil {
				external[r.ID] = true
			}
		}
	}
	var out []Named
	for _, p := range named {
		proc, hasProc := own.get(p.PaneID)
		var open *Rollout
		if hasProc && proc.Rollout != "" {
			open = f.meta(proc.Rollout)
			if open != nil && !open.Side {
				if f.isStaleRollout(p.PaneID, open.ID) {
					open = nil
				} else {
					f.clearStaleRollouts(p.PaneID)
				}
			}
		}
		// Only fall back to newestAfter/lastWritten when the process has no
		// live non-stale rollout fd open. Falling back when open.ID == p.session()
		// caused an 80ms ping-pong loop: poll 1 switched A -> newer folder
		// rollout B via newestAfter, then poll 2 saw proc.Rollout == A != B
		// and switched B -> A (Discord: 阿肥).
		if open == nil || open.Side {
			var pp *CodexProcess
			start, _ := f.watching.get(p.PaneID)
			if hasProc {
				pp, start = &proc, proc.Started
			}
			// Its title names the thread it shows, one of another folder too:
			// the folder's newest is only a guess beside that.
			if th := f.titled(p, start, registry, t); th != nil {
				if was, ok := f.renamed.get(p.PaneID); th.ID != p.session() && !claimed[th.ID] && !(ok && was == th.ID) {
					f.renamed.set(p.PaneID, th.ID)
					claimed[th.ID] = true
					out = append(out, Named{PaneID: p.PaneID, SessionID: th.ID})
				}
				continue
			}
			taken := maps.Clone(claimed)
			maps.Copy(taken, external)
			open = f.newestAfter(p, pp, panes, taken, registry, t)
			if open == nil {
				open = f.lastWritten(p, pp, panes, taken, registry, t)
			}
		}
		if open == nil || open.Side || open.ID == p.session() || claimed[open.ID] {
			continue
		}
		if hasProc && registered != nil && !registered[open.ID] && open.Started < proc.Started-codexProcessSlackMs {
			continue
		}
		if was, ok := f.renamed.get(p.PaneID); ok && was == open.ID {
			continue
		}
		f.renamed.set(p.PaneID, open.ID)
		claimed[open.ID] = true
		out = append(out, Named{PaneID: p.PaneID, SessionID: open.ID})
	}
	return out
}

func (f *CodexSessionFinder) lastWritten(p CodexPane, proc *CodexProcess, panes []CodexPane, claimed map[string]bool, registry []CodexThread, t float64) *Rollout {
	if p.Cwd == "" {
		return nil
	}
	if p.Status != "" && p.Status != "working" {
		return nil
	}
	var since float64
	if proc != nil {
		since = proc.Started
	} else if w, ok := f.watching.get(p.PaneID); ok {
		since = w
	} else {
		since = t
	}
	since -= codexProcessSlackMs
	list := f.written(since, t)
	if recent := f.recent(since); len(recent) > 0 {
		seen := map[string]int{}
		for i, r := range list {
			seen[r.ID] = i
		}
		for _, r := range recent {
			if idx, ok := seen[r.ID]; ok {
				if r.HasWritten && r.Written > list[idx].Written {
					list[idx] = r
				}
			} else {
				seen[r.ID] = len(list)
				list = append(list, r)
			}
		}
	}
	var known map[string]CodexThread
	if registry != nil {
		known = map[string]CodexThread{}
		for _, r := range registry {
			known[r.ID] = r
		}
	}
	var begun []Rollout
	var begunRead bool
	writtenAt := func(id string) float64 {
		if id == "" {
			return 0
		}
		for _, r := range list {
			if r.ID == id && r.HasWritten {
				return r.Written
			}
			if r.ID == id {
				break
			}
		}
		if k, ok := known[id]; ok {
			return k.Updated
		}
		if !begunRead {
			begun, begunRead = f.recentAll(since), true
		}
		for _, r := range begun {
			if r.ID == id {
				return r.Started
			}
		}
		return 0
	}
	current := p.session()
	last := writtenAt(current)
	var best *Rollout
	for i, r := range list {
		k, isKnown := known[r.ID]
		if r.TUI && sameFolder(r.Cwd, p.Cwd) && r.ID != current && !claimed[r.ID] && !(isKnown && k.Archived) && !(isKnown && k.Side) && r.Written > last+codexMoveMs && !(r.Started >= since && last > 0 && last > r.Started+codexFollowMs) {
			if best == nil || r.Written > best.Written {
				best = &list[i]
			}
		}
	}
	if best == nil {
		return nil
	}
	at := best.Written
	var could []CodexPane
	for _, o := range panes {
		if o.PaneID != p.PaneID && o.Agent == "codex" && sameFolder(o.Cwd, p.Cwd) && writtenAt(o.session())+codexFollowMs < at {
			could = append(could, o)
		}
	}
	if len(could) == 0 {
		return best
	}
	if p.Status != "working" {
		return nil
	}
	for _, o := range could {
		if o.session() == "" || o.Status == "" || o.Status == "working" || o.Status == "blocked" {
			return nil
		}
	}
	return best
}

func (f *CodexSessionFinder) newestAfter(p CodexPane, proc *CodexProcess, panes []CodexPane, claimed map[string]bool, registry []CodexThread, t float64) *Rollout {
	if p.Cwd == "" {
		return nil
	}
	for _, o := range panes {
		if o.PaneID != p.PaneID && o.Agent == "codex" && sameFolder(o.Cwd, p.Cwd) {
			return nil
		}
	}
	current := p.session()
	var since float64
	if proc != nil {
		since = proc.Started - codexProcessSlackMs
	} else if w, ok := f.watching.get(p.PaneID); ok {
		since = w - codexProcessSlackMs
	} else {
		since = t - codexProcessSlackMs
	}
	var all, list []Rollout
	for _, r := range f.recentAll(since) {
		if sameFolder(r.Cwd, p.Cwd) {
			all = append(all, r)
			if !r.Side {
				list = append(list, r)
			}
		}
	}
	find := func(l []Rollout) *Rollout {
		for i := range l {
			if l[i].ID == current {
				return &l[i]
			}
		}
		return nil
	}
	var known *CodexThread
	for i := range registry {
		if registry[i].ID == current {
			known = &registry[i]
			break
		}
	}
	onSide := false
	if known != nil {
		onSide = known.Side
	} else if a := find(all); a != nil {
		onSide = a.Side
	}
	var began, lastWrite float64
	if onSide {
		began = since - 1
	} else {
		if known != nil {
			began = known.Created
		} else if l := find(list); l != nil {
			began = l.Started
		} else {
			began = since
		}
		if a := find(all); a != nil {
			lastWrite = a.Written
		} else if current != "" {
			if w := find(f.written(since, f.d.Now())); w != nil {
				lastWrite = w.Written
			}
		}
	}
	var best *Rollout
	for i, r := range list {
		if r.ID != current && r.Started > began && r.Started+codexFollowMs >= lastWrite && !claimed[r.ID] {
			if best == nil || r.Started > best.Started {
				best = &list[i]
			}
		}
	}
	return best
}

func (f *CodexSessionFinder) processList(t float64) []CodexProcess {
	if f.procs == nil || t-f.procs.at > codexProcessTTLMs {
		list, err := f.d.Processes()
		if err != nil {
			list = nil
		}
		f.procs = &struct {
			at   float64
			list []CodexProcess
		}{t, list}
	}
	return f.procs.list
}

func (f *CodexSessionFinder) processesOf(ids map[string]bool, t float64) *omap[CodexProcess] {
	out := newOmap[CodexProcess]()
	for _, p := range f.processList(t) {
		if p.Daemon || p.External || !ids[p.PaneID] {
			continue
		}
		had, ok := out.get(p.PaneID)
		if !ok || ((p.Rollout != "") == (had.Rollout != "") && p.Started > had.Started) || ((p.Rollout != "") != (had.Rollout != "") && p.Rollout != "") {
			out.set(p.PaneID, p)
		}
	}
	return out
}

func (f *CodexSessionFinder) threadsAt(t float64) []CodexThread {
	if f.registry == nil || t-f.registry.at > codexProcessTTLMs {
		list, err := f.d.Threads()
		if err != nil {
			list = nil
		}
		f.registry = &struct {
			at   float64
			list []CodexThread
		}{t, list}
	}
	return f.registry.list
}

func (f *CodexSessionFinder) recent(since float64) []Rollout {
	var out []Rollout
	for _, r := range f.recentAll(since) {
		if !r.Side {
			out = append(out, r)
		}
	}
	return out
}

func isRolloutName(n string) bool {
	return strings.HasPrefix(n, "rollout-") && strings.HasSuffix(n, ".jsonl")
}

func (f *CodexSessionFinder) recentAll(since float64) []Rollout {
	fs := f.d.Files
	var days []string
	seen := map[string]bool{}
	for d := f.d.Now(); d >= since-dayMs; d -= dayMs {
		k := strings.Join(f.dayDir(d), "/")
		if !seen[k] {
			seen[k] = true
			days = append(days, k)
		}
	}
	var out []Rollout
	for _, dir := range f.dayDirs(days, true) {
		for _, e := range f.rolloutsIn(dir) {
			st := e.st
			if !e.ok || st.MtimeMs < since {
				continue
			}
			file := fs.Join(dir, e.name)
			if m := f.meta(file); m != nil && m.TUI && m.Started >= since {
				r := *m
				r.Written, r.HasWritten, r.File = st.MtimeMs, true, file
				out = append(out, r)
			}
		}
	}
	return out
}

// dayDir is dayDir(new Date(ms)): the local YYYY, MM, DD.
func (f *CodexSessionFinder) dayDir(ms float64) []string {
	tm := time.UnixMilli(int64(math.Floor(ms))).In(f.d.Zone)
	pad := func(n int) string {
		if n < 10 {
			return "0" + strconv.Itoa(n)
		}
		return strconv.Itoa(n)
	}
	return []string{strconv.Itoa(tm.Year()), pad(int(tm.Month())), pad(tm.Day())}
}

// isDigits is /^\d+$/.test(s).
func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func (f *CodexSessionFinder) dayDirs(days []string, named bool) []string {
	fs := f.d.Files
	var out []string
	dirs := func(dir string) []string {
		var l []string
		for _, n := range fs.List(dir) {
			if isDigits(n) {
				l = append(l, n)
			}
		}
		return l
	}
	for _, home := range f.d.Homes() {
		root := fs.Join(home, "sessions")
		if named {
			for _, day := range days {
				out = append(out, fs.Join(append([]string{root}, strings.Split(day, "/")...)...))
			}
			continue
		}
		for _, y := range dirs(root) {
			for _, m := range dirs(fs.Join(root, y)) {
				for _, d := range dirs(fs.Join(root, y, m)) {
					out = append(out, fs.Join(root, y, m, d))
				}
			}
		}
	}
	return out
}

func (f *CodexSessionFinder) written(since, t float64) []Rollout {
	if c := f.writtenCache; c != nil && t-c.at <= codexWrittenTTLMs && c.since <= since {
		var out []Rollout
		for _, r := range c.list {
			if r.Written >= since {
				out = append(out, r)
			}
		}
		return out
	}
	fs := f.d.Files
	var list []Rollout
	for _, dir := range f.dayDirs(nil, false) {
		for _, e := range f.rolloutsIn(dir) {
			st := e.st
			if !e.ok || st.MtimeMs < since {
				continue
			}
			file := fs.Join(dir, e.name)
			if m := f.meta(file); m != nil && !m.Exec && !m.Side {
				r := *m
				r.Written, r.HasWritten = st.MtimeMs, true
				list = append(list, r)
			}
		}
	}
	f.writtenCache = &rolloutCache{at: t, since: since, list: list}
	return list
}

// rolloutsIn is the rollouts in a folder, in name order, each Stat'ed.
func (f *CodexSessionFinder) rolloutsIn(dir string) []dirStat {
	fs := f.d.Files
	if fs.statDir != nil {
		if l, ok := fs.statDir(dir); ok {
			return l
		}
	}
	var out []dirStat
	for _, name := range fs.List(dir) {
		if !isRolloutName(name) {
			continue
		}
		st, ok := fs.Stat(fs.Join(dir, name))
		out = append(out, dirStat{name, st, ok})
	}
	return out
}

func (f *CodexSessionFinder) meta(file string) *Rollout {
	known, had := f.metas[file]
	if had && known.r != nil {
		return known.r
	}
	st, ok := f.d.Files.Stat(file)
	if !ok || (had && known.size == st.Size) {
		return nil
	}
	m, pending := f.d.Files.Meta(file)
	if pending {
		return nil
	}
	f.metas[file] = metaEntry{r: m, size: st.Size}
	return m
}

func (f *CodexSessionFinder) firstAsk(r Rollout) (string, bool) {
	fs := f.d.Files
	if r.File == "" || fs.FirstAsk == nil {
		return "", false
	}
	known, had := f.asks[r.File]
	if had && known.isAsk {
		return known.ask, true
	}
	st, ok := fs.Stat(r.File)
	if !ok || (had && known.size == st.Size) {
		return "", false
	}
	ask, isAsk := fs.FirstAsk(r.File)
	f.asks[r.File] = askEntry{ask: ask, isAsk: isAsk, size: st.Size}
	return ask, isAsk
}

// omap is a Map in insertion order.
type omap[V any] struct {
	keys []string
	m    map[string]V
}

func newOmap[V any]() *omap[V] { return &omap[V]{m: map[string]V{}} }

func (o *omap[V]) get(k string) (V, bool) { v, ok := o.m[k]; return v, ok }

func (o *omap[V]) has(k string) bool { _, ok := o.m[k]; return ok }

func (o *omap[V]) set(k string, v V) {
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
}

func (o *omap[V]) del(k string) {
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

// keep deletes every key not in ids.
func (o *omap[V]) keep(ids map[string]bool) {
	for _, k := range append([]string(nil), o.keys...) {
		if !ids[k] {
			o.del(k)
		}
	}
}

func (o *omap[V]) vals() []V {
	out := make([]V, 0, len(o.keys))
	for _, k := range o.keys {
		out = append(out, o.m[k])
	}
	return out
}
