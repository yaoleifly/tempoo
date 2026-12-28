package app

// An iOS simulator or Android emulator on another computer, as if it ran
// here (origin herdr/RemoteSimulator.tsx): docked beside the agent chat or
// popped out into a window shaped like the device. The mouse is the finger
// (click taps, drag swipes, a trackpad scroll swipes a list, ⌥ pinches),
// and while it has focus the keyboard is the device's hardware keyboard.

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	hdtSimMoveInterval = time.Second / 60
	hdtSimWheelIdle    = 120 * time.Millisecond
	hdtDockMin         = 220
	hdtDockMax         = 760

	// HID keyboard page usages of the modifiers.
	hdtModCtrl  = 224
	hdtModShift = 225
	hdtModAlt   = 226
	hdtModGUI   = 227
)

// hdtSimState is one simulator while shown, docked or in its window.
type hdtSimState struct {
	pic      hdtPicture
	seen     uint64
	live     *herdr.SimulatorLive
	backend  *herdr.Backend
	udid     string
	windowed bool
	win      *hdtSimWin
	android  bool

	img    ui.ImageSource
	imgSeq uint64
	imgW   float32
	imgH   float32
	vid    hdtVideo

	focused  bool
	focusReq bool
	pasteReq bool
	wasLive  bool
	cursor   *ui.Point
	pairCur  bool
	fingerOn bool
	lastMove time.Time

	// A trackpad scroll as a finger: down where it began, moved, up on idle.
	wheel     *[4]float32 // x0, y0, x, y as fractions
	pair      *[3]float32 // x, y, d: a pinch either side of the pointer
	idle      *time.Timer
	idleSeq   int
	hwOpen    bool
	hwPres    presence
	pickOpen  bool
	pickPres  presence
	picker    hdtPicker
	dragFrom  float32
	dragW     float32
	dragging  bool
	onTop     bool
	frame     bool
	frameHide time.Time
}

func hdtSimKey(hostID, udid string, windowed bool) string {
	k := hostID + "|" + udid
	if windowed {
		k = "w|" + k
	}
	return k
}

func (a *App) hdtSimFor(b *herdr.Backend, udid string, windowed bool) *hdtSimState {
	s := a.hdt()
	key := hdtSimKey(b.HostID, udid, windowed)
	st := s.sims[key]
	if st == nil || st.backend != b {
		if st != nil {
			st.live.Close()
		}
		st = &hdtSimState{backend: b, udid: udid, windowed: windowed, android: herdr.IsAndroidSimulator(udid)}
		st.live = herdr.NewSimulatorLive(b, udid, func() { a.hdtPictureCame(&st.pic, st.said) })
		s.sims[key] = st
	}
	st.seen = s.gen
	a.hdtStartSweep()
	return st
}

// MARK: - Actions

// hdtSimAct presses one of the device's buttons, or saves a screenshot.
func (a *App) hdtSimAct(st *hdtSimState, what, name string) {
	l := st.live
	switch what {
	case "home", "back", "switcher", "lock", "volumeUp", "volumeDown":
		l.Button(what)
	case "rotateLeft":
		l.Rotate("left")
	case "rotateRight":
		l.Rotate("right")
	case "shake":
		l.Shake()
	case "screenshot":
		// origin snapshots the playing video frame first, the still otherwise
		// (videoChanged drops the still once video starts).
		var frame *image.RGBA
		if v, _ := l.VideoFrame(); v != nil {
			frame = &image.RGBA{Pix: append([]byte(nil), v.Pix...), Stride: v.Stride, Rect: v.Rect}
		}
		still := l.State().Still
		if frame == nil && len(still) == 0 {
			return
		}
		go func() {
			var img image.Image = frame
			if frame == nil {
				var err error
				if img, _, err = image.Decode(bytes.NewReader(still)); err != nil {
					a.update(func() { a.showToast(err.Error()) })
					return
				}
			}
			file, err := hdtSaveScreenshot(img, name)
			a.update(func() {
				if err != nil {
					a.showToast(err.Error())
					return
				}
				a.showToast(i18n.T("herdr.simulator.saved", "Screenshot saved to Downloads and copied") + " — " + filepath.Base(file))
			})
		}()
	}
}

// hdtShutdown shuts the simulator udid down on b's computer and closes
// it here, docked or in its window; then runs after (when given).
func (a *App) hdtShutdown(b *herdr.Backend, udid string, after ...func()) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		err := b.ShutdownSimulator(ctx, udid)
		cancel()
		a.update(func() {
			for _, f := range after {
				f()
			}
			if err != nil {
				a.showToast(err.Error())
				return
			}
			s := a.hdt()
			if d := s.dock; d != nil && d.Host == b.HostID && d.UDID == udid {
				a.hdtSetDock(nil)
			}
			if st := s.sims[hdtSimKey(b.HostID, udid, true)]; st != nil && st.win != nil {
				a.hdtCloseSimWin(st.win)
			}
		})
	}()
}

var hdtBadFileChars = lazyre.New(`[/\\:*?"<>|]`)

// hdtSaveScreenshot writes the picture as a PNG to Downloads and puts it on
// the clipboard.
func hdtSaveScreenshot(img image.Image, name string) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	label := name
	if label == "" {
		label = "Simulator"
	}
	label = hdtBadFileChars.ReplaceAllString(label, "-")
	if r := []rune(label); len(r) > 80 {
		label = string(r[:80])
	}
	home, _ := os.UserHomeDir()
	file := filepath.Join(home, "Downloads", label+" "+time.Now().Format("2006-01-02 at 15.04.05")+".png")
	if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	_ = mygo.Clipboard.WriteImage(buf.Bytes())
	return file, nil
}

// hdtSimLocalKey reads a key press as the shortcuts' Mac keys: off macOS
// Ctrl stands for ⌘ and Alt for ⌃, as the labels say (hdtSimKeys).
func hdtSimLocalKey(goos string, k herdr.KeyPress) herdr.KeyPress {
	if goos == "darwin" {
		return k
	}
	k.Meta, k.Ctrl, k.Alt = k.Ctrl, k.Alt, false
	return k
}

// hdtSimKeys is a label's shortcut as this computer types it.
func hdtSimKeys(s string) string {
	if runtime.GOOS == "darwin" {
		return s
	}
	return pcKeyGlyphs(s, "Alt")
}

// hdtSimShortcut is the device's shortcut for a key press, as Simulator.app
// and Android Studio have them; "" for none.
func hdtSimShortcut(k herdr.KeyPress, android bool) string {
	m, c, al, sh := k.Meta, k.Ctrl, k.Alt, k.Shift
	switch {
	case m && sh && k.Code == "KeyH":
		return "home"
	case m && !sh && k.Code == "KeyS":
		return "screenshot"
	case m && !sh && !al && (k.Code == "ArrowLeft" || k.Code == "ArrowRight"):
		if k.Code == "ArrowLeft" {
			return "rotateLeft"
		}
		return "rotateRight"
	case android && m && !sh && !c && !al && (k.Code == "Backspace" || k.Code == "KeyO"):
		if k.Code == "Backspace" {
			return "back"
		}
		return "switcher"
	case !android && m && c && k.Code == "KeyZ":
		return "shake"
	case m && !c && !sh && !al && k.Code == "KeyL":
		return "lock"
	case m && c && (k.Code == "ArrowUp" || k.Code == "ArrowDown"):
		if k.Code == "ArrowUp" {
			return "volumeUp"
		}
		return "volumeDown"
	}
	return ""
}

func hdtSimMods(k herdr.KeyPress) []int {
	var m []int
	if k.Ctrl {
		m = append(m, hdtModCtrl)
	}
	if k.Shift {
		m = append(m, hdtModShift)
	}
	if k.Alt {
		m = append(m, hdtModAlt)
	}
	if k.Meta {
		m = append(m, hdtModGUI)
	}
	return m
}

// MARK: - The screen

// take takes the newest picture of ls.
func (st *hdtSimState) take(ls herdr.SimulatorLiveState) {
	hdtStill(&st.img, &st.imgSeq, &st.imgW, &st.imgH, ls.Still, ls.StillSeq)
	if ls.Video {
		frame, seq := st.live.VideoFrame()
		hdtVideoFrame(&st.vid, &st.img, &st.imgW, &st.imgH, frame, seq)
	}
}

// said is what a view of st is built with but for the picture.
func (st *hdtSimState) said() any { return hdtSimSaid(st.live.State()) }

func hdtSimSaid(ls herdr.SimulatorLiveState) any {
	if ls.Still != nil {
		ls.Still = hdtSomeStill
	}
	ls.StillSeq = 0
	return ls
}

// hdtSimScreen is the device's screen fitted into the box it is given.
func (a *App) hdtSimScreen(c *ui.Context, p *theme.Palette, st *hdtSimState, hostName, name string, onDark bool) ui.Element {
	ls := st.live.State()
	st.take(ls)
	st.pic.built(c, st.img, hdtSimSaid(ls))
	if st.pasteReq {
		st.pasteReq = false
		if t := c.ReadClipboard(); t != "" {
			st.live.Text(t)
		}
	}
	ready := ls.Phase == herdr.SimLive
	if ready && !st.wasLive {
		st.focusReq = true
	}
	st.wasLive = ready
	hasPicture := st.img != nil
	muted := p.MutedForeground
	if onDark {
		muted = ui.RGBA(255, 255, 255, 0.6)
	}
	area := ui.Box(c).Grow(1).FillWidth().MinHeight(0).Justify(ui.Center).AlignItems(ui.Center)
	ab := area.Bounds()
	return area.Children(func() {
		if !hasPicture {
			placeholder := ""
			switch {
			case ls.Phase == herdr.SimGone:
				placeholder = i18n.T("herdr.simulator.gone", "This simulator was shut down.")
			case ls.Phase == herdr.SimError:
				placeholder = ls.Error
				if placeholder == "" {
					placeholder = i18n.T("herdr.simulator.failed", "Can't show the simulator on {{name}}", "name", hostName)
				}
			case ls.Phase == herdr.SimBooting:
				placeholder = i18n.T("herdr.simulator.booting", "Starting the simulator…")
			}
			if placeholder == "" {
				pjSpinner(c, 16.25, muted)
				return
			}
			ui.Column(c).MaxWidth(260).AlignItems(ui.Center).Gap(6.5).Children(func() {
				if ls.Phase == herdr.SimBooting {
					pjSpinner(c, 16.25, muted)
				} else {
					ui.Icon(c, hdtIconSmartphone).Size(19.5, 19.5).TextColor(muted).Opacity(0.7)
				}
				ui.Text(c, placeholder).FontSize(12.5).TextColor(muted).TextAlign(ui.Center)
			})
			return
		}
		w, h := float32(ls.Width), float32(ls.Height)
		if w <= 0 || h <= 0 {
			w, h = st.imgW, st.imgH
		}
		fw, fh := hdtFit(ab.W, ab.H, w, h)
		a.hdtSimSurface(c, p, st, fw, fh, (ab.W-fw)/2, (ab.H-fh)/2, name)
	})
}

func (a *App) hdtSimSurface(c *ui.Context, p *theme.Palette, st *hdtSimState, fw, fh, x, y float32, name string) {
	rad := float32(herdr.ScreenRadius(float64(fw), float64(fh)))
	sf := ui.Box(c).Absolute().Left(x).Top(y).Size(fw, fh).Radius(rad).Clip().Background(ui.RGB(0, 0, 0)).Cursor(ui.CursorNone).
		Focusable().FocusRing(false).InputMethod(true).Label(i18n.T("herdr.simulator.title", "Simulator"))
	if st.focused {
		sf.Shadow(0, 0, 0, 1, p.Foreground.Alpha(0.3))
	} else {
		sf.Shadow(0, 0, 0, 0.5, p.Border)
	}
	sf.Shadow(0, 10, 30, -12, ui.RGBA(0, 0, 0, 0.3))
	if st.focusReq {
		st.focusReq = false
		sf.Focus()
	}
	if focused := sf.Focused(); focused != st.focused {
		st.focused = focused
		c.Invalidate() // the ring, drawn before, says it
	}
	sf.TextCaret(ui.Rect{X: fw / 2, Y: fh / 2, W: 1, H: 16})
	var cur *ui.Point
	if st.cursor != nil {
		cc := *st.cursor
		cur = &cc
	}
	pairCur := st.pairCur
	sf.Draw(func(pt *ui.Painter, r ui.Rect) {
		a.hdtPaintPicture(pt, r, rad, &st.img, func(*ui.Painter) bool {
			w, h := st.imgW, st.imgH
			st.take(st.live.State())
			return st.imgW != w || st.imgH != h
		})
	}).DrawOver(func(pt *ui.Painter, r ui.Rect) {
		if cur == nil {
			return
		}
		// The finger: a faint dot where it would land, and its mirror with ⌥.
		dot := func(x, y float32) {
			d := ui.Rect{X: r.X + x - 11, Y: r.Y + y - 11, W: 22, H: 22}
			pt.Shadow(d, 11, 0, 0, 0, 0.5, ui.RGBA(0, 0, 0, 0.25))
			pt.Fill(d, ui.RGBA(255, 255, 255, 0.25), 11)
			pt.Stroke(d, ui.RGBA(255, 255, 255, 0.5), 11, 1)
		}
		dot(cur.X, cur.Y)
		if pairCur {
			dot(fw-cur.X, fh-cur.Y)
		}
	})
	live := st.live
	at := func(x, y float32) (float64, float64) {
		return hdtFrac(x / max(fw, 1)), hdtFrac(y / max(fh, 1))
	}
	touch := func(phase string, x, y float32, alt bool) {
		fx, fy := at(x, y)
		if alt {
			live.Touch(phase, fx, fy, true, math.Round((1-fx)*10000)/10000, math.Round((1-fy)*10000)/10000)
			return
		}
		live.Touch(phase, fx, fy, false, 0, 0)
	}
	pairAt := func(phase string, q *[3]float32) {
		live.Touch(phase, hdtFrac(q[0]-q[2]), hdtFrac(q[1]-q[2]), true, hdtFrac(q[0]+q[2]), hdtFrac(q[1]+q[2]))
	}
	lift := func() {
		if w := st.wheel; w != nil {
			live.Touch("up", hdtFrac(w[2]), hdtFrac(w[3]), false, 0, 0)
		}
		if q := st.pair; q != nil {
			pairAt("up", q)
		}
		st.wheel, st.pair = nil, nil
	}
	idle := func() {
		st.idleSeq++
		seq := st.idleSeq
		if st.idle != nil {
			st.idle.Stop()
		}
		st.idle = time.AfterFunc(hdtSimWheelIdle, func() {
			a.update(func() {
				if st.idleSeq == seq {
					lift()
				}
			})
		})
	}
	// The window's Escape shortcut would take it first (hdtClaimEscape).
	hdtClaimEscape(sf, sf.Composing(), func(string) { live.Key(herdr.KeyUsage("Escape"), nil) }, "")
	sf.HandleInput(func(ev ui.InputEvent) bool {
		alt := ev.Mods&ui.Alt != 0
		switch ev.Kind {
		case ui.InputPointerDown:
			st.focusReq = true
			if ev.Button != 0 {
				return true
			}
			st.fingerOn = true
			touch("down", ev.X, ev.Y, alt)
			return true
		case ui.InputPointerMove:
			st.cursor, st.pairCur = &ui.Point{X: ev.X, Y: ev.Y}, alt
			if ev.X < 0 || ev.Y < 0 || ev.X > fw || ev.Y > fh {
				if !st.fingerOn {
					st.cursor = nil
				}
			}
			if !st.fingerOn || ev.Time.Sub(st.lastMove) < hdtSimMoveInterval {
				return st.fingerOn
			}
			st.lastMove = ev.Time
			touch("move", ev.X, ev.Y, alt)
			return true
		case ui.InputPointerUp:
			if !st.fingerOn {
				return false
			}
			st.fingerOn = false
			touch("up", ev.X, ev.Y, alt)
			return true
		case ui.InputZoom:
			if st.fingerOn {
				return true
			}
			a.hdtSimPinch(st, ev, at, pairAt, lift, idle, func(q *[3]float32) {
				if ev.Scale > 0 {
					q[2] = hdtClamp(q[2]*ev.Scale, 0.02, 0.45)
				}
			})
			return true
		case ui.InputScroll:
			if st.fingerOn {
				return true
			}
			if ev.Mods&ui.Ctrl != 0 || st.pair != nil {
				a.hdtSimPinch(st, ev, at, pairAt, lift, idle, func(q *[3]float32) {
					q[2] = hdtClamp(q[2]*float32(math.Exp(float64(-ev.DY/100))), 0.02, 0.45)
				})
				return true
			}
			if st.wheel == nil {
				fx, fy := at(ev.X, ev.Y)
				st.wheel = &[4]float32{float32(fx), float32(fy), float32(fx), float32(fy)}
				live.Touch("down", fx, fy, false, 0, 0)
			}
			w := st.wheel
			w[2] -= ev.DX / max(fw, 1)
			w[3] -= ev.DY / max(fh, 1)
			// Off the edge: lift and start over where the scroll began, as a thumb does.
			if w[2] < 0.02 || w[2] > 0.98 || w[3] < 0.02 || w[3] > 0.98 {
				x0, y0 := w[0], w[1]
				w[2], w[3] = hdtClamp(w[2], 0, 1), hdtClamp(w[3], 0, 1)
				lift()
				st.wheel = &[4]float32{x0, y0, x0, y0}
				live.Touch("down", float64(x0), float64(y0), false, 0, 0)
			} else if ev.Time.Sub(st.lastMove) >= hdtSimMoveInterval {
				st.lastMove = ev.Time
				live.Touch("move", hdtFrac(w[2]), hdtFrac(w[3]), false, 0, 0)
			}
			idle()
			return true
		case ui.InputKeyDown:
			if sf.Composing() {
				return false
			}
			k := hdtDOMKey(ev)
			sk := hdtSimLocalKey(runtime.GOOS, k)
			if what := hdtSimShortcut(sk, st.android); what != "" {
				a.hdtSimAct(st, what, name)
				return true
			}
			if sk.Meta && !sk.Shift && k.Code == "KeyV" {
				st.pasteReq = true
				return true
			}
			usage := herdr.KeyUsage(k.Code)
			if usage == 0 {
				return false
			}
			// Plain typing goes as keys too, so the device's own layout and
			// shortcuts behave as on a hardware keyboard.
			live.Key(usage, hdtSimMods(k))
			return true
		case ui.InputText:
			if ev.Text != "" {
				live.Text(ev.Text)
			}
			return true
		case ui.InputCompose:
			return true
		case ui.InputCommand:
			if ev.Text == "paste" || ev.Text == "pasteAndMatchStyle" {
				st.pasteReq = true
				return true
			}
		}
		return false
	})
	if !sf.Hovered() && !st.fingerOn {
		st.cursor = nil
	}
}

// hdtSimPinch is two fingers either side of the pointer, spread by grow.
func (a *App) hdtSimPinch(st *hdtSimState, ev ui.InputEvent, at func(x, y float32) (float64, float64), pairAt func(string, *[3]float32), lift, idle func(), grow func(q *[3]float32)) {
	if st.wheel != nil {
		lift()
	}
	if st.pair == nil {
		fx, fy := at(ev.X, ev.Y)
		st.pair = &[3]float32{float32(fx), float32(fy), 0.08}
		pairAt("down", st.pair)
	}
	grow(st.pair)
	if ev.Time.Sub(st.lastMove) >= hdtSimMoveInterval {
		st.lastMove = ev.Time
		pairAt("move", st.pair)
	}
	idle()
}

// MARK: - Menus

type hdtSimItem struct {
	what  string
	icon  *ui.SVG
	label string
	keys  string
	stay  bool
}

// hdtHardwareMenu is the device's side buttons and its shake (Recents on
// Android); the volume stays open to be pressed again.
func (a *App) hdtHardwareMenu(c *ui.Context, p *theme.Palette, st *hdtSimState, name string, fg, hoverFg, hoverBg ui.Color) {
	trig := z6Title(c, p, hdtGhost(c, hdtIconEllipsis, 19.5, 11.375, radiusMd, fg, hoverFg, hoverBg, i18n.T("herdr.simulator.hardware", "Device buttons"), false), i18n.T("herdr.simulator.hardware", "Device buttons"))
	if trig.Clicked() {
		st.hwOpen = !st.hwOpen
	}
	var items []hdtSimItem
	if st.android {
		items = append(items, hdtSimItem{"switcher", hdtIconLayoutGrid, i18n.T("herdr.simulator.recents", "Recents"), hdtSimKeys("⌘O"), false})
	}
	lock := i18n.T("herdr.simulator.lock", "Lock")
	if st.android {
		lock = i18n.T("herdr.simulator.power", "Power")
	}
	items = append(items,
		hdtSimItem{"lock", hdtIconLock, lock, hdtSimKeys("⌘L"), false},
		hdtSimItem{"volumeUp", hdtIconVolume2, i18n.T("herdr.simulator.volumeUp", "Volume Up"), hdtSimKeys("⌃⌘↑"), true},
		hdtSimItem{"volumeDown", hdtIconVolume1, i18n.T("herdr.simulator.volumeDown", "Volume Down"), hdtSimKeys("⌃⌘↓"), true},
	)
	if !st.android {
		items = append(items, hdtSimItem{"shake", hdtIconVibrate, i18n.T("herdr.simulator.shake", "Shake"), hdtSimKeys("⌃⌘Z"), false})
	}
	hdtPopover(c, p, trig, &st.hwOpen, &st.hwPres, 169, 3.25, true, func(panel ui.Element) {
		ui.Column(c).FillWidth().Children(func() {
			for _, it := range items {
				row := hdtMenuRow(c.Key(it.what), p, it.icon, it.label, func() {
					ui.Text(c, it.keys).FontSize(11).TextColor(p.MutedForeground).Shrink(0)
				})
				if row.Clicked() {
					a.hdtSimAct(st, it.what, name)
					if !it.stay {
						st.hwOpen = false
					}
				}
			}
			ui.Box(c).FillWidth().Height(1).Margin(3.25, -3.25).Background(p.Border)
			if hdtMenuRow(c.Key("shutdown"), p, hdtIconPower, i18n.T("herdr.simulator.shutDown", "Shut Down"), nil).Clicked() {
				st.hwOpen = false
				a.hdtShutdown(st.backend, st.udid)
			}
		})
	})
}

// hdtSimPicker is the simulators the computer can run, by family, under
// trig; onPick takes the one picked.
func (a *App) hdtSimPicker(c *ui.Context, p *theme.Palette, b *herdr.Backend, trig ui.Element, open *bool, pres *presence, pk *hdtPicker, current string, end bool, onPick func(d herdr.SimulatorDevice)) {
	if *open && (pk.host != b.HostID || (!pk.loading && pk.devices == nil && pk.err == "")) {
		*pk = hdtPicker{host: b.HostID, loading: true}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			list, err := b.Simulators(ctx)
			cancel()
			a.update(func() {
				if pk.host != b.HostID {
					return
				}
				pk.loading, pk.devices = false, list
				if err != nil {
					pk.err = err.Error()
				} else if list == nil {
					pk.devices = []herdr.SimulatorDevice{}
				}
			})
		}()
	}
	wasOpen := *open
	hdtPopover(c, p, trig, open, pres, 208, 3.25, end, func(panel ui.Element) {
		// The list runs to the panel's right edge and its rows stop short
		// of the scroll bar's track (the thumb and 6 DIPs), so a running
		// device's Shut Down is not on the track: the pointer on it does
		// not bring the bar up over it, and a click on it is the button's.
		panel.MaxHeight(420).Padding(3.25, 0, 3.25, 3.25)
		ui.Scroll(c).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(0, 11, 0, 0).Children(func() {
				switch {
				case pk.loading:
					ui.Row(c).FillWidth().Justify(ui.Center).Padding(13, 0).Children(func() { pjSpinner(c, 13, p.MutedForeground) })
				case pk.err != "" || len(pk.devices) == 0:
					ui.Text(c, i18n.T("herdr.simulator.none", "No simulators or emulators on this computer. Install Xcode or Android Studio there, or update its Alma.")).
						FontSize(12.5).TextColor(p.MutedForeground).Padding(9.75)
				default:
					anyBooted := false
					for _, d := range pk.devices {
						anyBooted = anyBooted || d.State == "Booted"
					}
					for _, fam := range [...]string{"iPhone", "iPad", "Android", "other"} {
						var list []herdr.SimulatorDevice
						for _, d := range pk.devices {
							f := d.Family
							if f != "iPhone" && f != "iPad" && f != "Android" {
								f = "other"
							}
							if f == fam {
								list = append(list, d)
							}
						}
						if len(list) == 0 {
							continue
						}
						ui.Column(c).FillWidth().Padding(0, 0, 3.25, 0).Key(fam).Children(func() {
							title := fam
							if fam == "other" {
								title = i18n.T("herdr.simulator.other", "Other")
							}
							ui.Text(c, title).FontSize(11).FontWeight(500).LineHeight(1.4).TextColor(p.MutedForeground).Padding(4.875, 6.5, 3.25, 6.5)
							for _, d := range list {
								rt := hdtRuntimePrefix.ReplaceAllString(d.Runtime, "")
								booted := d.State == "Booted"
								ui.Row(c).Key(d.UDID).FillWidth().Gap(1.625).AlignItems(ui.Center).Children(func() {
									row := hdtPickRow(c, p, d.Name, func() {
										ui.Text(c, rt).FontSize(11).TextColor(p.MutedForeground).Shrink(0)
										switch {
										case d.UDID == current:
											ui.Icon(c, hdtIconCheck).Size(11.375, 11.375).TextColor(p.Foreground).Shrink(0)
										case d.State == "Booted":
											// Circle size-2: a 6.5 DIP box, the dot 20/24 of it.
											ui.Box(c).Size(6.5, 6.5).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).
												Label(i18n.T("herdr.simulator.running", "Running")).Children(func() {
												ui.Box(c).Size(5.4, 5.4).Radius(999).Background(ui.RGB(0x22, 0xc5, 0x5e))
											})
										default:
											ui.Box(c).Size(11.375, 11.375).Shrink(0)
										}
									}).Grow(1).MinWidth(0)
									if row.Clicked() {
										*open = false
										onPick(d)
									}
									if !booted {
										if anyBooted { // the runtimes line up with the running ones'
											ui.Box(c).Size(22.75, 22.75).Shrink(0)
										}
										return
									}
									// A running device shuts down from here, as on the phone.
									if pk.stopping[d.UDID] {
										ui.Box(c).Size(22.75, 22.75).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() { pjSpinner(c, 11.375, p.MutedForeground) })
										return
									}
									label := i18n.T("herdr.simulator.shutDown", "Shut Down")
									if z6Title(c, p, hdtGhost(c, hdtIconPower, 22.75, 11.375, radiusMd, p.MutedForeground, p.Foreground, p.Muted, label, false).Key("off"), label).Clicked() {
										if pk.stopping == nil {
											pk.stopping = map[string]bool{}
										}
										pk.stopping[d.UDID] = true
										udid := d.UDID
										a.hdtShutdown(b, udid, func() {
											if pk.host == b.HostID {
												delete(pk.stopping, udid)
												pk.devices, pk.err = nil, "" // read the list again
											}
										})
									}
								})
							}
						})
					}
				}
			})
		})
	})
	if wasOpen && !*open {
		*pk = hdtPicker{} // read again next time
	}
}

var hdtRuntimePrefix = lazyre.New(`^(iOS|Android)\s*`)

// hdtPickRow is a SimulatorPicker device button: a plain <button>, so its
// 13px text takes the body's 1.4 line height (27.9 DIPs a row), not a
// menu item's 1.5.
func hdtPickRow(c *ui.Context, p *theme.Palette, label string, trail func()) ui.Element {
	b := ui.ButtonBase(c).Gap(6.5).Padding(4.875, 6.5).Radius(radiusMd).AlignItems(ui.Center).Label(label)
	if b.Hovered() {
		b.Background(p.Muted)
	}
	return b.Children(func() {
		ui.Text(c, label).FontSize(13).LineHeight(1.4).TextColor(p.PopoverForeground).Grow(1).Shrink(1).MinWidth(0).
			TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
		trail()
	})
}

// MARK: - The header button

// hdtSimulatorButton is the pane header's button: pick a simulator on the
// pane's computer to dock, or bring this Mac's Simulator.app forward.
func (a *App) hdtSimulatorButton(c *ui.Context, p *theme.Palette, pane *hdtPane) ui.Element {
	s := a.hdt()
	if !a.featOn(featSimulator) && (s.dock == nil || s.dock.Host != pane.HostID) { // features_shown.go
		return ui.Element{}
	}
	if !pane.Remote {
		if runtime.GOOS != "darwin" {
			return ui.Element{}
		}
		b := hdtGhost(c, hdtIconSmartphone, 26, 13, radiusMd, p.MutedForeground, p.Foreground, p.Muted, i18n.T("herdr.simulator.openLocal", "Open Simulator"), false).
			Margin(0, -4.875, 0, 0)
		if b.Clicked() {
			go func() { _ = exec.Command("open", "-a", "Simulator").Run() }()
		}
		return b
	}
	open := s.dock != nil && s.dock.Host == pane.HostID
	fg := p.MutedForeground
	if open {
		fg = p.Foreground
	}
	trig := hdtGhost(c, hdtIconSmartphone, 26, 13, radiusMd, fg, p.Foreground, p.Muted, i18n.T("herdr.simulator.open", "Open a simulator or Android emulator on this computer"), false).
		Margin(0, -4.875, 0, 0)
	if trig.Clicked() {
		s.pickOpen = !s.pickOpen
	}
	current := ""
	if open {
		current = s.dock.UDID
	}
	a.hdtSimPicker(c, p, pane.Backend, trig, &s.pickOpen, &s.pickPres, &s.picker, current, true, func(d herdr.SimulatorDevice) {
		a.hdtSetDock(&hdtDockPref{Host: pane.HostID, UDID: d.UDID, Name: d.Name})
	})
	return trig
}

func (a *App) hdtSetDock(d *hdtDockPref) {
	s := a.hdt()
	s.dock = d
	if d == nil {
		artPrefSet(hdtPrefDock, nil)
		return
	}
	artPrefSet(hdtPrefDock, d)
}

// MARK: - The dock

// hdtSimulatorDock is the docked simulator beside the agent chat, when one
// is docked for the pane's computer; it draws nothing otherwise.
func (a *App) hdtSimulatorDock(c *ui.Context, p *theme.Palette, pane *hdtPane) {
	s := a.hdt()
	d := s.dock
	if d == nil || d.Host != pane.HostID || pane.Backend == nil {
		return
	}
	st := a.hdtSimFor(pane.Backend, d.UDID, false)
	ls := st.live.State()
	name := ls.Name
	if name == "" {
		name = d.Name
	}
	if name == "" {
		name = i18n.T("herdr.simulator.title", "Simulator")
	}
	w := s.dockW
	if st.dragging {
		w = st.dragW
	}
	ui.Column(c).Key("hdt-dock-"+d.UDID).Width(w).FillHeight().Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(p.Border.Alpha(0.6)).Children(func() {
		// The resize edge.
		edge := ui.Box(c).Absolute().Top(0).Bottom(0).Left(-3).Width(6).Cursor(ui.CursorResizeColumn).
			Label(i18n.T("herdr.simulator.resize", "Resize"))
		if edge.Hovered() || st.dragging {
			edge.Background(p.Foreground.Alpha(0.1))
		}
		// Dragged, not HandleInput: a handler that reads the edge's place
		// holds an element from a finished pass (nil in a release build, so
		// the dock never moved).
		if dx, _, ok := edge.Dragged(); ok {
			if !st.dragging {
				st.dragging, st.dragFrom, st.dragW = true, 0, s.dockW
			}
			st.dragFrom += dx
			st.dragW = hdtClamp(s.dockW-st.dragFrom, hdtDockMin, hdtDockMax)
		}
		if _, _, ended := edge.DragEnded(); ended && st.dragging {
			st.dragging = false
			s.dockW = st.dragW
			artPrefSet(hdtPrefDockW, s.dockW)
		}
		// The header: its buttons never take the keyboard from the device.
		ui.Row(c).Height(39).Shrink(0).AlignItems(ui.Center).Gap(3.25).Padding(0, 8.125, 0, 9.75).Children(func() {
			tb := ui.ButtonBase(c).MinWidth(0).Shrink(1).Margin(0, 0, 0, -3.25).Padding(3.25, 4.875).Radius(radiusMd).Label(name)
			if tb.Hovered() {
				tb.Background(rowHover(p))
			}
			tb.Children(func() {
				ui.Text(c, name).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).MaxLines(1)
			})
			if tb.Clicked() {
				st.pickOpen = !st.pickOpen
			}
			a.hdtSimPicker(c, p, pane.Backend, tb, &st.pickOpen, &st.pickPres, &st.picker, d.UDID, false, func(dv herdr.SimulatorDevice) {
				a.hdtSetDock(&hdtDockPref{Host: pane.HostID, UDID: dv.UDID, Name: dv.Name})
			})
			ui.Text(c, pane.HostName).FontSize(12).TextColor(p.MutedForeground).MinWidth(0).Shrink(1).MaxLines(1)
			ui.Box(c).Grow(1)
			a.hdtSimBar(c, p, st, name, p.MutedForeground, p.Foreground, p.Muted)
			if z6HdtIconBtn(c, p, hdtIconPictureInPicture2, 11.375, i18n.T("herdr.simulator.popOut", "Pop out")).Clicked() {
				a.hdtPopOutSimulator(pane, d.UDID, name)
				a.hdtSetDock(nil)
			}
			if z6HdtIconBtn(c, p, hdtIconX, 11.375, i18n.T("herdr.simulator.close", "Close")).Clicked() {
				a.hdtSetDock(nil)
			}
		})
		ui.Column(c).Grow(1).FillWidth().MinHeight(0).Padding(0, 9.75, 9.75, 9.75).Children(func() {
			a.hdtSimScreen(c, p, st, pane.HostName, name, false)
		})
	})
}

// hdtSimBar is the device buttons the dock and the window share: back on
// Android, home, screenshot, rotate and the hardware menu.
func (a *App) hdtSimBar(c *ui.Context, p *theme.Palette, st *hdtSimState, name string, fg, hoverFg, hoverBg ui.Color) {
	btn := func(icon *ui.SVG, label, what string) {
		if z6Title(c, p, hdtGhost(c, icon, 19.5, 11.375, radiusMd, fg, hoverFg, hoverBg, label, false).Key(what), label).Clicked() {
			a.hdtSimAct(st, what, name)
		}
	}
	if st.android {
		btn(hdtIconArrowLeft, hdtSimKeys(i18n.T("herdr.simulator.back", "Back (⌘⌫)")), "back")
		btn(hdtIconCircle, i18n.T("herdr.simulator.homeAndroid", "Home"), "home")
	} else {
		btn(hdtIconCircle, hdtSimKeys(i18n.T("herdr.simulator.home", "Home (⌘⇧H)")), "home")
	}
	btn(hdtIconCamera, hdtSimKeys(i18n.T("herdr.simulator.screenshot", "Screenshot (⌘S)")), "screenshot")
	btn(hdtIconRotateCcw, hdtSimKeys(i18n.T("herdr.simulator.rotate", "Rotate (⌘← ⌘→)")), "rotateLeft")
	a.hdtHardwareMenu(c, p, st, name, fg, hoverFg, hoverBg)
}
