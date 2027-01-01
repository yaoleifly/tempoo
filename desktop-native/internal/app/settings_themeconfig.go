package app

import (
	"fmt"
	"strconv"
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
	pluginsState   int
	full           map[string]*api.PluginTheme
	fullAsked      map[string]bool
	gen            int // bumped whenever the data changes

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
	mode   string // the appearance whose themes are listed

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
			} else if name == "qq2006" {
				tcLayColors(pal, qq2006Colors) // qq2006_skin.go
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

	// The themes of the look Alma has now, until the other ones are asked for.
	mode := st.mode
	if mode == "" {
		mode = tcModeName(p.Dark)
	}
	cfg := a.tcConfig()
	var hov *string // the tile under the pointer, of the mode on screen

	sgStack(c, func() {
		sgToolbar(c.Key("tc-tools"), func() {
			sSearchField(c, p, &st.search, T("settings.themeConfig.searchPlaceholder", "Search themes…"))
			if v, ok := sSegmented(c, p, "tc-mode", mode, []selOpt{
				{"light", T("settings.themeEditor.light", "Light")},
				{"dark", T("settings.themeEditor.dark", "Dark")},
			}, siTcSun, siTcMoon); ok {
				st.mode, mode = v, v
			}
		})

		// Win98 / QQ 2006 options
		if _, dark := a.tcModeTheme(cfg, true); dark == "win98" {
			a.tcWin98Row(c.Key("tc-win98"), p)
		} else if _, light := a.tcModeTheme(cfg, false); light == "win98" {
			a.tcWin98Row(c.Key("tc-win98"), p)
		}
		if _, light := a.tcModeTheme(cfg, false); light == "qq2006" {
			a.tcQQ2006Row(c.Key("tc-qq2006"), p)
		}

		dark := mode == "dark"
		plug, cur := a.tcModeTheme(cfg, dark)
		if plug != "" {
			cur = tcPluginHover + plug
		}
		tiles := a.tcTiles(p, dark, st.search)
		title := T("settings.themeConfig.lightThemes", "Light themes")
		if dark {
			title = T("settings.themeConfig.darkThemes", "Dark themes")
		}
		sGroupActs(c.Key("tc-"+mode), p, title, strconv.Itoa(len(tiles)), func() {
			if a.swClientOnly() { // the backend keeps them
				return
			}
			if sActText(c.Key("create-ai"), p, btnGhost, siTcSparkles, T("settings.themeConfig.createWithAI", "Create with AI"), false) {
				a.tcCreateWithAI()
			}
			if sActText(c.Key("create"), p, btnGhost, siTcPlus, T("settings.themeConfig.createTheme", "Create theme"), false) {
				st.ed.open(nil)
				st.edOpen = true
			}
		}, func() {
			if len(tiles) == 0 {
				sEmptyRow(c, p, T("settings.themeConfig.noThemesFound", "No themes match your search."), "")
				return
			}
			ui.Grid(c.Key("tiles")).Columns(4).Gap(sgSwatchGap).Padding(sgCardPadY, sgCardPadX).Children(func() {
				for _, t := range tiles {
					act, over := tcTileButton(c.Key(t.pick), p, t, cur == t.pick)
					if over && dark == p.Dark {
						pick := t.pick
						hov = &pick
						if id, ok := strings.CutPrefix(pick, tcPluginHover); ok {
							a.tcLoadPluginTheme(id) // its colors, before the dwell is up
						}
					}
					switch act {
					case tcTilePick:
						a.tcPick(cfg, t.pick, dark, p.Dark)
					case tcTileEdit:
						custom := *t.custom
						st.ed.open(&custom)
						st.ed.style = a.tcStyleOf(t.pick)
						st.ed.styleOpen = st.ed.style != (tcStyle{})
						st.edOpen = true
					case tcTileDelete:
						st.delTheme = *t.custom
						st.delOpen = true
					}
				}
			})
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

// tcTile is one theme in the grid: what a pick of it saves ("" is the
// built-in look, "custom:" and "plugin:" theirs), and its colors.
type tcTile struct {
	pick, name, tip string
	bg, fg          ui.Color
	dots            []ui.Color
	custom          *api.CustomTheme // the user's own, which can be edited
}

const (
	tcTilePick = iota + 1
	tcTileEdit
	tcTileDelete
)

type tcTileActKey struct{}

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

// ---- buttons ----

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
				ui.Text(c, i18n.T("settings.themeEditor.deleteTitle", "Delete theme?")).FontSize(swTitleSize).FontWeight(600).
					LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
				ui.Text(c, i18n.T("settings.themeEditor.deleteDescription", "“{{name}}” will be deleted. This can’t be undone.", "name", st.delTheme.DisplayName)).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
			ui.Row(c).Gap(sgInlineX).Justify(ui.End).Children(func() {
				if sButton(c.Key("cancel"), p, btnOutline, i18n.T("common.cancel", "Cancel"), st.deleting).Clicked() {
					closeIt()
				}
				if sButton(c.Key("delete"), p, btnDestructive, i18n.T("common.delete", "Delete"), st.deleting).Clicked() {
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
				a.showError(d6ErrText(err))
				return
			}
			a.tcLoadCustoms(true)
		})
	}()
}

func tcModeName(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

// tcWin98Row is the Windows 98 theme's own option.
func (a *App) tcWin98Row(c *ui.Context, p *theme.Palette) {
	sGroup(c, p, "", func() {
		on := a.sw.get("themeConfig.win98Trail") != false
		if sSwitchRow(c, p, i18n.T("settings.themeConfig.win98Trail", "Window drag trail"), "", on, false) {
			a.tcSet("win98Trail", !on)
		}
	})
}

// tcPick wears the tile's theme in the dark or the light appearance.
func (a *App) tcPick(cfg map[string]any, pick string, dark, onScreenDark bool) {
	if id, ok := strings.CutPrefix(pick, tcPluginHover); ok {
		a.tcApplyPlugin(cfg, id, dark)
	} else {
		var v any // the built-in look is no value
		if pick != "" {
			v = pick
		}
		a.tcSet(a.tcPickKV(cfg, tcSlot(dark), v)...)
	}
	if pick != "" {
		a.tcShowMode(dark, onScreenDark)
	}
}

// tcTiles are the themes of a mode that match the search: the built-in
// look, the user's own, the plugins', then the schemes.
func (a *App) tcTiles(p *theme.Palette, dark bool, search string) []tcTile {
	d := a.tcStore()
	q := strings.ToLower(strings.TrimSpace(search))
	var out []tcTile
	add := func(t tcTile) {
		if q == "" || strings.Contains(strings.ToLower(t.name), q) || strings.Contains(strings.ToLower(t.pick), q) {
			out = append(out, t)
		}
	}
	own := theme.Light()
	if dark {
		own = theme.Dark()
	}
	add(tcTile{name: i18n.T("settings.themeConfig.default", "Default"), bg: own.Background, fg: own.Foreground,
		dots: []ui.Color{own.Foreground, own.MutedForeground, own.Border}})
	if !a.swClientOnly() {
		for i := range d.customs {
			t := &d.customs[i]
			if (t.Type != "light") != dark {
				continue
			}
			tip := ""
			if t.BasedOn != "" {
				tip = i18n.T("settings.themeUi.basedOn", "Based on: {{name}}", "name", t.BasedOn)
			}
			tile := tcTileOf(t.Type, t.Base30)
			tile.pick, tile.name, tile.tip, tile.custom = "custom:"+t.Name, t.DisplayName, tip, t
			add(tile)
		}
	}
	if d.plugins != nil {
		list := d.plugins.LightThemes
		if dark {
			list = d.plugins.DarkThemes
		}
		for _, t := range list {
			tip := i18n.T("settings.themeUi.pluginBadge", "Plugin")
			if t.Author != "" {
				tip += " · " + t.Author
			}
			tile := tcTile{pick: tcPluginHover + t.ID, name: t.DisplayName, tip: tip}
			for i, col := range t.PreviewColors {
				v, ok := tcColor(col)
				switch {
				case !ok:
				case i == 0:
					tile.bg = v
				case len(tile.dots) < 4:
					tile.dots = append(tile.dots, v)
				}
			}
			tile.fg = ui.Hex("#ffffff")
			if len(t.PreviewColors) > 0 && tcIsLight(t.PreviewColors[0]) {
				tile.fg = ui.Hex("#000000")
			}
			add(tile)
		}
	}
	for _, t := range tcThemesOf(tcModeName(dark)) {
		b := tcThemes[t.name]
		if b == nil {
			continue
		}
		tile := tcTileOf(b.Type, b.Base30)
		tile.pick, tile.name = t.name, t.displayName
		add(tile)
	}
	return out
}

func tcTileOf(typ string, b30 map[string]string) tcTile {
	return tcTile{bg: tcC(b30["black"]), fg: tcC(b30["white"]),
		dots: []ui.Color{tcC(b30["blue"]), tcC(b30["green"]), tcC(b30["red"]), tcC(b30["purple"])}}
}

// tcTileButton is a theme as it looks: two lines of its text and its
// colors on its own ground, its name under it. The one worn has a ring
// round it. The user's own can be edited and deleted while the pointer is
// on it. It returns what was asked for and whether the pointer is on it.
func tcTileButton(c *ui.Context, p *theme.Palette, t tcTile, on bool) (act int, over bool) {
	b := ui.ButtonBase(c).Column().Gap(sgStep4).AlignItems(ui.Stretch).Justify(ui.Start).Label(t.name)
	if t.tip != "" {
		b.Tooltip(t.tip)
	}
	over = b.Hovered()
	line, name, weight := ui.Transparent, p.MutedForeground, 400
	switch {
	case on:
		line, name, weight = p.Foreground, p.Foreground, 500
	case over:
		line, name = p.Border, p.Foreground
	}
	inner := false
	b.Children(func() {
		r := w3Num(swCardRadius, 0)
		ui.Column(c).Padding(sgStep2).Radius(r+w3Num(sgStep2+1.5, 0)).Border(1.5, line).Transition(colorFade(hoverDuration)).Children(func() {
			ui.Column(c).Height(sgTileH).Padding(sgStep10).Justify(ui.SpaceBetween).Radius(r).Border(sgRule, p.Border).Background(t.bg).Children(func() {
				ui.Column(c).Gap(sgStep4).Children(func() {
					ui.Box(c).Width(40).Height(3).Radius(1.5).Background(t.fg.Alpha(0.85))
					ui.Box(c).Width(26).Height(3).Radius(1.5).Background(t.fg.Alpha(0.35))
				})
				ui.Row(c).Gap(sgStep4).Children(func() {
					for i, col := range t.dots {
						ui.Box(c.Key(i)).Size(sgDotSm, sgDotSm).Radius(sgDotSm / 2).Background(col)
					}
				})
			})
		})
		ui.Row(c).Height(sgActH).AlignItems(ui.Center).Padding(0, sgStep4).Gap(sgStep2).Children(func() {
			ui.Text(c, t.name).FontSize(textSm).FontWeight(weight).LineHeight(lhSm).TextColor(name).MaxLines(1).Ellipsis("…").Shrink(1).Grow(1).MinWidth(0)
			if t.custom == nil {
				return
			}
			op := float32(0)
			if over {
				op = 1
			}
			op = fadeValue(b, tcTileActKey{}, op, hoverDuration)
			edit := n1WsIconBtn(c.Key("edit"), p, luPencil, i18n.T("common.edit", "Edit"), p.MutedForeground, p.Foreground, n1WsIconXs, op)
			del := n1WsIconBtn(c.Key("del"), p, luTrash2, i18n.T("common.delete", "Delete"), p.MutedForeground, p.Destructive, n1WsIconXs, op)
			inner = edit.Hovered() || del.Hovered()
			if edit.Clicked() {
				act = tcTileEdit
			}
			if del.Clicked() {
				act = tcTileDelete
			}
		})
	})
	if act == 0 && b.Clicked() && !inner {
		act = tcTilePick
	}
	return act, over
}
