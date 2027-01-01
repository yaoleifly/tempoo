package herdr

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The old herdr's methods on hc's terminals and Herdr.app's window
// (core-source.ts call/callCore): a workspace or tab made, renamed, moved
// or closed in Herdr.app's layout doc, a shell opened in one, a pane
// looked at. The reading and typing methods (pane.read, pane.send_keys,
// pane.send_text, pane.process_info, agent.start, agent.prompt) are in
// corecall2.go.

// fromCoreID is core-snapshot.ts fromCoreId.
func fromCoreID(id string) string { return strings.TrimPrefix(id, CorePrefix) }

// coreID is core-snapshot.ts coreId.
func coreID(id string) string { return CorePrefix + id }

// newHex is hex(): 16 random bytes in hex.
func (s *CoreSource) newHex() string {
	if s.opts.Hex != nil {
		return s.opts.Hex()
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// paramStr is String(params[k] ?? ”).
func paramStr(p *jsonx.Object, k string) string {
	v := val(p, k)
	if v == nil {
		return ""
	}
	return jsonx.ToString(v)
}

// templated is `${params[k]}`: undefined when absent.
func templated(p *jsonx.Object, k string) string {
	if p == nil || !p.Has(k) {
		return "undefined"
	}
	return jsonx.ToString(p.Val(k))
}

// orNumber is Number(v) || 0.
func orNumber(v any) float64 {
	n := jsonx.ToNumber(v)
	if math.IsNaN(n) {
		return 0
	}
	return n
}

// moveTo is core-source.ts moveTo, splice for splice: a `from` of -1 takes
// the last item, and from an empty list an undefined one.
func moveTo(list []any, from int, offset float64) []any {
	out := append([]any(nil), list...)
	start := from
	if start < 0 {
		start = max(0, start+len(out))
	}
	var item any
	if start < len(out) {
		item = out[start]
		out = append(out[:start], out[start+1:]...)
	}
	to := offset
	if offset > float64(from) {
		to = offset - 1
	}
	to = math.Trunc(math.Max(0, math.Min(float64(len(out)), to)))
	i := int(to)
	out = append(out, nil)
	copy(out[i+1:], out[i:])
	out[i] = item
	return out
}

// rpcErr is err as hc's error, when it is one.
func asRPCError(err error) (*RPCError, bool) {
	var e *RPCError
	ok := errors.As(err, &e)
	return e, ok
}

var layoutConflict = lazyre.New(`version|conflict|stale`)

// docOf is the layout doc's value, {spaces: []} when there is none, with
// spaces always there.
func docOf(doc *jsonx.Object) *jsonx.Object {
	value := objOf(val(doc, "value"))
	if value == nil {
		value = obj("spaces", []any{})
	}
	if val(value, "spaces") == nil {
		value.Set("spaces", []any{})
	}
	return value
}

func spacesOf(doc *jsonx.Object) []any {
	l, _ := val(objOf(val(doc, "value")), "spaces").([]any)
	return l
}

// FoldSameNamedSpaces is foldSameNamed(): the workspaces sharing a name
// made one in the window; says how many went.
func (s *CoreSource) FoldSameNamedSpaces() (int, error) {
	doc, err := s.Layout()
	if err != nil {
		return 0, err
	}
	if FoldSameNamed(spacesOf(doc)) == nil {
		return 0, nil
	}
	r, err := s.editLayout(func(now []any) ([]any, any) {
		next := FoldSameNamed(now)
		if next == nil {
			return now, 0
		}
		return next, len(now) - len(next)
	})
	if err != nil {
		return 0, err
	}
	return r.(int), nil
}

// editLayout is editLayout: the window read, changed and written if nobody
// wrote meanwhile, else again (five times at most).
func (s *CoreSource) editLayout(change func(spaces []any) ([]any, any)) (any, error) {
	for attempt := 0; ; attempt++ {
		doc, err := s.Layout()
		if err != nil {
			return nil, err
		}
		value := docOf(doc)
		spaces, _ := value.Val("spaces").([]any)
		next, result := change(spaces)
		value.Set("spaces", next)
		p := obj("name", layoutDoc, "value", value)
		if doc != nil {
			if v, has := doc.Get("version"); has {
				p.Set("version", v)
			}
		}
		_, err = s.client.Call("doc.set", p, 5*time.Second)
		if err == nil {
			return result, nil
		}
		e, ok := asRPCError(err)
		if attempt >= 4 || !ok || !layoutConflict.MatchString(e.Code+e.Message) {
			return nil, err
		}
	}
}

// findSpace is findSpace: the workspace in the window, else one only its
// terminals name (a WSL distro's, say).
func (s *CoreSource) findSpace(id string) (*jsonx.Object, error) {
	doc, err := s.Layout()
	if err != nil {
		return nil, err
	}
	for _, v := range spacesOf(doc) {
		if sp := objOf(v); sp != nil && val(sp, "id") == fromCoreID(id) {
			return sp, nil
		}
	}
	t, err := s.labeledTerminal(fromCoreID(id))
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, &RPCError{Code: "workspace_not_found", Message: "no workspace " + id}
	}
	var folder any
	if f := s.hostFolder(t); f != "" {
		folder = f
	}
	return obj("id", fromCoreID(id), "folder", folder, "name", nil, "tabs", []any{}), nil
}

// labeledTerminal is the first live terminal hc started for a space.
func (s *CoreSource) labeledTerminal(spaceID string) (*jsonx.Object, error) {
	l, err := s.spaceTerminals(spaceID)
	if err != nil || len(l) == 0 {
		return nil, err
	}
	return l[0], nil
}

// liveTerminals is hc's terminals that are still live.
func (s *CoreSource) liveTerminals() ([]*jsonx.Object, error) {
	r, err := s.client.Call("terminal.list", obj(), 5*time.Second)
	if err != nil {
		return nil, err
	}
	var out []*jsonx.Object
	l, _ := val(objOf(r), "terminals").([]any)
	for _, v := range l {
		if t := objOf(v); t != nil && isLiveTerminal(t) {
			out = append(out, t)
		}
	}
	return out, nil
}

// spaceTerminals is spaceTerminals: the live terminals labeled for a space.
func (s *CoreSource) spaceTerminals(spaceID string) ([]*jsonx.Object, error) {
	live, err := s.liveTerminals()
	if err != nil {
		return nil, err
	}
	var out []*jsonx.Object
	for _, t := range live {
		if l, ok := labelOf(t, SpaceLabel); ok && l == spaceID {
			out = append(out, t)
		}
	}
	return out, nil
}

// machineTarget is the first of hc's machines (machine.list) that match
// takes; nil when none does or the list can't be had.
func (s *CoreSource) machineTarget(match func(m *jsonx.Object) bool) *jsonx.Object {
	r, err := s.client.Call("machine.list", obj(), 5*time.Second)
	if err != nil {
		return nil
	}
	l, _ := val(objOf(r), "machines").([]any)
	for _, v := range l {
		if m := objOf(v); m != nil && match(m) {
			return m
		}
	}
	return nil
}

func targetOf(m *jsonx.Object) string {
	t, _ := strAt(m, "target")
	return t
}

var wslTarget = lazyre.New(`^wsl\.exe -d ([\w.-]+) -e sh -c$`)

// hostFolder is hostFolder: a terminal's folder as a new shell here takes
// it; a WSL distro's /home/u is \\wsl.localhost\<distro>\home\u.
func (s *CoreSource) hostFolder(t *jsonx.Object) string {
	cwd := coreTerminalFolder(t, s.home)
	machine := MachineOf(addressOf(t))
	if cwd == "" || machine == "" {
		return cwd
	}
	m := s.machineTarget(func(m *jsonx.Object) bool { return val(m, "name") == machine })
	if d := wslDistroOf(m); d != "" && strings.HasPrefix(cwd, "/") {
		return wslUnc(d, cwd)
	}
	return cwd
}

// findTab is findTab: the tab and its workspace in the window, else a tab
// only its terminals name (herdr.tab, or a terminal's own new-<address>).
func (s *CoreSource) findTab(id string) (space, tab *jsonx.Object, err error) {
	want := fromCoreID(id)
	doc, err := s.Layout()
	if err != nil {
		return nil, nil, err
	}
	for _, v := range spacesOf(doc) {
		sp := objOf(v)
		tabs, _ := val(sp, "tabs").([]any)
		for _, tv := range tabs {
			if t := objOf(tv); t != nil && val(t, "id") == want {
				return sp, t, nil
			}
		}
	}
	live, err := s.liveTerminals()
	if err != nil {
		return nil, nil, err
	}
	own, isOwn := strings.CutPrefix(want, "new-")
	var held []*jsonx.Object
	for _, t := range live {
		label, has := labelOf(t, TabLabel)
		if isOwn {
			if addressOf(t) == own && label == "" {
				held = append(held, t)
			}
		} else if has && label == want {
			held = append(held, t)
		}
	}
	if len(held) == 0 {
		return nil, nil, &RPCError{Code: "tab_not_found", Message: "no tab " + id}
	}
	spaceID, _ := labelOf(held[0], SpaceLabel)
	if spaceID != "" {
		space, _ = s.findSpace(spaceID)
	}
	if space == nil {
		space = obj("id", spaceID, "folder", nil, "name", nil, "tabs", []any{})
	}
	children := make([]any, len(held))
	for i, t := range held {
		children[i] = obj("content", obj("terminal", addressOf(t)))
	}
	return space, obj("id", want, "name", nil, "root", obj("children", children)), nil
}

// listedTabs is listedTabs: puts the tabs only space's terminals name into
// the window's spaces, in the order the snapshot shows them, when want is one
// of them. Another computer's terminals are in no window, so the name or the
// place such a tab was given had nowhere to go: the call said ok and changed
// nothing (GitHub: #950).
func (s *CoreSource) listedTabs(space *jsonx.Object, want string) (func(spaces []any) []any, error) {
	spaceID, _ := strAt(space, "id")
	tabs, _ := val(space, "tabs").([]any)
	laidOut, ids := map[string]bool{}, map[string]bool{}
	for _, v := range tabs {
		t := objOf(v)
		id, _ := val(t, "id").(string)
		ids[id] = true
		for _, a := range terminalsIn(val(t, "root"), nil) {
			laidOut[a] = true
		}
	}
	if spaceID == "" || ids[want] {
		return func(spaces []any) []any { return spaces }, nil
	}
	live, err := s.liveTerminals()
	if err != nil {
		return nil, err
	}
	var order []string
	blocks := map[string][]any{}
	for _, t := range live {
		label, _ := labelOf(t, SpaceLabel)
		id, _ := labelOf(t, TabLabel)
		a := addressOf(t)
		if id == "" {
			id = "new-" + a
		}
		if label != spaceID || laidOut[a] || ids[id] {
			continue
		}
		if blocks[id] == nil {
			order = append(order, id)
		}
		blocks[id] = append(blocks[id], obj("id", "p"+s.newHex(), "type", "block", "content", obj("terminal", a)))
	}
	return func(spaces []any) []any {
		var sp *jsonx.Object
		for _, v := range spaces {
			if o := objOf(v); o != nil && val(o, "id") == spaceID {
				sp = o
				break
			}
		}
		if sp == nil {
			// Herdr.app reads both as strings.
			folder, _ := strAt(space, "folder")
			name, _ := strAt(space, "name")
			sp = obj("id", spaceID, "folder", folder, "name", name)
			spaces = append(spaces, sp)
		}
		tabs, _ := val(sp, "tabs").([]any)
		has := map[string]bool{}
		for _, v := range tabs {
			id, _ := val(objOf(v), "id").(string)
			has[id] = true
		}
		for _, id := range order {
			if !has[id] {
				tabs = append(tabs, obj("id", id, "name", "", "root", obj("id", id, "type", "row", "children", blocks[id])))
			}
		}
		sp.Set("tabs", tabs)
		return spaces
	}, nil
}

// appRunning is appRunning: whether Herdr.app is open, when it adds and
// removes tabs for the terminals itself.
func (s *CoreSource) appRunning() bool {
	if s.opts.AppRunning != nil {
		return s.opts.AppRunning()
	}
	sock := s.appSock
	pipe := s.opts.Windows && pipePath.MatchString(sock)
	path := sock
	if s.opts.Windows && !pipe {
		path = `\\.\pipe\` + sock
	}
	if !pipe {
		_, err := os.Stat(sock)
		_, perr := os.Stat(strings.ReplaceAll(path, "/", `\`))
		if err != nil && (!s.opts.Windows || perr != nil) {
			return false
		}
	}
	conn, err := ipcDial(path, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// terminal is terminal(id): hc's terminal.get.
func (s *CoreSource) terminal(id string) (*jsonx.Object, error) {
	r, err := s.client.Call("terminal.get", obj("terminal", fromCoreID(id)), 5*time.Second)
	if err != nil {
		return nil, err
	}
	t := objOf(r)
	if t == nil {
		t = jsonx.NewObject()
	}
	if MachineOf(addressOf(t)) == "" {
		s.followAgentFolders([]*jsonx.Object{t})
	}
	return t, nil
}

// shellNow is terminal(id) for whoever asks whether an agent still runs in
// it: without the status of one that is gone, which hc keeps and only the
// list dropped (CoreStatus.DropLeftStatus). A restart that quit its agent was
// told it is still there, waited, and was then refused its shell: "is not an
// available shell: agy is running" (X: @JingDi21, GitHub: #242). On Windows
// that is the process list's to say; fresh asks for a new one now rather than
// every few seconds.
func (s *CoreSource) shellNow(id string, fresh bool) (*jsonx.Object, error) {
	t, err := s.terminal(id)
	if err != nil {
		return nil, err
	}
	if statusAtShell(t) && liveLocal(t) && shellMayHoldAgent(s.opts.Windows, t) {
		s.awaitProcessList(fresh)
	}
	s.Status.DropLeftStatus([]*jsonx.Object{t})
	return t, nil
}

// tabCreateTarget resolves a space's remote ssh machine (if any) and effective
// folder in a single terminal.list call, matching core-source.ts tabCreateTarget;
// terms are the space's terminals, in the window's order.
func (s *CoreSource) tabCreateTarget(space *jsonx.Object) (far, farCwd string, isFar bool, folder string, terms []*jsonx.Object) {
	spaceID, _ := strAt(space, "id")
	live, _ := s.liveTerminals()
	byAddr := make(map[string]*jsonx.Object, len(live))
	for _, t := range live {
		byAddr[addressOf(t)] = t
	}
	var ordered []*jsonx.Object
	seen := map[string]bool{}
	if space != nil {
		tabs, _ := space.Val("tabs").([]any)
		for _, tv := range tabs {
			tab := objOf(tv)
			if tab == nil {
				continue
			}
			for _, a := range terminalsIn(tab.Val("root"), nil) {
				if t := byAddr[a]; t != nil && !seen[a] {
					seen[a] = true
					ordered = append(ordered, t)
				}
			}
		}
	}
	var firstLabeled *jsonx.Object
	for _, t := range live {
		if sp, ok := labelOf(t, SpaceLabel); !ok || sp != spaceID {
			continue
		}
		if firstLabeled == nil {
			firstLabeled = t
		}
		if a := addressOf(t); !seen[a] {
			seen[a] = true
			ordered = append(ordered, t)
		}
	}
	if firstLabeled == nil && len(ordered) == 0 {
		// Emptied by its last tab's closing: no terminal says where it is.
		if name, dir := keptMachine(space); name != "" {
			return name, dir, true, dir, nil
		}
	}
	if firstLabeled != nil {
		if name := MachineOf(addressOf(firstLabeled)); name != "" {
			m := s.machineTarget(func(m *jsonx.Object) bool { return val(m, "name") == name })
			if !strings.HasPrefix(targetOf(m), "wsl.exe -d ") {
				far, farCwd, isFar = name, coreTerminalFolder(firstLabeled, s.home), true
			}
		}
	}
	folder, _ = resolveSpaceFolder(space, ordered, s.home)
	return far, farCwd, isFar, folder, ordered
}

// wslFolder is cwd as openShellParams takes it on Windows, for a new tab
// beside these terminals: a WSL workspace's folder is /home/u to hc, and to
// the clients that send it back, so nothing in it says which distro it is in
// and Windows' own shell was started there: "cannot start pwsh.exe: (os error
// 267)" (Discord: -。-). It is the distro of the terminal in that folder, else
// of the space's first one in WSL; with no terminals left, the one kept by
// keptSpace. No cwd is where the first terminal is, when that is in WSL.
func (s *CoreSource) wslFolder(space *jsonx.Object, terms []*jsonx.Object, cwd string) string {
	if !s.opts.Windows || (cwd != "" && (!strings.HasPrefix(cwd, "/") || strings.HasPrefix(cwd, "//"))) {
		return cwd
	}
	distro := ""
	if len(terms) == 0 {
		distro = keptDistro(space)
	}
	known := map[string]string{}
	for i, t := range terms {
		name := MachineOf(addressOf(t))
		if name == "" {
			continue
		}
		d, asked := known[name]
		if !asked {
			d = wslDistroOf(s.machineTarget(func(m *jsonx.Object) bool { return val(m, "name") == name }))
			known[name] = d
		}
		if d == "" {
			continue
		}
		at := coreTerminalFolder(t, s.home)
		if cwd == "" {
			if i == 0 && strings.HasPrefix(at, "/") {
				return wslUnc(d, at)
			}
			return cwd
		}
		if distro == "" {
			distro = d
		}
		if sameSnapPath(at, cwd) {
			distro = d
			break
		}
	}
	if distro == "" || cwd == "" {
		return cwd
	}
	return wslUnc(distro, cwd)
}

// WslFolder is wslFolder for a folder asked for on its own, a new workspace's
// or a worktree's repository: the distro of any terminal in it, else the first
// one that is in WSL, else one hc knows. A folder starting with / is in some
// distro: Windows has none.
func (s *CoreSource) WslFolder(cwd string) string {
	if !s.opts.Windows || !strings.HasPrefix(cwd, "/") || strings.HasPrefix(cwd, "//") {
		return cwd
	}
	live, _ := s.liveTerminals()
	if at := s.wslFolder(nil, live, cwd); at != cwd {
		return at
	}
	if d := wslDistroOf(s.machineTarget(func(m *jsonx.Object) bool { return wslDistroOf(m) != "" })); d != "" {
		return wslUnc(d, cwd)
	}
	return cwd
}

// wslDistroOf is the WSL distro hc's machine m is ("" for another computer).
func wslDistroOf(m *jsonx.Object) string {
	if d := wslTarget.FindStringSubmatch(targetOf(m)); d != nil {
		return d[1]
	}
	return ""
}

// wslUnc is a distro's /home/u as Windows writes it.
func wslUnc(distro, posix string) string {
	return `\\wsl.localhost\` + distro + strings.ReplaceAll(posix, "/", `\`)
}

var wslGuestRe = lazyre.New(`(?i)^[\\/]{2}(?:wsl\.localhost|wsl\$)[\\/]([^\\/]+)(?:[\\/](.*))?$`)
var slashes = lazyre.New(`[\\/]+`)

// wslGuestFolder is files.ts wslGuestFolder: \\wsl.localhost\Ubuntu\home\u
// is /home/u in Ubuntu.
func wslGuestFolder(p string) (distro, posix string, ok bool) {
	m := wslGuestRe.FindStringSubmatch(p)
	if m == nil {
		return "", "", false
	}
	var parts []string
	for _, x := range slashes.Split(m[2], -1) {
		if x != "" {
			parts = append(parts, x)
		}
	}
	return m[1], "/" + strings.Join(parts, "/"), true
}

func runAddress(r any) string {
	a, _ := strAt(objOf(r), "address")
	return a
}

// SetBeforeLocalShell registers a hook run right before a new local
// terminal is started in openShell.
func (s *CoreSource) SetBeforeLocalShell(f func()) {
	s.mu.Lock()
	s.beforeLocalShell = f
	s.mu.Unlock()
}

func (s *CoreSource) runBeforeLocalShell() {
	s.mu.Lock()
	f := s.beforeLocalShell
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

// SetOutOfPtys registers what frees ptys (archives sleeping chats, see
// ptyroom.go) when a new local terminal can't start for want of one; it
// answers how many it freed.
func (s *CoreSource) SetOutOfPtys(f func() int) {
	s.mu.Lock()
	s.outOfPtys = f
	s.mu.Unlock()
}

// runFreeingPtys is terminal.run again after a failure for want of a pty
// (failed): sleeping chats are archived to free some, and the run is tried
// again while their terminals end. When none could go, or the run still
// fails, the error says what the person can do.
func (s *CoreSource) runFreeingPtys(params *jsonx.Object, failed error) (any, error) {
	s.mu.Lock()
	free := s.outOfPtys
	s.mu.Unlock()
	if free == nil || free() == 0 {
		return nil, ptyExhaustedError(failed)
	}
	err := failed
	for try := 0; try < 5; try++ {
		s.sleep(400)
		var r any
		if r, err = s.client.Call("terminal.run", params, 15*time.Second); err == nil {
			return r, nil
		}
		if !IsPtyExhausted(err) {
			return nil, err
		}
	}
	return nil, ptyExhaustedError(err)
}

// CoreParentParam is tab.create's and workspace.create's Herdr Core pane
// (hc:t3) the new tab's shell is started for: its terminal's parent.
const CoreParentParam = "parent_pane"

// openShell is openShell: a shell in a new tab of a space, put in the
// window the way Herdr.app would; on `machine` when given.
func (s *CoreSource) openShell(spaceID, cwd, machine string) (string, error) {
	return s.openShellFor(spaceID, cwd, machine, "")
}

// openShellFor is openShell with parent (a Herdr Core pane on this machine,
// "" for none) as the new terminal's parent: the snapshot then carries it as
// parent_pane_id, and every client nests the tab under the parent's row, a
// client viewing this computer from another one too. The child outlives its
// parent and types no notes into it: a lead's thread is the lead's to follow
// (lead.Service), and stopping the lead's agent must not end its threads.
// A parent Herdr Core does not know any more (it ended, a different core)
// opens the shell without one.
func (s *CoreSource) openShellFor(spaceID, cwd, machine, parent string) (string, error) {
	if parent != "" && machine == "" {
		addr, err := s.openShellParams(spaceID, cwd, func(p *jsonx.Object) {
			p.Set("parent", fromCoreID(parent))
			p.Set("outlive_parent", true)
			p.Set("no_notify", true)
		})
		if err == nil || IsPtyExhausted(err) {
			return addr, err
		}
		log.Printf("[herdr-core] open a shell under %s: %v; opening it without a parent", parent, err)
	}
	if machine != "" {
		return s.openShellOn(spaceID, cwd, machine)
	}
	return s.openShellParams(spaceID, cwd, nil)
}

// openShellOn is openShell on another machine. Herdr Core starts it in its
// home when no folder is given, and takes a folder as it is: "~/app" is
// looked up there first (farFolder).
func (s *CoreSource) openShellOn(spaceID, cwd, machine string) (string, error) {
	params := obj("argv", []any{}, "keep", true, "labels", obj(SpaceLabel, spaceID), "on", machine)
	if strings.HasPrefix(cwd, "~/") {
		at, err := s.farFolder(machine, cwd)
		if err != nil {
			return "", err
		}
		cwd = at
	}
	if cwd != "" && cwd != "~" {
		params.Set("cwd", cwd)
	}
	r, err := s.client.Call("terminal.run", params, 30*time.Second)
	if err != nil {
		return "", err
	}
	return runAddress(r), nil
}

// openShellParams opens a local (or WSL) shell; more adds to terminal.run's
// params.
func (s *CoreSource) openShellParams(spaceID, cwd string, more func(*jsonx.Object)) (string, error) {
	labels := obj(SpaceLabel, spaceID)
	var run any
	if s.opts.Windows {
		if distro, posix, ok := wslGuestFolder(cwd); ok {
			on := s.wslMachine(distro)
			if on == "" {
				return "", &RPCError{
					Code:    "wsl_unavailable",
					Message: "WSL distro " + distro + " is not reachable via Herdr Core (make sure hc is installed in WSL)",
				}
			}
			// No parent here: the shell is in WSL's core, the parent in this one.
			r, err := s.client.Call("terminal.run", obj("argv", []any{}, "cwd", posix, "keep", true, "labels", labels, "on", on), 30*time.Second)
			if err != nil {
				s.mu.Lock()
				delete(s.wslMachines, distro)
				s.mu.Unlock()
				return "", err
			}
			run = r
		}
	}
	if run == nil {
		s.runBeforeLocalShell()
		params := obj("argv", []any{}, "cwd", cwd, "keep", true, "labels", labels)
		if more != nil {
			more(params)
		}
		r, err := s.client.Call("terminal.run", params, 15*time.Second)
		if IsPtyExhausted(err) {
			r, err = s.runFreeingPtys(params, err)
		}
		if err != nil {
			return "", err
		}
		run = r
	}
	address := runAddress(run)
	if !s.appRunning() {
		_, err := s.editLayout(func(spaces []any) ([]any, any) {
			// The tab id is drawn even when the workspace is gone, as in Node.
			tabID := "tb" + s.newHex()
			for _, v := range spaces {
				sp := objOf(v)
				if sp == nil || val(sp, "id") != spaceID {
					continue
				}
				tabs, ok := val(sp, "tabs").([]any)
				if !ok {
					break
				}
				block := obj("id", "p"+s.newHex(), "type", "block", "content", obj("terminal", address))
				sp.Set("tabs", append(tabs, obj("id", tabID, "name", "", "root", obj("id", tabID, "type", "row", "children", []any{block}))))
				break
			}
			return spaces, nil
		})
		if err != nil {
			return "", err
		}
	}
	return address, nil
}

// wslMachineEntry is a wslMachines entry: the name, once looked for.
type wslMachineEntry struct {
	at   float64
	done chan struct{}
	name string
}

var wslDistroName = lazyre.New(`^[\w.-]+$`)
var notMachineWord = lazyre.New(`[^\w-]+`)

// wslMachine is wslMachine: Windows, a WSL distro as one of hc's machines
// (wsl-ubuntu), reached with `wsl.exe -d <distro> -e sh -c`; "" when it
// can't be. Asked again after a minute, kept once found.
func (s *CoreSource) wslMachine(distro string) string {
	if !wslDistroName.MatchString(distro) {
		return ""
	}
	s.mu.Lock()
	if s.wslMachines == nil {
		s.wslMachines = map[string]*wslMachineEntry{}
	}
	if e := s.wslMachines[distro]; e != nil && s.now()-e.at < 60_000 {
		s.mu.Unlock()
		<-e.done
		return e.name
	}
	e := &wslMachineEntry{at: s.now(), done: make(chan struct{})}
	s.wslMachines[distro] = e
	s.mu.Unlock()
	via := "wsl.exe -d " + distro + " -e sh -c"
	listed := func() string {
		n, _ := strAt(s.machineTarget(func(m *jsonx.Object) bool { return val(m, "target") == via }), "name")
		return n
	}
	name := listed()
	if name == "" {
		r, err := s.client.Call("machine.add", obj("name", "wsl-"+notMachineWord.ReplaceAllString(strings.ToLower(distro), "-"), "via", via), 60*time.Second)
		added, has := "", false
		if err == nil {
			added, has = strAt(objOf(r), "name")
		}
		if has {
			name = added
		} else {
			name = listed()
		}
	}
	s.mu.Lock()
	e.name = name
	if name != "" {
		e.at = math.Inf(1)
	}
	s.mu.Unlock()
	close(e.done)
	return name
}

// isGone is whether hc says it has no such terminal.
func isGone(err error) bool {
	var e *RPCError
	return errors.As(err, &e) && e.Code == "not_found"
}

// closeTerminals is closeTerminals: the terminals ended and removed, and
// with Herdr.app closed taken out of the window too. One on a computer that
// can't be reached runs on there and would be back with it: that is an error.
func (s *CoreSource) closeTerminals(addresses []string, tidy func(spaces []any) []any) error {
	var wg sync.WaitGroup
	left := make([]error, len(addresses))
	for i, a := range addresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, kill := s.client.Call("terminal.kill", obj("terminal", a), 15*time.Second)
			_, rm := s.client.Call("terminal.rm", obj("terminal", a), 5*time.Second)
			if MachineOf(a) != "" && kill != nil && rm != nil && !isGone(kill) && !isGone(rm) {
				left[i] = kill
			}
		}()
	}
	wg.Wait()
	for _, err := range left {
		if err != nil {
			return err
		}
	}
	if s.appRunning() {
		return nil
	}
	_, err := s.editLayout(func(spaces []any) ([]any, any) { return tidy(spaces), nil })
	return err
}

var (
	terminalWord = lazyre.New(`(?i)terminal`)
	paneMethod   = lazyre.New(`^(pane|agent)\.`)
)

// Call is call(): one of the old herdr's methods, on hc's terminals and
// Herdr.app's window. A terminal hc no longer has is the old herdr's
// pane_not_found.
func (s *CoreSource) Call(method string, params *jsonx.Object, timeout time.Duration) (any, error) {
	if params == nil {
		params = jsonx.NewObject()
	}
	r, err := s.callCore(method, params, timeout)
	if e, ok := asRPCError(err); ok && e.Code == "not_found" && (terminalWord.MatchString(e.Message) || paneMethod.MatchString(method)) {
		return nil, &RPCError{Code: "pane_not_found", Message: "pane " + paramStr(params, "pane_id") + " is no longer open"}
	}
	return r, err
}

// okResult is { ok: true }.
func okResult() *jsonx.Object { return obj("ok", true) }

func (s *CoreSource) callCore(method string, p *jsonx.Object, timeout time.Duration) (any, error) {
	pane := ""
	if id, isStr := strAt(p, "pane_id"); isStr {
		pane = fromCoreID(id)
	}
	switch method {
	case "ping":
		return s.client.Call("hello", obj(), timeout)

	case "pane.read":
		return s.paneRead(p, pane, timeout)

	case "pane.layout":
		t, err := s.terminal(pane)
		if err != nil {
			return nil, err
		}
		rect := obj("x", 0.0, "y", 0.0, "width", orDefault(val(t, "cols"), 80), "height", orDefault(val(t, "rows"), 24))
		paneObj := jsonx.NewObject()
		if v, has := p.Get("pane_id"); has {
			paneObj.Set("pane_id", v)
		}
		paneObj.Set("rect", rect)
		return obj("layout", obj("panes", []any{paneObj})), nil

	case "pane.send_keys":
		return s.paneSendKeys(p, pane, timeout)

	case "pane.send_text":
		return s.paneSendText(p, pane)

	case "pane.get":
		t, err := s.shellNow(pane, false)
		if err != nil {
			return nil, err
		}
		if st := val(t, "state"); jsonx.Truthy(st) && st != "live" {
			return nil, &RPCError{Code: "pane_not_found", Message: "pane " + templated(p, "pane_id") + " has ended"}
		}
		agent := s.Claude.AgentOf(t)
		var agentV, cwdV, sessionV any
		if agent != "" {
			agentV = agent
		}
		if c := cwdOf(t); c != "" {
			cwdV = c
		}
		if sess := s.Sessions.SessionOf(t, agent); sess != nil {
			sessionV = sess
		}
		o := jsonx.NewObject()
		if v, has := p.Get("pane_id"); has {
			o.Set("pane_id", v)
		}
		o.Set("cwd", cwdV)
		o.Set("foreground_cwd", cwdV)
		o.Set("agent", agentV)
		o.Set("agent_session", sessionV)
		return obj("pane", o), nil

	case "pane.process_info":
		return s.paneProcessInfo(pane)

	case "agent.start":
		return s.startAgent(pane, p)

	case "agent.prompt":
		return s.agentPrompt(p, timeout)

	case "tab.create":
		space, err := s.findSpace(paramStr(p, "workspace_id"))
		if err != nil {
			return nil, err
		}
		spaceID, _ := strAt(space, "id")
		asked, _ := strAt(p, "cwd")
		var address string
		if far, farCwd, isFar, folder, terms := s.tabCreateTarget(space); isFar {
			cwd := farCwd
			if folder != "" && (strings.HasPrefix(folder, "/") || strings.HasPrefix(folder, "~")) {
				cwd = folder
			}
			if asked != "" && (strings.HasPrefix(asked, "/") || strings.HasPrefix(asked, "~")) {
				cwd = asked
			}
			if cwd == "" {
				cwd = "~"
			}
			address, err = s.openShell(spaceID, cwd, far)
		} else {
			// asked ?? (resolvedSpaceFolder || this.home)
			cwd := asked
			if cwd == "" {
				cwd = folder
			}
			if cwd = s.wslFolder(space, terms, cwd); cwd == "" {
				cwd = s.home
			}
			address, err = s.openShellFor(spaceID, cwd, "", paramStr(p, CoreParentParam))
		}
		if err != nil {
			return nil, err
		}
		return obj("tab", obj("workspace_id", coreID(spaceID)), "root_pane", obj("pane_id", coreID(address))), nil

	case "workspace.create":
		if machine, _ := strAt(p, MachineParam); machine != "" {
			return s.createOn(machine, p)
		}
		cwd, _ := strAt(p, "cwd")
		if cwd = s.WslFolder(cwd); cwd == "" {
			cwd = s.home
		}
		id := "sp" + s.newHex()
		label, _ := strAt(p, "label")
		if _, err := s.editLayout(func(spaces []any) ([]any, any) {
			return append(spaces, obj("id", id, "folder", cwd, "name", label, "tabs", []any{})), nil
		}); err != nil {
			return nil, err
		}
		address, err := s.openShellFor(id, cwd, "", paramStr(p, CoreParentParam))
		if err != nil {
			return nil, err
		}
		return obj("workspace", obj("workspace_id", coreID(id)), "root_pane", obj("pane_id", coreID(address))), nil

	case "tab.rename":
		space, _, err := s.findTab(paramStr(p, "tab_id"))
		if err != nil {
			return nil, err
		}
		want := fromCoreID(jsString(p, "tab_id"))
		listed, err := s.listedTabs(space, want)
		if err != nil {
			return nil, err
		}
		return s.editLayout(func(spaces []any) ([]any, any) {
			spaces = listed(spaces)
			for _, v := range spaces {
				tabs, _ := val(objOf(v), "tabs").([]any)
				for _, tv := range tabs {
					if t := objOf(tv); t != nil && val(t, "id") == want {
						t.Set("name", paramStr(p, "label"))
					}
				}
			}
			return spaces, okResult()
		})

	case "workspace.rename":
		space, err := s.findSpace(paramStr(p, "workspace_id"))
		if err != nil {
			return nil, err
		}
		want := fromCoreID(jsString(p, "workspace_id"))
		return s.editLayout(func(spaces []any) ([]any, any) {
			named := false
			for _, v := range spaces {
				if sp := objOf(v); sp != nil && val(sp, "id") == want {
					sp.Set("name", paramStr(p, "label"))
					named = true
				}
			}
			if !named {
				// One only its terminals name: a workspace of another
				// computer. The window has no place for its name, so it is
				// given one, as createOn does; the rename had said ok and
				// changed nothing (Discord: kars).
				space.Set("name", paramStr(p, "label"))
				spaces = append(spaces, space)
			}
			return spaces, okResult()
		})

	case "tab.move":
		space, _, err := s.findTab(paramStr(p, "tab_id"))
		if err != nil {
			return nil, err
		}
		want := fromCoreID(jsString(p, "tab_id"))
		listed, err := s.listedTabs(space, want)
		if err != nil {
			return nil, err
		}
		return s.editLayout(func(spaces []any) ([]any, any) {
			spaces = listed(spaces)
			for _, v := range spaces {
				sp := objOf(v)
				if sp == nil || val(sp, "id") != val(space, "id") {
					continue
				}
				tabs, isList := val(sp, "tabs").([]any)
				from := -1
				for i, tv := range tabs {
					if val(objOf(tv), "id") == want {
						from = i
						break
					}
				}
				if isList && from >= 0 {
					sp.Set("tabs", moveTo(tabs, from, orNumber(val(p, "insert_index"))))
				}
				break
			}
			return spaces, okResult()
		})

	case "workspace.move":
		if _, err := s.findSpace(paramStr(p, "workspace_id")); err != nil {
			return nil, err
		}
		want := fromCoreID(jsString(p, "workspace_id"))
		return s.editLayout(func(spaces []any) ([]any, any) {
			from := -1
			for i, v := range spaces {
				if val(objOf(v), "id") == want {
					from = i
					break
				}
			}
			return moveTo(spaces, from, orNumber(val(p, "insert_index"))), okResult()
		})

	case "tab.close":
		space, tab, err := s.findTab(paramStr(p, "tab_id"))
		if err != nil {
			return nil, err
		}
		tabID := val(tab, "id")
		spaceID := val(space, "id")
		var stay *jsonx.Object
		if val(p, KeepWorkspaceParam) == true {
			stay = s.keptSpace(space, terminalsIn(val(tab, "root"), nil))
		}
		err = s.closeTerminals(terminalsIn(val(tab, "root"), nil), func(spaces []any) []any {
			var kept []any
			listed := false
			for _, v := range spaces {
				sp := objOf(v)
				if sp == nil {
					continue
				}
				listed = listed || val(sp, "id") == spaceID
				tabs, _ := val(sp, "tabs").([]any)
				left := []any{}
				for _, tv := range tabs {
					if val(objOf(tv), "id") != tabID {
						left = append(left, tv)
					}
				}
				sp.Set("tabs", left)
				if len(left) == 0 && stay != nil && val(sp, "id") == spaceID {
					markKept(sp, stay)
				} else if len(tabs) > 0 {
					sp.Delete(KeptSpaceMark)
				}
				if len(left) > 0 || keptEmpty(sp) {
					kept = append(kept, v)
				}
			}
			if stay != nil && !listed {
				kept = append(kept, stay)
			}
			if kept == nil {
				kept = []any{}
			}
			return kept
		})
		if err != nil {
			return nil, err
		}
		return okResult(), nil

	case "workspace.close":
		space, err := s.findSpace(paramStr(p, "workspace_id"))
		if err != nil {
			return nil, err
		}
		spaceID := val(space, "id")
		var inTabs []string
		tabs, _ := val(space, "tabs").([]any)
		for _, tv := range tabs {
			inTabs = terminalsIn(val(objOf(tv), "root"), inTabs)
		}
		labeled, err := s.spaceTerminals(jsonx.ToString(spaceID))
		if err != nil {
			return nil, err
		}
		all := append([]string(nil), inTabs...)
		for _, t := range labeled {
			a := addressOf(t)
			held := false
			for _, x := range inTabs {
				held = held || x == a
			}
			if !held {
				all = append(all, a)
			}
		}
		err = s.closeTerminals(all, func(spaces []any) []any {
			kept := []any{}
			for _, v := range spaces {
				if val(objOf(v), "id") != spaceID {
					kept = append(kept, v)
				}
			}
			return kept
		})
		if err != nil {
			return nil, err
		}
		return okResult(), nil
	}
	return nil, &RPCError{Code: "method_not_found", Message: method + " is not available for Herdr.app panes"}
}

// orDefault is v ?? d.
func orDefault(v any, d float64) any {
	if v == nil {
		return d
	}
	return v
}

// jsString is String(params[k]): "undefined" when absent.
func jsString(p *jsonx.Object, k string) string { return templated(p, k) }
