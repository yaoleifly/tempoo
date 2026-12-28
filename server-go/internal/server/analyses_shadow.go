package server

// G7 (d) step 5: the turn_analyses sections of a send Go's entry took,
// built in Go (turnprep.AnalysesSections) and compared with the frame
// Node's prepare sent — the first piece of the driver that will prepare an
// entered send while Node is idle. Logs only; Node's frame is what runs.

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolmodel"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// peek is the thread's entered send without taking it: the analyses frame
// comes before the turn_prompt that takes it.
func (e *enteredSends) peek(threadID string) (turnprep.EnteredSend, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.m[threadID]
	if !ok || time.Since(r.at) > enteredSendTTL {
		return turnprep.EnteredSend{}, false
	}
	return r.send, true
}

// turnAnalysesShadow is threads.TurnAnalyses.Shadow.
func (s *Server) turnAnalysesShadow(threadID string, in *jsonx.Object) {
	id, _ := in.Val("prepareId").(string)
	if id == "" || !turnprep.Enabled() {
		return
	}
	e, ok := s.entered.peek(threadID)
	if !ok {
		return // not a send Go entered: nothing to compare
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e = s.enteredToolSelection(ctx, db, threadID, e) // G248
	a, why := s.analysesInputs(ctx, db, threadID, e, in)
	var got *jsonx.Object
	if why == "" {
		got, why = turnprep.AnalysesSections(a)
	}
	var outs []turnprep.Outcome
	for _, k := range []string{"tools", "memory", "skills"} {
		b := turnprep.Body{Why: why}
		if why == "" {
			v, present := got.Get(k)
			b = turnprep.Body{Value: v, Absent: !present}
		}
		outs = append(outs, turnprep.CompareBody(threadID, "analyses "+k, b, in.Val(k)))
	}
	s.prepReqs.Update(id, func(q *turnprep.Request) { // the dry driver's verdict
		q.Drive.Frame("analyses")
		for _, o := range outs {
			q.Drive.Note(o)
		}
	})
}

// analysesInputs reads what AnalysesSections needs. relayConnected is
// Go's Chrome hub's (Node's mirror of it), Node's frame's only while Node
// owns the extension's socket.
func (s *Server) analysesInputs(ctx context.Context, db *sql.DB, threadID string, e turnprep.EnteredSend, frame *jsonx.Object) (turnprep.AnalysesInputs, string) {
	a := turnprep.AnalysesInputs{ThreadID: threadID, ToolKeys: e.ToolKeys, Source: e.Facts.Source, HasSource: e.Facts.HasSource}
	if s.Settings == nil || s.Skills == nil || s.Workspaces == nil {
		return a, "no settings, skills or workspaces service"
	}
	// Pre-turn analyses inspect the clean pre-ephemeral user message (RawPrompt),
	// matching Node's turn.analysisMessages so injected personal/room/QuickChat
	// boilerplate does not pollute tool, skill, or memory selection.
	res, err := threadshttp.TurnMessages(ctx, db, threadID, threadshttp.TurnHistoryInput{RetryOf: e.RetryOf, Source: e.Source(), HostZone: s.hostZone()})
	if err != nil {
		return a, "messages: " + err.Error()
	}
	a.Messages = res.RawPrompt
	if t := res.Thread; t != nil {
		a.HasThread = true
		v, err := s.turnSkillIDs(ctx, threadID, e, t)
		if err != nil {
			return a, "thread skillIds: bad JSON"
		}
		a.ThreadSkillIDs = v
		if a.Cron, err = threadshttp.IsCronThread(t); err != nil {
			return a, "cron check: the thread has no title"
		}
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return a, "settings: " + err.Error()
	}
	if st != nil {
		if chat, ok := jsonx.AsObject(st.Val("chat")); ok {
			a.DefaultSelection = chat.Val("defaultSkillSelection")
		}
	}
	// getEnabledSkills() (enabled, offered) inside the project's allow list.
	ws := turnWorkspace(ctx, db, threadID)
	if ws.Why != "" {
		return a, "workspace: " + ws.Why
	}
	wsPath := ""
	if ws.Path != nil {
		wsPath = *ws.Path
	}
	_, list, err := s.Workspaces.SkillsBoundary(ctx, threadID)
	if err != nil {
		return a, "skills boundary: " + err.Error()
	}
	allow, ok := turnprep.AllowList(list)
	if !ok {
		return a, "a non-ASCII skill in the project boundary"
	}
	var allowSet map[string]bool
	if allow != nil {
		allowSet = map[string]bool{}
		for _, n := range allow {
			allowSet[n] = true
		}
	}
	all, err := s.Skills.TurnSkills(ctx, wsPath)
	if err != nil {
		return a, "skills: " + err.Error()
	}
	for _, sk := range all {
		if sk.Val("enabled") != true {
			continue
		}
		name, _ := sk.Val("name").(string)
		if offerGated[strings.ToLower(name)] {
			offered, why := offerGate(threadID, name, false, false, skillOfferGate(ctx, db, name))
			if why != "" {
				return a, why
			}
			if !offered {
				continue
			}
		}
		if allowSet != nil {
			if !isASCII(name) {
				return a, "a non-ASCII skill name under a project allow-list"
			}
			if !allowSet[strings.ToLower(name)] {
				continue
			}
		}
		a.Skills = append(a.Skills, sk)
	}
	// mcpToolsForAnalysis: the enabled servers' tools, as Node's mirror of
	// Go's MCP state lists them.
	var enabled []any
	switch v := e.EnabledMCP.(type) {
	case nil:
	case []any:
		enabled = v
	default:
		if jsonx.Truthy(v) {
			return a, "enabledMCPServerIds is not a list"
		}
	}
	if len(enabled) > 0 {
		if s.MCP == nil {
			return a, "Node owns the MCP connections"
		}
		on := map[string]bool{}
		for _, id := range enabled {
			if sid, isStr := id.(string); isStr {
				on[sid] = true
			}
		}
		for _, sv := range s.MCP.View().Servers {
			if !on[sv.Name] {
				continue
			}
			for _, t := range sv.Tools {
				name, _ := t.Val("name").(string)
				a.MCP = append(a.MCP, turnprep.AnalysisMCPTool{ID: mcpclient.ToolID(sv.Name, name), Name: name,
					Description: mcpclient.ToolDescription(t, sv.Name), ServerName: sv.Name})
			}
		}
	}
	a.ToolModel, a.ToolModelWhy = resolvedModel(db, false)
	a.MemoryToolModel, a.MemoryToolModelWhy = resolvedModel(db, true)
	var platform, ext sql.NullString
	switch err := db.QueryRowContext(ctx, `SELECT platform, external_user_id FROM channel_mappings WHERE thread_id = ? AND is_active = 1 AND COALESCE(attached, 0) = 0 LIMIT 1`, threadID).
		Scan(&platform, &ext); {
	case err == nil && (!platform.Valid || !ext.Valid):
		return a, "a channel mapping with a null column"
	case err == nil:
		a.Mapping = &turnprep.ChannelMapping{Platform: platform.String, ExternalUserID: ext.String}
	}
	if s.Chrome != nil {
		a.RelayConnected = s.Chrome.Connected()
	} else if t, ok := jsonx.AsObject(frame.Val("tools")); ok {
		a.RelayConnected = t.Val("relayConnected") == true // Node owns the extension's socket
	}
	return a, ""
}

// resolvedModel is toolmodel.Resolve's model ("" for none).
func resolvedModel(db *sql.DB, memory bool) (string, string) {
	r, err := toolmodel.Resolve(db, memory)
	if err != nil {
		return "", err.Error()
	}
	if r == nil {
		return "", ""
	}
	m, _ := r.Val("model").(string)
	return m, ""
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
