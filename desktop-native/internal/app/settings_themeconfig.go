package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ThemeSettings.tsx: the Color Scheme section. A theme search, the Win98
// trail switch (while win98 is picked), Custom Themes with the editor,
// Plugin Themes (when a plugin brings some), the Dark Mode and Light Mode
// grids and the count line, space-y-6 apart.

func init() { settingsPages["themeConfig"] = (*App).settingsThemeConfig }

// tcData is what the section fetches: the custom themes (useCustomThemes),
// the plugin themes (usePluginThemes) and the full plugin themes the
// palette reads. It outlives the Settings window, as the main window's
// colors come from it too.
type tcData struct {
	customs        []api.CustomTheme
	customsState   int // 0 not asked, 1 loading, 2 loaded
	customsPending bool
	plugins        *api.PluginThemes
	pluginsState int
	full         map[string]*api.PluginTheme
	fullAsked    map[string]bool
	gen          int // bumped whenever the data changes

	// preview is a theme_preview from another client (ThemeContext's
	// applyBase46Theme(message.themeName)): it wins until the next
	// settings_updated re-applies the saved theme. dark is the mode the
	// Settings page last drew in, for the outgoing preview.
	preview *string
	dark    bool

	// hover is the theme card the pointer rests on in Settings ("" is
	// Default): every window shows it until the pointer moves off, and a
	// click keeps it (Discord: Lifesign).
	hover *string

	palKey string
	pal    *theme.Palette
	ui     *ui.Theme
}

// tcStores keeps each App's tcData without a field in App; it is read
// and written on the UI thread only.
var tcStores = map[*App]*tcData{}

func (a *App) tcStore() *tcData {
	d := tcStores[a]
	if d == nil {
		d = &tcData{full: map[string]*api.PluginTheme{}, fullAsked: map[string]bool{}}
		tcStores[a] = d
	}
	return d
}

// tcPageState is the section's own state, kept while the window is open.
type tcPageState struct {
	search string

	// The editor.
	edOpen bool
	edPres presence
	ed     tcEditor

	// The card under the pointer and since when, for tcHoverDwell.
	hoverCand  *string
	hoverSince time.Time

	// The delete confirmation.
	delOpen  bool
	delPres  presence
	delTheme api.CustomTheme
	deleting bool
}

func (a *App) tcLoadCustoms(force bool) {
	d := a.tcStore()
	if a.client == nil || (d.customsState == 2 && !force) {
		return
	}
	if d.customsState == 1 {
		if force {
			d.customsPending = true
		}
		return
	}
	d.customsState = 1
	d.customsPending = false
	client, ctx := a.client, a.ctx
	go func() {
		list, err := client.CustomThemes(ctx)
		a.update(func() {
			d.customsState = 2
			if err == nil {
				d.customs = list
			}
			d.gen++
			a.tcInvalidateMain()
			if d.customsPending {
				d.customsPending = false
				a.tcLoadCustoms(true)
			}
		})
	}()
}

// tcEnsureSelectedCustoms reloads custom themes when settings select a
// custom:<name> scheme that is not in the cached list yet.
func (a *App) tcEnsureSelectedCustoms(tree map[string]any) {
	cfg, _ := tree["themeConfig"].(map[string]any)
	if cfg == nil {
		return
	}
	d := a.tcStore()
	for _, slot := range []string{"darkTheme", "lightTheme"} {
		v, _ := cfg[slot].(string)
		name, ok := strings.CutPrefix(v, "custom:")
		if !ok || name == "" {
			continue
		}
		found := false
		for _, t := range d.customs {
			if t.Name == name {
				found = true
				break
			}
		}
		if !found {
			a.tcLoadCustoms(true)
			return
		}
	}
}

// tcCreateWithAI opens a fresh chat pre-filled with a prompt that invokes the
// bundled theme-creator skill, then closes Settings and brings the main
// window forward so the user can describe the theme they want to design.
func (a *App) tcCreateWithAI() {
	prompt := i18n.T("settings.themeConfig.createWithAIPrompt",
		"Use the theme-creator skill to guide me step by step through creating a custom Alma theme.")
	if a.draft == nil {
		a.draft = map[string]string{}
	}
	a.menusNewChatLink(prompt)
	a.closeSettings()
	a.rcRoot().menusShowWindow()
}

func (a *App) tcLoadPlugins(force bool) {
	d := a.tcStore()
	if a.client == nil || d.pluginsState == 1 || (d.pluginsState == 2 && !force) {
		return
	}
	d.pluginsState = 1
	client, ctx := a.client, a.ctx
	go func() {
		pt, err := client.PluginThemes(ctx)
		a.update(func() {
			d.pluginsState = 2
			if err == nil {
				d.plugins = pt
			}
			d.gen++
			a.tcInvalidateMain()
		})
	}()
}

func (a *App) tcLoadPluginTheme(id string) {
	d := a.tcStore()
	if a.client == nil || d.fullAsked[id] {
		return
	}
	d.fullAsked[id] = true
	client, ctx := a.client, a.ctx
	go func() {
		t, err := client.PluginTheme(ctx, id)
		a.update(func() {
			if err == nil && t != nil {
				d.full[id] = t
				d.gen++
				a.tcInvalidateMain()
			}
		})
	}()
}

// tcInvalidateMain redraws the main window, whose colors follow the
// scheme the Settings window previews.
func (a *App) tcInvalidateMain() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

// tcConfig is themeConfig as the Settings window edits it (its live
// preview, as handleThemeConfigUpdate applies a pick at once), else as
// saved.
func (a *App) tcConfig() map[string]any {
	tree := a.settingsTree
	if a.sw.local != nil {
		tree = a.sw.local
	}
	m, _ := tree["themeConfig"].(map[string]any)
	if m == nil && tree == nil {
		return a.launchTC // until the backend's settings arrive
	}
	return m
}

// A plugin theme is picked per mode, as the built-in and custom ones are:
// "plugin:<id>" in darkTheme / lightTheme, so following the system's
// dark and light switches between, say, a pack's Mocha and its Latte
// (X: @Orz_C). The pluginThemeId of before held one plugin theme for
// both modes; it only applies to the mode matching its declared type,
// and never overrides dark mode with a light plugin theme or vice versa
// (Discord: 弗利萨大王).

// tcSlot is the setting that holds the theme of the mode.
func tcSlot(dark bool) string {
	if dark {
		return "darkTheme"
	}
	return "lightTheme"
}

// tcSlotPlugin is the plugin theme of a slot holding v, legacy the old
// pluginThemeId.
func tcSlotPlugin(v, legacy string) string {
	if id, ok := strings.CutPrefix(v, tcPluginHover); ok {
		return id
	}
	return legacy
}

// tcTypeMatchesMode reports whether a theme's declared type ("dark" or
// "light") matches dark; an empty/unknown type does not reject.
func tcTypeMatchesMode(typ string, dark bool) bool {
	switch typ {
	case "dark":
		return dark
	case "light":
		return !dark
	default:
		return true
	}
}

// tcPluginType returns the declared type ("dark" or "light") of plugin
// theme id if known from loaded plugin metadata, else "".
func (a *App) tcPluginType(id string) string {
	d := a.tcStore()
	if t := d.full[id]; t != nil && t.Type != "" {
		return t.Type
	}
	if d.plugins != nil {
		for _, t := range d.plugins.DarkThemes {
			if t.ID == id {
				return "dark"
			}
		}
		for _, t := range d.plugins.LightThemes {
			if t.ID == id {
				return "light"
			}
		}
		for _, t := range d.plugins.Themes {
			if t.ID == id && t.Type != "" {
				return t.Type
			}
		}
	}
	return ""
}

// tcModeTheme is the theme cfg holds for the mode: a plugin theme's id,
// else the scheme name ("" the built-in one). A plugin or built-in theme
// whose declared type belongs to the opposite mode is ignored so dark mode
// never renders a light theme or vice versa.
func (a *App) tcModeTheme(cfg map[string]any, dark bool) (plugin, name string) {
	if cfg == nil {
		return "", ""
	}
	name, _ = cfg[tcSlot(dark)].(string)
	if id, ok := strings.CutPrefix(name, tcPluginHover); ok {
		if id != "" && tcTypeMatchesMode(a.tcPluginType(id), dark) {
			return id, ""
		}
		return "", ""
	}
	if legacy, _ := cfg["pluginThemeId"].(string); legacy != "" {
		if tcTypeMatchesMode(a.tcPluginType(legacy), dark) {
			return legacy, ""
		}
	}
	if b := tcThemes[name]; b != nil && !tcTypeMatchesMode(b.Type, dark) {
		return "", ""
	}
	return "", name
}

// tcPickKV is the settings a pick of v for slot writes: an old
// pluginThemeId moves into the other mode's slot only when it matches
// that mode's polarity, so migrating a light legacy plugin theme never
// overwrites darkTheme (or vice versa).
func (a *App) tcPickKV(cfg map[string]any, slot string, v any) []any {
	kv := []any{slot, v}
	if legacy, _ := cfg["pluginThemeId"].(string); legacy != "" {
		other := "darkTheme"
		otherDark := true
		if slot == "darkTheme" {
			other = "lightTheme"
			otherDark = false
		}
		typ := a.tcPluginType(legacy)
		canMigrate := typ != "" && tcTypeMatchesMode(typ, otherDark)
		if typ == "" && a.tcStore().plugins == nil && a.tcStore().full[legacy] == nil {
			canMigrate = true
		}
		if cur, _ := cfg[other].(string); canMigrate && !strings.HasPrefix(cur, tcPluginHover) {
			kv = append(kv, other, tcPluginHover+legacy)
		}
		kv = append(kv, "pluginThemeId", nil)
	}
	return kv
}

// tcPalette is applyBase46Theme / applyPluginTheme for the native
// windows: the palette of the scheme picked for this mode, nil for the
// built-in one.
func (a *App) tcPalette(dark bool) (*theme.Palette, *ui.Theme) {
	d := a.tcStore()
	var plugin, name string
	if d.hover != nil {
		name = *d.hover
		if id, ok := strings.CutPrefix(name, tcPluginHover); ok {
			plugin, name = id, ""
		}
	} else if d.preview != nil {
		plugin, name = tcSlotPlugin(*d.preview, ""), *d.preview
		if plugin != "" {
			name = ""
		}
	} else {
		cfg := a.tcConfig()
		if cfg == nil {
			return nil, nil
		}
		plugin, name = a.tcModeTheme(cfg, dark)
	}
	if plugin == "" && name == "" {
		return nil, nil
	}
	style := tcStyle{}
	if plugin == "" {
		style = a.tcStyleOf(name)
	}
	key := fmt.Sprint(dark, "|", plugin, "|", name, "|", d.gen, "|", style)
	if key == d.palKey {
		return d.pal, d.ui
	}
	var pal *theme.Palette
	switch {
	case plugin != "":
		t := d.full[plugin]
		if t == nil {
			a.tcLoadPluginTheme(plugin)
			return nil, nil
		}
		if !tcTypeMatchesMode(t.Type, dark) {
			break
		}
		pal = tcPluginPalette(dark, t.Colors)
	case strings.HasPrefix(name, "custom:"):
		if d.customsState != 2 {
			a.tcLoadCustoms(false)
			return nil, nil
		}
		for _, t := range d.customs {
			if t.Name == strings.TrimPrefix(name, "custom:") && tcTypeMatchesMode(t.Type, dark) {
				pal = tcPaletteFrom(dark, tcMap(t.Type, t.Base30))
				tcLayInlineCode(pal, t.Base30)
			}
		}
	default:
		if b := tcThemes[name]; b != nil && tcTypeMatchesMode(b.Type, dark) {
			pal = tcPaletteFrom(dark, tcMap(b.Type, b.Base30))
			if c := poiColors[name]; c != nil {
				tcLayColors(pal, c) // poi_theme.go: the scheme's own table
			}
		}
	}
	d.palKey, d.pal, d.ui = key, pal, nil
	if pal != nil {
		d.ui = pal.UI()
		tcStyleUI(style, d.ui) // tc_style.go: the retro chrome, corners, font
	}
	return d.pal, d.ui
}

// tcSet is handleThemeConfigUpdate: the section's fields merged in, and
// the windows redrawn with the preview.
func (a *App) tcSet(kv ...any) {
	d := a.tcStore()
	if d.preview != nil { // a local pick replaces another client's preview
		d.preview, d.gen = nil, d.gen+1
	}
	for i := 0; i+1 < len(kv); i += 2 {
		k := kv[i].(string)
		a.sw.set("themeConfig."+k, kv[i+1])
		// ThemeSettings: a pick for the current mode is previewed in the
		// other clients too (settingsSyncClient.sendThemePreview).
		if (k == "darkTheme" && d.dark) || (k == "lightTheme" && !d.dark) {
			name, _ := kv[i+1].(string)
			a.syncSendThemePreview(name)
		}
	}
	a.tcInvalidateMain()
}

// tcShowMode puts the app in the appearance a theme was just picked for,
// when it is in the other one: a dark theme picked while the app is light
// (System on a light Windows, say) was saved and never seen, so the pick
// looked like it did nothing (Discord: ekozhan). A pick for the appearance
// on screen leaves general.theme alone, so System and Soft Dark stay.
func (a *App) tcShowMode(dark, onScreenDark bool) {
	if dark == onScreenDark {
		return
	}
	mode := "light"
	if dark {
		mode = "dark"
	}
	a.sw.set("general.theme", mode)
}

func (a *App) settingsThemeConfig(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[tcPageState](s, "themeConfig")
	d := a.tcStore()
	d.dark = p.Dark
	a.tcLoadCustoms(false)
	a.tcLoadPlugins(false)
	T := i18n.T

	// The Settings window's Escape closes a dialog first.
	s.selState("__tcDialog").open = st.edOpen || st.delOpen

	cfg := a.tcConfig()
	plugDark, curDark := a.tcModeTheme(cfg, true)
	plugLight, curLight := a.tcModeTheme(cfg, false)
	var hov *string // the card under the pointer, of this mode's themes
	hovered := func(name string) { hov = &name }
	var customDark, customLight []api.CustomTheme
	for _, t := range d.customs {
		if t.Type == "light" {
			customLight = append(customLight, t)
		} else {
			customDark = append(customDark, t)
		}
	}

	sgStack(c, func() {
		// Search
		sgBlock(c.Key("tc-search"), func() {
			in := ui.TextInputBase(c, &st.search).Placeholder(T("settings.themeConfig.searchPlaceholder", "Search themes...")).
				PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
				Height(swControlH).Radius(radiusMd).Border(1, p.Input).Background(ui.Transparent).
				Padding(0, sgInputPadX, 0, swControlH)
			if p.Dark {
				in.Background(p.Input.Alpha(0.3))
			}
			if in.Focused() {
				in.BorderColor(p.Ring)
			}
			mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
			ui.Icon(c, siTcSearch).Size(13, 13).TextColor(p.MutedForeground).Absolute().Left(sgInputPadX).Top((swControlH - 13) / 2).PassThrough()
		})

		// Win98 easter egg
		if curDark == "win98" || curLight == "win98" {
			sCard(c.Key("tc-win98"), p, func() {
				ui.Row(c).Gap(sgRowGapX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Column(c).Shrink(1).Children(func() {
						ui.Text(c, T("settings.themeConfig.win98Trail", "Window drag trail")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
						ui.Text(c, T("settings.themeConfig.win98TrailDesc", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Margin(sgTextY, 0, 0, 0)
					})
					on := s.get("themeConfig.win98Trail") != false
					if sSwitch(c, p, T("settings.themeConfig.win98Trail", "Window drag trail"), on) {
						a.tcSet("win98Trail", !on)
					}
				})
			})
		}

		// Custom Themes, which the backend keeps
		if !a.swClientOnly() {
			sCard(c.Key("tc-custom"), p, func() {
				a.tcCardHeader(c, p, siTcPalette, T("settings.themeConfig.customThemes", "Custom Themes"),
					T("settings.themeConfig.customThemesDesc", ""), func() {
						ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
							if tcButton(c.Key("create-ai"), p, tcBtnOutlineSm, siTcSparkles, T("settings.themeConfig.createWithAI", "Create with AI"), false).Clicked() {
								a.tcCreateWithAI()
							}
							if tcButton(c.Key("create"), p, tcBtnPrimarySm, siTcPlus, T("settings.themeConfig.createTheme", "Create Theme"), false).Clicked() {
								st.ed.open(nil)
								st.edOpen = true
							}
						})
					})
				if len(d.customs) == 0 {
					ui.Column(c).Padding(sgEmptyPadY, sgCardPadX).Gap(sgFieldY).AlignItems(ui.Center).Radius(sgRadius).Border(sgRule, p.Border).BorderStyle(ui.BorderDashed).Children(func() {
						ui.Text(c, T("settings.themeConfig.noCustomThemes", "No custom themes yet. Click 'Create Theme' to get started.")).
							FontSize(13).LineHeight(czDenLH()).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth()
						if tcButton(c.Key("empty-create-ai"), p, tcBtnOutlineSm, siTcSparkles, T("settings.themeConfig.createWithAI", "Create with AI"), false).Clicked() {
							a.tcCreateWithAI()
						}
					})
					return
				}
				ui.Column(c).Gap(sgStackY).Children(func() {
					sec := func(key string, icon *ui.SVG, title string, list []api.CustomTheme, cur string) {
						if len(list) == 0 {
							return
						}
						ui.Column(c.Key(key)).Children(func() {
							tcSectionTitle(c, p, icon, title, sgFieldY)
							ui.Grid(c).Columns(3).Gap(sgSwatchGap).Children(func() {
								for _, t := range list {
									act, h := a.tcCustomCard(c.Key(t.ID), p, t, cur == "custom:"+t.Name)
									if h && (t.Type == "light") != p.Dark {
										hovered("custom:" + t.Name)
									}
									switch act {
									case 1:
										slot := "darkTheme"
										if t.Type == "light" {
											slot = "lightTheme"
										}
										a.tcSet(a.tcPickKV(cfg, slot, "custom:"+t.Name)...)
									case 2:
										tt := t
										st.ed.open(&tt)
										st.ed.style = a.tcStyleOf("custom:" + tt.Name)
										st.ed.styleOpen = st.ed.style != (tcStyle{})
										st.edOpen = true
									case 3:
										st.delTheme = t
										st.delOpen = true
									}
								}
							})
						})
					}
					sec("dark", siTcMoon, T("settings.themeConfig.customDarkThemes", "Custom Dark Themes"), customDark, curDark)
					sec("light", siTcSun, T("settings.themeConfig.customLightThemes", "Custom Light Themes"), customLight, curLight)
				})
			})
		}

		// Plugin Themes
		if d.plugins != nil && (len(d.plugins.DarkThemes) > 0 || len(d.plugins.LightThemes) > 0) {
			sCard(c.Key("tc-plugins"), p, func() {
				a.tcCardHeader(c, p, siTcPlug, T("settings.themeConfig.pluginThemes", "Plugin Themes"),
					T("settings.themeConfig.pluginThemesDesc", ""), func() {
						if (plugDark != "" || plugLight != "") && tcButton(c.Key("clear"), p, tcBtnOutlineSm, nil, T("settings.themeConfig.clearPluginTheme", "Clear"), false).Clicked() {
							a.tcClearPlugin(cfg)
						}
					})
				ui.Column(c).Gap(sgStackY).Children(func() {
					sec := func(key string, icon *ui.SVG, title string, list []api.PluginTheme) {
						if len(list) == 0 {
							return
						}
						ui.Column(c.Key(key)).Children(func() {
							tcSectionTitle(c, p, icon, title, sgFieldY)
							ui.Grid(c).Columns(4).Gap(sgSwatchGap).Children(func() {
								for _, t := range list {
									picked := plugLight
									if key == "dark" {
										picked = plugDark
									}
									card := tcPluginCard(c.Key(t.ID), p, t, picked == t.ID)
									if card.Clicked() {
										a.tcApplyPlugin(cfg, t.ID, key == "dark")
										a.tcShowMode(key == "dark", p.Dark)
									}
									if card.Hovered() && (key == "dark") == p.Dark {
										a.tcLoadPluginTheme(t.ID) // its colors, before the dwell is up
										hovered(tcPluginHover + t.ID)
									}
								}
							})
						})
					}
					sec("dark", siTcMoon, T("settings.themeConfig.pluginDarkThemes", "Plugin Dark Themes"), d.plugins.DarkThemes)
					sec("light", siTcSun, T("settings.themeConfig.pluginLightThemes", "Plugin Light Themes"), d.plugins.LightThemes)
				})
			})
		}

		// Dark and Light Mode Themes
		for _, mode := range []string{"dark", "light"} {
			cur, slot, icon := curDark, "darkTheme", siTcMoon
			title := T("settings.themeConfig.darkModeTheme", "Dark Mode Theme")
			desc := T("settings.themeConfig.darkModeThemeDesc", "")
			sub := T("settings.themeConfig.darkThemes", "Dark Themes")
			if mode == "light" {
				cur, slot, icon = curLight, "lightTheme", siTcSun
				title = T("settings.themeConfig.lightModeTheme", "Light Mode Theme")
				desc = T("settings.themeConfig.lightModeThemeDesc", "")
				sub = T("settings.themeConfig.lightThemes", "Light Themes")
			}
			plug := plugLight
			if mode == "dark" {
				plug = plugDark
			}
			customSel := strings.HasPrefix(cur, "custom:") || plug != ""
			sel := cur
			if customSel {
				sel = ""
			}
			sCard(c.Key("tc-"+mode), p, func() {
				sgHead(c, p, title, desc)
				picked, ok, h := a.tcThemeSection(c, p, mode, icon, sub, sel, customSel, st.search)
				if h != nil && (mode == "dark") == p.Dark {
					hovered(*h)
				}
				if ok {
					var v any
					if picked != "" {
						v = picked
					}
					a.tcSet(a.tcPickKV(cfg, slot, v)...)
					if picked != "" {
						a.tcShowMode(mode == "dark", p.Dark)
					}
				}
			})
		}

		// Count
		sgInset(c, func() {
			ui.Text(c, T("settings.themeConfig.themeCount", "{{dark}} dark themes, {{light}} light themes, {{custom}} custom themes available",
				"dark", len(tcThemesOf("dark")), "light", len(tcThemesOf("light")), "custom", len(d.customs))).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth()
		})
	})

	a.tcEditorDialog(c, p, st)
	a.tcDeleteDialog(c, p, st)
	if st.edOpen || st.delOpen {
		hov = nil
	}
	a.tcHoverPreview(c, st, hov)
}

// tcPluginHover marks a hovered plugin theme's id in tcData.hover, which
// otherwise holds a scheme name (Discord: Lifesign).
const tcPluginHover = "plugin:"

// tcHoverDwell is how long the pointer rests on a card before the windows
// take its colors, so sweeping across the grid does not flash each theme.
const tcHoverDwell = 150 * time.Millisecond

// tcHoverPreview previews cand (nil: the saved theme) in every window.
// Moving off the cards goes back at once; a new card waits tcHoverDwell.
func (a *App) tcHoverPreview(c *ui.Context, st *tcPageState, cand *string) {
	same := func(x, y *string) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	if !same(cand, st.hoverCand) {
		st.hoverCand, st.hoverSince = cand, c.Now()
	}
	d := a.tcStore()
	if same(cand, d.hover) {
		return
	}
	if wait := tcHoverDwell - c.Now().Sub(st.hoverSince); cand != nil && wait > 0 {
		c.After(wait)
		return
	}
	d.hover = cand
	c.Invalidate()
	a.tcInvalidateMain()
}

// tcEndHover drops a hover preview when the theme page is not drawn.
func (a *App) tcEndHover() {
	if d := tcStores[a]; d != nil && d.hover != nil {
		d.hover = nil
		a.tcInvalidateMain()
	}
}

// tcApplyPlugin picks a plugin theme for the mode of its section.
func (a *App) tcApplyPlugin(cfg map[string]any, id string, dark bool) {
	a.tcLoadPluginTheme(id)
	a.tcSet(a.tcPickKV(cfg, tcSlot(dark), tcPluginHover+id)...)
	a.tcStore().gen++
}

// tcClearPlugin takes the plugin themes off both modes (clearPluginTheme),
// back to the built-in theme.
func (a *App) tcClearPlugin(cfg map[string]any) {
	var kv []any
	for _, slot := range []string{"darkTheme", "lightTheme"} {
		if v, _ := cfg[slot].(string); strings.HasPrefix(v, tcPluginHover) {
			kv = append(kv, slot, nil)
		}
	}
	if cfg["pluginThemeId"] != nil {
		kv = append(kv, "pluginThemeId", nil)
	}
	a.tcSet(kv...)
	a.tcStore().gen++
}

// tcCardHeader is the Custom / Plugin card's head: the h3 with its icon
// and the description, an action on the right, mb-4.
func (a *App) tcCardHeader(c *ui.Context, p *theme.Palette, icon *ui.SVG, title, desc string, action func()) {
	ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgRowGapX).Children(func() {
		ui.Column(c).Shrink(1).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icon).Size(16.25, 16.25).TextColor(p.Foreground).Shrink(0)
				ui.Text(c, title).FontSize(swTitleSize).FontWeight(500).LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
			})
			ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Margin(sgTextY, 0, 0, 0)
		})
		action()
	})
}

// tcSectionTitle is the icon + text-sm font-medium line over a grid.
func tcSectionTitle(c *ui.Context, p *theme.Palette, icon *ui.SVG, title string, mb float32) {
	ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Margin(0, 0, mb, 0).Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(p.Foreground).Shrink(0)
		ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
	})
}

// tcThemeSection is ThemeSection: the Default card and the themes of
// mode that match the search, four to a row. It returns the theme picked
// ("" for Default).
func (a *App) tcThemeSection(c *ui.Context, p *theme.Palette, mode string, icon *ui.SVG, title, selected string, customSel bool, search string) (string, bool, *string) {
	q := strings.ToLower(search)
	var list []tcThemeInfo
	for _, t := range tcThemesOf(mode) {
		if q == "" || strings.Contains(strings.ToLower(t.name), q) || strings.Contains(strings.ToLower(t.displayName), q) {
			list = append(list, t)
		}
	}
	picked, ok := "", false
	var hov *string
	ui.Column(c).Children(func() {
		tcSectionTitle(c, p, icon, title, sgFieldY)
		ui.Grid(c).Columns(4).Gap(sgSwatchGap).Children(func() {
			defSel := selected == "" && !customSel
			def := tcCardBase(c.Key("default"), p, defSel)
			def.Label(i18n.T("settings.themeConfig.default", "Default (Built-in)")).Children(func() {
				ui.Row(c).Gap(sgTight).Margin(0, 0, sgSwatchY, 0).Children(func() {
					for i := 0; i < 3; i++ {
						ui.Box(c).Size(13, 13).Radius(radiusSm).Border(1, p.MutedForeground.Alpha(0.5)).BorderStyle(ui.BorderDashed)
					}
				})
				ui.Text(c, i18n.T("settings.themeConfig.default", "Default (Built-in)")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if defSel {
					tcCheckBadge(c, p)
				}
			})
			if def.Hovered() {
				hov = new(string)
			}
			if def.Clicked() {
				picked, ok = "", true
			}
			for _, t := range list {
				b := tcThemes[t.name]
				var colors []string
				if b != nil {
					colors = tcPreviewColors(b.Type, b.Base30)
				}
				card := tcCardBase(c.Key(t.name), p, selected == t.name)
				card.Label(t.displayName).Children(func() {
					tcSwatches(c, colors, ui.RGBA(0, 0, 0, 0.1), 0)
					tcCardName(c, p, t.displayName)
					if selected == t.name {
						tcCheckBadge(c, p)
					}
				})
				if card.Hovered() {
					name := t.name
					hov = &name
				}
				if card.Clicked() {
					picked, ok = t.name, true
				}
			}
		})
		if len(list) == 0 && search != "" {
			ui.Text(c, i18n.T("settings.themeConfig.noThemesFound", "No themes found matching your search.")).
				FontSize(13).LineHeight(czDenLH()).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth().Padding(sgEmptyPadY, 0)
		}
	})
	return picked, ok, hov
}

type tcCardKey struct{}

// tcCardBase is the theme cards' button: p-3, rounded-lg, a primary
// ring and tint when selected, hover:border-primary/50 and, unselected,
// hover:bg-muted/50, with transition-all.
func tcCardBase(c *ui.Context, p *theme.Palette, selected bool) ui.Element {
	b := ui.ButtonBase(c).Column().Padding(sgSwatchPad).Radius(swCardRadius).AlignItems(ui.Stretch).Justify(ui.Start)
	hov := b.Hovered()
	border := p.Border
	bg := ui.Transparent
	if selected {
		border = p.Primary
		bg = p.Primary.Alpha(0.1)
		b.Shadow(0, 0, 0, 1, p.Primary)
	} else if hov {
		bg = p.Muted.Alpha(0.5)
	}
	if hov {
		border = p.Primary.Alpha(0.5)
	}
	b.Border(1, border).Background(bg).Transition(colorFade(hoverDuration))
	return b
}

// tcSwatches is the row of w-4 h-4 rounded-sm swatches, gap-1, mb-2.
func tcSwatches(c *ui.Context, colors []string, edge ui.Color, mt float32) {
	ui.Row(c).Gap(sgTight).Margin(mt, 0, sgSwatchY, 0).Clip().Children(func() {
		for i, col := range colors {
			if i >= 6 {
				break
			}
			sw := ui.Box(c.Key(i)).Size(13, 13).Radius(radiusSm).Border(1, edge)
			if v, ok := tcColor(col); ok {
				sw.Background(v)
			}
		}
	})
}

func tcCardName(c *ui.Context, p *theme.Palette, name string) {
	ui.Text(c, name).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
}

// tcCheckBadge is the selected card's w-5 h-5 primary circle, top-2
// right-2, with its w-3 Check.
func tcCheckBadge(c *ui.Context, p *theme.Palette) {
	ui.Box(c).Absolute().Top(6.5).Right(6.5).Size(16.25, 16.25).Radius(8.125).Background(p.Primary).
		Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
		ui.Icon(c, siTcCheck).Size(9.75, 9.75).TextColor(p.PrimaryForeground)
	})
}

// tcCustomCard is CustomThemeCard. It returns 1 for a pick, 2 for Edit
// and 3 for Delete, and whether the pointer is on it.
func (a *App) tcCustomCard(c *ui.Context, p *theme.Palette, t api.CustomTheme, selected bool) (int, bool) {
	act := 0
	inner := false
	card := tcCardBase(c, p, selected)
	card.Label(t.DisplayName).Children(func() {
		v := tcMap(t.Type, t.Base30)
		ui.Row(c).Gap(sgTight).Margin(0, 0, sgSwatchY, 0).Children(func() {
			for i, col := range []ui.Color{v.background, v.primary, tcC(t.Base30["green"]), tcC(t.Base30["red"]), tcC(t.Base30["purple"])} {
				ui.Box(c.Key(i)).Size(13, 13).Radius(radiusSm).Border(1, p.Border).Background(col)
			}
		})
		tcCardName(c, p, t.DisplayName)
		if t.BasedOn != "" {
			ui.Text(c, i18n.T("settings.themeUi.basedOn", "Based on: {{name}}", "name", t.BasedOn)).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
		}
		ui.Row(c).Gap(sgTight).Margin(sgSwatchY, 0, 0, 0).Children(func() {
			edit := tcButton(c.Key("edit"), p, tcBtnGhostIcon, siTcPencil, i18n.T("common.edit", "Edit"), false)
			del := tcButton(c.Key("delete"), p, tcBtnGhostDestructive, siTcTrash2, i18n.T("common.delete", "Delete"), false)
			inner = edit.Hovered() || del.Hovered()
			if edit.Clicked() {
				act = 2
			}
			if del.Clicked() {
				act = 3
			}
		})
		if selected {
			tcCheckBadge(c, p)
		}
	})
	if act == 0 && card.Clicked() && !inner {
		act = 1
	}
	return act, card.Hovered()
}

// tcPluginCard is PluginThemeCard.
func tcPluginCard(c *ui.Context, p *theme.Palette, t api.PluginTheme, selected bool) ui.Element {
	card := tcCardBase(c, p, selected)
	return card.Label(t.DisplayName).Children(func() {
		// The badge sits in the flow above the swatches, a line's gap
		// below it: placed absolutely it overlapped their top edge.
		ui.Row(c).AlignSelf(ui.Start).Gap(sgTight).AlignItems(ui.Center).Padding(sgChipPadY, sgTight).Margin(0, 0, sgSwatchY, 0).
			Radius(radiusSm).Background(p.Muted.Alpha(0.8)).PassThrough().Children(func() {
			ui.Icon(c, siTcPlug).Size(8.125, 8.125).TextColor(p.MutedForeground)
			ui.Text(c, i18n.T("settings.themeUi.pluginBadge", "Plugin")).FontSize(10).LineHeight(1.5).TextColor(p.MutedForeground)
		})
		tcSwatches(c, t.PreviewColors, ui.RGBA(0, 0, 0, 0.1), 0)
		tcCardName(c, p, t.DisplayName)
		if t.Author != "" {
			ui.Text(c, i18n.T("settings.themeUi.byAuthor", "by {{author}}", "author", t.Author)).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
		}
		if selected {
			tcCheckBadge(c, p)
		}
	})
}

// ---- buttons ----

type tcBtnKind int

const (
	tcBtnPrimary tcBtnKind = iota // default size
	tcBtnOutline
	tcBtnPrimarySm // size="sm"
	tcBtnOutlineSm
	tcBtnGhostIcon        // ghost h-7 px-2 holding a w-3 icon
	tcBtnGhostDestructive // the same, text-destructive
	tcBtnDestructive      // the dialogs' outline destructive action
)

// tcButton is the theme pages' Button, drawn as Alma's one text button
// (mgBtn); the ghost kinds are 26px icon buttons with the label as tooltip.
func tcButton(c *ui.Context, p *theme.Palette, k tcBtnKind, icon *ui.SVG, label string, disabled bool) ui.Element {
	o := btnOpt{Icon: icon, Label: label, Disabled: disabled}
	switch k {
	case tcBtnPrimary:
		o.V = btnPrimary
	case tcBtnPrimarySm:
		o.V, o.Sm = btnPrimary, true
	case tcBtnOutline:
		o.V = btnOutline
	case tcBtnOutlineSm:
		o.V, o.Sm = btnOutline, true
	case tcBtnGhostIcon:
		o.V, o.Sm, o.IconOnly = btnGhost, true, true
	case tcBtnGhostDestructive:
		o.V, o.Sm, o.IconOnly = btnDanger, true, true
	case tcBtnDestructive: // the outline destructive action: Magpie's danger text
		o.V = btnDanger
	}
	return mgBtn(c, p, o)
}

// ---- dialogs ----

// tcModal is a Radix Dialog's portal: a full-window layer whose overlay
// (back) and content (panel, given how far in it is) fade in and out
// over 200ms; Escape and a click on the overlay call close.
func tcModal(c *ui.Context, key string, pres *presence, open bool, escape bool, close func(), back func(e ui.Element), panel func(v float32)) {
	if !pres.shown(open) {
		return
	}
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		v := pres.progress(root, open, dialogDuration, cssEaseOut)
		if root.OverlayShortcut(0, ui.KeyEscape) && open && escape {
			close()
		}
		root.Children(func() {
			bk := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			back(bk)
			if v < 1 {
				bk.Opacity(v)
			}
			if bk.Clicked() && open {
				close()
			}
			panel(v)
		})
	})
}

// tcDeleteDialog is the AlertDialog asking before a custom theme goes.
func (a *App) tcDeleteDialog(c *ui.Context, p *theme.Palette, st *tcPageState) {
	ww, wh := c.Size()
	closeIt := func() {
		if !st.deleting {
			st.delOpen = false
		}
	}
	tcModal(c, "tc-delete", &st.delPres, st.delOpen, true, closeIt, func(e ui.Element) {
		e.Background(lightScrim(ui.RGBA(0, 0, 0, 0.5)))
	}, func(v float32) {
		w := min(float32(416), ww-26)
		panel := ui.Column(c.Key("tc-delete-panel")).Absolute().Left((ww-w)/2).Top(wh/2).Width(w).
			Padding(sgDialogPad).Gap(sgDialogGap).Radius(swCardRadius).Border(1, p.Border).Background(p.Background).
			Shadow(n1DlgShadow(p.Dark)).TransformOrigin(0.5, 0.5)
		// Centered: translate-[-50%] by its own height.
		if h := panel.Bounds().H; h > 0 {
			panel.Top((wh - h) / 2)
		}
		st.delPres.dialogPanel(panel, st.delOpen)
		panel.Children(func() {
			ui.Column(c).Gap(sgDialogTextY).Children(func() {
				ui.Text(c, i18n.T("settings.themeEditor.deleteTitle", "Delete Custom Theme")).FontSize(swTitleSize).FontWeight(600).
					LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
				ui.Text(c, i18n.T("settings.themeEditor.deleteDescription", "Are you sure you want to delete \"{{name}}\"? This action cannot be undone.", "name", st.delTheme.DisplayName)).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
			ui.Row(c).Gap(sgInlineX).Justify(ui.End).Children(func() {
				if tcButton(c.Key("cancel"), p, tcBtnOutline, nil, i18n.T("common.cancel", "Cancel"), st.deleting).Clicked() {
					closeIt()
				}
				if tcButton(c.Key("delete"), p, tcBtnDestructive, nil, i18n.T("common.delete", "Delete"), st.deleting).Clicked() {
					a.tcDeleteTheme(st)
				}
			})
		})
	})
}

// tcDeleteTheme is handleDeleteTheme.
func (a *App) tcDeleteTheme(st *tcPageState) {
	t := st.delTheme
	name := "custom:" + t.Name
	if a.sw.str("themeConfig.darkTheme") == name {
		a.tcSet("darkTheme", nil)
	}
	if a.sw.str("themeConfig.lightTheme") == name {
		a.tcSet("lightTheme", nil)
	}
	client, ctx := a.client, a.ctx
	if client == nil {
		st.delOpen = false
		return
	}
	st.deleting = true
	go func() {
		err := client.DeleteCustomTheme(ctx, t.ID)
		a.update(func() {
			st.deleting = false
			st.delOpen = false
			if err != nil {
				a.showError(err.Error())
				return
			}
			a.tcLoadCustoms(true)
		})
	}()
}
