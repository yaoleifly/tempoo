package linuxscreen

// portal.go is electron/screen-portal.ts: GNOME and KDE on Wayland, the
// screen and input through the desktop's remote desktop portal, driven by
// screen-portal.py (python3 + GObject + GStreamer, which those desktops
// ship). Someone at the computer allows it the first time; the portal's
// restore token lets later sessions in without asking.

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/screenlive"
)

// portalSource is electron/screen-portal.py, copied (a test keeps them
// the same).
//
//go:embed screen-portal.py
var portalSource string

const (
	portalFirstFrameWait = 5 * time.Second
	// portalShotReply: the helper answers a shot at once; past this it is stuck.
	portalShotReply = 5 * time.Second
	portalPoll      = 200 * time.Millisecond
	// PortalAppID is the name the helper registers with the portal: KDE
	// titles its notice from <id>.desktop.
	PortalAppID       = "com.yetone.alma"
	portalLogMaxBytes = 1_000_000
	// portalMaxSpanWidth is the widest picture asked of a stream that
	// spans monitors, before one is cut out of it.
	portalMaxSpanWidth = 7680
)

var portalKeysyms = map[string]uint32{
	"Return": 0xff0d, "Tab": 0xff09, "BackSpace": 0xff08, "Delete": 0xffff, "Escape": 0xff1b,
	"Left": 0xff51, "Up": 0xff52, "Right": 0xff53, "Down": 0xff54, "Home": 0xff50, "End": 0xff57,
	"Page_Up": 0xff55, "Page_Down": 0xff56, "space": 0x20, "minus": 0x2d, "equal": 0x3d,
	"bracketleft": 0x5b, "bracketright": 0x5d, "backslash": 0x5c, "semicolon": 0x3b,
	"apostrophe": 0x27, "comma": 0x2c, "period": 0x2e, "slash": 0x2f, "grave": 0x60,
	"ctrl": 0xffe3, "shift": 0xffe1, "alt": 0xffe9, "super": 0xffeb,
}

var fKeyRe = lazyre.New(`^F(\d+)$`)

// Keysym is an X keysym name ("Left", "F5", "a") as its number.
func Keysym(name string) (uint32, bool) {
	if v, ok := portalKeysyms[name]; ok {
		return v, true
	}
	if m := fKeyRe.FindStringSubmatch(name); m != nil {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			return uint32(0xffbe + n - 1), true
		}
	}
	if len(name) == 1 && (name[0] >= 'a' && name[0] <= 'z' || name[0] >= '0' && name[0] <= '9') {
		return uint32(name[0]), true
	}
	return 0, false
}

// CharKeysym is the keysym that types a character: Latin-1 as itself, the
// rest as Unicode keysyms.
func CharKeysym(ch rune) uint32 {
	switch ch {
	case '\n':
		return portalKeysyms["Return"]
	case '\t':
		return portalKeysyms["Tab"]
	}
	if (ch >= 0x20 && ch <= 0x7e) || (ch >= 0xa0 && ch <= 0xff) {
		return uint32(ch)
	}
	return 0x01000000 + uint32(ch)
}

// RawFrame describes a raw frame from the helper.
type RawFrame struct {
	Format                string
	Width, Height, Stride int
}

// RawToRGBA is a raw BGRx/BGRA/RGBx/RGBA frame as tightly packed opaque
// RGBA; nil for a format it can't be or bytes that fall short.
func RawToRGBA(data []byte, f RawFrame) []byte {
	bgr := strings.HasPrefix(f.Format, "BGR")
	if !bgr && !strings.HasPrefix(f.Format, "RGB") {
		return nil
	}
	row := f.Width * 4
	if f.Width <= 0 || f.Height <= 0 || f.Stride < row || len(data) < f.Stride*f.Height {
		return nil
	}
	out := make([]byte, row*f.Height)
	for y := range f.Height {
		src, dst := y*f.Stride, y*row
		for x := 0; x < row; x += 4 {
			r, b := data[src+x], data[src+x+2]
			if bgr {
				r, b = b, r
			}
			out[dst+x], out[dst+x+1], out[dst+x+2], out[dst+x+3] = r, data[src+x+1], b, 255
		}
	}
	return out
}

// StreamMonitor is a monitor inside a stream that spans several, and the
// part of the picture it is (0..1 of each side).
type StreamMonitor struct {
	ID      int64
	Name    string
	Bounds  Rect
	Scale   float64
	Primary bool
	Crop    Rect
}

// PortalStream is where the stream is (X and Y nil where the portal does
// not say) and its size.
type PortalStream struct {
	X, Y          *float64
	Width, Height float64
	Spans         bool
}

// StreamMonitors are the monitors a stream shows when it covers several
// (KDE's "Full Workspace", which the portal's dialog offers beside each
// screen): one picture of the whole desktop, which the phone had no way
// to narrow to one screen (Discord: tangcuyu). None for a stream of one
// monitor. The stream is where the portal says, or, where it doesn't
// (KDE's workspace), the whole layout when its size is that. A monitor
// counts when more than half of it is in the stream. Mirrors spanned() in
// screen-portal.py.
func StreamMonitors(s PortalStream, displays []SystemDisplay) []StreamMonitor {
	if !(s.Width > 0 && s.Height > 0) || len(displays) < 2 {
		return nil
	}
	var sx, sy float64
	if s.X != nil && s.Y != nil {
		sx, sy = *s.X, *s.Y
	} else {
		left, top := math.Inf(1), math.Inf(1)
		right, bottom := math.Inf(-1), math.Inf(-1)
		for _, d := range displays {
			b := d.Bounds
			left, top = math.Min(left, b.X), math.Min(top, b.Y)
			right, bottom = math.Max(right, b.X+b.Width), math.Max(bottom, b.Y+b.Height)
		}
		uw, uh := right-left, bottom-top
		if math.Abs(s.Width-uw) > uw*0.02 || math.Abs(s.Height-uh) > uh*0.02 {
			return nil
		}
		sx, sy = left, top
	}
	var inside []SystemDisplay
	for _, d := range displays {
		b := d.Bounds
		ix := math.Min(sx+s.Width, b.X+b.Width) - math.Max(sx, b.X)
		iy := math.Min(sy+s.Height, b.Y+b.Height) - math.Max(sy, b.Y)
		if ix > 0 && iy > 0 && ix*iy*2 > b.Width*b.Height {
			inside = append(inside, d)
		}
	}
	if len(inside) < 2 {
		return nil
	}
	primary := inside[0].ID
	for _, d := range inside {
		if d.Primary {
			primary = d.ID
			break
		}
	}
	out := make([]StreamMonitor, len(inside))
	for i, d := range inside {
		b := d.Bounds
		x, y := math.Max(b.X, sx), math.Max(b.Y, sy)
		w := math.Min(b.X+b.Width, sx+s.Width) - x
		h := math.Min(b.Y+b.Height, sy+s.Height) - y
		name := d.Label
		if name == "" {
			name = "Display " + strconv.Itoa(i+1)
		}
		scale := d.Scale
		if scale == 0 {
			scale = 1
		}
		out[i] = StreamMonitor{ID: d.ID, Name: name, Bounds: b, Scale: scale, Primary: d.ID == primary,
			Crop: Rect{(x - sx) / s.Width, (y - sy) / s.Height, w / s.Width, h / s.Height}}
	}
	return out
}

// CropRaw is the part c (0..1 of each side) of a raw 4-byte-per-pixel
// frame, tightly packed; false when the bytes fall short.
func CropRaw(data []byte, f RawFrame, c Rect) ([]byte, RawFrame, bool) {
	if !(f.Width > 0 && f.Height > 0) || f.Stride < f.Width*4 || len(data) < f.Stride*f.Height {
		return nil, RawFrame{}, false
	}
	fw, fh := float64(f.Width), float64(f.Height)
	x0 := min(f.Width-1, max(0, int(jsRound(c.X*fw))))
	y0 := min(f.Height-1, max(0, int(jsRound(c.Y*fh))))
	w := max(1, min(f.Width-x0, int(jsRound(c.Width*fw))))
	h := max(1, min(f.Height-y0, int(jsRound(c.Height*fh))))
	row := w * 4
	out := make([]byte, row*h)
	for y := range h {
		src := (y0+y)*f.Stride + x0*4
		copy(out[y*row:], data[src:src+row])
	}
	return out, RawFrame{Format: f.Format, Width: w, Height: h, Stride: row}, true
}

// encodeRaw is raw pixels as a JPEG no wider than maxWidth.
func encodeRaw(data []byte, f RawFrame, maxWidth, quality float64) (screenlive.Frame, error) {
	rgba := RawToRGBA(data, f)
	if rgba == nil {
		return screenlive.Frame{}, fmt.Errorf("The screen stream sent pixels in %s, which Alma can't read", f.Format)
	}
	w, h := f.Width, f.Height
	if float64(w) > maxWidth {
		nw := max(1, int(jsRound(maxWidth)))
		nh := max(1, int(jsRound(float64(h)*float64(nw)/float64(w))))
		rgba = DownscaleRgba(rgba, w, h, nw, nh)
		w, h = nw, nh
	}
	q := max(1, min(100, int(jsRound(quality*100))))
	var buf bytes.Buffer
	pic := &image.RGBA{Pix: rgba, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	if err := jpeg.Encode(&buf, pic, &jpeg.Options{Quality: q}); err != nil {
		return screenlive.Frame{}, err
	}
	return screenlive.Frame{Data: base64.StdEncoding.EncodeToString(buf.Bytes()), Width: float64(w), Height: float64(h)}, nil
}

// ReadHelper reads the helper's output until it ends: JSON lines, each
// "frame" line followed by its bytes. A line that is not JSON is skipped.
func ReadHelper(r io.Reader, on func(msg map[string]any, data []byte)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var msg map[string]any
		if json.Unmarshal(bytes.TrimSpace(line), &msg) != nil || msg == nil {
			continue
		}
		if msg["type"] != "frame" {
			on(msg, nil)
			continue
		}
		size, _ := msg["size"].(float64)
		data := make([]byte, max(0, int(size)))
		if _, err := io.ReadFull(br, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		on(msg, data)
	}
}

var gstWarnRe = lazyre.New(`\s(?:WARN|ERROR)\s+\S+\s+\S+?:\d+:[^:]*:(?:<[^>]*>)?\s*(.*)$`)

// LastWarning is the newest GStreamer warning or other helper complaint,
// without its log prefix.
func LastWarning(stderr string) string {
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	line := ""
	if len(lines) > 0 {
		line = lines[len(lines)-1]
	}
	if m := gstWarnRe.FindStringSubmatch(line); m != nil {
		line = m[1]
	}
	if r := []rune(line); len(r) > 300 {
		line = string(r[:300])
	}
	return line
}

// PortalProc is the running helper.
type PortalProc struct {
	Stdin  io.WriteCloser
	Stdout io.Reader
	Stderr io.Reader
	// Wait is its exit code once it ends, -1 when it was killed.
	Wait func() int
	Kill func()
}

// PortalOptions says how to run the portal helper. Tests pass Spawn (an
// in-test helper), so none starts a real python3 or reaches a real
// portal.
type PortalOptions struct {
	// OnAsking: the portal is asking at the computer (no restore token
	// yet, or it was revoked).
	OnAsking func()
	// Monitors are the desktop's monitors in its logical layout.
	Monitors func() []SystemDisplay
	// TokenFile keeps the portal's restore token (userData/screen-portal-token).
	TokenFile string
	// LogDir holds screen-sharing.log; none when empty.
	LogDir  string
	Version string
	Getenv  func(string) string
	Home    string
	// Exe is what the desktop entry starts: $APPIMAGE, else this.
	Exe   string
	Spawn func(name string, args, env []string) (*PortalProc, error)
	Now   func() time.Time
	Sleep func(time.Duration)
	// FirstFrameWait, ShotReply and Poll: 5s, 5s and 200ms when zero.
	FirstFrameWait, ShotReply, Poll time.Duration
}

func spawnPortal(name string, args, env []string) (*PortalProc, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("Install python3 to stream this screen")
		}
		return nil, err
	}
	return &PortalProc{
		Stdin: stdin, Stdout: stdout, Stderr: stderr,
		Wait: func() int {
			cmd.Wait()
			if cmd.ProcessState == nil {
				return -1
			}
			return cmd.ProcessState.ExitCode()
		},
		Kill: func() { cmd.Process.Kill() },
	}, nil
}

// ensureDesktopEntry writes a hidden desktop entry under the id the
// helper registers, so KDE's "is controlling the screen" notice says Alma
// rather than an unknown app. A deb's own entry is alma.desktop and an
// AppImage may have none.
func ensureDesktopEntry(getenv func(string) string, home, exe string) error {
	data := getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(data, "applications")
	file := filepath.Join(dir, PortalAppID+".desktop")
	if a := getenv("APPIMAGE"); a != "" {
		exe = a
	}
	body := "[Desktop Entry]\nType=Application\nName=Alma\nExec=\"" + exe + "\" %U\nIcon=alma\nNoDisplay=true\n"
	if old, err := os.ReadFile(file); err == nil && string(old) == body {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(body), 0o644)
}

// openPortalLog is screen-sharing.log in the logs folder: the helper's
// stderr and how each session ended. After an update restart the app's
// own output goes to /dev/null, and this was the only way to see why a
// stream had no picture.
func openPortalLog(dir, version string, now time.Time) (func(string), func()) {
	if dir == "" {
		return func(string) {}, func() {}
	}
	file := filepath.Join(dir, "screen-sharing.log")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return func(string) {}, func() {}
	}
	if st, err := os.Stat(file); err == nil && st.Size() > portalLogMaxBytes {
		os.Rename(file, file+".1")
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return func(string) {}, func() {}
	}
	var mu sync.Mutex
	fmt.Fprintf(f, "\n--- %s Alma %s ---\n", now.UTC().Format("2006-01-02T15:04:05.000Z"), version)
	return func(line string) {
			if !strings.HasSuffix(line, "\n") {
				line += "\n"
			}
			mu.Lock()
			f.WriteString(line)
			mu.Unlock()
		}, func() {
			mu.Lock()
			f.Close()
			mu.Unlock()
		}
}

type portalReply struct {
	header map[string]any
	data   []byte
}

// PortalScreen is the desktop's screen and input through the portal.
type PortalScreen struct {
	o        PortalOptions
	proc     *PortalProc
	log      func(string)
	closeLog func()

	wmu sync.Mutex // stdin

	mu        sync.Mutex
	failure   error
	stream    *PortalStream
	spanning  bool
	latest    *screenlive.Frame
	latestRaw []byte
	rawFrame  RawFrame
	latestCut string
	shown     *StreamMonitor
	shots     []chan *portalReply
	config    string
	stderr    string
	closing   bool
	ready     chan error
	done      chan struct{}
}

// OpenPortalScreen starts the helper and waits until the portal hands
// out the stream (someone at the computer may have to allow it first).
// The helper stops when ctx ends.
func OpenPortalScreen(ctx context.Context, o PortalOptions) (*PortalScreen, error) {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.Exe == "" {
		o.Exe, _ = os.Executable()
	}
	if o.Spawn == nil {
		o.Spawn = spawnPortal
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	if o.FirstFrameWait == 0 {
		o.FirstFrameWait = portalFirstFrameWait
	}
	if o.ShotReply == 0 {
		o.ShotReply = portalShotReply
	}
	if o.Poll == 0 {
		o.Poll = portalPoll
	}
	if o.Monitors == nil {
		o.Monitors = func() []SystemDisplay { return nil }
	}
	p := &PortalScreen{o: o, ready: make(chan error, 1), done: make(chan struct{})}
	if err := ensureDesktopEntry(o.Getenv, o.Home, o.Exe); err != nil {
		fmt.Fprintln(os.Stderr, "[screen-portal] Could not write the desktop entry:", err)
	}
	p.log, p.closeLog = openPortalLog(o.LogDir, o.Version, o.Now())
	type box struct {
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Width  float64 `json:"width"`
		Height float64 `json:"height"`
	}
	layout := make([]box, 0)
	for _, d := range o.Monitors() {
		layout = append(layout, box{d.Bounds.X, d.Bounds.Y, d.Bounds.Width, d.Bounds.Height})
	}
	layoutJSON, _ := json.Marshal(layout)
	// GStreamer's warnings on stderr say why a stream that started sends nothing.
	env := os.Environ()
	if o.Getenv("GST_DEBUG") == "" {
		env = append(env, "GST_DEBUG=2")
	}
	env = append(env, "GST_DEBUG_NO_COLOR=1")
	proc, err := o.Spawn("python3", []string{"-I", "-c", portalSource, o.TokenFile, PortalAppID, string(layoutJSON)}, env)
	if err != nil {
		p.log("failed: " + err.Error())
		p.closeLog()
		return nil, err
	}
	p.proc = proc

	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		buf := make([]byte, 4096)
		for {
			n, err := proc.Stderr.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				p.mu.Lock()
				p.stderr += chunk
				if len(p.stderr) > 2000 {
					p.stderr = p.stderr[len(p.stderr)-2000:]
				}
				p.mu.Unlock()
				p.log(chunk)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer readers.Done()
		ReadHelper(proc.Stdout, p.onMessage)
	}()
	go func() {
		readers.Wait()
		code := proc.Wait()
		said := strconv.Itoa(code)
		if code < 0 {
			said = "killed"
		}
		p.log("helper exited (" + said + ")")
		p.mu.Lock()
		stderr := p.stderr
		p.mu.Unlock()
		var why string
		if strings.Contains(stderr, "No module named 'gi'") || strings.Contains(stderr, "Namespace Gst not available") {
			why = "Install python3-gi and the GStreamer introspection data (gir1.2-gstreamer-1.0) to stream this screen"
		} else {
			why = "The screen sharing helper stopped (" + said + ")"
			if t := strings.TrimSpace(stderr); t != "" {
				lines := strings.Split(t, "\n")
				why += ": " + lines[len(lines)-1]
			}
		}
		p.fail(errors.New(why))
		p.closeLog()
	}()
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				p.Close()
			case <-p.done:
			}
		}()
	}
	if err := <-p.ready; err != nil {
		return nil, err
	}
	return p, nil
}

func (p *PortalScreen) onMessage(msg map[string]any, data []byte) {
	switch msg["type"] {
	case "frame":
		if data != nil {
			p.answer(&portalReply{header: msg, data: data})
		}
	case "same":
		p.answer(nil)
	case "status":
		switch msg["state"] {
		case "asking":
			if msg["restoring"] != true && p.o.OnAsking != nil {
				p.o.OnAsking()
			}
		case "ready":
			s := &PortalStream{Spans: msg["spans"] == true}
			if v, ok := msg["x"].(float64); ok {
				s.X = &v
			}
			if v, ok := msg["y"].(float64); ok {
				s.Y = &v
			}
			s.Width, _ = msg["width"].(float64)
			s.Height, _ = msg["height"].(float64)
			at := func(v *float64) string {
				if v == nil {
					return "?"
				}
				return jsonx.FormatNumber(*v)
			}
			line := fmt.Sprintf("stream %sx%s at %s,%s", jsonx.FormatNumber(s.Width), jsonx.FormatNumber(s.Height), at(s.X), at(s.Y))
			if s.Spans {
				line += " spanning monitors"
			}
			p.log(line)
			spanning := s.Spans && len(StreamMonitors(*s, p.o.Monitors())) > 1
			p.mu.Lock()
			p.stream, p.spanning = s, spanning
			p.mu.Unlock()
			select {
			case p.ready <- nil:
			default:
			}
		}
	case "error":
		p.fail(errors.New(fmt.Sprint(msg["message"])))
	}
}

func (p *PortalScreen) answer(r *portalReply) {
	p.mu.Lock()
	if len(p.shots) == 0 {
		p.mu.Unlock()
		return
	}
	ch := p.shots[0]
	p.shots = p.shots[1:]
	p.mu.Unlock()
	ch <- r
}

func (p *PortalScreen) fail(e error) {
	p.mu.Lock()
	first := p.failure == nil
	if first {
		p.failure = e
	}
	pending := p.shots
	p.shots = nil
	p.mu.Unlock()
	if first {
		p.log("failed: " + e.Error())
		close(p.done)
	}
	select {
	case p.ready <- e:
	default:
	}
	for _, ch := range pending {
		ch <- nil
	}
}

func (p *PortalScreen) failed() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failure
}

func (p *PortalScreen) send(msg map[string]any) {
	b, err := json.Marshal(msg)
	if err != nil {
		return
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	p.proc.Stdin.Write(append(b, '\n'))
}

// Close ends the helper: its stdin first, killed 2s later if it is still
// there.
func (p *PortalScreen) Close() {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return
	}
	p.closing = true
	p.mu.Unlock()
	p.wmu.Lock()
	p.proc.Stdin.Close()
	p.wmu.Unlock()
	time.AfterFunc(2*time.Second, p.proc.Kill)
}

func (p *PortalScreen) pick(displayID *int64) *StreamMonitor {
	p.mu.Lock()
	s := p.stream
	p.mu.Unlock()
	if s == nil || !s.Spans {
		return nil
	}
	ms := StreamMonitors(*s, p.o.Monitors())
	if len(ms) == 0 {
		return nil
	}
	if displayID != nil {
		for i := range ms {
			if ms[i].ID == *displayID {
				return &ms[i]
			}
		}
	}
	for i := range ms {
		if ms[i].Primary {
			return &ms[i]
		}
	}
	return &ms[0]
}

func (p *PortalScreen) place(x, y float64, displayID *int64) map[string]any {
	var m *StreamMonitor
	if displayID != nil {
		m = p.pick(displayID)
	} else {
		p.mu.Lock()
		m = p.shown
		p.mu.Unlock()
	}
	if m != nil {
		x, y = m.Crop.X+x*m.Crop.Width, m.Crop.Y+y*m.Crop.Height
	}
	return map[string]any{"cmd": "motion", "x": x, "y": y}
}

// Displays are the monitors to pick from, where the stream spans
// several; false where it shows one.
func (p *PortalScreen) Displays() ([]screenlive.ScreenDisplay, bool) {
	p.mu.Lock()
	s, spanning := p.stream, p.spanning
	p.mu.Unlock()
	if !spanning {
		return nil, false
	}
	ms := StreamMonitors(*s, p.o.Monitors())
	out := make([]screenlive.ScreenDisplay, len(ms))
	for i, d := range ms {
		out[i] = screenlive.ScreenDisplay{ID: d.ID, Name: d.Name, Width: d.Bounds.Width, Height: d.Bounds.Height, Scale: d.Scale, Primary: d.Primary}
	}
	return out, true
}

// askShot sends "shot" and waits for its answer: a frame, or nil for
// "same" (or a failure).
func (p *PortalScreen) askShot() *portalReply {
	ch := make(chan *portalReply, 1)
	p.mu.Lock()
	if p.failure != nil {
		p.mu.Unlock()
		return nil
	}
	p.shots = append(p.shots, ch)
	p.mu.Unlock()
	p.send(map[string]any{"cmd": "shot"})
	t := time.NewTimer(p.o.ShotReply)
	defer t.Stop()
	select {
	case r := <-ch:
		return r
	case <-t.C:
		p.mu.Lock()
		pending := false
		for _, c := range p.shots {
			pending = pending || c == ch
		}
		p.mu.Unlock()
		// An answer that came just as time ran out still counts.
		if pending {
			p.fail(errors.New("The screen sharing helper stopped answering"))
			p.Close()
		}
		return <-ch
	}
}

// Shot is the screen now: displayID picks the monitor to cut out of a
// stream that spans several.
func (p *PortalScreen) Shot(maxWidth, quality float64, displayID *int64) (screenlive.Frame, error) {
	if err := p.failed(); err != nil {
		return screenlive.Frame{}, err
	}
	m := p.pick(displayID)
	p.mu.Lock()
	p.shown = m
	p.mu.Unlock()
	// A spanning stream comes as wide as the monitor cut out of it needs.
	width := maxWidth
	if m != nil {
		width = math.Min(portalMaxSpanWidth, math.Ceil(maxWidth/m.Crop.Width))
	}
	q := jsRound(quality * 100)
	want := jsonx.FormatNumber(width) + ":" + jsonx.FormatNumber(q)
	p.mu.Lock()
	changed := want != p.config
	p.config = want
	p.mu.Unlock()
	if changed {
		p.send(map[string]any{"cmd": "config", "max_width": width, "quality": q})
	}
	cut := ""
	if m != nil {
		cut = strconv.FormatInt(m.ID, 10) + ":" + jsonx.FormatNumber(maxWidth) + ":" + jsonx.FormatNumber(quality)
	}
	cutOut := func() (*screenlive.Frame, error) {
		p.mu.Lock()
		raw, rf := p.latestRaw, p.rawFrame
		p.mu.Unlock()
		if m == nil || raw == nil {
			return nil, nil
		}
		data, cf, ok := CropRaw(raw, rf, m.Crop)
		if !ok {
			return nil, nil
		}
		f, err := encodeRaw(data, cf, maxWidth, quality)
		if err != nil {
			return nil, err
		}
		p.mu.Lock()
		p.latestCut, p.latest = cut, &f
		p.mu.Unlock()
		return &f, nil
	}
	deadline := p.o.Now().Add(p.o.FirstFrameWait)
	for {
		reply := p.askShot()
		if err := p.failed(); err != nil {
			return screenlive.Frame{}, err
		}
		if reply != nil {
			h := reply.header
			num := func(k string) int { v, _ := h[k].(float64); return int(v) }
			rf := RawFrame{Format: fmt.Sprint(h["format"]), Width: num("width"), Height: num("height"), Stride: num("stride")}
			if m != nil && rf.Format != "jpeg" {
				p.mu.Lock()
				p.latestRaw, p.rawFrame = reply.data, rf
				p.mu.Unlock()
				f, err := cutOut()
				if err != nil {
					return screenlive.Frame{}, err
				}
				if f != nil {
					return *f, nil
				}
			}
			var f screenlive.Frame
			if rf.Format == "jpeg" {
				f = screenlive.Frame{Data: base64.StdEncoding.EncodeToString(reply.data), Width: float64(rf.Width), Height: float64(rf.Height)}
			} else {
				var err error
				if f, err = encodeRaw(reply.data, rf, maxWidth, quality); err != nil {
					return screenlive.Frame{}, err
				}
			}
			p.mu.Lock()
			p.latest = &f
			p.mu.Unlock()
			return f, nil
		}
		// A still screen sends nothing new: the last picture stands, cut
		// again when the phone switched monitors.
		p.mu.Lock()
		recut := m != nil && p.latestRaw != nil && cut != p.latestCut
		p.mu.Unlock()
		if recut {
			f, err := cutOut()
			if err != nil {
				return screenlive.Frame{}, err
			}
			if f != nil {
				return *f, nil
			}
		}
		p.mu.Lock()
		latest := p.latest
		stderr := p.stderr
		p.mu.Unlock()
		if latest != nil {
			return *latest, nil
		}
		if p.o.Now().After(deadline) {
			p.log("no picture after " + strconv.FormatInt(p.o.FirstFrameWait.Milliseconds(), 10) + "ms")
			msg := "The screen stream sent no picture"
			if why := LastWarning(stderr); why != "" {
				msg += ": " + why
			}
			return screenlive.Frame{}, errors.New(msg)
		}
		p.o.Sleep(p.o.Poll)
	}
}

func (p *PortalScreen) keysym(sym uint32, down bool) {
	state := 0
	if down {
		state = 1
	}
	p.send(map[string]any{"cmd": "keysym", "keysym": sym, "state": state})
}

// Input plays one input event from the phone.
func (p *PortalScreen) Input(a *jsonx.Object) error {
	if err := p.failed(); err != nil {
		return err
	}
	var displayID *int64
	if v, ok := a.Val("display_id").(float64); ok {
		n := int64(v)
		displayID = &n
	}
	x, y := jsonx.ToNumber(a.Val("x")), jsonx.ToNumber(a.Val("y"))
	switch a.Val("kind") {
	case "pointer":
		// Paced like a hand (screen-click.ts): sent all at once, KWin's Wayland apps lose the click.
		action, _ := a.Val("action").(string)
		button, _ := a.Val("button").(string)
		return PlayPointer(action, ButtonCode(button), PointerSink{
			Move: func() error { p.send(p.place(x, y, displayID)); return nil },
			Button: func(code uint32, pressed bool) {
				state := 0
				if pressed {
					state = 1
				}
				p.send(map[string]any{"cmd": "button", "button": code, "state": state})
			},
			Wait: p.o.Sleep,
		})
	case "scroll":
		p.send(p.place(x, y, displayID))
		// Natural direction in, wheel direction out: positive dy shows what is above.
		p.send(map[string]any{"cmd": "axis", "dx": -jsonx.ToNumber(a.Val("dx")), "dy": -jsonx.ToNumber(a.Val("dy"))})
	case "key":
		key, _ := a.Val("key").(string)
		combo := XdotoolKey(key)
		var syms []uint32
		for _, name := range strings.Split(combo, "+") {
			s, ok := Keysym(name)
			if combo == "" || !ok {
				return errors.New("Unknown key: " + key)
			}
			syms = append(syms, s)
		}
		for _, s := range syms {
			p.keysym(s, true)
		}
		for i := len(syms) - 1; i >= 0; i-- {
			p.keysym(syms[i], false)
		}
	case "text":
		text, _ := a.Val("text").(string)
		for _, ch := range text {
			s := CharKeysym(ch)
			p.keysym(s, true)
			p.keysym(s, false)
		}
	}
	return nil
}

// Wake wakes a sleeping display without typing anything (a Shift tap).
func (p *PortalScreen) Wake() {
	if p.failed() != nil {
		return
	}
	p.keysym(0xffe1, true)
	p.keysym(0xffe1, false)
}
