// Package userquestion is electron/user-question.ts in Go: the dispatcher
// for AskUserQuestion cards. A turn (Node's or Go's, an ACP agent's) asks;
// the card reaches the native app and the phones over
// /ws/handoff/user-questions; GET/POST /api/handoff/user-questions list and
// answer what is pending. Requests are keyed by requestId and may be pending
// concurrently.
//
// Node's turns ask through ServeNode (POST /__alma_go/user-questions-node,
// ALMA_GO_QUESTIONS_URL); Go's ACP agents call Request directly.
package userquestion

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/userwait"
)

// Group is the router group that hands the dispatcher to Go.
const Group = "user-questions"

const (
	defaultTimeout = 10 * time.Minute
	maxTimeout     = 30 * time.Minute
)

// Input is UserQuestionRequestInput. ThreadID and Metadata are nil when
// undefined; TimeoutMs is the raw value.
type Input struct {
	Source    any
	Questions any
	ThreadID  any
	Metadata  *jsonx.Object
	TimeoutMs any
}

// InputFrom reads an input object as Node's request body carries it.
func InputFrom(o *jsonx.Object) Input {
	in := Input{Source: o.Val("source"), Questions: o.Val("questions"), TimeoutMs: o.Val("timeoutMs")}
	if v, has := o.Get("threadId"); has {
		in.ThreadID = v
	}
	if m, ok := jsonx.AsObject(o.Val("metadata")); ok {
		in.Metadata = m
	}
	return in
}

// Result is UserQuestionResult.
type Result struct {
	RequestID string
	Action    string
	Answers   []any
	Reason    string
}

// JSON is the result as Node's object, key for key.
func (r Result) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("requestId", r.RequestID)
	o.Set("action", r.Action)
	answers := r.Answers
	if answers == nil {
		answers = []any{}
	}
	o.Set("answers", answers)
	o.Set("reason", r.Reason)
	return o
}

type entry struct {
	seq     uint64
	request *jsonx.Object
	count   int
	thread  any
	done    chan Result
	timer   *time.Timer
}

// Dispatcher holds the pending questions.
type Dispatcher struct {
	// NonInteractive is isNonInteractiveThread: automated threads (cron,
	// the chat channels) have no one to answer.
	NonInteractive func(threadID string) bool
	// ShownThread is the thread a card is shown under, where that is not
	// the thread that asked (a bot room member's hidden lane asks in its
	// room). nil: the thread that asked.
	ShownThread func(threadID string) string

	mu        sync.Mutex
	pending   map[string]*entry
	seq       uint64
	listeners map[uint64]func([]byte)
	nextL     uint64

	// emitMu orders a request's show before its resolved for every listener.
	emitMu sync.Mutex

	waits userwait.Tracker

	now func() time.Time
}

// Subscribe adds a transport listener; it receives each event's JSON and
// must not block. The return removes it.
func (d *Dispatcher) Subscribe(fn func(event []byte)) func() {
	d.mu.Lock()
	if d.listeners == nil {
		d.listeners = map[uint64]func([]byte){}
	}
	d.nextL++
	id := d.nextL
	d.listeners[id] = fn
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		delete(d.listeners, id)
		d.mu.Unlock()
	}
}

// SubscribeWithSnapshot adds a transport listener and returns the show
// events of the questions pending at that moment, oldest first. Both
// happen under one lock: a question raised after the snapshot reaches the
// listener, an answered one is in neither. A question raised just before
// the snapshot can be in both, which clients keyed by requestId take as
// an update.
func (d *Dispatcher) SubscribeWithSnapshot(fn func(event []byte)) (snapshot [][]byte, unsub func()) {
	d.mu.Lock()
	if d.listeners == nil {
		d.listeners = map[uint64]func([]byte){}
	}
	d.nextL++
	id := d.nextL
	d.listeners[id] = fn
	es := make([]*entry, 0, len(d.pending))
	for _, e := range d.pending {
		es = append(es, e)
	}
	sort.Slice(es, func(i, j int) bool { return es[i].seq < es[j].seq })
	snapshot = make([][]byte, 0, len(es))
	for _, e := range es {
		ev := jsonx.NewObject()
		ev.Set("type", "show")
		ev.Set("request", e.request)
		snapshot = append(snapshot, jsonx.Marshal(ev))
	}
	d.mu.Unlock()
	return snapshot, func() {
		d.mu.Lock()
		delete(d.listeners, id)
		d.mu.Unlock()
	}
}

func (d *Dispatcher) emit(event *jsonx.Object, still func() bool) {
	d.emitMu.Lock()
	defer d.emitMu.Unlock()
	d.mu.Lock()
	if still != nil && !still() {
		d.mu.Unlock()
		return
	}
	fns := make([]func([]byte), 0, len(d.listeners))
	ids := make([]uint64, 0, len(d.listeners))
	for id := range d.listeners {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		fns = append(fns, d.listeners[id])
	}
	d.mu.Unlock()
	b := jsonx.Marshal(event)
	for _, fn := range fns {
		fn(b)
	}
}

func (d *Dispatcher) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

const base36 = "0123456789abcdefghijklmnopqrstuvwxyz"

// newRequestID is createRequestId: user-question-<ms>-<8 base36 chars>.
func (d *Dispatcher) newRequestID() string {
	var sb strings.Builder
	sb.WriteString("user-question-")
	sb.WriteString(strconv.FormatInt(d.clock().UnixMilli(), 10))
	sb.WriteByte('-')
	for i := 0; i < 8; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(36))
		if err != nil {
			sb.WriteByte('0')
			continue
		}
		sb.WriteByte(base36[n.Int64()])
	}
	return sb.String()
}

func timeoutOf(v any) time.Duration {
	f, ok := v.(float64)
	if !ok || f <= 0 || f != f || f > 1e300 {
		return defaultTimeout
	}
	t := time.Duration(f * float64(time.Millisecond))
	if t > maxTimeout {
		return maxTimeout
	}
	return t
}

// Request is requestUserQuestion: it shows the card and waits for the
// answer, a decline or cancel, the timeout, or ctx (the turn's abort).
func (d *Dispatcher) Request(ctx context.Context, in Input) Result {
	declined := func() Result {
		return Result{RequestID: d.newRequestID(), Action: "decline", Answers: []any{}, Reason: "declined"}
	}
	if in.Metadata != nil && in.Metadata.Val("isSubagent") == true {
		return declined()
	}
	if tid, ok := in.ThreadID.(string); ok && tid != "" && d.NonInteractive != nil && d.NonInteractive(tid) {
		return declined()
	}
	questions, ok := in.Questions.([]any)
	if !ok || len(questions) == 0 {
		return declined()
	}
	requestID := d.newRequestID()
	req := jsonx.NewObject()
	req.Set("requestId", requestID)
	if in.Source != nil {
		req.Set("source", in.Source)
	}
	req.Set("questions", questions)
	if tid, ok := in.ThreadID.(string); ok && tid != "" && d.ShownThread != nil {
		req.Set("threadId", d.ShownThread(tid))
	} else if in.ThreadID != nil {
		req.Set("threadId", in.ThreadID)
	}
	if in.Metadata != nil {
		req.Set("metadata", in.Metadata)
	}
	if ctx.Err() != nil {
		return Result{RequestID: requestID, Action: "cancel", Answers: []any{}, Reason: "cancelled"}
	}
	e := &entry{request: req, count: len(questions), thread: in.ThreadID, done: make(chan Result, 1)}
	d.mu.Lock()
	if d.pending == nil {
		d.pending = map[string]*entry{}
	}
	d.seq++
	e.seq = d.seq
	d.pending[requestID] = e
	listeners := len(d.listeners)
	d.mu.Unlock()
	e.timer = time.AfterFunc(timeoutOf(in.TimeoutMs), func() { d.finalize(requestID, "decline", nil, "timeout") })
	stop := context.AfterFunc(ctx, func() { d.finalize(requestID, "cancel", nil, "cancelled") })
	defer stop()
	if listeners == 0 {
		// The headless server has no windows: with no client at all the
		// question is declined at once.
		d.finalize(requestID, "decline", nil, "no-window")
		return <-e.done
	}
	// The thread's turn clocks stop while the question waits (WaitState).
	tid, _ := in.ThreadID.(string)
	endWait := d.waits.Begin(tid)
	defer endWait()
	ev := jsonx.NewObject()
	ev.Set("type", "show")
	ev.Set("request", req)
	d.emit(ev, func() bool { return d.pending[requestID] == e })
	return <-e.done
}

// WaitState is whether a question of threadID waits for an answer now,
// and the time its questions have waited in all (userwait.AfterActive).
func (d *Dispatcher) WaitState(threadID string) (bool, time.Duration) {
	return d.waits.State(threadID)
}

func reasonOf(action string) string {
	switch action {
	case "accept":
		return "answered"
	case "decline":
		return "declined"
	}
	return "cancelled"
}

func (d *Dispatcher) finalize(requestID, action string, answers []any, reason string) bool {
	d.mu.Lock()
	e := d.pending[requestID]
	if e == nil {
		d.mu.Unlock()
		return false
	}
	delete(d.pending, requestID)
	d.mu.Unlock()
	if e.timer != nil {
		e.timer.Stop()
	}
	if reason == "" {
		reason = reasonOf(action)
	}
	if answers == nil {
		answers = []any{}
	}
	e.done <- Result{RequestID: requestID, Action: action, Answers: answers, Reason: reason}
	dec := jsonx.NewObject()
	dec.Set("requestId", requestID)
	dec.Set("action", action)
	dec.Set("reason", reason)
	ev := jsonx.NewObject()
	ev.Set("type", "resolved")
	ev.Set("decision", dec)
	d.emit(ev, nil)
	return true
}

// sanitizeAnswers is sanitizeAnswers: one {selected, custom?} per question.
func sanitizeAnswers(answers any, count int) []any {
	list, _ := answers.([]any)
	out := make([]any, count)
	for i := 0; i < count; i++ {
		a := jsonx.NewObject()
		selected := []any{}
		if i < len(list) {
			if rec, ok := jsonx.AsObject(list[i]); ok {
				if sel, ok := rec.Val("selected").([]any); ok {
					for _, s := range sel {
						if str, ok := s.(string); ok {
							selected = append(selected, str)
						}
					}
				}
				a.Set("selected", selected)
				if c, ok := rec.Val("custom").(string); ok {
					a.Set("custom", c)
				}
				out[i] = a
				continue
			}
		}
		a.Set("selected", selected)
		out[i] = a
	}
	return out
}

// Respond is respondToPendingUserQuestion: false when nothing is pending
// under requestID.
func (d *Dispatcher) Respond(requestID string, response any) bool {
	d.mu.Lock()
	e := d.pending[requestID]
	d.mu.Unlock()
	if e == nil {
		return false
	}
	action, answers := "cancel", []any{}
	if o, ok := jsonx.AsObject(response); ok {
		switch o.Val("action") {
		case "accept":
			action, answers = "accept", sanitizeAnswers(o.Val("answers"), e.count)
		case "decline":
			action = "decline"
		}
	}
	return d.finalize(requestID, action, answers, "")
}

// Pending is getPendingUserQuestions, oldest first.
func (d *Dispatcher) Pending() []any {
	d.mu.Lock()
	es := make([]*entry, 0, len(d.pending))
	for _, e := range d.pending {
		es = append(es, e)
	}
	d.mu.Unlock()
	sort.Slice(es, func(i, j int) bool { return es[i].seq < es[j].seq })
	out := make([]any, len(es))
	for i, e := range es {
		out[i] = e.request
	}
	return out
}

// CancelThread is cancelPendingQuestionsForThread.
func (d *Dispatcher) CancelThread(threadID string) {
	d.mu.Lock()
	var ids []string
	var seqs []uint64
	for id, e := range d.pending {
		if s, ok := e.thread.(string); ok && s == threadID {
			ids = append(ids, id)
			seqs = append(seqs, e.seq)
		}
	}
	d.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return seqs[i] < seqs[j] })
	for _, id := range ids {
		d.finalize(id, "cancel", nil, "cancelled")
	}
}

// NonInteractiveFromDB is isNonInteractiveThread over the database: a cron
// thread, or one mapped to a Telegram, Discord, Feishu or Lark chat. A read
// that fails answers false, as Node's catch does.
func NonInteractiveFromDB(db func() *sql.DB) func(string) bool {
	return func(threadID string) bool {
		h := db()
		if h == nil {
			return false
		}
		var title sql.NullString
		var meta sql.NullString
		err := h.QueryRow(`SELECT title, metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&title, &meta)
		if err == nil {
			if meta.Valid && meta.String != "" {
				var m map[string]any
				if json.Unmarshal([]byte(meta.String), &m) == nil && jsonx.Truthy(m["isCron"]) {
					return true
				}
			}
			if title.Valid && strings.HasPrefix(title.String, "⏰ Cron:") {
				return true
			}
		} else if err != sql.ErrNoRows {
			return false
		}
		var platform sql.NullString
		if err := h.QueryRow(`SELECT platform FROM channel_mappings WHERE thread_id = ? AND COALESCE(attached, 0) = 0 LIMIT 1`, threadID).Scan(&platform); err != nil {
			return false
		}
		switch platform.String {
		case "telegram", "discord", "feishu", "lark", "dingtalk":
			return true
		}
		return false
	}
}
