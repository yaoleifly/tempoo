package userquestion

import (
	"context"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// NodeBridgePath is Node's way into the dispatcher (user-question.ts in Go
// mode).
const NodeBridgePath = "/__alma_go/user-questions-node"

// keepAlive is how often a waiting request writes a space: undici drops a
// response body that stays silent for 300 s.
var keepAlive = 25 * time.Second

// ServeNode answers {op, ...}:
//
//	request {input}         requestUserQuestion; the answer {value: result}
//	                        follows spaces written while it waits, and the
//	                        request going away cancels the question
//	cancel-thread {threadId} cancelPendingQuestionsForThread
func (d *Dispatcher) ServeNode(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	var o *jsonx.Object
	if err == nil {
		var v any
		if v, err = jsonx.Parse(raw); err == nil {
			o, _ = jsonx.AsObject(v)
		}
	}
	if o == nil {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "bad body"})
		return
	}
	switch o.Val("op") {
	case "request":
		in, ok := jsonx.AsObject(o.Val("input"))
		if !ok {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "input is required"})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		rc := http.NewResponseController(w)
		_ = rc.Flush()
		done := make(chan Result, 1)
		go func() { done <- d.Request(r.Context(), InputFrom(in)) }()
		tick := time.NewTicker(keepAlive)
		defer tick.Stop()
		for {
			select {
			case res := <-done:
				out := jsonx.NewObject()
				out.Set("value", res.JSON())
				_, _ = w.Write(jsonx.Marshal(out))
				return
			case <-tick.C:
				_, _ = w.Write([]byte(" "))
				_ = rc.Flush()
			}
		}
	case "cancel-thread":
		if tid, ok := o.Val("threadId").(string); ok {
			d.CancelThread(tid)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"value": true})
	default:
		httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "unknown op"})
	}
}

// ServeWS is the /ws/handoff/user-questions subscription: every show and
// resolved event, as text frames; what the client sends is ignored.
func (d *Dispatcher) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	d.Stream(r.Context(), conn)
}

// Stream subscribes conn until it closes. A client that falls 256 events
// behind is closed. What is already pending goes out first, as on
// /ws/handoff/tool-approvals: a client that missed a show while its link
// was down sees the card again on reconnect, without a separate GET.
func (d *Dispatcher) Stream(ctx context.Context, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := make(chan []byte, 256)
	snapshot, unsub := d.SubscribeWithSnapshot(func(b []byte) {
		select {
		case q <- b:
		default:
			cancel()
		}
	})
	defer unsub()
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()
	for _, b := range snapshot {
		if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
			_ = conn.CloseNow()
			return
		}
	}
	for {
		select {
		case <-ctx.Done():
			_ = conn.CloseNow()
			return
		case b := <-q:
			if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
				_ = conn.CloseNow()
				return
			}
		}
	}
}

// ValidAnswers is the endpoint's answers check: each an object whose
// selected is an array of strings and whose custom, if present, a string.
func ValidAnswers(list []any) bool {
	for _, a := range list {
		o, ok := jsonx.AsObject(a)
		if !ok {
			return false
		}
		sel, ok := o.Val("selected").([]any)
		if !ok {
			return false
		}
		for _, l := range sel {
			if _, ok := l.(string); !ok {
				return false
			}
		}
		if c, has := o.Get("custom"); has {
			if _, ok := c.(string); !ok {
				return false
			}
		}
	}
	return true
}

func errText(msg string) string {
	o := jsonx.NewObject()
	o.Set("error", msg)
	return jsonx.MarshalString(o)
}

// OKText is Response.json({ok}).
func OKText(ok bool) string {
	o := jsonx.NewObject()
	o.Set("ok", ok)
	return jsonx.MarshalString(o)
}

// PendingText is Response.json(getPendingUserQuestions()).
func (d *Dispatcher) PendingText() string { return jsonx.MarshalString(d.Pending()) }

// HandleRaw is handleHandoffQuestionRequest for the relay tunnel's
// in-process path: body nil is no body.
func (d *Dispatcher) HandleRaw(method string, body []byte) (int, string) {
	if method == http.MethodGet {
		return 200, d.PendingText()
	}
	if method != http.MethodPost {
		return 405, errText("Method not allowed")
	}
	if body == nil || len(body) > 65_536 {
		return 400, errText("Invalid question response")
	}
	if !utf8.Valid(body) {
		body = []byte(jsonx.DecodeUTF8(body))
	}
	v, err := jsonx.Parse(body)
	if err != nil {
		return 400, errText("Invalid JSON")
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return 400, errText("Invalid question response")
	}
	id, ok := o.Val("requestId").(string)
	resp, ok2 := jsonx.AsObject(o.Val("response"))
	if !ok || !ok2 {
		return 400, errText("Invalid question response")
	}
	action := resp.Val("action")
	if action != "accept" && action != "decline" && action != "cancel" {
		return 400, errText("Invalid question action")
	}
	answers, has := resp.Get("answers")
	list, isList := answers.([]any)
	if action == "accept" && !isList {
		return 400, errText("Answers required")
	}
	if has && (!isList || !ValidAnswers(list)) {
		return 400, errText("Invalid answers")
	}
	clean := jsonx.NewObject()
	clean.Set("action", action)
	if has {
		clean.Set("answers", answers)
	}
	ok = d.Respond(id, clean)
	if ok {
		return 200, OKText(true)
	}
	return 409, OKText(false)
}
