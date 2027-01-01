package turns

// Lifecycle slice D5 (PLAN.md "Lifecycle slice D: the finish"): settleTurnEnd
// for a Go turn whose end state Go wrote (D2). Node's settleTurnEnd ran after
// /turn/end-state: the late-steer follow-up (steers queued after the turn's
// last steering check start a new turn from history, unless the turn was
// stopped or another generation took the thread over) and the isGenerating
// safety net (a thread still marked generating that no generation holds is
// reset). Go now decides both from its own state — the turn's abort, its
// registry (once Node's delete of the turn's entry is in), its copy of the
// steering queue, the thread row — writes the safety net's reset itself and
// starts the follow-up turn as a generate_response it sends under a claim
// (the goal turns' path), so the follow-up streams in Go like any client's
// turn. Node keeps its queue's bodies and its in-memory cleanup: it takes
// the steers off its queue when its own reads agree, and settles the turn
// itself otherwise. ALMA_NODE_TURN_SETTLE=1, or the slice's
// ALMA_NODE_TURN_FINISH=1, leaves settleTurnEnd to Node.

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func settleInGo() bool {
	return os.Getenv("ALMA_NODE_TURN_SETTLE") != "1" && os.Getenv("ALMA_NODE_TURN_FINISH") != "1"
}

// TurnStarter is threads.Service's claimed send (go-bridge(goal-continue)).
type TurnStarter interface {
	ClaimIdle(threadID string) (claimID string, ok bool)
	SendClaimed(threadID, claimID, clientID string, frame []byte) bool
}

// settleClientID is the client id on the follow-up turn Go sends: Node's
// replies to it have no socket to reach, as settleTurnEnd's own
// generateChatResponse has none.
const settleClientID = "go-turn-end"

// settleWait bounds the wait for Node's delete of the turn's registry entry
// (finalizeTurn sent it before the finish answered; Node's own turn-end read
// waits for Go's ack of it the same way, GEN_MIRROR_WAIT_MS).
var settleWait = 2 * time.Second

// settle is settleTurnEnd's decision for the end-state call; nil = Node
// settles the turn (the slice off, no registry or starter, or Node's delete
// not in).
func (t *turn) settle(ctx context.Context) *nodebridge.TurnSettle {
	r := t.r
	if !settleInGo() || r.GenEntry == nil || r.Starter == nil || r.DB == nil || r.DB() == nil {
		return nil
	}
	threadID := t.p.ThreadID
	deadline := time.Now().Add(settleWait)
	var owner string
	var held bool
	for {
		var turnID string
		owner, turnID, held = r.GenEntry(threadID)
		if !held || owner != genreg.OwnerGo || turnID != t.p.TurnID {
			break
		}
		if time.Now().After(deadline) {
			log.Printf("[turns] go turn %s: registry still names the turn after %v; Node settles its end", t.p.TurnID, settleWait)
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Barrier with queueLocalSteer / SteerTurn: mark settling BEFORE reading
	// SteerQueue so any concurrent steer either lands in SteerQueue before we
	// read it or observes SteerTurn() == false and launches its own follow-up.
	t.settling.Store(true)
	s := &nodebridge.TurnSettle{Aborted: t.isAborted(), TakenOver: held}
	s.Steers = []string{}
	if q := r.SteerQueue; q != nil {
		if sq := q(threadID); sq != nil {
			s.Steers = sq
		}
	}
	s.FollowUp = !s.Aborted && !s.TakenOver && len(s.Steers) > 0
	// The safety net: Go wrote isGenerating false; a thread still marked
	// generating that no generation holds is reset, as Node's net did.
	var gen int
	if err := r.DB().QueryRowContext(ctx, `SELECT is_generating FROM chat_threads WHERE id = ?`, threadID).Scan(&gen); err == nil && gen != 0 && !s.TakenOver {
		log.Printf("[turns] go turn %s: thread %s still marked as generating at its end — forcing cleanup", t.p.TurnID, threadID)
		if _, err := r.DB().ExecContext(ctx, `UPDATE chat_threads SET is_generating = 0, updated_at = ? WHERE id = ?`, jsISO(time.Now()), threadID); err != nil {
			log.Printf("[turns] go turn %s: safety net is_generating: %v; Node settles its end", t.p.TurnID, err)
			return nil
		}
		if err := r.Threads.Broadcast(ctx, "thread_generating", map[string]any{"id": threadID, "isGenerating": false}, nil); err != nil {
			log.Printf("[turns] go turn %s: safety net thread_generating: %v", t.p.TurnID, err)
		}
		s.SafetyNet = true
	}
	return s
}

// settled ends the settle once Node answered: the follow-up turn goes out,
// under a claim on the idle thread, when Node took the steers off its queue.
// A thread a new generation took meanwhile has the steers in its history
// (they were persisted when queued), as Node's follow-up would have found
// it superseded.
func (t *turn) settled(s *nodebridge.TurnSettle, resp *nodebridge.TurnEndStateResponse) {
	if s == nil {
		return
	}
	threadID := t.p.ThreadID
	if resp == nil || resp.Settled != "go" {
		reason := "an older Node"
		if resp != nil && resp.Reason != "" {
			reason = resp.Reason
		}
		log.Printf("[turns] go turn %s: turn end settled by Node (%s)", t.p.TurnID, reason)
		return
	}
	log.Printf("[turns] go turn %s: turn end settled in Go (steers %d, follow-up %v, safety net %v)", t.p.TurnID, len(s.Steers), resp.FollowUpModel != "", s.SafetyNet)
	if resp.FollowUpModel == "" {
		return
	}
	model := resp.FollowUpModel
	// G7 (c) part 2 (retryshell.go): the follow-up's model is the turn's.
	if retryShellInGo() && t.p.GoEntered != nil {
		if mine := modelString(t.p); mine == model {
			log.Printf("[GoRetry] thread %s: settle follow-up model agrees with Go", threadID)
			model = mine
		} else {
			log.Printf("[GoRetry] mismatch settle follow-up model, thread %s: go %q, node %q", threadID, mine, model)
		}
	}
	// A model switched mid-turn: the steers run on it (steermodel.go).
	if to := modelSwitched(t.startModel, t.threadModelNow()); to != "" && to != model {
		log.Printf("[Steering] thread %s: follow-up turn on %s, the model switched to mid-turn (was %s)", threadID, to, model)
		model = to
	}
	standIn := t.p.GoEntered != nil && t.p.GoEntered.StandIn && model == t.p.GoEntered.Model
	claim, ok := t.r.Starter.ClaimIdle(threadID)
	if !ok {
		log.Printf("[Steering] thread %s: busy at the follow-up turn; the generation holding it has the steers in its history", threadID)
		return
	}
	if !t.r.Starter.SendClaimed(threadID, claim, settleClientID, followUpFrame(threadID, model, standIn)) {
		log.Printf("[Steering] thread %s: follow-up turn not sent from Go", threadID)
		return
	}
	t.markSteeringDelivered(s.Steers)
	log.Printf("[Steering] thread %s: follow-up turn started from Go (claim %s)", threadID, claim)
}

// followUpFrame is settleTurnEnd's generateChatResponse(threadId, model,
// null, {source: 'steering-followup'}) as a generate_response.
func followUpFrame(threadID, model string, standIn bool) []byte {
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	if standIn { // the turn ran on a stand-in, and so does this one
		data.Set("standInModel", true)
	}
	data.Set("userMessage", nil)
	data.Set("source", "steering-followup")
	data.Set("goSettle", true)
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	return jsonx.Marshal(frame)
}
