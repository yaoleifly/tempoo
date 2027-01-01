package herdr

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Per-pane permission tier for interactive coding agents.
const (
	PermissionModeAsk    = "ask"
	PermissionModeAuto   = "auto"
	PermissionModeBypass = "bypass"

	// PiPermissionLabel is the herdr-core terminal label recording a pi pane's
	// per-session permission tier ("ask" or "bypass"), readable by alma-live.ts
	// over HC_TERMINAL_SOCKET even across remote machines and despite pi
	// rewriting process.title.
	PiPermissionLabel = "alma.permission_mode"
)

// SupportsPermissionMode reports whether agent has an interactive ask/bypass
// permission tier controllable per pane.
func SupportsPermissionMode(agent string) bool {
	switch agent {
	case "claude", "codex", "agy", "pi", "omp", "opencode", "gemini", "grok", "devin", "amp", "codebuddy":
		return true
	default:
		return false
	}
}

// DefaultPermissionModeForAgent reports the agent's native permission behavior
// when started with no permission flags outside Alma's control: pi executes
// tools unconditionally and omp's schema default for tools.approvalMode is
// "yolo", while all other supported agents prompt by default.
func DefaultPermissionModeForAgent(agent string) string {
	if !SupportsPermissionMode(agent) {
		return ""
	}
	if agent == "pi" || agent == "omp" {
		return PermissionModeBypass
	}
	return PermissionModeAsk
}

// ParsePermissionMode normalizes a requested permission mode to "ask" or
// "bypass", returning "" for anything else.
func ParsePermissionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PermissionModeAsk:
		return PermissionModeAsk
	case PermissionModeBypass:
		return PermissionModeBypass
	default:
		return ""
	}
}

// ParseObservedPermissionMode normalizes an observed pane permission mode to
// "ask", "auto", or "bypass", returning "" for anything else.
func ParseObservedPermissionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PermissionModeAsk:
		return PermissionModeAsk
	case PermissionModeAuto:
		return PermissionModeAuto
	case PermissionModeBypass:
		return PermissionModeBypass
	default:
		return ""
	}
}

// ClaudePermissionModeFromRaw maps Claude Code's native permissionMode /
// permissions.defaultMode string to Alma's observed pane permission mode.
func ClaudePermissionModeFromRaw(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	switch {
	case isClaudeBypassMode(v):
		return PermissionModeBypass
	case isClaudeAutoMode(v):
		return PermissionModeAuto
	case strings.EqualFold(v, "default"), strings.EqualFold(v, "plan"), strings.EqualFold(v, "acceptEdits"):
		return PermissionModeAsk
	default:
		return ""
	}
}

// ClaudeSettingsPermissionMode reads Claude Code's merged settings layers
// (user -> project -> local -> managed) for permissions.defaultMode and maps it
// to an observed permission mode, returning "" if unset.
func ClaudeSettingsPermissionMode(configDir, projectDir, managed string) string {
	if configDir == "" {
		return ""
	}
	raw := ""
	for _, layer := range herdrtranscript.SettingsLayers(configDir, projectDir, managed) {
		o, ok := jsonx.AsObject(layer)
		if !ok {
			continue
		}
		perms, ok := jsonx.AsObject(o.Val("permissions"))
		if !ok {
			continue
		}
		if dm, ok := perms.Val("defaultMode").(string); ok && strings.TrimSpace(dm) != "" {
			raw = dm
		}
	}
	return ClaudePermissionModeFromRaw(raw)
}

func parseCodexConfigOverride(kv string) (key, val string, ok bool) {
	k, v, found := strings.Cut(kv, "=")
	if !found {
		return "", "", false
	}
	k = strings.ToLower(strings.TrimSpace(k))
	if k == "" {
		return "", "", false
	}
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		v = v[1 : len(v)-1]
	}
	return k, v, true
}

func isCodexPermissionConfigKey(key string) bool {
	return key == "approval_policy" || key == "sandbox_mode" || key == "features.guardian_approval"
}

func codexConfigOverride(args []string, i int) (key, val string, consume int, ok bool) {
	a := args[i]
	switch {
	case (a == "-c" || a == "--config") && i+1 < len(args):
		k, v, _ := parseCodexConfigOverride(args[i+1])
		return k, v, 2, true
	case strings.HasPrefix(a, "-c="):
		k, v, _ := parseCodexConfigOverride(strings.TrimPrefix(a, "-c="))
		return k, v, 1, true
	case strings.HasPrefix(a, "--config="):
		k, v, _ := parseCodexConfigOverride(strings.TrimPrefix(a, "--config="))
		return k, v, 1, true
	default:
		return "", "", 0, false
	}
}

// HasExplicitPermissionFlag reports whether args already contain an explicit
// permission/approval/sandbox CLI flag for agent.
func HasExplicitPermissionFlag(agent string, args []string) bool {
	var flags []string
	switch agent {
	case "claude":
		flags = []string{"--dangerously-skip-permissions", "--permission-mode"}
	case "codebuddy":
		flags = []string{"--dangerously-skip-permissions", "-y", "--permission-mode"}
	case "codex":
		flags = []string{"--dangerously-bypass-approvals-and-sandbox", "--yolo", "--full-auto", "--approve-for-me", "-a", "--ask-for-approval", "-s", "--sandbox"}
	case "agy":
		flags = []string{"--dangerously-skip-permissions", "--mode"}
	case "omp":
		flags = []string{"--auto-approve", "--yolo", "--approval-mode"}
	case "pi":
		flags = []string{"--approve", "-a", "--no-approve", "-na"}
	case "opencode":
		flags = []string{"--auto"}
	case "grok":
		flags = []string{"--always-approve", "--permission-mode"}
	case "devin":
		flags = []string{"--permission-mode"}
	case "amp":
		flags = []string{"--dangerously-allow-all"}
	case "gemini":
		flags = []string{"-y", "--yolo", "--approval-mode"}
	case "hermes":
		flags = []string{"--yolo"}
	default:
		return false
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if agent == "codex" {
			if k, _, consume, ok := codexConfigOverride(args, i); ok {
				if isCodexPermissionConfigKey(k) {
					return true
				}
				i += consume - 1
				continue
			}
		}
		for _, k := range flags {
			if a == k || strings.HasPrefix(a, k+"=") {
				return true
			}
		}
	}
	return false
}

// PermissionModeFromArgs infers "ask", "auto" (Claude Code), or "bypass" from
// an agent's CLI flag list (without argv[0]). Returns "" for unsupported agents.
func PermissionModeFromArgs(agent string, args []string) string {
	if !SupportsPermissionMode(agent) {
		return ""
	}
	switch agent {
	case "claude", "codebuddy": // CodeBuddy Code's flags are Claude Code's, and -y
		mode := PermissionModeAsk
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--dangerously-skip-permissions" || a == "-y" && agent == "codebuddy" {
				return PermissionModeBypass
			}
			if a == "--permission-mode" && i+1 < len(args) {
				v := args[i+1]
				switch {
				case isClaudeBypassMode(v):
					return PermissionModeBypass
				case isClaudeAutoMode(v):
					mode = PermissionModeAuto
				default:
					mode = PermissionModeAsk
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				switch {
				case isClaudeBypassMode(v):
					return PermissionModeBypass
				case isClaudeAutoMode(v):
					mode = PermissionModeAuto
				default:
					mode = PermissionModeAsk
				}
			}
		}
		return mode
	case "codex":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--dangerously-bypass-approvals-and-sandbox" || a == "--yolo" {
				return PermissionModeBypass
			}
			if k, v, consume, ok := codexConfigOverride(args, i); ok {
				if k == "approval_policy" && strings.EqualFold(v, "never") {
					return PermissionModeBypass
				}
				i += consume - 1
				continue
			}
			if (a == "-a" || a == "--ask-for-approval") && i+1 < len(args) {
				if strings.EqualFold(args[i+1], "never") {
					return PermissionModeBypass
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "-a=") {
				if strings.EqualFold(strings.TrimPrefix(a, "-a="), "never") {
					return PermissionModeBypass
				}
			}
			if strings.HasPrefix(a, "--ask-for-approval=") {
				if strings.EqualFold(strings.TrimPrefix(a, "--ask-for-approval="), "never") {
					return PermissionModeBypass
				}
			}
		}
		return PermissionModeAsk
	case "agy":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--dangerously-skip-permissions" {
				return PermissionModeBypass
			}
			if a == "--mode" && i+1 < len(args) {
				if isAgyBypassMode(args[i+1]) {
					return PermissionModeBypass
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "--mode=") {
				if isAgyBypassMode(strings.TrimPrefix(a, "--mode=")) {
					return PermissionModeBypass
				}
			}
		}
		return PermissionModeAsk
	case "omp":
		// omp's schema default for tools.approvalMode is "yolo" unless an
		// explicit non-yolo --approval-mode is passed.
		mode := PermissionModeBypass
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--auto-approve" || a == "--yolo" {
				return PermissionModeBypass
			}
			if a == "--approval-mode" && i+1 < len(args) {
				if strings.EqualFold(args[i+1], "yolo") {
					mode = PermissionModeBypass
				} else {
					mode = PermissionModeAsk
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "--approval-mode=") {
				if strings.EqualFold(strings.TrimPrefix(a, "--approval-mode="), "yolo") {
					mode = PermissionModeBypass
				} else {
					mode = PermissionModeAsk
				}
			}
		}
		return mode
	case "pi":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--approve" || a == "-a" {
				return PermissionModeBypass
			}
			if a == "--no-approve" || a == "-na" {
				return PermissionModeAsk
			}
		}
		return PermissionModeAsk
	case "opencode":
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "--auto" {
				return PermissionModeBypass
			}
		}
		return PermissionModeAsk
	case "grok":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--always-approve" {
				return PermissionModeBypass
			}
			if a == "--permission-mode" && i+1 < len(args) {
				if isGrokBypassMode(args[i+1]) {
					return PermissionModeBypass
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				if isGrokBypassMode(strings.TrimPrefix(a, "--permission-mode=")) {
					return PermissionModeBypass
				}
			}
		}
		return PermissionModeAsk
	case "devin":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "--permission-mode" && i+1 < len(args) {
				if strings.EqualFold(args[i+1], "dangerous") {
					return PermissionModeBypass
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				if strings.EqualFold(strings.TrimPrefix(a, "--permission-mode="), "dangerous") {
					return PermissionModeBypass
				}
			}
		}
		return PermissionModeAsk
	case "amp":
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "--dangerously-allow-all" {
				return PermissionModeBypass
			}
		}
		return PermissionModeAsk
	case "gemini":
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "--" {
				break
			}
			if a == "-y" || a == "--yolo" {
				return PermissionModeBypass
			}
			if a == "--approval-mode" && i+1 < len(args) {
				if strings.EqualFold(args[i+1], "yolo") {
					return PermissionModeBypass
				}
				i++
				continue
			}
			if strings.HasPrefix(a, "--approval-mode=") {
				if strings.EqualFold(strings.TrimPrefix(a, "--approval-mode="), "yolo") {
					return PermissionModeBypass
				}
			}
		}
		return PermissionModeAsk
	}
	return ""
}

// PermissionModeFromArgv infers "ask" or "bypass" from a process's full argv
// (skipping argv[0] when it is the binary name rather than a flag).
func PermissionModeFromArgv(agent string, argv []string) string {
	if !SupportsPermissionMode(agent) {
		return ""
	}
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		return PermissionModeFromArgs(agent, argv[1:])
	}
	return PermissionModeFromArgs(agent, argv)
}

func isClaudeBypassMode(v string) bool {
	return strings.EqualFold(v, "bypassPermissions") || strings.EqualFold(v, "dontAsk")
}

func isClaudeAutoMode(v string) bool {
	return strings.EqualFold(v, "auto")
}

func isAgyBypassMode(v string) bool {
	return strings.EqualFold(v, "auto")
}

func isGrokBypassMode(v string) bool {
	return strings.EqualFold(v, "bypassPermissions") || strings.EqualFold(v, "dontAsk") || strings.EqualFold(v, "auto")
}

// ApplyPermissionMode rewrites agent CLI flags to enforce mode ("ask" or
// "bypass") while preserving unrelated flags (model, effort, add-dir, etc.).
func ApplyPermissionMode(agent string, flags []string, mode string) []string {
	mode = ParsePermissionMode(mode)
	if !SupportsPermissionMode(agent) || mode == "" {
		return flags
	}
	out := make([]string, 0, len(flags)+2)
	switch agent {
	case "claude", "codebuddy":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-skip-permissions" || a == "-y" && agent == "codebuddy" {
				continue
			}
			if a == "--permission-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || isClaudeBypassMode(v) || isClaudeAutoMode(v) {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				if mode == PermissionModeBypass || isClaudeBypassMode(v) || isClaudeAutoMode(v) {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-skip-permissions"}, out...)
		}
		return out
	case "codex":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-bypass-approvals-and-sandbox" || a == "--yolo" {
				continue
			}
			if k, v, consume, ok := codexConfigOverride(flags, i); ok {
				if (mode == PermissionModeBypass && isCodexPermissionConfigKey(k)) ||
					(mode != PermissionModeBypass && k == "approval_policy" && strings.EqualFold(v, "never")) {
					i += consume - 1
					continue
				}
				out = append(out, flags[i:i+consume]...)
				i += consume - 1
				continue
			}
			if mode == PermissionModeBypass {
				if a == "--full-auto" || a == "--approve-for-me" {
					continue
				}
				if (a == "-a" || a == "--ask-for-approval" || a == "-s" || a == "--sandbox") && i+1 < len(flags) {
					i++
					continue
				}
				if strings.HasPrefix(a, "-a=") || strings.HasPrefix(a, "--ask-for-approval=") ||
					strings.HasPrefix(a, "-s=") || strings.HasPrefix(a, "--sandbox=") {
					continue
				}
			} else {
				if (a == "-a" || a == "--ask-for-approval") && i+1 < len(flags) {
					if strings.EqualFold(flags[i+1], "never") {
						i++
						continue
					}
					out = append(out, a, flags[i+1])
					i++
					continue
				}
				if strings.HasPrefix(a, "-a=") && strings.EqualFold(strings.TrimPrefix(a, "-a="), "never") {
					continue
				}
				if strings.HasPrefix(a, "--ask-for-approval=") && strings.EqualFold(strings.TrimPrefix(a, "--ask-for-approval="), "never") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-bypass-approvals-and-sandbox"}, out...)
		}
		return out
	case "agy":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-skip-permissions" {
				continue
			}
			if a == "--mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || isAgyBypassMode(v) {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--mode=") {
				v := strings.TrimPrefix(a, "--mode=")
				if mode == PermissionModeBypass || isAgyBypassMode(v) {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-skip-permissions"}, out...)
		}
		return out
	case "omp":
		hasAskMode := false
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--auto-approve" || a == "--yolo" {
				continue
			}
			if a == "--approval-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					i++
					continue
				}
				hasAskMode = true
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--approval-mode=") {
				v := strings.TrimPrefix(a, "--approval-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					continue
				}
				hasAskMode = true
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--auto-approve"}, out...)
		} else if !hasAskMode {
			// omp defaults tools.approvalMode to "yolo"; pass --approval-mode always-ask
			// explicitly so ask mode actually prompts for tool approval.
			out = append([]string{"--approval-mode", "always-ask"}, out...)
		}
		return out
	case "pi":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--approve" || a == "-a" || a == "--no-approve" || a == "-na" {
				continue
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--approve"}, out...)
		}
		return out
	case "opencode":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--auto" {
				continue
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--auto"}, out...)
		}
		return out
	case "grok":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--always-approve" {
				continue
			}
			if a == "--permission-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || isGrokBypassMode(v) {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				if mode == PermissionModeBypass || isGrokBypassMode(v) {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--always-approve"}, out...)
		}
		return out
	case "devin":
		hasAskMode := false
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--permission-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "dangerous") {
					i++
					continue
				}
				hasAskMode = true
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--permission-mode=") {
				v := strings.TrimPrefix(a, "--permission-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "dangerous") {
					continue
				}
				hasAskMode = true
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--permission-mode", "dangerous"}, out...)
		} else if !hasAskMode {
			// Pass --permission-mode auto explicitly so user config
			// permission_mode = "dangerous" cannot override ask mode.
			out = append([]string{"--permission-mode", "auto"}, out...)
		}
		return out
	case "amp":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "--dangerously-allow-all" {
				continue
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--dangerously-allow-all"}, out...)
		}
		return out
	case "gemini":
		for i := 0; i < len(flags); i++ {
			a := flags[i]
			if a == "--" {
				out = append(out, flags[i:]...)
				break
			}
			if a == "-y" || a == "--yolo" {
				continue
			}
			if a == "--approval-mode" && i+1 < len(flags) {
				v := flags[i+1]
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					i++
					continue
				}
				out = append(out, a, v)
				i++
				continue
			}
			if strings.HasPrefix(a, "--approval-mode=") {
				v := strings.TrimPrefix(a, "--approval-mode=")
				if mode == PermissionModeBypass || strings.EqualFold(v, "yolo") {
					continue
				}
			}
			out = append(out, a)
		}
		if mode == PermissionModeBypass {
			out = append([]string{"--yolo"}, out...)
		}
		return out
	}
	return flags
}

var piPermUnsafeRe = lazyre.New(`[^A-Za-z0-9._-]`)

// PiPermissionsDir returns ~/.cache/alma/pi-permissions.
func PiPermissionsDir(home string) string {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "alma", "pi-permissions")
}

func piPermissionKey(paneOrTerminalID string) string {
	id := strings.TrimSpace(paneOrTerminalID)
	if strings.HasPrefix(id, CorePrefix) {
		id = strings.TrimPrefix(id, CorePrefix)
	}
	if id == "" || strings.Contains(id, "/") {
		// Remote herdr-core addresses ("box/t1") use terminal.label over hc.
		return ""
	}
	return piPermUnsafeRe.ReplaceAllString(id, "_")
}

// WritePiPermissionMode persists a local pi pane's permission tier in
// ~/.cache/alma/pi-permissions/<id>.json so alma-live.ts enforces it without
// passing non-standard CLI flags to pi.
func WritePiPermissionMode(home, paneOrTerminalID, mode string) {
	mode = ParsePermissionMode(mode)
	key := piPermissionKey(paneOrTerminalID)
	dir := PiPermissionsDir(home)
	if mode == "" || key == "" || dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	file := filepath.Join(dir, key+".json")
	tmp := file + ".tmp"
	payload := obj("v", float64(1), "mode", mode, "at", float64(time.Now().UnixMilli()))
	if err := os.WriteFile(tmp, []byte(jsonx.MarshalString(payload)), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, file)
}

// ReadPiPermissionMode reads the persisted per-pane permission tier for a local
// pi pane from ~/.cache/alma/pi-permissions/<id>.json, returning "" if absent.
func ReadPiPermissionMode(home, paneOrTerminalID string) string {
	key := piPermissionKey(paneOrTerminalID)
	dir := PiPermissionsDir(home)
	if key == "" || dir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, key+".json"))
	if err != nil {
		return ""
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return ""
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return ""
	}
	s, _ := o.Val("mode").(string)
	return ParsePermissionMode(s)
}
