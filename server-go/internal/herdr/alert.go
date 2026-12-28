package herdr

// What HerdrService does when an agent's status changes (index.ts
// statusChanged, alert, checkpointAt, followedChanged) and the yes/no
// question a phone notification can answer (prompt.ts permissionPrompt).
// The service's parts are given as hooks, as TurnNamer's are: the tab's
// and Live Activity's turn names, the worktree checkpoint, the followed
// task, the phone alert gate, the mutes and the push itself.

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// permissionScreenMax is SCREEN_MAX, in bytes: the whole push must stay
// under APNs' 4 KiB.
const permissionScreenMax = 1_500

var (
	permissionOptionRe = lazyre.New(`^(?:❯` + jsS + `*)?(\d+)\.` + jsS + `+(` + jsDot + `*)$`)
	permissionYesRe    = lazyre.New(`^Yes\b`)
	permissionNoRe     = lazyre.New(`^No\b`)
)

// PermissionPrompt is HerdrPermissionPrompt: a yes/no question on an
// agent's screen, and the bottom of the screen it was read from.
type PermissionPrompt struct{ Question, Screen string }

// JS is the prompt as permissionPrompt returns it.
func (p *PermissionPrompt) JS() any {
	if p == nil {
		return nil
	}
	return obj("question", p.Question, "screen", p.Screen)
}

// ParsePermissionPrompt is permissionPrompt: Claude Code's "Do you want to
// proceed? ❯ 1. Yes … 3. No" on a screen, or nil. The phone does the real
// parsing; this only decides whether the push gets Allow/Deny buttons.
func ParsePermissionPrompt(screen string) *PermissionPrompt {
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRightFunc(l, jsonx.IsJSSpace)
	}
	for len(lines) > 0 && jsonx.TrimJS(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	rows := make([]string, len(lines))
	for i, l := range lines {
		rows[i] = inner(l)
	}
	yes := -1
	for i, r := range rows {
		if m := permissionOptionRe.FindStringSubmatch(r); m != nil && m[1] == "1" && permissionYesRe.MatchString(m[2]) {
			yes = i
			break
		}
	}
	no := -1
	if yes > 0 {
		for i := yes + 1; i < len(rows); i++ {
			m := permissionOptionRe.FindStringSubmatch(rows[i])
			if m == nil {
				break
			}
			if permissionNoRe.MatchString(m[2]) {
				no = i
			}
		}
	}
	if yes > 0 && no >= 0 {
		question := rows[yes-1]
		if question == "" {
			return nil
		}
		// As much above the question as fits; the question itself must.
		fits := func(from int) bool { return len(strings.Join(lines[from:], "\n")) <= permissionScreenMax }
		from := max(0, yes-20)
		for from < yes-1 && !fits(from) {
			from++
		}
		if !fits(from) {
			return nil
		}
		return &PermissionPrompt{Question: question, Screen: strings.Join(lines[from:], "\n")}
	}
	h := OmpApprovalRow(lines)
	p := parsePrompt(strings.Join(lines, "\n"))
	if p == nil || p.question == nil || *p.question == "" {
		return nil
	}
	if h < 0 {
		return numberedPrompt(lines, p)
	}
	end := min(len(lines), h+2)
	fits := func(k int) bool { return len(strings.Join(lines[k:end], "\n")) <= permissionScreenMax }
	from := max(0, h-20)
	for from < h && !fits(from) {
		from++
	}
	if !fits(from) {
		return nil
	}
	slice := strings.Join(lines[from:end], "\n")
	sp := parsePrompt(slice)
	if sp == nil || sp.question == nil || *sp.question != *p.question {
		return nil
	}
	return &PermissionPrompt{Question: *p.question, Screen: slice}
}

// AgentAlert is HerdrAgentAlert, a push for an agent that needs the user:
// Actions is "blocked" on a yes/no question (with the Screen it was read
// from), "done" for a reply to a finished agent, or "".
type AgentAlert struct {
	PaneID, Title, Body string
	Actions, Screen     string
	// MeshCore and MeshKey name a herdr-core terminal across the computers
	// of an hc mesh (MeshOf); "" for none. MeshOwn: it lives here.
	MeshCore, MeshKey string
	MeshOwn           bool
}

// JS is the alert as onAgentNeedsYou receives it.
func (a AgentAlert) JS() *jsonx.Object {
	o := obj("paneId", a.PaneID, "title", a.Title, "body", a.Body)
	if a.Actions != "" {
		o.Set("actions", a.Actions)
	}
	if a.Actions == "blocked" {
		o.Set("screen", a.Screen)
	}
	return o
}

// AgentStatusOptions are the service's parts AgentStatus works with. A nil
// hook does nothing (or answers false, "", nil).
type AgentStatusOptions struct {
	// Watched is watches.get: whether a task follows the pane's chat.
	Watched func(paneID string) bool
	// OnFollowedChange is options.onFollowedChange (nil: none).
	OnFollowedChange func()
	// NameTurnForActivity and NamePaneTurn are TurnNamer's.
	NameTurnForActivity func(paneID string, delayMS float64)
	NamePaneTurn        func(paneID string, delayMS float64)
	// FollowTask is followTask.
	FollowTask func(change *jsonx.Object)
	// PhoneAlerts is the phone alert gate (phone-alert-gate.ts).
	PhoneAlerts *PhoneAlertGate
	// PhoneSeen is phoneSeen: a phone has connected.
	PhoneSeen func() bool
	// OnAgentNeedsYou is options.onAgentNeedsYou (nil: no pushes).
	OnAgentNeedsYou func(AgentAlert)
	// Muted is mutes.has(workspace, tab).
	Muted func(workspaceID, tabID string) bool
	// IsSnoozed reports whether paneID is currently snoozed (suppressing alerts).
	IsSnoozed func(paneID string) bool
	// ObserveUsageLimitScreen inspects screen text when a pane blocks so an
	// auto-snoozed usage limit suppresses the phone alert immediately.
	ObserveUsageLimitScreen func(paneID, screen string) bool

	// TurnTitle is turnTitle: the latest turn's name, "" for none.
	TurnTitle func(paneID string) string
	// Snapshot is hub.currentSnapshot().
	Snapshot func() any
	// PaneSession is paneSession: the pane in the current snapshot, or nil.
	PaneSession func(paneID string) *jsonx.Object
	// AgyTurn is agyTurnOf for the pane, with the session it goes by
	// (agy.get(id)?.id ?? pane.agent_session?.value).
	AgyTurn func(paneID string, pane *jsonx.Object) AgyTurnState
	// ReadScreen is pane.read of the visible text, in 2 s.
	ReadScreen func(paneID string) (string, error)

	// Remote is remoteAddress: whether the pane is on another computer.
	Remote func(paneID string) bool
	// Mesh is the pane's core and key across an hc mesh (MeshOf); ok
	// false for none.
	Mesh func(paneID string) (core, key string, own, ok bool)
	// Checkpoints is the worktrees' checkpoints (nil: none).
	Checkpoints *Checkpoints

	// Now is Date.now (nil: the clock); After is setTimeout (nil:
	// time.AfterFunc); Warn is console.warn (nil: log.Printf).
	Now   func() float64
	After func(ms float64, f func())
	Warn  func(format string, args ...any)
}

// AgentStatus is HerdrService's handling of agents' status changes.
type AgentStatus struct {
	o AgentStatusOptions

	mu            sync.Mutex
	followedTimer bool
}

// NewAgentStatus is the handling, with o.
func NewAgentStatus(o AgentStatusOptions) *AgentStatus { return &AgentStatus{o: o} }

func (a *AgentStatus) now() float64 {
	if a.o.Now != nil {
		return a.o.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (a *AgentStatus) after(ms float64, f func()) {
	if a.o.After != nil {
		a.o.After(ms, f)
		return
	}
	time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), f)
}

func (a *AgentStatus) warn(format string, args ...any) {
	if a.o.Warn != nil {
		a.o.Warn(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (a *AgentStatus) watched(paneID string) bool { return a.o.Watched != nil && a.o.Watched(paneID) }

// FollowedChanged is followedChanged: a chat flips through states as it
// answers, so one broadcast for a burst, a second after the first.
func (a *AgentStatus) FollowedChanged() {
	if a.o.OnFollowedChange == nil {
		return
	}
	a.mu.Lock()
	if a.followedTimer {
		a.mu.Unlock()
		return
	}
	a.followedTimer = true
	a.mu.Unlock()
	a.after(1_000, func() {
		a.mu.Lock()
		a.followedTimer = false
		a.mu.Unlock()
		a.o.OnFollowedChange()
	})
}

// Changed is statusChanged, for each status change the hub reports.
func (a *AgentStatus) Changed(change *jsonx.Object) {
	id, from, to := strVal(change, "pane_id"), strVal(change, "from"), strVal(change, "to")
	if from != to && a.watched(id) {
		a.FollowedChanged()
	}
	// A new turn (or one stopped on the user) renames the pane on the Live
	// Activity. Starting work, give the agent a moment to write the user's
	// message down.
	if a.o.NameTurnForActivity != nil {
		if to == "working" {
			a.o.NameTurnForActivity(id, 1_500)
		} else if to == "blocked" {
			a.o.NameTurnForActivity(id, 0)
		}
	}
	// The list's line follows the turn: named as it starts, again once it
	// ends.
	if a.o.NamePaneTurn != nil {
		delay := 0.0
		if to == "working" {
			delay = 1_500
		}
		a.o.NamePaneTurn(id, delay)
	}
	a.CheckpointAt(change)
	if a.o.FollowTask != nil {
		a.o.FollowTask(change)
	}
	pushable := a.o.PhoneAlerts != nil && a.o.PhoneAlerts.Allow(change, a.now())
	if a.o.PhoneSeen == nil || !a.o.PhoneSeen() || a.o.OnAgentNeedsYou == nil {
		return
	}
	if !pushable {
		return
	}
	if a.o.Muted != nil && a.o.Muted(strVal(change, "workspace_id"), strVal(change, "tab_id")) {
		return
	}
	if a.o.IsSnoozed != nil && a.o.IsSnoozed(id) {
		return
	}
	send := a.o.OnAgentNeedsYou
	// Every computer of an hc mesh sees this terminal: the phone takes it
	// from the one it lives on, as one notification (X: @Orz_C).
	if a.o.Mesh != nil {
		if core, key, own, ok := a.o.Mesh(id); ok {
			next := send
			send = func(al AgentAlert) {
				al.MeshCore, al.MeshKey, al.MeshOwn = core, key, own
				next(al)
			}
		}
	}
	go a.Alert(change, send)
}

// CheckpointAt is checkpointAt: a local chat's worktree is snapshotted as
// a turn starts and as it ends, so its code can be rewound to where it
// stood before any message.
func (a *AgentStatus) CheckpointAt(change *jsonx.Object) {
	if a.o.Checkpoints == nil || !CheckpointTurnEdge(strVal(change, "from"), strVal(change, "to")) {
		return
	}
	id := strVal(change, "pane_id")
	if a.o.Remote != nil && a.o.Remote(id) {
		return
	}
	var p *jsonx.Object
	if a.o.PaneSession != nil {
		p = a.o.PaneSession(id)
	}
	if p == nil {
		return
	}
	cwd := p.Val("foreground_cwd")
	if !jsonx.Truthy(cwd) {
		cwd = p.Val("cwd")
	}
	dir, _ := cwd.(string)
	if dir == "" || !jsonx.Truthy(p.Val("agent")) {
		return
	}
	go func() {
		if _, err := a.o.Checkpoints.Snapshot(context.Background(), dir); err != nil {
			a.warn("[herdr] checkpoint of %s failed: %v", dir, err)
		}
	}()
}

func alertFactsOf(change *jsonx.Object) AlertFacts {
	return AlertFacts{PaneID: strVal(change, "pane_id"), TabID: strVal(change, "tab_id"), WorkspaceID: strVal(change, "workspace_id"), Agent: strVal(change, "agent"), Title: strVal(change, "title")}
}

func (a *AgentStatus) snapshot() any {
	if a.o.Snapshot == nil {
		return nil
	}
	return a.o.Snapshot()
}

func (a *AgentStatus) readScreen(id string) (string, error) {
	if a.o.ReadScreen == nil {
		return "", nil
	}
	return a.o.ReadScreen(id)
}

// Alert is alert: the push for an agent that finished or stopped on the
// user, sent with send (nothing for an agy its transcript has at work).
// It blocks on the pane's screen and turn name.
func (a *AgentStatus) Alert(change *jsonx.Object, send func(AgentAlert)) {
	id := strVal(change, "pane_id")
	// The turn is named while the screen is read.
	titleCh := make(chan string, 1)
	go func() {
		t := ""
		if a.o.TurnTitle != nil {
			t = a.o.TurnTitle(id)
		}
		titleCh <- t
	}()
	finished := func() {
		title := <-titleCh
		t, b := AlertText(alertFactsOf(change), a.snapshot(), "Finished", title)
		send(AgentAlert{PaneID: id, Title: t, Body: b, Actions: "done"})
	}
	to := strVal(change, "to")
	if to == "done" {
		finished()
		return
	}
	// An agy its transcript has at work asks nothing (agyTurnOf).
	var pane *jsonx.Object
	if a.o.PaneSession != nil {
		pane = a.o.PaneSession(id)
	}
	if pane != nil && pane.Val("agent") == "agy" && a.o.AgyTurn != nil {
		t := a.o.AgyTurn(id, pane)
		if !t.Asks && t.Busy {
			return
		}
		// Nor does one whose screen ends in its input box (agyBoxOnScreen):
		// its turn is over, so it is told as finished.
		if to == "blocked" && !t.Asks && !t.Pending {
			text, err := a.readScreen(id)
			if err != nil {
				text = ""
			}
			if InputBoxShows(text) {
				finished()
				return
			}
		}
	}
	if a.o.IsSnoozed != nil && a.o.IsSnoozed(id) {
		return
	}
	// A yes/no question can be answered from the lock screen.
	var prompt *PermissionPrompt
	what := ""
	if text, err := a.readScreen(id); err == nil {
		if a.o.ObserveUsageLimitScreen != nil && a.o.ObserveUsageLimitScreen(id, text) {
			return
		}
		prompt = ParsePermissionPrompt(text)
		what = AlertAsk(text)
	}
	title := <-titleCh
	if what == "" {
		what = "Needs your input"
		if prompt != nil {
			what = prompt.Question
		}
	}
	t, b := AlertText(alertFactsOf(change), a.snapshot(), what, title)
	alert := AgentAlert{PaneID: id, Title: t, Body: b}
	if prompt != nil {
		alert.Actions, alert.Screen = "blocked", prompt.Screen
	}
	send(alert)
}

// Muted is mutes.has: whether a workspace or tab has its pushes muted.
func (s *Service) Muted(workspaceID, tabID string) bool {
	m := &s.mutes
	m.mu.Lock()
	defer m.mu.Unlock()
	s.loadMutes()
	return (workspaceID != "" && m.workspaces[workspaceID]) || (tabID != "" && m.tabs[tabID])
}
