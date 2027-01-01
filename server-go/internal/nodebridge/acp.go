package nodebridge

import (
	"context"
	"encoding/json"
)

// B102: ACP turns run in Go. Node's prepare builds the session config
// (buildAcpSessionConfig) and hands it over in TurnPrepareResponse.ACP; the
// Go server owns the agent processes (internal/acpsession). What still lives
// in Node is reached through two narrow routes: /__alma_go/turn/acp-continue
// (a permission denial's continuation row) and /__alma_go/acp-hooks (the
// approval and question dialogs, a tool part's stored state, the reported
// context window).

// TurnACPConfig is ACPSessionConfig as buildAcpSessionConfig returns it.
type TurnACPConfig struct {
	Command             string             `json:"command"`
	Args                []string           `json:"args,omitempty"`
	Cwd                 string             `json:"cwd"`
	AuthMethodID        string             `json:"authMethodId,omitempty"`
	APIProviderEnv      map[string]*string `json:"apiProviderEnv,omitempty"`
	LinkedProviderID    string             `json:"linkedProviderId,omitempty"`
	TargetModelID       string             `json:"targetModelId,omitempty"`
	PassthroughModelIDs []string           `json:"passthroughModelIds,omitempty"`
	MCPServers          []any              `json:"mcpServers,omitempty"`
	RequestThreadID     string             `json:"requestThreadId,omitempty"`
	// SpawnCwd is where the agent process starts when that is not Cwd: an
	// SSH project's agent runs on its host over ssh (Discord: tovelo).
	SpawnCwd string `json:"spawnCwd,omitempty"`
	// StdinFirst is what the process reads before the protocol: an SSH
	// project's agent's environment.
	StdinFirst string `json:"stdinFirst,omitempty"`
	// AdditionalDirectories are the project's additional folders
	// (electron/projectFolders.ts), sent as ACP's additionalDirectories.
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	// Ephemeral: Codex keeps the session in memory only, without a record in
	// ~/.codex/sessions (chat.codexEphemeralChats / codexEphemeralScheduled).
	Ephemeral bool `json:"ephemeral,omitempty"`
	// CompactWindow is the Context Window set on the model, held for every
	// agent (acpsession/g_compactguard.go).
	CompactWindow int `json:"compactWindow,omitempty"`
	// Agent is the agent as configured, before it was resolved to a local
	// launch (what runs on an SSH project's host).
	Agent *TurnACPAgent `json:"agent,omitempty"`
	// Remote is the agent and host when it runs on an SSH project's host
	// (agentLaunch's launch.remote).
	Remote *TurnACPRemote `json:"remote,omitempty"`
}

// TurnACPAgent is ACPSessionConfig.agent.
type TurnACPAgent struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// TurnACPRemote is AgentLaunch.remote: the agent's command and the host's
// name.
type TurnACPRemote struct {
	Command string `json:"command"`
	Target  string `json:"target"`
}

// TurnACP is an ACP turn's agent: the session config and the provider's
// acpCommand (agy-acp takes its model as a config option) and the turn's
// source.
type TurnACP struct {
	Config     TurnACPConfig `json:"config"`
	AcpCommand string        `json:"acpCommand,omitempty"`
	// Source is the turn's opts.source (toolHooksContext's source).
	Source string `json:"source,omitempty"`
	// ReasoningEffort is Alma's reasoning level for an agent that advertised
	// a thinking-depth option for the model ("" leaves the agent's own).
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// FastMode is the chat's Fast choice for an agent that advertised a fast
	// option for the model (codex-acp's "fast-mode"); nil leaves the agent's
	// own.
	FastMode *bool `json:"fastMode,omitempty"`
	// Ultrafast raises that Fast to Ultrafast where the model has it.
	Ultrafast bool `json:"ultrafast,omitempty"`
}

// TurnACPContinueResponse is the continuation row Node saved: the next
// assistant message's ids (the in-flight registration and insert options
// moved to it). Aborted: the turn is gone.
type TurnACPContinueResponse struct {
	MessageStorageID string `json:"messageStorageId"`
	UIMessageID      string `json:"uiMessageId"`
	Aborted          bool   `json:"aborted,omitempty"`
}

// TurnACPContinue saves the 'continue' user message a permission denial's
// auto-continuation sends, and retargets the turn's assistant row.
func (c *Client) TurnACPContinue(ctx context.Context, turnID string) (*TurnACPContinueResponse, error) {
	var out TurnACPContinueResponse
	if err := c.callJSON(ctx, "/__alma_go/turn/acp-continue", map[string]string{"turnId": turnID}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ACPHook runs one of Node's ACP hooks (op: approval, question,
// message-content, reported-window, cancel-questions) and decodes the
// answer into out (nil: ignored).
func (c *Client) ACPHook(ctx context.Context, op string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req := struct {
		Op   string          `json:"op"`
		Body json.RawMessage `json:"body"`
	}{op, raw}
	var res struct {
		Result json.RawMessage `json:"result"`
	}
	if err := c.callJSON(ctx, "/__alma_go/acp-hooks", req, &res); err != nil {
		return err
	}
	if out == nil || len(res.Result) == 0 || string(res.Result) == "null" {
		return nil
	}
	return json.Unmarshal(res.Result, out)
}
