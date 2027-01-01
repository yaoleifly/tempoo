// Package genreg is the registry of running generations (go-bridge(turns) B24).
//
// One entry per thread that has a generation running: who owns it — Node
// (it streams the turn) or Go (Node prepared it, Go streams it) — and, for
// a Go turn, its turn id. Node's activeGenerations map (server.ts) is the
// mirror that its ~50 readers keep reading: every change to it reaches Go
// over the /ws/threads bridge socket as {op:"gen"} (generation-registry.ts),
// in order with the broadcasts, and a turn_run makes the entry Go's. So at
// every frame boundary both sides hold the same keys; only the owner is
// Go's alone.
//
// The registry decides who serves a control: a stop or a steer for a thread
// whose entry Go owns is served in Go (threads.Service); everything else
// goes to Node as before.
package genreg

import (
	"encoding/json"
	"log"
	"sort"
	"sync"
)

// Owner of a generation.
const (
	OwnerNode = "node"
	OwnerGo   = "go"
)

// Entry is one running generation.
type Entry struct {
	Owner  string
	TurnID string // Go turns only
	Gid    uint64 // B28: Node's generation id (its controller), 0 when unknown
}

// Registry is safe for concurrent use. The zero value is ready.
type Registry struct {
	mu sync.Mutex
	m  map[string]Entry

	// seq (B27): each running thread's insertion number, so Ordered lists
	// the threads in the order of Node's activeGenerations Map — a set on a
	// present key keeps its place, a delete then set moves it to the end.
	seq  map[string]uint64
	next uint64

	// claims (B26): sends Go forwarded to Node whose prepare has not
	// answered yet (claim_end), by thread → claim id → Go's decision.
	claims  map[string]map[string]string
	claimOf map[string]string // claim id → thread

	// steers (B28): each thread's steering queue, the message ids in order
	// (Node's pendingSteeringMessages keeps the bodies; {op:"steer"}).
	steers map[string][]string
	// bodies (B30): the queued messages themselves, aligned with steers
	// (Node's JSON, verbatim); a thread whose last set came without bodies
	// (or with a different count) has none here.
	bodies map[string][]json.RawMessage
	// local (G7 (d)): the Node-less Go turns (MarkLocal), thread → turn id.
	// Node never held their generation or steering queue, so its sync,
	// clear and bridge-down leave them (and their queues) as they are.
	local map[string]string
	// retaken (G25, retake.go): each thread's retried Go turns, old turn id
	// → the attempt that took the generation over.
	retaken map[string]map[string]string
	// writes (B30): Go-side writes in progress per thread (BeginWrite); a
	// claimed send's forward waits for them (WaitWrites).
	writes map[string]*writeGate
	// ack (B28): the last Node frame seq applied (Ack).
	ack uint64
	// minted / reserved (lifecycle endgame F1, create.go): the generation
	// ids Go minted, and the ones whose create has not come yet.
	minted   uint64
	reserved map[uint64]reservation

	// OnChange (B28), when set, runs after every change Go makes on its own
	// (a claim, a release, a Go turn's end) and after Ack — outside the lock.
	// The threads service sends the state to Node's mirror from it.
	OnChange func()
}

func (r *Registry) notify() {
	if f := r.OnChange; f != nil {
		f()
	}
}

// Claim decisions: what Go decided for a send before Node's prepare.
const (
	DecisionTurn      = "turn"      // nothing runs: a new turn
	DecisionFold      = "fold"      // a user message while a turn runs: fold or fork
	DecisionSupersede = "supersede" // a retry / edit / regenerate while a turn runs
)

// Claim records that Go forwarded a send for the thread to Node: from here
// until Node's claim_end the thread is busy (Busy), so the window between
// the send's user-row write and Node's activeGenerations.set is covered.
func (r *Registry) Claim(threadID, claimID, decision string) {
	if threadID == "" || claimID == "" {
		return
	}
	r.mu.Lock()
	if r.claims == nil {
		r.claims = map[string]map[string]string{}
		r.claimOf = map[string]string{}
	}
	if r.claims[threadID] == nil {
		r.claims[threadID] = map[string]string{}
	}
	r.claims[threadID][claimID] = decision
	r.claimOf[claimID] = threadID
	r.mu.Unlock()
	log.Printf("[genreg] thread %s: claimed by Go before prepare (claim %s, decision %s)", threadID, claimID, decision)
	r.notify()
}

// ClaimIdle is Claim with decision turn, taken only if the thread is not
// Busy, in one step (go-bridge(goal-continue): a turn Go starts itself
// must not fold into one that started in between). false = busy, nothing
// claimed.
func (r *Registry) ClaimIdle(threadID, claimID string) bool {
	if threadID == "" || claimID == "" {
		return false
	}
	r.mu.Lock()
	if _, running := r.m[threadID]; running || len(r.claims[threadID]) > 0 {
		r.mu.Unlock()
		return false
	}
	if r.claims == nil {
		r.claims = map[string]map[string]string{}
		r.claimOf = map[string]string{}
	}
	r.claims[threadID] = map[string]string{claimID: DecisionTurn}
	r.claimOf[claimID] = threadID
	r.mu.Unlock()
	log.Printf("[genreg] thread %s: claimed by Go before prepare (claim %s, decision %s)", threadID, claimID, DecisionTurn)
	r.notify()
	return true
}

// Release ends a claim (Node's claim_end, or the frame never reached Node).
// It returns the claim's thread and decision.
func (r *Registry) Release(claimID, outcome string) (threadID, decision string, ok bool) {
	r.mu.Lock()
	threadID, ok = r.claimOf[claimID]
	if ok {
		delete(r.claimOf, claimID)
		decision = r.claims[threadID][claimID]
		delete(r.claims[threadID], claimID)
		if len(r.claims[threadID]) == 0 {
			delete(r.claims, threadID)
		}
	}
	r.mu.Unlock()
	if ok {
		log.Printf("[genreg] thread %s: claim %s released (outcome %s)", threadID, claimID, outcome)
		r.notify()
	}
	return threadID, decision, ok
}

// Claimed reports whether a send for the thread is between Go's forward
// and Node's claim_end.
func (r *Registry) Claimed(threadID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.claims[threadID]) > 0
}

// Busy reports whether the thread has a generation running or a send
// being prepared (B22's rollback defers to Node then).
func (r *Registry) Busy(threadID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, running := r.m[threadID]
	return running || len(r.claims[threadID]) > 0
}

func (r *Registry) setLocked(threadID string, e Entry) {
	if r.m == nil {
		r.m = map[string]Entry{}
		r.seq = map[string]uint64{}
	}
	if _, ok := r.m[threadID]; !ok {
		r.next++
		r.seq[threadID] = r.next
	}
	r.m[threadID] = e
	if t, ok := r.local[threadID]; ok && (e.Owner != OwnerGo || e.TurnID != t) {
		delete(r.local, threadID)
	}
}

func (r *Registry) deleteLocked(threadID string) {
	delete(r.m, threadID)
	delete(r.seq, threadID)
	delete(r.local, threadID)
	delete(r.retaken, threadID)
}

// localLocked returns the threads of the Node-less turns still holding
// their entry, sorted (stale marks are dropped).
func (r *Registry) localLocked() []string {
	var ids []string
	for th, turn := range r.local {
		if e, ok := r.m[th]; ok && e.Owner == OwnerGo && e.TurnID == turn {
			ids = append(ids, th)
		} else {
			delete(r.local, th)
		}
	}
	sort.Strings(ids)
	return ids
}

// MarkLocal (G7 (d)) records that the thread's Go turn turnID is Node-less:
// Node holds no side of it, so a Node that connects (its sync) or goes
// away (Reset) does not end it. The mark goes with the entry. false: the
// thread's entry is not that Go turn's.
func (r *Registry) MarkLocal(threadID, turnID string) bool {
	r.mu.Lock()
	e, ok := r.m[threadID]
	ok = ok && turnID != "" && e.Owner == OwnerGo && e.TurnID == turnID
	if ok {
		if r.local == nil {
			r.local = map[string]string{}
		}
		r.local[threadID] = turnID
	}
	r.mu.Unlock()
	return ok
}

// Local reports whether the thread's entry is a Node-less Go turn's.
func (r *Registry) Local(threadID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.local[threadID]
	e, held := r.m[threadID]
	return ok && held && e.Owner == OwnerGo && e.TurnID == t
}

// NodeSet records a generation Node registered (activeGenerations.set). A new
// controller is a new generation: a Go turn that held the thread lost it.
func (r *Registry) NodeSet(threadID string) { r.NodeSetGen(threadID, 0) }

// NodeSetGen is NodeSet with Node's generation id (B28).
func (r *Registry) NodeSetGen(threadID string, gid uint64) {
	if threadID == "" {
		return
	}
	r.mu.Lock()
	prev, had := r.m[threadID]
	r.setLocked(threadID, Entry{Owner: OwnerNode, Gid: gid})
	r.mu.Unlock()
	if had && prev.Owner == OwnerGo {
		log.Printf("[genreg] thread %s: go turn %s superseded (owner node)", threadID, prev.TurnID)
	}
}

// NodeDelete records activeGenerations.delete.
func (r *Registry) NodeDelete(threadID string) {
	r.mu.Lock()
	prev, had := r.m[threadID]
	r.deleteLocked(threadID)
	r.mu.Unlock()
	if had && prev.Owner == OwnerGo {
		log.Printf("[genreg] thread %s: go turn %s ended in Node", threadID, prev.TurnID)
	}
}

// NodeClear records activeGenerations.clear.
func (r *Registry) NodeClear() {
	r.mu.Lock()
	keep := r.localLocked()
	m, seq := r.m, r.seq
	r.m, r.seq = nil, nil
	for _, th := range keep {
		r.setLocked(th, m[th])
		r.seq[th] = seq[th]
	}
	r.mu.Unlock()
	if len(keep) > 0 {
		log.Printf("[genreg] cleared (%d Node-less turn(s) kept)", len(keep))
		return
	}
	log.Printf("[genreg] cleared")
}

// NodeSync replaces the registry with Node's keys (a bridge (re)connect):
// owners Go still holds for a listed thread are kept, and the order is the
// order Node listed them in (its Map's).
func (r *Registry) NodeSync(threadIDs []string) { r.NodeSyncGen(threadIDs, nil) }

// NodeSyncGen is NodeSync with each thread's generation id (B28; gids[i] is
// threadIDs[i]'s, missing ones are 0).
func (r *Registry) NodeSyncGen(threadIDs []string, gids []uint64) {
	r.mu.Lock()
	next := make(map[string]Entry, len(threadIDs))
	seq := make(map[string]uint64, len(threadIDs))
	for i, id := range threadIDs {
		if id == "" {
			continue
		}
		if _, dup := next[id]; dup {
			continue
		}
		var gid uint64
		if i < len(gids) {
			gid = gids[i]
		}
		if e, ok := r.m[id]; ok && (gid == 0 || e.Gid == gid || e.Gid == 0) {
			e.Gid = gid
			next[id] = e
		} else {
			next[id] = Entry{Owner: OwnerNode, Gid: gid}
		}
		r.next++
		seq[id] = r.next
	}
	// G7 (d): a Node-less turn Node does not list was never Node's.
	kept := 0
	for _, th := range r.localLocked() {
		if _, listed := next[th]; listed {
			continue
		}
		next[th] = r.m[th]
		r.next++
		seq[th] = r.next
		kept++
	}
	r.m, r.seq = next, seq
	r.localLocked() // a listed thread whose entry went to Node
	r.mu.Unlock()
	if kept > 0 {
		log.Printf("[genreg] synced with Node: %d running (%d Node-less turn(s) kept)", len(next), kept)
		return
	}
	log.Printf("[genreg] synced with Node: %d running", len(next))
}

// GoOwn marks the thread's generation as Go's turn (turn_run). Only an entry
// Node registered can become Go's: Node's prepare set it before turn_run.
func (r *Registry) GoOwn(threadID, turnID string) bool {
	if threadID == "" || turnID == "" {
		return false
	}
	r.mu.Lock()
	prev, ok := r.m[threadID]
	if ok {
		r.setLocked(threadID, Entry{Owner: OwnerGo, TurnID: turnID, Gid: prev.Gid})
	}
	r.mu.Unlock()
	if ok {
		log.Printf("[genreg] thread %s: owner go (turn %s)", threadID, turnID)
	} else {
		log.Printf("[genreg] thread %s: turn %s not registered in Node, owner unchanged", threadID, turnID)
	}
	return ok
}

// GoOwnGen is GoOwn for turn_run with the generation id of Node's set
// (B29): the entry must hold that id — Go applied the set before turn_run,
// on the same socket — or the owner stays Node's (a later set, a delete:
// the turn is not this generation's any more). gid 0 is GoOwn.
func (r *Registry) GoOwnGen(threadID, turnID string, gid uint64) bool {
	if gid == 0 {
		return r.GoOwn(threadID, turnID)
	}
	if threadID == "" || turnID == "" {
		return false
	}
	r.mu.Lock()
	prev, ok := r.m[threadID]
	same := ok && prev.Gid == gid
	if same {
		r.setLocked(threadID, Entry{Owner: OwnerGo, TurnID: turnID, Gid: gid})
	}
	r.mu.Unlock()
	switch {
	case same:
		log.Printf("[genreg] thread %s: owner go (turn %s)", threadID, turnID)
		log.Printf("[genreg] thread %s: turn %s streams on gid %d (set acked before turn_run)", threadID, turnID, gid)
	case ok:
		log.Printf("[genreg] WARN thread %s: turn %s is for gid %d but the registry holds gid %d, owner unchanged", threadID, turnID, gid, prev.Gid)
	default:
		log.Printf("[genreg] WARN thread %s: turn %s (gid %d) not registered, owner unchanged", threadID, turnID, gid)
	}
	return same
}

// GoTurn returns the Go turn that owns the thread's generation.
func (r *Registry) GoTurn(threadID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[threadID]
	if !ok || e.Owner != OwnerGo {
		return "", false
	}
	return e.TurnID, true
}

// GoOwned reports whether a Go turn owns the thread's generation.
func (r *Registry) GoOwned(threadID string) bool {
	_, ok := r.GoTurn(threadID)
	return ok
}

// Running reports whether the thread has a generation running (either owner).
func (r *Registry) Running(threadID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.m[threadID]
	return ok
}

// Get returns the thread's entry.
func (r *Registry) Get(threadID string) (Entry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.m[threadID]
	return e, ok
}

// EndGo records that a Go turn's runner returned: the entry goes back to Node
// (which still holds the controller until finish) when the turn still owns it.
// For a Node-less (MarkLocal) turn, Node holds nothing of it, so an abnormal
// exit must delete the entry instead of flipping it to OwnerNode (which would
// permanently wedge Busy(threadID) == true).
func (r *Registry) EndGo(threadID, turnID string) {
	r.mu.Lock()
	e, ok := r.m[threadID]
	ended := ok && e.Owner == OwnerGo && e.TurnID == turnID
	if ended {
		if r.local[threadID] == turnID {
			r.deleteLocked(threadID)
		} else {
			r.setLocked(threadID, Entry{Owner: OwnerNode, Gid: e.Gid})
		}
	}
	r.mu.Unlock()
	if ended {
		r.notify()
	}
}

// BusyIDs returns every thread Busy holds (a generation running or a
// claim), sorted (B29: batch delete's skip list).
func (r *Registry) BusyIDs() []string {
	r.mu.Lock()
	out := make([]string, 0, len(r.m)+len(r.claims))
	for id := range r.m {
		out = append(out, id)
	}
	for id, c := range r.claims {
		if _, running := r.m[id]; !running && len(c) > 0 {
			out = append(out, id)
		}
	}
	r.mu.Unlock()
	sort.Strings(out)
	return out
}

// Keys returns the threads with a generation running, sorted.
func (r *Registry) Keys() []string {
	r.mu.Lock()
	out := make([]string, 0, len(r.m))
	for id := range r.m {
		out = append(out, id)
	}
	r.mu.Unlock()
	sort.Strings(out)
	return out
}

// Ordered returns the threads with a generation running in insertion order:
// the order of Node's activeGenerations.keys() (B27: the generating_snapshot
// Go builds from the registry).
func (r *Registry) Ordered() []string {
	all, _, _ := r.OrderedSplit()
	return all
}

// OrderedSplit returns the running threads in insertion order (all), split
// into Node-mirrored threads (nonLocal) and Go's Node-less turns (local),
// from one lock acquisition.
func (r *Registry) OrderedSplit() (all, nonLocal, local []string) {
	r.mu.Lock()
	all = make([]string, 0, len(r.m))
	for id := range r.m {
		all = append(all, id)
	}
	seq := r.seq
	sort.Slice(all, func(i, j int) bool { return seq[all[i]] < seq[all[j]] })
	nonLocal = make([]string, 0, len(all))
	local = make([]string, 0)
	for _, id := range all {
		e := r.m[id]
		if t, ok := r.local[id]; ok && e.Owner == OwnerGo && e.TurnID == t {
			local = append(local, id)
		} else {
			nonLocal = append(nonLocal, id)
		}
	}
	r.mu.Unlock()
	return all, nonLocal, local
}

// Reset empties the registry (the bridge to Node dropped) and returns the Go
// turns it held.
func (r *Registry) Reset() []string {
	r.mu.Lock()
	keep := r.localLocked()
	kept := make(map[string]bool, len(keep))
	for _, th := range keep {
		kept[th] = true
	}
	var turns []string
	for th, e := range r.m {
		if e.Owner == OwnerGo && !kept[th] {
			turns = append(turns, e.TurnID)
		}
	}
	m, seq, steers, bodies := r.m, r.seq, r.steers, r.bodies
	r.m, r.seq = nil, nil
	r.claims, r.claimOf = nil, nil
	r.steers, r.bodies, r.ack = nil, nil, 0
	r.reserved = nil
	// G7 (d): a Node-less turn and its queue do not need Node.
	for _, th := range keep {
		r.setLocked(th, m[th])
		r.seq[th] = seq[th]
		r.keepQueueLocked(th, steers, bodies)
	}
	r.mu.Unlock()
	sort.Strings(turns)
	if len(turns) > 0 {
		log.Printf("[genreg] reset: %d go turn(s) dropped", len(turns))
	}
	return turns
}

// SteerSet replaces the thread's steering queue (B28: Node's
// pendingSteeringMessages.set); an empty list deletes it.
func (r *Registry) SteerSet(threadID string, ids []string) {
	r.SteerSetBodies(threadID, ids, nil)
}

// SteerSetBodies is SteerSet with the queued messages (B30), aligned with
// ids. Bodies that do not line up with the ids are not kept: the thread
// then has none, never a stale one.
func (r *Registry) SteerSetBodies(threadID string, ids []string, bodies []json.RawMessage) {
	if threadID == "" {
		return
	}
	r.mu.Lock()
	delete(r.bodies, threadID)
	if len(ids) == 0 {
		delete(r.steers, threadID)
	} else {
		if r.steers == nil {
			r.steers = map[string][]string{}
		}
		r.steers[threadID] = append([]string(nil), ids...)
		r.setBodiesLocked(threadID, len(ids), bodies)
	}
	_, kept := r.bodies[threadID]
	r.mu.Unlock()
	if kept {
		log.Printf("[genreg] steer thread %s: %d queued, bodies in Go", threadID, len(ids))
		return
	}
	log.Printf("[genreg] steer thread %s: %d queued", threadID, len(ids))
}

func (r *Registry) setBodiesLocked(threadID string, n int, bodies []json.RawMessage) {
	if n == 0 || len(bodies) != n {
		return
	}
	cp := make([]json.RawMessage, n)
	for i, b := range bodies {
		if len(b) == 0 {
			return
		}
		cp[i] = append(json.RawMessage(nil), b...)
	}
	if r.bodies == nil {
		r.bodies = map[string][]json.RawMessage{}
	}
	r.bodies[threadID] = cp
}

// SteerAdoptBody (G4b) keeps the body of a steer Go wrote itself
// (threads/steeradd.go) for a queue whose last set came without bodies —
// Node's mirror leaves out a queue above the cap (B30), but this body never
// crossed a frame. Kept only where it completes the queue: the queue is this
// steer alone. Reports whether it was kept.
func (r *Registry) SteerAdoptBody(threadID, id string, body json.RawMessage) bool {
	r.mu.Lock()
	q := r.steers[threadID]
	_, has := r.bodies[threadID]
	ok := !has && len(q) == 1 && q[0] == id && len(body) > 0
	if ok {
		r.setBodiesLocked(threadID, 1, []json.RawMessage{body})
	}
	r.mu.Unlock()
	if ok {
		log.Printf("[genreg] steer thread %s: body of %s adopted from Go's add", threadID, id)
	}
	return ok
}

// SteerDelete empties the thread's steering queue.
func (r *Registry) SteerDelete(threadID string) {
	r.mu.Lock()
	_, had := r.steers[threadID]
	delete(r.steers, threadID)
	delete(r.bodies, threadID)
	r.mu.Unlock()
	if had {
		log.Printf("[genreg] steer thread %s: queue taken or dropped", threadID)
	}
}

// SteerAppend (G7 (d)) queues a steer Go wrote for a Node-less turn, whose
// queue only Go holds: the id at the end, and its body where the queue's
// bodies are all known (else the thread keeps none, as SteerSetBodies).
func (r *Registry) SteerAppend(threadID, id string, body json.RawMessage) {
	if threadID == "" || id == "" {
		return
	}
	r.mu.Lock()
	q := r.steers[threadID]
	b, has := r.bodies[threadID]
	aligned := len(q) == 0 || (has && len(b) == len(q))
	if r.steers == nil {
		r.steers = map[string][]string{}
	}
	r.steers[threadID] = append(append([]string(nil), q...), id)
	if aligned && len(body) > 0 {
		r.setBodiesLocked(threadID, len(q)+1, append(append([]json.RawMessage(nil), b...), body))
	} else {
		delete(r.bodies, threadID)
	}
	n := len(q) + 1
	_, kept := r.bodies[threadID]
	r.mu.Unlock()
	log.Printf("[genreg] steer thread %s: %d queued (Go's add, bodies in Go: %v)", threadID, n, kept)
	r.notify()
}

// SteerTake (G7 (d)) removes the steers a Node-less turn's fold took from
// the thread's queue; later ones stay, with their bodies.
func (r *Registry) SteerTake(threadID string, ids []string) {
	taken := make(map[string]bool, len(ids))
	for _, id := range ids {
		taken[id] = true
	}
	r.mu.Lock()
	q := r.steers[threadID]
	b, has := r.bodies[threadID]
	has = has && len(b) == len(q)
	var rest []string
	var restBodies []json.RawMessage
	for i, id := range q {
		if taken[id] {
			continue
		}
		rest = append(rest, id)
		if has {
			restBodies = append(restBodies, b[i])
		}
	}
	delete(r.bodies, threadID)
	if len(rest) == 0 {
		delete(r.steers, threadID)
	} else {
		r.steers[threadID] = rest
		if has {
			r.setBodiesLocked(threadID, len(rest), restBodies)
		}
	}
	r.mu.Unlock()
	log.Printf("[genreg] steer thread %s: %d taken by Go's fold, %d left", threadID, len(q)-len(rest), len(rest))
	r.notify()
}

// SteerClear empties every steering queue.
func (r *Registry) SteerClear() {
	r.mu.Lock()
	steers, bodies := r.steers, r.bodies
	r.steers, r.bodies = nil, nil
	for _, th := range r.localLocked() {
		r.keepQueueLocked(th, steers, bodies)
	}
	r.mu.Unlock()
}

// keepQueueLocked puts a Node-less turn's queue (and bodies) back from the
// maps a clear or sync replaced: Node never held it.
func (r *Registry) keepQueueLocked(threadID string, steers map[string][]string, bodies map[string][]json.RawMessage) {
	q := steers[threadID]
	if len(q) == 0 {
		return
	}
	if r.steers == nil {
		r.steers = map[string][]string{}
	}
	r.steers[threadID] = q
	if b, ok := bodies[threadID]; ok {
		if r.bodies == nil {
			r.bodies = map[string][]json.RawMessage{}
		}
		r.bodies[threadID] = b
	}
}

// SteerSync replaces every steering queue (a bridge (re)connect).
func (r *Registry) SteerSync(queues map[string][]string) {
	r.SteerSyncBodies(queues, nil)
}

// SteerSyncBodies is SteerSync with each queue's bodies (B30).
func (r *Registry) SteerSyncBodies(queues map[string][]string, bodies map[string][]json.RawMessage) {
	r.mu.Lock()
	prevSteers, prevBodies := r.steers, r.bodies
	r.steers, r.bodies = nil, nil
	for id, ids := range queues {
		if id == "" || len(ids) == 0 {
			continue
		}
		if r.steers == nil {
			r.steers = map[string][]string{}
		}
		r.steers[id] = append([]string(nil), ids...)
		r.setBodiesLocked(id, len(ids), bodies[id])
	}
	// G7 (d): a Node-less turn's queue is Go's alone.
	for _, th := range r.localLocked() {
		delete(r.steers, th)
		delete(r.bodies, th)
		r.keepQueueLocked(th, prevSteers, prevBodies)
	}
	n := len(r.steers)
	r.mu.Unlock()
	log.Printf("[genreg] steer synced with Node: %d queue(s)", n)
}

// Steers returns a copy of the thread's steering queue (nil when empty).
func (r *Registry) Steers(threadID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q := r.steers[threadID]; len(q) > 0 {
		return append([]string(nil), q...)
	}
	return nil
}

// SteerSnapshot returns the thread's queue and, when Go holds them, its
// bodies (B30), from one read: bodies is nil or exactly len(ids) long.
func (r *Registry) SteerSnapshot(threadID string) (ids []string, bodies []json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	q := r.steers[threadID]
	if len(q) == 0 {
		return nil, nil
	}
	ids = append([]string(nil), q...)
	if b := r.bodies[threadID]; len(b) == len(q) {
		bodies = make([]json.RawMessage, len(b))
		for i := range b {
			bodies[i] = append(json.RawMessage(nil), b[i]...)
		}
	}
	return ids, bodies
}

// Ack records that Node's frame seq has been applied, then notifies.
func (r *Registry) Ack(seq uint64) {
	r.mu.Lock()
	if seq > r.ack {
		r.ack = seq
	}
	r.mu.Unlock()
	r.notify()
}

// ThreadState is one thread in a State.
type ThreadState struct {
	Running bool   `json:"running"`
	Owner   string `json:"owner,omitempty"`
	TurnID  string `json:"turnId,omitempty"`
	Gid     uint64 `json:"gid,omitempty"`
	Claims  int    `json:"claims,omitempty"`
	// ClaimIDs (B29) are the claims' ids, sorted: Node takes out the ones
	// its unacked claim_end frames release (projected, not waited for).
	ClaimIDs []string `json:"claimIds,omitempty"`
	Steers   []string `json:"steers,omitempty"`
}

// State is the whole registry as of Ack (B28: the mirror frame's body).
type State struct {
	Ack     uint64                 `json:"ack"`
	Threads map[string]ThreadState `json:"threads"`
}

// State returns a copy of the registry: every thread that runs, holds a
// claim or has a steering queue.
func (r *Registry) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := State{Ack: r.ack, Threads: map[string]ThreadState{}}
	for id, e := range r.m {
		st.Threads[id] = ThreadState{Running: true, Owner: e.Owner, TurnID: e.TurnID, Gid: e.Gid}
	}
	for id, c := range r.claims {
		ts := st.Threads[id]
		ts.Claims = len(c)
		ts.ClaimIDs = make([]string, 0, len(c))
		for cid := range c {
			ts.ClaimIDs = append(ts.ClaimIDs, cid)
		}
		sort.Strings(ts.ClaimIDs)
		st.Threads[id] = ts
	}
	for id, q := range r.steers {
		ts := st.Threads[id]
		ts.Steers = append([]string(nil), q...)
		st.Threads[id] = ts
	}
	return st
}
