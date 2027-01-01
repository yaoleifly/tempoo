package cron

import (
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name. With it off Node runs its
// own CronService exactly as before.
const Group = "cron"

// NodeBridgePath is where Node calls the Go scheduler (start, and the
// personal agent's check-in routine), with the bridge secret.
const NodeBridgePath = "/__alma_go/cron-node"

// Register adds the 8 /api/cron routes, in Express's order, and Go's own.
func Register(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/cron/jobs", Group, false, s.routeList)
	r.Handle(http.MethodPost, "/api/cron/jobs", Group, true, s.routeAdd)
	r.Handle(http.MethodGet, "/api/cron/jobs/:id", Group, false, s.routeGet)
	r.Handle(http.MethodDelete, "/api/cron/jobs/:id", Group, false, s.routeDelete)
	r.Handle(http.MethodPut, "/api/cron/jobs/:id", Group, true, s.routeUpdate)
	r.Handle(http.MethodPost, "/api/cron/jobs/:id/toggle", Group, true, s.routeToggle)
	r.Handle(http.MethodPost, "/api/cron/jobs/:id/run", Group, false, s.routeRun)
	r.Handle(http.MethodGet, "/api/cron/jobs/:id/runs", Group, false, s.routeRuns)
	r.Handle(http.MethodPost, "/api/cron/post-back", Group, true, s.routePostBack) // postback.go: Go's own
}

// ReqBody is req.body after express.json(): undefined when the request has
// no body or another content type, {} for an empty JSON body, the parsed
// object or array otherwise. What body-parser rejects before the route runs
// (bad JSON, a primitive, a foreign charset, an encoded or oversized body)
// defers to Node, whose answer does not depend on the route.
func ReqBody(r *http.Request, body []byte, over bool) (any, error) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	mt, params, _ := strings.Cut(ct, ";")
	hasBody := r.Header.Get("Content-Length") != "" || len(r.TransferEncoding) > 0
	if !hasBody || strings.TrimSpace(mt) != "application/json" {
		return undefined, nil
	}
	if over {
		return nil, httpx.ErrDefer
	}
	if enc := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))); enc != "" && enc != "identity" {
		return nil, httpx.ErrDefer
	}
	for _, p := range strings.Split(params, ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
		if k == "charset" && !strings.HasPrefix(strings.Trim(v, `"`), "utf-8") {
			return nil, httpx.ErrDefer
		}
	}
	if len(body) == 0 {
		return jsonx.NewObject(), nil
	}
	trimmed := strings.TrimLeft(string(body), " \t\n\r")
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, httpx.ErrDefer
	}
	v, err := jsonx.Parse(body)
	if err != nil {
		return nil, httpx.ErrDefer
	}
	return v, nil
}

func notStarted(w http.ResponseWriter, r *http.Request) {
	httpx.Error(w, r, http.StatusServiceUnavailable, "Cron service not started")
}

func (s *Service) routeList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	var out []any
	s.run(func(t *task) {
		if !s.started {
			out = []any{}
			return
		}
		out = s.listJobs()
		now := float64(s.nowMS())
		for i, j := range out {
			if o, ok := j.(*jsonx.Object); ok {
				c := o.Clone()
				c.Set("nextRunAt", s.nextRunAt(o, now))
				out[i] = c
			}
		}
	})
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func (s *Service) routeAdd(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := ReqBody(r, body, over)
	if err != nil {
		return err
	}
	var job *jsonx.Object
	started := true
	s.run(func(t *task) {
		if !s.started {
			started = false
			return
		}
		job, err = s.addJob(t, s.withRoutineReplyTo(b))
	})
	switch {
	case !started:
		notStarted(w, r)
	case err != nil:
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
	default:
		httpx.JSON(w, r, http.StatusOK, job)
	}
	return nil
}

// withRoutineReplyTo is the server's withRoutineReplyTo: payload loses
// sourceMessageId and replyTo, and gains the message a routine asked from
// the personal agent's main conversation should answer (Node knows it).
func (s *Service) withRoutineReplyTo(body any) any {
	b, ok := body.(*jsonx.Object)
	if !ok {
		return body // undefined, or an array (typeof 'object' with no payload)
	}
	p := b.Val("payload")
	switch p.(type) {
	case *jsonx.Object, []any:
	default:
		return body
	}
	if !truthy(p) {
		return body
	}
	payload := spread(p)
	sourceMessageID := payload.Val("sourceMessageId")
	payload.Delete("sourceMessageId")
	payload.Delete("replyTo")
	var replyTo any
	if src, ok := payload.Val("sourceThreadId").(string); ok && !truthy(payload.Val("personalCheckIn")) {
		o, err := s.node(false, "reply-to", "sourceThreadId", src, "sourceMessageId", sourceMessageID)
		if err == nil {
			replyTo = get(o, "replyTo")
		}
	}
	if truthy(replyTo) {
		payload.Set("replyTo", replyTo)
	}
	out := b.Clone()
	out.Set("payload", payload)
	return out
}

func (s *Service) routeGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	var job any
	started := true
	s.run(func(t *task) {
		if started = s.started; started {
			job = s.getJob(id)
		}
	})
	switch {
	case !started:
		notStarted(w, r)
	case job == nil:
		httpx.Error(w, r, http.StatusNotFound, "Job not found")
	default:
		httpx.JSON(w, r, http.StatusOK, job)
	}
	return nil
}

func (s *Service) routeDelete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	var removed bool
	var err error
	started := true
	s.run(func(t *task) {
		if started = s.started; started {
			checkIn := s.checkInBotOf(id)
			removed, err = s.removeJob(t, id)
			if removed && err == nil {
				s.checkInRemoved(checkIn)
			}
		}
	})
	if !started {
		notStarted(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	o := jsonx.NewObject()
	o.Set("removed", removed)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (s *Service) routeUpdate(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := ReqBody(r, body, over)
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	var job *jsonx.Object
	started := true
	s.run(func(t *task) {
		if started = s.started; started {
			job, err = s.updateJob(t, id, b)
		}
	})
	switch {
	case !started:
		notStarted(w, r)
	case err != nil:
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
	case job == nil:
		httpx.Error(w, r, http.StatusNotFound, "Job not found")
	default:
		httpx.JSON(w, r, http.StatusOK, job)
	}
	return nil
}

func (s *Service) routeToggle(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, err := ReqBody(r, body, over)
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	var job *jsonx.Object
	started, valid := true, true
	s.run(func(t *task) {
		if started = s.started; !started {
			return
		}
		enabled, ok := get(b, "enabled").(bool)
		if valid = ok; ok {
			job = s.toggleJob(t, id, enabled)
		}
	})
	switch {
	case !started:
		notStarted(w, r)
	case !valid:
		httpx.Error(w, r, http.StatusBadRequest, "enabled (boolean) is required")
	case job == nil:
		httpx.Error(w, r, http.StatusNotFound, "Job not found")
	default:
		httpx.JSON(w, r, http.StatusOK, job)
	}
	return nil
}

func (s *Service) routeRun(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	var err error
	started := true
	s.run(func(t *task) {
		if started = s.started; !started {
			return
		}
		job := s.getJob(id)
		if job == nil {
			err = errors.New("Job " + id + " not found")
			return
		}
		s.executeJob(t, job)
	})
	switch {
	case !started:
		notStarted(w, r)
	case err != nil:
		httpx.Error(w, r, http.StatusBadRequest, err.Error())
	default:
		o := jsonx.NewObject()
		o.Set("ok", true)
		httpx.JSON(w, r, http.StatusOK, o)
	}
	return nil
}

func (s *Service) routeRuns(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := router.Param(r, "id")
	// parseInt((req.query.limit as string) || '20'): an array value is
	// String()-joined by parseInt.
	q := r.URL.Query()["limit"]
	raw := strings.Join(q, ",")
	if len(q) == 0 || raw == "" {
		raw = "20"
	}
	limit, _ := jsParseInt(raw)
	var out []any
	started := true
	s.run(func(t *task) {
		if started = s.started; started {
			out = s.getJobRuns(id, limit)
		}
	})
	if !started {
		notStarted(w, r)
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// ServeNode answers Node's calls (NodeBridgePath, secret already checked):
//
//	{op:"start", dir, timezone}      initializeCronService in Go mode
//	{op:"stop"}                      Node's server stopping
//	{op:"list"}                      → jobs
//	{op:"add", opts}                 → job | {error}
//	{op:"update", id, patch}         → job | null | {error}
//	{op:"remove", id}                → {removed}
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, httpx.BodyLimit))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	op, _ := get(v, "op").(string)
	out := s.nodeOp(op, v)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(jsonx.Marshal(out))
}

// nodeOp is one of Node's ops (ServeNode's body, parsed): its answer as
// ServeNode writes it.
func (s *Service) nodeOp(op string, v any) any {
	var out any = jsonx.NewObject()
	fail := func(err error) {
		o := jsonx.NewObject()
		o.Set("error", err.Error())
		out = o
	}
	switch op {
	case "start":
		s.nodeStart(toStr(get(v, "dir")), str0(get(v, "timezone")))
	case "stop":
		s.Stop()
	default:
		s.run(func(t *task) {
			if !s.started {
				fail(errors.New(errNotStarted))
				return
			}
			switch op {
			case "phases":
				out = s.livePhases()
			case "list":
				out = s.listJobs()
			case "add":
				job, err := s.addJob(t, get(v, "opts"))
				if err != nil {
					fail(err)
					return
				}
				out = job
			case "update":
				job, err := s.updateJob(t, get(v, "id"), get(v, "patch"))
				if err != nil {
					fail(err)
					return
				}
				if job == nil {
					out = nil
				} else {
					out = job
				}
			case "remove":
				checkIn := s.checkInBotOf(get(v, "id"))
				removed, err := s.removeJob(t, get(v, "id"))
				if err != nil {
					fail(err)
					return
				}
				if removed {
					s.checkInRemoved(checkIn)
				}
				o := jsonx.NewObject()
				o.Set("removed", removed)
				out = o
			default:
				fail(errors.New("unknown op " + op))
			}
		})
	}
	if o, ok := out.(*jsonx.Object); ok && o.Has("error") {
		log.Printf("[CronService] bridge %s: %s", op, toStr(o.Val("error")))
	}
	return out
}

// PersonalStep answers the personal agent's cron step (G11) the way Node's
// cronStep did over its async facade, which only called back here:
// listJobs → list, addJob → add, updateJob → update, removeJob → remove's
// `removed === true`; an {error} answer is the error. The answer goes
// through JSON as it did over the bridge.
func (s *Service) PersonalStep(step *jsonx.Object) (any, error) {
	q := jsonx.NewObject()
	sid := func() string { x, _ := step.Val("id").(string); return x }
	var op string
	switch stepOp, _ := step.Val("op").(string); stepOp {
	case "listJobs":
		op = "list"
	case "addJob":
		op = "add"
		q.Set("opts", step.Val("opts"))
	case "updateJob":
		op = "update"
		q.Set("id", sid())
		q.Set("patch", step.Val("patch"))
	case "removeJob":
		op = "remove"
		q.Set("id", sid())
	default:
		name := "undefined"
		if x, ok := step.Val("op").(string); ok {
			name = x
		} else if step.Has("op") {
			return nil, ErrPersonalNode
		}
		return nil, errors.New("unknown cron step " + name)
	}
	q.Set("op", op)
	out, err := jsonx.Parse(jsonx.Marshal(s.nodeOp(op, q)))
	if err != nil {
		return nil, err
	}
	if o, ok := out.(*jsonx.Object); ok {
		if e, ok := o.Val("error").(string); ok {
			if e == errNotStarted {
				// Node's facade is attached only after start: its
				// answer is its own ("no cron service").
				return nil, ErrPersonalNode
			}
			return nil, errors.New(e)
		}
		if op == "remove" {
			return o.Val("removed") == true, nil
		}
	}
	if op == "remove" {
		return false, nil
	}
	return out, nil
}

const errNotStarted = "Cron service not started"

// ErrPersonalNode: a step Go does not answer the way Node would (a
// non-string op); the caller asks Node.
var ErrPersonalNode = errors.New("cron: personal step for Node")

func str0(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
