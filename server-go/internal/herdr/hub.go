package herdr

// G56 (PLAN.md): HerdrHub's reads and timers (electron/herdr/hub.ts start,
// stop, kick, onEvent, join, refresh, check, read and EventStream) over
// G53's HubState, and the old herdr's client (client.ts HerdrClient:
// snapshot and the topology event stream). A Go hub reads herdr the way
// Node's does: every POLL_MS, every IDLE_POLL_MS while neither herdr has
// a socket, a read soon after each event, a spinner-only title at most
// once a SPINNER_TITLE_MS, and an online hub kept online through reads
// that fail for up to OFFLINE_GRACE_MS while herdr's socket is still
// there.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The hub's timings: hub.ts POLL_MS, IDLE_POLL_MS, OFFLINE_GRACE_MS,
// RETRY_MS, DEBOUNCE_MS and SPINNER_TITLE_MS.
const (
	hubPoll         = 2 * time.Second
	hubIdlePoll     = 10 * time.Second
	hubOfflineGrace = 15 * time.Second
	hubRetry        = time.Second
	hubDebounce     = 80 * time.Millisecond
	hubSpinnerTitle = time.Second
)

// Backend is what the hub needs of a herdr (hub.ts Backend): where it
// may listen, the socket in use, a snapshot and its events.
type Backend interface {
	// Socket is the socket in use; SetSocket moves to another.
	Socket() string
	SetSocket(string)
	// Sockets lists where herdr may listen, most likely first.
	Sockets() []string
	// Snapshot reads herdr's snapshot on the socket in use.
	Snapshot(ctx context.Context) (*jsonx.Object, error)
	// Subscribe calls onEvent for each event until the returned function
	// is called or the stream drops (onClose). Neither is called before
	// Subscribe returns.
	Subscribe(onEvent func(event string, params *jsonx.Object), onClose func(error)) func()
}

// Clock is the hub's time (tests use a fake one).
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) Timer
}

// Timer is a Clock's timer.
type Timer interface{ Stop() bool }

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return time.AfterFunc(d, f)
}

// Listener gets the hub's messages: { type: "herdr" | "snapshot" |
// "status" | ... }. It is called with the hub locked, so it must not
// block or call the hub.
type Listener func(msg *jsonx.Object)

// eventStream is hub.ts EventStream: a stream that reopens after a
// backoff when it drops. The hub's lock guards it.
type eventStream struct {
	unsubscribe func()
	backoff     time.Duration
	retryAt     time.Time
}

// HerdrHub is hub.ts HerdrHub.
type HerdrHub struct {
	old, core Backend
	// Present is socketPresent; Home is os.homedir() for the reasons'
	// tilde.
	present func(string) bool
	home    string
	clock   Clock

	mu         sync.Mutex
	idle       *sync.Cond
	state      HubState
	setup      func() *jsonx.Object
	listeners  map[int]Listener
	nextID     int
	stopped    bool
	refreshing bool
	kickedMid  bool
	failing    time.Time // zero: reads are not failing
	backendsOn struct{ herdr, core bool }
	lastRead   struct{ herdr, core *heldRead }
	pollTimer  Timer
	debounce   Timer
	titleTimer Timer
	events     eventStream
	coreEvents eventStream
	// redecorateAsked counts Redecorate calls; redecorated is the count
	// the last apply (Redecorate's or the poll's) began after, under mu.
	redecorateAsked atomic.Uint64
	redecorated     uint64
}

type heldRead struct {
	snap *jsonx.Object
	at   time.Time
}

// HerdrHubOptions are NewHerdrHub's: Present (default: the file exists, or a
// Windows pipe), Home (os.UserHomeDir) and Clock (real time).
type HerdrHubOptions struct {
	Present func(string) bool
	Home    string
	Clock   Clock
}

// NewHerdrHub is new HerdrHub(client, core): core may be nil.
func NewHerdrHub(old, core Backend, o HerdrHubOptions) *HerdrHub {
	h := &HerdrHub{old: old, core: core, present: o.Present, home: o.Home, clock: o.Clock, stopped: true, listeners: map[int]Listener{}}
	if h.present == nil {
		p := &Probe{GOOS: runtime.GOOS}
		h.present = p.present
	}
	if h.clock == nil {
		h.clock = realClock{}
	}
	h.idle = sync.NewCond(&h.mu)
	h.events.backoff, h.coreEvents.backoff = time.Second, time.Second
	return h
}

func (h *HerdrHub) nowMs() float64 { return float64(h.clock.Now().UnixMilli()) }

// Start is start(): the first read now.
func (h *HerdrHub) Start() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.stopped {
		return
	}
	h.stopped = false
	h.clock.AfterFunc(0, h.refresh)
}

// Stop is stop(): no more reads, the event streams closed.
func (h *HerdrHub) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
	for _, t := range []Timer{h.pollTimer, h.debounce, h.titleTimer} {
		if t != nil {
			t.Stop()
		}
	}
	h.pollTimer, h.debounce, h.titleTimer = nil, nil, nil
	h.events.close()
	h.coreEvents.close()
}

// Kick is kick(): a read soon, e.g. after the phone changed something.
func (h *HerdrHub) Kick() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.kickLocked()
}

func (h *HerdrHub) kickLocked() {
	if h.stopped || h.debounce != nil {
		return
	}
	var t Timer
	t = h.clock.AfterFunc(hubDebounce, func() {
		h.mu.Lock()
		if h.debounce != t {
			h.mu.Unlock()
			return
		}
		h.debounce = nil
		if h.refreshing {
			h.kickedMid = true
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
		h.refresh()
	})
	h.debounce = t
}

// onEvent is onEvent: a read soon, but for a title that only moved its
// spinner, which waits for the next read or SPINNER_TITLE_MS.
func (h *HerdrHub) onEvent(event string, params *jsonx.Object) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if event == "title" && params != nil {
		terminal, ok := params.Val("terminal").(string)
		data := objOf(params.Val("data"))
		if ok && data != nil {
			if title, ok := data.Val("title").(string); ok {
				if h.state.TitleOnly(terminal, title) {
					if h.debounce == nil && h.titleTimer == nil && !h.stopped {
						var t Timer
						t = h.clock.AfterFunc(hubSpinnerTitle, func() {
							h.mu.Lock()
							defer h.mu.Unlock()
							if h.titleTimer != t {
								return
							}
							h.titleTimer = nil
							h.kickLocked()
						})
						h.titleTimer = t
					}
					return
				}
			}
		}
	}
	h.kickLocked()
}

// Join is join(): listener registered, the messages it missed and a way
// to leave.
func (h *HerdrHub) Join(l Listener) (initial []*jsonx.Object, leave func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := h.nextID
	h.nextID++
	h.listeners[id] = l
	initial = []*jsonx.Object{h.herdrMessage()}
	if s := h.state.Snapshot(); s != nil {
		initial = append(initial, snapshotMessage(s))
	}
	return initial, func() {
		h.mu.Lock()
		delete(h.listeners, id)
		h.mu.Unlock()
	}
}

// SetPaneExtras is setPaneExtras.
func (h *HerdrHub) SetPaneExtras(f func(paneID string, pane *jsonx.Object) *jsonx.Object) {
	h.mu.Lock()
	h.state.PaneExtras = f
	h.mu.Unlock()
}

// SetWorkspaceExtras is setWorkspaceExtras.
func (h *HerdrHub) SetWorkspaceExtras(f func(workspaceID string, panes []any) *jsonx.Object) {
	h.mu.Lock()
	h.state.WorkspaceExtras = f
	h.mu.Unlock()
}

// SetSetup is setSetup: where setting up Herdr Core stands (nil:
// undefined).
func (h *HerdrHub) SetSetup(f func() *jsonx.Object) {
	h.mu.Lock()
	h.setup = f
	h.mu.Unlock()
}

// Redecorate is redecorate(): the snapshot sent again because a pane's
// extras changed.
//
// Calls that waited on the lock while an apply ran share the next one:
// each asks after its change is made, so an apply begun after the ask
// sends it. A burst of pane extras landing at once (every pane's turn
// named on startup) is one decorate of the snapshot, not one per pane.
func (h *HerdrHub) Redecorate() {
	ask := h.redecorateAsked.Add(1)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.redecorated >= ask {
		return
	}
	h.redecorated = h.redecorateAsked.Load()
	if snap, changed, changes, ok := h.state.Redecorate(h.nowMs()); ok {
		h.sent(snap, changed, changes)
	}
}

// CurrentSnapshot is currentSnapshot() (nil before one). It takes no lock:
// the extras the hub calls holding it read it too.
func (h *HerdrHub) CurrentSnapshot() *jsonx.Object {
	return h.state.Current()
}

// RawSnapshot is rawSnapshot() (nil before one). Lock-free like CurrentSnapshot.
func (h *HerdrHub) RawSnapshot() *jsonx.Object {
	return h.state.RawCurrent()
}

// Online is isOnline().
func (h *HerdrHub) Online() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Online()
}

// Backends is backends(): which herdrs answered last.
func (h *HerdrHub) Backends() (herdr, core bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.state.Online() {
		return false, false
	}
	return h.backendsOn.herdr, h.backendsOn.core
}

// WhyOffline is whyOffline() (ok false: undefined).
func (h *HerdrHub) WhyOffline() (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Reason()
}

// Announce is announce(): the herdr message again, the setup changed.
func (h *HerdrHub) Announce() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcast(h.herdrMessage())
}

// Notify is notify(): a message of Alma's own to every listener.
func (h *HerdrHub) Notify(msg *jsonx.Object) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcast(msg)
}

// Check is check(): herdr read now (after a read under way); whether it
// answers.
func (h *HerdrHub) Check() bool {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return false
	}
	for h.refreshing {
		h.idle.Wait()
	}
	h.mu.Unlock()
	h.refresh()
	return h.Online()
}

func (h *HerdrHub) schedulePoll(d time.Duration) {
	if h.stopped {
		return
	}
	if h.pollTimer != nil {
		h.pollTimer.Stop()
	}
	var t Timer
	t = h.clock.AfterFunc(d, func() {
		h.mu.Lock()
		mine := h.pollTimer == t
		if mine {
			h.pollTimer = nil
		}
		h.mu.Unlock()
		if mine {
			h.refresh()
		}
	})
	h.pollTimer = t
}

// readResult is read()'s answer.
type readResult struct {
	snap             *jsonx.Object
	reason           string
	missing, refused bool
}

var refusedErr = lazyre.New(`\b(ECONNREFUSED|ENOENT)\b`)

// read is hub.ts read: the snapshot from the socket in use, or else from
// the first other candidate that answers, which becomes the one in use.
func (h *HerdrHub) read(b Backend, name string) readResult {
	current := b.Socket()
	all := b.Sockets()
	var sockets []string
	if h.present(current) {
		sockets = append(sockets, current)
	}
	for _, s := range all {
		if s != current && h.present(s) {
			sockets = append(sockets, s)
		}
	}
	if len(sockets) == 0 {
		where := make([]string, len(all))
		for i, s := range all {
			where[i] = h.tilde(s)
		}
		return readResult{missing: true, reason: "No " + name + " socket at " + strings.Join(where, ", ")}
	}
	failure := ""
	refused := true
	for _, s := range sockets {
		b.SetSocket(s)
		snap, err := b.Snapshot(context.Background())
		if err == nil {
			return readResult{snap: snap}
		}
		if failure == "" {
			failure = name + " at " + h.tilde(s) + " didn't answer: " + err.Error()
		}
		if !refusedErr.MatchString(err.Error()) {
			refused = false
		}
	}
	b.SetSocket(current)
	return readResult{reason: failure, refused: refused}
}

// readSafe is read with a panic in it (a snapshot shaped in a way the
// parsing did not expect) logged and taken as a failed read. It ran in a
// goroutine with nothing to catch it, so one odd pane took the whole
// server down, again on every restart (Discord: qbasic44).
func (h *HerdrHub) readSafe(b Backend, name string) (r readResult) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("[herdr] reading %s panicked: %v\n%s", name, e, debug.Stack())
			r = readResult{reason: name + " couldn't be read: " + fmt.Sprint(e)}
		}
	}()
	return h.read(b, name)
}

func (h *HerdrHub) tilde(p string) string {
	if h.home != "" && strings.HasPrefix(p, h.home) {
		return "~" + p[len(h.home):]
	}
	return p
}

// refresh is refresh(): both herdrs read, the hub online or offline, the
// merged snapshot applied and the next read scheduled.
func (h *HerdrHub) refresh() {
	h.mu.Lock()
	if h.stopped || h.refreshing {
		h.mu.Unlock()
		return
	}
	h.refreshing = true
	// This read has the titles a spinner moved.
	if h.titleTimer != nil {
		h.titleTimer.Stop()
		h.titleTimer = nil
	}
	h.mu.Unlock()

	var old, core readResult
	var wg sync.WaitGroup
	if h.core != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			core = h.readSafe(h.core, "herdr-core")
		}()
	}
	old = h.readSafe(h.old, "herdr")
	wg.Wait()

	h.mu.Lock()
	defer h.mu.Unlock()
	defer func() {
		h.refreshing = false
		h.idle.Broadcast()
		// Without this a kick landing mid-read was lost.
		if h.kickedMid {
			h.kickedMid = false
			h.kickLocked()
		}
	}()
	if h.stopped {
		return
	}
	now := h.clock.Now()
	hasCore := h.core != nil
	if old.snap == nil && (!hasCore || core.snap == nil) {
		stopped := (old.missing || old.refused) && (!hasCore || core.missing || core.refused)
		if h.state.Online() && !stopped {
			if h.failing.IsZero() {
				h.failing = now
			}
			if now.Sub(h.failing) < hubOfflineGrace {
				h.schedulePoll(hubRetry)
				return
			}
		}
		h.failing = time.Time{}
		// Herdr.app not installed isn't worth a word; it failing is.
		var parts []string
		if old.reason != "" {
			parts = append(parts, old.reason)
		}
		if hasCore && !core.missing && core.reason != "" {
			parts = append(parts, core.reason)
		}
		reason := strings.Join(parts, " · ")
		h.setOnline(false, &reason)
		if old.missing && (!hasCore || core.missing) {
			h.schedulePoll(hubIdlePoll)
		} else {
			h.schedulePoll(hubPoll)
		}
		return
	}
	h.failing = time.Time{}
	h.backendsOn.herdr, h.backendsOn.core = old.snap != nil, hasCore && core.snap != nil
	h.setOnline(true, nil)
	if old.snap != nil {
		h.events.ensure(h, h.old, func(string, *jsonx.Object) { h.Kick() })
	}
	if hasCore && core.snap != nil {
		h.coreEvents.ensure(h, h.core, h.onEvent)
	}
	// The other one answered: a read that failed for a moment, its socket
	// still there, keeps that backend's panes from its last read.
	held := func(r readResult, last *heldRead) *jsonx.Object {
		if r.snap != nil {
			return r.snap
		}
		if !r.missing && !r.refused && last != nil && now.Sub(last.at) < hubOfflineGrace {
			return last.snap
		}
		return nil
	}
	oldSnap := held(old, h.lastRead.herdr)
	var coreSnap *jsonx.Object
	if hasCore {
		coreSnap = held(core, h.lastRead.core)
	}
	if old.snap != nil {
		h.lastRead.herdr = &heldRead{old.snap, now}
	} else if oldSnap == nil {
		h.lastRead.herdr = nil
	}
	if hasCore && core.snap != nil {
		h.lastRead.core = &heldRead{core.snap, now}
	} else if coreSnap == nil {
		h.lastRead.core = nil
	}
	h.redecorated = h.redecorateAsked.Load()
	snap, changed, changes := h.state.Apply(MergeSnapshots(oldSnap, coreSnap), h.nowMs())
	h.sent(snap, changed, changes)
	h.schedulePoll(hubPoll)
}

// ensure is EventStream.ensure, with the hub locked.
func (e *eventStream) ensure(h *HerdrHub, b Backend, onEvent func(string, *jsonx.Object)) {
	if e.unsubscribe != nil || h.stopped || h.clock.Now().Before(e.retryAt) {
		return
	}
	started := h.clock.Now()
	var closed atomic.Bool
	var unsub func()
	unsub = b.Subscribe(onEvent, func(error) {
		if closed.Swap(true) {
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if e.unsubscribe == nil || h.stopped {
			return
		}
		e.unsubscribe = nil
		now := h.clock.Now()
		if now.Sub(started) > 10*time.Second {
			e.backoff = time.Second
		}
		// The first refresh after the backoff reopens the stream.
		e.retryAt = now.Add(e.backoff)
		e.backoff = min(e.backoff*2, 15*time.Second)
	})
	e.unsubscribe = func() {
		closed.Store(true)
		unsub()
	}
}

func (e *eventStream) close() {
	if e.unsubscribe != nil {
		e.unsubscribe()
	}
	e.unsubscribe = nil
}

// sent is the end of apply(): the snapshot when it changed, then each
// status change.
func (h *HerdrHub) sent(snap *jsonx.Object, changed bool, changes []*jsonx.Object) {
	if changed {
		h.broadcast(snapshotMessage(snap))
	}
	for _, c := range changes {
		m := jsonx.NewRecord(2)
		m.Set("type", "status")
		m.Set("change", c)
		h.broadcast(m)
	}
}

func snapshotMessage(snap *jsonx.Object) *jsonx.Object {
	m := jsonx.NewRecord(2)
	m.Set("type", "snapshot")
	m.Set("snapshot", snap)
	return m
}

func (h *HerdrHub) setOnline(on bool, reason *string) {
	if h.state.SetOnline(on, reason) {
		h.broadcast(h.herdrMessage())
	}
}

func (h *HerdrHub) herdrMessage() *jsonx.Object {
	var setup *jsonx.Object
	if h.setup != nil {
		setup = h.setup()
	}
	return h.state.HerdrMessage(setup)
}

func (h *HerdrHub) broadcast(msg *jsonx.Object) {
	for id := 0; id < h.nextID; id++ {
		if l, ok := h.listeners[id]; ok {
			func() {
				// One bad listener doesn't stop the rest.
				defer func() { _ = recover() }()
				l(msg)
			}()
		}
	}
}

// topologyEvents is client.ts TOPOLOGY_EVENTS.
var topologyEvents = []string{
	"workspace.created", "workspace.updated", "workspace.metadata_updated", "workspace.renamed",
	"workspace.moved", "workspace.reordered", "workspace.closed", "workspace.focused",
	"worktree.created", "worktree.opened", "worktree.removed",
	"tab.created", "tab.closed", "tab.focused", "tab.renamed", "tab.moved",
	"pane.created", "pane.closed", "pane.updated", "pane.focused", "pane.moved", "pane.exited",
	"pane.agent_detected", "layout.updated",
}

// RPCError is client.ts HerdrRpcError; Hint is what Herdr Core says to do
// about it ("" for nothing).
type RPCError struct{ Code, Message, Hint string }

func (e *RPCError) Error() string { return e.Message }

// OldClient is client.ts HerdrClient for the hub: the old herdr's
// snapshot and topology events, on the first of its sockets that answers.
type OldClient struct {
	sockets func() []string
	goos    string
	call    func(socket, line string, timeout time.Duration) (string, error)
	dial    func(socket string, timeout time.Duration) (io.ReadWriteCloser, error)
	seq     atomic.Int64
	mu      sync.Mutex
	socket  string
}

// NewOldClient is new HerdrClient(sockets); fallback is herdrSocketPath()
// for no candidates.
func NewOldClient(sockets func() []string, fallback string) *OldClient {
	c := &OldClient{sockets: sockets, goos: runtime.GOOS, call: ipcCall, dial: ipcDial}
	if l := sockets(); len(l) > 0 {
		c.socket = l[0]
	} else {
		c.socket = fallback
	}
	return c
}

func (c *OldClient) Socket() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.socket
}

func (c *OldClient) SetSocket(s string) {
	c.mu.Lock()
	c.socket = s
	c.mu.Unlock()
}

func (c *OldClient) Sockets() []string { return c.sockets() }

func (c *OldClient) line(method string, params any) string {
	o := jsonx.NewRecord(3)
	o.Set("id", "alma:"+jsonx.ToString(float64(c.seq.Add(1))))
	o.Set("method", method)
	o.Set("params", params)
	return jsonx.MarshalString(o)
}

// Call is call(method, params, timeoutMs): herdr's result, or its error.
func (c *OldClient) Call(method string, params any, timeout time.Duration) (any, error) {
	if params == nil {
		params = jsonx.NewObject()
	}
	ans, err := c.call(IPCPath(c.Socket(), c.goos), c.line(method, params), timeout)
	if err != nil {
		return nil, &RPCError{Code: "herdr_unavailable", Message: err.Error()}
	}
	v, err := jsonx.Parse([]byte(ans))
	if err != nil {
		return nil, err
	}
	resp := objOf(v)
	if resp == nil {
		return nil, errors.New("herdr answered no object")
	}
	if e := resp.Val("error"); jsonx.Truthy(e) {
		code, msg := "error", "herdr error"
		if eo := objOf(e); eo != nil {
			if s, ok := eo.Val("code").(string); ok {
				code = s
			}
			if s, ok := eo.Val("message").(string); ok {
				msg = s
			}
		}
		return nil, &RPCError{Code: code, Message: msg}
	}
	return resp.Val("result"), nil
}

// Snapshot is snapshot(): session.snapshot's snapshot.
func (c *OldClient) Snapshot(context.Context) (*jsonx.Object, error) {
	res, err := c.Call("session.snapshot", nil, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if r := objOf(res); r != nil {
		if s := objOf(r.Val("snapshot")); s != nil && jsonx.Truthy(r.Val("snapshot")) {
			return s, nil
		}
	}
	return nil, &RPCError{Code: "empty_snapshot", Message: "herdr returned no snapshot"}
}

// Subscribe is subscribe(): onEvent for every topology event until the
// returned function is called or the connection drops.
func (c *OldClient) Subscribe(onEvent func(string, *jsonx.Object), onClose func(error)) func() {
	socket := IPCPath(c.Socket(), c.goos)
	subs := make([]any, len(topologyEvents))
	for i, t := range topologyEvents {
		o := jsonx.NewRecord(1)
		o.Set("type", t)
		subs[i] = o
	}
	params := jsonx.NewRecord(1)
	params.Set("subscriptions", subs)
	line := c.line("events.subscribe", params) + "\n"

	var mu sync.Mutex
	var conn io.ReadWriteCloser
	closed := false
	finish := func(err error, tell bool) {
		mu.Lock()
		if closed {
			mu.Unlock()
			return
		}
		closed = true
		if conn != nil {
			conn.Close()
		}
		mu.Unlock()
		if tell {
			onClose(err)
		}
	}
	go func() {
		cn, err := c.dial(socket, 5*time.Second)
		if err != nil {
			finish(err, true)
			return
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			cn.Close()
			return
		}
		conn = cn
		mu.Unlock()
		if _, err := cn.Write([]byte(line)); err != nil {
			finish(err, true)
			return
		}
		r := bufio.NewReaderSize(cn, 64*1024)
		first := true
		for {
			l, err := readLine(r)
			if err != nil {
				finish(errors.New("herdr closed the event stream"), true)
				return
			}
			v, perr := jsonx.Parse(l)
			msg := objOf(v)
			if perr != nil || msg == nil {
				continue // a malformed line is skipped
			}
			if first {
				first = false
				if e := msg.Val("error"); jsonx.Truthy(e) {
					m := "subscribe failed"
					if eo := objOf(e); eo != nil {
						if s, ok := eo.Val("message").(string); ok {
							m = s
						}
					}
					finish(errors.New(m), true)
					return
				}
				continue
			}
			if ev, ok := msg.Val("event").(string); ok {
				onEvent(ev, nil)
			}
		}
	}()
	return func() { finish(nil, false) }
}

// readLine reads one line of at most MAX_LINE bytes, newline cut.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > 64*1024*1024 {
			return nil, errors.New("event line too large")
		}
		if err == nil {
			return buf[:len(buf)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}
