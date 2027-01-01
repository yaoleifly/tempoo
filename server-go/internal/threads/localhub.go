package threads

// G7 part 6, increment 2 (PLAN.md "G7"): while the lazy Node child is idle
// (G19, ALMA_GO_LAZY_NODE=1), Go's /ws/threads serves its clients alone
// instead of starting Node for the first one. On by default since G24
// (nodebridge.TurnBeginInGo; kill ALMA_GO_TURN_BEGIN=0 or ALMA_NODE_GEN_TURN_BEGIN=1, also
// ALMA_NODE_GEN_OWNER=1 / _REGISTRY=1); the server sets LocalHub.
//
// What Node would do for such a client, with no Node process:
//
//   - open: Node adds the socket to its broadcast set and sends
//     generatingSnapshotMessage(): {"type":"generating_snapshot","data":
//     {"ids":[…],"compacting":[…]}} — ids from Go's registry (snapshotFrame's
//     source too; a Node that has not started holds no generation and no
//     startup resume), compacting from the broadcasts Go fanned out here.
//   - a broadcast (nodebridge.Client.IdleSync: every Go write's ThreadSync
//     while idle; Service.Broadcast): broadcastThreadSync's side effects that
//     exist without Node (compactingThreads; thread_created/updated of a
//     channel-mapped thread never reach the UI), then {type, data,
//     timestamp} to every client, through OnBroadcast first as on the bridge.
//     The rest of applyThreadSyncSideEffects has nothing to act on while
//     Node is idle: no plugin is enabled (G19's boot), the personal agent,
//     team, cron and channel bots are not running (each starts Node), and
//     the turn-end fan-out follows a turn, which still starts Node.
//   - a frame Node ignores (JSON whose type is not generate_response /
//     steer_generation / stop_generation): nothing. One Node's handler
//     throws on (not JSON, null, a stop with no data) is answered by Node
//     (its error reply to the sender): Node is asked for, as for a send.
//   - stop_generation with no generation: Node's reset path (G6a's
//     serveIdleStop, without the fence: there is no Node to hold the
//     thread); with expectedCronGeneration, nothing (no cron generation).
//   - anything else (a send): Node is needed. Go asks for the child, waits
//     for the bridge, opens the client on it (Node's snapshot for it is
//     dropped: the client has Go's, and every broadcast since), then hands
//     it the client's queued frames in order, as any bridged client's.
//
// The handover: the hub is Go's until the bridge first connects
// (wshub.Channel.OnUpstreamUp, before Node's first frame is read). A client
// opened after Node was asked for waits for the bridge as before. Clients
// Go opened keep their socket: Node's broadcasts reach them through the
// channel's fan-out, and each is opened on Node with its first frame that
// needs Node.

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// local reports that Go's hub serves /ws/threads alone now.
func (s *Service) local() bool {
	return s.LocalHub != nil && s.ctl != nil && !s.upEver.Load() && nodebridge.TurnBeginInGo() && s.LocalHub()
}

// LocalOpen reports whether a client opening now is served by Go alone (the
// channel neither wakes Node nor waits for the bridge for it).
func (s *Service) LocalOpen() bool { return s.local() }

// onUpstreamUp: the bridge connected; Node's hub from here on.
func (s *Service) onUpstreamUp() { s.upEver.Store(true) }

// onParked (G237): the bridge dropped and the lazy child is idle again
// (nodechild.Supervisor.Park): the hub is Go's again, as before Node first
// came. Every bridged client was just closed (OnUpstreamDown), so each one
// that reconnects is opened by Go's hub; the next send that needs Node
// wakes it and hands over as at the first wake. A drop while Node is
// wanted (a crash, a restart) keeps the hub Node's. Kill switch
// ALMA_NODE_PARK_REARM=1.
func (s *Service) onParked() {
	if s.LocalHub == nil || !s.LocalHub() || os.Getenv("ALMA_NODE_PARK_REARM") == "1" {
		return
	}
	s.localMu.Lock()
	s.compacting = nil
	s.turnEndFanned = nil
	s.localMu.Unlock()
	if s.upEver.Swap(false) {
		log.Printf("[GoLazy] threads hub back in Go (Node parked)")
	}
}

// localSnapshot is generatingSnapshotMessage() as a Node started now would
// send it; s.localMu is held.
func (s *Service) localSnapshot() []byte {
	ids := s.shownIDs(s.addLiveRooms(s.ctl.Gen.Ordered()))
	data := jsonx.NewObject()
	data.Set("ids", ids)
	data.Set("compacting", s.shownIDs(s.liveCompactingLocked()))
	if s.LiveSubagents != nil {
		if subs := s.shownIDs(s.LiveSubagents()); len(subs) > 0 {
			data.Set("subagents", subs)
		}
	}
	if r := s.replaces.among(ids); r != nil {
		data.Set("replacing", r)
	}
	out := jsonx.NewObject()
	out.Set("type", "generating_snapshot")
	out.Set("data", data)
	return jsonx.Marshal(out)
}

// openLocal takes c into Go's hub: its snapshot, then every broadcast.
func (s *Service) openLocal(st *clientState) {
	s.localMu.Lock()
	st.c.Send(s.localSnapshot())
	s.Channel.Join(st.c)
	s.localMu.Unlock()
	close(st.ready)
}

// liveCompactingLocked is liveCompactingThreadIds(): compactions Go's hub
// saw start, minus those older than 15 minutes; s.localMu is held.
func (s *Service) liveCompactingLocked() []string {
	cutoff := time.Now().Add(-15 * time.Minute)
	out := make([]string, 0, len(s.compacting))
	keep := s.compacting[:0]
	for _, c := range s.compacting {
		if c.at.Before(cutoff) {
			continue
		}
		keep = append(keep, c)
		out = append(out, c.id)
	}
	s.compacting = keep
	return out
}

type compactingThread struct {
	id string
	at time.Time
}

// IdleSync is broadcastThreadSync in Go's hub (nodebridge.Client.IdleSync).
func (s *Service) IdleSync(typ string, data any) {
	if !s.local() {
		return // no client can be connected (each one started Node)
	}
	s.localBroadcast(typ, data)
}

// localBroadcast runs the side effects and fans {type, data, timestamp} out.
func (s *Service) localBroadcast(typ string, data any) {
	frame := jsonx.NewObject()
	frame.Set("type", typ)
	frame.Set("data", data)
	frame.Set("timestamp", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	msg := jsonx.Marshal(frame)
	obj := sideEffectData(typ, data)
	str := func(k string) string {
		if obj == nil {
			return ""
		}
		v, _ := obj.Val(k).(string)
		return v
	}
	if (typ == "thread_created" || typ == "thread_updated") && str("id") != "" && s.channelMapped(str("id")) {
		return
	}
	s.localMu.Lock()
	defer s.localMu.Unlock()
	if id := str("threadId"); id != "" {
		switch typ {
		case "context_compaction_started":
			// Map.set: an existing key keeps its place.
			found := false
			for i := range s.compacting {
				if s.compacting[i].id == id {
					s.compacting[i].at = time.Now()
					found = true
				}
			}
			if !found {
				s.compacting = append(s.compacting, compactingThread{id, time.Now()})
			}
		case "context_compacted":
			for i := range s.compacting {
				if s.compacting[i].id == id {
					s.compacting = append(s.compacting[:i], s.compacting[i+1:]...)
					break
				}
			}
		}
	}
	s.outcomes.onThreadEvent(typ, obj, time.Now())
	s.replaces.onThreadEvent(typ, obj)
	if ended := s.turnEndLocked(typ, obj); ended != "" && s.OnTurnEnd != nil {
		go s.OnTurnEnd(ended)
	}
	if s.OnBroadcast != nil {
		s.OnBroadcast(msg)
	}
	if s.hiddenThread(typ, str("threadId"), str("id")) {
		return // hidden.go
	}
	if id := str("id"); s.unlisted(typ, id) {
		s.sendUnlisted(typ, id)
		return
	}
	s.Channel.Broadcast(msg, nil)
}

// sideEffectData is an event's data as Node would see it (a *jsonx.Object, a
// map or a struct), for the side effects. Those of a streaming reply's frames
// look at nothing but the ids, and such a frame can carry a whole tool
// output: it isn't written and read once more for them.
func sideEffectData(typ string, data any) *jsonx.Object {
	if typ == "message_delta" || typ == "subagent_message_delta" {
		// A turn's jsjson.Object or a *jsonx.Object.
		if o, ok := data.(interface{ Get(string) (any, bool) }); ok {
			ids := jsonx.NewObject()
			for _, k := range []string{"id", "threadId"} {
				if v, _ := o.Get(k); v != nil {
					ids.Set(k, v)
				}
			}
			return ids
		}
	}
	v, err := jsonx.Parse(jsonx.Marshal(data))
	if err != nil {
		return nil
	}
	obj, _ := jsonx.AsObject(v)
	return obj
}

// turnEndLocked is the gate of applyThreadSyncSideEffects' turn-end fan-out:
// a turn starting (isGenerating === true) re-opens it, and the first
// isGenerating === false that is not a reset (postmortem 012) passes it,
// once, for the thread it returns. s.localMu is held.
func (s *Service) turnEndLocked(typ string, data *jsonx.Object) string {
	if typ != "thread_generating" || data == nil {
		return ""
	}
	id, _ := data.Val("id").(string)
	if id == "" {
		return ""
	}
	switch data.Val("isGenerating") {
	case true:
		delete(s.turnEndFanned, id)
	case false:
		if r, _ := data.Val("reason").(string); r == "reset" || s.turnEndFanned[id] {
			return ""
		}
		if s.turnEndFanned == nil {
			s.turnEndFanned = map[string]bool{}
		}
		s.turnEndFanned[id] = true
		return id
	}
	return ""
}

// channelMapped is getChannelThreadIds().has(id) (an unreadable table: no).
// A desktop thread a chat follows by /continue (attached) keeps its live updates.
func (s *Service) channelMapped(id string) bool {
	db := s.ctl.DB()
	if db == nil {
		return false
	}
	var one int
	return db.QueryRow(`SELECT 1 FROM channel_mappings WHERE is_active = 1 AND thread_id = ? AND COALESCE(attached, 0) = 0 LIMIT 1`, id).Scan(&one) == nil
}

type localFrame struct {
	Type string `json:"type"`
	Data *struct {
		ThreadID               any `json:"threadId"`
		ExpectedCronGeneration any `json:"expectedCronGeneration"`
		// GoesOn: the turn is stopped to go on another way at once (the
		// answer made again, the waiting messages sent now), not to end
		// the work.
		GoesOn any `json:"goesOn"`
	} `json:"data"`
}

// onLocalMessage handles a frame of a client Go opened, until Node has it;
// false = Node has it now (the caller goes on as for any client). A frame
// that arrives while another goroutine owns the client's frames (attaching:
// its handover to Node, or the idle driver preparing a send) waits in aq.
func (s *Service) onLocalMessage(st *clientState, id string, msg []byte) bool {
	st.amu.Lock()
	if st.attached {
		st.amu.Unlock()
		return false
	}
	if st.attaching {
		if s.heldStop(st, msg) {
			st.amu.Unlock()
			return true // G7 (d) (idleprep.go): a stop of the send being prepared
		}
		st.aq = append(st.aq, msg)
		st.amu.Unlock()
		return true
	}
	// The read goroutine owns the frames while it handles this one (only
	// it appends to aq, so the queue is empty when it lets go).
	st.attaching = true
	st.amu.Unlock()
	if !s.onLocalFrame(st, id, msg) {
		st.amu.Lock()
		st.attaching = false
		st.amu.Unlock()
	}
	return true
}

// onLocalFrame handles one frame of a Go-opened client while Node is not
// attached, from the goroutine that owns its frames; true = the frames are
// another goroutine's now (attach, or the idle driver's turn), with msg at
// the head of the queue when it is attach's.
func (s *Service) onLocalFrame(st *clientState, id string, msg []byte) bool {
	var f localFrame
	// A frame Node's handler throws on (not JSON, null, a data that is
	// not an object, a stop with no data: JSON.parse or the destructuring
	// throws) gets Node's error reply, to its sender: Node answers it.
	throws := json.Unmarshal(msg, &f) != nil || string(bytes.TrimSpace(msg)) == "null"
	if !throws && f.Type != "generate_response" && f.Type != "steer_generation" && f.Type != "stop_generation" {
		return false // Node's handler does nothing with it
	}
	if !throws && f.Type == "stop_generation" && f.Data != nil && s.local() {
		if jsonx.Truthy(f.Data.ExpectedCronGeneration) {
			// matchesCronGenerationStop: only the Node-less cron turn it
			// names stops (cronowner.go); else no generation to stop.
			if tid, ok := f.Data.ThreadID.(string); ok && s.cronStopTurn(tid, jsonx.Marshal(f.Data.ExpectedCronGeneration)) != "" {
				s.localStopTurn(tid)
			}
			return false
		}
		if tid, ok := f.Data.ThreadID.(string); ok && s.stopPrep(tid) {
			return false // G7 (d) (idleprep.go): the idle driver prepares its send
		}
		if tid, ok := f.Data.ThreadID.(string); ok && s.ctl != nil && s.nodeLessTurn(s.goTurnOf(tid)) {
			s.localStopTurn(tid) // G7 (d) step 6 (localstop.go): Node holds nothing of it
			return false
		}
		if tid, ok := f.Data.ThreadID.(string); ok && TurnEntryInGo() && !s.ctl.Gen.Busy(tid) {
			ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
			defer cancel()
			if !s.resetStop(ctx, tid) {
				log.Printf("[threads] thread %s: local stop not served", tid)
			}
			return false
		}
	}
	if !throws && (f.Type == "generate_response" || f.Type == "steer_generation") && s.local() && s.localSteer(msg) {
		return false // G7 (d) (localsteer.go): a steer of a Node-less turn
	}
	why := f.Type
	if !throws && f.Type == "generate_response" {
		taken, refused := s.idleSend(st, id, msg)
		if taken {
			return true // G7 (d) step 7 (idleturn.go): a Node-less turn
		}
		why += " (" + refused + ")" // G352
	}
	if throws {
		why = "error reply"
	}
	st.amu.Lock()
	st.aq = append([][]byte{msg}, st.aq...)
	st.amu.Unlock()
	go s.attach(st, id, why)
	return true
}

// attach opens a Go-opened client on Node, then hands it its queued frames.
func (s *Service) attach(st *clientState, id, why string) {
	if s.Demand != nil {
		s.Demand("ws /ws/threads " + why)
	}
	// An idle send the driver gave back (idleturn.go) goes first, as it
	// was claimed and entered.
	st.amu.Lock()
	pre := st.pre
	st.pre = nil
	st.amu.Unlock()
	fail := func(what string, err error) {
		log.Printf("[threads] client %s: handover to Node: %s: %v — closing it to reconnect", id, what, err)
		if pre != nil {
			s.sends.claimEnded(pre.cl.ID, "not sent")
			s.ctl.Gen.Release(pre.cl.ID, "not sent")
			if pre.row != nil {
				log.Printf("[GoTurn] WARN send %s on thread %s: user row %s written, the frame did not reach Node", pre.cl.ID, pre.cl.ThreadID, pre.row.ID)
			}
			// idleBuild may have already marked chat_threads.is_generating = 1
			// and broadcast thread_generating:true before handing back to Node.
			// Reset it if no other generation owns the thread so the chat never
			// wedges permanently in a generating state.
			if tid := pre.cl.ThreadID; tid != "" && !s.ctl.Gen.Running(tid) {
				rctx, rcancel := context.WithTimeout(context.Background(), controlTimeout)
				if db := s.ctl.DB; db != nil && db() != nil {
					_, _ = db().ExecContext(rctx, `UPDATE chat_threads SET is_generating = 0, updated_at = ? WHERE id = ? AND is_generating != 0`,
						time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), tid)
				}
				_ = s.Broadcast(rctx, "thread_generating", map[string]any{"id": tid, "isGenerating": false, "reason": "reset"}, nil)
				rcancel()
			}
		}
		st.c.Close(websocket.StatusGoingAway, "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := s.Channel.WaitUpstream(ctx); err != nil {
		fail("bridge", err)
		return
	}
	phone := s.IsPhone != nil && st.c.Request != nil && s.IsPhone(st.c.Request)
	st.nodeSnap.Store(true)
	st.nodeKnows.Store(true)
	if err := s.toNode(st.c, envelope{Op: "open", ClientID: id, Phone: &phone}); err != nil {
		fail("open", err)
		return
	}
	t := time.NewTimer(openTimeout)
	defer t.Stop()
	select {
	case <-st.nodeReady:
	case <-t.C:
		fail("open", errOpenTimeout)
		return
	}
	if pre != nil {
		s.forwardWith(st.c, id, pre.msg, pre.cl, pre.plugins, pre.row)
	}
	for {
		st.amu.Lock()
		if len(st.aq) == 0 {
			st.attached, st.attaching = true, false
			st.amu.Unlock()
			return
		}
		msg := st.aq[0]
		st.aq = st.aq[1:]
		st.amu.Unlock()
		s.dispatch(st.c, st, id, msg)
	}
}

// resetStop is Node's stopGeneration reset path for a thread no generation
// owns: is_generating = 0 where set, and thread_generating {id,
// isGenerating: false, reason: 'reset'} (postmortem/012).
func (s *Service) resetStop(ctx context.Context, threadID string) bool {
	db := s.ctl.DB()
	if db == nil {
		return false
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := db.ExecContext(ctx, `UPDATE chat_threads SET is_generating = 0, updated_at = ? WHERE id = ? AND is_generating = 1`, now, threadID); err != nil {
		log.Printf("[genctl] thread %s: idle stop is_generating: %v", threadID, err)
	}
	// A map, not a *jsonx.Object: Broadcast's envelope is a struct, which
	// jsonx hands to encoding/json, and that writes an Object as {}. The
	// keys come out sorted: id, isGenerating, reason, Node's order.
	data := map[string]any{"id": threadID, "isGenerating": false, "reason": "reset"}
	if err := s.Broadcast(ctx, "thread_generating", data, nil); err != nil {
		log.Printf("[genctl] thread %s: idle stop broadcast: %v", threadID, err)
	}
	log.Printf("[genctl] thread %s: stop with no generation served in Go (reset broadcast)", threadID)
	return true
}

// AwaitHandover is wshub.Channel.AwaitHandover for /ws/threads, for a
// caller about to reach a woken Node (the proxy, a bridge call): while
// clients Go's hub opened alone wait for the bridge, whatever Node
// broadcasts for that request would reach Node's sockets before the bridge
// is one of them, and those clients would never get it (thread_created,
// message_added, reference_snippet_created, …). No local hub: no wait.
func (s *Service) AwaitHandover(ctx context.Context) {
	if s == nil || s.LocalHub == nil {
		return
	}
	s.Channel.AwaitHandover(ctx)
}
