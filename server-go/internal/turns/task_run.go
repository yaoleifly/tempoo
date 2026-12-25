package turns

// The Task tool's subagent run, driven by Go (agentExecutor.ts executeAgent
// for the built-in lanes): the record's status and result, the crew run's
// rows, the tool-progress log lines and the result and error texts are
// Go's; the loop is runSubagent's, in this process. Node keeps what lives in
// its contexts — the tools, the model's options, the progress events on the
// parent's tool part, tracing, usage, the plugin hook — reached through
// /__alma_go/turn/task-run in the async context run-setup left
// (go-task-bridge.ts), so a background run goes on after the turn ends.
//
// The run goes to Node's executeAgent ("run") for a coder without a model
// (the Claude Code / ACP lanes), a type without a built-in tool set, and
// whatever run-setup cannot hand over: a plugin provider, a model Go cannot
// build, one without function calling, a provider tool
// (ALMA_NODE_TASK_RUN=1: always).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/agentcrew"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/tasks"
)

// TaskRunBridge is the Node side of a run Go drives (*nodebridge.Client).
type TaskRunBridge interface {
	TurnTaskRun(ctx context.Context, req nodebridge.TurnTaskRunRequest) (json.RawMessage, error)
}

const taskNoModelError = "No model available. Agent execution requires an active model context."

// taskRunType: SUBAGENT_TOOL_SETS' lanes executeAgent runs with its own
// loop. A coder without a model follows Settings' coding agent: run-setup
// answers the built-in one's request (the fallback warning a note) and a
// fallback for Claude Code or an ACP provider, which stay Node's.
func taskRunType(rec *jsjson.Object) bool {
	switch rec.GetString("subagentType") {
	case "general-purpose", "statusline-setup", "Explore", "Plan", "alma-guide", "alma-operator", "coder":
		return true
	}
	return false
}

func (t *turn) taskRunsInGo(rec *jsjson.Object) (TaskRunBridge, bool) {
	nt := t.p.NativeTools
	if nt == nil || nt.Task == nil || !nt.Task.Run || t.r.DB == nil || !taskRunType(rec) {
		return nil, false
	}
	if t.nodeLess() {
		return localTaskSide{t}, true // G32e: Node's side of the run, in Go
	}
	rb, ok := t.r.Bridge.(TaskRunBridge)
	return rb, ok
}

// runTask runs the task's subagent: handled false hands it to Node's "run"
// (nothing was written).
func (t *turn) runTask(ctx context.Context, tb TaskBridge, rb TaskRunBridge, taskID string, fields []nodebridge.TurnTaskField, background bool, toolCallID string) (*nodebridge.TurnTaskResponse, bool, error) {
	return t.runTaskRec(ctx, tb, rb, taskID, fields, background, toolCallID, nil)
}

// runTaskRec is runTask with the task record, from which Go builds the
// run's request itself when the turn carries run-setup's per-turn half
// (task_setup.go); without it, or when Go cannot, run-setup answers.
func (t *turn) runTaskRec(ctx context.Context, tb TaskBridge, rb TaskRunBridge, taskID string, fields []nodebridge.TurnTaskField, background bool, toolCallID string, rec *jsjson.Object) (*nodebridge.TurnTaskResponse, bool, error) {
	return t.runTaskPre(ctx, tb, rb, taskID, fields, background, toolCallID, rec, nil)
}

// runTaskPre is runTaskRec with the setup built before the record was
// written (a Node-less turn's, nodeLessTaskSetup); its fields are set here.
func (t *turn) runTaskPre(ctx context.Context, tb TaskBridge, rb TaskRunBridge, taskID string, fields []nodebridge.TurnTaskField, background bool, toolCallID string, rec *jsjson.Object, pre *taskSetupPre) (*nodebridge.TurnTaskResponse, bool, error) {
	if ctx.Err() != nil && rec != nil {
		return &nodebridge.TurnTaskResponse{Aborted: true, Error: "Generation stopped"}, true, nil
	}
	t.awaitFirstRow(ctx)
	var setup *nodebridge.TurnTaskResponse
	var setupEv *jsjson.Object
	if pre != nil {
		setup, setupEv = pre.setup, pre.ev
		setupEv.Set("fields", taskSetupFields(fields))
	} else {
		setup, setupEv = t.localTaskSetup(ctx, rec, taskID, toolCallID, fields)
	}
	var run *taskRun
	base := context.WithoutCancel(ctx)
	if setup != nil {
		run = &taskRun{r: t.r, rb: rb, base: base, taskID: taskID, turnID: t.p.TurnID, background: background, parent: t, push: t.taskEventPusher(true)}
		run.isBg.Store(background)
		raw, err := jsjson.Marshal(setupEv)
		if err != nil || !run.pushEvent(raw) {
			setup, run = nil, nil // the push is off: run-setup answers
		}
	}
	if setup == nil {
		var err error
		setup, err = tb.TurnTask(ctx, nodebridge.TurnTaskRequest{Op: "run-setup", TurnID: t.p.TurnID, ToolCallID: toolCallID, TaskID: taskID, Fields: fields, Background: background})
		if err != nil {
			log.Printf("[turns] task run-setup: %v (Node runs the subagent)", err)
			return nil, false, nil
		}
	}
	if setup.Aborted {
		return setup, true, nil
	}
	if setup.Fallback || setup.Error != "" {
		if setup.Error != "" {
			log.Printf("[turns] task run-setup: %s (Node runs the subagent)", setup.Error)
		}
		return nil, false, nil
	}
	if run == nil {
		run = &taskRun{r: t.r, rb: rb, base: base, taskID: taskID, turnID: t.p.TurnID, background: background, parent: t, push: t.taskEventPusher(setup.EventPush)}
		run.isBg.Store(background)
	}
	run.bashPush = run.push != nil && setup.BashStreamPush
	if run.push != nil && setup.RecordPush && t.r.Tasks != nil {
		run.tasks = t.r.Tasks
	}
	if setup.NoModel {
		// executeAgentWithCurrentModel's check: the result, no run.
		rec, err := run.result(jsjson.Obj("success", false, "result", "", "error", taskNoModelError, "completedAt", taskNow()))
		if err != nil {
			return nil, true, err
		}
		if background {
			return &nodebridge.TurnTaskResponse{CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt}, true, nil
		}
		return &nodebridge.TurnTaskResponse{ErrorText: taskJSON(taskNoModelError), Status: rec.Status, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt}, true, nil
	}
	var in SubagentRequest
	if err := json.Unmarshal(setup.Request, &in); err != nil || in.RunID != taskID {
		log.Printf("[turns] task run-setup: bad request (%v); Node runs the subagent", err)
		return nil, false, nil
	}
	if _, err := t.r.subagentModel(&in); err != nil {
		log.Printf("[subagent %s] runs in Node: %v", taskID, err)
		return nil, false, nil
	}

	// updateTaskStatus(running), then the run.
	if err := agentcrew.UpdateRunByTask(base, t.r.DB(), taskID, "running", nil); err != nil {
		log.Printf("[AgentCrew] Failed to sync task status: %v", err)
	}
	goFinish := run.takeFinish(setup.GoFinish)
	startedAt := taskNow()
	started, err := run.record(nodebridge.TurnTaskRunRequest{Base: fields, Fields: taskFields("status", "running", "startedAt", startedAt, "lastActivityAt", startedAt, "updatedAt", startedAt), Start: true, Background: background, GoFinish: goFinish})
	if err != nil {
		return nil, true, err
	}
	run.startTrace(&in)
	runCtx, cancel := context.WithCancel(base)
	t.r.taskRuns.Store(taskID, cancel)
	if background {
		go func() {
			defer cancel()
			defer t.r.taskRuns.Delete(taskID)
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[subagent %s] recovered panic in background run: %v\n%s", taskID, rec, debug.Stack())
				}
			}()
			if _, err := run.run(runCtx, cancel, &in); err != nil {
				log.Printf("[subagent %s] background run: %v", taskID, err)
			}
		}()
		return &nodebridge.TurnTaskResponse{Started: true, CreatedAt: started.CreatedAt, UpdatedAt: started.UpdatedAt}, true, nil
	}
	t.registerFGTask(taskID, run)
	defer t.unregisterFGTask(taskID, run)
	stopTurn := func() bool { return true }
	if t.ctx != nil {
		// Only a real user stop / turn abort (t.abort()) cancels a foreground
		// run here; a stream inactivity timeout detaches and promotes it to
		// background instead so the subagent finishes and notifies the thread.
		stopTurn = context.AfterFunc(t.ctx, func() {
			if t.isAborted() {
				cancel()
			}
		})
	}
	type ranResult struct {
		out *nodebridge.TurnTaskResponse
		err error
	}
	done := make(chan ranResult, 1)
	go func() {
		var res ranResult
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[subagent %s] recovered panic in foreground run: %v\n%s", taskID, rec, debug.Stack())
				res = ranResult{err: fmt.Errorf("subagent panic: %v", rec)}
			}
			done <- res
		}()
		res.out, res.err = run.run(runCtx, cancel, &in)
	}()
	finish := func(res ranResult) (*nodebridge.TurnTaskResponse, bool, error) {
		stopTurn()
		cancel()
		t.r.taskRuns.Delete(taskID)
		if res.err != nil {
			return nil, true, res.err
		}
		if ctx.Err() != nil {
			return &nodebridge.TurnTaskResponse{Aborted: true}, true, nil
		}
		return res.out, true, nil
	}
	detach := func(st *taskRecordState, timedOut bool) (*nodebridge.TurnTaskResponse, bool, error) {
		stopTurn()
		go func() {
			res := <-done
			cancel()
			t.r.taskRuns.Delete(taskID)
			if res.err != nil {
				log.Printf("[subagent %s] promoted run: %v", taskID, res.err)
			}
		}()
		resp := &nodebridge.TurnTaskResponse{Promoted: true, TimedOut: timedOut}
		if st != nil {
			resp.Status, resp.CreatedAt, resp.UpdatedAt = st.Status, st.CreatedAt, st.UpdatedAt
		}
		return resp, true, nil
	}
	// A steer waits for the turn's next step, and a foreground run holds the
	// step until it ends: the user's message would sit unanswered for the
	// whole run. So a steer moves the run to the background (task.ts's
	// promotion, foregroundTaskPromotion.ts) and the turn answers the user.
	// Likewise, if the parent stream's inactivity watchdog fires while the
	// foreground subagent is still running, promote it to background rather
	// than killing it so TaskOutput can await it and completion notifies the
	// parent thread.
	steered := t.steerPending()
	var tickC <-chan time.Time
	if steered != nil {
		tick := time.NewTicker(taskSteerPoll)
		defer tick.Stop()
		tickC = tick.C
	}
	for {
		select {
		case res := <-done:
			return finish(res)
		case <-ctx.Done():
			if t.wdFired() && !t.isAborted() {
				if st, ok := run.promote(); ok {
					log.Printf("[subagent %s] parent stream timed out: foreground run moved to background", taskID)
					return detach(st, true)
				}
				return finish(<-done)
			}
			cancel()
			return finish(<-done)
		case <-tickC:
			if !steered() {
				continue
			}
			if t.isAborted() {
				// The turn was stopped: the run is being cancelled with it.
				continue
			}
			st, ok := run.promote()
			if !ok {
				// It wrote its result already: the answer is moments away.
				continue
			}
			log.Printf("[subagent %s] a steer arrived: the foreground run moves to the background", taskID)
			return detach(st, false)
		}
	}
}

// taskSteerPoll is how often a foreground run looks for a steer.
var taskSteerPoll = 250 * time.Millisecond

// steerPending reads whether the turn's thread has a steer queued (the
// registry's queue, SteerQueue); nil when the turn cannot tell.
func (t *turn) steerPending() func() bool {
	q := t.r.SteerQueue
	if q == nil || t.p == nil || t.p.ThreadID == "" {
		return nil
	}
	threadID := t.p.ThreadID
	return func() bool { return len(q(threadID)) > 0 }
}

func taskJSON(v any) json.RawMessage {
	b, _ := jsjson.Marshal(v)
	return b
}

// taskFields is a record's changed keys, in order.
func taskFields(kv ...any) []nodebridge.TurnTaskField {
	out := make([]nodebridge.TurnTaskField, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, nodebridge.TurnTaskField{K: kv[i].(string), V: taskJSON(kv[i+1])})
	}
	return out
}

// taskRun is one run's Node side and its log.
type taskRun struct {
	r          *Runner
	rb         TaskRunBridge
	base       context.Context
	taskID     string
	turnID     string
	background bool
	parent     *turn       // parent turn awaiting a foreground run; watchdog reset target
	isBg       atomic.Bool // lock-free view of background/promoted state for noteActivity
	// go-bridge(task-event): the progress events' push (task_event.go).
	push       TaskEventPusher
	bashPush   bool          // G3c: Bash's output stream is pushed too (bashStreamPush)
	tasks      *tasks.Mirror // G3c: the record is written on Go's copy (recordPush)
	unfenced   atomic.Bool
	pushOff    atomic.Bool
	pushLogged sync.Once
	recLogged  sync.Once
	progress   bool

	mu        sync.Mutex
	end       json.RawMessage
	fallback  string
	streamErr *nodebridge.TurnError
	toolCount int
	lastTool  *jsjson.Object
	// fin: go-bridge(task-finish)'s trace and usage (task_finish.go); nil
	// leaves them to Node.
	fin *taskFinish

	// promoteMu orders a promotion (promote) against the run's result: a
	// run that has written its result is not promoted, and a promoted
	// run's result goes out after its runInBackground, so the completion
	// listeners see a background task and resume the thread.
	promoteMu     sync.Mutex
	finished      bool
	promotedState *taskRecordState
}

// noteActivity records live subagent progress for `alma subagent list` and,
// while this run is still foreground, resets the parent turn's inactivity
// watchdog so active subagents do not hit false 600s stream timeouts.
func (r *taskRun) noteActivity() {
	NoteSubagentActivity(r.taskID)
	if !r.isBg.Load() && r.parent != nil {
		r.parent.resetWatchdog()
	}
}

// promote moves a foreground run to the background: its record says
// runInBackground. Idempotent once promoted; false when the run already
// finished in the foreground.
func (r *taskRun) promote() (*taskRecordState, bool) {
	r.promoteMu.Lock()
	defer r.promoteMu.Unlock()
	if r.background {
		return r.promotedState, true
	}
	if r.finished {
		return nil, false
	}
	st, err := r.record(nodebridge.TurnTaskRunRequest{Fields: taskFields("runInBackground", true, "updatedAt", taskNow()), Background: true})
	if err != nil {
		log.Printf("[subagent %s] promote: %v", r.taskID, err)
		return nil, false
	}
	r.background = true
	r.isBg.Store(true)
	r.promotedState = st
	return st, true
}

type taskRecordState struct {
	Status    json.RawMessage `json:"status"`
	CreatedAt json.RawMessage `json:"createdAt"`
	UpdatedAt json.RawMessage `json:"updatedAt"`
}

func (r *taskRun) op(ctx context.Context, req nodebridge.TurnTaskRunRequest) (json.RawMessage, error) {
	req.TaskID, req.TurnID = r.taskID, r.turnID
	if req.Op != "event" {
		r.fenceEvents()
	}
	return r.rb.TurnTaskRun(ctx, req)
}

func (r *taskRun) record(req nodebridge.TurnTaskRunRequest) (*taskRecordState, error) {
	req.Op = "record"
	if st, ok := r.recordInGo(req); ok {
		return st, nil
	}
	raw, err := r.op(r.base, req)
	if err != nil {
		return nil, err
	}
	var out struct {
		taskRecordState
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, errors.New(out.Error)
	}
	return &out.taskRecordState, nil
}

// result is updateTaskResult: the record, the crew run, then the
// completion listeners (Node's, with the record in its map).
func (r *taskRun) result(res *jsjson.Object) (*taskRecordState, error) {
	r.promoteMu.Lock()
	r.finished = true
	background := r.background
	r.promoteMu.Unlock()
	success, _ := res.Get("success")
	status := "failed"
	if success == true {
		status = "completed"
	}
	text := jsToString(jsOr(jsOr(taskField(res, "result"), taskField(res, "error")), ""))
	crewInNode := false
	if r.r.DB != nil {
		if summary, ok := agentcrew.SummarizeMarkdown(text, 280); ok {
			if err := agentcrew.UpdateRunByTask(r.base, r.r.DB(), r.taskID, status, &summary); err != nil {
				log.Printf("[AgentCrew] Failed to sync task result: %v", err)
			}
		} else {
			crewInNode = true
		}
	}
	raw, err := jsjson.Marshal(res)
	if err != nil {
		return nil, err
	}
	doneAt := taskNow()
	if c := res.GetString("completedAt"); c != "" {
		doneAt = c
	}
	return r.record(nodebridge.TurnTaskRunRequest{Fields: taskFields("result", res, "status", status, "lastActivityAt", doneAt, "updatedAt", doneAt), Result: raw, CrewResult: crewInNode, Background: background})
}

// emit takes runSubagent's events: the end and the tool lines are Go's, the
// rest goes to Node in order.
func (r *taskRun) emit(o *jsjson.Object) {
	r.noteActivity()
	r.mu.Lock()
	defer r.mu.Unlock()
	switch o.GetString("type") {
	case "end":
		r.end, _ = jsjson.Marshal(o)
		return
	case "fallback":
		r.fallback = o.GetString("reason")
		return
	case "tool":
		// noteToolCall's log line.
		r.toolCount++
		last := jsjson.Obj("name", o.GetString("name"), "state", o.GetString("state"))
		input, _ := o.Get("input")
		output, _ := o.Get("output")
		if input != nil && !jsjson.IsUndefined(input) {
			last.Set("input", input)
		}
		if output != nil && !jsjson.IsUndefined(output) {
			last.Set("output", output)
		}
		r.lastTool = last
		mark := "✅"
		if o.GetString("state") == "output-error" {
			mark = "❌"
		}
		line := fmt.Sprintf("%s #%d %s %s", mark, r.toolCount, o.GetString("name"), last.GetString("input"))
		if out := last.GetString("output"); out != "" {
			line += "\n→ " + out
		}
		o = jsjson.Obj("type", "tool", "text", line)
	case "step":
		if r.fin != nil {
			// The AI SDK ends a step its stream errored without onStepFinish
			// (Go's step comes before the stream_error): the trace has no row
			// for it.
			step, _ := o.Get("step")
			var head struct {
				FinishReason string `json:"finishReason"`
			}
			if raw, err := jsjson.Marshal(step); err == nil {
				_ = json.Unmarshal(raw, &head)
			}
			if head.FinishReason != "error" {
				r.fin.recordStep(r.base, step)
			}
			return
		}
	case "stream_error":
		if r.fin != nil {
			v, _ := o.Get("error")
			defer r.fin.recordStreamError(r.base, v)
		}
		if r.streamErr == nil {
			if v, ok := o.Get("error"); ok {
				if b, err := jsjson.Marshal(v); err == nil {
					var e nodebridge.TurnError
					if json.Unmarshal(b, &e) == nil {
						if r.progress {
							// With progress, executeAgent reads the stream
							// through readUIMessageStream, whose onError sees
							// first the error chunk's text as a plain Error.
							e = nodebridge.TurnError{Name: "Error", Message: e.Message}
						}
						r.streamErr = &e
					}
				}
			}
		}
	}
	if r.fin != nil && o.GetString("type") == "stream_error" {
		return
	}
	raw, err := jsjson.Marshal(o)
	if err != nil {
		return
	}
	if r.pushEvent(raw) {
		return
	}
	if _, err := r.op(r.base, nodebridge.TurnTaskRunRequest{Op: "event", Event: raw}); err != nil {
		log.Printf("[subagent %s] event: %v", r.taskID, err)
	}
}

func (r *taskRun) call(ctx context.Context, op string, req any) (json.RawMessage, error) {
	r.noteActivity()
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return r.op(ctx, nodebridge.TurnTaskRunRequest{Op: "call", CallOp: op, Req: raw})
}

type taskRunEnd struct {
	Text    *string               `json:"text"`
	Steps   *taskRunSteps         `json:"steps"`
	Error   *nodebridge.TurnError `json:"error"`
	Aborted bool                  `json:"aborted"`
}

type taskRunSteps struct {
	Count        int      `json:"count"`
	ToolNames    []string `json:"toolNames"`
	FinishReason string   `json:"finishReason"`
}

// run is executeAgent from its loop on: the result or the failure, as the
// record, the crew run and the answer.
func (r *taskRun) run(ctx context.Context, cancel context.CancelFunc, in *SubagentRequest) (*nodebridge.TurnTaskResponse, error) {
	r.mu.Lock()
	r.progress = in.Progress
	r.mu.Unlock()
	r.r.runSubagent(ctx, cancel, r, in)
	r.mu.Lock()
	rawEnd, fallback, streamErr := r.end, r.fallback, r.streamErr
	lastTool, toolCount := r.lastTool, r.toolCount
	r.mu.Unlock()
	var end taskRunEnd
	if len(rawEnd) > 0 {
		_ = json.Unmarshal(rawEnd, &end)
	} else {
		msg := "Go bridge subagent: the run ended without a result"
		if fallback != "" {
			msg = fallback
		}
		end.Error = &nodebridge.TurnError{Message: msg, Name: "Error"}
		rawEnd = taskJSON(jsjson.Obj("type", "end", "error", end.Error))
	}
	var res *jsjson.Object
	if end.Error == nil && !end.Aborted {
		text := ""
		if end.Text != nil {
			text = *end.Text
		}
		if text == "" {
			steps := end.Steps
			if steps == nil {
				steps = &taskRunSteps{}
			}
			text = describeEmptySubagentResult(steps.ToolNames, steps.FinishReason, steps.Count)
			log.Printf("[Subagent] produced no final text; returning an explanatory result instead (%d tool calls, reason=%s)", len(steps.ToolNames), steps.FinishReason)
		}
		if r.fin != nil {
			r.fin.finalize(r.base, traceFinal{status: "completed"})
			r.fin.recordUsage(r.base, rawEnd)
		}
		if _, err := r.finishOp(nodebridge.TurnTaskRunRequest{End: rawEnd, Success: true, FinalText: text}); err != nil {
			log.Printf("[subagent %s] finish: %v", r.taskID, err)
		}
		res = jsjson.Obj("success", true, "result", text, "completedAt", taskNow())
	} else {
		// The stream's own error wins over the one the run ended with.
		thrown := end.Error
		if thrown == nil {
			thrown = &nodebridge.TurnError{Name: "AbortError", Message: "This operation was aborted"}
		}
		cause := thrown
		if streamErr != nil {
			cause = streamErr
		}
		message, isAbort, name := describeTaskFailure(cause)
		failure := jsjson.Obj("name", name, "message", message, "isAbort", isAbort, "cause", cause, "thrown", thrown, "toolCallCount", toolCount)
		if lastTool != nil {
			failure.Set("lastToolCall", lastTool)
		}
		var stack string
		req := nodebridge.TurnTaskRunRequest{End: rawEnd, Failure: taskJSON(failure)}
		if r.fin != nil {
			tf := traceFinal{status: "aborted", fallbackSource: "abort"}
			if !isAbort {
				tf = traceFinal{status: "error", fallbackSource: "error", errorName: thrown.Name, errorMessage: message}
				// What executeAgent catches after a stream error with progress
				// is readUIMessageStream's rethrow of its text: a plain Error.
				if tf.errorName == "" || (r.progress && streamErr != nil) {
					tf.errorName = "Error"
				}
			}
			r.fin.finalize(r.base, tf)
			stack = taskFailureStack(cause)
			req.Stack = stack
		}
		if raw, err := r.finishOp(req); err != nil {
			log.Printf("[subagent %s] finish: %v", r.taskID, err)
		} else if r.fin == nil {
			var out struct {
				Stack string `json:"stack"`
			}
			_ = json.Unmarshal(raw, &out)
			stack = out.Stack
		}
		f := jsjson.Obj("name", name)
		if stack != "" {
			f.Set("stack", stack)
		}
		if lastTool != nil {
			lt := jsjson.Obj("name", lastTool.GetString("name"), "state", lastTool.GetString("state"))
			for _, k := range []string{"input", "output"} {
				if v, ok := lastTool.Get(k); ok {
					if b := brief(v, 400); b != nil {
						lt.Set(k, b)
					}
				}
			}
			f.Set("lastToolCall", lt)
		}
		f.Set("toolCallCount", toolCount)
		res = jsjson.Obj("success", false, "result", "", "error", message, "completedAt", taskNow(), "failure", f)
	}
	rec, err := r.result(res)
	if err != nil {
		return nil, err
	}
	out := &nodebridge.TurnTaskResponse{Status: rec.Status, CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt}
	if s, _ := res.Get("success"); s == true {
		out.Success = true
		out.Result = taskJSON(res.GetString("result"))
	} else {
		out.Result = taskJSON("")
		out.ErrorText = taskJSON(res.GetString("error"))
	}
	return out, nil
}

var maskedErrorRe = lazyre.New(`(?i)^an error occurred\.?$`)

// describeTaskFailure is taskManager.ts describeFailure's message, isAbort
// and name for a run's error (goSubagentError: an Error with the wire's
// fields, its cause the wire's).
func describeTaskFailure(cause *nodebridge.TurnError) (message string, isAbort bool, name string) {
	name = cause.Name
	if name == "" {
		name = "Error"
	}
	raw := cause.Message
	if raw == "" {
		// goSubagentError's message for an empty one.
		raw = "Subagent failed"
	}
	isAbort = name == "AbortError" || strings.Contains(raw, "aborted")
	suffix := formatCauseChain(cause)
	switch {
	case isAbort:
		message = "Generation stopped"
	case maskedErrorRe.MatchString(jsonx.TrimJS(raw)):
		message = "An error occurred (the provider stream reported no detail — see failure.lastToolCall and the task log)" + suffix
	default:
		message = raw + suffix
	}
	return message, isAbort, name
}

// formatCauseChain is taskManager.ts's, over the wire's cause chain.
func formatCauseChain(err *nodebridge.TurnError) string {
	var parts []string
	for cur, depth := err.Cause, 0; cur != nil && depth < 4; cur, depth = cur.Cause, depth+1 {
		name := cur.Name
		if name == "" {
			name = "Error"
		}
		code := ""
		if cur.Code != "" {
			code = " [" + cur.Code + "]"
		}
		parts = append(parts, name+code+": "+cutUnits(cur.Message, 200))
	}
	if len(parts) == 0 {
		return ""
	}
	return " ← " + strings.Join(parts, " ← ")
}

// cutUnits is String.prototype.slice(0, n).
func cutUnits(s string, n int) string {
	if utf16Len(s) <= n {
		return s
	}
	return string(utf16.Decode(utf16.Encode([]rune(s))[:n]))
}

// describeEmptySubagentResult is emptySubagentResult.ts's.
func describeEmptySubagentResult(toolNames []string, finishReason string, steps int) string {
	parts := []string{"The subagent finished without writing a final answer."}
	if len(toolNames) > 0 {
		var order []string
		counted := map[string]int{}
		for _, n := range toolNames {
			if _, ok := counted[n]; !ok {
				order = append(order, n)
			}
			counted[n]++
		}
		items := make([]string, len(order))
		for i, n := range order {
			if c := counted[n]; c > 1 {
				items[i] = fmt.Sprintf("%s×%d", n, c)
			} else {
				items[i] = n
			}
		}
		parts = append(parts, fmt.Sprintf("It ran %d tool call(s) over %d step(s): %s.", len(toolNames), steps, strings.Join(items, ", ")))
	} else {
		parts = append(parts, fmt.Sprintf("It ran no tools over %d step(s).", steps))
	}
	if finishReason != "" {
		parts = append(parts, "Finish reason: "+finishReason+".")
		if finishReason == "length" {
			parts = append(parts, "That means it hit the output limit mid-thought — re-run with a narrower task.")
		}
	}
	parts = append(parts, "Treat this as an INCOMPLETE result: inspect what it changed, or re-run with a more specific instruction.")
	return strings.Join(parts, " ")
}
