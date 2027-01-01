package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"

	"github.com/yetone/alma/server-go/internal/acphost"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/llmproxy"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/remotehosts"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/turns"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

// G279c-2b: prepareTurnRequest's ACP block (electron/server.ts, "go-bridge
// (turns) B102") for a turn Go prepares: the agent's session config, the
// level and Fast choice it advertised, and the linked provider's models the
// Go host's proxies pass through.

// turnModelIsACP reports whether the turn's model ("providerId:modelId")
// is an ACP provider's.
func turnModelIsACP(ctx context.Context, db *sql.DB, model string) bool {
	if db == nil {
		return false
	}
	providerID, _, ok := turnprep.SplitModel(model)
	if !ok {
		return false
	}
	var typ sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "type" FROM "providers" WHERE "id" = ?`, providerID).Scan(&typ); err != nil {
		return false
	}
	return typ.String == "acp"
}

// acpStoredModel is the provider's stored entry for modelID.
func acpStoredModel(row *jsonx.Object, modelID string) *jsonx.Object {
	models, _ := row.Val("availableModels").([]any)
	for _, m := range models {
		if mo, ok := jsonx.AsObject(m); ok && mo != nil && mo.Val("id") == modelID {
			return mo
		}
	}
	return nil
}

// acpConfigDeps reads what buildAcpSessionConfig reads besides the
// provider's row, from db.
func (s *Server) acpConfigDeps(db *sql.DB) acphost.ConfigDeps {
	return acphost.ConfigDeps{
		Port: s.cfg.PublicPort,
		Provider: func(ctx context.Context, id string) (*jsonx.Object, error) {
			return providers.ByID(ctx, db, id)
		},
		MCPServer: func(ctx context.Context, id string) (*acpsession.MCPServer, error) {
			var name, cfg string
			var enabled int64
			err := db.QueryRowContext(ctx, `SELECT "name", "config", "enabled" FROM "mcp_servers" WHERE "id" = ?`, id).Scan(&name, &cfg, &enabled)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			out := &acpsession.MCPServer{Name: name, Enabled: enabled != 0}
			_ = json.Unmarshal([]byte(cfg), &out.Config)
			return out, nil
		},
		Workspace: func(ctx context.Context, path string) (string, []string) {
			return acpWorkspaceAt(ctx, db, path)
		},
		RemoteHost: func(ctx context.Context, id string) (acphost.RemoteSSH, bool) {
			h, err := remotehosts.LookupHost(db, id)
			if err != nil || h == nil {
				return acphost.RemoteSSH{}, false
			}
			return acphost.RemoteSSH{Bin: remotehosts.SSHBin(), Args: h.SSHArgs(), Target: h.Target(), Name: h.Name()}, true
		},
		Host:         acpPrepHost(),
		CopilotToken: s.acpCopilotToken(),
	}
}

// acpCopilotToken is the short-lived token a Codex agent linked to a
// Copilot provider runs with — copilotService.getTokenForAccount(id), or
// getToken() for none — from the Go account owner; nil while Node owns the
// accounts (or ALMA_NODE_PROXY_COPILOT=1) leaves such an agent to Node.
func (s *Server) acpCopilotToken() func(ctx context.Context, accountID string) (string, error) {
	if s.Copilot == nil || !llmproxy.CopilotInGo() {
		return nil
	}
	svc := s.Copilot
	return func(ctx context.Context, accountID string) (string, error) {
		var tok any
		var err error
		if accountID == "" {
			tok, err = svc.Token(ctx, nil)
		} else {
			tok, err = svc.TokenForAccount(ctx, accountID, nil)
		}
		if err != nil {
			return "", err
		}
		o, _ := jsonx.AsObject(tok)
		switch v := o.Val("token").(type) {
		case nil:
			return "", nil
		case string:
			return v, nil
		}
		return "", acphost.ErrConfigNode
	}
}

// acpPrepHost is the computer the agent's launch is resolved on (tests: a
// fake one).
var acpPrepHost = acpsession.DefaultHost

// acpWorkspaceAt is resolveHostIdForPath + additionalPathsForWorkspacePath:
// the project at path's SSH host ("" local) and its extra folders (a
// worktree without its own has its project's).
func acpWorkspaceAt(ctx context.Context, db *sql.DB, path string) (string, []string) {
	var host, extra, parent sql.NullString
	var worktree sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT "remote_host_id", "additional_paths", "is_worktree", "parent_workspace_id" FROM "workspaces" WHERE "path" = ? LIMIT 1`, path).
		Scan(&host, &extra, &worktree, &parent)
	if err != nil {
		return "", nil
	}
	own := workspaces.ParseAdditionalPaths(extra.String)
	if len(own) > 0 || worktree.Int64 == 0 || parent.String == "" {
		return host.String, own
	}
	var pextra sql.NullString
	if db.QueryRowContext(ctx, `SELECT "additional_paths" FROM "workspaces" WHERE "id" = ?`, parent.String).Scan(&pextra) != nil {
		return host.String, nil
	}
	return host.String, workspaces.ParseAdditionalPaths(pextra.String)
}

// idleACP is the ACP block for q: nil, "" when the turn's provider is not
// an ACP one; a why when Node keeps the turn.
func (s *Server) idleACP(ctx context.Context, db *sql.DB, threadID string, e turnprep.EnteredSend, q *turnprep.Request) (*nodebridge.TurnACP, string) {
	if db == nil {
		return nil, ""
	}
	providerID, modelID, _ := turnprep.SplitModel(e.Model)
	if !turnModelIsACP(ctx, db, e.Model) {
		return nil, ""
	}
	if os.Getenv("ALMA_NODE_ACP_PREPARE") == "1" {
		return nil, "ALMA_NODE_ACP_PREPARE=1"
	}
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil || row == nil {
		return nil, "no ACP provider row"
	}
	row = providers.ForChat(ctx, db, threadID, row, providerID, modelID)
	ws := q.Workspace
	if ws == nil {
		ws = turnWorkspace(ctx, db, threadID)
	}
	if ws.Why != "" {
		return nil, "workspace: " + ws.Why
	}
	wsPath := ""
	if ws.Path != nil {
		wsPath = *ws.Path
	}
	acp := &nodebridge.TurnACP{Source: e.Source()}
	acp.AcpCommand, _ = row.Val("acpCommand").(string)
	stored := acpStoredModel(row, modelID)
	caps, _ := jsonx.AsObject(stored.Val("capabilities"))
	if levels, _ := caps.Val("acpEffortLevels").([]any); len(levels) > 0 {
		effort, why := acpTurnEffort(q)
		if why != "" {
			return nil, why
		}
		acp.ReasoningEffort = effort
	}
	if jsonx.Truthy(caps.Val("acpFastMode")) {
		chosen := e.FastMode
		if chosen == nil {
			var fast sql.NullInt64
			if db.QueryRowContext(ctx, `SELECT "fast_mode" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&fast) == nil && fast.Valid {
				chosen = fast.Int64 != 0
			}
		}
		if b, ok := chosen.(bool); ok {
			acp.FastMode = &b
			if b && jsonx.Truthy(caps.Val("acpUltrafast")) {
				acp.Ultrafast = threadUltrafast(ctx, db, threadID)
			}
		}
	}
	cfg, why := s.acpSessionConfig(ctx, db, row, modelID, wsPath)
	if why != "" {
		return nil, why
	}
	acp.Config = *cfg
	acp.Config.Ephemeral = codexEphemeral(ctx, db, threadID, row)
	return acp, ""
}

// acpSessionConfig is buildAcpSessionConfig for a session Go starts, the
// linked provider's models recorded for the host's proxies; a why when the
// config is Node's to build or the agent can't start here.
func (s *Server) acpSessionConfig(ctx context.Context, db *sql.DB, row *jsonx.Object, modelID, wsPath string) (*nodebridge.TurnACPConfig, string) {
	cfg, err := acphost.BuildTurnACPConfig(ctx, s.acpConfigDeps(db), row, modelID, wsPath)
	var start *acphost.AgentStartError
	switch {
	case errors.Is(err, acphost.ErrConfigNode):
		return nil, "an agent config Node builds"
	case errors.As(err, &start):
		return nil, "the agent can't start here (Node says why)"
	case err != nil:
		return nil, "agent config: " + err.Error()
	}
	if s.ACP != nil {
		if m := s.ACP.Manager(); m != nil {
			m.RecordLinkedProviderModels(cfg.LinkedProviderID, cfg.TargetModelID, cfg.PassthroughModelIDs)
		}
	}
	return cfg, ""
}

// acpTurnEffort is effectiveReasoningEffort: buildTurnProviderOptions'
// effort ("off" when it has none).
func acpTurnEffort(q *turnprep.Request) (string, string) {
	if q.ProvOptsWhy != "" {
		return "", "ACP effort: " + q.ProvOptsWhy
	}
	if q.ProvOpts == nil {
		return "", "ACP effort: no provider options request"
	}
	var req turns.TurnProviderOptionsRequest
	if err := json.Unmarshal(jsonx.Marshal(q.ProvOpts), &req); err != nil {
		return "", "ACP effort: " + err.Error()
	}
	out, err := turns.ComputeProviderOptions(&req)
	if err != nil {
		return "", "ACP effort: " + err.Error()
	}
	if v, _ := out.Get("effort"); v != nil {
		if s, ok := v.(string); ok {
			return s, ""
		}
	}
	return "off", ""
}

// threadUltrafast is whether the chat's Fast is raised to Ultrafast
// (metadata.ultrafast).
func threadUltrafast(ctx context.Context, db *sql.DB, threadID string) bool {
	var on sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT json_extract("metadata", '$.`+threadshttp.UltrafastKey+`') = 1 FROM "chat_threads"
		WHERE "id" = ? AND json_valid("metadata")`, threadID).Scan(&on)
	return err == nil && on.Valid && on.Int64 == 1
}
