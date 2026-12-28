package threads

// G6a (PLAN.md "G6: turn entry"): a stop_generation for a thread with no
// generation is served by Go's /ws/threads, not forwarded to Node.
//
// Node's stopGeneration on such a thread is its reset path: no live
// generation owns the thread, so it writes is_generating = 0 (only when it
// is set) and broadcasts thread_generating {id, isGenerating: false,
// reason: 'reset'} (postmortem/012: a state sync, never a turn end). Go
// serves exactly that when its registry holds nothing for the thread (no
// generation of either owner, no claimed send) and Node holds nothing Go
// cannot see. Node's stop does Node-only work in two cases, which Node
// pushes on the bridge socket as
//
//	Node → Go  {"type":"__alma_go","op":"stop_hold","threadId":"…","held":bool}
//	           {"type":"__alma_go","op":"stop_hold","action":"sync","ids":[…]}  (at connect)
//
// - startup recovery resuming the thread's interrupted subagents
//   (startupSubagentResumes: Stop aborts it);
// - a Go turn's finish tail (GoTurnBridge.finalizingThreads: the stop
//   lands after the finish's broadcasts).
//
// Before it decides, Go fences: Node has then handled every frame Go sent
// before the stop (a Go turn's finish, which opens the tail), and every
// stop_hold Node sent in answer is applied. A thread Node starts a
// generation on by itself (cron, channels, a background resume) is in Go's
// registry before any client can see it generating: Node's gen frame goes
// out before its thread_generating broadcast, on the same socket.
//
// Kill switch ALMA_NODE_GEN_TURN_ENTRY=1 (also ALMA_NODE_GEN_OWNER=1 and
// ALMA_NODE_GEN_REGISTRY=1): every stop goes to Node, as before.

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"
)

// TurnEntryInGo reports whether G6's turn entry is Go's (the kill switches
// are off).
func TurnEntryInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_TURN_ENTRY") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// onStopHold applies Node's stop_hold frame.
func (s *Service) onStopHold(env envelope) {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	if env.Action == "sync" {
		s.holds = map[string]bool{}
		for _, id := range env.IDs {
			s.holds[id] = true
		}
		s.holdsKnown = true
		return
	}
	if s.holds == nil {
		s.holds = map[string]bool{}
	}
	if env.Held != nil && *env.Held {
		s.holds[env.ThreadID] = true
	} else {
		delete(s.holds, env.ThreadID)
	}
}

// HasStopHold reports whether Node currently holds a stop-hold on threadID
// (such as an active startup subagent resume).
func (s *Service) HasStopHold(threadID string) bool {
	if s == nil || threadID == "" {
		return false
	}
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	return s.holds[threadID]
}

// forgetStopHolds: the bridge dropped; Node's next connect syncs them again.
func (s *Service) forgetStopHolds() {
	s.holdMu.Lock()
	s.holds = nil
	s.holdsKnown = false
	s.holdMu.Unlock()
}

// idleStop reports whether a stop of the thread is Node's reset path as far
// as Go can tell now: G6a on, Node's holds known and none for the thread,
// and nothing in Go's registry.
func (s *Service) idleStop(threadID string) bool {
	if s.ctl == nil || s.ctl.DB == nil || !TurnEntryInGo() {
		return false
	}
	s.holdMu.Lock()
	held := !s.holdsKnown || s.holds[threadID]
	s.holdMu.Unlock()
	return !held && !s.ctl.Gen.Busy(threadID)
}

// serveIdleStop serves the reset path; false = Node's handler runs the stop.
func (s *Service) serveIdleStop(threadID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	// Everything Go sent before the stop has reached Node, and what Node
	// held in answer is applied here.
	if err := s.Fence(ctx); err != nil {
		log.Printf("[genctl] thread %s: idle stop fence: %v — Node serves it", threadID, err)
		return false
	}
	if !s.idleStop(threadID) {
		return false
	}
	return s.resetStop(ctx, threadID)
}

// G6b (PLAN.md "G6: turn entry"): the plugin gate of a claimed send. Go
// decides whether a plugin may take part in the turn (G1's
// plugins.Set.TouchesTurn: any enabled plugin, a plugin model, or an
// unknown set) and puts its answer on the forwarded frame as
// "plugins":bool. Node still runs the send; it logs the answer
// ([PluginGate]) and checks it against its own plugin registry: Go saying
// "no plugin" while Node holds an enabled plugin logs a DISAGREES line.
// This is the gate a Node-free turn entry will take (no plugin → Go), so
// the wide set proves it before anything relies on it. Off with the G6
// kill switches (TurnEntryInGo).

type gateFrame struct {
	Type string `json:"type"`
	Data struct {
		Model string `json:"model"`
	} `json:"data"`
}

// pluginGate is the plugins field of a forwarded frame: set on a claimed
// generate_response with a model, nil otherwise.
func (s *Service) pluginGate(msg []byte, cl claimRef) *bool {
	if cl.ID == "" || s.ctl == nil || s.ctl.PluginGate == nil || !TurnEntryInGo() {
		return nil
	}
	var f gateFrame
	if json.Unmarshal(msg, &f) != nil || f.Type != "generate_response" || f.Data.Model == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	touches := s.ctl.PluginGate(ctx, f.Data.Model)
	return &touches
}
