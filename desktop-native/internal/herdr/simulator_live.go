package herdr

// An iOS simulator or Android emulator on another computer, watched and
// driven from here: that computer's /ws/simulator/<udid>. A port of origin
// src/lib/herdr/simulatorLive.ts, but for its WebRTC video: the native
// client shows the JPEG stills. Positions are fractions (0…1) of the
// simulator's screen.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// SimulatorDevice is one simulator the computer can run.
type SimulatorDevice struct {
	UDID    string `json:"udid"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Runtime string `json:"runtime"`
	// Family is "iPhone", "iPad", "Android" or "other".
	Family   string `json:"family"`
	Platform string `json:"platform,omitempty"`
}

// IsAndroidSimulator: an Android emulator's id on the wire is
// android:<avd name>.
func IsAndroidSimulator(udid string) bool { return strings.HasPrefix(udid, "android:") }

// Simulators lists the simulators the computer can run, booted ones first.
func (b *Backend) Simulators(ctx context.Context) ([]SimulatorDevice, error) {
	status, v, err := b.callJSON(ctx, http.MethodGet, "/api/simulators", nil)
	if err != nil {
		return nil, err
	}
	m, _ := v.(map[string]any)
	raw, ok := m["devices"].([]any)
	if status < 200 || status >= 300 || !ok {
		msg := "No simulators"
		if e, ok := m["error"].(map[string]any); ok {
			if s, ok := e["message"].(string); ok {
				msg = s
			}
		} else if s, ok := m["error"].(string); ok {
			msg = s
		}
		return nil, errors.New(msg)
	}
	out := make([]SimulatorDevice, 0, len(raw))
	for _, d := range raw {
		dm, _ := d.(map[string]any)
		s := func(k string) string { v, _ := dm[k].(string); return v }
		out = append(out, SimulatorDevice{UDID: s("udid"), Name: s("name"), State: s("state"), Runtime: s("runtime"), Family: s("family"), Platform: s("platform")})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].State == "Booted" && out[j].State != "Booted" })
	return out, nil
}

// ShutdownSimulator shuts down the simulator or emulator udid on the
// computer (POST /api/simulators/<udid>/shutdown), as the phone does.
func (b *Backend) ShutdownSimulator(ctx context.Context, udid string) error {
	status, v, err := b.callJSON(ctx, http.MethodPost, "/api/simulators/"+udid+"/shutdown", map[string]any{})
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		m, _ := v.(map[string]any)
		if s, ok := m["error"].(string); ok && s != "" {
			return errors.New(s)
		}
		return fmt.Errorf("shutdown failed (%d)", status)
	}
	return nil
}

// MARK: - Redial

var (
	redialMu sync.Mutex
	redials  = map[string]map[*func()]struct{}{}
)

// OnRedial has fn called when host's tunnel comes back or moves between
// the relay and the LAN; off stops it. (origin hosts.ts herdrHosts.onRedial)
func OnRedial(hostID string, fn func()) (off func()) {
	redialMu.Lock()
	defer redialMu.Unlock()
	set := redials[hostID]
	if set == nil {
		set = map[*func()]struct{}{}
		redials[hostID] = set
	}
	p := &fn
	set[p] = struct{}{}
	return func() {
		redialMu.Lock()
		defer redialMu.Unlock()
		delete(redials[hostID], p)
	}
}

// Redial tells everything on hostID to redial now: the host store calls
// it when the tunnel came back.
func Redial(hostID string) {
	redialMu.Lock()
	var fns []func()
	for p := range redials[hostID] {
		fns = append(fns, *p)
	}
	redialMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// MARK: - Live

// SimulatorPhase is where a simulator is.
type SimulatorPhase string

const (
	SimConnecting SimulatorPhase = "connecting"
	SimBooting    SimulatorPhase = "booting"
	SimWaiting    SimulatorPhase = "waiting"
	SimLive       SimulatorPhase = "live"
	SimGone       SimulatorPhase = "gone"
	SimError      SimulatorPhase = "error"
)

// SimulatorLiveState is a simulator's state; Width and Height are its
// screen in points.
type SimulatorLiveState struct {
	Phase         SimulatorPhase
	Name          string
	Width, Height float64
	Still         []byte
	StillSeq      uint64
	Error         string
	// Video: WebRTC video shows (VideoFrame), not stills.
	Video bool
}

// SimulatorLive is one simulator while shown.
type SimulatorLive struct {
	mu       sync.Mutex
	st       SimulatorLiveState
	onChange func()
	sock     *liveSocket
	rtc      *rtcLink
	unredial func()
}

// NewSimulatorLive connects to b's simulator udid.
func NewSimulatorLive(b *Backend, udid string, onChange func()) *SimulatorLive {
	l := &SimulatorLive{st: SimulatorLiveState{Phase: SimConnecting}, onChange: onChange}
	l.sock = newIdleSocket(b, "/ws/simulator/"+Escape(udid), l.receive, l.dropped)
	l.rtc = newRTCLink(l.sock, true, func() bool { return l.State().Phase == SimLive }, l.videoChanged, l.frameShown)
	l.sock.start()
	l.unredial = OnRedial(b.HostID, l.redial)
	return l
}

func (l *SimulatorLive) redial() {
	if l.State().Phase == SimGone {
		return
	}
	l.sock.kick()
}

// State is the current state.
func (l *SimulatorLive) State() SimulatorLiveState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.st
}

func (l *SimulatorLive) set(fn func(st *SimulatorLiveState)) {
	l.mu.Lock()
	fn(&l.st)
	l.mu.Unlock()
	if l.onChange != nil {
		l.onChange()
	}
}

func (l *SimulatorLive) dropped() bool {
	l.rtc.dropped()
	// A simulator that was shut down stays shut down.
	if l.State().Phase == SimGone {
		return false
	}
	l.set(func(st *SimulatorLiveState) {
		if st.Phase != SimError {
			st.Phase = SimConnecting
		}
	})
	return true
}

func (l *SimulatorLive) receive(msg map[string]any) {
	switch msg["type"] {
	case "status":
		l.set(func(st *SimulatorLiveState) {
			switch p := SimulatorPhase(asString(msg["state"])); p {
			case SimBooting, SimWaiting, SimLive, SimGone, SimError:
				st.Phase = p
			}
			if s, ok := msg["name"].(string); ok {
				st.Name = s
			}
			if s, ok := msg["error"].(string); ok {
				st.Error = s
			} else if st.Phase == SimLive {
				st.Error = ""
			}
		})
		if l.State().Phase == SimLive {
			l.rtc.started()
		}
	case "viewport":
		if w, h := num(msg["width"]), num(msg["height"]); w > 0 && h > 0 {
			l.set(func(st *SimulatorLiveState) { st.Width, st.Height = w, h })
		}
	case "frame":
		if s, ok := msg["data"].(string); ok && !l.rtc.Video() {
			if img, err := base64.StdEncoding.DecodeString(s); err == nil {
				l.set(func(st *SimulatorLiveState) { st.Still, st.StillSeq, st.Phase = img, st.StillSeq+1, SimLive })
			}
		}
	case "error":
		if s, ok := msg["message"].(string); ok {
			l.set(func(st *SimulatorLiveState) { st.Error = s })
		}
	default:
		l.rtc.receive(msg)
	}
}

// videoChanged: video started or stopped.
func (l *SimulatorLive) videoChanged() {
	v := l.rtc.Video()
	l.set(func(st *SimulatorLiveState) {
		st.Video = v
		if v {
			st.Still = nil
		}
	})
}

// VideoFrame is the newest video frame and its number, nil without video.
// The frame stays as it is until the next call.
func (l *SimulatorLive) VideoFrame() (*image.RGBA, uint64) { return l.rtc.Frame() }

func asString(v any) string { s, _ := v.(string); return s }

// Touch is a finger down, moving or up at x, y; a second finger at x2, y2
// when pinch.
func (l *SimulatorLive) Touch(phase string, x, y float64, pinch bool, x2, y2 float64) {
	m := map[string]any{"type": "touch", "phase": phase, "x": x, "y": y}
	if pinch {
		m["x2"], m["y2"] = x2, y2
	}
	l.rtc.input(m)
}

// Button presses a hardware button: home, back, lock, side, siri,
// switcher, volumeUp, volumeDown.
func (l *SimulatorLive) Button(name string) {
	l.rtc.input(map[string]any{"type": "button", "name": name})
}

// Key presses a key by HID usage, with modifier usages.
func (l *SimulatorLive) Key(usage int, mods []int) {
	m := map[string]any{"type": "key", "usage": usage}
	if len(mods) > 0 {
		m["mods"] = mods
	}
	l.rtc.input(m)
}

// Text types text.
func (l *SimulatorLive) Text(text string) { l.rtc.input(map[string]any{"type": "text", "text": text}) }

// Rotate turns the device left or right.
func (l *SimulatorLive) Rotate(dir string) { l.rtc.input(map[string]any{"type": "rotate", "dir": dir}) }

// Shake shakes the device.
func (l *SimulatorLive) Shake() { l.rtc.input(map[string]any{"type": "shake"}) }

// Close disconnects.
func (l *SimulatorLive) Close() {
	l.unredial()
	l.rtc.close()
	l.sock.close()
}

// MARK: - Keys and shape

var codeUsages = map[string]int{
	"Enter": 40, "NumpadEnter": 40, "Escape": 41, "Backspace": 42, "Tab": 43, "Space": 44,
	"Minus": 45, "Equal": 46, "BracketLeft": 47, "BracketRight": 48, "Backslash": 49,
	"Semicolon": 51, "Quote": 52, "Backquote": 53, "Comma": 54, "Period": 55, "Slash": 56,
	"Home": 74, "PageUp": 75, "Delete": 76, "End": 77, "PageDown": 78,
	"ArrowRight": 79, "ArrowLeft": 80, "ArrowDown": 81, "ArrowUp": 82,
}

var usageLetter = lazyre.New(`^Key([A-Z])$`)
var usageDigit = lazyre.New(`^Digit([0-9])$`)
var usageFn = lazyre.New(`^F([1-9]|1[0-2])$`)

// KeyUsage is the HID usage of a key press by its DOM code, or 0 for one
// the keyboard can't send.
func KeyUsage(code string) int {
	if m := usageLetter.FindStringSubmatch(code); m != nil {
		return 4 + int(m[1][0]-'A')
	}
	if m := usageDigit.FindStringSubmatch(code); m != nil {
		if m[1] == "0" {
			return 39
		}
		return 29 + int(m[1][0]-'0')
	}
	if m := usageFn.FindStringSubmatch(code); m != nil {
		n, _ := strconv.Atoi(m[1])
		return 57 + n
	}
	return codeUsages[code]
}

// ScreenRadius: a phone's screen corners are about 13% of its width; an
// iPad's far less.
func ScreenRadius(w, h float64) float64 {
	if w == 0 || h == 0 {
		return 0
	}
	tall := math.Max(w, h)/math.Min(w, h) > 1.8
	f := 0.035
	if tall {
		f = 0.13
	}
	return math.Round(math.Min(w, h) * f)
}

// frameShown: a new video frame waits to be shown.
func (l *SimulatorLive) frameShown() {
	if l.onChange != nil {
		l.onChange()
	}
}
