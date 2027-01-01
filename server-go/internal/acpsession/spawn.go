package acpsession

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// getOrCreateSession's createACPProvider: a session's agent is an
// acp.Provider, spawned on its first connect.

// MCPServer is the part of an MCP server record a session needs.
type MCPServer struct {
	Name    string
	Enabled bool
	Config  map[string]any
}

// ConvertMCPServers is convertMcpServersToACPFormat.
func ConvertMCPServers(servers []MCPServer) []any {
	out := []any{}
	for _, s := range servers {
		if !s.Enabled {
			continue
		}
		if _, stdio := s.Config["command"]; stdio {
			args, _ := s.Config["args"].([]any)
			if args == nil {
				args = []any{}
			}
			env, _ := s.Config["env"].(map[string]any)
			if env == nil {
				env = map[string]any{}
			}
			// ACP's McpServerStdio: no type, env a list of {name, value}.
			vars := []any{}
			for _, k := range sortedKeys(env) {
				vars = append(vars, jsjson.Obj("name", k, "value", fmt.Sprint(env[k])))
			}
			out = append(out, jsjson.Obj("name", s.Name, "command", s.Config["command"], "args", args, "env", vars))
			continue
		}
		out = append(out, jsjson.Obj("type", "sse", "name", s.Name, "url", s.Config["url"], "headers", []any{}))
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ModelAgent is a session's acp.Provider as the manager's Agent.
type ModelAgent struct{ Provider *acp.Provider }

// Model is the provider's language model (created on first use).
func (a *ModelAgent) Model() *acp.Model { return a.Provider.Call() }

// An unopened agent is reusable; a transport that has finished closing is not.
func (a *ModelAgent) disconnected() bool {
	if model := a.Provider.Model(); model != nil {
		if connection := model.Connection(); connection != nil {
			select {
			case <-connection.Done():
				return true
			default:
			}
		}
	}
	return false
}

// Pid implements Agent.
func (a *ModelAgent) Pid() int {
	if m := a.Provider.Model(); m != nil {
		return m.AgentPID()
	}
	return 0
}

// AgentSessionID is the agent's ACP session id ("" before one starts).
func (a *ModelAgent) AgentSessionID() string {
	if m := a.Provider.Model(); m != nil {
		return m.SessionID()
	}
	return ""
}

// SessionSystemPrompt is the system prompt to reopen the session with.
func (a *ModelAgent) SessionSystemPrompt() string {
	if m := a.Provider.Model(); m != nil {
		return m.SessionSystemPrompt()
	}
	return ""
}

// SessionEphemeral reports whether the agent doesn't save the session, so
// that a later process has nothing to resume.
func (a *ModelAgent) SessionEphemeral() bool {
	m := a.Provider.Model()
	return m != nil && m.Ephemeral()
}

// SessionCancel implements Agent.
func (a *ModelAgent) SessionCancel(sessionID string) {
	if m := a.Provider.Model(); m != nil {
		if c := m.Connection(); c != nil {
			_ = c.Cancel(jsjson.Obj("sessionId", sessionID))
		}
	}
}

// Close implements Agent (provider.cleanup()).
func (a *ModelAgent) Close() { a.Provider.Cleanup() }

// ClientCapabilities advertises form elicitation, so the agent enables
// AskUserQuestion and asks through elicitation/create. form is an object, as
// ACP has it: agy-acp takes anything else for "no forms" and asks with a
// permission request instead (X: @Karmiator).
func ClientCapabilities() *jsjson.Object {
	return jsjson.Obj("fs", jsjson.Obj("readTextFile", false, "writeTextFile", false), "terminal", false,
		"elicitation", jsjson.Obj("form", jsjson.NewObject()))
}

// ModelSpawnOptions are what every spawned provider shares.
type ModelSpawnOptions struct {
	Stderr          io.Writer
	Spawn           acp.SpawnFunc
	ToolProxyServer acp.ToolProxyServerConfig
}

// ProviderSettings is the providerOptions getOrCreateSession builds.
func ProviderSettings(req SpawnRequest, o ModelSpawnOptions) acp.Settings {
	mcp := req.Config.MCPServers
	if mcp == nil {
		mcp = []any{}
	}
	session := jsjson.Obj("cwd", req.Cwd, "mcpServers", mcp)
	if dirs := req.Config.AdditionalDirectories; len(dirs) > 0 {
		list := make([]any, len(dirs))
		for i, d := range dirs {
			list[i] = d
		}
		session.Set("additionalDirectories", list)
	}
	// The window set on the model, over what the user's Claude Code settings say.
	window, _ := CompactWindowOf(req.Config.APIProviderEnv)
	modelConfig, ok := req.Env["CLAUDE_MODEL_CONFIG"]
	if !ok {
		modelConfig = os.Getenv("CLAUDE_MODEL_CONFIG")
	}
	if meta := ClaudeCodeSessionMeta(IsClaudeCodeAcp(req.Config.Command, req.Config.Args), window, modelConfig); meta != nil {
		session.Set("_meta", meta)
	}
	return acp.Settings{
		Command: req.Command, Args: req.Args, Env: req.Env,
		Session:         session,
		Initialize:      jsjson.Obj("clientCapabilities", ClientCapabilities()),
		AuthMethodID:    req.Config.AuthMethodID,
		ResumeSessionID: req.ResumeSessionID,
		ResumeSystem:    req.ResumeSystem,
		// An agent that takes a system prompt gets Alma's as its own append,
		// not as "System:" user text it would file the session under.
		SystemPromptAppend: true,
		Ephemeral:          req.Config.Ephemeral,
		PersistSession:     true,
		Stderr:             o.Stderr,
		Spawn:              o.Spawn,
		ToolProxyServer:    o.ToolProxyServer,
		SpawnCwd:           req.Config.SpawnCwd,
		StdinFirst:         req.Config.StdinFirst,
	}
}

// ModelSpawn is ManagerDeps.Spawn over acp.Provider.
func ModelSpawn(o ModelSpawnOptions) func(SpawnRequest) (Agent, error) {
	return func(req SpawnRequest) (Agent, error) {
		return &ModelAgent{Provider: acp.NewProvider(ProviderSettings(req, o))}, nil
	}
}

// Wire is setupSessionUpdateHandler plus guardAcpModel for a session
// whose agent is a ModelAgent: the update and request bridges, and every
// prompt under the session's Stop guard.
func (m *Manager) Wire(s *Session, h UpdateHooks) *acp.Model {
	a, ok := s.Agent.(*ModelAgent)
	if !ok {
		return nil
	}
	model := a.Model()
	m.Observe(s, model, h)
	model.SetPromptGuard(func(ctx context.Context, sid string, run func() (*jsjson.Object, error)) (*jsjson.Object, error) {
		// Past the window the user set, /compact first (g_compactguard.go).
		if cmd := s.compactCommand(); cmd != "" && !m.compactFirst(ctx, s, model.PromptText, sid, cmd) {
			return jsjson.Obj("stopReason", "cancelled"), nil
		}
		v, err := m.Prompt(ctx, s, sid, func() (any, error) { return run() })
		o, _ := v.(*jsjson.Object)
		if s.agy != nil {
			s.agy.EndTurn(err == nil && o != nil && o.GetString("stopReason") != "cancelled")
		}
		return o, err
	})
	return model
}
