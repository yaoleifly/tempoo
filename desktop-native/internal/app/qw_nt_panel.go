package app

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The floating notifications: electron/notifications-native-mac.ts (macOS)
// and notifications-manager.ts plus NotificationsRoot.tsx (the fallback
// panel Windows uses). On macOS up to qwNtMaxVisible cards stack down the
// top right of the display under the pointer, qwNtStackGap apart, each with
// its own auto-dismiss timer and hover pause; the rest wait in a queue
// ("Clear all" drops them), and when a card leaves the cards under it slide
// up (repackVisible). Elsewhere one card shows at a time, as the fallback
// panel does. Every card has its own transparent, frameless,
// non-activating, always-on-top window (one NSWindow per toast in the
// addon), so the material can be cut to it; all of them share one frame
// and draw their card at its stack offset. A window lets the pointer
// through except over its card, and closes once its card has left.
//
// The headless alma-server has no notifications manager
// (hasNotificationsManager() is false there), so the native app raises the
// notifications Electron's main process would: qw_nt_triggers.go.

const (
	qwNtPanelW       = 400
	qwNtPanelH       = 320
	qwNtCardW        = 360
	qwNtCardRadius   = 18
	qwNtDefaultLife  = 5000 * time.Millisecond // DEFAULT_AUTO_DISMISS_MS
	qwNtSwipeOffset  = 80                      // SWIPE_DISMISS_THRESHOLD
	qwNtSwipeSpeed   = 500                     // SWIPE_VELOCITY_THRESHOLD
	qwNtExitDuration = 200 * time.Millisecond
	qwNtIdleClose    = 1500 * time.Millisecond // scheduleIdleDestroy
	qwNtHitPad       = 8                       // the ✕ and Clear-all buttons overhang the card by this
	qwNtPadTop       = 13                      // pt-4
	qwNtPadRight     = 16.25                   // pr-5
	qwNtStackGap     = 12                      // STACK_GAP
	qwNtCardH        = 110                     // DEFAULT_CARD_HEIGHT, until the card is measured
	qwNtCardMaxH     = 128                     // kCardMaxHeight
	qwNtFadeOut      = 250 * time.Millisecond  // FADE_OUT_MS: the next card waits this long
	qwNtRepack       = 250 * time.Millisecond  // the addon's animated setFrame
)

// qwNtAtBottom: on Windows notifications show at the bottom right, where
// the system's own appear, over the taskbar's tray.
var qwNtAtBottom = runtime.GOOS == "windows"

// qwNtMaxVisible is MAX_VISIBLE on macOS; the fallback panel shows one
// (qw_nt_platform.go).
var qwNtMaxVisible = qwNtMaxVisibleFor(runtime.GOOS, os.Getenv)

// qwNtAction is an AlmaNotificationAction.
type qwNtAction struct {
	ID, Label   string
	Destructive bool // variant: 'destructive'
}

// qwNtNotification is AlmaNotification plus its main-process handlers, which
// run on the UI thread.
type qwNtNotification struct {
	Title, Message, CTA string
	Actions             []qwNtAction
	// n1: 4dfa54ed subtitle and status (n1_notifications.go)
	Subtitle string
	Status   *n1NtStatus
	// AutoDismiss is autoDismissMs: zero takes the 5s default; Sticky is
	// autoDismissMs: false.
	AutoDismiss time.Duration
	Sticky      bool
	// Route is the thread or agent the card opens: entering it in the
	// focused main window puts the card away (nt_route.go).
	Route     string
	OnClick   func()
	OnAction  func(actionID string)
	OnDismiss func()
	// cardOnly: the system refused it (hdn_notify.go), so the card shows it.
	cardOnly bool
}

type qwNtItem struct {
	id string
	n  qwNtNotification

	mounted   bool
	life      time.Duration // the auto-dismiss duration; 0 = never
	left      time.Duration // what is left of it (paused while hovered)
	tick      time.Time
	kept      bool // stays only by Settings > General's switch (d1NotificationsStay)
	exiting   bool
	exitX     float32 // where the swipe-out starts
	dragRaw   float32 // the pointer's offset in this drag (framer's info.offset.x)
	dragging  bool    // a press on the frame or the body is moving it
	x         float32 // the card's x, as last drawn
	hovered   bool
	presented bool

	index int     // place in the stack (visible), as of the last repack
	cardH float32 // the card's measured height (cardHeight)

	// The card's window (nil headless) and its pointer poll.
	win      *mygo.Window
	card     *qwNtCard // the pooled window win belongs to
	opening  bool
	pollStop chan struct{}
	hitMu    sync.Mutex
	hit      ui.Rect // the card's box in window DIPs, for the poll
	through  bool    // the window lets clicks through (under hitMu)
	vbLast   mygo.VibrancyRegion
}

type qwNtManager struct {
	owner   *App
	seq     int
	visible []*qwNtItem // on screen, top first
	leaving []*qwNtItem // swiping out
	queue   []*qwNtItem // pending

	// idle holds card windows hidden after their card left, for the next
	// card to reuse: a window costs a GPU device, swap chain and shaders on
	// the UI thread (D3D11 on Windows), too much to pay per notification.
	idle   []*qwNtCard
	hooked *App // the main window's OnClosed closes idle

	tts ttsState
}

// qwNtCard is one card window, shown for one card at a time.
type qwNtCard struct {
	win *mygo.Window
	it  *qwNtItem // the card it draws; nil while hidden in the pool
}

// qwNtNewWindow makes a card window; tests count the calls.
var qwNtNewWindow = mygo.NewWindow

// qwNtWindows reports whether card windows open (the main window exists;
// headless, tests drive qwNtPanelView themselves), and qwNtOnMain runs fn
// on the UI thread outside the current frame. Tests swap both.
var (
	qwNtWorkArea = func() mygo.Rectangle {
		return mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint()).WorkArea
	}
	qwNtWindows = func(a *App) bool { return a.win != nil }
	qwNtOnMain  = func(a *App, fn func()) { go a.win.Update(fn) }
)

var qwNt qwNtManager

// qwNtTop is the top card, or nil.
func qwNtTop() *qwNtItem {
	if len(qwNt.visible) == 0 {
		return nil
	}
	return qwNt.visible[0]
}

// Test hooks: the chime and speech have side effects a test does not want.
var (
	qwNtChime = qwNtPlayChime
	qwNtSpeak = func(a *App, text string) {
		qwNt.tts.mu.Lock()
		qwNt.seq++
		id := fmt.Sprintf("auto-speak:%d", qwNt.seq)
		qwNt.tts.mu.Unlock()
		a.ttsToggleSpeak(a.ttsPlayer(), id, text)
	}
)

// qwNtClaim makes a the panel's owner: the first App to raise a
// notification. Others (a Quick Chat window's App) leave it alone, so a
// notification is never shown twice.
func (a *App) qwNtClaim() bool {
	if qwNt.owner == nil {
		qwNt.owner = a
	}
	return qwNt.owner == a
}

// qwNtNotify is NotificationsManager.notify. Runs on the UI thread.
func (a *App) qwNtNotify(n qwNtNotification) string {
	if !a.qwNtClaim() || ntSaysNothing(n) {
		return ""
	}
	if a.hdnSystem(n, hdnSpec{}) { // Linux, or macOS by choice: the system (hdn_notify.go)
		return ""
	}
	if qwNtInWindow() { // the web: a toast (qw_nt_web.go)
		a.qwNtToast(n)
		return ""
	}
	m := &qwNt
	m.seq++
	it := &qwNtItem{id: fmt.Sprintf("n%d-%d", time.Now().UnixMilli(), m.seq), n: n, cardH: qwNtCardH}
	switch {
	case n.Sticky:
	case a.d1NotificationsStay(): // Settings > General (Discord: Sloan)
		it.kept = true
	case n.AutoDismiss > 0:
		it.life = n.AutoDismiss
	default:
		it.life = qwNtDefaultLife
	}
	it.left = it.life
	m.queue = append(m.queue, it)
	// A card kept on screen gives way to a newer one when the stack is
	// full (one card on Windows): the newest is always in sight. One the
	// pointer is on, or one that waits for an answer, stays.
	if it.kept && len(m.visible) >= qwNtMaxVisible {
		for _, v := range m.visible { // oldest first
			if v.kept && !v.hovered && !v.exiting {
				a.qwNtDismiss(v, v.x)
				break
			}
		}
	}
	a.qwNtPump()
	return it.id
}

// qwNtClearAll drops every visible card and the queue, calling each
// onDismiss once; the visible cards still swipe out.
func (a *App) qwNtClearAll() {
	if qwNt.owner != a {
		return
	}
	m := &qwNt
	gone := append(append([]*qwNtItem{}, m.visible...), m.queue...)
	for _, it := range m.visible {
		it.exiting = true
		it.exitX = it.x
		m.leaving = append(m.leaving, it)
		a.qwNtSetClickThrough(it, true)
	}
	m.visible, m.queue = nil, nil
	for _, it := range gone {
		if it.n.OnDismiss != nil {
			it.n.OnDismiss()
			it.n.OnDismiss = nil
		}
	}
	m.invalidate()
}

// qwNtTest is alma-notification:public-test.
func (a *App) qwNtTest() string {
	return a.qwNtNotify(qwNtNotification{
		Title:   "Hello from Alma",
		Message: "This is a test notification. Hover to pause auto-dismiss; swipe right or click ✕ to clear.",
		CTA:     "Click for more",
		Actions: []qwNtAction{{ID: "ok", Label: "OK"}, {ID: "dismiss", Label: "Dismiss", Destructive: true}},
	})
}

// qwNtPump is drain(): promotes queued cards while there is room.
func (a *App) qwNtPump() {
	m := &qwNt
	for len(m.visible) < qwNtMaxVisible && len(m.queue) > 0 {
		it := m.queue[0]
		m.queue = m.queue[1:]
		it.index = len(m.visible)
		m.visible = append(m.visible, it)
		a.qwNtEnsureWindow(it)
	}
	m.invalidate()
}

func (m *qwNtManager) invalidate() {
	for _, l := range [][]*qwNtItem{m.visible, m.leaving} {
		for _, it := range l {
			if it.win != nil && !it.win.IsDestroyed() {
				it.win.Invalidate()
			}
		}
	}
}

// qwNtStackOffset is stackOffset: how far below the first card's top the
// card at index sits.
func qwNtStackOffset(index int) float32 {
	var off float32
	for _, t := range qwNt.visible {
		if t.index < index {
			off += t.cardH + qwNtStackGap
		}
	}
	return off
}

// qwNtFinish is the end of the exit: the window goes, onDismiss runs, and
// after FADE_OUT_MS the queue moves up.
func (a *App) qwNtFinish(it *qwNtItem) {
	m := &qwNt
	i := slices.Index(m.leaving, it)
	if i < 0 {
		return
	}
	m.leaving = slices.Delete(m.leaving, i, i+1)
	if it.n.OnDismiss != nil {
		it.n.OnDismiss()
		it.n.OnDismiss = nil
	}
	a.qwNtCloseWindow(it)
	if a.win == nil {
		a.qwNtPump() // headless: the tests' clock, not wall time
		return
	}
	time.AfterFunc(qwNtFadeOut-qwNtExitDuration, func() { a.update(a.qwNtPump) })
}

func (a *App) qwNtCloseWindow(it *qwNtItem) {
	if it.pollStop != nil {
		close(it.pollStop)
		it.pollStop = nil
	}
	cw := it.card
	it.win, it.card = nil, nil
	if cw == nil || cw.it != it {
		return
	}
	// Hidden, not closed: the next card reuses it (qwNtEnsureWindow).
	cw.it = nil
	w := cw.win
	if w != nil && w.IsDestroyed() {
		return
	}
	m := &qwNt
	if len(m.idle) >= qwNtMaxVisible {
		if w != nil {
			w.Close()
		}
		return
	}
	if w != nil {
		w.SetIgnoreMouseEvents(true)
		w.Hide()
	}
	m.idle = append(m.idle, cw)
}

// qwNtCloseIdle closes the hidden card windows, so the app can quit once
// its main window has closed.
func qwNtCloseIdle() {
	m := &qwNt
	idle := m.idle
	m.idle = nil
	for _, cw := range idle {
		if w := cw.win; w != nil && !w.IsDestroyed() {
			w.Close()
		}
	}
}

// qwNtWindowSize is the frame every card's window shares: room for a full
// stack, within the work area.
func qwNtWindowSize(wa mygo.Rectangle) (int, int) {
	if qwNtAtBottom {
		// One card, its bottom qwNtPadTop above the window's.
		return qwNtPanelW, int(qwNtPadTop + qwNtCardMaxH + qwNtPadTop)
	}
	h := qwNtPanelH + (qwNtMaxVisible-1)*(qwNtCardMaxH+qwNtStackGap)
	if wa.Height > 0 {
		h = min(h, wa.Height-12)
	}
	return qwNtPanelW, max(h, qwNtPanelH)
}

// qwNtEnsureWindow shows the card in a window at the top right of the
// display under the pointer (bottom right on Windows, qwNtAtBottom),
// without activating it. A window hidden by an earlier card is reused; a
// new one is made only when none is idle.
func (a *App) qwNtEnsureWindow(it *qwNtItem) {
	if !qwNtWindows(a) || it.card != nil || it.opening {
		return
	}
	it.opening = true
	// Not from inside a frame: the main window's Update runs it next.
	qwNtOnMain(a, func() {
		it.opening = false
		if slices.Index(qwNt.visible, it) < 0 {
			return // gone before its window opened
		}
		wa := qwNtWorkArea()
		pw, ph := qwNtWindowSize(wa)
		x, y := wa.X+wa.Width-pw-16, wa.Y+12
		if qwNtAtBottom {
			y = wa.Y + wa.Height - ph - 12
		}
		cw := a.qwNtTakeCard(x, y, pw, ph)
		cw.it = it
		it.card, it.win = cw, cw.win
		it.hitMu.Lock()
		it.hit = ui.Rect{}
		it.hitMu.Unlock()
		w := cw.win
		if w == nil {
			return // a test's window
		}
		vbNtInit(it)
		it.hitMu.Lock()
		it.through = true
		it.hitMu.Unlock()
		w.SetIgnoreMouseEvents(true)
		stop := make(chan struct{})
		it.pollStop = stop
		go qwNtPollPointer(it, w, stop)
		w.Invalidate()
		w.ShowInactive()
	})
}

// qwNtTakeCard is an idle card window moved to x, y, or a new one there.
func (a *App) qwNtTakeCard(x, y, pw, ph int) *qwNtCard {
	m := &qwNt
	for len(m.idle) > 0 {
		cw := m.idle[len(m.idle)-1]
		m.idle = m.idle[:len(m.idle)-1]
		if cw.win == nil || !cw.win.IsDestroyed() {
			if cw.win != nil {
				cw.win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: pw, Height: ph})
			}
			return cw
		}
	}
	if m.hooked != a && a.win != nil {
		m.hooked = a
		a.win.OnClosed(func() { qwNtCloseIdle() })
	}
	cw := &qwNtCard{}
	w := qwNtNewWindow(mygo.WindowOptions{
		Title: "Alma Notifications", Width: pw, Height: ph, X: x, Y: y,
		Hidden: true, Frameless: true, Transparent: true, BackgroundColor: "#00000000",
		AlwaysOnTop: true, SkipTaskbar: true, Panel: true, DisableShadow: true,
		DisableResize: true, DisableMove: true, DisableMinimize: true, DisableMaximize: true,
		DisableFullScreen: true,
		Vibrancy:          vbNtVibrancy(), // vb_window.go
		Content:           ui.View(func(c *ui.Context) { a.qwNtCardView(c, cw) }),
	})
	cw.win = w
	if w == nil {
		return cw
	}
	w.SetVisibleOnAllWorkspaces(true)
	w.OnClosed(func() {
		a.update(func() {
			if it := cw.it; it != nil && it.win == w {
				it.win = nil
			}
			if i := slices.Index(qwNt.idle, cw); i >= 0 {
				qwNt.idle = slices.Delete(qwNt.idle, i, i+1)
			}
		})
	})
	return cw
}

// qwNtPollPointer turns click-through off while the pointer is over the
// card: Electron forwards mouse moves to the page on macOS, and polls the
// cursor every 50ms against the card's rect on Windows; mygo has no
// forwarding, so every platform polls. It checks the window's real state
// every tick, not only its own last move: the card's hover going off with
// the pointer still on it (Windows sends a mouse leave around a click)
// made the window click-through, a click-through window hears no mouse
// to undo that, and the poll still thought it had clicks on, so Allow and
// Deny stopped answering after a click or two (Discord: Freedom).
func qwNtPollPointer(it *qwNtItem, w *mygo.Window, stop chan struct{}) {
	t := time.NewTicker(szNtPollInterval) // sz_nt.go
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		if w.IsDestroyed() {
			return
		}
		p := mygo.Screen.CursorScreenPoint()
		wx, wy := w.Position()
		x, y := float32(p.X-wx), float32(p.Y-wy)
		it.hitMu.Lock()
		r := it.hit
		in := r.W > 0 && x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
		change := in == it.through
		if change {
			it.through = !in
		}
		it.hitMu.Unlock()
		if change {
			w.SetIgnoreMouseEvents(!in)
			w.Invalidate()
		}
	}
}

// qwNtSetClickThrough: a card that is leaving lets clicks through, and
// the poll no longer takes them back (its box is forgotten).
func (a *App) qwNtSetClickThrough(it *qwNtItem, v bool) {
	it.hitMu.Lock()
	it.through = v
	if v {
		it.hit = ui.Rect{}
	}
	it.hitMu.Unlock()
	if w := it.win; w != nil && !w.IsDestroyed() {
		w.SetIgnoreMouseEvents(v)
	}
}

type (
	qwNtEnterKey struct{}
	qwNtExitKey  struct{}
	qwNtDragKey  struct{}
	qwNtShowKey  struct{}
	qwNtScaleKey struct{}
	qwNtStackKey struct{}
)

// qwNtPanelView draws every card in one page: what the tests drive, with
// no windows of their own.
func (a *App) qwNtPanelView(c *ui.Context) {
	p := a.palette(c)
	m := &qwNt
	ww, _ := c.Size()
	ui.Box(c).Fill().Children(func() {
		for _, l := range [][]*qwNtItem{m.visible, m.leaving} {
			for _, it := range l {
				a.qwNtFrame(c.Key(it.id), p, it, ww)
			}
		}
	})
}

// qwNtCardView is a card window's content: the card it shows now, or
// nothing while it waits hidden in the pool.
func (a *App) qwNtCardView(c *ui.Context, cw *qwNtCard) {
	if it := cw.it; it != nil {
		a.qwNtItemView(c, it)
		return
	}
	c.Root().Background(ui.Transparent)
}

// qwNtItemView is one card's window: NotificationsRoot with that card.
func (a *App) qwNtItemView(c *ui.Context, it *qwNtItem) {
	p := a.palette(c)
	// The window is as tall as a full stack and clear but for the card:
	// palette's SetTheme gives the root the theme's background, which
	// filled all of it, dark or light, behind the card.
	c.Root().Background(ui.Transparent)
	ww, _ := c.Size()
	ui.Box(c).Fill().Children(func() {
		if !it.exiting && slices.Index(qwNt.visible, it) < 0 {
			vbNtRegion(it, ui.Rect{}, 0, 0, 1, 0) // vb_window.go
			return
		}
		a.qwNtFrame(c.Key(it.id), p, it, ww)
	})
}

// qwNtFrame is NotificationFrame: the card's motion, drag and hover.
func (a *App) qwNtFrame(c *ui.Context, p *theme.Palette, it *qwNtItem, ww float32) {
	m := &qwNt
	now := c.Now()
	cardX := ww - qwNtPadRight - qwNtCardW
	// The frame starts qwNtHitPad up and left of the card, so the buttons
	// overhanging its corner are still inside it (hovered and hit).
	frame := ui.Box(c).Absolute().Left(cardX-qwNtHitPad).Top(qwNtPadTop-qwNtHitPad).
		Width(qwNtCardW+qwNtHitPad).Padding(qwNtHitPad, 0, 0, qwNtHitPad)
	if !it.mounted {
		it.mounted = true
		it.tick = now
		frame.Jump(qwNtEnterKey{}, 0)
		frame.Jump(qwNtDragKey{}, 0)
		frame.Jump(qwNtStackKey{}, qwNtStackOffset(it.index))
		if a.d1NotificationSoundEnabled() { // d1_herdr_notify.go: Settings > General switch
			time.AfterFunc(30*time.Millisecond, qwNtChime)
		}
		if truthy(a.settingAt("tts.readNotifications")) {
			parts := []string{}
			for _, s := range []string{it.n.Title, it.n.Message} {
				if s != "" {
					parts = append(parts, s)
				}
			}
			if txt := strings.TrimSpace(strings.Join(parts, ". ")); txt != "" {
				qwNtSpeak(a, txt)
			}
		}
	}

	// Enter: one spring (stiffness 300, damping 24) drives opacity 0→1,
	// y -18→0, scale .6→1 and blur 2px→0, as framer runs each with it.
	e := frame.Spring(qwNtEnterKey{}, 1, ui.SpringOptions{Stiffness: 300, Damping: 24, Mass: 1})
	opacity := min(max(e, 0), 1)
	// The stack slot: the window's animated setFrame when a card above
	// leaves (repackVisible); a leaving card stays where it was.
	slot := frame.AnimateWith(qwNtStackKey{}, qwNtStackOffset(it.index), qwNtRepack, ui.CubicBezier(0.42, 0, 0.58, 1))
	if it.exiting {
		slot = frame.Jump(qwNtStackKey{}, slot)
	}
	enterY := float32(-18)
	if qwNtAtBottom {
		// The card sits on the window's bottom edge and rises into place.
		slot += qwNtCardMaxH - it.cardH
		enterY = 18
	}
	y := enterY*(1-e) + slot
	scale := 0.6 + 0.4*e
	blur := max(2*(1-e), 0)

	// Drag: x only, constrained to 0, elastic 0.5 to the right and none to
	// the left; let go, it dismisses past 80px or faster than 500px/s, else
	// springs home (framer's bounce: stiffness 200, damping 40).
	var x float32
	switch {
	case it.exiting:
		k := frame.AnimateWith(qwNtExitKey{}, 1, qwNtExitDuration, ui.CubicBezier(0.42, 0, 1, 1))
		x = it.exitX + (qwNtPanelW-it.exitX)*k
		opacity *= 1 - k
		if k >= 1 {
			defer a.qwNtFinish(it)
			c.AnimationFrame() // the next card, or the empty panel
		}
	default:
		frame.Jump(qwNtExitKey{}, 0)
		if it.dragging {
			x = frame.Jump(qwNtDragKey{}, max(it.dragRaw, 0)*0.5)
		} else {
			x = frame.Spring(qwNtDragKey{}, 0, ui.SpringOptions{Stiffness: 200, Damping: 40, Mass: 1})
		}
	}
	it.x = x
	it.dragging = false
	a.qwNtDragFrom(frame, it)

	hovered := !it.exiting && frame.Hovered()
	// The hover is the card's look only: whether clicks land is the poll's
	// (qwNtPollPointer), from where the pointer really is.
	it.hovered = hovered
	if b := frame.Bounds(); b.W > 0 && !it.exiting {
		it.hitMu.Lock()
		it.hit = b
		it.hitMu.Unlock()
	}
	if lb := frame.LayoutBounds(); lb.W > 0 && !it.exiting {
		// The 'height:' event: the stack makes room for the card's content
		// (measured before the transform, so the enter scale does not move it).
		if h := min(lb.H-qwNtHitPad, qwNtCardMaxH); h > 0 && h != it.cardH {
			it.cardH = h
			m.invalidate()
		}
	}

	// The auto-dismiss timer, paused while hovered.
	elapsed := now.Sub(it.tick)
	it.tick = now
	if it.life > 0 && !it.exiting {
		if !hovered {
			it.left -= elapsed
		}
		if it.left <= 0 {
			it.left = 0
			a.qwNtDismiss(it, x)
			c.AnimationFrame() // the exit starts next frame
		} else if !hovered {
			c.AnimationFrame() // the progress bar drains every frame
		}
	}
	if !it.presented && opacity >= 0.95 {
		it.presented = true // onPresented: nothing listens natively
	}

	frame.TransformOrigin((qwNtHitPad+qwNtCardW/2.0)/(qwNtCardW+qwNtHitPad), 0).
		Translate(x, y).Scale(scale, scale).Opacity(opacity).Cursor(ui.CursorGrab)
	vbNtRegion(it, frame.LayoutBounds(), x, y, scale, opacity) // vb_window.go: the material under the card
	if blur > 0.01 {
		frame.Blur(blur)
	}
	frame.Children(func() {
		// n1: 4dfa54ed/bd88d114 denser card (was qwNtCard)
		a.n1NtCard(c, p, it, m)
		a.qwNtCornerButtons(c, p, it, hovered, len(m.queue) > 0)
	})
}

// qwNtDragFrom feeds a press on e (the frame or the body) into the swipe.
func (a *App) qwNtDragFrom(e ui.Element, it *qwNtItem) {
	if it.exiting {
		return
	}
	if dx, _, ok := e.Dragged(); ok {
		it.dragRaw += dx
		it.dragging = true
		qwNt.invalidate()
	}
	if vx, _, ok := e.DragEnded(); ok {
		if it.dragRaw > qwNtSwipeOffset || vx > qwNtSwipeSpeed {
			a.qwNtDismiss(it, it.x)
		}
		it.dragRaw = 0
	}
}

// qwNtDismiss starts the swipe-out (finishToast): the card leaves the
// stack at once, so the cards under it move up while it slides away.
func (a *App) qwNtDismiss(it *qwNtItem, fromX float32) {
	if it.exiting {
		return
	}
	m := &qwNt
	it.exiting = true
	it.exitX = fromX
	if i := slices.Index(m.visible, it); i >= 0 {
		m.visible = slices.Delete(m.visible, i, i+1)
		for j, v := range m.visible {
			v.index = j
		}
	}
	m.leaving = append(m.leaving, it)
	a.qwNtSetClickThrough(it, true)
	m.invalidate()
}

func qwNtShadows(e ui.Element, dark bool) {
	if dark {
		e.Shadow(0, 0, 0, 1, ui.RGBA(255, 255, 255, 0.08)).
			Shadow(0, 12, 32, -4, ui.RGBA(0, 0, 0, 0.55)).
			Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.30)).
			InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.06))
		return
	}
	e.Shadow(0, 0, 0, 1, ui.RGBA(0, 0, 0, 0.05)).
		Shadow(0, 12, 32, -4, ui.RGBA(0, 0, 0, 0.20)).
		Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.08)).
		InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.45))
}

func (a *App) qwNtActionButton(c *ui.Context, p *theme.Palette, it *qwNtItem, act qwNtAction) {
	v := btnOutline
	if act.Destructive {
		v = btnDanger
	}
	b := mgBtn(c, p, btnOpt{V: v, Sm: true, Label: act.Label})
	if b.Clicked() && !it.exiting {
		if it.n.OnAction != nil {
			it.n.OnAction(act.ID)
		}
		a.qwNtDismiss(it, 0)
	}
}

// qwNtCornerButtons are DismissButton and ClearAllButton: shown while the
// card is hovered, each on a spring (stiffness 400, damping 22, mass 0.6)
// from opacity 0 and scale .6, growing a little under the pointer and
// shrinking while pressed.
func (a *App) qwNtCornerButtons(c *ui.Context, p *theme.Palette, it *qwNtItem, hovered, queued bool) {
	spring := ui.SpringOptions{Stiffness: 400, Damping: 22, Mass: 0.6}
	pill := func(key string, show bool, left, w float32, hoverScale, tapScale float32, dx float32, label string, fn func()) {
		b := ui.ButtonBase(c.Key(key)).Absolute().Left(left).Top(qwNtHitPad - 6.5).Height(22).Radius(11)
		if w > 0 {
			b.Width(w)
		} else {
			b.Padding(0, 8.125)
		}
		v := b.Spring(qwNtShowKey{}, map[bool]float32{true: 1, false: 0}[show], spring)
		if v < 0.01 && !show {
			b.Hidden(true)
			return
		}
		hov, prs := b.Hovered() && show, b.Pressed() && show
		target := float32(1)
		switch {
		case prs:
			target = tapScale
		case hov:
			target = hoverScale
		}
		s := b.Spring(qwNtScaleKey{}, target, spring)
		sc := (0.6 + 0.4*v) * s
		ring := ui.RGBA(0, 0, 0, 0.10)
		if p.Dark {
			ring = ui.RGBA(255, 255, 255, 0.15)
		}
		b.Background(p.Card).Justify(ui.Center).AlignItems(ui.Center).
			Shadow(0, 0, 0, 1, ring).Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.15)).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.10)).
			Opacity(min(max(v, 0), 1)).Scale(sc, sc).Translate(dx*(1-v), 0).Label(label)
		if !show {
			b.PassThrough()
		}
		fg := p.MutedForeground
		if hov {
			fg = p.Foreground
		}
		fg = fadeColor(b, "fg", fg, hoverDuration)
		if b.Clicked() && show {
			fn()
		}
		b.Children(func() {
			if key == "x" {
				ui.Icon(c, qwNtX).Size(9.75, 9.75).TextColor(fg)
			} else {
				ui.Text(c, label).FontSize(10).FontWeight(600).TextColor(fg)
			}
		})
	}
	pill("x", hovered, qwNtHitPad-6.5, 22, 1.05, 0.85, 0, i18n.T("common.dismissNotification", "Dismiss notification"), func() {
		if it != nil {
			a.qwNtDismiss(it, 0)
		}
	})
	pill("clear", hovered && queued, qwNtHitPad+16.25, 0, 1.04, 0.92, -4, i18n.T("common.clearAll", "Clear all"), func() {
		a.qwNtClearAll()
	})
}
