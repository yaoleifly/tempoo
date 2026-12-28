package herdr

// The runtime's sleep sweep and agent exits (index.ts: sweepSleep every
// minute, noteAgentExits every five seconds, and the waitsOnAnswer and
// goesOn they ask before an agent is quit): the SleepSweep over the
// runtime's hub, sleep list, follows and panes in use.

import (
	"log"
	"maps"
	"math"
	"path/filepath"
	"runtime"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// newSleepSweep is the service's sweep: agents-seen.json for its own
// herdr only (a session's server has none), spawned-chats.json always.
func (r *Runtime) newSleepSweep() *SleepSweep {
	exitsFile := ""
	if r.o.Session == "" {
		exitsFile = filepath.Join(r.o.DataDir, "agents-seen.json")
	}
	w := &SleepSweep{
		Calls:       r.Calls,
		Exits:       NewAgentExits(exitsFile),
		SpawnedFile: filepath.Join(r.o.DataDir, "spawned-chats.json"),
		Prefs: func() SleepPrefs {
			st := r.Archive.Settings()
			return SleepPrefs{SleepEnabled: st.SleepEnabled, SleepMinutes: st.SleepMinutes, ReapEnabled: st.ReapEnabled, ReapMinutes: st.ReapMinutes}
		},
		Online:     r.Hub.Online,
		MaySweep:   r.maySweep,
		Follow:     r.followState,
		LastActive: r.sweepLastActive,
		UsedWithin: r.usedWithin,
		Viewed:     r.Use.Viewed,
		Closing:    r.Use.Closing,
		Restarting: r.Restarting,
		AtTerminal: func(id string) bool { return r.Use.AtTerminal(id, r.o.Now()) },
		TypedInto:  func(id string) bool { return r.Use.TypedInto(id, r.o.Now()) },
		// Quitting the agent would cancel the question it asked, or end its
		// loop or stall its goal.
		WaitsOnAnswer: r.PaneWaitsOnAnswer,
		GoesOn:        r.GoesOn,
		Rest:          r.restPane,
		Archive: func(id string) error {
			_, err := r.archivePane(id, ArchivedForRoom)
			return err
		},
		Ptys:         PtyUsage,
		AsleepMax:    asleepMax(runtime.GOOS),
		AfterRestart: true,
	}
	if r.CoreSource != nil {
		w.Lost, w.Reopen = r.CoreSource.LostTerminals, r.CoreSource.ReopenTerminal
	}
	return w
}

// sweepLastActive is paneLastActive for the sweep. What is known of a WSL
// chat is the copy of its transcript, which only moves on when somebody
// looks: before the chat counts as idle the copy is brought up to date, so
// one that went on is seen to have (and a question it asked, or its loop,
// is read from what it holds now). A copy just made is as old as this look:
// the wait begins with it.
func (r *Runtime) sweepLastActive(p *jsonx.Object) (float64, bool) {
	at, ok := r.paneLastActive(p)
	id, _ := p.Val("pane_id").(string)
	if r.Router.remoteAddress(id) == "" {
		return at, ok
	}
	st := r.Archive.Settings()
	wait := math.Inf(1)
	if st.SleepEnabled {
		wait = st.SleepMinutes
	}
	if st.ReapEnabled {
		wait = min(wait, st.ReapMinutes)
	}
	if ok && r.o.Now()-at < wait*60_000 {
		return at, true
	}
	r.Transcripts.Prepare(id)
	return r.paneLastActive(p)
}

// usedWithin is whether a pane's chat was used, or its transcript written,
// less than idle ms ago: what sweepLastActive would say, without the look
// at every file its subagents and tools left beside it. A chat in use is
// asked about each minute and has thousands of them (postmortem 680). A WSL
// chat always goes the long way, which brings its copy up to date.
func (r *Runtime) usedWithin(p *jsonx.Object, idle float64) bool {
	id, _ := p.Val("pane_id").(string)
	if r.Router.remoteAddress(id) != "" {
		return false
	}
	at, _, ok := r.paneWritten(id)
	return ok && r.o.Now()-at < idle
}

// machinePs is `ps` on one of hc's machines ("" when it can't be asked).
func (r *Runtime) machinePs(machine string) string {
	if r.CoreSource == nil || r.CoreSource.MachineExec() == nil {
		return ""
	}
	res, err := r.CoreSource.MachineExec()(machine, "ps -axo pid=,ppid=,etime=,command=", 15)
	if err != nil || res.Code != 0 {
		return ""
	}
	return string(res.Stdout)
}

// pruneSleepMS is how often the sleeping list is checked for closed tabs: a
// snapshot comes many times a second.
const pruneSleepMS = 30_000

// pruneSleep is SleepCalls.PruneSleep for a snapshot with panes ids, by the
// one Alma that sweeps, and only for the herdrs that answer: with one of
// them off, none of its panes is in the snapshot and all its chats would be
// forgotten.
func (r *Runtime) pruneSleep(ids map[string]bool) {
	now := r.o.Now()
	if !r.pruneMu.TryLock() {
		return // another snapshot's, still at it
	}
	defer r.pruneMu.Unlock()
	if r.prunedAt != 0 && now-r.prunedAt < pruneSleepMS || !r.maySweep() {
		return
	}
	r.prunedAt = now
	if r.sleepSeen == nil {
		r.sleepSeen = map[string]bool{}
	}
	old, core := r.Hub.Backends()
	here := maps.Clone(ids)
	unseen := r.unseenMachine(ids)
	for _, e := range r.Sleep.List() {
		id, _ := e.Val("pane_id").(string)
		if ids[id] {
			r.sleepSeen[id] = true
		} else if isCoreID(id) && !core || !isCoreID(id) && !old {
			here[id] = true
		} else if unseen(id) {
			here[id] = true
		}
	}
	r.Calls.PruneSleep(here)
}

// unseenMachine is whether a pane is on one of hc's machines none of whose
// panes is in ids: a WSL distro that isn't up. Its chats are not closed,
// they are out of sight.
func (r *Runtime) unseenMachine(ids map[string]bool) func(paneID string) bool {
	shown := map[string]bool{}
	for id := range ids {
		shown[MachineOf(r.Router.remoteAddress(id))] = true
	}
	return func(paneID string) bool {
		m := MachineOf(r.Router.remoteAddress(paneID))
		return m != "" && !shown[m]
	}
}

// keepLost archives a sleeping chat taken off the list whose tab this Alma
// never saw: where sleeping chats are archived for room, that is one the
// archiving lost (Discord: Asty), and nothing else would show it again.
// Called by pruneSleep.
func (r *Runtime) keepLost(e *jsonx.Object) {
	id, _ := e.Val("pane_id").(string)
	agent := resumableAgentOf(e)
	session := sessionKey(e)
	if r.Sweeper.AsleepMax <= 0 || r.sleepSeen[id] || !jsonx.Truthy(e.Val("asleep")) || agent == "" || !isResumable(agent) || session == "" {
		return
	}
	for _, c := range r.Archive.List() {
		if c.Val("agent") == agent && c.Val("session") == session {
			return
		}
	}
	snap := r.snapshot()
	for _, v := range asAnyList(ccGet(snap, "panes")) {
		if p := objOf(v); p != nil && sessionKey(p) == session {
			return
		}
	}
	for _, o := range r.Sleep.List() {
		if sessionKey(o) == session {
			return // asleep in another tab, or in one checked next
		}
	}
	cwd, _ := e.Val("cwd").(string)
	workspace, folder := "", cwd
	if s, ok := parseSnap(snap); ok {
		if w, _ := homeWorkspace(s, jsonx.ToString(e.Val("workspace_id")), cwd); w != nil {
			workspace = w.label
			if w.folder != "" {
				folder = w.folder
			}
		}
	}
	at := any(r.o.Now())
	if v, ok := e.Val("slept_at").(float64); ok && v > 0 {
		at = v
	}
	chat := obj(
		"archived_at", at,
		"reason", ArchivedForRoom,
		"workspace_id", e.Val("workspace_id"),
		"workspace", workspace,
		"folder", nullable(folder),
		"tab", "",
		"title", firstTruthy(e.Val("terminal_title"), ""),
		"agent", agent,
		"session", session,
		"cwd", nullable(cwd),
	)
	if args, ok := e.Get("args"); ok && args != nil {
		chat.Set("args", args)
	}
	chat.Set("last_active_at", at)
	r.Archive.Add(chat)
	log.Printf("[herdr] %s's tab was gone: its sleeping chat is in Archive", id)
	r.ArchiveChanged()
}

// startSleep is the two intervals (ALMA_HERDR_SLEEP=0 turns them off);
// none for a session's server.
func (r *Runtime) startSleep() []func() {
	if r.o.Session != "" || r.o.Getenv("ALMA_HERDR_SLEEP") == "0" {
		return nil
	}
	return []func(){
		r.o.Every(60_000, func() { go r.Sweeper.Sweep() }),
		r.o.Every(5_000, func() { go r.Sweeper.NoteExits() }),
	}
}

// followState is watches.get(pane) as the sweep reads it: when the follow
// began and last moved (nil: not followed).
func (r *Runtime) followState(paneID string) *FollowState {
	w := r.Watches.Get(paneID)
	if w == nil {
		return nil
	}
	f := &FollowState{StartedAt: numOf(w, "startedAt")}
	if !nullish(w, "activeAt") {
		at := jsonx.ToNumber(w.Val("activeAt"))
		f.ActiveAt = &at
	}
	return f
}

// PaneWaitsOnAnswer is waitsOnAnswer: whether the pane's chat ends on a
// question to the person still unanswered (its last 60 items).
func (r *Runtime) PaneWaitsOnAnswer(paneID string) bool {
	r.Transcripts.Prepare(paneID)
	t := r.Transcripts.For(paneID).Reader(r.Images)
	if t == nil {
		return false
	}
	page, err := t.ReadBefore(-1, 60)
	if err != nil {
		return false
	}
	items := make([]any, len(page.Items))
	for i, it := range page.Items {
		items[i] = it.JS()
	}
	return WaitsOnAnswer(items)
}

// restPane rests a sleeping chat's idle shell (corerest.go): herdr-core
// panes on this computer only, the script kept in the shared folder.
func (r *Runtime) restPane(paneID string) (bool, error) {
	if r.CoreSource == nil || !isCoreID(paneID) || r.sharedDir == "" {
		return false, nil
	}
	script, err := EnsureRestScript(r.sharedDir)
	if err != nil {
		return false, err
	}
	return r.CoreSource.Rest(fromCoreID(paneID), script)
}

// wakeShell runs a resting pane's shell again before a wake starts its agent.
func (r *Runtime) wakeShell(paneID string) error {
	if r.CoreSource == nil || !isCoreID(paneID) {
		return nil
	}
	_, err := r.CoreSource.WakeShell(fromCoreID(paneID))
	return err
}

// sleepNoticeText is the line a sleeping chat's shell shows: typed as a
// command that does nothing (`true` with a quoted word, the same in sh,
// bash, zsh and fish), led by a space so a shell that ignores such lines
// keeps it out of its history.
const sleepNoticeText = " true '[Alma] Asleep: this chat sat idle, so Alma quit its agent to free memory. The next message (alma herdr send, run or keys) starts it again in the same session. Settings: alma herdr sleep'"

// sleepNotice types sleepNoticeText into a chat whose agent was just put
// to sleep: without it the pane fell back to a bare shell, and an agent
// watching it took the sleep for a crash and resumed the session by hand
// (Discord: ylorn). CallDirect: typing through Call would wake it again.
// Not on Windows, whose shells have no `true` (a WSL distro's do).
func (r *Runtime) sleepNotice(paneID string) {
	if runtime.GOOS == "windows" && r.Router.remoteAddress(paneID) == "" {
		return
	}
	if _, err := r.Router.CallDirect("pane.send_text", obj("pane_id", paneID, "text", sleepNoticeText), 3*time.Second); err != nil {
		return
	}
	time.Sleep(150 * time.Millisecond)
	_, _ = r.Router.CallDirect("pane.send_keys", obj("pane_id", paneID, "keys", []any{"enter"}), 3*time.Second)
}
