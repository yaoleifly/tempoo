package toolapproval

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

// NodeBridgePath is Node's way into the dispatcher (tool-approval.ts in Go
// mode).
const NodeBridgePath = "/__alma_go/tool-approvals-node"

// keepAlive is how often a waiting request writes a space: undici drops a
// response body that stays silent for 300 s.
var keepAlive = 25 * time.Second

// ServeNode answers {op: "request", input, aborted?}: requestToolApproval,
// {op: "peek", input}: approvalWithoutAsking, {value: decision|null}
// at once, never a card, and {op: "waiting", threadId}: {value: bool}.
// The answer {value: decision} follows spaces written while it waits, and
// the request going away is the abortSignal firing. aborted: the signal had
// fired before Node asked (the skips still run first, as in Node).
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
	op := o.Val("op")
	if op == "waiting" {
		// {op: "waiting", threadId}: whether a card of the thread waits now
		// (threadWaitsOnUser, for the Go turn bridge's idle timer).
		tid, _ := o.Val("threadId").(string)
		waiting, _ := d.WaitState(tid)
		if !waiting && d.OtherWaits != nil {
			waiting = d.OtherWaits(tid)
		}
		out := jsonx.NewObject()
		out.Set("value", waiting)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(jsonx.Marshal(out))
		return
	}
	if op != "request" && op != "peek" {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "unknown op"})
		return
	}
	in, ok := jsonx.AsObject(o.Val("input"))
	if !ok {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "input is required"})
		return
	}
	input := InputFrom(in)
	if op == "peek" {
		out := jsonx.NewObject()
		if dec, ok := d.Decide(input); ok {
			out.Set("value", dec.JSON())
		} else {
			out.Set("value", nil)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(jsonx.Marshal(out))
		return
	}
	input.Aborted = o.Val("aborted") == true
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	done := make(chan Decision, 1)
	go func() { done <- d.Request(r.Context(), input) }()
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
}

// ServeWS is the /ws/handoff/tool-approvals subscription: every show and
// resolved event, as text frames; what the client sends is ignored.
func (d *Dispatcher) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	d.Stream(r.Context(), conn)
}

// Stream subscribes conn until it closes. A client that falls 256 events
// behind is closed. What is already pending goes out first: a client that
// missed a show while its link was down (a phone's LAN direct reset) sees
// the card as soon as it reconnects, without depending on a separate GET
// that can fail on the same link.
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

// PendingText is Response.json(getPendingToolApprovals()).
func (d *Dispatcher) PendingText() string { return jsonx.MarshalString(d.Pending()) }

// Actions are the answers an approval takes.
var Actions = map[string]bool{"allow_once": true, "allow_always": true, "deny": true, "deny_with_reason": true}

// HandleRaw is handleHandoffApprovalRequest for the relay tunnel's
// in-process path: body nil is no body.
func (d *Dispatcher) HandleRaw(method string, body []byte) (int, string) {
	if method == http.MethodGet {
		return 200, d.PendingText()
	}
	if method != http.MethodPost {
		return 405, errText("Method not allowed")
	}
	if body == nil || len(body) > 16_384 {
		return 400, errText("Invalid approval response")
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
		return 400, errText("Invalid approval response")
	}
	id, ok := o.Val("requestId").(string)
	resp, ok2 := jsonx.AsObject(o.Val("response"))
	if !ok || !ok2 {
		return 400, errText("Invalid approval response")
	}
	action, _ := resp.Val("action").(string)
	reason, hasReason := resp.Get("reason")
	_, reasonOK := reason.(string)
	if !Actions[action] || (hasReason && !reasonOK) {
		return 400, errText("Invalid approval action")
	}
	clean := jsonx.NewObject()
	clean.Set("action", action)
	if hasReason {
		clean.Set("reason", reason)
	}
	if d.Respond(id, clean) {
		return 200, OKText(true)
	}
	return 409, OKText(false)
}
