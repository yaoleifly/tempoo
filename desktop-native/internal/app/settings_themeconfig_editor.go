package app

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ThemeEditorDialog.tsx: create or edit a custom Base46 theme, in Simple
// mode (4 colors and presets) or Advanced mode (every base_30 / base_16
// color, clone, Lua import and JSON export), with a live ThemePreview.

type tcEditSig struct {
	simple    tcSimple
	typ, mode string
}

type tcEditor struct {
	editing     *api.CustomTheme
	displayName string
	typ         string
	base30      map[string]string
	base16      map[string]string
	basedOn     string
	mode        string // simple | advanced
	tab         string // base30 | base16 | import
	importText  string
	simple      tcSimple
	saving      bool
	clone       string
	collapsed   map[string]bool
	sig         tcEditSig
	sigSet      bool

	typeSel, cloneSel selectState
	pickers           map[string]*tcPicker

	// The style beyond the colours (tc_style.go), folded by default.
	style                tcStyle
	styleOpen            bool
	chromeSel, cornerSel selectState
}

func tcCopyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// open is the reset effect run when the dialog opens.
func (e *tcEditor) open(t *api.CustomTheme) {
	*e = tcEditor{editing: t, typ: "dark", base30: tcDefaultBase30(), base16: tcDefaultBase16(),
		mode: "simple", tab: "base30", simple: tcDefaultSimple,
		collapsed: map[string]bool{}, pickers: map[string]*tcPicker{}}
	if t != nil {
		e.displayName = t.DisplayName
		if t.Type != "" {
			e.typ = t.Type
		}
		if len(t.Base30) > 0 {
			e.base30 = tcCopyMap(t.Base30)
		}
		if len(t.Base16) > 0 {
			e.base16 = tcCopyMap(t.Base16)
		}
		e.basedOn = t.BasedOn
		// Simple mode shows the theme's own four colours, never the
		// defaults. A theme those four don't regenerate (tuned in Advanced)
		// opens in Advanced, so Simple never stands for colours it isn't.
		if s, ok := tcSimpleOf(e.base30, e.base16); ok {
			e.simple = s
			if !tcGeneratesTheme(s, e.typ, e.base30, e.base16) {
				e.mode = "advanced"
			}
		} else {
			e.mode = "advanced"
		}
	}
	// The regenerate effect fires on later changes, not on the open.
	e.sig, e.sigSet = tcEditSig{e.simple, e.typ, e.mode}, true
}

// regen is the effect that regenerates the scheme from the simple colors
// whenever they, the type or the mode change while in Simple mode.
func (e *tcEditor) regen() {
	sig := tcEditSig{e.simple, e.typ, e.mode}
	if e.sigSet && sig == e.sig {
		return
	}
	e.sig, e.sigSet = sig, true
	if e.mode == "simple" {
		prev := e.base30
		e.base30, e.base16 = tcGenerate(e.simple, e.typ)
		// The optional colors aren't derived from the four: keep them.
		for _, g := range tcBase30Groups {
			for _, k := range g.keys {
				if v := prev[k]; g.optional && v != "" {
					e.base30[k] = v
				}
			}
		}
	}
}

func (e *tcEditor) setMode(m string) {
	if e.mode != m {
		e.mode = m
		// The inner Tabs and the clone Select remount with the content.
		e.tab, e.clone = "base30", ""
		e.collapsed = map[string]bool{}
	}
}

func (e *tcEditor) innerOpen() bool {
	if e.typeSel.open || e.cloneSel.open || e.chromeSel.open || e.cornerSel.open {
		return true
	}
	for _, pk := range e.pickers {
		if pk.open {
			return true
		}
	}
	return false
}

func (e *tcEditor) internalName() string {
	if e.editing != nil && e.editing.Name != "" {
		return e.editing.Name
	}
	return tcInternalName(e.displayName)
}

// The dialog's own text colors (text-gray-800, text-gray-700, text-gray-500).
func tcDlgFg(p *theme.Palette) ui.Color {
	if p.Dark {
		return p.Foreground
	}
	return ui.Hex("#1e2939")
}

func tcLabel(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textSm).FontWeight(500).LineHeight(1).TextColor(tcDlgFg(p))
}

func tcXs(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
}

// tcEditorDialog is the ThemeEditorDialog.
func (a *App) tcEditorDialog(c *ui.Context, p *theme.Palette, st *tcPageState) {
	e := &st.ed
	if e.pickers == nil {
		e.pickers = map[string]*tcPicker{}
		e.collapsed = map[string]bool{}
	}
	if st.edOpen {
		e.regen()
	}
	ww, wh := c.Size()
	T := i18n.T
	closeIt := func() { st.edOpen = false }
	escape := !e.innerOpen()
	tcModal(c, "tc-editor", &st.edPres, st.edOpen, escape, closeIt, func(b ui.Element) {
		frost(b, st.edPres.was && !st.edPres.leaving && !st.edPres.entering, 3, ui.RGBA(0, 0, 0, 0.3))
	}, func(v float32) {
		w := min(float32(936), ww-26)
		bg, edge := ui.Hex("#ffffff"), ui.RGBA(229, 231, 235, 0.6)
		titleFg, descFg := ui.Hex("#364153"), ui.Hex("#6a7282")
		if p.Dark {
			bg, edge = ui.Hex("#262626"), ui.Hex("#404040").Alpha(0.5)
			titleFg, descFg = ui.Hex("#e5e7eb"), ui.Hex("#99a1af")
		}
		// max-h-[90vh] with a scrolling body, as ThemeEditorDialog.tsx: a
		// window shorter than the editor kept it from overflowing past the
		// top, under the traffic lights (Lifesign).
		panel := ui.Column(c.Key("tc-editor-panel")).Absolute().Left((ww-w)/2).Top(wh/2).Width(w).MaxHeight(wh*0.9).
			Padding(sgStep16).Gap(sgStep10).Radius(12.125).Border(1, edge).Background(bg).
			Shadow(n1DlgShadow(p.Dark)).TransformOrigin(0.5, 0.5)
		if h := panel.Bounds().H; h > 0 {
			panel.Top(max(0, (wh-h)/2))
		}
		st.edPres.dialogPanel(panel, st.edOpen)
		panel.Children(func() {
			// Header
			ui.Column(c).Gap(sgStep4).Shrink(0).Children(func() {
				title := T("settings.themeEditor.createTitle", "Create Custom Theme")
				desc := T("settings.themeEditor.createDescription", "Design your own color scheme with 30 UI colors and 16 syntax highlighting colors.")
				if e.editing != nil {
					title = T("settings.themeEditor.editTitle", "Edit Custom Theme")
					desc = T("settings.themeEditor.editDescription", "Modify your custom color scheme.")
				}
				ui.Text(c, title).FontSize(13).FontWeight(500).LineHeight(1).LetterSpacing(-0.325).TextColor(titleFg)
				ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(descFg)
			})
			// Body
			ui.Scroll(c.Key("tc-editor-body")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
				ui.Row(c).Gap(sgStep12).AlignItems(ui.Start).Children(func() {
					ui.Column(c).Grow(1).Shrink(1).Width(0).Children(func() {
						a.tcEditorLeft(c, p, e)
					})
					ui.Column(c).Width(260).Shrink(0).Children(func() {
						tcLabel(c, p, T("settings.themeEditor.preview", "Preview")).Margin(0, 0, sgStep6, 0)
						name := e.displayName
						if name == "" {
							name = "Preview"
						}
						tcThemePreview(c, name, e.typ, e.base30, e.base16)
					})
				})
			})
			// Footer
			ui.Row(c).Gap(sgStep6).Justify(ui.End).Shrink(0).Children(func() {
				if sButton(c.Key("tc-ed-cancel"), p, btnOutline, T("common.cancel", "Cancel"), false).Clicked() {
					closeIt()
				}
				label := T("common.save", "Save")
				if e.saving {
					label = T("common.saving", "Saving…")
				}
				if sButton(c.Key("tc-ed-save"), p, btnPrimary, label, e.saving).Clicked() {
					a.tcSaveTheme(st)
				}
			})
		})
	})
}

func (a *App) tcEditorLeft(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	fg := tcDlgFg(p)
	// Basic info
	ui.Grid(c).Columns(2).Gap(sgStep10).Margin(0, 0, sgStep12, 0).Children(func() {
		ui.Column(c).Children(func() {
			tcLabel(c, p, T("settings.themeEditor.displayName", "Display Name")).Margin(0, 0, sgStep10, 0)
			in := ui.TextInputBase(c.Key("tc-ed-name"), &e.displayName).Placeholder("My Custom Theme").
				PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(fg).FontSize(textSm).LineHeight(lhSm).
				Height(swControlH).Radius(radiusMd).Border(1, p.Input).Background(ui.Transparent).
				Padding(0, sgStep10)
			if p.Dark {
				in.Background(p.Input.Alpha(0.3))
			}
			if in.Focused() {
				in.BorderColor(p.Ring)
			}
			mpRing(in, p, in.Focused()) // mp_settings.go: the border snaps, the ring fades
		})
		ui.Column(c).AlignItems(ui.Start).Children(func() {
			tcLabel(c, p, T("settings.themeEditor.type", "Type")).Margin(0, 0, sgStep10, 0)
			if v, ok := tcSelect(c.Key("tc-ed-type"), p, &e.typeSel, e.typ, "", 0, []tcSelItem{
				{value: "dark", label: T("settings.themeEditor.dark", "Dark")},
				{value: "light", label: T("settings.themeEditor.light", "Light")},
			}); ok {
				e.typ = v
			}
		})
	})

	// Mode tabs
	if m, ok := tcTabs(c.Key("tc-ed-mode"), p, e.mode, 4.875, []tcTab{
		{"simple", T("settings.themeEditor.simpleMode", "Simple"), siTcSparkles},
		{"advanced", T("settings.themeEditor.advancedMode", "Advanced"), siTcSettings2},
	}); ok {
		e.setMode(m)
	}
	ui.Box(c).Height(9.75)

	if e.mode == "simple" {
		a.tcSimpleMode(c, p, e)
	} else {
		a.tcAdvancedMode(c, p, e)
	}
	a.tcStyleSection(c.Key("tc-style"), p, e)
}

// tcStyleSection is the scheme's style beyond its colours: the retro
// window chrome, square corners and the font. Folded until opened.
func (a *App) tcStyleSection(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	fg := tcDlgFg(p)
	ui.Column(c).Margin(sgStep12, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(sgStep10, 0, 0, 0).Gap(sgStep10).Children(func() {
		h := ui.ButtonBase(c.Key("head")).AlignItems(ui.Center).Gap(sgStep6).Label(T("settings.themeEditor.style", "Style"))
		h.Children(func() {
			ic := siTcChevronRight
			if e.styleOpen {
				ic = siTcChevronDown
			}
			ui.Icon(c, ic).Size(13, 13).TextColor(p.MutedForeground)
			tcLabel(c, p, T("settings.themeEditor.style", "Style"))
		})
		if h.Clicked() {
			e.styleOpen = !e.styleOpen
		}
		if !e.styleOpen {
			return
		}
		ui.Grid(c).Columns(3).Gap(sgStep10).Children(func() {
			ui.Column(c).AlignItems(ui.Stretch).Children(func() {
				tcLabel(c, p, T("settings.themeEditor.windowStyle", "Window")).Margin(0, 0, sgStep6, 0)
				if v, ok := tcSelect(c.Key("tc-chrome"), p, &e.chromeSel, e.style.chrome+"·", "", 0, []tcSelItem{
					{value: "·", label: T("settings.themeEditor.windowModern", "Modern")},
					{value: "win98·", label: "Windows 98"},
					{value: "winxp·", label: "Windows XP"},
					{value: "longhorn·", label: "Longhorn"},
					{value: "longhorn-dark·", label: "Longhorn Dark"},
				}); ok {
					e.style.chrome = strings.TrimSuffix(v, "·")
				}
			})
			ui.Column(c).AlignItems(ui.Stretch).Children(func() {
				tcLabel(c, p, T("settings.themeEditor.corners", "Corners")).Margin(0, 0, sgStep6, 0)
				cur := "rounded"
				if e.style.square || e.style.chrome != "" {
					cur = "square"
				}
				if v, ok := tcSelect(c.Key("tc-corners"), p, &e.cornerSel, cur, "", 0, []tcSelItem{
					{value: "rounded", label: T("settings.themeEditor.cornersRounded", "Rounded")},
					{value: "square", label: T("settings.themeEditor.cornersSquare", "Square")},
				}); ok {
					e.style.square = v == "square"
				}
			})
			ui.Column(c).Children(func() {
				tcLabel(c, p, T("settings.themeEditor.font", "Font")).Margin(0, 0, sgStep6, 0)
				in := ui.TextInputBase(c.Key("tc-font"), &e.style.font).Placeholder(T("settings.themeEditor.fontSystem", "System")).
					PlaceholderColor(p.MutedForeground.Alpha(0.6)).TextColor(fg).FontSize(textSm).LineHeight(lhSm).
					Height(swControlH).Radius(radiusMd).Border(1, p.Input).Background(ui.Transparent).Padding(0, sgStep10)
				if p.Dark {
					in.Background(p.Input.Alpha(0.3))
				}
				if in.Focused() {
					in.BorderColor(p.Ring)
				}
				mpRing(in, p, in.Focused())
			})
		})
		a.tcBgRow(c.Key("tc-bg"), p, e) // tc_bg.go
	})
}

// tcBgRow is the Style's background image: Choose…, then the picture's
// thumbnail with Change and Remove.
func (a *App) tcBgRow(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	ui.Column(c).AlignItems(ui.Stretch).Children(func() {
		tcLabel(c, p, T("settings.themeEditor.background", "Background")).Margin(0, 0, sgStep6, 0)
		ui.Row(c).AlignItems(ui.Center).Gap(sgStep6).Children(func() {
			if e.style.bg != "" {
				if bm := tcBgBitmap(e.style.bg, func() { a.update(func() {}) }); bm != nil {
					ui.Image(c.Key("thumb"), bm).Fit(ui.Cover).Size(48, 30).Radius(radiusMd).Border(1, p.Border)
				}
			}
			label := T("settings.themeEditor.backgroundChoose", "Choose Image…")
			if e.style.bg != "" {
				label = T("settings.themeEditor.backgroundChange", "Change…")
			}
			if tcButton(c.Key("choose"), p, tcBtnOutlineSm, siTcUpload, label, false).Clicked() {
				a.tcBgPick(e)
			}
			if e.style.bg != "" && tcButton(c.Key("remove"), p, tcBtnGhostDestructive, siTcTrash2, T("settings.themeEditor.backgroundRemove", "Remove"), false).Clicked() {
				e.style.bg = ""
			}
		})
	})
}

// tcBgPick opens the system panel for the background image and keeps a
// copy of the pick.
func (a *App) tcBgPick(e *tcEditor) {
	if a.win == nil {
		return
	}
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Filters: []mygo.FileFilter{{Name: "Images", Extensions: tcBgExtensions}}})
		if err != nil || len(paths) == 0 {
			return
		}
		dst, err := tcBgImport(paths[0])
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			e.style.bg = dst
		})
	}()
}

func (a *App) tcSimpleMode(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	fg := tcDlgFg(p)
	ui.Column(c.Key("tc-simple")).Gap(sgStep12).Children(func() {
		ui.Text(c, T("settings.themeEditor.simpleModeDesc", "Pick 4 colors and we'll generate a complete theme for you.")).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		ui.Column(c).Children(func() {
			tcLabel(c, p, T("settings.themeEditor.presets", "Quick Start Presets")).Margin(0, 0, sgStep6, 0)
			ui.Row(c).Wrap().Gap(sgStep6).Children(func() {
				for _, pr := range tcPresets {
					cols := pr.dark
					if e.typ == "light" {
						cols = pr.light
					}
					b := ui.ButtonBase(c.Key("preset-"+pr.key)).Height(28).Padding(0, sgStep10).Radius(radiusMd).
						Border(1, p.Border).AlignItems(ui.Center).Gap(sgStep6).Label(pr.name)
					if b.Hovered() {
						b.Background(rowHover(p))
					} else {
						b.Background(ui.Transparent)
					}
					b.Transition(colorFade(hoverDuration))
					b.Children(func() {
						ui.Row(c).Gap(sgStep2).Children(func() {
							for _, h := range []string{cols.background, cols.accent, cols.secondary} {
								ui.Box(c).Size(9.75, 9.75).Radius(radiusSm).Background(tcC(h))
							}
						})
						ui.Text(c, pr.name).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
					})
					if b.Clicked() {
						e.simple = cols
						if e.displayName == "" {
							e.displayName = pr.name
						}
					}
				}
			})
		})
		ui.Grid(c).Columns(2).Gap(sgStep12).Children(func() {
			fields := []struct {
				key, label, desc string
				val              *string
			}{
				{"background", T("settings.themeEditor.backgroundColor", "Background"), T("settings.themeEditor.backgroundColorDesc", "Main background color"), &e.simple.background},
				{"foreground", T("settings.themeEditor.foregroundColor", "Text"), T("settings.themeEditor.foregroundColorDesc", "Main text color"), &e.simple.foreground},
				{"accent", T("settings.themeEditor.accentColor", "Accent"), T("settings.themeEditor.accentColorDesc", "Buttons, links, highlights"), &e.simple.accent},
				{"secondary", T("settings.themeEditor.secondaryColor", "Secondary"), T("settings.themeEditor.secondaryColorDesc", "Success states, info"), &e.simple.secondary},
			}
			for _, f := range fields {
				ui.Column(c.Key("simple-" + f.key)).Gap(sgStep4).Children(func() {
					tcLabel(c, p, f.label)
					tcXs(c, p, f.desc)
					if v, ok := e.colorPicker(c, p, "simple-"+f.key, *f.val, 0); ok {
						*f.val = v
					}
				})
			}
		})
		ui.Text(c, T("settings.themeEditor.switchToAdvanced", "Switch to Advanced mode to fine-tune individual colors.")).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(sgStep10, 0, 0, 0)
	})
}

func (a *App) tcAdvancedMode(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	fg := tcDlgFg(p)
	if t, ok := tcTabs(c.Key("tc-ed-tab"), p, e.tab, 3.25, []tcTab{
		{"base30", T("settings.themeEditor.uiColors", "UI Colors"), siTcPalette},
		{"base16", T("settings.themeEditor.syntaxColors", "Syntax"), siTcCode},
		{"import", T("settings.themeEditor.import", "Import/Export"), siTcUpload},
	}); ok {
		e.tab = t
	}
	ui.Box(c).Height(6.5)

	// Clone from a built-in theme
	items := []tcSelItem{{header: true, label: T("settings.themeEditor.darkThemes", "Dark Themes")}}
	for _, t := range tcThemesOf("dark") {
		items = append(items, tcSelItem{value: t.name, label: t.displayName})
	}
	items = append(items, tcSelItem{header: true, mt: 3.25, label: T("settings.themeEditor.lightThemes", "Light Themes")})
	for _, t := range tcThemesOf("light") {
		items = append(items, tcSelItem{value: t.name, label: t.displayName})
	}
	ui.Row(c).Margin(0, 0, sgStep10, 0).Children(func() {
		if v, ok := tcSelect(c.Key("tc-ed-clone"), p, &e.cloneSel, e.clone, T("settings.themeEditor.selectTheme", "Select a theme to clone..."), 0, items); ok {
			if src := tcThemes[v]; src != nil {
				e.clone = v
				e.base30, e.base16 = tcCopyMap(src.Base30), tcCopyMap(src.Base16)
				e.typ = src.Type
				e.basedOn = v
			}
		}
	})

	switch e.tab {
	case "base30", "base16":
		groups, vals := tcBase30Groups, e.base30
		if e.tab == "base16" {
			groups, vals = tcBase16Groups, e.base16
		}
		ui.Scroll(c.Key("tc-groups-" + e.tab)).Height(280).Children(func() {
			ui.Column(c).Gap(sgStep10).Padding(0, sgStep10, 0, 0).Children(func() {
				for _, g := range groups {
					a.tcColorGroup(c.Key(g.title), p, e, g, vals)
				}
			})
		})
	case "import":
		ui.Column(c.Key("tc-import")).Gap(sgStep10).Children(func() {
			ui.Column(c).Children(func() {
				tcLabel(c, p, T("settings.themeEditor.importLua", "Import from NvChad Lua")).Margin(0, 0, sgStep10, 0)
				// x2_textarea.go: the resizer
				ta := x2TaArea(c.Key("tc-import-text"), p, &e.importText, 104).
					Placeholder(T("settings.themeEditor.importPlaceholder", "Paste your NvChad theme Lua code here...")).
					PlaceholderColor(p.MutedForeground).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(fg).
					Padding(sgStep6, sgStep10).Radius(radiusMd).Border(1, p.Input).Background(ui.Transparent)
				if p.Dark {
					ta.Background(p.Input.Alpha(0.3))
				}
				if ta.Focused() {
					ta.BorderColor(p.Ring)
				}
				mpRing(ta, p, ta.Focused()) // mp_settings.go: the border snaps, the ring fades
				ui.Row(c).Margin(sgStep6, 0, 0, 0).Children(func() {
					if tcButton(c.Key("tc-import-btn"), p, tcBtnPrimarySm, siTcUpload, T("settings.themeEditor.importButton", "Import"), strings.TrimSpace(e.importText) == "").Clicked() {
						if b30, b16, typ, ok := tcParseLua(e.importText); ok {
							e.base30, e.base16, e.typ = b30, b16, typ
							e.importText = ""
						} else {
							a.showError(T("settings.themeEditor.importFailed", "Failed to import theme. Please check the format."))
						}
					}
				})
			})
			ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(sgStep10, 0, 0, 0).Children(func() {
				tcLabel(c, p, T("settings.themeEditor.exportJSON", "Export as JSON"))
				tcXs(c, p, T("settings.themeEditor.exportDescription", "Copy the theme configuration as JSON to your clipboard.")).Margin(0, 0, sgStep6, 0)
				ui.Row(c).Children(func() {
					icon, label := siTcCopy, T("settings.themeEditor.copyJSON", "Copy to Clipboard")
					if a.ux21Copied(c, "tc-export") {
						icon, label = artGICheck, T("common.copied", "Copied")
					}
					if tcButton(c.Key("tc-export-btn"), p, tcBtnOutlineSm, icon, label, false).Clicked() {
						a.ux21Copy(c, "tc-export", e.exportJSON())
					}
				})
			})
		})
	}
}

// exportJSON is handleExportJSON's JSON.stringify(data, null, 2), keys
// in the object's order.
func (e *tcEditor) exportJSON() string {
	type out struct {
		Name        string            `json:"name"`
		DisplayName string            `json:"displayName"`
		Type        string            `json:"type"`
		Base30      map[string]string `json:"base_30"`
		Base16      map[string]string `json:"base_16"`
	}
	b, _ := json.MarshalIndent(out{e.internalName(), e.displayName, e.typ, e.base30, e.base16}, "", "  ")
	return string(b)
}

// tcColorGroup is ColorGroup: a collapsible card of one group's colors.
func (a *App) tcColorGroup(c *ui.Context, p *theme.Palette, e *tcEditor, g tcColorGroup, vals map[string]string) {
	expanded := !e.collapsed[g.title]
	if g.optional {
		expanded = e.collapsed[g.title] // starts folded: rarely changed
	}
	val := func(k string) string {
		if v := vals[k]; v != "" {
			return v
		}
		if g.optional {
			return e.optionalDefault(k)
		}
		return "#000000"
	}
	ui.Column(c).Background(p.Card).Border(1, p.Muted).Radius(12.125).Padding(sgStep16).Gap(sgStep20).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1)).Children(func() {
		h := ui.ButtonBase(c.Key("head")).Column().Padding(sgStep10, sgStep12).Gap(sgStep4).AlignItems(ui.Stretch).Label(g.title)
		if h.Hovered() {
			h.Background(rowHover(p))
		} else {
			h.Background(ui.Transparent)
		}
		h.Transition(colorFade(hoverDuration))
		h.Children(func() {
			ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
					ic := siTcChevronDown
					if !expanded {
						ic = siTcChevronRight
					}
					ui.Icon(c, ic).Size(13, 13).TextColor(p.MutedForeground)
					ui.Text(c, g.title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.CardForeground)
				})
				ui.Row(c).Gap(sgStep4).AlignItems(ui.Center).Children(func() {
					for i, k := range g.keys {
						if i >= 6 {
							break
						}
						ui.Box(c).Size(13, 13).Radius(radiusSm).Border(1, p.Border).Background(tcC(val(k)))
					}
					if n := len(g.keys) - 6; n > 0 {
						tcXs(c, p, "+"+itoa(n))
					}
				})
			})
			if g.desc != "" {
				tcXs(c, p, g.desc).Margin(sgStep4, 0, 0, sgStep20)
			}
		})
		if h.Clicked() {
			e.collapsed[g.title] = !e.collapsed[g.title]
		}
		if !expanded {
			return
		}
		ui.Column(c).Padding(0, sgCardPadX, sgCardPadY, sgCardPadX).Gap(sgStep4).Children(func() {
			for _, k := range g.keys {
				ui.Row(c.Key(k)).Padding(sgStep4, 0).Gap(sgStep10).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, k).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
						// A set optional color can go back to following the theme.
						if g.optional && vals[k] != "" {
							r := ui.ButtonBase(c.Key("clear")).Padding(0, sgStep4).Radius(radiusSm).Label(i18n.T("settings.reset.toDefault", "Reset to default"))
							r.Children(func() {
								ui.Text(c, i18n.T("settings.reset.toDefault", "Reset to default")).FontSize(textXs).TextColor(p.MutedForeground)
							})
							if r.Clicked() {
								delete(vals, k)
							}
						}
					})
					if v, ok := e.colorPicker(c, p, e.tab+"-"+k, val(k), 104); ok {
						vals[k] = v
					}
				})
			}
		})
	})
}

// optionalDefault is the color an unset optional key follows in the theme
// being edited, as #rrggbb.
func (e *tcEditor) optionalDefault(k string) string {
	b30 := tcCopyMap(e.base30)
	if slices.Contains(tcBubbleKeys, k) {
		delete(b30, k)
		v := tcMap(e.typ, b30)
		if k == "chat_bubble_fg" {
			return apCSSHex(v.chatUserFg)
		}
		return apCSSHex(v.chatUserBg)
	}
	for _, key := range tcInlineCodeKeys {
		delete(b30, key)
	}
	pal := tcPaletteFrom(e.typ == "dark", tcMap(e.typ, b30))
	bg, fg := fb1InlineCode(pal, pal.Foreground.Alpha(.9))
	bg = bg.Over(pal.Background)
	if k == "inline_code_fg" {
		return apCSSHex(fg.Over(bg))
	}
	return apCSSHex(bg)
}

// tcSaveTheme is handleSave plus ThemeSettings' handleSaveTheme.
func (a *App) tcSaveTheme(st *tcPageState) {
	e := &st.ed
	T := i18n.T
	if strings.TrimSpace(e.displayName) == "" || e.internalName() == "" {
		a.showError(T("settings.themeEditor.displayNameRequired", "Please enter a display name"))
		return
	}
	client, ctx := a.client, a.ctx
	if client == nil {
		a.showError(T("settings.themeEditor.saveFailed", "Failed to save theme"))
		return
	}
	in := api.CustomThemeInput{Name: e.internalName(), DisplayName: e.displayName, Type: e.typ,
		Base30: tcCopyMap(e.base30), Base16: tcCopyMap(e.base16), BasedOn: e.basedOn}
	editing := e.editing
	style, key := e.style, "custom:"+in.Name
	e.saving = true
	go func() {
		var err error
		if editing != nil {
			_, err = client.UpdateCustomTheme(ctx, editing.ID, in)
		} else {
			_, err = client.CreateCustomTheme(ctx, in)
		}
		a.update(func() {
			e.saving = false
			if err != nil {
				msg := err.Error()
				if msg == "" {
					msg = T("settings.themeEditor.saveFailed", "Failed to save theme")
				}
				a.showError(msg)
				return
			}
			st.edOpen = false // the dialog closing, the card in the list, say it (ux21)
			style.font = strings.TrimSpace(style.font)
			if style != a.tcStyleOf(key) {
				a.tcSet("styles."+key, style.value()) // tc_style.go
			}
			a.tcLoadCustoms(true)
		})
	}()
}

// ---- ThemePreview ----

func tcThemePreview(c *ui.Context, name, typ string, b30, b16 map[string]string) {
	v := tcMap(typ, b30)
	fgOn := func(hex string) ui.Color {
		if tcIsLight(hex) {
			return ui.Hex("#000000")
		}
		return ui.Hex("#ffffff")
	}
	pick := func(a, b string) ui.Color {
		if s := b16[a]; s != "" {
			return tcC(s)
		}
		return tcC(b30[b])
	}
	codeBg := pick("base00", "black")
	ui.Column(c.Key("tc-preview")).Width(260).Radius(8.125).Border(1, v.border).Clip().Background(v.background).Children(func() {
		ui.Row(c).Padding(sgStep6, sgStep10).Gap(sgStep6).AlignItems(ui.Center).Background(v.sidebar).
			BorderWidth(0, 0, 1, 0).BorderColor(v.border).Children(func() {
			ui.Row(c).Gap(sgStep4).Children(func() {
				for _, col := range []ui.Color{ui.RGBA(239, 68, 68, 0.8), ui.RGBA(234, 179, 8, 0.8), ui.RGBA(34, 197, 94, 0.8)} {
					ui.Box(c).Size(9.75, 9.75).Radius(4.875).Background(col)
				}
			})
			ui.Text(c, name).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(v.sidebarFg).Margin(0, 0, 0, sgStep6).MaxLines(1).Ellipsis("…")
		})
		ui.Row(c).Height(204).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Width(78).Shrink(0).Background(v.sidebar).BorderWidth(0, 1, 0, 0).BorderColor(v.sidebarBorder).
				Padding(sgStep6).Gap(sgStep4).Children(func() {
				ui.Text(c, "Selected Item").FontSize(textXs).LineHeight(lhXs).Padding(sgStep4, sgStep6).Radius(3.25).
					Background(v.sidebarAccent).TextColor(v.sidebarAccFg)
				ui.Text(c, "Menu Item 1").FontSize(textXs).LineHeight(lhXs).Padding(sgStep4, sgStep6).TextColor(v.sidebarFg)
				ui.Text(c, "Menu Item 2").FontSize(textXs).LineHeight(lhXs).Padding(sgStep4, sgStep6).TextColor(v.sidebarFg)
			})
			ui.Column(c).Grow(1).Shrink(1).Width(0).Padding(sgStep10, sgStep10, sgStep12, sgStep10).Background(v.background).Clip().Children(func() {
				ui.Text(c, "Message").FontSize(textXs).LineHeight(lhXs).Padding(sgStep4, sgStep10).Margin(0, 0, sgStep10, 0).
					Radius(10, 2, 10, 10).AlignSelf(ui.End).Background(v.chatUserBg).TextColor(v.chatUserFg)
				ui.Column(c).Radius(radiusMd).Border(1, v.border).Padding(sgStep10).Margin(0, 0, sgStep10, 0).Background(v.card).Children(func() {
					ui.Text(c, "Card Title").FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(v.cardFg).Margin(0, 0, sgStep4, 0)
					ui.Text(c, "This is muted text content.").FontSize(textXs).LineHeight(lhXs).TextColor(v.mutedFg)
				})
				ui.Row(c).Wrap().Gap(sgStep6).Margin(0, 0, sgStep10, 0).Children(func() {
					for _, b := range []struct {
						label string
						bg    ui.Color
						hex   string
					}{{"Primary", v.primary, v.primaryHex}, {"Secondary", v.secondary, v.secondaryHex}, {"Delete", v.destructive, v.destructiveHex}} {
						ui.Text(c, b.label).FontSize(textXs).LineHeight(lhXs).Padding(sgStep4, sgStep10).Radius(3.25).
							Background(b.bg).TextColor(fgOn(b.hex))
					}
				})
				mono := theme.FontMono
				ui.Box(c).Radius(3.25).Padding(sgStep6).Background(codeBg).Children(func() {
					ui.RichText(c,
						ui.Span{Text: "const ", Font: mono, Size: textXs, Color: pick("base0E", "purple")},
						ui.Span{Text: "message", Font: mono, Size: textXs, Color: pick("base08", "red")},
						ui.Span{Text: " = ", Font: mono, Size: textXs, Color: pick("base05", "white")},
						ui.Span{Text: "\"Hello\"", Font: mono, Size: textXs, Color: pick("base0B", "green")},
						ui.Span{Text: ";", Font: mono, Size: textXs, Color: pick("base05", "white")},
					).LineHeight(lhXs)
				})
			})
		})
	})
}

// ---- tabs ----

type tcTab struct {
	value, label string
	icon         *ui.SVG
}

type tcTabFgKey struct{}

// tcTabs is a TabsList of equal triggers (grid w-full grid-cols-n).
func tcTabs(c *ui.Context, p *theme.Palette, cur string, iconGap float32, tabs []tcTab) (string, bool) {
	picked, ok := "", false
	ui.Grid(c).Columns(len(tabs)).Height(32.5).Padding(sgStep4).Radius(7.375).Background(p.Muted).Children(func() {
		for _, t := range tabs {
			active := t.value == cur
			b := ui.ButtonBase(c.Key(t.value)).Height(26).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
				Gap(iconGap).Padding(0, sgStep10).Label(t.label)
			fg := p.MutedForeground
			if active {
				fg = p.Foreground
				b.Background(p.Background) // tabs.tsx: data-[state=active]:bg-background in both schemes
				b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
			} else {
				b.Background(ui.Transparent)
			}
			b.Transition(colorFade(hoverDuration))
			fg = fadeColor(b, tcTabFgKey{}, fg, hoverDuration)
			b.Children(func() {
				ui.Icon(c, t.icon).Size(textSm, textSm).TextColor(fg)
				ui.Text(c, t.label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			})
			if b.Clicked() && !active {
				picked, ok = t.value, true
			}
		}
	})
	return picked, ok
}

// ---- select ----

type tcSelItem struct {
	value, label string
	header       bool
	mt           float32
}

// tcSelect is the dialog's Select: a w-fit trigger (rounded-md, the
// placeholder muted) over a popper list with optional group labels.
func tcSelect(c *ui.Context, p *theme.Palette, st *selectState, value, placeholder string, width float32, items []tcSelItem) (string, bool) {
	cur, isPh := placeholder, true
	for _, o := range items {
		if !o.header && o.value == value && value != "" {
			cur, isPh = o.label, false
		}
	}
	trig := ui.ButtonBase(c.Key("trigger")).Height(swControlH).Padding(sgStep6, sgStep10).Radius(radiusMd).
		Border(1, p.Input).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgStep6).Label(cur)
	if width > 0 {
		trig.Width(width)
	} else if width < 0 {
		trig.FillWidth() // w-full (the board form's place)
	}
	if p.Dark {
		bg := p.Input.Alpha(0.3)
		if trig.Hovered() {
			bg = p.Input.Alpha(0.5)
		}
		trig.Background(bg)
	}
	if st.open {
		trig.BorderColor(p.Ring).Shadow(0, 0, 0, 3, p.Ring.Alpha(0.5))
	}
	fg := tcDlgFg(p)
	if isPh {
		fg = p.MutedForeground
	}
	trig.Children(func() {
		t := ui.Text(c, cur).FontSize(textSm).LineHeight(lhSm).TextColor(fg).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
		if width < 0 {
			t.Shrink(1).MinWidth(0)
		}
		ui.Icon(c, siTcChevronDown).Size(13, 13).TextColor(p.MutedForeground).Opacity(0.5)
	})
	if trig.Clicked() {
		st.open = !st.open
	}
	picked, ok := "", false
	shown := mpSelectShown(&st.pres, st.open) // mp_settings.go
	if !shown {
		return picked, ok
	}
	open := st.open
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgStep4+sgStep4, 0, 0, 0)
		_, wh := c.Size()
		ab := trig.Bounds()
		maxH := max(120, wh-(ab.Y+ab.H+7.25)-13)
		popShadow(panel.MinWidth(max(ab.W, 104)).MaxHeight(maxH).Padding(sgStep4).Radius(radiusMd).Clip().
			Background(p.Popover).Border(1, p.Border), p)
		if h := panel.Bounds().H; h > 0 {
			st.h = h
		}
		if st.h > 0 && ab.Y+ab.H+7.25+st.h > wh {
			st.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			st.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Scroll(c).Children(func() {
				for i, o := range items {
					if o.header {
						ui.Text(c.Key("h-"+o.label), o.label).FontSize(textXs).FontWeight(600).LineHeight(lhXs).
							TextColor(p.MutedForeground).Padding(sgStep4, sgStep6).Margin(o.mt, 0, 0, 0)
						continue
					}
					checked := o.value == value
					it := ui.ButtonBase(c.Key(o.value)).Height(26).Padding(0, sgMenuCheckX, 0, sgStep6).Radius(radiusSm).AlignItems(ui.Center).Label(o.label)
					if i < len(items)-1 {
						it.Margin(0, 0, sgStep2, 0)
					}
					hi, ch := float32(0.15), float32(0.2)
					if p.Dark {
						hi, ch = 0.25, 0.3
					}
					switch {
					case it.Hovered():
						it.Background(p.Primary.Alpha(hi))
					case checked:
						it.Background(p.Primary.Alpha(ch))
					}
					it.Transition(colorFade(hoverDuration))
					it.Children(func() {
						ui.Text(c, o.label).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.PopoverForeground).MaxLines(1)
						if checked {
							ui.Icon(c, siTcCheck).Size(13, 13).TextColor(p.MutedForeground).Absolute().Right(6.5).Top(6.5)
						}
					})
					if it.Clicked() && open {
						picked, ok = o.value, true
						st.open = false
					}
				}
			})
		})
	})
	if open && !shown {
		st.open = false
	}
	return picked, ok
}

// ---- ColorPicker (react-colorful's HexColorPicker + HexColorInput) ----

type tcPicker struct {
	open    bool
	pres    presence
	hex     string // the value h, s, v were taken from
	h, s, v float64
	input   string
	shownIn string
	ph      float32
}

var tcHexInputRe = lazyre.New(`(?i)^#?([0-9a-f]{3}|[0-9a-f]{6})$`)

func tcHexToHSV(hex string) (h, s, v float64) {
	c := tcHexToRGB(tcExpandHex(hex))
	r, g, b := c.r/255, c.g/255, c.b/255
	mx, mn := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	d := mx - mn
	switch {
	case d == 0:
		h = 0
	case mx == r:
		h = math.Mod((g-b)/d, 6)
	case mx == g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	if mx > 0 {
		s = d / mx
	}
	return h, s, mx
}

func tcHSVToHex(h, s, v float64) string {
	h = math.Mod(h, 360) / 60
	i := math.Floor(h)
	f := h - i
	p, q, t := v*(1-s), v*(1-s*f), v*(1-s*(1-f))
	var r, g, b float64
	switch int(i) % 6 {
	case 0:
		r, g, b = v, t, p
	case 1:
		r, g, b = q, v, p
	case 2:
		r, g, b = p, v, t
	case 3:
		r, g, b = p, q, v
	case 4:
		r, g, b = t, p, v
	default:
		r, g, b = v, p, q
	}
	return tcRGBToHex(tcRGB{r * 255, g * 255, b * 255})
}

func tcExpandHex(s string) string {
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	return "#" + s
}

func clamp01(x float32) float32 { return max(0, min(1, x)) }

type tcPtrKey struct{}

// colorPicker is ColorPicker: the swatch-and-hex trigger (w 0 is
// w-full) opening the saturation / hue picker and a hex input below it.
func (e *tcEditor) colorPicker(c *ui.Context, p *theme.Palette, key, value string, w float32) (string, bool) {
	pk := e.pickers[key]
	if pk == nil {
		pk = &tcPicker{}
		e.pickers[key] = pk
	}
	if !strings.EqualFold(pk.hex, value) {
		h, s, v := tcHexToHSV(value)
		if s == 0 || v == 0 {
			h = pk.h // keep the hue through greys
		}
		if v == 0 {
			s = pk.s
		}
		pk.h, pk.s, pk.v, pk.hex = h, s, v, value
	}
	col := tcC(value)
	fg := tcDlgFg(p)
	trig := ui.ButtonBase(c.Key("pick-"+key)).Height(26).Padding(0, sgStep6).Gap(sgStep6).AlignItems(ui.Center).
		Radius(radiusMd).Border(1, p.Input).Background(p.Background).Label(value)
	if w > 0 {
		trig.Width(w)
	} else {
		trig.FillWidth()
	}
	trig.Children(func() {
		ui.Box(c).Size(16.25, 16.25).Shrink(0).Radius(3.25).Border(1, p.Border).Background(col)
		ui.Text(c, value).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Grow(1).Shrink(1).
			MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
	})
	if trig.Clicked() {
		pk.open = !pk.open
		pk.input = value
	}
	out, changed := "", false
	emit := func(hex string) {
		out, changed = hex, true
		pk.hex = hex
	}
	shown := pk.pres.shown(pk.open)
	if !shown {
		return out, changed
	}
	open := pk.open
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgStep4, 0, 0, 0)
		_, wh := c.Size()
		ab := trig.Bounds()
		popShadow(panel.Padding(sgStep10).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).Gap(sgStep10).Column(), p)
		if h := panel.Bounds().H; h > 0 {
			pk.ph = h
		}
		if pk.ph > 0 && ab.Y+ab.H+4+pk.ph > wh {
			pk.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			pk.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Column(c).Width(200).Children(func() {
				// Saturation / value
				sat := ui.Box(c.Key("sat")).Size(200, 176)
				if sat.Pressed() && open {
					x, y, _ := sat.PointerPosition()
					pk.s, pk.v = float64(clamp01(x/200)), float64(1-clamp01(y/176))
					emit(tcHSVToHex(pk.h, pk.s, pk.v))
				}
				hue := tcHSVToHex(pk.h, 1, 1)
				sat.Children(func() {
					ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(8, 8, 0, 0).Background(tcC(hue)).PassThrough()
					ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(8, 8, 0, 0).PassThrough().
						LinearGradient(ui.LinearGradient{From: ui.RGBA(255, 255, 255, 1), To: ui.RGBA(255, 255, 255, 0), Angle: 90})
					ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(8, 8, 0, 0).PassThrough().
						LinearGradient(ui.LinearGradient{From: ui.RGBA(0, 0, 0, 0), To: ui.RGBA(0, 0, 0, 1), Angle: 180})
					tcPointer(c, float32(pk.s)*200, (1-float32(pk.v))*176, 30.8, 26.4, tcC(tcHSVToHex(pk.h, pk.s, pk.v)))
				})
				// Hue
				hb := ui.Box(c.Key("hue")).Size(200, 24)
				if hb.Pressed() && open {
					x, _, _ := hb.PointerPosition()
					pk.h = float64(clamp01(x/200)) * 360
					if pk.h >= 360 {
						pk.h = 359.999
					}
					emit(tcHSVToHex(pk.h, pk.s, pk.v))
				}
				var stops []ui.GradientStop
				for i, h := range []string{"#ff0000", "#ffff00", "#00ff00", "#00ffff", "#0000ff", "#ff00ff", "#ff0000"} {
					stops = append(stops, ui.GradientStop{Color: tcC(h), At: float32(i) / 6})
				}
				hb.Children(func() {
					ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(0, 0, 8, 8).PassThrough().
						LinearGradient(ui.LinearGradient{Angle: 90, Stops: stops})
					tcPointer(c, float32(pk.h/360)*200, 12, 28, 24, tcC(hue))
				})
			})
			ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(26, 26).Shrink(0).Radius(3.25).Border(1, p.Border).Background(tcC(pk.hex))
				in := ui.TextInputBase(c.Key("hex"), &pk.input).Width(167.5).Height(26).Padding(0, sgStep10).
					Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(fg).
					Radius(radiusMd).Border(1, p.Input).Background(p.Background)
				if in.Focused() {
					in.BorderColor(p.Ring).InsetShadow(0, 0, 0, 2, p.Ring)
					if pk.input != pk.shownIn {
						if tcHexInputRe.MatchString(pk.input) {
							emit("#" + strings.TrimPrefix(pk.input, "#"))
						}
					}
				} else {
					pk.input = pk.hex
				}
				pk.shownIn = pk.input
			})
		})
	})
	if open && !shown {
		pk.open = false
	}
	return out, changed
}

// tcPointer is a react-colorful pointer centered on (x, y): a white ring
// with the color inside and a soft shadow.
func tcPointer(c *ui.Context, x, y, size, fill float32, col ui.Color) {
	ui.Box(c).Absolute().Left(x-size/2).Top(y-size/2).Size(size, size).Radius(size/2).
		Background(ui.RGBA(255, 255, 255, 1)).Shadow(0, 2, 4, 0, ui.RGBA(0, 0, 0, 0.2)).PassThrough().
		Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(fill, fill).Radius(fill / 2).Background(col)
	})
}
