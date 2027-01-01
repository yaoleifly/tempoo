package acpsession

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// acp-dispose.ts and acp-turn-processes.ts: an ACP agent is a process tree
// (npm exec → codex-acp → codex app-server → …). Disposing takes the whole
// tree, read before anything is signalled; Stop takes the commands started
// during the turn and leaves the agent's own long-lived processes alone.

// ProcessInfo is one ps / Win32 process-table row (Pgid is 0 on Windows or
// when ps was not asked for it; CmdLine is populated lazily when available).
type ProcessInfo struct {
	Pid, Ppid, Pgid int
	Comm            string
	CmdLine         string
}

// Signal names what is sent: "SIGTERM" or "SIGKILL"; a negative pid is a
// process group.
type Signal string

const (
	SIGTERM Signal = "SIGTERM"
	SIGKILL Signal = "SIGKILL"
)

var (
	psPairRE     = lazyre.New(`^(\d+)\s+(\d+)$`)
	psDetailedRE = lazyre.New(`^(\d+)\s+(\d+)\s+(\d+)\s+(.+)$`)
)

// ParsePsTable is parsePsTable (`ps -A -o pid=,ppid=`).
func ParsePsTable(out string) []ProcessInfo {
	var rows []ProcessInfo
	for _, line := range strings.Split(out, "\n") {
		if m := psPairRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			pid, _ := strconv.Atoi(m[1])
			ppid, _ := strconv.Atoi(m[2])
			rows = append(rows, ProcessInfo{Pid: pid, Ppid: ppid})
		}
	}
	return rows
}

// ParsePsDetailed is parsePsDetailed (`ps -A -o pid=,ppid=,pgid=,comm=`).
func ParsePsDetailed(out string) []ProcessInfo {
	var rows []ProcessInfo
	for _, line := range strings.Split(out, "\n") {
		if m := psDetailedRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			pid, _ := strconv.Atoi(m[1])
			ppid, _ := strconv.Atoi(m[2])
			pgid, _ := strconv.Atoi(m[3])
			rows = append(rows, ProcessInfo{Pid: pid, Ppid: ppid, Pgid: pgid, Comm: strings.TrimSpace(m[4])})
		}
	}
	return rows
}

func runPs(format string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", format).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// ListProcesses is defaultListProcesses (POSIX ps; native Win32 snapshot on Windows).
func ListProcesses() []ProcessInfo {
	if isWindows {
		return listWindowsProcesses()
	}
	return ParsePsTable(runPs("pid=,ppid="))
}

// ListProcessesDetailed is listProcessesDetailed (POSIX ps; native Win32 snapshot on Windows).
func ListProcessesDetailed() []ProcessInfo {
	if isWindows {
		return listWindowsProcesses()
	}
	return ParsePsDetailed(runPs("pid=,ppid=,pgid=,comm="))
}

// DescendantsOf is descendantsOf: every descendant of root, breadth first.
func DescendantsOf(root int, table []ProcessInfo) []int {
	children := map[int][]int{}
	for _, p := range table {
		if p.Pid != p.Ppid {
			children[p.Ppid] = append(children[p.Ppid], p.Pid)
		}
	}
	out := []int{}
	seen := map[int]bool{root: true}
	queue := []int{root}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, c := range children[next] {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
				queue = append(queue, c)
			}
		}
	}
	return out
}

var commandRoots = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "tcsh": true, "csh": true, "nu": true, "pwsh": true, "sandbox-exec": true, "codex-linux-sandbox": true}

var windowsCommandRoots = map[string]bool{
	"cmd.exe": true, "powershell.exe": true, "pwsh.exe": true,
	"bash.exe": true, "sh.exe": true, "zsh.exe": true, "fish.exe": true,
	"nu.exe": true, "wsl.exe": true, "git-bash.exe": true, "mintty.exe": true,
}

var windowsConsolePlumbing = map[string]bool{
	"conhost.exe": true, "openconsole.exe": true, "csrss.exe": true,
	"werfault.exe": true, "dllhost.exe": true, "fontdrvhost.exe": true,
}

var agentInfraComms = map[string]bool{
	"node": true, "node.exe": true,
	"codex": true, "codex.exe": true, "codex-acp": true, "codex-acp.exe": true,
	"codex-code-mode-host": true, "codex-code-mode-host.exe": true,
	"claude": true, "claude.exe": true, "claude-code": true, "claude-code.exe": true,
	"claude-agent-acp": true, "claude-agent-acp.exe": true,
	"claude-code-acp": true, "claude-code-acp.exe": true,
	"agy": true, "agy.exe": true, "agy-acp": true, "agy-acp.exe": true,
	"antigravity": true, "antigravity.exe": true,
	"magpie": true, "magpie.exe": true,
	"npm": true, "npx": true,
	"conhost": true, "conhost.exe": true, "openconsole": true, "openconsole.exe": true,
}

func isAgentInfraComm(baseLower string) bool {
	return agentInfraComms[baseLower] || strings.HasPrefix(baseLower, "language_server_")
}

var windowsNodeInfraMarkers = []string{
	"node_repl", "code-mode-host", "codex-acp", "claude-code-acp",
	"claude-agent-acp", "@anthropic-ai/claude-code", "acp_tool_proxy_port",
	"mcp protocol version", "tool-proxy", "mcp-server", "@mcpc-tech/acp-ai-provider",
}

func baseNameCrossPlatform(comm string) string {
	s := strings.TrimSpace(comm)
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimPrefix(s, "-")
}

// IsCommandRoot is isCommandRoot: a shell (a login shell shows as "-zsh")
// or codex's sandbox wrapper.
func IsCommandRoot(comm string) bool {
	return commandRoots[strings.TrimPrefix(filepath.Base(comm), "-")]
}

func isWindowsAgentInfra(baseLower string, p ProcessInfo, queryCmd func(int) string) bool {
	if baseLower != "node.exe" {
		return isAgentInfraComm(baseLower)
	}
	cmd := p.CmdLine
	if cmd == "" && queryCmd != nil {
		cmd = queryCmd(p.Pid)
	}
	if cmd == "" {
		return false
	}
	lower := strings.ToLower(cmd)
	for _, marker := range windowsNodeInfraMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// BackgroundProcesses returns the roots of active turn-spawned background
// worker processes still alive under agentPid that were not present in
// sessionBaseline (ignoring OS console plumbing and agent internal helpers).
func BackgroundProcesses(goos string, agentPid int, baseline map[int]bool, table []ProcessInfo) []ProcessInfo {
	return backgroundProcessesWithCmdLine(goos, agentPid, baseline, table, queryWindowsCmdLine)
}

func backgroundProcessesWithCmdLine(goos string, agentPid int, baseline map[int]bool, table []ProcessInfo, queryCmd func(int) string) []ProcessInfo {
	if agentPid <= 0 || baseline == nil || len(table) == 0 {
		return nil
	}
	byPid := make(map[int]ProcessInfo, len(table))
	for _, p := range table {
		byPid[p.Pid] = p
	}
	var fresh []int
	for _, pid := range DescendantsOf(agentPid, table) {
		if !baseline[pid] {
			fresh = append(fresh, pid)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	leadsOwnGroup := func(p ProcessInfo) bool {
		if p.Pgid <= 0 || p.Pgid != p.Pid {
			return false
		}
		parent, ok := byPid[p.Ppid]
		return !ok || p.Pgid != parent.Pgid
	}
	inDifferentGroup := func(p ProcessInfo) bool {
		if p.Pgid <= 0 {
			return false
		}
		parent, ok := byPid[p.Ppid]
		return ok && parent.Pgid > 0 && p.Pgid != parent.Pgid
	}
	covered := map[int]bool{}
	var roots []ProcessInfo
	for _, pid := range fresh {
		if covered[pid] {
			continue
		}
		p, ok := byPid[pid]
		if !ok {
			continue
		}
		isBg := false
		if goos == "windows" {
			baseLower := strings.ToLower(baseNameCrossPlatform(p.Comm))
			switch {
			case baseLower == "" || windowsConsolePlumbing[baseLower]:
				isBg = false
			case windowsCommandRoots[baseLower]:
				isBg = true
			case isWindowsAgentInfra(baseLower, p, queryCmd):
				isBg = false
			default:
				isBg = true
			}
		} else {
			base := baseNameCrossPlatform(p.Comm)
			switch {
			case IsCommandRoot(p.Comm) || leadsOwnGroup(p) || inDifferentGroup(p):
				isBg = true
			case base == "" || isAgentInfraComm(strings.ToLower(base)):
				isBg = false
			default:
				isBg = true
			}
		}
		if !isBg {
			continue
		}
		roots = append(roots, p)
		covered[pid] = true
		for _, desc := range DescendantsOf(pid, table) {
			covered[desc] = true
		}
	}
	return roots
}

// AgentTree is agentTree: the baseline a turn is measured from.
func AgentTree(agentPid int, table []ProcessInfo) map[int]bool {
	set := map[int]bool{agentPid: true}
	for _, p := range DescendantsOf(agentPid, table) {
		set[p] = true
	}
	return set
}

// TurnCommandPlan is TurnCommandPlan.
type TurnCommandPlan struct {
	Roots  []ProcessInfo
	Pids   []int
	Groups []int
}

// TurnCommands is turnCommands: processes new since the baseline whose
// parent is not new, that are a shell or lead a process group of their own;
// ownPgid (Alma's, shared with the agent) is never signalled as a group.
func TurnCommands(agentPid int, baseline map[int]bool, table []ProcessInfo, ownPgid int) TurnCommandPlan {
	byPid := map[int]ProcessInfo{}
	for _, p := range table {
		byPid[p.Pid] = p
	}
	var fresh []int
	freshSet := map[int]bool{}
	for _, pid := range DescendantsOf(agentPid, table) {
		if !baseline[pid] {
			fresh = append(fresh, pid)
			freshSet[pid] = true
		}
	}
	leadsOwnGroup := func(p ProcessInfo) bool {
		parent, ok := byPid[p.Ppid]
		return p.Pgid == p.Pid && (!ok || p.Pgid != parent.Pgid)
	}
	plan := TurnCommandPlan{Roots: []ProcessInfo{}, Pids: []int{}, Groups: []int{}}
	for _, pid := range fresh {
		p := byPid[pid]
		if !freshSet[p.Ppid] && (IsCommandRoot(p.Comm) || leadsOwnGroup(p)) {
			plan.Roots = append(plan.Roots, p)
		}
	}
	seen := map[int]bool{}
	for _, r := range plan.Roots {
		for _, pid := range append([]int{r.Pid}, DescendantsOf(r.Pid, table)...) {
			if !seen[pid] {
				seen[pid] = true
				plan.Pids = append(plan.Pids, pid)
			}
		}
		if r.Pgid == r.Pid && r.Pgid > 1 && r.Pgid != ownPgid {
			plan.Groups = append(plan.Groups, r.Pgid)
		}
	}
	return plan
}

// KillDeps carries the injectable parts of the kills.
type KillDeps struct {
	Signal func(pid int, sig Signal) error // default: the OS
	Grace  time.Duration                   // 0 = 2s; negative = no SIGKILL follow-up
	Log    func(string)
	After  func(time.Duration, func()) // default time.AfterFunc
}

func (d KillDeps) fill() KillDeps {
	if d.Signal == nil {
		d.Signal = osSignal
	}
	if d.Grace == 0 {
		d.Grace = 2 * time.Second
	}
	if d.Log == nil {
		d.Log = func(string) {}
	}
	if d.After == nil {
		d.After = func(t time.Duration, f func()) { time.AfterFunc(t, f) }
	}
	return d
}

// KillTurnCommands is killTurnCommands: SIGTERM the groups then every pid,
// SIGKILL what is left after the grace. Returns how many were signalled.
func KillTurnCommands(plan TurnCommandPlan, deps KillDeps) int {
	d := deps.fill()
	if len(plan.Pids) == 0 && len(plan.Groups) == 0 {
		return 0
	}
	fire := func(sig Signal) int {
		n := 0
		for _, g := range plan.Groups {
			if d.Signal(-g, sig) == nil {
				n++
			}
		}
		for _, p := range plan.Pids {
			if d.Signal(p, sig) == nil {
				n++
			}
		}
		return n
	}
	names := make([]string, len(plan.Roots))
	for i, r := range plan.Roots {
		names[i] = fmt.Sprintf("%d %s", r.Pid, filepath.Base(r.Comm))
	}
	d.Log(fmt.Sprintf("[ACP] Stop → killing the turn's command(s): %s (%d process(es))", strings.Join(names, ", "), len(plan.Pids)))
	n := fire(SIGTERM)
	if d.Grace > 0 {
		d.After(d.Grace, func() { fire(SIGKILL) })
	}
	return n
}

// KillPlan is planAcpKill: the Windows tree kill, or nil where the
// platform kills by signal.
func KillPlan(goos string, pid int) []string {
	if pid <= 0 || goos != "windows" {
		return nil
	}
	return []string{"taskkill", "/pid", strconv.Itoa(pid), "/T", "/F"}
}

// DisposeDeps is DisposeDeps.
type DisposeDeps struct {
	KillDeps
	GOOS          string // default runtime.GOOS
	Run           func(argv []string)
	ListProcesses func() []ProcessInfo
	// OwnPgid is Alma's own process group (never signalled as a group; default osOwnPgid()).
	OwnPgid int
	// Immediate: app quit — SIGKILL the tree now.
	Immediate bool
}

// DisposeAgent is disposeAcpProvider: the tree is read before forceCleanup
// (which SIGTERMs the direct child, after which its children are
// reparented), then every descendant (and the agent's own Setsid process
// group, if it leads one distinct from Alma's) is signalled; once more with
// SIGKILL after the grace. On Windows forceCleanup ends the direct child at
// once, and taskkill /T finds nothing below a pid that is gone, so taskkill
// goes first and is waited for. Best-effort throughout.
func DisposeAgent(pid int, forceCleanup func(), deps DisposeDeps) {
	d := deps.KillDeps.fill()
	goos := deps.GOOS
	if goos == "" {
		goos = runtimeGOOS
	}
	list := deps.ListProcesses
	if list == nil {
		list = ListProcessesDetailed
	}
	ownPgid := deps.OwnPgid
	if ownPgid == 0 {
		ownPgid = osOwnPgid()
	}
	plan := KillPlan(goos, pid)
	var descendants []int
	ownGroup := false
	if pid > 0 && plan == nil {
		table := list()
		descendants = DescendantsOf(pid, table)
		if pid > 1 && pid != ownPgid {
			seen := make(map[int]bool, len(descendants)+1)
			seen[pid] = true
			for _, desc := range descendants {
				seen[desc] = true
			}
			for _, p := range table {
				if p.Pgid == pid {
					ownGroup = true
					if p.Pid > 0 && !seen[p.Pid] {
						seen[p.Pid] = true
						descendants = append(descendants, p.Pid)
					}
				}
			}
		}
	}
	if plan != nil {
		d.Log(fmt.Sprintf("[ACP] killing agent tree pid=%d", pid))
		run := deps.Run
		if run == nil {
			run = defaultRun
		}
		run(plan)
	}
	if forceCleanup != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					d.Log(fmt.Sprintf("[ACP] forceCleanup threw: %v", r))
				}
			}()
			forceCleanup()
		}()
	}
	if plan != nil || pid <= 0 {
		return
	}
	tree := append([]int{pid}, descendants...)
	if len(descendants) > 0 {
		d.Log(fmt.Sprintf("[ACP] killing agent tree pid=%d (+%d descendants)", pid, len(descendants)))
	}
	if deps.Immediate {
		if ownGroup {
			_ = d.Signal(-pid, SIGKILL)
		}
		for _, t := range tree {
			_ = d.Signal(t, SIGKILL)
		}
		return
	}
	if ownGroup {
		_ = d.Signal(-pid, SIGTERM)
	}
	for _, t := range descendants {
		_ = d.Signal(t, SIGTERM)
	}
	if d.Grace <= 0 {
		return
	}
	d.After(d.Grace, func() {
		killed := 0
		if ownGroup {
			_ = d.Signal(-pid, SIGKILL)
		}
		for _, t := range tree {
			if d.Signal(t, SIGKILL) == nil {
				killed++
			}
		}
		if killed > 0 {
			d.Log(fmt.Sprintf("[ACP] %d agent process(es) of pid=%d outlived SIGTERM — SIGKILLed", killed, pid))
		}
	})
}

// defaultRun runs the tree kill and waits for it, 3 seconds at most: what
// comes next kills the direct child.
func defaultRun(argv []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	hideWindow(cmd)
	if err := cmd.Start(); err != nil {
		log.Printf("[ACP] %s: %v", argv[0], err)
		return
	}
	_ = cmd.Wait() // exit 128: already gone
}
