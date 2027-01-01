package herdr

// The readers behind the snapshot's pane extras, put together the way
// HerdrService's constructor does (index.ts setPaneExtras and the hub
// listener's checkHeldPi and agy.panes): what Go's hub calls for each pane,
// and what it runs with each snapshot it sends.

import (
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)
// PaneSourcesOptions are what the readers reach outside: herdr, the hub,
// the clock and the files of this computer.
type PaneSourcesOptions struct {
	// Home is os.homedir(); Getenv is process.env (nil: os.Getenv); GOOS
	// is process.platform as Go names it.
	Home   string
	Getenv func(string) string
	GOOS   string
	// Call is HerdrService.call (pane.read); CallDirect is callDirect
	// (pane.process_info).
	Call       func(method string, params any, timeout time.Duration) (any, error)
	CallDirect func(method string, params any, timeout time.Duration) (any, error)
	// HasCore is this.core !== null; CoreIds the core ids (nil without
	// herdr-core); Sleep the sleeping chats.
	HasCore bool
	CoreIds *HerdrCoreIds
	Sleep   *HerdrSleep
	// FarSleep is PaneExtras.Far.
	FarSleep func(paneID string) *HerdrSleep
	// Redecorate is hub.redecorate; Snapshot is hub.currentSnapshot;
	// RawSnapshot is hub.rawSnapshot.
	Redecorate  func()
	Snapshot    func() *jsonx.Object
	RawSnapshot func() *jsonx.Object
	// ClaudeDirs is claudeConfigDirsNow; Lsof runs lsof (heldPi);
	// TranscriptPath is transcriptFor's file (ok false for an error);
	// LastUsed is lastUsed.get (0 for none).
	ClaudeDirs     func() []string
	Lsof           func(args ...string) string
	TranscriptPath func(paneID string) (string, bool)
	LastUsed       func(paneID string) float64
	// AgyLook and AgyRecent are AgySessions' look and agy's index (nil:
	// the running processes, agy's own folders).
	AgyLook   func() herdrtranscript.AgyLook
	AgyRecent func() []herdrtranscript.AgyRecent
	// Now is Date.now (nil: the clock); Spawn runs what Node runs
	// asynchronously (nil: a goroutine); After is setTimeout (nil:
	// time.AfterFunc).
	Now   func() float64
	Spawn func(func())
	After func(ms float64, f func()) (stop func())
	// EnableHealth activates usage-limit and disconnected-agent detection on panes.
	EnableHealth bool
	// OnCodexNewSession is called when a Codex pane's screen shows a fresh
	// `/new` or `/clear` session while still bound to an old session ID.
	OnCodexNewSession func(paneID, sessionID string)
	// ObserveUsageLimit auto-arms a scheduled resume when a pane hits a usage limit.
	ObserveUsageLimit func(paneID string, info *UsageLimitInfo) *ScheduledResume
	// ScheduledResume returns a pending auto-resume for a pane (nil for none).
	ScheduledResume func(paneID string) *ScheduledResume
	// ScheduledSend returns the user's scheduled send for a pane (nil for none).
	ScheduledSend func(paneID string) *ScheduledSend
	// PermissionMode reports a pane's permission tier ("ask" | "bypass"), "" for none.
	PermissionMode func(paneID string, p *jsonx.Object) string
	// Account is the further login a pane's agent is on.
	Account func(paneID string, p *jsonx.Object) (AgentAccount, bool)
	// RemoteGrokSession finds a remote Grok Build pane's session (nil for none).
	RemoteGrokSession func(paneID, cwd string, since float64) string
}

// PaneSources is HerdrService's pane readers: Extras is the function the
// hub adds to each pane, Snapshot what runs with each snapshot sent.
type PaneSources struct {
	o     PaneSourcesOptions
	panes paneIndex // PaneSession's lookup

	Readers *PaneReaders
	Turns   *PaneTurnTitles
	Held    *HeldPi
	Attach  *herdrtranscript.ClaudeAttached
	Active  *LastActive
	Agy     *herdrtranscript.AgySessions
	opencode, grok *herdrtranscript.OpencodeTabStarts
	ocClaimsMu     sync.Mutex
	ocClaims       map[string]opencodeClaim
	grokClaimsMu   sync.Mutex
	grokClaims     map[string]opencodeClaim
	extras         *PaneExtras
}

type opencodeClaim struct {
	cwdKey    string
	sessionID string
	away      bool // a session of another folder than the pane's
}

// NewPaneSources builds the readers as the service's constructor does.
func NewPaneSources(o PaneSourcesOptions) *PaneSources {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Now == nil {
		o.Now = func() float64 { return float64(time.Now().UnixMilli()) }
	}
	if o.Spawn == nil {
		o.Spawn = func(f func()) { go f() }
	}
	if o.After == nil {
		o.After = func(ms float64, f func()) func() {
			t := time.AfterFunc(time.Duration(ms)*time.Millisecond, f)
			return func() { t.Stop() }
		}
	}
	s := &PaneSources{o: o, Turns: &PaneTurnTitles{}}
	redecorate := func() {
		if o.Redecorate != nil {
			o.Redecorate()
		}
	}
	s.Readers = &PaneReaders{
		Call:           o.Call,
		Redecorate:     redecorate,
		RemoteAddress:  s.RemoteAddress,
		ClaudeDirs:     o.ClaudeDirs,
		Home:           o.Home,
		Getenv:         o.Getenv,
		Now:            o.Now,
		Spawn:          o.Spawn,
		After:          func(ms float64, f func()) { o.After(ms, f) },
		TranscriptPath:    o.TranscriptPath,
		EnableHealth:      o.EnableHealth,
		OnCodexNewSession: o.OnCodexNewSession,
	}
	s.Held = &HeldPi{
		CallDirect:    o.CallDirect,
		RemoteAddress: s.RemoteAddress,
		Redecorate:    redecorate,
		Lsof:          o.Lsof,
		GOOS:          o.GOOS,
		Home:          o.Home,
		Now:           o.Now,
		Spawn:         o.Spawn,
	}
	s.Active = &LastActive{
		Session:        s.paneSessionValue,
		TranscriptPath: o.TranscriptPath,
		LastUsed:       o.LastUsed,
		Now:            o.Now,
	}
	s.Agy = herdrtranscript.NewAgySessions(redecorate, herdrtranscript.AgySessionsOpts{
		Look:   o.AgyLook,
		Recent: o.AgyRecent,
		Now:    o.Now,
		Spawn:  o.Spawn,
		After: func(d time.Duration, f func()) func() {
			return o.After(float64(d.Milliseconds()), f)
		},
	})
	born := o.Now()
	s.opencode = herdrtranscript.NewOpencodeTabStarts(born, 15_000, 2_000, "opencode")
	s.grok = herdrtranscript.NewOpencodeTabStarts(born, 15_000, 2_000, "grok")
	s.Attach = &herdrtranscript.ClaudeAttached{Home: o.Home, EnvDir: o.Getenv("CLAUDE_CONFIG_DIR")}
	s.extras = &PaneExtras{
		Asleep:         o.Sleep,
		Far:            o.FarSleep,
		CoreIds:        o.CoreIds,
		ClaudeAttached: s.Attach.Session,
		HeldPi: func(id string) (string, bool) {
			h, ok := s.Held.Get(id)
			return h.ID, ok
		},
		AsksPerson:     s.Readers.AsksPerson,
		PiAsksOnScreen: s.Readers.PiAsksOnScreen,
		Agy: func(id string) (string, bool, bool) {
			f, ok := s.Agy.Get(id)
			return f.ID, f.Sure, ok
		},
		AgyTurnOf:          s.Readers.AgyTurnOf,
		AgyBoxOnScreen:     s.Readers.AgyBoxOnScreen,
		PiRunsByTranscript: s.Readers.PiRunsByTranscript,
		PiGoalGoesOn:       s.Readers.PiGoalGoesOn,
		SubagentsRunning:   s.Readers.SubagentsRunning,
		OpencodeSince: func(id string, agent any) float64 {
			a, _ := agent.(string)
			return s.opencode.Since(id, a, o.Now())
		},
		OpencodeSession: func(cwd string, since float64) string {
			db := herdrtranscript.OpencodeDb(herdrtranscript.OpencodeDataDir(o.Getenv("XDG_DATA_HOME"), o.Home))
			id, _ := herdrtranscript.OpencodeSessionFor(cwd, since, db)
			return id
		},
		OpencodeResolve: s.resolveOpencodeSession,
		GrokSince: func(id string, agent any) float64 {
			a, _ := agent.(string)
			return s.grok.Since(id, a, o.Now())
		},
		GrokSession: func(cwd string, since float64) string {
			dir := herdrtranscript.GrokSessionsDir(herdrtranscript.GrokHome(o.Getenv("GROK_HOME"), o.Home))
			id, _ := herdrtranscript.GrokSessionFor(cwd, since, dir, o.Now())
			return id
		},
		GrokResolve:       s.resolveGrokSession,
		RemoteGrokSession: o.RemoteGrokSession,
		SharedFolderAgent: s.hasSharedFolderAgent,
		TurnTitle:       s.Turns.Get,
		SessionTitle:    s.Readers.SessionTitle,
		LastActive:      s.Active.Minute,
		RemoteAddress:   s.RemoteAddress,
		PaneHealth:        s.Readers.PaneHealth,
		PaneAccountError:  s.Readers.PaneAccountError,
		StaleBlocked:      s.Readers.StaleBlocked,
		AsleepScreen:      s.Readers.AsleepScreen,
		ObserveUsageLimit: o.ObserveUsageLimit,
		ScheduledResume:   o.ScheduledResume,
		PermissionMode:    o.PermissionMode,
		Account:           o.Account,
		ScheduledSend:     o.ScheduledSend,
	}
	return s
}

// RemoteAddress is remoteAddress: a herdr-core pane's machine when it
// isn't this one, "" otherwise.
func (s *PaneSources) RemoteAddress(paneID string) string {
	return CoreRemoteAddress(s.o.HasCore, paneID)
}
func (s *PaneSources) rawOrCurrentSnapshot() *jsonx.Object {
	if s.o.RawSnapshot != nil {
		if snap := s.o.RawSnapshot(); snap != nil {
			return snap
		}
	}
	if s.o.Snapshot != nil {
		return s.o.Snapshot()
	}
	return nil
}

func (s *PaneSources) hasSharedFolderAgent(paneID, agent, cwd string) bool {
	if cwd == "" {
		return false
	}
	snap := s.rawOrCurrentSnapshot()
	if snap == nil {
		return false
	}
	want := herdrtranscript.SamePath(cwd)
	for _, v := range asAnyList(ccGet(snap, "panes")) {
		p := objOf(v)
		if p == nil {
			continue
		}
		pid, _ := p.Val("pane_id").(string)
		if pid == "" || pid == paneID || s.RemoteAddress(pid) != "" {
			continue
		}
		if a, _ := p.Val("agent").(string); a != agent {
			continue
		}
		f, _ := paneFolderOf(p).(string)
		if f != "" && herdrtranscript.SamePath(f) == want {
			return true
		}
	}
	return false
}

// resolveOpencodeSession matches an OpenCode pane to its session without
// cross-talk when multiple local OpenCode panes share a folder:
// 1. Match `OC | <title>` uniquely against unclaimed sessions when present, of
//    this folder first, then of any other.
// 2. Solo pane in a folder picks the newest unclaimed session >= since and claims it.
// 3. A pane with an existing claim keeps it even after another OpenCode tab opens in the same folder.
// 4. An unsettled pane in a shared folder claims the newest unclaimed session >= since
//    when no other unsettled peer in the same folder could also match it.
func (s *PaneSources) resolveOpencodeSession(paneID, cwd, title string, since float64) string {
	if cwd == "" {
		return ""
	}
	db := herdrtranscript.OpencodeDb(herdrtranscript.OpencodeDataDir(s.o.Getenv("XDG_DATA_HOME"), s.o.Home))
	wantKey := herdrtranscript.SamePath(cwd)
	snap := s.rawOrCurrentSnapshot()
	type ocPeer struct {
		id        string
		title     string
		rawSess   string
		hasRawSes bool
	}
	var peers []ocPeer
	liveSameAgent := map[string]string{}
	authTaken := map[string]bool{}
	if snap != nil {
		for _, v := range asAnyList(ccGet(snap, "panes")) {
			p := objOf(v)
			if p == nil {
				continue
			}
			pid, _ := p.Val("pane_id").(string)
			if pid == "" || s.RemoteAddress(pid) != "" {
				continue
			}
			a, _ := p.Val("agent").(string)
			rawSess, _ := routeField(p, "agent_session", "value").(string)
			if pid != paneID && rawSess != "" {
				authTaken[rawSess] = true
			}
			if a != "opencode" {
				continue
			}
			f, _ := paneFolderOf(p).(string)
			fk := herdrtranscript.SamePath(f)
			liveSameAgent[pid] = fk
			if pid != paneID && f != "" && fk == wantKey {
				pt, _ := p.Val("terminal_title_stripped").(string)
				peers = append(peers, ocPeer{id: pid, title: pt, rawSess: rawSess, hasRawSes: rawSess != ""})
			}
		}
	}

	s.ocClaimsMu.Lock()
	defer s.ocClaimsMu.Unlock()
	if s.ocClaims == nil {
		s.ocClaims = map[string]opencodeClaim{}
	}
	if snap != nil {
		for pid, cl := range s.ocClaims {
			if fk, alive := liveSameAgent[pid]; !alive || fk != cl.cwdKey {
				delete(s.ocClaims, pid)
			}
		}
	}
	taken := map[string]bool{}
	for sid := range authTaken {
		taken[sid] = true
	}
	for pid, cl := range s.ocClaims {
		if pid != paneID && cl.sessionID != "" {
			taken[cl.sessionID] = true
		}
	}
	prev := s.ocClaims[paneID]
	if prev.cwdKey != wantKey {
		prev = opencodeClaim{}
	}
	cands := herdrtranscript.OpencodeSessionsFor(cwd, 0, db)
	prevExists := prev.away || len(cands) == 0 || slices.ContainsFunc(cands, func(c herdrtranscript.OpencodeSessionCandidate) bool {
		return c.ID == prev.sessionID
	})

	// 1. Disambiguate by OpenCode's terminal title (`OC | <title>`): a session
	//    of this folder, else of any other (`opencode -s`, /open and the
	//    session list show those too; X: @elespitter). Several in other
	//    folders and none to tell by: no session rather than a wrong one.
	named := func(list []herdrtranscript.OpencodeSessionCandidate, away bool) (id string, hits int) {
		only, recent, recents, kept := "", "", 0, false
		for _, c := range list {
			if taken[c.ID] && c.ID != prev.sessionID || !herdrtranscript.OpencodeTitleMatches(title, c.Title) {
				continue
			}
			hits++
			only = c.ID
			kept = kept || c.ID == prev.sessionID
			if c.TimeUpdated >= since {
				recent = c.ID
				recents++
			}
		}
		switch {
		case hits == 1:
			id = only
		case kept:
			return prev.sessionID, hits
		case recents == 1:
			id = recent
		}
		if id != "" {
			s.ocClaims[paneID] = opencodeClaim{cwdKey: wantKey, sessionID: id, away: away}
		}
		return id, hits
	}
	if id, hits := named(cands, false); id != "" {
		return id
	} else if hits == 0 {
		if id, hits := named(herdrtranscript.OpencodeSessionsNamed(title, db), true); hits > 0 {
			return id
		}
	}

	// 2. Solo pane in this folder: newest unclaimed session >= since (tracks /new too).
	if len(peers) == 0 {
		for _, c := range cands {
			if !taken[c.ID] && c.TimeUpdated >= since {
				s.ocClaims[paneID] = opencodeClaim{cwdKey: wantKey, sessionID: c.ID}
				return c.ID
			}
		}
		if prev.sessionID != "" && !authTaken[prev.sessionID] && prevExists {
			return prev.sessionID
		}
		return ""
	}

	// 3. Shared folder: keep an already-claimed session so opening another tab never blanks this one.
	if prev.sessionID != "" && !authTaken[prev.sessionID] && prevExists {
		return prev.sessionID
	}

	// 4. Shared folder, unsettled pane: pick the newest unclaimed session >= since
	//    only when no other unsettled peer in this folder could also match it.
	var best *herdrtranscript.OpencodeSessionCandidate
	for i := range cands {
		c := &cands[i]
		if !taken[c.ID] && c.TimeUpdated >= since {
			best = c
			break
		}
	}
	if best == nil {
		return ""
	}
	now := s.o.Now()
	for _, peer := range peers {
		if peer.hasRawSes {
			continue
		}
		if cl, ok := s.ocClaims[peer.id]; ok && cl.cwdKey == wantKey && cl.sessionID != "" {
			continue
		}
		// A peer whose own `OC | <title>` explicitly names a different session isn't a rival for `best`.
		if strings.HasPrefix(strings.TrimSpace(peer.title), "OC | ") && !herdrtranscript.OpencodeTitleMatches(peer.title, best.Title) {
			continue
		}
		if best.TimeUpdated >= s.opencode.Since(peer.id, "opencode", now) {
			return ""
		}
	}
	s.ocClaims[paneID] = opencodeClaim{cwdKey: wantKey, sessionID: best.ID}
	return best.ID
}
// resolveGrokSession matches a local Grok Build pane (whose Grok reports no
// session to herdr) to its session in its folder, as resolveOpencodeSession
// does OpenCode's. A lead and the Grok thread it starts work in one folder
// (its worktree), and two Grok panes in a folder used to give neither a
// session: the lead's chat said Alma can't tell which Grok session it is
// while its terminal showed the whole conversation (X: @lingran7031).
//  1. Alone in its folder, a pane follows the newest unclaimed session
//     written since its Grok began (a /new too).
//  2. A pane that has one keeps it when another Grok opens in its folder.
//  3. A pane without one, in a shared folder, takes the newest unclaimed
//     session written since it began when no other pane without one could
//     have written it.
func (s *PaneSources) resolveGrokSession(paneID, cwd string, since float64) string {
	if cwd == "" {
		return ""
	}
	dir := herdrtranscript.GrokSessionsDir(herdrtranscript.GrokHome(s.o.Getenv("GROK_HOME"), s.o.Home))
	wantKey := herdrtranscript.SamePath(cwd)
	snap := s.rawOrCurrentSnapshot()
	type grokPeer struct {
		id      string
		rawSess string
	}
	var peers []grokPeer
	liveSameAgent := map[string]string{}
	authTaken := map[string]bool{}
	if snap != nil {
		for _, v := range asAnyList(ccGet(snap, "panes")) {
			p := objOf(v)
			if p == nil {
				continue
			}
			pid, _ := p.Val("pane_id").(string)
			if pid == "" || s.RemoteAddress(pid) != "" {
				continue
			}
			rawSess, _ := routeField(p, "agent_session", "value").(string)
			if pid != paneID && rawSess != "" {
				authTaken[rawSess] = true
			}
			if a, _ := p.Val("agent").(string); a != "grok" {
				continue
			}
			f, _ := paneFolderOf(p).(string)
			fk := herdrtranscript.SamePath(f)
			liveSameAgent[pid] = fk
			if pid != paneID && f != "" && fk == wantKey {
				peers = append(peers, grokPeer{id: pid, rawSess: rawSess})
			}
		}
	}

	s.grokClaimsMu.Lock()
	defer s.grokClaimsMu.Unlock()
	if s.grokClaims == nil {
		s.grokClaims = map[string]opencodeClaim{}
	}
	if snap != nil {
		for pid, cl := range s.grokClaims {
			if fk, alive := liveSameAgent[pid]; !alive || fk != cl.cwdKey {
				delete(s.grokClaims, pid)
			}
		}
	}
	taken := map[string]bool{}
	for sid := range authTaken {
		taken[sid] = true
	}
	for pid, cl := range s.grokClaims {
		if pid != paneID && cl.sessionID != "" {
			taken[cl.sessionID] = true
		}
	}
	prev := s.grokClaims[paneID]
	if prev.cwdKey != wantKey {
		prev = opencodeClaim{}
	}
	now := s.o.Now()
	cands := herdrtranscript.GrokSessionsFor(cwd, dir, now)
	keep := func() bool {
		if prev.sessionID == "" || authTaken[prev.sessionID] {
			return false
		}
		if len(cands) == 0 {
			return true
		}
		for _, c := range cands {
			if c.ID == prev.sessionID {
				return true
			}
		}
		return false
	}
	var best *herdrtranscript.GrokSessionCandidate
	for i := range cands {
		if !taken[cands[i].ID] && cands[i].Written >= since {
			best = &cands[i]
			break
		}
	}

	// 1. Alone in the folder.
	if len(peers) == 0 {
		if best != nil {
			s.grokClaims[paneID] = opencodeClaim{cwdKey: wantKey, sessionID: best.ID}
			return best.ID
		}
		if keep() {
			return prev.sessionID
		}
		return ""
	}
	// 2. Shared, and this pane has its session.
	if keep() {
		return prev.sessionID
	}
	// 3. Shared, unsettled.
	if best == nil {
		return ""
	}
	for _, peer := range peers {
		if peer.rawSess != "" {
			continue
		}
		if cl, ok := s.grokClaims[peer.id]; ok && cl.cwdKey == wantKey && cl.sessionID != "" {
			continue
		}
		if best.Written >= s.grok.Since(peer.id, "grok", now) {
			return ""
		}
	}
	s.grokClaims[paneID] = opencodeClaim{cwdKey: wantKey, sessionID: best.ID}
	return best.ID
}

// PaneSession is paneSession: the pane in the snapshot last sent, nil for
// none.
func (s *PaneSources) PaneSession(paneID string) *jsonx.Object {
	if s.o.Snapshot == nil {
		return nil
	}
	return s.panes.find(s.o.Snapshot(), paneID)
}

// paneSessionValue is paneSession(id)?.agent_session?.value (nil for none).
func (s *PaneSources) paneSessionValue(paneID string) any {
	p := s.PaneSession(paneID)
	if p == nil {
		return nil
	}
	return routeField(p, "agent_session", "value")
}

// Extras is the paneExtras function the hub calls for each pane.
func (s *PaneSources) Extras(paneID string, raw *jsonx.Object) *jsonx.Object {
	return s.extras.Extras(paneID, raw)
}

// Snapshot is what the service's hub listener does with each snapshot for
// these readers: the held pi sessions looked at again, and the agy panes
// handed to AgySessions.
func (s *PaneSources) Snapshot(snapshot any) {
	s.Held.Check(snapshot)
	panes := []herdrtranscript.AgyPane{}
	for _, v := range asAnyList(ccGet(snapshot, "panes")) {
		p := objOf(v)
		if p == nil || p.Val("agent") != "agy" {
			continue
		}
		id := jsonx.ToString(p.Val("pane_id"))
		if s.RemoteAddress(id) != "" {
			continue
		}
		cwd, _ := p.Val("foreground_cwd").(string)
		if cwd == "" {
			cwd, _ = p.Val("cwd").(string)
		}
		session, _ := routeField(p, "agent_session", "value").(string)
		panes = append(panes, herdrtranscript.AgyPane{ID: id, Cwd: cwd, Session: session})
	}
	s.Agy.Panes(panes)
}
