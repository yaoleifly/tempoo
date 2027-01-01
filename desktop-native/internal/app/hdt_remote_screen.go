package app

// Another computer's whole screen, to watch and drive (origin
// herdr/RemoteScreen.tsx): the mouse clicks, drags and scrolls there, the
// keyboard types there, and what is copied there lands on this clipboard.

import (
	"bytes"
	"image"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdtDragThreshold = 4
	hdtMoveInterval  = 50 * time.Millisecond
)

// hdtRemoteState is one host's screen while shown.
type hdtRemoteState struct {
	pic hdtPicture
	// composing: an input method has marked text on the surface, so keys
	// are its, not the remote's (read in the handler, where the element's
	// Composing can't be).
	composing bool
	seen      uint64
	live      *herdr.ScreenLive
	// self: this computer's own screen, shown on it.
	self    bool
	backend *herdr.Backend
	// window is the window live shows alone, 0 for the whole screen.
	window int
	// display is the display asked for (0: the main one); quality the
	// preset's id.
	display int
	quality string
	stats   hdtRemoteStats

	img    ui.ImageSource
	imgSeq uint64
	imgW   float32
	imgH   float32
	vid    hdtVideo

	// The clipboard there, to put on this one in the next build.
	clip     string
	clipNew  bool
	pasteReq bool
	focusReq bool
	wasLive  bool
	focused  bool

	clickAt  ui.Point
	clicked  bool
	down     bool
	dragging bool
	downAt   ui.Point
	lastMove time.Time
	wheelX   float32
	wheelY   float32
}

// hdtRouteText is how this window reaches pane's computer ("Via relay",
// "Direct over Tailscale"…), "" for this computer or until known.
func (a *App) hdtRouteText(pane *hdtPane) string {
	if !pane.Remote {
		return ""
	}
	hs := a.rcHosts()
	for i := range hs.Hosts {
		if h := &hs.Hosts[i]; h.ID == pane.HostID {
			if look := hdsLookOf(h); look != nil {
				return look.text
			}
		}
	}
	return ""
}

func (a *App) hdtRemoteFor(pane *hdtPane) *hdtRemoteState {
	s := a.hdt()
	st := s.remotes[pane.HostID]
	want, disp := s.remoteWin[pane.HostID], s.remoteDisplay[pane.HostID]
	if st == nil || st.backend != pane.Backend || st.window != want || st.display != disp {
		var stats bool
		if st != nil {
			stats = st.stats.on
			st.live.Close()
		} else {
			stats = artPrefBool(hdtRemoteStatsPref, false)
		}
		q := hdtRemoteQualityID()
		st = &hdtRemoteState{backend: pane.Backend, window: want, display: disp, quality: q, self: !pane.Remote}
		st.stats.on = stats
		st.live = herdr.NewScreenLiveOn(pane.Backend, want, disp, hdtRemoteQuality(q), func() { a.hdtPictureCame(&st.pic, st.said) }, func(text string) {
			a.update(func() { st.clip, st.clipNew = text, true })
		})
		if !st.self {
			st.live.WantPrivacy(artPrefBool(hdtRemotePrivacyPref+pane.HostID, false))
		}
		s.remotes[pane.HostID] = st
	}
	st.seen = s.gen
	if st.self {
		a.hdtShieldSelf(true)
	}
	a.hdtStartSweep()
	return st
}

// hdtShieldSupported: whether this computer's whole screen streams, with
// Alma's window kept out of the capture (hdtShieldSelf). Off on every
// system now, macOS too: a window left out of captures is gone from any
// display that is itself a capture (a DisplayLink dock, AirPlay, a remote
// desktop app), and with it the Back button, so Alma could only be quit
// (Discord: Been, macOS 0.4.1633). Windows took the whole window off the
// screen the same way (Discord: Sloan), and Linux has no way for a window
// to leave the capture. A note stands in for the picture instead. A var
// for the e2e suite, whose "screen" is a fake.
var hdtShieldSupported = false

// hdtSelfMirrors says whether pane's whole screen is this computer's own,
// where Alma's window isn't kept out of the capture: the picture would hold
// the window holding the picture, without end (X: @MindfulReturn, Windows).
// One window alone shows as it is: it isn't the one showing it.
func (a *App) hdtSelfMirrors(pane *hdtPane) bool {
	return !pane.Remote && !hdtShieldSupported && a.hdt().remoteWin[pane.HostID] == 0
}

// hdtShieldSelf keeps Alma's window out of the picture while this
// computer's own screen is shown in it: otherwise the picture holds the
// window holding the picture, a hall of mirrors (X: @Xezn_w). The
// window stays on the screen in front of the user; only captures leave it
// out (sharingType none on macOS). Not on Windows: there the display
// affinity can take the whole window off the screen as well, taskbar
// button and all still there, and the page that would turn it off again
// is inside the window nobody can see any more (Discord: Sloan).
func (a *App) hdtShieldSelf(on bool) {
	s := a.hdt()
	if s.selfShield == on || a.win == nil || !hdtShieldSupported {
		return
	}
	s.selfShield = on
	a.win.SetContentProtection(on)
}

// hdtSelfShown says whether a stream of this computer's own screen is open.
func (s *hdtState) hdtSelfShown() bool {
	for _, v := range s.remotes {
		if v.self {
			return true
		}
	}
	return false
}

// hdtCloseRemote ends host's screen at once, as its page is left: the
// sweep's few seconds would go on capturing a screen nobody looks at.
func (a *App) hdtCloseRemote(hostID string) {
	s := a.hdt()
	if s.full == hostID {
		a.hdtSetFull(hostID, false) // the window comes back with it
	}
	if st := s.remotes[hostID]; st != nil {
		st.live.Close()
		delete(s.remotes, hostID)
	}
	if !s.hdtSelfShown() {
		a.hdtShieldSelf(false)
	}
}

// hdtScreenOpen says whether host's screen is streaming now.
func (a *App) hdtScreenOpen(hostID string) bool {
	return a.hdt().remotes[hostID] != nil
}

// hdtLabelButton is a quiet header button with an icon and its words, for
// an action that should read at a glance (Disconnect, Connect).
func hdtLabelButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, onClick func()) ui.Element {
	b := ui.ButtonBase(c).Height(26).Shrink(0).Gap(5).Radius(radiusMd).Padding(0, 9, 0, 8).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(fg)
		ui.Text(c, label).FontSize(12.5).TextColor(fg).NoWrap()
	})
	if b.Clicked() && onClick != nil {
		onClick()
	}
	return b
}

// hdtStill is the latest still, decoded once per frame from the wire.
// Reuses the existing *ui.Bitmap in place so JPEG fallback keeps a single GPU
// texture instead of allocating a new texture on every frame.
func hdtStill(img *ui.ImageSource, seq *uint64, w, h *float32, still []byte, stillSeq uint64) {
	if stillSeq == *seq || len(still) == 0 {
		return
	}
	*seq = stillSeq
	dec, _, err := image.Decode(bytes.NewReader(still))
	if err != nil {
		if src, serr := ui.DecodeImage(still); serr == nil {
			*img = src
			*w, *h = ui.ImageSize(src)
		}
		return
	}
	if bmp, ok := (*img).(*ui.Bitmap); ok && bmp != nil {
		bmp.Update(dec)
		*w, *h = ui.ImageSize(bmp)
		return
	}
	bmp := ui.NewBitmap(dec)
	*img = bmp
	*w, *h = ui.ImageSize(bmp)
}

// hdtFit fits a w×h picture inside the box, keeping its shape.
func hdtFit(bw, bh, w, h float32) (float32, float32) {
	if w <= 0 || h <= 0 || bw <= 0 || bh <= 0 {
		return 0, 0
	}
	// m2: the box is the element's clientWidth × clientHeight, whole pixels.
	bw, bh = float32(math.Round(float64(bw))), float32(math.Round(float64(bh)))
	sc := min(bw/w, bh/h)
	return float32(math.Floor(float64(w * sc))), float32(math.Floor(float64(h * sc)))
}

func hdtFrac(v float32) float64 {
	return math.Round(float64(hdtClamp(v, 0, 1))*10000) / 10000
}

var hdtRemoteNamed = map[string]string{
	"Enter": "return", "Tab": "tab", "Backspace": "delete", "Delete": "forwarddelete", "Escape": "escape",
	"ArrowLeft": "left", "ArrowRight": "right", "ArrowUp": "up", "ArrowDown": "down",
	"Home": "home", "End": "end", "PageUp": "pageup", "PageDown": "pagedown",
}

var hdtRemoteCodeChars = map[string]string{
	"Space": "space", "Minus": "-", "Equal": "=", "BracketLeft": "[", "BracketRight": "]", "Backslash": "\\",
	"Semicolon": ";", "Quote": "'", "Comma": ",", "Period": ".", "Slash": "/", "Backquote": "`",
}

var (
	hdtRemoteFKey = lazyre.New(`^F([1-9]|1[0-5])$`)
	hdtRemoteCode = lazyre.New(`^(?:Key([A-Z])|Digit([0-9]))$`)
)

// hdtRemoteKeyName is the helper's name for a key press that isn't plain
// typing, like "cmd+shift+left"; "" for typing.
func hdtRemoteKeyName(e herdr.KeyPress) string {
	var mods []string
	for _, m := range [...]struct {
		on   bool
		name string
	}{{e.Meta, "cmd"}, {e.Ctrl, "ctrl"}, {e.Alt, "opt"}, {e.Shift, "shift"}} {
		if m.on {
			mods = append(mods, m.name)
		}
	}
	key, ok := hdtRemoteNamed[e.Key]
	if !ok && hdtRemoteFKey.MatchString(e.Key) {
		key, ok = strings.ToLower(e.Key), true
	}
	if !ok {
		if !e.Meta && !e.Ctrl && !e.Alt {
			return ""
		}
		if m := hdtRemoteCode.FindStringSubmatch(e.Code); m != nil {
			key = strings.ToLower(m[1] + m[2])
		} else {
			key = hdtRemoteCodeChars[e.Code]
		}
		if key == "" {
			return ""
		}
	}
	return strings.Join(append(mods, key), "+")
}

// hdtRemoteHeader builds the 39px header row for Remote Screen and Remote
// Browser views. Under main's topBar, it lifts into the top strip on the
// traffic lights' line (chromeMid) just like hdcHeader, reclaiming the
// otherwise empty titlebar strip above the screen.
func (a *App) hdtRemoteHeader(c *ui.Context, p *theme.Palette) ui.Element {
	padStart, padEnd := float32(14), float32(18)
	head := ui.Row(c.Key("hdt-remote-head")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(6.5)
	if a.cv.barStart > 0 && sbNavInCluster() {
		padStart = max(a.cv.barStart, 14)
		// The right-hand dock only renders while artOwner is non-empty, so on
		// the screen route Windows/Linux window controls stay in the main
		// pane's top-right corner even if a previous chat left artS().open on.
		if a.artS().open && a.artOwner() != "" {
			padEnd = 18
		} else {
			padEnd = a.gwmChromeRightPadding(p.Dark) + 18
		}
		head.Margin(-topBarH+chromeMid-39/2, 0, 0, 0).DragWindow()
	}
	return head.PaddingStart(padStart).PaddingEnd(padEnd)
}

// hdtRemoteScreen is the remote screen page: a header with the way back,
// and the screen fitted below it.
func (a *App) hdtRemoteScreen(c *ui.Context, p *theme.Palette, pane *hdtPane, onBack func()) {
	if link := a.hdt().remoteOpening[pane.HostID]; link != "" {
		a.hdtRemoteOpening(c, p, pane, link, onBack)
		return
	}
	if tab := a.hdt().remoteTab[pane.HostID]; tab > 0 {
		a.hdtRemoteBrowser(c, p, pane, tab, onBack)
		return
	}
	if a.hdtSelfMirrors(pane) {
		// Nothing is captured: a note in its place.
		if a.hdtScreenOpen(pane.HostID) {
			a.hdtCloseRemote(pane.HostID)
		}
		a.hdtSelfScreenNote(c, p, pane, onBack)
		return
	}
	st, ls := a.hdtRemoteTick(c, pane)
	ready := ls.Phase == herdr.ScreenLivePhase
	hasPicture := st.img != nil
	canFull := ready && hasPicture && !st.self
	if canFull {
		a.hdtFullHook() // the window's own full screen takes the picture
	}
	// F11 only while the picture hasn't the keys: with them it is the
	// remote's, as every other key (a shortcut asked for takes the key
	// first, so it isn't asked for then). macOS: the View menu's ⌃⌘F
	// (hdtFullWindowChanged).
	if canFull && !st.focused && runtime.GOOS != "darwin" && c.Shortcut(0, ui.KeyF11) {
		a.hdtSetFull(pane.HostID, true)
	}

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		// The header.
		a.hdtRemoteHeader(c, p).Children(func() {
			back := hdtGhost(c, hdtIconChevronLeft, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, i18n.T("common.back", "Back"), false)
			if back.Clicked() && onBack != nil {
				onBack()
			}
			ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Text(c, pane.HostName).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).MaxLines(1)
				ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
				title := i18n.T("herdr.remoteScreen.title", "Remote Screen")
				if w := ls.Window; w != nil && st.window != 0 {
					title = w.Title
					if title == "" {
						title = w.App
					}
				}
				ui.Text(c, title).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).
					TextColor(p.Foreground).MaxLines(1).MinWidth(0)
			})
			ui.Box(c).Grow(1)
			if ready && st.window == 0 {
				hdtRemoteWorkspaces(c, p, st, ls)
			}
			if st.window != 0 {
				// One window shows: the way out to the whole screen.
				tip := i18n.T("herdr.remoteBrowser.wholeScreen", "Show the whole screen")
				whole := z6Title(c, p, hdtGhost(c, hdtIconMonitor, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, tip, false), tip)
				if whole.Clicked() {
					delete(a.hdt().remoteWin, pane.HostID)
				}
			}
			if ready && st.stats.on && hasPicture {
				ui.Text(c, hdtRemoteStatsText(st, ls, a.hdtRouteText(pane))).FontSize(11.5).TextColor(p.MutedForeground).Shrink(0).MaxLines(1)
			} else if ready && !st.self {
				// This computer's own screen is only watched (hdtRemoteInput).
				t := i18n.T("herdr.remoteScreen.clickToControl", "Click to control")
				if st.focused {
					t = i18n.T("herdr.remoteScreen.typing", "Typing goes there")
				}
				ui.Text(c, t).FontSize(12).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0)
			}
			status := ""
			switch ls.Phase {
			case herdr.ScreenLivePhase:
				status = i18n.T("herdr.remoteScreen.stills", "Snapshots")
				if ls.Video {
					status = i18n.T("herdr.remoteScreen.video", "Live")
				}
			case herdr.ScreenConnecting:
				status = i18n.T("herdr.empty.connecting", "Connecting…")
			}
			if status != "" {
				ui.Row(c).AlignItems(ui.Center).Gap(4.875).Shrink(0).Children(func() {
					dot := p.Foreground.Alpha(0.2)
					if ready {
						dot = p.Foreground.Alpha(0.5)
					}
					ui.Box(c).Size(6, 6).Radius(999).Background(dot)
					ui.Text(c, status).FontSize(12).TextColor(p.MutedForeground)
				})
			}
			if canFull {
				tip := hdtFullTip(i18n.T("herdr.remoteScreen.fullScreen", "Full Screen"))
				full := z6Title(c, p, hdtGhost(c.Key("full"), apIMaximize, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, tip, false), tip)
				if full.Clicked() {
					a.hdtSetFull(pane.HostID, true)
				}
			}
			if ready {
				a.hdtRemoteMenuButton(c, p, pane, st, ls)
			}
			if pane.Disconnect != nil {
				hdtLabelButton(c.Key("disconnect"), p, hdtIconPower, i18n.T("herdr.remoteScreen.disconnect", "Disconnect"), pane.Disconnect)
			}
		})
		// The screen.
		area := ui.Box(c).Grow(1).FillWidth().MinHeight(0).Padding(0, 18, 18, 18).Justify(ui.Center).AlignItems(ui.Center)
		ab := area.Bounds()
		ab.W, ab.H = max(ab.W-36, 0), max(ab.H-18, 0)
		area.Children(func() {
			switch {
			case ls.Phase == herdr.ScreenUnbound || (ls.Phase == herdr.ScreenError && !hasPicture):
				ui.Column(c).MaxWidth(360).AlignItems(ui.Center).Gap(6.5).Children(func() {
					ui.Icon(c, hdtIconMonitorX).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.7))
					ui.Text(c, i18n.T("herdr.remoteScreen.unavailable", "Can't see {{name}}'s screen", "name", pane.HostName)).
						FontSize(14).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Center)
					detail := ls.Error
					if detail == "" && !pane.Remote {
						detail = i18n.T("herdr.remoteScreen.unavailableDetailHere", "Allow Screen Recording and Accessibility for Alma in System Settings → Privacy & Security.")
					}
					if detail == "" {
						detail = i18n.T("herdr.remoteScreen.unavailableDetail", "Open Alma on that Mac and allow Screen Recording and Accessibility.")
					}
					ui.Text(c, detail).FontSize(12.5).TextColor(p.MutedForeground).TextAlign(ui.Center)
				})
			case !hasPicture:
				pjSpinner(c, 16.25, p.MutedForeground)
			}
			w, h := float32(ls.Width), float32(ls.Height)
			if w <= 0 || h <= 0 {
				w, h = st.imgW, st.imgH
			}
			fw, fh := hdtFit(ab.W, ab.H, w, h)
			if !hasPicture {
				return
			}
			if ab.W <= 0 || ab.H <= 0 {
				// Not laid out yet (back from full screen): the next frame
				// knows its size, even with no new picture to bring one.
				c.Invalidate()
				return
			}
			a.hdtRemoteSurface(c, p, st, fw, fh, 18+(ab.W-fw)/2, (ab.H-fh)/2, false)
		})
	})
}

// take takes the newest picture of ls.
func (st *hdtRemoteState) take(ls herdr.ScreenLiveState, now time.Time) {
	hdtStill(&st.img, &st.imgSeq, &st.imgW, &st.imgH, ls.Still, ls.StillSeq)
	if ls.Video {
		frame, seq := st.live.VideoFrame()
		hdtVideoFrame(&st.vid, &st.img, &st.imgW, &st.imgH, frame, seq)
		st.stats.frame(st.vid.seq, now)
	} else if ls.Still != nil {
		st.stats.frame(ls.StillSeq, now)
	}
}

// said is what a view of st is built with but for the picture.
func (st *hdtRemoteState) said() any { return hdtScreenSaid(st.live.State()) }

func hdtScreenSaid(ls herdr.ScreenLiveState) any {
	if ls.Still != nil {
		ls.Still = hdtSomeStill
	}
	ls.StillSeq = 0
	return ls
}

// hdtRemoteTick is the stream's work each frame, wherever its picture
// shows (the page, or full screen): the latest picture, the clipboard
// both ways, and the keys going there as soon as it shows.
func (a *App) hdtRemoteTick(c *ui.Context, pane *hdtPane) (*hdtRemoteState, herdr.ScreenLiveState) {
	st := a.hdtRemoteFor(pane)
	ls := st.live.State()
	if ls.WindowClosed && st.window != 0 {
		// The browser window closed there: the socket shows the whole
		// screen now, and so does the next one.
		st.window = 0
		delete(a.hdt().remoteWin, pane.HostID)
	}
	st.take(ls, c.Now())
	st.pic.built(c, st.img, hdtScreenSaid(ls))
	if st.clipNew {
		st.clipNew = false
		c.WriteClipboard(st.clip)
	}
	if st.pasteReq {
		st.pasteReq = false
		if t := c.ReadClipboard(); t != "" {
			st.live.Clipboard(t, true)
		} else {
			st.live.Key("cmd+v")
		}
	}
	ready := ls.Phase == herdr.ScreenLivePhase
	if ready && !st.wasLive {
		st.focusReq = true // typing goes there as soon as it shows
	}
	st.wasLive = ready
	return st, ls
}

// hdtSelfScreenNote stands for this computer's own screen where showing
// it would mirror it into itself (hdtSelfMirrors): the header, and what
// it is, with where it can be seen from.
func (a *App) hdtSelfScreenNote(c *ui.Context, p *theme.Palette, pane *hdtPane, onBack func()) {
	ui.Column(c).Fill().MinHeight(0).Children(func() {
		a.hdtRemoteHeader(c, p).Children(func() {
			back := hdtGhost(c, hdtIconChevronLeft, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, i18n.T("common.back", "Back"), false)
			if back.Clicked() && onBack != nil {
				onBack()
			}
			ui.Row(c).MinWidth(0).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Text(c, pane.HostName).FontSize(13).LineHeight(16.25 / 13).TextColor(p.MutedForeground).Shrink(0).MaxLines(1)
				ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
				ui.Text(c, i18n.T("herdr.remoteScreen.title", "Remote Screen")).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).
					TextColor(p.Foreground).MaxLines(1).MinWidth(0)
			})
		})
		ui.Box(c).Grow(1).FillWidth().MinHeight(0).Padding(0, 18, 18, 18).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Column(c).MaxWidth(360).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Icon(c, hdtIconMonitor).Size(19.5, 19.5).TextColor(p.MutedForeground.Alpha(0.7))
				ui.Text(c, i18n.T("herdr.remoteScreen.thisComputer", "This is the computer you're on")).
					FontSize(14).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Center)
				ui.Text(c, i18n.T("herdr.remoteScreen.selfDetail", "Open Alma on your phone or another computer to see and control this screen.")).
					FontSize(12.5).TextColor(p.MutedForeground).TextAlign(ui.Center)
			})
		})
	})
}

// hdtRemoteSurface is the picture, fw×fh at (x, y), that the mouse and
// keyboard drive; full: over the whole screen, square and bare on black.
func (a *App) hdtRemoteSurface(c *ui.Context, p *theme.Palette, st *hdtRemoteState, fw, fh, x, y float32, full bool) {
	var radius float32 = 6
	if full {
		radius = 0
	}
	sf := ui.Box(c).Absolute().Left(x).Top(y).Size(fw, fh).Radius(radius).Clip().Background(ui.RGB(0, 0, 0)).
		Label(i18n.T("herdr.remoteScreen.title", "Remote Screen"))
	if !st.self {
		sf.Focusable().FocusRing(false).InputMethod(true)
	}
	if !st.self && !st.live.State().LocalPointer {
		// That computer's cursor is in the picture and is the pointer:
		// this one's, over it too, would make two.
		sf.Cursor(ui.CursorNone)
	}
	if !full {
		ring := p.Border
		if st.focused {
			ring = p.Foreground.Alpha(0.35)
			sf.Shadow(0, 0, 0, 1, ring)
		} else {
			sf.Shadow(0, 0, 0, 0.5, ring)
		}
		sf.Shadow(0, 10, 30, -12, ui.RGBA(0, 0, 0, 0.25))
	}
	if st.focusReq && !st.self {
		sf.Focus()
	}
	st.focusReq = false
	if focused := !st.self && sf.Focused(); focused != st.focused {
		st.focused = focused
		c.Invalidate() // the toolbar, drawn before, says where typing goes
	}
	caret := ui.Rect{X: fw / 2, Y: fh / 2, W: 1, H: 16}
	if st.clicked {
		caret = ui.Rect{X: st.clickAt.X, Y: st.clickAt.Y - 8, W: 1, H: 16}
	}
	sf.TextCaret(caret)
	sf.Draw(func(pt *ui.Painter, r ui.Rect) {
		a.hdtPaintPicture(pt, r, radius, &st.img, func(pt *ui.Painter) bool {
			w, h, since := st.imgW, st.imgH, st.stats.since
			st.take(st.live.State(), pt.Now())
			return st.imgW != w || st.imgH != h || st.stats.on && st.stats.since != since
		})
	})
	if !st.self {
		hdtClaimEscape(sf, st.composing, st.live.Key, "escape")
		sf.HandleInput(hdtRemoteInput(st, st.live, fw, fh))
	}
}

// hdtClaimEscape gives a bare Escape to the computer there while the
// picture has the keys. The window takes a bare Escape as a shortcut
// (view.go closes the palette, a menu, a mode with it), and a key the
// window claims goes to that shortcut and never reaches HandleInput, so
// Esc pressed on the Remote Screen page never got there (X: @Tomyu_2034).
// The focused surface claims Escape as its own shortcut, as the terminal
// does (hdtScreen): the innermost element around the focus gets it. key is
// the wire's name for it; an input method's marked text keeps its Esc.
func hdtClaimEscape(sf ui.Element, composing bool, send func(string), key string) {
	if sf.Shortcut(0, ui.KeyEscape) && !composing {
		send(key)
	}
}

// hdtRemoteDriver is what the surface drives there (a *herdr.ScreenLive).
type hdtRemoteDriver interface {
	Pointer(action string, x, y float64)
	Scroll(x, y, dx, dy float64)
	Key(key string)
	Text(text string)
}

// hdtRemoteInput turns the surface's input into input there. This
// computer's own screen takes none: a move there warps the real cursor
// to the matching spot, out of the picture, so the mouse could never get
// in (X: @Xezn_w); a click or key would land on Alma's window in front
// and come back as another, without end. It is only watched.
func hdtRemoteInput(st *hdtRemoteState, live hdtRemoteDriver, fw, fh float32) func(ui.InputEvent) bool {
	at := func(x, y float32) (float64, float64) {
		return hdtFrac(x / max(fw, 1)), hdtFrac(y / max(fh, 1))
	}
	return func(ev ui.InputEvent) bool {
		if st.self {
			return false
		}
		switch ev.Kind {
		case ui.InputPointerDown:
			st.clickAt, st.clicked = ui.Point{X: ev.X, Y: ev.Y}, true
			st.focusReq = true
			if ev.Button != 0 {
				return true
			}
			st.down, st.dragging, st.downAt = true, false, ui.Point{X: ev.X, Y: ev.Y}
			return true
		case ui.InputPointerMove:
			if st.down && !st.dragging && math.Hypot(float64(ev.X-st.downAt.X), float64(ev.Y-st.downAt.Y)) > hdtDragThreshold {
				st.dragging = true
				x, y := at(st.downAt.X, st.downAt.Y)
				live.Pointer("down", x, y)
			}
			if ev.Time.Sub(st.lastMove) < hdtMoveInterval {
				return st.down
			}
			st.lastMove = ev.Time
			x, y := at(ev.X, ev.Y)
			live.Pointer("move", x, y)
			return st.down
		case ui.InputPointerUp:
			x, y := at(ev.X, ev.Y)
			if ev.Button == 1 || ev.Button == 2 {
				action := "right"
				if ev.Button == 2 {
					action = "middle"
				}
				live.Pointer(action, x, y)
				return true
			}
			if !st.down {
				return false
			}
			st.down = false
			// The second click of a double is a click too: the far side
			// counts clicks at one spot as the system there does. A
			// "double" here played two more, three in all, and a
			// checkbox ticked twice by a double click came out ticked.
			if st.dragging {
				live.Pointer("up", x, y)
			} else {
				live.Pointer("click", x, y)
			}
			st.dragging = false
			return true
		case ui.InputScroll:
			st.wheelX -= ev.DX
			st.wheelY -= ev.DY
			dx, dy := float32(math.Round(float64(st.wheelX))), float32(math.Round(float64(st.wheelY)))
			st.wheelX -= dx
			st.wheelY -= dy
			if dx != 0 || dy != 0 {
				x, y := at(ev.X, ev.Y)
				live.Scroll(x, y, float64(dx), float64(dy))
			}
			return true
		case ui.InputKeyDown:
			if st.composing {
				return false
			}
			name := hdtRemoteSubstitute(hdtRemoteKeyName(hdtDOMKey(ev)))
			if name == "" {
				return false
			}
			if name == "cmd+v" {
				st.pasteReq = true
				return true
			}
			live.Key(name)
			return true
		case ui.InputText:
			st.composing = false
			if ev.Text != "" {
				live.Text(ev.Text)
			}
			return true
		case ui.InputCompose:
			st.composing = ev.Text != ""
			return true
		case ui.InputCommand:
			if ev.Text == "paste" || ev.Text == "pasteAndMatchStyle" {
				st.pasteReq = true
				return true
			}
		}
		return false
	}
}
