package herdr

// G145: boardHerdrHost() (index.ts) where herdr runs on Go. Node's boards,
// swarms and leads (electron/board, swarm, lead) start tasks in herdr
// chats, close their tabs and read their replies through this host; with
// no herdr service in Node it was null and none of them worked. Node asks
// Go for each call (BoardOp, behind the bridge secret) and hears the hub
// on Go's /ws/herdr.

import (
	"context"
	"errors"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// BoardOp answers one of the host's calls: {op, ...} to {value} or
// {error: {rpc, code, message}}, a HerdrRpcError when rpc.
func (s *Service) BoardOp(ctx context.Context, b *jsonx.Object) *jsonx.Object {
	r := s.Runtime
	if r == nil {
		return boardFailed(errHubGone)
	}
	pane, _ := b.Val("pane").(string)
	switch b.Val("op") {
	case "ensureOnline":
		return boardValue(r.EnsureOnline())
	case "start":
		body, ok := jsonx.AsObject(b.Val("body"))
		if !ok {
			body = jsonx.NewObject()
		}
		var followTask *string
		if t, ok := b.Val("followTask").(string); ok {
			followTask = &t
		}
		h := &hubSession{s: s, ctx: context.WithoutCancel(ctx)}
		out, _, err := s.startTask(h, body, followTask)
		if err != nil {
			return boardFailed(err)
		}
		return boardValue(out.Val("result"))
	case "call":
		method, _ := b.Val("method").(string)
		params, _ := jsonx.AsObject(b.Val("params"))
		timeout := 10_000
		if t, ok := b.Val("timeoutMs").(float64); ok && t > 0 {
			timeout = int(t)
		}
		h := &hubSession{s: s, ctx: context.WithoutCancel(ctx)}
		v, _, err := h.call(method, params, timeout)
		if err != nil {
			return boardFailed(err)
		}
		return boardValue(v)
	case "lastReply":
		if t, ok := r.LastReplyOf(pane); ok {
			return boardValue(t)
		}
		return boardValue(nil)
	case "messages":
		limit, _ := b.Val("limit").(float64)
		if m := r.MessagesOf(pane, int(limit)); m != nil {
			return boardValue(m)
		}
		return boardValue(nil)
	case "sessionFile":
		r.Transcripts.Prepare(pane)
		if f := r.Transcripts.For(pane); f.Code == "" {
			return boardValue(f.Path)
		}
		return boardValue(nil)
	case "interrupt":
		h := &hubSession{s: s, ctx: context.WithoutCancel(ctx)}
		_, _, err := h.call("pane.send_keys", paneParams(pane, "keys", keysOf("escape")), 5_000)
		if err != nil {
			return boardFailed(err)
		}
		return boardValue(true)
	case "progress":
		return boardValue(r.LatestToolProgress(pane))
	case "accounts":
		if r.Accounts == nil {
			return boardValue([]any{})
		}
		agentFilter, _ := b.Val("agent").(string)
		out := []any{}
		for _, a := range r.Accounts.List() {
			if agentFilter != "" && a.Agent != agentFilter {
				continue
			}
			out = append(out, obj("id", a.ID, "name", a.Name, "agent", a.Agent, "dir", a.Dir))
		}
		return boardValue(out)
	}
	return boardFailed(rpcErr("bad_request", "unknown op"))
}

func boardValue(v any) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("value", v)
	return o
}

// boardFailed is what the host's call throws: a HerdrRpcError (rpc) or an
// Error with the message.
func boardFailed(err error) *jsonx.Object {
	e := jsonx.NewObject()
	var he *hubError
	switch {
	case errors.Is(err, errHubDefer), errors.Is(err, errHubGone), errors.Is(err, httpx.ErrDefer):
		e.Set("rpc", true)
		e.Set("code", "herdr_unavailable")
		e.Set("message", "Alma's server could not reach herdr")
	case errors.Is(err, errHubSlow):
		e.Set("rpc", true)
		e.Set("code", "herdr_unverified")
		e.Set("message", "Alma couldn't check on herdr in time")
	case errors.As(err, &he):
		e.Set("rpc", he.rpc)
		e.Set("code", he.code)
		e.Set("message", he.message)
	default:
		e.Set("rpc", false)
		e.Set("code", nil)
		e.Set("message", err.Error())
	}
	o := jsonx.NewObject()
	o.Set("error", e)
	return o
}

// LastReplyOf is the service's lastReplyOf: the chat's final words in its
// latest turn (its last 60 items); ok is false for none.
func (r *Runtime) LastReplyOf(paneID string) (string, bool) {
	items, ok := r.paneItems(paneID, 60)
	if !ok {
		return "", false
	}
	return LastReply(items)
}

// MessagesOf is messagesOf: the chat's latest user and assistant lines,
// oldest first ({role, text}), nil for none to read.
func (r *Runtime) MessagesOf(paneID string, limit int) []any {
	items, ok := r.paneItems(paneID, min(limit*4, 400))
	if !ok {
		return nil
	}
	out := []any{}
	for _, it := range items {
		kind := itemKind(it)
		text, _ := ccGet(it, "text").(string)
		if (kind == "user" || kind == "assistant") && jsonx.TrimJS(text) != "" {
			out = append(out, obj("role", kind, "text", text))
		}
	}
	// .slice(-limit)
	switch {
	case limit > 0 && len(out) > limit:
		out = out[len(out)-limit:]
	case limit < 0:
		out = out[min(-limit, len(out)):]
	}
	return out
}

// LatestToolProgress returns the most recent tool invocation in paneID's
// transcript ({tool, target, step}) for live progress display on Board cards (#252).
func (r *Runtime) LatestToolProgress(paneID string) *jsonx.Object {
	items, ok := r.paneItems(paneID, 40)
	if !ok || len(items) == 0 {
		return nil
	}
	step := 0
	var lastTool, lastTarget string
	for _, it := range items {
		k := itemKind(it)
		if k == "user" {
			step = 0
			lastTool, lastTarget = "", ""
			continue
		}
		if k == "tool" || k == "tool_use" || k == "tool_call" {
			step++
			if n, _ := ccGet(it, "toolName").(string); n != "" {
				lastTool = n
			} else if n, _ := ccGet(it, "name").(string); n != "" {
				lastTool = n
			} else if n, _ := ccGet(it, "tool").(string); n != "" {
				lastTool = n
			}
			if tgt, _ := ccGet(it, "summary").(string); tgt != "" {
				lastTarget = tgt
			} else if tgt, _ := ccGet(it, "target").(string); tgt != "" {
				lastTarget = tgt
			} else if tgt, _ := ccGet(it, "title").(string); tgt != "" {
				lastTarget = tgt
			}
		}
	}
	if lastTool == "" {
		return nil
	}
	o := jsonx.NewObject()
	o.Set("tool", lastTool)
	if lastTarget != "" {
		o.Set("target", lastTarget)
	}
	o.Set("step", step)
	return o
}

// paneItems is transcript.readBefore(-1, want).items as JS values; ok is
// false for a chat without a transcript, or one that fails to read.
func (r *Runtime) paneItems(paneID string, want int) ([]any, bool) {
	r.Transcripts.Prepare(paneID)
	t := r.Transcripts.For(paneID).Reader(r.Images)
	if t == nil {
		return nil, false
	}
	page, err := t.ReadBefore(-1, max(want, 0))
	if err != nil {
		return nil, false
	}
	items := make([]any, len(page.Items))
	for i, it := range page.Items {
		items[i] = it.JS()
	}
	return items, true
}
