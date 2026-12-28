package app

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The guide in the chat for Alma's browser extension: when a turn needed
// the user's own browser and the extension wasn't there, a card under the
// answer takes them through adding it, sees by itself when it connects, and
// lets the chat go on. `alma browser` (bin/alma) prints a line starting
// with one of the codes below; the card shows on that line, under the last
// turn only, and goes with the next message.

const (
	bgdInstall  = "EXTENSION_NOT_INSTALLED"
	bgdAway     = "EXTENSION_AWAY"
	bgdOutdated = "EXTENSION_OUTDATED"
	bgdReady    = "ready"
)

type bgdState struct {
	poll     g5Poller
	status   *api.ChromeRelayStatus
	browsers []bgdBrowser // the most recently used first
	looked   bool
	pick     int

	opened  bool            // the extensions page was opened (or its address copied)
	again   bool            // "Add it again" on a card that thought it installed
	closed  map[string]bool // message ids whose card was put away
	entered map[string]bool // cards that have come in
	turns   map[string]bgdTurn

	panel   *mygo.Window // the folder, floating over the browser
	leaving bool         // it has said it is connected and closes by itself
}

// bgdNeed is the code the chat's last turn stopped on, and the message it
// is in: the last `alma browser` command after the user's last message
// decides, so a turn that got through after all shows nothing.
func bgdNeed(msgs []api.Message, kept map[string]bgdTurn) (code, msgID string) {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.Role() == "user" {
			break
		}
		sig := bgdSig(m)
		k, ok := kept[m.ID]
		if !ok || k.sig != sig {
			k = bgdTurn{sig: sig}
			for j := len(m.Message.Parts) - 1; j >= 0 && !k.decided; j-- {
				k.code, k.decided = bgdPartCode(&m.Message.Parts[j])
			}
			if kept != nil {
				if len(kept) > 200 {
					clear(kept)
				}
				kept[m.ID] = k
			}
		}
		if k.decided {
			if k.code == "" {
				return "", ""
			}
			return k.code, m.ID
		}
	}
	return "", ""
}

// bgdTurn is what a reply said of the browser when it was last read. The
// card is asked for at every frame, and a long turn's scripts and output
// are megabytes to search (#814), so a reply is read again only when one of
// its calls has something new.
type bgdTurn struct {
	sig     uint64
	code    string
	decided bool
}

func bgdSig(m *api.Message) uint64 {
	h := uint64(len(m.Message.Parts))
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if pt.ToolCallID == "" || (len(pt.Output) == 0 && pt.ErrorText == "") {
			continue
		}
		for _, n := range [...]int{i, len(pt.Input), len(pt.Output), len(pt.ErrorText)} {
			h = h*1099511628211 + uint64(n)
		}
	}
	return h
}

// bgdPartCode reads one part: decided when it is a finished call that used
// the user's browser, code when that failed for want of the extension.
func bgdPartCode(pt *api.Part) (code string, decided bool) {
	if pt.ToolCallID == "" || (len(pt.Output) == 0 && pt.ErrorText == "") {
		return "", false
	}
	if strings.HasPrefix(msgToolName(pt), "ChromeRelay") {
		if strings.Contains(pt.ErrorText, "Chrome extension is not connected") || bytes.Contains(pt.Output, []byte("Chrome extension is not connected")) {
			return bgdInstall, true
		}
		return "", true
	}
	if !bytes.Contains(pt.Input, []byte("alma browser ")) {
		return "", false
	}
	if c := bgdLine(pt.ErrorText); c != "" {
		return c, true
	}
	if !bytes.Contains(pt.Output, []byte("EXTENSION_")) {
		return "", true
	}
	// A shell's output is {stdout, stderr}, a string, or an agent's list of
	// content blocks: any string in it.
	var v any
	if json.Unmarshal(pt.Output, &v) != nil {
		return "", true
	}
	return bgdWalk(v, 0), true
}

func bgdWalk(v any, depth int) string {
	if depth > 6 {
		return ""
	}
	switch v := v.(type) {
	case string:
		return bgdLine(v)
	case []any:
		for _, e := range v {
			if c := bgdWalk(e, depth+1); c != "" {
				return c
			}
		}
	case map[string]any:
		for _, e := range v {
			if c := bgdWalk(e, depth+1); c != "" {
				return c
			}
		}
	}
	return ""
}

func bgdLine(s string) string {
	if !strings.Contains(s, "EXTENSION_") {
		return ""
	}
	for l := range strings.Lines(s) {
		for _, c := range []string{bgdInstall, bgdAway, bgdOutdated} {
			if strings.HasPrefix(l, c+": ") {
				return c
			}
		}
	}
	return ""
}

// bgdNow is what the card shows: the live status once it is known, the
// turn's own code until then.
func bgdNow(code string, st *api.ChromeRelayStatus, again bool) string {
	if st != nil {
		switch {
		case st.Outdated:
			return bgdOutdated
		case st.Connected:
			return bgdReady
		case st.Seen:
			code = bgdAway
		default:
			code = bgdInstall
		}
	}
	if again && code == bgdAway {
		return bgdInstall
	}
	return code
}

// bgdSync asks for the status, and once which browsers are here, while a
// card or the panel is on screen.
func (a *App) bgdSync() {
	s, client := &a.bgd, a.client
	every := 2 * time.Second
	if s.status != nil && s.status.Connected && !s.status.Outdated {
		every = 15 * time.Second
	}
	look := !s.looked || len(s.browsers) == 0
	s.poll.poll(a, every, func() func() {
		var found []bgdBrowser
		if look {
			found = bgdFind()
		}
		r, err := client.ChromeRelayStatus(a.ctx)
		return func() {
			if look {
				s.browsers, s.looked = found, true
			}
			if err == nil {
				s.status = r
				a.bgdPanelSync()
			}
		}
	})
}

// bgdBrowserNow is the browser the card speaks of: the one picked, or the
// one the extension was last in.
func (a *App) bgdBrowserNow(state string) (b bgdBrowser, ok bool) {
	s := &a.bgd
	if state != bgdInstall && s.status != nil && s.status.Browser != "" {
		name := bgdName(s.status.Browser)
		for _, b := range s.browsers {
			if b.Name == name {
				return b, true
			}
		}
		return bgdBrowser{Name: name}, false
	}
	if s.pick < len(s.browsers) {
		return s.browsers[s.pick], true
	}
	return bgdBrowser{}, false
}

// browserGuide draws the card for the chat, if its last turn needs it.
func (a *App) browserGuide(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, generating bool, pad ...float32) {
	s := &a.bgd
	if s.turns == nil {
		s.turns = map[string]bgdTurn{}
	}
	code, id := bgdNeed(msgs, s.turns)
	if code == "" || s.closed[id] {
		return
	}
	a.bgdSync()
	state := bgdNow(code, s.status, s.again)
	wrap := ui.Column(c.Key("browser-guide")).Padding(pad...)
	if !s.entered[id] {
		if s.entered == nil {
			s.entered = map[string]bool{}
		}
		s.entered[id] = true
		wrap.Jump(bgdInKey{}, 0)
	}
	if v := wrap.AnimateWith(bgdInKey{}, 1, 260*time.Millisecond, hdcEaseOut); v < 1 {
		wrap.Opacity(v)
		if !c.Preferences().ReduceMotion {
			wrap.Translate(0, 6*(1-v))
		}
	}
	wrap.Children(func() {
		a.bgdCard(c.Key("card"), p, ts, id, state, generating).MaxWidth(468).MinWidth(300)
	})
}

// bgdCard is the guide itself: under message id of a chat, or, with no ts,
// on the extension's settings page, where there is nothing to put off or
// go on with.
func (a *App) bgdCard(c *ui.Context, p *theme.Palette, ts *threadState, id, state string, generating bool) ui.Element {
	return ui.Column(c).Radius(mgCardRadius).Border(1, p.Border).Background(p.Card).Clip().Children(func() {
		a.bgdPicture(c, p, state == bgdReady)
		a.bgdBody(c, p, ts, id, state, generating)
	})
}

type (
	bgdInKey   struct{}
	bgdLiveKey struct{}
)

// bgdPicture says what will happen without a word of explanation: the
// user's own tab stays in front, Alma's sit in a group behind it. The group
// is a sketch until the extension is there.
func (a *App) bgdPicture(c *ui.Context, p *theme.Palette, live bool) {
	line := p.Border
	soft := p.Foreground.Alpha(.08)
	ui.Column(c.Key("picture")).Height(96).FillWidth().Background(p.Muted.Alpha(.5)).BorderWidth(0, 0, 1, 0).BorderColor(lineSoft(p)).
		AlignItems(ui.Center).Justify(ui.End).Clip().Children(func() {
		ui.Column(c.Key("window")).Width(316).Height(76).Radius(10, 10, 0, 0).Background(p.Card).Border(1, line).BorderWidth(1, 1, 0, 1).Clip().Children(func() {
			ui.Row(c.Key("strip")).Height(29).FillWidth().Background(p.Muted).Padding(6, 10, 0, 10).Gap(5).AlignItems(ui.End).Children(func() {
				ui.Row(c.Key("dots")).Gap(4).Padding(0, 5, 9, 0).Children(func() {
					for i := range 3 {
						ui.Box(c.Key(i)).Size(5.5, 5.5).Radius(3).Background(p.Foreground.Alpha(.16))
					}
				})
				ui.Row(c.Key("yours")).Height(23).Padding(0, 11, 0, 9).Gap(6).Radius(7, 7, 0, 0).Background(p.Card).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(8, 8).Radius(4).Background(p.Foreground.Alpha(.28))
					ui.Text(c, i18n.T("browserGuide.yourTab", "Your tab")).FontSize(10.5).LineHeight(1.2).TextColor(p.Foreground).NoWrap()
				})
				g := ui.Row(c.Key("group")).Height(23).Gap(5).Padding(0, 0, 4, 5).AlignItems(ui.Center)
				g.Opacity(.42 + .58*g.AnimateWith(bgdLiveKey{}, boolf(live), 280*time.Millisecond, hdcEaseOut))
				g.Children(func() {
					ui.Box(c.Key("name")).Padding(2, 6).Radius(5).Background(p.Foreground).Children(func() {
						ui.Text(c, "Tempoo").FontSize(9.5).LineHeight(1.25).FontWeight(600).TextColor(p.Card).NoWrap()
					})
					for i := range 2 {
						ui.Column(c.Key("tab" + strconv.Itoa(i))).Width(46).Height(17).Justify(ui.SpaceBetween).Children(func() {
							ui.Row(c).Height(14).Gap(5).Padding(0, 4).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Size(6, 6).Radius(3).Background(p.Foreground.Alpha(.25))
								ui.Box(c).Height(3).Grow(1).Radius(1.5).Background(p.Foreground.Alpha(.16))
							})
							ui.Box(c).Height(1.5).FillWidth().Radius(.75).Background(p.Foreground.Alpha(.75))
						})
					}
				})
			})
			ui.Column(c.Key("page")).Padding(12, 16).Gap(7).Children(func() {
				ui.Box(c).Height(5).Width(118).Radius(2.5).Background(p.Foreground.Alpha(.16))
				ui.Box(c).Height(4).Width(226).Radius(2).Background(soft)
				ui.Box(c).Height(4).Width(184).Radius(2).Background(soft)
			})
		})
	})
}

func (a *App) bgdBody(c *ui.Context, p *theme.Palette, ts *threadState, id, state string, generating bool) {
	s, T := &a.bgd, i18n.T
	b, here := a.bgdBrowserNow(state)
	local := a.ux59Local()
	name := b.Name
	if name == "" {
		name = T("browserGuide.browser", "your browser")
	}
	title, text := T("browserGuide.title", "Let Alma use your browser"), T("browserGuide.lead", "Alma works in a tab group of its own and leaves your tabs alone.")
	switch {
	case state == bgdReady:
		title, text = T("browserGuide.connected", "Connected to {{browser}}", "browser", name), ""
	case !local:
		text = T("browserGuide.elsewhere", "Alma is running on another computer. Open it there to add the browser extension.")
		if h := a.rcHostName(); h != "" {
			text = T("browserGuide.elsewhereNamed", "Alma is running on {{host}}. Open it there to add the browser extension.", "host", h)
		}
	case state == bgdAway:
		title = T("browserGuide.awayTitle", "Open {{browser}} to go on", "browser", name)
		text = T("browserGuide.awayText", "Alma's extension is in it and connects by itself.")
	case state == bgdOutdated:
		title = T("browserGuide.outdatedTitle", "Reload the extension once")
		text = T("browserGuide.outdatedText", "Press the reload button on Alma's card. After that it updates by itself.")
	}
	ui.Column(c.Key("body")).Padding(14, 16, 14, 16).Children(func() {
		ui.Row(c.Key("head")).Gap(8).AlignItems(ui.Center).Children(func() {
			if state == bgdReady {
				ui.Column(c.Key("ok")).Size(18, 18).Shrink(0).Radius(9).Background(p.Foreground).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, siChromeRelayCheck).Size(11, 11).TextColor(p.Card)
				})
			}
			ui.Text(c.Key("title"), title).FontSize(14.5).LineHeight(1.35).FontWeight(600).TextColor(p.Foreground).Shrink(1).MinWidth(0)
		})
		if text != "" {
			ui.Text(c.Key("text"), text).FontSize(textSm).LineHeight(1.5).TextColor(p.MutedForeground).Margin(2, 0, 0, 0)
		}
		if state == bgdInstall && local {
			a.bgdSteps(c, p, b, here)
		}
	})
	ui.Row(c.Key("foot")).BorderWidth(1, 0, 0, 0).BorderColor(lineSoft(p)).Padding(9, 12, 9, 16).Gap(8).AlignItems(ui.Center).Children(func() {
		// Away has Add It Again on the left, and says above that it connects
		// by itself.
		if state == bgdAway && local {
			if g4Btn(c.Key("again"), p, g4B{v: g4Ghost, sm: true, label: T("browserGuide.addAgain", "Add It Again")}).Margin(0, 0, 0, -10).Clicked() {
				s.again = true
			}
		} else if state != bgdReady {
			ic := ui.Icon(c.Key("wait"), siChromeRelayLoaderCircle).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
			ic.Spinning(hdcSpinKey{}, 900*time.Millisecond)
			ui.Text(c.Key("waiting"), T("browserGuide.waiting", "Waiting for the extension…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		}
		ui.Box(c.Key("gap")).Grow(1)
		if ts != nil && g4Btn(c.Key("later"), p, g4B{v: g4Ghost, sm: true, label: T("browserGuide.notNow", "Not Now")}).Clicked() {
			if s.closed == nil {
				s.closed = map[string]bool{}
			}
			s.closed[id] = true
			a.bgdPanelClose()
		}
		switch {
		case state == bgdReady && ts != nil && !generating:
			if g4Btn(c.Key("go"), p, g4B{v: g4Primary, sm: true, label: T("browserGuide.continue", "Continue")}).Clicked() {
				a.bgdPanelClose()
				a.sendTo(ts.id, T("browserGuide.goOn", "The browser extension is connected now. Please go on."))
			}
		case state == bgdAway && here && local:
			if g4Btn(c.Key("open"), p, g4B{v: g4Primary, sm: true, label: T("browserGuide.open", "Open {{browser}}", "browser", name)}).Clicked() {
				go bgdStart(b)
			}
		case state == bgdOutdated && here && local:
			a.bgdOpenButton(c, p, b, g4Primary)
		}
	})
}

// bgdOpenButton opens the browser's extensions page, or, where a browser
// refuses its own pages from outside (everywhere but macOS), copies the
// address and opens the browser to paste it in.
func (a *App) bgdOpenButton(c *ui.Context, p *theme.Palette, b bgdBrowser, v g4BtnV) {
	label := i18n.T("browserGuide.open", "Open {{browser}}", "browser", b.Name)
	if !bgdOpensPages() {
		label = i18n.T("browserGuide.copyOpen", "Copy and Open {{browser}}", "browser", b.Name)
	}
	if g4Btn(c.Key("open"), p, g4B{v: v, sm: true, label: label}).Clicked() {
		if !bgdOpensPages() {
			c.WriteClipboard(b.Page)
		}
		a.bgd.opened = true
		go bgdOpenPage(b)
		if s := a.bgd.status; s != nil && s.ExtensionPath != "" && !s.Outdated {
			a.bgdPanelOpen()
		}
	}
}

func (a *App) bgdSteps(c *ui.Context, p *theme.Palette, b bgdBrowser, here bool) {
	s, T := &a.bgd, i18n.T
	path, pathErr := "", ""
	if s.status != nil {
		path, pathErr = s.status.ExtensionPath, s.status.ExtensionError
	}
	step := func(n int, done bool, label string, right func()) {
		ui.Row(c.Key("step" + strconv.Itoa(n))).Gap(10).MinHeight(28).AlignItems(ui.Center).Children(func() {
			dot := ui.Column(c.Key("n")).Size(20, 20).Shrink(0).Radius(10).AlignItems(ui.Center).Justify(ui.Center)
			if done {
				dot.Background(p.Foreground)
			} else {
				dot.Border(1, p.Border)
			}
			dot.Children(func() {
				if done {
					ui.Icon(c, siChromeRelayCheck).Size(11, 11).TextColor(p.Card)
				} else {
					ui.Text(c, strconv.Itoa(n)).FontSize(10.5).LineHeight(1.2).FontWeight(500).FontFeatures("tnum").TextColor(p.MutedForeground)
				}
			})
			ui.Text(c.Key("label"), label).FontSize(13).LineHeight(1.4).TextColor(p.Foreground).Grow(1).Shrink(1).Basis(0).MinWidth(0)
			right()
		})
	}
	ui.Column(c.Key("steps")).Margin(12, 0, 0, 0).Gap(8).Children(func() {
		switch {
		case !here && s.looked:
			step(1, false, T("browserGuide.noBrowser", "Get Chrome, or another browser built on it"), func() {
				if g4Btn(c.Key("get"), p, g4B{v: g4Primary, sm: true, label: T("browserGuide.getChrome", "Get Chrome")}).Clicked() {
					go openExternal("https://www.google.com/chrome/")
				}
			})
		default:
			label := T("browserGuide.step1", "Open the extensions page")
			if !bgdOpensPages() && b.Page != "" {
				label = T("browserGuide.step1Paste", "Paste {{address}} into the address bar", "address", b.Page)
			}
			step(1, s.opened, label, func() {
				if here {
					v := g4Primary
					if s.opened {
						v = g4Outline
					}
					a.bgdOpenButton(c, p, b, v)
				}
			})
			if len(s.browsers) > 1 {
				a.bgdPicker(c, p)
			}
		}
		step(2, false, T("browserGuide.step2", "Turn on Developer mode, top right"), func() {
			bgdSwitchPic(c, p)
		})
		step(3, false, T("browserGuide.step3", "Drag this folder onto that page"), func() {
			if path != "" {
				l := g4Btn(c.Key("reveal"), p, g4B{v: g4LinkBtn, sm: true, px: 2, label: fileRevealLabel()})
				if l.Clicked() {
					fileReveal(path)
				}
			}
		})
		switch {
		case path != "":
			ui.Row(c.Key("folder")).Padding(0, 0, 2, 30).Children(func() {
				a.bgdFolder(c, p, path)
			})
		case pathErr != "":
			ui.Text(c.Key("folder-err"), pathErr).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).Padding(0, 0, 0, 30).Selectable()
		}
	})
}

// bgdPicker chooses between the browsers found, when there are several.
func (a *App) bgdPicker(c *ui.Context, p *theme.Palette) {
	s := &a.bgd
	ui.Row(c.Key("browsers")).Padding(0, 0, 0, 30).Gap(5).Wrap().Children(func() {
		for i, b := range s.browsers {
			on := i == s.pick
			chip := ui.ButtonBase(c.Key(b.ID)).Height(22).Padding(0, 8).Radius(radiusSm).AlignItems(ui.Center).Label(b.Name).Selected(on)
			bg, fg := ui.Transparent, p.MutedForeground
			if on {
				bg, fg = p.Muted, p.Foreground
			} else if chip.Hovered() {
				fg = p.Foreground
			}
			chip.Background(bg).Transition(colorFade(hoverDuration))
			fg = fadeColor(chip, "fg", fg, hoverDuration)
			chip.Children(func() { ui.Text(c, b.Name).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap() })
			if chip.Clicked() && !on {
				s.pick, s.opened = i, false
			}
		}
	})
}

// bgdSwitchPic is a picture of the page's switch, on: what to look for.
func bgdSwitchPic(c *ui.Context, p *theme.Palette) {
	ui.Row(c.Key("switch")).Width(28).Height(16).Radius(8).Padding(2).Background(p.Foreground).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(12, 12).Radius(6).Background(p.Card)
	})
}

// bgdFolder is the extension's folder, to drag onto the page.
func (a *App) bgdFolder(c *ui.Context, p *theme.Palette, path string) ui.Element {
	tile := ui.Row(c.Key("tile")).Height(38).Gap(9).Padding(0, 12, 0, 10).Radius(9).Border(1, p.Border).AlignItems(ui.Center).Shrink(0).
		Cursor(ui.CursorGrab).Tooltip(path).Label(i18n.T("browserGuide.folder", "Alma's extension folder"))
	bg := p.Card
	if tile.Hovered() {
		bg = p.Muted
	}
	tile.Background(bg).Transition(colorFade(hoverDuration))
	tile.DragDataFrom(func() transfer.Data {
		a.ux59.last = path
		d, err := transfer.FileData(path)
		if err != nil {
			return transfer.Data{}
		}
		return d
	}, transfer.DragOptions{Operations: transfer.Copy})
	tile.Children(func() {
		ui.Icon(c, hdciFolder).Size(16, 16).TextColor(p.Foreground.Alpha(.75)).Shrink(0)
		ui.Text(c, bgdBase(path)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).NoWrap()
		ui.Icon(c, luGripVertical).Size(13, 13).TextColor(p.MutedForeground.Alpha(.7)).Shrink(0).Margin(0, 0, 0, 4)
	})
	return tile
}

// ---- the panel ----

// The browser comes to the front with its extensions page and covers the
// chat, and the folder with it: a small panel keeps the folder over the
// page, and says so when the extension connects.

const (
	bgdPanelW = 480
	bgdPanelH = 76
)

// bgdNewWindow makes the panel (tests see it asked for).
var bgdNewWindow = func(o mygo.WindowOptions) *mygo.Window {
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.NewWindow(o)
}

func (a *App) bgdPanelOpen() {
	s := &a.bgd
	if s.panel != nil && !s.panel.IsDestroyed() {
		s.panel.ShowInactive()
		return
	}
	x, y := 100, 100
	if a.win != nil {
		// Low in the middle of the screen: the page's switch is at its top,
		// and all of the page takes the folder.
		wa := mygo.Screen.DisplayMatching(a.win.Bounds()).WorkArea
		x, y = wa.X+(wa.Width-bgdPanelW)/2, wa.Y+wa.Height-bgdPanelH-56
	}
	w := bgdNewWindow(mygo.WindowOptions{
		Title: "Tempoo", X: x, Y: y, Width: bgdPanelW, Height: bgdPanelH,
		Hidden: true, Frameless: true, Transparent: true, BackgroundColor: "#00000000",
		AlwaysOnTop: true, SkipTaskbar: true, Panel: true, DisableShadow: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true,
		Content: ui.View(a.bgdPanelView),
	})
	if w == nil {
		return
	}
	s.panel, s.leaving = w, false
	w.OnClosed(func() {
		a.update(func() {
			if s.panel == w {
				s.panel = nil
			}
		})
	})
	w.ShowInactive()
}

func (a *App) bgdPanelClose() {
	if w := a.bgd.panel; w != nil {
		a.bgd.panel = nil
		if !w.IsDestroyed() {
			w.Close()
		}
	}
}

// bgdPanelSync redraws the panel for a new status. Once the extension is
// there the panel has done its work, and goes by itself.
func (a *App) bgdPanelSync() {
	w := a.bgd.panel
	if w == nil || w.IsDestroyed() {
		return
	}
	w.Invalidate()
	if st := a.bgd.status; st.Connected && !st.Outdated && !a.bgd.leaving {
		a.bgd.leaving = true
		time.AfterFunc(6*time.Second, func() {
			a.update(func() {
				if a.bgd.panel == w {
					a.bgdPanelClose()
				}
			})
		})
	}
}

func (a *App) bgdPanelView(c *ui.Context) {
	c.Root().Background(ui.Transparent)
	a.bgdSync()
	s, T := &a.bgd, i18n.T
	p := a.palette(c)
	ready := bgdNow(bgdInstall, s.status, true) == bgdReady
	path := ""
	if s.status != nil {
		path = s.status.ExtensionPath
	}
	ui.Box(c).Fill().Padding(6).Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Center).Gap(12).Radius(14).Border(1, p.Border).Background(p.Card).Padding(0, 10, 0, 12).Children(func() {
			if ready {
				ui.Column(c.Key("ok")).Size(22, 22).Shrink(0).Radius(11).Background(p.Foreground).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, siChromeRelayCheck).Size(13, 13).TextColor(p.Card)
				})
				b, _ := a.bgdBrowserNow(bgdReady)
				if b.Name == "" {
					b.Name = T("browserGuide.browser", "your browser")
				}
				ui.Text(c.Key("connected"), T("browserGuide.connected", "Connected to {{browser}}", "browser", b.Name)).FontSize(13).FontWeight(600).LineHeight(1.35).
					TextColor(p.Foreground).Grow(1).Basis(0).MinWidth(0)
				if g4Btn(c.Key("back"), p, g4B{v: g4Primary, sm: true, label: T("browserGuide.back", "Back to Chat")}).Clicked() {
					a.bgdPanelClose()
					if w := a.win; w != nil {
						go func() { w.Show(); w.Focus() }()
					}
				}
				return
			}
			if path != "" {
				a.bgdFolder(c, p, path)
			}
			ui.Column(c.Key("texts")).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, T("browserGuide.panelDrag", "Drag this folder onto the page")).FontSize(13).FontWeight(600).LineHeight(1.35).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				ui.Text(c, T("browserGuide.panelMode", "Turn on Developer mode first, top right")).FontSize(textXs).LineHeight(1.4).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
			})
			if g4Btn(c.Key("close"), p, g4B{v: g4Ghost, sm: true, iconOnly: true, icon: hdciX, tip: T("common.dismiss", "Dismiss")}).Clicked() {
				a.bgdPanelClose()
			}
		})
	})
}
