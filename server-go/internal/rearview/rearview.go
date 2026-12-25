// Package rearview is the Go port of the rearview ledger's read routes
// (electron/server.ts over electron/rearview.ts): GET /api/rearview/status,
// /entries, /stats and /entry/:id.
//
// Node's turns stay the ledger's only writer: lines are queued in memory
// and appended by a 500 ms timer, and the count and last milestone live in
// memory. Each Go read first calls Node's POST /__alma_go/rearview, which
// writes the queue out (as readEntries does) and answers the ledger
// directory, count and lastMilestone; Go then reads ledger.jsonl and
// meta.json itself. POST /api/rearview/ack and /freeze are in write.go.
//
// Defers, where Node's answer is not reproduced:
//   - no bridge, a bridge error, or a disabled ledger (init failed);
//   - a ledger or meta file that is not valid UTF-8 or holds a
//     lone-surrogate escape;
//   - for stats, a line whose m is not a string, or a mark or waypoint
//     named like an Object.prototype property (plain-object lookups);
//   - meta.json's ackedMilestone being an object or array;
//   - a query with a repeated, bracketed or undecodable key.
package rearview

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "rearview"

// State is what Node's bridge answers after flushing the queue.
type State struct {
	Enabled       bool
	Dir           string
	Count         float64
	LastMilestone float64
}

// Service serves the routes.
type Service struct {
	// Sync is POST /__alma_go/rearview.
	Sync func(ctx context.Context) (State, error)
	// Ledger, when set, is the ledger Go owns (ledger.go); Sync is unused.
	Ledger *Ledger
}

// Register adds the group's Go routes.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/rearview/status", Group, false, s.guard(s.status, false))
	r.Handle(http.MethodGet, "/api/rearview/entries", Group, false, s.guard(s.entries, false))
	r.Handle(http.MethodGet, "/api/rearview/stats", Group, false, s.guard(s.stats, false))
	r.Handle(http.MethodGet, "/api/rearview/entry/:id", Group, false, s.guard(s.entry, false))
	r.Handle(http.MethodPost, "/api/rearview/freeze", Group, true, s.guard(s.freeze, true))
	r.Handle(http.MethodPost, "/api/rearview/ack", Group, false, s.guard(s.ack, true))
}

// guard writes the owned ledger's queue out (as Node's readers do) and
// holds its files for the route: shared for a read, alone for ack/freeze.
func (s *Service) guard(h router.Handler, write bool) router.Handler {
	if s.Ledger == nil {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
		s.Ledger.Flush()
		if write {
			s.Ledger.io.Lock()
			defer s.Ledger.io.Unlock()
		} else {
			s.Ledger.io.RLock()
			defer s.Ledger.io.RUnlock()
		}
		return h(w, r, body, over)
	}
}

var errDefer = httpx.ErrDefer

var milestones = []float64{100, 500, 1000, 5000, 10000, 50000}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// protoKeys are Object.prototype's properties: byMark[k] on a plain object
// finds them.
var protoKeys = map[string]bool{
	"__proto__": true, "constructor": true, "hasOwnProperty": true, "isPrototypeOf": true,
	"propertyIsEnumerable": true, "toString": true, "toLocaleString": true, "valueOf": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

func (s *Service) sync(r *http.Request) (State, error) {
	if s != nil && s.Ledger != nil {
		// guard wrote the queue out.
		st := s.Ledger.State()
		if !st.Enabled {
			return State{}, errDefer
		}
		return st, nil
	}
	if s == nil || s.Sync == nil {
		return State{}, errDefer
	}
	st, err := s.Sync(r.Context())
	if err != nil || !st.Enabled || st.Dir == "" {
		return State{}, errDefer
	}
	return st, nil
}

// readText is fs.readFileSync(p, 'utf8') for files Node would decode the
// same way; missing is true when the file does not exist.
func readText(p string) (text string, missing bool, err error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", true, nil
	}
	if err != nil {
		return "", false, errDefer
	}
	if !utf8.Valid(b) || loneSurrogate.Match(b) {
		return "", false, errDefer
	}
	return string(b), false, nil
}

// readEntries is RearviewLedger.readEntries after the bridge's flush:
// the last limit non-empty lines, parsed, objects with a string c, newest
// first.
func readEntries(dir string, limit float64) ([]*jsonx.Object, error) {
	text, missing, err := readText(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		return nil, err
	}
	if missing {
		return []*jsonx.Object{}, nil
	}
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	lines = lines[sliceStart(-limit, len(lines)):]
	out := make([]*jsonx.Object, 0, len(lines))
	for i := len(lines) - 1; i >= 0; i-- {
		v, err := jsonx.Parse([]byte(lines[i]))
		if err != nil {
			continue
		}
		o, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		if _, ok := o.Val("c").(string); !ok {
			continue
		}
		out = append(out, o)
	}
	return out, nil
}

// sliceStart is Array.prototype.slice's start index for a number.
func sliceStart(start float64, n int) int {
	if math.IsNaN(start) {
		return 0
	}
	start = math.Trunc(start)
	if start < 0 {
		start += float64(n)
		if start < 0 {
			return 0
		}
		return int(start)
	}
	if start > float64(n) {
		return n
	}
	return int(start)
}

func (s *Service) status(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	st, err := s.sync(r)
	if err != nil {
		return err
	}
	var next any
	for _, m := range milestones {
		if m > st.Count {
			next = m
			break
		}
	}
	acked := 0.0
	text, missing, err := readText(filepath.Join(st.Dir, "meta.json"))
	if err != nil {
		return err
	}
	if !missing {
		if v, err := jsonx.Parse([]byte(text)); err == nil {
			if meta, ok := jsonx.AsObject(v); ok {
				switch a := meta.Val("ackedMilestone").(type) {
				case *jsonx.Object, []any:
					return errDefer
				default:
					if n := jsonx.ToNumber(a); !math.IsNaN(n) {
						acked = n
					}
				}
			}
		}
	}
	res := jsonx.NewObject()
	res.Set("count", st.Count)
	res.Set("lastMilestone", st.LastMilestone)
	res.Set("nextMilestone", next)
	res.Set("pendingMilestoneAck", st.LastMilestone > acked)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// limitParam is Number(req.query.limit) || 100.
func limitParam(r *http.Request) (float64, error) {
	if strings.ContainsAny(r.URL.RawQuery, "[]") {
		return 0, errDefer
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, errDefer
	}
	v, ok := q["limit"]
	if !ok {
		return 100, nil
	}
	if len(v) != 1 {
		return 0, errDefer
	}
	n := jsonx.StringToNumber(v[0])
	if n == 0 || math.IsNaN(n) {
		return 100, nil
	}
	return n, nil
}

func (s *Service) entries(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	st, err := s.sync(r)
	if err != nil {
		return err
	}
	es, err := readEntries(st.Dir, limit)
	if err != nil {
		return err
	}
	out := make([]any, len(es))
	for i, e := range es {
		out[i] = e
	}
	res := jsonx.NewObject()
	res.Set("entries", out)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

func (s *Service) entry(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	st, err := s.sync(r)
	if err != nil {
		return err
	}
	es, err := readEntries(st.Dir, 100000)
	if err != nil {
		return err
	}
	id := router.Param(r, "id")
	for _, e := range es {
		if v, ok := e.Val("i").(string); ok && v == id {
			httpx.JSON(w, r, http.StatusOK, e)
			return nil
		}
	}
	httpx.Error(w, r, http.StatusNotFound, "entry not found")
	return nil
}

func (s *Service) stats(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	st, err := s.sync(r)
	if err != nil {
		return err
	}
	es, err := readEntries(st.Dir, 100000)
	if err != nil {
		return err
	}
	byMark := jsonx.NewObject()
	for _, m := range []string{"✓", "!", "?"} {
		byMark.Set(m, 0.0)
	}
	byWaypoint := jsonx.NewObject()
	inc := func(o *jsonx.Object, k string) {
		n, _ := o.Val(k).(float64)
		o.Set(k, n+1)
	}
	stations := 0
	for _, e := range es {
		m, ok := e.Val("m").(string)
		if !ok || protoKeys[m] {
			return errDefer
		}
		inc(byMark, m)
		parts := strings.Split(e.Val("c").(string), ">")
		stations += len(parts)
		for _, p := range parts {
			w := p
			if strings.HasSuffix(w, "!") || strings.HasSuffix(w, "?") {
				w = w[:len(w)-1]
			}
			if protoKeys[w] {
				return errDefer
			}
			inc(byWaypoint, w)
		}
	}
	avg := 0.0
	if len(es) > 0 {
		avg = toFixed2(float64(stations) / float64(len(es)))
	}
	res := jsonx.NewObject()
	res.Set("total", float64(len(es)))
	res.Set("byMark", byMark)
	res.Set("byWaypoint", byWaypoint)
	res.Set("avgChainLength", avg)
	httpx.JSON(w, r, http.StatusOK, res)
	return nil
}

// toFixed2 is +x.toFixed(2): the n with n/100 - x closest to zero, the
// larger n on an exact tie (Go's 'f' formatting rounds ties to even).
func toFixed2(x float64) float64 {
	r := new(big.Rat).SetFloat64(x)
	r.Mul(r, big.NewRat(100, 1))
	r.Add(r, big.NewRat(1, 2))
	n := new(big.Int).Div(r.Num(), r.Denom()) // floor for x >= 0
	f, _ := strconv.ParseFloat(n.String()+"e-2", 64)
	return f
}

// Entries is RearviewLedger.readEntries(limit) for another group's route
// (support exports): the bridge's flush, then the ledger's last limit
// entries, newest first. A missing bridge or a disabled ledger defers.
func (s *Service) Entries(r *http.Request, limit float64) ([]*jsonx.Object, error) {
	if s != nil && s.Ledger != nil {
		s.Ledger.Flush()
		s.Ledger.io.RLock()
		defer s.Ledger.io.RUnlock()
	}
	st, err := s.sync(r)
	if err != nil {
		return nil, err
	}
	return readEntries(st.Dir, limit)
}

// SearchEntries is rearview.readEntries(limit) for the reference search
// (B84): a ledger with no folder is [] there, as in Node.
func (s *Service) SearchEntries(ctx context.Context, limit float64) ([]*jsonx.Object, error) {
	if s != nil && s.Ledger != nil {
		s.Ledger.Flush()
		s.Ledger.io.RLock()
		defer s.Ledger.io.RUnlock()
		st := s.Ledger.State()
		if st.Dir == "" {
			return []*jsonx.Object{}, nil
		}
		return readEntries(st.Dir, limit)
	}
	if s == nil || s.Sync == nil {
		return nil, errDefer
	}
	st, err := s.Sync(ctx)
	if err != nil {
		return nil, errDefer
	}
	if st.Dir == "" {
		return []*jsonx.Object{}, nil
	}
	return readEntries(st.Dir, limit)
}
