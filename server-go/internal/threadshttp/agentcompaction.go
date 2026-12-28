package threadshttp

import (
	"context"
	"database/sql"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// agent-compaction.ts: an agent that keeps its own context (Codex, Claude
// Code) also compacts it by itself, in the middle of a reply, and reports that
// as a tool call. Everything before the call has left the agent's context, but
// it is still in Alma's rows.

// agentCompactionTool is the title codex-acp and claude-agent-acp give the call.
const agentCompactionTool = "Compact conversation"

// isAgentCompaction reports whether p is the agent's own finished compaction.
// A subagent's (parentToolCallId) empties only the subagent's context.
func isAgentCompaction(p any) bool {
	o, ok := jsonx.AsObject(p)
	if !ok || o.Val("state") != "output-available" || jsonx.Truthy(o.Val("parentToolCallId")) {
		return false
	}
	typ, _ := o.Val("type").(string)
	if typ == "dynamic-tool" {
		return o.Val("toolName") == agentCompactionTool
	}
	name, ok := strings.CutPrefix(typ, "tool-")
	return ok && name == agentCompactionTool
}

// sinceAgentCompaction is messagesSinceAgentCompaction: what followed the
// agent's last compaction; ok is false when there was none.
func sinceAgentCompaction(messages []*effMsg) (rest []*effMsg, ok bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.role != "assistant" {
			continue
		}
		for k := len(m.parts) - 1; k >= 0; k-- {
			if !isAgentCompaction(m.parts[k]) {
				continue
			}
			cut := *m
			cut.parts = m.parts[k+1:]
			return append([]*effMsg{&cut}, messages[i+1:]...), true
		}
	}
	return nil, false
}

// agentProvider reports whether the provider is an agent with a context of its
// own. Alma sends any other model the whole reply, compactions and all.
func agentProvider(ctx context.Context, db *sql.DB, id string) bool {
	var typ string
	return db.QueryRowContext(ctx, `SELECT type FROM providers WHERE id = ?`, id).Scan(&typ) == nil && typ == "acp"
}
