package workspaces

// go-bridge(turnproject): renderProjectContext of electron/projectCard.ts in
// Go — the <project_card> block a turn of a project with a card or a run
// configuration carries in its system prompt, and the AGENTS.md files on the
// way to its folder (agentsmd.go). Node POSTs {threadId, acp} to
// TurnProjectPath and gets {"result": text} or {"fallback": reason}.
//
// Node keeps what parseProjectCard / parseProjectConfig leave to it here
// too (a lone surrogate, a cut that splits a surrogate pair, a column that
// is not text), and a name or path that is not valid UTF-8.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	TurnProjectPath = "/__alma_go/turn/project"
	TurnProjectEnv  = "ALMA_GO_TURN_PROJECT_URL"
)

var errTurnProjectNode = errors.New("turnproject: node")

// TurnProjectChildEnv adds the bridge URL to the Node child's environment;
// ALMA_NODE_TURN_PROJECT=1 keeps the render in Node.
func TurnProjectChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, TurnProjectEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_PROJECT") != "1" {
		out = append(out, TurnProjectEnv+"="+url)
	}
	return out
}

// strList is a cleaned list (cleanStringList's result) as strings.
func strList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, x.(string))
	}
	return out
}

func quoted(list []string) string {
	q := make([]string, len(list))
	for i, s := range list {
		q[i] = `"` + s + `"`
	}
	return strings.Join(q, ", ")
}

// threadWorkspaceID is getThreadById(threadId)?.workspaceId; "" when the
// thread, its workspace id is absent, or the thread is in isolated blind-review mode.
func threadWorkspaceID(ctx context.Context, db *sql.DB, threadID string) (string, error) {
	var v any
	err := db.QueryRowContext(ctx, `SELECT workspace_id FROM chat_threads WHERE id = ? LIMIT 1`, threadID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", errTurnProjectNode
	}
	var meta sql.NullString
	if merr := db.QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ? LIMIT 1`, threadID).Scan(&meta); merr == nil && meta.Valid && meta.String != "" {
		if parsed, perr := jsonx.Parse([]byte(meta.String)); perr == nil {
			if o, ok := jsonx.AsObject(parsed); ok && o.Val("isolated") == true {
				return "", nil
			}
		}
	}
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case []byte:
		if utf8.Valid(x) {
			return string(x), nil
		}
	}
	return "", errTurnProjectNode
}

// RenderProjectContext is renderProjectContext(threadId, acp). acp: the turn
// goes to an ACP agent, which reads the project's AGENTS.md files by itself.
func RenderProjectContext(ctx context.Context, db *sql.DB, threadID string, acp bool) (string, error) {
	wsID, err := threadWorkspaceID(ctx, db, threadID)
	if err != nil || wsID == "" {
		return "", err
	}
	ws, err := byID(ctx, db, wsID)
	if err != nil {
		return "", errTurnProjectNode
	}
	if ws == nil || ws.IsTemporary() {
		return "", nil
	}
	card, err := parseCard(ws.obj.Val("projectCard"), nowISO())
	if err != nil {
		return "", err
	}
	p, _, err := storedJSON(ws.obj.Val("projectConfig"))
	if err != nil {
		return "", err
	}
	cfg, err := parseConfig(p)
	if err != nil {
		return "", err
	}
	folders := renderProjectFolders(ws.Path(), ws.AdditionalPaths())
	// A remote project's folder is on its own machine: nothing to read here.
	if !acp && ws.RemoteHostID() == "" {
		if text := renderAgentsMd(ws.Path()); text != "" {
			if folders != "" {
				folders += "\n"
			}
			folders += text
		}
	}
	if card == nil && cfg == nil {
		return folders, nil
	}
	name := ws.Name()
	if name == "" {
		// `ws.name || ws.path`: a null path prints as "null".
		if pv, ok := ws.obj.Val("path").(string); ok {
			name = pv
		} else {
			name = "null"
		}
	}
	if !utf8.ValidString(name) || !utf8.ValidString(ws.ID()) {
		return "", errTurnProjectNode
	}

	lines := []string{`<project_card project="` + name + `" uri="alma://project/` + ws.ID() + `">`}
	if card != nil {
		if s, _ := card.Val("brief").(string); s != "" {
			lines = append(lines, "What this project is: "+s)
		}
		if s, _ := card.Val("focus").(string); s != "" {
			lines = append(lines, "Current focus: "+s)
		}
		if res, _ := card.Val("resume").([]any); len(res) > 0 {
			lines = append(lines, "Resume from:")
			for _, v := range res {
				r := v.(*jsonx.Object)
				line := "- " + r.Val("label").(string) + " → " + r.Val("uri").(string)
				if n, _ := r.Val("note").(string); n != "" {
					line += " (" + n + ")"
				}
				lines = append(lines, line)
			}
		}
	}
	if cfg != nil {
		if a := strList(cfg.Val("preferredAgents")); len(a) > 0 {
			lines = append(lines, "Resident collaborators (delegation PREFERENCE, not a mandate): "+quoted(a)+". "+
				"When this turn needs delegation and the user has not named an agent, prefer these (Task agent_id). "+
				"A user-named agent this turn always wins; simple questions need no delegation at all.")
		}
		if sk := strList(cfg.Val("preferredSkills")); len(sk) > 0 {
			lines = append(lines, "Preferred skills here: "+strings.Join(sk, ", ")+".")
		}
		rs := cfg.Val("restricted").(*jsonx.Object)
		var bits []string
		for _, f := range []struct{ k, label string }{
			{"tools", "tools"}, {"mcpServers", "MCP servers"}, {"models", "models"},
			{"agents", "delegation agents"}, {"skills", "skills"},
		} {
			if l := strList(rs.Val(f.k)); len(l) > 0 {
				bits = append(bits, f.label+": "+strings.Join(l, ", "))
			}
		}
		if len(bits) > 0 {
			lines = append(lines, "PROJECT BOUNDARY (enforced): only the following are available in this project — "+strings.Join(bits, "; ")+". "+
				"Subagents inherit this boundary. If the work genuinely needs more, say so and ask the user to adjust the project settings; do not try to route around it.")
		}
		if ts, _ := cfg.Val("completionTemplates").([]any); len(ts) > 0 {
			names := make([]string, len(ts))
			for i, t := range ts {
				names[i] = t.(*jsonx.Object).Val("name").(string)
			}
			lines = append(lines, "Saved completion templates (enable one on request, never automatically): "+quoted(names)+".")
		}
	}
	lines = append(lines, "Card updates: the confirmed card is the user's. To suggest changes run "+
		"`alma project card propose "+ws.ID()+` --focus "..." [--brief "..."] [--resume alma://kind/id "<title>" ...] --reason "..."`+"` — "+
		"it becomes a pending proposal the user confirms in the project card UI. Never present a proposal as applied.")
	if card != nil && card.Val("proposal") != nil {
		lines = append(lines, "(A card update proposal is already pending the user's confirmation — do not stack another unless something material changed.)")
	}
	lines = append(lines, "</project_card>")
	if folders != "" {
		lines = append(lines, folders)
	}
	return strings.Join(lines, "\n"), nil
}

// ServeTurnProject answers the bridge.
func (s *Service) ServeTurnProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ThreadID string `json:"threadId"`
		ACP      bool   `json:"acp"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn project request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	text, err := func() (string, error) {
		db := s.db("chat_threads")
		if db == nil {
			return "", errTurnProjectNode
		}
		return RenderProjectContext(r.Context(), db, req.ThreadID, req.ACP)
	}()
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"fallback": errTurnProjectNode.Error()})
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{"result": text})
}
