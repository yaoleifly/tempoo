package turnprep

// G7 step 4.2b: begin's nativeTools config (server.ts goTurnBridge host
// nativeTools) and the per-tool native tags (toolSchemas' nativeToolAllowed),
// built in Go from the turn's keys and Node's environment as Go handed it to
// the child. Node's own config is compared with Go's and Go's is adopted when
// they agree. Some blocks are still Node's runtime state (the native Bash's
// enhanced env, the skills list, ToolSearch's catalog, the remote workspace's
// block, run_script's ptc session, the Task setup template): Go takes those
// from Node's config (Borrowed) and decides everything around them.

import (
	"bytes"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turntools"
)

// NativeInputs is what nativeTools reads besides Node's runtime blocks.
type NativeInputs struct {
	// Getenv is Node's process.env (the child environment Go started it with).
	Getenv func(string) string
	GOOS   string
	// Allowed is mcpDirectAllowed (no plugin tool hooks, not the personal
	// agent's main thread or a background turn).
	Allowed bool
	// Source is turn.opts.source when it is a string.
	Source *string
	// PersonalGate (G178) is the prepare's personalGate: set when the
	// personal agent is Go's, so Go runs its ack and gate for each call.
	PersonalGate *nodebridge.TurnPersonalGate
	// Root and HostID are the turn's workspacePath and workspaceHostId.
	Root, HostID string
	// Hashline is isHashlineEnabled() (settings tools.hashlineEdit).
	Hashline bool
	// Engine is getSearchEngineFromSettings().
	Engine string
	// DefaultRoot is DEFAULT_WORKSPACE_ROOT (APP_ROOT, else Node's cwd).
	DefaultRoot string
	// Catalog is Object.keys(prepared.selectedTools): the turn's tool names
	// (checkNative sets it from the prepare's tools; nil: not known).
	Catalog []string
	// Skills is goNativeSkillsConfig built in Go (NativeSkills), or nil
	// with SkillsWhy: Node's block is borrowed.
	Skills    *nodebridge.TurnNativeSkills
	SkillsWhy string
	// Bash is goNativeBashConfig built in Go (G28a: the idle driver's turn,
	// server/g28_bash.go), or nil: Node's block is borrowed.
	Bash *nodebridge.TurnNativeBash
	// PTC is ptcPrepare's sandbox setup less the working directory, built
	// in Go (G33a: the idle driver's turn, server/g33_ptc.go), or nil:
	// Node's block is borrowed.
	PTC *nodebridge.TurnNativePTC
	// RemoteBlock (G223), when set, is goNativeRemoteConfig built in Go for
	// a turn whose workspace is not local: the block (nil: Node gives
	// none), or why when Go cannot tell (Node's block is borrowed).
	RemoteBlock func(root, hostID string) (*nodebridge.TurnNativeRemote, string)
}

func (in NativeInputs) on(k string) bool  { return in.Getenv(k) == "1" }
func (in NativeInputs) set(k string) bool { return in.Getenv(k) != "" }

// goBridge is the `(GO_BRIDGE_SECRET && process.env.X) || ”` test.
func (in NativeInputs) goBridge(k string) bool {
	return in.set("ALMA_GO_BRIDGE_SECRET") && in.set(k)
}

// NativeToolsOff is nativeTool.ts nativeToolsOff.
func NativeToolsOff(goos string, getenv func(string) string) bool {
	return getenv("ALMA_GO_NATIVE_TOOLS") == "0" || (goos == "windows" && getenv("ALMA_NODE_WIN_NATIVE_TOOLS") == "1")
}

// toolBrowserUserAgent is network.ts TOOL_BROWSER_USER_AGENT in headless
// Node (no process.versions.chrome).
const toolBrowserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

func strp(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}

// BuildNative is the nativeTools host function. node is Node's config (nil
// when Node sent none); the blocks named in the returned list came from it.
func BuildNative(in NativeInputs, node *nodebridge.TurnNativeTools) (*nodebridge.TurnNativeTools, []string) {
	if NativeToolsOff(in.GOOS, in.Getenv) || !in.Allowed {
		return nil, nil
	}
	var borrowed []string
	borrow := func(name string, present bool) {
		if present {
			borrowed = append(borrowed, name)
		}
	}
	n := node
	if n == nil {
		n = &nodebridge.TurnNativeTools{}
	}
	c := &nodebridge.TurnNativeTools{TurnMCPDirect: MCPDirectLimits(in.Getenv)}
	if in.on("ALMA_HEADLESS") {
		c.Web = &nodebridge.TurnNativeWeb{UserAgent: toolBrowserUserAgent, Engine: in.Engine}
	}
	if in.goBridge("ALMA_GO_QUESTIONS_URL") {
		c.AskUser = &nodebridge.TurnNativeAskUser{Source: strp(in.Source)}
	}
	tasksMirror := in.goBridge("ALMA_GO_TASKS_URL")
	if tasksMirror {
		c.TaskOutput = &struct{}{}
	}
	if tasksMirror && in.on("ALMA_GO_TASKS_STORE") && !in.on("ALMA_NODE_TASK") {
		t := &nodebridge.TurnNativeTask{Run: !in.on("ALMA_NODE_TASK_RUN")}
		if !in.on("ALMA_NODE_GEN_TASK_RUNTIME") && !in.on("ALMA_NODE_GEN_OWNER") && !in.on("ALMA_NODE_GEN_REGISTRY") {
			ws := in.Root
			if ws == "" {
				ws = in.DefaultRoot
			}
			t.Begin = &nodebridge.TurnNativeTaskBegin{WorkspacePath: ws}
		}
		if n.Task != nil {
			t.Setup = n.Task.Setup
			borrow("task setup", len(n.Task.Setup) > 0)
		}
		c.Task = t
	}
	if in.Hashline && !in.on("ALMA_NODE_HASHLINE_TOOLS") {
		c.Hashline = &struct{}{}
	}
	// presentationIconOrderIsCodeUnitOrder: true unless Node's locale is
	// tailored; a mismatch here shows that it was not.
	if !in.on("ALMA_NODE_PRESENTATION_TOOLS") {
		c.Presentation = &struct{}{}
	}
	if !in.on("ALMA_NODE_GEN_NATIVE_TOOLS2") && !in.on("ALMA_NODE_GEN_OWNER") {
		c.PresentationValidate = &struct{}{}
	}
	if in.on("ALMA_HEADLESS") && (in.on("ALMA_NATIVE_BUNDLE") || in.on("ALMA_SERVER_BROWSER")) && !in.on("ALMA_NODE_BROWSER_TOOLS") {
		c.Browser = &struct{}{}
	}
	if in.goBridge("ALMA_GO_CHROME_RELAY_URL") && !in.on("ALMA_NODE_CHROME_RELAY_TOOLS") {
		c.ChromeRelay = &struct{}{}
	}
	approval := in.goBridge("ALMA_GO_TOOL_APPROVAL_URL")
	if approval && !in.on("ALMA_NODE_RUN_SCRIPT") {
		rs := &nodebridge.TurnNativeRunScript{Source: strp(in.Source)}
		if in.PTC != nil && PTCSetupInGo(in) {
			p := *in.PTC
			p.WorkingDirectory = PTCWorkingDirectory(in)
			rs.PTC = &p
		} else if n.RunScript != nil && n.RunScript.PTC != nil {
			p := *n.RunScript.PTC
			rs.PTC = &p
			borrow("ptc", true)
		}
		c.RunScript = rs
	}
	if approval && !in.on("ALMA_NODE_BASH_GATE") {
		c.BashGate = &nodebridge.TurnNativeAskUser{Source: strp(in.Source)}
	}
	// The root's host lookup by path is not Go's: a turn without a
	// workspaceHostId is local when its root is absolute.
	local := in.Root != "" && isAbsPath(in.Root, in.GOOS) && in.HostID == ""
	if genKilled("ALMA_NODE_GEN_NATIVE_SKILLS") || in.Skills == nil {
		c.Skills = n.Skills
		borrow("skills", n.Skills != nil)
	} else if local || in.Root == "" {
		// A remote workspace's project skills are on its host: no block.
		c.Skills = in.Skills
	}
	if genKilled("ALMA_NODE_GEN_NATIVE_TOOLSEARCH") || in.Catalog == nil {
		c.ToolSearch = n.ToolSearch
		borrow("toolSearch", n.ToolSearch != nil)
	} else {
		c.ToolSearch = goToolSearch(in)
	}
	if !local {
		if in.RemoteBlock != nil {
			if r, why := in.RemoteBlock(in.Root, in.HostID); why == "" {
				c.Remote = r
				return c, borrowed
			}
		}
		c.Remote = n.Remote
		borrow("remote", n.Remote != nil)
		return c, borrowed
	}
	c.Root = in.Root
	if in.Bash != nil {
		c.Bash = in.Bash
	} else {
		c.Bash = n.Bash
		borrow("bash", n.Bash != nil)
	}
	c.Slash = &nodebridge.TurnNativeSlash{DefaultRoot: in.DefaultRoot}
	return c, borrowed
}

// goToolSearch (G7 part 4) is goNativeToolSearchConfig: set only while the Go
// server owns the MCP connections (mcpClientManager.usesGoServer: the
// bridge secret and ALMA_GO_MCP_URL in Node's env). builtin is
// searchableBuiltins(Object.keys(builtInTools), the turn's catalog): the
// built-in names in builtInTools order, ToolSearch left out, only those the
// turn's catalog has. plugin is getPluginToolsInfo(), which is empty here:
// native inputs are only built for a turn no plugin touches (no enabled
// plugin registers a tool).
func goToolSearch(in NativeInputs) *nodebridge.TurnNativeToolSearch {
	if !in.goBridge("ALMA_GO_MCP_URL") {
		return nil
	}
	has := make(map[string]bool, len(in.Catalog))
	for _, n := range in.Catalog {
		has[n] = true
	}
	ts := &nodebridge.TurnNativeToolSearch{Builtin: []string{}, Plugin: []nodebridge.TurnNativePluginToolInfo{}}
	for _, n := range turntools.BuiltinNames() {
		if n != "ToolSearch" && has[n] {
			ts.Builtin = append(ts.Builtin, n)
		}
	}
	return ts
}

// isAbsPath is path.isAbsolute on the platform.
func isAbsPath(p, goos string) bool {
	if goos == "windows" {
		return filepath.IsAbs(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, "/")
	}
	return strings.HasPrefix(p, "/")
}

// windowsNativeKinds is nativeTool.ts WINDOWS_NATIVE_KINDS.
var windowsNativeKinds = map[string]bool{
	"Read": true, "Write": true, "Edit": true, "EditHashline": true, "Grep": true, "Glob": true,
	"Bash": true, "BashOutput": true, "KillShell": true, "AttemptCompletion": true,
	"widgetReadme": true, "widgetRenderer": true, "pieChart": true, "barChart": true,
	"AskUserQuestion": true, "PresentationListDesigns": true, "PresentationListLayouts": true,
	"PresentationListIcons": true, "WebFetch": true, "WebSearch": true, "ToolSearch": true,
	"run_script": true, "Skill": true, "SlashCommand": true, "Task": true, "TaskOutput": true,
	"PresentationValidate": true, "BrowserOpen": true, "BrowserClick": true, "BrowserType": true,
	"BrowserEval": true, "BrowserBack": true, "BrowserForward": true, "BrowserReload": true,
	"BrowserClose": true, "BrowserRead": true, "BrowserReadDom": true, "BrowserScreenshot": true,
	"ChromeRelayListTabs": true, "ChromeRelayNavigate": true, "ChromeRelayClick": true,
	"ChromeRelayType": true, "ChromeRelayScreenshot": true, "ChromeRelayRead": true,
	"ChromeRelayReadDom": true, "ChromeRelayEval": true, "ChromeRelayScroll": true,
	"ChromeRelayUpload": true, "ChromeRelayBack": true, "ChromeRelayForward": true, "ChromeRelayCloseTab": true,
}

// NativeKindOnPlatform is nativeKindOnPlatform: on Windows Go runs only
// WINDOWS_NATIVE_KINDS.
func NativeKindOnPlatform(kind, goos string) bool {
	return goos != "windows" || windowsNativeKinds[kind]
}

// remoteAllows is goNativeRemoteAllows.
func remoteAllows(kind string, cfg *nodebridge.TurnNativeTools) bool {
	if cfg.Remote == nil {
		return false
	}
	for _, k := range cfg.Remote.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// NativeAllowed is the host's nativeToolAllowed(kind, cfg).
func NativeAllowed(kind string, cfg *nodebridge.TurnNativeTools, hashline bool, goos string) bool {
	if goos == "windows" && !windowsNativeKinds[kind] {
		return false
	}
	switch {
	case kind == "AttemptCompletion" || kind == "widgetReadme" || kind == "widgetRenderer" || kind == "pieChart" || kind == "barChart":
		return true
	case kind == "WebFetch" || kind == "WebSearch":
		return cfg.Web != nil
	case kind == "Skill":
		return cfg.Skills != nil
	case kind == "ToolSearch":
		return cfg.ToolSearch != nil
	case kind == "SlashCommand":
		return cfg.Root != "" && cfg.Slash != nil
	case kind == "AskUserQuestion":
		return cfg.AskUser != nil
	case kind == "TaskOutput":
		return cfg.TaskOutput != nil
	case kind == "Task":
		return cfg.Task != nil
	case strings.HasPrefix(kind, "ChromeRelay"):
		return cfg.ChromeRelay != nil
	case kind == "run_script":
		return cfg.RunScript != nil
	case strings.HasPrefix(kind, "Browser"):
		return cfg.Browser != nil
	case strings.HasPrefix(kind, "PresentationList"):
		return cfg.Presentation != nil
	case kind == "PresentationValidate":
		return cfg.Root != "" && cfg.PresentationValidate != nil
	case cfg.Root == "":
		if !remoteAllows(kind, cfg) {
			return false
		}
		if kind == "EditHashline" {
			return cfg.Hashline != nil
		}
		return kind != "Read" || !hashline || cfg.Hashline != nil
	case kind == "Bash" || kind == "BashOutput" || kind == "KillShell":
		return cfg.Bash != nil
	case kind == "EditHashline":
		return cfg.Hashline != nil
	}
	return kind != "Read" || !hashline || cfg.Hashline != nil
}

// nativeKinds is tagNativeTool's kinds: a built-in of that name carries it
// (Edit carries EditHashline in hashline mode).
var nativeKinds = map[string]bool{
	"Read": true, "Write": true, "Edit": true, "PresentationListDesigns": true,
	"PresentationListLayouts": true, "PresentationListIcons": true, "PresentationValidate": true,
	"Grep": true, "Glob": true, "Bash": true, "BashOutput": true, "KillShell": true,
	"WebFetch": true, "WebSearch": true, "AttemptCompletion": true, "widgetReadme": true,
	"widgetRenderer": true, "pieChart": true, "barChart": true, "Skill": true, "ToolSearch": true,
	"SlashCommand": true, "AskUserQuestion": true, "TaskOutput": true, "Task": true,
	"BrowserOpen": true, "BrowserClick": true, "BrowserType": true, "BrowserEval": true,
	"BrowserBack": true, "BrowserForward": true, "BrowserReload": true, "BrowserClose": true,
	"BrowserRead": true, "BrowserReadDom": true, "BrowserScreenshot": true,
	"ChromeRelayListTabs": true, "ChromeRelayNavigate": true, "ChromeRelayClick": true,
	"ChromeRelayType": true, "ChromeRelayScreenshot": true, "ChromeRelayRead": true,
	"ChromeRelayReadDom": true, "ChromeRelayEval": true, "ChromeRelayScroll": true,
	"ChromeRelayUpload": true, "ChromeRelayBack": true, "ChromeRelayForward": true, "ChromeRelayCloseTab": true, "run_script": true,
}

// NativeKind is the kind a built-in named name is tagged with ("" none).
func NativeKind(name string, hashline bool) string {
	if name == "Edit" && hashline {
		return "EditHashline"
	}
	if nativeKinds[name] {
		return name
	}
	return ""
}

// NativeTags is toolSchemas' native entry for each tool (nil: none), with
// the safety mode Go resolved (MCPSafety, then the default table).
func NativeTags(tools []nodebridge.TurnTool, cfg *nodebridge.TurnNativeTools, hashline bool, goos string) []*nodebridge.TurnNativeTool {
	out := make([]*nodebridge.TurnNativeTool, len(tools))
	if cfg == nil {
		return out
	}
	for i, t := range tools {
		if t.MCP != nil || strings.Contains(t.Name, "__") {
			continue
		}
		kind := NativeKind(t.Name, hashline)
		if kind == "" || !NativeAllowed(kind, cfg, hashline, goos) {
			continue
		}
		mode, ok := MCPSafety.Mode(t.Name)
		if !ok {
			mode = DefaultSafetyMode(t.Name)
		}
		out[i] = &nodebridge.TurnNativeTool{Kind: kind, SafetyMode: mode}
	}
	return out
}

// nativeJSON is cfg as the wire carries it (null for none).
func nativeJSON(cfg *nodebridge.TurnNativeTools) []byte {
	b, _ := json.Marshal(cfg)
	return b
}

func tagsJSON(tags []*nodebridge.TurnNativeTool, tools []nodebridge.TurnTool) []byte {
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, t := range tools {
		if i > 0 {
			buf.WriteByte(',')
		}
		name, _ := json.Marshal(t.Name)
		tag, _ := json.Marshal(tags[i])
		buf.WriteString(`[` + string(name) + `,` + string(tag) + `]`)
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

func checkNative(q *Request, p *nodebridge.TurnPrepareResponse) []Outcome {
	o := Outcome{Part: "native tools"}
	if q.NativeWhy != "" {
		o.Why = q.NativeWhy
		return []Outcome{o}
	}
	if q.Native == nil {
		return nil // no history section: the other parts say so
	}
	in := *q.Native
	if p.WorkspacePath != nil {
		in.Root = *p.WorkspacePath
	}
	if p.WorkspaceHostID != nil {
		in.HostID = *p.WorkspaceHostID
	}
	in.Catalog = make([]string, 0, len(p.Tools))
	for _, t := range p.Tools {
		in.Catalog = append(in.Catalog, t.Name)
	}
	cfg, borrowed := BuildNative(in, p.NativeTools)
	a, b := nativeJSON(cfg), nativeJSON(p.NativeTools)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return []Outcome{o}
	}
	o.Agrees = true
	q.NativeBorrowed = borrowed
	for _, b := range borrowed {
		log.Printf("[GoPrepare] thread %s: native tools borrow %s", q.ThreadID, b)
	}
	p.NativeTools = cfg // adopted
	// The tags: nativeToolAllowed over Go's config.
	t := Outcome{Part: "native tags"}
	tags := NativeTags(p.Tools, cfg, in.Hashline, in.GOOS)
	nodeTags := make([]*nodebridge.TurnNativeTool, len(p.Tools))
	for i := range p.Tools {
		nodeTags[i] = p.Tools[i].Native
	}
	a, b = tagsJSON(tags, p.Tools), tagsJSON(nodeTags, p.Tools)
	if !bytes.Equal(a, b) {
		t.Diff = firstDiff(a, b)
		return []Outcome{o, t}
	}
	t.Agrees = true
	for i := range p.Tools {
		p.Tools[i].Native = tags[i] // adopted
	}
	return []Outcome{o, t}
}

// PTCSetupInGo: Node sends ptcPrepare's answer when the turn's tools hold
// run_script and the task runtime is Go's (server.ts goTurnBridge host
// nativeTools).
func PTCSetupInGo(in NativeInputs) bool {
	if in.on("ALMA_NODE_GEN_TASK_RUNTIME") || in.on("ALMA_NODE_GEN_OWNER") || in.on("ALMA_NODE_GEN_REGISTRY") {
		return false
	}
	for _, n := range in.Catalog {
		if n == "run_script" {
			return true
		}
	}
	return false
}

// PTCWorkingDirectory is ptcPrepare's workingDirectory in the turn's
// workspace: none on a remote host (the sandbox takes its temp dir), else
// getWorkspaceRoot().
func PTCWorkingDirectory(in NativeInputs) string {
	if in.HostID != "" {
		return ""
	}
	if in.Root != "" {
		return in.Root
	}
	return in.DefaultRoot
}
