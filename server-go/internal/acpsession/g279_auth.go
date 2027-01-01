package acpsession

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G279c: acp-launch.ts's auth and env helpers, and acp-session-manager.ts's
// MCP conversion for an agent on this computer — the pieces of
// buildAcpSessionConfig that are not the provider rows.

// AcpAuthMethodFor is acpAuthMethodFor: the provider's own auth method, else
// the one an agent can't start a session without (the Cursor CLI).
func AcpAuthMethodFor(acpCommand, configured string) string {
	if configured != "" {
		return configured
	}
	if acpCommand == "cursor-agent" || acpCommand == "agent" {
		return "cursor_login"
	}
	return ""
}

// AcpAgentKeyEnv is acpAgentKeyEnv: the env an agent reads a key pasted on
// the ACP provider from; nil for an agent without one, or no key.
func AcpAgentKeyEnv(acpCommand, apiKey string) map[string]*string {
	key := jsTrim(apiKey)
	if key == "" {
		return nil
	}
	name := ""
	switch acpCommand {
	case "commandcode":
		name = "COMMAND_CODE_API_KEY"
	case "dsh":
		name = "DEEPSEEK_API_KEY"
	case "codebuddy":
		name = "CODEBUDDY_API_KEY"
	case "cursor-agent", "agent":
		name = "CURSOR_API_KEY"
	default:
		return nil
	}
	return map[string]*string{name: &key}
}

var envNameRE = lazyre.New(`^[A-Za-z_][A-Za-z0-9_]*$`)

// AcpUserEnv is acpUserEnv: the provider's own NAME → string pairs (its
// acpEnv column), nil when there are none.
func AcpUserEnv(env any) map[string]string {
	o, ok := jsonx.AsObject(env)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, k := range o.Keys() {
		if v, ok := o.Val(k).(string); ok && envNameRE.MatchString(k) {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// WithAcpUserEnv is withAcpUserEnv: the user's env laid over env.
func WithAcpUserEnv(env map[string]*string, userEnv any) map[string]*string {
	user := AcpUserEnv(userEnv)
	if user == nil {
		return env
	}
	out := map[string]*string{}
	for k, v := range env {
		out[k] = v
	}
	for k, v := range user {
		v := v
		out[k] = &v
	}
	return out
}

var cmdLauncherRE = lazyre.New(`(?i)(^|[\\/])cmd(\.exe)?$`)
var codexAcpRE = lazyre.New(`(?i)codex-acp`)

// CodexAcpFlavor is codexAcpFlavor: "current" (@agentclientprotocol),
// "legacy" (Zed's) or "" for a launch that names neither. inspect reads a
// launch file's real path and head (nil: the files on disk).
func CodexAcpFlavor(command string, args []string, inspect func(string) string) string {
	if inspect == nil {
		inspect = inspectLaunchFile
	}
	fromText := func(text string) string {
		t := strings.ReplaceAll(text, `\`, "/")
		switch {
		case strings.Contains(t, CodexAcpPackage):
			return "current"
		case strings.Contains(t, LegacyCodexAcpPackage):
			return "legacy"
		}
		return ""
	}
	if IsNpxCommand(command) || cmdLauncherRE.MatchString(command) {
		found := fromText(strings.Join(args, " "))
		if found != "" || IsNpxCommand(command) {
			return found
		}
	}
	target, ok := "", false
	for _, a := range append([]string{command}, args...) {
		if codexAcpRE.MatchString(a) {
			target, ok = a, true
			break
		}
	}
	if !ok {
		return ""
	}
	if f := fromText(target); f != "" {
		return f
	}
	return fromText(inspect(target))
}

// inspectLaunchFile is inspectLaunchFile: a launch file's real path and the
// head of its text.
func inspectLaunchFile(file string) string {
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return ""
	}
	if abs, err := filepath.Abs(real); err == nil {
		real = abs
	}
	return real + "\n" + string(readHead(real, 4096))
}

var codexAcpAuthIDs = map[string]string{
	"openai-api-key": "api-key",
	"codex-api-key":  "api-key",
	"chatgpt":        "chat-gpt",
}

// CodexAcpAuthMethodID is codexAcpAuthMethodId: Zed's auth ids, as providers
// store them, in @agentclientprotocol/codex-acp's names for that adapter.
func CodexAcpAuthMethodID(authMethodID, command string, args []string, inspect func(string) string) string {
	mapped, ok := codexAcpAuthIDs[authMethodID]
	if authMethodID == "" || !ok {
		return authMethodID
	}
	if CodexAcpFlavor(command, args, inspect) == "current" {
		return mapped
	}
	return authMethodID
}

// ResolveMcpCommand is resolveMcpCommand: a bare stdio command as the
// absolute path PATH finds it at, else as it is.
func (h Host) ResolveMcpCommand(command string) string {
	if command == "" || strings.ContainsAny(command, `\/`) {
		return command
	}
	exts := []string{""}
	if h.win() && filepath.Ext(command) == "" {
		ext := h.getenv("PATHEXT")
		if ext == "" {
			ext = ".COM;.EXE;.BAT;.CMD"
		}
		exts = splitNonEmpty(ext, ";")
	}
	for _, dir := range strings.Split(h.getenv(h.pathKey()), h.delim()) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			c := filepath.Join(dir, command+ext)
			st, err := os.Stat(c)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			if !h.win() && st.Mode().Perm()&0o111 == 0 {
				continue
			}
			return c
		}
	}
	return command
}

// pathKey is the env's PATH key (Windows spells it as it likes).
func (h Host) pathKey() string {
	if !h.win() || h.Environ == nil {
		return "PATH"
	}
	for _, kv := range h.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") {
			return k
		}
	}
	return "PATH"
}

// ConvertMCPServersLocal is convertMcpServersToACPFormat with local: an agent
// on this computer gets each stdio command resolved and this server's PATH
// (unless the server's env sets its own), GitHub #308. ConvertMCPServers is
// the remote form: the records as they are.
func (h Host) ConvertMCPServersLocal(servers []MCPServer) []any {
	path := h.getenv(h.pathKey())
	local := make([]MCPServer, 0, len(servers))
	for _, s := range servers {
		cmd, stdio := s.Config["command"]
		if !s.Enabled || !stdio {
			local = append(local, s)
			continue
		}
		cfg := map[string]any{}
		for k, v := range s.Config {
			cfg[k] = v
		}
		env := map[string]any{}
		if e, ok := s.Config["env"].(map[string]any); ok {
			for k, v := range e {
				env[k] = v
			}
		}
		hasPath := false
		for k := range env {
			if strings.EqualFold(k, "PATH") {
				hasPath = true
			}
		}
		if path != "" && !hasPath {
			env["PATH"] = path
		}
		cfg["env"] = env
		if c, ok := cmd.(string); ok {
			cfg["command"] = h.ResolveMcpCommand(c)
		}
		local = append(local, MCPServer{Name: s.Name, Enabled: s.Enabled, Config: cfg})
	}
	return ConvertMCPServers(local)
}
