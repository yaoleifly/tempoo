package app

import (
	"fmt"
	"log"
	"runtime/debug"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings in the command palette. A search finds every setting the
// Settings window's own search does, and a row carries the setting's
// control: On or Off, a list, a segmented choice, or a chevron that unfolds
// what does not fit a line (a model, the agents installed). It applies at
// once and the palette stays open, so a setting is changed without leaving
// for the page it lives on (X: @Fei2411). ⌘↵ goes to that page.
//
// The controls are the pages' own (settings_capture.go). They work on the
// Settings window's state, a.sw, which the palette borrows while it shows
// settings and gives back once it is closed (palSettingsRest).

const (
	palSetH       = 34 // a row that may hold a control
	palSetTitled  = 12 // settings found by title, at most
	palSetKeyword = 4  // and by a keyword or their page's name alone
	palCardH      = 44 // a theme card's picture
)

// palToggleAnchor is the row on its page that each of the palette's own
// toggles is: the toggle stands for it.
var palToggleAnchor = map[string]string{
	"general.theme":             "settings-ui-theme",
	"chat.streamResponse":       "settings-chat-streaming",
	"chat.showTokenUsage":       "settings-chat-token-usage",
	"chat.enableMarkdown":       "settings-chat-markdown",
	"chat.infographicEnabled":   "settings-chat-infographic",
	"chat.soundEffects.enabled": "settings-chat-sound-effects",
	"ui.showLineNumbers":        "settings-ui-line-numbers",
	"ui.wordWrap":               "settings-ui-word-wrap",
	"ui.useSystemCaret":         "settings-ui-system-caret",
	"whisper.enabled":           "settings-whisper-enabled",
}

// palSettings is what the palette keeps to show settings.
type palSettings struct {
	borrowed bool                    // a.sw is in use here
	sel      map[string]*selectState // the lists open here, not in the Settings window
	specs    map[string]sRowSpec     // this frame's rows, by anchor
	unfolded map[string]bool         // rows whose lower part shows, by value
	press    string                  // the row whose control Enter presses

	pop     bool // a list was open over the palette in the last frame
	down    bool // the pointer is down on the backdrop
	keep    bool // and closed a list there, not the palette
	over    bool // the pointer is on a row
	typing  bool // the search, or a field, had the focus in the last frame
	refocus bool // the search takes the focus back

	light, soft, dark *theme.Palette // the theme cards'
	cardsKey          string
}

// palSettingAt is where r's setting is: its page and its row there.
func palSettingAt(r palRow) (tab, anchor string) {
	switch r.kind {
	case palDeep:
		tab, anchor = r.deep.tab, deepAnchor(*r.deep)
	case palSetting:
		tab, anchor = r.hit.tab, r.hit.anchor
	case palToggle:
		tab, _, _ = strings.Cut(r.tog.path, ".")
		anchor = palToggleAnchor[r.tog.path]
		if r.tog.path == "general.theme" {
			tab = "ui"
		}
	}
	if tab == "tts" { // Read Aloud is a group of the Voice page
		tab = "whisper"
	}
	return tab, anchor
}

// palInline is whether settings can be changed from the palette: this
// computer's, once they are loaded. Another computer's open on their page.
func (a *App) palInline() bool { return a.rc.parent == nil && a.swTree() != nil }

// palSettingRows are the settings found by query that rows, the palette's
// own toggles and links, do not name already.
func (a *App) palSettingRows(query string, rows []palRow) (out []palRow, score []int) {
	seen := map[string]bool{}
	for _, r := range rows {
		switch r.kind {
		case palNav:
			seen["page:"+r.nav.id], seen[strings.ToLower(r.nav.tr)] = true, true
		case palToggle:
			seen[strings.ToLower(r.tog.tr)] = true
		case palDeep:
			seen[r.deep.id] = true
		}
		if _, anchor := palSettingAt(r); anchor != "" {
			seen[anchor] = true
		}
	}
	a.sw.loadProviders(a) // a provider is found by its name
	titled, keyword := 0, 0
	for _, h := range a.settingsSearch(query) {
		if strings.HasPrefix(h.id, "kb:") || seen[h.id] || h.anchor != "" && seen[h.anchor] || seen[strings.ToLower(h.title)] {
			continue // a shortcut is its action's, which shows the keys itself
		}
		sc := palHit(h.title, h.title, nil, query)
		if sc < 0 || sc >= 5000 {
			sc = 5000
			if keyword++; keyword > palSetKeyword {
				continue
			}
		} else if titled++; titled > palSetTitled {
			continue
		}
		if h.anchor != "" {
			seen[h.anchor] = true
		}
		h := h
		out = append(out, palRow{value: "setting:" + h.id, kind: palSetting, hit: &h})
		score = append(score, sc)
	}
	return out, score
}

// palSettingsN counts what the index reads that loads late.
func (a *App) palSettingsN() int {
	if a.pal.query == "" {
		return 0
	}
	return len(a.sw.providers)<<12 | len(pageState[cronState](&a.sw, "cron").jobs)
}

// palLists puts the palette's open lists in place of the Settings window's
// while the palette draws: the two show the same settings.
func (a *App) palLists() (restore func()) {
	s := &a.pal.set
	if s.sel == nil {
		s.sel = map[string]*selectState{}
	}
	prev := a.sw.sel
	a.sw.sel = s.sel
	return func() { a.sw.sel = prev }
}

// palMenu is the list open over the palette, nil for none.
func (a *App) palMenu() *selectState {
	for _, st := range a.pal.set.sel {
		if st.open {
			return st
		}
	}
	return nil
}

// palMenuOpen is whether a list is open over the palette. The lists are
// the palette's own, so it can ask outside a frame.
func (a *App) palMenuOpen() bool { return a.palMenu() != nil }

// palMenuKey gives k to the open list; Esc closes it, not the palette.
func (a *App) palMenuKey(k ui.TextKey) bool {
	st := a.palMenu()
	if st == nil || k.Mods != 0 {
		return false
	}
	switch k.Key {
	case ui.KeyEscape:
		st.open = false
	case ui.KeyDown:
		st.nav++
	case ui.KeyUp:
		st.nav--
	case ui.KeyEnter:
		st.take = true
	default:
		return false
	}
	return true
}

// palSettingsRead borrows a.sw for the settings among groups and reads
// their rows from their pages.
func (a *App) palSettingsRead(c *ui.Context, p *theme.Palette, groups []palGroup) {
	s := &a.pal.set
	s.specs = nil
	if !a.palInline() {
		return
	}
	found, tabs := false, map[string]bool{}
	for _, g := range groups {
		for _, r := range g.rows {
			tab, anchor := palSettingAt(r)
			found = found || tab != ""
			if anchor != "" && r.kind != palToggle { // a toggle draws its own switch
				tabs[tab] = true
			}
		}
	}
	if !found {
		return
	}
	s.borrowed = true
	a.sw.begin(a.swTree())
	if len(tabs) == 0 {
		return
	}
	a.sw.loadProviders(a)
	s.specs = map[string]sRowSpec{}
	ui.Box(c.Key("palette-settings")).Hidden(true).Children(func() {
		for _, t := range settingsTabs {
			if tabs[t.id] {
				for id, spec := range a.settingsCapture(c, p, t.id) {
					s.specs[id] = spec
				}
			}
		}
	})
}

// palBackdrop is a click beside the palette, which closes it, unless the
// press closed a list open over it.
func (a *App) palBackdrop(back ui.Element) {
	s := &a.pal.set
	if down := back.Pressed(); down != s.down {
		s.down = down
		if down {
			s.keep = s.pop
		}
	}
	if !back.Clicked() {
		return
	}
	if !s.keep && !s.pop {
		a.closePalette()
	}
	s.keep = false
}

// palPops ends a frame: the search has the keys again once a list closed,
// or after a press on a row or its control took them.
func (a *App) palPops(c *ui.Context) {
	s := &a.pal.set
	typing, pop := c.TextFocused(), sPops > 0
	if !pop && (s.pop || s.typing && !typing && s.over) {
		s.refocus = true
		c.After(0)
	}
	s.pop, s.typing = pop, typing
}

// palSettingsSave ends a frame that showed settings: what was changed is
// written, and a control that leads to another page (Manage Providers)
// opens it. tab is a.sw.tab as the frame began.
func (a *App) palSettingsSave(c *ui.Context, tab string) {
	if !a.pal.set.borrowed {
		return
	}
	a.settingsAutosave(c)
	if to := a.sw.tab; to != tab && a.sw.win == nil && a.pal.open {
		a.closePalette()
		a.openSettingsTab(to, "")
	}
}

// palSettingsRest gives a.sw back after the palette closed, once the last
// change is written. A Settings window opened meanwhile keeps it.
func (a *App) palSettingsRest() {
	s, w := &a.pal.set, &a.sw
	if !s.borrowed {
		return
	}
	if a.settingsOpen || w.win != nil || w.opening {
		*s = palSettings{}
		return
	}
	if w.dirty() && w.failed == nil {
		a.saveSettings()
	}
	if w.saving {
		return // its update draws the main window again
	}
	*s = palSettings{}
	a.swClosed()
}

// palSettingOpen goes to r's page, at its row.
func (a *App) palSettingOpen(r palRow) {
	tab, anchor := palSettingAt(r)
	provider := ""
	if r.kind == palSetting {
		provider = r.hit.provider
	}
	rememberQuery(a.pal.query)
	a.closePalette()
	a.openSettingsTab(tab, anchor)
	if provider != "" && a.rc.parent == nil {
		st := pageState[provState](&a.sw, "providers")
		st.active, st.activeInit = provider, true
	}
}

// palSettingSelect is Enter, or a click beside the control: the switch
// flips, the list opens, the lower part unfolds; a setting with none of
// them opens its page, and so does ⌘↵ (page).
func (a *App) palSettingSelect(r palRow, page bool) {
	_, anchor := palSettingAt(r)
	spec, ok := a.pal.set.specs[anchor]
	switch {
	case page || !ok || spec.control == nil && spec.below == nil:
		a.palSettingOpen(r)
	case spec.control != nil:
		a.pal.set.press = r.value
	default:
		a.palUnfold(r)
	}
}

func (a *App) palUnfold(r palRow) {
	s := &a.pal.set
	if s.unfolded == nil {
		s.unfolded = map[string]bool{}
	}
	s.unfolded[r.value] = !s.unfolded[r.value]
}

// palPart draws a part of a row that is the page's code: one that panics
// takes its page out of the palette, not the window down.
func palPart(r palRow, fn func()) {
	defer func() {
		sEnter, sWords = false, false
		if e := recover(); e != nil {
			tab, _ := palSettingAt(r)
			log.Printf("palette: %s: %v\n%s", r.value, e, debug.Stack())
			settingsCaptureBad[tab] = true
		}
	}()
	fn()
}

// palWord is a row's value at its end: a word, as quiet as the icon at the
// other end, and no chip, which is what a shortcut looks like.
func palWord(c *ui.Context, p *theme.Palette, s string, on bool) {
	fg := p.MutedForeground
	if on {
		fg = p.Foreground.Alpha(0.85)
	}
	ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MaxLines(1).Shrink(0)
}

// palSwitchWord draws a switch as its word into b.
func palSwitchWord(c *ui.Context, p *theme.Palette, b ui.Element, on bool) {
	s := palT().off
	if on {
		s = palT().on
	}
	b.Height(22).Justify(ui.End).AlignItems(ui.Center).Children(func() { palWord(c, p, s, on) })
}

// palSettingRow fills r's row and answers whether the pointer is on a
// control, whose click is not the row's.
func (a *App) palSettingRow(c *ui.Context, p *theme.Palette, r palRow, title string) (onControl bool) {
	s := &a.pal.set
	tab, anchor := palSettingAt(r)
	spec, inline := s.specs[anchor]
	page, icon := "", piSettings
	if t, ok := settingsTabByID(tab); ok {
		page, icon = t.name(), t.icon
	}
	if page == title {
		page = ""
	}
	muted := p.MutedForeground
	ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(muted).Shrink(0)
	ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(6.5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).Shrink(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		if page != "" {
			ui.Text(c, page).Shrink(0).FontSize(10).LineHeight(1.0 / 0.7).TextColor(muted.Alpha(0.6))
		}
	})
	if inline && spec.control != nil {
		ctl := ui.Row(c.Key("control")).Shrink(0).AlignItems(ui.Center)
		onControl = ctl.Hovered()
		pressed := s.press == r.value
		ctl.Children(func() {
			palPart(r, func() {
				sEnter, sWords = pressed, true
				spec.control()
				sWords = false
				if pressed {
					s.press = ""
					if sEnter { // nothing there answers to Enter: a number, a button
						sEnter = false
						if spec.below != nil {
							a.palUnfold(r)
						} else {
							a.palSettingOpen(r)
						}
					}
				}
			})
		})
	}
	switch {
	case !inline || spec.control == nil && spec.below == nil:
		ui.Icon(c, piChevronRight).Size(11.375, 11.375).TextColor(muted.Alpha(0.5)).Shrink(0)
	case spec.below != nil:
		open := s.unfolded[r.value]
		b := ui.ButtonBase(c.Key("unfold")).Size(19.5, 19.5).Shrink(0).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(title)
		if b.Hovered() {
			b.Background(p.Muted.Alpha(0.5))
		}
		b.Transition(colorFade(hoverDuration))
		deg := float32(0)
		if open {
			deg = 180
		}
		deg = b.AnimateWith(advChevKey{}, deg, hoverDuration, a2PulseEase)
		b.Children(func() { ui.Icon(c, siChevronDown).Size(13, 13).TextColor(muted).Rotate(deg) })
		onControl = onControl || b.Hovered()
		if b.Clicked() {
			a.palUnfold(r)
		}
	}
	return onControl
}

// palSettingBelow is what unfolds under r's row, and what is wrong with it.
func (a *App) palSettingBelow(c *ui.Context, p *theme.Palette, r palRow) {
	s := &a.pal.set
	box := func() ui.Element {
		return ui.Column(c.Key(r.value+"-below")).Gap(9.75).Padding(3.25, 6.5, 9.75, 6.5+iconSize+6.5)
	}
	if r.kind == palToggle {
		if r.tog.path == "general.theme" && a.pal.query != "" {
			box().Children(func() { a.palThemeCards(c, p) })
		}
		return
	}
	_, anchor := palSettingAt(r)
	spec := s.specs[anchor]
	open := spec.below != nil && s.unfolded[r.value]
	if !open && spec.alert == "" {
		return
	}
	box().Children(func() {
		if open {
			palPart(r, spec.below)
		}
		if spec.alert != "" {
			ui.Text(c.Key("alert"), spec.alert).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Destructive).Wrap()
		}
	})
}

// palPutTheme sets the theme as Settings → Appearance does: at once.
func (a *App) palPutTheme(v string) {
	a.themeSetting = v
	if a.pal.set.borrowed && a.sw.local != nil {
		a.sw.set("general.theme", v)
	}
	a.a2PutTheme(v)
	if a.win != nil {
		a.win.Invalidate()
	}
}

// palThemeLooks are the palettes the cards are painted with: the colour
// themes picked for light and dark, or the built-in ones.
func (a *App) palThemeLooks() (light, soft, dark *theme.Palette) {
	s := &a.pal.set
	key := "-"
	if cfg := a.tcConfig(); cfg != nil {
		lp, ln := a.tcModeTheme(cfg, false)
		dp, dn := a.tcModeTheme(cfg, true)
		key = fmt.Sprint(lp, "|", ln, "|", dp, "|", dn)
	}
	if s.light == nil || s.cardsKey != key {
		s.light, s.soft, s.dark, s.cardsKey = theme.Light(), theme.SoftDark(), theme.Dark(), key
		if tp, _ := a.tcPalette(false); tp != nil {
			s.light = tp
		}
		if tp, _ := a.tcPalette(true); tp != nil {
			s.soft, s.dark = tp, tp
		}
	}
	return s.light, s.soft, s.dark
}

// palThemeCards are the four themes as small windows, the one in use
// outlined; a click puts one on, the palette staying open.
func (a *App) palThemeCards(c *ui.Context, p *theme.Palette) {
	light, soft, dark := a.palThemeLooks()
	T := i18n.T
	cards := []struct {
		id, label string
		looks     []*theme.Palette
	}{
		{"light", T("settings.appearance.light", "Light"), []*theme.Palette{light}},
		{themeSoftDark, T("settings.appearance.softDark", "Soft dark"), []*theme.Palette{soft}},
		{"dark", T("settings.appearance.dark", "Dark"), []*theme.Palette{dark}},
		{"system", T("settings.appearance.system", "System"), []*theme.Palette{light, dark}},
	}
	cur := themeOf(a.themeSetting)
	ui.Row(c).Gap(9.75).AlignItems(ui.Start).Children(func() {
		for _, k := range cards {
			on := k.id == cur
			b := ui.ButtonBase(c.Key("theme-" + k.id)).Basis(0).Grow(1).MinWidth(0).Column().Gap(4.875).
				AlignItems(ui.Stretch).Label(k.label).Selected(on).Background(ui.Transparent)
			hot := b.Hovered()
			mgPress(b, .98, b.Pressed())
			b.Children(func() {
				edge, w := p.Border, float32(1)
				if hot {
					edge = p.MutedForeground.Alpha(0.5)
				}
				if on {
					edge, w = p.Foreground, 1.5
				}
				ui.Row(c).Height(palCardH).Radius(radiusMd).Clip().Border(w, edge).AlignItems(ui.Stretch).Children(func() {
					for i, look := range k.looks {
						palThemeLook(c.Key(i), look)
					}
				})
				fg := p.MutedForeground
				if on {
					fg = p.Foreground
				}
				ui.Text(c, k.label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).TextAlign(ui.Center).MaxLines(1).Ellipsis("…")
			})
			if b.Clicked() && !on {
				a.palPutTheme(k.id)
			}
		}
	})
}

// palThemeLook is a small window in look: the sidebar, a question at the
// right, the reply's lines.
func palThemeLook(c *ui.Context, look *theme.Palette) {
	line := func(w float32, col ui.Color) ui.Element {
		return ui.Box(c).WidthPercent(w).Height(3).Radius(1.5).Background(col)
	}
	ui.Row(c).Basis(0).Grow(1).MinWidth(0).Background(look.Background).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).WidthPercent(28).Shrink(0).Background(look.Sidebar).BorderWidth(0, 0.5, 0, 0).BorderColor(look.Border).
			Padding(8, 5).Gap(4.5).Children(func() {
			line(80, look.MutedForeground.Alpha(0.55))
			line(100, look.MutedForeground.Alpha(0.3))
			line(65, look.MutedForeground.Alpha(0.3))
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Padding(8, 7).Gap(4.5).Children(func() {
			line(42, look.Foreground.Alpha(0.16)).AlignSelf(ui.End).Height(6).Radius(3)
			line(90, look.Foreground.Alpha(0.6))
			line(62, look.Foreground.Alpha(0.35))
		})
	})
}
