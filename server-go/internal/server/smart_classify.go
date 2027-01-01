package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/smartclassify"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

const smartClassifyBaseTimeout = 60 * time.Second

func (s *Server) newSmartClassifyGen() *toolgen.Service {
	st := &providers.Streamer{DB: s.DB}
	if s.Bridge != nil {
		st.ResolveSystemProxy = s.systemProxy
	}
	return &toolgen.Service{DB: s.DB, Net: st}
}

func (s *Server) smartClassifyGenerate(gen *toolgen.Service) smartclassify.GenerateFunc {
	return func(ctx context.Context, system, prompt string) (string, string, error) {
		db := s.DB()
		if db == nil {
			return "", "", smartclassify.ErrNoModel
		}
		res, err := toolmodel.Resolve(db, false)
		if err != nil {
			return "", "", err
		}
		var model string
		if res != nil {
			model, _ = res.Val("model").(string)
		}
		model = strings.TrimSpace(model)
		if model == "" {
			return "", "", smartclassify.ErrNoModel
		}
		pid, mid, ok := embeddings.ParseModelString(model)
		if !ok {
			return "", "", smartclassify.ErrNoModel
		}
		tctx, cancel := context.WithTimeout(ctx, toolmodel.CallTimeout(db, smartClassifyBaseTimeout))
		defer cancel()
		raw, _, err := gen.Text(tctx, pid, mid, system, prompt, toolgen.Usage{Purpose: "tool", MinReasoning: true})
		if errors.Is(err, toolgen.ErrNode) && s.Bridge != nil {
			raw, _, err = s.Bridge.CrystalSmallText(tctx, system, prompt)
		}
		if err != nil {
			return "", model, err
		}
		return jsonx.TrimJS(raw), model, nil
	}
}

func (s *Server) smartClassifyLanguage(ctx context.Context) string {
	db := s.DB()
	if db == nil {
		return ""
	}
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw); err != nil {
		return ""
	}
	var parsed struct {
		General struct {
			Language string `json:"language"`
		} `json:"general"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ""
	}
	lang := strings.TrimSpace(parsed.General.Language)
	if strings.EqualFold(lang, "auto") {
		return ""
	}
	return lang
}

func (s *Server) newAlmaSmartClassify() *smartclassify.Service {
	gen := s.newSmartClassifyGen()
	stateFile := ""
	if s.cfg.DataDir != "" {
		stateFile = filepath.Join(s.cfg.DataDir, "smart-categories-alma.json")
	}
	return &smartclassify.Service{
		Kind:            "alma",
		StateFile:       stateFile,
		Collect:         s.collectAlmaSmartSessions,
		Generate:        s.smartClassifyGenerate(gen),
		DefaultLanguage: s.smartClassifyLanguage,
		OnChange: func(st smartclassify.State) {
			if s.Threads != nil {
				_ = s.Threads.Broadcast(context.Background(), "smart_categories_updated", smartclassify.StateObject(st), nil)
			}
		},
	}
}

func (s *Server) newHerdrSmartClassify(rt *herdr.Runtime) *smartclassify.Service {
	gen := s.newSmartClassifyGen()
	stateFile := ""
	if s.cfg.DataDir != "" {
		stateFile = filepath.Join(s.cfg.DataDir, "herdr", "smart-categories.json")
	}
	return &smartclassify.Service{
		Kind:            "herdr",
		StateFile:       stateFile,
		Collect:         collectHerdrSmartSessions(rt),
		Generate:        s.smartClassifyGenerate(gen),
		DefaultLanguage: s.smartClassifyLanguage,
		OnChange: func(st smartclassify.State) {
			if s.herdrSvc != nil && s.herdrSvc.SmartCategoriesChanged != nil {
				_ = s.herdrSvc.SmartCategoriesChanged(context.Background(), smartclassify.StateObject(st))
			}
		},
	}
}

func (s *Server) collectAlmaSmartSessions(ctx context.Context) ([]smartclassify.SessionInput, map[string]bool, error) {
	db := s.DB()
	if db == nil {
		return nil, nil, nil
	}
	// Check whether thread_briefs table exists (older test DBs may not create it).
	hasBriefs := false
	var tbl string
	if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='thread_briefs'`).Scan(&tbl); err == nil && tbl == "thread_briefs" {
		hasBriefs = true
	}

	query := `
		SELECT t.id, t.title, COALESCE(w.name, ''), COALESCE(t.metadata, ''), COALESCE(t.updated_at, ''), ''
		FROM chat_threads t
		LEFT JOIN workspaces w ON w.id = t.workspace_id
		WHERE COALESCE(t.is_incognito, 0) = 0
		ORDER BY t.updated_at DESC
	`
	if hasBriefs {
		query = `
			SELECT t.id, t.title, COALESCE(w.name, ''), COALESCE(t.metadata, ''), COALESCE(t.updated_at, ''), COALESCE(b.brief, '')
			FROM chat_threads t
			LEFT JOIN workspaces w ON w.id = t.workspace_id
			LEFT JOIN thread_briefs b ON b.thread_id = t.id
			WHERE COALESCE(t.is_incognito, 0) = 0
			ORDER BY t.updated_at DESC
		`
	}

	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	activeIDs := map[string]bool{}
	var sessions []smartclassify.SessionInput
	var needMsgs []string

	for rows.Next() {
		var id, title, wsName, metaRaw, updatedAt, brief string
		if err := rows.Scan(&id, &title, &wsName, &metaRaw, &updatedAt, &brief); err != nil {
			continue
		}
		if id == "" || s.lanes.Has(id) || s.sideChats.Has(id) {
			continue
		}
		skip, labels := parseAlmaThreadMeta(metaRaw)
		if skip {
			continue
		}
		activeIDs[id] = true
		if len(sessions) >= 120 {
			continue
		}
		ts := parseTimeMillis(updatedAt)
		snippet := strings.TrimSpace(brief)
		if snippet == "" {
			needMsgs = append(needMsgs, id)
		}
		sessions = append(sessions, smartclassify.SessionInput{
			ID:        id,
			Title:     title,
			Workspace: wsName,
			Snippet:   snippet,
			Labels:    labels,
			UpdatedAt: ts,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()

	if len(needMsgs) > 0 {
		if snippets, err := fetchAlmaThreadSnippets(ctx, db, needMsgs); err == nil {
			for i := range sessions {
				if sessions[i].Snippet == "" {
					if sn := snippets[sessions[i].ID]; sn != "" {
						sessions[i].Snippet = sn
					}
				}
			}
		}
	}
	return sessions, activeIDs, nil
}

func parseAlmaThreadMeta(raw string) (skip bool, labels []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return false, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return false, nil
	}
	if st, _ := m["gtdStatus"].(string); st == "archived" {
		return true, nil
	}
	for _, hiddenKey := range []string{"sideChat", "personalRun", "botDm", "botRoutine", "botChat", "botRoom", "leadParentId"} {
		if v, ok := m[hiddenKey]; ok && v != nil {
			if s, isStr := v.(string); !isStr || strings.TrimSpace(s) != "" {
				return true, nil
			}
		}
	}
	if rawLabels, ok := m["labels"].([]any); ok {
		for _, item := range rawLabels {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				labels = append(labels, strings.TrimSpace(s))
			}
		}
	}
	return false, labels
}

func fetchAlmaThreadSnippets(ctx context.Context, db *sql.DB, threadIDs []string) (map[string]string, error) {
	out := make(map[string]string, len(threadIDs))
	if len(threadIDs) == 0 {
		return out, nil
	}
	// Check if chat_messages table exists.
	var tbl string
	if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='chat_messages'`).Scan(&tbl); err != nil || tbl != "chat_messages" {
		return out, nil
	}
	placeholders := make([]string, len(threadIDs))
	args := make([]any, len(threadIDs))
	for i, id := range threadIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	// Single batched window query: first 2 and last 2 messages per thread (no N+1).
	q := `
		WITH ranked AS (
			SELECT thread_id, message,
				ROW_NUMBER() OVER (PARTITION BY thread_id ORDER BY created_at ASC, rowid ASC) AS rn_asc,
				ROW_NUMBER() OVER (PARTITION BY thread_id ORDER BY created_at DESC, rowid DESC) AS rn_desc
			FROM chat_messages
			WHERE thread_id IN (` + strings.Join(placeholders, ",") + `)
		)
		SELECT thread_id, message, rn_asc, rn_desc
		FROM ranked
		WHERE rn_asc <= 2 OR rn_desc <= 2
		ORDER BY thread_id, rn_asc ASC
	`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	type pair struct {
		first string
		last  string
	}
	byThread := map[string]*pair{}
	for rows.Next() {
		var tid, msgRaw string
		var rnAsc, rnDesc int
		if err := rows.Scan(&tid, &msgRaw, &rnAsc, &rnDesc); err != nil {
			continue
		}
		role, text := extractChatMessageText(msgRaw)
		if text == "" {
			continue
		}
		p := byThread[tid]
		if p == nil {
			p = &pair{}
			byThread[tid] = p
		}
		if role == "user" {
			if p.first == "" {
				p.first = text
			} else if text != p.first {
				p.last = text
			}
		} else if p.first == "" && p.last == "" {
			p.last = text
		}
	}
	for tid, p := range byThread {
		switch {
		case p.first != "" && p.last != "" && p.first != p.last:
			out[tid] = p.first + " / " + p.last
		case p.first != "":
			out[tid] = p.first
		case p.last != "":
			out[tid] = p.last
		}
	}
	return out, nil
}

func extractChatMessageText(raw string) (role, text string) {
	var msg struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
		Parts   []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		return "", ""
	}
	var parts []string
	if s, ok := msg.Content.(string); ok && strings.TrimSpace(s) != "" {
		parts = append(parts, strings.TrimSpace(s))
	} else if arr, ok := msg.Content.([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["type"].(string); t == "text" {
					if txt, _ := m["text"].(string); strings.TrimSpace(txt) != "" {
						parts = append(parts, strings.TrimSpace(txt))
					}
				}
			}
		}
	}
	for _, p := range msg.Parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			parts = append(parts, strings.TrimSpace(p.Text))
		}
	}
	return strings.TrimSpace(msg.Role), strings.Join(parts, " ")
}

func parseTimeMillis(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

// collectHerdrSmartSessions builds lightweight session summaries purely from
// the in-memory Herdr snapshot and cached Recaps (Postmortem 407: never scans
// transcripts off disk).
func collectHerdrSmartSessions(rt *herdr.Runtime) smartclassify.CollectFunc {
	return func(_ context.Context) ([]smartclassify.SessionInput, map[string]bool, error) {
		if rt == nil || rt.Hub == nil {
			return nil, nil, nil
		}
		snap := rt.Hub.CurrentSnapshot()
		if snap == nil {
			return nil, nil, nil
		}

		wsName := map[string]string{}
		if wsList, ok := snap.Val("workspaces").([]any); ok {
			for _, v := range wsList {
				wo, ok := jsonx.AsObject(v)
				if !ok {
					continue
				}
				wid := strings.TrimSpace(jsonx.ToString(wo.Val("workspace_id")))
				if wid == "" {
					continue
				}
				name := firstNonEmpty(
					strField(wo, "title"),
					strField(wo, "label"),
					strField(wo, "name"),
				)
				if name == "" {
					if cwd := firstNonEmpty(strField(wo, "folder"), strField(wo, "cwd")); cwd != "" {
						name = filepath.Base(cwd)
					}
				}
				wsName[wid] = name
			}
		}

		type tabInfo struct {
			id         string
			wsID       string
			label      string
			title      string
			termTitle  string
			agent      string
			cwd        string
			sessionID  string
			lastActive int64
			hasAgent   bool
		}
		byTab := map[string]*tabInfo{}
		if tabList, ok := snap.Val("tabs").([]any); ok {
			for _, v := range tabList {
				to, ok := jsonx.AsObject(v)
				if !ok {
					continue
				}
				tid := strings.TrimSpace(jsonx.ToString(to.Val("tab_id")))
				if tid == "" {
					continue
				}
				byTab[tid] = &tabInfo{
					id:    tid,
					wsID:  strField(to, "workspace_id"),
					label: firstNonEmpty(strField(to, "label"), strField(to, "title")),
				}
			}
		}

		if paneList, ok := snap.Val("panes").([]any); ok {
			for _, v := range paneList {
				po, ok := jsonx.AsObject(v)
				if !ok {
					continue
				}
				tid := strField(po, "tab_id")
				if tid == "" {
					tid = strField(po, "pane_id")
				}
				if tid == "" {
					continue
				}
				ti := byTab[tid]
				if ti == nil {
					ti = &tabInfo{id: tid, wsID: strField(po, "workspace_id")}
					byTab[tid] = ti
				}
				if ti.wsID == "" {
					ti.wsID = strField(po, "workspace_id")
				}
				agent := strField(po, "agent")
				isAgent := agent != ""
				// Prefer the agent pane's metadata over bare shell panes in the same tab.
				if !ti.hasAgent || isAgent {
					if isAgent {
						ti.hasAgent = true
						ti.agent = agent
					}
					if tt := strField(po, "turn_title"); tt != "" {
						ti.title = tt
					}
					if term := firstNonEmpty(strField(po, "terminal_title_stripped"), strField(po, "title")); term != "" {
						ti.termTitle = term
					}
					if cwd := strField(po, "cwd"); cwd != "" {
						ti.cwd = cwd
					}
					if as, ok := jsonx.AsObject(po.Val("agent_session")); ok {
						if sid := strField(as, "value"); sid != "" {
							ti.sessionID = sid
						}
					}
				}
				if la := firstPositiveMs(po, "last_active", "last_activity"); la > ti.lastActive {
					ti.lastActive = la
				}
			}
		}

		activeIDs := make(map[string]bool, len(byTab))
		sessions := make([]smartclassify.SessionInput, 0, len(byTab))
		for _, ti := range byTab {
			activeIDs[ti.id] = true
			title := firstNonEmpty(ti.title, ti.label, ti.termTitle)
			ws := wsName[ti.wsID]
			if ws == "" && ti.cwd != "" {
				ws = filepath.Base(ti.cwd)
			}
			var snippetParts []string
			if ti.sessionID != "" && rt.Recaps != nil {
				if recs := rt.Recaps.Of(ti.sessionID); len(recs) > 0 {
					latest := recs[len(recs)-1]
					if strings.TrimSpace(latest.Ask) != "" {
						snippetParts = append(snippetParts, strings.TrimSpace(latest.Ask))
					}
					if strings.TrimSpace(latest.Text) != "" {
						snippetParts = append(snippetParts, strings.TrimSpace(latest.Text))
					}
				}
			}
			if ti.termTitle != "" && ti.termTitle != title {
				snippetParts = append(snippetParts, ti.termTitle)
			}
			if ti.label != "" && ti.label != title {
				snippetParts = append(snippetParts, ti.label)
			}
			if ti.cwd != "" {
				base := filepath.Base(ti.cwd)
				if base != "" && base != ws {
					snippetParts = append(snippetParts, "dir:"+base)
				}
			}
			sessions = append(sessions, smartclassify.SessionInput{
				ID:        ti.id,
				Title:     title,
				Workspace: ws,
				Agent:     ti.agent,
				Snippet:   strings.Join(snippetParts, " — "),
				UpdatedAt: ti.lastActive,
			})
		}

		sort.SliceStable(sessions, func(i, j int) bool {
			if sessions[i].UpdatedAt != sessions[j].UpdatedAt {
				return sessions[i].UpdatedAt > sessions[j].UpdatedAt
			}
			return sessions[i].ID < sessions[j].ID
		})
		return sessions, activeIDs, nil
	}
}

func strField(o *jsonx.Object, key string) string {
	if o == nil {
		return ""
	}
	s, ok := o.Val(key).(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func firstPositiveMs(o *jsonx.Object, keys ...string) int64 {
	if o == nil {
		return 0
	}
	for _, k := range keys {
		switch v := o.Val(k).(type) {
		case float64:
			if v > 0 {
				return int64(v)
			}
		case int64:
			if v > 0 {
				return v
			}
		case int:
			if v > 0 {
				return int64(v)
			}
		}
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
