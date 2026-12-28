package herdr

// screen.ts: one pane's screen, pushed to the phone as it changes. The
// phone used to ask for it every second over the relay; here the server
// reads herdr's local socket a few times a second and sends only what is
// new.

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// ScreenPollMS is SCREEN_POLL_MS.
const ScreenPollMS = 280

// screenLayoutEvery: the pane's size changes rarely; it is read once every
// this many ticks.
const screenLayoutEvery = 8

// NudgeDelaysMS: after input, the screen is read again this soon (ms), to
// show the echo without waiting for a tick.
var NudgeDelaysMS = []int{20, 70, 160}

// nudgeGap is the least time between two nudged reads while input keeps
// coming: 40 screens a second.
const nudgeGap = 25 * time.Millisecond

// ResizeNudgeDelaysMS: after a resize, the screen is read again this soon
// (ms): the program redraws once it hears of it.
var ResizeNudgeDelaysMS = []int{40, 150, 400}

// ScreenSizeRequest is screenSizeRequest: the grid a viewer asks the pane
// to have, from `{"type":"size","cols":C,"rows":R}` (2 to 1000 each); ok
// is false for anything else. typing marks a phone's ask while its
// keyboard is up.
func ScreenSizeRequest(message string) (cols, rows int, typing, ok bool) {
	v, err := jsonx.Parse([]byte(message))
	if err != nil {
		return 0, 0, false, false
	}
	m, _ := v.(*jsonx.Object)
	if m == nil || m.Val("type") != "size" {
		return 0, 0, false, false
	}
	cell := func(v any) (int, bool) {
		n, ok := v.(float64)
		if !ok || n != float64(int(n)) || n < 2 || n > 1000 {
			return 0, false
		}
		return int(n), true
	}
	c, okC := cell(m.Val("cols"))
	r, okR := cell(m.Val("rows"))
	if !okC || !okR {
		return 0, 0, false, false
	}
	return c, r, m.Val("typing") == true, true
}

// ScreenReleaseRequest is screenReleaseRequest: whether a viewer let go of
// the size it asked for while typing.
func ScreenReleaseRequest(message string) bool {
	v, err := jsonx.Parse([]byte(message))
	if err != nil {
		return false
	}
	return ccGet(v, "type") == "release"
}

// ScreenStream is HerdrScreenStream: it reads one pane every interval and
// sends when its text, cursor or size changed (or the last frame was
// dropped). Reads never overlap: a slow herdr just makes the ticks further
// apart. onEnd runs once when the pane is gone.
type ScreenStream struct {
	call     func(method string, params any, timeout time.Duration) (any, error)
	pane     string
	send     func(*jsonx.Object) bool // false: the frame was dropped
	onEnd    func(reason string)
	interval time.Duration

	mu         sync.Mutex
	seq        int
	lastText   *string
	lastCursor string
	again      bool // a nudge came while a read was out
	nudges     []*time.Timer
	nudgeAt    time.Time // when the first of nudges is due
	cols, rows float64   // 0: not known
	tick       int
	sizeDue    bool // read the size with the next read
	busy       bool
	stopped    bool
	started    bool
	stop       chan struct{}

	// patches: the view takes a screen as the rows that changed.
	patches bool
	open    func(changed func()) screenWatch // screenwatch.go; nil: none
	watch   screenWatch                      // the one read over now
	pace    screenPace
	next    *time.Timer // the next read over watch
}

// NewScreenStream is new HerdrScreenStream(client, pane, send, onEnd,
// interval); interval 0 is ScreenPollMS.
func NewScreenStream(call func(string, any, time.Duration) (any, error), pane string, send func(*jsonx.Object) bool, onEnd func(string), interval time.Duration) *ScreenStream {
	if interval <= 0 {
		interval = ScreenPollMS * time.Millisecond
	}
	return &ScreenStream{call: call, pane: pane, send: send, onEnd: onEnd, interval: interval, stop: make(chan struct{})}
}

// Start reads now and then every interval until Stop.
func (s *ScreenStream) Start() {
	s.mu.Lock()
	if s.started || s.stopped {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	if s.open != nil {
		go s.follow()
		return
	}
	go s.pollFor(0, false)
}

// Stop ends the reads and the nudges.
func (s *ScreenStream) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.stopped = true
	close(s.stop)
	if s.watch != nil {
		s.watch.Close()
	}
	for _, t := range s.nudges {
		t.Stop()
	}
	s.nudges = nil
}

// Nudge: input just went to the pane; read it a few times soon (delays in
// ms; nil is NudgeDelaysMS), so what was typed shows in tens of
// milliseconds rather than at the next tick. A read that is already due
// stands: a touchpad's scroll sends input every 8 to 16 ms, and with each
// one putting the read off again the screen moved only with the ticks,
// under 4 times a second (Discord: xiaoyumuxi).
func (s *ScreenStream) Nudge(delays []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || delays != nil && len(delays) == 0 {
		return
	}
	now := time.Now()
	if s.watch != nil {
		// The screen is read when the program answers, not at a guess.
		if delays == nil {
			s.pace.key = now
		}
		for _, ms := range delays {
			s.pace.forced = append(s.pace.forced, now.Add(time.Duration(ms)*time.Millisecond))
		}
		s.hurry(now)
		return
	}
	if delays == nil {
		s.pace.key, delays = now, NudgeDelaysMS
	}
	var kept []*time.Timer
	var after time.Duration // the new reads come no sooner
	for i, t := range s.nudges {
		if i == 0 && s.nudgeAt.After(now) {
			kept, after = append(kept, t), s.nudgeAt.Sub(now)+nudgeGap
			continue
		}
		t.Stop()
	}
	s.nudges = kept
	if kept == nil {
		s.nudgeAt = now.Add(time.Duration(delays[0]) * time.Millisecond)
	}
	for _, ms := range delays {
		s.nudges = append(s.nudges, time.AfterFunc(max(time.Duration(ms)*time.Millisecond, after), func() {
			s.mu.Lock()
			if s.busy {
				s.again = true
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			s.Poll()
		}))
	}
}

// Resized: the pane was just resized; read its size with the next read,
// and read a few times while the program redraws at the new size.
func (s *ScreenStream) Resized() {
	s.mu.Lock()
	s.sizeDue = true
	s.mu.Unlock()
	s.Nudge(ResizeNudgeDelaysMS)
}

// Poll is one read (another after it when a nudge came meanwhile).
func (s *ScreenStream) Poll() {
	s.mu.Lock()
	if s.busy || s.stopped {
		s.mu.Unlock()
		return
	}
	s.busy = true
	for {
		s.again = false
		s.mu.Unlock()
		s.read()
		s.mu.Lock()
		if !s.again || s.stopped {
			break
		}
	}
	s.busy = false
	s.mu.Unlock()
}

// jsStringAt is String(o[k]) for an object o ("undefined" when o has no k).
func jsStringAt(o any, k string) string {
	obj, _ := o.(*jsonx.Object)
	if obj == nil {
		return "undefined"
	}
	v, ok := obj.Get(k)
	if !ok {
		return "undefined"
	}
	return jsonx.ToString(v)
}

// screenCursor is cursorOf: {row, col, visible} when the read says where
// the cursor is.
func screenCursor(v any) *jsonx.Object {
	row, okR := ccGet(v, "row").(float64)
	col, okC := ccGet(v, "col").(float64)
	if !okR || !okC {
		return nil
	}
	return obj("row", row, "col", col, "visible", ccGet(v, "visible") != false)
}

func (s *ScreenStream) read() {
	s.mu.Lock()
	doSize := s.tick%screenLayoutEvery == 0 || s.sizeDue
	s.tick++
	if doSize {
		s.sizeDue = false
	}
	s.mu.Unlock()
	if doSize {
		s.readSize()
	}
	// cursor: a herdr that knows it says where the cursor is; others pass it by.
	result, err := s.call("pane.read", obj("pane_id", s.pane, "source", "visible", "format", "ansi", "cursor", true), 5*time.Second)
	if err != nil {
		var e *RPCError
		if errors.As(err, &e) && (e.Code == "pane_not_found" || e.Code == "not_found") {
			s.Stop()
			s.onEnd(e.Code)
		}
		// Anything else (herdr restarting, a timeout) is retried next tick.
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	s.take(ccGet(result, "read"))
}

// take sends what a read found when it is new: whether it was, whether it
// was sent, and about how many bytes of it. Holding mu.
func (s *ScreenStream) take(rd any) (changed, sent bool, bytes int) {
	text, _ := ccGet(rd, "text").(string)
	cursor := screenCursor(ccGet(rd, "cursor"))
	mouse := ccGet(rd, "mouse")
	// The app turning the mouse on or off is a change too, with the text
	// the same, and so is the size.
	key := ""
	if cursor != nil {
		key = jsonx.ToString(cursor.Val("row")) + "," + jsonx.ToString(cursor.Val("col")) + "," + jsonx.ToString(cursor.Val("visible"))
	}
	key += "|"
	if jsonx.Truthy(mouse) {
		key += jsStringAt(mouse, "tracking") + "," + jsStringAt(mouse, "sgr")
	}
	key += "|"
	if ccGet(rd, "alt") == true {
		key += "alt"
	}
	key += "|" + strconv.FormatFloat(s.cols, 'f', -1, 64) + "x" + strconv.FormatFloat(s.rows, 'f', -1, 64)
	if s.lastText != nil && text == *s.lastText && key == s.lastCursor {
		return false, false, 0
	}
	msg := obj("type", "screen", "seq", float64(s.seq+1))
	bytes = len(text)
	if was, ok := rd.(*jsonx.Object); ok && s.patches && s.lastText != nil {
		// The rows that changed, on the last screen that was taken.
		var rows []any
		rows, bytes = screenPatch(*s.lastText, text)
		rest := jsonx.Assign(was, jsonx.NewObject())
		rest.Delete("text")
		msg.Set("base", float64(s.seq))
		msg.Set("patch", rows)
		msg.Set("read", rest)
	} else {
		msg.Set("read", rd)
	}
	if s.cols != 0 {
		msg.Set("cols", s.cols)
		msg.Set("rows", s.rows)
	}
	if cursor != nil {
		msg.Set("cursor", cursor)
	}
	// A frame the socket could not take is sent again next tick.
	if !s.send(msg) {
		return true, false, 0
	}
	s.seq++
	s.lastText = &text
	s.lastCursor = key
	return true, true, bytes
}

func (s *ScreenStream) readSize() {
	res, err := s.call("pane.layout", obj("pane_id", s.pane), 3*time.Second)
	if err != nil {
		return
	}
	var rect any
	for _, p := range asAnyList(ccGet(ccGet(res, "layout"), "panes")) {
		if ccGet(p, "pane_id") == s.pane {
			rect = ccGet(p, "rect")
			break
		}
	}
	w, _ := ccGet(rect, "width").(float64)
	h, _ := ccGet(rect, "height").(float64)
	if w == 0 || h == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cols, s.rows = w, h
}
