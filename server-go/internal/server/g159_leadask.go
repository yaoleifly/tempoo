package server

// What a lead's thread waits on its user for, and the user's answer
// (lead.ChildAsker), and its pull request (lead.ChildPRer). An Alma chat's
// come from the approval and question cards; a coding agent's from its
// screen, read and answered over /api/herdr here or on the computer it runs
// on. pane.read and answer are old enough that any Alma there has them.

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
)

func (h *leadHost) ChildAsk(ctx context.Context, p *lead.Ref) (*lead.Ask, error) {
	if p.Kind == "alma" {
		return h.almaAsk(p.ThreadID), nil
	}
	c, err := h.screenChoice(ctx, p)
	if err != nil || c == nil {
		return nil, err
	}
	return askOfScreen(c), nil
}

func (h *leadHost) AnswerChild(ctx context.Context, p *lead.Ref, a *lead.Ask, answers []lead.AskAnswer) error {
	if len(answers) != len(a.Questions) || len(answers) == 0 {
		return &lead.Error{Status: http.StatusBadRequest, Msg: "one answer for each question is required"}
	}
	gone := &lead.Error{Status: http.StatusConflict, Msg: "it no longer waits for this answer"}
	switch a.Source {
	case "approval":
		body := jsonx.NewObject()
		body.Set("action", a.Questions[0].Options[answers[0].Selected[0]-1].Kind)
		if h.s.Approvals == nil || !h.s.Approvals.Respond(a.ID, body) {
			return gone
		}
		return nil
	case "question":
		if h.s.Questions == nil || !h.s.Questions.Respond(a.ID, questionResponse(a, answers)) {
			return gone
		}
		return nil
	}
	for _, step := range screenSteps(&a.Questions[0], answers[0]) {
		step.Set("pane", p.Pane)
		out, err := h.herdrCall(ctx, p, http.MethodPost, "answer", step)
		if err != nil {
			return err
		}
		if e, ok := jsonx.AsObject(out.Val("error")); ok {
			if e.Val("code") == "no_prompt" {
				return gone
			}
			msg, _ := e.Val("message").(string)
			return &lead.Error{Status: http.StatusBadGateway, Msg: msg}
		}
	}
	return nil
}

func (h *leadHost) ChildPR(ctx context.Context, p *lead.Ref) *jsonx.Object {
	if p.ComputerID != "" {
		out, err := h.herdrCall(ctx, p, http.MethodGet, "prs", nil)
		if err != nil {
			return nil
		}
		prs, ok := jsonx.AsObject(out.Val("prs"))
		if !ok {
			return nil
		}
		pr, _ := jsonx.AsObject(prs.Val(p.Pane))
		return pr
	}
	if h.s.herdrSvc == nil {
		return nil
	}
	return h.s.herdrSvc.FolderPR(ctx, h.folderOf(ctx, p))
}

// folderOf is the folder a thread on this computer works in; "" for none.
func (h *leadHost) folderOf(ctx context.Context, p *lead.Ref) string {
	switch {
	case p.ComputerID != "":
	case p.Kind == "alma":
		if t := h.Thread(ctx, p.ThreadID); t != nil {
			return t.Cwd
		}
	default:
		if hd := h.Herdr(); hd != nil {
			for _, pane := range hd.Panes() {
				if pane.ID == p.Pane {
					return pane.Cwd
				}
			}
		}
	}
	return ""
}

// herdrCall is /api/herdr/<path> where the pane is.
func (h *leadHost) herdrCall(ctx context.Context, p *lead.Ref, method, path string, body *jsonx.Object) (*jsonx.Object, error) {
	var b any
	if body != nil {
		b = body
	}
	var status int
	var v any
	if p.ComputerID != "" {
		var err error
		if status, v, err = h.Remote(ctx, p.ComputerID, method, path, b); err != nil {
			return nil, err
		}
	} else {
		status, v = h.s.selfCall(ctx, method, "/api/herdr/"+path, b)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil, &lead.Error{Status: http.StatusBadGateway, Msg: "herdr did not answer"}
	}
	if status >= 400 {
		return nil, &lead.Error{Status: http.StatusBadGateway, Msg: errorText(o, "herdr did not answer")}
	}
	return o, nil
}

func (h *leadHost) screenChoice(ctx context.Context, p *lead.Ref) (*herdr.ScreenChoice, error) {
	params := jsonx.NewObject()
	params.Set("pane_id", p.Pane)
	params.Set("source", "visible")
	params.Set("format", "text")
	body := jsonx.NewObject()
	body.Set("method", "pane.read")
	body.Set("params", params)
	out, err := h.herdrCall(ctx, p, http.MethodPost, "rpc", body)
	if err != nil {
		return nil, err
	}
	screen, ok := herdr.ScreenText(out.Val("result"))
	if !ok {
		return nil, errors.New("the screen could not be read")
	}
	return herdr.ReadChoice(screen), nil
}

// askOfScreen is a screen's choice as one question. In one with check boxes
// the rows without a box ("Chat about this") act at once, on their own; they
// are left to the chat.
func askOfScreen(c *herdr.ScreenChoice) *lead.Ask {
	q := lead.AskQuestion{Question: c.Question, Multi: c.Multi}
	for _, o := range c.Options {
		if c.Multi && !o.Box {
			continue
		}
		op := lead.AskOption{Label: o.Label, Checked: o.Checked, Num: o.Num}
		if o.Text {
			op.Kind, q.Custom = "text", true
		}
		q.Options = append(q.Options, op)
	}
	a := &lead.Ask{Source: "screen", Title: c.Title, Detail: c.Detail, Code: c.Code, Questions: []lead.AskQuestion{q}}
	a.ID = lead.ScreenAskID(a)
	return a
}

// screenSteps are the answer calls for one question on a screen: the option;
// or, with check boxes, each one that has to change, then Submit.
func screenSteps(q *lead.AskQuestion, an lead.AskAnswer) []*jsonx.Object {
	pick := func(num int, text string) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("option", float64(num))
		if text != "" {
			o.Set("text", text)
		}
		return o
	}
	chosen := map[int]bool{}
	for _, n := range an.Selected {
		chosen[n-1] = true
	}
	var steps []*jsonx.Object
	if !q.Multi {
		for i, o := range q.Options {
			if o.Kind == "text" && an.Text != "" {
				return []*jsonx.Object{pick(o.Num, an.Text)}
			}
			if chosen[i] && len(steps) == 0 {
				steps = append(steps, pick(o.Num, ""))
			}
		}
		return steps
	}
	for i, o := range q.Options {
		if o.Kind == "text" {
			if an.Text != "" {
				steps = append(steps, pick(o.Num, an.Text))
			}
			continue
		}
		if chosen[i] != o.Checked {
			steps = append(steps, pick(o.Num, ""))
		}
	}
	submit := jsonx.NewObject()
	submit.Set("submit", true)
	return append(steps, submit)
}

// almaAsk is the approval or the question an Alma chat waits on, oldest
// first; nil for none.
func (h *leadHost) almaAsk(threadID string) *lead.Ask {
	find := func(list []any) *jsonx.Object {
		for _, v := range list {
			if r, ok := jsonx.AsObject(v); ok && r.Val("threadId") == threadID {
				return r
			}
		}
		return nil
	}
	if h.s.Approvals != nil {
		if r := find(h.s.Approvals.Pending()); r != nil {
			return askOfApproval(r)
		}
	}
	if h.s.Questions != nil {
		if r := find(h.s.Questions.Pending()); r != nil {
			return askOfQuestion(r)
		}
	}
	return nil
}

func askOfApproval(r *jsonx.Object) *lead.Ask {
	str := func(o *jsonx.Object, k string) string {
		if o == nil {
			return ""
		}
		v, _ := o.Val(k).(string)
		return strings.TrimSpace(v)
	}
	md, _ := jsonx.AsObject(r.Val("metadata"))
	a := &lead.Ask{ID: str(r, "requestId"), Source: "approval", Title: str(r, "title"), Code: str(r, "message")}
	// A command with its analysis says why apart from what.
	if cmd := str(md, "command"); cmd != "" && str(r, "source") == "bash" {
		a.Code = cmd
		if str(md, "basis") == "model" {
			a.Detail = str(md, "description")
		}
	}
	a.Danger = str(r, "type") == "danger" || str(md, "riskLevel") == "high"
	label := func(k, def string) string {
		if s := str(r, k); s != "" {
			return s
		}
		return def
	}
	a.Questions = []lead.AskQuestion{{Options: []lead.AskOption{
		{Label: label("confirmLabel", "Allow"), Kind: "allow_once"},
		{Label: "Allow in This Chat", Kind: "allow_always"},
		{Label: label("cancelLabel", "Deny"), Kind: "deny"},
	}}}
	return a
}

func askOfQuestion(r *jsonx.Object) *lead.Ask {
	id, _ := r.Val("requestId").(string)
	a := &lead.Ask{ID: id, Source: "question"}
	list, _ := r.Val("questions").([]any)
	for _, v := range list {
		x, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		q := lead.AskQuestion{Multi: x.Val("multiSelect") == true, Custom: x.Val("allowCustomAnswer") == true, Secret: x.Val("isSecret") == true}
		q.Header, _ = x.Val("header").(string)
		q.Question, _ = x.Val("question").(string)
		opts, _ := x.Val("options").([]any)
		for _, w := range opts {
			if y, ok := jsonx.AsObject(w); ok {
				var o lead.AskOption
				o.Label, _ = y.Val("label").(string)
				o.Description, _ = y.Val("description").(string)
				q.Options = append(q.Options, o)
			}
		}
		a.Questions = append(a.Questions, q)
	}
	if len(a.Questions) == 0 {
		return nil
	}
	return a
}

// questionResponse is the card's response: the chosen labels, and words of
// the user's own.
func questionResponse(a *lead.Ask, answers []lead.AskAnswer) *jsonx.Object {
	out := make([]any, len(answers))
	for i, an := range answers {
		sel := make([]any, len(an.Selected))
		for j, n := range an.Selected {
			sel[j] = a.Questions[i].Options[n-1].Label
		}
		o := jsonx.NewObject()
		o.Set("selected", sel)
		if an.Text != "" {
			o.Set("custom", an.Text)
		}
		out[i] = o
	}
	r := jsonx.NewObject()
	r.Set("action", "accept")
	r.Set("answers", out)
	return r
}
