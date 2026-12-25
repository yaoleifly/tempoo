package turns

// TaskOutput (electron/tools/taskOutput.ts) on the Go server's copy of
// taskManager's records (internal/tasks, pushed by go-tasks-mirror.ts).
// A task the copy does not hold yet (a push still on its way), or a record
// Go cannot reproduce exactly, goes to Node.

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/tasks"
)

// loneSurrogate: JSON.stringify escapes only lone surrogates, which Go's
// decoder would turn into U+FFFD.
var loneSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

func taskRecord(m *tasks.Mirror, id string) (*jsjson.Object, bool) {
	text, found := m.Get(id)
	if !found || loneSurrogate.MatchString(text) {
		return nil, false
	}
	v, err := jsjson.DecodeString(text)
	if err != nil {
		return nil, false
	}
	o, ok := v.(*jsjson.Object)
	return o, ok
}

// taskOutputSteered is a waiting TaskOutput's output when the user's new
// message ended the wait (taskOutput.ts TASK_OUTPUT_STEERED_MESSAGE).
const taskOutputSteered = "The user sent a new message while you were waiting for this task, so the wait ended early. The task is still running, and the conversation resumes automatically with its result when it finishes. Read the user's new message and respond to it now; call TaskOutput again later if you still need the result."

// taskOutputRun is TaskOutput. steered, when set, reads whether a steer is
// queued for the turn's thread: a blocking wait ends at once when one is,
// as a foreground Task is promoted (task_run.go), or the user's message
// sat behind the whole wait, the chat only "thinking" (X: @qsx08148863).
func taskOutputRun(ctx context.Context, m *tasks.Mirror, bb BashBridge, in *jsjson.Object, steered func() bool) (any, error) {
	id := in.GetString("task_id")
	task, ok := taskRecord(m, id)
	if !ok {
		// Not in the copy (Node answers not_found, its records may be newer)
		// or not reproducible here.
		return nil, errNativeFallback
	}
	cut := false
	block, _ := in.Get("block")
	if block == true {
		status, _ := task.Get("status")
		if status == "running" || m.Running(id) {
			timeout, _ := in.Get("timeout")
			ms, _ := timeout.(float64)
			cut = waitUnlessSteered(ctx, steered, func(c context.Context) {
				m.WaitAgent(c, id, time.Duration(ms*float64(time.Millisecond)))
			})
			if t, ok := taskRecord(m, id); ok {
				task = t
			} else {
				return nil, errNativeFallback
			}
		}
	}
	status, hasStatus := task.Get("status")
	if status == "completed" || status == "failed" {
		bashNotify(bb, nodebridge.TurnBashRequest{Op: "consumed", ID: id})
	}
	out := jsjson.NewObject()
	out.Set("task_id", id)
	if hasStatus {
		out.Set("status", status)
	}
	setTimes := func() {
		// undefined is left out, as JSON.stringify does.
		for _, k := range []string{"createdAt", "updatedAt"} {
			if v, ok := task.Get(k); ok {
				out.Set(k, v)
			}
		}
	}
	// An ended run's result only: a resumed task running again has none yet
	// (Discord: SongRenShuo).
	if res, _ := task.Get("result"); jsTruthy(res) && (status == "completed" || status == "failed") {
		r, _ := res.(*jsjson.Object)
		var result, errv any
		if r != nil {
			result, _ = r.Get("result")
			errv, _ = r.Get("error")
		}
		if !jsTruthy(result) {
			result = nil
		}
		if !jsTruthy(errv) {
			errv = nil
		}
		out.Set("output", result)
		out.Set("error", errv)
		setTimes()
		return out, nil
	}
	var output any
	if status == "running" {
		output = "Task is still running..."
		if cut {
			output = taskOutputSteered
		}
	}
	out.Set("output", output)
	out.Set("error", nil)
	setTimes()
	return out, nil
}

// waitUnlessSteered runs wait, cancelling its context when steered starts
// reporting a queued steer; whether a steer ended it.
func waitUnlessSteered(ctx context.Context, steered func() bool, wait func(context.Context)) bool {
	if steered == nil {
		wait(ctx)
		return false
	}
	if steered() {
		return true
	}
	c, cancel := context.WithCancel(ctx)
	defer cancel()
	var cut atomic.Bool
	go func() {
		tick := time.NewTicker(taskSteerPoll)
		defer tick.Stop()
		for {
			select {
			case <-c.Done():
				return
			case <-tick.C:
				if steered() {
					cut.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	wait(c)
	cancel()
	return cut.Load() && ctx.Err() == nil
}
