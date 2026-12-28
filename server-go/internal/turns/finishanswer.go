package turns

// G7 (c), part 1 (PLAN.md "G7 (c)"): finalizeTurn's answer built in Go. A
// Go turn's finish hands Node the outcome, and Node's finalizeTurn builds
// what Go then sends: the generation_completed payload (D3), the turn-end
// context usage and its overflow notice (D3), and the after-turn steps it
// marked due (G5c). Go now builds the same from the outcome and the Node
// state it reads itself (FinishFacts: the channel mapping, the model's
// capabilities, the observed context limits, the entered frame's source
// and cron ids) and compares it with Node's answer:
//
//	[GoFinish] thread …: <part> agrees with Go
//	[GoFinish] mismatch <part>, thread …: <first difference>
//	[GoFinish] thread …: <part> not built in Go (<why>)
//
// Node's answer stays the one sent until a Node-less turn needs Go's (the
// lazy contract). Kill switch ALMA_NODE_GEN_FINISH_ANSWER=1 (or
// ALMA_NODE_GEN_OWNER=1 / ALMA_NODE_GEN_REGISTRY=1): no build.

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"math"
	"os"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// finishAnswerInGo: G7 (c) part 1 is on.
func finishAnswerInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_FINISH_ANSWER") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// FinishFacts is the Node state finalizeTurn's answer reads, as Go reads
// it. A *Why names why a fact is not Go's (the parts reading it are not
// built).
type FinishFacts struct {
	// ChannelMapped: channelMappingService has a mapping of the thread
	// (active or not).
	ChannelMapped bool
	ChannelWhy    string
	// CronFor: the thread's metadata.cronFor is truthy (a cron turn's quiet
	// completion).
	CronFor    bool
	CronForWhy string
	// Window is effectiveContextWindow(modelId, caps.contextWindow) and
	// MaxOut caps.maxOutputTokens (nil: undefined) of
	// resolveModelCapabilities, or WindowWhy.
	Window    float64
	MaxOut    *float64
	WindowWhy string
	// HeartbeatQuiet (G7 (d) step 4): isQuietHeartbeatCompletion of a
	// heartbeat turn's stored reply, as Go read it (nil: not read, the
	// heartbeat completion is not built).
	HeartbeatQuiet *bool
}

// finishAnswer is Go's build of the finish answer's parts.
type finishAnswer struct {
	completed      *jsonx.Object // nil: no completion (or completedWhy)
	completedWhy   string
	usageUpdate    *jsonx.Object
	usageOverflow  *jsonx.Object
	usageWhy       string
	afterTurnSteps []string
	afterTurnWhy   string
}

// usageNums is totalUsage's numbers (nil: undefined).
type usageNums struct {
	present                              bool
	in, out, total, reasoning, cacheRead *float64
}

func readUsageNums(raw []byte) (usageNums, string) {
	var u usageNums
	if len(raw) == 0 || string(raw) == "null" {
		return u, ""
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return u, "totalUsage: bad JSON"
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return u, "a totalUsage that is not an object"
	}
	otd, ok1 := jsonx.AsObject(o.Val("outputTokenDetails"))
	itd, ok2 := jsonx.AsObject(o.Val("inputTokenDetails"))
	if !ok1 || !ok2 {
		return u, "a totalUsage without its token details"
	}
	u.present = true
	for _, f := range []struct {
		dst **float64
		o   *jsonx.Object
		k   string
	}{{&u.in, o, "inputTokens"}, {&u.out, o, "outputTokens"}, {&u.total, o, "totalTokens"}, {&u.reasoning, otd, "reasoningTokens"}, {&u.cacheRead, itd, "cacheReadTokens"}} {
		x, has := f.o.Get(f.k)
		if !has || x == nil {
			continue
		}
		n, isNum := x.(float64)
		if !isNum {
			return usageNums{}, "a totalUsage." + f.k + " that is not a number"
		}
		*f.dst = &n
	}
	return u, ""
}

func setNum(o *jsonx.Object, k string, v *float64) {
	if v != nil {
		o.Set(k, *v)
	}
}

// buildFinishAnswer is finalizeTurn's completedPayload, context usage and
// due after-turn steps for outcome o (captured: turn.capturedStreamError
// was set).
func (t *turn) buildFinishAnswer(o *nodebridge.TurnOutcome, captured bool, facts *FinishFacts) finishAnswer {
	var a finishAnswer
	p := t.p
	u, uwhy := readUsageNums(o.TotalUsage)

	// The after-turn steps, in finalizeTurn's order: didReceive (only with
	// a totalUsage), memory, suggestions, endResources, skill.
	switch {
	case len(o.AfterTurnByGo) == 0:
		a.afterTurnWhy = "none offered"
	case uwhy != "":
		a.afterTurnWhy = uwhy
	default:
		offered := map[string]bool{}
		for _, s := range o.AfterTurnByGo {
			offered[s] = true
		}
		for _, s := range []string{"didReceive", "memory", "suggestions", "endResources", "skill"} {
			if offered[s] && (s != "didReceive" || u.present) {
				a.afterTurnSteps = append(a.afterTurnSteps, s)
			}
		}
	}

	// generation_completed.
	switch {
	case captured || t.isAborted():
		// no completion
	case facts == nil:
		a.completedWhy = "no facts"
	case uwhy != "":
		a.completedWhy = uwhy
	case p.GoEntered == nil:
		a.completedWhy = "not a send Go entered"
	case facts.ChannelWhy != "":
		a.completedWhy = facts.ChannelWhy
	case !o.TraceByGo:
		a.completedWhy = "the turn end reason is Node's (trace)"
	case t.finIngredients == nil || t.finIngredients.PerfOffsetMs == nil || t.finIngredients.GenerationRequestedAt == nil:
		a.completedWhy = "no finalize clocks"
	default:
		e := p.GoEntered
		src, _ := e.Source.(string)
		quiet := false
		if e.HasSource && src == "heartbeat" {
			if facts.HeartbeatQuiet == nil {
				a.completedWhy = "a heartbeat turn (isQuietHeartbeatCompletion)"
				break
			}
			quiet = *facts.HeartbeatQuiet
		}
		// A routine's side thread is never shown, nor is the recovery turn
		// that resumes it after a restart (cron follows that turn).
		if e.HasSource && (src == "cron" || src == "recovery") {
			if facts.CronForWhy != "" {
				a.completedWhy = facts.CronForWhy
				break
			}
			quiet = facts.CronFor
		}
		c := jsonx.NewObject()
		c.Set("threadId", p.ThreadID)
		c.Set("assistantMessageId", o.MessageStorageID)
		if e.HasSource {
			c.Set("source", e.Source)
		}
		if o.AlmaNotificationOverview != nil && *o.AlmaNotificationOverview != "" {
			c.Set("notificationOverview", *o.AlmaNotificationOverview)
		}
		// A chat's turn on a desktop thread it follows by /continue is a channel
		// turn by its source alone (the attached mapping is not counted).
		if src, _ := e.Source.(string); facts.ChannelMapped || (e.HasSource && isChannelSource(src)) {
			c.Set("channelMapped", true)
		}
		if quiet {
			c.Set("quiet", true)
		}
		if e.HasCronRunID {
			c.Set("cronRunId", e.CronRunID)
		}
		if e.HasCronAttemptID {
			c.Set("cronAttemptId", e.CronAttemptID)
		}
		c.Set("model", p.ModelID)
		c.Set("providerId", p.ProviderID)
		if u.present {
			uo := jsonx.NewObject()
			setNum(uo, "inputTokens", u.in)
			setNum(uo, "outputTokens", u.out)
			setNum(uo, "totalTokens", u.total)
			setNum(uo, "reasoningTokens", u.reasoning)
			setNum(uo, "cachedInputTokens", u.cacheRead)
			setNum(uo, "cacheWriteInputTokens", o.CacheWriteInputTokens)
			c.Set("usage", uo)
		}
		c.Set("toolCallsCount", float64(len(o.ToolTimingTracker.Durations)))
		dur := 0.0
		if o.LastStreamAtMs != nil {
			last := *o.LastStreamAtMs - *t.finIngredients.PerfOffsetMs
			dur = mathRound(last - *t.finIngredients.GenerationRequestedAt)
		}
		c.Set("durationMs", dur)
		if o.TurnEndReason != nil {
			c.Set("turnEndReason", *o.TurnEndReason)
		}
		a.completed = c
	}

	// The context usage (resolveModelCapabilities' .then).
	switch {
	case facts == nil:
		a.usageWhy = "no facts"
	case uwhy != "":
		a.usageWhy = uwhy
	case facts.WindowWhy != "":
		a.usageWhy = facts.WindowWhy
	case u.in == nil:
		a.usageWhy = "no inputTokens (the estimate is Node's)"
	default:
		w := facts.Window
		out, cache := 0.0, 0.0
		if u.out != nil {
			out = *u.out
		}
		if u.cacheRead != nil {
			cache = *u.cacheRead
		}
		tokens := computeTotalContextTokens(*u.in, out, cache)
		ovIn, ovOut, ovCache := *u.in, out, cache
		if o.ACPContextTokens > 0 {
			tokens = float64(o.ACPContextTokens)
			ovIn, ovOut, ovCache = tokens, 0, 0
		}
		a.usageUpdate = contextUsageUpdate(p.ThreadID, tokens, w)
		enabled := false
		if v, err := jsonx.Parse(p.AutoCompactSettings); err == nil {
			if so, ok := jsonx.AsObject(v); ok {
				enabled = jsonx.Truthy(so.Val("enabled"))
			}
		}
		if enabled && isOverflowJS(ovIn, ovOut, ovCache, w, facts.MaxOut) {
			ov := jsonx.NewObject()
			ov.Set("threadId", p.ThreadID)
			ov.Set("totalTokens", tokens)
			ov.Set("contextWindow", w)
			ov.Set("willCompactOnNextRequest", true)
			a.usageOverflow = ov
		}
	}
	return a
}

// isOverflowJS is token-counter.ts isOverflow (auto compaction on).
func isOverflowJS(in, out, cache, window float64, outputLimit *float64) bool {
	if window == 0 {
		return false
	}
	count := computeTotalContextTokens(in, out, cache)
	limit := float64(outputTokenMax)
	if outputLimit != nil {
		limit = *outputLimit
	}
	reserve := math.Min(limit, outputTokenMax)
	if reserve == 0 || math.IsNaN(reserve) {
		reserve = outputTokenMax
	}
	return count > window-reserve
}

// finishCompare logs one part's comparison.
func finishCompare(threadID, part string, goVal *jsonx.Object, why string, node []byte) {
	if why != "" {
		log.Printf("[GoFinish] thread %s: %s not built in Go (%s)", threadID, part, why)
		return
	}
	var a []byte
	if goVal != nil {
		a = jsonx.Marshal(goVal)
	}
	var b []byte
	if len(node) > 0 && string(node) != "null" {
		v, err := jsonx.Parse(node)
		if err != nil {
			log.Printf("[GoFinish] mismatch %s, thread %s: Node's is not JSON", part, threadID)
			return
		}
		b = jsonx.Marshal(v)
	}
	if bytes.Equal(a, b) {
		log.Printf("[GoFinish] thread %s: %s agrees with Go", threadID, part)
		return
	}
	log.Printf("[GoFinish] mismatch %s, thread %s: %s", part, threadID, finishDiff(a, b))
}

func finishDiff(a, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	clip := func(s []byte) string { return string(s[i:min(len(s), i+80)]) }
	return fmt.Sprintf("at %d: go %q, node %q", i, clip(a), clip(b))
}

// checkFinishAnswer compares Go's build of the finish answer with Node's
// (resp), for a finish whose end state Node left to Go.
func (t *turn) checkFinishAnswer(ctx context.Context, o *nodebridge.TurnOutcome, captured bool, resp *nodebridge.TurnFinishResponse, err error) {
	if !finishAnswerInGo() || o == nil || err != nil || resp == nil || resp.Aborted || resp.EndState == "" || t.nodeLess() {
		return // a Node-less turn's answer is Go's build (localfinish.go)
	}
	var facts *FinishFacts
	if f := t.r.FinishFacts; f != nil {
		facts = f(ctx, t.p)
	}
	a := t.buildFinishAnswer(o, captured, facts)
	tid := t.p.ThreadID
	if o.CompletedByGo {
		finishCompare(tid, "completed", a.completed, a.completedWhy, resp.Completed)
		if resp.ContextUsage != nil {
			finishCompare(tid, "context usage", a.usageUpdate, a.usageWhy, resp.ContextUsage.Update)
			if a.usageWhy == "" {
				finishCompare(tid, "context overflow", a.usageOverflow, "", resp.ContextUsage.Overflow)
			}
		}
	}
	if len(o.AfterTurnByGo) > 0 {
		var node []any
		if resp.AfterTurn != nil {
			if resp.AfterTurn.MessageID != o.MessageStorageID && a.afterTurnWhy == "" {
				log.Printf("[GoFinish] mismatch after turn, thread %s: message %q, Node's %q", tid, o.MessageStorageID, resp.AfterTurn.MessageID)
				return
			}
			for _, s := range resp.AfterTurn.Steps {
				node = append(node, s)
			}
		}
		var mine *jsonx.Object
		if len(a.afterTurnSteps) > 0 {
			mine = jsonx.NewObject()
			l := make([]any, len(a.afterTurnSteps))
			for i, s := range a.afterTurnSteps {
				l[i] = s
			}
			mine.Set("steps", l)
		}
		var nb []byte
		if len(node) > 0 {
			no := jsonx.NewObject()
			no.Set("steps", node)
			nb = jsonx.Marshal(no)
		}
		finishCompare(tid, "after turn", mine, a.afterTurnWhy, nb)
	}
}
