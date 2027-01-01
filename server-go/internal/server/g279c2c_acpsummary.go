package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/providers"
)

// G279c-2c: a summary model on an ACP provider (the summary model setting,
// or with none the ACP chat's own model) runs on the Go ACP host, each
// summariser call in an agent session of its own (acp-summary-model.ts,
// acphost.SummaryModel). The pre-send summary block carries the agent's
// session config, built as getAIModel's acp case builds it for the
// thread's workspace.

// acpSummaryBlock adds the agent's session config to the pre-send summary
// block sum when its provider is an ACP one; a why when Node keeps it.
func (s *Server) acpSummaryBlock(ctx context.Context, db *sql.DB, threadID string, sum *jsonx.Object) (*jsonx.Object, string) {
	if sum == nil {
		return nil, ""
	}
	prov, _ := jsonx.AsObject(sum.Val("provider"))
	if t, _ := prov.Val("type").(string); t != "acp" {
		return sum, ""
	}
	if why := s.acpSummaryWhy(); why != "" {
		return nil, why
	}
	providerID, _ := sum.Val("providerId").(string)
	modelID, _ := sum.Val("modelId").(string)
	ws := turnWorkspace(ctx, db, threadID)
	if ws.Why != "" {
		return nil, "workspace: " + ws.Why
	}
	a, why := s.acpSummaryACP(ctx, db, threadID, providerID, modelID, ws.Path)
	if why != "" {
		return nil, why
	}
	b, err := json.Marshal(a)
	if err != nil {
		return nil, "ACP summary model: " + err.Error()
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil, "ACP summary model: " + err.Error()
	}
	out := jsonx.NewObject()
	for _, k := range sum.Keys() {
		out.Set(k, sum.Val(k))
	}
	out.Set("acp", v)
	return out, ""
}

// acpSummaryACP is the session config an ACP summary model's calls start
// with in the project at wsPath (nil: none). Codex saves them, or not, as it
// does the thread's own (codexEphemeral).
func (s *Server) acpSummaryACP(ctx context.Context, db *sql.DB, threadID, providerID, modelID string, wsPath *string) (*nodebridge.TurnACP, string) {
	row, err := providers.ByID(ctx, db, providerID)
	if err != nil || row == nil {
		return nil, "no ACP summary provider row"
	}
	p := ""
	if wsPath != nil {
		p = *wsPath
	}
	cfg, why := s.acpSessionConfig(ctx, db, row, modelID, p)
	if why != "" {
		return nil, "ACP summary model: " + why
	}
	a := &nodebridge.TurnACP{Config: *cfg}
	a.Config.Ephemeral = codexEphemeral(ctx, db, threadID, row)
	a.AcpCommand, _ = row.Val("acpCommand").(string)
	return a, ""
}

// compactACPSummary is turns.Runner.ACPSummary: the Go ACP host's summary
// model for a compaction whose summary model Node lent (an ACP provider's,
// acpSummaryModel), in the thread's project as the caller found it — the
// manual compact route reads the thread's workspace, a turn's compaction
// the turn's (artifacts mode's first). nil, "": not an ACP provider.
func (s *Server) compactACPSummary(ctx context.Context, threadID, providerID, modelID string, threadWorkspace bool) (*nodebridge.TurnACP, string) {
	db := s.DB()
	if db == nil || !turnModelIsACP(ctx, db, providerID+":"+modelID) {
		return nil, ""
	}
	if why := s.acpSummaryWhy(); why != "" {
		return nil, why
	}
	if !threadWorkspace {
		ws := turnWorkspace(ctx, db, threadID)
		if ws.Why != "" {
			return nil, "workspace: " + ws.Why
		}
		return s.acpSummaryACP(ctx, db, threadID, providerID, modelID, ws.Path)
	}
	var path sql.NullString
	err := db.QueryRowContext(ctx, `SELECT w."path" FROM "chat_threads" t JOIN "workspaces" w ON w."id" = t."workspace_id" WHERE t."id" = ?`, threadID).Scan(&path)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "workspace: " + err.Error()
	}
	var p *string
	if path.Valid && path.String != "" {
		p = &path.String
	}
	return s.acpSummaryACP(ctx, db, threadID, providerID, modelID, p)
}

// acpSummaryWhy is why an ACP summary model stays Node's ("" when the Go
// host makes its calls).
func (s *Server) acpSummaryWhy() string {
	switch {
	case os.Getenv("ALMA_NODE_ACP_PREPARE") == "1":
		return "ALMA_NODE_ACP_PREPARE=1"
	case s.ACP == nil:
		return "an ACP summary provider (Node owns the agents)"
	}
	return ""
}
