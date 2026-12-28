package personal

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "personal"

// Service is the HTTP surface (electron/personal/routes.ts). Agent nil is
// Node's "not ready": every route answers 503.
type Service struct {
	mu    sync.RWMutex
	Agent *Agent
	// Node is the op channel to Node (node.go); nil in unit tests.
	Node *NodeHost
	// Idle (G22) is, while a lazy Node child has not started, the agent
	// Node's start would make (nil: none). The server lets only the
	// overview, approvals and runs reads through to it (lazyIdleRoute).
	Idle func() *Agent
	// OnRunFinished is attached to any Agent created by start/AttachIdle.
	OnRunFinished func(ctx context.Context, run *jsonx.Object)
	// OnNodeStartRecovery receives the startup-recovery thread IDs claimed by Node at op start.
	OnNodeStartRecovery   func(ctx context.Context, threadIDs []string)
	OnNodeRecoverySettled func(ctx context.Context, threadID string)

	nodeIn atomic.Bool // Node's start op came (G38)
	goBoot atomic.Bool // G38: Go attached the agent at a lazy boot
}

// reader is need for a read a lazy, idle server answers itself.
func (s *Service) reader() (*Agent, error) {
	if a := s.agent(); a == nil && s.Idle != nil {
		if a = s.Idle(); a != nil {
			return a, nil
		}
	}
	return s.need()
}

// agent is the current agent; nil until Node has started it.
func (s *Service) agent() *Agent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Agent
}

// Current is the agent Node started (op start), nil before.
func (s *Service) Current() *Agent { return s.agent() }

// Started reports whether Node has started the agent (op start).
func (s *Service) Started() bool { return s.agent() != nil }

// MainThreadID (G4b) is getPersonalAgent()?.mainThreadId() of Node's
// GoPersonalAgent, whose snapshot is this agent's: "" when none was started.
func (s *Service) MainThreadID(ctx context.Context) string {
	if a := s.agent(); a != nil {
		return a.MainThreadID(ctx)
	}
	return ""
}

// Register adds every /api/personal route, in Node's order.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/personal", Group, false, s.overview)
	r.Handle(http.MethodPut, "/api/personal/main", Group, true, s.setMain)
	r.Handle(http.MethodGet, "/api/personal/past", Group, false, s.past)
	r.Handle(http.MethodPut, "/api/personal/settings", Group, true, s.updateSettings)
	r.Handle(http.MethodGet, "/api/personal/runs", Group, false, s.runs)
	r.Handle(http.MethodGet, "/api/personal/runs/:id", Group, false, s.run)
	r.Handle(http.MethodGet, "/api/personal/today", Group, false, s.today)
	r.Handle(http.MethodGet, "/api/personal/approvals", Group, false, s.approvals)
	r.Handle(http.MethodPost, "/api/personal/approvals/:id", Group, true, s.decide)
	r.Handle(http.MethodPost, "/api/personal/dispatch", Group, true, s.dispatch)
	r.Handle(http.MethodPost, "/api/personal/send", Group, true, s.send)
	r.Handle(http.MethodPost, "/api/personal/stop", Group, true, s.stop)
	r.Handle(http.MethodPost, "/api/personal/progress", Group, true, s.progress)
	r.Handle(http.MethodPost, "/api/personal/inbound", Group, true, s.inbound)
	r.Handle(http.MethodPost, "/api/personal/notifications/open-access", Group, false, s.openAccess)
	r.Handle(http.MethodPost, "/api/personal/notifications/check", Group, false, s.check)
}

func fail(w http.ResponseWriter, r *http.Request, err error) error {
	var pe *Error
	if errors.As(err, &pe) {
		httpx.Error(w, r, pe.Status, pe.Msg)
		return nil
	}
	log.Printf("[Personal] request failed: %v", err)
	httpx.Error(w, r, 500, err.Error())
	return nil
}

func (s *Service) need() (*Agent, error) {
	a := s.agent()
	if a == nil {
		return nil, perr(503, "Personal agent is not ready")
	}
	return a, nil
}

// body is req.body: {} without a JSON body; an odd body goes to Node.
func body(r *http.Request, b []byte, over bool) (*jsonx.Object, error) {
	if len(b) == 0 && !over {
		return jsonx.NewObject(), nil
	}
	o, ok := httpx.JSONBody(r, b, over)
	if !ok {
		return nil, httpx.ErrDefer
	}
	return o, nil
}

func (s *Service) overview(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	a, err := s.reader()
	if err != nil {
		return fail(w, r, err)
	}
	httpx.JSON(w, r, 200, a.Overview(r.Context()))
	return nil
}

func (s *Service) setMain(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	id, _ := in.Val("threadId").(string)
	if id == "" {
		return fail(w, r, perr(400, "threadId is required"))
	}
	a, err := s.need()
	if err == nil {
		err = a.SetMainThread(r.Context(), id)
	}
	if err != nil {
		return fail(w, r, err)
	}
	httpx.JSON(w, r, 200, a.Overview(r.Context()))
	return nil
}

// past is GET /api/personal/past: the conversations that were the main
// one before.
func (s *Service) past(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	a, err := s.reader() // G23: the idle agent's, none
	var threads []any
	if err == nil {
		threads, err = a.PastMainThreads(r.Context())
	}
	if err != nil {
		return fail(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("threads", threads)
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) updateSettings(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	a, err := s.need()
	if err != nil {
		return fail(w, r, err)
	}
	a.UpdateSettings(in)
	httpx.JSON(w, r, 200, a.Overview(r.Context()))
	return nil
}

// query is req.query for one key: Express's qs gives a string for one
// value; anything else (repeated, bracketed) is not a string.
func query(q url.Values, key string) (string, bool) {
	for k := range q {
		if strings.HasPrefix(k, key+"[") {
			return "", false
		}
	}
	v := q[key]
	if len(v) != 1 {
		return "", false
	}
	return v[0], true
}

var qsIndexRE = lazyre.New(`^\[(\d{0,2})\]$`)

// numberQuery is Number(req.query[key]): qs turns key[]= and key[N]= into
// an array (Number of a one-element array is its element), key[x]= into an
// object (NaN), and a repeated key into an array.
func numberQuery(q url.Values, key string) float64 {
	var vals []string
	for k, vs := range q {
		if k == key {
			vals = append(vals, vs...)
			continue
		}
		if !strings.HasPrefix(k, key+"[") {
			continue
		}
		m := qsIndexRE.FindStringSubmatch(k[len(key):])
		if m == nil || (m[1] != "" && jsonx.StringToNumber(m[1]) > 20) {
			return math.NaN() // an object
		}
		vals = append(vals, vs...)
	}
	if len(vals) != 1 {
		return math.NaN()
	}
	return jsonx.StringToNumber(vals[0])
}

func (s *Service) runs(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return httpx.ErrDefer
	}
	limit := 50.0
	if n := numberQuery(q, "limit"); n != 0 && n == n {
		limit = n
	}
	kind := ""
	if v, ok := query(q, "kind"); ok && (v == "routine" || v == "dispatch" || v == "inbound") {
		kind = v
	}
	a, err := s.reader()
	if err != nil {
		return fail(w, r, err)
	}
	runs := a.ListRuns(limit, kind)
	chats := []any{}
	host := a.host
	if host == nil && s.Node != nil && s.agent() == nil {
		host = s.Node // the idle agent: Node's would ask its host (G22)
	}
	if kind == "" && host != nil {
		if c, err := host.HerdrChats(r.Context()); err == nil && c != nil {
			chats = c
		}
	}
	o := jsonx.NewObject()
	o.Set("runs", runs)
	o.Set("approvals", a.PendingApprovals())
	o.Set("herdrChats", chats)
	httpx.JSON(w, r, 200, o)
	return nil
}

// today is GET /api/personal/today (today.go): a day's output, one row a run.
func (s *Service) today(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return httpx.ErrDefer
	}
	date, _ := query(q, "date")
	days := 1
	if n := numberQuery(q, "days"); n == n && n >= 1 {
		days = int(n)
	}
	var tz *int
	if v, ok := query(q, "tz"); ok && v != "" {
		if n := jsonx.StringToNumber(v); n == n && n >= -14*60 && n <= 14*60 {
			m := int(n)
			tz = &m
		}
	}
	a, err := s.reader()
	if err != nil {
		return fail(w, r, err)
	}
	rg, ok := ParseTodayRange(date, days, tz, a.now())
	if !ok {
		return fail(w, r, perr(400, "date must be YYYY-MM-DD"))
	}
	res, mainID := a.TodayRows(rg)
	host := a.host
	if host == nil && s.Node != nil && s.agent() == nil {
		host = s.Node // the idle agent (G22), as runs
	}
	if rg.Live() && host != nil {
		if c, err := host.HerdrChats(r.Context()); err == nil {
			res.Attention = append(res.Attention, BlockedHerdrRows(c)...)
			sortNewest(res.Attention)
		}
	}
	if s.Node != nil && s.Node.DB != nil {
		EnrichToday(r.Context(), s.Node.DB(), mainID, rg, res)
	}
	o := jsonx.NewObject()
	o.Set("date", rg.To.AddDate(0, 0, -1).Format("2006-01-02"))
	o.Set("days", float64(days))
	o.Set("from", isoOf(rg.From))
	o.Set("to", isoOf(rg.To))
	if mainID != "" {
		o.Set("threadId", mainID)
	}
	o.Set("running", float64(res.Running))
	o.Set("attention", rowsJSON(res.Attention))
	o.Set("items", rowsJSON(res.Items))
	o.Set("quiet", rowsJSON(res.Quiet))
	httpx.JSON(w, r, 200, o)
	return nil
}

func rowsJSON(l []*jsonx.Object) []any {
	out := make([]any, len(l))
	for i, o := range l {
		out[i] = o
	}
	return out
}

func (s *Service) run(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	a, err := s.reader() // G23: the idle agent has no run
	if err != nil {
		return fail(w, r, err)
	}
	run := a.GetRun(router.Param(r, "id"))
	if run == nil {
		return fail(w, r, perr(404, "No such run"))
	}
	httpx.JSON(w, r, 200, run)
	return nil
}

func (s *Service) approvals(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	a, err := s.reader()
	if err != nil {
		return fail(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("approvals", a.PendingApprovals())
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) decide(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	d := in.Val("decision")
	if d != "approve" && d != "deny" {
		return fail(w, r, perr(400, `decision must be "approve" or "deny"`))
	}
	a, err := s.need()
	if err != nil {
		return fail(w, r, err)
	}
	ap, err := a.DecideApproval(r.Context(), router.Param(r, "id"), d == "approve")
	if err != nil {
		return fail(w, r, err)
	}
	httpx.JSON(w, r, 200, ap)
	return nil
}

func strField(in *jsonx.Object, k string) string {
	v, _ := in.Val(k).(string)
	return v
}

func (s *Service) dispatch(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	task := strField(in, "task")
	src, srcOK := in.Val("sourceThreadId").(string)
	a := s.agent()
	if jsonx.TrimJS(task) != "" && srcOK && a != nil && a.host != nil {
		task = a.host.AttachTask(r.Context(), task, src, strField(in, "sourceMessageId"))
	}
	a, err = s.need()
	if err != nil {
		return fail(w, r, err)
	}
	effort := strField(in, "reasoningEffort")
	if effort == "" {
		effort = strField(in, "effort")
	}
	run, err := a.Dispatch(r.Context(), DispatchInput{
		Title:           strField(in, "title"),
		Task:            task,
		Model:           strField(in, "model"),
		ReasoningEffort: effort,
		SourceThreadID:  src,
		SourceMessageID: strField(in, "sourceMessageId"),
	})
	if err != nil {
		return fail(w, r, err)
	}
	httpx.JSON(w, r, 200, run)
	return nil
}

func (s *Service) send(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	a, err := s.need()
	if err != nil {
		return fail(w, r, err)
	}
	effort := strField(in, "reasoningEffort")
	if effort == "" {
		effort = strField(in, "effort")
	}
	run, steered, err := a.Send(r.Context(), SendInput{
		RunID:           strField(in, "runId"),
		Text:            strField(in, "text"),
		ReasoningEffort: effort,
		SourceThreadID:  strField(in, "sourceThreadId"),
		SourceMessageID: strField(in, "sourceMessageId"),
	})
	if err != nil {
		return fail(w, r, err)
	}
	out := obj("run", run, "steered", steered)
	if steered && strings.TrimSpace(effort) != "" {
		out.Set("ignored", []any{"reasoningEffort"})
		out.Set("warning", "Run is mid-turn (steered); reasoningEffort ignored for the active turn")
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) stop(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	all := in.Val("all") == true
	runID := strField(in, "runId")
	if !all && jsonx.TrimJS(runID) == "" {
		httpx.Error(w, r, 400, "runId or all is required")
		return nil
	}
	a, err := s.need()
	if err != nil {
		return fail(w, r, err)
	}
	stopped, err := a.Stop(r.Context(), runID, all)
	if err != nil {
		return fail(w, r, err)
	}
	httpx.JSON(w, r, 200, obj("stopped", stopped))
	return nil
}

func (s *Service) progress(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	threadID := strField(in, "threadId")
	if threadID == "" {
		httpx.Error(w, r, 400, "threadId is required (run this inside a background run)")
		return nil
	}
	a, err := s.need()
	if err != nil {
		return fail(w, r, err)
	}
	run, err := a.ReportProgress(r.Context(), threadID, strField(in, "text"))
	if err != nil {
		return fail(w, r, err)
	}
	httpx.JSON(w, r, 200, run)
	return nil
}

func (s *Service) inbound(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	in, err := body(r, b, over)
	if err != nil {
		return err
	}
	str := func(k string) string { return jsonx.TrimJS(strField(in, k)) }
	m := InboundMessage{Source: str("source"), From: str("from"), Subject: str("subject"), Text: strField(in, "text"), URL: str("url"), ThreadKey: str("threadKey")}
	if m.Source == "" {
		m.Source = "external"
	}
	a, err := s.need()
	if err != nil {
		return fail(w, r, err)
	}
	run, decision, err := a.Inbound(r.Context(), m)
	if err != nil {
		return fail(w, r, err)
	}
	o := jsonx.NewObject()
	o.Set("run", run)
	o.Set("decision", decision)
	httpx.JSON(w, r, 200, o)
	return nil
}

// goos is runtime.GOOS; tests change it.
var goos = runtime.GOOS

func (s *Service) openAccess(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if goos != "darwin" {
		httpx.Error(w, r, 400, "Only on macOS")
		return nil
	}
	if s.Node == nil {
		httpx.Error(w, r, 500, "Could not open System Settings")
		return nil
	}
	if err := s.Node.OpenAccess(r.Context()); err != nil {
		msg := err.Error()
		if msg == "" {
			msg = "Could not open System Settings"
		}
		httpx.Error(w, r, 500, msg)
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) check(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	a := s.agent()
	if s.Node != nil {
		if info := s.Node.PollNotifications(r.Context()); info != nil && a != nil {
			a.mu.Lock()
			a.notificationInfo = info
			a.mu.Unlock()
		}
	}
	if a == nil {
		httpx.JSON(w, r, 200, nil)
		return nil
	}
	httpx.JSON(w, r, 200, a.Overview(r.Context()))
	return nil
}

// DirectBlocked (G7 step 4.2b) is mcpDirectAllowed's personal-agent half:
// the agent's main thread, or a background turn (isBackgroundTurn), keeps a
// turn's tools in Node. False when no agent was started (Node's
// getPersonalAgent() is null).
func (s *Service) DirectBlocked(ctx context.Context, threadID, source string) bool {
	a := s.agent()
	if a == nil {
		return false
	}
	if threadID != "" && threadID == a.MainThreadID(ctx) {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.isBackgroundTurnLocked(ctx, threadID, source)
}
