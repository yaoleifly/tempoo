package server

// G179: the personal agent's turns started in Go: a dispatched or resumed
// run's, a routed notification's, a webhook's, an approved request's and
// the follow-up nudge. server.ts' personal host startTurn steers a running
// turn, else picks the model (resolveAutomatedTurnModel(threadId,
// 'Personal', model) || model) and awaits generateChatResponse(threadId,
// usable, userTurn(text), {source, userMessageMetadata: metadata}): a Node
// round trip for every turn, and a wake while Node slept. Go now starts the
// same generate_response through Threads.StartTurn, so the idle driver runs
// it Node-less (threads' idleSources hold the personal sources) or Node's
// handler takes it as it takes a client's send, and waits for the turn to
// end as the op did. A busy thread whose Node-less turn is running takes
// the text as a steer in Go (G393, SteerSend: the steerActiveGeneration
// branch); a turn Go does not hold, a model Go does not pick, or a send
// StartTurn does not take still goes to Node's op.
// ALMA_NODE_PERSONAL_START_TURN=1 leaves them all to Node.

import (
	"context"
	"database/sql"
	"log"
	"os"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/personal"
)

const personalStartNodeKey = "ALMA_NODE_PERSONAL_START_TURN"

// personalStartPoll and personalStartCap bound the wait for a started
// turn's end (the op returned when generateChatResponse did).
var (
	personalStartPoll = 200 * time.Millisecond
	personalStartCap  = 24 * time.Hour
)

// personalStart is the startTurn op's inputs Go reads, so a test can fake
// them.
type personalStart struct {
	controls  func() bool
	db        func() *sql.DB
	pick      func(ctx context.Context, db *sql.DB, threadID, preferred string) (model string, standIn, ok bool)
	startTurn func(threadID string, frame []byte) (claim string, sent, busy bool)
	busy      func(threadID string) bool
	steer     func(frame []byte) (served, live bool) // nil: Node steers
	sleep     func(time.Duration)
	now       func() time.Time
}

func (s *Server) personalStartTurnGo(h *personal.NodeHost) {
	if os.Getenv(personalStartNodeKey) == "1" || s.Threads == nil {
		return
	}
	p := personalStart{
		controls: func() bool { return s.Threads.Controls() && s.Threads.Gen() != nil },
		db:       s.DB,
		pick: func(ctx context.Context, db *sql.DB, threadID, preferred string) (string, bool, bool) {
			thread, ok := readThreadSendRow(ctx, db, threadID)
			if !ok || thread == nil {
				return "", false, false
			}
			model, standIn, why := s.automatedTurnPick(ctx, db, threadID, "Personal", preferred, thread.model)
			if why != "" {
				log.Printf("[Personal] thread %s: model pick goes to Node (%s)", threadID, why)
				return "", false, false
			}
			return model, standIn, true
		},
		startTurn: s.Threads.StartTurn,
		busy:      s.Threads.Busy,
		steer:     s.Threads.SteerSend,
		sleep:     time.Sleep,
		now:       time.Now,
	}
	h.GoStartTurn = p.start
	h.GoStopGeneration = s.Threads.StopIdle // G181: threads/stopidle.go
}

// start is NodeHost.GoStartTurn: ok false, nothing started, asks Node;
// its error then says why (G375: httpx.DeferBecause, for the wake reason).
func (p personalStart) start(ctx context.Context, threadID, model, text, source string, meta *jsonx.Object, reasoningEffort string) (bool, error) {
	if threadID == "" {
		return false, httpx.DeferBecause("no thread id")
	}
	if !p.controls() {
		return false, httpx.DeferBecause("turns not run in Go")
	}
	db := p.db()
	if db == nil {
		return false, httpx.DeferBecause("no database")
	}
	if p.busy(threadID) {
		// A running turn takes it as a steer: no wait, as the op returned.
		if p.steer != nil {
			if served, _ := p.steer(personalSteerFrame(threadID, text, source, meta)); served {
				log.Printf("[Personal] thread %s: %s text steered into the running turn from Go", threadID, source)
				return true, nil
			}
		}
		return false, httpx.DeferBecause("thread busy, Node steers")
	}
	usable, standIn, ok := p.pick(ctx, db, threadID, model)
	if !ok {
		return false, httpx.DeferBecause("model pick")
	}
	if usable == "" {
		usable = model
	}
	if usable == "" {
		return false, httpx.DeferBecause("no model")
	}
	claim, sent, _ := p.startTurn(threadID, personalTurnFrame(threadID, usable, standIn, text, source, meta, reasoningEffort))
	if !sent {
		return false, httpx.DeferBecause("send not taken")
	}
	log.Printf("[Personal] thread %s: %s turn started from Go (claim %s, model %s)", threadID, source, claim, usable)
	deadline := p.now().Add(personalStartCap)
	for p.now().Before(deadline) && ctx.Err() == nil {
		p.sleep(personalStartPoll)
		if !p.busy(threadID) {
			break
		}
	}
	return true, nil
}

// personalTurnFrame is the generate_response of generateChatResponse(
// threadId, model, userTurn(text), {source, userMessageMetadata: metadata}).
func personalTurnFrame(threadID, model string, standIn bool, text, source string, meta *jsonx.Object, reasoningEffort string) []byte {
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	um := jsonx.NewObject()
	um.Set("role", "user")
	um.Set("parts", []any{part})
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	setStandIn(data, standIn)
	data.Set("userMessage", um)
	if source != "" {
		data.Set("source", source)
	}
	if meta != nil {
		data.Set("userMessageMetadata", meta.Clone())
	}
	if reasoningEffort != "" {
		data.Set("reasoningEffort", reasoningEffort)
	}
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	return jsonx.Marshal(frame)
}

// personalSteerFrame is steerActiveGeneration(threadId, userTurn(text),
// metadata) as a steer frame. Its source only keeps the main conversation
// from forking (the op steers, it never forks): the row is not given it.
func personalSteerFrame(threadID, text, source string, meta *jsonx.Object) []byte {
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	um := jsonx.NewObject()
	um.Set("role", "user")
	um.Set("parts", []any{part})
	if source == "" {
		source = "personal"
	}
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("userMessage", um)
	data.Set("source", source)
	if meta != nil {
		data.Set("userMessageMetadata", meta.Clone())
	}
	frame := jsonx.NewObject()
	frame.Set("type", "steer_generation")
	frame.Set("data", data)
	return jsonx.Marshal(frame)
}
