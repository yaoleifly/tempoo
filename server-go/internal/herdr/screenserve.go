package herdr

// /ws/herdr/screen on the Go runtime (index.ts serveScreenStream,
// nudgeScreens, holdSize, parkHold): a pane's screen pushed whenever it
// changes, with the payload pane.read returns, so the phone stops polling
// it over the relay; and the grid a desktop's terminal view, or a typing
// phone, holds a herdr-core pane at.

import (
	"context"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// screenInputMethods is INPUT_METHODS: calls that type into a pane.
var screenInputMethods = map[string]bool{"pane.send_text": true, "pane.send_keys": true, "pane.send_input": true, "agent.send_keys": true}

// ScreenInput is whether method types into a pane (INPUT_METHODS.has).
func ScreenInput(method string) bool { return screenInputMethods[method] }

func (r *Runtime) parked() *ParkedHolds {
	r.screenMu.Lock()
	defer r.screenMu.Unlock()
	if r.parkedHolds == nil {
		r.parkedHolds = NewParkedHolds(0)
	}
	return r.parkedHolds
}

// HoldSize is holdSize: holds a herdr-core pane at the size of a view
// showing it, a parked hold again if the pane had one; nil for a pane of
// the old herdr, whose own window sizes its panes.
func (r *Runtime) HoldSize(paneID string, cols, rows int) *TakenHold {
	if r.coreHold == nil || !isCoreID(paneID) {
		return nil
	}
	if l := r.takeLingering(paneID); l != nil && !l.Hold.Ended() {
		// The phone is back on a new socket: the pane is still at its size.
		l.Hold.Resize(cols, rows)
		t := &TakenHold{Hold: l.Hold}
		if b := l.Before; b != nil {
			t.HasBefore, t.BeforeCols, t.BeforeRows = true, b.BeforeCols, b.BeforeRows
		}
		return t
	}
	if parked := r.parked().Take(paneID); parked != nil {
		c, rw := parked.Size()
		parked.Resize(cols, rows)
		return &TakenHold{Hold: parked, HasBefore: true, BeforeCols: c, BeforeRows: rw}
	}
	return &TakenHold{Hold: r.coreHold(fromCoreID(paneID), cols, rows)}
}

// ParkHold is parkHold: a view's hold once the view closed; the pane
// stays at its size (hold-park.ts).
func (r *Runtime) ParkHold(paneID string, hold ScreenHold) {
	r.parked().Park(paneID, hold)
}

type lingerEntry struct {
	l    *Lingering
	stop func() bool
}

// lingerHold keeps a phone's hold for LeaveGrace, then gives it back
// unless a view on the pane took it.
func (r *Runtime) lingerHold(pane string, l *Lingering) {
	e := &lingerEntry{l: l}
	after := r.holdAfter
	if after == nil {
		after = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	e.stop = after(LeaveGrace, func() {
		r.screenMu.Lock()
		if r.lingering[pane] != e {
			r.screenMu.Unlock()
			return
		}
		delete(r.lingering, pane)
		r.screenMu.Unlock()
		r.giveBackLingering(pane, l)
	})
	r.screenMu.Lock()
	old := r.lingering[pane]
	if r.lingering == nil {
		r.lingering = map[string]*lingerEntry{}
	}
	r.lingering[pane] = e
	r.screenMu.Unlock()
	if old != nil {
		old.stop()
		r.giveBackLingering(pane, old.l)
	}
}

// takeLingering is the pane's lingering hold, for a view opening on it.
func (r *Runtime) takeLingering(pane string) *Lingering {
	r.screenMu.Lock()
	e := r.lingering[pane]
	delete(r.lingering, pane)
	r.screenMu.Unlock()
	if e == nil {
		return nil
	}
	e.stop()
	return e.l
}

func (r *Runtime) giveBackLingering(pane string, l *Lingering) {
	giveBack(l.Hold, l.Before, func(h ScreenHold) { r.ParkHold(pane, h) })
}

// NudgeScreens is nudgeScreens: input just went to pane, so its open
// screen streams read it again soon.
func (r *Runtime) NudgeScreens(pane any) {
	id, ok := pane.(string)
	if !ok {
		return
	}
	r.screenMu.Lock()
	var streams []*ScreenStream
	for s := range r.screenStreams[id] {
		streams = append(streams, s)
	}
	r.screenMu.Unlock()
	for _, s := range streams {
		s.Nudge(nil)
	}
}

func (r *Runtime) addScreen(pane string, s *ScreenStream) {
	r.screenMu.Lock()
	defer r.screenMu.Unlock()
	if r.screenStreams == nil {
		r.screenStreams = map[string]map[*ScreenStream]bool{}
	}
	if r.screenStreams[pane] == nil {
		r.screenStreams[pane] = map[*ScreenStream]bool{}
	}
	r.screenStreams[pane][s] = true
}

func (r *Runtime) dropScreen(pane string, s *ScreenStream) {
	r.screenMu.Lock()
	defer r.screenMu.Unlock()
	delete(r.screenStreams[pane], s)
	if len(r.screenStreams[pane]) == 0 {
		delete(r.screenStreams, pane)
	}
}

// ScreenConn is the socket a screen stream is served on. Send returns
// false when the frame was dropped (a phone that can't keep up, 1 MB
// buffered, or a socket no longer open).
type ScreenConn interface {
	Send(msg []byte) bool
	Close(code int, reason string)
}

// ScreenView is one open screen socket.
type ScreenView struct {
	r      *Runtime
	pane   string
	stream *ScreenStream
	hold   *ViewHold

	viewing  func()
	terminal func() // nil until a view sent its size
	closed   bool
}

// OpenScreen is serveScreenStream up to its messages: nil with the close
// for a socket that named no pane (4400).
//
// patches is whether the view takes a screen as the rows that changed.
func (s *Service) OpenScreen(pane string, patches bool, conn ScreenConn) (*ScreenView, *ChatClose) {
	if s.Runtime == nil {
		return nil, &ChatClose{1011, "herdr is not available"}
	}
	if pane == "" {
		return nil, &ChatClose{4400, "pane required"}
	}
	r := s.Runtime
	v := &ScreenView{r: r, pane: pane}
	call := r.screenCall
	if call == nil {
		call = r.Calls.Call
	}
	v.stream = NewScreenStream(call, pane, func(m *jsonx.Object) bool {
		// A phone that can't keep up skips frames; the next one is whole.
		return conn.Send(jsonx.Marshal(m))
	}, func(reason string) {
		conn.Send(jsonx.Marshal(obj("type", "closed", "reason", reason)))
		conn.Close(4404, reason)
	}, 0)
	v.stream.patches = patches
	if r.coreWatch != nil && isCoreID(pane) {
		v.stream.Watch(func(changed func()) screenWatch { return r.coreWatch(fromCoreID(pane), changed) })
	}
	v.stream.Start()
	v.viewing = r.Use.Viewing(pane)
	// A desktop's terminal view sends the grid it has room for: a
	// herdr-core pane is held at that size while the view is open, and
	// after it closes until another view takes it (hold-park.ts). The phone
	// asks for the rows above its keyboard only while that is up.
	v.hold = NewViewHold(func(cols, rows int) *TakenHold { return r.HoldSize(pane, cols, rows) }, func(h ScreenHold) { r.ParkHold(pane, h) })
	v.hold.linger = func(l *Lingering) { r.lingerHold(pane, l) }
	r.addScreen(pane, v.stream)
	return v, nil
}

// Message is a text message the socket received.
func (v *ScreenView) Message(text string) {
	if ScreenReleaseRequest(text) {
		v.hold.Release()
		v.stream.Resized()
		return
	}
	cols, rows, typing, ok := ScreenSizeRequest(text)
	if !ok {
		return
	}
	if v.terminal == nil {
		v.terminal = v.r.Use.ViewingTerminal(v.pane)
	}
	if v.hold.Ask(cols, rows, typing) {
		v.stream.Resized()
	}
}

// Close is the socket closing.
func (v *ScreenView) Close() {
	if v.closed {
		return
	}
	v.closed = true
	v.viewing()
	v.hold.Leave()
	if v.terminal != nil {
		v.terminal()
	}
	v.stream.Stop()
	v.r.dropScreen(v.pane, v.stream)
}

// ServeScreen is serveScreenStream on conn until ctx ends (the socket
// closed); msgs carries the socket's text messages, in order. The
// socket's pings are the caller's (keepAlive). patches is OpenScreen's.
func (s *Service) ServeScreen(ctx context.Context, pane string, patches bool, conn ScreenConn, msgs <-chan string) {
	v, closed := s.OpenScreen(pane, patches, conn)
	if closed != nil {
		conn.Close(closed.Code, closed.Reason)
		return
	}
	defer v.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-msgs:
			if !ok {
				return
			}
			v.Message(m)
		}
	}
}
