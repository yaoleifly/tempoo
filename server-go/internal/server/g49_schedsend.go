package server

// G49: a scheduled send no longer starts Node. While Node is idle Go
// serves GET/PUT/DELETE /api/threads/:id/scheduled-send
// (server.ts getScheduledSendApi / setScheduledSendApi /
// clearScheduledSendApi) and holds the timer (armScheduledSendTimer /
// tickScheduledSends): a due send is cleared, broadcast, and goes out as a
// turn of source "scheduled-send" through StartTurn, which the idle driver
// runs Node-less (threads.IdleSource). When Node is asked for, Go's timer
// stops and Node's restoreScheduledSends takes over the sends on disk
// (G209: not when Go took them, g209_schedown.go).
//
// Node keeps them when ALMA_NODE_GEN_LAZY_SCHEDULEDSEND=1 (the routes) or
// ALMA_NODE_SCHEDULEDSEND=1 (the timer: a launch with a send starts Node).
// Mirrors electron/scheduledSend.ts: change both together.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

const (
	schedMaxText  = 4000                     // MAX_TEXT_LENGTH
	schedMaxAhead = 30 * 24 * 60 * 60 * 1000 // MAX_AHEAD_MS
)

// schedSend is ScheduledSend.
type schedSend struct {
	text      string
	at        float64
	createdAt float64
}

func (s schedSend) object() *jsonx.Object {
	o := jsonx.NewRecord(3)
	o.Set("text", s.text)
	o.Set("at", s.at)
	o.Set("createdAt", s.createdAt)
	return o
}

// readSchedSend is readScheduledSend over a parsed metadata value.
func readSchedSend(metadata any) (schedSend, bool) {
	meta, ok := jsonx.AsObject(metadata)
	if !ok || meta == nil {
		return schedSend{}, false
	}
	o, ok := jsonx.AsObject(meta.Val("scheduledSend"))
	if !ok || o == nil {
		return schedSend{}, false
	}
	text, ok := o.Val("text").(string)
	if !ok || jsonx.TrimJS(text) == "" {
		return schedSend{}, false
	}
	at, ok := o.Val("at").(float64)
	if !ok || math.IsNaN(at) || math.IsInf(at, 0) {
		return schedSend{}, false
	}
	created := at
	if c, ok := o.Val("createdAt").(float64); ok {
		created = c
	}
	return schedSend{text: text, at: at, createdAt: created}, true
}

// schedRFC3339 is the ISO 8601 form Date.parse and time.Parse read alike
// (a zone given; no zone is local time in Date.parse).
var schedRFC3339 = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`)

// schedDecimal is a string Number() reads as Go's ParseFloat does.
var schedDecimal = lazyre.New(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

func jsRoundF(x float64) float64 { return math.Floor(x + 0.5) }

// schedParseAt is parseAt; known=false for a string Go does not parse as
// V8 would (Node's).
func schedParseAt(v any) (at float64, ok, known bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 {
			return 0, false, true
		}
		return jsRoundF(x), true, true
	case string:
		t := jsonx.TrimJS(x)
		if t == "" {
			return 0, false, true
		}
		if schedDecimal.MatchString(t) {
			n := jsonx.StringToNumber(t)
			if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
				return 0, false, true
			}
			return jsRoundF(n), true, true
		}
		if !schedRFC3339.MatchString(x) {
			return 0, false, false // Number() hex/Infinity, Date.parse's other forms
		}
		tm, err := time.Parse(time.RFC3339Nano, x)
		if err != nil {
			return 0, false, false
		}
		return float64(tm.UnixMilli()), true, true
	}
	return 0, false, true
}

// schedCreate is createScheduledSend; known=false: Node's to answer.
func schedCreate(b *jsonx.Object, now float64) (send schedSend, errMsg string, known bool) {
	var text string
	switch v := b.Val("text").(type) {
	case nil:
	case string:
		text = v
	case bool, float64:
		text = jsonx.ToString(v)
	default:
		return schedSend{}, "", false
	}
	text = jsonx.TrimJS(text)
	if text == "" {
		return schedSend{}, "text is required", true
	}
	if len(utf16.Encode([]rune(text))) > schedMaxText {
		return schedSend{}, "text is longer than 4000 characters", true
	}
	at, ok, known := schedParseAt(b.Val("at"))
	if !known {
		return schedSend{}, "", false
	}
	if !ok {
		return schedSend{}, "at must be a time (ms epoch or ISO 8601)", true
	}
	if at-now > schedMaxAhead {
		return schedSend{}, "at is more than 30 days ahead", true
	}
	return schedSend{text: text, at: math.Max(at, now), createdAt: now}, "", true
}

// schedNextDelay is nextCheckDelay; ok=false for null.
func schedNextDelay(sends []schedSend, now float64, holding bool) (time.Duration, bool) {
	if len(sends) == 0 {
		return 0, false
	}
	if holding {
		return 3 * time.Second, true
	}
	soonest := sends[0].at
	for _, s := range sends[1:] {
		soonest = math.Min(soonest, s.at)
	}
	ms := math.Min(60_000, math.Max(1_000, soonest-now))
	return time.Duration(ms) * time.Millisecond, true
}

// schedSendInGo: Go holds the sends of a launch that leaves Node idle.
func (s *Server) schedSendInGo() bool {
	return os.Getenv("ALMA_NODE_SCHEDULEDSEND") != "1" && s.Child != nil && s.Threads != nil && s.Threads.Controls()
}

// schedTimer is Go's armScheduledSendTimer while Node is idle.
type schedTimer struct {
	kick chan struct{}
	mu   sync.Mutex
	dead bool
}

func (t *schedTimer) poke() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dead {
		return false
	}
	select {
	case t.kick <- struct{}{}:
	default:
	}
	return true
}

func (t *schedTimer) stop() {
	t.mu.Lock()
	t.dead = true
	t.mu.Unlock()
}

// schedDeps is what a tick reaches outside the database (tests fake it).
type schedDeps struct {
	db        func() *sql.DB
	busy      func(threadID string) bool
	startTurn func(threadID string, frame []byte) (claim string, sent, busy bool)
	broadcast func(ctx context.Context, row *jsonx.Object)
	need      func(reason string)
	now       func() float64
	owned     bool // G209: Go holds the sends for the run; a tick never stops
}

func (s *Server) schedDeps() schedDeps {
	return schedDeps{
		db: s.DB,
		busy: func(id string) bool {
			g := s.Threads.Gen()
			return g != nil && g.Busy(id)
		},
		startTurn: s.Threads.StartTurn,
		broadcast: func(ctx context.Context, row *jsonx.Object) {
			if err := s.Bridge.ThreadSync(ctx, "thread_updated", row); err != nil {
				log.Printf("[ScheduledSend] thread_updated: %v", err)
			}
		},
		need: func(reason string) {
			if s.lazyWants() {
				s.need(reason)
			}
		},
		now: func() float64 { return float64(time.Now().UnixMilli()) },
	}
}

// scheduledSendIdle starts Go's timer on an idle launch; it ends when Node
// is asked for (Node's restoreScheduledSends then has them).
func (s *Server) scheduledSendIdle(ctx context.Context) {
	if !s.schedSendInGo() || s.Bridge == nil {
		return
	}
	t := &schedTimer{kick: make(chan struct{}, 1)}
	s.schedMu.Lock()
	s.sched = t
	s.schedMu.Unlock()
	d := s.schedDeps()
	if d.owned = s.schedTake(); d.owned { // G209: g209_schedown.go
		go schedRun(ctx, t, d, 5*time.Second)
		return
	}
	wctx, cancel := context.WithCancel(ctx)
	go func() {
		_ = s.Child.WaitDemanded(wctx)
		t.stop()
		cancel()
	}()
	go schedRun(wctx, t, d, 5*time.Second)
}

// schedPoke is armScheduledSendTimer(0); false when Go's timer is not
// running (Node's has the sends).
func (s *Server) schedPoke() bool {
	s.schedMu.Lock()
	t := s.sched
	s.schedMu.Unlock()
	return t != nil && t.poke()
}

// schedRun is the timer: the first look after first (restore's 5 s), then
// each tick's delay or a poke.
func schedRun(ctx context.Context, t *schedTimer, d schedDeps, first time.Duration) {
	wait, armed := first, true
	for {
		var fire <-chan time.Time
		var tm *time.Timer
		if armed {
			tm = time.NewTimer(wait)
			fire = tm.C
		}
		select {
		case <-ctx.Done():
			if tm != nil {
				tm.Stop()
			}
			return
		case <-t.kick:
		case <-fire:
		}
		if tm != nil {
			tm.Stop()
		}
		var stop bool
		wait, armed, stop = schedTick(ctx, d)
		if stop {
			t.stop()
			return
		}
	}
}

var errSchedGone = errors.New("scheduled send gone")

// schedTick is tickScheduledSends over the database's sends. stop: Node
// was asked for and has them now. Owned (G209), it never stops: what fails
// is looked at again.
func schedTick(ctx context.Context, d schedDeps) (wait time.Duration, armed, stop bool) {
	db := d.db()
	if db == nil {
		return schedIdleCheck, d.owned, !d.owned
	}
	type found struct {
		id   string
		send schedSend
	}
	var all []found
	rows, err := db.QueryContext(ctx, `SELECT id, metadata FROM chat_threads WHERE metadata IS NOT NULL AND instr(metadata, 'scheduledSend') > 0`)
	if err != nil {
		return schedUnreadable(d, err)
	}
	for rows.Next() {
		var id string
		var raw sql.NullString
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return schedUnreadable(d, err)
		}
		v, err := jsonx.Parse([]byte(raw.String))
		if err != nil {
			if d.owned {
				continue // Node's list reads it as no metadata
			}
			rows.Close()
			d.need("scheduled sends unreadable")
			return 0, false, true
		}
		if send, ok := readSchedSend(v); ok {
			all = append(all, found{id, send})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return schedUnreadable(d, err)
	}

	now := d.now()
	var pending []schedSend
	holding := false
	for _, f := range all {
		if f.send.at > now {
			pending = append(pending, f.send)
			continue
		}
		if d.busy(f.id) {
			holding = true
			pending = append(pending, f.send)
			continue
		}
		// Cleared before the turn starts, so a slow start can never send it twice.
		var row *jsonx.Object
		err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
			cur, err := threadshttp.ThreadRow(tx, f.id)
			if err != nil {
				return err
			}
			if cur == nil {
				return errSchedGone
			}
			if _, ok := readSchedSend(cur.Val("metadata")); !ok {
				return errSchedGone
			}
			row, err = schedWrite(tx, f.id, nil)
			return err
		})
		if errors.Is(err, errSchedGone) {
			continue
		}
		if err != nil {
			log.Printf("[ScheduledSend] thread %s: clear in Go: %v", f.id, err)
			if d.owned { // looked at again shortly
				holding = true
				pending = append(pending, f.send)
				continue
			}
			d.need("scheduled send")
			return 0, false, true
		}
		if row == nil {
			continue // gone meanwhile
		}
		d.broadcast(ctx, row)
		model, _ := row.Val("model").(string)
		if model == "" {
			log.Printf("[ScheduledSend] thread %s has no model — dropped", f.id)
			continue
		}
		log.Printf("[ScheduledSend] thread %s: sending (%ds after its time)", f.id, int64(jsRoundF((now-f.send.at)/1000)))
		claim, sent, busy := d.startTurn(f.id, schedFrame(f.id, model, f.send.text))
		if sent {
			log.Printf("[ScheduledSend] thread %s: turn started from Go (claim %s)", f.id, claim)
			continue
		}
		// Not started: the send goes back on the thread, as if never cleared.
		if err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
			var err error
			row, err = schedWrite(tx, f.id, &f.send)
			return err
		}); err != nil {
			log.Printf("[ScheduledSend] thread %s: restore in Go: %v", f.id, err)
		} else if row != nil {
			d.broadcast(ctx, row)
		}
		if !busy {
			d.need("scheduled send")
			if !d.owned {
				return 0, false, true
			}
		}
		holding = true
		pending = append(pending, f.send)
	}
	wait, armed = schedNextDelay(pending, d.now(), holding)
	if !armed && d.owned {
		wait, armed = schedIdleCheck, true
	}
	return wait, armed, false
}

// schedUnreadable: the sends could not be read. Owned, the next look tries
// again; otherwise Node is asked for and has them.
func schedUnreadable(d schedDeps, err error) (time.Duration, bool, bool) {
	if d.owned {
		log.Printf("[ScheduledSend] could not read scheduled sends in Go (next look tries again): %v", err)
		return schedIdleCheck, true, false
	}
	d.need("scheduled sends unreadable")
	return 0, false, true
}

// schedWrite is setScheduledSend's write: metadata.scheduledSend (null to
// clear), updatedAt kept. When clearing a scheduled send on a thread snoozed
// for a usage limit, also clears the usage-limit snooze fields so it wakes.
func schedWrite(tx *sql.Tx, threadID string, send *schedSend) (*jsonx.Object, error) {
	meta := jsonx.NewObject()
	if send == nil {
		meta.Set("scheduledSend", nil)
		if row, err := threadshttp.ThreadRow(tx, threadID); err == nil && row != nil {
			if md, _ := jsonx.AsObject(row.Val("metadata")); md != nil && md.Val("snoozeReason") == "usage_limit" {
				meta.Set("snoozedUntil", nil)
				meta.Set("snoozedAt", nil)
				meta.Set("snoozeReason", nil)
			}
		}
	} else {
		meta.Set("scheduledSend", send.object())
	}
	up := jsonx.NewObject()
	up.Set("metadata", meta)
	return threadshttp.UpdateThread(tx, threadID, up, true)
}

// schedFrame is the generate_response of generateChatResponse(threadId,
// model, {role:'user', parts:[text]}, {source:'scheduled-send',
// userMessageMetadata:{almaScheduledSend:true}}).
func schedFrame(threadID, model, text string) []byte {
	return automatedFrame(threadID, model, text, "scheduled-send", "almaScheduledSend")
}

// schedSurrogate: a JSON surrogate escape, which Go's decoding replaces
// where Node keeps it.
var schedSurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

// schedRouteOK: Go answers the route (Node idle, or Go holding the sends,
// G209; Go's timer running).
func (s *Server) schedRouteOK() bool {
	if !lazyIdleOn("SCHEDULEDSEND") || !(s.schedOwned() || s.nodeIdle()) || s.DB() == nil || s.Bridge == nil {
		return false
	}
	s.schedMu.Lock()
	t := s.sched
	s.schedMu.Unlock()
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.dead
}

// schedRead is getScheduledSend in a read transaction; found=false: no
// thread.
func schedRead(ctx context.Context, db *sql.DB, threadID string) (send schedSend, has, found bool, err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return schedSend{}, false, false, err
	}
	defer tx.Rollback()
	row, err := threadshttp.ThreadRow(tx, threadID)
	if err != nil || row == nil {
		return schedSend{}, false, false, err
	}
	send, has = readSchedSend(row.Val("metadata"))
	return send, has, true, nil
}

// GET /api/threads/:id/scheduled-send.
func (s *Server) schedGetIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.schedRouteOK() {
		return httpx.ErrDefer
	}
	send, has, _, err := schedRead(r.Context(), s.DB(), router.Param(r, "threadId"))
	if err != nil {
		return httpx.ErrDefer
	}
	out := jsonx.NewRecord(1)
	if has {
		out.Set("scheduledSend", send.object())
	} else {
		out.Set("scheduledSend", nil)
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// PUT /api/threads/:id/scheduled-send {text, at, model?}.
func (s *Server) schedPutIdle(w http.ResponseWriter, r *http.Request, b []byte, over bool) error {
	if !s.schedRouteOK() || schedSurrogate.Match(b) {
		return httpx.ErrDefer
	}
	body, ok := pipBody(r, b, over)
	if !ok {
		return httpx.ErrDefer
	}
	ctx, db, threadID := r.Context(), s.DB(), router.Param(r, "threadId")
	_, _, found, err := schedRead(ctx, db, threadID)
	if err != nil {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "thread not found")
		return nil
	}
	send, msg, known := schedCreate(body, float64(time.Now().UnixMilli()))
	if !known {
		return httpx.ErrDefer
	}
	if msg != "" {
		httpx.Error(w, r, http.StatusBadRequest, msg)
		return nil
	}
	model := body.Val("model")
	if jsonx.Truthy(model) {
		if _, ok := model.(string); !ok {
			return httpx.ErrDefer
		}
	}
	var row *jsonx.Object
	err = threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
		if jsonx.Truthy(model) {
			up := jsonx.NewObject()
			up.Set("model", model)
			if _, err := threadshttp.UpdateThread(tx, threadID, up, false); err != nil {
				return err
			}
		}
		var err error
		row, err = schedWrite(tx, threadID, &send)
		return err
	})
	if err != nil {
		return httpx.ErrDefer
	}
	log.Printf("[ScheduledSend] thread %s: set for %s", threadID, time.UnixMilli(int64(send.at)).UTC().Format("2006-01-02T15:04:05.000Z"))
	if row != nil {
		if err := s.Bridge.ThreadSync(ctx, "thread_updated", row); err != nil {
			log.Printf("[ScheduledSend] thread_updated: %v", err)
		}
	}
	s.schedPoke()
	out := jsonx.NewRecord(1)
	out.Set("scheduledSend", send.object())
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// DELETE /api/threads/:id/scheduled-send.
func (s *Server) schedDeleteIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.schedRouteOK() {
		return httpx.ErrDefer
	}
	ctx, db, threadID := r.Context(), s.DB(), router.Param(r, "threadId")
	send, has, _, err := schedRead(ctx, db, threadID)
	if err != nil {
		return httpx.ErrDefer
	}
	out := jsonx.NewRecord(1)
	if !has {
		out.Set("cancelled", nil)
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	}
	var row *jsonx.Object
	if err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		row, err = schedWrite(tx, threadID, nil)
		return err
	}); err != nil {
		return httpx.ErrDefer
	}
	log.Printf("[ScheduledSend] thread %s: cancelled", threadID)
	if row != nil {
		if err := s.Bridge.ThreadSync(ctx, "thread_updated", row); err != nil {
			log.Printf("[ScheduledSend] thread_updated: %v", err)
		}
	}
	s.schedPoke()
	out.Set("cancelled", send.text)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// registerSchedSendIdle registers the routes (router group g22-idle).
func (s *Server) registerSchedSendIdle(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/threads/:threadId/scheduled-send", g22IdleGroup, false, s.schedGetIdle)
	r.Handle(http.MethodPut, "/api/threads/:threadId/scheduled-send", g22IdleGroup, true, s.schedDeferPoke(s.schedPutIdle))
	r.Handle(http.MethodDelete, "/api/threads/:threadId/scheduled-send", g22IdleGroup, false, s.schedDeferPoke(s.schedDeleteIdle))
}
