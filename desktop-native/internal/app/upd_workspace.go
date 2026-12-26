package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// OS workspace / virtual desktop capture & silent restore across update
// restarts (Discord: Alex). Right before an update relaunch, capture which
// OS workspace / virtual desktop holds Alma's main window (bounded to <=500ms
// so quitting is never delayed). After relaunch, once the new window maps,
// move it silently back to that workspace without stealing focus or switching
// the user's active workspace.

const (
	updOSWorkspacePollInterval = 120 * time.Millisecond

	updX11StickyDesktop = uint64(0xFFFFFFFF)
)

// Seams for unit tests.
var (
	updOSWorkspaceCaptureTimeout = 450 * time.Millisecond
	updOSWorkspaceRestoreTimeout = 5 * time.Second
	updOSWorkspaceAuto           = func() bool { return !testing.Testing() }
	updOSWorkspaceSupportsFn     = updOSWorkspaceSupportsPlatform
	updCaptureOSWorkspaceFn      = updCaptureOSWorkspacePlatform
	updRestoreOSWorkspaceFn      = updRestoreOSWorkspacePlatform
)

// updOSWorkspace records the OS virtual desktop / compositor workspace holding
// Alma's main window right before an update relaunch.
type updOSWorkspace struct {
	Backend string `json:"backend"`          // "hyprland", "sway", "niri", "x11", "windows"
	ID      string `json:"id,omitempty"`     // workspace/desktop id (Hyprland id, Sway num, Niri idx, X11 desktop, Windows GUID)
	Name    string `json:"name,omitempty"`   // workspace name (Hyprland name / special:*, Sway name, Niri name)
	Output  string `json:"output,omitempty"` // optional monitor/output name (Niri multi-monitor disambiguation)
}

// Valid reports whether w carries enough information to attempt a restore.
func (w *updOSWorkspace) Valid() bool {
	if w == nil {
		return false
	}
	switch w.Backend {
	case "hyprland":
		return updHyprWorkspaceTarget(w.ID, w.Name) != ""
	case "sway":
		return strings.TrimSpace(w.Name) != "" && !strings.HasPrefix(strings.TrimSpace(w.Name), "__i3")
	case "niri":
		return strings.TrimSpace(w.Name) != "" || strings.TrimSpace(w.ID) != ""
	case "x11":
		_, ok := updX11ParseDesktop(w.ID)
		return ok
	case "windows":
		_, ok := updParseWinGUID(w.ID)
		return ok
	default:
		return false
	}
}

// Supported reports whether w is valid and can be restored in the current OS
// and compositor session.
func (w *updOSWorkspace) Supported() bool {
	return w.Valid() && updOSWorkspaceSupportsFn != nil && updOSWorkspaceSupportsFn(w.Backend)
}

// updCaptureOSWorkspace captures the current OS workspace synchronously with a
// tight deadline (<= 500ms) so update relaunches never stall on a slow IPC call.
func updCaptureOSWorkspace(winHandle uintptr) *updOSWorkspace {
	if !updOSWorkspaceAuto() {
		return nil
	}
	fn := updCaptureOSWorkspaceFn
	if fn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), updOSWorkspaceCaptureTimeout)
	defer cancel()
	ch := make(chan *updOSWorkspace, 1)
	go func() {
		ch <- fn(ctx, winHandle)
	}()
	select {
	case ws := <-ch:
		if ws != nil && ws.Valid() {
			return ws
		}
		return nil
	case <-ctx.Done():
		log.Printf("updater: os workspace capture timed out")
		return nil
	}
}

// updRestoreOSWorkspace asynchronously restores the window to target with a
// bounded timeout (~5s). Safe to call from a background goroutine.
func updRestoreOSWorkspace(ctx context.Context, target *updOSWorkspace, winHandle uintptr) bool {
	if !updOSWorkspaceAuto() || !target.Supported() {
		return false
	}
	return updRestoreOSWorkspaceWith(ctx, target, winHandle, updOSWorkspaceRestoreTimeout, updRestoreOSWorkspaceFn)
}

func updRestoreOSWorkspaceWith(ctx context.Context, target *updOSWorkspace, winHandle uintptr, timeout time.Duration, fn func(context.Context, *updOSWorkspace, uintptr) bool) bool {
	if target == nil || fn == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ok := fn(rctx, target, winHandle)
	if ok {
		log.Printf("updater: restored os workspace backend=%s id=%q name=%q", target.Backend, target.ID, target.Name)
	} else if ctx.Err() == nil {
		log.Printf("updater: could not restore os workspace backend=%s id=%q name=%q", target.Backend, target.ID, target.Name)
	}
	return ok
}

// ---- Linux compositor & X11 workspace capture / silent restore ----

// updLinuxEnv injects OS environment, PID lookup, and command execution so all
// Linux compositor parsers and state machines can be unit-tested on any OS.
type updLinuxEnv struct {
	Getenv       func(string) string
	PID          func() int
	ParentPID    func(pid int) int
	Run          func(ctx context.Context, name string, args ...string) (string, error)
	PollInterval time.Duration
}

func (e updLinuxEnv) getenv(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

func (e updLinuxEnv) pid() int {
	if e.PID == nil {
		return 0
	}
	return e.PID()
}

func (e updLinuxEnv) parentPID(pid int) int {
	if e.ParentPID == nil || pid <= 1 {
		return 0
	}
	return e.ParentPID(pid)
}

func (e updLinuxEnv) run(ctx context.Context, name string, args ...string) (string, error) {
	if e.Run == nil {
		return "", fmt.Errorf("no runner")
	}
	return e.Run(ctx, name, args...)
}

func (e updLinuxEnv) pollInterval() time.Duration {
	if e.PollInterval > 0 {
		return e.PollInterval
	}
	return updOSWorkspacePollInterval
}

// updLinuxDetectBackend picks the active Linux desktop backend from session
// environment variables: Hyprland > Sway > Niri > X11.
func updLinuxDetectBackend(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	switch {
	case strings.TrimSpace(getenv("HYPRLAND_INSTANCE_SIGNATURE")) != "":
		return "hyprland"
	case strings.TrimSpace(getenv("SWAYSOCK")) != "":
		return "sway"
	case strings.TrimSpace(getenv("NIRI_SOCKET")) != "":
		return "niri"
	case strings.TrimSpace(getenv("DISPLAY")) != "":
		return "x11"
	default:
		return ""
	}
}

func updLinuxCaptureWith(ctx context.Context, env updLinuxEnv) *updOSWorkspace {
	pid := env.pid()
	if pid <= 0 {
		return nil
	}
	switch updLinuxDetectBackend(env.getenv) {
	case "hyprland":
		return updHyprCapture(ctx, env, pid)
	case "sway":
		return updSwayCapture(ctx, env, pid)
	case "niri":
		return updNiriCapture(ctx, env, pid)
	case "x11":
		return updX11Capture(ctx, env, pid)
	default:
		return nil
	}
}

func updLinuxRestoreWith(ctx context.Context, env updLinuxEnv, target *updOSWorkspace) bool {
	if !target.Valid() {
		return false
	}
	pid := env.pid()
	if pid <= 0 {
		return false
	}
	switch target.Backend {
	case "hyprland":
		if strings.TrimSpace(env.getenv("HYPRLAND_INSTANCE_SIGNATURE")) == "" {
			return false
		}
		return updHyprRestore(ctx, env, pid, target)
	case "sway":
		if strings.TrimSpace(env.getenv("SWAYSOCK")) == "" {
			return false
		}
		return updSwayRestore(ctx, env, pid, target)
	case "niri":
		if strings.TrimSpace(env.getenv("NIRI_SOCKET")) == "" {
			return false
		}
		return updNiriRestore(ctx, env, pid, target)
	case "x11":
		if strings.TrimSpace(env.getenv("DISPLAY")) == "" {
			return false
		}
		return updX11Restore(ctx, env, pid, target)
	default:
		return false
	}
}

// updParseProcStatPPID parses the parent PID (field 4) from Linux /proc/<pid>/stat.
// The process comm (field 2) is wrapped in parentheses and may contain spaces or
// nested parentheses, so we locate the last ')'.
func updParseProcStatPPID(stat string) int {
	idx := strings.LastIndexByte(stat, ')')
	if idx < 0 || idx+1 >= len(stat) {
		return 0
	}
	fields := strings.Fields(stat[idx+1:])
	if len(fields) < 2 {
		return 0
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid <= 0 {
		return 0
	}
	return ppid
}

func updLooksLikeAlma(fields ...string) bool {
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), "alma") {
			return true
		}
	}
	return false
}

// updIsRelatedPID checks whether candPID is a descendant of selfPID (always
// safe) or an ancestor of selfPID within 4 hops when the window's class/title
// identifies it as Alma (avoiding matching a parent terminal like kitty).
func updIsRelatedPID(env updLinuxEnv, selfPID, candPID int, looksAlma bool) bool {
	if candPID <= 0 || selfPID <= 0 {
		return false
	}
	if candPID == selfPID {
		return true
	}
	// Check if candPID is a descendant of selfPID.
	cur := candPID
	for hops := 0; hops < 4 && cur > 1; hops++ {
		p := env.parentPID(cur)
		if p <= 0 || p == cur {
			break
		}
		if p == selfPID {
			return true
		}
		cur = p
	}
	// Check if candPID is an ancestor of selfPID only when window metadata looks like Alma.
	if !looksAlma {
		return false
	}
	cur = selfPID
	for hops := 0; hops < 4 && cur > 1; hops++ {
		p := env.parentPID(cur)
		if p <= 0 || p == cur {
			break
		}
		if p == candPID {
			return true
		}
		cur = p
	}
	return false
}

func updSleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ---- Hyprland ----

type updHyprClient struct {
	Address        string `json:"address"`
	Mapped         *bool  `json:"mapped"`
	Hidden         bool   `json:"hidden"`
	PID            int    `json:"pid"`
	Class          string `json:"class"`
	InitialClass   string `json:"initialClass"`
	Title          string `json:"title"`
	FocusHistoryID int    `json:"focusHistoryID"`
	Workspace      struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"workspace"`
}

func (c updHyprClient) isMapped() bool {
	return c.Mapped == nil || *c.Mapped
}

func updHyprParseClients(raw string) ([]updHyprClient, error) {
	var clients []updHyprClient
	if err := json.Unmarshal([]byte(raw), &clients); err != nil {
		return nil, err
	}
	return clients, nil
}

func updHyprValidAddr(addr string) bool {
	a := strings.TrimSpace(addr)
	return a != "" && a != "0x0" && a != "0x"
}

func updHyprFindClient(clients []updHyprClient, env updLinuxEnv, selfPID int, requireAddr bool) (updHyprClient, bool) {
	pick := func(exactOnly bool) (updHyprClient, bool) {
		var best updHyprClient
		found := false
		for _, c := range clients {
			if requireAddr && (!updHyprValidAddr(c.Address) || !c.isMapped()) {
				continue
			}
			if exactOnly {
				if c.PID != selfPID {
					continue
				}
			} else {
				if c.PID == selfPID || !updIsRelatedPID(env, selfPID, c.PID, updLooksLikeAlma(c.Class, c.InitialClass, c.Title)) {
					continue
				}
			}
			if !found {
				best, found = c, true
				continue
			}
			// Prefer mapped & non-hidden windows, then lowest focusHistoryID (most recently focused).
			if c.isMapped() != best.isMapped() {
				if c.isMapped() {
					best = c
				}
				continue
			}
			if c.Hidden != best.Hidden {
				if !c.Hidden {
					best = c
				}
				continue
			}
			if c.FocusHistoryID < best.FocusHistoryID {
				best = c
			}
		}
		return best, found
	}
	if c, ok := pick(true); ok {
		return c, true
	}
	return pick(false)
}

var updDigitsRe = lazyre.New(`^\d+$`)

// updHyprWorkspaceTarget formats a Hyprland workspace target string for
// movetoworkspacesilent:
//   - special workspaces ("special" or "special:*") stay verbatim
//   - positive numbered workspaces use their numeric ID ("3")
//   - named workspaces (negative IDs) use "name:<name>"
func updHyprWorkspaceTarget(idStr, name string) string {
	name = strings.TrimSpace(name)
	if name == "special" || strings.HasPrefix(name, "special:") {
		return name
	}
	if id, err := strconv.Atoi(strings.TrimSpace(idStr)); err == nil && id > 0 {
		return strconv.Itoa(id)
	}
	if name != "" {
		if strings.HasPrefix(name, "name:") {
			return name
		}
		return "name:" + name
	}
	return ""
}

func updHyprAlreadyOnTarget(curID int, curName string, target *updOSWorkspace) bool {
	want := updHyprWorkspaceTarget(target.ID, target.Name)
	if want == "" {
		return false
	}
	curIDStr := ""
	if curID != 0 {
		curIDStr = strconv.Itoa(curID)
	}
	cur := updHyprWorkspaceTarget(curIDStr, curName)
	if cur == "" {
		return false
	}
	if cur == want {
		return true
	}
	// Hyprland's unnamed default special workspace is reported as "special:special"
	// while targets may be written as "special".
	return (cur == "special" && want == "special:special") || (cur == "special:special" && want == "special")
}

func updLuaQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// updHyprMoveArgs returns hyprctl dispatch argvs that silently move window
// addr to target workspace without switching focus: classic form first, then
// Hyprland 0.55+/0.56+ Lua dispatcher form (Omarchy 4: hl.dsp.window.move
// with follow = false, matching upstream LuaBindingsDispatchers.cpp).
func updHyprMoveArgs(target, addr string) [][]string {
	target = strings.TrimSpace(target)
	addr = strings.TrimSpace(addr)
	if target == "" || !updHyprValidAddr(addr) {
		return nil
	}
	win := addr
	if !strings.HasPrefix(win, "address:") {
		win = "address:" + win
	}
	classicArg := target + "," + win
	luaWS := updLuaQuote(target)
	if updDigitsRe.MatchString(target) {
		luaWS = target
	}
	return [][]string{
		{"dispatch", "movetoworkspacesilent", classicArg},
		{"dispatch", "hl.dsp.window.move({ workspace = " + luaWS + ", window = " + updLuaQuote(win) + ", follow = false })"},
	}
}

func updHyprCapture(ctx context.Context, env updLinuxEnv, selfPID int) *updOSWorkspace {
	out, err := env.run(ctx, "hyprctl", "-j", "clients")
	if err != nil {
		return nil
	}
	clients, err := updHyprParseClients(out)
	if err != nil {
		return nil
	}
	c, ok := updHyprFindClient(clients, env, selfPID, false)
	if !ok {
		return nil
	}
	idStr := ""
	if c.Workspace.ID != 0 {
		idStr = strconv.Itoa(c.Workspace.ID)
	}
	name := strings.TrimSpace(c.Workspace.Name)
	if updHyprWorkspaceTarget(idStr, name) == "" {
		return nil
	}
	return &updOSWorkspace{
		Backend: "hyprland",
		ID:      idStr,
		Name:    name,
	}
}

func updHyprRestore(ctx context.Context, env updLinuxEnv, selfPID int, target *updOSWorkspace) bool {
	wsTarget := updHyprWorkspaceTarget(target.ID, target.Name)
	if wsTarget == "" {
		return false
	}
	for {
		if ctx.Err() != nil {
			return false
		}
		out, err := env.run(ctx, "hyprctl", "-j", "clients")
		if err == nil {
			if clients, err := updHyprParseClients(out); err == nil {
				if c, ok := updHyprFindClient(clients, env, selfPID, true); ok {
					if updHyprAlreadyOnTarget(c.Workspace.ID, c.Workspace.Name, target) {
						return true
					}
					for _, args := range updHyprMoveArgs(wsTarget, c.Address) {
						res, err := env.run(ctx, "hyprctl", args...)
						if err == nil && strings.TrimSpace(res) == "ok" {
							return true
						}
					}
					return false
				}
			}
		}
		if !updSleepCtx(ctx, env.pollInterval()) {
			return false
		}
	}
}

// ---- Sway ----

type updSwayNode struct {
	ID          int64  `json:"id"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	Num         *int   `json:"num"`
	PID         int    `json:"pid"`
	AppID       string `json:"app_id"`
	Focused     bool   `json:"focused"`
	Visible     bool   `json:"visible"`
	WindowProps *struct {
		Class    string `json:"class"`
		Instance string `json:"instance"`
	} `json:"window_properties"`
	Nodes         []updSwayNode `json:"nodes"`
	FloatingNodes []updSwayNode `json:"floating_nodes"`
}

type updSwayWindow struct {
	NodeID        int64
	PID           int
	AppID         string
	Class         string
	Title         string
	Focused       bool
	Visible       bool
	WorkspaceName string
	WorkspaceNum  *int
}

func updSwayCollectWindows(raw string) ([]updSwayWindow, error) {
	var root updSwayNode
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return nil, err
	}
	var out []updSwayWindow
	var walk func(n *updSwayNode, wsName string, wsNum *int)
	walk = func(n *updSwayNode, wsName string, wsNum *int) {
		if n.Type == "workspace" {
			wsName = n.Name
			wsNum = n.Num
		}
		if n.PID > 0 && wsName != "" && !strings.HasPrefix(wsName, "__i3") {
			class := ""
			if n.WindowProps != nil {
				class = n.WindowProps.Class
			}
			out = append(out, updSwayWindow{
				NodeID:        n.ID,
				PID:           n.PID,
				AppID:         n.AppID,
				Class:         class,
				Title:         n.Name,
				Focused:       n.Focused,
				Visible:       n.Visible,
				WorkspaceName: wsName,
				WorkspaceNum:  wsNum,
			})
		}
		for i := range n.Nodes {
			walk(&n.Nodes[i], wsName, wsNum)
		}
		for i := range n.FloatingNodes {
			walk(&n.FloatingNodes[i], wsName, wsNum)
		}
	}
	walk(&root, "", nil)
	return out, nil
}

func updSwayFindWindow(wins []updSwayWindow, env updLinuxEnv, selfPID int) (updSwayWindow, bool) {
	pick := func(exactOnly bool) (updSwayWindow, bool) {
		var best updSwayWindow
		found := false
		for _, w := range wins {
			if exactOnly {
				if w.PID != selfPID {
					continue
				}
			} else {
				if w.PID == selfPID || !updIsRelatedPID(env, selfPID, w.PID, updLooksLikeAlma(w.AppID, w.Class, w.Title)) {
					continue
				}
			}
			if !found {
				best, found = w, true
				continue
			}
			if w.Visible != best.Visible {
				if w.Visible {
					best = w
				}
				continue
			}
			if w.Focused && !best.Focused {
				best = w
			}
		}
		return best, found
	}
	if w, ok := pick(true); ok {
		return w, true
	}
	return pick(false)
}

func updSwayQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}

func updSwayMoveArgs(pid int, workspaceName string) []string {
	return []string{"-r", fmt.Sprintf("[pid=%d] move container to workspace %s", pid, updSwayQuote(workspaceName))}
}

func updSwayCapture(ctx context.Context, env updLinuxEnv, selfPID int) *updOSWorkspace {
	out, err := env.run(ctx, "swaymsg", "-r", "-t", "get_tree")
	if err != nil {
		return nil
	}
	wins, err := updSwayCollectWindows(out)
	if err != nil {
		return nil
	}
	w, ok := updSwayFindWindow(wins, env, selfPID)
	if !ok || strings.TrimSpace(w.WorkspaceName) == "" {
		return nil
	}
	idStr := ""
	if w.WorkspaceNum != nil && *w.WorkspaceNum >= 0 {
		idStr = strconv.Itoa(*w.WorkspaceNum)
	}
	return &updOSWorkspace{
		Backend: "sway",
		ID:      idStr,
		Name:    w.WorkspaceName,
	}
}

func updSwayCommandOK(out string) bool {
	out = strings.TrimSpace(out)
	if out == "" {
		return true
	}
	var res []struct {
		Success bool `json:"success"`
	}
	if err := json.Unmarshal([]byte(out), &res); err == nil {
		if len(res) == 0 {
			return false
		}
		for _, r := range res {
			if !r.Success {
				return false
			}
		}
		return true
	}
	return !strings.Contains(out, `"success":false`) && !strings.Contains(out, `"success": false`)
}

func updSwayRestore(ctx context.Context, env updLinuxEnv, selfPID int, target *updOSWorkspace) bool {
	wsName := strings.TrimSpace(target.Name)
	if wsName == "" || strings.HasPrefix(wsName, "__i3") {
		return false
	}
	for {
		if ctx.Err() != nil {
			return false
		}
		out, err := env.run(ctx, "swaymsg", "-r", "-t", "get_tree")
		if err == nil {
			if wins, err := updSwayCollectWindows(out); err == nil {
				if w, ok := updSwayFindWindow(wins, env, selfPID); ok {
					if w.WorkspaceName == wsName {
						return true
					}
					res, err := env.run(ctx, "swaymsg", updSwayMoveArgs(w.PID, wsName)...)
					return err == nil && updSwayCommandOK(res)
				}
			}
		}
		if !updSleepCtx(ctx, env.pollInterval()) {
			return false
		}
	}
}

// ---- Niri ----

type updNiriWindow struct {
	ID          uint64  `json:"id"`
	Title       string  `json:"title"`
	AppID       string  `json:"app_id"`
	PID         *int    `json:"pid"`
	WorkspaceID *uint64 `json:"workspace_id"`
	IsFocused   bool    `json:"is_focused"`
}

type updNiriWorkspace struct {
	ID        uint64 `json:"id"`
	Idx       int    `json:"idx"`
	Name      string `json:"name"`
	Output    string `json:"output"`
	IsActive  bool   `json:"is_active"`
	IsFocused bool   `json:"is_focused"`
}

func updNiriParseWindows(raw string) ([]updNiriWindow, error) {
	var wins []updNiriWindow
	if err := json.Unmarshal([]byte(raw), &wins); err != nil {
		return nil, err
	}
	return wins, nil
}

func updNiriParseWorkspaces(raw string) ([]updNiriWorkspace, error) {
	var wss []updNiriWorkspace
	if err := json.Unmarshal([]byte(raw), &wss); err != nil {
		return nil, err
	}
	return wss, nil
}

func updNiriFindWindow(wins []updNiriWindow, env updLinuxEnv, selfPID int) (updNiriWindow, bool) {
	pick := func(exactOnly bool) (updNiriWindow, bool) {
		var best updNiriWindow
		found := false
		for _, w := range wins {
			if w.PID == nil || *w.PID <= 0 {
				continue
			}
			if exactOnly {
				if *w.PID != selfPID {
					continue
				}
			} else {
				if *w.PID == selfPID || !updIsRelatedPID(env, selfPID, *w.PID, updLooksLikeAlma(w.AppID, w.Title)) {
					continue
				}
			}
			if !found {
				best, found = w, true
				continue
			}
			if (w.WorkspaceID != nil) != (best.WorkspaceID != nil) {
				if w.WorkspaceID != nil {
					best = w
				}
				continue
			}
			if w.IsFocused && !best.IsFocused {
				best = w
			}
		}
		return best, found
	}
	if w, ok := pick(true); ok {
		return w, true
	}
	return pick(false)
}

func updNiriTargetRef(target *updOSWorkspace) string {
	if target == nil {
		return ""
	}
	if name := strings.TrimSpace(target.Name); name != "" {
		return name
	}
	return strings.TrimSpace(target.ID)
}

func updNiriMoveArgs(windowID uint64, ref string) []string {
	args := []string{
		"msg", "action", "move-window-to-workspace",
		"--window-id", strconv.FormatUint(windowID, 10),
		"--focus", "false",
	}
	if strings.HasPrefix(ref, "-") {
		args = append(args, "--")
	}
	return append(args, ref)
}

func updNiriCapture(ctx context.Context, env updLinuxEnv, selfPID int) *updOSWorkspace {
	winOut, err := env.run(ctx, "niri", "msg", "--json", "windows")
	if err != nil {
		return nil
	}
	wins, err := updNiriParseWindows(winOut)
	if err != nil {
		return nil
	}
	w, ok := updNiriFindWindow(wins, env, selfPID)
	if !ok || w.WorkspaceID == nil {
		return nil
	}
	wsOut, err := env.run(ctx, "niri", "msg", "--json", "workspaces")
	if err != nil {
		return nil
	}
	wss, err := updNiriParseWorkspaces(wsOut)
	if err != nil {
		return nil
	}
	for _, ws := range wss {
		if ws.ID != *w.WorkspaceID {
			continue
		}
		idStr := ""
		if ws.Idx > 0 {
			idStr = strconv.Itoa(ws.Idx)
		}
		name := strings.TrimSpace(ws.Name)
		if idStr == "" && name == "" {
			return nil
		}
		return &updOSWorkspace{
			Backend: "niri",
			ID:      idStr,
			Name:    name,
			Output:  strings.TrimSpace(ws.Output),
		}
	}
	return nil
}

func updNiriRestore(ctx context.Context, env updLinuxEnv, selfPID int, target *updOSWorkspace) bool {
	ref := updNiriTargetRef(target)
	if ref == "" {
		return false
	}
	for {
		if ctx.Err() != nil {
			return false
		}
		winOut, err := env.run(ctx, "niri", "msg", "--json", "windows")
		if err == nil {
			if wins, err := updNiriParseWindows(winOut); err == nil {
				if w, ok := updNiriFindWindow(wins, env, selfPID); ok && w.ID > 0 {
					if w.WorkspaceID != nil {
						if wsOut, err := env.run(ctx, "niri", "msg", "--json", "workspaces"); err == nil {
							if wss, err := updNiriParseWorkspaces(wsOut); err == nil {
								for _, ws := range wss {
									if ws.ID != *w.WorkspaceID {
										continue
									}
									if name := strings.TrimSpace(target.Name); name != "" {
										if strings.TrimSpace(ws.Name) == name {
											return true
										}
									} else if idStr := strings.TrimSpace(target.ID); idStr != "" && strconv.Itoa(ws.Idx) == idStr {
										if target.Output == "" || ws.Output == "" || ws.Output == target.Output {
											return true
										}
									}
								}
							}
						}
					}
					_, err := env.run(ctx, "niri", updNiriMoveArgs(w.ID, ref)...)
					return err == nil
				}
			}
		}
		if !updSleepCtx(ctx, env.pollInterval()) {
			return false
		}
	}
}

// ---- X11 / EWMH ----

type updX11Window struct {
	WID        string
	PID        int
	Desktop    uint64
	HasDesktop bool
	Sticky     bool
	Title      string
}

// updX11ParseDesktop parses a non-sticky EWMH _NET_WM_DESKTOP value.
// Sticky desktops (-1 or 0xFFFFFFFF / 4294967295) return (0, false).
func updX11ParseDesktop(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "-") {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 0, 64)
	if err != nil || v >= updX11StickyDesktop {
		return 0, false
	}
	return v, true
}

func updX11IsStickyValue(s string) bool {
	s = strings.TrimSpace(s)
	if s == "-1" {
		return true
	}
	v, err := strconv.ParseUint(s, 0, 64)
	return err == nil && v == updX11StickyDesktop
}

// updX11ParseWmctrl parses `wmctrl -lp` lines: `<wid> <desktop> <pid> <host> <title...>`.
func updX11ParseWmctrl(out string) []updX11Window {
	var wins []updX11Window
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, err := strconv.Atoi(fields[2])
		if err != nil || pid <= 0 {
			continue
		}
		w := updX11Window{WID: fields[0], PID: pid}
		if len(fields) >= 5 {
			w.Title = strings.Join(fields[4:], " ")
		}
		if updX11IsStickyValue(fields[1]) {
			w.Sticky = true
		} else if d, ok := updX11ParseDesktop(fields[1]); ok {
			w.Desktop, w.HasDesktop = d, true
		}
		wins = append(wins, w)
	}
	return wins
}

// updX11ParseClientList parses `xprop -root _NET_CLIENT_LIST`.
func updX11ParseClientList(out string) []string {
	idx := strings.IndexByte(out, '#')
	if idx < 0 {
		return nil
	}
	var ids []string
	for _, part := range strings.Split(out[idx+1:], ",") {
		id := strings.TrimSpace(part)
		if strings.HasPrefix(id, "0x") || strings.HasPrefix(id, "0X") {
			ids = append(ids, id)
		}
	}
	return ids
}

// updX11ParseXprop parses output from `xprop -id <wid> _NET_WM_PID _NET_WM_DESKTOP`.
func updX11ParseXprop(out string) (pid int, hasPID bool, desktop uint64, hasDesktop bool, sticky bool) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch {
		case strings.HasPrefix(k, "_NET_WM_PID"):
			if p, err := strconv.Atoi(v); err == nil && p > 0 {
				pid, hasPID = p, true
			}
		case strings.HasPrefix(k, "_NET_WM_DESKTOP"):
			if updX11IsStickyValue(v) {
				sticky = true
			} else if d, ok := updX11ParseDesktop(v); ok {
				desktop, hasDesktop = d, true
			}
		}
	}
	return pid, hasPID, desktop, hasDesktop, sticky
}

func updX11PickBest(wins []updX11Window, match func(updX11Window) bool) (updX11Window, bool) {
	var best updX11Window
	found := false
	for _, w := range wins {
		if !match(w) {
			continue
		}
		if !found {
			best, found = w, true
			continue
		}
		// Prefer a window with a concrete (non-sticky) desktop assignment.
		wConcrete := w.HasDesktop && !w.Sticky
		bConcrete := best.HasDesktop && !best.Sticky
		if wConcrete && !bConcrete {
			best = w
		}
	}
	return best, found
}

func updX11FindWindow(ctx context.Context, env updLinuxEnv, selfPID int) (updX11Window, bool) {
	// Fast path 1: `wmctrl -lp` (single IPC call returning wid + desktop + pid).
	if out, err := env.run(ctx, "wmctrl", "-lp"); err == nil {
		wins := updX11ParseWmctrl(out)
		if w, ok := updX11PickBest(wins, func(w updX11Window) bool { return w.PID == selfPID }); ok {
			return w, true
		}
		if w, ok := updX11PickBest(wins, func(w updX11Window) bool {
			return updIsRelatedPID(env, selfPID, w.PID, updLooksLikeAlma(w.Title))
		}); ok {
			return w, true
		}
		// wmctrl succeeded and listed all EWMH windows; no match yet.
		return updX11Window{}, false
	}

	// Fast path 2: `xdotool search --onlyvisible --pid <pid>` + `xprop`.
	pidStr := strconv.Itoa(selfPID)
	if out, err := env.run(ctx, "xdotool", "search", "--onlyvisible", "--pid", pidStr); err == nil {
		if wids := strings.Fields(out); len(wids) > 0 {
			var stickyFallback *updX11Window
			var first *updX11Window
			for _, wid := range wids {
				if ctx.Err() != nil {
					return updX11Window{}, false
				}
				w := updX11Window{WID: wid, PID: selfPID}
				if xout, err := env.run(ctx, "xprop", "-id", wid, "_NET_WM_DESKTOP"); err == nil {
					_, _, d, hasD, sticky := updX11ParseXprop(xout)
					w.Desktop, w.HasDesktop, w.Sticky = d, hasD, sticky
				}
				if w.HasDesktop && !w.Sticky {
					return w, true
				}
				if w.Sticky && stickyFallback == nil {
					cp := w
					stickyFallback = &cp
				}
				if first == nil {
					cp := w
					first = &cp
				}
			}
			if stickyFallback != nil {
				return *stickyFallback, true
			}
			if first != nil {
				return *first, true
			}
		}
	}

	// Fallback path 3: `xprop -root _NET_CLIENT_LIST` + per-window `_NET_WM_PID _NET_WM_DESKTOP`.
	listOut, err := env.run(ctx, "xprop", "-root", "_NET_CLIENT_LIST")
	if err != nil {
		return updX11Window{}, false
	}
	var exactBest *updX11Window
	var relatedBest *updX11Window
	for _, wid := range updX11ParseClientList(listOut) {
		if ctx.Err() != nil {
			return updX11Window{}, false
		}
		xout, err := env.run(ctx, "xprop", "-id", wid, "_NET_WM_PID", "_NET_WM_DESKTOP")
		if err != nil {
			continue
		}
		pid, hasPID, d, hasD, sticky := updX11ParseXprop(xout)
		if !hasPID {
			continue
		}
		w := updX11Window{WID: wid, PID: pid, Desktop: d, HasDesktop: hasD, Sticky: sticky}
		if pid == selfPID {
			if w.HasDesktop && !w.Sticky {
				return w, true
			}
			if exactBest == nil {
				cp := w
				exactBest = &cp
			}
			continue
		}
		if updIsRelatedPID(env, selfPID, pid, false) {
			if relatedBest == nil || (w.HasDesktop && !w.Sticky && (!relatedBest.HasDesktop || relatedBest.Sticky)) {
				cp := w
				relatedBest = &cp
			}
		}
	}
	if exactBest != nil {
		return *exactBest, true
	}
	if relatedBest != nil {
		return *relatedBest, true
	}
	return updX11Window{}, false
}

func updX11Capture(ctx context.Context, env updLinuxEnv, selfPID int) *updOSWorkspace {
	w, ok := updX11FindWindow(ctx, env, selfPID)
	if !ok || w.Sticky || !w.HasDesktop {
		return nil
	}
	return &updOSWorkspace{
		Backend: "x11",
		ID:      strconv.FormatUint(w.Desktop, 10),
	}
}

func updX11Restore(ctx context.Context, env updLinuxEnv, selfPID int, target *updOSWorkspace) bool {
	wantDesktop, ok := updX11ParseDesktop(target.ID)
	if !ok {
		return false
	}
	deskStr := strconv.FormatUint(wantDesktop, 10)
	for {
		if ctx.Err() != nil {
			return false
		}
		if w, found := updX11FindWindow(ctx, env, selfPID); found && w.WID != "" {
			if w.HasDesktop && !w.Sticky && w.Desktop == wantDesktop {
				return true
			}
			// Silent EWMH move: sets _NET_WM_DESKTOP without activating/focusing.
			if _, err := env.run(ctx, "wmctrl", "-i", "-r", w.WID, "-t", deskStr); err == nil {
				return true
			}
			if _, err := env.run(ctx, "xdotool", "set_desktop_for_window", w.WID, deskStr); err == nil {
				return true
			}
			return false
		}
		if !updSleepCtx(ctx, env.pollInterval()) {
			return false
		}
	}
}

// ---- Windows Virtual Desktop shared GUID & state machine ----

// updWinGUID matches the binary layout of Win32 GUID / CLSID / IID.
type updWinGUID struct {
	D1     uint32
	D2, D3 uint16
	D4     [8]byte
}

func (g updWinGUID) IsZero() bool {
	return g.D1 == 0 && g.D2 == 0 && g.D3 == 0 && g.D4 == [8]byte{}
}

func (g updWinGUID) String() string {
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.D1, g.D2, g.D3,
		g.D4[0], g.D4[1],
		g.D4[2], g.D4[3], g.D4[4], g.D4[5], g.D4[6], g.D4[7])
}

// updParseWinGUID parses a canonical GUID string (with or without braces,
// case-insensitive). Zero GUIDs are rejected.
func updParseWinGUID(s string) (updWinGUID, bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	parts := strings.Split(s, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 || len(parts[2]) != 4 || len(parts[3]) != 4 || len(parts[4]) != 12 {
		return updWinGUID{}, false
	}
	d1, err1 := strconv.ParseUint(parts[0], 16, 32)
	d2, err2 := strconv.ParseUint(parts[1], 16, 16)
	d3, err3 := strconv.ParseUint(parts[2], 16, 16)
	d4a, err4 := hex.DecodeString(parts[3])
	d4b, err5 := hex.DecodeString(parts[4])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil || len(d4a) != 2 || len(d4b) != 6 {
		return updWinGUID{}, false
	}
	var g updWinGUID
	g.D1 = uint32(d1)
	g.D2 = uint16(d2)
	g.D3 = uint16(d3)
	copy(g.D4[0:2], d4a)
	copy(g.D4[2:8], d4b)
	if g.IsZero() {
		return updWinGUID{}, false
	}
	return g, true
}

// updWinVDesktopOps injects HWND discovery and IVirtualDesktopManager calls
// so Windows capture/restore logic is unit-testable on any OS.
type updWinVDesktopOps struct {
	FindMainHWND  func(hint uintptr, requireVisible bool) uintptr
	GetDesktopID  func(hwnd uintptr) (updWinGUID, bool)
	MoveToDesktop func(hwnd uintptr, id updWinGUID) error
	PollInterval  time.Duration
}

func updWinCaptureWith(ops updWinVDesktopOps, winHandle uintptr) *updOSWorkspace {
	if ops.FindMainHWND == nil || ops.GetDesktopID == nil {
		return nil
	}
	hwnd := ops.FindMainHWND(winHandle, false)
	if hwnd == 0 {
		return nil
	}
	guid, ok := ops.GetDesktopID(hwnd)
	if !ok || guid.IsZero() {
		return nil
	}
	return &updOSWorkspace{
		Backend: "windows",
		ID:      guid.String(),
	}
}

func updWinRestoreWith(ctx context.Context, ops updWinVDesktopOps, target *updOSWorkspace, winHandle uintptr) bool {
	if ops.FindMainHWND == nil || ops.GetDesktopID == nil || ops.MoveToDesktop == nil {
		return false
	}
	wantGUID, ok := updParseWinGUID(target.ID)
	if !ok {
		return false
	}
	interval := ops.PollInterval
	if interval <= 0 {
		interval = updOSWorkspacePollInterval
	}
	for {
		if ctx.Err() != nil {
			return false
		}
		hwnd := ops.FindMainHWND(winHandle, true)
		if hwnd != 0 {
			curGUID, gotCur := ops.GetDesktopID(hwnd)
			if gotCur && curGUID == wantGUID {
				return true
			}
			if err := ops.MoveToDesktop(hwnd, wantGUID); err == nil {
				return true
			}
			// If the window already has a valid desktop ID and MoveToDesktop
			// failed, the saved virtual desktop GUID likely no longer exists.
			if gotCur && !curGUID.IsZero() {
				return false
			}
		}
		if !updSleepCtx(ctx, interval) {
			return false
		}
	}
}
