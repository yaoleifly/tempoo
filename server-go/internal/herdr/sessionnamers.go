package herdr

// What the service's hub listener does with each snapshot to name the
// sessions herdr's hooks left unnamed (index.ts nameCodexSessions,
// nameClaudeSessions with lookForClaudeSessions, namePiSessions): each
// finder's answer told to herdr as pane.report_agent_session.

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// SessionNamersOptions are the finders and what the namers reach outside.
type SessionNamersOptions struct {
	// Call is this.client.call (pane.report_agent_session).
	Call func(method string, params any, timeout time.Duration) (any, error)
	// Codex is codexSessions.find(panes, mayRename, hooked); Claude is
	// claudeSessions.find, which answers through done (an error is its
	// rejection); Pi is piSessions.find and PiSeenAt piSessions.seenAt.
	Codex    func(panes []herdrtranscript.CodexPane, mayRename, hooked func(paneID string) bool) []herdrtranscript.Named
	Claude   func(panes []herdrtranscript.UnnamedPane, done func([]herdrtranscript.Named, error))
	Pi       func(panes []herdrtranscript.UnnamedPiPane, now float64) []herdrtranscript.PiFound
	PiSeenAt func(paneID string) (float64, bool)
	// Now is Date.now (nil: the clock); Spawn runs what Node runs
	// asynchronously (nil: a goroutine); After is setTimeout (nil:
	// time.AfterFunc).
	Now   func() float64
	Spawn func(func())
	After func(ms float64, f func()) (stop func())
}

// SessionNamers names the sessions of the snapshot's panes to herdr.
type SessionNamers struct {
	o SessionNamersOptions

	mu sync.Mutex
	// claudePanes is the last snapshot's panes for the Claude finder's next
	// look; claudeRunning, claudeAgain and claudeTimer are claudeLook.
	claudePanes   []herdrtranscript.UnnamedPane
	claudeRunning bool
	claudeAgain   bool
	claudeTimer   func()
	// namedPi and piSeq are namedPi and piSeq.
	namedPi map[string]string
	piSeq   map[string]float64
}

// NewSessionNamers fills the options' defaults.
func NewSessionNamers(o SessionNamersOptions) *SessionNamers {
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
	return &SessionNamers{o: o, namedPi: map[string]string{}, piSeq: map[string]float64{}}
}

// SessionFinders is the service's three finders as SessionNamersOptions
// takes them.
func SessionFinders(o SessionNamersOptions, codex *herdrtranscript.CodexSessionFinder, claude *herdrtranscript.ClaudeSessionFinder, pi *herdrtranscript.PiSessionFinder) SessionNamersOptions {
	o.Codex = func(panes []herdrtranscript.CodexPane, mayRename, hooked func(string) bool) []herdrtranscript.Named {
		return codex.Find(panes, mayRename, hooked, nil)
	}
	o.Claude = func(panes []herdrtranscript.UnnamedPane, done func([]herdrtranscript.Named, error)) {
		done(claude.Find(context.Background(), panes), nil)
	}
	o.Pi = pi.Find
	o.PiSeenAt = pi.SeenAt
	return o
}

// Snapshot is the three namers in the order the hub listener runs them.
func (n *SessionNamers) Snapshot(snapshot any) {
	n.NameCodex(snapshot)
	n.NameClaude(snapshot)
	n.NamePi(snapshot)
}

// report is this.client.call('pane.report_agent_session', ...), its
// failure logged.
func (n *SessionNamers) report(params *jsonx.Object, what string) {
	if n.o.Call == nil {
		return
	}
	pane := jsonx.ToString(params.Val("pane_id"))
	n.o.Spawn(func() {
		if _, err := n.o.Call("pane.report_agent_session", params, 2*time.Second); err != nil {
			log.Printf("[herdr] naming %s's %s session failed: %v", pane, what, err)
		}
	})
}

func snapshotPanes(snapshot any) []*jsonx.Object {
	var out []*jsonx.Object
	for _, v := range asAnyList(ccGet(snapshot, "panes")) {
		if p := objOf(v); p != nil {
			out = append(out, p)
		}
	}
	return out
}

// strOr is v as a string, "" for anything else (a field read with ?? or ||).
func strOr(v any) string {
	s, _ := v.(string)
	return s
}

func paneSessionOf(p *jsonx.Object) string {
	return strOr(routeField(p, "agent_session", "value"))
}

// NameCodex is nameCodexSessions: tells herdr the sessions of Codex panes
// its hook left unnamed.
func (n *SessionNamers) NameCodex(snapshot any) {
	if n.o.Codex == nil {
		return
	}
	// Herdr.app's panes find their own; only their claims count here.
	var panes []herdrtranscript.CodexPane
	for _, p := range snapshotPanes(snapshot) {
		id := jsonx.ToString(p.Val("pane_id"))
		if isCoreID(id) && paneSessionOf(p) == "" {
			continue
		}
		c := herdrtranscript.CodexPane{PaneID: id, Cwd: strOr(p.Val("cwd")), Agent: strOr(p.Val("agent")), Status: strOr(p.Val("agent_status")), Title: strOr(p.Val("terminal_title"))}
		if s := objOf(p.Val("agent_session")); s != nil {
			c.Session = &herdrtranscript.CodexPaneSession{Agent: strOr(s.Val("agent")), Value: strOr(s.Val("value"))}
		}
		panes = append(panes, c)
	}
	// The old herdr's panes are named by its hook, which Codex 0.165+ runs from its daemon.
	old := func(id string) bool { return !isCoreID(id) }
	n.mu.Lock()
	found := n.o.Codex(panes, old, old)
	n.mu.Unlock()
	for _, f := range found {
		params := obj("pane_id", f.PaneID, "source", "herdr:codex", "agent", "codex", "seq", n.o.Now()*1_000_000, "agent_session_id", f.SessionID)
		n.report(params, "Codex")
	}
}

func unnamedPane(p *jsonx.Object) herdrtranscript.UnnamedPane {
	return herdrtranscript.UnnamedPane{
		PaneID:        jsonx.ToString(p.Val("pane_id")),
		Agent:         strOr(p.Val("agent")),
		Cwd:           strOr(p.Val("cwd")),
		ForegroundCwd: strOr(p.Val("foreground_cwd")),
		Session:       paneSessionOf(p),
	}
}

// NameClaude is nameClaudeSessions: the panes kept for the Claude finder,
// and a look.
func (n *SessionNamers) NameClaude(snapshot any) {
	var panes []herdrtranscript.UnnamedPane
	for _, p := range snapshotPanes(snapshot) {
		if !isCoreID(jsonx.ToString(p.Val("pane_id"))) {
			panes = append(panes, unnamedPane(p))
		}
	}
	n.mu.Lock()
	n.claudePanes = panes
	n.mu.Unlock()
	n.lookForClaude()
}

// lookForClaude is lookForClaudeSessions: one look at a time, again at
// once when asked during one, and every 10 s while a Claude pane is there.
func (n *SessionNamers) lookForClaude() {
	n.mu.Lock()
	if n.claudeRunning {
		n.claudeAgain = true
		n.mu.Unlock()
		return
	}
	if n.claudeTimer != nil {
		n.claudeTimer()
	}
	n.claudeTimer = nil
	claude := false
	for _, p := range n.claudePanes {
		if p.Agent == "claude" {
			claude = true
			break
		}
	}
	if !claude || n.o.Claude == nil {
		n.mu.Unlock()
		return
	}
	n.claudeRunning = true
	panes := n.claudePanes
	n.mu.Unlock()
	n.o.Spawn(func() { n.o.Claude(panes, n.claudeFound) })
}

// claudeFound is the rest of lookForClaudeSessions, once the finder answers.
func (n *SessionNamers) claudeFound(found []herdrtranscript.Named, err error) {
	if err != nil {
		log.Printf("[herdr] looking for Claude sessions failed: %v", err)
	}
	for _, f := range found {
		n.report(herdrtranscript.ClaudeSessionReport(f.PaneID, f.SessionID, n.o.Now()), "Claude")
	}
	n.mu.Lock()
	n.claudeRunning = false
	if n.claudeAgain {
		n.claudeAgain = false
		n.mu.Unlock()
		n.lookForClaude()
		return
	}
	// A /clear changes no snapshot field the hub compares: look again now and then.
	n.claudeTimer = n.o.After(10_000, n.lookForClaude)
	n.mu.Unlock()
}

// NamePi is namePiSessions: tells herdr the sessions of pi panes without
// herdr's pi extension.
func (n *SessionNamers) NamePi(snapshot any) {
	if n.o.Pi == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	// A session Alma named is looked at again: a pi that began a newer one
	// since (or had written none yet when first seen) moves to it. It is
	// still that pane's, so no other pi takes it meanwhile.
	var panes []herdrtranscript.UnnamedPiPane
	for _, p := range snapshotPanes(snapshot) {
		id := jsonx.ToString(p.Val("pane_id"))
		if isCoreID(id) {
			continue
		}
		u := unnamedPane(p)
		pp := herdrtranscript.UnnamedPiPane{PaneID: u.PaneID, Agent: u.Agent, Cwd: u.Cwd, ForegroundCwd: u.ForegroundCwd, Session: u.Session}
		if herdrtranscript.IsPiAgent(u.Agent) && u.Session != "" {
			if named, ok := n.namedPi[id]; ok && named == u.Session {
				pp.Session, pp.AlmaNamed = "", named
			}
		}
		panes = append(panes, pp)
	}
	for id := range n.namedPi {
		in := false
		for _, p := range panes {
			if p.PaneID == id && herdrtranscript.IsPiAgent(p.Agent) {
				in = true
				break
			}
		}
		if !in {
			delete(n.namedPi, id)
			delete(n.piSeq, id)
		}
	}
	for _, f := range n.o.Pi(panes, n.o.Now()) {
		if named, ok := n.namedPi[f.PaneID]; ok && named == f.SessionID {
			continue
		}
		n.namedPi[f.PaneID] = f.SessionID
		seen, ok := 0.0, false
		if n.o.PiSeenAt != nil {
			seen, ok = n.o.PiSeenAt(f.PaneID)
		}
		if !ok {
			seen = n.o.Now()
		}
		seq := herdrtranscript.PiReportSeq(seen, n.piSeq[f.PaneID])
		n.piSeq[f.PaneID] = seq
		n.report(herdrtranscript.PiSessionReport(f.PaneID, f.SessionID, seq, f.Agent), "pi")
	}
}
