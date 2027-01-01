package acphost

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/llmproxy"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// G279c: buildAcpSessionConfig + agentLaunch + convertMcpServersToACPFormat
// (electron/server.ts, acp-session-manager.ts), the session config an ACP
// turn's prepare hands the Go host, worked out in Go.

// ErrConfigNode: a config this port leaves to Node (an SSH project whose
// host Go can't read, a Copilot account Node owns).
var ErrConfigNode = errors.New("acphost: the agent's session config is Node's")

// ConfigDeps are what the config reads besides the ACP provider's row.
type ConfigDeps struct {
	// Port is the server's port (the local proxies' URLs).
	Port int
	// Provider is getProviderByIdFromDatabaseOnly (nil, nil: none).
	Provider func(ctx context.Context, id string) (*jsonx.Object, error)
	// MCPServer is getMCPServerById (nil, nil: none).
	MCPServer func(ctx context.Context, id string) (*acpsession.MCPServer, error)
	// Workspace is the project at a folder: its SSH host ("" local) and
	// additionalPathsForWorkspacePath.
	Workspace func(ctx context.Context, path string) (hostID string, additional []string)
	// CopilotToken is copilotService's token for an account ("" the first
	// one's); nil leaves a Copilot-linked agent to Node.
	CopilotToken func(ctx context.Context, accountID string) (string, error)
	// RemoteHost is getRemoteHost(id) for an SSH project's agent; nil, or
	// ok false, leaves the agent to Node.
	RemoteHost func(ctx context.Context, id string) (r RemoteSSH, ok bool)
	Host       acpsession.Host
	// Cwd is process.cwd(); Exists is fs.existsSync; Inspect reads a launch
	// file (nil: the disk).
	Cwd     func() string
	Exists  func(string) bool
	Inspect func(string) string
}

func str(o *jsonx.Object, k string) string {
	if o == nil {
		return ""
	}
	s, _ := o.Val(k).(string)
	return s
}

func strList(v any) []string {
	l, _ := v.([]any)
	out := []string{}
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func ptr(s string) *string { return &s }

// UserContextWindow is the Context Window override the user set on the
// provider's model (availableModels[].capabilityOverrides.contextWindow), 0
// when none.
func UserContextWindow(provider *jsonx.Object, modelID string) int {
	models, _ := provider.Val("availableModels").([]any)
	for _, m := range models {
		mo, ok := jsonx.AsObject(m)
		if !ok || mo.Val("id") != modelID {
			continue
		}
		if o, ok := jsonx.AsObject(mo.Val("capabilityOverrides")); ok {
			if n, ok := o.Val("contextWindow").(float64); ok && n == float64(int(n)) {
				return int(n)
			}
		}
		return 0
	}
	return 0
}

var openAICompatible = map[string]bool{"openai": true, "deepseek": true, "azure": true, "custom": true,
	"aihubmix": true, "volcengine": true, "zai-coding-plan": true}

// BuildTurnACPConfig is buildAcpSessionConfig + agentLaunch for an agent on
// this computer, MCP servers in ACP's shape: prepare's acp.config.
func BuildTurnACPConfig(ctx context.Context, d ConfigDeps, provider *jsonx.Object, modelID, workspacePath string) (*nodebridge.TurnACPConfig, error) {
	acpCommand := str(provider, "acpCommand")
	if acpCommand == "" {
		return nil, errors.New("ACP command is required for ACP provider")
	}
	var servers []acpsession.MCPServer
	for _, id := range strList(provider.Val("acpMcpServerIds")) {
		if d.MCPServer == nil {
			return nil, ErrConfigNode
		}
		s, err := d.MCPServer(ctx, id)
		if err != nil {
			return nil, err
		}
		if s != nil {
			servers = append(servers, *s)
		}
	}
	mapping, _ := jsonx.AsObject(provider.Val("acpModelMapping"))
	var env map[string]*string
	linkedID := ""
	if pid := str(provider, "acpApiProviderId"); pid != "" {
		if d.Provider == nil {
			return nil, ErrConfigNode
		}
		linked, err := d.Provider(ctx, pid)
		if err != nil {
			return nil, err
		}
		if linked != nil && str(linked, "apiKey") != "" {
			typ, base, lid := str(linked, "type"), str(linked, "baseURL"), str(linked, "id")
			switch acpCommand {
			case "claude-code-acp":
				var baseURL string
				switch {
				case typ == "anthropic":
					baseURL = or(base, "https://api.anthropic.com")
				case typ == "openrouter":
					baseURL = "https://openrouter.ai/api"
				case typ == "moonshot":
					baseURL = "https://api.moonshot.ai/anthropic"
					if strings.Contains(base, "moonshot.cn") {
						baseURL = "https://api.moonshot.cn/anthropic"
					}
				case typ == "kimi-coding-plan":
					baseURL = or(base, "https://api.kimi.com/coding/v1")
				case openAICompatible[typ]:
					baseURL = "http://localhost:" + strconv.Itoa(d.Port) + "/anthropic-proxy/" + lid
				default:
					baseURL = or(base, "https://api.anthropic.com")
				}
				if openAICompatible[typ] {
					linkedID = lid
				}
				env = map[string]*string{"ANTHROPIC_BASE_URL": ptr(baseURL), "ANTHROPIC_AUTH_TOKEN": ptr(str(linked, "apiKey"))}
				if typ != "anthropic" && typ != "kimi-coding-plan" {
					def := or(str(mapping, "defaultModel"), modelID)
					env["ANTHROPIC_MODEL"] = ptr(def)
					env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = ptr(or(str(mapping, "opusModel"), def))
					env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = ptr(or(str(mapping, "sonnetModel"), def))
					env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = ptr(or(str(mapping, "haikuModel"), def))
					env["CLAUDE_CODE_SUBAGENT_MODEL"] = ptr(or(str(mapping, "subagentModel"), def))
				}
				log.Printf("[ACP] Using linked provider %q (%s) for Claude Code: %s", str(linked, "name"), typ, baseURL)
			case "codex-acp":
				key := str(linked, "apiKey")
				if typ == "copilot" {
					if d.CopilotToken == nil {
						return nil, ErrConfigNode
					}
					if key, err = d.CopilotToken(ctx, str(linked, "copilotAccountId")); err != nil {
						return nil, err
					}
				}
				address := "http://localhost:" + strconv.Itoa(d.Port) + "/proxy/" + lid
				if workspacePath != "" && d.Workspace != nil {
					// An SSH project's Codex can't reach the proxy here.
					if host, _ := d.Workspace(ctx, workspacePath); host != "" {
						address = llmproxy.ProviderBaseURL(typ, base)
					}
				}
				env = map[string]*string{"OPENAI_BASE_URL": ptr(address), "OPENAI_API_KEY": ptr(key)}
				linkedID = lid
				log.Printf("[ACP] Using Responses API proxy for provider %q (%s), model %s", str(linked, "name"), typ, modelID)
			}
		}
	}

	authMethodID := ""
	if env != nil {
		if acpCommand == "codex-acp" {
			authMethodID = "openai-api-key" // no sign-in: CodexKeyLaunch, below
		}
	} else {
		authMethodID = acpsession.AcpAuthMethodFor(acpCommand, str(provider, "acpAuthMethodId"))
		env = acpsession.AcpAgentKeyEnv(acpCommand, str(provider, "apiKey"))
	}
	env = acpsession.WithAcpUserEnv(env, provider.Val("acpEnv"))
	compactWindow := UserContextWindow(provider, modelID)
	env = acpsession.ClaudeCodeCompactEnv(env, acpsession.IsClaudeCodeAcp(acpCommand, strList(provider.Val("acpArgs"))), compactWindow)

	target := ""
	if linkedID != "" {
		if acpCommand == "claude-code-acp" {
			first := ""
			if linked, _ := d.Provider(ctx, str(provider, "acpApiProviderId")); linked != nil {
				if m := strList(linked.Val("models")); len(m) > 0 {
					first = m[0]
				}
			}
			target = or(str(mapping, "defaultModel"), or(first, modelID))
		} else {
			target = modelID
		}
	}

	args := strList(provider.Val("acpArgs"))
	spawn := d.Host.ResolveAcpSpawn(acpCommand, args)
	cwd := workspacePath
	if cwd == "" {
		if d.Cwd != nil {
			cwd = d.Cwd()
		} else {
			cwd, _ = os.Getwd()
		}
	}
	authMethodID, launchArgs, env := acpsession.CodexKeyLaunch(linkedID != "", authMethodID, spawn.Command, spawn.Args, env, d.Inspect)
	c := &nodebridge.TurnACPConfig{
		Command: spawn.Command, Args: launchArgs, Cwd: cwd,
		AuthMethodID:     authMethodID,
		Agent:            &nodebridge.TurnACPAgent{Command: acpCommand, Args: args},
		APIProviderEnv:   env,
		LinkedProviderID: linkedID,
		TargetModelID:    target,
	}
	if compactWindow > 0 {
		c.CompactWindow = compactWindow // held for every agent
	}
	if acpCommand == "claude-code-acp" {
		c.PassthroughModelIDs = acpsession.MappedModelIDs(modelMapping(mapping))
	}
	// agentLaunch: an SSH project's agent runs on its host, over ssh, as
	// configured (not resolved here) and started from the home folder; a
	// local project's folder must be here.
	if workspacePath != "" && d.Workspace != nil {
		host, additional := d.Workspace(ctx, workspacePath)
		c.AdditionalDirectories = additional
		if host != "" {
			if d.RemoteHost == nil {
				return nil, ErrConfigNode
			}
			r, ok := d.RemoteHost(ctx, host)
			if !ok {
				return nil, ErrConfigNode
			}
			c.Command = r.Bin
			c.Args = remoteAgentArgs(r, remoteAgentScript(cwd, acpCommand, args, c.APIProviderEnv))
			c.StdinFirst = remoteEnvLine(c.APIProviderEnv)
			c.Remote = &nodebridge.TurnACPRemote{Command: acpCommand, Target: r.Name}
			c.SpawnCwd = d.Host.Home
			if c.SpawnCwd == "" {
				c.SpawnCwd, _ = os.UserHomeDir()
			}
			c.MCPServers = acpsession.ConvertMCPServers(servers)
			return c, nil
		}
	}
	exists := d.Exists
	if exists == nil {
		exists = func(p string) bool { _, err := os.Stat(p); return err == nil }
	}
	if cwd != "" && !exists(cwd) {
		return nil, &AgentStartError{"The project folder " + cwd + " is not on this computer, so the agent can't start in it."}
	}
	c.MCPServers = d.Host.ConvertMCPServersLocal(servers)
	return c, nil
}

func modelMapping(o *jsonx.Object) *acpsession.ModelMapping {
	if o == nil {
		return nil
	}
	return &acpsession.ModelMapping{DefaultModel: str(o, "defaultModel"), OpusModel: str(o, "opusModel"),
		SonnetModel: str(o, "sonnetModel"), HaikuModel: str(o, "haikuModel"), SubagentModel: str(o, "subagentModel")}
}

// AgentStartError is AcpAgentStartError: the turn shows it, it does not wait.
type AgentStartError struct{ Msg string }

func (e *AgentStartError) Error() string { return e.Msg }
