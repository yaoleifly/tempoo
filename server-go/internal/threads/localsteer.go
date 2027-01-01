package threads

// G7 (d): a steer for a Node-less turn (the idle driver's, idleturn.go) is
// served in Go whether or not Node is up — Node holds neither the turn nor
// its steering queue, so the add half that Node's goSteerQueued ran is
// Go's:
//
//   - the checks and the row are serveSteerInGo's (steeradd.go: the
//     personal agent's main conversation, a background-resume turn and a
//     turn no longer live go on as before);
//   - the message joins the registry's queue with its body
//     (genreg.SteerAppend), which the turn's fold takes (turns
//     steerfold_local.go) or, when the fold does not run, the turn's end
//     hands to the follow-up turn;
//   - the row's time clues are read in Go (idleTimeClues);
//   - should the turn have ended while the row was written, the queue goes
//     and the follow-up turn starts, as goSteerQueued did.
//
// While Node is not up, such a frame no longer wakes it: onLocalFrame
// serves it (localSteer) before the idle driver or attach would.
//
// Kill switch: ALMA_NODE_LOCAL_STEER=1 (and steeringInGo's).

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strconv"
	"sync/atomic"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func localSteerInGo() bool { return os.Getenv("ALMA_NODE_LOCAL_STEER") != "1" }

// localSteerSeq numbers the claims localSteer records a keyed send under.
var localSteerSeq atomic.Uint64

// localSteer serves a Go-opened client's steer for the thread's Node-less
// turn while Node is not attached; false: the frame goes on as before.
func (s *Service) localSteer(msg []byte) bool {
	if s.ctl == nil || !localSteerInGo() || !steeringInGo() {
		return false
	}
	kind, f := controlOf(msg, "")
	if kind != "steer" {
		return false
	}
	turnID := s.goTurnOf(f.Data.ThreadID)
	if turnID == "" || !s.nodeLessTurn(turnID) {
		return false
	}
	// A repeat of a send already taken goes on to Node's dedupe, as
	// dispatch sends it; this one is recorded as taken once its row is in.
	key, keyed := sendKeyOf(msg)
	if keyed && s.sends.seen(key) {
		return false
	}
	cid := "local-steer-" + strconv.FormatUint(localSteerSeq.Add(1), 10)
	if keyed {
		s.sends.take(key, cid)
	}
	served, why := s.serveSteerInGo(f, turnID)
	if !served && why == "bg-resume" {
		// G28b: generateChatResponse's stop of a background-resume turn a
		// user message lands on; the send then takes the thread as a
		// fresh turn (the idle driver, whose entry waits for the stopped
		// turn's finish).
		log.Printf("[BGResume] user message arrived during a background-resume turn; stopping the automated turn for thread %s", f.Data.ThreadID)
		s.localStopTurn(f.Data.ThreadID)
	}
	if !served {
		if keyed {
			s.sends.claimEnded(cid, "not sent")
		}
		log.Printf("[genctl] thread %s: steer of Node-less turn %s not served in Go (%s)", f.Data.ThreadID, turnID, why)
		return false
	}
	if keyed {
		s.sends.claimEnded(cid, "steer")
	}
	if s.upEver.Load() {
		log.Printf("[genctl] thread %s: steer of Node-less turn %s served in Go (row and queue)", f.Data.ThreadID, turnID)
	} else {
		log.Printf("[genctl] thread %s: steer of Node-less turn %s served in Go (row and queue), Node not woken", f.Data.ThreadID, turnID)
	}
	return true
}

// queueLocalSteer is goSteerQueued for a Node-less turn, after Go wrote
// the row (broadcast: its index and message_added went out).
func (s *Service) queueLocalSteer(threadID, turnID, rowID string, msg *jsonx.Object, broadcast, readClues bool) {
	if !broadcast {
		// Node indexed and broadcast such a row itself; there is no Node.
		log.Printf("[GoIdle] gap: thread %s: steer row %s not indexed / broadcast in Go (Node-less turn %s)", threadID, rowID, turnID)
	}
	id, _ := msg.Val("id").(string)
	s.ctl.Gen.SteerAppend(threadID, id, json.RawMessage(jsonx.Marshal(msg)))
	log.Printf("[Steering] queued user message for in-flight generation on thread %s, row written by Go (Node-less turn %s)", threadID, turnID)
	if readClues {
		go s.idleTimeClues(threadID, rowID)
	}
	if tr, ok := s.ctl.Runner.(steerTurnReader); ok {
		if live, _ := tr.SteerTurn(turnID); live {
			return
		}
	}
	queued := s.ctl.Gen.Steers(threadID)
	s.ctl.Gen.SteerDelete(threadID)
	log.Printf("[Steering] thread %s: the turn ended while the steer was written; starting follow-up turn", threadID)
	if len(queued) == 0 && id != "" {
		queued = []string{id}
	}
	if s.MarkSteeringState != nil && len(queued) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
		s.MarkSteeringState(ctx, threadID, queued, "delivered")
		cancel()
	}
	go s.localFollowUp(threadID)
}

// localFollowUp starts goSteerQueued's follow-up turn,
// generateChatResponse(threadId, thread.model, null, {source:
// 'steering-followup'}), as the turn's end starts one (turns settle.go).
func (s *Service) localFollowUp(threadID string) {
	if s.ctl.DB == nil || s.ctl.DB() == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	frame := s.localFollowUpFrame(ctx, threadID)
	if frame == nil {
		return // `if (model)`
	}
	claim, ok := s.ClaimIdle(threadID)
	if !ok {
		log.Printf("[Steering] thread %s: busy at the follow-up turn; the generation holding it has the steers in its history", threadID)
		return
	}
	if !s.SendClaimed(threadID, claim, "go-turn-end", frame) {
		log.Printf("[Steering] thread %s: follow-up turn not sent from Go", threadID)
	}
}

// localFollowUpFrame is that turn's generate_response (nil: the chat has no
// model), on the chat's own model or, when that one cannot answer, on the one
// standing in for it, as the turn before it ran.
func (s *Service) localFollowUpFrame(ctx context.Context, threadID string) []byte {
	var model *string
	if err := s.ctl.DB().QueryRowContext(ctx, `SELECT model FROM chat_threads WHERE id = ?`, threadID).Scan(&model); err != nil || model == nil || *model == "" {
		return nil
	}
	standIn := false
	if s.ctl.TurnModel != nil {
		if m, in := s.ctl.TurnModel(ctx, threadID); m != "" {
			*model, standIn = m, in
		}
	}
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", *model)
	if standIn {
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

// SteerSend (G27 slice 5) is steerActiveGeneration for a steer Go builds
// itself (`alma thread send` to a busy thread) while Go's hub serves
// /ws/threads alone: served = the steer joined the Node-less turn's queue;
// live = false: the thread holds no Node-less turn to take it (a claim, a
// turn between its end and its follow-up), Node's 409. served = false and
// live = true: Go does not serve it (the caller goes to Node).
func (s *Service) SteerSend(frame []byte) (served, live bool) {
	if s.ctl == nil {
		return false, true
	}
	kind, f := controlOf(frame, "")
	if kind != "steer" {
		return false, true
	}
	// A Node-less turn remains owned by Go even after Node wakes up (e.g. for
	// a tool shell); Node has no activeGenerations entry for it and would 409
	// (Discord: SongRenShuo).
	if turnID := s.goTurnOf(f.Data.ThreadID); turnID != "" && s.nodeLessTurn(turnID) {
		return s.localSteer(frame), true
	}
	if !s.local() {
		return false, true
	}
	return false, false
}
