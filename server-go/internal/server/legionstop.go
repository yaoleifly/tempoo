package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
)

// How the user's stop of an operation (legion.Stop) reaches the
// conversations in it.

// stopLooks: how long after an Esc a terminal agent is looked at. The first
// Esc may go to something else on its screen (an open menu, vim's insert
// mode, OpenCode's "esc again"), so one still at work gets another. Never
// one at rest: a second Esc there opens Claude Code's rewind menu. As the
// apps' Stop button (desktop-native internal/herdr/resend.go).
var stopLooks = []time.Duration{2500 * time.Millisecond, 2500 * time.Millisecond}

// stopTurn ends the turn a conversation is in.
func (h *legionHost) stopTurn(ctx context.Context, ref string) error {
	p := lead.ParseRef(ref)
	if p == nil {
		return errors.New("not a conversation: " + ref)
	}
	if p.Kind == "alma" {
		if h.s.Threads != nil {
			h.s.Threads.Stop(p.ThreadID)
		}
		h.s.limitResumeDrop(p.ThreadID)
		return nil
	}
	return escTurn(ctx, stopLooks, func() error {
		_, err := h.paneCall(ctx, p, "pane.send_keys", "keys", []any{"esc"})
		return err
	}, func() bool {
		out, err := h.paneCall(ctx, p, "pane.get", "", nil)
		if err != nil {
			return false
		}
		res, _ := jsonx.AsObject(out.Val("result"))
		if res == nil {
			return false
		}
		pane, _ := jsonx.AsObject(res.Val("pane"))
		return pane != nil && pane.Val("agent_status") == "working"
	})
}

// escTurn presses Esc, and again while the agent still works.
func escTurn(ctx context.Context, looks []time.Duration, esc func() error, working func() bool) error {
	if err := esc(); err != nil {
		return err
	}
	for _, d := range looks {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
		if !working() {
			return nil
		}
		if err := esc(); err != nil {
			return err
		}
	}
	return nil
}

// paneCall is one herdr call about a pane, where the pane is.
func (h *legionHost) paneCall(ctx context.Context, p *lead.Ref, method, key string, v any) (*jsonx.Object, error) {
	params := jsonx.NewObject()
	params.Set("pane_id", p.Pane)
	if key != "" {
		params.Set(key, v)
	}
	body := jsonx.NewObject()
	body.Set("method", method)
	body.Set("params", params)
	return h.lh.herdrCall(ctx, p, http.MethodPost, "rpc", body)
}
