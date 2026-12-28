package screenlive

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/iabhost"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Session timings (screen-live.ts).
const (
	liveShotTimeout    = 10 * time.Second
	jpegInterval       = 125 * time.Millisecond
	yieldToAction      = 400 * time.Millisecond
	windowThumbWidth   = 400
	windowProbeWidth   = 32
	errorThrottle      = 2 * time.Second
	pulseEvery         = time.Second
	PhoneSilent        = 20 * time.Second
	// BackgroundPark: a phone in the background this long (the app left
	// open on the Screen page, then switched away or the screen locked)
	// has the Mac's screen captured no more until it comes back. An
	// Android phone keeps its socket in the background, so the Mac went on
	// taking pictures nobody saw and macOS kept showing the screen as
	// shared (Discord: JoeyBase). desktop-native's bridge parks its video
	// capture after as long (slHiddenPark).
	BackgroundPark = 30 * time.Second
	rtcStatsStale      = 8 * time.Second
	rtcDisconnectStale = 4 * time.Second
	rtcConnectStale    = 12 * time.Second
	summaryLogEvery    = 30 * time.Second
	focusPoll          = 1500 * time.Millisecond
	clipboardMaxChars  = 64 * 1024
	clipboardPoll      = time.Second
	clipboardQuiet     = 1500 * time.Millisecond
	lockPoll           = 1500 * time.Millisecond
	unlockMaxFailures  = 3
	unlockCooldown     = 60 * time.Second
	relockGrace        = 30 * time.Second
	relockLeave        = 1500 * time.Millisecond
	FitFirstWait       = 6 * time.Second
)

// Helper is the computer-use helper daemon (computerUseManager): cmd on a
// connection of its own (lane: "" the shared one, "input", "aside",
// "session", "unlock"). Its errors are *HelperError; a cancelled ctx is
// code "aborted".
type Helper interface {
	Call(ctx context.Context, lane, cmd string, args any, timeout time.Duration) (any, error)
}

// Conn is the phone's socket: sends never block (a write queue).
type Conn interface {
	SendText(b []byte)
	SendBinary(b []byte)
	// Buffered is ws.bufferedAmount: bytes queued and not yet written.
	Buffered() int
	// Terminate drops the socket (a phone gone silent).
	Terminate()
}

// Display is one of the native app's displays (the shim's screen.getAllDisplays).
type Display struct {
	ID                   int64
	HasID                bool
	Label                string
	Internal, Primary    bool
	Width, Height, Scale float64
}

// ScreenDisplay is a monitor on the phone's picker.
type ScreenDisplay struct {
	ID                   int64
	Name                 string
	Width, Height, Scale float64
	Primary              bool
}

func (d ScreenDisplay) json() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", d.ID)
	o.Set("name", d.Name)
	o.Set("width", d.Width)
	o.Set("height", d.Height)
	o.Set("scale", d.Scale)
	o.Set("primary", d.Primary)
	return o
}

// shownDisplay is displayInfo's answer.
type shownDisplay struct {
	ID                   int64
	HasID                bool
	Width, Height, Scale float64
}

// Size is a w×h (the phone's points).
type Size struct{ W, H float64 }

// Options are a socket's (its query and the server's settings).
type Options struct {
	DisplayID *int64
	WindowID  *int64
	Fit       *Size
	Ack, Bin  bool
	// RelockWhenPhoneLeaves reads Settings → Remote Access; nil: locked again.
	RelockWhenPhoneLeaves func() (bool, error)
	// IceServers are the TURN servers for the video (nil or none: STUN only).
	IceServers func(ctx context.Context) ([]any, error)
}

// Deps are what a session reaches outside itself; tests fake every one.
type Deps struct {
	Helper Helper
	// HelperAvailable is computerUseManager.isAvailable().
	HelperAvailable func() bool
	// Displays is the native app's display feed (nil before it has said).
	Displays func() []Display
	Now      func() time.Time
	// AfterFunc is time.AfterFunc; the answer stops it.
	AfterFunc func(d time.Duration, f func()) func() bool
	// SinceComputerUseAction is msSinceLastComputerUseAction.
	SinceComputerUseAction func() time.Duration
	ReadClipboard          func(ctx context.Context) (string, bool)
	WriteClipboard         func(ctx context.Context, text string) error
	ClipboardTransient     func() bool
	// ScreenLockSetting is readScreenLockSetting ("off": the Mac never locks itself).
	ScreenLockSetting func(ctx context.Context) string
	ReadFile          func(path string) ([]byte, error)
	RemoveFile        func(path string) error
	TempDir           string
	DryRun            bool
	NoDedup           bool
	// NoWindowsDedup is ALMA_NO_SCREEN_WINDOWS_DEDUP.
	NoWindowsDedup bool
	Logf           func(format string, args ...any)
	// RTC is the native app's video bridge; zero: no video.
	RTC RTCBridge
	// DisplaySource and WindowSource are desktopCapturer's: the bridge's
	// capture id for a display or a window ("": none, or no permission).
	DisplaySource func(ctx context.Context, displayID int64) string
	WindowSource  func(ctx context.Context, windowID int64) string
	// PhoneDisplays is the display at the phone's shape (nil: none).
	PhoneDisplays *PhoneDisplays
	// WindowFits: windows shown alone at the phone's shape (nil: none).
	WindowFits *WindowFits
	// MacChrome: the menu bar and Dock (nil: not a Mac, or a dry run).
	MacChrome *MacChromeControl
	// Privacy: the privacy screen (nil: none here).
	Privacy *PrivacyScreen
	// OwnGrabs: the computer's own app grabs the screen and takes the
	// input ("windows"); "": the Mac's computer-use helper does.
	OwnGrabs string
	// Platform is the host OS reported in status ("darwin", "windows",
	// "linux"); derived from OwnGrabs when empty.
	Platform string
	// Desktop is an optional Linux desktop/compositor hint ("omarchy",
	// "hyprland", "sway", "niri", "gnome", "kde").
	Desktop func() string
	// OpenOwn opens it for a session; nil and the problem when it can't.
	OpenOwn func(ctx context.Context) (*OwnScreen, string)
	// OwnRelock locks the computer again (unless it is locked) once the
	// phone that unlocked it has gone.
	OwnRelock func(ctx context.Context) error

	// KeepDisplayOn keeps the display on, and the computer unlocked with
	// it, until release; called when the first phone opens the screen.
	KeepDisplayOn func() (release func())
}

func (d *Deps) fill() {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.AfterFunc == nil {
		d.AfterFunc = func(dur time.Duration, f func()) func() bool { return time.AfterFunc(dur, f).Stop }
	}
	if d.SinceComputerUseAction == nil {
		d.SinceComputerUseAction = func() time.Duration { return time.Hour }
	}
	if d.HelperAvailable == nil {
		d.HelperAvailable = func() bool { return d.Helper != nil }
	}
	if d.Displays == nil {
		d.Displays = func() []Display { return nil }
	}
	if d.ReadFile == nil {
		d.ReadFile = os.ReadFile
	}
	if d.RemoveFile == nil {
		d.RemoveFile = os.Remove
	}
	if d.TempDir == "" {
		d.TempDir = os.TempDir()
	}
	if d.ReadClipboard == nil {
		d.ReadClipboard = func(context.Context) (string, bool) { return "", false }
	}
	if d.WriteClipboard == nil {
		d.WriteClipboard = func(context.Context, string) error { return errors.New("no clipboard here") }
	}
	if d.ClipboardTransient == nil {
		d.ClipboardTransient = func() bool { return false }
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
}

// timer is one armed AfterFunc; a callback that finds another in its slot
// was cancelled.
type timer struct{ stop func() bool }

func (t *timer) cancel() {
	if t != nil {
		t.stop()
	}
}

type windowInfo struct {
	App, Title, BundleID string
	HasBundleID          bool
	Width, Height        float64
	DisplayID            int64
}

// Hub is what the sessions share (the module's globals in Node): the
// sockets open, the pending re-lock, diagnostics.
type Hub struct {
	mu          sync.Mutex
	d           *Deps
	liveSockets int
	relock      *timer
	// owedRelock: the Mac was unlocked from a phone that has left while
	// another socket was open; it is locked again when the last one goes.
	owedRelock bool
	// awakeRelease lets the display sleep again, once awakeEnd fires (awake.go).
	awakeRelease func()
	awakeEnd     *timer
	// macChromeRestore puts the menu bar and Dock back once the last phone has gone.
	macChromeRestore *timer
	nextID           int
	sessions         map[int]*Session
	events           []diagEvent
	// The Mac's cursor shape, read for the sockets in mouse mode.
	shapeWatchers map[int]func(*jsonx.Object)
	shape         *jsonx.Object
	shapeTimer    *timer
	shapeReading  bool
	shapeFailures int
}

type diagEvent struct {
	At      string
	Session int
	Event   string
}

// NewHub makes the sessions' shared state.
func NewHub(d Deps) *Hub {
	d.fill()
	return &Hub{d: &d, sessions: map[int]*Session{}, shapeWatchers: map[int]func(*jsonx.Object){}}
}

func (h *Hub) noteDiag(event string, session int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, diagEvent{At: h.d.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Session: session, Event: event})
	if len(h.events) > 100 {
		h.events = h.events[1:]
	}
}

// claimPendingRelock: a screen socket opened, a pending re-lock now belongs to it.
func (h *Hub) claimPendingRelock() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.relock == nil {
		return false
	}
	h.relock.cancel()
	h.relock = nil
	return true
}

// notOursToRelockLocked: the computer is locked (again), so an unlock that
// comes after it is not the phone's to undo, on this socket or another.
func (s *Session) notOursToRelockLocked() {
	s.unlockedByPhone = false
	s.hub.mu.Lock()
	s.hub.owedRelock = false
	s.hub.mu.Unlock()
}

func (h *Hub) scheduleRelock(delay time.Duration, relockWhen func() (bool, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.relock.cancel()
	t := &timer{}
	h.relock = t
	t.stop = h.d.AfterFunc(delay, func() {
		h.mu.Lock()
		if h.relock != t {
			h.mu.Unlock()
			return
		}
		h.relock = nil
		live := h.liveSockets
		if live > 0 {
			// A socket opened in the grace without claiming it (it was
			// open before the one that left had closed): it inherits it.
			h.owedRelock = true
		}
		h.mu.Unlock()
		if live > 0 {
			return
		}
		relock := true
		if relockWhen != nil {
			if v, err := relockWhen(); err != nil {
				h.d.Logf("[screen-live] re-lock setting unreadable, locking again: %v", err)
			} else {
				relock = v
			}
		}
		if !relock {
			h.d.Logf(`[screen-live] not re-locking: "Lock the computer again when the phone leaves" is off`)
			return
		}
		ctx := context.Background()
		if h.d.OwnGrabs != "" {
			// Unlocked from the phone through the Alma Screen service:
			// locked again, as a Mac is.
			if h.d.OwnRelock != nil {
				if err := h.d.OwnRelock(ctx); err != nil {
					h.d.Logf("[screen-live] re-lock failed: %v", err)
				}
			}
			return
		}
		if h.d.ScreenLockSetting != nil && h.d.ScreenLockSetting(ctx) == "off" {
			h.d.Logf("[screen-live] not re-locking: this Mac has its lock screen turned off")
			return
		}
		if h.d.Helper == nil {
			return
		}
		st, err := h.d.Helper.Call(ctx, "session", "session_state", jsonx.NewObject(), 3*time.Second)
		if err == nil && !lockedIn(st) {
			_, err = h.d.Helper.Call(ctx, "unlock", "lock_screen", jsonx.NewObject(), 5*time.Second)
		}
		if err != nil {
			h.d.Logf("[screen-live] re-lock failed: %v", err)
		}
	})
}

func lockedIn(v any) bool {
	o, _ := jsonx.AsObject(v)
	return o != nil && o.Val("locked") == true
}

// Session is one phone's /ws/screen (attachScreenLiveSocket), the macOS
// helper's path. Its state sits under mu, as Node's sits on its one
// thread: every callback takes mu, and every helper call is made without it.
type Session struct {
	mu   sync.Mutex
	hub  *Hub
	d    *Deps
	opts Options
	conn Conn
	ctx  context.Context
	stop context.CancelFunc

	id       int
	openedAt time.Time
	closed   bool
	seq      int64
	flow     *FrameFlow

	helper bool
	// ownGrabs: the computer's own app grabs (Deps.OwnGrabs); own is its
	// screen once opened, openProblem why it couldn't be.
	ownGrabs    bool
	own         *OwnScreen
	openProblem string
	// display: the one shown; displays: the phone's picker.
	displayID   *int64
	display     shownDisplay
	displays    []ScreenDisplay
	windowID    *int64
	window      *windowInfo
	locked      bool
	tmpPath     string
	fitFirst    bool
	viewportW   float64
	viewportH   float64
	latestFrame *Frame

	// The pump.
	pump            *timer
	pumpBusy        bool
	captureFailures int
	reportedFailure string
	hasReported     bool
	lastErrorAt     time.Time
	lastSentData    string
	lastSentW       float64
	lastSentH       float64

	// Video.
	rtc               RTCVideo
	rtcArgs           *rtcStartArgs
	rtcCaptures       bool
	rtcConnected      bool
	rtcNative         bool
	rtcGeneration     int
	rtcCursorSent     *bool
	rtcCreatedAt      time.Time
	rtcConnectedAt    time.Time
	rtcDisconnectedAt time.Time
	rtcRebuilds       int
	lastLive          *jsonx.Object
	lastLiveAt        time.Time
	videoView         *VideoView
	videoQuality      *VideoQuality
	videoBackground   bool
	// backgroundAt: when the phone said it went to the background (zero:
	// it is in front).
	backgroundAt time.Time
	// fitReady closes once ?fit='s display is made (or FitFirstWait went by).
	fitReady chan struct{}

	// The display at the phone's shape (phone.go).
	phoneWant  *Size
	phoneShown *VirtualDisplayInfo
	// phoneReclaim asks for the display back when this phone is used
	// after another took it.
	phoneReclaim PhoneDisplayReclaim
	phoneError   string
	beforePhone  *beforePhoneDisplay
	phoneOps     opChain
	// The menu bar and Dock as last read; the privacy screen as last sent.
	macChromeState     *MacChrome
	privacySent        *string
	unsubscribePrivacy func()

	// The pointer.
	phonePointer     bool
	videoHidesCursor bool
	shotsHideCursor  bool
	phoneDrawsSent   *bool

	// Input.
	queue               []func()
	queueBusy           bool
	moveWaiting         *inputSlot
	scrollWait          *scrollStep
	scrollTo            *scrollStep
	lastSeq             float64
	lastInputAt         time.Time
	lastTextAt          time.Time
	pointerAt           [2]float64
	heldButton          string
	heldButtonPos       [2]float64
	heldButtonDisplayID *int64
	heldButtonWindowID  *int64
	heldKeys            map[string]bool
	heldOrder           []string

	// The viewer's own reports.
	viewer        *jsonx.Object
	viewerFreezes float64
	// The viewer's own log lines (viewer_log): when this minute's began,
	// and how many it has had.
	viewerLogAt time.Time
	viewerLogs  int
	heardAt     *time.Time
	pulse       *timer
	summaryAt   time.Time

	unlockedByPhone bool
	leaving         bool
	// timers: the session's other intervals (clipboard, lock, focus).
	timers []*timer

	// Windows (the phone's Control panel and dock).
	windowsListing, lightListing bool
	lastLightWindowsHash         string
	focusSeq                     int
	// The clipboard.
	clipReading bool
	lastClip    *string
	// The keyboard focus.
	focusChecking  bool
	lastFocus      *focusState
	focusFollowups [3]*timer
	// The shown monitor's workspaces (Hyprland, Sway): the phone draws a
	// switcher from them.
	workspaceChecking bool
	lastWorkspaces    string
	// The lock screen.
	lockChecking      bool
	unlocking         bool
	unlockFailures    int
	unlockPausedUntil time.Time
	// The scrollbar under the phone's pointer.
	scroll scrollWatch

	// lockedAtComputer: the capture's own "locked" (the Mac locked at its
	// desk while shown); its message is the status's error.
	lockedAtComputer string
}

// Frame is one JPEG picture (base64).
type Frame struct {
	Data          string
	Width, Height float64
}

// Open starts a session on conn (attachScreenLiveSocket); Message feeds it
// what the phone sends and Close ends it when the socket closes.
func (h *Hub) Open(conn Conn, opts Options) *Session {
	d := h.d
	ctx, cancel := context.WithCancel(context.Background())
	var b [6]byte
	_, _ = rand.Read(b[:])
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	h.mu.Unlock()
	s := &Session{
		hub: h, d: d, opts: opts, conn: conn, ctx: ctx, stop: cancel,
		id: id, openedAt: d.Now(), summaryAt: d.Now(),
		flow:      NewFrameFlow(func() int64 { return d.Now().UnixMilli() }, opts.Ack),
		tmpPath:   filepath.Join(d.TempDir, "alma-screen-"+hex.EncodeToString(b[:])+".jpg"),
		heldKeys:  map[string]bool{},
		pointerAt: [2]float64{0.5, 0.5},
	}
	s.unlockedByPhone = h.claimPendingRelock()
	h.mu.Lock()
	h.liveSockets++
	h.holdAwakeLocked()
	h.sessions[id] = s
	h.macChromeRestore.cancel()
	h.macChromeRestore = nil
	h.mu.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.displayID = opts.DisplayID
	s.display = s.displayInfo(s.displayID)
	// One window is a Mac's and a Windows computer's; Linux shows the display.
	if d.OwnGrabs != "linux" {
		s.windowID = opts.WindowID
	}
	s.ownGrabs = d.OwnGrabs != ""
	s.helper = !s.ownGrabs && d.HelperAvailable()
	if !s.ownGrabs {
		s.readMacChromeLocked()
	}
	s.subscribePrivacyLocked()
	if s.ownGrabs {
		s.openOwnLocked()
	} else if !s.helper {
		s.sendStatusLocked(func(o *jsonx.Object) {
			o.Set("bound", false)
			o.Set("error", "The Alma Computer Use helper is not available")
		})
	} else {
		s.displays = s.macDisplays()
		if s.displayID != nil && !s.listed(*s.displayID) {
			s.displayID = nil
		}
		if s.windowID != nil {
			wid := *s.windowID
			go func() {
				_, err := s.call("input", "focus_window", obj("window_id", wid), 5*time.Second)
				s.mu.Lock()
				defer s.mu.Unlock()
				if err != nil && IsWindowClosed(err) {
					s.windowGoneLocked()
				}
				s.scheduleLocked(0)
			}()
		} else if opts.Fit != nil && d.PhoneDisplays != nil && d.PhoneDisplays.Available() {
			s.beginFitFirstLocked(*opts.Fit)
		} else {
			s.sendStatusLocked(nil)
			s.scheduleLocked(0)
		}
	}
	s.watchClipboardLocked()
	s.watchLockLocked()
	s.watchFocusLocked()
	s.pulse = s.everyLocked(pulseEvery, s.pulseTick)
	return s
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

// call is a helper request for this session (cancelled when it ends).
func (s *Session) call(lane, cmd string, args any, timeout time.Duration) (any, error) {
	if s.d.Helper == nil {
		return nil, &HelperError{Code: "helper_unreachable", Message: "The Alma Computer Use helper is not available"}
	}
	return s.d.Helper.Call(s.ctx, lane, cmd, args, timeout)
}

// afterLocked arms a timer whose callback runs with mu held, unless the
// session has ended or the timer was cancelled meanwhile.
func (s *Session) afterLocked(dur time.Duration, slot **timer, f func()) {
	t := &timer{}
	if slot != nil {
		*slot = t
	}
	t.stop = s.d.AfterFunc(dur, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || (slot != nil && *slot != t) {
			return
		}
		if slot != nil {
			*slot = nil
		}
		f()
	})
}

// everyLocked is setInterval: f runs with mu held every dur until stopped.
func (s *Session) everyLocked(dur time.Duration, f func()) *timer {
	iv := &timer{}
	var arm func()
	var cur *timer
	stopped := false
	arm = func() {
		cur = &timer{}
		c := cur
		c.stop = s.d.AfterFunc(dur, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.closed || stopped || cur != c {
				return
			}
			arm()
			f()
		})
	}
	iv.stop = func() bool {
		stopped = true
		if cur != nil {
			return cur.stop()
		}
		return false
	}
	arm()
	return iv
}

func (s *Session) now() time.Time { return s.d.Now() }

// linuxOwn: a Linux desktop's own screen (linuxscreen).
func (s *Session) linuxOwn() bool { return s.d.OwnGrabs == "linux" }

// notePhoneUnlockLocked: a Linux desktop unlocked just after the phone
// typed into its lock screen (the password, typed blind) was unlocked by
// the phone, so it is locked again when the phone leaves, as a Mac is.
// Windows' lock screen takes no input from the phone without the Alma
// Screen service: someone at the desk unlocked it, and it stays theirs.
func (s *Session) notePhoneUnlockLocked() {
	if s.linuxOwn() && s.now().Sub(s.lastInputAt) < 10*time.Second {
		s.unlockedByPhone = true
	}
}

func (s *Session) sendLocked(o *jsonx.Object) {
	if s.closed {
		return
	}
	s.conn.SendText(jsonx.Marshal(o))
}

func (s *Session) sendErrorLocked(message string, force bool, code string, retryable bool) {
	now := s.now()
	if !force && now.Sub(s.lastErrorAt) < errorThrottle {
		return
	}
	s.lastErrorAt = now
	o := obj("type", "error", "message", message)
	if code != "" {
		o.Set("code", code)
	}
	if retryable {
		o.Set("retryable", true)
	}
	s.sendLocked(o)
}

func (s *Session) mode() string {
	if s.rtcConnected {
		if s.rtcNative {
			return "video"
		}
		return "video-jpeg"
	}
	return "jpeg"
}

// windowMode: one window is shown (behind the lock screen the display is).
func (s *Session) windowMode() bool { return s.windowID != nil && s.window != nil && !s.locked }

func (s *Session) platformName() string {
	if s.d.Platform != "" {
		return s.d.Platform
	}
	switch s.d.OwnGrabs {
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return "darwin"
	}
}

// sendStatusLocked is sendStatus; extra adds (or overrides) keys last.
func (s *Session) sendStatusLocked(extra func(o *jsonx.Object)) {
	if s.fitFirst {
		return
	}
	var win *windowInfo
	if s.windowMode() {
		win = s.window
	}
	shown := s.display
	if win != nil {
		id := win.DisplayID
		shown = s.displayInfo(&id)
	}
	o := obj("type", "status", "bound", s.helper)
	if shown.HasID {
		o.Set("displayId", shown.ID)
	}
	if win != nil {
		o.Set("width", win.Width)
		o.Set("height", win.Height)
	} else {
		o.Set("width", s.display.Width)
		o.Set("height", s.display.Height)
	}
	o.Set("scale", shown.Scale)
	o.Set("mode", s.mode())
	o.Set("locked", s.locked)
	o.Set("platform", s.platformName())
	if s.d.Desktop != nil {
		if desk := s.d.Desktop(); desk != "" {
			o.Set("desktop", desk)
		}
	}
	if len(s.displays) > 0 {
		list := make([]any, len(s.displays))
		for i, d := range s.displays {
			list[i] = d.json()
		}
		o.Set("displays", list)
	}
	if s.windowsListable() {
		o.Set("windows", true)
		o.Set("windowOrb", true)
	}
	if k := s.windowCloseKind(); k != "" {
		o.Set("windowClose", k)
	}
	if s.focusable() {
		o.Set("windowFocus", true)
	}
	if s.displayModesAvailable() {
		o.Set("displayModes", true)
	}
	if win != nil {
		w := obj("id", *s.windowID, "app", win.App, "title", win.Title)
		if win.HasBundleID {
			w.Set("bundleId", win.BundleID)
		}
		o.Set("window", w)
	}
	s.phoneStatusLocked(o)
	if s.ownGrabs {
		o.Set("unlockAtComputer", s.lockedAtComputer != "")
	}
	// Linux's lock screen can't be captured, but keys still reach it: the
	// password typed blind unlocks it. typeUnlock: the phone may send
	// {type:"unlock"} and the password is typed in for it, so it can
	// remember it as for a Mac.
	if s.linuxOwn() && s.lockedAtComputer != "" {
		o.Set("typeToUnlock", true)
		if s.own != nil {
			o.Set("typeUnlock", true)
		}
	}
	if s.lockedAtComputer != "" {
		o.Set("error", s.lockedAtComputer)
	} else if s.openProblem != "" && s.own == nil {
		o.Set("error", s.openProblem)
	}
	if s.privacyOn() {
		state := s.d.Privacy.StateFor(s)
		s.privacySent = &state
		o.Set("privacyScreen", state)
	}
	if extra != nil {
		extra(o)
	}
	s.sendLocked(o)
}

// displayInfo: the display asked for while it exists, else the primary.
func (s *Session) displayInfo(id *int64) shownDisplay {
	// The phone's display, before (and while) the Mac's list has it.
	if pd := s.d.PhoneDisplays; pd != nil && id != nil {
		if p := pd.Current(); p != nil && p.ID == *id {
			scale := p.Scale
			if scale == 0 {
				scale = 2
			}
			return shownDisplay{ID: p.ID, HasID: true, Width: p.Width, Height: p.Height, Scale: scale}
		}
	}
	all := s.d.Displays()
	pick := func(d Display) shownDisplay {
		return shownDisplay{ID: d.ID, HasID: d.HasID, Width: d.Width, Height: d.Height, Scale: d.Scale}
	}
	if len(all) == 0 {
		return shownDisplay{Width: 1920, Height: 1080, Scale: 1}
	}
	if id != nil {
		for _, d := range all {
			if d.HasID && d.ID == *id {
				return pick(d)
			}
		}
	}
	for _, d := range all {
		if d.Primary {
			return pick(d)
		}
	}
	return pick(all[0])
}

// macDisplays: the Mac's displays for the phone's picker.
func (s *Session) macDisplays() []ScreenDisplay {
	all := s.d.Displays()
	if len(all) == 0 {
		return []ScreenDisplay{{Width: 1920, Height: 1080, Scale: 1, Primary: true}}
	}
	primary := s.displayInfo(nil)
	out := make([]ScreenDisplay, 0, len(all))
	// The phone's display is not one to pick.
	if pd := s.d.PhoneDisplays; pd != nil {
		kept := make([]Display, 0, len(all))
		for _, d := range all {
			if !(d.HasID && pd.WasPhoneDisplay(d.ID, d.Label)) {
				kept = append(kept, d)
			}
		}
		all = kept
	}
	for i, d := range all {
		name := d.Label
		if name == "" {
			if d.Internal {
				name = "Built-in Display"
			} else {
				name = fmt.Sprintf("Display %d", i+1)
			}
		}
		scale := d.Scale
		if scale == 0 {
			scale = 1
		}
		out = append(out, ScreenDisplay{ID: d.ID, Name: name, Width: d.Width, Height: d.Height, Scale: scale, Primary: d.HasID && primary.HasID && d.ID == primary.ID})
	}
	return out
}

func (s *Session) listed(id int64) bool {
	for _, d := range s.displays {
		if d.ID == id {
			return true
		}
	}
	return false
}

// noteWindowLocked: where the shown window is now; the phone hears of a change.
func (s *Session) noteWindowLocked(raw any) {
	o, _ := jsonx.AsObject(raw)
	if o == nil {
		return
	}
	next := &windowInfo{
		App: jsonx.ToString(o.Val("app")), Title: jsonx.ToString(o.Val("title")),
		Width: jsRound(num(o.Val("width"))), Height: jsRound(num(o.Val("height"))),
		DisplayID: int64(num(o.Val("displayId"))),
	}
	if b, ok := o.Val("bundleId").(string); ok {
		next.BundleID, next.HasBundleID = b, true
	}
	w := s.window
	changed := w == nil || w.Width != next.Width || w.Height != next.Height || w.Title != next.Title || w.DisplayID != next.DisplayID
	resized := s.rtc != nil
	if w != nil {
		resized = w.Width != next.Width || w.Height != next.Height || w.DisplayID != next.DisplayID
	}
	s.window = next
	if changed {
		s.sendStatusLocked(nil)
	}
	// The video was sized for the window as it was: refit it, or the
	// window is drawn into the old size, top-left, black beside it.
	if resized {
		s.refitVideoLocked(true)
	}
}

// windowGoneLocked: the window is gone, back to the whole display.
func (s *Session) windowGoneLocked() {
	if s.windowID == nil {
		return
	}
	s.d.Logf("[screen-live] window closed, showing the display")
	if s.d.WindowFits != nil {
		wid := *s.windowID
		s.d.WindowFits.Release(s.phoneKey(), &wid)
	}
	s.windowID = nil
	s.window = nil
	// Always a new rtcGeneration, so a startRtc for this window in flight stops too.
	s.stopRtcLocked("closed", nil)
	s.sendStatusLocked(func(o *jsonx.Object) { o.Set("windowClosed", true) })
	// Back on the desktop: at the phone's shape, if the phone asked for it.
	if s.phoneWant != nil && s.phoneShown == nil {
		s.setPhoneDisplayLocked(s.phoneWant, nil)
	}
}

func (s *Session) announceViewportLocked(f *Frame) {
	if f.Width == s.viewportW && f.Height == s.viewportH {
		return
	}
	s.viewportW, s.viewportH = f.Width, f.Height
	s.sendLocked(obj("type", "viewport", "width", f.Width, "height", f.Height))
}

func (s *Session) sendFrameLocked(f *Frame) {
	if s.closed {
		return
	}
	s.announceViewportLocked(f)
	if s.rtcConnected {
		return
	}
	if !s.d.NoDedup && f.Width == s.lastSentW && f.Height == s.lastSentH && f.Data == s.lastSentData {
		return
	}
	if !s.flow.CanSend(s.conn.Buffered()) {
		s.flow.NoteSkipped()
		return
	}
	s.seq++
	s.lastSentData, s.lastSentW, s.lastSentH = f.Data, f.Width, f.Height
	if s.opts.Bin {
		jpeg, err := decodeB64(f.Data)
		if err == nil {
			pkt := EncodeBinaryFrame(s.seq, f.Width, f.Height, jpeg)
			s.flow.NoteSent(s.seq, len(pkt))
			s.conn.SendBinary(pkt)
			return
		}
	}
	s.flow.NoteSent(s.seq, len(f.Data))
	s.sendLocked(obj("type", "frame", "data", f.Data, "width", f.Width, "height", f.Height, "seq", s.seq))
}

func (s *Session) onFrameLocked(f *Frame) {
	s.latestFrame = f
	if s.rtc != nil && !s.rtcNative {
		s.rtc.SendFrame(f.Data, int(f.Width), int(f.Height))
	}
	if s.rtcConnected {
		s.announceViewportLocked(f)
		return
	}
	s.sendFrameLocked(f)
}

// ---- one pointer (screen-cursor.ts) ----

func (s *Session) cursorPlan() CursorPlan {
	return PlanCursor(CursorState{PhonePointer: s.phonePointer, VideoNative: s.rtcConnected && s.rtcNative, VideoHidesCursor: s.videoHidesCursor, ShotsHideCursor: s.shotsHideCursor})
}

func (s *Session) applyCursorPlanLocked() {
	plan := s.cursorPlan()
	if s.phoneDrawsSent == nil || *s.phoneDrawsSent != plan.PhoneDraws {
		v := plan.PhoneDraws
		s.phoneDrawsSent = &v
		s.sendLocked(obj("type", "pointer", "phone", v))
	}
	if s.rtc != nil && s.rtcCaptures && (s.rtcCursorSent == nil || *s.rtcCursorSent != plan.VideoCursor) {
		c := plan.VideoCursor
		s.rtcCursorSent = &c
		s.rtc.Update(iabhost.RTCLimits{Cursor: &c})
	}
}

func (s *Session) noteShotCursorLocked(canHide bool) {
	if canHide == s.shotsHideCursor {
		return
	}
	s.shotsHideCursor = canHide
	s.applyCursorPlanLocked()
}

func num(v any) float64 {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func frac(v any) float64 { return math.Min(1, math.Max(0, num(v))) }

// intID is a JSON number that is an integer (Number.isInteger).
func intID(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	return int64(f), true
}

func errMessage(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}
