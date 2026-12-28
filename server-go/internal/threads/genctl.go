package threads

// go-bridge(turns) B24: the generation registry and the controls Go serves.
//
// With ALMA_GO_TURNS=1 the service keeps the registry of running generations
// (genreg): Node mirrors every activeGenerations change over the bridge
// ({op:"gen"}), and turn_run hands an entry to Go. A client's stop_generation
// or steer for a thread whose generation a Go turn owns is served here,
// against Node's state through the turn bridge:
//
//   stop:  hold the runner's stop gate; Node closes the turn's tool context
//          (abort, registry, processes — tool-context/close); Go writes
//          is_generating=0 and broadcasts thread_generating(false) and
//          generation_stopped through Node's ordered fan-out; Node settles
//          the stopped rows (tool-context/close settle) and releases the
//          turn. The gate opens when the client's queued frames have reached
//          Node, so the runner's late stopped row lands where Node's own
//          stream loop would put it.
//   steer: Node queues it into the turn (steerActiveGeneration) or hands it
//          back; B27: Node's steering row is inserted by Go's msgtree with
//          the parent read from the path inside the transaction.
//   supersede (B27): a retry / edit / regenerate claimed as supersede while
//          the Go turn runs: hold the runner's stop gate; Node runs
//          stopGeneration(threadId, {superseded:true}) at once
//          (tool-context/close supersede: no isGenerating write, no
//          broadcast) and holds the turn's release until the new turn
//          registers; Go aborts the runner and forwards the frame with
//          "superseded" so prepareTurn does not stop it again.
//
// Anything Go cannot serve (the turn is not live any more, Node's path differs,
// the bridge failed) goes to Node unchanged: Node's handler is the fallback for
// every frame. Each client's frames keep their order: while one of them is
// being served, the ones after it wait in the client's queue.

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/wshub"
)

// ControlBridge is the Node side of the controls (*nodebridge.Client).
type ControlBridge interface {
	TurnToolContextClose(ctx context.Context, req nodebridge.TurnToolContextCloseRequest) (*nodebridge.TurnToolContextCloseResponse, error)
	TurnSteeringAdd(ctx context.Context, turnID string, add nodebridge.TurnSteeringAdd) (*nodebridge.TurnSteeringAddResponse, error)
}

// StopHolder is the part of the turn runner a Go-served stop needs.
type StopHolder interface {
	HoldStop(turnID string) (release func(), ok bool)
	Abort(turnID string)
	// StopGate (lifecycle slice C, turns/finwindow.go) is asked before the
	// stop: "waited" = the turn was in its finalize window and has finished
	// (the stop is Node's idle reset now); "claimed" / "gone" = go ahead.
	StopGate(turnID string) string
}

// stopGateWaited is turns.StopGateWaited.
const stopGateWaited = "waited"

// Controls enables the registry and the Go-served controls.
type Controls struct {
	Gen    *genreg.Registry
	Bridge ControlBridge
	Runner StopHolder
	DB     func() *sql.DB
	// PersonalMain (G4b) is the personal agent's main thread ("" for none);
	// known=false when Go does not hold the agent Node runs.
	PersonalMain func(ctx context.Context) (id string, known bool)
	// TurnModel is the model a turn that goes on with the chat runs on, and
	// whether it stands in for the chat's own ("" = no answer); nil = the
	// chat's own.
	TurnModel func(ctx context.Context, threadID string) (model string, standIn bool)
	// PluginGate (G6b, idlestop.go's pluginGate) reports whether a plugin
	// may take part in a turn on model (plugins.Set.TouchesTurn); nil = no
	// answer.
	PluginGate func(ctx context.Context, model string) bool
	// StopSubagents cancels the subagent runs Go drives that the thread
	// started (turns.StopThreadSubagents); nil = none.
	StopSubagents func(threadID string) []string
	// UserStopped hears of the user's Stop in a thread; not of a stop that
	// makes way for a new turn (goesOn), nor of a scheduled task's. It must
	// not block. nil = nobody listens.
	UserStopped func(threadID string)
}

const controlTimeout = 15 * time.Second

// EnableControls turns the registry and the Go-served controls on (TURNS mode).
func (s *Service) EnableControls(c *Controls) {
	s.ctl = c
	c.Gen.OnChange = s.publishGen // B28 (genmirror.go)
}

// Gen returns the registry (nil when the controls are off).
func (s *Service) Gen() *genreg.Registry {
	if s.ctl == nil {
		return nil
	}
	return s.ctl.Gen
}

// Busy reports whether the registry holds a running generation for the
// thread, either owner, or a send Go forwarded whose prepare has not ended
// (B26 claim): B22's rollback and switch-version defer to Node then.
func (s *Service) Busy(threadID string) bool {
	return s.ctl != nil && s.ctl.Gen.Busy(threadID)
}

// BeginWrite (B30) opens a Go write on an idle thread: false when it is Busy
// (or the controls are off). A claimed send's forward waits until end.
func (s *Service) BeginWrite(threadID string) (end func(), ok bool) {
	if s.ctl == nil {
		return nil, false
	}
	return s.ctl.Gen.BeginWrite(threadID)
}

// BusyIDs is every thread Busy holds, sorted (nil when the controls are off).
func (s *Service) BusyIDs() []string {
	if s.ctl == nil {
		return nil
	}
	return s.ctl.Gen.BusyIDs()
}

type clientFrame struct {
	Type string `json:"type"`
	Data struct {
		ThreadID               string          `json:"threadId"`
		ExpectedCronGeneration json.RawMessage `json:"expectedCronGeneration"`
		UserMessage            json.RawMessage `json:"userMessage"`
		UserMessageMetadata    json.RawMessage `json:"userMessageMetadata"`
		RetryOfMessageID       json.RawMessage `json:"retryOfMessageId"`
		ReplaceMessageID       json.RawMessage `json:"replaceMessageId"`
		Regenerate             json.RawMessage `json:"regenerate"`
		Source                 json.RawMessage `json:"source"`
	} `json:"data"`
}

// truthy is JS truthiness for a JSON value (absent, null, false, 0, "" are false).
func truthy(v json.RawMessage) bool {
	switch string(v) {
	case "", "null", "false", "0", `""`:
		return false
	}
	return true
}

// controlOf returns the frame's control kind and thread when Go may serve it:
// a plain stop, a user message that would fold into the running turn, or
// (B27) a retry / edit / regenerate that supersedes it — that one only with
// its claim's supersede decision (decision; "" = none).
func controlOf(msg []byte, decision string) (kind string, f *clientFrame) {
	var cf clientFrame
	if json.Unmarshal(msg, &cf) != nil || cf.Data.ThreadID == "" {
		return "", nil
	}
	switch cf.Type {
	case "stop_generation":
		if truthy(cf.Data.ExpectedCronGeneration) {
			// G27: Go serves it only for the Node-less cron turn it names
			// (cronStopTurn); else Node's handler matches it.
			return "cronstop", &cf
		}
		return "stop", &cf
	case "steer_generation", "generate_response":
		branch := truthy(cf.Data.RetryOfMessageID) || truthy(cf.Data.ReplaceMessageID) || string(cf.Data.Regenerate) == "true"
		if branch && decision == genreg.DecisionSupersede && !truthy(cf.Data.Source) {
			return "supersede", &cf
		}
		// shouldAttemptSteerFold; a frame with a source (channels, the
		// personal agent) keeps Node's own path.
		if !truthy(cf.Data.UserMessage) || truthy(cf.Data.RetryOfMessageID) || truthy(cf.Data.ReplaceMessageID) || truthy(cf.Data.Source) {
			return "", nil
		}
		return "steer", &cf
	}
	return "", nil
}

// queueDup queues a repeated send behind the frames the client is being
// served, so it cannot overtake its own original; false = forward it now.
func (s *Service) queueDup(st *clientState, msg []byte) bool {
	if s.ctl == nil || st == nil {
		return false
	}
	st.qmu.Lock()
	defer st.qmu.Unlock()
	if !st.busy {
		return false
	}
	st.q = append(st.q, queued{msg: msg, dup: true})
	return true
}

// intercept queues the frame when the client is being served, or starts
// serving it when it is a control for a Go turn. false = forward it now.
func (s *Service) intercept(st *clientState, id string, msg []byte, cl claimRef) bool {
	if s.ctl == nil {
		return false
	}
	awake := s.awakeSend(msg, cl) // G236 (awaketurn.go)
	st.qmu.Lock()
	if st.busy {
		if tid := s.prepStopOf(msg); tid != "" && len(st.q) == 0 {
			// A stop of the send being prepared (G236): served now, as
			// the idle driver's heldStop serves it; nothing queued
			// before it is overtaken.
			st.qmu.Unlock()
			go s.stopPrep(tid)
			return true
		}
		st.q = append(st.q, queued{msg: msg, claim: cl})
		st.qmu.Unlock()
		return true
	}
	kind, f := controlOf(msg, cl.Decision)
	if kind == "cronstop" && s.cronStopTurn(f.Data.ThreadID, f.Data.ExpectedCronGeneration) == "" {
		kind = ""
	}
	// G6a: a stop with no generation is served in Go too (idlestop.go).
	if !awake && (kind == "" || !(s.ctl.Gen.GoOwned(f.Data.ThreadID) || kind == "stop" && (s.idleStop(f.Data.ThreadID) || s.preparing(f.Data.ThreadID)))) {
		st.qmu.Unlock()
		return false
	}
	st.busy = true
	st.q = append(st.q, queued{msg: msg, claim: cl})
	st.qmu.Unlock()
	go s.drain(st, id)
	return true
}

// drain serves or forwards the client's queued frames in order. Once the queue
// is empty and Node has handled what was forwarded, the stop gates it holds
// open.
func (s *Service) drain(st *clientState, id string) {
	for {
		st.qmu.Lock()
		if len(st.q) == 0 {
			holds := st.holds
			if len(holds) > 0 {
				// Node handles the forwarded frames first; recheck after.
				st.holds = nil
				st.qmu.Unlock()
				ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
				if err := s.Fence(ctx); err != nil {
					log.Printf("[genctl] fence: %v", err)
				}
				cancel()
				for _, release := range holds {
					release()
				}
				continue
			}
			st.busy = false
			st.qmu.Unlock()
			return
		}
		next := st.q[0]
		st.q = st.q[1:]
		st.qmu.Unlock()
		if next.dup {
			s.forward(st.c, id, next.msg, claimRef{})
			continue
		}
		switch s.serve(st, id, next) {
		case served:
			if next.claim.ID != "" {
				s.sends.claimEnded(next.claim.ID, "served in Go")
				s.ctl.Gen.Release(next.claim.ID, "served in Go")
			}
		case notServed:
			s.forward(st.c, id, next.msg, next.claim)
		}
	}
}

// serveResult is what serve did with a frame.
type serveResult int

const (
	notServed serveResult = iota // Node's handler must run it
	served                       // served in Go (its claim is released here)
	forwarded                    // Go did its part and forwarded it (Node's claim_end releases it)
)

// serve serves one frame in Go.
func (s *Service) serve(st *clientState, id string, q queued) serveResult {
	kind, f := controlOf(q.msg, q.claim.Decision)
	if kind == "" {
		if s.awakeSend(q.msg, q.claim) {
			s.awakeTurn(st, id, q.msg, q.claim) // G326: an edit, a retry or a regenerate with Node up
			return forwarded
		}
		return notServed
	}
	turnID, ok := s.ctl.Gen.GoTurn(f.Data.ThreadID)
	if !ok {
		if kind == "steer" && s.awakeSend(q.msg, q.claim) {
			s.awakeTurn(st, id, q.msg, q.claim) // G236: the claim ends with the turn's start or Node's claim_end
			return forwarded
		}
		if kind == "stop" && s.idleStop(f.Data.ThreadID) && s.serveIdleStop(f.Data.ThreadID) {
			return served
		}
		if kind == "stop" && s.stopPrep(f.Data.ThreadID) {
			return served // G7 (d) (idleprep.go)
		}
		return notServed
	}
	var done bool
	switch kind {
	case "stop":
		done = s.serveStop(st, f.Data.ThreadID, turnID)
	case "cronstop":
		if s.cronStopTurn(f.Data.ThreadID, f.Data.ExpectedCronGeneration) == turnID {
			done = s.serveStop(st, f.Data.ThreadID, turnID)
		}
	case "steer":
		done = s.serveSteer(f, turnID)
	case "supersede":
		if s.serveSupersede(st, id, q, f.Data.ThreadID, turnID) {
			return forwarded
		}
	}
	if done {
		return served
	}
	return notServed
}

// serveSupersede executes the supersede Go decided (B27), then forwards the
// send with "superseded" so Node's prepareTurn starts the new turn without
// stopping the old one again. false = nothing was done: forward it as is.
func (s *Service) serveSupersede(st *clientState, id string, q queued, threadID, turnID string) bool {
	if s.ctl.Runner.StopGate(turnID) == stopGateWaited {
		return false // it finished in its finalize window: Node's prepareTurn starts the new turn
	}
	release, ok := s.ctl.Runner.HoldStop(turnID)
	if !ok {
		return false // the runner returned: Node's prepareTurn supersedes as before
	}
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	res, err := s.closeTurn(ctx, threadID, nodebridge.TurnToolContextCloseRequest{TurnID: turnID, Reason: "supersede"})
	if err != nil || !res.Stopped {
		release()
		if err != nil {
			log.Printf("[genctl] thread %s: supersede of go turn %s: %v — Node executes it", threadID, turnID, err)
		}
		return false
	}
	// Node aborted the turn's controller; stop the stream here too.
	s.ctl.Runner.Abort(turnID)
	st.qmu.Lock()
	st.holds = append(st.holds, release)
	st.qmu.Unlock()
	log.Printf("[genctl] thread %s: supersede of go turn %s executed by Go (claim %s)", threadID, turnID, q.claim.ID)
	env := envelope{Op: "message", ClientID: id, Payload: string(q.msg), ClaimID: q.claim.ID, Decision: q.claim.Decision,
		Superseded: &supersededRef{TurnID: turnID, Inflight: res.Inflight}}
	if err := s.toNode(st.c, env); err != nil && q.claim.ID != "" {
		s.sends.claimEnded(q.claim.ID, "not sent")
		s.ctl.Gen.Release(q.claim.ID, "not sent")
	}
	return true
}

func (s *Service) serveStop(st *clientState, threadID, turnID string) bool {
	if s.ctl.Runner.StopGate(turnID) == stopGateWaited {
		return false // it finished in its finalize window: Node's stop resets
	}
	release, ok := s.ctl.Runner.HoldStop(turnID)
	if !ok {
		return false // the runner returned: Node's stop (it resets) runs as before
	}
	if s.nodeLessTurn(turnID) {
		return s.serveStopLocal(st, threadID, turnID, release) // localstop.go
	}
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	pendingSteers := s.ctl.Gen.Steers(threadID)
	res, err := s.closeTurn(ctx, threadID, nodebridge.TurnToolContextCloseRequest{TurnID: turnID, Reason: "stop"})
	if err != nil || !res.Stopped {
		release()
		if err != nil {
			log.Printf("[genctl] thread %s: stop of go turn %s: %v — Node serves it", threadID, turnID, err)
		}
		return false
	}
	// Node aborted the turn's controller (and told the runner, turn_aborted);
	// stop the stream here too, without waiting for that frame.
	s.ctl.Runner.Abort(turnID)
	st.qmu.Lock()
	st.holds = append(st.holds, release)
	st.qmu.Unlock()

	// stopGeneration: isGenerating false, then the two broadcasts.
	if db := s.ctl.DB; db != nil && db() != nil {
		now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		if _, err := db().ExecContext(ctx, `UPDATE chat_threads SET is_generating = 0, updated_at = ? WHERE id = ?`, now, threadID); err != nil {
			log.Printf("[genctl] thread %s: is_generating: %v", threadID, err)
		}
	}
	if err := s.Broadcast(ctx, "thread_generating", map[string]any{"id": threadID, "isGenerating": false}, nil); err != nil {
		log.Printf("[genctl] thread %s: thread_generating: %v", threadID, err)
	}
	stoppedData := map[string]any{"threadId": threadID}
	if len(pendingSteers) > 0 {
		stoppedData["unprocessedSteerCount"] = len(pendingSteers)
	}
	if err := s.Broadcast(ctx, "generation_stopped", stoppedData, nil); err != nil {
		log.Printf("[genctl] thread %s: generation_stopped: %v", threadID, err)
	}
	// The settle's message_updated broadcasts come after these.
	if err := s.Fence(ctx); err != nil {
		log.Printf("[genctl] thread %s: fence: %v", threadID, err)
	}
	if len(pendingSteers) > 0 && s.MarkSteeringState != nil {
		s.MarkSteeringState(ctx, threadID, pendingSteers, "dropped")
	}
	if _, err := s.closeTurn(ctx, threadID, nodebridge.TurnToolContextCloseRequest{TurnID: turnID, Reason: "stop", Settle: true}); err != nil {
		log.Printf("[genctl] thread %s: settle of go turn %s: %v", threadID, turnID, err)
	}
	log.Printf("[genctl] thread %s: stop of go turn %s served in Go", threadID, turnID)
	return true
}

func (s *Service) serveSteer(f *clientFrame, turnID string) bool {
	// G4b: the steer is Go's (steeradd.go) unless Node must run it.
	served, why := s.serveSteerInGo(f, turnID)
	switch {
	case served:
		log.Printf("[genctl] thread %s: steer of go turn %s served in Go (row and queue)", f.Data.ThreadID, turnID)
		return true
	case why == "not-live":
		return false
	case why == "personal-main" || why == "bg-resume":
		log.Printf("[genctl] thread %s: steer of go turn %s handed to Node (%s)", f.Data.ThreadID, turnID, why)
		return false
	case why != "kill switch":
		log.Printf("[genctl] thread %s: steer of go turn %s left to Node's add (%s)", f.Data.ThreadID, turnID, why)
	}
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	res, err := s.ctl.Bridge.TurnSteeringAdd(ctx, turnID, nodebridge.TurnSteeringAdd{
		Type: f.Type, UserMessage: f.Data.UserMessage, UserMessageMetadata: f.Data.UserMessageMetadata,
	})
	switch {
	case err != nil:
		log.Printf("[genctl] thread %s: steer of go turn %s: %v — Node serves it", f.Data.ThreadID, turnID, err)
		return false
	case !res.Queued:
		if res.Reason != "" && res.Reason != "not-live" {
			log.Printf("[genctl] thread %s: steer of go turn %s handed to Node (%s)", f.Data.ThreadID, turnID, res.Reason)
		}
		return false
	}
	log.Printf("[genctl] thread %s: steer of go turn %s served in Go", f.Data.ThreadID, turnID)
	return true
}

// claimOf returns the thread and Go's decision for a send that Node's
// prepare will handle (B26): every generate_response / steer_generation with
// a thread. A send without a user message (a retry, a resume) is a turn
// unless a generation runs.
func (s *Service) claimOf(msg []byte) (threadID, decision string) {
	var cf clientFrame
	if json.Unmarshal(msg, &cf) != nil || cf.Data.ThreadID == "" {
		return "", ""
	}
	if cf.Type != "generate_response" && cf.Type != "steer_generation" {
		return "", ""
	}
	running := s.ctl.Gen.Running(cf.Data.ThreadID)
	branch := truthy(cf.Data.RetryOfMessageID) || truthy(cf.Data.ReplaceMessageID) || string(cf.Data.Regenerate) == "true"
	switch {
	case !running:
		decision = genreg.DecisionTurn
	case branch:
		decision = genreg.DecisionSupersede
	default:
		decision = genreg.DecisionFold
	}
	return cf.Data.ThreadID, decision
}

// claimRef is a send's claim (B26); the zero value is none. ThreadID (B30)
// is the thread it holds, for the forward's wait on a Go write.
// Gid (lifecycle endgame F1) is the generation Go reserved for the turn
// the send may start (0: none, the kill switch).
type claimRef struct {
	ID, Decision, ThreadID string
	Gid                    uint64
	// Repeat: a send whose optimistic id was taken already (senddedupe.go),
	// claimed on an idle thread. Its entry stays in Node, which finds the
	// first send's row and drops it; written in Go it would be a second row.
	Repeat bool
}

// queued is a client frame waiting behind a control served in Go.
type queued struct {
	msg   []byte
	claim claimRef
	// dup: a repeat of a send already taken (senddedupe.go). It keeps its
	// place in the queue but is never served in Go: Node drops it.
	dup bool
}

// claim takes the claim for a send that Node's prepare will handle (TURNS
// mode), on the client's read goroutine as the frame arrives: before it can
// leave Go, and before any request the client makes after it. From here
// until Node's claim_end the thread is Busy, so a rollback or a version
// switch inside the window between the send's user-row write and the
// registry entry defers to Node, as on a busy thread.
func (s *Service) claim(msg []byte) claimRef {
	if s.ctl == nil {
		return claimRef{}
	}
	threadID, decision := s.claimOf(msg)
	if threadID == "" {
		return claimRef{}
	}
	cl := claimRef{ID: "c" + strconv.FormatUint(s.claimID.Add(1), 10), Decision: decision, ThreadID: threadID}
	s.ctl.Gen.Claim(threadID, cl.ID, cl.Decision)
	cl.Gid = s.reserveGen(threadID, cl.ID)
	return cl
}

// genCreateInGo: lifecycle endgame F1 is on — Go mints a Go turn's
// generation (kill switches: ALMA_NODE_GEN_CREATE=1, the endgame's
// ALMA_NODE_GEN_OWNER=1, and slice B's ALMA_NODE_GEN_REGISTRY=1).
func genCreateInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_CREATE") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// reserveGen mints the generation a claimed send's turn will run on (F1);
// 0 with the controls or F1 off.
func (s *Service) reserveGen(threadID, claimID string) uint64 {
	if s.ctl == nil || threadID == "" || !genCreateInGo() {
		return 0
	}
	return s.ctl.Gen.Reserve(threadID, claimID)
}

// ReserveGeneration mints the generation of a Go retry's next controller
// (lifecycle endgame F1, turns.Runner's reset); 0 = Node mints it.
func (s *Service) ReserveGeneration(threadID string) uint64 {
	return s.reserveGen(threadID, "")
}

// writeWait bounds how long a claimed send waits for a Go write (B30).
const writeWait = 10 * time.Second

// forward sends a client's frame to Node's handler, with its claim. B30: a
// claimed send waits while a Go write (the notice row, BeginWrite) is open
// on its thread — the write began before the claim, so its row, path and
// broadcast come first, as if it had reached the thread first.
func (s *Service) forward(c *wshub.Client, id string, msg []byte, cl claimRef) {
	if cl.ID != "" && cl.ThreadID != "" && s.ctl != nil && s.ctl.Gen.Writing(cl.ThreadID) {
		waited, done := s.ctl.Gen.WaitWrites(cl.ThreadID, writeWait)
		if done {
			log.Printf("[genctl] send %s on thread %s: waited %v for a Go write", cl.ID, cl.ThreadID, waited.Round(time.Millisecond))
		}
	}
	plugins := s.pluginGate(msg, cl)
	s.forwardWith(c, id, msg, cl, plugins, s.entryClaim(msg, cl, plugins))
}

// forwardWith is forward once the plugin gate answered and the entry was
// decided (the idle driver's send it gave back: idleturn.go).
func (s *Service) forwardWith(c *wshub.Client, id string, msg []byte, cl claimRef, plugins *bool, entered *enteredRow) {
	env := envelope{Op: "message", ClientID: id, Payload: string(msg), ClaimID: cl.ID, Decision: cl.Decision, Gid: cl.Gid, Plugins: plugins, Entered: entered}
	if s.OnEntry != nil && cl.ThreadID != "" {
		s.OnEntry(cl.ThreadID, msg, env.Entered != nil)
	}
	if err := s.toNode(c, env); err != nil && cl.ID != "" {
		s.sends.claimEnded(cl.ID, "not sent") // never reached Node: a resend is a new send
		s.ctl.Gen.Release(cl.ID, "not sent")
		if env.Entered != nil {
			log.Printf("[GoTurn] WARN send %s on thread %s: user row %s written, the frame did not reach Node", cl.ID, cl.ThreadID, env.Entered.ID)
		}
		return
	}
	if env.Entered != nil && env.Entered.TimeClues {
		go s.readTimeClues(env.Entered.ID) // S4b, after the envelope as after a user_saved
	}
}

// onClaimEnd: Node's prepare of a claimed send ended ({op:"claim_end"}).
func (s *Service) onClaimEnd(env envelope) {
	if s.ctl == nil || env.ClaimID == "" {
		return
	}
	s.sends.claimEnded(env.ClaimID, env.Outcome)
	s.ctl.Gen.Release(env.ClaimID, env.Outcome)
}

// genEnvelope is Node's registry change ({op:"gen"}).
func (s *Service) onGen(env envelope) {
	if s.ctl == nil {
		return
	}
	switch env.Action {
	case "set":
		s.ctl.Gen.NodeSetGen(env.ThreadID, env.Gid)
	case "create":
		// Lifecycle endgame F1: the controller of a generation Go reserved.
		s.ctl.Gen.Create(env.ThreadID, env.Gid)
	case "delete":
		s.ctl.Gen.NodeDelete(env.ThreadID)
	case "clear":
		s.ctl.Gen.NodeClear()
	case "sync":
		s.ctl.Gen.NodeSyncGen(env.IDs, env.Gids)
	}
}

// onTurnRun hands the thread's registry entry to the Go turn; B29: only
// the entry of the generation Node's turn_run names (gid).
func (s *Service) onTurnRun(raw json.RawMessage, gid uint64) {
	if s.ctl == nil {
		return
	}
	var t struct {
		TurnID   string `json:"turnId"`
		ThreadID string `json:"threadId"`
	}
	if json.Unmarshal(raw, &t) == nil {
		s.ctl.Gen.GoOwnGen(t.ThreadID, t.TurnID, gid)
	}
}

// onBridgeDown: Node forgot its turns' controllers (or Node is gone). Its
// side stops them (GoTurnBridge.dispose) when it is still up; the Go turns
// stop here, and the registry starts over from Node's sync.
func (s *Service) onBridgeDown() {
	if s.ctl == nil {
		return
	}
	s.failAborts() // lifecycle endgame F2: no answer will come
	s.failCalls()  // lifecycle endgame F4
	// G7: a Node that comes back has empty wire-ratio and thrash maps.
	turnprep.ForgetWireStates()
	for _, turnID := range s.ctl.Gen.Reset() {
		log.Printf("[genctl] bridge down: go turn %s stopped", turnID)
		s.ctl.Runner.Abort(turnID)
	}
}

// goalClientID is the client id on a turn Go starts itself
// (go-bridge(goal-continue)): Node's replies to it (a failed turn's error)
// have no socket to reach, as Node's own continueGoal has none.
const goalClientID = "go-goal"

// StartTurn (go-bridge(goal-continue)) hands Node's handler a
// generate_response Go started itself, as forward hands a client's: a B26
// claim (decision turn) taken only while the thread is not Busy, in one
// step, so the turn never folds into one that started in between; a claimed
// send waits for an open Go write. busy = the thread runs or holds a claim
// (Node's threadBusy); sent = false and busy = false = TURNS off or Node not
// reached (nothing ran: the caller falls back).
func (s *Service) StartTurn(threadID string, frame []byte) (claimID string, sent, busy bool) {
	id, ok := s.ClaimIdle(threadID)
	if !ok {
		return "", false, s.ctl != nil && threadID != ""
	}
	if !s.SendClaimed(threadID, id, goalClientID, frame) {
		return "", false, false
	}
	return id, true, false
}

// Controls is whether StartTurn can start a turn at all (TURNS on).
func (s *Service) Controls() bool { return s.ctl != nil }

// ClaimIdle takes StartTurn's claim alone (lifecycle slice D5: a Go turn's
// end claims the thread for its steering follow-up before Node takes the
// steers off its queue). ok = false: no controls, or the thread is Busy.
func (s *Service) ClaimIdle(threadID string) (claimID string, ok bool) {
	if s.ctl == nil || threadID == "" {
		return "", false
	}
	id := "c" + strconv.FormatUint(s.claimID.Add(1), 10)
	if !s.ctl.Gen.ClaimIdle(threadID, id) {
		return "", false
	}
	return id, true
}

// SendClaimed sends a generate_response Go started itself under a claim
// ClaimIdle took (StartTurn's send), from clientID; false = not sent, and
// the claim is released.
func (s *Service) SendClaimed(threadID, claimID, clientID string, frame []byte) bool {
	if s.idleClaimed(threadID, claimID, clientID, frame) {
		return true
	}
	if s.ctl.Gen.Writing(threadID) {
		if waited, done := s.ctl.Gen.WaitWrites(threadID, writeWait); done {
			log.Printf("[genctl] send %s on thread %s: waited %v for a Go write", claimID, threadID, waited.Round(time.Millisecond))
		}
	}
	env := envelope{Type: "__alma_go", Op: "message", ClientID: clientID, Payload: string(frame), ClaimID: claimID, Decision: genreg.DecisionTurn, Gid: s.reserveGen(threadID, claimID)}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.Channel.SendUpstream(ctx, jsonx.Marshal(env)); err != nil {
		s.ctl.Gen.Release(claimID, "not sent")
		return false
	}
	return true
}

// idleClaimed (G27 slice 2) is SendClaimed while Node is idle: the idle
// driver enters the send (a goal's turn) and runs it Node-less, as a
// client's (idleTurn), with no client; a send the builder gives back goes
// to Node as SendClaimed's does, with the plugin gate's answer and the row
// Go wrote (forwardWith's envelope). false = not a send it takes (the
// caller sends it to Node).
func (s *Service) idleClaimed(threadID, claimID, clientID string, frame []byte) bool {
	if s.IdleBuild == nil || s.ctl == nil || !genCreateInGo() || !EntryClaimEnabled() || !entryRowInGo() || s.UserSave == nil || os.Getenv("ALMA_NODE_GO_STARTED_TURN") == "1" {
		return false
	}
	if !s.local() && !awakeStarted(frame) {
		return false // G236: with Node up, only a send with a user message
	}
	if idleSendThread(frame) != threadID {
		return false
	}
	cl := claimRef{ID: claimID, Decision: genreg.DecisionTurn, ThreadID: threadID, Gid: s.reserveGen(threadID, claimID)}
	if cl.Gid == 0 {
		return false
	}
	go func() {
		if s.ctl.Gen.Writing(threadID) {
			if waited, done := s.ctl.Gen.WaitWrites(threadID, writeWait); done {
				log.Printf("[genctl] send %s on thread %s: waited %v for a Go write", claimID, threadID, waited.Round(time.Millisecond))
			}
		}
		frame = s.withModel(frame) // G330
		plugins := s.pluginGate(frame, cl)
		row := s.entryClaimAs(frame, cl, plugins, true)
		if s.OnEntry != nil {
			s.OnEntry(threadID, frame, row != nil)
		}
		s.idleRun(frame, cl, row, func(why string) {
			log.Printf("[GoIdle] send %s on thread %s: Node prepares it (%s)", claimID, threadID, why)
			fwd := row
			if fwd != nil && fwd.ID == "" {
				fwd = nil
			}
			if s.OnEntry != nil {
				s.OnEntry(threadID, frame, fwd != nil)
			}
			env := envelope{Type: "__alma_go", Op: "message", ClientID: clientID, Payload: string(frame), ClaimID: claimID, Decision: cl.Decision, Gid: cl.Gid, Plugins: plugins, Entered: fwd}
			// Node is asleep here (that is why the idle driver took it): wake
			// it and wait for the bridge, as attach does for a client's send.
			// Sent at once, the frame met no upstream and the turn was dropped
			// with the claim — every ACP turn a thread send, a goal, a loop or
			// a scheduled send started while Node slept (Discord: oneideals).
			if s.Demand != nil {
				s.Demand("go-started send " + why)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			err := s.Channel.WaitUpstream(ctx)
			if err == nil {
				err = s.Channel.SendUpstream(ctx, jsonx.Marshal(env))
			}
			if err != nil {
				log.Printf("[GoIdle] send %s on thread %s: did not reach Node: %v", claimID, threadID, err)
				s.ctl.Gen.Release(claimID, "not sent")
				if fwd != nil {
					log.Printf("[GoTurn] WARN send %s on thread %s: user row %s written, the frame did not reach Node", claimID, threadID, fwd.ID)
				}
				return
			}
			if fwd != nil && fwd.TimeClues {
				go s.readTimeClues(fwd.ID)
			}
		})
	}()
	return true
}

// ReleaseClaim drops a claim ClaimIdle took that is not sent.
func (s *Service) ReleaseClaim(claimID, outcome string) {
	if s.ctl != nil {
		s.ctl.Gen.Release(claimID, outcome)
	}
}
