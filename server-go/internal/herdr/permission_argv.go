package herdr

import (
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// argvPermTTL is how long a mode read off a command line stands before it is
// looked at again (ms): the agent may have been quit and started by hand.
const argvPermTTL = 60_000

// argvPerm is the permission mode an agent in a pane of the old herdr was
// started with, read off its command line. The hints of SetPanePermHint are
// gone when Alma restarts; the command line isn't.
type argvPerm struct {
	agent, session string
	mode           string // "" when its command line didn't say
	at             float64
	reading        bool
}

// argvPermissionMode is the mode the agent in an old herdr's pane was started
// with, "" while it isn't known. It never waits: the command line is read
// aside, and the snapshot is told again when the answer changes.
func (r *Runtime) argvPermissionMode(paneID, agent string, p *jsonx.Object) string {
	if r.PaneProcess == nil || paneID == "" || isCoreID(paneID) {
		return ""
	}
	session, _ := routeField(p, "agent_session", "value").(string)
	now := r.nowMs()
	r.holdMu.Lock()
	defer r.holdMu.Unlock()
	if r.argvPerms == nil {
		r.argvPerms = map[string]*argvPerm{}
	}
	e := r.argvPerms[paneID]
	if e == nil || e.agent != agent {
		e = &argvPerm{agent: agent}
		r.argvPerms[paneID] = e
	}
	if !e.reading && (e.at == 0 || e.session != session || now-e.at >= argvPermTTL) {
		e.reading = true
		e.session = session
		go r.readArgvPermission(paneID, e)
	}
	return e.mode
}

func (r *Runtime) readArgvPermission(paneID string, e *argvPerm) {
	mode, known := "", false
	if proc, err := r.PaneProcess(paneID); err == nil {
		_, leader := leaderOf(proc)
		// Only the agent's own command line says anything: while it starts or
		// runs a tool, a shell or that tool leads the terminal.
		argv := stringsIn(routeField(leader, "argv"))
		if at := programAt(e.agent, argv); at >= 0 {
			known = true
			if args := argv[at+1:]; HasExplicitPermissionFlag(e.agent, args) {
				mode = PermissionModeFromArgs(e.agent, args)
			}
		}
	}
	r.holdMu.Lock()
	changed := known && e.mode != mode
	if known {
		e.mode = mode
	}
	e.at, e.reading = r.nowMs(), false
	current := r.argvPerms[paneID] == e
	r.holdMu.Unlock()
	if changed && current && r.Hub != nil {
		r.Hub.Redecorate()
	}
}

// paneProcess is the old herdr's word on a pane's processes.
func (r *Runtime) paneProcess(paneID string) (*jsonx.Object, error) {
	got, err := r.Calls.callDirect("pane.process_info", obj("pane_id", paneID), 2*time.Second)
	if err != nil {
		return nil, err
	}
	return objOf(routeField(got, "process_info")), nil
}

// ownArgv is argv when it can be the agent's own, nil when it is only the
// shell's the agent runs under: Windows' terminals name the shell as what
// runs in front, and the agent below it may not be listed yet (alma-releases
// #1114: "powershell.exe" was read as an agent started without flags).
func ownArgv(agent string, t *jsonx.Object, argv []string) []string {
	if IsShellTerminal(t) && programAt(agent, argv) < 0 {
		return nil
	}
	return argv
}

func (r *Runtime) nowMs() float64 {
	if r.o.Now != nil {
		return r.o.Now()
	}
	return float64(time.Now().UnixMilli())
}
