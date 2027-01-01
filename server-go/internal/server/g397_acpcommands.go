package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// G397: GET /api/threads/:threadId/providers/:providerId/acp-commands for
// an agent with slash commands (claude-code-acp, codex-acp, ...), answered
// by the Go ACP host. Node's getACPCommands builds commandsConfig and hands
// it to the Go host (goAcp op commands) when Go owns the agents; Go builds
// the same config here, so the composer's slash menu no longer wakes Node.

// acpCommandsGo is threadshttp's ACPCommands hook: false while Node owns
// the ACP agents or where the config is not one Go reads.
func (s *Server) acpCommandsGo(ctx context.Context, db *sql.DB, threadID, providerID string, provider *jsonx.Object) (any, bool) {
	if s.ACP == nil {
		return nil, false
	}
	cfg, ok := acpCommandsConfig(ctx, db, threadID, provider, s.acpConfigDeps(db).MCPServer, acpPrepHost(), os.Getwd)
	if !ok {
		return nil, false
	}
	cmds := s.ACP.Commands(context.WithoutCancel(ctx), threadID, providerID, cfg, "")
	b, err := json.Marshal(cmds)
	if err != nil {
		return nil, false
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil, false
	}
	return v, true
}

// acpCommandsConfig is getACPCommands' commandsConfig, MCP servers in
// ACP's shape as its goAcp call sends them: the thread's artifact
// workspace (artifacts on) or workspace, else Node's cwd; no auth method
// for Claude Code and Antigravity; the key and the user's env. ok false
// where Node's reading would differ (a field of another type, an SQL
// error).
func acpCommandsConfig(ctx context.Context, db *sql.DB, threadID string, p *jsonx.Object, mcpServer func(context.Context, string) (*acpsession.MCPServer, error), host acpsession.Host, getwd func() (string, error)) (nodebridge.TurnACPConfig, bool) {
	var none nodebridge.TurnACPConfig
	acpCommand, ok := p.Val("acpCommand").(string)
	if !ok {
		return none, false
	}
	wsPath, ok := acpCommandsWorkspace(ctx, db, threadID)
	if !ok {
		return none, false
	}
	servers := []acpsession.MCPServer{}
	if ids, _ := p.Val("acpMcpServerIds").([]any); len(ids) > 0 {
		for _, x := range ids {
			id, ok := x.(string)
			if !ok {
				return none, false
			}
			m, err := mcpServer(ctx, id)
			if err != nil {
				return none, false
			}
			if m != nil {
				servers = append(servers, *m)
			}
		}
	} else if v := p.Val("acpMcpServerIds"); v != nil && !isEmptyArray(v) {
		return none, false
	}
	args := []string{}
	switch a := p.Val("acpArgs").(type) {
	case nil:
	case []any:
		for _, x := range a {
			sx, ok := x.(string)
			if !ok {
				return none, false
			}
			args = append(args, sx)
		}
	default:
		return none, false
	}
	authMethodID := ""
	if acpCommand != "claude-code-acp" && !acpsession.IsAgyCommand(acpCommand) {
		configured, ok := p.Val("acpAuthMethodId").(string)
		if !ok && p.Val("acpAuthMethodId") != nil {
			return none, false
		}
		authMethodID = acpsession.AcpAuthMethodFor(acpCommand, configured)
	}
	apiKey, ok := p.Val("apiKey").(string)
	if !ok && p.Val("apiKey") != nil {
		return none, false
	}
	cwd := wsPath
	if cwd == "" {
		wd, err := getwd()
		if err != nil {
			return none, false
		}
		cwd = wd
	}
	spawn := host.ResolveAcpSpawn(acpCommand, args)
	authMethodID, launchArgs, env := acpsession.CodexKeyLaunch(false, authMethodID, spawn.Command, spawn.Args,
		acpsession.WithAcpUserEnv(acpsession.AcpAgentKeyEnv(acpCommand, apiKey), p.Val("acpEnv")), nil)
	c := nodebridge.TurnACPConfig{
		Command: spawn.Command, Args: launchArgs, Cwd: cwd,
		AuthMethodID:   authMethodID,
		APIProviderEnv: env,
		// The turn's too, so the turn reuses this agent.
		Ephemeral: codexEphemeral(ctx, db, threadID, p),
	}
	if remote, _ := acpWorkspaceAt(ctx, db, cwd); remote != "" {
		c.MCPServers = acpsession.ConvertMCPServers(servers)
	} else {
		c.MCPServers = host.ConvertMCPServersLocal(servers)
	}
	return c, true
}

func isEmptyArray(v any) bool {
	a, ok := v.([]any)
	return ok && len(a) == 0
}

// acpCommandsWorkspace is commandsConfig's workspacePath: the artifact
// workspace's path when the thread has artifacts on and one, else its
// workspace's ("" for none, a missing row, or no thread).
func acpCommandsWorkspace(ctx context.Context, db *sql.DB, threadID string) (string, bool) {
	var artifacts sql.NullInt64
	var aws, ws sql.NullString
	err := db.QueryRowContext(ctx, `SELECT "enable_artifacts", "artifact_workspace_id", "workspace_id" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&artifacts, &aws, &ws)
	if errors.Is(err, sql.ErrNoRows) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	id := ""
	switch {
	case artifacts.Int64 != 0 && aws.String != "":
		id = aws.String
	case ws.String != "":
		id = ws.String
	default:
		return "", true
	}
	var path sql.NullString
	err = db.QueryRowContext(ctx, `SELECT "path" FROM "workspaces" WHERE "id" = ?`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	return path.String, true
}
