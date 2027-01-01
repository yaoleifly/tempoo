package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ⌘⌥A is T3Code's theme.select: a quick list of the color themes for the
// mode Alma is in, each tried on the window as it is chosen (↑↓ or the
// pointer); Enter keeps it, Escape puts the old one back. Settings →
// Appearance holds the full gallery, the custom and the plugin themes.

const (
	thRowH   = 30
	thHeight = 380
)

type thState struct {
	open, was bool
	req       bool // asked for from the palette
	openedAt  time.Time
	focused   bool
	query     string
	sel       int
	dark      bool
	prev      *string // the preview before the picker opened
	tried     string  // the name being previewed
	list      ui.ListState
	scrollSel bool
	ptrX      float32
	ptrY      float32
	ptrKnown  bool
}

// thItem is a row: name "" is the built-in theme.
type thItem struct {
	name, label string
	colors      []string
}

// ux19ToggleThemes is ⌘⌥A.
func (a *App) ux19ToggleThemes(dark bool) {
	s := &a.th
	if s.open {
		a.ux19CloseThemes(false)
		return
	}
	cur := a.ux19CurrentTheme(dark)
	*s = thState{open: true, dark: dark, prev: a.tcStore().preview, tried: cur}
	for i, it := range a.ux19ThemeItems("") {
		if it.name == cur {
			s.sel, s.scrollSel = i, true
		}
	}
}

// ux19Dark is whether the window is in dark mode, as palette() decides.
func (a *App) ux19Dark(c *ui.Context) bool {
	if dark, forced := themeForced(a.themeSetting); forced {
		return dark
	}
	return c.Theme().Dark
}

// ux19CurrentTheme is the saved theme for the mode, "" the built-in one
// or a custom or plugin theme the list doesn't hold.
func (a *App) ux19CurrentTheme(dark bool) string {
	cfg := a.tcConfig()
	if cfg == nil {
		return ""
	}
	plugin, name := a.tcModeTheme(cfg, dark)
	if plugin != "" || tcThemes[name] == nil {
		return ""
	}
	return name
}

func (a *App) ux19ThemeItems(q string) []thItem {
	mode := "light"
	if a.th.dark {
		mode = "dark"
	}
	q = strings.ToLower(strings.TrimSpace(q))
	var out []thItem
	def := i18n.T("settings.themeConfig.default", "Default")
	if q == "" || strings.Contains(strings.ToLower(def), q) {
		out = append(out, thItem{label: def})
	}
	for _, t := range tcThemesOf(mode) {
		if q != "" && !strings.Contains(strings.ToLower(t.displayName), q) && !strings.Contains(t.name, q) {
			continue
		}
		it := thItem{name: t.name, label: t.displayName}
		if b := tcThemes[t.name]; b != nil {
			it.colors = tcPreviewColors(b.Type, b.Base30)
		}
		out = append(out, it)
	}
	return out
}

// ux19Try shows name on the windows without saving it.
func (a *App) ux19Try(name string) {
	s := &a.th
	if s.tried == name {
		return
	}
	s.tried = name
	d := a.tcStore()
	n := name
	d.preview, d.gen = &n, d.gen+1
	a.tcInvalidateMain()
}

// ux19CloseThemes closes the picker, keeping the theme tried or putting
// the old one back.
func (a *App) ux19CloseThemes(keep bool) {
	s := &a.th
	if !s.open {
		return
	}
	s.open = false
	d := a.tcStore()
	d.preview, d.gen = s.prev, d.gen+1
	if keep && s.tried != a.ux19CurrentTheme(s.dark) {
		a.ux19Save(s.tried)
	}
	a.tcInvalidateMain()
}

// ux19Save stores name as the theme of the mode the picker showed, as
// picking its card in Settings does, leaving a plugin theme.
func (a *App) ux19Save(name string) {
	tree := a.localTree()
	if tree == nil {
		return
	}
	slot := "lightTheme"
	if a.th.dark {
		slot = "darkTheme"
	}
	var v any
	if name != "" {
		v = name
	}
	cfg, _ := tree["themeConfig"].(map[string]any)
	kv := a.tcPickKV(cfg, slot, v)
	patch := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		src := tree
		if len(patch) > 0 {
			src = patch
		}
		patch = nestedUpdate(src, []string{"themeConfig", kv[i].(string)}, kv[i+1])
	}
	for k, x := range patch {
		a.localTreeSet(k, x)
		if a.sw.local != nil { // an open Settings window shows it too
			a.sw.local[k] = deepCopy(x)
		}
		if a.sw.saved != nil {
			a.sw.saved[k] = deepCopy(x)
		}
	}
	a.tcStore().gen++
	a.syncSendThemePreview(name)
	write := a.settingsWrite(patch)
	if write == nil {
		return
	}
	go func() {
		if err := write(); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// themePicker is the overlay.
func (a *App) themePicker(c *ui.Context, p *theme.Palette) {
	s := &a.th
	if s.req {
		s.req = false
		if !s.open {
			a.ux19ToggleThemes(a.ux19Dark(c))
		}
	}
	if !s.open {
		s.was = false
		return
	}
	entering := !s.was
	s.was = true
	if entering {
		s.openedAt = c.Now()
	}
	items := a.ux19ThemeItems(s.query)
	if s.sel >= len(items) {
		s.sel = max(0, len(items)-1)
	}
	if len(items) > 0 {
		a.ux19Try(items[s.sel].name)
	}

	ww, wh := c.Size()
	pw := min(float32(400), ww*0.9)
	ph := min(float32(thHeight), wh*0.7)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("theme-picker")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		if entering {
			root.Jump(palFadeKey{}, 0)
		}
		v := root.AnimateWith(palFadeKey{}, 1, dialogDuration, twDefault)
		root.Opacity(v)
		if root.OverlayShortcut(0, ui.KeyEscape) {
			a.ux19CloseThemes(false)
		}
		if bv, ok := a.palBinding("themePicker"); ok {
			if mods, key, ok := kbSParse(bv); ok && root.OverlayShortcut(mods, key) {
				a.ux19CloseThemes(false)
			}
		}
		root.Children(func() {
			// No dimming: the window behind is what is being judged.
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			if back.Clicked() {
				a.ux19CloseThemes(false)
			}
			panel := popShadow(ui.Column(c.Key("th-panel")).Absolute().Left((ww-pw)/2).Top(wh*0.15).Width(pw).Height(ph).
				Radius(palRadius).Clip().Background(p.Popover).TextColor(p.PopoverForeground).
				Border(1, p.Border), p).TransformOrigin(0.5, 0.5)
			if v < 1 {
				sc := .95 + .05*v
				panel.Scale(sc, sc)
			}
			panel.Children(func() {
				a.thInput(c, p, items)
				a.thList(c, p, items)
			})
		})
	})
}

func (a *App) thInput(c *ui.Context, p *theme.Palette, items []thItem) {
	s := &a.th
	ui.Row(c).Height(palInputH+1).Shrink(0).Padding(0, 9.75).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
		ui.Icon(c, piSearch).Size(iconSize, iconSize).TextColor(p.PopoverForeground).Opacity(0.5).Margin(0, 6.5, 0, 0).Shrink(0)
		in := ui.TextInputBase(c.Key("th-in"), &s.query).PlainSelection().
			Placeholder(i18n.T("themePicker.placeholder", "Choose a theme…")).PlaceholderColor(p.MutedForeground).
			TextColor(p.PopoverForeground).FontSize(textBody).LineHeight(1.5).Grow(1).Height(palInputH).
			Padding(2, 0, 0, 0).Background(ui.Transparent).BorderWidth(0).Label(i18n.T("themePicker.title", "Theme"))
		if !s.focused {
			if left := palFocusDelay - c.Now().Sub(s.openedAt); left > 0 {
				c.After(left)
			} else {
				in.Focus()
				s.focused = true
			}
		}
		in.OnTextKey(func(k ui.TextKey) bool {
			n := len(items)
			switch {
			case k.Key == ui.KeyEscape:
				a.ux19CloseThemes(false)
			case k.Key == ui.KeyDown && k.Mods == 0, k.Mods == ui.Ctrl && k.Key == ui.KeyN:
				if n > 0 {
					s.sel, s.scrollSel = (s.sel+1)%n, true
				}
			case k.Key == ui.KeyUp && k.Mods == 0, k.Mods == ui.Ctrl && k.Key == ui.KeyP:
				if n > 0 {
					s.sel, s.scrollSel = (s.sel-1+n)%n, true
				}
			case k.Key == ui.KeyEnter && k.Mods == 0:
				if n > 0 {
					a.ux19CloseThemes(true)
				}
			default:
				return false
			}
			return true
		})
	})
}

func (a *App) thList(c *ui.Context, p *theme.Palette, items []thItem) {
	s := &a.th
	if len(items) == 0 {
		ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, i18n.T("settings.themeConfig.noThemesFound", "No themes match your search.")).
				FontSize(textSm).TextColor(p.MutedForeground)
		})
		return
	}
	if s.scrollSel {
		s.scrollSel = false
		s.list.ScrollIntoView(s.sel)
	}
	cur := a.ux19CurrentTheme(s.dark)
	selBg := hoverFill(p)
	ui.List(c.Key("th-list"), &s.list, len(items), func(i int) {
		it := items[i]
		lc := c.Key(i)
		b := ui.ButtonBase(lc).Height(thRowH).FillWidth().Padding(0, 9.75).Gap(9.75).AlignItems(ui.Center).Label(it.label)
		if x, y, over := b.PointerPosition(); over && b.Hovered() && (x != s.ptrX || y != s.ptrY) {
			if s.ptrKnown {
				s.sel = i // only as the pointer moves, not as rows slide under it
			}
			s.ptrX, s.ptrY, s.ptrKnown = x, y, true
		}
		if i == s.sel {
			b.Background(selBg)
		}
		if b.Clicked() {
			s.sel = i
			a.ux19Try(it.name)
			a.ux19CloseThemes(true)
		}
		b.Children(func() {
			ui.Row(lc).Gap(2).Shrink(0).Children(func() {
				if len(it.colors) == 0 {
					for j := 0; j < 4; j++ {
						ui.Box(lc).Size(9.75, 9.75).Radius(radiusSm).Border(1, p.MutedForeground.Alpha(0.5)).BorderStyle(ui.BorderDashed)
					}
					return
				}
				for _, col := range it.colors[:4] {
					if cc, ok := tcColor(col); ok {
						ui.Box(lc).Size(9.75, 9.75).Radius(radiusSm).Background(cc).Border(1, ui.RGBA(0, 0, 0, 0.1))
					}
				}
			})
			ui.Text(lc, it.label).FontSize(textSm).TextColor(p.PopoverForeground).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			if it.name == cur {
				ui.Icon(lc, artGICheck).Size(11.375, 11.375).TextColor(p.Primary).Shrink(0)
			}
		})
	})
}
