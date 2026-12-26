package lead

// hook.go is hook.ts: lead mode for herdr chats. Alma cannot take tools
// away from Claude Code or Codex, so a PreToolUse hook asks Alma about
// each call. The hook is inert in every chat but the ones in lead mode: it
// looks for this chat's marker file and exits at once when there is none.
//
//   - <dir>/panes/<pane>: one per herdr chat in lead mode, holding the URL
//     of the Alma that judges its calls.
//   - <dir>/lead-gate.sh (or lead-gate.ps1 on Windows): the hook,
//     registered once in Claude Code's settings.json and Codex's hooks.json
//     (PreToolUse). Its decision is Alma's /api/lead/gate; exit 2 with the
//     reason on stderr refuses.

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// hookAllowed is what a lead's agent may still call: its shell (checked),
// reading files and the web, asking, planning, skills. Reading is not doing
// the work (the shell's cat and grep read too), and a lead reads its skill.
var hookAllowed = map[string]bool{}

// shellTools are the shells, checked: Claude Code's Bash (PowerShell on
// Windows), Codex's, Grok Build's run_terminal_command.
var shellTools = map[string]bool{}

func init() {
	for _, t := range strings.Fields(`Bash BashOutput KillShell KillBash Skill WebSearch WebFetch AskUserQuestion TodoWrite
		TaskCreate TaskUpdate TaskList TaskGet ToolSearch EnterPlanMode ExitPlanMode Read Grep Glob LS
		shell exec_command local_shell web_search update_plan` +
		// Grok Build, which runs Claude Code's hooks under its own tool
		// names (read_file is how it reads a skill).
		` read_file hashline_read grep hashline_grep list_dir skill web_fetch todo_write ask_user_question
		get_command_or_subagent_output get_terminal_command_output kill_command_or_subagent kill_terminal_command
		search_tool enter_plan_mode exit_plan_mode`) {
		hookAllowed[t] = true
	}
	for _, t := range strings.Fields(`Bash PowerShell shell shell_command exec_command local_shell run_terminal_command`) {
		shellTools[t] = true
	}
}

// GateScriptName is GATE_SCRIPT_NAME.
const GateScriptName = "lead-gate.sh"

// WindowsGateScriptName is WINDOWS_GATE_SCRIPT_NAME.
const WindowsGateScriptName = "lead-gate.ps1"

func isLeadGateCommand(cmd string) bool {
	return strings.Contains(cmd, GateScriptName) || strings.Contains(cmd, WindowsGateScriptName)
}

// PaneMarkerName is a pane's marker file name: the pane id with each byte
// but [A-Za-z0-9._-] as _ (matches the script's tr).
func PaneMarkerName(pane string) string {
	b := []byte(pane)
	for i, c := range b {
		if !(isIdent(c) || c == '.' || c == '-') {
			b[i] = '_'
		}
	}
	return string(b)
}

var (
	shellProg = lazyre.New(`(^|/)(ba|z)?sh$`)
	shellFlag = lazyre.New(`^-l?c$`)
	psProg    = lazyre.New(`(?i)(^|[\\/])(powershell|pwsh)(\.exe)?$`)
	psFlag    = lazyre.New(`(?i)^-(c|command)$`)
)

// shellCommandOf is a shell call's script, and whether PowerShell runs it.
func shellCommandOf(input any, ps bool) (string, bool) {
	var cmd any
	if o, ok := input.(*jsonx.Object); ok {
		cmd = o.Val("command")
		if cmd == nil {
			cmd = o.Val("cmd")
		}
	}
	switch c := cmd.(type) {
	case string:
		return c, ps
	case []any:
		a := make([]string, len(c))
		for i, x := range c {
			s, ok := x.(string)
			if !ok {
				return "", ps
			}
			a[i] = s
		}
		// Codex runs ["bash", "-lc", "<script>"].
		if len(a) == 3 && shellProg.MatchString(a[0]) && shellFlag.MatchString(a[1]) {
			return a[2], false
		}
		// On Windows: ["powershell.exe", "-NoProfile", "-Command", "<script>"].
		if len(a) > 0 && psProg.MatchString(a[0]) {
			for i := 1; i < len(a); i++ {
				if psFlag.MatchString(a[i]) {
					if i == len(a)-2 {
						return a[i+1], true
					}
					break
				}
			}
		}
		return strings.Join(a, " "), false
	}
	return "", ps
}

// runsPowerShell is runsPowerShell: shell tools that run PowerShell, Claude
// Code's own; on Windows, Grok Build's and Codex's string-command shells.
func runsPowerShell(tool, goos string) bool {
	return tool == "PowerShell" || goos == "windows" && (tool == "run_terminal_command" || tool == "shell_command")
}

// HookRefusal is leadHookRefusal: why a lead's agent may not make this
// call, "" when it may. payload is the PreToolUse hook's input (tool_name,
// tool_input), Claude Code's, Codex's or Grok Build's (toolName,
// toolInput, with the snake_case keys as aliases).
func HookRefusal(payload any) string { return hookRefusal(payload, runtime.GOOS) }

func hookRefusal(payload any, goos string) string {
	p, _ := payload.(*jsonx.Object)
	tool := ""
	if p != nil {
		tool, _ = p.Val("tool_name").(string)
		if tool == "" {
			tool, _ = p.Val("toolName").(string)
		}
	}
	if tool == "" {
		return ""
	}
	if shellTools[tool] {
		input := p.Val("tool_input")
		if input == nil {
			input = p.Val("toolInput")
		}
		if why := ShellRefusal(shellCommandOf(input, runsPowerShell(tool, goos))); why != "" {
			return BashDenial(why)
		}
		return ""
	}
	if hookAllowed[tool] {
		return ""
	}
	return BashDenial("`" + tool + "` is not available to a lead")
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// gateScript is the hook. $1 is the agent; Alma's answer is allow or deny
// and the reason.
func gateScript(dir string) string {
	return `#!/bin/sh
# Alma lead mode (docs/lead.md): a herdr chat in lead mode directs threads
# and does not do the work itself. Written by Alma; inert in every chat
# Alma has not put in lead mode.
p="${HERDR_PANE_ID:-}"
if [ -z "$p" ] && [ -n "${HC_TERMINAL_ID:-}" ]; then p="hc:${HC_TERMINAL_ID}"; fi
[ -n "$p" ] || { cat >/dev/null 2>&1; exit 0; }
f=` + shQuote(filepath.Join(dir, "panes")) + `/"$(printf '%s' "$p" | LC_ALL=C tr -c 'A-Za-z0-9._-' '_')"
[ -f "$f" ] || { cat >/dev/null 2>&1; exit 0; }
u="$(head -n 1 "$f")"
r="$(curl -s -m 8 -H 'content-type: application/json' -H "x-lead-pane: $p" --data-binary @- "$u/api/lead/gate?agent=${1:-claude}" 2>/dev/null)" || exit 0
case "$r" in
deny*) printf '%s\n' "$r" | sed '1d' >&2; exit 2 ;;
esac
exit 0
`
}

// gateScriptWindows is the Windows PowerShell gate script (pure 7-bit ASCII,
// compatible with PowerShell 5.1 and PowerShell 7).
func gateScriptWindows() string {
	return `param([string]$Agent = 'claude')
# Alma lead mode (docs/lead.md): a herdr chat in lead mode directs threads
# and does not do the work itself. Written by Alma; inert in every chat
# Alma has not put in lead mode.
$ErrorActionPreference = 'Stop'

function Drain-Stdin {
    try {
        if ([Console]::IsInputRedirected) {
            [Console]::OpenStandardInput().CopyTo([System.IO.Stream]::Null)
        }
    } catch {}
}

if ([string]::IsNullOrEmpty($Agent)) { $Agent = 'claude' }
$p = $env:HERDR_PANE_ID
if ([string]::IsNullOrEmpty($p) -and -not [string]::IsNullOrEmpty($env:HC_TERMINAL_ID)) {
    $p = 'hc:' + $env:HC_TERMINAL_ID
}
if ([string]::IsNullOrEmpty($p)) {
    Drain-Stdin
    exit 0
}

$utf8 = New-Object System.Text.UTF8Encoding($false)
$paneBytes = $utf8.GetBytes($p)
$sb = New-Object System.Text.StringBuilder($paneBytes.Length)
foreach ($b in $paneBytes) {
    if (($b -ge 48 -and $b -le 57) -or ($b -ge 65 -and $b -le 90) -or ($b -ge 97 -and $b -le 122) -or $b -eq 46 -or $b -eq 95 -or $b -eq 45) {
        [void]$sb.Append([char]$b)
    } else {
        [void]$sb.Append('_')
    }
}
$f = Join-Path (Join-Path $PSScriptRoot 'panes') $sb.ToString()
if (-not (Test-Path -LiteralPath $f -PathType Leaf)) {
    Drain-Stdin
    exit 0
}

$r = ''
try {
    $u = ''
    foreach ($line in [System.IO.File]::ReadLines($f)) {
        $u = $line.Trim()
        break
    }
    if ([string]::IsNullOrEmpty($u)) {
        Drain-Stdin
        exit 0
    }
    $ms = New-Object System.IO.MemoryStream
    try {
        if ([Console]::IsInputRedirected) {
            [Console]::OpenStandardInput().CopyTo($ms)
        }
        $body = $ms.ToArray()
    } finally {
        $ms.Dispose()
    }
    $url = "$u/api/lead/gate?agent=$([System.Uri]::EscapeDataString($Agent))"
    $req = [System.Net.HttpWebRequest][System.Net.WebRequest]::Create($url)
    $req.Method = 'POST'
    $req.ContentType = 'application/json'
    $req.Timeout = 8000
    $req.ReadWriteTimeout = 8000
    $req.Proxy = New-Object System.Net.WebProxy
    $req.Headers.Add('x-lead-pane', $p)
    $req.ContentLength = $body.Length
    $reqStream = $req.GetRequestStream()
    try {
        if ($body.Length -gt 0) {
            $reqStream.Write($body, 0, $body.Length)
        }
    } finally {
        $reqStream.Dispose()
    }
    $resp = $req.GetResponse()
    try {
        $sr = New-Object System.IO.StreamReader($resp.GetResponseStream(), $utf8)
        try {
            $r = $sr.ReadToEnd()
        } finally {
            $sr.Dispose()
        }
    } finally {
        $resp.Dispose()
    }
} catch {
    exit 0
}

if ($r -and $r.StartsWith('deny', [System.StringComparison]::Ordinal)) {
    $nl = $r.IndexOf("` + "`" + `n")
    if ($nl -ge 0) {
        $msg = $r.Substring($nl + 1)
        if ($msg.Length -gt 0) {
            try {
                $errBytes = $utf8.GetBytes($msg)
                $stderr = [Console]::OpenStandardError()
                $stderr.Write($errBytes, 0, $errBytes.Length)
                $stderr.Flush()
            } catch {}
        }
    }
    exit 2
}
exit 0
`
}

type hookEnv struct {
	goos   string
	env    map[string]string
	exists func(string) bool
}

type winPSRunner struct {
	exe  string
	bare bool
}

func isNonDirFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func firstHookEnv(envs []*hookEnv) *hookEnv {
	for _, e := range envs {
		if e != nil {
			return e
		}
	}
	return nil
}

func envGetCI(env map[string]string, name string) string {
	if env != nil {
		if v, ok := env[name]; ok {
			return v
		}
		for k, v := range env {
			if strings.EqualFold(k, name) {
				return v
			}
		}
		return ""
	}
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func joinWin(base string, parts ...string) string {
	sep := string(filepath.Separator)
	if strings.Contains(base, `\`) {
		sep = `\`
	}
	out := base
	for _, part := range parts {
		if part == "" {
			continue
		}
		if strings.HasSuffix(out, `\`) || strings.HasSuffix(out, `/`) {
			out += part
		} else {
			out += sep + part
		}
	}
	return out
}

func resolveWindowsPSRunner(he *hookEnv) (winPSRunner, bool) {
	var env map[string]string
	exists := isNonDirFile
	if he != nil {
		env = he.env
		if he.exists != nil {
			exists = he.exists
		}
	}
	var dirs []string
	for _, raw := range strings.Split(envGetCI(env, "PATH"), ";") {
		dir := strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), `"`))
		if dir != "" {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		if exists(joinWin(dir, "powershell.exe")) {
			return winPSRunner{exe: "powershell.exe", bare: true}, true
		}
	}
	for _, dir := range dirs {
		if exists(joinWin(dir, "pwsh.exe")) {
			return winPSRunner{exe: "pwsh.exe", bare: true}, true
		}
	}
	sysRoot := strings.TrimSpace(envGetCI(env, "SystemRoot"))
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	fallback := joinWin(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if exists(fallback) {
		return winPSRunner{exe: fallback, bare: false}, true
	}
	return winPSRunner{}, false
}

func needsExeQuote(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || strings.ContainsRune("$&();'\"", r) {
			return true
		}
	}
	return false
}

func windowsGateCommand(r winPSRunner, script, agent string) string {
	slashScript := strings.ReplaceAll(script, `\`, `/`)
	var scriptArg string
	if !strings.ContainsAny(slashScript, "$`\"") {
		scriptArg = `"` + slashScript + `"`
	} else if agent == "codex" {
		scriptArg = psQuote(slashScript)
	} else {
		scriptArg = shQuote(slashScript)
	}
	var exePart string
	if r.bare {
		exePart = r.exe
	} else if agent == "codex" {
		if needsExeQuote(r.exe) {
			exePart = "& " + psQuote(r.exe)
		} else {
			exePart = r.exe
		}
	} else {
		slashExe := strings.ReplaceAll(r.exe, `\`, `/`)
		if needsExeQuote(slashExe) {
			exePart = `"` + slashExe + `"`
		} else {
			exePart = slashExe
		}
	}
	return exePart + " -NoProfile -ExecutionPolicy Bypass -File " + scriptArg + " " + agent
}

type gateTarget struct {
	script  string
	body    string
	chmod   bool
	command func(agent string) string
}

func resolveGateTarget(dir string, he *hookEnv) *gateTarget {
	goos := runtime.GOOS
	if he != nil && he.goos != "" {
		goos = he.goos
	}
	if goos != "windows" {
		script := filepath.Join(dir, GateScriptName)
		return &gateTarget{
			script:  script,
			body:    gateScript(dir),
			chmod:   true,
			command: func(agent string) string { return "sh " + shQuote(script) + " " + agent },
		}
	}
	runner, ok := resolveWindowsPSRunner(he)
	if !ok {
		return nil
	}
	script := filepath.Join(dir, WindowsGateScriptName)
	return &gateTarget{
		script:  script,
		body:    gateScriptWindows(),
		chmod:   false,
		command: func(agent string) string { return windowsGateCommand(runner, script, agent) },
	}
}

func writeGateScript(dir string, target *gateTarget) error {
	if err := os.MkdirAll(filepath.Join(dir, "panes"), 0o755); err != nil {
		return err
	}
	if cur, err := os.ReadFile(target.script); err != nil || string(cur) != target.body {
		mode := os.FileMode(0o644)
		if target.chmod {
			mode = 0o755
		}
		if err := os.WriteFile(target.script, []byte(target.body), mode); err != nil {
			return err
		}
		if target.chmod {
			if err := os.Chmod(target.script, 0o755); err != nil {
				return err
			}
		}
	}
	return nil
}

// readJSONObject is readJson: {} for no file, nil for one that is not a
// JSON object (left alone).
func readJSONObject(file string) *jsonx.Object {
	b, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return jsonx.NewObject()
		}
		return nil
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil
	}
	o, _ := v.(*jsonx.Object)
	return o
}

func readExistingJSONObject(file string) *jsonx.Object {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil
	}
	o, _ := v.(*jsonx.Object)
	return o
}

func writeJSONAtomic(file string, v any, indent string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".alma-" + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.WriteFile(tmp, append(jsonx.MarshalIndent(v, indent), '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

func hookEntryIsOurs(e any) bool {
	o, ok := e.(*jsonx.Object)
	if !ok {
		return false
	}
	hs, _ := o.Val("hooks").([]any)
	for _, h := range hs {
		ho, ok := h.(*jsonx.Object)
		if !ok {
			continue
		}
		if c, ok := ho.Val("command").(string); ok && isLeadGateCommand(c) {
			return true
		}
	}
	return false
}

func hasLeadHook(file string) bool {
	cfg := readExistingJSONObject(file)
	if cfg == nil {
		return false
	}
	hooks, ok := cfg.Val("hooks").(*jsonx.Object)
	if !ok {
		return false
	}
	list, ok := hooks.Val("PreToolUse").([]any)
	if !ok {
		return false
	}
	for _, e := range list {
		if hookEntryIsOurs(e) {
			return true
		}
	}
	return false
}

// removeHookFrom removes Alma's PreToolUse entry from one agent's config,
// deleting empty PreToolUse / hooks containers cleanly while leaving all
// other fields intact.
func removeHookFrom(file string) (bool, error) {
	cfg := readExistingJSONObject(file)
	if cfg == nil {
		return false, nil
	}
	hooks, ok := cfg.Val("hooks").(*jsonx.Object)
	if !ok {
		return false, nil
	}
	list, ok := hooks.Val("PreToolUse").([]any)
	if !ok {
		return false, nil
	}
	var rest []any
	for _, e := range list {
		if !hookEntryIsOurs(e) {
			rest = append(rest, e)
		}
	}
	if len(rest) == len(list) {
		return false, nil
	}
	if len(rest) == 0 {
		hooks.Delete("PreToolUse")
	} else {
		hooks.Set("PreToolUse", rest)
	}
	if hooks.Len() == 0 {
		cfg.Delete("hooks")
	} else {
		cfg.Set("hooks", hooks)
	}
	return true, writeJSONAtomic(file, cfg, "  ")
}

// ensureHookIn adds (or repoints) our PreToolUse entry in one agent's
// config. A config that is not JSON is left alone. Reports whether the
// file changed.
func ensureHookIn(file, command string) (bool, error) {
	cfg := readJSONObject(file)
	if cfg == nil {
		return false, nil
	}
	hooks, ok := cfg.Val("hooks").(*jsonx.Object)
	if !ok {
		hooks = jsonx.NewObject()
	}
	list, _ := hooks.Val("PreToolUse").([]any)
	commandOf := func(h any) (string, bool) {
		o, ok := h.(*jsonx.Object)
		if !ok {
			return "", false
		}
		c, ok := o.Val("command").(string)
		return c, ok
	}
	var ours, rest []any
	for _, e := range list {
		if hookEntryIsOurs(e) {
			ours = append(ours, e)
		} else {
			rest = append(rest, e)
		}
	}
	if len(ours) == 1 {
		hs, _ := ours[0].(*jsonx.Object).Val("hooks").([]any)
		if len(hs) == 1 {
			if c, _ := commandOf(hs[0]); c == command {
				return false, nil
			}
		}
	}
	h := jsonx.NewObject()
	h.Set("type", "command")
	h.Set("command", command)
	h.Set("timeout", 15.0)
	entry := jsonx.NewObject()
	entry.Set("matcher", "*")
	entry.Set("hooks", []any{h})
	hooks.Set("PreToolUse", append(append([]any{}, rest...), entry))
	cfg.Set("hooks", hooks)
	return true, writeJSONAtomic(file, cfg, "  ")
}

// HookInstall is what installHooks did.
type HookInstall struct {
	Script        string
	Claude, Codex bool
}

// installHooks writes the hook and registers it with Claude Code and Codex
// (when they are set up under home). Agents read their hooks when a
// session starts: a session already running gets the gate when it next
// starts; until then the lead mode note is all it has. Codex runs a new
// hook once the user trusts it (its /hooks review); Alma does not trust it
// on their behalf.
func installHooks(dir, home string, env ...*hookEnv) (HookInstall, error) {
	claudeFile := filepath.Join(home, ".claude", "settings.json")
	codexFile := filepath.Join(home, ".codex", "hooks.json")
	target := resolveGateTarget(dir, firstHookEnv(env))
	if target == nil {
		log.Printf("[lead] PowerShell not found on Windows; skipping lead gate hook")
		if _, err := removeHookFrom(claudeFile); err != nil {
			log.Printf("[lead] claude hook: %v", err)
		}
		if _, err := removeHookFrom(codexFile); err != nil {
			log.Printf("[lead] codex hook: %v", err)
		}
		return HookInstall{}, nil
	}
	if err := writeGateScript(dir, target); err != nil {
		return HookInstall{}, err
	}
	has := func(d string) bool { _, err := os.Stat(filepath.Join(home, d)); return err == nil }
	out := HookInstall{Script: target.script}
	if has(".claude") {
		if _, err := ensureHookIn(claudeFile, target.command("claude")); err != nil {
			log.Printf("[lead] claude hook: %v", err)
		} else {
			out.Claude = true
		}
	}
	if has(".codex") {
		if _, err := ensureHookIn(codexFile, target.command("codex")); err != nil {
			log.Printf("[lead] codex hook: %v", err)
		} else {
			out.Codex = true
		}
	}
	return out, nil
}

// repairHooks upgrades or cleans up existing Alma lead-gate hooks already
// present in Claude Code / Codex configs without creating files when none
// are present.
func repairHooks(dir, home string, env ...*hookEnv) (HookInstall, error) {
	claudeFile := filepath.Join(home, ".claude", "settings.json")
	codexFile := filepath.Join(home, ".codex", "hooks.json")
	hasClaude := hasLeadHook(claudeFile)
	hasCodex := hasLeadHook(codexFile)
	if !hasClaude && !hasCodex {
		return HookInstall{}, nil
	}
	target := resolveGateTarget(dir, firstHookEnv(env))
	if target == nil {
		log.Printf("[lead] PowerShell not found on Windows; removing broken lead gate hook")
		if hasClaude {
			if _, err := removeHookFrom(claudeFile); err != nil {
				log.Printf("[lead] claude hook: %v", err)
			}
		}
		if hasCodex {
			if _, err := removeHookFrom(codexFile); err != nil {
				log.Printf("[lead] codex hook: %v", err)
			}
		}
		return HookInstall{}, nil
	}
	if err := writeGateScript(dir, target); err != nil {
		return HookInstall{}, err
	}
	out := HookInstall{Script: target.script}
	if hasClaude {
		if _, err := ensureHookIn(claudeFile, target.command("claude")); err != nil {
			log.Printf("[lead] claude hook: %v", err)
		} else {
			out.Claude = true
		}
	}
	if hasCodex {
		if _, err := ensureHookIn(codexFile, target.command("codex")); err != nil {
			log.Printf("[lead] codex hook: %v", err)
		} else {
			out.Codex = true
		}
	}
	return out, nil
}

// syncPaneMarkers puts the panes in want (pane → Alma URL) in lead mode
// and takes every other pane out.
func syncPaneMarkers(dir string, want map[string]string) error {
	panes := filepath.Join(dir, "panes")
	if len(want) == 0 {
		if _, err := os.Stat(panes); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	if err := os.MkdirAll(panes, 0o755); err != nil {
		return err
	}
	keep := map[string]string{}
	for pane, url := range want {
		keep[PaneMarkerName(pane)] = url
	}
	ents, err := os.ReadDir(panes)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if _, ok := keep[e.Name()]; !ok {
			_ = os.Remove(filepath.Join(panes, e.Name()))
		}
	}
	for name, url := range keep {
		file := filepath.Join(panes, name)
		if cur, err := os.ReadFile(file); err == nil && string(cur) == url+"\n" {
			continue
		}
		if err := os.WriteFile(file, []byte(url+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ModeNote is leadModeNote: what a herdr chat is told when its lead mode
// changes.
func ModeNote(on bool) string {
	if on {
		return "Lead mode is on for this conversation. You lead: plan, split the goal into threads and start them with " +
			"`alma lead spawn [--agent claude|codex|alma] [--workspace WS] [--cwd DIR] \"<title>\" \"<everything it needs>\"`, follow up with " +
			"`alma lead send`, `alma lead wait` and `alma lead read`, and report to me. Do not edit files or run programs " +
			"yourself: your shell runs `alma` and text filters only, and other tools that do the work are refused. " +
			"The alma-lead skill has the details. Reply in one line that you are ready."
	}
	return "Lead mode is off for this conversation: you can do the work yourself again. Threads you started keep reporting here. Reply in one line."
}
