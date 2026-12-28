package herdr

// The runtime's move into Herdr Core (index.ts migrateToCore,
// migrateSettled, announceMigrate, foldSameNamed): the parts of the
// service a Migration works with.

import (
	"math"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// newMigration is the service's move, over the hub, the sleep list and
// the panes in use.
func (r *Runtime) newMigration() *Migration {
	autoFile, stayFile := "", ""
	if r.o.Session == "" {
		autoFile = filepath.Join(r.o.DataDir, "herdr-migrate-auto")
		stayFile = filepath.Join(r.o.DataDir, "herdr-stay-tui")
	}
	o := MigrationOptions{
		Setup:    r.Setup,
		Online:   r.Hub.Online,
		Snapshot: r.snapshot,
		Backends: r.Hub.Backends,
		Check:    r.Hub.Check,
		Notify:   r.Hub.Notify,
		Kick:     r.Hub.Kick,
		AutoFile: autoFile,
		StayFile: stayFile,
		Deps:     r.Calls.agentDeps,
		Asleep:   r.asleepLaunch,
		ForgetAsleep: func(id string) {
			r.Sleep.Remove(id)
		},
		Background: func(id string) ([]string, error) {
			var out []string
			for _, p := range r.Calls.backgroundOf(id) {
				out = append(out, p.Command)
			}
			return out, nil
		},
		Holding: r.setRestarting,
		Moved: func(m MigrateMoved) {
			r.Use.ForgetUse(m.FromPane)
		},
		LastActive: func(p *jsonx.Object) float64 {
			id, _ := p.Val("pane_id").(string)
			last := r.Use.LastUsed(id)
			if jsonx.Truthy(p.Val("agent")) {
				if at, ok := r.paneLastActive(p); ok && at > 0 {
					return math.Max(last, at)
				}
			}
			return last
		},
		InUse: func(p *jsonx.Object) bool {
			id, _ := p.Val("pane_id").(string)
			return jsonx.Truthy(p.Val("focused")) || r.Use.Viewed(id) || r.Restarting(id) || r.Calls.SleepOp(id) || r.Calls.Waking(id)
		},
		MaySweep: r.maySweep,
		TuiFirst: r.o.NewWorkspacesOnTui,
		Now:      r.o.Now,
	}
	if r.CoreSource != nil {
		o.Fold = r.CoreSource.FoldSameNamedSpaces
	}
	return NewMigration(o)
}

// asleepLaunch is migrate's asleep: how a pane put to sleep starts again,
// for a resumable agent with a session.
func (r *Runtime) asleepLaunch(paneID string) (PaneLaunch, bool) {
	e := r.Sleep.Get(paneID)
	if e == nil || !jsonx.Truthy(e.Val("asleep")) {
		return PaneLaunch{}, false
	}
	session, _ := routeField(e, "agent_session", "value").(string)
	agent, _ := e.Val("agent").(string)
	if session == "" || !isResumable(agent) {
		return PaneLaunch{}, false
	}
	cwd, _ := e.Val("cwd").(string)
	return PaneLaunch{Agent: agent, Session: session, Flags: stringsIn(e.Val("args")), Cwd: cwd}, true
}

// setRestarting is restarting.add / delete.
func (r *Runtime) setRestarting(paneID string, on bool) {
	r.holdMu.Lock()
	defer r.holdMu.Unlock()
	if !on {
		delete(r.restarting, paneID)
		return
	}
	if r.restarting == nil {
		r.restarting = map[string]bool{}
	}
	r.restarting[paneID] = true
}

// Restarting is restarting.has.
func (r *Runtime) Restarting(paneID string) bool {
	r.holdMu.Lock()
	defer r.holdMu.Unlock()
	return r.restarting[paneID]
}

// paneLastActive is lastActive: when a pane's chat was last used or
// written to, a subagent's writes beside the session included (ok false
// when its transcript isn't known).
func (r *Runtime) paneLastActive(p *jsonx.Object) (float64, bool) {
	id, _ := p.Val("pane_id").(string)
	at, path, ok := r.paneWritten(id)
	if !ok {
		return 0, false
	}
	return math.Max(at, SideFolderMtime(path, 2)), true
}

// paneWritten is when a pane's chat was last used or its own transcript
// written, whichever is later, and where that transcript is.
func (r *Runtime) paneWritten(id string) (at float64, path string, ok bool) {
	found := r.Transcripts.For(id)
	if found.Code != "" {
		return 0, "", false
	}
	st, err := os.Stat(found.Path)
	if err != nil {
		return 0, "", false
	}
	mtime := float64(st.ModTime().UnixNano()) / 1e6
	return math.Max(r.Use.LastUsed(id), mtime), found.Path, true
}

// maySweep is whether this server moves and sweeps chats by itself: one
// server per herdr does (ClaimSweep).
func (r *Runtime) maySweep() bool {
	if r.sharedDir == "" {
		return true
	}
	primary := r.o.Getenv("ALMA_DATA_DIR") == ""
	return ClaimSweep(filepath.Join(r.sharedDir, "sweep.json"), float64(os.Getpid()), primary, r.o.Now(), SleepPidAlive)
}
