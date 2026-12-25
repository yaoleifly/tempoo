package threadshttp

// B45: clearing a goal and setting or stopping a loop run in Go.
//
//	DELETE /api/threads/:id/goal   clearGoalApi: metadata.goal dropped
//	                               (updateThread's merge with goal undefined),
//	                               goal_updated {threadId, goal: null}
//	PUT    /api/threads/:id/loop   setLoopApi: parseInterval, normalizeInterval
//	                               and createLoop (electron/loop.ts), the
//	                               optional model, metadata.loop
//	DELETE /api/threads/:id/loop   clearLoopApi: an active loop is stopped
//	                               ("stopped by user")
//
// Node's handlers take no busy check and neither do these: the write is one
// transaction over the metadata the transaction read. The loop scheduler
// stays in Node (one in-memory timer over the set of looping threads), so
// after a loop write threads-rt `loop-written` keeps that set, broadcasts
// loop_updated and starts or stops the timer, as setLoop and
// ensureLoopTimer/stopLoopTimerIfIdle do (G50/G208: Go's timer when it
// holds the loops, g23rt.go). Metadata Go does not read the
// same way (not an object, a lone surrogate) stays Node's.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/msgtree"
	"github.com/yetone/alma/server-go/internal/router"
)

func registerB45(r *router.Registry, s *Service) {
	r.Handle(http.MethodDelete, "/api/threads/:id/goal", Group, false, s.goalClear)
	r.Handle(http.MethodPut, "/api/threads/:id/loop", Group, true, s.loopDeferWatch(s.loopSet))
	r.Handle(http.MethodDelete, "/api/threads/:id/loop", Group, false, s.loopDeferWatch(s.loopClear))
}

// loopDeferWatch tells Go's loop timer of a loop write Node answers (G208:
// Node runs no loop timer then).
func (s *Service) loopDeferWatch(h router.Handler) router.Handler {
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		err := h(w, r, body, over)
		if errors.Is(err, httpx.ErrDefer) && s.LoopDeferred != nil {
			s.LoopDeferred(router.Param(r, "id"))
		}
		return err
	}
}

// electron/loop.ts constants.
const (
	loopMinInterval = 60_000
	loopMaxInterval = 24 * 60 * 60_000
	loopMaxUnits    = 4000 // MAX_PROMPT_LENGTH, UTF-16 units
)

// jsWS is JS `\s` as a character class body.
const jsWS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// ci spells an ASCII word case-insensitively: JS /i without the u flag
// folds only by toUpperCase to ASCII, where Go's (?i) would also take ſ
// and the Kelvin sign.
func ci(word string) string {
	var b strings.Builder
	for _, c := range word {
		b.WriteString("[" + strings.ToLower(string(c)) + strings.ToUpper(string(c)) + "]")
	}
	return b.String()
}

// parseInterval's patterns (electron/loop.ts LOOP_LEAD, LOOP_LEAD_TAIL,
// LOOP_TRAIL). The lead's `(?![a-z])` after the unit is the consumed
// `(?:[^A-Za-z]|$)` here, with the unit's end taken from its group.
const loopUnitsSrc = `seconds|second|secs|sec|s|秒钟|秒|minutes|minute|mins|min|m|分钟|分|hours|hour|hrs|hr|h|个小时|小时|个钟头|钟头|days|day|d|天|日`

var (
	loopWS       = `[` + jsWS + `]`
	loopUnitsCI  = ciAlts(loopUnitsSrc)
	loopLeadRE   = lazyre.New(`^(?:(?:` + ci("every") + `|每隔?)` + loopWS + `*([0-9]+)?|([0-9]+))` + loopWS + `*(` + loopUnitsCI + `)(?:[^A-Za-z]|$)`)
	loopLeadTail = lazyre.New(`^` + loopWS + `*(?:一次)?[` + jsWS + `,，:：]*`)
	loopTrailRE  = lazyre.New(`(?:` + loopWS + `+` + ci("every") + loopWS + `+|[` + jsWS + `,，]*每隔?` + loopWS + `*)([0-9]+)?` + loopWS + `*(` + loopUnitsCI + `)` + loopWS + `*(?:一次)?[` + jsWS + `。.!！]*$`)
)

// ciAlts is ci over each ASCII alternative of an alternation.
func ciAlts(src string) string {
	parts := strings.Split(src, "|")
	for i, p := range parts {
		if p != "" && p[0] < 0x80 {
			parts[i] = ci(p)
		}
	}
	return strings.Join(parts, "|")
}

// loopUnitMs is loop.ts unitMs.
func loopUnitMs(unit string) float64 {
	switch strings.ToLower(unit) {
	case "s", "sec", "secs", "second", "seconds", "秒", "秒钟":
		return 1000
	case "m", "min", "mins", "minute", "minutes", "分", "分钟":
		return 60_000
	case "h", "hr", "hrs", "hour", "hours", "小时", "个小时", "钟头", "个钟头":
		return 3_600_000
	}
	return 86_400_000
}

// loopDefaultInterval is loop.ts DEFAULT_INTERVAL_MS: a text naming no
// interval loops every ten minutes, never at the one-minute floor.
const loopDefaultInterval = 10 * 60_000

// parseInterval is loop.ts parseInterval; ms=0 with has=false is null.
func parseInterval(input string) (ms float64, has bool, prompt string) {
	text := jsonx.TrimJS(input)
	if m := loopLeadRE.FindStringSubmatchIndex(text); m != nil {
		n := 1.0
		if m[2] >= 0 {
			n, _ = strconv.ParseFloat(text[m[2]:m[3]], 64)
		} else if m[4] >= 0 {
			n, _ = strconv.ParseFloat(text[m[4]:m[5]], 64)
		}
		rest := text[m[7]:]
		rest = rest[len(loopLeadTail.FindString(rest)):]
		return n * loopUnitMs(text[m[6]:m[7]]), true, jsonx.TrimJS(rest)
	}
	if m := loopTrailRE.FindStringSubmatchIndex(text); m != nil {
		n := 1.0
		if m[2] >= 0 && m[3] > m[2] {
			n, _ = strconv.ParseFloat(text[m[2]:m[3]], 64)
		}
		return n * loopUnitMs(text[m[4]:m[5]]), true, jsonx.TrimJS(text[:m[0]])
	}
	return 0, false, text
}

// normalizeInterval is loop.ts normalizeInterval.
func normalizeInterval(ms float64) float64 {
	rounded := jsRound(ms/60_000) * 60_000
	if rounded == 0 || math.IsNaN(rounded) {
		rounded = loopMinInterval
	}
	return math.Min(loopMaxInterval, math.Max(loopMinInterval, rounded))
}

// describeInterval is loop.ts describeInterval for a normalized interval.
func describeInterval(ms float64) string {
	n := int64(ms)
	switch {
	case n%86_400_000 == 0:
		return strconv.FormatInt(n/86_400_000, 10) + "d"
	case n%3_600_000 == 0:
		return strconv.FormatInt(n/3_600_000, 10) + "h"
	}
	return jsonx.FormatNumber(jsRound(ms/60_000)) + "m"
}

// threadExists reads whether the row is there, inside the write.
func threadExists(ctx context.Context, tx dbtx, id string) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM chat_threads WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// metaEntry is getGoal/getLoop: metadata[key] when it is truthy and its
// `need` property is a string.
func metaEntry(cur *jsonx.Object, key, need string) *jsonx.Object {
	v := cur.Val(key)
	if _, ok := propVal(v, need).(string); !ok || !jsonx.Truthy(v) {
		return nil
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// errNoWrite rolls a metadata write back when there is nothing to write.
var errNoWrite = errors.New("no active loop, nothing to write")

func (s *Service) goalClear(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db, err := s.writeDB()
	if err != nil {
		return err
	}
	threadID := router.Param(r, "id")
	ctx := r.Context()
	var cleared any
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		if ok, err := threadExists(ctx, tx, threadID); !ok {
			return err // a missing thread: updateThread writes nothing
		}
		return msgtree.UpdateMetadata(ctx, tx, threadID, false, func(cur *jsonx.Object) (*jsonx.Object, error) {
			if g := metaEntry(cur, "goal", "condition"); g != nil {
				cleared = g.Val("condition")
			}
			// {...metadata, goal: undefined}: JSON.stringify drops the key.
			// The merge clones cur after this returns.
			cur.Delete("goal")
			return jsonx.NewObject(), nil
		})
	}); err != nil {
		return httpx.ErrDefer // nothing was written
	}
	log.Printf("[threads-b45] goal thread %s: cleared in Go", threadID)
	ev := jsonx.NewObject()
	ev.Set("threadId", threadID)
	ev.Set("goal", nil)
	s.broadcast(ctx, "goal_updated", ev)
	out := jsonx.NewObject()
	out.Set("cleared", cleared)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// loopWritten is Node's half of a loop write: the looping set,
// loop_updated (written) and the timer (start: ensureLoopTimer, else
// stopLoopTimerIfIdle).
func (s *Service) loopWritten(ctx context.Context, threadID string, loop *jsonx.Object, written, start bool) {
	var l any
	if loop != nil {
		l = loop
	}
	if s.loopWrittenIdle(ctx, threadID, l, written, start) { // G23: g23rt.go
		return
	}
	if _, err := s.threadsRT(ctx, "loop-written", "threadId", threadID, "loop", l, "written", written, "start", start); err != nil {
		log.Printf("[threads-b45] loop thread %s: Node's scheduler did not answer: %v", threadID, err)
	}
}

func (s *Service) loopSet(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Node == nil {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	// String(req.body?.prompt ?? '').trim()
	rawV := in.Val("prompt")
	raw := ""
	if rawV != nil {
		raw = jsonx.ToString(rawV)
	}
	if strings.ContainsRune(raw, '�') {
		return httpx.ErrDefer
	}
	raw = jsonx.TrimJS(raw)
	if raw == "" {
		httpx.Error(w, r, http.StatusBadRequest, "prompt is required")
		return nil
	}
	model := ""
	if v := in.Val("model"); jsonx.Truthy(v) {
		if model, ok = v.(string); !ok {
			return httpx.ErrDefer // updateThread would store a non-text model
		}
	}
	ms, has, parsedPrompt := parseInterval(raw)
	if !has {
		ms = 0
	}
	given := jsonx.ToNumber(in.Val("intervalMs"))
	if !in.Has("intervalMs") {
		given = math.NaN()
	}
	interval := float64(loopDefaultInterval)
	switch {
	case given != 0 && !math.IsNaN(given):
		interval = given
	case ms != 0 && !math.IsNaN(ms):
		interval = ms
	}
	interval = normalizeInterval(normalizeInterval(interval)) // setLoopApi, then createLoop
	prompt := parsedPrompt
	if prompt == "" {
		prompt = raw
	}
	prompt, ok = cutUnits(jsonx.TrimJS(prompt), loopMaxUnits)
	if !ok {
		return httpx.ErrDefer
	}
	loop := jsonx.NewObject()
	loop.Set("prompt", prompt)
	loop.Set("intervalMs", interval)
	loop.Set("startedAt", float64(time.Now().UnixMilli()))
	loop.Set("iterations", float64(0))

	ctx := r.Context()
	id := router.Param(r, "id")
	found := false
	if err := writeTx(ctx, db, func(tx *sql.Tx) error {
		ok, err := threadExists(ctx, tx, id)
		if !ok {
			return err
		}
		found = true
		if model != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET model = ?, updated_at = ? WHERE id = ?`, model, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), id); err != nil {
				return err
			}
		}
		return msgtree.UpdateMetadata(ctx, tx, id, false, func(*jsonx.Object) (*jsonx.Object, error) {
			upd := jsonx.NewObject()
			upd.Set("loop", loop)
			return upd, nil
		})
	}); err != nil {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "thread not found")
		return nil
	}
	log.Printf("[threads-b45] loop thread %s: Go wrote loop every %s", id, describeInterval(interval))
	s.loopWritten(ctx, id, loop, true, true)
	out := jsonx.NewObject()
	out.Set("loop", loop)
	out.Set("interval", describeInterval(interval))
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

func (s *Service) loopClear(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Node == nil {
		return httpx.ErrDefer
	}
	db, err := s.db()
	if err != nil {
		return err
	}
	ctx := r.Context()
	id := router.Param(r, "id")
	var stopped any
	var next *jsonx.Object
	outcome := "" // missing, none, stopped (an active loop stopped)
	err = writeTx(ctx, db, func(tx *sql.Tx) error {
		ok, err := threadExists(ctx, tx, id)
		if !ok {
			if err == nil {
				outcome = "missing"
			}
			return err
		}
		return msgtree.UpdateMetadata(ctx, tx, id, false, func(cur *jsonx.Object) (*jsonx.Object, error) {
			l := metaEntry(cur, "loop", "prompt")
			if l != nil {
				stopped = l.Val("prompt")
			}
			if l == nil || jsonx.Truthy(l.Val("stoppedAt")) { // isLoopActive
				outcome = "none"
				return nil, errNoWrite
			}
			next = l.Clone()
			next.Set("stoppedAt", float64(time.Now().UnixMilli()))
			next.Set("stoppedReason", "stopped by user")
			outcome = "stopped"
			upd := jsonx.NewObject()
			upd.Set("loop", next)
			return upd, nil
		})
	})
	switch {
	case outcome == "" || (outcome == "stopped" && err != nil):
		return httpx.ErrDefer // unreadable metadata or a failed commit: nothing was written
	case outcome == "stopped":
		log.Printf("[threads-b45] loop thread %s: stopped in Go", id)
	default:
		next = nil
	}
	s.loopWritten(ctx, id, next, next != nil, false)
	out := jsonx.NewObject()
	out.Set("stopped", stopped)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
