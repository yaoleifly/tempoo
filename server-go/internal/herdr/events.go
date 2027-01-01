package herdr

// /ws/herdr from Go (index.ts serveEvents): what one client hears, the
// hub's messages with the pins, the archived count and the move into
// Herdr Core on connect. The socket itself (accept, ping, close) is the
// server's; EventQueue is what it writes from.

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// eventsBackedUp is serveEvents' ws.bufferedAmount limit: a client that
// can't keep up misses intermediate states, and the next snapshot it
// receives is complete.
const eventsBackedUp = 4 * 1024 * 1024

// ErrEventsClosed is Next's answer once the queue is closed.
var ErrEventsClosed = errors.New("herdr events closed")

// EventQueue is one socket's messages on their way out: Send queues one
// unless the socket is closed or 4 MiB wait to go (ws.bufferedAmount);
// the server's writer takes them with Next, in turn.
type EventQueue struct {
	mu     sync.Mutex
	msgs   [][]byte
	bytes  int
	limit  int // 0: none
	closed bool
	drain  bool // refuses what comes; closes once what waits went
	ready  chan struct{}
}

// NewEventQueue is an open, empty queue.
func NewEventQueue() *EventQueue { return NewEventQueueLimit(eventsBackedUp) }

// NewEventQueueLimit is an open, empty queue that skips what comes while
// limit bytes wait (0: never; the chat socket, which sends while OPEN).
func NewEventQueueLimit(limit int) *EventQueue {
	return &EventQueue{limit: limit, ready: make(chan struct{}, 1)}
}

// Send queues raw; false when it was skipped.
func (q *EventQueue) Send(raw []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.drain || (q.limit > 0 && q.bytes >= q.limit) {
		return false
	}
	q.msgs = append(q.msgs, raw)
	q.bytes += len(raw)
	select {
	case q.ready <- struct{}{}:
	default:
	}
	return true
}

// Next is the next message to write; it waits for one, and ends with
// ctx's error or ErrEventsClosed.
func (q *EventQueue) Next(ctx context.Context) ([]byte, error) {
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return nil, ErrEventsClosed
		}
		if len(q.msgs) > 0 {
			raw := q.msgs[0]
			q.msgs[0] = nil
			q.msgs = q.msgs[1:]
			q.bytes -= len(raw)
			q.mu.Unlock()
			return raw, nil
		}
		if q.drain {
			q.closed = true
			q.mu.Unlock()
			return nil, ErrEventsClosed
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-q.ready:
		}
	}
}

// Drain refuses what comes; Next gives what waits, then ErrEventsClosed
// (ws.send then ws.close: the messages sent before the close go out).
func (q *EventQueue) Drain() {
	q.mu.Lock()
	q.drain = true
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// Close drops what waits and refuses what comes (readyState not OPEN).
func (q *EventQueue) Close() {
	q.mu.Lock()
	q.closed = true
	q.msgs, q.bytes = nil, 0
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// EventsOptions are one /ws/herdr client's.
type EventsOptions struct {
	// Phone: a client other than the desktop (?client=desktop); Deltas:
	// ?delta=1, snapshots after the first go out as what changed.
	Phone, Deltas bool
	// Send writes a message to the socket; false when it was skipped.
	Send func(raw []byte) bool
	// Pins is pins.list() (nil: none); PinnedWorkspaces is
	// pins.listWorkspaces() (nil: none); Groups is TabGroups() (nil: none);
	// Later is LaterTabs() (nil: none); Done is DoneTabs() (nil: none);
	// Archived is archivedCount() (nil: the runtime's ArchivedCount).
	Pins             func() []any
	PinnedWorkspaces func() []any
	Groups           func() *jsonx.Object
	Later            func() *jsonx.Object
	Done             func() *jsonx.Object
	SmartCategories  func() *jsonx.Object
	Archived         func() int
}

// JoinEvents is serveEvents without the socket: the client joins the
// hub, hears what it missed, the pins, the archived count and the move's
// state, and the hub reads herdr again. leave is the socket's close.
func (r *Runtime) JoinEvents(o EventsOptions) (leave func()) {
	// Another computer's Alma watching is no sign the phone app knows the feature.
	if o.Phone {
		r.MarkPhoneSeen()
	}
	// Read before the client's lock is taken: the hub tells its listeners
	// under its own lock, and a listener waits for the client's.
	tabs := []any{}
	if o.Pins != nil {
		if l := o.Pins(); l != nil {
			tabs = l
		}
	}
	workspaces := []any{}
	if o.PinnedWorkspaces != nil {
		if l := o.PinnedWorkspaces(); l != nil {
			workspaces = l
		}
	}
	var groups *jsonx.Object
	if o.Groups != nil {
		groups = o.Groups()
	}
	var later *jsonx.Object
	if o.Later != nil {
		later = o.Later()
	}
	var done *jsonx.Object
	if o.Done != nil {
		done = o.Done()
	}
	var smartCats *jsonx.Object
	if o.SmartCategories != nil {
		smartCats = o.SmartCategories()
	}
	var archived int
	if o.Archived != nil {
		archived = o.Archived()
	} else {
		archived = r.ArchivedCount()
	}
	migrate := r.Migration.Message()

	var mu sync.Mutex
	out := eventSender(o.Deltas, r.o.Getenv("ALMA_NO_WS_SNAPSHOT_DEDUP") == "1", o.Send)
	send := func(msg *jsonx.Object) {
		mu.Lock()
		defer mu.Unlock()
		out(msg)
	}
	// The client hears what it missed before anything the hub says next.
	mu.Lock()
	initial, leaveHub := r.Hub.Join(send)
	for _, m := range initial {
		out(m)
	}
	out(obj("type", "pins", "tabs", tabs, "workspaces", workspaces))
	if groups != nil {
		out(obj("type", "groups", "groups", groups))
	}
	if later != nil {
		out(obj("type", "later", "tabs", later))
	}
	if done != nil {
		out(obj("type", "done", "tabs", done))
	}
	if smartCats != nil {
		out(obj("type", "smart_categories", "state", smartCats))
	}
	out(obj("type", "archived", "count", float64(archived)))
	out(migrate)
	mu.Unlock()
	r.Hub.Kick()
	return leaveHub
}

// eventSender is serveEvents' send: with deltas, snapshotSender;
// otherwise each message as it is, a snapshot the same as the last one
// sent left out (unless noDedup, ALMA_NO_WS_SNAPSHOT_DEDUP=1).
func eventSender(deltas, noDedup bool, send func(raw []byte) bool) func(msg *jsonx.Object) {
	sendJSON := func(msg *jsonx.Object) bool { return send(jsonx.Marshal(msg)) }
	if deltas {
		return SnapshotSender(sendJSON)
	}
	var last [sha256.Size]byte
	sentOne := false
	return func(msg *jsonx.Object) {
		if msg.Val("type") != "snapshot" {
			sendJSON(msg)
			return
		}
		raw, hash, cached := snapshotMessageJSON(msg)
		if noDedup {
			if !cached {
				raw = jsonx.Marshal(msg)
			}
			send(raw)
			return
		}
		if !cached {
			raw = jsonx.Marshal(msg)
			hash = sha256.Sum256(raw)
		}
		if sentOne && hash == last {
			return
		}
		if !send(raw) {
			return
		}
		last, sentOne = hash, true
	}
}

// snapshotMessageJSON is Marshal(msg) and its sha256 from the snapshot's
// kept encoding, when msg is snapshotMessage's {type, snapshot} for one.
func snapshotMessageJSON(msg *jsonx.Object) (raw []byte, sum [sha256.Size]byte, ok bool) {
	if msg.Len() != 2 {
		return nil, sum, false
	}
	keys := msg.Keys()
	if keys[0] != "type" || keys[1] != "snapshot" {
		return nil, sum, false
	}
	snap, isObj := msg.Val("snapshot").(*jsonx.Object)
	e := snapEncOf(snap)
	if !isObj || e == nil {
		return nil, sum, false
	}
	raw, sum = e.message()
	return raw, sum, true
}
