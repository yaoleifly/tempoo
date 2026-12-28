package herdr

// Moving the old herdr's chats into Herdr Core (migrate.ts). A program
// can't change which server holds its terminal, so each agent quits where
// it is and its session opens again in a Herdr Core tab, as a restart
// does; a plain shell moves as a new shell in the same folder. The old tab
// closes once the new one runs, and a move that fails opens the agent
// again where it was.
//
// What can't move without losing something stays in the old herdr: an
// agent at work or waiting on the user, one still running background work,
// a shell running a program, and agents that can't open a session again.

import (
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// MovePane is one old pane as it would move. The string fields that are
// null in Node are "" here.
type MovePane struct {
	PaneID, TabID, WorkspaceID string
	// TabLabel is the name its Herdr Core tab takes: the old tab's, when it
	// was given one; a split's panes each get a tab, "pair", "pair 2".
	TabLabel string
	// Title is what the clients call the chat.
	Title                       string
	Agent, Status, Session, Cwd string
	Sleeping                    bool
	// Split: another pane shares its tab.
	Split bool
}

// JS is the pane as migrate.ts has it.
func (p MovePane) JS() *jsonx.Object {
	return obj("pane_id", p.PaneID, "tab_id", p.TabID, "workspace_id", p.WorkspaceID, "tab_label", p.TabLabel, "title", p.Title,
		"agent", nullable(p.Agent), "status", nullable(p.Status), "session", nullable(p.Session), "cwd", nullable(p.Cwd),
		"sleeping", p.Sleeping, "split", p.Split)
}

// MoveWorkspace is one old workspace and the panes in it, in herdr's order.
type MoveWorkspace struct {
	WorkspaceID, Label string
	Panes              []MovePane
}

// JS is the workspace as migrate.ts has it.
func (w MoveWorkspace) JS() *jsonx.Object {
	panes := make([]any, len(w.Panes))
	for i, p := range w.Panes {
		panes[i] = p.JS()
	}
	return obj("workspace_id", w.WorkspaceID, "label", w.Label, "panes", panes)
}

// PlanJS is a plan as migrate.ts has it.
func PlanJS(plan []MoveWorkspace) []any {
	out := make([]any, len(plan))
	for i, w := range plan {
		out[i] = w.JS()
	}
	return out
}

// MigrateSkipped is a pane that stayed where it was: Reason is busy,
// running, unsupported, account or failed.
type MigrateSkipped struct{ PaneID, Title, Reason, Message string }

// JS is the skip as migrate.ts has it.
func (s MigrateSkipped) JS() *jsonx.Object {
	o := obj("pane_id", s.PaneID, "title", s.Title, "reason", s.Reason)
	if s.Message != "" {
		o.Set("message", s.Message)
	}
	return o
}

// MigrateMoved is a pane that moved: the old ids and the new ones, for pins
// and open views ("" ToTab for null).
type MigrateMoved struct{ FromPane, FromTab, FromWorkspace, ToPane, ToTab, ToWorkspace string }

// JS is the move as migrate.ts has it.
func (m MigrateMoved) JS() *jsonx.Object {
	return obj("from_pane", m.FromPane, "from_tab", m.FromTab, "from_workspace", m.FromWorkspace, "to_pane", m.ToPane, "to_tab", nullable(m.ToTab), "to_workspace", m.ToWorkspace)
}

// MigrateState is where a migration stands; the clients show it. Current
// is the chat being moved now, FinishedAt 0 until it is done, Error why the
// move stopped before it began ("" for none).
type MigrateState struct {
	Running            bool
	Total, Done, Moved int
	Current            string
	Skipped            []MigrateSkipped
	FinishedAt         float64
	Error              string
	// failed: the service's catch spread the state and added error, then
	// finished_at, after the keys it had (index.ts migrateToCore).
	failed bool
}

// JS is the state in migrate.ts's key order: current and finished_at are
// set after skipped.
func (s MigrateState) JS() *jsonx.Object {
	skipped := make([]any, len(s.Skipped))
	for i, k := range s.Skipped {
		skipped[i] = k.JS()
	}
	o := obj("running", s.Running, "total", float64(s.Total), "done", float64(s.Done), "moved", float64(s.Moved), "skipped", skipped)
	if s.Current != "" {
		o.Set("current", s.Current)
	}
	if s.failed {
		o.Set("error", s.Error)
		o.Set("finished_at", s.FinishedAt)
		return o
	}
	if s.FinishedAt != 0 {
		o.Set("finished_at", s.FinishedAt)
	}
	if s.Error != "" {
		o.Set("error", s.Error)
	}
	return o
}

func strVal(o *jsonx.Object, k string) string {
	if o == nil {
		return ""
	}
	s, _ := o.Val(k).(string)
	return s
}

func objsIn(v any) []*jsonx.Object {
	var out []*jsonx.Object
	for _, x := range asAnyList(v) {
		if o := objOf(x); o != nil {
			out = append(out, o)
		}
	}
	return out
}

func firstOf(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// MigrationPlan is migrationPlan: the old herdr's panes, as they would move.
func MigrationPlan(snapshot any) []MoveWorkspace { return MigrationPlanOf(snapshot, false, nil) }

// MigrationPlanOf is migrationPlan with its options: with core, Herdr
// Core's panes instead, for the move back into the herdr TUI; only (when
// not nil) keeps the panes picked (Discord: xy).
func MigrationPlanOf(snapshot any, core bool, only map[string]bool) []MoveWorkspace {
	var panes []*jsonx.Object
	for _, p := range objsIn(ccGet(snapshot, "panes")) {
		if id := strVal(p, "pane_id"); id != "" && isCoreID(id) == core && (only == nil || only[id]) {
			panes = append(panes, p)
		}
	}
	allTabs := objsIn(ccGet(snapshot, "tabs"))
	tabs := map[string]*jsonx.Object{}
	for _, t := range allTabs {
		tabs[strVal(t, "tab_id")] = t
	}
	perTab := map[string]int{}
	for _, p := range panes {
		perTab[strVal(p, "tab_id")]++
	}
	seenInTab := map[string]int{}
	// The old herdr names an unnamed tab by its number; Herdr Core names its own.
	given := func(t *jsonx.Object) string {
		label := jsonx.TrimJS(strVal(t, "label"))
		number := ""
		if t != nil && t.Val("number") != nil {
			number = jsonx.ToString(t.Val("number"))
		}
		if label != "" && label != number {
			return label
		}
		return ""
	}
	out := []MoveWorkspace{}
	for _, ws := range objsIn(ccGet(snapshot, "workspaces")) {
		wsID := strVal(ws, "workspace_id")
		if wsID == "" || isCoreID(wsID) != core {
			continue
		}
		// Tabs in their order in the workspace, panes in theirs.
		order := map[string]int{}
		n := 0
		for _, t := range allTabs {
			if strVal(t, "workspace_id") == wsID {
				if _, ok := order[strVal(t, "tab_id")]; !ok {
					order[strVal(t, "tab_id")] = n
				}
				n++
			}
		}
		at := func(p *jsonx.Object) int {
			if i, ok := order[strVal(p, "tab_id")]; ok {
				return i
			}
			return -1
		}
		var mine []*jsonx.Object
		for _, p := range panes {
			if strVal(p, "workspace_id") == wsID {
				mine = append(mine, p)
			}
		}
		sort.SliceStable(mine, func(i, j int) bool { return at(mine[i]) < at(mine[j]) })
		if len(mine) == 0 {
			continue
		}
		w := MoveWorkspace{WorkspaceID: wsID, Label: strVal(ws, "label")}
		for _, p := range mine {
			tabID := strVal(p, "tab_id")
			seenInTab[tabID]++
			nth := seenInTab[tabID]
			label := given(tabs[tabID])
			tabLabel := label
			if label != "" && nth > 1 {
				cut, _ := utf16Prefix(label, 56)
				tabLabel = cut + " " + jsonx.FormatNumber(float64(nth))
			}
			w.Panes = append(w.Panes, MovePane{
				PaneID:      strVal(p, "pane_id"),
				TabID:       tabID,
				WorkspaceID: wsID,
				TabLabel:    tabLabel,
				Title:       firstOf(strVal(p, "turn_title"), strVal(p, "terminal_title_stripped"), strVal(tabs[tabID], "label"), strVal(p, "pane_id")),
				Agent:       strVal(p, "agent"),
				Status:      strVal(p, "agent_status"),
				Session:     strVal(objOf(p.Val("agent_session")), "value"),
				Cwd:         firstOf(strVal(p, "foreground_cwd"), strVal(p, "cwd")),
				Sleeping:    jsonx.Truthy(p.Val("sleeping")),
				Split:       perTab[tabID] > 1,
			})
		}
		out = append(out, w)
	}
	// The old herdr opens a workspace of its own once its last one closes:
	// one bare shell, nothing to move.
	if !core && only == nil && len(out) == 1 && len(out[0].Panes) == 1 {
		p := out[0].Panes[0]
		own := 0
		for _, t := range allTabs {
			if strVal(t, "workspace_id") == out[0].WorkspaceID {
				own++
			}
		}
		if p.Agent == "" && !p.Sleeping && p.TabLabel == "" && own <= 1 {
			return []MoveWorkspace{}
		}
	}
	return out
}

// BackPlan is what moves out of Herdr Core into the herdr TUI: the panes
// in only, or with nil every one that can go. Terminals of the other
// computers Herdr Core reaches stay there, and so does, asked for all of
// them, a chat on a further account (see movePane).
func BackPlan(snapshot any, only map[string]bool) []MoveWorkspace {
	goes := map[string]bool{}
	for _, p := range objsIn(ccGet(snapshot, "panes")) {
		if id := strVal(p, "pane_id"); ownCorePane(id) && (only[id] || only == nil && p.Val("account") == nil) {
			goes[id] = true
		}
	}
	return MigrationPlanOf(snapshot, true, goes)
}

// BackCount is how many chats BackPlan would move with no choice made.
func BackCount(snapshot any) int {
	n := 0
	for _, p := range objsIn(ccGet(snapshot, "panes")) {
		if ownCorePane(strVal(p, "pane_id")) && p.Val("account") == nil {
			n++
		}
	}
	return n
}

// ownCorePane: a Herdr Core terminal on this computer.
func ownCorePane(id string) bool { return isCoreID(id) && MachineOf(fromCoreID(id)) == "" }

// LegacyCount is legacyCount: how many chats the old herdr holds.
func LegacyCount(snapshot any) int {
	n := 0
	for _, w := range MigrationPlan(snapshot) {
		n += len(w.Panes)
	}
	return n
}

// SettledPlan is settledPlan: the plan's chats that have settled, to move
// without asking again: none at work, none open in a view, none used or
// written to for quietMS. lastActive is 0 for none; a chat in gaveUp once
// couldn't move and isn't tried again by itself.
func SettledPlan(plan []MoveWorkspace, now, quietMS float64, lastActive func(paneID string) float64, inUse func(paneID string) bool, gaveUp map[string]bool) []MoveWorkspace {
	out := []MoveWorkspace{}
	for _, w := range plan {
		var panes []MovePane
		for _, p := range w.Panes {
			if !gaveUp[p.PaneID] && p.Status != "working" && p.Status != "blocked" && !inUse(p.PaneID) && now-lastActive(p.PaneID) >= quietMS {
				panes = append(panes, p)
			}
		}
		if len(panes) > 0 {
			w.Panes = panes
			out = append(out, w)
		}
	}
	return out
}

// MigrateDeps is migrate.ts MigrateDeps over AgentDeps.
type MigrateDeps struct {
	AgentDeps
	// Log is deps.log (nil: none); RandHex is the started agent's name's
	// random part (nil: crypto); Now is Date.now (nil: the clock).
	Log     func(msg string)
	RandHex func() string
	Now     func() float64
	// Snapshot is the merged snapshot as the hub has it now; Kick asks for
	// a fresh one.
	Snapshot func() any
	Kick     func()
	// Asleep is what reopens a pane Alma put to sleep (false for none);
	// ForgetAsleep drops it.
	Asleep       func(paneID string) (PaneLaunch, bool)
	ForgetAsleep func(paneID string)
	// Background is what the agent in a pane still runs in the background,
	// which a quit would end.
	Background func(paneID string) ([]string, error)
	// Holding keeps the sweeps off a pane while it moves.
	Holding  func(paneID string, on bool)
	Moved    func(m MigrateMoved)
	Progress func(state MigrateState)
}

const migrateCallTimeout = 10 * time.Second

func (d MigrateDeps) log(msg string) {
	if d.Log != nil {
		d.Log(msg)
	}
}

func (d MigrateDeps) randHex() string {
	if d.RandHex != nil {
		return d.RandHex()
	}
	return (&SleepCalls{}).randHex()
}

func (d MigrateDeps) panes() []*jsonx.Object {
	if d.Snapshot == nil {
		return nil
	}
	return objsIn(ccGet(d.Snapshot(), "panes"))
}

func (d MigrateDeps) livePane(id string) *jsonx.Object {
	for _, p := range d.panes() {
		if jsSame(p.Val("pane_id"), id) {
			return p
		}
	}
	return nil
}

func (d MigrateDeps) kick() {
	if d.Kick != nil {
		d.Kick()
	}
}

func (d MigrateDeps) pause(ms int) {
	if d.Pause != nil {
		d.Pause(ms)
	}
}

func (d MigrateDeps) holding(paneID string, on bool) {
	if d.Holding != nil {
		d.Holding(paneID, on)
	}
}

// firstPane is a new workspace's or tab's pane.
func firstPane(v any) string {
	p := routeField(v, "root_pane", "pane_id")
	if p == nil {
		p = routeField(v, "pane", "pane_id")
	}
	s, _ := p.(string)
	return s
}

// tabOf is the tab a new pane landed in, once the snapshot has it. Until
// Herdr Core's layout holds the terminal, the snapshot gives it a stand-in
// tab (hc:new-) that nothing can rename or pin.
func (d MigrateDeps) tabOf(pane string) string {
	seen := ""
	for i := 0; i < 30; i++ {
		if found := d.livePane(pane); found != nil {
			tab := strVal(found, "tab_id")
			if !strings.HasPrefix(tab, CorePrefix+"new-") {
				return tab
			}
			seen = tab
		}
		d.kick()
		d.pause(200)
	}
	return seen
}

// nameTab names the tab, again a few times while Herdr Core's layout
// catches up.
func (d MigrateDeps) nameTab(tab, label string) {
	cut, _ := utf16Prefix(label, 60)
	for i := 0; i < 5; i++ {
		if _, err := d.Call("tab.rename", obj("tab_id", tab, "label", cut), migrateCallTimeout); err == nil {
			return
		}
		d.kick()
		d.pause(300)
	}
}

// idleShell: a shell with nothing running in front of it.
func (d MigrateDeps) idleShell(pane string) bool {
	got, err := d.Call("pane.process_info", obj("pane_id", pane), 5*time.Second)
	if err != nil {
		return false
	}
	info := objOf(routeField(got, "process_info"))
	if info == nil {
		return false
	}
	group := info.Val("foreground_process_group_id")
	return !jsonx.Truthy(group) || jsSame(group, info.Val("shell_pid"))
}

// Migrate is migrate: moves the plan's panes into Herdr Core, one at a
// time. Each workspace opens once in Herdr Core, under its name, when its
// first pane moves.
func Migrate(d MigrateDeps, plan []MoveWorkspace) MigrateState { return MigrateTo(d, plan, "hc") }

// MigrateTo is migrate with its `to`: "hc" moves into Herdr Core, "herdr"
// back into the herdr TUI, the same way.
func MigrateTo(d MigrateDeps, plan []MoveWorkspace, to string) MigrateState {
	intoCore := to == "hc"
	where := "herdr"
	if intoCore {
		where = "Herdr Core"
	}
	state := MigrateState{Running: true, Skipped: []MigrateSkipped{}}
	for _, w := range plan {
		state.Total += len(w.Panes)
	}
	report := func() {
		if d.Progress != nil {
			s := state
			s.Skipped = append([]MigrateSkipped{}, state.Skipped...)
			d.Progress(s)
		}
	}
	skip := func(p MovePane, reason, message string) {
		state.Skipped = append(state.Skipped, MigrateSkipped{PaneID: p.PaneID, Title: p.Title, Reason: reason, Message: message})
		tail := ""
		if message != "" {
			tail = ": " + message
		}
		d.log("migrate " + p.PaneID + ": stays (" + reason + tail + ")")
	}
	params := func(cwd string, kv ...any) *jsonx.Object {
		o := obj(kv[:2]...)
		if cwd != "" {
			o.Set("cwd", cwd)
		}
		for i := 2; i+1 < len(kv); i += 2 {
			o.Set(kv[i].(string), kv[i+1])
		}
		return o
	}
	report()

	for _, ws := range plan {
		target := ""
		// The shell a new workspace opens with, until a pane takes it.
		spare := ""
		movedHere := 0
		// Panes of this workspace that moved or closed meanwhile.
		handled := map[string]bool{}

		place := func(cwd string) (string, error) {
			if spare != "" {
				p := spare
				spare = ""
				return p, nil
			}
			name := ws.Label
			if name == "" && cwd != "" {
				name = cwd[strings.LastIndex(cwd, "/")+1:]
			}
			if name == "" {
				name = "workspace"
			}
			if target == "" {
				// Moved before: its chats join the workspace that move made.
				// Of several by that name, the one holding the most tabs.
				var snap any
				if d.Snapshot != nil {
					snap = d.Snapshot()
				}
				tabs := objsIn(ccGet(snap, "tabs"))
				size := func(id string) int {
					n := 0
					for _, t := range tabs {
						if jsSame(t.Val("workspace_id"), id) {
							n++
						}
					}
					return n
				}
				best := -1
				for _, w := range objsIn(ccGet(snap, "workspaces")) {
					id := strVal(w, "workspace_id")
					if isCoreID(id) != intoCore || !jsSame(w.Val("label"), name) {
						continue
					}
					if n := size(id); n > best {
						target, best = id, n
					}
				}
			}
			if target == "" {
				made, err := d.Call("workspace.create", params(cwd, "label", name, "focus", false, "backend", to), migrateCallTimeout)
				if err != nil {
					return "", err
				}
				target = strVal(objOf(routeField(made, "workspace")), "workspace_id")
				root := firstPane(made)
				if target == "" || root == "" {
					return "", &RPCError{Code: "open_failed", Message: where + " opened no workspace"}
				}
				return root, nil
			}
			made, err := d.Call("tab.create", params(cwd, "workspace_id", target, "focus", false), migrateCallTimeout)
			if err != nil {
				return "", err
			}
			pane := firstPane(made)
			if pane == "" {
				return "", &RPCError{Code: "open_failed", Message: where + " opened no tab"}
			}
			return pane, nil
		}

		movePane := func(p MovePane) error {
			var launch *PaneLaunch
			quitHere := false
			// The herdr TUI starts an agent with no environment of its own, so
			// a session in a further account's folder would not be found there.
			// Asked before the agent quits.
			if live := d.livePane(p.PaneID); !intoCore && live != nil && live.Val("account") != nil {
				skip(p, "account", "")
				return nil
			}
			if p.Sleeping {
				l, ok := PaneLaunch{}, false
				if d.Asleep != nil {
					l, ok = d.Asleep(p.PaneID)
				}
				if !ok {
					skip(p, "unsupported", "")
					return nil
				}
				launch = &l
			} else if p.Agent != "" {
				if p.Status == "working" || p.Status == "blocked" {
					skip(p, "busy", "")
					return nil
				}
				// omp's session goes out as pi's; omp opens it.
				if !isResumable(p.Agent) || p.Session == "" {
					skip(p, "unsupported", "")
					return nil
				}
				var left []string
				if d.Background != nil {
					var err error
					if left, err = d.Background(p.PaneID); err != nil {
						return err
					}
				}
				if len(left) > 0 {
					msg, _ := utf16Prefix(strings.Join(left, "; "), 200)
					skip(p, "busy", msg)
					return nil
				}
			} else if !d.idleShell(p.PaneID) {
				skip(p, "running", "")
				return nil
			}

			if p.Agent != "" && !p.Sleeping {
				l, err := SleepAgent(d.AgentDeps, p.PaneID, nil)
				if err != nil {
					reason := "failed"
					var re *RPCError
					if errors.As(err, &re) && re.Code == "unsupported_agent" {
						reason = "unsupported"
					}
					skip(p, reason, err.Error())
					return nil
				}
				launch, quitHere = &l, true
			}

			pane := ""
			err := func() error {
				cwd := p.Cwd
				if launch != nil && launch.Cwd != "" {
					cwd = launch.Cwd
				}
				got, err := place(cwd)
				if err != nil {
					return err
				}
				pane = got
				if launch != nil {
					_, err = StartSession(d.Call, d.pause, d.randHex, pane, *launch)
				}
				return err
			}()
			if err != nil {
				// Opened again where it was: a failed move loses nothing.
				if pane != "" {
					spare = pane
				}
				if launch != nil && quitHere {
					if _, e := StartSession(d.Call, d.pause, d.randHex, p.PaneID, *launch); e != nil {
						d.log("migrate " + p.PaneID + ": reopening here failed: " + e.Error())
					}
				}
				skip(p, "failed", err.Error())
				return nil
			}

			tab := d.tabOf(pane)
			if tab != "" && p.TabLabel != "" {
				d.nameTab(tab, p.TabLabel)
			}
			if d.Moved != nil {
				d.Moved(MigrateMoved{FromPane: p.PaneID, FromTab: p.TabID, FromWorkspace: p.WorkspaceID, ToPane: pane, ToTab: tab, ToWorkspace: target})
			}
			if p.Sleeping && d.ForgetAsleep != nil {
				d.ForgetAsleep(p.PaneID)
			}
			// The old tab goes with its last pane; a split's other panes keep it.
			others := 0
			for _, x := range d.panes() {
				if jsSame(x.Val("tab_id"), p.TabID) && !jsSame(x.Val("pane_id"), p.PaneID) {
					others++
				}
			}
			var cerr error
			if others > 0 {
				_, cerr = d.Call("pane.close", obj("pane_id", p.PaneID), migrateCallTimeout)
			} else {
				_, cerr = d.Call("tab.close", obj("tab_id", p.TabID), migrateCallTimeout)
			}
			if cerr != nil {
				d.log("migrate " + p.PaneID + ": closing the old one failed: " + cerr.Error())
			}
			state.Moved++
			movedHere++
			handled[p.PaneID] = true
			d.log("migrate " + p.PaneID + " → " + pane)
			return nil
		}

		for _, planned := range ws.Panes {
			// As it is now: the plan was made before the panes ahead of it moved.
			live := d.livePane(planned.PaneID)
			if live == nil {
				// Closed in the meantime.
				state.Done++
				handled[planned.PaneID] = true
				continue
			}
			p := planned
			p.Agent = strVal(live, "agent")
			p.Status = strVal(live, "agent_status")
			p.Session = strVal(objOf(live.Val("agent_session")), "value")
			p.Sleeping = jsonx.Truthy(live.Val("sleeping"))
			state.Current = p.Title
			report()
			d.holding(p.PaneID, true)
			func() {
				defer func() {
					d.holding(p.PaneID, false)
					state.Done++
					d.kick()
					report()
				}()
				if err := movePane(p); err != nil {
					skip(p, "failed", err.Error())
				}
			}()
		}

		// A workspace opened for panes that then failed: its shell is closed.
		if spare != "" && target != "" {
			tab := d.tabOf(spare)
			if movedHere > 0 {
				_, _ = d.Call("tab.close", obj("tab_id", nullable(tab)), migrateCallTimeout)
			} else {
				_, _ = d.Call("workspace.close", obj("workspace_id", target), migrateCallTimeout)
			}
		}
		// Every pane moved: the old workspace goes too. Asked by the
		// workspace as it is now, not the plan: a plan of the settled chats
		// only leaves others in it.
		stays := false
		for _, x := range d.panes() {
			if jsSame(x.Val("workspace_id"), ws.WorkspaceID) && !handled[strVal(x, "pane_id")] {
				stays = true
				break
			}
		}
		if movedHere > 0 && !stays {
			_, _ = d.Call("workspace.close", obj("workspace_id", ws.WorkspaceID), migrateCallTimeout)
		}
	}

	state.Running = false
	state.Current = ""
	if d.Now != nil {
		state.FinishedAt = d.Now()
	} else {
		state.FinishedAt = sleepNowMS()
	}
	report()
	return state
}
