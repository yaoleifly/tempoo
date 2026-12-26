package linuxscreen

// x11grab.go is electron/x11-grab.ts: a small X11 client that grabs the
// screen, what the server does on an X11 desktop when no Alma app runs
// there to grab it (X: @shenggxhz ran alma-server on its own under GNOME
// on Xorg, and the phone could only say to open the app).
//
// No cgo and no tool to install: the X socket for $DISPLAY,
// MIT-MAGIC-COOKIE-1 from $XAUTHORITY (or ~/.Xauthority), the root
// window's pixels through GetImage (ZPixmap) in strips, and the monitors
// through RandR 1.5 where the server has it. The picture is scaled down
// and made a JPEG.

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// XDisplayName is a parsed $DISPLAY. Host is empty (or "unix") for the
// local socket.
type XDisplayName struct {
	Host    string
	Display int
	Screen  int
}

var xDisplayRe = lazyre.New(`^([^:]*):(\d+)(?:\.(\d+))?$`)

// ParseXDisplay reads ":0", ":1.0", "unix:10", "localhost:10.0"; false for
// anything else.
func ParseXDisplay(name string) (XDisplayName, bool) {
	m := xDisplayRe.FindStringSubmatch(strings.TrimSpace(name))
	if m == nil {
		return XDisplayName{}, false
	}
	d := XDisplayName{Host: m[1]}
	var err error
	if d.Display, err = strconv.Atoi(m[2]); err != nil {
		return XDisplayName{}, false
	}
	if m[3] != "" {
		if d.Screen, err = strconv.Atoi(m[3]); err != nil {
			return XDisplayName{}, false
		}
	}
	return d, true
}

// XauthEntry is one entry of an Xauthority file.
type XauthEntry struct {
	Family  uint16
	Address []byte
	Number  string
	Name    string
	Data    []byte
}

const (
	xauthFamilyInternet = 0
	xauthFamilyLocal    = 256
	xauthFamilyWild     = 65535
	mitCookie           = "MIT-MAGIC-COOKIE-1"
)

// ParseXauthority reads the entries of an Xauthority file (big-endian,
// length-prefixed fields); a torn last entry is left out.
func ParseXauthority(buf []byte) []XauthEntry {
	var out []XauthEntry
	at := 0
	field := func() ([]byte, bool) {
		if at+2 > len(buf) {
			return nil, false
		}
		n := int(binary.BigEndian.Uint16(buf[at:]))
		if at+2+n > len(buf) {
			return nil, false
		}
		b := buf[at+2 : at+2+n]
		at += 2 + n
		return b, true
	}
	for at+2 <= len(buf) {
		family := binary.BigEndian.Uint16(buf[at:])
		at += 2
		address, ok1 := field()
		number, ok2 := field()
		name, ok3 := field()
		data, ok4 := field()
		if !ok1 || !ok2 || !ok3 || !ok4 {
			break
		}
		out = append(out, XauthEntry{Family: family, Address: address, Number: string(number), Name: string(name), Data: data})
	}
	return out
}

// PickXauthCookie is the cookie for this display, as libXau would pick
// it; nil when there is none.
func PickXauthCookie(entries []XauthEntry, d XDisplayName, hostname string) []byte {
	local := d.Host == "" || d.Host == "unix"
	rank := func(e XauthEntry) int {
		addr := string(e.Address)
		if e.Family == xauthFamilyWild {
			return 2
		}
		if local || d.Host == "localhost" {
			if e.Family == xauthFamilyLocal && addr == hostname {
				return 3
			}
		} else if e.Family == xauthFamilyLocal && addr == d.Host {
			return 3
		}
		if !local && e.Family == xauthFamilyInternet && len(e.Address) == 4 &&
			fmt.Sprintf("%d.%d.%d.%d", e.Address[0], e.Address[1], e.Address[2], e.Address[3]) == d.Host {
			return 3
		}
		// A hostname that changed since the login still names this computer's display.
		if e.Family == xauthFamilyLocal {
			return 1
		}
		return 0
	}
	type ranked struct {
		e XauthEntry
		r int
	}
	var fits []ranked
	want := strconv.Itoa(d.Display)
	for _, e := range entries {
		if e.Name == mitCookie && (e.Number == want || e.Number == "") {
			fits = append(fits, ranked{e, rank(e)})
		}
	}
	sort.SliceStable(fits, func(i, j int) bool { return fits[i].r > fits[j].r })
	if len(fits) == 0 || fits[0].r <= 0 {
		return nil
	}
	return fits[0].e.Data
}

func xpad4(n int) int { return (4 - n%4) % 4 }

// xSetupRequest is the connection setup request (little-endian), with a
// cookie when there is one.
func xSetupRequest(cookie []byte) []byte {
	var name []byte
	if cookie != nil {
		name = []byte(mitCookie)
	}
	b := make([]byte, 12+len(name)+xpad4(len(name))+len(cookie)+xpad4(len(cookie)))
	b[0] = 0x6c // 'l': little-endian
	binary.LittleEndian.PutUint16(b[2:], 11)
	binary.LittleEndian.PutUint16(b[6:], uint16(len(name)))
	binary.LittleEndian.PutUint16(b[8:], uint16(len(cookie)))
	copy(b[12:], name)
	copy(b[12+len(name)+xpad4(len(name)):], cookie)
	return b
}

// XVisual is a visual's colour masks.
type XVisual struct {
	ID                           uint32
	RedMask, GreenMask, BlueMask uint32
}

// XScreen is one screen of the setup.
type XScreen struct {
	Root          uint32
	Width, Height int
	RootDepth     int
	RootVisual    *XVisual
}

// XPixmapFormat is how ZPixmap lays out a depth: bits per pixel and
// scanline padding in bits.
type XPixmapFormat struct{ BPP, Pad int }

// XSetup is the server's answer to the setup request.
type XSetup struct {
	// Vendor and Release name who made the server ("The X.Org Foundation", 12101011).
	Vendor           string
	Release          uint32
	ImageByteOrderBE bool
	Formats          map[int]XPixmapFormat
	Screens          []XScreen
	MaxRequestLength int
}

var errShortSetup = errors.New("the X server sent a short setup reply")

// ParseSetupReply reads the setup reply; the server's reason when it
// refused.
func ParseSetupReply(b []byte) (*XSetup, error) {
	if len(b) < 8 {
		return nil, errShortSetup
	}
	if status := b[0]; status != 1 {
		var reason string
		if status == 0 {
			reason = string(b[8:min(len(b), 8+int(b[1]))])
		} else {
			reason = strings.TrimRight(string(b[8:]), "\x00")
		}
		reason = strings.TrimSpace(reason)
		if reason == "" {
			if status == 2 {
				reason = "the X server asks for more authentication"
			} else {
				reason = "the X server refused the connection"
			}
		}
		return nil, errors.New(reason)
	}
	if len(b) < 40 {
		return nil, errShortSetup
	}
	le := binary.LittleEndian
	s := &XSetup{
		Release:          le.Uint32(b[8:]),
		MaxRequestLength: int(le.Uint16(b[26:])),
		ImageByteOrderBE: b[30] != 0,
		Formats:          map[int]XPixmapFormat{},
	}
	vendorLen := int(le.Uint16(b[24:]))
	nScreens, nFormats := int(b[28]), int(b[29])
	if 40+vendorLen > len(b) {
		return nil, errShortSetup
	}
	s.Vendor = strings.TrimRight(string(b[40:40+vendorLen]), "\x00")
	at := 40 + vendorLen + xpad4(vendorLen)
	for range nFormats {
		if at+8 > len(b) {
			return nil, errShortSetup
		}
		s.Formats[int(b[at])] = XPixmapFormat{BPP: int(b[at+1]), Pad: int(b[at+2])}
		at += 8
	}
	for range nScreens {
		if at+40 > len(b) {
			return nil, errShortSetup
		}
		sc := XScreen{
			Root:      le.Uint32(b[at:]),
			Width:     int(le.Uint16(b[at+20:])),
			Height:    int(le.Uint16(b[at+22:])),
			RootDepth: int(b[at+38]),
		}
		rootVisual := le.Uint32(b[at+32:])
		nDepths := int(b[at+39])
		at += 40
		for range nDepths {
			if at+8 > len(b) {
				return nil, errShortSetup
			}
			nVisuals := int(le.Uint16(b[at+2:]))
			at += 8
			for range nVisuals {
				if at+24 > len(b) {
					return nil, errShortSetup
				}
				if le.Uint32(b[at:]) == rootVisual {
					sc.RootVisual = &XVisual{ID: rootVisual, RedMask: le.Uint32(b[at+8:]), GreenMask: le.Uint32(b[at+12:]), BlueMask: le.Uint32(b[at+16:])}
				}
				at += 24
			}
		}
		s.Screens = append(s.Screens, sc)
	}
	return s, nil
}

// xGetImageRequest is GetImage (opcode 73) of a rectangle of drawable,
// ZPixmap, all planes.
func xGetImageRequest(drawable uint32, x, y, width, height int) []byte {
	b := make([]byte, 20)
	b[0] = 73
	b[1] = 2 // ZPixmap
	le := binary.LittleEndian
	le.PutUint16(b[2:], 5)
	le.PutUint32(b[4:], drawable)
	le.PutUint16(b[8:], uint16(int16(x)))
	le.PutUint16(b[10:], uint16(int16(y)))
	le.PutUint16(b[12:], uint16(width))
	le.PutUint16(b[14:], uint16(height))
	le.PutUint32(b[16:], 0xffffffff)
	return b
}

// xGetGeometryRequest (opcode 14): the root's size as it is now (RandR
// resizes it).
func xGetGeometryRequest(drawable uint32) []byte {
	b := make([]byte, 8)
	b[0] = 14
	binary.LittleEndian.PutUint16(b[2:], 2)
	binary.LittleEndian.PutUint32(b[4:], drawable)
	return b
}

func xQueryExtensionRequest(name string) []byte {
	b := make([]byte, 8+len(name)+xpad4(len(name)))
	b[0] = 98
	binary.LittleEndian.PutUint16(b[2:], uint16(len(b)/4))
	binary.LittleEndian.PutUint16(b[4:], uint16(len(name)))
	copy(b[8:], name)
	return b
}

func xGetAtomNameRequest(atom uint32) []byte {
	b := make([]byte, 8)
	b[0] = 17
	binary.LittleEndian.PutUint16(b[2:], 2)
	binary.LittleEndian.PutUint32(b[4:], atom)
	return b
}

func xRRQueryVersionRequest(major byte) []byte {
	b := make([]byte, 12)
	b[0] = major
	binary.LittleEndian.PutUint16(b[2:], 3)
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint32(b[8:], 5)
	return b
}

func xRRGetMonitorsRequest(major byte, root uint32) []byte {
	b := make([]byte, 12)
	b[0] = major
	b[1] = 42
	binary.LittleEndian.PutUint16(b[2:], 3)
	binary.LittleEndian.PutUint32(b[4:], root)
	b[8] = 1 // active monitors only
	return b
}

// rrMonitor is a monitor of RRGetMonitors' reply, its name still an atom.
type rrMonitor struct {
	XMonitor
	Atom uint32
}

func parseRRMonitors(b []byte) []rrMonitor {
	if len(b) < 32 {
		return nil
	}
	le := binary.LittleEndian
	n := int(le.Uint32(b[12:]))
	var out []rrMonitor
	at := 32
	for i := 0; i < n && at+24 <= len(b); i++ {
		nOutputs := int(le.Uint16(b[at+6:]))
		out = append(out, rrMonitor{Atom: le.Uint32(b[at:]), XMonitor: XMonitor{
			Primary: b[at+4] != 0,
			X:       float64(int16(le.Uint16(b[at+8:]))),
			Y:       float64(int16(le.Uint16(b[at+10:]))),
			Width:   float64(le.Uint16(b[at+12:])),
			Height:  float64(le.Uint16(b[at+14:])),
		}})
		at += 24 + 4*nOutputs
	}
	return out
}

// maskShape is a channel mask's bit position and width (0xff0000: 16, 8).
func maskShape(mask uint32) (shift, bits uint) {
	if mask == 0 {
		return 0, 0
	}
	for (mask>>shift)&1 == 0 {
		shift++
	}
	for shift+bits < 32 && (mask>>(shift+bits))&1 == 1 {
		bits++
	}
	return shift, bits
}

// ZPixmapFormat is what ZpixmapToRgba needs to read pixels.
type ZPixmapFormat struct {
	BPP, Pad                     int
	BigEndian                    bool
	RedMask, GreenMask, BlueMask uint32
}

func (f ZPixmapFormat) stride(width int) int {
	pad := max(f.Pad, 8)
	return (width*f.BPP + pad - 1) / pad * (pad / 8)
}

// ZpixmapToRgba writes ZPixmap rows as tightly packed RGBA into out from
// row y0. 32-bit pixels with the usual 0xRRGGBB masks take the quick path.
func ZpixmapToRgba(src []byte, width, rows int, f ZPixmapFormat, out []byte, y0 int) error {
	stride := f.stride(width)
	if len(src) < stride*rows || len(out) < (y0+rows)*width*4 {
		return errors.New("short ZPixmap data")
	}
	if f.BPP == 32 && f.RedMask == 0xff0000 && f.GreenMask == 0xff00 && f.BlueMask == 0xff {
		r, g, bl := 2, 1, 0
		if f.BigEndian {
			r, g, bl = 1, 2, 3
		}
		for y := range rows {
			s, o := y*stride, (y0+y)*width*4
			for range width {
				out[o], out[o+1], out[o+2], out[o+3] = src[s+r], src[s+g], src[s+bl], 255
				s += 4
				o += 4
			}
		}
		return nil
	}
	if f.BPP != 32 && f.BPP != 24 && f.BPP != 16 {
		return fmt.Errorf("can't read %d-bit pixels", f.BPP)
	}
	n := f.BPP / 8
	type chanShape struct {
		shift, bits uint
		maxv        float64
	}
	var chans [3]chanShape
	for i, m := range []uint32{f.RedMask, f.GreenMask, f.BlueMask} {
		shift, bits := maskShape(m)
		chans[i] = chanShape{shift, bits, 1}
		if bits > 0 {
			chans[i].maxv = float64(uint64(1)<<bits - 1)
		}
	}
	for y := range rows {
		s, o := y*stride, (y0+y)*width*4
		for range width {
			var p uint64
			for k := range n {
				i := k
				if f.BigEndian {
					i = n - 1 - k
				}
				p |= uint64(src[s+i]) << (8 * k)
			}
			for c, ch := range chans {
				if ch.bits == 0 {
					out[o+c] = 0
					continue
				}
				v := (p >> ch.shift) & (uint64(1)<<ch.bits - 1)
				out[o+c] = byte(jsRound(float64(v) * 255 / ch.maxv))
			}
			out[o+3] = 255
			s += n
			o += 4
		}
	}
	return nil
}

// DownscaleRgba scales RGBA down to w×h by averaging the source pixels
// each one covers.
func DownscaleRgba(src []byte, sw, sh, w, h int) []byte {
	if w == sw && h == sh {
		return src
	}
	out := make([]byte, w*h*4)
	xs := make([]int, w+1)
	for x := 0; x <= w; x++ {
		xs[x] = min(sw, x*sw/w)
	}
	acc := make([]float64, w*3)
	cnt := make([]float64, w)
	for y := range h {
		y0 := y * sh / h
		y1 := max(y0+1, min(sh, (y+1)*sh/h))
		clear(acc)
		clear(cnt)
		for sy := y0; sy < y1; sy++ {
			row := sy * sw * 4
			for x := range w {
				a := xs[x]
				b := max(a+1, xs[x+1])
				var r, g, bl float64
				for sx, i := a, row+a*4; sx < b; sx, i = sx+1, i+4 {
					r += float64(src[i])
					g += float64(src[i+1])
					bl += float64(src[i+2])
				}
				acc[x*3] += r
				acc[x*3+1] += g
				acc[x*3+2] += bl
				cnt[x] += float64(b - a)
			}
		}
		for x, o := 0, y*w*4; x < w; x, o = x+1, o+4 {
			out[o] = byte(jsRound(acc[x*3] / cnt[x]))
			out[o+1] = byte(jsRound(acc[x*3+1] / cnt[x]))
			out[o+2] = byte(jsRound(acc[x*3+2] / cnt[x]))
			out[o+3] = 255
		}
	}
	return out
}

// xBlackLevel is the brightest a channel may be in a picture taken as black.
const xBlackLevel = 16

// RgbaIsBlack is whether RGBA pixels are all black, not one of them lit:
// what X hands out for a desktop it doesn't hold itself (Xwayland's root
// under a Wayland compositor, a GPU compositor's output that never
// reaches the root). A real desktop, even a dark one, has text and icons
// somewhere.
func RgbaIsBlack(rgba []byte) bool {
	for i := 0; i+3 <= len(rgba); i += 4 {
		if rgba[i] > xBlackLevel || rgba[i+1] > xBlackLevel || rgba[i+2] > xBlackLevel {
			return false
		}
	}
	return true
}

const (
	// xStripBytes is about how many bytes of pixels one GetImage asks for,
	// so no one reply is huge.
	xStripBytes      = 4 * 1024 * 1024
	xConnectTimeout  = 5 * time.Second
	xReplyTimeout    = 10 * time.Second
	xErrConnectSlow  = "the X server did not answer the connection in time"
	xErrReplySlow    = "the X server did not answer in time"
	xErrServerClosed = "the X server closed the connection"
)

var xErrorNames = map[byte]string{
	2: "BadValue", 3: "BadWindow", 8: "BadMatch", 9: "BadDrawable",
	11: "BadAlloc", 16: "BadLength", 17: "BadImplementation",
}

// X11Options says which server to open and how. Tests pass Dial,
// Xauthority (or Getenv and Home) and Hostname, so none reaches a real X
// server or reads the real ~/.Xauthority.
type X11Options struct {
	// Display is $DISPLAY when empty.
	Display string
	// Xauthority is the cookie file; $XAUTHORITY or ~/.Xauthority when empty.
	Xauthority string
	Hostname   string
	Getenv     func(string) string
	Home       string
	// Dial opens the stream to the server; by default the X socket for
	// the display.
	Dial func(XDisplayName) (net.Conn, error)
	// ReplyTimeout is how long the server may take to answer (10s).
	ReplyTimeout time.Duration
}

// dialX is the X server's socket: /tmp/.X11-unix/X<n> (or its abstract
// twin), TCP 6000+n for host:n.
func dialX(d XDisplayName) (net.Conn, error) {
	if d.Host != "" && d.Host != "unix" {
		return net.DialTimeout("tcp", net.JoinHostPort(d.Host, strconv.Itoa(6000+d.Display)), xConnectTimeout)
	}
	file := "/tmp/.X11-unix/X" + strconv.Itoa(d.Display)
	c, err := net.DialTimeout("unix", file, xConnectTimeout)
	if err == nil || runtime.GOOS != "linux" {
		return c, err
	}
	// A sandbox without /tmp/.X11-unix still reaches the abstract socket.
	if c, aerr := net.DialTimeout("unix", "@"+file, xConnectTimeout); aerr == nil {
		return c, nil
	}
	return nil, err
}

func readXCookie(d XDisplayName, o X11Options) []byte {
	file := o.Xauthority
	if file == "" {
		getenv := o.Getenv
		if getenv == nil {
			getenv = os.Getenv
		}
		file = getenv("XAUTHORITY")
		if file == "" {
			home := o.Home
			if home == "" {
				home, _ = os.UserHomeDir()
			}
			file = filepath.Join(home, ".Xauthority")
		}
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		// No file: the server may let this user in without one (xhost +SI:localuser).
		return nil
	}
	host := o.Hostname
	if host == "" {
		host, _ = os.Hostname()
	}
	return PickXauthCookie(ParseXauthority(raw), d, host)
}

// X11Grabber answers grabs of an X server's root window.
type X11Grabber struct {
	conn    net.Conn
	d       XDisplayName
	timeout time.Duration
	setup   *XSetup

	wmu sync.Mutex // writes and the sequence number

	mu       sync.Mutex
	screen   XScreen
	xwayland bool
	closed   bool
	failure  error
	seq      uint16
	pending  map[uint16]chan xReply
	randr    *byte
	randrSet bool
}

type xReply struct {
	b   []byte
	err error
}

// OpenX11Grabber connects to $DISPLAY (or o.Display).
func OpenX11Grabber(o X11Options) (*X11Grabber, error) {
	name := o.Display
	if name == "" {
		getenv := o.Getenv
		if getenv == nil {
			getenv = os.Getenv
		}
		name = getenv("DISPLAY")
	}
	d, ok := ParseXDisplay(name)
	if !ok {
		return nil, fmt.Errorf("can't read the display name %s", strconv.Quote(name))
	}
	dial := o.Dial
	if dial == nil {
		dial = dialX
	}
	conn, err := dial(d)
	if err != nil {
		return nil, err
	}
	x := &X11Grabber{conn: conn, d: d, timeout: o.ReplyTimeout, pending: map[uint16]chan xReply{}}
	if x.timeout <= 0 {
		x.timeout = xReplyTimeout
	}
	if err := x.ready(readXCookie(d, o)); err != nil {
		conn.Close()
		x.fail(err)
		return nil, err
	}
	return x, nil
}

func (x *X11Grabber) ready(cookie []byte) error {
	// A server that takes the connection and never answers it would
	// otherwise hold the screen's opening (and the phone) for good.
	x.conn.SetDeadline(time.Now().Add(x.timeout))
	reply, err := x.readSetup(cookie)
	x.conn.SetDeadline(time.Time{})
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return errors.New(xErrConnectSlow)
		}
		return err
	}
	setup, err := ParseSetupReply(reply)
	if err != nil {
		return err
	}
	if len(setup.Screens) == 0 {
		return errors.New("the X server has no screens")
	}
	screen := setup.Screens[0]
	if x.d.Screen < len(setup.Screens) {
		screen = setup.Screens[x.d.Screen]
	}
	if screen.RootVisual == nil {
		return errors.New("the X server didn't describe its root visual")
	}
	x.setup = setup
	x.screen = screen
	go x.readLoop()
	// Xwayland's root under GNOME/KDE on Wayland is black but for X windows.
	if r, err := x.request(xQueryExtensionRequest("XWAYLAND")); err == nil && len(r) > 8 && r[8] != 0 {
		x.mu.Lock()
		x.xwayland = true
		x.mu.Unlock()
	}
	return nil
}

func (x *X11Grabber) readSetup(cookie []byte) ([]byte, error) {
	if _, err := x.conn.Write(xSetupRequest(cookie)); err != nil {
		return nil, err
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(x.conn, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, errors.New(xErrServerClosed)
		}
		return nil, err
	}
	body := make([]byte, int(binary.LittleEndian.Uint16(head[6:]))*4)
	if _, err := io.ReadFull(x.conn, body); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, errors.New(xErrServerClosed)
		}
		return nil, err
	}
	return append(head, body...), nil
}

func (x *X11Grabber) readLoop() {
	head := make([]byte, 32)
	for {
		if _, err := io.ReadFull(x.conn, head); err != nil {
			x.fail(errors.New(xErrServerClosed))
			return
		}
		kind := head[0] & 0x7f
		packet := append([]byte(nil), head...)
		if kind == 1 || kind == 35 {
			extra := make([]byte, int(binary.LittleEndian.Uint32(head[4:]))*4)
			if _, err := io.ReadFull(x.conn, extra); err != nil {
				x.fail(errors.New(xErrServerClosed))
				return
			}
			packet = append(packet, extra...)
		}
		seq := binary.LittleEndian.Uint16(packet[2:])
		if kind != 0 && kind != 1 {
			continue // events: none asked for
		}
		x.mu.Lock()
		ch := x.pending[seq]
		delete(x.pending, seq)
		x.mu.Unlock()
		if ch == nil {
			continue
		}
		if kind == 0 {
			code := packet[1]
			name := xErrorNames[code]
			if name == "" {
				name = strconv.Itoa(int(code))
			}
			ch <- xReply{err: fmt.Errorf("X error %s (request %d)", name, packet[10])}
		} else {
			ch <- xReply{b: packet}
		}
	}
}

func (x *X11Grabber) fail(e error) {
	x.mu.Lock()
	if x.failure == nil {
		x.failure = e
	}
	x.closed = true
	failure := x.failure
	pending := x.pending
	x.pending = map[uint16]chan xReply{}
	x.mu.Unlock()
	x.conn.Close()
	for _, ch := range pending {
		ch <- xReply{err: failure}
	}
}

// send writes a request and gives the channel its reply comes on.
func (x *X11Grabber) send(req []byte) (chan xReply, error) {
	x.wmu.Lock()
	defer x.wmu.Unlock()
	x.mu.Lock()
	if x.closed {
		err := x.failure
		x.mu.Unlock()
		if err == nil {
			err = errors.New("closed")
		}
		return nil, err
	}
	x.seq++
	ch := make(chan xReply, 1)
	x.pending[x.seq] = ch
	x.mu.Unlock()
	if _, err := x.conn.Write(req); err != nil {
		x.fail(errors.New(xErrServerClosed))
	}
	return ch, nil
}

func (x *X11Grabber) wait(ch chan xReply) ([]byte, error) {
	t := time.NewTimer(x.timeout)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-t.C:
		x.fail(errors.New(xErrReplySlow))
		r := <-ch
		return r.b, r.err
	}
}

func (x *X11Grabber) request(req []byte) ([]byte, error) {
	ch, err := x.send(req)
	if err != nil {
		return nil, err
	}
	return x.wait(ch)
}

// Width is the root's width, as last seen.
func (x *X11Grabber) Width() int { x.mu.Lock(); defer x.mu.Unlock(); return x.screen.Width }

// Height is the root's height, as last seen.
func (x *X11Grabber) Height() int { x.mu.Lock(); defer x.mu.Unlock(); return x.screen.Height }

// Closed is whether the connection is gone.
func (x *X11Grabber) Closed() bool { x.mu.Lock(); defer x.mu.Unlock(); return x.closed }

// Xwayland is whether the server is Xwayland: its root shows only X
// windows, black around them.
func (x *X11Grabber) Xwayland() bool { x.mu.Lock(); defer x.mu.Unlock(); return x.xwayland }

// Close hangs up.
func (x *X11Grabber) Close() { x.fail(errors.New("closed")) }

// Describe is the server and its pixels, for the log ("The X.Org
// Foundation 12101011, 1920x1080, depth 24, 32 bpp LE, masks …").
func (x *X11Grabber) Describe() string {
	x.mu.Lock()
	s, xwl := x.screen, x.xwayland
	x.mu.Unlock()
	vendor := x.setup.Vendor
	if vendor == "" {
		vendor = "unknown vendor"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d", vendor, x.setup.Release)
	if xwl {
		b.WriteString(" (Xwayland)")
	}
	fmt.Fprintf(&b, ", %dx%d, depth %d", s.Width, s.Height, s.RootDepth)
	if f, ok := x.setup.Formats[s.RootDepth]; ok {
		order := "LE"
		if x.setup.ImageByteOrderBE {
			order = "BE"
		}
		fmt.Fprintf(&b, ", %d bpp %s", f.BPP, order)
	}
	v := s.RootVisual
	fmt.Fprintf(&b, ", masks %x/%x/%x", v.RedMask, v.GreenMask, v.BlueMask)
	return b.String()
}

// randrOpcode is RandR's major opcode where the server has 1.5 or later.
func (x *X11Grabber) randrOpcode() (byte, bool) {
	x.mu.Lock()
	if x.randrSet {
		r := x.randr
		x.mu.Unlock()
		return derefOr0(r), r != nil
	}
	x.mu.Unlock()
	var found *byte
	if ext, err := x.request(xQueryExtensionRequest("RANDR")); err == nil && len(ext) > 9 && ext[8] != 0 {
		major := ext[9]
		if v, err := x.request(xRRQueryVersionRequest(major)); err == nil && len(v) >= 16 {
			maj, mnr := binary.LittleEndian.Uint32(v[8:]), binary.LittleEndian.Uint32(v[12:])
			if maj > 1 || (maj == 1 && mnr >= 5) {
				found = &major
			}
		}
	}
	x.mu.Lock()
	x.randr, x.randrSet = found, true
	x.mu.Unlock()
	return derefOr0(found), found != nil
}

func derefOr0(b *byte) byte {
	if b == nil {
		return 0
	}
	return *b
}

// Monitors are the active monitors (RandR 1.5); none where the server
// can't say.
func (x *X11Grabber) Monitors() ([]XMonitor, error) {
	major, ok := x.randrOpcode()
	if !ok {
		return []XMonitor{}, nil
	}
	x.mu.Lock()
	root := x.screen.Root
	x.mu.Unlock()
	r, err := x.request(xRRGetMonitorsRequest(major, root))
	if err != nil {
		return nil, err
	}
	list := parseRRMonitors(r)
	out := make([]XMonitor, len(list))
	for i, m := range list {
		out[i] = m.XMonitor
		out[i].Name = "Display " + strconv.Itoa(i+1)
		if m.Atom == 0 {
			continue
		}
		if a, err := x.request(xGetAtomNameRequest(m.Atom)); err == nil && len(a) >= 32 {
			n := int(binary.LittleEndian.Uint16(a[8:]))
			out[i].Name = string(a[32:min(len(a), 32+n)])
		}
	}
	return out, nil
}

// refreshSize takes the root's size now. The setup's is the size at
// connecting: a monitor plugged in or out, a resolution or a VM window
// changed since makes it bigger or smaller, and a GetImage past the real
// edge is BadMatch on every frame after (a picture that never comes).
func (x *X11Grabber) refreshSize() error {
	x.mu.Lock()
	root := x.screen.Root
	x.mu.Unlock()
	r, err := x.request(xGetGeometryRequest(root))
	if err != nil {
		if x.Closed() {
			return err
		}
		return nil // keep the size it had
	}
	if len(r) < 20 {
		return nil
	}
	w, h := int(binary.LittleEndian.Uint16(r[16:])), int(binary.LittleEndian.Uint16(r[18:]))
	if w > 0 && h > 0 {
		x.mu.Lock()
		x.screen.Width, x.screen.Height = w, h
		x.mu.Unlock()
	}
	return nil
}

// XImage is a grab: RGBA, Width×Height.
type XImage struct {
	Width, Height int
	RGBA          []byte
}

// Grab is a rectangle of the root window (all of it when rect is nil),
// full size, as RGBA.
func (x *X11Grabber) Grab(rect *Rect) (XImage, error) {
	if err := x.refreshSize(); err != nil {
		return XImage{}, err
	}
	x.mu.Lock()
	s := x.screen
	x.mu.Unlock()
	r := Rect{Width: float64(s.Width), Height: float64(s.Height)}
	if rect != nil {
		r = *rect
	}
	// Clamped to the root: GetImage outside it is BadMatch.
	px := max(0, min(s.Width-1, int(jsRound(r.X))))
	py := max(0, min(s.Height-1, int(jsRound(r.Y))))
	width := max(1, min(s.Width-px, int(jsRound(r.Width))))
	height := max(1, min(s.Height-py, int(jsRound(r.Height))))
	f, ok := x.setup.Formats[s.RootDepth]
	if !ok {
		return XImage{}, fmt.Errorf("the X server has no pixel format for depth %d", s.RootDepth)
	}
	zf := ZPixmapFormat{BPP: f.BPP, Pad: f.Pad, BigEndian: x.setup.ImageByteOrderBE,
		RedMask: s.RootVisual.RedMask, GreenMask: s.RootVisual.GreenMask, BlueMask: s.RootVisual.BlueMask}
	stride := zf.stride(width)
	rowsPer := max(1, xStripBytes/max(1, stride))
	rgba := make([]byte, width*height*4)
	type strip struct {
		ch       chan xReply
		y0, rows int
	}
	var strips []strip
	for y0 := 0; y0 < height; y0 += rowsPer {
		rows := min(rowsPer, height-y0)
		ch, err := x.send(xGetImageRequest(s.Root, px, py+y0, width, rows))
		if err != nil {
			return XImage{}, err
		}
		strips = append(strips, strip{ch, y0, rows})
	}
	var first error
	for _, st := range strips {
		reply, err := x.wait(st.ch)
		if err == nil {
			data := reply[min(len(reply), 32):]
			if len(data) < stride*st.rows {
				err = errors.New("short GetImage reply")
			} else {
				err = ZpixmapToRgba(data, width, st.rows, zf, rgba, st.y0)
			}
		}
		if err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return XImage{}, first
	}
	return XImage{Width: width, Height: height, RGBA: rgba}, nil
}

// X11Shot is a JPEG of the screen, base64.
type X11Shot struct {
	Data          string
	Width, Height int
	// Black is set when not one pixel of it was lit.
	Black bool
}

// Shot is a JPEG of a rectangle (all of the root when rect is nil), at
// most maxWidth wide; quality is 0..1.
func (x *X11Grabber) Shot(maxWidth, quality float64, rect *Rect) (X11Shot, error) {
	img, err := x.Grab(rect)
	if err != nil {
		return X11Shot{}, err
	}
	black := RgbaIsBlack(img.RGBA)
	width := max(1, min(img.Width, int(jsRound(maxWidth))))
	height := max(1, int(jsRound(float64(img.Height)*float64(width)/float64(img.Width))))
	rgba := DownscaleRgba(img.RGBA, img.Width, img.Height, width, height)
	q := int(jsRound(math.Max(0.05, math.Min(1, quality)) * 100))
	pic := &image.RGBA{Pix: rgba, Stride: width * 4, Rect: image.Rect(0, 0, width, height)}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, pic, &jpeg.Options{Quality: q}); err != nil {
		return X11Shot{}, err
	}
	return X11Shot{Data: base64.StdEncoding.EncodeToString(buf.Bytes()), Width: width, Height: height, Black: black}, nil
}
