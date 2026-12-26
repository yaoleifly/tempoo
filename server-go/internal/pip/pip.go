// Package pip is the floating "watch the agent work" panel's stack
// (electron/pip: pipStack.ts, computerUsePip.ts, pipFrameSources.ts) as the
// headless server keeps it. The headless server opens no panel window, so
// the stack is open: false with bounds: null, and every Electron window
// step (render, fit to content, the saved position, a user closing the
// panel or one item) does nothing; what is left is the presentations
// themselves, which the native desktop reads from GET /api/pip/state and
// draws, polling GET /api/pip/frame for each picture.
//
// A presentation is a browser mirror (POST /api/pip/present,
// /api/iab/pip/show) or the Computer-Use mirror, raised by every
// computer-use action and closed 90 s after the last one. A computer
// item's picture comes from a capture pump against the computer-use
// daemon, running while its frame is polled; a browser item's picture is
// the in-app browser's, which the headless server never has bound.
//
// Node, started with ALMA_GO_PIP=1, adds no presentation of its own.
package pip

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Group is the route group's kill-switch name (ALMA_GO_ROUTES=-pip leaves
// the stack to Node).
const Group = "pip"

// ComputerItemID is COMPUTER_PIP_ITEM_ID: the one Computer-Use presentation.
const ComputerItemID = "computer:desktop"

const (
	invalidateDelay = 420 * time.Millisecond // the item's exit before it goes
	idleClose       = 90 * time.Second       // IDLE_CLOSE_MS
)

// Options is what the stack reads and how it keeps time.
type Options struct {
	// Now is the clock (nil: time.Now).
	Now func() time.Time
	// AfterFunc runs f once after d; the returned func cancels it (nil:
	// time.AfterFunc).
	AfterFunc func(d time.Duration, f func()) (stop func())
	// Every runs f every d until the returned func is called (nil: a
	// time.Ticker).
	Every func(d time.Duration, f func()) (stop func())
	// Enabled is settings.computerUsePipEnabled !== false (nil: on).
	Enabled func(ctx context.Context) bool
	// Daemon is the computer-use daemon the capture pump asks for pictures
	// (nil: no pump, a computer item waits for its first frame).
	Daemon Daemon
	// TempDir is os.tmpdir() (the pump's picture files).
	TempDir string
	// NoBrowser is the in-app browser's error for a workspace with no
	// browser bound (iabManager.resolve).
	NoBrowser func(ws any) string
	// IabPipHost forwards POST /api/iab/pip/{show,hide,toggle,status} to a
	// connected native desktop host when present (returning ok=false when no
	// host is connected so the headless fallback handles it).
	IabPipHost func(ctx context.Context, action string, req *jsonx.Object) (status int, out any, ok bool)
	// Logf writes the pump's failures (nil: none).
	Logf func(format string, args ...any)
}

// Service is the stack.
type Service struct {
	opts Options

	mu     sync.Mutex
	order  []string // the items' keys, in insertion order (a Map's)
	items  map[string]*record
	active any // activeItemId: nil (null) or the item's id
	pumps  map[string]*pump

	lastAction time.Time // markComputerUseAction (zero: never)
	idleGen    int       // the Computer-Use idle timer's generation
	idleStop   func()
	lastTarget *target
}

type target struct{ bundle, pid any }

// New makes the stack.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.AfterFunc == nil {
		o.AfterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	if o.Every == nil {
		o.Every = every
	}
	return &Service{opts: o, items: map[string]*record{}, pumps: map[string]*pump{}}
}

func every(d time.Duration, f func()) func() {
	t := time.NewTicker(d)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				f()
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.Stop()
			close(done)
		})
	}
}

func (s *Service) logf(format string, args ...any) {
	if s.opts.Logf != nil {
		s.opts.Logf(format, args...)
	}
}

func (s *Service) nowMs() float64 { return float64(s.opts.Now().UnixMilli()) }

// Close stops the timers and the capture pumps (shutdown).
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idleGen++
	if s.idleStop != nil {
		s.idleStop()
		s.idleStop = nil
	}
	s.stopPumpsLocked()
}

// undefinedT is JavaScript's undefined: a key present with no value, which
// JSON leaves out.
type undefinedT struct{}

var undefined any = undefinedT{}

func nullish(v any) bool { return v == nil || v == undefined }

func truthy(v any) bool { return v != undefined && jsonx.Truthy(v) }

func isNumber(v any) bool { _, ok := v.(float64); return ok }

// record is a JavaScript object: its keys in the order they were made,
// undefined ones kept in place.
type record struct {
	keys []string
	vals map[string]any
}

func newRecord() *record { return &record{vals: map[string]any{}} }

func (o *record) get(k string) any {
	if v, ok := o.vals[k]; ok {
		return v
	}
	return undefined
}

func (o *record) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *record) json() *jsonx.Object {
	out := jsonx.NewRecord(len(o.keys))
	for _, k := range o.keys {
		if v := o.vals[k]; v != undefined {
			out.Set(k, v)
		}
	}
	return out
}

// mapKey is a Map's key for an id: strings by value; other values by type
// and value (an id from a body is a JSON value).
func mapKey(v any) string {
	if s, ok := v.(string); ok {
		return "s" + s
	}
	if v == undefined {
		return "u"
	}
	return "o" + jsonx.MarshalString(v)
}

// upsertLocked is upsertPresentation (no dismissed ids: only a user
// closing the panel window makes one, and there is none).
func (s *Service) upsertLocked(args *record) {
	k := mapKey(args.get("id"))
	now := s.nowMs()
	if ex := s.items[k]; ex != nil {
		if l := args.get("label"); truthy(l) {
			ex.set("label", l)
		}
		for _, f := range []string{"threadId", "workspace", "displayId"} {
			v := args.get(f)
			if nullish(v) {
				v = ex.get(f)
			}
			ex.set(f, v)
		}
		if args.get("targetBundle") != undefined || args.get("targetPid") != undefined {
			ex.set("targetBundle", args.get("targetBundle"))
			ex.set("targetPid", args.get("targetPid"))
		}
		ex.set("updatedAt", now)
		return
	}
	n := newRecord()
	for _, f := range args.keys {
		n.set(f, args.vals[f])
	}
	n.set("createdAt", now)
	n.set("updatedAt", now)
	s.items[k] = n
	s.order = append(s.order, k)
	s.active = args.get("id")
}

// invalidateLocked is invalidatePresentation: the item plays its exit and
// goes 420 ms later; the last one to go closes the stack.
func (s *Service) invalidateLocked(id any) {
	k := mapKey(id)
	if s.items[k] == nil {
		return
	}
	s.opts.AfterFunc(invalidateDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.deleteLocked(k)
		if len(s.items) == 0 {
			s.hideLocked()
		} else if s.active != nil && mapKey(s.active) == k {
			s.active = nil
		}
	})
}

// deleteLocked removes an item, and the capture pump showing it: a
// presentation no panel shows must not leave a pump running (Node stops
// them when its panel window closes, which the headless server never has).
func (s *Service) deleteLocked(k string) {
	if s.items[k] == nil {
		return
	}
	delete(s.items, k)
	for i, o := range s.order {
		if o == k {
			s.order = append(s.order[:i:i], s.order[i+1:]...)
			break
		}
	}
	s.stopPumpLocked(k)
}

// invalidateThreadLocked is invalidateThreadPresentations.
func (s *Service) invalidateThreadLocked(threadID string) {
	for _, k := range append([]string(nil), s.order...) {
		it := s.items[k]
		if t, ok := it.get("threadId").(string); ok && t == threadID {
			s.invalidateLocked(it.get("id"))
		}
	}
}

// hideLocked is hidePipStack.
func (s *Service) hideLocked() {
	s.items = map[string]*record{}
	s.order = nil
	s.active = nil
	s.stopPumpsLocked()
}

// listLocked is listPipItems: by createdAt, ties in insertion order.
func (s *Service) listLocked() []any {
	rows := make([]*record, 0, len(s.order))
	for _, k := range s.order {
		rows = append(rows, s.items[k])
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, _ := rows[i].get("createdAt").(float64)
		b, _ := rows[j].get("createdAt").(float64)
		return a < b
	})
	out := make([]any, len(rows))
	for i, r := range rows {
		out[i] = r.json()
	}
	return out
}

// State is GET /api/pip/state's answer.
func (s *Service) State() *jsonx.Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := jsonx.NewRecord(4)
	o.Set("open", false)
	o.Set("activeItemId", s.active)
	o.Set("items", s.listLocked())
	o.Set("bounds", nil)
	return o
}

// Items is the stack's presentations, as GET /api/pip/state lists them.
func (s *Service) Items() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

// Hide is hidePipStack.
func (s *Service) Hide() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hideLocked()
}

// Activity is a computer-use action's note (noteComputerUseActivity):
// threadId, bundle (a string) and pid (a number) as the action gave them,
// undefined when it did not.
type Activity struct {
	ThreadID, Bundle, Pid any
}

// NoteActivity is noteComputerUseActivity: the action clock, and, with the
// mirror switched on, the Computer-Use presentation raised (or kept) on the
// app the agent drives, closed 90 s after the last action.
func (s *Service) NoteActivity(ctx context.Context, a Activity) {
	for _, p := range []*any{&a.ThreadID, &a.Bundle, &a.Pid} {
		if *p == nil {
			*p = undefined
		}
	}
	s.mu.Lock()
	s.lastAction = s.opts.Now()
	s.mu.Unlock()
	if s.opts.Enabled != nil && !s.opts.Enabled(ctx) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if truthy(a.Bundle) || isNumber(a.Pid) {
		s.lastTarget = &target{a.Bundle, a.Pid}
	}
	bundle, pid := undefined, undefined
	if s.lastTarget != nil {
		bundle, pid = s.lastTarget.bundle, s.lastTarget.pid
	}
	label := "Screen"
	if b, ok := bundle.(string); ok {
		if l := AppLabel(b); l != "" {
			label = l
		}
	}
	args := newRecord()
	args.set("id", ComputerItemID)
	args.set("kind", "computer")
	args.set("label", label)
	args.set("threadId", a.ThreadID)
	args.set("displayId", undefined)
	args.set("targetBundle", bundle)
	args.set("targetPid", pid)
	s.upsertLocked(args)
	if s.idleStop != nil {
		s.idleStop()
	}
	s.idleGen++
	gen := s.idleGen
	s.idleStop = s.opts.AfterFunc(idleClose, func() { s.endSession(gen) })
}

// endSession is endComputerUsePipSession, from the idle timer of gen.
func (s *Service) endSession(gen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.idleGen {
		return
	}
	s.idleStop = nil
	s.lastTarget = nil
	k := mapKey(ComputerItemID)
	if s.items[k] == nil {
		return
	}
	s.stopPumpLocked(k)
	s.invalidateLocked(ComputerItemID)
}

var (
	appSep   = lazyre.New(`[-_]+`)
	appCamel = lazyre.New(`([a-z])([A-Z])`)
)

// AppLabel is appLabel: "com.apple.finder" → "Finder", "com.foo.my-app"
// → "My app", "com.x.SomeApp" → "Some App" ("" for no name).
func AppLabel(bundle string) string {
	leaf := bundle[strings.LastIndexByte(bundle, '.')+1:]
	if leaf == "" {
		return ""
	}
	leaf = appSep.ReplaceAllString(leaf, " ")
	leaf = appCamel.ReplaceAllString(leaf, "$1 $2")
	r, n := utf8.DecodeRuneInString(leaf)
	if r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029 {
		return leaf // /^./ does not match a line terminator
	}
	return strings.ToUpper(leaf[:n]) + leaf[n:]
}

// SinceAction is msSinceLastComputerUseAction: how long ago the agent last
// acted (never: as long as can be).
func (s *Service) SinceAction() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastAction.IsZero() {
		return time.Duration(1<<63 - 1)
	}
	return s.opts.Now().Sub(s.lastAction)
}
