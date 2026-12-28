package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/startup"
)

// acpHooks is the ACP host's Hooks (G279): while Node is idle, the asks an
// agent makes of the server whose state Go holds are answered here, so a
// running agent no longer wakes Node to store a tool part's state
// (message-content), the context window it reported (reported-window) or
// the effort levels it advertised (effort-levels). Every other ask, and
// all of them while Node runs (it holds these in memory), are Node's.
// Kill switch: ALMA_NODE_ACP_HOOKS=1.
type acpHooks struct{ s *Server }

func (h acpHooks) ACPHook(ctx context.Context, op string, body any, out any) error {
	if h.s.nodeIdle() && os.Getenv("ALMA_NODE_ACP_HOOKS") != "1" {
		if done, err := h.s.acpHookInGo(ctx, op, body); done {
			return err
		}
	}
	return h.s.Bridge.ACPHook(ctx, op, body, out)
}

// acpHookInGo answers op as goAcpHook does; done=false leaves it to Node.
func (s *Server) acpHookInGo(ctx context.Context, op string, body any) (bool, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return false, nil
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return false, nil
	}
	b, ok := jsonx.AsObject(v)
	if !ok {
		return false, nil
	}
	switch op {
	case "message-content":
		id, _ := b.Val("messageId").(string)
		msg, ok := jsonx.AsObject(b.Val("message"))
		if id == "" || !ok || s.acpRow == nil || s.Threads == nil || s.DB() == nil {
			return false, nil
		}
		written, err := startup.UpdateMessageContent(ctx, s.DB(), id, msg, time.Now())
		if !written || err != nil {
			return written, err
		}
		row := s.acpRow(ctx, id)
		if row == nil {
			log.Printf("[ACP] gap: message_updated of %s is not one Go broadcasts", id)
			return true, nil
		}
		return true, s.Threads.Broadcast(ctx, "message_updated", row, nil)
	case "reported-window":
		key, _ := b.Val("key").(string)
		w, isNum := b.Val("window").(float64)
		if s.cfg.DataDir == "" {
			return false, nil
		}
		if isNum {
			return true, acpsession.RecordReportedWindowFile(s.cfg.DataDir, key, w, time.Now())
		}
		return true, nil
	case "effort-levels":
		if s.Providers == nil {
			return false, nil
		}
		pid, ok1 := b.Val("providerId").(string)
		mid, ok2 := b.Val("modelId").(string)
		list, ok3 := b.Val("levels").([]any)
		if !ok1 || !ok2 || !ok3 {
			return true, nil
		}
		levels := []string{}
		for _, x := range list {
			if t, ok := x.(string); ok {
				levels = append(levels, t)
			}
		}
		var fast *bool
		if f, ok := b.Val("fast").(bool); ok {
			fast = &f
		}
		return s.Providers.RecordACPEffortLevels(ctx, pid, mid, levels, fast, b.Val("ultrafast") == true), nil
	}
	return false, nil
}
