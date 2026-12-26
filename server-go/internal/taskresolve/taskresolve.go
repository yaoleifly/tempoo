// Package taskresolve resolves a Task tool call's inputs in Go: what
// electron/tools/task.ts `execute` decides before it creates the task —
// whether sub-agents are on, the managed agent profile behind agent_id, the
// project boundary on delegation, the effective subagent type and model
// (resolveTaskModel in shared/lib/managedAgents.ts), and whether an explicitly
// requested model resolves (parseModelString + getAIModelByProviderId).
//
// Node POSTs {agentId, subagentType, model, threadId} (each optional) to
// Path and gets {"error": message} (the exact text Node would throw),
// {"result": {...}} or {"fallback": reason}; on a fallback (or a failed
// request) Node resolves the inputs itself. ALMA_NODE_TASK_RESOLVE=1 keeps
// it all in Node.
package taskresolve

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/fileagents"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/settings"
)

const (
	Path = "/__alma_go/task/resolve"
	Env  = "ALMA_GO_TASK_RESOLVE_URL"

	msgSubagentsOff = "Sub-agents are turned off in Settings → Agents. Do the work directly in this conversation."
)

// ErrNode marks an input this port leaves to Node.
var ErrNode = errors.New("taskresolve: node")

// ChildEnv adds the bridge URL to the Node child's environment;
// ALMA_NODE_TASK_RESOLVE=1 keeps the resolution in Node.
func ChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, Env+"=") {
			out = append(out, kv)
		}
	}
	if Enabled() {
		out = append(out, Env+"="+url)
	}
	return out
}

// Enabled is false under the kill switch ALMA_NODE_TASK_RESOLVE=1: Node
// resolves every Task call (task.ts, and the native Task's `begin`).
func Enabled() bool { return os.Getenv("ALMA_NODE_TASK_RESOLVE") != "1" }

// Input is the Task call's agent_id, subagent_type and model, and the
// thread the project boundary is read for (toolHooksContext's threadId or
// the subagent context's).
type Input struct {
	AgentID, SubagentType, Model, ThreadID string
}

// Agent is the part of the managed agent profile task.ts goes on to use.
type Agent struct {
	ID, Name, ExecutionMode string
	ReasoningEffort         string // "" when the profile has none
}

// Result is what execute goes on with.
type Result struct {
	SubagentType string // "" for undefined
	Model        string // "" for undefined
	FromCaller   bool
	Agent        *Agent
}

// Resolver reads what Node's resolution reads.
type Resolver struct {
	// Agents is getManagedAgentsSettings() (settings.Service.ManagedAgents).
	Agents func(ctx context.Context) (*jsonx.Object, error)
	// Boundary is the thread's project restricted.agents and workspace label
	// (workspaces.Service.AgentBoundary).
	Boundary func(ctx context.Context, threadID string) (name string, agents []string, err error)
	// DB holds the providers table.
	DB func() *sql.DB
}

func (r *Resolver) localWorkspacePath(ctx context.Context, threadID string) string {
	if threadID == "" || r.DB == nil {
		return ""
	}
	db := r.DB()
	if db == nil {
		return ""
	}
	var wsID, artID sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT workspace_id, artifact_workspace_id FROM chat_threads WHERE id = ?`, threadID).Scan(&wsID, &artID); err != nil {
		return ""
	}
	id := wsID.String
	if artID.Valid && artID.String != "" {
		id = artID.String
	}
	if id == "" {
		return ""
	}
	var p, remote sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT path, remote_host_id FROM workspaces WHERE id = ?`, id).Scan(&p, &remote); err != nil {
		return ""
	}
	if (remote.Valid && remote.String != "") || !p.Valid || !filepath.IsAbs(p.String) {
		return ""
	}
	return p.String
}

// Resolve answers the Task call: a Result, or the message Node throws
// (errText != ""), or ErrNode.
func (r *Resolver) Resolve(ctx context.Context, in Input) (res *Result, errText string, err error) {
	if r.Agents == nil {
		return nil, "", ErrNode
	}
	n, err := r.Agents(ctx)
	if err != nil || n == nil {
		return nil, "", ErrNode
	}
	on, err := settings.SubagentsEnabled(n)
	if err != nil {
		return nil, "", ErrNode
	}
	if !on {
		return nil, msgSubagentsOff, nil
	}

	wsPath := r.localWorkspacePath(ctx, in.ThreadID)

	// A model that names a built-in subagent type (alma-guide, Explore, …)
	// as agent_id meant subagent_type; no profile or custom file agent by
	// that id means it runs as that type rather than failing the call.
	if b := fileagents.FindBuiltin(in.AgentID); in.AgentID != "" && b != nil {
		p, err := settings.ResolveManagedAgent(n, in.AgentID)
		if err != nil {
			return nil, "", ErrNode
		}
		if p == nil && fileagents.Find(in.AgentID, fileagents.Roots{WorkspacePath: wsPath}) == nil {
			if in.SubagentType == "" {
				in.SubagentType = b.ID
			}
			in.AgentID = ""
		}
	}

	res = &Result{}
	var pinned string
	if in.AgentID != "" {
		p, err := settings.ResolveManagedAgent(n, in.AgentID)
		if err != nil {
			return nil, "", ErrNode
		}
		if p != nil {
			a := &Agent{}
			var ok1, ok2, ok3 bool
			a.ID, ok1 = p.Val("id").(string)
			a.Name, ok2 = p.Val("name").(string)
			a.ExecutionMode, ok3 = p.Val("executionMode").(string)
			if !ok1 || !ok2 || !ok3 {
				return nil, "", ErrNode
			}
			if v := p.Val("reasoningEffort"); v != nil {
				s, ok := v.(string)
				if !ok {
					return nil, "", ErrNode
				}
				a.ReasoningEffort = s
			}
			if v := p.Val("model"); v != nil {
				s, ok := v.(string)
				if !ok {
					return nil, "", ErrNode // pinned?.trim() on a non-string throws
				}
				pinned = s
			}
			res.Agent = a
		} else if custom := fileagents.Find(in.AgentID, fileagents.Roots{WorkspacePath: wsPath}); custom != nil {
			res.Agent = &Agent{
				ID:            custom.Name,
				Name:          custom.Name,
				ExecutionMode: "general-purpose",
			}
		} else {
			return nil, `Managed agent "` + in.AgentID + `" is unavailable or disabled.`, nil
		}

		// checkAgentAgainstBoundary(boundaryThreadId, agent_id)
		if r.Boundary == nil {
			return nil, "", ErrNode
		}
		name, agents, err := r.Boundary(ctx, in.ThreadID)
		if err != nil {
			return nil, "", ErrNode
		}
		if len(agents) > 0 && !contains(agents, in.AgentID) {
			return nil, `Project "` + name + `" only allows delegation to: ` + strings.Join(agents, ", ") + `. "` + in.AgentID +
				`" is outside the project boundary — ask the user to adjust the project settings if it is needed.`, nil
		}
	}

	// managedAgent?.executionMode || subagent_type
	res.SubagentType = in.SubagentType
	if res.Agent != nil && res.Agent.ExecutionMode != "" {
		res.SubagentType = res.Agent.ExecutionMode
	}

	res.Model, res.FromCaller = taskModel(in.Model, pinned)

	if res.FromCaller && res.Model != "" {
		ok, err := r.modelAvailable(ctx, res.Model)
		if err != nil {
			return nil, "", ErrNode
		}
		if !ok {
			// The calling model picked a model the person never set up (an
			// invented "gpt-6.1-sol", a bare id): the choice is only a cost
			// hint, so the agent runs on the conversation's model rather than
			// the whole delegation failing (Discord: Lifesign).
			log.Printf("[Task] requested model %q is not available; inheriting the conversation model", in.Model)
			res.Model, res.FromCaller = "", false
		}
	}
	return res, "", nil
}

// taskModel is resolveTaskModel(requested, pinned) ("" for undefined).
func taskModel(requested, pinned string) (model string, fromCaller bool) {
	if pin := jsonx.TrimJS(pinned); pin != "" {
		return pin, false
	}
	if req := jsonx.TrimJS(requested); req != "" {
		return req, true
	}
	return "", false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// parseModelString is electron/model-utils.ts parseModelString.
func parseModelString(s string) (providerID, modelID string, ok bool) {
	if s == "" {
		return "", "", false
	}
	if strings.HasPrefix(s, "plugin:") {
		parts := strings.Split(s, ":")
		if len(parts) >= 4 {
			providerID = strings.Join(parts[:3], ":")
			modelID = strings.Join(parts[3:], ":")
			if providerID != "" && modelID != "" {
				return providerID, modelID, true
			}
		}
		return "", "", false
	}
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return "", "", false
	}
	providerID, modelID = s[:i], s[i+1:]
	if providerID == "" || modelID == "" {
		return "", "", false
	}
	return providerID, modelID, true
}

// simpleTypes are the database provider types whose getRawAIModel only
// builds an SDK client (nothing that can throw or reach the network).
var simpleTypes = map[string]bool{
	"openai": true, "anthropic": true, "google": true, "openrouter": true, "moonshot": true,
	"claude-subscription": true, "zai-coding-plan": true, "kimi-coding-plan": true, "ollama": true, "volcengine": true,
}

// modelAvailable is whether getAIModelByProviderId(parsed) (its .catch
// included) gives a model. ErrNode for what only Node can tell: plugin
// providers, and provider types whose model creation awaits the network or
// may throw on the stored values.
func (r *Resolver) modelAvailable(ctx context.Context, model string) (bool, error) {
	providerID, modelID, ok := parseModelString(model)
	if !ok {
		return false, nil
	}
	if strings.HasPrefix(providerID, "plugin:") {
		return false, ErrNode // providerRegistry.isAuthenticated
	}
	if r.DB == nil {
		return false, ErrNode
	}
	db := r.DB()
	if db == nil {
		return false, ErrNode
	}
	p, err := providers.ByID(ctx, db, providerID)
	if err != nil {
		return false, ErrNode
	}
	if p == nil || !jsonx.Truthy(p.Val("enabled")) {
		return false, nil
	}
	typ, _ := p.Val("type").(string)
	switch {
	case simpleTypes[typ]:
		return true, nil
	case typ == "azure":
		switch b := p.Val("baseURL").(type) {
		case nil:
			return false, nil // "Base URL ... is required" (caught: null)
		case string:
			return b != "", nil
		}
		return false, ErrNode
	case typ == "custom":
		return customModelOK(p, modelID)
	case typ == "acp":
		// Not a language model: an agent that takes the whole task
		// (explicitACPModel, tools/explicit-acp-model.ts).
		return true, nil
	}
	return false, ErrNode
}

// customModelOK covers the 'custom' branch: Go decides only when no stored
// header or body JSON is parsed and the per-model lookup cannot throw.
func customModelOK(p *jsonx.Object, modelID string) (bool, error) {
	switch p.Val("baseURL").(type) {
	case nil, string:
	default:
		return false, ErrNode // withoutTrailingSlash(baseURL) on a number
	}
	if h := p.Val("customHeaders"); h != nil && h != "" {
		return false, ErrNode
	}
	if am := p.Val("availableModels"); am != nil {
		list, ok := am.([]any)
		if !ok {
			return false, ErrNode
		}
		var entry *jsonx.Object
		for _, v := range list {
			o, ok := jsonx.AsObject(v)
			if !ok {
				return false, ErrNode
			}
			if id, _ := o.Val("id").(string); entry == nil && id == modelID {
				entry = o
			}
		}
		if entry != nil && (jsonx.Truthy(entry.Val("customHeaders")) || jsonx.Truthy(entry.Val("extraBody"))) {
			return false, ErrNode
		}
	}
	return true, nil
}

// loneSurrogate is a JSON.stringify'd lone surrogate (\udXXX), which a Go
// decode would turn into U+FFFD.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

func optString(o *jsonx.Object, key string) (string, bool) {
	v := o.Val(key)
	if v == nil {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// ServeHTTP answers the bridge.
func (r *Resolver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(req.Body, 4<<20))
	var body *jsonx.Object
	if err == nil {
		var v any
		if v, err = jsonx.Parse(raw); err == nil {
			body, _ = jsonx.AsObject(v)
		}
	}
	if body == nil {
		http.Error(w, `{"error":"bad task resolve request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	out := jsonx.NewObject()
	res, errText, err := func() (*Result, string, error) {
		var in Input
		var ok [4]bool
		in.AgentID, ok[0] = optString(body, "agentId")
		in.SubagentType, ok[1] = optString(body, "subagentType")
		in.Model, ok[2] = optString(body, "model")
		in.ThreadID, ok[3] = optString(body, "threadId")
		if !ok[0] || !ok[1] || !ok[2] || !ok[3] || loneSurrogate.Match(raw) {
			return nil, "", ErrNode
		}
		return r.Resolve(req.Context(), in)
	}()
	switch {
	case err != nil:
		out.Set("fallback", ErrNode.Error())
	case errText != "":
		out.Set("error", errText)
	default:
		o := jsonx.NewObject()
		o.Set("subagentType", orNull(res.SubagentType))
		o.Set("model", orNull(res.Model))
		o.Set("fromCaller", res.FromCaller)
		if a := res.Agent; a != nil {
			ao := jsonx.NewObject()
			ao.Set("id", a.ID)
			ao.Set("name", a.Name)
			ao.Set("executionMode", a.ExecutionMode)
			ao.Set("reasoningEffort", orNull(a.ReasoningEffort))
			o.Set("managedAgent", ao)
		} else {
			o.Set("managedAgent", nil)
		}
		out.Set("result", o)
	}
	w.Write(jsonx.Marshal(out))
}

func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// builtinSubagentTypes is taskSchema.ts's subagent_type enum.
var builtinSubagentTypes = map[string]bool{
	"general-purpose": true, "statusline-setup": true, "Explore": true, "Plan": true,
	"alma-guide": true, "alma-operator": true, "coder": true,
}
