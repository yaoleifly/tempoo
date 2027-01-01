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

const (
	tcEditorW, tcEditorH float32 = 860, 600
	tcFieldW             float32 = 200 // a name, a font, a list of themes
	tcColorW             float32 = 112 // a color's swatch and its hex
)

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
	opened      map[string]bool // the groups of colors that are open
	sig         tcEditSig
	sigSet      bool

	cloneSel selectState
	pickers  map[string]*tcPicker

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
		opened: map[string]bool{}, pickers: map[string]*tcPicker{}}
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
		e.opened = map[string]bool{}
	}
}

func (e *tcEditor) innerOpen() bool {
	if e.cloneSel.open || e.chromeSel.open || e.cornerSel.open {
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
// tcEditorDialog makes or edits a theme: its settings on the left, the
// theme as it stands on the right, which stays put while they scroll. The
// dialog keeps its height, so it does not jump from one view to the next.
func (a *App) tcEditorDialog(c *ui.Context, p *theme.Palette, st *tcPageState) {
	e := &st.ed
	if e.pickers == nil {
		e.pickers, e.opened = map[string]*tcPicker{}, map[string]bool{}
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
		w, h := min(tcEditorW, ww-2*sgCardPadX), min(tcEditorH, wh*0.9)
		bg, edge := ui.Hex("#ffffff"), ui.RGBA(229, 231, 235, 0.6) // g4Modal's
		if p.Dark {
			bg, edge = ui.Hex("#262626"), ui.Hex("#404040").Alpha(0.5)
		}
		panel := ui.Column(c.Key("tc-editor-panel")).Absolute().Left((ww-w)/2).Top((wh-h)/2).Size(w, h).
			Radius(swCardRadius).Border(1, edge).Background(bg).Clip().
			Shadow(n1DlgShadow(p.Dark)).TransformOrigin(0.5, 0.5)
		st.edPres.dialogPanel(panel, st.edOpen)
		panel.Children(func() {
			title := T("settings.themeEditor.createTitle", "Create theme")
			if e.editing != nil {
				title = T("settings.themeEditor.editTitle", "Edit theme")
			}
			g4DlgHeader(c, p, title, "")
			ui.Row(c).Grow(1).Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				ui.Scroll(c.Key("tc-editor-body")).Grow(1).Shrink(1).Width(0).Children(func() {
					ui.Column(c).Padding(sgStep6, sgStep16).Gap(sgCardGap).Children(func() {
						a.tcEditorLeft(c, p, e)
					})
				})
				ui.Column(c).Width(260+sgStep16).Shrink(0).Padding(sgStep6, sgStep16, sgStep6, 0).Clip().Children(func() {
					name := strings.TrimSpace(e.displayName)
					if name == "" {
						name = T("settings.themeEditor.preview", "Preview")
					}
					tcThemePreview(c, name, e.typ, e.base30, e.base16)
				})
			})
			g4DlgFooter(c, func() {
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
			}).Shrink(0)
		})
	})
}

func (a *App) tcEditorLeft(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	sGroup(c, p, "", func() {
		sRow(c, p, T("settings.themeEditor.displayName", "Name"), "", func() {
			g3Input(c.Key("tc-ed-name"), p, &e.displayName, T("settings.themeEditor.namePlaceholder", "My theme")).Width(tcFieldW)
		})
		sRow(c, p, T("settings.themeEditor.type", "Appearance"), "", func() {
			if v, ok := sSegmented(c, p, "tc-ed-type", e.typ, []selOpt{
				{"light", T("settings.themeEditor.light", "Light")},
				{"dark", T("settings.themeEditor.dark", "Dark")},
			}, siTcSun, siTcMoon); ok {
				e.typ = v
			}
		})
	})
	ui.Column(c).Gap(sgCardListGap).Children(func() {
		ui.Row(c).Children(func() {
			if v, ok := sSegmented(c, p, "tc-ed-view", e.view(), []selOpt{
				{"simple", T("settings.themeEditor.simpleMode", "Simple")},
				{"base30", T("settings.themeEditor.uiColors", "Interface")},
				{"base16", T("settings.themeEditor.syntaxColors", "Syntax")},
				{"import", T("settings.themeEditor.import", "Import / export")},
			}); ok {
				e.showView(v)
			}
		})
		switch e.view() {
		case "simple":
			a.tcSimpleMode(c.Key("tc-simple"), p, e)
		case "import":
			a.tcImportView(c.Key("tc-import"), p, e)
		default:
			a.tcColorsView(c.Key("tc-colors-"+e.tab), p, e)
		}
	})
	a.tcStyleSection(c.Key("tc-style"), p, e)
}

// tcStyleSection is the theme's style beyond its colors: the retro window
// chrome, square corners, the font and a background picture. Folded until
// opened.
func (a *App) tcStyleSection(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	sgMark(sgProbeSection, ui.Column(c).Gap(sgTitleGap)).Children(func() {
		if sFoldLabel(c.Key("toggle"), p, T("settings.themeEditor.style", "Style"), e.styleOpen, sgRule+sgCardPadX) {
			e.styleOpen = !e.styleOpen
		}
		if !e.styleOpen {
			return
		}
		sGroup(c, p, "", func() {
			sRow(c, p, T("settings.themeEditor.windowStyle", "Window"), "", func() {
				if v, ok := tcSelect(c.Key("tc-chrome"), p, &e.chromeSel, e.style.chrome+"·", "", tcFieldW, []tcSelItem{
					{value: "·", label: T("settings.themeEditor.windowModern", "Modern")},
					{value: "win98·", label: "Windows 98"},
					{value: "winxp·", label: "Windows XP"},
					{value: "longhorn·", label: "Longhorn"},
					{value: "longhorn-dark·", label: "Longhorn Dark"},
					{value: "qq2006·", label: "QQ 2006"},
				}); ok {
					e.style.chrome = strings.TrimSuffix(v, "·")
				}
			})
			sRow(c, p, T("settings.themeEditor.corners", "Corners"), "", func() {
				cur := "rounded"
				if e.style.square || e.style.chrome != "" {
					cur = "square"
				}
				if v, ok := tcSelect(c.Key("tc-corners"), p, &e.cornerSel, cur, "", tcFieldW, []tcSelItem{
					{value: "rounded", label: T("settings.themeEditor.cornersRounded", "Rounded")},
					{value: "square", label: T("settings.themeEditor.cornersSquare", "Square")},
				}); ok {
					e.style.square = v == "square"
				}
			})
			sRow(c, p, T("settings.themeEditor.font", "Font"), "", func() {
				g3Input(c.Key("tc-font"), p, &e.style.font, T("settings.themeEditor.fontSystem", "System")).Width(tcFieldW)
			})
			a.tcBgRow(c, p, e) // tc_bg.go
		})
	})
}

// tcBgRow is the Style's background image: Choose…, then the picture's
// thumbnail with Change and Remove.
func (a *App) tcBgRow(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	sRow(c, p, T("settings.themeEditor.background", "Background"), "", func() {
		ui.Row(c).AlignItems(ui.Center).Gap(sgInlineX).Children(func() {
			label := T("settings.themeEditor.backgroundChoose", "Choose image…")
			if e.style.bg != "" {
				if bm := tcBgBitmap(e.style.bg, func() { a.update(func() {}) }); bm != nil {
					ui.Image(c.Key("thumb"), bm).Fit(ui.Cover).Size(swControlH*1.6, swControlH).Radius(sgTagRadius).Border(1, p.Border)
				}
				label = T("settings.themeEditor.backgroundChange", "Change…")
				if sItemDel(c.Key("remove"), p, siTcTrash2, T("settings.themeEditor.backgroundRemove", "Remove"), 1) {
					e.style.bg = ""
				}
			}
			if sButton(c.Key("choose"), p, btnOutlineSm, label, false).Clicked() {
				a.tcBgPick(e)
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
				a.showError(d6ErrText(err))
				return
			}
			e.style.bg = dst
		})
	}()
}

// tcSimpleMode is the four colors that make a whole theme, and presets of
// them to start from.
func (a *App) tcSimpleMode(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	ui.Column(c).Children(func() {
		sGroup(c, p, "", func() {
			sAreaRow(c, p, T("settings.themeEditor.presets", "Presets"), "", func() {
				ui.Row(c).Wrap().Gap(sgChipGap).Children(func() {
					for _, pr := range tcPresets {
						cols := pr.dark
						if e.typ == "light" {
							cols = pr.light
						}
						if tcPresetChip(c.Key("preset-"+pr.key), p, pr.name, cols, e.simple == cols) {
							e.simple = cols
							if e.displayName == "" {
								e.displayName = pr.name
							}
						}
					}
				})
			})
			for _, f := range []struct {
				key, label string
				val        *string
			}{
				{"background", T("settings.themeEditor.backgroundColor", "Background"), &e.simple.background},
				{"foreground", T("settings.themeEditor.foregroundColor", "Text"), &e.simple.foreground},
				{"accent", T("settings.themeEditor.accentColor", "Accent"), &e.simple.accent},
				{"secondary", T("settings.themeEditor.secondaryColor", "Secondary"), &e.simple.secondary},
			} {
				sRow(c, p, f.label, "", func() {
					if v, ok := e.colorPicker(c, p, "simple-"+f.key, *f.val, tcColorW); ok {
						*f.val = v
					}
				})
			}
		})
	})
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

// tcColorGroup is a group of colors as a row: its name and its first
// colors, and every color under it once opened.
func (a *App) tcColorGroup(c *ui.Context, p *theme.Palette, e *tcEditor, g tcColorGroup, vals map[string]string) {
	title, open := i18n.T("settings.themeEditor.groups."+g.id, g.title), e.opened[g.id]
	val := func(k string) string {
		if v := vals[k]; v != "" {
			return v
		}
		if g.optional {
			return e.optionalDefault(k)
		}
		return "#000000"
	}
	sgRowRule(c, p)
	ui.Column(c.Key("group-" + g.id)).Children(func() {
		h := ui.ButtonBase(c.Key("head")).MinHeight(sgRowH).Padding(sgRowPadY, sgCardPadX).Gap(sgInlineX).
			AlignItems(ui.Center).Radius(sgRadius).Label(title)
		fg, deg := p.MutedForeground, float32(-90)
		if h.Hovered() || open {
			fg = p.Foreground
		}
		if open {
			deg = 0
		}
		deg = h.AnimateWith(tcGroupChevKey{}, deg, hoverDuration, a2PulseEase)
		fg = fadeColor(h, fgKey{}, fg, hoverDuration)
		h.Children(func() {
			sLabel(c, p, title)
			ui.Icon(c, siChevronDown).Size(12, 12).Shrink(0).TextColor(fg).Opacity(0.7).Rotate(deg)
			ui.Box(c).Grow(1)
			ui.Row(c).Gap(sgStep4).AlignItems(ui.Center).Shrink(0).Children(func() {
				for _, k := range g.keys[:min(6, len(g.keys))] {
					tcSwatch(c, p, val(k))
				}
			})
		})
		if h.Clicked() {
			e.opened[g.id] = !open
		}
		if !open {
			return
		}
		ui.Column(c).Padding(0, sgCardPadX, sgCardPadY, sgCardPadX).Gap(sgStep4).Children(func() {
			for _, k := range g.keys {
				ui.Row(c.Key(k)).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
					ui.Text(c, k).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Grow(1)
					// A set optional color can go back to following the theme.
					if g.optional && vals[k] != "" && sResetButton(c.Key("clear"), p).Clicked() {
						delete(vals, k)
					}
					if v, ok := e.colorPicker(c, p, e.tab+"-"+k, val(k), tcColorW); ok {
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
				msg := d6ErrText(err)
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

// ---- select ----

type tcGroupChevKey struct{}

type tcSelItem struct {
	value, label string
	header       bool
	mt           float32
}

// tcSelect is a Select whose list can have headings: mgPick over a list as
// wide as itself. width 0 fits the label, below 0 fills the line.
func tcSelect(c *ui.Context, p *theme.Palette, st *selectState, value, placeholder string, width float32, items []tcSelItem) (string, bool) {
	cur, isPh := placeholder, true
	for _, o := range items {
		if !o.header && o.value == value && value != "" {
			cur, isPh = o.label, false
		}
	}
	trig := mgPick(c, p, "trigger", pickOpt{label: cur, open: st.open, empty: isPh})
	if width > 0 {
		trig.Width(width)
	} else if width < 0 {
		trig.FillWidth() // the board form's place
	}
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
		panel.Margin(sgMenuOffset, 0, 0, 0)
		_, wh := c.Size()
		ab := trig.Bounds()
		maxH := max(120, min(300, wh-(ab.Y+ab.H+sgMenuOffset)-sgStep12))
		popShadow(panel.MinWidth(max(ab.W, 104)).MaxHeight(maxH).Padding(sgStep4).Radius(radiusMd).Clip().
			Background(p.Popover).Border(1, p.Border), p)
		if h := panel.Bounds().H; h > 0 {
			st.h = h
		}
		if st.h > 0 && ab.Y+ab.H+sgMenuOffset+st.h > wh {
			st.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			st.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Scroll(c).Children(func() {
				for i, o := range items {
					if o.header {
						ui.Text(c.Key("h-"+o.label), o.label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
							TextColor(p.MutedForeground).Padding(sgStep4, sgStep6).Margin(o.mt, 0, 0, 0)
						continue
					}
					it := ui.ButtonBase(c.Key(o.value)).Height(26).Padding(0, sgMenuCheckX, 0, sgIconX).Radius(radiusSm).AlignItems(ui.Center).Label(o.label)
					if i < len(items)-1 {
						it.Margin(0, 0, sgStep2, 0)
					}
					if it.Hovered() { // the chosen one says so by its check alone
						it.Background(rowMenuHover(p))
					}
					it.Transition(colorFade(hoverDuration))
					it.Children(func() {
						ui.Text(c, o.label).Grow(1).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.PopoverForeground).MaxLines(1)
						if o.value == value {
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
	fg := p.Foreground
	trig := mgPick(c, p, "pick-"+key, pickOpt{label: strings.ToLower(value), font: theme.FontMono, open: pk.open, lead: func(ui.Color) {
		tcSwatch(c, p, value)
	}})
	if w > 0 {
		trig.Width(w)
	} else {
		trig.FillWidth()
	}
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

// view is the part of the theme being edited: "simple", four colors that
// make all the others, or one of Advanced's tabs.
func (e *tcEditor) view() string {
	if e.mode == "simple" {
		return "simple"
	}
	return e.tab
}

func (e *tcEditor) showView(v string) {
	if v == "simple" {
		e.setMode(v)
		return
	}
	e.setMode("advanced")
	e.tab = v
}

// tcPresetChip is one preset: its three colors and its name, a hairline
// around the one in use.
func tcPresetChip(c *ui.Context, p *theme.Palette, name string, cols tcSimple, on bool) bool {
	b := ui.ButtonBase(c).Height(sgChipH).Padding(0, sgStep8).Radius(mgBadgeRadius).AlignItems(ui.Center).Gap(sgStep6).Label(name)
	fg, bg, line := p.MutedForeground, p.Muted, ui.Transparent
	if b.Hovered() {
		fg, bg = p.Foreground, pillHover(p)
	}
	if on {
		fg, line = p.Foreground, p.Foreground.Alpha(0.35)
	}
	b.Background(bg).Border(1, line).Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Row(c).Gap(sgStep2).Children(func() {
			for _, h := range []string{cols.background, cols.accent, cols.secondary} {
				ui.Box(c).Size(sgDot, sgDot).Radius(sgDot/2).Border(sgHalf, p.Foreground.Alpha(0.2)).Background(tcC(h))
			}
		})
		ui.Text(c, name).FontSize(12).LineHeight(1.35).TextColor(fg)
	})
	return b.Clicked()
}

// tcColorsView lists every color of the interface or of the syntax, group
// by group, under the theme they were copied from.
func (a *App) tcColorsView(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	items := []tcSelItem{{header: true, label: T("settings.themeEditor.lightThemes", "Light themes")}}
	for _, t := range tcThemesOf("light") {
		items = append(items, tcSelItem{value: t.name, label: t.displayName})
	}
	items = append(items, tcSelItem{header: true, mt: sgStep4, label: T("settings.themeEditor.darkThemes", "Dark themes")})
	for _, t := range tcThemesOf("dark") {
		items = append(items, tcSelItem{value: t.name, label: t.displayName})
	}
	groups, vals := tcBase30Groups, e.base30
	if e.tab == "base16" {
		groups, vals = tcBase16Groups, e.base16
	}
	ui.Column(c).Children(func() {
		sGroup(c, p, "", func() {
			sRow(c, p, T("settings.themeEditor.cloneFrom", "Start from"), "", func() {
				if v, ok := tcSelect(c.Key("tc-ed-clone"), p, &e.cloneSel, e.clone, T("settings.themeEditor.selectTheme", "Choose a theme"), tcFieldW, items); ok {
					if src := tcThemes[v]; src != nil {
						e.clone = v
						e.base30, e.base16 = tcCopyMap(src.Base30), tcCopyMap(src.Base16)
						e.typ = src.Type
						e.basedOn = v
					}
				}
			})
			for _, g := range groups {
				a.tcColorGroup(c, p, e, g, vals)
			}
		})
	})
}

// tcImportView takes an NvChad theme in, and copies this one out.
func (a *App) tcImportView(c *ui.Context, p *theme.Palette, e *tcEditor) {
	T := i18n.T
	ui.Column(c).Children(func() {
		sGroup(c, p, "", func() {
			sAreaRow(c, p, T("settings.themeEditor.importLua", "NvChad Lua"), "", func() {
				ui.Column(c).Gap(sgInlineX).AlignItems(ui.Stretch).Children(func() {
					// x2_textarea.go: the resizer
					g3Field(x2TaArea(c.Key("tc-import-text"), p, &e.importText, 104), p, T("settings.themeEditor.importPlaceholder", "Paste a theme here…")).
						Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).Padding(sgStep6, sgStep10)
					ui.Row(c).Justify(ui.End).Children(func() {
						if sButton(c.Key("tc-import-btn"), p, btnOutlineSm, T("settings.themeEditor.importButton", "Import"), strings.TrimSpace(e.importText) == "").Clicked() {
							if b30, b16, typ, ok := tcParseLua(e.importText); ok {
								e.base30, e.base16, e.typ = b30, b16, typ
								e.importText = ""
							} else {
								a.showError(T("settings.themeEditor.importFailed", "This is not an NvChad theme."))
							}
						}
					})
				})
			})
			sRow(c, p, T("settings.themeEditor.exportJSON", "Theme as JSON"), "", func() {
				icon, label := siTcCopy, T("settings.themeEditor.copyJSON", "Copy")
				if a.ux21Copied(c, "tc-export") {
					icon, label = artGICheck, T("common.copied", "Copied")
				}
				if sButtonIcon(c.Key("tc-export-btn"), p, btnOutlineSm, icon, false, label, false).Clicked() {
					a.ux21Copy(c, "tc-export", e.exportJSON())
				}
			})
		})
	})
}

// tcSwatch is a small sample of a color.
func tcSwatch(c *ui.Context, p *theme.Palette, hex string) ui.Element {
	return ui.Box(c).Size(sgStep12, sgStep12).Shrink(0).Radius(sgTagRadius).Border(1, p.Border).Background(tcC(hex))
}
