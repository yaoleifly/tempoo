// Package threads owns the /ws/threads sockets (group "threads").
//
// Turns still run wholly in Node (see PLAN.md, "threads / chat"): the Go
// server keeps one bridge connection to Node's /ws/threads, authenticated
// with the per-launch secret, and multiplexes its own clients over it.
// Node sees the bridge as one more broadcast target and, inside an
// envelope, as each client's open / message / close:
//
//	Go → Node  {"type":"__alma_go","op":"open","clientId":"…","phone":bool}
//	           {"type":"__alma_go","op":"message","clientId":"…","payload":"<client frame>"}
//	           {"type":"__alma_go","op":"close","clientId":"…"}
//	Node → Go  {"type":"__alma_go","op":"send","clientId":"…","payload":"<frame>"}
//	           {"type":"__alma_go","op":"close","clientId":"…","code":4001,"reason":"…"}
//
// B3 (go-bridge(turns), ALMA_GO_TURNS=1) adds turns Go streams itself:
//
//	Node → Go  {"type":"__alma_go","op":"turn_run","turn":{…prepare answer…}}
//	           {"type":"__alma_go","op":"turn_aborted","turnId":"…"}
//	           {"type":"__alma_go","op":"turn_activity","turnId":"…"}  (bash/subagent output)
//	           {"type":"__alma_go","op":"turn_injected","turnId":"…"}  (parts to splice, turn-touch)
//	           {"type":"__alma_go","op":"fence","id":"…"}           (echo)
//	           {"type":"__alma_go","op":"sse_debug_state","active":bool}  (B4: the SSE debug panel)
//	           {"type":"__alma_go","op":"row_insert","reqId":"…",…}       (B25: a new row, rowinsert.go)
//	           {"type":"__alma_go","op":"user_save","reqId":"…",…}        (S4a: a turn's user row, usersave.go)
//	Go → Node  {"type":"__alma_go","op":"broadcast","payload":{type,data},"partTypes":[…]}
//	           {"type":"__alma_go","op":"fence","id":"…"}
//	           {"type":"__alma_go","op":"sse_debug","lines":[…]}     (B4: raw provider SSE lines)
//	           {"type":"__alma_go","op":"row_inserted","reqId":"…","ok":bool}  (B25)
//
// B26: in TURNS mode a forwarded generate_response / steer_generation carries
// "claimId" and "decision" (Go's claim on the thread, genctl.go), and Node
// answers {"type":"__alma_go","op":"claim_end","claimId":"…","outcome":"…"}
// once its prepare of that send ended.
//
// B27: a retry / edit / regenerate Go claimed as supersede while a Go turn
// runs is forwarded after Go stopped that turn, with
// "superseded":{"turnId":"…","inflight":"…"|null} (genctl.go serveSupersede).
//
// A Go turn's broadcasts go back through Node so they share its side
// effects and its single ordered fan-out; a fence returns once Node has
// handled everything sent before it (an HTTP call that must observe the
// broadcasts waits for it).
//
// Anything else Node sends is a broadcast. A client joins the broadcast
// fan-out with the first frame Node sends it — its generating_snapshot —
// so, exactly as on a direct Node socket, it sees the snapshot first and
// then every broadcast Node sent after it. Everything travels over one
// ordered connection, so per-client replies and broadcasts keep Node's
// order.
package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/wshub"
)

// Group is the router group name.
const Group = "threads"

// Service owns the /ws/threads channel.
type Service struct {
	Channel *wshub.Channel
	// crons: the cron identities of Node-less turns (cronowner.go).
	crons cronOwners
	// IsPhone reports whether a request comes from the paired phone app.
	IsPhone func(r *http.Request) bool

	// Turns runs the turns Node hands to Go (B3); nil = none are.
	Turns TurnRunner
	// OnBroadcast sees each of Node's thread-sync broadcasts before it goes
	// to the clients (the todo store reads todo_update); it must be quick.
	OnBroadcast func(frame []byte)
	// HiddenThread reports a thread no client shows (a bot room member's
	// lane): its frames stop after OnBroadcast (hidden.go). It is asked for
	// every frame, so it must not query; nil = none is hidden.
	HiddenThread func(threadID string) bool
	// UnlistedThread reports a chat the clients open but do not list (one
	// beside a coding agent's session): its row is kept from them
	// (hidden.go). Asked for every row broadcast; nil = none is.
	UnlistedThread func(threadID string) bool
	// OnTurnEnd is the turn-end fan-out (goal, recipes, crystal, brief) of
	// a turn Go's hub announced while Node was idle, behind Node's gate in
	// applyThreadSyncSideEffects: thread_generating isGenerating false, not
	// a reset, once per turn. It runs on its own goroutine; nil = none.
	OnTurnEnd func(threadID string)
	// UserSave saves the user row a Go turn begins with (S4a, usersave.go);
	// nil = Node does.
	UserSave UserSaveFunc
	// OnEntry sees each claimed send's entry decision as it goes to Node
	// (G7 part 6c(b): the server keeps the send Go entered, whose
	// turn_prompt bodies it builds); nil = nothing does.
	OnEntry func(threadID string, frame []byte, entered bool)

	// ModelFill (G330, modelfill.go) is the WS handler's model resolution
	// for a send whose frame names no model or an unprefixed one; ok =
	// false leaves the frame as it came (Node resolves it).
	ModelFill func(ctx context.Context, threadID string, model any) (string, bool)
	// ReadTimeClues reads the time clues of a user row UserSave saved (S4b,
	// usersave.go); nil = Node does.
	ReadTimeClues ReadTimeCluesFunc
	// SteerSave writes a steer's row for a live Go turn (G4b, steeradd.go).
	SteerSave SteerSaveFunc
	// MarkSteeringState marks steering rows as "delivered" or "dropped" and
	// broadcasts message_updated.
	MarkSteeringState func(ctx context.Context, threadID string, ids []string, state string) []string
	// BusyFork forks a send to the personal agent's busy main
	// conversation (G249, busyfork.go); nil: Node's.
	BusyFork BusyForkFunc
	// OnRoomSend intercepts a human user's generate_response on a collaborative
	// Bot Room thread: persists the user row and delegates floor scheduling to
	// bots.Orchestrator. Returns true if handled.
	OnRoomSend func(msg []byte) bool
	// Analyses runs a Go turn's pre-turn analyses (R7b1, analyses.go);
	// nil = each is a fallback, Node runs it.
	Analyses  *TurnAnalyses
	pickRests pickRests // slow tool and skill picks (pickrest.go)
	// Tools answers a Go turn's turn_tools (R7b2, turntools.go); nil =
	// a fallback, Node resolves them.
	Tools TurnToolsFunc
	// Prompt answers a Go turn's turn_prompt (R7b3, turnprompt.go); nil =
	// each section is a fallback, Node builds it.
	Prompt TurnToolsFunc
	// Calls serves a go_call's path (R7b4, gocall.go); nil = every path is
	// a 404, Node posts it over HTTP.
	Calls GoCallFunc
	// IdleBuild prepares a send's Node-less turn while Node is idle (G7 (d)
	// step 7, idleturn.go); nil = Node prepares every send.
	IdleBuild IdleBuildFunc
	// IdleWhyKind names the kind of an IdleBuild why for the wake reason
	// (G365): a fixed phrase, "" when the why is not one it knows.
	IdleWhyKind func(why string) string

	nextID atomic.Uint64
	mu     sync.Mutex
	ids    map[*wshub.Client]string
	byID   map[string]*clientState

	fenceID atomic.Uint64
	fenceMu sync.Mutex
	fences  map[string]chan struct{}

	// sseDebug: Node's SSE debug stream has a listener (sse_debug_state).
	sseDebug atomic.Bool

	// sends: the client sends taken, by thread and optimistic id
	// (senddedupe.go).
	sends sendDedupe

	// ctl (B24): the generation registry and the Go-served controls; nil
	// unless ALMA_GO_TURNS=1 (genctl.go).
	ctl *Controls
	// claimID numbers B26 claims.
	claimID atomic.Uint64
	// genMu/genVer (B28): the registry state frames to Node's mirror are
	// built and written one at a time, in ver order (genmirror.go).
	genMu  sync.Mutex
	genVer uint64
	// abortID/aborts (lifecycle endgame F2, genabort.go): abort frames
	// waiting for Node's gen_aborted.
	abortID atomic.Uint64
	abortMu sync.Mutex
	aborts  map[string]chan genAborted
	calls   map[string]chan turnReply // lifecycle endgame F4 (turncall.go)

	// G6a (idlestop.go): threads whose stop Node must run (stop_hold), known
	// once Node's sync arrived.
	holdMu     sync.Mutex
	holds      map[string]bool
	holdsKnown bool

	// G7 (d) (idleprep.go): the idle driver's sends being prepared, by
	// thread (*idlePrep).
	preps sync.Map

	// G7 part 6 (localhub.go): LocalHub reports that Go's hub may serve
	// the clients alone (the lazy Node child is idle); nil = never. Demand
	// asks for the Node child. Both set before serving.
	LocalHub      func() bool
	Demand        func(reason string)
	LiveSubagents func() []string

	// LiveRooms is the bot rooms whose members are at work. They think in
	// threads of their own, so a room has no turn in the registry and a
	// snapshot has to be told of it (room_snapshot.go).
	LiveRooms func() []string

	// upEver: the bridge has connected (the hub is Node's from then).
	upEver atomic.Bool
	// localMu orders Go's own fan-out with a client's snapshot and join.
	localMu    sync.Mutex
	compacting []compactingThread
	// turnEndFanned is Node's turnEndFannedOut for Go's hub (localMu).
	turnEndFanned map[string]bool
	// outcomes is Node's turnOutcomes for Go's hub (outcomes.go).
	outcomes outcomeLog
	// replaces is what each running retry is to replace (replaces.go).
	replaces replaceLog
}

// TurnRunner runs Go-driven turns. Both methods are called on the upstream
// read goroutine and must not block.
type TurnRunner interface {
	// Run starts a turn from Node's prepare answer (turn_run).
	Run(turn json.RawMessage)
	// Abort reports that Node stopped the turn (turn_aborted).
	Abort(turnID string)
	// Activity reports that a tool of the turn is producing output in Node
	// (turn_activity): bash output, subagent events.
	Activity(turnID string)
	// Injected reports that Node queued parts to splice into the turn's
	// message (turn_injected, go-bridge(turn-touch)).
	Injected(turnID string)
}

type clientState struct {
	c      *wshub.Client
	joined bool          // only the upstream read goroutine touches it
	ready  chan struct{} // closed with the first frame Node sends

	// B24: frames waiting while one of this client's controls is served in
	// Go, and the stop gates to open once they reached Node (genctl.go).
	qmu   sync.Mutex
	busy  bool
	q     []queued
	holds []func()

	// G7 part 6 (localhub.go): a client Go's hub opened (local), and its
	// handover to Node: frames queued while it is opened there (aq),
	// Node's snapshot for it still to drop (nodeSnap, then nodeReady).
	local     bool
	amu       sync.Mutex
	attaching bool
	attached  bool
	aq        [][]byte
	nodeKnows atomic.Bool
	nodeSnap  atomic.Bool
	nodeReady chan struct{}
	// pre: an idle send the driver gave back, for attach to forward first.
	pre *preClaim
}

// openTimeout bounds the wait for Node to take a new client.
var openTimeout = 10 * time.Second

// New returns the service and its channel.
func New(upstream func() string, secret string, waitReady func(context.Context) error, admit func(*wshub.Client) bool, isPhone func(*http.Request) bool) *Service {
	s := &Service{IsPhone: isPhone, ids: map[*wshub.Client]string{}, byID: map[string]*clientState{}}
	s.Channel = &wshub.Channel{
		Name:      "threads",
		Upstream:  upstream,
		WaitReady: waitReady,
		Admit:     admit,
		UpstreamHeader: func() http.Header {
			return http.Header{nodebridge.SecretHeader: []string{secret}}
		},
		// A turn streams many small frames; Node's own limit is by bytes
		// (WS_BACKPRESSURE_*), so give a client room before dropping it.
		QueueSize:         8192,
		ManualJoin:        true,
		OnClientOpen:      s.onOpen,
		OnClientMessage:   s.onMessage,
		OnClientClose:     s.onClose,
		OnUpstreamMessage: s.onUpstream,
		OnUpstreamUp:      s.onUpstreamUp,
		// Node forgets the bridge's clients when the bridge drops; each
		// client reconnects and gets a fresh snapshot, as when Node
		// itself restarts.
		OnUpstreamDown: func() {
			s.forgetStopHolds()
			s.onBridgeDown()
			// G408: the hub is Go's again before the clients hear the
			// close. One that redials at once (Go's own cron socket does)
			// used to come in first and wake the Node just parked, which
			// then ran on with nothing to do.
			s.onParked()
			closeBridged(s.Channel)
		},
	}
	return s
}

// closeBridged ends every client the bridge carried; each reconnects and
// gets a fresh snapshot, as when Node itself restarts.
var closeBridged = func(ch *wshub.Channel) { ch.CloseAll(websocket.StatusGoingAway, "") }

type envelope struct {
	Type     string `json:"type"`
	Op       string `json:"op"`
	ClientID string `json:"clientId"`
	Phone    *bool  `json:"phone,omitempty"`
	Payload  string `json:"payload,omitempty"`
	Code     *int   `json:"code,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// B3 turn ops.
	Turn   json.RawMessage `json:"turn,omitempty"`
	TurnID string          `json:"turnId,omitempty"`
	ID     string          `json:"id,omitempty"`
	// B4 SSE debug ops.
	Active *bool    `json:"active,omitempty"`
	Lines  []string `json:"lines,omitempty"`
	// B24 registry changes (op "gen").
	Action   string   `json:"action,omitempty"`
	ThreadID string   `json:"threadId,omitempty"`
	IDs      []string `json:"ids,omitempty"`
	// B26 claims: on a forwarded send (Go → Node) and on claim_end (Node → Go).
	ClaimID  string `json:"claimId,omitempty"`
	Decision string `json:"decision,omitempty"`
	Outcome  string `json:"outcome,omitempty"`
	// B27: on a forwarded send whose supersede Go already executed.
	Superseded *supersededRef `json:"superseded,omitempty"`
	// B28: Node's frame number on gen / steer / claim_end / turn_run (Ack),
	// a gen set's generation id, a gen sync's ids' and a steer sync's queues.
	Seq    uint64              `json:"seq,omitempty"`
	Gid    uint64              `json:"gid,omitempty"`
	Gids   []uint64            `json:"gids,omitempty"`
	Queues map[string][]string `json:"queues,omitempty"`
	// B30: a steer set's bodies (aligned with IDs) and a steer sync's.
	Msgs   []json.RawMessage            `json:"msgs,omitempty"`
	Bodies map[string][]json.RawMessage `json:"bodies,omitempty"`
	// B31 (contract tests only): a gen set Go holds before applying it.
	CtHold bool `json:"ctHold,omitempty"`
	// G6a: a stop_hold's state (idlestop.go).
	Held *bool `json:"held,omitempty"`
	// G6b: a claimed send's plugin gate (idlestop.go's pluginGate).
	Plugins *bool `json:"plugins,omitempty"`
	// G7 4.3 step 2: the user row Go's entry wrote for a claimed send.
	Entered *enteredRow `json:"entered,omitempty"`
}

// supersededRef is the live Go turn a forwarded send superseded (B27).
type supersededRef struct {
	TurnID   string  `json:"turnId"`
	Inflight *string `json:"inflight"`
}

func (s *Service) toNode(c *wshub.Client, env envelope) error {
	env.Type = "__alma_go"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := s.Channel.SendUpstream(ctx, jsonx.Marshal(env))
	if err != nil {
		// Node never heard this client (or this frame): drop it so it
		// reconnects rather than talk into the void.
		c.Close(websocket.StatusGoingAway, "")
	}
	return err
}

// onOpen runs before the client's handshake completes and returns once
// Node has registered the client (its snapshot is in the client's
// queue). Only then may the client see an open socket: on a direct Node
// socket, a request the client makes after the handshake is handled
// after Node registered it, so its broadcasts reach the client. Answering
// the handshake first would let e.g. a POST /api/threads overtake the
// open envelope, and the thread_created it broadcasts would be lost.
func (s *Service) onOpen(c *wshub.Client) error {
	id := strconv.FormatUint(s.nextID.Add(1), 10)
	// G7 part 6 (localhub.go): local is set before the maps publish st.
	st := &clientState{c: c, ready: make(chan struct{}), nodeReady: make(chan struct{}), local: s.local()}
	s.mu.Lock()
	s.ids[c] = id
	s.byID[id] = st
	s.mu.Unlock()
	if st.local {
		s.openLocal(st) // G7 part 6 (localhub.go)
		return nil
	}
	if s.LocalHub != nil {
		// The channel took the client without waiting (Idle): Node was
		// asked for since; wait for the bridge as it would have.
		ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		err := s.Channel.WaitUpstream(ctx)
		cancel()
		if err != nil {
			return err
		}
	}
	phone := s.IsPhone != nil && c.Request != nil && s.IsPhone(c.Request)
	if err := s.toNode(c, envelope{Op: "open", ClientID: id, Phone: &phone}); err != nil {
		return err
	}
	t := time.NewTimer(openTimeout)
	defer t.Stop()
	select {
	case <-st.ready:
		return nil
	case <-t.C:
		return errOpenTimeout
	case <-c.Request.Context().Done():
		return c.Request.Context().Err()
	}
}

var errOpenTimeout = errors.New("threads: Node did not take the client")

// stopSubagentsOf: a client's Stop of a conversation ends the subagent runs
// it started too, background ones included — they ran on after it, and a
// stop Go serves alone (no generation left) never reaches Node's handler,
// which does the same for the runs Node holds (Discord: 周一凡). A cron's
// stop of its own generation leaves them.
func (s *Service) stopSubagentsOf(msg []byte) {
	if s.ctl == nil || (s.ctl.StopSubagents == nil && s.ctl.UserStopped == nil) || !bytes.Contains(msg, stopGeneration) {
		return
	}
	var f localFrame
	if json.Unmarshal(msg, &f) != nil || f.Type != "stop_generation" || f.Data == nil || jsonx.Truthy(f.Data.ExpectedCronGeneration) {
		return
	}
	tid, ok := f.Data.ThreadID.(string)
	if !ok || tid == "" {
		return
	}
	if s.ctl.StopSubagents != nil {
		if ids := s.ctl.StopSubagents(tid); len(ids) > 0 {
			log.Printf("[threads] thread %s: stop ended subagents %v", tid, ids)
		}
	}
	if s.ctl.UserStopped != nil && !jsonx.Truthy(f.Data.GoesOn) {
		s.ctl.UserStopped(tid)
	}
}

var stopGeneration = []byte("stop_generation")

func (s *Service) onMessage(c *wshub.Client, msg []byte) {
	s.mu.Lock()
	id, ok := s.ids[c]
	st := s.byID[id]
	s.mu.Unlock()
	if !ok {
		return
	}
	s.stopSubagentsOf(msg)
	if s.OnRoomSend != nil && s.OnRoomSend(msg) {
		return
	}
	if st != nil && st.local && s.onLocalMessage(st, id, msg) {
		return
	}
	s.dispatch(c, st, id, msg)
}

// dispatch hands a client frame to Go's controls or to Node.
func (s *Service) dispatch(c *wshub.Client, st *clientState, id string, msg []byte) {
	key, isSend := sendKeyOf(msg)
	if isSend && s.sends.seen(key) && s.Busy(key.threadID) {
		// A repeat of a send already taken, on the thread it keeps busy: no
		// claim and no steer served in Go — Node drops it and re-acks
		// (senddedupe.go). On an idle thread it is claimed as any send and
		// Node decides from its row (claim_end "duplicate").
		log.Printf("[GoTurn] thread %s: send %s was taken already; forwarded unclaimed for Node's dedupe", key.threadID, key.optimisticID)
		if !s.queueDup(st, msg) {
			s.forward(c, id, msg, claimRef{})
		}
		return
	}
	cl := s.claim(msg)
	if isSend {
		cl.Repeat = s.sends.seen(key)
		s.sends.take(key, cl.ID)
	}
	if st != nil && s.intercept(st, id, msg, cl) {
		return
	}
	s.forward(c, id, msg, cl)
}

func (s *Service) onClose(c *wshub.Client) {
	s.mu.Lock()
	id, ok := s.ids[c]
	st := s.byID[id]
	delete(s.ids, c)
	delete(s.byID, id)
	s.mu.Unlock()
	if !ok {
		return
	}
	if st != nil && st.local && !st.nodeKnows.Load() {
		return // Node never had it (localhub.go)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.Channel.SendUpstream(ctx, jsonx.Marshal(envelope{Type: "__alma_go", Op: "close", ClientID: id}))
}

var envelopePrefix = []byte(`{"type":"__alma_go"`)

// onUpstream routes Node's per-client frames; it runs on the upstream's
// read goroutine, so frames reach each client's queue in Node's order.
func (s *Service) onUpstream(msg []byte) bool {
	if !bytes.HasPrefix(msg, envelopePrefix) {
		if s.OnBroadcast != nil {
			s.OnBroadcast(msg)
		}
		s.replaces.onFrame(msg)
		if s.hiddenFrame(msg) {
			return true // it goes no further (hidden.go)
		}
		if typ, id := rowFrame(msg); s.unlisted(typ, id) {
			s.sendUnlisted(typ, id)
			return true
		}
		return false
	}
	var env envelope
	if err := json.Unmarshal(msg, &env); err != nil {
		log.Printf("[threads] bad bridge frame: %v", err)
		return true
	}
	switch env.Op {
	case "gen":
		if env.CtHold {
			ctHoldGenSet(env.ThreadID) // B31 (rowinsert.go)
		}
		s.onGen(env)
		s.ack(env)
		return true
	case "steer":
		s.onSteer(env) // B28 (genmirror.go)
		s.ack(env)
		return true
	case "stop_hold":
		s.onStopHold(env) // G6a (idlestop.go)
		return true
	case "claim_end":
		s.onClaimEnd(env) // B26 (genctl.go)
		s.ack(env)
		return true
	case "turn_run":
		if s.Turns != nil {
			s.onTurnRun(env.Turn, env.Gid)
			s.ack(env)
			s.Turns.Run(env.Turn)
		} else {
			log.Printf("[threads] turn_run without a turn runner")
		}
		return true
	case "turn_aborted":
		if s.Turns != nil {
			s.Turns.Abort(env.TurnID)
		}
		return true
	case "turn_activity":
		if s.Turns != nil {
			s.Turns.Activity(env.TurnID)
		}
		return true
	case "turn_injected":
		if s.Turns != nil {
			s.Turns.Injected(env.TurnID)
		}
		return true
	case "sse_debug_state":
		s.sseDebug.Store(env.Active != nil && *env.Active)
		return true
	case "row_insert":
		s.onRowInsert(msg) // B25 (rowinsert.go)
		return true
	case "user_save":
		s.onUserSave(msg) // S4a (usersave.go)
		return true
	case "turn_analyses":
		s.onTurnAnalyses(msg) // R7b1 (analyses.go)
		return true
	case "turn_tools":
		s.onTurnTools(msg) // R7b2 (turntools.go)
		return true
	case "turn_prompt":
		s.onTurnPrompt(msg) // R7b3 (turnprompt.go)
		return true
	case "go_call":
		s.onGoCall(msg) // R7b4 (gocall.go)
		return true
	case "compact_turnstart":
		s.onCompactTurnStart(msg) // C5 (compactturnstart.go)
		return true
	case "gen_aborted":
		s.onGenAborted(msg) // lifecycle endgame F2 (genabort.go)
		return true
	case "turn_reply":
		s.onTurnReply(msg) // lifecycle endgame F4 (turncall.go)
		return true
	case "fence":
		s.fenceMu.Lock()
		ch := s.fences[env.ID]
		delete(s.fences, env.ID)
		s.fenceMu.Unlock()
		if ch != nil {
			close(ch)
		}
		return true
	}
	s.mu.Lock()
	st := s.byID[env.ClientID]
	s.mu.Unlock()
	if st == nil {
		return true // the client is gone
	}
	switch env.Op {
	case "send":
		if st.local {
			// G7 part 6: a client Go opened; Node's snapshot for it is dropped.
			if st.nodeSnap.CompareAndSwap(true, false) {
				close(st.nodeReady)
			} else {
				st.c.Send([]byte(env.Payload))
			}
			return true
		}
		if !st.joined {
			// B27: the client's first frame, its generating_snapshot, from Go's registry.
			st.c.Send(s.withReplaces(s.shownSnapshot(s.withLiveRooms(s.snapshotFrame(env.ClientID, env.Payload)))))
		} else {
			st.c.Send([]byte(env.Payload))
		}
		if !st.joined {
			st.joined = true
			s.Channel.Join(st.c)
			close(st.ready)
		}
	case "close":
		code := websocket.StatusNormalClosure
		if env.Code != nil {
			code = websocket.StatusCode(*env.Code)
		}
		st.c.CloseAfterQueued(code, env.Reason)
	}
	return true
}

type broadcastEnvelope struct {
	Type      string           `json:"type"`
	Op        string           `json:"op"`
	Payload   broadcastPayload `json:"payload"`
	PartTypes []string         `json:"partTypes,omitempty"`
}

type broadcastPayload struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Broadcast sends a thread-sync broadcast of a Go-driven turn through Node
// (broadcastThreadSync: side effects, every socket). partTypes (message_delta
// only) names each delta's part type for Node's broadcast truncation.
func (s *Service) Broadcast(ctx context.Context, typ string, data any, partTypes []string) error {
	if s.local() {
		s.localBroadcast(typ, data) // G7 part 6: Go's hub, Node idle
		return nil
	}
	frame := broadcastFrame(typ, data, partTypes)
	err := s.Channel.SendUpstream(ctx, frame)
	if errors.Is(err, wshub.ErrUpstreamDown) && s.LocalHub != nil && !s.upEver.Load() {
		// G27: Node is waking (the local hub is off) and its bridge is not
		// up yet: a Node-less turn's broadcast waits for the handover
		// instead of failing (and leaving the turn's end state unwritten).
		wctx, cancel := context.WithTimeout(ctx, wakeBroadcastWait)
		werr := s.Channel.WaitUpstream(wctx)
		cancel()
		if werr == nil {
			log.Printf("[GoLazy] %s broadcast waited for Node's bridge (Node woke)", typ)
			err = s.Channel.SendUpstream(ctx, frame)
		}
	}
	return err
}

// wakeBroadcastWait bounds Broadcast's wait for a waking Node's bridge.
const wakeBroadcastWait = 30 * time.Second

// broadcastFrame is Broadcast's envelope for Node. The data is written by
// jsonx first: a *jsonx.Object (a row Go reread for message_added /
// message_updated) has no MarshalJSON, and encoding/json, which writes the
// envelope struct, would send it as {}.
func broadcastFrame(typ string, data any, partTypes []string) []byte {
	return jsonx.Marshal(broadcastEnvelope{
		Type: "__alma_go", Op: "broadcast", Payload: broadcastPayload{Type: typ, Data: json.RawMessage(jsonx.Marshal(data))}, PartTypes: partTypes,
	})
}

// taskEventEnvelope is one progress event of a Task subagent run Go drives
// (go-bridge(task-event)), pushed on the bridge socket instead of a
// /turn/task-run "event" call.
type taskEventEnvelope struct {
	Type   string          `json:"type"`
	Op     string          `json:"op"`
	TaskID string          `json:"taskId"`
	TurnID string          `json:"turnId,omitempty"`
	Event  json.RawMessage `json:"event"`
}

// PushTaskEvent sends a Go-run subagent's progress event to Node in order
// with everything else on the socket; it is not answered.
func (s *Service) PushTaskEvent(ctx context.Context, taskID, turnID string, event json.RawMessage) error {
	return s.Channel.SendUpstream(ctx, jsonx.Marshal(taskEventEnvelope{Type: "__alma_go", Op: "task_event", TaskID: taskID, TurnID: turnID, Event: event}))
}

// replyNotifyEnvelope is a routine's reply Go posted (G10b, cronPostToThread):
// Node fires its background-reply notification (Electron's).
type replyNotifyEnvelope struct {
	Type      string `json:"type"`
	Op        string `json:"op"`
	ThreadID  string `json:"threadId"`
	MessageID string `json:"messageId"`
	// Overview (G7 (d) step 4): a Node-less turn's almaNotificationOverview.
	Overview string `json:"overview,omitempty"`
}

// PushReplyNotify asks Node for fireBackgroundReplyNotification(threadId,
// messageId), in socket order after the row's message_added; not answered.
func (s *Service) PushReplyNotify(ctx context.Context, threadID, messageID string) error {
	return s.PushReplyNotifyOverview(ctx, threadID, messageID, "")
}

// PushReplyNotifyOverview is PushReplyNotify with the turn's notification
// overview (fireBackgroundReplyNotification's third argument; "" = none).
func (s *Service) PushReplyNotifyOverview(ctx context.Context, threadID, messageID, overview string) error {
	return s.Channel.SendUpstream(ctx, jsonx.Marshal(replyNotifyEnvelope{Type: "__alma_go", Op: "reply_notify", ThreadID: threadID, MessageID: messageID, Overview: overview}))
}

// PushSteerFolded sends a steering fold Go ran (G4b, turns/steerfold.go) to
// Node in order with everything else on the socket, then fences: Node has
// applied it to its memory (queue, in-flight row, insert options) before
// the turn's next bridge call.
func (s *Service) PushSteerFolded(ctx context.Context, frame []byte) error {
	if err := s.Channel.SendUpstream(ctx, frame); err != nil {
		return err
	}
	// Sent: Node applies it whatever the fence says, so the fold stands.
	if err := s.Fence(ctx); err != nil {
		log.Printf("[threads] steer_folded fence: %v", err)
	}
	return nil
}

// PushFrame sends a one-way frame to Node on the bridge socket and fences,
// so Node has applied it when it returns (G4c overhead_remembered). An
// error: the frame was not sent.
func (s *Service) PushFrame(ctx context.Context, frame []byte) error {
	if err := s.Channel.SendUpstream(ctx, frame); err != nil {
		return err
	}
	if err := s.Fence(ctx); err != nil {
		log.Printf("[threads] frame fence: %v", err)
	}
	return nil
}

// SSEDebugActive reports whether Node's SSE debug stream has a listener.
func (s *Service) SSEDebugActive() bool { return s.sseDebug.Load() }

// SSEDebug sends a Go turn's raw provider SSE lines to Node's debug stream
// (emitSSEDebug(line, 'api'), as createOpenAIStreamFixTransform does).
func (s *Service) SSEDebug(lines []string) {
	if len(lines) == 0 || !s.sseDebug.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Channel.SendUpstream(ctx, jsonx.Marshal(envelope{Type: "__alma_go", Op: "sse_debug", Lines: lines})); err != nil {
		log.Printf("[threads] sse_debug: %v", err)
	}
}

// Fence returns once Node has handled every frame sent upstream before it.
// While Go's hub serves alone (G27: a Node-less turn) nothing went to Node:
// nil at once.
func (s *Service) Fence(ctx context.Context) error {
	if s.local() {
		return nil
	}
	id := strconv.FormatUint(s.fenceID.Add(1), 10)
	ch := make(chan struct{})
	s.fenceMu.Lock()
	if s.fences == nil {
		s.fences = map[string]chan struct{}{}
	}
	s.fences[id] = ch
	s.fenceMu.Unlock()
	defer func() {
		s.fenceMu.Lock()
		delete(s.fences, id)
		s.fenceMu.Unlock()
	}()
	if err := s.Channel.SendUpstream(ctx, jsonx.Marshal(envelope{Type: "__alma_go", Op: "fence", ID: id})); err != nil {
		return err
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Register adds /ws/threads to the registry.
func Register(r *router.Registry, s *Service) {
	r.HandleWS("/ws/threads", Group, s.Channel)
}

// Run keeps the bridge connection to Node while the group is enabled.
func Run(ctx context.Context, r *router.Registry, s *Service) {
	if r.Enabled(Group) {
		go s.Channel.RunUpstream(ctx)
	}
}
