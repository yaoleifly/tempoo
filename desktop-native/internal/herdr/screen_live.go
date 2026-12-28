package herdr

// A remembered computer's whole screen, watched and driven from here: that
// computer's /ws/screen. A port of origin src/lib/herdr/screenLive.ts, but
// for its WebRTC video: the native client shows the JPEG stills the socket
// sends and never asks for rtc_start, so input goes over the socket too.

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// screenBinFrameMarker matches electron/screen-live.ts SCREEN_BIN_FRAME_MARKER:
	// [0x01][seq u32 BE][width u16 BE][height u16 BE][raw JPEG bytes].
	screenBinFrameMarker = 0x01
	// liveHealthySession: a socket up this long before dropping redials at once (0 ms).
	liveHealthySession = 5 * time.Second
	// screenVideoFreezeAfter: restart WebRTC when host's reported frames keep rising
	// with zero decoded video frames here for this long.
	screenVideoFreezeAfter = 6 * time.Second
)

// liveSocket is a socket that reconnects after min(8, 1.6^n) s until
// closed, and redials at once when kicked (the tunnel came back) or after a
// previously healthy session drops.
type liveSocket struct {
	b         *Backend
	path      string
	receive   func(msg map[string]any)
	receiveBi func(data []byte)
	// dropped is told the socket closed; it returns false to stay down.
	dropped func() bool

	mu         sync.Mutex
	ws         *websocket.Conn
	reconnects int
	openedAt   time.Time
	retry      *time.Timer
	kickedAt   time.Time
	closed     bool
	ctx        context.Context
	cancel     context.CancelFunc
	// out queues what is sent, in order, off the caller's thread.
	out chan []byte
	// closing is the socket close() took; the writer closes it after
	// what was queued before (a nil in out).
	closing *websocket.Conn
}

// redialWindow: a socket that closes this soon after the tunnel moved was
// closed by the move.
const redialWindow = 3 * time.Second

func newLiveSocket(b *Backend, path string, receive func(map[string]any), dropped func() bool) *liveSocket {
	s := newIdleSocket(b, path, receive, dropped)
	s.start()
	return s
}

// newIdleSocket is a socket that connects once started.
func newIdleSocket(b *Backend, path string, receive func(map[string]any), dropped func() bool) *liveSocket {
	ctx, cancel := context.WithCancel(context.Background())
	return &liveSocket{b: b, path: path, receive: receive, dropped: dropped, ctx: ctx, cancel: cancel, out: make(chan []byte, 256)}
}

func (s *liveSocket) start() {
	go s.connect()
	go s.writer()
}

func (s *liveSocket) connect() {
	ws, err := s.b.Dial(s.ctx, s.path)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		if ws != nil {
			ws.CloseNow()
		}
		return
	}
	if err != nil {
		s.mu.Unlock()
		s.onClose(false)
		return
	}
	s.ws = ws
	s.reconnects = 0
	s.openedAt = time.Now()
	s.mu.Unlock()
	for {
		typ, data, err := ws.Read(s.ctx)
		if err != nil {
			break
		}
		if typ == websocket.MessageBinary {
			if s.receiveBi != nil {
				s.receiveBi(data)
			}
			continue
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg map[string]any
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		s.receive(msg)
	}
	s.mu.Lock()
	if s.ws == ws {
		s.ws = nil
	}
	healthy := !s.openedAt.IsZero() && time.Since(s.openedAt) >= liveHealthySession
	s.openedAt = time.Time{}
	s.mu.Unlock()
	ws.CloseNow()
	s.onClose(healthy)
}

func (s *liveSocket) onClose(healthy bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if s.dropped != nil && !s.dropped() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	var delay time.Duration
	if !healthy && time.Since(s.kickedAt) >= redialWindow {
		delay = time.Duration(math.Min(8, math.Pow(1.6, float64(s.reconnects))) * float64(time.Second))
		s.reconnects++
	}
	s.retry = time.AfterFunc(delay, func() {
		s.mu.Lock()
		s.retry = nil
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			s.connect()
		}
	})
}

// kick redials now: a socket waiting out its backoff dials at once, and
// one the switch is closing redials without waiting.
func (s *liveSocket) kick() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.kickedAt = time.Now()
	if s.ws != nil || s.retry == nil {
		s.mu.Unlock()
		return
	}
	s.retry.Stop()
	s.retry = nil
	s.reconnects = 0
	s.mu.Unlock()
	go s.connect()
}

// send sends msg when the socket is open, else drops it.
func (s *liveSocket) send(msg any) {
	s.mu.Lock()
	open := s.ws != nil
	s.mu.Unlock()
	if !open {
		return
	}
	buf, err := json.Marshal(msg)
	if err != nil {
		return
	}
	select {
	case s.out <- buf:
	default: // a stalled link drops input rather than the UI
	}
}

func (s *liveSocket) writer() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case buf := <-s.out:
			s.mu.Lock()
			ws := s.ws
			if ws == nil {
				ws = s.closing
			}
			s.mu.Unlock()
			if buf == nil {
				// close(): what was queued before went; now close.
				s.cancel()
				if ws != nil {
					ws.Close(websocket.StatusNormalClosure, "")
				}
				return
			}
			if ws == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			_ = ws.Write(ctx, websocket.MessageText, buf)
			cancel()
		}
	}
}

func (s *liveSocket) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	if s.retry != nil {
		s.retry.Stop()
		s.retry = nil
	}
	ws := s.ws
	s.ws = nil
	s.closing = ws
	s.mu.Unlock()
	if ws != nil {
		// What was queued last (rtc_stop) still goes first, as a
		// browser's send before close does.
		select {
		case s.out <- nil:
			return
		default:
		}
	}
	s.cancel()
	if ws != nil {
		// Never block the caller (which may be the UI main thread) on a
		// 5 s WebSocket close handshake when the send queue is full.
		go ws.Close(websocket.StatusNormalClosure, "")
	}
}

// ScreenPhase is where a remote screen is.
type ScreenPhase string

const (
	ScreenConnecting ScreenPhase = "connecting"
	ScreenLivePhase  ScreenPhase = "live"
	ScreenUnbound    ScreenPhase = "unbound"
	ScreenError      ScreenPhase = "error"
)

// ScreenLiveState is a remote screen's state. Still is the last JPEG.
type ScreenLiveState struct {
	Phase         ScreenPhase
	Width, Height float64
	Still         []byte
	// StillSeq counts stills, for image caches.
	StillSeq uint64
	Error    string
	// Video: WebRTC video shows (VideoFrame), not stills.
	Video bool
	// Window is the one window shown instead of the whole screen, nil for
	// the screen. WindowClosed: the window asked for is gone, and the
	// whole screen shows again.
	Window       *ScreenWindow
	WindowClosed bool
	// LocalPointer: the picture leaves that computer's cursor out, so this
	// computer's own pointer over it is the one. Until it says (an older
	// one, or a capture that can't leave it out) its cursor in the picture
	// is the pointer, and this computer's is hidden over it: two pointers,
	// one trailing the other by the video's delay, is what it would be
	// otherwise.
	LocalPointer bool
	// Displays are that computer's screens to pick from (the main one
	// first), empty where it can't choose; DisplayID is the one shown.
	Displays  []ScreenDisplay
	DisplayID int
	// Workspaces are the shown monitor's workspaces (Hyprland, Sway), in
	// the bar's order; empty where the desktop has none to switch.
	Workspaces []ScreenWorkspace
	// Modes are the shown display's resolutions (a Mac's, smallest first),
	// empty where it can't change them; ModesDisplay is the display they
	// are of.
	Modes        []ScreenMode
	ModesDisplay int
	// Privacy is that computer's privacy screen, its own monitors black
	// while this one looks: off, on, dismissed (lifted there by holding
	// Esc) or unsupported. "" where it doesn't know of one.
	Privacy string
}

// ScreenMode is one resolution a display can take: its size in points
// ("looks like"), and in pixels.
type ScreenMode struct {
	Width, Height           float64
	PixelWidth, PixelHeight float64
	HiDPI, Current          bool
}

func parseModes(v any) []ScreenMode {
	arr, _ := v.([]any)
	var out []ScreenMode
	for _, x := range arr {
		m, ok := x.(map[string]any)
		if !ok || num(m["width"]) <= 0 || num(m["height"]) <= 0 {
			continue
		}
		out = append(out, ScreenMode{
			Width: num(m["width"]), Height: num(m["height"]),
			PixelWidth: num(m["pixelWidth"]), PixelHeight: num(m["pixelHeight"]),
			HiDPI: m["hidpi"] == true, Current: m["current"] == true,
		})
	}
	return out
}

// ScreenWorkspace is one of the shown monitor's workspaces: ID is what
// Workspace switches to it with, Apps its windows' apps.
type ScreenWorkspace struct {
	ID, Name string
	Active   bool
	Apps     []string
}

func parseWorkspaces(v any) []ScreenWorkspace {
	arr, _ := v.([]any)
	var out []ScreenWorkspace
	for _, x := range arr {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		w := ScreenWorkspace{Active: m["active"] == true}
		w.ID, _ = m["id"].(string)
		w.Name, _ = m["name"].(string)
		if w.ID == "" {
			continue
		}
		if w.Name == "" {
			w.Name = w.ID
		}
		apps, _ := m["apps"].([]any)
		for _, a := range apps {
			if s, ok := a.(string); ok && s != "" {
				w.Apps = append(w.Apps, s)
			}
		}
		out = append(out, w)
	}
	return out
}

// ScreenDisplay is one of the remote computer's screens.
type ScreenDisplay struct {
	ID            int
	Name          string
	Width, Height float64
	Primary       bool
}

// ScreenQuality is a viewer's video preset: the short edge's ceiling in
// pixels (0: the screen's own), frames a second and kilobits a second.
// Hold keeps the picture that sharp on a slow link, which then costs
// frames.
type ScreenQuality struct {
	MaxShort, FPS, Kbps int
	Hold                bool
}

func (q ScreenQuality) msg() map[string]any {
	m := map[string]any{"maxShort": q.MaxShort, "fps": q.FPS, "kbps": q.Kbps}
	if q.Hold {
		m["hold"] = true
	}
	return m
}

// ScreenWindow is a window shown alone: a browser a link was opened in.
type ScreenWindow struct {
	ID    int
	App   string
	Title string
}

// ScreenLive is one remote screen while shown.
type ScreenLive struct {
	mu       sync.Mutex
	st       ScreenLiveState
	onChange func()
	// OnClipboard is told what was copied there, so it can be pasted here.
	onClipboard func(string)
	sock        *liveSocket
	rtc         *rtcLink
	// moused: this connection was told the pointer is drawn here.
	moused bool
	// modesKey: the display and size the resolutions were last asked for.
	modesKey string
	// wantPrivacy is the choice kept here; privacyTold: this connection was
	// told it. Told once a connection and when it flips, never on every
	// status: that would put the curtain straight back up after someone at
	// that computer lifted it.
	wantPrivacy, privacyTold bool
	// pingSeq/pingAt: the input_ping waiting for its input_ack; rttMs the
	// socket's last round trip (0: not measured yet).
	pingSeq uint64
	pingAt  time.Time
	rttMs   int
	// Video freeze tracking via server {type:"pulse"} messages.
	lastHostFrames  int
	lastDecodedAt   time.Time
	videoStallSince time.Time
}

// NewScreenLive connects to b's /ws/screen.
func NewScreenLive(b *Backend, onChange func(), onClipboard func(string)) *ScreenLive {
	return NewScreenLiveWindow(b, 0, onChange, onClipboard)
}

// NewScreenLiveWindow shows one window of b's screen (a CGWindowID; 0 for
// the whole screen). A computer that can't show one window alone shows the
// screen.
func NewScreenLiveWindow(b *Backend, window int, onChange func(), onClipboard func(string)) *ScreenLive {
	return NewScreenLiveOn(b, window, 0, nil, onChange, onClipboard)
}

// NewScreenLiveOn shows one window (0: the whole screen) of display (0:
// the main one), its video held to quality (nil: the host's default).
func NewScreenLiveOn(b *Backend, window, display int, quality *ScreenQuality, onChange func(), onClipboard func(string)) *ScreenLive {
	l := &ScreenLive{st: ScreenLiveState{Phase: ScreenConnecting}, onChange: onChange, onClipboard: onClipboard}
	q := []string{"ack=1", "bin=1"}
	if window > 0 {
		q = append(q, "window="+strconv.Itoa(window))
	}
	if display > 0 {
		q = append(q, "display="+strconv.Itoa(display))
	}
	path := "/ws/screen?" + strings.Join(q, "&")
	l.sock = newIdleSocket(b, path, l.receive, l.dropped)
	l.sock.receiveBi = l.receiveBinary
	l.rtc = newRTCLink(l.sock, false, func() bool { return l.State().Phase == ScreenLivePhase }, l.videoChanged, l.frameShown)
	l.rtc.hevc = true
	if quality != nil {
		l.rtc.quality = quality.msg()
	}
	l.sock.start()
	return l
}

// SetQuality holds the video to q from now on.
func (l *ScreenLive) SetQuality(q ScreenQuality) { l.rtc.setQuality(q.msg()) }

// SetBackground tells the host nobody looks at the screen (true) or
// someone does again: unseen, the video drops to a few frames a second.
func (l *ScreenLive) SetBackground(b bool) { l.rtc.setBackground(b) }

func parseDisplays(v any) []ScreenDisplay {
	arr, _ := v.([]any)
	var out []ScreenDisplay
	for _, x := range arr {
		m, ok := x.(map[string]any)
		if !ok {
			continue
		}
		d := ScreenDisplay{ID: int(num(m["id"])), Width: num(m["width"]), Height: num(m["height"]), Primary: m["primary"] == true}
		d.Name, _ = m["name"].(string)
		out = append(out, d)
	}
	return out
}

// State is the current state.
func (l *ScreenLive) State() ScreenLiveState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st
}

func (l *ScreenLive) set(fn func(st *ScreenLiveState)) {
	l.mu.Lock()
	fn(&l.st)
	l.mu.Unlock()
	if l.onChange != nil {
		l.onChange()
	}
}

func (l *ScreenLive) dropped() bool {
	l.rtc.dropped()
	l.mu.Lock()
	l.moused = false
	l.modesKey = ""
	l.privacyTold = false
	l.pingSeq = 0
	l.lastHostFrames = 0
	l.videoStallSince = time.Time{}
	l.mu.Unlock()
	l.set(func(st *ScreenLiveState) {
		st.LocalPointer = false
		if st.Phase != ScreenError {
			st.Phase = ScreenConnecting
		}
	})
	return true
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

func (l *ScreenLive) receive(msg map[string]any) {
	switch msg["type"] {
	case "status":
		bound := msg["bound"] == true
		l.set(func(st *ScreenLiveState) {
			st.Phase = ScreenUnbound
			if bound {
				st.Phase = ScreenLivePhase
			}
			if w := num(msg["width"]); w != 0 {
				st.Width = w
			}
			if h := num(msg["height"]); h != 0 {
				st.Height = h
			}
			st.Error, _ = msg["error"].(string)
			st.Window = nil
			if w, ok := msg["window"].(map[string]any); ok {
				win := &ScreenWindow{ID: int(num(w["id"]))}
				win.App, _ = w["app"].(string)
				win.Title, _ = w["title"].(string)
				st.Window = win
			}
			if msg["windowClosed"] == true {
				st.WindowClosed = true
			}
			if _, ok := msg["displays"]; ok {
				st.Displays = parseDisplays(msg["displays"])
			}
			if id := num(msg["displayId"]); id != 0 {
				st.DisplayID = int(id)
			}
			if msg["displayModes"] != true {
				st.Modes, st.ModesDisplay = nil, 0
			}
			st.Privacy, _ = msg["privacyScreen"].(string)
		})
		l.askModes(msg)
		l.askPrivacy()
		if bound {
			// The mouse here is the pointer (the phone's mouse mode): that
			// computer leaves its own cursor out of the picture where it
			// can, and says so (pointer).
			l.mu.Lock()
			tell := !l.moused
			l.moused = true
			l.mu.Unlock()
			if tell && l.sock != nil {
				l.sock.send(map[string]any{"type": "mouse_mode", "on": true})
			}
			l.rtc.started()
		}
	case "display_modes":
		modes, id := parseModes(msg["modes"]), int(num(msg["displayId"]))
		l.set(func(st *ScreenLiveState) { st.Modes, st.ModesDisplay = modes, id })
	case "workspaces":
		ws := parseWorkspaces(msg["workspaces"])
		l.set(func(st *ScreenLiveState) { st.Workspaces = ws })
	case "pointer":
		local := msg["phone"] == true
		l.set(func(st *ScreenLiveState) { st.LocalPointer = local })
	case "cursor", "scroll_info", "focus":
		// The mouse mode's cursor shape and scrollbar: the phone's.
	case "frame":
		seq := int(num(msg["seq"]))
		if s, ok := msg["data"].(string); ok && !l.rtc.Video() {
			if img, err := base64.StdEncoding.DecodeString(s); err == nil {
				l.set(func(st *ScreenLiveState) { st.Still, st.StillSeq = img, st.StillSeq+1 })
			}
		}
		if seq > 0 && l.sock != nil {
			l.sock.send(map[string]any{"type": "frame_ack", "frame": seq})
		}
	case "pulse":
		l.pingNow()
		l.onPulse(msg)
	case "input_ack":
		l.mu.Lock()
		if seq := uint64(num(msg["seq"])); seq != 0 && seq == l.pingSeq {
			l.rttMs = max(1, int(time.Since(l.pingAt).Round(time.Millisecond)/time.Millisecond))
			l.pingSeq = 0
		}
		l.mu.Unlock()
	case "error":
		if s, ok := msg["message"].(string); ok {
			l.set(func(st *ScreenLiveState) { st.Error = s })
		}
	case "clipboard":
		if s, ok := msg["text"].(string); ok && l.onClipboard != nil {
			l.onClipboard(s)
		}
	default:
		l.rtc.receive(msg)
	}
}

// videoChanged: video started or stopped, or a frame came.
func (l *ScreenLive) videoChanged() {
	v := l.rtc.Video()
	l.set(func(st *ScreenLiveState) {
		st.Video = v
		if v {
			st.Still = nil
		}
	})
}

// VideoFrame is the newest video frame and its number, nil without video.
// The frame stays as it is until the next call.
func (l *ScreenLive) VideoFrame() (*image.RGBA, uint64) { return l.rtc.Frame() }

// ScreenPointer is a pointer action: move, down, up, click, double, right,
// middle; x and y are fractions of the screen.
func (l *ScreenLive) Pointer(action string, x, y float64) {
	l.rtc.input(map[string]any{"type": "pointer", "action": action, "x": x, "y": y})
}

// Scroll scrolls at x, y by dx, dy pixels.
func (l *ScreenLive) Scroll(x, y, dx, dy float64) {
	l.rtc.input(map[string]any{"type": "scroll", "x": x, "y": y, "dx": dx, "dy": dy})
}

// Text types text there.
func (l *ScreenLive) Text(text string) { l.rtc.input(map[string]any{"type": "text", "text": text}) }

// Key presses a key by name, as "cmd+shift+left".
func (l *ScreenLive) Key(key string) { l.rtc.input(map[string]any{"type": "key", "key": key}) }

// Workspace shows one of the monitor's workspaces (an ID from Workspaces).
func (l *ScreenLive) Workspace(id string) {
	if l.sock != nil {
		l.sock.send(map[string]any{"type": "workspace", "id": id})
	}
}

// askModes asks for the shown display's resolutions whenever a status
// shows another display, or this one at another size (changed there, or
// from here).
func (l *ScreenLive) askModes(status map[string]any) {
	if status["displayModes"] != true || l.sock == nil {
		return
	}
	key := fmt.Sprintf("%v %v %v", status["displayId"], status["width"], status["height"])
	l.mu.Lock()
	ask := key != l.modesKey
	l.modesKey = key
	l.mu.Unlock()
	if ask {
		l.sock.send(map[string]any{"type": "display_modes"})
	}
}

// SetDisplayMode switches the shown display to m (one of Modes); the
// picture follows, and Modes come again with m current.
func (l *ScreenLive) SetDisplayMode(m ScreenMode) {
	if l.sock != nil {
		l.sock.send(map[string]any{"type": "display_mode", "width": m.Width, "height": m.Height, "hidpi": m.HiDPI})
	}
}

// WantPrivacy is the choice to start with, asked for on each connection's
// first status.
func (l *ScreenLive) WantPrivacy(on bool) {
	l.mu.Lock()
	l.wantPrivacy = on
	l.mu.Unlock()
	l.askPrivacy()
}

func (l *ScreenLive) askPrivacy() {
	l.mu.Lock()
	ask := l.wantPrivacy && !l.privacyTold && (l.st.Privacy == "off" || l.st.Privacy == "on")
	if l.wantPrivacy && l.st.Privacy != "" {
		l.privacyTold = true
	}
	l.mu.Unlock()
	if ask && l.sock != nil {
		l.sock.send(map[string]any{"type": "privacy_screen", "on": true})
	}
}

// SetPrivacy blacks out that computer's own monitors, or brings them back.
// On while it was lifted there puts it back up.
func (l *ScreenLive) SetPrivacy(on bool) {
	l.mu.Lock()
	l.wantPrivacy, l.privacyTold = on, true
	l.mu.Unlock()
	l.set(func(st *ScreenLiveState) {
		if st.Privacy != "" {
			st.Privacy = map[bool]string{true: "on", false: "off"}[on]
		}
	})
	if l.sock != nil {
		l.sock.send(map[string]any{"type": "privacy_screen", "on": on})
	}
}

// Clipboard sets the clipboard there; paste pastes it too.
func (l *ScreenLive) Clipboard(text string, paste bool) {
	l.rtc.input(map[string]any{"type": "clipboard", "text": text, "paste": paste})
}

// Close disconnects.
func (l *ScreenLive) Close() {
	l.rtc.close()
	l.sock.close()
}

// receiveBinary decodes raw JPEG frames (`?bin=1`):
// [0x01][seq u32 BE][width u16 BE][height u16 BE][raw JPEG bytes].
func (l *ScreenLive) receiveBinary(data []byte) {
	if len(data) <= 9 || data[0] != screenBinFrameMarker {
		return
	}
	seq := int(binary.BigEndian.Uint32(data[1:5]))
	if !l.rtc.Video() {
		img := append([]byte(nil), data[9:]...)
		l.set(func(st *ScreenLiveState) { st.Still, st.StillSeq = img, st.StillSeq+1 })
	}
	if seq > 0 && l.sock != nil {
		l.sock.send(map[string]any{"type": "frame_ack", "frame": seq})
	}
}

// pingNow times the socket once a pulse (a second) when no ping is out,
// or the one out is lost (5 s).
func (l *ScreenLive) pingNow() {
	l.mu.Lock()
	due := l.pingSeq == 0 || time.Since(l.pingAt) > 5*time.Second
	if due {
		l.pingSeq, l.pingAt = 0, time.Now()
	}
	l.mu.Unlock()
	if !due {
		return
	}
	seq := l.rtc.ping()
	l.mu.Lock()
	l.pingSeq = seq
	l.mu.Unlock()
}

// ScreenLink is how the picture travels, for the stats line.
type ScreenLink struct {
	// SocketRTTMs: the screen socket's round trip (the stills' road), 0
	// until measured.
	SocketRTTMs int
	// VideoWhy: why video isn't showing (RTCWhy*), "" when it is.
	VideoWhy string
	// VideoPath and VideoRTTMs: the video's ICE road ("host", "srflx",
	// "relay"…) and round trip, as the host last said.
	VideoPath  string
	VideoRTTMs int
}

// Link is how the picture travels now.
func (l *ScreenLive) Link() ScreenLink {
	l.mu.Lock()
	rtt := l.rttMs
	l.mu.Unlock()
	path, vrtt := l.rtc.Link()
	return ScreenLink{SocketRTTMs: rtt, VideoWhy: l.rtc.Why(), VideoPath: path, VideoRTTMs: vrtt}
}

func (l *ScreenLive) onPulse(msg map[string]any) {
	if msg["mode"] != "video" || !l.rtc.Video() {
		l.mu.Lock()
		l.videoStallSince = time.Time{}
		l.mu.Unlock()
		return
	}
	hostFrames := int(num(msg["frames"]))
	if hostFrames <= 0 {
		return
	}
	now := time.Now()
	restart := false
	l.mu.Lock()
	if hostFrames > l.lastHostFrames {
		l.lastHostFrames = hostFrames
		if l.lastDecodedAt.IsZero() || now.Sub(l.lastDecodedAt) >= 2*time.Second {
			if l.videoStallSince.IsZero() {
				l.videoStallSince = now
			} else if now.Sub(l.videoStallSince) >= screenVideoFreezeAfter {
				l.videoStallSince = time.Time{}
				restart = true
			}
		} else {
			l.videoStallSince = time.Time{}
		}
	}
	l.mu.Unlock()
	if restart {
		l.rtc.restart()
	}
}

// frameShown: a new video frame waits to be shown.
func (l *ScreenLive) frameShown() {
	l.mu.Lock()
	l.lastDecodedAt = time.Now()
	l.videoStallSince = time.Time{}
	l.mu.Unlock()
	if l.onChange != nil {
		l.onChange()
	}
}
