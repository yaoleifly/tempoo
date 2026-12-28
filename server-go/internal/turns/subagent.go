package turns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

// The built-in subagent loop (agentExecutor.ts executeAgent's streamText) in
// Go. Node keeps everything around the loop — the task record, the prompt,
// the tools and their ALS contexts, tracing, hooks — and posts one run here;
// the answer is an NDJSON event stream. A tool call, a schema validation or a
// compaction step is a "call" event Node answers on SubagentReplyPath, from
// inside executeAgent's own async context, so every tool runs exactly where
// it ran before.
const (
	SubagentRunPath   = "/__alma_go/subagent/run"
	SubagentReplyPath = "/__alma_go/subagent/reply"
)

// subagentKeepAlive is how often a quiet run writes an empty line: undici
// drops a response body that stays silent for 300 s.
var subagentKeepAlive = 25 * time.Second

// finalReportNudge is emptySubagentResult.ts's FINAL_REPORT_NUDGE.
const finalReportNudge = "You have reached the step limit for this task. Do not call any more tools. " +
	"Write your final answer now: what you did, what you found, and anything left unfinished."

// SubagentRequest is one run.
type SubagentRequest struct {
	RunID                 string                   `json:"runId"`
	ThreadID              string                   `json:"threadId"`
	ProviderID            string                   `json:"providerId"`
	ModelID               string                   `json:"modelId"`
	Provider              *nodebridge.TurnProvider `json:"provider"`
	EffectiveProviderType string                   `json:"effectiveProviderType"`
	SystemPrompt          string                   `json:"systemPrompt"`
	Prompt                string                   `json:"prompt"`
	Tools                 []nodebridge.TurnTool    `json:"tools"`
	ProviderOptions       json.RawMessage          `json:"providerOptions"`
	Headers               map[string]string        `json:"headers"`
	VisionInput           *bool                    `json:"visionInput"`
	MaxSteps              int                      `json:"maxSteps"`
	// GoogleThinkingLevelFallback (go-bridge(google admission)): the model is
	// Node's getRawAIModel one (a preferred model), whose google fetch retries
	// a rejected thinkingBudget as thinkingLevel.
	GoogleThinkingLevelFallback bool `json:"googleThinkingLevelFallback"`
	// AihubmixResponses / AihubmixNoOutput128K (go-bridge(aihubmix
	// admission)): AIHubMix's catalog lists a responses endpoint for the
	// model (Node's lookup); the model is getRawAIModel's, which sends no
	// 128K-output beta header.
	AihubmixResponses    bool `json:"aihubmixResponses"`
	AihubmixNoOutput128K bool `json:"aihubmixNoOutput128k"`
	// CustomRaw (go-bridge(task setup)): a custom provider's preferred model,
	// built as getRawAIModel builds it (rawCustomModel).
	CustomRaw bool `json:"customRaw"`
	// SessionThreadID (go-bridge(session admission)): the thread server.ts's
	// getAIModel built the inherited parent model for, which names
	// opencode-go's and claude-subscription's session; empty for a preferred
	// model (getRawAIModel builds it with none).
	SessionThreadID string `json:"sessionThreadId"`
	// Compaction: Node built a compaction step for this run.
	Compaction bool `json:"compaction"`
	// CompactGate (G3c): the step's trigger config; Go asks the step only
	// when a compact is due (subagent_compact_gate.go).
	CompactGate *subagentCompactGate `json:"compactGate"`
	// Progress: Node streams the subagent's message (a subagent context and
	// onStreamProgress exist); the snapshot events are sent only then.
	Progress       bool   `json:"progress"`
	DeltaThreadID  string `json:"deltaThreadId"`
	DeltaMessageID string `json:"deltaMessageId"`
	// NativeTools is set when Go may run the subagent's file and web tools
	// itself (the main turn's TurnNativeTools, for executeAgent's workspace
	// and tool context); the tools Node allowed carry their native tag.
	NativeTools *nodebridge.TurnNativeTools `json:"nativeTools"`
	OverflowDir string                      `json:"overflowDir"`
	// BashContext is executeAgent's tool context, for native Bash's
	// environment (bash.ts reads toolHooksContext).
	BashContext *subagentBashCtx `json:"bashContext"`
	// SystemPromptInput is what Go builds SystemPrompt from itself
	// (Runner.SubagentPrompt); SystemPrompt stays the fallback.
	SystemPromptInput json.RawMessage `json:"systemPromptInput"`
}

type subagentBashCtx struct {
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId"`
	// Local (G32d): a Node-less run's gate, which Go decides whole (the
	// analysis and the card on the subagent's message).
	Local bool `json:"-"`
}

// subagentNativeKind: the native kinds a subagent run executes in Go (Bash's
// gate and stream go to Node as calls). The rest need the main turn's
// bridges (the question dispatcher, the task mirror, the MCP catalog) and
// stay in Node.
func subagentNativeKind(kind string) bool {
	switch kind {
	case "Read", "Write", "Edit", "Grep", "Glob", "WebFetch", "WebSearch", "Bash", "BashOutput", "KillShell", "Skill":
		return true
	}
	return false
}

// subagentRunScript: a run's run_script is Go's only with Go's sandbox
// setup (a Node-less run, G33d: localTaskSetup sets it); Node's own runs
// keep it in executeAgent.
func subagentRunScript(in *SubagentRequest, kind string) bool {
	return kind == "run_script" && in.NativeTools.RunScript != nil && in.NativeTools.RunScript.PTC != nil
}

// subagentTransport is how a run talks to Node: events out, calls answered.
// *subagentRun is the NDJSON stream of /subagent/run (Node's executeAgent
// drives it); taskRunTransport is a run Go's own Task drives (task_run.go).
type subagentTransport interface {
	emit(o *jsjson.Object)
	call(ctx context.Context, op string, req any) (json.RawMessage, error)
}

type subagentRun struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc

	wmu sync.Mutex
	w   io.Writer
	rc  *http.ResponseController
	// done is set, under wmu, once ServeSubagent has returned: its
	// ResponseWriter is gone then, and a late emit (a bash stream's flush
	// after its watchdog aborted the run) must not write to it, or the
	// whole server crashes on net/http's nil buffer (Discord: SongRenShuo).
	done bool

	next    atomic.Int64
	pmu     sync.Mutex
	pending map[string]chan json.RawMessage
}

func (s *subagentRun) emit(o *jsjson.Object) {
	b, err := jsjson.Marshal(o)
	if err != nil {
		log.Printf("[subagent %s] event: %v", s.id, err)
		return
	}
	s.write(append(b, '\n'))
}

// write sends a line while the request lasts; after that, nothing.
func (s *subagentRun) write(b []byte) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.done {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			s.done = true
			log.Printf("[subagent %s] write after the request ended: %v", s.id, p)
		}
	}()
	_, _ = s.w.Write(b)
	if s.rc != nil {
		_ = s.rc.Flush()
	}
}

// finish closes the stream to later writes; ServeSubagent calls it on return.
func (s *subagentRun) finish() {
	s.wmu.Lock()
	s.done = true
	s.wmu.Unlock()
}

func (s *subagentRun) keepAlive() {
	s.write([]byte("\n"))
}

// call asks Node and waits for its reply.
func (s *subagentRun) call(ctx context.Context, op string, req any) (json.RawMessage, error) {
	id := strconv.FormatInt(s.next.Add(1), 10)
	ch := make(chan json.RawMessage, 1)
	s.pmu.Lock()
	s.pending[id] = ch
	s.pmu.Unlock()
	defer func() {
		s.pmu.Lock()
		delete(s.pending, id)
		s.pmu.Unlock()
	}()
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	s.emit(jsjson.Obj("type", "call", "callId", id, "op", op, "req", json.RawMessage(raw)))
	select {
	case res := <-ch:
		return res, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}

func (s *subagentRun) reply(callID string, res json.RawMessage) bool {
	s.pmu.Lock()
	ch := s.pending[callID]
	s.pmu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- res:
		return true
	default:
		return false
	}
}

type subagentActivityNotifier interface {
	noteActivity()
}

func notifySubagentRunActivity(runID string, run subagentTransport) {
	NoteSubagentActivity(runID)
	if n, ok := run.(subagentActivityNotifier); ok {
		n.noteActivity()
	}
}

// subagentBridge is the Bridge of a subagent's synthetic turn: tools and
// validation go to Node as calls; a subagent has no row, steering or finish.
type subagentBridge struct {
	runID string
	run   subagentTransport
	// parent takes the Bash ops that outlive the run (a shell's completion,
	// its PR, BashOutput's filter): the main turns' bridge.
	parent BashBridge
}

// TurnBash: the gate and the output stream run in executeAgent's context;
// a subagent's 'end' has nothing to collect (`alma send photo` queues its
// parts on the parent's message, which the parent's turn picks up).
func (b *subagentBridge) TurnBash(ctx context.Context, req nodebridge.TurnBashRequest) (*nodebridge.TurnBashResponse, error) {
	switch req.Op {
	case "end":
		return &nodebridge.TurnBashResponse{}, nil
	case "part":
		notifySubagentRunActivity(b.runID, b.run)
		// G32d: Go's own gate on a Node-less run's card.
		if p, ok := b.run.(interface {
			pushBashPart(nodebridge.TurnBashRequest) bool
		}); ok && p.pushBashPart(req) {
			return &nodebridge.TurnBashResponse{}, nil
		}
	case "gate", "stream":
		notifySubagentRunActivity(b.runID, b.run)
		// G3c: a Go-driven Task run pushes the output stream.
		if p, ok := b.run.(interface {
			pushBashStream(nodebridge.TurnBashRequest) bool
		}); ok && req.Op == "stream" && p.pushBashStream(req) {
			return &nodebridge.TurnBashResponse{}, nil
		}
		raw, err := b.run.call(ctx, "bash", req)
		if err != nil {
			return nil, err
		}
		var resp nodebridge.TurnBashResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, err
		}
		// The decision reaches the subagent's tool part as Node's part
		// update, as it does for Node's own subagent Bash.
		resp.ApprovalDecision = nil
		return &resp, nil
	}
	if b.parent == nil {
		return nil, errors.New("native bash is not available")
	}
	return bashFeedCall(ctx, b.parent, req) // G252f
}

func (b *subagentBridge) TurnRow(context.Context, nodebridge.TurnRowRequest) (*nodebridge.TurnRowResponse, error) {
	return &nodebridge.TurnRowResponse{}, nil
}

func (b *subagentBridge) TurnSteering(context.Context, nodebridge.TurnSteeringRequest) (*nodebridge.TurnSteeringResponse, error) {
	return &nodebridge.TurnSteeringResponse{}, nil
}

func (b *subagentBridge) TurnTool(ctx context.Context, req nodebridge.TurnToolRequest) (*nodebridge.TurnToolResponse, error) {
	notifySubagentRunActivity(b.runID, b.run)
	raw, err := b.run.call(ctx, "tool", req)
	if err != nil {
		return nil, err
	}
	var resp nodebridge.TurnToolResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	notifySubagentRunActivity(b.runID, b.run)
	return &resp, nil
}

// TurnToolResult: a native call's raw result Go cannot clean exactly goes to
// Node's cleanToolResult and toModelOutput, in executeAgent's context.
func (b *subagentBridge) TurnToolResult(ctx context.Context, req nodebridge.TurnToolResultRequest) (*nodebridge.TurnToolResponse, error) {
	notifySubagentRunActivity(b.runID, b.run)
	raw, err := b.run.call(ctx, "tool-result", req)
	if err != nil {
		return nil, err
	}
	var resp nodebridge.TurnToolResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// TurnPTC: a run's run_script session is Go's (ptchost, G33d); Node holds
// none for it.
func (b *subagentBridge) TurnPTC(context.Context, nodebridge.TurnPTCRequest) (*nodebridge.TurnPTCResponse, error) {
	return nil, errors.New("run_script: this run's session is not Node's")
}

func (b *subagentBridge) TurnFinish(context.Context, nodebridge.TurnFinishRequest) (*nodebridge.TurnFinishResponse, error) {
	return &nodebridge.TurnFinishResponse{}, nil
}

func (b *subagentBridge) TurnValidate(ctx context.Context, req nodebridge.TurnValidateRequest) (*nodebridge.TurnValidateResponse, error) {
	raw, err := b.run.call(ctx, "validate", req)
	if err != nil {
		return nil, err
	}
	var resp nodebridge.TurnValidateResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (b *subagentBridge) TurnTrace(context.Context, nodebridge.TurnTraceRequest) error { return nil }
func (b *subagentBridge) TurnAbort(context.Context, nodebridge.TurnAbortRequest) error { return nil }

func (r *Runner) subRun(id string) *subagentRun {
	v, ok := r.subRuns.Load(id)
	if !ok {
		return nil
	}
	run, _ := v.(*subagentRun)
	return run
}

// ServeSubagentReply answers a call: {runId, callId, result}; {runId,
// cancel: true} stops the run (the parent's abort), which still ends with its
// end event, so Node settles the last message the run streamed.
func (r *Runner) ServeSubagentReply(w http.ResponseWriter, req *http.Request) {
	var body struct {
		RunID  string          `json:"runId"`
		CallID string          `json:"callId"`
		Result json.RawMessage `json:"result"`
		Cancel bool            `json:"cancel"`
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, 256<<20))
	if err == nil {
		err = json.Unmarshal(raw, &body)
	}
	w.Header().Set("Content-Type", "application/json")
	if err == nil && body.Cancel && body.RunID != "" {
		if run := r.subRun(body.RunID); run != nil {
			run.cancel()
		}
		// A run Go's own Task drives (task_run.go): the parent's abort.
		if v, ok := r.taskRuns.Load(body.RunID); ok {
			v.(context.CancelFunc)()
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
		return
	}
	if err != nil || body.RunID == "" || body.CallID == "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"runId and callId are required"}`))
		return
	}
	run := r.subRun(body.RunID)
	if run == nil || !run.reply(body.CallID, body.Result) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false}`))
		return
	}
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// ServeSubagent runs one subagent loop and streams its events:
//
//	{type:'fallback', reason}      Go cannot run it; Node runs its own loop
//	{type:'call', callId, op, req} answer on SubagentReplyPath
//	{type:'added', message}        the first snapshot (subagent_message_added)
//	{type:'delta', deltas}         SubagentDeltaTracker's deltas
//	{type:'tool', name, state, input?, output?} a tool call settled
//	{type:'step', step}            a finished step (agentTracingService.recordStep)
//	{type:'stream_error', error}   streamText's onError
//	{type:'end', ...}              the result; error set when the run failed
//
// The request going away aborts the run.
func (r *Runner) ServeSubagent(w http.ResponseWriter, req *http.Request) {
	var in SubagentRequest
	raw, err := io.ReadAll(io.LimitReader(req.Body, 64<<20))
	if err == nil {
		err = json.Unmarshal(raw, &in)
	}
	if err != nil || in.RunID == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"runId is required"}`))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	run := &subagentRun{id: in.RunID, ctx: ctx, cancel: cancel, w: w, rc: rc, pending: map[string]chan json.RawMessage{}}
	defer run.finish()
	r.subRuns.Store(in.RunID, run)
	defer r.subRuns.Delete(in.RunID)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(subagentKeepAlive)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				run.keepAlive()
			}
		}
	}()
	r.runSubagent(ctx, cancel, run, &in)
}

// subagentSystemPrompt is the run's system prompt: Go's own build of it
// when Runner.SubagentPrompt can make it exactly, else Node's string.
func (r *Runner) subagentSystemPrompt(ctx context.Context, in *SubagentRequest) string {
	if r.SubagentPrompt == nil || len(in.SystemPromptInput) == 0 || string(in.SystemPromptInput) == "null" {
		return in.SystemPrompt
	}
	p, err := r.SubagentPrompt(ctx, in.SystemPromptInput)
	if err != nil {
		return in.SystemPrompt
	}
	if p != in.SystemPrompt {
		// A parity gap: Go's build is the one sent, so the difference shows.
		log.Printf("[subagent %s] system prompt differs from Node's (go %d bytes, node %d bytes)", in.RunID, len(p), len(in.SystemPrompt))
	}
	return p
}

// subagentModel builds the run's model (getAIModelByProviderId's database
// branch: getAIModel; a preferred google model with getRawAIModel's
// thinkingLevel fallback; an inherited one's session thread). Tests replace it.
func (r *Runner) subagentModel(in *SubagentRequest) (provider.LanguageModel, error) {
	return r.subagentModelWithFetch(in, r.Fetch)
}

func (r *Runner) subagentModelWithFetch(in *SubagentRequest, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
	if r.SubagentModel != nil {
		return r.SubagentModel(in)
	}
	p := &nodebridge.TurnPrepareResponse{ThreadID: in.SessionThreadID, ProviderID: in.ProviderID, ModelID: in.ModelID, Provider: in.Provider,
		GoogleThinkingLevelFallback: in.GoogleThinkingLevelFallback,
		AihubmixResponses:           in.AihubmixResponses, AihubmixNoOutput128K: in.AihubmixNoOutput128K,
		CustomRaw: in.CustomRaw}
	return r.dbModelWith(p, fetch, func(string, string) string { return "" })
}

func (r *Runner) runSubagent(ctx context.Context, cancel context.CancelFunc, run subagentTransport, in *SubagentRequest) {
	onActivity := func() { notifySubagentRunActivity(in.RunID, run) }
	subFetch := withSSE(r.Fetch, onActivity, nil)
	model, err := r.subagentModelWithFetch(in, subFetch)
	if err != nil {
		run.emit(jsjson.Obj("type", "fallback", "reason", err.Error()))
		return
	}
	if model == nil {
		run.emit(jsjson.Obj("type", "fallback", "reason", "subagent model is nil"))
		return
	}
	// Every other tool runs in Node, inside executeAgent's contexts.
	defs := make([]nodebridge.TurnTool, len(in.Tools))
	for i, d := range in.Tools {
		if in.NativeTools == nil || d.Native == nil || !subagentNativeKind(d.Native.Kind) && !subagentRunScript(in, d.Native.Kind) {
			d.Native = nil
		}
		d.MCP = nil
		defs[i] = d
	}
	parent, _ := r.Bridge.(BashBridge)
	sub := &Runner{Bridge: &subagentBridge{runID: in.RunID, run: run, parent: parent}, DB: r.DB, Fetch: subFetch, Approvals: r.Approvals}
	if in.NativeTools != nil && in.NativeTools.RunScript != nil {
		sub.Bun, sub.PTC = r.Bun, r.PTC // G33d: the run's run_script sandbox and session
	}
	local := false
	if l, ok := run.(interface{ nodeLessRun() bool }); ok && l.nodeLessRun() {
		// G32d: a Node-less run's Bash gate is Go's whole, analysis included.
		local, sub.ToolText = true, r.ToolText
	}
	p := &nodebridge.TurnPrepareResponse{TurnID: "subagent:" + in.RunID, ThreadID: in.ThreadID, ProviderID: in.ProviderID, ModelID: in.ModelID,
		Provider: in.Provider, EffectiveProviderType: in.EffectiveProviderType, Tools: defs, TurnVisionInput: in.VisionInput,
		NativeTools: in.NativeTools, OverflowDir: in.OverflowDir}
	r.addBotBashEnv(p)
	bashCtx := &subagentBashCtx{}
	if in.BashContext != nil {
		*bashCtx = *in.BashContext
	}
	bashCtx.Local = local
	t := &turn{r: sub, p: p, ctx: ctx, cancel: cancel, storageID: in.DeltaMessageID, uiMessageID: in.DeltaMessageID, bashCtx: bashCtx,
		modelOutputs: map[string]*provider.ToolResultOutput{}, approvals: map[string]*jsjson.Object{},
		toolStartTS: map[string]float64{}, toolStart: map[string]time.Time{}, toolDur: map[string]float64{},
		reasonStart: map[int]float64{}, reasonDur: map[int]float64{}}
	tools := t.toolSet()
	var providerOptions provider.ProviderOptions
	if len(in.ProviderOptions) > 0 && string(in.ProviderOptions) != "null" {
		if err := json.Unmarshal(in.ProviderOptions, &providerOptions); err != nil {
			providerOptions = nil
		}
	}
	statelessKeys := statelessResponseProviderKeys(providerOptions)
	maxSteps := in.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 1
	}
	const maxSubagentReactiveCompactions = 2
	cutReasks := 0
	lastCompaction := -1 << 30
	var compactThrash subagentCompactThrash
	live, endLive := beginSubagentLive(in.RunID, in.ThreadID, cancel) // alma subagent send/stop
	defer endLive()

	instructions := ai.InstructionsText(r.subagentSystemPrompt(ctx, in))
	headers := subagentRunHeaders(in)
	curMessages := []ai.ModelMessage{ai.UserMessage(in.Prompt)}
	var (
		allSteps       []*ai.StepResult
		totalUsage     ai.Usage
		hasUsage       bool
		last           *ai.UIMessage
		committedParts []ai.UIMessagePart
		tr             = &subagentTracker{}
		first          = true
		settled        = map[string]bool{}
		finalText      string
	)

	for reactiveAttempts := 0; ; {
		completedBefore := len(allSteps)
		remSteps := maxSteps - completedBefore
		if remSteps < 1 {
			remSteps = 1
		}
		var (
			streamErrMu      sync.Mutex
			streamErr        any
			lastPreparedMsgs []ai.ModelMessage
			lastPreparedStep int
			lastStepUsage    ai.Usage
			lastStepTools    []ai.ModelMessage
		)
		result := ai.StreamText(ctx, ai.StreamTextOptions{
			Model: model,
			PromptOptions: ai.PromptOptions{
				Instructions: instructions,
				Messages:     curMessages,
			},
			Tools:           tools,
			Headers:         headers,
			ProviderOptions: providerOptions,
			StopWhen:        []ai.StopCondition{func(steps []*ai.StepResult) bool { return len(steps) >= remSteps }},
			RepairToolCall:  repairToolCall,
			PrepareStep: func(o ai.PrepareStepOptions) (*ai.PrepareStepResult, error) {
				globalStep := completedBefore + o.StepNumber
				oGlobal := o
				oGlobal.StepNumber = globalStep
				base, steered := live.apply(o.Messages)
				oGlobal.Messages = base
				compacted := false
				if in.Compaction && globalStep > 0 {
					gate := in.CompactGate.toCompactGate()
					usage, stepTools, handoff := subagentStepUsage(oGlobal)
					verifiedNow := false
					suspendedNow := false
					if compactThrash.verifyAfterCompaction {
						if _, ok := subagentUsageMeasured(usage); ok {
							suspendedNow = compactThrash.verify(in.RunID, gate, globalStep, usage)
							compactThrash.verifyAfterCompaction = false
							verifiedNow = true
						}
					}
					calledCompact := false
					if !suspendedNow && globalStep-lastCompaction >= minStepsBetweenCompactions {
						allowed := true
						if gate != nil && compactThrash.suspended && !handoff {
							v, ok := gate.decideFull(usage, stepTools, oGlobal.Messages, in.CompactGate.Overhead)
							allowed = compactThrash.allow(in.RunID, gate, globalStep, v.current, ok)
						}
						if allowed && subagentCompactDue(in.RunID, in.CompactGate, oGlobal) && !subagentNothingToCompact(in.RunID, in.CompactGate, oGlobal) {
							calledCompact = true
							if msgs, ok := subagentCompact(ctx, run, oGlobal); ok {
								base, compacted = msgs, true
								lastCompaction = globalStep
								compactThrash.noteCompacted()
							}
						}
					}
					if verifiedNow && !calledCompact {
						// Forward the first post-compaction measurement once so Node/local
						// updates its own verify/suspend state in lockstep.
						if msgs, ok := subagentCompact(ctx, run, oGlobal); ok {
							base, compacted = msgs, true
							lastCompaction = globalStep
							compactThrash.noteCompacted()
						}
					}
				}
				messages := stripImagesForNonVisionModel(base, in.VisionInput)
				stripped := len(messages) > 0 && len(base) > 0 && &messages[0] != &base[0]
				stepMessages := messages
				if len(statelessKeys) > 0 {
					stepMessages = stripUnpersistedResponseItemIDs(messages, statelessKeys)
				}
				lastPreparedMsgs = append([]ai.ModelMessage(nil), stepMessages...)
				lastPreparedStep = globalStep
				lastStepUsage, lastStepTools, _ = subagentStepUsage(oGlobal)
				if msgs, ok := finalReportStep(globalStep, maxSteps, stepMessages); ok {
					lastPreparedMsgs = append([]ai.ModelMessage(nil), msgs...)
					return &ai.PrepareStepResult{ToolChoice: &ai.ToolChoice{Type: "none"}, Messages: msgs}, nil
				}
				if note := budgetNote(globalStep, maxSteps); note != "" {
					withNote := append(append([]ai.ModelMessage{}, stepMessages...), ai.UserMessage(note))
					lastPreparedMsgs = append([]ai.ModelMessage(nil), withNote...)
					return &ai.PrepareStepResult{Messages: withNote}, nil
				}
				if len(statelessKeys) > 0 || compacted || stripped || steered {
					return &ai.PrepareStepResult{Messages: stepMessages}, nil
				}
				return nil, nil
			},
			OnError: func(err any) {
				streamErrMu.Lock()
				if streamErr == nil {
					streamErr = err
				}
				streamErrMu.Unlock()
			},
			OnStepFinish: func(s *ai.StepResult) {
				if step := traceStepWire(s); step != nil {
					run.emit(jsjson.Obj("type", "step", "step", step))
				}
			},
		})

		var readErr error
		snapshots := ai.ReadUIMessageStream(ai.ReadUIMessageStreamOptions{
			Stream: repairUIMessageChunks(ai.ToUIMessageStream(result.Stream(), ai.UIMessageStreamOptions{
				Tools:   tools,
				OnError: uiErrorText,
			})),
			TerminateOnError: true,
			OnError: func(err error) {
				if readErr == nil {
					readErr = err
				}
			},
		})
		for msg, err := range snapshots {
			if err != nil {
				if readErr == nil {
					readErr = err
				}
				break
			}
			onActivity()
			m := msg
			if len(committedParts) > 0 {
				merged := make([]ai.UIMessagePart, 0, len(committedParts)+len(m.Parts))
				merged = append(merged, committedParts...)
				merged = append(merged, m.Parts...)
				m.Parts = merged
			}
			last = &m
			if !in.Progress {
				continue
			}
			for i := range m.Parts {
				if ev := settledToolEvent(&m.Parts[i], settled); ev != nil {
					run.emit(ev)
				}
			}
			if first {
				first = false
				run.emit(jsjson.Obj("type", "added", "message", m))
				tr.init(m.Parts)
				continue
			}
			if deltas := tr.deltas(in.DeltaThreadID, in.DeltaMessageID, m.Parts); len(deltas) > 0 {
				run.emit(jsjson.Obj("type", "delta", "deltas", deltas))
			}
		}

		attemptSteps := awaitSteps(result)
		if len(attemptSteps) > 0 {
			allSteps = append(allSteps, attemptSteps...)
		}
		if u, ok := awaitUsage(result); ok {
			totalUsage = addSubagentUsage(totalUsage, u)
			hasUsage = true
		}

		if ctx.Err() != nil {
			end := jsjson.Obj("type", "end")
			if rv := t.takeRearview(); len(rv) > 0 {
				end.Set("rearview", rv)
			}
			end.Set("aborted", true)
			end.Set("error", &nodebridge.TurnError{Message: "This operation was aborted", Name: "AbortError"})
			if in.Progress && last != nil {
				end.Set("finalMessage", *last)
			}
			run.emit(end)
			return
		}
		failure := any(nil)
		if readErr != nil {
			failure = readErr
		} else if err := result.Err(); err != nil {
			failure = err
		}
		streamErrMu.Lock()
		capturedStreamErr := streamErr
		streamErrMu.Unlock()
		if failure != nil && capturedStreamErr != nil {
			failure = capturedStreamErr
		}
		if failure != nil {
			if isSubagentTokenLimitFailure(failure) {
				rejected := subagentRejectedTokens(failure, lastPreparedMsgs, in.CompactGate)
				if rejected > 1000 && r.DataDir != "" && in.ModelID != "" {
					if changed, err := turnprep.RecordRejection(r.DataDir, turnprep.LimitKey(in.ProviderID, in.ModelID), rejected, time.Now().UnixMilli()); err == nil && changed {
						log.Printf("[Agent:AutoCompact %s] %s rejected %s tokens — clamping its context window below that", in.RunID, in.ModelID, gateNum(rejected))
					}
				}
				overrideWindow := subagentReactiveWindow(in.CompactGate, rejected, reactiveAttempts)
				if in.CompactGate != nil && overrideWindow > 0 && (in.CompactGate.ContextWindow <= 0 || overrideWindow < in.CompactGate.ContextWindow) {
					in.CompactGate.ContextWindow = overrideWindow
				}
				if in.Compaction && reactiveAttempts < maxSubagentReactiveCompactions && len(lastPreparedMsgs) >= 2 {
					if compactedMsgs, ok := subagentForceCompact(ctx, run, lastPreparedStep, lastPreparedMsgs, lastStepUsage, lastStepTools, overrideWindow); ok && len(compactedMsgs) > 0 {
						reactiveAttempts++
						curMessages = compactedMsgs
						lastCompaction = lastPreparedStep
						compactThrash = subagentCompactThrash{}
						compactThrash.noteCompacted()
						if last != nil {
							committedParts = append([]ai.UIMessagePart(nil), last.Parts...)
						}
						log.Printf("[Agent:AutoCompact %s] Reactive compaction #%d succeeded (%d -> %d messages); resuming subagent",
							in.RunID, reactiveAttempts, len(lastPreparedMsgs), len(compactedMsgs))
						continue
					}
				}
			}
			if capturedStreamErr != nil {
				run.emit(jsjson.Obj("type", "stream_error", "error", toTurnError(capturedStreamErr)))
			}
			end := jsjson.Obj("type", "end")
			if rv := t.takeRearview(); len(rv) > 0 {
				end.Set("rearview", rv)
			}
			end.Set("error", toTurnError(failure))
			if in.Progress && last != nil {
				end.Set("finalMessage", *last)
			}
			run.emit(end)
			return
		}
		finalText, _ = result.Text()
		if cutReasks < maxBrokenOffReasks && len(allSteps) < maxSteps && len(lastPreparedMsgs) > 0 && stepBrokeOff(attemptSteps, finalText) {
			// Nothing of it can be kept, so the step is asked again with what
			// it was asked with (the provider has all of that cached).
			cutReasks++
			curMessages = lastPreparedMsgs
			if last != nil {
				committedParts = append([]ai.UIMessagePart(nil), last.Parts...)
			}
			log.Printf("[Subagent %s] the model's reply broke off before an answer or a tool call; asking step %d again (%d/%d)",
				in.RunID, lastPreparedStep, cutReasks, maxBrokenOffReasks)
			continue
		}
		break
	}

	end := jsjson.Obj("type", "end")
	// The native calls' rearview visits not yet sent with a Node call.
	if rv := t.takeRearview(); len(rv) > 0 {
		end.Set("rearview", rv)
	}
	toolNames := []any{}
	for _, s := range allSteps {
		for _, c := range s.ToolCalls() {
			toolNames = append(toolNames, c.ToolName)
		}
	}
	summary := jsjson.Obj("count", len(allSteps), "toolNames", toolNames)
	if n := len(allSteps); n > 0 {
		ls := allSteps[n-1]
		if ls.FinishReason != "" {
			summary.Set("finishReason", ls.FinishReason)
		}
		if ls.RawFinishReason != "" {
			summary.Set("rawFinishReason", ls.RawFinishReason)
		}
		if ls.Response.ID != "" {
			summary.Set("responseId", ls.Response.ID)
		}
		summary.Set("usage", ls.Usage)
	}
	end.Set("text", finalText)
	end.Set("steps", summary)
	if hasUsage {
		end.Set("totalUsage", totalUsage)
	}
	if in.Progress && last != nil {
		end.Set("finalMessage", *last)
	}
	run.emit(end)
}

// maxBrokenOffReasks is how often one turn, or one sub-agent's run, asks again
// for a reply that broke off.
const maxBrokenOffReasks = 3

// stepBrokeOff: the last reply stopped in the middle of its thinking.
// The stream closed without saying why it ended ("other": no finish reason
// came) and brought neither text nor a tool call. A reply with text is left
// alone: some relays never send a finish reason, and theirs is whole.
func stepBrokeOff(steps []*ai.StepResult, finalText string) bool {
	if len(steps) == 0 || strings.TrimSpace(finalText) != "" {
		return false
	}
	last := steps[len(steps)-1]
	return last.FinishReason == provider.FinishOther && last.RawFinishReason == "" && len(last.ToolCalls()) == 0
}

func isSubagentTokenLimitFailure(failure any) bool {
	if failure == nil {
		return false
	}
	if err, ok := failure.(error); ok && isTokenLimitErr(err) {
		return true
	}
	return isTokenLimitNarrow(toTurnError(failure))
}

func subagentRejectedTokens(failure any, msgs []ai.ModelMessage, gate *subagentCompactGate) float64 {
	if te := toTurnError(failure); te != nil {
		if n := parseRejectedTokens(te.Message + "\n" + te.ResponseBody); n > 1000 {
			return n
		}
	}
	if err, ok := failure.(error); ok {
		if n := parseRejectedTokens(err.Error()); n > 1000 {
			return n
		}
	}
	if len(msgs) > 0 {
		if est, err := estimateToolMessagesTokens(msgs, true); err == nil {
			overhead := 0.0
			if gate != nil {
				overhead = gate.Overhead
			}
			if total := float64(est) + overhead + 50; total > 1000 {
				return total
			}
		}
	}
	return 0
}

func subagentReactiveWindow(gate *subagentCompactGate, rejected float64, attempt int) float64 {
	win := 0.0
	if gate != nil && gate.ContextWindow > 0 && !math.IsNaN(gate.ContextWindow) {
		win = gate.ContextWindow
	}
	if rejected > 1000 {
		clamped := math.Max(8000, math.Floor(rejected*0.85))
		if win <= 0 || clamped < win {
			win = clamped
		}
	}
	if attempt > 0 && win > 0 {
		win = math.Max(8000, math.Floor(win*0.6))
	}
	return win
}

func addOptInt(a, b *int) *int {
	if a == nil && b == nil {
		return nil
	}
	v := 0
	if a != nil {
		v += *a
	}
	if b != nil {
		v += *b
	}
	return &v
}

func addSubagentUsage(a, b ai.Usage) ai.Usage {
	return ai.Usage{
		InputTokens: addOptInt(a.InputTokens, b.InputTokens),
		InputTokenDetails: ai.InputTokenDetails{
			NoCacheTokens:    addOptInt(a.InputTokenDetails.NoCacheTokens, b.InputTokenDetails.NoCacheTokens),
			CacheReadTokens:  addOptInt(a.InputTokenDetails.CacheReadTokens, b.InputTokenDetails.CacheReadTokens),
			CacheWriteTokens: addOptInt(a.InputTokenDetails.CacheWriteTokens, b.InputTokenDetails.CacheWriteTokens),
		},
		OutputTokens: addOptInt(a.OutputTokens, b.OutputTokens),
		OutputTokenDetails: ai.OutputTokenDetails{
			TextTokens:      addOptInt(a.OutputTokenDetails.TextTokens, b.OutputTokenDetails.TextTokens),
			ReasoningTokens: addOptInt(a.OutputTokenDetails.ReasoningTokens, b.OutputTokenDetails.ReasoningTokens),
		},
		TotalTokens: addOptInt(a.TotalTokens, b.TotalTokens),
	}
}

// subagentCompact asks Node's compaction step (createSubagentCompactionStep)
// for this step's messages; it sees only the last step, as Node's does.
func subagentCompact(ctx context.Context, run subagentTransport, o ai.PrepareStepOptions) ([]ai.ModelMessage, bool) {
	req := map[string]any{"stepNumber": o.StepNumber, "messages": o.Messages}
	if n := len(o.Steps); n > 0 {
		ls := o.Steps[n-1]
		req["usage"] = ls.Usage
		toolMsgs := []ai.ModelMessage{}
		for _, m := range ls.Response.Messages {
			if m.Role == "tool" {
				toolMsgs = append(toolMsgs, m)
			}
		}
		req["toolMessages"] = toolMsgs
	}
	raw, err := run.call(ctx, "compact", req)
	if err != nil {
		return nil, false
	}
	var resp struct {
		Messages []ai.ModelMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Messages == nil {
		return nil, false
	}
	return resp.Messages, true
}

func subagentForceCompact(ctx context.Context, run subagentTransport, stepNumber int, msgs []ai.ModelMessage, usage ai.Usage, toolMsgs []ai.ModelMessage, contextWindow float64) ([]ai.ModelMessage, bool) {
	req := map[string]any{
		"stepNumber":   stepNumber,
		"messages":     msgs,
		"usage":        usage,
		"toolMessages": toolMsgs,
		"force":        true,
	}
	if contextWindow > 0 && !math.IsNaN(contextWindow) {
		req["contextWindow"] = contextWindow
	}
	raw, err := run.call(ctx, "compact", req)
	if err != nil {
		return nil, false
	}
	var resp struct {
		Messages []ai.ModelMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Messages == nil {
		return nil, false
	}
	return resp.Messages, true
}

// finalReportStep is emptySubagentResult.ts's: the last allowed step writes
// the report, with tools defined but not callable.
func finalReportStep(stepNumber, maxSteps int, msgs []ai.ModelMessage) ([]ai.ModelMessage, bool) {
	if maxSteps < 2 || stepNumber != maxSteps-1 {
		return nil, false
	}
	return append(append([]ai.ModelMessage{}, msgs...), ai.UserMessage(finalReportNudge)), true
}

// budgetNote is emptySubagentResult.ts's: the step budget, told over the
// last fifth of a run of 10 or more steps, up to the report step.
func budgetNote(stepNumber, maxSteps int) string {
	if maxSteps < 10 || stepNumber >= maxSteps-1 || stepNumber < maxSteps-(maxSteps+4)/5 {
		return ""
	}
	left := maxSteps - 1 - stepNumber
	return fmt.Sprintf("Step budget: this is step %d of %d. %d more step(s) may call tools; after that you must write your final answer. ", stepNumber+1, maxSteps, left) +
		"Lock in finished work first — for code, run the checks and save (or commit, if your task asks for commits) what is done — before starting anything new."
}

// brief is recordToolProgress's: a string, or its JSON, cut at max UTF-16
// units with an ellipsis; nil for undefined / null.
func brief(v any, max int) any {
	if v == nil || ai.IsJSNull(v) || jsjson.IsUndefined(v) {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		b, err := jsjson.Marshal(v)
		if err != nil {
			return nil
		}
		s = string(b)
	}
	if utf16Len(s) > max {
		u := utf16.Encode([]rune(s))
		return string(utf16.Decode(u[:max])) + "…"
	}
	return s
}

// settledToolEvent is recordToolProgress for one part: the first time a tool
// call reaches a terminal state.
func settledToolEvent(p *ai.UIMessagePart, seen map[string]bool) *jsjson.Object {
	if !strings.HasPrefix(p.Type, "tool-") || p.ToolCallID == "" {
		return nil
	}
	if (p.State != "output-available" && p.State != "output-error") || seen[p.ToolCallID] {
		return nil
	}
	seen[p.ToolCallID] = true
	ev := jsjson.Obj("type", "tool", "name", strings.TrimPrefix(p.Type, "tool-"), "state", p.State)
	if in := brief(p.Input, 400); in != nil {
		ev.Set("input", in)
	}
	var out any
	if p.State == "output-error" {
		if p.ErrorText != nil {
			out = brief(*p.ErrorText, 400)
		}
	} else {
		out = brief(p.Output, 400)
	}
	if out != nil {
		ev.Set("output", out)
	}
	return ev
}

// traceStepWire is a finished step as Node's tracing reads it.
func traceStepWire(s *ai.StepResult) json.RawMessage {
	if s == nil {
		return nil
	}
	calls := []any{}
	for _, c := range s.ToolCalls() {
		calls = append(calls, jsjson.Obj("toolCallId", c.ToolCallID, "toolName", c.ToolName))
	}
	o := jsjson.Obj("stepNumber", s.StepNumber, "finishReason", s.FinishReason, "usage", s.Usage,
		"toolCalls", calls, "text", s.Text())
	if s.RawFinishReason != "" {
		o.Set("rawFinishReason", s.RawFinishReason)
	}
	if s.Response.ID != "" {
		o.Set("response", jsjson.Obj("id", s.Response.ID))
	}
	if len(s.Warnings) > 0 {
		o.Set("warnings", s.Warnings)
	}
	if s.ProviderMetadata != nil {
		o.Set("providerMetadata", s.ProviderMetadata)
	}
	b, err := jsjson.Marshal(o)
	if err != nil {
		return nil
	}
	return b
}

// subagentTracker is agentExecutor.ts's SubagentDeltaTracker. Node compares
// a part with its snapshot by identity first; Go's snapshots are deep
// copies, so an output counts as changed when the part's state changes or a
// preliminary output's value does (outputs only change that way), and a
// non-string input while it is still streaming. A snapshot keeps the text
// and string inputs its lengths were counted over, so a chunk counts only
// what it added: re-counting the whole text every chunk made a long
// one-word-per-chunk subagent reply quadratic.
type subagentTracker struct {
	seq   int
	parts []subSnap
}

type subSnap struct {
	typ, state, toolCallID string
	text                   string // the text textLen was counted over
	textLen                int
	inputs                 map[string]string // the strings inputLens were counted over
	inputLens              map[string]int
	inputFP                int
	hasOutput              bool
	outputFP               int
}

func valueFP(v any) int {
	if v == nil || jsjson.IsUndefined(v) {
		return 0
	}
	b, err := jsjson.Marshal(v)
	if err != nil {
		return 0
	}
	return djb2(b)
}

func nonStringInputFP(input any) int {
	o := inputObject(input)
	if o == nil {
		return valueFP(input)
	}
	rest := jsjson.NewObject()
	for _, k := range o.Keys() {
		v, _ := o.Get(k)
		if _, isStr := v.(string); isStr {
			continue
		}
		rest.Set(k, v)
	}
	if rest.Len() == 0 {
		return 0
	}
	return valueFP(rest)
}

func isPreliminary(p *ai.UIMessagePart) bool { return p.Preliminary != nil && *p.Preliminary }

// snap is p's snapshot; prev (the part's last one, or zero) spares
// re-counting the text and string inputs it already counted.
func (t *subagentTracker) snap(prev *subSnap, p *ai.UIMessagePart) subSnap {
	s := subSnap{typ: p.Type, state: p.State, toolCallID: p.ToolCallID, text: p.Text, inputLens: map[string]int{}}
	s.textLen, _ = grownUTF16(prev.text, prev.textLen, p.Text)
	if o := inputObject(p.Input); o != nil {
		for _, k := range o.Keys() {
			if v, _ := o.Get(k); v != nil {
				if str, ok := v.(string); ok {
					if s.inputs == nil {
						s.inputs = map[string]string{}
					}
					s.inputs[k] = str
					s.inputLens[k], _ = grownUTF16(prev.inputs[k], prev.inputLens[k], str)
				}
			}
		}
	}
	if p.State == "input-streaming" {
		s.inputFP = nonStringInputFP(p.Input)
	}
	s.hasOutput = p.Output != nil
	if isPreliminary(p) {
		s.outputFP = valueFP(p.Output)
	}
	return s
}

func (t *subagentTracker) init(parts []ai.UIMessagePart) {
	t.parts = make([]subSnap, len(parts))
	for i := range parts {
		t.parts[i] = t.snap(&subSnap{}, &parts[i])
	}
}

func (t *subagentTracker) outputChanged(prev subSnap, c *ai.UIMessagePart) bool {
	if prev.hasOutput != (c.Output != nil) {
		return true
	}
	if isPreliminary(c) {
		return prev.outputFP != valueFP(c.Output)
	}
	return false
}

func (t *subagentTracker) unchanged(prev subSnap, c *ai.UIMessagePart) bool {
	if prev.typ != c.Type || prev.state != c.State || prev.toolCallID != c.ToolCallID {
		return false
	}
	if c.Text != prev.text {
		if n, _ := grownUTF16(prev.text, prev.textLen, c.Text); n != prev.textLen {
			return false
		}
	}
	if o := inputObject(c.Input); o != nil {
		for _, k := range o.Keys() {
			if v, _ := o.Get(k); v != nil {
				if s, ok := v.(string); ok && s != prev.inputs[k] {
					if n, _ := grownUTF16(prev.inputs[k], prev.inputLens[k], s); n != prev.inputLens[k] {
						return false
					}
				}
			}
		}
	}
	if c.State == "input-streaming" && prev.inputFP != nonStringInputFP(c.Input) {
		return false
	}
	return !t.outputChanged(prev, c)
}

func (t *subagentTracker) deltas(threadID, messageID string, parts []ai.UIMessagePart) []any {
	var out []any
	base := func(typ string) *jsjson.Object {
		t.seq++
		return jsjson.Obj("type", typ, "messageId", messageID, "threadId", threadID, "seq", t.seq)
	}
	for i := len(t.parts); i < len(parts); i++ {
		o := base("part_add")
		o.Set("part", parts[i])
		out = append(out, o)
		t.parts = append(t.parts, t.snap(&subSnap{}, &parts[i]))
	}
	n := min(len(t.parts), len(parts))
	for i := 0; i < n; i++ {
		prev := t.parts[i]
		c := &parts[i]
		if t.unchanged(prev, c) {
			continue
		}
		if (c.Type == "text" || c.Type == "reasoning") && prev.typ == c.Type {
			if n, tail := grownUTF16(prev.text, prev.textLen, c.Text); n > prev.textLen {
				o := base("text_append")
				o.Set("partIndex", i)
				o.Set("partType", c.Type)
				o.Set("text", tail)
				out = append(out, o)
			}
			if prev.state == "streaming" && c.State != "streaming" {
				o := base("text_done")
				o.Set("partIndex", i)
				o.Set("partType", c.Type)
				out = append(out, o)
			}
		}
		if strings.HasPrefix(c.Type, "tool-") && prev.typ == c.Type {
			if in := inputObject(c.Input); in != nil {
				for _, k := range in.Keys() {
					v, _ := in.Get(k)
					s, _ := v.(string)
					if n, tail := grownUTF16(prev.inputs[k], prev.inputLens[k], s); n > prev.inputLens[k] {
						o := base("tool_input_append")
						o.Set("partIndex", i)
						o.Set("inputKey", k)
						o.Set("text", tail)
						out = append(out, o)
					}
				}
			}
			if prev.state != c.State || (t.outputChanged(prev, c) && c.Output != nil) {
				o := base("tool_output_set")
				o.Set("partIndex", i)
				setUIValue(o, "output", c.Output)
				if c.State != "" {
					o.Set("state", c.State)
				}
				if c.ErrorText != nil {
					o.Set("errorText", *c.ErrorText)
				}
				out = append(out, o)
			}
		}
		t.parts[i] = t.snap(&prev, c)
	}
	return out
}

// subagentSessionID is llm-session.ts's subagentSessionId: a subagent run's
// own x-session-id, under the chat that started it. Its calls used to name
// the parent chat, so a gateway that keeps a warm session on one account
// (Magpie with account rotation) sent every concurrent subagent of a chat
// through the same account (Discord: Swann).
func subagentSessionID(parentThreadID, runID string) string {
	if parentThreadID == "" {
		return "subagent:" + runID
	}
	return parentThreadID + ":subagent:" + runID
}

// subagentSessionHeaders is withSessionHeader on run-setup's headers: h with
// x-session-id set to session, unless h names one already (any case).
func subagentSessionHeaders(h *jsjson.Object, session string) *jsjson.Object {
	out := jsjson.NewObject()
	if h != nil {
		for _, k := range h.Keys() {
			v, _ := h.Get(k)
			if strings.EqualFold(k, "x-session-id") {
				if s, ok := v.(string); ok && s != "" {
					return h
				}
			}
			out.Set(k, v)
		}
	}
	out.Set("x-session-id", session)
	return out
}

// subagentRunHeaders: the run's headers, naming its own session when Node's
// request did not.
func subagentRunHeaders(in *SubagentRequest) map[string]string {
	if in.RunID == "" {
		return in.Headers
	}
	for k, v := range in.Headers {
		if strings.EqualFold(k, "x-session-id") && v != "" {
			return in.Headers
		}
	}
	out := make(map[string]string, len(in.Headers)+1)
	for k, v := range in.Headers {
		out[k] = v
	}
	out["x-session-id"] = subagentSessionID(in.ThreadID, in.RunID)
	return out
}
