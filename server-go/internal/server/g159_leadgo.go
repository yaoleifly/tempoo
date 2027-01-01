package server

// G159: leads on Go. Node's LeadService (electron/lead) kept leads.json,
// watched each lead's threads every five seconds and reported back to the
// lead, and every `alma lead …` call went through it. Where herdr is Go's
// (G136), the lead service is too (internal/lead): its routes are served
// here, over the idle readers of G155 and G156, and Node, started with
// ALMA_GO_LEADS=1, builds none. What Node still needs of a lead (the
// lead's context and tools in prepareTurn, the Bash gate, legion's calls)
// it asks for at /__alma_go/lead-node (electron/lead/goProxy.ts); a lead's
// report turn Go cannot start itself it asks Node for at
// /__alma_go/lead-host. ALMA_NODE_LEADS=1 leaves leads to Node.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"time"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

const (
	leadsGoKey   = "ALMA_GO_LEADS"   // told to Node: build no LeadService
	leadsNodeKey = "ALMA_NODE_LEADS" // kill switch: 1 leaves leads to Node

	// leadNodePath is where Node asks Go's lead service (behind the bridge secret).
	leadNodePath = "/__alma_go/lead-node"

	leadSummaryTimeout = 45 * time.Second
)

// leadGoRegister builds the lead service when herdr is Go's, and serves its
// routes (over the idle readers of G155 and G156, registered before).
func (s *Server) leadGoRegister(r *router.Registry) {
	if s.herdrRT == nil || s.herdrSvc == nil || os.Getenv(leadsNodeKey) == "1" {
		return
	}
	h := &leadHost{s: s}
	adoptConfigStore(s.leadsFile(), "leads", mergeLeads)
	s.leads = lead.New(lead.Options{
		File:   s.leadsFile(),
		Host:   h,
		APIURL: s.leadAPIURL,
	})
	s.leads.Register(r, herdr.Group)
	if s.trash != nil {
		s.trash.LeadChildren = s.leads.AlmaChildren
		s.trash.IsLeadThread = s.leads.IsLeadThread
		s.trash.AttachLeadChild = s.attachLeadChildAsync
	}
}

func (s *Server) attachLeadChildAsync(_ context.Context, leadThreadID, childThreadID string) {
	if s.leads == nil || leadThreadID == "" || childThreadID == "" || leadThreadID == childThreadID {
		return
	}
	go func() {
		b := jsonx.NewObject()
		b.Set("lead", lead.AlmaRef(leadThreadID))
		b.Set("child", lead.AlmaRef(childThreadID))
		if _, err := s.leads.Attach(context.Background(), b); err != nil {
			log.Printf("[lead] auto-attach child %s under %s: %v", childThreadID, leadThreadID, err)
		}
	}()
}

// backfillLeadParentIds stamps metadata.leadParentId on existing Alma child
// threads recorded in leads.json (active or archived) without touching updated_at.
func (s *Server) backfillLeadParentIds(ctx context.Context, db *sql.DB) {
	if s.leads == nil || db == nil {
		return
	}
	pairs := s.leads.AllAlmaPairs()
	if len(pairs) == 0 {
		return
	}
	// Check read-only first so normal launches take no SQLite write lock once backfilled.
	var missing [][2]string
	for _, pair := range pairs {
		var cur sql.NullString
		err := db.QueryRowContext(ctx, `SELECT CASE WHEN json_valid("metadata") THEN json_extract("metadata", '$.leadParentId') END FROM "chat_threads" WHERE "id" = ?`, pair[1]).Scan(&cur)
		if err == nil && cur.String == "" {
			missing = append(missing, pair)
		}
	}
	if len(missing) == 0 {
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	for _, pair := range missing {
		_, _ = threadshttp.LinkLeadParentTx(tx, pair[1], pair[0])
	}
	_ = tx.Commit()
}

// leadGoNodeEnv tells the Node child to leave leads to Go.
func (s *Server) leadGoNodeEnv() []string {
	if s.leads == nil {
		return nil
	}
	return []string{leadsGoKey + "=1"}
}

// leadAPIURL is getApiBaseUrl(): ALMA_API_URL, else this server's port.
func (s *Server) leadAPIURL() string {
	if u := s.nodeGetenv("ALMA_API_URL"); u != "" {
		return u
	}
	if p := s.nodeGetenv("ALMA_PORT"); p != "" {
		return "http://localhost:" + p
	}
	return ""
}

// serveLeadNode answers Node's {op, ...}: {value} or {error: {status, message}}.
func (s *Server) serveLeadNode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	var b *jsonx.Object
	ok := false
	if err == nil {
		if v, perr := jsonx.Parse(raw); perr == nil {
			b, ok = jsonx.AsObject(v)
		}
	}
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"status":400,"message":"not a JSON object"}}`)
		return
	}
	io.WriteString(w, s.leadNodeOp(r.Context(), b).String())
}

// leadNodeOp is one of Node's calls.
func (s *Server) leadNodeOp(ctx context.Context, b *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	fail := func(status int, msg string) *jsonx.Object {
		e := jsonx.NewObject()
		e.Set("status", status)
		e.Set("message", msg)
		out.Set("error", e)
		return out
	}
	svc := s.leads
	if svc == nil {
		return fail(http.StatusServiceUnavailable, "leads are not running")
	}
	str := func(k string) string { v, _ := b.Val(k).(string); return v }
	body, _ := jsonx.AsObject(b.Val("body"))
	if body == nil {
		body = jsonx.NewObject()
	}
	var v any
	var err error
	switch b.Val("op") {
	case "context":
		if c, ok := svc.ContextFor(str("threadId")); ok {
			v = c
		}
	case "isLead":
		v = svc.IsLeadThread(str("threadId"))
	case "tell":
		v = svc.TellRef(ctx, str("ref"), str("text"))
	case "start":
		v, err = svc.StartLead(ctx, body)
	case "status":
		v, err = svc.Status(ctx, body)
	case "spawn":
		v, err = svc.Spawn(ctx, body)
	case "send":
		v, err = svc.Send(ctx, body)
	case "attach":
		v, err = svc.Attach(ctx, body)
	default:
		return fail(http.StatusBadRequest, "unknown op")
	}
	if err != nil {
		return fail(leadErrStatus(err), err.Error())
	}
	out.Set("value", v)
	return out
}

// leadErrStatus is routes.ts' send status for an error.
func leadErrStatus(err error) int {
	var le *lead.Error
	var re *lead.RPCError
	switch {
	case errors.As(err, &le):
		return le.Status
	case errors.As(err, &re):
		if re.Code == "herdr_unavailable" {
			return http.StatusServiceUnavailable
		}
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// selfCall is a request to this server, as the CLI would make it: Go's
// route, or Node's where Go's defers.
func (s *Server) selfCall(ctx context.Context, method, path string, body any) (int, any) {
	if s.Registry == nil {
		return http.StatusServiceUnavailable, nil
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(jsonx.Marshal(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, rd)
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	req.RequestURI = path
	req.RemoteAddr = "127.0.0.1:0"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	v, err := jsonx.Parse(rec.Body.Bytes())
	if err != nil {
		v = nil
	}
	return rec.Code, v
}

// leadHost is the LeadHost server.ts builds.
type leadHost struct {
	s   *Server
	gen *toolgen.Service
}

func (h *leadHost) db() *sql.DB {
	h.s.openDB()
	return h.s.DB()
}

func (h *leadHost) Thread(ctx context.Context, id string) *lead.Thread {
	db := h.db()
	if db == nil {
		return nil
	}
	var title, wsID, path, remote, effort sql.NullString
	var temp sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT t."title", t."workspace_id", w."path", w."remote_host_id", w."is_temporary", t."reasoning_effort"
		FROM "chat_threads" t LEFT JOIN "workspaces" w ON w."id" = t."workspace_id" WHERE t."id" = ?`, id).
		Scan(&title, &wsID, &path, &remote, &temp, &effort)
	if err != nil {
		return nil
	}
	t := &lead.Thread{ID: id, Title: title.String, ProjectID: wsID.String, Effort: effort.String}
	if path.Valid && remote.String == "" && temp.Int64 == 0 {
		t.Cwd = path.String
	}
	return t
}

// ProjectForFolder is lead.FolderProjector.
func (h *leadHost) ProjectForFolder(ctx context.Context, folder string) string {
	if h.s.Workspaces == nil {
		return ""
	}
	id, err := h.s.Workspaces.ProjectForFolder(ctx, folder)
	if err != nil {
		log.Printf("[lead] the project for %s: %v", folder, err)
	}
	return id
}

func (h *leadHost) CreateThread(ctx context.Context, title, projectID, model, effort string) (string, error) {
	return h.CreateLeadThread(ctx, title, projectID, model, effort, "", false, false)
}

func (h *leadHost) CreateLeadThread(ctx context.Context, title, projectID, model, effort, leadParentID string, preserveNoProject, isolated bool) (string, error) {
	db := h.db()
	if db == nil {
		return "", errors.New("the database is not open")
	}
	ws := ""
	if projectID != "" {
		var one int
		if db.QueryRowContext(ctx, `SELECT 1 FROM "workspaces" WHERE "id" = ?`, projectID).Scan(&one) == nil {
			ws = projectID
		}
	}
	if ws == "" && !preserveNoProject {
		dir := h.s.cfg.DataDir
		if dir == "" {
			dir = store.DataDir()
		}
		var err error
		if ws, err = chanops.DefaultWorkspace(ctx, db, dir); err != nil {
			return "", err
		}
	}
	var m any
	if model != "" {
		m = model
	}
	var wsArg any
	if ws != "" {
		wsArg = ws
	}
	id, err := chanops.CreateThread(ctx, db, title, m, wsArg, nil)
	if err != nil {
		return "", err
	}
	if effort != "" && effort != "medium" {
		if err := chanops.UpdateThread(ctx, db, id, "reasoningEffort", effort); err != nil {
			log.Printf("[lead] thread %s: reasoning effort %s: %v", id, effort, err)
		}
	}
	if isolated {
		if _, err := db.ExecContext(ctx, `UPDATE "chat_threads" SET "is_incognito" = 1 WHERE "id" = ?`, id); err != nil {
			log.Printf("[lead] thread %s: is_incognito: %v", id, err)
		}
		if tx, err := db.BeginTx(ctx, nil); err == nil {
			patch := jsonx.NewObject()
			patch.Set("isolated", true)
			upd := jsonx.NewObject()
			upd.Set("metadata", patch)
			_, _ = threadshttp.UpdateThread(tx, id, upd, true)
			_ = tx.Commit()
		}
	}
	if leadParentID != "" && leadParentID != id {
		if tx, err := db.BeginTx(ctx, nil); err == nil {
			_, _ = threadshttp.LinkLeadParentTx(tx, id, leadParentID)
			_ = tx.Commit()
		}
	}
	if h.s.Threads != nil {
		if tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}); err == nil {
			row, err := threadshttp.ThreadRow(tx, id)
			_ = tx.Rollback()
			if err == nil && row != nil {
				if err := h.s.Threads.Broadcast(ctx, "thread_created", row, nil); err != nil {
					log.Printf("[lead] thread_created: %v", err)
				}
			}
		}
	}
	return id, nil
}

func (h *leadHost) LinkLeadChild(ctx context.Context, childThreadID, leadThreadID string) {
	db := h.db()
	if db == nil || childThreadID == "" || leadThreadID == "" || childThreadID == leadThreadID {
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	row, err := threadshttp.LinkLeadParentTx(tx, childThreadID, leadThreadID)
	if err != nil || row == nil {
		_ = tx.Rollback()
		return
	}
	if err := tx.Commit(); err != nil {
		return
	}
	if h.s.Threads != nil {
		if err := h.s.Threads.Broadcast(ctx, "thread_updated", row, nil); err != nil {
			log.Printf("[lead] thread_updated: %v", err)
		}
	}
}

// ArchiveLeadChild is lead.ChildArchiver: the chat itself is archived (or
// brought back) with the lead panel (Discord: bastijr).
func (h *leadHost) ArchiveLeadChild(ctx context.Context, childThreadID, by string, archived bool) {
	db := h.db()
	if db == nil || childThreadID == "" {
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	row, err := threadshttp.LeadArchiveTx(tx, childThreadID, by, archived)
	if err != nil || row == nil {
		_ = tx.Rollback()
		if err != nil {
			log.Printf("[lead] archive chat %s: %v", childThreadID, err)
		}
		return
	}
	if err := tx.Commit(); err != nil {
		log.Printf("[lead] archive chat %s: %v", childThreadID, err)
		return
	}
	if h.s.Threads != nil {
		if err := h.s.Threads.Broadcast(ctx, "thread_updated", row, nil); err != nil {
			log.Printf("[lead] thread_updated: %v", err)
		}
	}
}

// DeleteLeadChild is lead.ChildDeleter: the routes the sidebar's Delete uses.
func (h *leadHost) DeleteLeadChild(ctx context.Context, p *lead.Ref) error {
	if p.Kind == "alma" {
		if status, v := h.s.selfCall(ctx, http.MethodDelete, threadPath(p.ThreadID, ""), nil); status >= 400 && status != http.StatusNotFound {
			return &lead.Error{Status: http.StatusBadGateway, Msg: errorText(v, "the chat could not be deleted")}
		}
		return nil
	}
	b := jsonx.NewObject()
	b.Set("pane", p.Pane)
	var status int
	var v any
	if p.ComputerID != "" {
		var err error
		if status, v, err = h.Remote(ctx, p.ComputerID, http.MethodPost, "delete", b); err != nil {
			return err
		}
	} else {
		status, v = h.s.selfCall(ctx, http.MethodPost, "/api/herdr/delete", b)
	}
	o, _ := jsonx.AsObject(v)
	if o != nil {
		if e, ok := o.Val("error").(*jsonx.Object); ok && e.Val("code") == "not_found" {
			return nil // closed already
		}
	}
	if status >= 400 || o == nil || o.Val("error") != nil {
		return &lead.Error{Status: http.StatusBadGateway, Msg: errorText(v, "herdr did not answer")}
	}
	return nil
}

// errorText is an answer's error ("…" or {message}), or fallback.
func errorText(v any, fallback string) string {
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return fallback
	}
	switch e := o.Val("error").(type) {
	case string:
		return e
	case *jsonx.Object:
		if m, ok := e.Val("message").(string); ok {
			return m
		}
	}
	return fallback
}

func threadPath(id, rest string) string {
	return "/api/threads/" + url.PathEscape(id) + rest
}

func (h *leadHost) SendAlma(ctx context.Context, id, text, fromThreadID, model, effort string) (int, any) {
	b := jsonx.NewObject()
	b.Set("text", text)
	if fromThreadID != "" {
		b.Set("fromThreadId", fromThreadID)
	}
	if model != "" {
		b.Set("model", model)
	}
	if effort != "" {
		b.Set("reasoningEffort", effort)
	}
	return h.s.selfCall(ctx, http.MethodPost, threadPath(id, "/send"), b)
}

func (h *leadHost) AlmaStatus(ctx context.Context, id string) *lead.AlmaStatus {
	return h.AlmaStatusOpt(ctx, id, true)
}

func (h *leadHost) AlmaStatusOpt(ctx context.Context, id string, includeReply bool) *lead.AlmaStatus {
	q := "/run-status"
	if includeReply {
		q = "/run-status?reply=1"
	}
	status, v := h.s.selfCall(ctx, http.MethodGet, threadPath(id, q), nil)
	o, ok := jsonx.AsObject(v)
	if status != http.StatusOK || !ok {
		return nil
	}
	st := &lead.AlmaStatus{}
	st.State, _ = o.Val("state").(string)
	if reply, ok := jsonx.AsObject(o.Val("reply")); ok {
		st.Answered = true
		if t, ok := reply.Val("text").(string); ok {
			st.Reply = &t
		}
	}
	return st
}

func (h *leadHost) WaitsOnUser(_ context.Context, id string) (bool, error) {
	s := h.s
	if s.Approvals != nil {
		if waiting, _ := s.Approvals.WaitState(id); waiting {
			return true, nil
		}
		if s.Approvals.OtherWaits != nil {
			return s.Approvals.OtherWaits(id), nil
		}
		return false, nil
	}
	if s.Questions != nil {
		waiting, _ := s.Questions.WaitState(id)
		return waiting, nil
	}
	return false, nil
}

func (h *leadHost) AlmaMessages(ctx context.Context, id string, limit int) []lead.Message {
	db := h.db()
	if db == nil {
		return nil
	}
	var meta sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, id).Scan(&meta); err != nil {
		return nil
	}
	var path []string
	if v, err := jsonx.Parse([]byte(meta.String)); err == nil {
		if m, ok := jsonx.AsObject(v); ok {
			if a, ok := m.Val("activePath").([]any); ok {
				for _, x := range a {
					s, _ := x.(string)
					path = append(path, s)
				}
			}
		}
	}
	out := []lead.Message{}
	for i := len(path) - 1; i >= 0 && len(out) < limit; i-- {
		var msg, parent sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT "message", "parent_tool_call_id" FROM "chat_messages" WHERE "id" = ?`, path[i]).
			Scan(&msg, &parent); err != nil || parent.String != "" {
			continue
		}
		v, err := jsonx.Parse([]byte(msg.String))
		if err != nil {
			continue
		}
		m, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		role, _ := m.Val("role").(string)
		if role != "user" && role != "assistant" {
			continue
		}
		if text := partsText(m.Val("parts")); text != "" {
			out = append(out, lead.Message{Role: role, Text: text})
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// partsText is server.ts' textOf: the text parts, joined and trimmed.
func partsText(parts any) string {
	a, _ := parts.([]any)
	var buf bytes.Buffer
	n := 0
	for _, p := range a {
		o, ok := jsonx.AsObject(p)
		if !ok || o.Val("type") != "text" {
			continue
		}
		t, ok := o.Val("text").(string)
		if !ok {
			continue
		}
		if n > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(t)
		n++
	}
	return jsonx.TrimJS(buf.String())
}

// LeadTurn is the lead's report turn: Go starts it where it can tell the
// model and the tool settings Node would pick, else Node does.
func (h *leadHost) LeadTurn(ctx context.Context, id, text string) (string, error) {
	s := h.s
	if s.Threads != nil && s.Threads.Gen() != nil && (s.Threads.Gen().Busy(id) || s.threadSends.get(id) > 0) {
		return "busy", nil
	}
	if r, ok := h.leadTurnGo(ctx, id, text); ok {
		return r, nil
	}
	if s.Bridge == nil {
		return "failed", nil
	}
	b := jsonx.NewObject()
	b.Set("op", "leadTurn")
	b.Set("threadId", id)
	b.Set("text", text)
	v, err := s.Bridge.Lead(ctx, b)
	if err != nil {
		return "", err
	}
	if r, ok := v.(string); ok && r != "" {
		return r, nil
	}
	return "failed", nil
}

// leadTurnGo is server.ts' leadTurn in Go; ok false where Node decides.
func (h *leadHost) leadTurnGo(ctx context.Context, id, text string) (string, bool) {
	s := h.s
	db := h.db()
	if db == nil || s.Threads == nil || s.Threads.Gen() == nil || !s.Threads.Controls() {
		return "", false
	}
	thread, ok := readThreadSendRow(ctx, db, id)
	if !ok || thread == nil {
		return "", false
	}
	model, standIn, why := s.automatedTurnPick(ctx, db, id, "Lead", "", thread.model)
	if why != "" {
		log.Printf("[Lead] thread %s: model pick goes to Node (%s)", id, why)
		return "", false
	}
	if model == "" {
		return "failed", true
	}
	settings, found, why := s.interactiveTurnSettingsFor(ctx, db, id)
	if why != "" {
		log.Printf("[Lead] thread %s: tool settings go to Node (%s)", id, why)
		return "", false
	}
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	user := jsonx.NewObject()
	user.Set("role", "user")
	user.Set("parts", []any{part})
	meta := jsonx.NewObject()
	meta.Set("automated", true)
	meta.Set("leadReport", true)
	data := jsonx.NewObject()
	data.Set("threadId", id)
	data.Set("model", model)
	setStandIn(data, standIn)
	data.Set("userMessage", user)
	data.Set("source", "lead-report")
	data.Set("userMessageMetadata", meta)
	if found {
		data.Set("tools", jsonx.DeepClone(settings.toolKeys))
		if settings.mcp != nil {
			data.Set("enabledMCPServerIds", jsonx.DeepClone(settings.mcp))
		}
		if settings.effort != nil {
			data.Set("reasoningEffort", settings.effort)
		}
	}
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	claim, sent, busy := s.Threads.StartTurn(id, jsonx.Marshal(frame))
	switch {
	case sent:
		log.Printf("[Lead] thread %s: report turn started from Go (claim %s, model %s)", id, claim, model)
		return "started", true
	case busy:
		return "busy", true
	}
	return "", false
}

// OrdersFor is lead.OrderKeeper: the Legion operation the conversation commands.
func (h *leadHost) OrdersFor(ref string) string {
	if h.s.legion == nil {
		return ""
	}
	return h.s.legion.OrdersFor(ref)
}

func (h *leadHost) Notice(ctx context.Context, id, text string) {
	b := jsonx.NewObject()
	b.Set("text", text)
	if status, v := h.s.selfCall(ctx, http.MethodPost, threadPath(id, "/notify"), b); status >= 400 {
		log.Printf("[Lead] notice: %s", jsonx.MarshalString(v))
	}
}

func (h *leadHost) Herdr() lead.Herdr {
	if h.s.herdrRT == nil || h.s.herdrSvc == nil {
		return nil
	}
	return leadHerdr{h.s.herdrRT, h.s.herdrSvc}
}

func (h *leadHost) boardOp(ctx context.Context, kv ...any) (any, error) {
	if h.s.herdrSvc == nil {
		return nil, &lead.RPCError{Code: "herdr_unavailable", Message: "herdr is not running"}
	}
	return leadBoardOp(ctx, h.s.herdrSvc, kv...)
}

func leadBoardOp(ctx context.Context, svc *herdr.Service, kv ...any) (any, error) {
	op := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		op.Set(kv[i].(string), kv[i+1])
	}
	res := svc.BoardOp(ctx, op)
	if e, ok := jsonx.AsObject(res.Val("error")); ok {
		msg, _ := e.Val("message").(string)
		if e.Val("rpc") == true {
			code, _ := e.Val("code").(string)
			return nil, &lead.RPCError{Code: code, Message: msg}
		}
		return nil, errors.New(msg)
	}
	return res.Val("value"), nil
}

func (h *leadHost) HerdrMessages(ctx context.Context, pane string, limit int) ([]lead.Message, error) {
	v, err := h.boardOp(ctx, "op", "messages", "pane", pane, "limit", float64(limit))
	if err != nil {
		return nil, err
	}
	a, ok := v.([]any)
	if !ok {
		return nil, nil
	}
	out := make([]lead.Message, 0, len(a))
	for _, x := range a {
		if o, ok := jsonx.AsObject(x); ok {
			role, _ := o.Val("role").(string)
			text, _ := o.Val("text").(string)
			out = append(out, lead.Message{Role: role, Text: text})
		}
	}
	return out, nil
}

func (h *leadHost) HerdrSessionFile(ctx context.Context, pane string) (string, error) {
	v, err := h.boardOp(ctx, "op", "sessionFile", "pane", pane)
	if err != nil {
		return "", err
	}
	f, _ := v.(string)
	return f, nil
}

func (h *leadHost) Computers(ctx context.Context) ([]lead.ComputerState, error) {
	iab := h.s.Iab
	if iab == nil || !iab.Connected() {
		return nil, nil
	}
	_, v := iab.Request(ctx, "herdr-computers", jsonx.NewObject())
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return nil, nil
	}
	list, ok := o.Val("computers").([]any)
	if !ok {
		return nil, nil
	}
	out := make([]lead.ComputerState, 0, len(list))
	for _, x := range list {
		c, ok := jsonx.AsObject(x)
		if !ok {
			continue
		}
		str := func(k string) string { v, _ := c.Val(k).(string); return v }
		out = append(out, lead.ComputerState{ID: str("id"), Label: str("label"), State: str("state")})
	}
	return out, nil
}

func (h *leadHost) Remote(ctx context.Context, computerID, method, path string, body any) (int, any, error) {
	iab := h.s.Iab
	if iab == nil || !iab.Connected() {
		e := jsonx.NewObject()
		e.Set("message", "other computers are reached through the Alma desktop app, which isn't connected")
		out := jsonx.NewObject()
		out.Set("error", e)
		return http.StatusServiceUnavailable, out, nil
	}
	a := jsonx.NewObject()
	a.Set("host", computerID)
	a.Set("method", method)
	a.Set("path", "/api/herdr/"+path)
	if body != nil {
		a.Set("body", body)
	}
	status, v := iab.Request(ctx, "herdr-remote", a)
	return status, v, nil
}

func (h *leadHost) InstalledAgents(context.Context) ([]string, error) {
	found := map[string]bool{}
	if h.s.herdrRT != nil && h.s.herdrRT.Installed != nil {
		for _, a := range h.s.herdrRT.Installed.Kinds() {
			found[a] = true
		}
	}
	for _, a := range lead.CodingAgents {
		if herdr.AgentInstalled(a) {
			found[a] = true
		}
	}
	out := make([]string, 0, len(found))
	for _, a := range lead.CodingAgents {
		if found[a] {
			out = append(out, a)
		}
	}
	return out, nil
}

func (h *leadHost) DefaultAgent(ctx context.Context) string {
	if h.s.herdrSvc == nil {
		return "claude"
	}
	return h.s.herdrSvc.DefaultAgent(ctx)
}

func (h *leadHost) Summarize(ctx context.Context, transcript string) (string, error) {
	if h.gen == nil {
		st := &providers.Streamer{DB: h.s.DB}
		if h.s.Bridge != nil {
			st.ResolveSystemProxy = h.s.systemProxy
		}
		h.gen = &toolgen.Service{DB: h.s.DB, Net: st}
	}
	text, err := h.s.herdrAskCtx(ctx, h.gen, lead.HandoffSummarySystem, leadSummaryTimeout, transcript)
	return jsonx.TrimJS(text), err
}

func (h *leadHost) Changed(refs []string) {
	if h.s.Threads == nil {
		return
	}
	a := make([]any, len(refs))
	for i, r := range refs {
		a[i] = r
	}
	data := jsonx.NewObject()
	data.Set("refs", a)
	go func() {
		if err := h.s.Threads.Broadcast(context.Background(), "lead_changed", data, nil); err != nil {
			log.Printf("[lead] broadcast %v", err)
		}
	}()
}

// leadHerdr is BoardHerdrHost over the herdr runtime, as a lead uses it.
type leadHerdr struct {
	rt  *herdr.Runtime
	svc *herdr.Service
}

func (h leadHerdr) Online() bool { return h.rt.Hub != nil && h.rt.Hub.Online() }

func (h leadHerdr) Panes() []lead.Pane {
	if !h.Online() {
		return nil
	}
	snap := h.rt.Hub.CurrentSnapshot()
	if snap == nil {
		return nil
	}
	list, ok := snap.Val("panes").([]any)
	if !ok {
		return nil
	}
	wsFolder := map[string]string{}
	if wss, ok := snap.Val("workspaces").([]any); ok {
		for _, v := range wss {
			o, ok := jsonx.AsObject(v)
			if !ok {
				continue
			}
			id, _ := o.Val("workspace_id").(string)
			if id == "" {
				continue
			}
			if f, _ := o.Val("folder").(string); f != "" {
				wsFolder[id] = f
				continue
			}
			if wt, ok := jsonx.AsObject(o.Val("worktree")); ok {
				if p, _ := wt.Val("checkout_path").(string); p != "" {
					wsFolder[id] = p
					continue
				}
				if p, _ := wt.Val("repo_root").(string); p != "" {
					wsFolder[id] = p
				}
			}
		}
	}
	for _, v := range list {
		o, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		wsID, _ := o.Val("workspace_id").(string)
		cwd, _ := o.Val("cwd").(string)
		if wsID != "" && cwd != "" && wsFolder[wsID] == "" {
			wsFolder[wsID] = cwd
		}
	}
	out := make([]lead.Pane, 0, len(list))
	for _, v := range list {
		o, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		str := func(k string) string { x, _ := o.Val(k).(string); return x }
		cwd := str("cwd")
		if cwd == "" {
			cwd = wsFolder[str("workspace_id")]
		}
		out = append(out, lead.Pane{ID: str("pane_id"), WorkspaceID: str("workspace_id"), Agent: str("agent"), AgentStatus: str("agent_status"), TurnTitle: str("turn_title"), Cwd: cwd, BlockedKind: str("blocked_kind")})
	}
	return out
}

func (h leadHerdr) EnsureOnline(ctx context.Context) bool {
	v, err := leadBoardOp(ctx, h.svc, "op", "ensureOnline")
	return err == nil && v == true
}

func (h leadHerdr) Start(ctx context.Context, body *jsonx.Object) (string, error) {
	v, err := leadBoardOp(ctx, h.svc, "op", "start", "body", body)
	if err != nil {
		return "", err
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return "", errors.New("herdr started no chat")
	}
	pane, _ := o.Val("pane_id").(string)
	return pane, nil
}

func (h leadHerdr) LastReply(ctx context.Context, pane string) (*string, error) {
	v, err := leadBoardOp(ctx, h.svc, "op", "lastReply", "pane", pane)
	if err != nil {
		return nil, err
	}
	if t, ok := v.(string); ok {
		return &t, nil
	}
	return nil, nil
}
