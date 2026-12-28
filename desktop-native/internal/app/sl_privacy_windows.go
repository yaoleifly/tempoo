//go:build windows

package app

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The privacy screen on Windows (sl_privacy.go): one borderless black
// window over each monitor, on a thread of its own.
//
//   - Out of the picture: SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE)
//     (Windows 10 2004 and later) leaves it out of every screen capture,
//     the GDI grabs that make the phone's picture included. Never
//     WDA_MONITOR, which mygo's SetContentProtection falls back to: that
//     one draws the window black in captures, the phone's picture with it.
//     Before the curtain is drawn the windows show only a 4×4 pattern, and
//     the capture's own blit must not find it there; otherwise they are
//     taken down and the answer is unsupported (on a setup where excluded
//     windows vanish from the monitor instead, DisplayLink and the like,
//     the curtain just isn't seen: it fails open).
//   - No input: WS_EX_TRANSPARENT|WS_EX_LAYERED leave it out of hit
//     testing, so the phone's SendInput clicks reach the windows under it;
//     WS_EX_NOACTIVATE|WS_EX_TOOLWINDOW keep it out of the foreground, the
//     taskbar, Alt+Tab and the phone's window list (slwListable).
//   - Ways out at the computer: holding Esc (a physical key: SendInput's
//     are flagged injected) for 1.5s; Ctrl+Alt+Del (the input desktop
//     leaving Default while the session is unlocked) lifts it too. The
//     process going away takes its windows with it.

var (
	slpRegisterClassExW         = slwUser32.NewProc("RegisterClassExW")
	slpCreateWindowExW          = slwUser32.NewProc("CreateWindowExW")
	slpDestroyWindow            = slwUser32.NewProc("DestroyWindow")
	slpDefWindowProcW           = slwUser32.NewProc("DefWindowProcW")
	slpGetMessageW              = slwUser32.NewProc("GetMessageW")
	slpTranslateMessage         = slwUser32.NewProc("TranslateMessage")
	slpDispatchMessageW         = slwUser32.NewProc("DispatchMessageW")
	slpPostThreadMessageW       = slwUser32.NewProc("PostThreadMessageW")
	slpSetLayeredWindowAttrs    = slwUser32.NewProc("SetLayeredWindowAttributes")
	slpSetWindowDisplayAffinity = slwUser32.NewProc("SetWindowDisplayAffinity")
	slpSetWindowPos             = slwUser32.NewProc("SetWindowPos")
	slpSetWindowRgn             = slwUser32.NewProc("SetWindowRgn")
	slpUpdateWindow             = slwUser32.NewProc("UpdateWindow")
	slpInvalidateRect           = slwUser32.NewProc("InvalidateRect")
	slpBeginPaint               = slwUser32.NewProc("BeginPaint")
	slpEndPaint                 = slwUser32.NewProc("EndPaint")
	slpFillRect                 = slwUser32.NewProc("FillRect")
	slpDrawTextW                = slwUser32.NewProc("DrawTextW")
	slpGetClientRect            = slwUser32.NewProc("GetClientRect")
	slpSetTimer                 = slwUser32.NewProc("SetTimer")
	slpKillTimer                = slwUser32.NewProc("KillTimer")
	slpSetWindowsHookExW        = slwUser32.NewProc("SetWindowsHookExW")
	slpUnhookWindowsHookEx      = slwUser32.NewProc("UnhookWindowsHookEx")
	slpCallNextHookEx           = slwUser32.NewProc("CallNextHookEx")
	slpGetStockObject           = slwGdi32.NewProc("GetStockObject")
	slpCreateSolidBrush         = slwGdi32.NewProc("CreateSolidBrush")
	slpCreateRectRgn            = slwGdi32.NewProc("CreateRectRgn")
	slpCreateFontW              = slwGdi32.NewProc("CreateFontW")
	slpSetTextColor             = slwGdi32.NewProc("SetTextColor")
	slpSetBkMode                = slwGdi32.NewProc("SetBkMode")
	slpGetModuleHandleW         = slwKernel32.NewProc("GetModuleHandleW")
	slpGetCurrentThreadID       = slwKernel32.NewProc("GetCurrentThreadId")

	slpClassOnce sync.Once
	slpClassErr  error
	slpWndProcCB uintptr
	slpHookCB    uintptr
	// slpLive is the curtain whose thread is running (one at a time), for
	// the window procedure and the keyboard hook: both run on that thread.
	slpLive *slpWin
	// slpEscDown is when a physical Esc went down (0: it's up); the hook
	// writes it, the curtain's timer reads it, both on its thread.
	slpEscDown time.Time
	slpLiveMu  sync.Mutex // one curtain at a time
)

const (
	slpClassName = "AlmaPrivacyScreen"

	slpWSPopup          = 0x80000000
	slpWSExTopmost      = 0x00000008
	slpWSExTransparent  = 0x00000020
	slpWSExToolWindow   = 0x00000080
	slpWSExLayered      = 0x00080000
	slpWSExNoActivate   = 0x08000000
	slpLWAAlpha         = 0x2
	slpWDANone          = 0x00
	slpWDAExcludeCap    = 0x11
	slpSWShowNoActivate = 4
	slpHWNDTopmost      = ^uintptr(0) // (HWND)-1
	slpSWPNoActivate    = 0x0010
	slpSWPShowWindow    = 0x0040
	slpSWPNoMove        = 0x0002
	slpSWPNoSize        = 0x0001
	slpWHKeyboardLL     = 13
	slpLLKHFInjected    = 0x10
	slpDPIPerMonitorV2  = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	slpBlackBrush       = 4
	slpTransparentBk    = 1
	slpDTCenter         = 0x1
	slpDTVCenter        = 0x4
	slpDTSingleLine     = 0x20
	slpDTNoPrefix       = 0x800

	slpWMDestroy       = 0x0002
	slpWMPaint         = 0x000F
	slpWMClose         = 0x0010
	slpWMEraseBkgnd    = 0x0014
	slpWMMouseActivate = 0x0021
	slpWMDisplayChange = 0x007E
	slpWMNCHitTest     = 0x0084
	slpWMKeyDown       = 0x0100
	slpWMKeyUp         = 0x0101
	slpWMSysKeyDown    = 0x0104
	slpWMSysKeyUp      = 0x0105
	slpWMTimer         = 0x0113
	slpWMApp           = 0x8000
	slpMsgClose        = slpWMApp + 1 // take it down
	slpMsgProbed       = slpWMApp + 2 // wParam 1: out of the picture, draw it
	slpHTTransparent   = ^uintptr(0)  // -1
	slpMANoActivate    = 3

	slpFadeIn   = 180 * time.Millisecond
	slpFadeOut  = 120 * time.Millisecond
	slpFadeTick = 15  // ms
	slpTick     = 100 // ms
	slpEscHold  = 1500 * time.Millisecond

	// The probe pattern, 4×4 in the bottom-right corner: a checkerboard of
	// two near-blacks nobody sees on the curtain, and no desktop draws.
	slpProbeSide   = 4
	slpProbeInset  = 24
	slpProbeA      = 0x00100010 // COLORREF 0x00BBGGRR: (16, 0, 16)
	slpProbeB      = 0x00001000 // (0, 16, 0)
	slpProbeSlack  = 6
	slpProbeSettle = 80 * time.Millisecond

	slpLineColor = 0x005C5C5C
	slpHintColor = 0x003A3A3A
)

type slpWndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type slpMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      [2]int32
	Private uint32
}

type slpPaint struct {
	Hdc       uintptr
	Erase     int32
	Rc        slwRect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type slpKbdLL struct {
	VK, Scan, Flags, Time uint32
	Extra                 uintptr
}

// slpWin is one curtain: its thread, its windows.
type slpWin struct {
	text      slpText
	dismissed func()
	// affinity is what the windows get: WDA_EXCLUDEFROMCAPTURE, or (the
	// live test's control) none.
	affinity uintptr

	tid     uint32
	hwnds   []uintptr
	rects   []slwRect
	ready   chan error // the windows are up, showing the probe only
	done    chan struct{}
	once    sync.Once
	ids     []uint64
	alpha   byte
	fade    int // +1 in, -1 out, 0 still
	fadeAt  time.Time
	from    byte
	fadeT   uintptr
	tickT   uintptr
	ticks   int
	hook    uintptr
	font    [2]uintptr
	quitAft bool // quit once faded out
	lifted  bool
	seen    bool // the probe found the pattern (the live test's control)
}

// slpShow puts the curtain up, once it is proven out of the capture.
func slpShow(t slpText, dismissed func()) (slpCurtain, error) {
	return slpShowWith(t, dismissed, slpWDAExcludeCap)
}

func slpShowWith(t slpText, dismissed func(), affinity uintptr) (*slpWin, error) {
	if err := slpRegister(); err != nil {
		return nil, err
	}
	if slpSetWindowDisplayAffinity.Find() != nil {
		return nil, errors.New("this version of Windows can't keep a window out of screen captures")
	}
	if slwCheckDesktop() != nil {
		return nil, errSlpLater
	}
	slpLiveMu.Lock()
	c := &slpWin{text: t, dismissed: dismissed, affinity: affinity,
		ready: make(chan error, 1), done: make(chan struct{})}
	go c.run()
	var err error
	select {
	case err = <-c.ready:
	case <-time.After(5 * time.Second):
		err = errors.New("the privacy screen didn't come up")
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	// The windows show only the probe pattern: a capture that finds it
	// would find the curtain too.
	time.Sleep(slpProbeSettle)
	seen, err := slpProbeSeen(c.rects)
	c.seen = seen
	if err == nil && seen && affinity == slpWDAExcludeCap {
		err = errors.New("screen captures on this computer would show the privacy screen")
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	slpPostThreadMessageW.Call(uintptr(c.tid), slpMsgProbed, 1, 0)
	return c, nil
}

// Close takes the curtain down (a short fade) and waits for it.
func (c *slpWin) Close() {
	c.once.Do(func() {
		if c.tid != 0 {
			slpPostThreadMessageW.Call(uintptr(c.tid), slpMsgClose, 0, 0)
		}
	})
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
	}
}

func (c *slpWin) Windows() []uint64 { return c.ids }

func slpRegister() error {
	slpClassOnce.Do(func() {
		slpWndProcCB = syscall.NewCallback(slpWndProc)
		slpHookCB = syscall.NewCallback(slpKeyHook)
		inst, _, _ := slpGetModuleHandleW.Call(0)
		name, _ := syscall.UTF16PtrFromString(slpClassName)
		brush, _, _ := slpGetStockObject.Call(slpBlackBrush)
		wc := slpWndClassEx{Size: uint32(unsafe.Sizeof(slpWndClassEx{})), WndProc: slpWndProcCB,
			Instance: inst, Background: brush, ClassName: name}
		if r, _, err := slpRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			slpClassErr = fmt.Errorf("RegisterClassEx: %v", err)
		}
	})
	return slpClassErr
}

// run is the curtain's thread: its windows, its timers, its hook.
func (c *slpWin) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer slpLiveMu.Unlock()
	defer close(c.done)
	if slwSetThreadDpiAwarenessContext.Find() == nil {
		slwCall(slwSetThreadDpiAwarenessContext, slpDPIPerMonitorV2)
	}
	tid, _, _ := slpGetCurrentThreadID.Call()
	c.tid = uint32(tid)
	slpLive = c
	slpEscDown = time.Time{}
	defer func() { slpLive = nil }()
	if err := c.create(); err != nil {
		c.destroy()
		c.ready <- err
		return
	}
	inst, _, _ := slpGetModuleHandleW.Call(0)
	c.hook, _, _ = slpSetWindowsHookExW.Call(slpWHKeyboardLL, slpHookCB, inst, 0)
	c.tickT, _, _ = slpSetTimer.Call(0, 0, slpTick, 0)
	c.ready <- nil
	var m slpMsg
	for {
		r, _, _ := slpGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if m.Hwnd == 0 && c.thread(&m) {
			break
		}
		slpTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		slpDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	if c.hook != 0 {
		slpUnhookWindowsHookEx.Call(c.hook)
	}
	for _, t := range []uintptr{c.tickT, c.fadeT} {
		if t != 0 {
			slpKillTimer.Call(0, t)
		}
	}
	c.destroy()
	if c.lifted && c.dismissed != nil {
		go c.dismissed()
	}
}

// thread handles a message to the thread itself; true: quit.
func (c *slpWin) thread(m *slpMsg) bool {
	switch m.Message {
	case slpMsgClose:
		if c.alpha == 0 || len(c.hwnds) == 0 {
			return true
		}
		c.startFade(-1)
		c.quitAft = true
	case slpMsgProbed:
		// Proven out of the picture: the whole curtain, faded in.
		for _, h := range c.hwnds {
			slpSetLayeredWindowAttrs.Call(h, 0, 0, slpLWAAlpha)
			slpSetWindowRgn.Call(h, 0, 1)
		}
		c.alpha = 0
		c.startFade(+1)
	case slpWMTimer:
		switch m.WParam {
		case c.fadeT:
			return c.stepFade()
		case c.tickT:
			c.tick()
		}
	}
	return false
}

func (c *slpWin) startFade(dir int) {
	c.fade, c.fadeAt, c.from = dir, time.Now(), c.alpha
	if c.fadeT == 0 {
		c.fadeT, _, _ = slpSetTimer.Call(0, 0, slpFadeTick, 0)
	}
}

// stepFade moves the fade on; true: faded out and quitting.
func (c *slpWin) stepFade() bool {
	d := slpFadeIn
	if c.fade < 0 {
		d = slpFadeOut
	}
	t := min(float64(time.Since(c.fadeAt))/float64(d), 1)
	// A strong ease-out (cubic-bezier(.23, 1, .32, 1), near enough).
	e := 1 - (1-t)*(1-t)*(1-t)*(1-t)*(1-t)
	var a float64
	if c.fade > 0 {
		a = float64(c.from) + (255-float64(c.from))*e
	} else {
		a = float64(c.from) * (1 - e)
	}
	c.setAlpha(byte(a + 0.5))
	if t < 1 {
		return false
	}
	slpKillTimer.Call(0, c.fadeT)
	c.fadeT, c.fade = 0, 0
	return c.quitAft
}

func (c *slpWin) setAlpha(a byte) {
	c.alpha = a
	for _, h := range c.hwnds {
		slpSetLayeredWindowAttrs.Call(h, 0, uintptr(a), slpLWAAlpha)
	}
}

// tick: the Esc hold, Ctrl+Alt+Del, staying on top, monitors coming and
// going.
func (c *slpWin) tick() {
	c.ticks++
	if c.quitAft || c.lifted {
		return
	}
	lift := !slpEscDown.IsZero() && time.Since(slpEscDown) >= slpEscHold
	if !lift && c.ticks%3 == 0 {
		// Ctrl+Alt+Del's screen (or a UAC prompt) is Winlogon's desktop,
		// with the session unlocked; a locked session is the phone's own
		// unlock flow, the curtain stays for that.
		lift = slpOffDefaultDesktop() && !slwSessionLocked()
	}
	if lift {
		c.lifted = true
		slpEscDown = time.Time{}
		c.startFade(-1)
		c.quitAft = true
		return
	}
	if c.ticks%5 == 0 {
		if rects := slpMonitorRects(); !slpSameRects(rects, c.rects) {
			c.destroy()
			if err := c.create(); err != nil {
				// Can't be kept out of the picture any more: lifted.
				c.lifted = true
				slpPostThreadMessageW.Call(uintptr(c.tid), slpMsgClose, 0, 0)
				return
			}
			for _, h := range c.hwnds {
				slpSetWindowRgn.Call(h, 0, 1)
			}
			c.setAlpha(c.alpha)
			return
		}
		for _, h := range c.hwnds {
			slpSetWindowPos.Call(h, slpHWNDTopmost, 0, 0, 0, 0, slpSWPNoMove|slpSWPNoSize|slpSWPNoActivate)
		}
	}
}

// create makes a window over every monitor, out of the capture, showing
// only the probe pattern (fully opaque: the probe must be able to see it).
func (c *slpWin) create() error {
	c.rects = slpMonitorRects()
	if len(c.rects) == 0 {
		return errors.New("no monitor to cover")
	}
	inst, _, _ := slpGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString(slpClassName)
	title, _ := syscall.UTF16PtrFromString("Alma")
	ex := uintptr(slpWSExTopmost | slpWSExTransparent | slpWSExToolWindow | slpWSExLayered | slpWSExNoActivate)
	c.hwnds, c.ids = nil, nil
	for _, r := range c.rects {
		w, h := r.Right-r.Left, r.Bottom-r.Top
		hwnd, _, err := slpCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), slpWSPopup,
			uintptr(r.Left), uintptr(r.Top), uintptr(w), uintptr(h), 0, 0, inst, 0)
		if hwnd == 0 {
			return fmt.Errorf("CreateWindowEx: %v", err)
		}
		c.hwnds = append(c.hwnds, hwnd)
		c.ids = append(c.ids, uint64(hwnd))
		// A layered window has no surface until it gets its attributes, and
		// SetWindowDisplayAffinity fails on one without
		// (ERROR_NOT_ENOUGH_MEMORY): the attributes first, always.
		slpSetLayeredWindowAttrs.Call(hwnd, 0, 255, slpLWAAlpha)
		if ok, _, err := slpSetWindowDisplayAffinity.Call(hwnd, c.affinity); ok == 0 {
			return fmt.Errorf("can't keep the privacy screen out of screen captures: %v", err)
		}
		px, py := w-slpProbeInset, h-slpProbeInset
		rgn, _, _ := slpCreateRectRgn.Call(uintptr(px), uintptr(py), uintptr(px+slpProbeSide), uintptr(py+slpProbeSide))
		slpSetWindowRgn.Call(hwnd, rgn, 0) // the window owns rgn now
		slpSetWindowPos.Call(hwnd, slpHWNDTopmost, uintptr(r.Left), uintptr(r.Top), uintptr(w), uintptr(h), slpSWPNoActivate|slpSWPShowWindow)
		slpUpdateWindow.Call(hwnd)
	}
	return nil
}

func (c *slpWin) destroy() {
	for _, h := range c.hwnds {
		slpDestroyWindow.Call(h)
	}
	c.hwnds = nil
	for i, f := range c.font {
		if f != 0 {
			slwDeleteObject.Call(f)
			c.font[i] = 0
		}
	}
}

func slpWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case slpWMNCHitTest:
		return slpHTTransparent
	case slpWMMouseActivate:
		return slpMANoActivate
	case slpWMEraseBkgnd:
		return 1
	case slpWMClose:
		return 0 // only the app takes it down
	case slpWMDisplayChange:
		if c := slpLive; c != nil {
			c.ticks = 4 // look at the monitors on the next tick
		}
		return 0
	case slpWMPaint:
		var ps slpPaint
		dc, _, _ := slpBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if dc != 0 {
			slpPaintCurtain(hwnd, dc)
		}
		slpEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	}
	r, _, _ := slpDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

// slpPaintCurtain: black, the probe pattern, and the two dim lines.
func slpPaintCurtain(hwnd, dc uintptr) {
	var rc slwRect
	slpGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	black, _, _ := slpGetStockObject.Call(slpBlackBrush)
	slpFillRect.Call(dc, uintptr(unsafe.Pointer(&rc)), black)
	px, py := rc.Right-slpProbeInset, rc.Bottom-slpProbeInset
	for _, col := range []uintptr{slpProbeA, slpProbeB} {
		b, _, _ := slpCreateSolidBrush.Call(col)
		for y := int32(0); y < slpProbeSide; y++ {
			for x := int32(0); x < slpProbeSide; x++ {
				if slpProbeColor(x, y) != uint32(col) {
					continue
				}
				r := slwRect{px + x, py + y, px + x + 1, py + y + 1}
				slpFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), b)
			}
		}
		slwDeleteObject.Call(b)
	}
	c := slpLive
	if c == nil {
		return
	}
	scale := 1.0
	if slwGetDpiForMonitor.Find() == nil {
		mon := slwCall(slwMonitorFromWindow, hwnd, slwMonitorDefaultNear)
		var dx, dy uint32
		if r, _, _ := slwGetDpiForMonitor.Call(mon, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); r == 0 && dy > 0 {
			scale = float64(dy) / 96
		}
	}
	slpSetBkMode.Call(dc, slpTransparentBk)
	mid := (rc.Top + rc.Bottom) / 2
	lineH := int32(15 * scale)
	for i, l := range []struct {
		text  string
		size  float64
		color uintptr
		top   int32
	}{
		{c.text.Line, 15, slpLineColor, mid - lineH - int32(2*scale)},
		{c.text.Hint, 12, slpHintColor, mid + int32(6*scale)},
	} {
		if l.text == "" {
			continue
		}
		face, _ := syscall.UTF16PtrFromString("Segoe UI")
		f, _, _ := slpCreateFontW.Call(uintptr(-int32(l.size*scale)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
		old, _, _ := slwSelectObject.Call(dc, f)
		slpSetTextColor.Call(dc, l.color)
		r := slwRect{rc.Left, l.top, rc.Right, l.top + int32(l.size*scale*1.6)}
		s, _ := syscall.UTF16FromString(l.text)
		slpDrawTextW.Call(dc, uintptr(unsafe.Pointer(&s[0])), uintptr(len(s)-1), uintptr(unsafe.Pointer(&r)),
			slpDTCenter|slpDTSingleLine|slpDTNoPrefix)
		slwSelectObject.Call(dc, old)
		slwDeleteObject.Call(f)
		_ = i
	}
}

// slpProbeColor is the pattern's COLORREF at (x, y).
func slpProbeColor(x, y int32) uint32 {
	if (x+y)%2 == 0 {
		return slpProbeA
	}
	return slpProbeB
}

// slpProbeSeen: does the capture's own blit (slwGrabber, as the phone's
// video and stills read the screen) find the probe pattern on any monitor?
func slpProbeSeen(rects []slwRect) (bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var g slwGrabber
	defer g.free()
	if err := g.ensure(slpProbeSide, slpProbeSide); err != nil {
		return false, err
	}
	for _, r := range rects {
		px, py := r.Right-slpProbeInset, r.Bottom-slpProbeInset
		px2 := slwRect{px, py, px + slpProbeSide, py + slpProbeSide}
		bgra, ok := g.grab(px2, slpProbeSide, slpProbeSide, false)
		if !ok {
			return false, errors.New("the screen can't be read to check the privacy screen")
		}
		if slpMatchesProbe(bgra) {
			return true, nil
		}
	}
	return false, nil
}

// slpMatchesProbe: is this side×side BGRA picture the probe pattern?
func slpMatchesProbe(bgra []byte) bool {
	if len(bgra) < slpProbeSide*slpProbeSide*4 {
		return false
	}
	for y := int32(0); y < slpProbeSide; y++ {
		for x := int32(0); x < slpProbeSide; x++ {
			col := slpProbeColor(x, y)
			i := int(y*slpProbeSide+x) * 4
			want := [3]byte{byte(col >> 16), byte(col >> 8), byte(col)} // B, G, R
			for k := range 3 {
				d := int(bgra[i+k]) - int(want[k])
				if d < -slpProbeSlack || d > slpProbeSlack {
					return false
				}
			}
		}
	}
	return true
}

// slpKeyHook watches for Esc held at the computer (runs on the curtain's
// thread, which pumps its messages).
func slpKeyHook(code, wp, lp uintptr) uintptr {
	if int32(code) == 0 && lp != 0 {
		k := *(**slpKbdLL)(unsafe.Pointer(&lp))
		if k.VK == slwVKEscape && k.Flags&slpLLKHFInjected == 0 {
			switch wp {
			case slpWMKeyDown, slpWMSysKeyDown:
				if slpEscDown.IsZero() {
					slpEscDown = time.Now()
				}
			case slpWMKeyUp, slpWMSysKeyUp:
				slpEscDown = time.Time{}
			}
		}
	}
	r, _, _ := slpCallNextHookEx.Call(0, code, wp, lp)
	return r
}

// slpOffDefaultDesktop: the input desktop isn't the user's Default one.
func slpOffDefaultDesktop() bool {
	const desktopReadObjects = 0x0001
	h, _, _ := slwOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if h == 0 {
		return true
	}
	defer slwCloseDesktop.Call(h)
	const uoiName = 2
	var name [64]uint16
	var n uint32
	if r, _, _ := slwGetUserObjectInfo.Call(h, uoiName, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)*2), uintptr(unsafe.Pointer(&n))); r == 0 {
		return false
	}
	return syscall.UTF16ToString(name[:]) != "Default"
}

// slpMonitorRects is every monitor's rect, in physical pixels.
func slpMonitorRects() []slwRect {
	var hs []uintptr
	slwMonitorEnumCallbackOnce.Do(func() {
		slwMonitorEnumCallback = syscall.NewCallback(func(mon, _, _, _ uintptr) uintptr {
			if slwMonitorSink != nil {
				slwMonitorSink(mon)
			}
			return 1
		})
	})
	slwMonitorMu.Lock()
	slwMonitorSink = func(m uintptr) { hs = append(hs, m) }
	slwEnumDisplayMonitors.Call(0, 0, slwMonitorEnumCallback, 0)
	slwMonitorSink = nil
	slwMonitorMu.Unlock()
	var out []slwRect
	for _, h := range hs {
		info := slwMonitorInfo{Size: uint32(unsafe.Sizeof(slwMonitorInfo{}))}
		if r, _, _ := slwGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&info))); r != 0 {
			out = append(out, info.Monitor)
		}
	}
	return out
}

func slpSameRects(a, b []slwRect) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
