package threads

// Request build R7b1 (PLAN.md "R7b"): a Go turn's three pre-turn analyses —
// auto tool selection, the memory retrieval, auto skill selection — are
// asked of Go in one frame on the bridge socket instead of one Node→Go HTTP
// call each (/__alma_go/tool-analysis, /memory-retrieval, /skill-analysis).
// Node's prepareTurnRequest sends
//
//	{"type":"__alma_go","op":"turn_analyses","reqId":"…","threadId":"…",
//	 "tools"?:<tool-analysis body>,"memory"?:<memory-retrieval body>,
//	 "skills"?:<skill-analysis body>}
//
// with a section for each analysis Go runs (Node keeps a plugin tool model,
// and an analysis it does not run at all, to itself). Go runs them in
// parallel, pushes each one's progress as Node's broadcast
// (tool_analysis_progress {threadId, stage, message, selectedTools?},
// memory_retrieval_progress {…, retrievedMemories?, noEmbeddingModel?,
// error?}, skill_analysis_progress {…, selectedSkills?}), caps each as
// prepareTurnRequest does (its "… timed out" broadcast): the memory
// retrieval at 30 s (PRE_TURN_ANALYSIS_TIMEOUT_MS), the tool and skill
// picks at the frame's "waitMs":{"tools":ms,"skills":ms}, 2 s without one
// (ANALYSIS_HEAD_START_MS, electron/pre-turn-analysis.ts: the reply no
// longer waits on the tool model, X: @Xezn_w), and answers, after all of
// those broadcasts,
//
//	{"type":"__alma_go","op":"turn_analyses_done","reqId":"…",
//	 "<section>":{"result":…}|{"fallback":"…"}|{"timeout":true}, …}
//
// A fallback: Go did not run it, Node does (as after the HTTP calls' fallback).

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// TurnAnalysesEnv tells the Node child Go runs a Go turn's analyses (turn_analyses).
const TurnAnalysesEnv = "ALMA_GO_TURN_ANALYSES"

// TurnAnalysesEnabled: R7b1's kill switch is ALMA_NODE_GEN_ANALYSES=1 (and
// ALMA_NODE_GEN_OWNER / ALMA_NODE_GEN_REGISTRY, which keep the whole
// generation Node's).
func TurnAnalysesEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_ANALYSES") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// TurnAnalysesChildEnv sets TurnAnalysesEnv=1 when Go streams turns and R7b1 is on.
func TurnAnalysesChildEnv(env []string, goTurns bool) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, TurnAnalysesEnv+"=") {
			out = append(out, kv)
		}
	}
	if goTurns && TurnAnalysesEnabled() {
		out = append(out, TurnAnalysesEnv+"=1")
	}
	return out
}

// AnalysisRunner runs one analysis of a request body and emits its NDJSON
// events (toolanalysis.Bridge.Run / RunSkills, memories.Service.RunRetrieval).
type AnalysisRunner func(ctx context.Context, raw []byte, emit func(*jsonx.Object))

// TurnAnalyses are the runners of turn_analyses' sections; a nil one is a fallback.
type TurnAnalyses struct {
	Tools, Memory, Skills AnalysisRunner
	// OnDone (G7 step 4.2c), when set, gets each answer of a frame that
	// names a prepareId before Node does (turnprep keeps it for the turn_run).
	OnDone func(prepareID, threadID string, answers *jsonx.Object)
	// Shadow (G7d step 5), when set, gets each frame before its sections
	// run (Go builds the same sections and compares; logs only).
	Shadow func(threadID string, in *jsonx.Object)
}

// analysisSection is one turn_analyses section: its broadcast, the progress
// list it carries and the timeout message.
type analysisSection struct {
	key, broadcast, list, timedOut string
}

var analysisSections = []analysisSection{
	{"tools", "tool_analysis_progress", "selectedTools", "Tool analysis timed out"},
	{"memory", "memory_retrieval_progress", "retrievedMemories", "Memory retrieval timed out"},
	{"skills", "skill_analysis_progress", "selectedSkills", "Skill analysis timed out"},
}

// preTurnAnalysisTimeout is PRE_TURN_ANALYSIS_TIMEOUT_MS; tests shorten it.
var preTurnAnalysisTimeout = 30 * time.Second

// analysisHeadStart is ANALYSIS_HEAD_START_MS: how long the reply waits for
// the tool and skill picks when the frame does not say (the idle driver's).
// The picks are a head start (everyday tools, ToolSearch and <other_skills>
// cover a turn without them); a reply used to wait on them for up to the
// full cap, every turn. Tests shorten it.
var analysisHeadStart = 2 * time.Second

// HeadStartMs is headStartMs (electron/pre-turn-analysis.ts): the head
// start the user set in settings.chat.autoSelectWaitSeconds, clamped to
// 1..30 s; anything else is ANALYSIS_HEAD_START_MS. 2 s was too short for a
// slow tool model or provider (Discord: jujuxia).
func HeadStartMs(seconds any) float64 {
	v, ok := seconds.(float64)
	if !ok || v <= 0 || v != v || v > 1e300 {
		return 2000
	}
	return float64(int64(min(max(v, 1), preTurnAnalysisTimeout.Seconds())*1000 + 0.5))
}

// sectionWait is how long section key may run: the memory retrieval the full
// cap; tools and skills the frame's waitMs[key] (a positive number of ms, at
// most the cap), else analysisHeadStart.
func sectionWait(in *jsonx.Object, key string) time.Duration {
	if key == "memory" {
		return preTurnAnalysisTimeout
	}
	if w, ok := jsonx.AsObject(in.Val("waitMs")); ok {
		if ms, isNum := w.Val(key).(float64); isNum && ms > 0 {
			d := time.Duration(ms * float64(time.Millisecond))
			return min(d, preTurnAnalysisTimeout)
		}
	}
	return min(analysisHeadStart, preTurnAnalysisTimeout)
}

func (a *TurnAnalyses) runner(key string) AnalysisRunner {
	switch key {
	case "tools":
		return a.Tools
	case "memory":
		return a.Memory
	case "skills":
		return a.Skills
	}
	return nil
}

// onTurnAnalyses runs one turn_analyses off the upstream read goroutine.
func (s *Service) onTurnAnalyses(msg []byte) {
	v, err := jsonx.Parse(msg)
	in, ok := jsonx.AsObject(v)
	reqID, _ := in.Val("reqId").(string)
	threadID, _ := in.Val("threadId").(string)
	if err != nil || !ok || reqID == "" || threadID == "" {
		log.Printf("[turn-analyses] bad turn_analyses frame: %v", err)
		return
	}
	if s.Analyses != nil && s.Analyses.Shadow != nil {
		go s.Analyses.Shadow(threadID, in)
	}
	go func() {
		out := s.runTurnAnalyses(threadID, in, func(ctx context.Context, typ string, data *jsonx.Object) error {
			// The envelope is a struct (encoding/json), which writes a
			// *jsonx.Object as {}: hand it the jsonx text.
			return s.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
		})
		if id, _ := in.Val("prepareId").(string); id != "" && s.Analyses != nil && s.Analyses.OnDone != nil {
			s.Analyses.OnDone(id, threadID, out)
		}
		frame := jsonx.NewObject()
		frame.Set("type", "__alma_go")
		frame.Set("op", "turn_analyses_done")
		frame.Set("reqId", reqID)
		for _, k := range out.Keys() {
			frame.Set(k, out.Val(k))
		}
		ctx, cancel := context.WithTimeout(context.Background(), rowInsertTimeout)
		defer cancel()
		if err := s.Channel.SendUpstream(ctx, jsonx.Marshal(frame)); err != nil {
			log.Printf("[turn-analyses] turn_analyses_done %s: %v", reqID, err)
		}
	}()
}

// runTurnAnalyses runs in's sections in parallel, pushing their progress,
// and returns each one's answer once all have one.
func (s *Service) runTurnAnalyses(threadID string, in *jsonx.Object, push func(ctx context.Context, typ string, data *jsonx.Object) error) *jsonx.Object {
	type answer struct {
		key string
		val *jsonx.Object
	}
	var (
		wg      sync.WaitGroup
		pushMu  sync.Mutex // one section's broadcasts stay in order
		answers = make([]answer, 0, len(analysisSections))
		ansMu   sync.Mutex
		ran     []string
	)
	for _, sec := range analysisSections {
		body := in.Val(sec.key)
		if body == nil {
			continue
		}
		ran = append(ran, sec.key)
		wg.Add(1)
		go func() {
			defer wg.Done()
			val := s.runAnalysisSection(threadID, sec, body, sectionWait(in, sec.key), &pushMu, push)
			ansMu.Lock()
			answers = append(answers, answer{sec.key, val})
			ansMu.Unlock()
		}()
	}
	wg.Wait()
	out := jsonx.NewObject()
	for _, sec := range analysisSections { // a fixed key order
		for _, a := range answers {
			if a.key == sec.key {
				out.Set(a.key, a.val)
			}
		}
	}
	log.Printf("[turn-analyses] %s analyzed in Go %v", threadID, ran)
	return out
}

// runAnalysisSection runs one section under the pre-turn cap.
func (s *Service) runAnalysisSection(threadID string, sec analysisSection, body any, wait time.Duration, pushMu *sync.Mutex, push func(ctx context.Context, typ string, data *jsonx.Object) error) *jsonx.Object {
	answer := func(k string, v any) *jsonx.Object {
		o := jsonx.NewObject()
		o.Set(k, v)
		return o
	}
	var run AnalysisRunner
	if s.Analyses != nil {
		run = s.Analyses.runner(sec.key)
	}
	if run == nil {
		return answer("fallback", "off")
	}
	rest, rests := pickRestKey(sec.key, body, wait)
	if rests && s.pickRests.resting(rest) {
		return answer("timeout", true)
	}
	// The section's model calls name the turn's chat as x-session-id, as
	// Node's analyses inside prepareTurnRequest's runInLlmSession do.
	ctx, cancel := context.WithCancel(toolgen.WithSession(context.Background(), threadID))
	defer cancel()
	var (
		mu       sync.Mutex
		timedOut bool
		final    *jsonx.Object
	)
	broadcast := func(data *jsonx.Object) {
		pctx, pcancel := context.WithTimeout(context.Background(), rowInsertTimeout)
		defer pcancel()
		if err := push(pctx, sec.broadcast, data); err != nil {
			log.Printf("[turn-analyses] %s %s: %v", threadID, sec.broadcast, err)
		}
	}
	emit := func(ev *jsonx.Object) {
		mu.Lock()
		defer mu.Unlock()
		if timedOut || final != nil {
			return
		}
		switch ev.Val("type") {
		case "progress":
			data := jsonx.NewObject()
			data.Set("threadId", threadID)
			data.Set("stage", ev.Val("stage"))
			data.Set("message", ev.Val("message"))
			if l := ev.Val(sec.list); l != nil {
				data.Set(sec.list, l)
			}
			// Why a memory search found nothing, or only by words: the app
			// says it once and in Settings → Memory.
			for _, k := range []string{"noEmbeddingModel", "error"} {
				if v := ev.Val(k); v != nil {
					data.Set(k, v)
				}
			}
			pushMu.Lock()
			broadcast(data)
			pushMu.Unlock()
		case "result":
			final = answer("result", ev.Val("result"))
		case "fallback":
			reason, _ := ev.Val("reason").(string)
			final = answer("fallback", reason)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx, jsonx.Marshal(body), emit)
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
		mu.Lock()
		defer mu.Unlock()
		if final == nil { // ended with neither: Node's would have thrown (→ null)
			return answer("fallback", "no result")
		}
		if rests {
			s.pickRests.outcome(rest, false)
		}
		return final
	case <-timer.C:
		mu.Lock()
		if final != nil { // it answered as the cap fired
			f := final
			mu.Unlock()
			return f
		}
		timedOut = true
		mu.Unlock()
		if rests {
			s.pickRests.outcome(rest, true)
		}
		log.Printf("[turn-analyses] %s: %s timed out after %s, continuing without it", threadID, sec.key, wait)
		data := jsonx.NewObject()
		data.Set("threadId", threadID)
		data.Set("stage", "ready")
		data.Set("message", sec.timedOut)
		data.Set(sec.list, []any{})
		pushMu.Lock()
		broadcast(data)
		pushMu.Unlock()
		return answer("timeout", true)
	}
}

// RunAnalyses runs a turn_analyses Go built itself (the idle driver,
// server/idledrive.go): the sections' progress is broadcast as for Node's
// frame, and the answers come back instead of going upstream.
func (s *Service) RunAnalyses(threadID string, in *jsonx.Object) *jsonx.Object {
	return s.runTurnAnalyses(threadID, in, func(ctx context.Context, typ string, data *jsonx.Object) error {
		return s.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
	})
}
