package herdr

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// HerdrCoreSource (core-source.ts): herdr-core and Herdr.app as the old
// herdr's API. This is its snapshot side: the terminals hc lists, with the
// agents, sessions and statuses found for them, in the old herdr's shape;
// the other machines hc is connected to, looked at; and the background
// reads and process lists the parts (CoreClaude, CoreSessions, CoreStatus)
// ask for, carried out through hc and the system.

// CoreCaller is what CoreSource asks hc through (CoreClient).
type CoreCaller interface {
	Call(method string, params any, timeout time.Duration) (any, error)
}

// CoreSourceOptions is core-source.ts CoreSourceOptions, and what a test
// stands in for.
type CoreSourceOptions struct {
	// Home: "" is the user's.
	Home string
	// AppSocket is Herdr.app's socket; its folder holds view.json. "":
	// $HERDR_APP_HOME, else ~/.config/herdr-app, herdr-app.sock.
	AppSocket string
	// Windows is process.platform === 'win32'.
	Windows bool
	// ClaudeConfigDirs: nil is the running Claudes' (asked for every 30 s).
	ClaudeConfigDirs func() []string
	// Processes is the process list; nil is ps (PowerShell on Windows).
	Processes func() (*Processes, error)
	// ProcessFolder is the folder process pid works in, "" when not known;
	// nil: processFolder. Asked on Windows only.
	ProcessFolder func(pid int) string
	// Codex finds each Codex pane's thread; nil is a CodexSessionFinder
	// for Home (on Windows, the Codexes under terminals' shells).
	Codex CodexFinder
	// MachineExec runs a line on another machine; nil is hc's machine.exec.
	MachineExec MachineExec
	// MirrorDir is where other machines' transcripts are copied; "": the
	// temp folder's alma-herdr-machines.
	MirrorDir string
	// AskStart asks when a pi process began (AskPiStart).
	AskStart func(windows bool, pid float64) (string, bool)
	// ProcessEnv is CoreSessionsDeps' ProcessEnv; nil reads none.
	ProcessEnv func(pid int, names ...string) map[string]string
	// Go runs what Node does once a promise settles; nil: a goroutine.
	Go func(func())
	// Alive is process.kill(pid, 0) succeeding; nil: herdrtranscript.PidAlive.
	Alive func(pid float64) bool
	// Now is Date.now(); nil: the clock.
	Now func() float64
	// Hex is hex(), the ids of new workspaces and tabs; nil: random.
	Hex func() string
	// AppRunning is whether Herdr.app is open; nil: its socket answers.
	AppRunning func() bool
	// Sleep is sleep(ms), agent.start's and agent.prompt's waits; nil:
	// time.Sleep.
	Sleep func(ms int)
	// BeforeLocalShell runs before openShell spawns a new local terminal
	// (macOS: waits for an in-flight core repair or moves a non-GUI core
	// into Aqua so new terminals inherit Keychain access).
	BeforeLocalShell func()
}

// CoreSource is HerdrCoreSource.
type CoreSource struct {
	client   CoreCaller
	opts     CoreSourceOptions
	home     string
	appSock  string
	exec     MachineExec
	Claude   *CoreClaude
	Sessions *CoreSessions
	Status   *CoreStatus
	// Far is the sleeping chats of the other computers hc is connected to.
	Far *FarSleep

	mu sync.Mutex
	// machines: the other machines hc is connected to, in the order first seen.
	machines     map[string]*RemoteMachine
	machineOrder []string
	// wslNames: hc's machines that are WSL distros; machinesListed, every
	// machine machine.list named when last asked (noteWslMachines).
	wslNames         map[string]bool
	machinesListed   map[string]bool
	machinesListedAt time.Time
	// lastTerminals: each terminal's agent pid, from the last snapshot.
	lastTerminals map[string]float64
	// localTerminals: this machine's terminals in the last snapshot.
	localTerminals []*jsonx.Object
	features       *coreFeatures
	// wslMachines: hc's machine for each WSL distro, by distro.
	wslMachines map[string]*wslMachineEntry
	// panePerms: live claude/codex permission_mode inferred from terminal argv.
	panePerms    map[string]string
	startedPerms map[string]startedPerm
	// accounts: the person's further logins (nil: none); paneAccounts, the
	// one each terminal's label names.
	accounts         *AgentAccounts
	paneAccounts     map[string]string
	claudeSetPerms   map[string]startedPerm
	beforeLocalShell func()
	outOfPtys        func() int

	typing coreTyping
	procs  procLoad

	// What hc last answered Snapshot, parsed.
	keptList, keptLayout keptAnswer

	// view is view.json as seen() last read it.
	view struct {
		fi    os.FileInfo
		at    float64
		terms map[string]bool
	}
}

type startedPerm struct {
	mode string
	at   float64
}

type coreFeatures struct {
	at   float64
	done chan struct{}
	list []string
}

// NewCoreSource is new HerdrCoreSource(client, options).
func NewCoreSource(client CoreCaller, opts CoreSourceOptions) *CoreSource {
	if opts.ProcessFolder == nil {
		opts.ProcessFolder = processFolder
	}
	s := &CoreSource{
		client:           client,
		opts:             opts,
		machines:         map[string]*RemoteMachine{},
		lastTerminals:    map[string]float64{},
		panePerms:        map[string]string{},
		startedPerms:     map[string]startedPerm{},
		beforeLocalShell: opts.BeforeLocalShell,
	}
	s.typing.typedAt, s.typing.started, s.typing.shellScreens = map[string]float64{}, map[string]string{}, map[string]shellScreen{}
	s.typing.startedAt, s.typing.piKeepers = map[string]float64{}, map[string]float64{}
	s.typing.goalAsk = map[string]float64{}
	s.home = opts.Home
	if s.home == "" {
		s.home, _ = os.UserHomeDir()
	}
	s.appSock = opts.AppSocket
	if s.appSock == "" {
		dir := os.Getenv("HERDR_APP_HOME")
		if dir == "" {
			dir = filepath.Join(s.home, ".config", "herdr-app")
		}
		s.appSock = filepath.Join(dir, "herdr-app.sock")
	}
	s.exec = opts.MachineExec
	if s.exec == nil {
		s.exec = s.hcExec
	}
	s.Far = newFarSleep(s.exec, s.now, s.async)
	label := func(address string, labels *jsonx.Object) {
		s.async(func() {
			_, _ = s.client.Call("terminal.label", obj("terminal", address, "labels", labels), 3*time.Second)
		})
	}
	var askDirs func()
	if opts.ClaudeConfigDirs == nil && !opts.Windows {
		askDirs = func() {
			s.async(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				s.Claude.SetProcessDirs(herdrtranscript.ClaudeProcessConfigDirs(ctx))
			})
		}
	}
	var alive func(pid int) bool
	if opts.Alive != nil {
		alive = func(pid int) bool { return opts.Alive(float64(pid)) }
	}
	s.Claude = NewCoreClaude(CoreClaudeDeps{
		Home:           s.home,
		EnvDir:         os.Getenv("CLAUDE_CONFIG_DIR"),
		Windows:        opts.Windows,
		ConfigDirs:     opts.ClaudeConfigDirs,
		AskProcesses:   s.askProcesses,
		AskProcessDirs: askDirs,
		ReadScreen: func(address string) {
			s.readScreen(address, s.Claude.ScreenRead)
		},
		Label: label,
		Alive: alive,
		Now:   opts.Now,
	})
	codex := opts.Codex
	if codex == nil {
		d := herdrtranscript.CodexSessionFinderDeps{Home: s.home, Now: opts.Now}
		if opts.Windows {
			// On Windows no pgrep or ps sees a Codex: it is the process
			// under a terminal's shell in the last process list.
			d.Processes = func() ([]herdrtranscript.CodexProcess, error) { return s.codexUnderShells(), nil }
		}
		codex = herdrtranscript.NewCodexSessionFinder(d)
	}
	askStart := opts.AskStart
	if askStart == nil {
		askStart = AskPiStart
	}
	pidAlive := opts.Alive
	if pidAlive == nil {
		pidAlive = func(pid float64) bool { return herdrtranscript.PidAlive(int(pid)) }
	}
	codeBuddy := NewCoreCodeBuddy(herdrtranscript.CodeBuddyHome(os.Getenv("CODEBUDDY_CONFIG_DIR"), s.home), s.now)
	codeBuddy.PidOf = func(t *jsonx.Object) int {
		if opts.Windows { // the shell is all hc names there
			pid, _, _ := s.Claude.AgentUnderShell(t)
			return pid
		}
		return pidOrFg(t)
	}
	s.Sessions = NewCoreSessions(CoreSessionsDeps{
		Home:      s.home,
		Windows:   opts.Windows,
		Claude:    s.Claude,
		Codex:     codex,
		CodeBuddy: codeBuddy,
		Machines:  s.namedMachines,
		ReadPiScreen: func(address string) {
			s.readScreen(address, s.Sessions.PiScreenRead)
		},
		AskStart: func(pid float64) {
			s.async(func() {
				out, failed := askStart(s.opts.Windows, pid)
				s.Sessions.PiStartAnswer(pid, out, failed)
			})
		},
		Label:      label,
		PidAlive:   pidAlive,
		ProcessEnv: opts.ProcessEnv,
		Now:        opts.Now,
	})
	s.Status = NewCoreStatus(CoreStatusDeps{
		Home:      s.home,
		Windows:   opts.Windows,
		Claude:    s.Claude,
		Sessions:  s.Sessions,
		CodeBuddy: codeBuddy,
		ReadScreen: func(address string) {
			s.readScreen(address, s.Status.ScreenRead)
		},
		Now: opts.Now,
	})
	return s
}

func (s *CoreSource) now() float64 {
	if s.opts.Now != nil {
		return s.opts.Now()
	}
	return float64(time.Now().UnixMilli())
}

func (s *CoreSource) async(f func()) {
	if s.opts.Go != nil {
		s.opts.Go(f)
		return
	}
	go f()
}

// readScreen asks hc for a terminal's screen in the background and hands
// it to answer; a read that fails is no answer.
func (s *CoreSource) readScreen(address string, answer func(address, text string)) {
	s.async(func() {
		r, err := s.client.Call("terminal.read", map[string]any{"terminal": address, "lines": 0}, 3*time.Second)
		if err != nil {
			return
		}
		text, _ := strAt(objOf(r), "text")
		answer(address, text)
	})
}

// windowsPS is WINDOWS_PS: pid, parent, start (ms) and command line,
// tab-separated. The format string is in double quotes: PowerShell reads
// `t as a tab only there.
const windowsPS = "[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-CimInstance Win32_Process | ForEach-Object { \"{0}`t{1}`t{2}`t{3}\" -f $_.ProcessId, $_.ParentProcessId, $(if ($_.CreationDate) { [DateTimeOffset]::new($_.CreationDate).ToUnixTimeMilliseconds() } else { 0 }), $_.CommandLine }"

// ListProcesses is listProcesses: the processes running, from native Win32
// APIs on Windows (proclist_windows.go), the kernel on macOS
// (proclist_native.go) and ps elsewhere.
func ListProcesses(windows bool, now float64) (*Processes, error) {
	if windows {
		return listWindowsProcesses(nil)
	}
	if p, ok := nativeProcesses(); ok {
		return p, nil
	}
	return psProcesses(now)
}

// psProcesses is the list from `ps -A`.
func psProcesses(now float64) (*Processes, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-A", "-ww", "-o", "pid=,ppid=,etime=,command=")
	procAttr(cmd, false)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return ParsePs(string(out), now), nil
}

// localTerminalRoots returns the live local terminal root PIDs (both shell
// and foreground PIDs) so periodic Windows process snapshots only open handles
// for Herdr terminals and their descendants.
func (s *CoreSource) localTerminalRoots() map[int]bool {
	s.mu.Lock()
	local := s.localTerminals
	s.mu.Unlock()
	if len(local) == 0 {
		return nil
	}
	roots := make(map[int]bool, len(local)*2)
	for _, t := range local {
		if p := fgPid(t); p > 0 {
			roots[p] = true
		}
		if f, ok := numAt(t, "pid"); ok && int(f) > 0 {
			roots[int(f)] = true
		}
	}
	if len(roots) == 0 {
		return nil
	}
	return roots
}

// hcExec runs a shell line on another machine through hc's machine.exec.
func (s *CoreSource) hcExec(machine, line string, timeoutS int) (MachineResult, error) {
	r, err := s.client.Call("machine.exec", map[string]any{"on": machine, "line": line, "timeout": timeoutS}, time.Duration(timeoutS+5)*time.Second)
	if err != nil {
		return MachineResult{}, err
	}
	o := objOf(r)
	res := MachineResult{Code: -1}
	if c, ok := numAt(o, "code"); ok {
		res.Code = int(c)
	}
	out, _ := strAt(o, "stdout")
	res.Stdout, _ = base64.StdEncoding.DecodeString(out)
	return res, nil
}

// MachineExec runs a shell line on another machine through hc (a
// project's logo is read there this way).
func (s *CoreSource) MachineExec() MachineExec { return s.exec }

// anotherComputer is whether hc's machine name is another computer: not one
// of wsl, this computer's distros (on Windows, once machine.list named it).
func (s *CoreSource) anotherComputer(name string, wsl map[string]bool) bool {
	if wsl[name] {
		return false
	}
	if !s.opts.Windows {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.machinesListed[name]
}

// IsWslMachine is isWslMachine: whether hc's machine name is a WSL
// distro, this computer's own.
func (s *CoreSource) IsWslMachine(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wslNames[name]
}

func (s *CoreSource) machine(name string) *RemoteMachine {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.machineLocked(name)
}

func (s *CoreSource) machineLocked(name string) *RemoteMachine {
	m := s.machines[name]
	if m == nil {
		dir := s.opts.MirrorDir
		if dir == "" {
			dir = filepath.Join(os.TempDir(), "alma-herdr-machines")
		}
		m = NewRemoteMachine(name, s.exec, dir, s.opts.Now, nil)
		s.machines[name] = m
		s.machineOrder = append(s.machineOrder, name)
	}
	return m
}

func (s *CoreSource) namedMachines() []NamedMachine {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]NamedMachine, 0, len(s.machineOrder))
	for _, n := range s.machineOrder {
		out = append(out, NamedMachine{Name: n, Machine: s.machines[n]})
	}
	return out
}

type machineWant struct {
	claude, pi []float64
	agy, grok  bool
}

// lookAtMachines is lookAtMachines: looks again at each machine with a
// Codex, Claude, pi, omp or agy terminal (see core-machine.ts). A slow
// machine doesn't hold the snapshot: its look lands in a later one.
func (s *CoreSource) lookAtMachines(terminals []*jsonx.Object) {
	wanted := map[string]*machineWant{}
	var order []string
	present := map[string]bool{}
	for _, t := range terminals {
		name := MachineOf(addressOf(t))
		if name != "" {
			present[name] = true
		}
		if name == "" || !isLiveTerminal(t) {
			continue
		}
		agent := CoreAgentOf(t)
		if agent != "codex" && agent != "claude" && agent != "agy" && agent != "grok" && !herdrtranscript.IsPiAgent(agent) {
			continue
		}
		w := wanted[name]
		if w == nil {
			w = &machineWant{claude: []float64{}, pi: []float64{}}
			wanted[name] = w
			order = append(order, name)
		}
		fg := objOf(t.Val("foreground"))
		switch {
		case agent == "agy":
			w.agy = true
		case agent == "grok":
			w.grok = true
		case agent == "claude":
			for _, p := range []any{val(fg, "pid"), t.Val("pid")} {
				if f, ok := p.(float64); ok && f != 0 {
					w.claude = append(w.claude, f)
				}
			}
		case herdrtranscript.IsPiAgent(agent):
			p := val(fg, "pid")
			if p == nil {
				p = t.Val("pid")
			}
			if f, ok := p.(float64); ok && f != 0 {
				w.pi = append(w.pi, f)
			}
		}
	}
	s.mu.Lock()
	kept := s.machineOrder[:0:0]
	for _, n := range s.machineOrder {
		if wanted[n] == nil && !present[n] {
			delete(s.machines, n)
			continue
		}
		kept = append(kept, n)
	}
	s.machineOrder = kept
	looks := make([]*RemoteMachine, len(order))
	for i, n := range order {
		looks[i] = s.machineLocked(n)
	}
	s.mu.Unlock()
	if len(order) == 0 {
		return
	}
	var wg sync.WaitGroup
	for i, n := range order {
		w := wanted[n]
		m := looks[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.RefreshWithGrok(w.claude, w.pi, w.agy, w.grok)
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
	}
}

// seen is seen: the terminals Herdr.app's window has shown since their
// status last changed. A note older than the change is the app's from
// before it (say the app was closed meanwhile) and doesn't count.
func (s *CoreSource) seen() (float64, map[string]bool) {
	file := filepath.Join(filepath.Dir(s.appSock), "view.json")
	fi, err := os.Stat(file)
	if err != nil {
		return 0, map[string]bool{}
	}
	// Herdr.app's view (100 KB at HQ's scale) changes when a pane is
	// looked at, not every 2 s: one unchanged since the last read and not
	// written in the last moments (an mtime can hide a second write in its
	// tick) is that read's answer again.
	s.mu.Lock()
	last := s.view
	s.mu.Unlock()
	if last.fi != nil && os.SameFile(last.fi, fi) && last.fi.ModTime().Equal(fi.ModTime()) &&
		last.fi.Size() == fi.Size() && time.Since(fi.ModTime()) > viewRacy {
		return last.at, last.terms
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return 0, map[string]bool{}
	}
	view, err := jsonx.Parse(raw)
	if err != nil {
		return 0, map[string]bool{}
	}
	at, terms := mtimeOf(fi), SeenTerminals(view)
	s.mu.Lock()
	s.view.fi, s.view.at, s.view.terms = fi, at, terms
	s.mu.Unlock()
	return at, terms
}

// viewRacy is how recently view.json may have been written for seen() to
// read it again rather than trust its last answer.
const viewRacy = 2 * time.Second

// layoutDoc is LAYOUT_DOC: the name of Herdr.app's layout doc in hc.
const layoutDoc = "herdr-app"

// Layout is layout(): Herdr.app's layout doc, { value, version }.
func (s *CoreSource) Layout() (*jsonx.Object, error) {
	r, err := s.client.Call("doc.get", map[string]any{"name": layoutDoc}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	return objOf(r), nil
}

// Snapshot is snapshot(): hc's terminals and Herdr.app's layout as the old
// herdr's snapshot, { version: 'herdr-core', workspaces, tabs, panes,
// layouts }.
func (s *CoreSource) Snapshot() (*jsonx.Object, error) {
	var (
		wg        sync.WaitGroup
		list      any
		listErr   error
		doc       *jsonx.Object
		seenAt    float64
		seenTerms map[string]bool
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		list, listErr = s.callKept(&s.keptList, "terminal.list", map[string]any{})
	}()
	go func() {
		defer wg.Done()
		r, _ := s.callKept(&s.keptLayout, "doc.get", map[string]any{"name": layoutDoc})
		doc = objOf(r)
	}()
	go func() {
		defer wg.Done()
		seenAt, seenTerms = s.seen()
	}()
	wg.Wait()
	if listErr != nil {
		return nil, listErr
	}
	s.Claude.BeginRead()
	defer s.Claude.EndRead()
	s.Sessions.BeginRead()
	defer s.Sessions.EndRead()
	terminals := []*jsonx.Object{}
	var raw []any
	if l, ok := val(objOf(list), "terminals").([]any); ok {
		raw = l
	}
	for _, v := range raw {
		if t := objOf(v); t != nil {
			terminals = append(terminals, t.Clone()) // the list is shared (keptAnswer)
		}
	}
	last := map[string]float64{}
	local := []*jsonx.Object{}
	for _, t := range terminals {
		var pid float64
		if p := val(objOf(t.Val("foreground")), "pid"); p != nil {
			pid, _ = p.(float64)
		} else if p := t.Val("pid"); p != nil {
			pid, _ = p.(float64)
		}
		last[addressOf(t)] = pid
		if isLiveTerminal(t) && MachineOf(addressOf(t)) == "" {
			local = append(local, t)
		}
	}
	s.mu.Lock()
	s.lastTerminals, s.localTerminals = last, local
	s.mu.Unlock()
	s.followAgentFolders(local)
	s.noteAccounts(terminals)
	s.notePermissionModes(terminals)
	s.lookAtMachines(terminals)
	wsl := s.noteWslMachines(terminals)
	s.Far.Look(terminals, s.Claude.AgentOf, func(name string) bool { return s.anotherComputer(name, wsl) })
	s.Status.NoticeTitles(terminals)
	s.Status.DropLeftStatus(terminals)
	s.Sessions.FindSessions(terminals)
	s.Status.InferStatus(terminals)
	addresses := map[string]bool{}
	for _, t := range terminals {
		addresses[addressOf(t)] = true
	}
	s.Claude.ForgetTitles(addresses)
	seen := map[string]bool{}
	for _, t := range terminals {
		ms, _ := numAt(t, "status_ms")
		if seenTerms[addressOf(t)] && ms <= seenAt {
			seen[addressOf(t)] = true
		}
	}
	var layout any
	if doc != nil {
		layout = doc.Val("value")
	}
	all := make([]any, len(terminals))
	for i, t := range terminals {
		all[i] = t
	}
	snap := CoreSnapshot(all, layout, func(t *jsonx.Object, agent string) any {
		if o := s.Sessions.SessionOf(t, agent); o != nil {
			return o
		}
		return nil
	}, s.home, seen, s.Claude.AgentOf, wsl)
	return snap.Object(), nil
}

// SetStartedPermissionMode records the permission mode of a freshly started
// claude/codex agent so snapshots reflect it immediately before terminal.list
// catches up with foreground.argv.
func (s *CoreSource) SetStartedPermissionMode(address, mode string) {
	mode = ParseObservedPermissionMode(mode)
	if address == "" || mode == "" {
		return
	}
	s.mu.Lock()
	if s.startedPerms == nil {
		s.startedPerms = map[string]startedPerm{}
	}
	s.startedPerms[address] = startedPerm{mode: mode, at: s.now()}
	s.mu.Unlock()
}

// ClaudeSettingsPerm returns the cached observed permission mode configured by
// Claude Code's settings.json layers for cwd ("" if unset).
// account is the further login the chat is on, {} for the default one.
func (s *CoreSource) ClaudeSettingsPerm(cwd string, account AgentAccount) string {
	return s.claudeSettingsPerm(cwd, account, s.now())
}

func (s *CoreSource) claudeSettingsPerm(cwd string, account AgentAccount, now float64) string {
	key := cwd
	if account.Dir != "" {
		key += "\n" + account.Dir
	}
	s.mu.Lock()
	if cached, ok := s.claudeSetPerms[key]; ok && now-cached.at < 5_000 {
		s.mu.Unlock()
		return cached.mode
	}
	s.mu.Unlock()
	configDir := filepath.Join(s.home, ".claude")
	managed := ""
	if s.opts.Home == "" {
		if env := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); env != "" {
			configDir = env
		}
		managed = herdrtranscript.ManagedSettingsPath(runtime.GOOS)
	}
	if account.Dir != "" {
		configDir = account.Dir
	}
	mode := ClaudeSettingsPermissionMode(configDir, cwd, managed)
	s.mu.Lock()
	if s.claudeSetPerms == nil {
		s.claudeSetPerms = map[string]startedPerm{}
	}
	s.claudeSetPerms[key] = startedPerm{mode: mode, at: now}
	s.mu.Unlock()
	return mode
}

// PermissionMode returns the observed permission_mode ("ask", "auto", or
// "bypass") for a core pane id (e.g. "hc:t1") or raw terminal address, or ""
// if unknown.
func (s *CoreSource) PermissionMode(paneID string) string {
	addr := fromCoreID(paneID)
	if addr == "" {
		return ""
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.panePerms[addr]; m != "" {
		return m
	}
	if sp, ok := s.startedPerms[addr]; ok && now-sp.at < 30_000 {
		return sp.mode
	}
	return ""
}

// noteAccounts keeps which account each terminal's label names.
func (s *CoreSource) noteAccounts(terminals []*jsonx.Object) {
	var by map[string]string
	if len(s.accounts.List()) > 0 {
		by = map[string]string{}
		for _, t := range terminals {
			if id, _ := labelOf(t, AccountLabel); id != "" {
				by[addressOf(t)] = id
			}
		}
	}
	s.mu.Lock()
	s.paneAccounts = by
	s.mu.Unlock()
}

// PaneAccount is the account the agent in a core pane was started on, by its
// terminal's label; {} for none.
func (s *CoreSource) PaneAccount(paneID string) AgentAccount {
	addr := paneID
	if isCoreID(paneID) {
		addr = fromCoreID(paneID)
	}
	s.mu.Lock()
	id := s.paneAccounts[addr]
	s.mu.Unlock()
	if id == "" {
		return AgentAccount{}
	}
	x, _ := s.accounts.Get(id)
	return x
}

func (s *CoreSource) notePermissionModes(terminals []*jsonx.Object) {
	perms := map[string]string{}
	now := s.now()
	for _, t := range terminals {
		if !isLiveTerminal(t) {
			continue
		}
		agent := s.Claude.AgentOf(t)
		if !SupportsPermissionMode(agent) {
			continue
		}
		addr := addressOf(t)
		if labelPerm, ok := labelOf(t, PiPermissionLabel); ok {
			if m := ParsePermissionMode(labelPerm); m != "" {
				perms[addr] = m
				continue
			}
		}
		var argv []string
		if shellMayHoldAgent(s.opts.Windows, t) {
			// A list from before the agent was started again still has the
			// one it replaced (alma-releases#1114).
			s.mu.Lock()
			sp, started := s.startedPerms[addr]
			s.mu.Unlock()
			if started && now-sp.at < 30_000 && s.listedAt() <= sp.at {
				s.Claude.RefreshProcesses(true)
				continue
			}
			s.Claude.RefreshProcesses(false)
			if _, a, ok := s.Claude.AgentUnderShell(t); ok && len(a) > 0 {
				argv = a
			}
		}
		if len(argv) == 0 {
			argv = ownArgv(agent, t, strsOf(val(objOf(t.Val("foreground")), "argv")))
		}
		if len(argv) == 0 {
			argv = ownArgv(agent, t, strsOf(t.Val("argv")))
		}
		if agent == "pi" {
			if MachineOf(addr) == "" {
				if m := ReadPiPermissionMode(s.opts.Home, addr); m != "" {
					perms[addr] = m
					continue
				}
			}
			args := argv
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
				args = args[1:]
			}
			if HasExplicitPermissionFlag("pi", args) {
				perms[addr] = PermissionModeFromArgs("pi", args)
			}
			continue
		}
		if agent == "claude" && len(argv) > 0 && MachineOf(addr) == "" {
			args := argv
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
				args = args[1:]
			}
			if !HasExplicitPermissionFlag("claude", args) {
				cwd, _ := val(objOf(t.Val("foreground")), "cwd").(string)
				if cwd == "" {
					cwd, _ = t.Val("cwd").(string)
				}
				if sm := s.claudeSettingsPerm(cwd, s.PaneAccount(addr), now); sm != "" {
					perms[addr] = sm
					continue
				}
			}
		}
		if len(argv) > 0 {
			perms[addr] = PermissionModeFromArgv(agent, argv)
		}
	}
	s.mu.Lock()
	s.panePerms = perms
	for addr, sp := range s.startedPerms {
		if _, observed := perms[addr]; observed || now-sp.at >= 30_000 {
			delete(s.startedPerms, addr)
		}
	}
	s.mu.Unlock()
}

// noteWslMachines is noteWslMachines: which of the terminals' machines are
// WSL distros (`wsl.exe -d …`), from machine.list, asked again when one it
// hasn't listed shows up, at most once every 30 seconds.
func (s *CoreSource) noteWslMachines(terminals []*jsonx.Object) map[string]bool {
	s.mu.Lock()
	listedAt, listed, wsl := s.machinesListedAt, s.machinesListed, s.wslNames
	s.mu.Unlock()
	fresh := false
	for _, t := range terminals {
		if n := MachineOf(addressOf(t)); n != "" && !listed[n] {
			fresh = true
			break
		}
	}
	if !fresh || time.Since(listedAt) < 30*time.Second {
		return wsl
	}
	s.mu.Lock()
	s.machinesListedAt = time.Now()
	s.mu.Unlock()
	r, err := s.client.Call("machine.list", obj(), 5*time.Second)
	if err != nil {
		return wsl
	}
	l, ok := val(objOf(r), "machines").([]any)
	if !ok {
		return wsl
	}
	names, wsl := map[string]bool{}, map[string]bool{}
	for _, v := range l {
		m := objOf(v)
		if m == nil {
			continue
		}
		n, _ := strAt(m, "name")
		names[n] = true
		if strings.HasPrefix(targetOf(m), "wsl.exe -d ") {
			wsl[n] = true
		}
	}
	s.mu.Lock()
	s.machinesListed, s.wslNames = names, wsl
	s.mu.Unlock()
	return wsl
}

// HasFeature is hasFeature: whether the core says it can do name; asked
// again each minute, as hc may be updated meanwhile.
func (s *CoreSource) HasFeature(name string, timeout time.Duration) bool {
	s.mu.Lock()
	f := s.features
	if f == nil || s.now()-f.at > 60_000 {
		f = &coreFeatures{at: s.now(), done: make(chan struct{})}
		s.features = f
		go func() {
			defer close(f.done)
			r, err := s.client.Call("hello", map[string]any{}, timeout)
			if err != nil {
				return
			}
			list, _ := val(objOf(r), "features").([]any)
			for _, v := range list {
				if str, ok := v.(string); ok {
					f.list = append(f.list, str)
				}
			}
		}()
	}
	s.mu.Unlock()
	<-f.done
	for _, n := range f.list {
		if n == name {
			return true
		}
	}
	return false
}

// RemoteTranscriptError is why remoteTranscript found no file.
var (
	ErrTranscriptNotFound = errors.New("transcript_not_found")
	ErrRemoteUnavailable  = errors.New("remote_unavailable")
)

// RemoteTranscript is remoteTranscript: where Alma can read the transcript
// of an agent on another machine: its copy here, brought up to date, and
// the machine's home ("" unknown). ErrRemoteUnavailable when hc can't read
// that machine (one on Windows, or an hc without machine.exec).
func (s *CoreSource) RemoteTranscript(address, agent, sessionID string) (file, home string, err error) {
	name := MachineOf(address)
	if name == "" {
		return "", "", ErrTranscriptNotFound
	}
	m := s.machine(name)
	if m.Unreadable() {
		return "", "", ErrRemoteUnavailable
	}
	s.mu.Lock()
	pid := s.lastTerminals[address]
	s.mu.Unlock()
	claudeDir := ""
	if agent == "claude" && pid != 0 {
		if cs, ok := m.ClaudeSession(pid); ok {
			claudeDir = cs.Dir
		}
	}
	f, e := m.Mirror(agent, sessionID, claudeDir)
	if e != nil {
		return "", "", ErrRemoteUnavailable
	}
	if f == "" {
		return "", "", ErrTranscriptNotFound
	}
	return f, m.Home(), nil
}

// RemoteGrokSession finds the Grok Build session for a remote terminal from
// its machine's last look; "" when unknown.
func (s *CoreSource) RemoteGrokSession(address, cwd string, since float64) string {
	name := MachineOf(address)
	if name == "" || cwd == "" {
		return ""
	}
	s.mu.Lock()
	m := s.machines[name]
	s.mu.Unlock()
	if m == nil || m.Unreadable() {
		return ""
	}
	return m.GrokSession(cwd, since)
}

type codexExplainer interface {
	Explain(paneID string) *herdrtranscript.CodexSessionMiss
}

type codexLeftNoter interface {
	NoteLeft(paneID, sessionID string, at float64)
}

type codexLeftChecker interface {
	LeftSession(paneID, sessionID string) bool
}

// ClearCodexSession clears a Codex terminal's session label and records that it
// left sessionID (e.g. after /new or /clear) so the next rollout is bound
// immediately without re-attaching to the old session (Discord: xy).
func (s *CoreSource) ClearCodexSession(address, sessionID string) {
	if address == "" {
		return
	}
	now := s.now()
	if name := MachineOf(address); name != "" {
		s.mu.Lock()
		m := s.machines[name]
		s.mu.Unlock()
		if m != nil && m.Codex != nil {
			m.Codex.NoteLeft(address, sessionID, now)
		}
	} else if n, ok := s.Sessions.d.Codex.(codexLeftNoter); ok {
		n.NoteLeft(address, sessionID, now)
	}
	labels := jsonx.NewRecord(2)
	labels.Set(SessionLabel, "")
	labels.Set(FoundByLabel, "")
	s.async(func() {
		_, _ = s.client.Call("terminal.label", obj("terminal", address, "labels", labels), 3*time.Second)
	})
}

// CodexLeftSession reports whether a Codex terminal explicitly left sessionID
// (e.g. via /new or /clear) and is waiting for a replacement rollout.
func (s *CoreSource) CodexLeftSession(address, sessionID string) bool {
	if address == "" {
		return false
	}
	if name := MachineOf(address); name != "" {
		s.mu.Lock()
		m := s.machines[name]
		s.mu.Unlock()
		return m != nil && m.Codex != nil && m.Codex.LeftSession(address, sessionID)
	}
	if c, ok := s.Sessions.d.Codex.(codexLeftChecker); ok {
		return c.LeftSession(address, sessionID)
	}
	return false
}

// ExplainCodex is explainCodex: why a Codex terminal has no thread named
// yet, from the last look; nil when it isn't known.
func (s *CoreSource) ExplainCodex(address string) *herdrtranscript.CodexSessionMiss {
	var miss *herdrtranscript.CodexSessionMiss
	if name := MachineOf(address); name != "" {
		s.mu.Lock()
		m := s.machines[name]
		s.mu.Unlock()
		if m == nil || m.Codex == nil {
			return nil
		}
		miss = m.Codex.Explain(address)
	} else if e, ok := s.Sessions.d.Codex.(codexExplainer); ok {
		miss = e.Explain(address)
	}
	if miss == nil || miss.Rivals == nil {
		return miss
	}
	// The other terminals by the ids the apps know them by.
	c := *miss
	c.Rivals = make([]string, len(miss.Rivals))
	for i, r := range miss.Rivals {
		c.Rivals[i] = CorePrefix + r
	}
	return &c
}

// MachineUnreadable is machineUnreadable: whether hc could not read the
// machine a terminal is on, at the last look; ok false for this machine's
// own.
func (s *CoreSource) MachineUnreadable(address string) (unreadable, ok bool) {
	name := MachineOf(address)
	if name == "" {
		return false, false
	}
	s.mu.Lock()
	m := s.machines[name]
	s.mu.Unlock()
	return m != nil && m.Unreadable(), true
}

// ProcStart is a process and when it began.
type ProcStart struct {
	Pid   int
	Start float64
}

// AgentProcesses is agentProcesses: for each of this machine's terminals
// running agent, by its id, its foreground process and every one below it.
func (s *CoreSource) AgentProcesses(agent string) map[string][]ProcStart {
	s.mu.Lock()
	local := s.localTerminals
	s.mu.Unlock()
	out := map[string][]ProcStart{}
	for _, t := range local {
		var root int
		if f, ok := numAt(objOf(t.Val("foreground")), "pid"); ok {
			root = int(f)
		} else if f, ok := numAt(t, "pid"); ok {
			root = int(f)
		}
		if root == 0 || s.Claude.AgentOf(t) != agent {
			continue
		}
		out[CorePrefix+addressOf(t)] = s.Claude.treeOf(root)
	}
	return out
}

// AgyPanes is AgentProcesses("agy") as agyLookFromLogs takes it (index.ts
// agyConversations(() => core.agentProcesses('agy'))): on Windows agy's own
// logs are matched to a pane by these pids, and without them no agy pane
// was ever told its conversation.
func (s *CoreSource) AgyPanes() []herdrtranscript.AgyPaneProcs {
	by := s.AgentProcesses("agy")
	panes := make([]string, 0, len(by))
	for p := range by {
		panes = append(panes, p)
	}
	sort.Strings(panes)
	out := make([]herdrtranscript.AgyPaneProcs, 0, len(panes))
	for _, p := range panes {
		procs := make([]herdrtranscript.AgyProcess, 0, len(by[p]))
		for _, x := range by[p] {
			procs = append(procs, herdrtranscript.AgyProcess{Pid: float64(x.Pid), Start: x.Start})
		}
		out = append(out, herdrtranscript.AgyPaneProcs{Pane: p, Procs: procs})
	}
	return out
}

// treeOf is a process and those below it, level by level, from the last
// process list.
func (c *CoreClaude) treeOf(root int) []ProcStart {
	c.mu.Lock()
	defer c.mu.Unlock()
	procs := []ProcStart{{root, c.procs.By[root].Start}}
	level := c.children[root]
	for depth := 0; len(level) > 0 && depth < 32; depth++ {
		var next []int
		for _, pid := range level {
			procs = append(procs, ProcStart{pid, c.procs.By[pid].Start})
			next = append(next, c.children[pid]...)
		}
		level = next
	}
	return procs
}

var uuidRe = lazyre.New(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// codexUnderShells is codexUnderShells: on Windows, the Codexes under this
// machine's terminals' shells, from the last process list.
func (s *CoreSource) codexUnderShells() []herdrtranscript.CodexProcess {
	s.mu.Lock()
	local := s.localTerminals
	s.mu.Unlock()
	out := []herdrtranscript.CodexProcess{}
	for _, t := range local {
		if !IsShellTerminal(t) {
			continue
		}
		s.Claude.mu.Lock()
		u := s.Claude.agentUnderShell(t)
		var started float64
		if u != nil {
			started = s.Claude.procs.By[u.pid].Start
		}
		s.Claude.mu.Unlock()
		if u == nil || u.agent != "codex" {
			continue
		}
		words := make([]string, len(u.argv))
		at := -1
		server := false
		for i, a := range u.argv {
			words[i] = strings.ToLower(a)
			if words[i] == "app-server" {
				server = true
			}
			if words[i] == "resume" && at < 0 {
				at = i
			}
		}
		if server {
			continue
		}
		p := herdrtranscript.CodexProcess{PaneID: addressOf(t), Started: started}
		if at >= 0 && at+1 < len(u.argv) && uuidRe.MatchString(u.argv[at+1]) {
			p.Resume = u.argv[at+1]
		} else if at >= 0 {
			p.Resumed = true
		}
		out = append(out, p)
	}
	return out
}
