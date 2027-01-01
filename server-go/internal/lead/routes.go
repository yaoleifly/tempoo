package lead

// routes.go is routes.ts: the leads' REST routes.

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Register adds the lead routes under group.
func (s *Service) Register(r *router.Registry, group string) {
	get := func(path string, run func(r *http.Request, q *jsonx.Object) (any, error)) {
		r.Handle(http.MethodGet, path, group, false, func(w http.ResponseWriter, req *http.Request, _ []byte, _ bool) error {
			v, err := run(req, queryOf(req))
			send(w, req, http.StatusOK, v, err)
			return nil
		})
	}
	post := func(path string, status int, run func(r *http.Request, b *jsonx.Object) (any, error)) {
		r.Handle(http.MethodPost, path, group, true, func(w http.ResponseWriter, req *http.Request, body []byte, over bool) error {
			b, err := bodyOf(req, body, over)
			if err != nil {
				send(w, req, status, nil, err)
				return nil
			}
			v, err := run(req, b)
			send(w, req, status, v, err)
			return nil
		})
	}
	get("/api/lead/links", func(r *http.Request, q *jsonx.Object) (any, error) { return s.Links(r.Context(), q) })
	get("/api/lead/all", func(r *http.Request, _ *jsonx.Object) (any, error) { return s.All(r.Context()), nil })
	get("/api/lead/status", func(r *http.Request, q *jsonx.Object) (any, error) { return s.Status(r.Context(), q) })
	get("/api/lead/read", func(r *http.Request, q *jsonx.Object) (any, error) { return s.Read(r.Context(), q) })
	get("/api/lead/detail", func(r *http.Request, q *jsonx.Object) (any, error) { return s.Detail(r.Context(), q) })
	get("/api/lead/targets", func(r *http.Request, q *jsonx.Object) (any, error) { return s.Targets(r.Context(), q), nil })
	ok := http.StatusOK
	post("/api/lead/start", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.StartLead(r.Context(), b) })
	post("/api/lead/stop", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.StopLead(r.Context(), b) })
	post("/api/lead/goal", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.SetGoal(r.Context(), b) })
	post("/api/lead/spawn", http.StatusCreated, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Spawn(r.Context(), b) })
	post("/api/lead/send", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Send(r.Context(), b) })
	post("/api/lead/answer", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Answer(r.Context(), b) })
	post("/api/lead/wait", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Wait(r.Context(), b) })
	post("/api/lead/attach", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Attach(r.Context(), b) })
	post("/api/lead/archive", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Archive(r.Context(), b) })
	post("/api/lead/delete", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Delete(r.Context(), b) })
	post("/api/lead/handoff", ok, func(r *http.Request, b *jsonx.Object) (any, error) { return s.Handoff(r.Context(), b) })
	// A herdr chat's PreToolUse hook (hook.go): plain allow, or deny and the reason on the next line.
	r.Handle(http.MethodPost, "/api/lead/gate", group, true, func(w http.ResponseWriter, req *http.Request, body []byte, over bool) error {
		why := ""
		if b, err := bodyOf(req, body, over); err == nil {
			why = s.Gate(jsonx.TrimJS(req.Header.Get("X-Lead-Pane")), b)
		}
		out := "allow\n"
		if why != "" {
			out = "deny\n" + why + "\n"
		}
		httpx.Send(w, req, http.StatusOK, "text/plain; charset=utf-8", []byte(out))
		return nil
	})
}

// queryOf is req.query (Express 5's simple parser): one value a string,
// a repeated key an array.
func queryOf(r *http.Request) *jsonx.Object {
	o := jsonx.NewObject()
	vals, _ := url.ParseQuery(r.URL.RawQuery)
	for _, k := range orderedKeys(r.URL.RawQuery) {
		vs := vals[k]
		if len(vs) == 1 {
			o.Set(k, vs[0])
		} else if len(vs) > 1 {
			a := make([]any, len(vs))
			for i, v := range vs {
				a[i] = v
			}
			o.Set(k, a)
		}
	}
	return o
}

// orderedKeys is the query's keys in the order they first appear.
func orderedKeys(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' }) {
		k, _, _ := strings.Cut(part, "=")
		if d, err := url.QueryUnescape(k); err == nil {
			k = d
		}
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// bodyOf is express.json() and body(req): the request's JSON object, {}
// for none or a non-object.
func bodyOf(r *http.Request, body []byte, over bool) (*jsonx.Object, error) {
	if over {
		return nil, &Error{413, "request entity too large"}
	}
	if b, ok := httpx.JSONBody(r, body, over); ok {
		return b, nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if len(body) > 0 && strings.HasPrefix(strings.TrimSpace(ct), "application/json") {
		if _, err := jsonx.Parse(body); err != nil {
			return nil, &Error{400, err.Error()}
		}
	}
	return jsonx.NewObject(), nil
}

// send is routes.ts' send: the answer, or the error as {error}.
func send(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err == nil {
		httpx.JSON(w, r, status, v)
		return
	}
	status = http.StatusInternalServerError
	var le *Error
	var re *RPCError
	switch {
	case errors.As(err, &le):
		status = le.Status
	case errors.As(err, &re):
		status = http.StatusBadRequest
		if re.Code == "herdr_unavailable" {
			status = http.StatusServiceUnavailable
		}
	default:
		log.Printf("[lead] %v", err)
	}
	out := jsonx.NewObject()
	out.Set("error", err.Error())
	httpx.JSON(w, r, status, out)
}
