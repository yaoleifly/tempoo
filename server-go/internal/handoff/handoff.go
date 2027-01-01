// Package handoff is B78: the loopback handoff routes of electron/server.ts,
// GET and POST /api/handoff/user-questions and /api/handoff/tool-approvals
// (handoffQuestionEndpoint.ts, handoffApprovalEndpoint.ts). They answer the
// questions and tool approvals a turn is waiting on.
//
// Node mounts them only on the headless server (ALMA_HEADLESS=1), and the
// Go server always runs with that server (electron/headless/server-entry.ts
// sets it), so Go mounts them too. Go checks every body here. What is
// pending is Go's own (userquestion, toolapproval) when those dispatchers
// run here; otherwise it lives in Node's tool-approval.ts and
// user-question.ts, and the list and the answer are one narrow bridge op
// each (nodebridge.Client.Handoff).
//
// Left to Node: a body express reads differently (not JSON, a JSON array or
// other non-object, lone surrogates, compressed, over the body limit).
package handoff

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/userquestion"
)

// Group is the route group's kill-switch name.
const Group = "handoff"

const (
	questionPath = "/api/handoff/user-questions" // HANDOFF_QUESTION_PATH
	approvalPath = "/api/handoff/tool-approvals" // HANDOFF_APPROVAL_PATH
	grantsPath   = approvalPath + "/grants"      // Go only
)

// Bridge runs one op in Node: "questions" or "approvals" (the pending
// list), "answer-question" or "answer-approval" (requestId and response).
// The answer is the status and the exact body Node's Response.json sends.
type Bridge func(ctx context.Context, op, requestID string, response *jsonx.Object) (*nodebridge.Answer, error)

// Register adds the routes; a nil bridge leaves them to Node. With q the
// questions are the Go dispatcher's (userquestion), not Node's; with a the
// tool approvals are (toolapproval).
func Register(r *router.Registry, b Bridge, q *userquestion.Dispatcher, a *toolapproval.Dispatcher) {
	if b == nil {
		return
	}
	s := &service{b, q, a}
	r.Handle(http.MethodGet, questionPath, Group, false, s.list("questions"))
	r.Handle(http.MethodPost, questionPath, Group, true, s.question)
	r.Handle(http.MethodGet, approvalPath, Group, false, s.list("approvals"))
	r.Handle(http.MethodPost, approvalPath, Group, true, s.approval)
	if a != nil {
		r.Handle(http.MethodGet, grantsPath, Group, false, s.grants)
		r.Handle(http.MethodDelete, grantsPath, Group, false, s.revoke)
		r.Handle(http.MethodPut, grantsPath, Group, true, s.setMode)
	}
}

type service struct {
	bridge    Bridge
	questions *userquestion.Dispatcher
	approvals *toolapproval.Dispatcher
}

func errJSON(w http.ResponseWriter, r *http.Request, status int, msg string) {
	o := jsonx.NewObject()
	o.Set("error", msg)
	httpx.JSON(w, r, status, o)
}

func (s *service) send(w http.ResponseWriter, r *http.Request, op, id string, resp *jsonx.Object) error {
	if q := s.questions; q != nil && (op == "questions" || op == "answer-question") {
		status, text := 200, ""
		if op == "questions" {
			text = q.PendingText()
		} else if q.Respond(id, resp) {
			text = userquestion.OKText(true)
		} else {
			status, text = 409, userquestion.OKText(false)
		}
		httpx.Send(w, r, status, "application/json; charset=utf-8", []byte(text))
		return nil
	}
	if a := s.approvals; a != nil && (op == "approvals" || op == "answer-approval") {
		status, text := 200, ""
		if op == "approvals" {
			text = a.PendingText()
		} else if a.Respond(id, resp) {
			text = toolapproval.OKText(true)
		} else {
			status, text = 409, toolapproval.OKText(false)
		}
		httpx.Send(w, r, status, "application/json; charset=utf-8", []byte(text))
		return nil
	}
	a, err := s.bridge(r.Context(), op, id, resp)
	if err != nil {
		if r.Context().Err() != nil {
			return nil // the client is gone
		}
		return httpx.ErrDefer
	}
	httpx.Send(w, r, a.Status, "application/json; charset=utf-8", []byte(a.Body))
	return nil
}

func (s *service) list(op string) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		return s.send(w, r, op, "", nil)
	}
}

// body is what the endpoint parses: express.json's object, re-stringified
// by serve() in electron/server.ts ({} for no body). size is that text's
// byte length, which the endpoints cap.
func body(r *http.Request, raw []byte, over bool) (o *jsonx.Object, size int, ok bool) {
	if len(raw) == 0 && !over {
		return jsonx.NewObject(), 2, true
	}
	if hasSurrogateEscape(raw) || !utf8.Valid(raw) {
		return nil, 0, false
	}
	if o, ok = httpx.JSONBody(r, raw, over); !ok {
		return nil, 0, false
	}
	return o, len(jsonx.Marshal(o)), true
}

func hasSurrogateEscape(b []byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == '\\' && b[i+1] == 'u' && (b[i+2] == 'd' || b[i+2] == 'D') {
			switch b[i+3] {
			case '8', '9', 'a', 'b', 'c', 'd', 'e', 'f', 'A', 'B', 'C', 'D', 'E', 'F':
				return true
			}
		}
	}
	return false
}

// requestAndResponse is the shared check: requestId a string, response a
// plain object.
func requestAndResponse(o *jsonx.Object) (string, *jsonx.Object, bool) {
	id, ok := o.Val("requestId").(string)
	if !ok {
		return "", nil, false
	}
	resp, ok := jsonx.AsObject(o.Val("response"))
	return id, resp, ok
}

// question is handleHandoffQuestionRequest's POST.
func (s *service) question(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	o, size, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	if size > 65_536 {
		errJSON(w, r, 400, "Invalid question response")
		return nil
	}
	id, resp, ok := requestAndResponse(o)
	if !ok {
		errJSON(w, r, 400, "Invalid question response")
		return nil
	}
	action := resp.Val("action")
	if action != "accept" && action != "decline" && action != "cancel" {
		errJSON(w, r, 400, "Invalid question action")
		return nil
	}
	answers, has := resp.Get("answers")
	list, isList := answers.([]any)
	if action == "accept" && !isList {
		errJSON(w, r, 400, "Answers required")
		return nil
	}
	// Do not normalize malformed network answers into a successful empty answer.
	if has && (!isList || !userquestion.ValidAnswers(list)) {
		errJSON(w, r, 400, "Invalid answers")
		return nil
	}
	out := jsonx.NewObject()
	out.Set("action", action)
	if has {
		out.Set("answers", answers)
	}
	return s.send(w, r, "answer-question", id, out)
}

// approval is handleHandoffApprovalRequest's POST.
func (s *service) approval(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	o, size, ok := body(r, raw, over)
	if !ok {
		return httpx.ErrDefer
	}
	if size > 16_384 {
		errJSON(w, r, 400, "Invalid approval response")
		return nil
	}
	id, resp, ok := requestAndResponse(o)
	if !ok {
		errJSON(w, r, 400, "Invalid approval response")
		return nil
	}
	action, _ := resp.Val("action").(string)
	reason, hasReason := resp.Get("reason")
	_, reasonOK := reason.(string)
	if !toolapproval.Actions[action] || (hasReason && !reasonOK) {
		errJSON(w, r, 400, "Invalid approval action")
		return nil
	}
	out := jsonx.NewObject()
	out.Set("action", action)
	if hasReason {
		out.Set("reason", reason)
	}
	return s.send(w, r, "answer-approval", id, out)
}

// grants lists the chats whose "Allow in This Chat" still stands, each
// chat's permission mode where it has its own (toolapproval's mode.go), the
// mode of all others, whether the tools of ?threadId= (none: of a new chat)
// ask at all, and whether "Auto-approve all tool requests" is why not.
func (s *service) grants(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ids := []any{}
	for _, id := range s.approvals.GrantedThreads() {
		ids = append(ids, id)
	}
	o := jsonx.NewObject()
	o.Set("threadIds", ids)
	modes := s.approvals.Modes()
	mo := jsonx.NewObject()
	for _, id := range slices.Sorted(maps.Keys(modes)) {
		mo.Set(id, modes[id])
	}
	o.Set("modes", mo)
	o.Set("defaultMode", s.approvals.DefaultMode())
	o.Set("asks", s.approvals.Asks(r.URL.Query().Get("threadId")))
	if s.approvals.AutoApprove() {
		o.Set("autoApprove", true)
	}
	httpx.JSON(w, r, 200, o)
	return nil
}

// revoke has ?threadId= ask before its tools again.
func (s *service) revoke(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	id := r.URL.Query().Get("threadId")
	if id == "" {
		errJSON(w, r, 400, "threadId is required")
		return nil
	}
	if err := s.approvals.SetMode(id, toolapproval.ModeAsk); err != nil {
		errJSON(w, r, 500, err.Error())
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, 200, o)
	return nil
}

// setMode is {threadId, mode}: the chat's permission mode.
func (s *service) setMode(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
	v, err := jsonx.Parse(body)
	o, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		errJSON(w, r, 400, "Invalid permission mode")
		return nil
	}
	id, _ := o.Val("threadId").(string)
	mode, _ := o.Val("mode").(string)
	switch mode {
	case toolapproval.ModeAsk, toolapproval.ModeAuto, toolapproval.ModeBypass:
	default:
		errJSON(w, r, 400, "Invalid permission mode")
		return nil
	}
	if id == "" {
		errJSON(w, r, 400, "threadId is required")
		return nil
	}
	if err := s.approvals.SetMode(id, mode); err != nil {
		errJSON(w, r, 500, err.Error())
		return nil
	}
	out := jsonx.NewObject()
	out.Set("ok", true)
	out.Set("mode", mode)
	httpx.JSON(w, r, 200, out)
	return nil
}
