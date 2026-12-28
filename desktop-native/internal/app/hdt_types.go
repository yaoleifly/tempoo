package app

// herdr's terminal screen, remote screen and simulator (H3): the shared
// state. Feeds and live sockets are kept per pane, host and simulator while
// they are built, and a sweeper closes the ones no longer shown.

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdtPane is what the screen views need to know of a pane: H2's chat pane
// selection adapts to it (hdcSel → hdtPane).
type hdtPane struct {
	HostID, HostName string
	// Disconnect, on a computer's screen page, ends the stream and keeps
	// the page (its own button, apart from Back: Discord: Alex).
	Disconnect  func()
	ID          string
	Agent       string
	AgentStatus string
	Remote      bool
	// Scrollback is the lines herdr keeps above the screen (nil unknown).
	Scrollback *int
	Backend    *herdr.Backend
}

func (p *hdtPane) working() bool { return p.AgentStatus == "working" }

// hdtState is one App's screens, remote screens and simulators.
type hdtState struct {
	gen     uint64
	sweep   bool
	asked   uint64 // the window's builds as the last sweep asked for one (hdtLook)
	settled uint64 // and as what a sweep found built was all that shows
	screens map[string]*hdtScreenState
	remotes map[string]*hdtRemoteState
	// selfShield: Alma's window is kept out of captures (hdtShieldSelf).
	selfShield bool
	sims       map[string]*hdtSimState
	// remoteWin is the window each computer's Remote Screen shows alone (a
	// browser a link was opened in there), 0 or absent for the whole
	// screen; remoteOpening is the link being opened there meanwhile.
	remoteWin map[string]int
	// remoteDisplay is the display of each computer picked to show, 0 or
	// absent for its main one.
	remoteDisplay map[string]int
	remoteOpening map[string]string
	// remoteTab is the tab of each computer's Chrome a link opened in when
	// its Chrome Relay is connected: the Remote Browser shows that tab
	// instead of the screen. browsers are those pages while shown.
	remoteTab map[string]int
	browsers  map[string]*hdtBrowserState
	// linksHere are the computers whose Alma can't open links (too old):
	// their links open on this computer, without a trip to their screen.
	linksHere map[string]bool
	// full is the computer whose screen fills the screen, with none of
	// Alma's chrome (hdt_remote_full.go), "" for none; fullKept: the
	// window was full screen before, and stays so after. fullHooked: the
	// window's full-screen changes are watched; fullBar: the way out shows;
	// fullFocus: the picture takes the keys once it draws full screen.
	full       string
	fullKept   bool
	fullHooked bool
	fullBar    bool
	fullFocus  bool

	// Prefs (origin's localStorage keys).
	prefsRead bool
	mode      string  // alma.herdr.screen.width: reflow, original, fit
	size      float32 // alma.herdr.screen.fontSize; 0: Settings → Terminal's (n3b)
	// rightToApp: alma.herdr.screen.rightClickToApp, a right-click goes to
	// a program that takes the mouse, as herdr's "Send right-clicks to pane".
	rightToApp bool
	dock       *hdtDockPref
	dockW      float32

	modeOpen  bool
	modePres  presence
	pickOpen  bool
	pickPres  presence
	hwOpen    bool
	hwPres    presence
	picker    hdtPicker
	dockDrag  float32
	dockDragW float32
}

// hdtDockPref is alma.herdr.simulatorDock.
type hdtDockPref struct {
	Host string `json:"host"`
	UDID string `json:"udid"`
	Name string `json:"name"`
}

// hdtPicker is the simulator list being shown.
type hdtPicker struct {
	host    string
	loading bool
	err     string
	devices []herdr.SimulatorDevice
	// stopping is the devices being shut down from the list.
	stopping map[string]bool
}

const (
	hdtPrefMode  = "alma.herdr.screen.width"
	hdtPrefSize  = "alma.herdr.screen.fontSize"
	hdtPrefRight = "alma.herdr.screen.rightClickToApp"
	hdtPrefDock  = "alma.herdr.simulatorDock"
	hdtPrefDockW = "alma.herdr.simulatorDockWidth"
)

var (
	hdtMu     sync.Mutex
	hdtStates = map[*App]*hdtState{}
)

// hdt is a's state; it is only touched on the UI thread.
func (a *App) hdt() *hdtState {
	hdtMu.Lock()
	defer hdtMu.Unlock()
	s := hdtStates[a]
	if s == nil {
		s = &hdtState{screens: map[string]*hdtScreenState{}, remotes: map[string]*hdtRemoteState{}, sims: map[string]*hdtSimState{},
			remoteWin: map[string]int{}, remoteDisplay: map[string]int{}, remoteOpening: map[string]string{}, linksHere: map[string]bool{},
			remoteTab: map[string]int{}, browsers: map[string]*hdtBrowserState{},
			mode: "reflow", size: 0, dockW: 340}
		hdtStates[a] = s
	}
	if !s.prefsRead {
		s.prefsRead = true
		var m string
		if artPrefGet(hdtPrefMode, &m) && (m == "reflow" || m == "original" || m == "fit") {
			s.mode = m
		}
		var f float64
		if artPrefGet(hdtPrefSize, &f) && f >= 8 && f <= n3bSizeMax {
			s.size = float32(f)
		}
		var rc bool
		if artPrefGet(hdtPrefRight, &rc) {
			s.rightToApp = rc
		}
		var d hdtDockPref
		if artPrefGet(hdtPrefDock, &d) && d.Host != "" && d.UDID != "" {
			s.dock = &d
		}
		if artPrefGet(hdtPrefDockW, &f) && f > 0 {
			s.dockW = hdtClamp(float32(f), 220, 760)
		}
	}
	return s
}

// hdtStartSweep closes, every few seconds, what the window no longer
// shows (hdtLook).
func (a *App) hdtStartSweep() {
	s := a.hdt()
	if s.sweep || (a.win == nil && a.post == nil) {
		return
	}
	s.sweep = true
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		remotes := true
		for range t.C {
			// Asked here, off the UI's turn: the window answers on the
			// main thread. Only another computer's screen wants to know.
			hidden := remotes && a.win != nil && a.win.IsMinimized()
			done := make(chan bool, 1)
			a.onUI(func() {
				remotes = len(s.remotes) > 0
				done <- a.hdtLook(hidden)
			})
			if !<-done {
				return
			}
		}
	}()
}

// hdtLook is one turn of the sweep; false when nothing is left to watch.
//
// What shows is what the window's latest build built. A terminal and a
// live picture draw what comes without a build, so a window can go
// without one for long: a sweep asks for one, closes at the next what that
// one left out, and then has nothing to ask until the window builds again
// of itself. It used to ask at every turn, a whole window built every five
// seconds for a terminal that stood still (postmortem 660). A window no
// one can see builds nothing when asked, and what it showed closes.
func (a *App) hdtLook(hidden bool) bool {
	s := a.hdt()
	w := &a.rcRoot().looks
	built := w.builds.Load()
	if !w.services.Occluded() {
		switch built {
		case s.settled:
			return a.hdtClose(0, hidden)
		case s.asked + 1: // the one asked for, so it built all that shows
			s.settled = built
			return a.hdtClose(s.gen, hidden)
		}
	}
	s.asked = built
	if !a.hdtSweep(hidden) {
		return false
	}
	a.redrawAll()
	return true
}

// hdtSweep closes what was not built since the last sweep, and starts the
// next; false when nothing is left to watch.
func (a *App) hdtSweep(hidden bool) bool {
	s := a.hdt()
	s.gen++
	return a.hdtClose(s.gen-1, hidden)
}

// hdtClose closes what was last built before gen; false when nothing is
// left to watch.
// hidden: the window is minimized. Windows and Linux go on drawing a
// minimized window, so another computer's screen stays built there; its
// video drops to the background rate until the window comes back, as on
// the phone (starryard: an unwatched remote desktop kept using the
// network).
func (a *App) hdtClose(gen uint64, hidden bool) bool {
	s := a.hdt()
	for k, v := range s.screens {
		if v.seen < gen {
			v.close()
			delete(s.screens, k)
		}
	}
	for k, v := range s.remotes {
		if v.seen < gen {
			v.live.Close()
			delete(s.remotes, k)
			continue
		}
		v.live.SetBackground(hidden)
	}
	if !s.hdtSelfShown() {
		a.hdtShieldSelf(false)
	}
	for k, v := range s.browsers {
		if v.seen < gen {
			v.live.Close()
			delete(s.browsers, k)
		}
	}
	for k, v := range s.sims {
		if v.seen < gen && !v.windowed {
			v.live.Close()
			delete(s.sims, k)
		}
	}
	if len(s.screens)+len(s.remotes)+len(s.browsers)+len(s.sims) == 0 {
		s.sweep = false
		return false
	}
	return true
}

// hdtRedraw is what a feed calls when it changed.
func (a *App) hdtRedraw() { a.update(func() {}) }

func hdtClamp(v, lo, hi float32) float32 { return max(lo, min(hi, v)) }

// hdtDOMKey is a key press in the DOM's terms (KeyboardEvent.key, .code).
func hdtDOMKey(ev ui.InputEvent) herdr.KeyPress {
	k := herdr.KeyPress{Meta: ev.Mods&ui.Super != 0, Ctrl: ev.Mods&ui.Ctrl != 0, Alt: ev.Mods&ui.Alt != 0, Shift: ev.Mods&ui.Shift != 0}
	k.Key = hdtKeyName(ev.Key, ev.Text)
	code := ev.PhysicalKey
	if code == ui.KeyUnknown {
		code = ev.Key
	}
	k.Code = hdtKeyCode(code)
	return k
}

var hdtNamed = map[ui.Key][2]string{
	ui.KeyEnter: {"Enter", "Enter"}, ui.KeyEscape: {"Escape", "Escape"}, ui.KeyBackspace: {"Backspace", "Backspace"},
	ui.KeyTab: {"Tab", "Tab"}, ui.KeySpace: {" ", "Space"}, ui.KeyDelete: {"Delete", "Delete"}, ui.KeyInsert: {"Insert", "Insert"},
	ui.KeyHome: {"Home", "Home"}, ui.KeyEnd: {"End", "End"}, ui.KeyPageUp: {"PageUp", "PageUp"}, ui.KeyPageDown: {"PageDown", "PageDown"},
	ui.KeyLeft: {"ArrowLeft", "ArrowLeft"}, ui.KeyRight: {"ArrowRight", "ArrowRight"}, ui.KeyUp: {"ArrowUp", "ArrowUp"}, ui.KeyDown: {"ArrowDown", "ArrowDown"},
	ui.KeyMinus: {"-", "Minus"}, ui.KeyEqual: {"=", "Equal"}, ui.KeyComma: {",", "Comma"}, ui.KeyPeriod: {".", "Period"},
	ui.KeySlash: {"/", "Slash"}, ui.KeySemicolon: {";", "Semicolon"}, ui.KeyQuote: {"'", "Quote"},
	ui.KeyBracketLeft: {"[", "BracketLeft"}, ui.KeyBracketRight: {"]", "BracketRight"}, ui.KeyBackslash: {"\\", "Backslash"},
	ui.KeyBackquote: {"`", "Backquote"},
}

func hdtKeyName(k ui.Key, text string) string {
	switch {
	case k >= ui.KeyF1 && k <= ui.KeyF12:
		return "F" + itoa(int(k-ui.KeyF1)+1)
	case k >= ui.KeyA && k <= ui.KeyZ:
		if text != "" {
			return text
		}
		return string(rune('a' + int(k-ui.KeyA)))
	case k >= ui.Key0 && k <= ui.Key9:
		if text != "" {
			return text
		}
		return string(rune('0' + int(k-ui.Key0)))
	}
	if n, ok := hdtNamed[k]; ok {
		return n[0]
	}
	return text
}

func hdtKeyCode(k ui.Key) string {
	switch {
	case k >= ui.KeyF1 && k <= ui.KeyF12:
		return "F" + itoa(int(k-ui.KeyF1)+1)
	case k >= ui.KeyA && k <= ui.KeyZ:
		return "Key" + string(rune('A'+int(k-ui.KeyA)))
	case k >= ui.Key0 && k <= ui.Key9:
		return "Digit" + string(rune('0'+int(k-ui.Key0)))
	}
	if n, ok := hdtNamed[k]; ok {
		return n[1]
	}
	return ""
}

// hdtIconLayoutGrid is lucide layout-grid (Android's Recents).
var hdtIconLayoutGrid = lucide(`<rect width="7" height="7" x="3" y="3" rx="1"></rect><rect width="7" height="7" x="14" y="3" rx="1"></rect><rect width="7" height="7" x="14" y="14" rx="1"></rect><rect width="7" height="7" x="3" y="14" rx="1"></rect>`)

// hdtIconPower is lucide power (Shut Down).
var hdtIconPower = lucide(`<path d="M12 2v10"></path><path d="M18.4 6.6a9 9 0 1 1-12.77.04"></path>`)
