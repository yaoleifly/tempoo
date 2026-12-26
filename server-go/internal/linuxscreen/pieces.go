package linuxscreen

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/screenlive"
)

// WheelStepPx is how far the phone scrolls for one wheel click.
const WheelStepPx = 40

// LockWakeEvery is how often a locked session is nudged awake while the
// phone watches it.
const LockWakeEvery = 15 * time.Second

// LockedMessage is what the phone is told while the session sits behind its
// lock screen.
const LockedMessage = "This computer is showing its lock screen, which can't be shown here. Type the password and press Return to unlock it"

// XwaylandMessage is why an Xwayland DISPLAY can't be shown (and no Wayland
// session was found to use instead).
func XwaylandMessage(display string) string {
	return "The X display " + display + " is Xwayland, which holds only X apps on a black background, not the Wayland desktop. " +
		"Start alma-server from inside the desktop session (with WAYLAND_DISPLAY set) so it can share the screen through the desktop, or sign in with an Xorg session"
}

// X11BlackMessage is what the phone is told while the X display gives only
// black.
func X11BlackMessage(display string) string {
	return "The X display " + display + " gives only a black picture. Alma pressed Shift in case the screen is blanked; " +
		"if it stays black, the desktop is drawn where X screen capture can't read it: sign in with a Wayland session and start alma-server from inside it to share the screen through the desktop"
}

// WakerDeps is what a DisplayWaker asks the compositor and the clock.
// Nudge, when set, is input the idle daemon counts as activity: powering a
// monitor on is not, so hypridle's lock and screen-off timeouts, which had
// already fired, never ran again and the screens stayed on, unlocked, all
// night. A nudge restarts them.
type WakerDeps struct {
	Outputs func() []CompositorOutput // nil when unknown
	Wake    func(names []string) error
	Nudge   func() error
	Wait    func(time.Duration)
	Now     func() time.Time
	Logf    func(format string, args ...any)
}

// DisplayWaker keeps the monitors a capture needs awake. With DPMS off,
// wlr-screencopy never delivers a frame and grim hangs. So before capturing
// (at most every CheckEvery, or at once with force after a failure) it asks
// the compositor, powers on what the region needs, and waits for it to
// come up.
type DisplayWaker struct {
	Deps       WakerDeps
	CheckEvery time.Duration // 0: 2s
	Settle     time.Duration // 0: 250ms
	Tries      int           // 0: 8

	mu        sync.Mutex
	checkedAt time.Time
	checked   bool
}

func (w *DisplayWaker) logf(format string, args ...any) {
	if w.Deps.Logf != nil {
		w.Deps.Logf(format, args...)
	}
}

// Ensure is true when it woke something; a *screenlive.ErrDisplayAsleep
// when the monitors stay off.
func (w *DisplayWaker) Ensure(region Rect, force bool) (bool, error) {
	every, settle, tries := w.CheckEvery, w.Settle, w.Tries
	if every == 0 {
		every = 2 * time.Second
	}
	if settle == 0 {
		settle = 250 * time.Millisecond
	}
	if tries == 0 {
		tries = 8
	}
	w.mu.Lock()
	if !force && w.checked && w.Deps.Now().Sub(w.checkedAt) < every {
		w.mu.Unlock()
		return false, nil
	}
	w.checkedAt, w.checked = w.Deps.Now(), true
	w.mu.Unlock()
	outputs := w.Deps.Outputs()
	if outputs == nil {
		return false, nil
	}
	asleep := AsleepOutputs(outputs, region)
	if len(asleep) == 0 {
		return false, nil
	}
	names := outputNames(asleep)
	w.logf("[screen-linux] waking asleep displays %s", strings.Join(names, ", "))
	if err := w.Deps.Wake(names); err != nil {
		w.logf("[screen-linux] wake failed %v", err)
	}
	for i := 0; i < tries; i++ {
		w.Deps.Wait(settle)
		asleep = nil
		if now := w.Deps.Outputs(); now != nil {
			asleep = AsleepOutputs(now, region)
		}
		if len(asleep) == 0 {
			if w.Deps.Nudge != nil {
				if err := w.Deps.Nudge(); err != nil {
					w.logf("[screen-linux] idle nudge failed %v", err)
				}
			}
			// Powered on is not yet painted: give the compositor a frame or two.
			w.Deps.Wait(settle)
			return true, nil
		}
	}
	// Check again next time rather than letting grim hang on it.
	w.mu.Lock()
	w.checked = false
	w.mu.Unlock()
	return false, &screenlive.ErrDisplayAsleep{Message: AsleepMessage(outputNames(asleep))}
}

func outputNames(list []CompositorOutput) []string {
	out := make([]string, len(list))
	for i, o := range list {
		out[i] = o.Name
	}
	return out
}

// XMonitor is a monitor as the X server's RandR names it.
type XMonitor struct {
	Name                string
	X, Y, Width, Height float64
	Primary             bool
}

// XDisplay is a monitor in the phone's picker with where it is on the X
// screen.
type XDisplay struct {
	screenlive.ScreenDisplay
	X, Y float64
}

// X11Displays are the monitors as the phone's picker lists them; the whole
// root when RandR can't say.
func X11Displays(monitors []XMonitor, rootWidth, rootHeight float64) []XDisplay {
	var list []XMonitor
	for _, m := range monitors {
		if m.Width > 0 && m.Height > 0 {
			list = append(list, m)
		}
	}
	if len(list) == 0 {
		return []XDisplay{{ScreenDisplay: screenlive.ScreenDisplay{ID: 0, Name: "Display 1", Width: rootWidth, Height: rootHeight, Scale: 1, Primary: true}}}
	}
	primary := 0
	for i, m := range list {
		if m.Primary {
			primary = i
			break
		}
	}
	out := make([]XDisplay, len(list))
	for i, m := range list {
		name := m.Name
		if name == "" {
			name = "Display " + strconv.Itoa(i+1)
		}
		out[i] = XDisplay{ScreenDisplay: screenlive.ScreenDisplay{ID: int64(i), Name: name, Width: m.Width, Height: m.Height, Scale: 1, Primary: i == primary}, X: m.X, Y: m.Y}
	}
	return out
}

// SessionLocked is linuxSessionLocked: logind's LockedHint (`loginctl
// show-session auto -p LockedHint --value`), which both lockers set; where
// logind can't say, the lock events the native app passes on.
func SessionLocked(hint func() (string, error), events func() bool) bool {
	said, err := hint()
	if err != nil {
		said = ""
	}
	switch strings.TrimSpace(said) {
	case "yes":
		return true
	case "no":
		return false
	}
	return events()
}

// CachedCheck asks check at most once per every: a shot is taken several
// times a second. A check that fails says false.
func CachedCheck(check func() (bool, error), every time.Duration, now func() time.Time) func() bool {
	var mu sync.Mutex
	var at time.Time
	asked, last := false, false
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		if !asked || now().Sub(at) >= every {
			at, asked = now(), true
			v, err := check()
			last = err == nil && v
		}
		return last
	}
}

// IsBlackFrame is whether a picture is (nearly) all black: what a
// screencast sends while the display sleeps or the compositor hides what
// is behind its lock screen. A picture it can't read is not black.
func IsBlackFrame(data string) bool {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return false
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	px := w * h
	if px <= 0 {
		return false
	}
	step := px / 4096
	if step < 1 {
		step = 1
	}
	seen, lit := 0, 0
	for i := 0; i < px; i += step {
		r, g, bl, _ := img.At(b.Min.X+i%w, b.Min.Y+i/w).RGBA()
		seen++
		if max(r, g, bl)>>8 > 24 {
			lit++
		}
	}
	return float64(lit) <= float64(seen)*0.005
}

// ShotFunc is a screen's shot.
type ShotFunc func(maxWidth, quality float64, displayID *int64) (*screenlive.Frame, error)

// WithLockCheck is withLockCheck: while the session is locked it wakes the
// display (a Shift tap, which types nothing and brings up the password
// field) and shows the lock screen where the screencast carries it. Only
// when no new picture comes, or it is black, do shots fail with code
// "locked", so the phone says to type the password blind instead of
// showing black or the desktop from before the lock. The picture comes
// back by itself once it is unlocked.
func WithLockCheck(shot ShotFunc, wake func(), isLocked func() bool, now func() time.Time) ShotFunc {
	var mu sync.Mutex
	var before, judged *screenlive.Frame
	var dark bool
	var wokeAt time.Time
	woke := false
	locked := func() error { return &screenlive.CodedError{Code: "locked", Message: LockedMessage} }
	return func(maxWidth, quality float64, displayID *int64) (*screenlive.Frame, error) {
		if !isLocked() {
			mu.Lock()
			woke = false
			mu.Unlock()
			f, err := shot(maxWidth, quality, displayID)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			before = f
			mu.Unlock()
			return f, nil
		}
		mu.Lock()
		if wake != nil && (!woke || now().Sub(wokeAt) >= LockWakeEvery) {
			wokeAt, woke = now(), true
			mu.Unlock()
			wake()
		} else {
			mu.Unlock()
		}
		f, err := shot(maxWidth, quality, displayID)
		if err != nil {
			return nil, locked()
		}
		mu.Lock()
		defer mu.Unlock()
		// The same picture as before the lock: nothing new came since.
		if f == before {
			return nil, locked()
		}
		if f != judged {
			judged, dark = f, IsBlackFrame(f.Data)
		}
		if dark {
			return nil, locked()
		}
		return f, nil
	}
}

var keysyms = map[string]string{
	"return": "Return", "enter": "Return", "tab": "Tab", "delete": "BackSpace", "backspace": "BackSpace",
	"forwarddelete": "Delete", "escape": "Escape", "esc": "Escape", "left": "Left", "right": "Right",
	"up": "Up", "down": "Down", "home": "Home", "end": "End", "pageup": "Page_Up", "pagedown": "Page_Down",
	"space": "space", "-": "minus", "=": "equal", "[": "bracketleft", "]": "bracketright", `\`: "backslash",
	";": "semicolon", "'": "apostrophe", ",": "comma", ".": "period", "/": "slash", "`": "grave",
}

var (
	fKey     = lazyre.New(`^f([1-9]|1[0-9]|2[0-4])$`)
	plainKey = lazyre.New(`^[a-z0-9]$`)
)

// XdotoolKey is the helper's combo ("cmd+shift+left") as an xdotool key
// ("ctrl+shift+Left"); "" for one it can't name. The phone and a Mac speak
// in Command shortcuts, so Command means what it does there: ctrl for
// copy/paste/undo, alt for Tab, super for Space.
func XdotoolKey(combo string) string {
	parts := strings.Split(combo, "+")
	for i, p := range parts {
		parts[i] = strings.ToLower(strings.TrimSpace(p))
	}
	last := parts[len(parts)-1]
	parts = parts[:len(parts)-1]
	if last == "" {
		return ""
	}
	key, ok := keysyms[last]
	switch {
	case ok:
	case fKey.MatchString(last):
		key = strings.ToUpper(last)
	case plainKey.MatchString(last):
		key = last
	default:
		return ""
	}
	var mods []string
	add := func(m string) {
		if !has(mods, m) {
			mods = append(mods, m)
		}
	}
	for _, m := range parts {
		switch m {
		case "cmd", "command", "meta":
			switch key {
			case "Tab":
				add("alt")
			case "space":
				add("super")
			default:
				add("ctrl")
			}
		case "ctrl", "control":
			add("ctrl")
		case "super", "win", "logo":
			add("super")
		case "opt", "option", "alt":
			add("alt")
		case "shift":
			add("shift")
		default:
			return ""
		}
	}
	return strings.Join(append(mods, key), "+")
}

// WtypeKey is the helper's combo as wtype arguments: ["-M", "ctrl", "-k",
// "Left", "-m", "ctrl"]; nil for one it can't name.
func WtypeKey(combo string) []string {
	key := XdotoolKey(combo)
	if key == "" {
		return nil
	}
	parts := strings.Split(key, "+")
	name := parts[len(parts)-1]
	mods := parts[:len(parts)-1]
	for i, m := range mods {
		if m == "super" {
			mods[i] = "logo"
		}
	}
	var out []string
	for _, m := range mods {
		out = append(out, "-M", m)
	}
	out = append(out, "-k", name)
	for _, m := range mods {
		out = append(out, "-m", m)
	}
	return out
}

// JpegSize is the width and height in a JPEG's start-of-frame.
func JpegSize(buf []byte) (width, height int, ok bool) {
	i := 2
	for i+9 < len(buf) && buf[i] == 0xff {
		marker := buf[i+1]
		if marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc {
			return int(binary.BigEndian.Uint16(buf[i+7:])), int(binary.BigEndian.Uint16(buf[i+5:])), true
		}
		i += 2 + int(binary.BigEndian.Uint16(buf[i+2:]))
	}
	return 0, 0, false
}

// GrimShot is a grim invocation for one Wayland monitor shot.
type GrimShot struct {
	Bounds      Rect
	NativeScale float64
	MaxWidth    float64
	Quality     float64
	OutputName  string
}

// GrimArgs is waylandGrimArgs: grim's argv and the scale the picture comes
// at. It takes the compositor's real (possibly fractional) scale rather
// than GTK3's integer one, and targets `-o <output>` when matched: no `-s`
// at a native integer scale avoids pixman resampling, and `-s <native>` at
// a native fractional scale captures physical pixels without older grims
// upscaling to ceil(scale).
func GrimArgs(o GrimShot) (args []string, scale float64) {
	native := o.NativeScale
	if math.IsNaN(native) || math.IsInf(native, 0) || native <= 0 {
		native = 1
	}
	width := math.Max(1, o.Bounds.Width)
	scale = math.Max(0.05, math.Min(native, o.MaxWidth/width))
	q := jsonx.FormatNumber(jsRound(math.Max(0.1, math.Min(1, o.Quality)) * 100))
	atNative := scale >= native-0.005
	if o.OutputName != "" {
		args = []string{"-t", "jpeg", "-q", q}
		if !atNative {
			args = append(args, "-s", toFixed(scale, 3))
		} else if math.Abs(native-jsRound(native)) > 0.001 {
			args = append(args, "-s", toFixed(native, 4))
		}
		args = append(args, "-o", o.OutputName, "-")
		if atNative {
			return args, native
		}
		return args, scale
	}
	b := o.Bounds
	return []string{"-t", "jpeg", "-q", q, "-s", toFixed(scale, 3), "-g",
		jsonx.FormatNumber(b.X) + "," + jsonx.FormatNumber(b.Y) + " " + jsonx.FormatNumber(b.Width) + "x" + jsonx.FormatNumber(b.Height), "-"}, scale
}

// toFixed is Number.prototype.toFixed for the small numbers here.
func toFixed(x float64, digits int) string { return strconv.FormatFloat(x, 'f', digits, 64) }

// FocusedShotArgs is wlrootsScreenShot's grim argv: a JPEG of the focused
// monitor (the first when none says), its long edge at most maxLongEdge;
// nil while that monitor is asleep (grim would only hang on it, and nobody
// is looking at it).
func FocusedShotArgs(outputs []CompositorOutput, maxLongEdge, quality float64) []string {
	var o *CompositorOutput
	for i := range outputs {
		if outputs[i].Focused {
			o = &outputs[i]
			break
		}
	}
	if o == nil && len(outputs) > 0 {
		o = &outputs[0]
	}
	if o != nil && o.Dpms != nil && !*o.Dpms {
		return nil
	}
	args := []string{"-t", "jpeg", "-q", jsonx.FormatNumber(jsRound(math.Max(0.1, math.Min(1, quality)) * 100))}
	if o != nil && o.Width > 0 && o.Height > 0 {
		s := math.Min(2, maxLongEdge/math.Max(o.Width, o.Height))
		args = append(args, "-s", toFixed(s, 3), "-o", o.Name)
	}
	return append(args, "-")
}

// Place is a monitor where xdotool reaches it: its bounds on the X screen
// and the scale to device pixels.
type Place struct {
	X, Y, Width, Height float64
	Scale               float64
}

// XdotoolInput is createLinuxInput: the phone's pointer, wheel, keys and
// text as xdotool commands. Run runs one xdotool argv; Place says where a
// display is (nil for the one to show).
type XdotoolInput struct {
	Run   func(args []string) error
	Place func(displayID *int64) Place

	mu             sync.Mutex
	wheelX, wheelY float64
}

// Input plays one input event.
func (in *XdotoolInput) Input(a *jsonx.Object) error {
	at := func() []string {
		var id *int64
		if v, ok := a.Val("display_id").(float64); ok {
			n := int64(v)
			id = &n
		}
		p := in.Place(id)
		s := p.Scale
		if s == 0 {
			s = 1
		}
		fx, fy := jsonx.ToNumber(a.Val("x")), jsonx.ToNumber(a.Val("y"))
		return []string{jsonx.FormatNumber(jsRound((p.X + fx*p.Width) * s)), jsonx.FormatNumber(jsRound((p.Y + fy*p.Height) * s))}
	}
	button := func() string {
		switch a.Val("button") {
		case "right":
			return "3"
		case "middle":
			return "2"
		}
		return "1"
	}
	switch a.Val("kind") {
	case "pointer":
		move := append([]string{"mousemove", "--sync"}, at()...)
		switch a.Val("action") {
		case "move":
			return in.Run(move)
		case "down":
			return in.Run(append(move, "mousedown", button()))
		case "up":
			return in.Run(append(move, "mouseup", button()))
		case "click":
			return in.Run(append(move, "click", button()))
		case "double":
			return in.Run(append(move, "click", "--repeat", "2", "--delay", "30", "1"))
		case "right":
			return in.Run(append(move, "click", "3"))
		case "middle":
			return in.Run(append(move, "click", "2"))
		}
		return nil
	case "scroll":
		// Natural direction, like the helper: positive dy shows what is above.
		in.mu.Lock()
		in.wheelY += jsonx.ToNumber(a.Val("dy"))
		in.wheelX += jsonx.ToNumber(a.Val("dx"))
		ny := math.Trunc(in.wheelY / WheelStepPx)
		nx := math.Trunc(in.wheelX / WheelStepPx)
		in.wheelY -= ny * WheelStepPx
		in.wheelX -= nx * WheelStepPx
		in.mu.Unlock()
		if ny == 0 && nx == 0 {
			return nil
		}
		cmd := append([]string{"mousemove"}, at()...)
		if ny != 0 {
			b := "5"
			if ny > 0 {
				b = "4"
			}
			cmd = append(cmd, "click", "--repeat", jsonx.FormatNumber(math.Abs(ny)), "--delay", "0", b)
		}
		if nx != 0 {
			b := "7"
			if nx > 0 {
				b = "6"
			}
			cmd = append(cmd, "click", "--repeat", jsonx.FormatNumber(math.Abs(nx)), "--delay", "0", b)
		}
		return in.Run(cmd)
	case "key":
		k, _ := a.Val("key").(string)
		key := XdotoolKey(k)
		if key == "" {
			return errors.New("Unknown key: " + k)
		}
		return in.Run([]string{"key", "--clearmodifiers", key})
	case "text":
		t, _ := a.Val("text").(string)
		return in.Run([]string{"type", "--clearmodifiers", "--delay", "0", "--", t})
	}
	return nil
}
