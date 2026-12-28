package legion

// routes.go is routes.ts: the legion's REST routes (docs/legion.md).

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/router"
)

// Register adds the legion routes under group.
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
	ok, made := http.StatusOK, http.StatusCreated
	plain := func(f func(b *jsonx.Object) (any, error)) func(*http.Request, *jsonx.Object) (any, error) {
		return func(_ *http.Request, b *jsonx.Object) (any, error) { return f(b) }
	}
	withCtx := func(f func(ctx context.Context, b *jsonx.Object) (any, error)) func(*http.Request, *jsonx.Object) (any, error) {
		return func(r *http.Request, b *jsonx.Object) (any, error) { return f(r.Context(), b) }
	}
	get("/api/legion/roster", func(*http.Request, *jsonx.Object) (any, error) { return s.Roster(), nil })
	get("/api/legion/squads", func(_ *http.Request, q *jsonx.Object) (any, error) { return s.Squads(q), nil })
	get("/api/legion/squad", plain(s.Squad))
	get("/api/legion/ops", plain(s.Ops))
	post("/api/legion/scaffold", made, withCtx(s.Scaffold))
	post("/api/legion/undo", ok, plain(s.Undo))
	post("/api/legion/squad/create", made, plain(s.CreateSquad))
	post("/api/legion/squad/update", ok, plain(s.UpdateSquad))
	post("/api/legion/squad/delete", ok, plain(s.DeleteSquad))
	post("/api/legion/unit/recruit", made, plain(s.Recruit))
	post("/api/legion/unit/update", ok, plain(s.UpdateUnit))
	post("/api/legion/unit/dismiss", ok, plain(s.Dismiss))
	post("/api/legion/deploy", made, withCtx(s.Deploy))
	post("/api/legion/debrief", ok, withCtx(s.Debrief))
	// The battle: the commander's commands (alma legion …).
	post("/api/legion/spawn", made, withCtx(s.Spawn))
	post("/api/legion/scout", ok, plain(s.Scouted))
	post("/api/legion/plan", ok, plain(s.Plan))
	post("/api/legion/round", ok, plain(s.NextRound))
	post("/api/legion/take", ok, plain(s.Take))
	post("/api/legion/report", ok, plain(s.Report))
	post("/api/legion/ask", made, plain(s.Ask))
	post("/api/legion/answered", ok, plain(s.Answered))
	post("/api/legion/lesson", ok, plain(s.Lesson))
	// The battle: the user's, from the panel and the phone.
	get("/api/legion/op", plain(s.OpOf))
	get("/api/legion/active", func(*http.Request, *jsonx.Object) (any, error) { return s.Active(), nil })
	get("/api/legion/bases", func(r *http.Request, _ *jsonx.Object) (any, error) { return s.Bases(r.Context()), nil })
	post("/api/legion/confirm", ok, plain(s.Confirm))
	post("/api/legion/resolve", ok, plain(s.Resolve))
	post("/api/legion/answer", ok, withCtx(s.Answer))
	post("/api/legion/order", ok, withCtx(s.Order))
	post("/api/legion/swap", ok, plain(s.Swap))
	post("/api/legion/reinforce", ok, plain(s.Reinforce))
	post("/api/legion/withdraw", ok, withCtx(s.Withdraw))
	post("/api/legion/pause", ok, plain(s.Pause))
	post("/api/legion/stop", ok, withCtx(s.StopOp))
	post("/api/legion/retry", ok, plain(s.Retry))
	post("/api/legion/followup", ok, plain(s.Followup))
	post("/api/legion/perk", ok, plain(s.Perk))
	post("/api/legion/unit/export", ok, plain(s.ExportUnit))
	post("/api/legion/unit/import", made, plain(s.ImportUnit))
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
	var ld *lead.Error
	var re *lead.RPCError
	switch {
	case errors.As(err, &le):
		status = le.Status
	case errors.As(err, &ld):
		status = ld.Status
	case errors.As(err, &re):
		status = http.StatusBadRequest
		if re.Code == "herdr_unavailable" {
			status = http.StatusServiceUnavailable
		}
	default:
		log.Printf("[legion] %v", err)
	}
	out := jsonx.NewObject()
	out.Set("error", err.Error())
	httpx.JSON(w, r, status, out)
}
