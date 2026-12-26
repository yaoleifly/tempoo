package simulators

// G200: an Android emulator's live screen (android-emulator.ts
// createAndroidDriver) on Go: the EmulatorController's streamScreenshot
// over the same plain HTTP/2 gRPC as the boot (android.go), its RGBA frames
// JPEG-encoded here, touches, keys, rotation and the clipboard through
// gRPC, and Android's own key events through one `adb shell` kept open.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	maxPressure  = 0x400
	usbPage      = 0x070000
	keycodePaste = 279
	// maxGRPCMessage bounds one message off the emulator: a tablet's RGBA
	// frame at jpegMaxEdge is about 8 MB.
	maxGRPCMessage = 32 << 20
	callTimeout    = 10 * time.Second
	studioMessage  = "This emulator was started by Android Studio and won’t take remote control. Close it there and open it from here."
)

// Timings tests shorten.
var (
	streamRetry   = time.Second
	turnPollEvery = 120 * time.Millisecond
	turnPollFor   = 2500 * time.Millisecond
)

// ---- protobuf, by hand: the few messages the driver sends and reads ----

type pb []byte

func (b pb) key(tag, wire int) pb { return binary.AppendUvarint(b, uint64(tag)<<3|uint64(wire)) }

// varint is a proto3 scalar: the default (0) is left out.
func (b pb) varint(tag int, v int64) pb {
	if v == 0 {
		return b
	}
	return binary.AppendUvarint(b.key(tag, 0), uint64(v))
}

func (b pb) bytes(tag int, v []byte) pb {
	b = binary.AppendUvarint(b.key(tag, 2), uint64(len(v)))
	return append(b, v...)
}

func (b pb) str(tag int, s string) pb {
	if s == "" {
		return b
	}
	return b.bytes(tag, []byte(s))
}

// walk calls fn for each field: v for a varint, raw for a length-delimited one.
func walk(msg []byte, fn func(tag int, v uint64, raw []byte)) error {
	bad := errors.New("bad protobuf message")
	for len(msg) > 0 {
		key, n := binary.Uvarint(msg)
		if n <= 0 {
			return bad
		}
		msg = msg[n:]
		tag, wire := int(key>>3), key&7
		switch wire {
		case 0:
			v, n := binary.Uvarint(msg)
			if n <= 0 {
				return bad
			}
			msg = msg[n:]
			fn(tag, v, nil)
		case 1, 5:
			w := 8
			if wire == 5 {
				w = 4
			}
			if len(msg) < w {
				return bad
			}
			msg = msg[w:]
		case 2:
			l, n := binary.Uvarint(msg)
			if n <= 0 || uint64(len(msg)-n) < l {
				return bad
			}
			fn(tag, 0, msg[n:n+int(l)])
			msg = msg[n+int(l):]
		default:
			return bad
		}
	}
	return nil
}

// imageRequest is ImageFormat{format: RGBA8888, width, height: the JPEG's
// longest edge, display 0}.
func imageRequest() []byte {
	return pb{}.varint(1, 1).varint(3, jpegMaxEdge).varint(4, jpegMaxEdge)
}

var rotationNames = []string{"PORTRAIT", "LANDSCAPE", "REVERSE_PORTRAIT", "REVERSE_LANDSCAPE"}

// shot is one Image: rotation is "" when the frame has none (or one this
// driver does not know).
type shot struct {
	width, height int
	rotation      string
	image         []byte
}

func decodeImage(msg []byte) (shot, error) {
	var s shot
	var inner error
	err := walk(msg, func(tag int, _ uint64, raw []byte) {
		switch tag {
		case 1: // format
			inner = errors.Join(inner, walk(raw, func(tag int, v uint64, raw []byte) {
				switch tag {
				case 2: // rotation: present means PORTRAIT unless it says otherwise
					rot := uint64(0)
					inner = errors.Join(inner, walk(raw, func(tag int, v uint64, _ []byte) {
						if tag == 1 {
							rot = v
						}
					}))
					s.rotation = ""
					if rot < uint64(len(rotationNames)) {
						s.rotation = rotationNames[rot]
					}
				case 3:
					s.width = int(uint32(v))
				case 4:
					s.height = int(uint32(v))
				}
			}))
		case 4:
			s.image = raw
		}
	})
	return s, errors.Join(err, inner)
}

// statusConfig is getStatus's hardwareConfig entries with platformConfig
// over them.
func statusConfig(msg []byte) (map[string]string, error) {
	hw := map[string]string{}
	platform := map[string]string{}
	pair := func(raw []byte) (k, v string, err error) {
		err = walk(raw, func(tag int, _ uint64, raw []byte) {
			switch tag {
			case 1:
				k = string(raw)
			case 2:
				v = string(raw)
			}
		})
		return
	}
	var inner error
	err := walk(msg, func(tag int, _ uint64, raw []byte) {
		switch tag {
		case 5: // hardwareConfig: EntryList
			inner = errors.Join(inner, walk(raw, func(tag int, _ uint64, raw []byte) {
				if tag == 1 {
					k, v, err := pair(raw)
					inner = errors.Join(inner, err)
					hw[k] = v
				}
			}))
		case 8: // platformConfig: map<string, string>
			k, v, err := pair(raw)
			inner = errors.Join(inner, err)
			platform[k] = v
		}
	})
	for k, v := range platform {
		hw[k] = v
	}
	return hw, errors.Join(err, inner)
}

// ---- gRPC: one server-streaming call ----

// stream is a server-streaming call: each message goes to onMsg until the
// stream ends. nil is OK; a *grpcError with code 1 is the caller's cancel.
func (c *controller) stream(ctx context.Context, method string, msg []byte, onMsg func([]byte)) error {
	frame := make([]byte, 5+len(msg))
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(msg)))
	copy(frame[5:], msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+grpcService+method, bytes.NewReader(frame))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	failed := func(err error) error {
		if ctx.Err() != nil {
			return &grpcError{code: 1, msg: "Cancelled on client"}
		}
		return &grpcError{msg: err.Error()}
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return failed(err)
	}
	defer resp.Body.Close()
	status := func(h http.Header) error {
		st, gm := h.Get("Grpc-Status"), h.Get("Grpc-Message")
		if st == "0" {
			return nil
		}
		code, _ := strconv.Atoi(st)
		if gm == "" {
			gm = fmt.Sprintf("grpc status %s (http %d)", st, resp.StatusCode)
		}
		return &grpcError{code: code, msg: gm}
	}
	if resp.Header.Get("Grpc-Status") != "" || resp.StatusCode != http.StatusOK { // trailers-only
		return status(resp.Header)
	}
	br := bufio.NewReaderSize(resp.Body, 256<<10)
	var head [5]byte
	for {
		if _, err := io.ReadFull(br, head[:]); err != nil {
			if err == io.EOF {
				break
			}
			return failed(err)
		}
		n := binary.BigEndian.Uint32(head[1:])
		if head[0] != 0 || n > maxGRPCMessage {
			return &grpcError{code: 8, msg: "bad gRPC message"}
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			return failed(err)
		}
		onMsg(buf)
	}
	if resp.Trailer.Get("Grpc-Status") == "" {
		return failed(errors.New("the stream ended without a status"))
	}
	return status(resp.Trailer)
}

// grpcMessage is grpcMessage(e): 16 UNAUTHENTICATED / 7 PERMISSION_DENIED
// are an emulator Android Studio started with its own keys.
func grpcMessage(err error) string {
	var ge *grpcError
	if errors.As(err, &ge) && (ge.code == 16 || ge.code == 7) {
		return studioMessage
	}
	return err.Error()
}

// ---- adb ----

// runAdb is execFile(adb, args) with its 15 s timeout (tests swap it).
var runAdb = func(bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, bin, args...)
	hideWindow(c)
	var out, errOut bytes.Buffer
	c.Stdout, c.Stderr = &out, &errOut
	if err := c.Run(); err != nil {
		msg := errOut.String()
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(strings.TrimSpace(msg))
	}
	return out.String(), nil
}

func adbPath(root string) string { return filepath.Join(root, "platform-tools", exe("adb")) }

func serialArgs(r *running) []string { return []string{"-s", "emulator-" + strconv.Itoa(r.serial)} }

var shellCommand = lazyre.New(`^[a-z ]+[0-9 ]*$`)

// deviceShell is DeviceShell: one `adb shell` kept open for `input
// keyevent` (it works on every AVD, and an open shell saves adb's start-up
// on each press). Only numbers ever go in.
type deviceShell struct {
	bin  string
	args []string

	mu sync.Mutex
	p  *toolProc
}

func newDeviceShell(root string, r *running) *deviceShell {
	return &deviceShell{bin: adbPath(root), args: append(serialArgs(r), "wait-for-device", "shell")}
}

func (s *deviceShell) run(command string) {
	if !shellCommand.MatchString(command) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.p == nil {
		p, err := startProc(s.bin, s.args, nil)
		if err != nil {
			return
		}
		s.p = p
		go func() {
			done := make(chan struct{})
			go func() { _, _ = io.Copy(io.Discard, p.stderr); close(done) }()
			_, _ = io.Copy(io.Discard, p.stdout)
			<-done
			p.wait()
			s.mu.Lock()
			if s.p == p {
				s.p = nil
			}
			s.mu.Unlock()
		}()
	}
	// Just booted, adb may not have the device yet: what is written meanwhile waits in stdin.
	_, _ = io.WriteString(s.p.stdin, command+"\n")
}

func (s *deviceShell) close() {
	s.mu.Lock()
	p := s.p
	s.p = nil
	s.mu.Unlock()
	if p != nil {
		_ = p.stdin.Close()
		p.kill()
	}
}

// ---- the AVD ----

type avdInfo struct {
	displayName string
	api         float64 // 0: not known
	// The panel in pixels, portrait.
	width, height, density float64
	// A hardware keyboard: without one the emulator drops every gRPC key event.
	keyboard bool
}

// readAvd is readAvd(name).
func readAvd(name string) *avdInfo {
	h := avdHome()
	pointer := readIni(filepath.Join(h, name+".ini"))
	dir := filepath.Join(h, name+".avd")
	if p := pointer["path"]; p != "" && exists(p) {
		dir = p
	}
	if !exists(dir) {
		return nil
	}
	cfg := readIni(filepath.Join(dir, "config.ini"))
	src, has := cfg["image.sysdir.1"]
	if !has {
		src = pointer["target"]
	}
	a := &avdInfo{displayName: cfg["avd.ini.displayname"], keyboard: cfg["hw.keyboard"] == "yes"}
	if m := apiLevel.FindStringSubmatch(src); m != nil {
		a.api = jsonx.StringToNumber(m[1])
	}
	if a.displayName == "" {
		a.displayName = strings.ReplaceAll(name, "_", " ")
	}
	w, hasW := cfg["hw.lcd.width"]
	ht, hasH := cfg["hw.lcd.height"]
	den, hasD := cfg["hw.lcd.density"]
	width, height := numberOr(w, hasW, 1080), numberOr(ht, hasH, 2400)
	a.width, a.height = math.Min(width, height), math.Max(width, height)
	a.density = numberOr(den, hasD, 420)
	return a
}

// ---- keys and rotation ----

// buttonKeycodes are Android's key codes for the device's buttons.
var buttonKeycodes = map[string]int{"home": 3, "back": 4, "switcher": 187, "lock": 26, "side": 26, "volumeUp": 24, "volumeDown": 25}

var hidToAndroid = map[float64]float64{
	39: 7, 40: 66, 41: 111, 42: 67, 43: 61, 44: 62, 45: 69, 46: 70, 47: 71, 48: 72, 49: 73,
	51: 74, 52: 75, 53: 68, 54: 55, 55: 56, 56: 76, 74: 122, 75: 92, 76: 112, 77: 123, 78: 93,
	79: 22, 80: 21, 81: 20, 82: 19, 224: 113, 225: 59, 226: 57, 227: 117, 228: 114, 229: 60, 230: 58, 231: 118,
}

// androidKeycode is a HID keyboard usage as Android's key code, for an AVD
// without a keyboard.
func androidKeycode(usage float64) (float64, bool) {
	switch {
	case usage >= 4 && usage <= 29: // a…z
		return 29 + usage - 4, true
	case usage >= 30 && usage <= 38: // 1…9
		return 8 + usage - 30, true
	case usage >= 58 && usage <= 69: // F1…F12
		return 131 + usage - 58, true
	}
	c, ok := hidToAndroid[usage]
	return c, ok
}

// A quarter turn left (counter-clockwise), as Simulator.app's ⌘←; right is the other way.
var (
	androidTurnLeft  = map[string]string{"PORTRAIT": "LANDSCAPE", "LANDSCAPE": "REVERSE_PORTRAIT", "REVERSE_PORTRAIT": "REVERSE_LANDSCAPE", "REVERSE_LANDSCAPE": "PORTRAIT"}
	androidTurnRight = map[string]string{"PORTRAIT": "REVERSE_LANDSCAPE", "REVERSE_LANDSCAPE": "REVERSE_PORTRAIT", "REVERSE_PORTRAIT": "LANDSCAPE", "LANDSCAPE": "PORTRAIT"}
	// The device's z-axis angle for each, as the emulator's own rotate buttons set it.
	rotationZ = map[string]float32{"PORTRAIT": 0, "LANDSCAPE": 90, "REVERSE_PORTRAIT": 180, "REVERSE_LANDSCAPE": -90}
)

// jsRound is Math.round.
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

// ---- the serial queue: calls one after another ----

// serialQueue runs its jobs one after another: separate calls race, and a
// tap's up can beat its down, "hi" come out "ih".
type serialQueue struct {
	mu      sync.Mutex
	jobs    []func()
	running bool
}

func (q *serialQueue) push(f func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.jobs = append(q.jobs, f)
	if !q.running {
		q.running = true
		go q.drain()
	}
}

func (q *serialQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.jobs) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		f := q.jobs[0]
		q.jobs = q.jobs[1:]
		q.mu.Unlock()
		f()
	}
}

// wait is `await queue`: until what is queued now has run.
func (q *serialQueue) wait() {
	done := make(chan struct{})
	q.push(func() { close(done) })
	<-done
}

// ---- the driver ----

// androidConnect and emulatorAlive are seams (tests swap them).
var (
	androidConnect = connect
	emulatorAlive  = func(pid int) bool { return alive(strconv.Itoa(pid)) }
)

type rawFrame struct {
	rgba          []byte
	width, height int
}

type jpegFrame struct {
	jpeg          []byte
	width, height int
}

type androidDriver struct {
	name   string
	l      *Live
	ev     events
	ctx    context.Context
	cancel context.CancelFunc
	q      serialQueue

	mu           sync.Mutex
	closed       bool
	quality      float64
	root         string
	run          *running
	ctl          *controller
	streamGen    int
	stopStream   context.CancelFunc
	live         bool
	avd          *avdInfo
	rotation     string
	turningTo    string // the rotation last asked for, until a frame shows it
	fingers      int
	shell        *deviceShell
	tablet       bool
	shownW       int
	shownH       int
	latest       *rawFrame
	encoding     bool
	lastEncodeAt time.Time
	lastJpeg     *jpegFrame
	turnPoll     int
}

func newAndroidDriver(id string, l *Live, ev events) *androidDriver {
	ctx, cancel := context.WithCancel(context.Background())
	return &androidDriver{name: strings.TrimPrefix(id, "android:"), l: l, ev: ev, ctx: ctx, cancel: cancel, quality: jpegQuality, rotation: "PORTRAIT"}
}

func (d *androidDriver) open(quality float64) {
	d.mu.Lock()
	d.quality = quality
	d.mu.Unlock()
	go d.start()
}

func (d *androidDriver) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

func (d *androidDriver) start() {
	root := sdkRoot()
	if root == "" {
		d.ev.onStatus("error", str("No Android SDK with an emulator on this computer"))
		return
	}
	avd := readAvd(d.name)
	if avd == nil {
		d.ev.onStatus("error", str("No Android Virtual Device named "+d.name))
		return
	}
	d.ev.onName(avd.displayName)
	if runningAvd(d.name) == nil || isBooting(d.name) {
		d.ev.onStatus("booting", nil)
	}
	r, err := bootShared(d.ctx, d.name)
	if d.isClosed() {
		return
	}
	if err != nil {
		d.ev.onStatus("error", str(grpcMessage(err)))
		return
	}
	ctl, err := androidConnect(root, r)
	if err != nil {
		if !d.isClosed() {
			d.ev.onStatus("error", str(grpcMessage(err)))
		}
		return
	}
	shell := newDeviceShell(root, r)
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.root, d.run, d.shell = root, r, shell
	d.mu.Unlock()
	msg, err := ctl.call(d.ctx, "getStatus", nil, callTimeout)
	if err == nil {
		var hw map[string]string
		if hw, err = statusConfig(msg); err == nil {
			// The panel the emulator really has, which the AVD's config may not say.
			w, h := jsonx.StringToNumber(hw["hw.lcd.width"]), jsonx.StringToNumber(hw["hw.lcd.height"])
			if w != 0 && h != 0 && !math.IsNaN(w) && !math.IsNaN(h) {
				a := *avd
				a.width, a.height = math.Min(w, h), math.Max(w, h)
				if den := jsonx.StringToNumber(hw["hw.lcd.density"]); den != 0 && !math.IsNaN(den) {
					a.density = den
				}
				avd = &a
			}
		}
	}
	if err != nil {
		if !d.isClosed() {
			d.ev.onStatus("error", str(grpcMessage(err)))
		}
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.ctl, d.avd = ctl, avd
	d.tablet = avd.width/avd.density*160 >= 600
	d.mu.Unlock()
	d.startStream()
}

func (d *androidDriver) startStream() {
	d.mu.Lock()
	if d.closed || d.ctl == nil {
		d.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(d.ctx)
	d.streamGen++
	gen, ctl := d.streamGen, d.ctl
	d.stopStream = cancel
	d.mu.Unlock()
	go func() {
		err := ctl.stream(ctx, "streamScreenshot", imageRequest(), d.onImage)
		cancel()
		d.mu.Lock()
		mine := d.streamGen == gen && !d.closed
		if mine {
			d.stopStream = nil
		}
		r := d.run
		d.mu.Unlock()
		if !mine {
			return
		}
		var ge *grpcError
		isGRPC := errors.As(err, &ge)
		if isGRPC && ge.code == 1 { // CANCELLED is ours
			return
		}
		if r != nil && !emulatorAlive(r.pid) {
			d.ev.onStatus("gone", nil)
			return
		}
		if isGRPC && (ge.code == 16 || ge.code == 7) {
			d.ev.onStatus("error", str(grpcMessage(err)))
			return
		}
		d.l.after(streamRetry, d.startStream)
	}()
}

// onImage is one frame off the stream (or a getScreenshot): the newest raw
// frame wins, JPEG-encoded off the stream's goroutine.
func (d *androidDriver) onImage(msg []byte) {
	img, err := decodeImage(msg)
	if err != nil {
		return
	}
	d.mu.Lock()
	if d.closed || d.avd == nil {
		d.mu.Unlock()
		return
	}
	if r := img.rotation; r != "" {
		// A half turn (landscape to the other landscape) passes through
		// portrait for a moment: that frame would flip the window and back.
		if d.turningTo != "" && r != d.rotation && r != d.turningTo {
			d.mu.Unlock()
			return
		}
		d.rotation = r
		if r == d.turningTo {
			d.turningTo = ""
		}
	}
	w, h := img.width, img.height
	if w == 0 || h == 0 || len(img.image) < w*h*4 {
		// The display is off or not up yet.
		wasLive := d.live
		d.mu.Unlock()
		if !wasLive {
			d.ev.onStatus("waiting", nil)
		}
		return
	}
	var vp []float64
	if d.shownW != w || d.shownH != h {
		d.shownW, d.shownH = w, h
		// The screen in dp, turned the way it is shown.
		a := d.avd
		pxW, pxH := a.width, a.height
		if w > h {
			pxW, pxH = a.height, a.width
		}
		vp = []float64{jsRound(pxW * 160 / a.density), jsRound(pxH * 160 / a.density), float64(w), float64(h)}
	}
	becameLive := !d.live
	d.live = true
	d.latest = &rawFrame{rgba: img.image, width: w, height: h}
	startEnc := !d.encoding
	d.encoding = true
	d.mu.Unlock()
	if vp != nil {
		d.ev.onViewport(vp[0], vp[1], vp[2], vp[3])
	}
	if becameLive {
		d.ev.onStatus("live", nil)
	}
	if startEnc {
		go d.encode()
	}
}

func (d *androidDriver) encode() {
	for {
		d.mu.Lock()
		if d.closed || d.latest == nil {
			d.encoding = false
			d.mu.Unlock()
			return
		}
		wait := time.Until(d.lastEncodeAt.Add(time.Second / maxFPS))
		d.mu.Unlock()
		if wait > 0 {
			time.Sleep(wait)
		}
		d.mu.Lock()
		raw := d.latest
		d.latest = nil
		if d.closed || raw == nil {
			d.encoding = false
			d.mu.Unlock()
			return
		}
		d.lastEncodeAt = time.Now()
		q := d.quality
		d.mu.Unlock()
		out, err := encodeJPEG(raw, q)
		if err != nil {
			d.mu.Lock()
			d.encoding = false
			d.mu.Unlock()
			d.ev.onError("Can't encode the emulator's screen: " + err.Error())
			return
		}
		d.mu.Lock()
		if d.closed {
			d.encoding = false
			d.mu.Unlock()
			return
		}
		d.lastJpeg = &jpegFrame{jpeg: out, width: raw.width, height: raw.height}
		d.mu.Unlock()
		d.ev.onFrame(out, raw.width, raw.height)
	}
}

func encodeJPEG(raw *rawFrame, quality float64) ([]byte, error) {
	img := &image.RGBA{Pix: raw.rgba[:raw.width*raw.height*4], Stride: raw.width * 4, Rect: image.Rect(0, 0, raw.width, raw.height)}
	var buf bytes.Buffer
	q := int(jsRound(quality * 100))
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: max(1, min(100, q))}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (d *androidDriver) fail(err error) {
	if !d.isClosed() {
		d.ev.onError(grpcMessage(err))
	}
}

// call queues one unary call after the ones before it.
func (d *androidDriver) call(method string, msg []byte) {
	d.mu.Lock()
	c := d.ctl
	d.mu.Unlock()
	if c == nil {
		return
	}
	d.q.push(func() {
		if _, err := c.call(d.ctx, method, msg, callTimeout); err != nil {
			d.fail(err)
		}
	})
}

// pointLocked is a fraction of the picture as the panel's own pixels,
// which is what touches are in whichever way the device is turned.
func (d *androidDriver) pointLocked(fx, fy float64) (int64, int64) {
	W, H := d.avd.width-1, d.avd.height-1
	var x, y float64
	switch d.rotation {
	case "LANDSCAPE":
		x, y = (1-fy)*W, fx*H
	case "REVERSE_LANDSCAPE":
		x, y = fy*W, (1-fx)*H
	case "REVERSE_PORTRAIT":
		x, y = (1-fx)*W, (1-fy)*H
	default:
		x, y = fx*W, fy*H
	}
	return int64(jsRound(x)), int64(jsRound(y))
}

func touchMsg(x, y, id, pressure int64) []byte {
	return pb{}.varint(1, x).varint(2, y).varint(3, id).varint(4, pressure).varint(7, 1) // NEVER_EXPIRE
}

func (d *androidDriver) touch(msg *jsonx.Object) {
	phase := phaseOf(msg.Val("phase"))
	pressure := int64(maxPressure)
	if phase == "up" {
		pressure = 0
	}
	d.mu.Lock()
	x, y := d.pointLocked(frac(msg.Val("x")), frac(msg.Val("y")))
	ev := pb{}.bytes(1, touchMsg(x, y, 0, pressure))
	pressed := 1
	if _, ok := msg.Val("x2").(float64); ok {
		x2, y2 := d.pointLocked(frac(msg.Val("x2")), frac(msg.Val("y2")))
		ev = ev.bytes(1, touchMsg(x2, y2, 1, pressure))
		pressed = 2
	} else if d.fingers > 1 {
		ev = ev.bytes(1, touchMsg(0, 0, 1, 0))
	}
	if phase == "up" || pressure == 0 {
		d.fingers = 0
	} else {
		d.fingers = pressed
	}
	d.mu.Unlock()
	d.call("sendTouch", ev)
}

// key is a USB key event: keydown 0, keyup 1, keypress 2.
func (d *androidDriver) key(usage float64, eventType int64) {
	d.call("sendKey", pb{}.varint(2, eventType).varint(3, int64(int32(usbPage|int64(usage)))))
}

const (
	keydown  = 0
	keyup    = 1
	keypress = 2
)

func (d *androidDriver) keyWithMods(usage float64, phase string, mods []any) {
	if phase == "up" {
		d.key(usage, keyup)
		for _, m := range mods {
			d.key(m.(float64), keyup)
		}
		return
	}
	for _, m := range mods {
		d.key(m.(float64), keydown)
	}
	if phase == "down" {
		d.key(usage, keydown)
		return
	}
	d.key(usage, keypress)
	for i := len(mods) - 1; i >= 0; i-- {
		d.key(mods[i].(float64), keyup)
	}
}

// shellKey: without a hardware keyboard, a key and its modifiers through
// the shell, on the press only.
func (d *androidDriver) shellKey(usage float64, phase string, mods []any, api float64, shell *deviceShell) {
	if phase == "up" || phase == "move" || shell == nil {
		return
	}
	code, ok := androidKeycode(usage)
	if !ok {
		return
	}
	var codes []string
	for _, m := range mods {
		if c, ok := androidKeycode(m.(float64)); ok {
			codes = append(codes, formatNum(c))
		}
	}
	// keycombination is Android 13's; before it a modifier is dropped.
	if len(codes) > 0 && api >= 33 {
		shell.run("input keycombination " + strings.Join(append(codes, formatNum(code)), " "))
	} else {
		shell.run("input keyevent " + formatNum(code))
	}
}

// pasteText: text goes in as a paste, as on iOS, so the emulator's input
// method can't rewrite it.
func (d *androidDriver) pasteText(text string) {
	d.mu.Lock()
	c, shell := d.ctl, d.shell
	d.mu.Unlock()
	if c == nil {
		return
	}
	if _, err := c.call(d.ctx, "setClipboard", pb{}.str(1, text), callTimeout); err != nil {
		d.fail(err)
		return
	}
	if shell != nil {
		shell.run("input keyevent " + strconv.Itoa(keycodePaste))
	}
}

func (d *androidDriver) rotate(dir string) {
	turn := androidTurnLeft
	if dir == "right" {
		turn = androidTurnRight
	}
	d.mu.Lock()
	from := d.rotation
	if d.turningTo != "" {
		from = d.turningTo
	}
	next := turn[from]
	// A phone's UI never turns upside down, so neither does the device here (as iPhone's doesn't).
	if next == "REVERSE_PORTRAIT" && !d.tablet {
		next = turn[next]
	}
	if next == d.rotation {
		d.turningTo = ""
	} else {
		d.turningTo = next
	}
	target := d.turningTo
	d.mu.Unlock()
	var data []byte
	for _, f := range []float32{0, 0, rotationZ[next]} {
		data = binary.LittleEndian.AppendUint32(data, math.Float32bits(f))
	}
	d.call("setPhysicalModel", pb{}.varint(1, 1).bytes(3, pb{}.bytes(1, data))) // ROTATION
	if target != "" {
		go d.catchUpTurn(target)
	}
}

// catchUpTurn asks for the picture until it shows the turn: the stream
// sends a frame only when the picture changes, and a screen that doesn't
// turn (the home screen) doesn't change when the device does.
func (d *androidDriver) catchUpTurn(target string) {
	d.mu.Lock()
	d.turnPoll++
	mine := d.turnPoll
	d.mu.Unlock()
	start := time.Now()
	d.q.wait()
	still := func() (*controller, bool) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.ctl, !d.closed && d.ctl != nil && mine == d.turnPoll && d.rotation != target
	}
	for {
		if _, ok := still(); !ok || time.Since(start) >= turnPollFor {
			break
		}
		time.Sleep(turnPollEvery)
		c, ok := still()
		if !ok {
			return
		}
		msg, err := c.call(d.ctx, "getScreenshot", imageRequest(), 2*time.Second)
		if err != nil {
			break
		}
		d.onImage(msg)
	}
	// Never got there (the emulator didn't turn): frames count again whatever they show.
	d.mu.Lock()
	if mine == d.turnPoll && d.turningTo == target {
		d.turningTo = ""
	}
	d.mu.Unlock()
}

func (d *androidDriver) setQuality(quality float64) {
	d.mu.Lock()
	d.quality = quality
	d.mu.Unlock()
}

func (d *androidDriver) requestFrame() {
	d.mu.Lock()
	f := d.lastJpeg
	d.mu.Unlock()
	if f != nil {
		d.ev.onFrame(f.jpeg, f.width, f.height)
	}
}

func (d *androidDriver) input(msg *jsonx.Object) {
	d.mu.Lock()
	ready := d.ctl != nil && d.avd != nil
	var keyboard bool
	var api float64
	if d.avd != nil {
		keyboard, api = d.avd.keyboard, d.avd.api
	}
	shell, root, r := d.shell, d.root, d.run
	d.mu.Unlock()
	if !ready {
		return
	}
	switch msg.Val("type") {
	case "touch":
		d.touch(msg)
	case "button":
		name := "home"
		if v := msg.Val("name"); jsonx.Truthy(v) {
			name = jsonx.ToString(v)
		}
		// A press goes in whole; the clients send no held buttons.
		if code, ok := buttonKeycodes[name]; ok && phaseOf(msg.Val("phase")) != "up" && shell != nil {
			shell.run("input keyevent " + strconv.Itoa(code))
		}
	case "key":
		usage := num(msg.Val("usage"))
		if usage <= 0 || usage > 0xffff {
			return
		}
		if keyboard {
			d.keyWithMods(usage, phaseOf(msg.Val("phase")), modsOf(msg.Val("mods")))
		} else {
			d.shellKey(usage, phaseOf(msg.Val("phase")), modsOf(msg.Val("mods")), api, shell)
		}
	case "text":
		text, ok := msg.Val("text").(string)
		if !ok || text == "" || len(utf16.Encode([]rune(text))) > textMaxChars {
			return
		}
		go d.pasteText(text)
	case "appearance":
		v, _ := msg.Val("value").(string)
		if (v == "light" || v == "dark") && root != "" && r != nil {
			night := "no"
			if v == "dark" {
				night = "yes"
			}
			go func() {
				if _, err := runAdb(adbPath(root), append(serialArgs(r), "shell", "cmd", "uimode", "night", night)...); err != nil {
					d.fail(err)
				}
			}()
		}
	case "rotate":
		if dir, ok := msg.Val("dir").(string); ok && (dir == "left" || dir == "right") {
			d.rotate(dir)
		}
	default:
		// shake, siri: nothing on Android
	}
}

func (d *androidDriver) close() {
	d.mu.Lock()
	d.closed = true
	stop, shell := d.stopStream, d.shell
	d.stopStream, d.ctl, d.shell = nil, nil, nil
	d.mu.Unlock()
	if stop != nil {
		stop()
	}
	d.cancel()
	if shell != nil {
		shell.close()
	}
}
