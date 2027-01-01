package app

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PromptAppEditor.tsx: create or edit one prompt app.

const qwPaEdW = 624 // max-w-3xl (48rem)

type qwPaEditor struct {
	app *api.QwPaApp // nil while creating

	name, desc, icon, template string
	phs                        []api.QwPaPlaceholder
	enabled, expectsImage      bool
	incognito                  bool
	model                      string
	toolsAuto                  bool
	tools                      []string
	effort                     string
	shortcut                   string
	fontSize                   int // 0: Default

	recording, recSeen bool
	expanded           string
	saving             bool

	emojiOpen bool
	emojiPres presence
	emojiSt   szEmojiState
	modelOpen bool
	modelPres presence
	modelQ    string
	sz        szPaEdExtra // tools/effort actions (sz_pa_actions.go)

	sw settingsWindow // hosts sSelect's popover state

	lastTpl string
	tplGen  int
	drafts  map[string]*string // per placeholder field: options, min, max, default
}

func (a *App) qwPaOpenEditor(app *api.QwPaApp) {
	s := a.qwPa()
	ed := &qwPaEditor{app: app, icon: "📝", enabled: true, toolsAuto: true, effort: "medium", drafts: map[string]*string{}}
	ed.sw.m2SelRadius = radiusMd // m2: SelectTrigger is rounded-md here
	if app != nil {
		ed.name, ed.desc, ed.icon = app.Name, qwPaStr(app.Description), qwPaIcon(app.Icon)
		ed.template = app.PromptTemplate
		ed.phs = append([]api.QwPaPlaceholder(nil), app.Placeholders...)
		ed.enabled, ed.expectsImage, ed.incognito = app.Enabled, app.ExpectsImageResult, app.IsIncognito
		ed.model = qwPaStr(app.Model)
		ed.toolsAuto, ed.tools = qwPaParseTools(app.Tools)
		if e := qwPaStr(app.ReasoningEffort); e != "" {
			ed.effort = e
		}
		ed.shortcut = qwPaStr(app.Shortcut)
		if app.FontSize != nil {
			ed.fontSize = *app.FontSize
		}
	}
	ed.lastTpl = ed.template
	s.ed, s.edOpen = ed, true
	a.cmpLoadModels()
}

// qwPaParseTools reads PromptApp.tools: "__auto__", a list, or unset
// (auto).
func qwPaParseTools(raw json.RawMessage) (bool, []string) {
	if len(raw) == 0 || string(raw) == "null" {
		return true, nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "__auto__", nil
	}
	var ids []string
	if json.Unmarshal(raw, &ids) == nil {
		return false, ids
	}
	return true, nil
}

var qwPaTplRe = lazyre.New(`(?:\{\{|｛｛)\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*(?:\}\}|｝｝)`)

// qwPaTemplateNames is parseTemplatePlaceholders: unique names in order.
func qwPaTemplateNames(t string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range qwPaTplRe.FindAllStringSubmatch(t, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

func qwPaUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func qwPaNewPlaceholder(name string) api.QwPaPlaceholder {
	return api.QwPaPlaceholder{ID: qwPaUUID(), Name: name, Type: "text", Label: name}
}

// qwPaSyncTemplate is the 500ms-debounced effect that adds a placeholder
// for each template name without one.
func (a *App) qwPaSyncTemplate(ed *qwPaEditor) {
	if ed.template == ed.lastTpl {
		return
	}
	ed.lastTpl = ed.template
	ed.tplGen++
	gen := ed.tplGen
	time.AfterFunc(500*time.Millisecond, func() {
		a.update(func() {
			if ed.tplGen != gen {
				return
			}
			have := map[string]bool{}
			for _, p := range ed.phs {
				if p.Name != "" {
					have[p.Name] = true
				}
			}
			for _, n := range qwPaTemplateNames(ed.template) {
				if !have[n] {
					ed.phs = append(ed.phs, qwPaNewPlaceholder(n))
				}
			}
		})
	})
}

func (a *App) qwPaCloseEditor() {
	s := a.qwPa()
	s.edOpen = false
	s.mgrOpen = true // handleEditorClose reopens the manager
	a.qwPaRefresh()
}

func (a *App) qwPaEditorDialog(c *ui.Context, p *theme.Palette, s *qwPaState) {
	ed := s.ed
	if ed == nil {
		return
	}
	T := i18n.T
	a.qwPaSyncTemplate(ed)
	title := T("promptApps.create", "Create Prompt App")
	if ed.app != nil {
		title = T("promptApps.edit", "Edit Prompt App")
	}
	qwPaDialog(c, p, "qw-pa-editor", &s.edPres, s.edOpen, qwPaEdW, 0.9, a.qwPaCloseEditor, func() {
		g3DialogHeader(c, p, title)
		ui.Scroll(c.Key("body")).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(13, sgDialogPad).Gap(19.5).Children(func() {
				a.qwPaEdBasics(c, p, ed)
				a.qwPaEdModel(c, p, ed)
				a.qwPaEdPlaceholders(c, p, ed)
				ui.Column(c.Key("tpl")).Gap(6.5).Children(func() {
					sLabel(c, p, T("promptApps.editor.template", "Prompt Template")+" *").LineHeight(1).Margin(0, 0, 3.25, 0) // label mb 0.75rem
					ta := g5Textarea(c, p, &ed.template, T("promptApps.editor.templatePlaceholder", "Enter your prompt template here. Use {{placeholder_name}} for dynamic values."), 150).Lines(1, 1000)
					// m2: min-h-[150px] is CSS px, field-sizing-content; rounded-md
					// outside .settings-shell.
					ta.Font(theme.FontMono).Radius(radiusMd)
					sDesc(c, p, T("promptApps.editor.templateHint", "Use {{placeholder_name}} syntax to add dynamic placeholders that users can fill in."), 0)
				})
			})
		})
		// DialogFooter className="flex-shrink-0 pt-4".
		ui.Row(c).Padding(13, 16.25, 16.25, 16.25).Justify(ui.End).Gap(6.5).Shrink(0).Children(func() {
			if g5Button(c.Key("cancel"), p, g5Btn{v: g5Outline}, T("common.cancel", "Cancel")).Clicked() {
				a.qwPaCloseEditor()
			}
			valid := strings.TrimSpace(ed.name) != "" && strings.TrimSpace(ed.template) != "" && ed.model != ""
			label := T("common.create", "Create")
			if ed.app != nil {
				label = T("common.update", "Update")
			}
			if ed.saving {
				label = T("common.loading", "Saving...")
			}
			if g5Button(c.Key("save"), p, g5Btn{v: g5Primary, disabled: !valid || ed.saving}, label).Clicked() && valid && !ed.saving {
				a.qwPaSave(ed)
			}
		})
	})
}

// qwPaField is a Label (text-sm, or text-xs when small) over its control,
// space-y-2 (space-y-1 when small). index.css gives a label stacked over
// an input, textarea or select trigger a 0.75rem bottom margin, which wins
// over the stack's gap (callers over other controls set Gap back).
func qwPaField(c *ui.Context, p *theme.Palette, label string, small bool, fn func()) ui.Element {
	gap := float32(9.75)
	return ui.Column(c).Gap(gap).MinWidth(0).Children(func() {
		t := sLabel(c, p, label)
		if small {
			// m2: tailwind-merge drops Label's leading-none for text-xs, so the
			// label is text-xs's own 1rem/0.75rem line.
			t.FontSize(textXs).LineHeight(4.0 / 3)
		} else {
			t.LineHeight(1)
		}
		fn()
	})
}

func (a *App) qwPaEdBasics(c *ui.Context, p *theme.Palette, ed *qwPaEditor) {
	T := i18n.T
	ui.Column(c.Key("basics")).Gap(13).Children(func() {
		ui.Row(c).Gap(13).AlignItems(ui.End).Children(func() {
			ui.Column(c).Gap(6.5).Shrink(0).Children(func() {
				sLabel(c, p, T("promptApps.editor.icon", "Icon")).LineHeight(1)
				trig := ui.ButtonBase(c.Key("emoji")).Size(45.5, swControlH).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
					Label(T("promptApps.editor.icon", "Icon"))
				qwPaOutline(trig, p)
				trig.Children(func() { polTwemoji(c, ed.icon, 19.5) }) // Twemoji (pol_twemoji.go)
				if trig.Clicked() {
					ed.emojiOpen = !ed.emojiOpen
					if ed.emojiOpen {
						ed.emojiSt.reset()
					}
				}
				qwPaEmojiPicker(c, p, trig, ed)
			})
			qwPaField(c, p, T("promptApps.editor.name", "Name")+" *", false, func() {
				g5Input(c.Key("name"), p, &ed.name, T("promptApps.editor.namePlaceholder", "My Prompt App")).FillWidth().Radius(radiusMd)
			}).Grow(1)
		})
		qwPaField(c, p, T("promptApps.editor.description", "Description"), false, func() {
			g5Input(c.Key("desc"), p, &ed.desc, T("promptApps.editor.descriptionPlaceholder", "A brief description of what this app does")).FillWidth().Radius(radiusMd)
		})
		qwPaSwitchRow(c.Key("en"), p, &ed.enabled, T("promptApps.editor.enabled", "Enabled"), "")
		qwPaSwitchRow(c.Key("img"), p, &ed.expectsImage, T("promptApps.editor.expectsImageResult", "Expects Image Result"),
			T("promptApps.editor.expectsImageResultHint", "Auto-retry up to 10 times if result contains no image"))
		qwPaSwitchRow(c.Key("inc"), p, &ed.incognito, T("promptApps.editor.incognito", "Incognito Mode"),
			T("promptApps.editor.incognitoHint", "Disable memory features for threads created by this app"))
		qwPaField(c, p, T("promptApps.editor.shortcut", "Global Shortcut"), false, func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				qwPaShortcutField(c, p, ed)
				if ed.shortcut != "" {
					b := ui.ButtonBase(c.Key("clear")).Height(26).Padding(0, 8.45).Radius(swCardRadius).AlignItems(ui.Center).
						Label(T("settings.keybindings.clear", "Clear shortcut"))
					polDenBtn(b, 26, false) // ui.density, size sm (cz)
					fg := p.MutedForeground
					if b.Hovered() {
						b.Background(rowHover(p))
						fg = p.Foreground
					}
					b.Transition(colorFade(hoverDuration)).Children(func() { ui.Icon(c, qwPaTrash2).Size(14, 14).TextColor(fg) })
					if b.Clicked() {
						ed.shortcut = ""
					}
				}
			})
			sDesc(c, p, T("promptApps.editor.shortcutHint", "Set a global keyboard shortcut to quickly launch this app. Press Backspace to clear."), 0).Margin(-3.25, 0, 0, 0) // space-y-2 under the control
		})
		qwPaField(c, p, T("promptApps.editor.fontSize", "Font size"), false, func() {
			cur := "default"
			if ed.fontSize > 0 {
				cur = strconv.Itoa(ed.fontSize)
			}
			opts := []selOpt{{"default", T("promptApps.editor.fontSizeDefault", "Default")}}
			for _, n := range []int{12, 13, 14, 15, 16, 18, 20} {
				opts = append(opts, selOpt{strconv.Itoa(n), strconv.Itoa(n) + "px"})
			}
			ui.Box(c).Width(104).Children(func() {
				if v, ok := ed.sw.sSelect(c, p, "font", cur, opts); ok {
					ed.fontSize, _ = strconv.Atoi(v)
				}
			})
			sDesc(c, p, T("promptApps.editor.fontSizeHint", "Set a custom font size for this prompt app window."), 0).Margin(-3.25, 0, 0, 0) // space-y-2 under the control
		})
	})
}

// qwPaOutline is Button variant="outline"'s surface.
func qwPaOutline(b ui.Element, p *theme.Palette) {
	h := b.Hovered()
	if p.Dark {
		bg := p.Input.Alpha(0.3)
		if h {
			bg = p.Input.Alpha(0.5)
		}
		b.Background(bg).Border(1, p.Input)
	} else {
		b.Border(1, p.Border)
		if h {
			b.Background(hoverFill(p))
		}
	}
	b.Transition(colorFade(hoverDuration))
}

// qwPaSwitchRow is flex items-center gap-2: a Switch and its Label, with
// a text-xs muted hint under the label when hint is set.
func qwPaSwitchRow(c *ui.Context, p *theme.Palette, on *bool, label, hint string) {
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
		if sSwitch(c, p, label, *on) {
			*on = !*on
		}
		ui.Column(c).Children(func() {
			sLabel(c, p, label).LineHeight(1)
			if hint != "" {
				sDesc(c, p, hint, 0)
			}
		})
	})
}

func qwPaSwitchRowXs(c *ui.Context, p *theme.Palette, on bool, label string) bool {
	toggled := false
	ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
		toggled = sSwitch(c, p, label, on)
		sLabel(c, p, label).FontSize(textXs).LineHeight(4.0 / 3) // m2: as qwPaField
	})
	return toggled
}

// qwPaShortcutField is the w-40 read-only, centered shortcut Input that
// records a binding (at least one modifier) while focused.
func qwPaShortcutField(c *ui.Context, p *theme.Palette, ed *qwPaEditor) {
	T := i18n.T
	shown := ed.shortcut
	fg := p.Foreground
	if ed.recording {
		shown = T("settings.keybindings.pressKeys", "Press keys…")
	} else if shown == "" {
		shown = T("promptApps.editor.shortcutPlaceholder", "Click to set")
		fg = p.MutedForeground.Alpha(0.6)
	}
	// m2: rounded-md, as the editor's other controls.
	f := ui.Box(c.Key("shortcut")).Size(130, swControlH).Padding(0, 9.75).Radius(radiusMd).Clip().
		Justify(ui.Center).AlignItems(ui.Center).Focusable().Label(T("promptApps.editor.shortcut", "Global Shortcut")).Value(shown).
		Cursor(ui.CursorPointer)
	border := p.Input
	if p.Dark {
		f.Background(p.Input.Alpha(0.3))
	}
	if ed.recording {
		border = ui.Hex("#728aaf")
		if p.Dark {
			f.Background(ui.RGBA(55, 69, 99, 0.2)) // dark:bg-blue-900/20
		} else {
			f.Background(ui.Hex("#eff6ff"))
		}
	}
	focused := f.Focused()
	if focused {
		border = p.Ring
		f.InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.5))
	}
	f.Border(1, border).Transition(colorFade(hoverDuration))
	if f.Clicked() && !ed.recording {
		ed.recording, ed.recSeen = true, false
	}
	if ed.recording && ed.recSeen && !focused {
		ed.recording = false // onBlur
	}
	if ed.recording {
		if focused {
			ed.recSeen = true
		}
		f.Focus()
		if f.Shortcut(0, ui.KeyEscape) {
			ed.recording = false
		}
		f.HandleInput(func(ev ui.InputEvent) bool {
			if !ed.recording {
				return false
			}
			if ev.Kind != ui.InputKeyDown {
				return ev.Kind == ui.InputText
			}
			switch ev.Key {
			case ui.KeyUnknown:
				return true
			case ui.KeyEscape:
				ed.recording = false
				return true
			case ui.KeyBackspace, ui.KeyDelete:
				ed.shortcut, ed.recording = "", false
				return true
			}
			if ev.Mods&(ui.Super|ui.Ctrl|ui.Alt|ui.Shift) == 0 {
				return true // global shortcuts need a modifier
			}
			if v := kbSFormat(ev.Mods, ev.Key); v != "" {
				ed.shortcut, ed.recording = v, false
			}
			return true
		})
	}
	f.Children(func() {
		ui.Text(c, shown).FontSize(textSm).LineHeight(lhSm).TextColor(fg).NoWrap()
	})
}

// ---- model, tools, reasoning ----

func (a *App) qwPaEdModel(c *ui.Context, p *theme.Palette, ed *qwPaEditor) {
	T := i18n.T
	m := a.cmpModel(ed.model)
	supportsTools := ed.model != "" && m != nil && (m.Capabilities.FunctionCalling || m.Capabilities.FunctionCallingViaXML)
	supportsReasoning := ed.model != "" && a.cmpSupportsReasoning(m)
	qwPaField(c.Key("model"), p, T("promptApps.editor.model", "Model")+" *", false, func() { // over a row: space-y-2
		ui.Row(c).Gap(9.75).AlignItems(ui.Center).Children(func() {
			a.qwPaModelCombo(c, p, ed)
			if supportsTools {
				a.szPaTools(c, p, ed)
			}
			if supportsReasoning {
				a.szPaEffort(c, p, ed)
			}
		})
	}).Gap(6.5)
}

// qwPaModelCombo is SafePromptInputModelCombobox showLabel: the picked
// model's name and a chevron, opening a searchable list grouped by
// provider.
func (a *App) qwPaModelCombo(c *ui.Context, p *theme.Palette, ed *qwPaEditor) {
	T := i18n.T
	label := T("promptApps.editor.selectModel", "Select a model")
	fg := p.MutedForeground
	if m := a.cmpModel(ed.model); m != nil {
		label, fg = cmpModelLabel(m), p.Foreground
	} else if ed.model != "" {
		label, fg = ed.model, p.Foreground
	}
	// The trigger is cmpModelChip's look: provider logo, label, chevron.
	ptype, picon := "", ""
	if m := a.cmpModel(ed.model); m != nil {
		ptype, picon = m.ProviderType, cmpIcon(m)
	}
	trig := ui.ButtonBase(c.Key("model-trig")).Height(29.3).Radius(radiusMd).PaddingStart(9.7).PaddingEnd(9.8).AlignItems(ui.Center).
		Label(label).MaxWidth(320)
	if trig.Hovered() || ed.modelOpen {
		trig.Background(rowHover(p))
		if fg != p.MutedForeground {
			fg = p.Foreground
		}
	} else if fg != p.MutedForeground {
		fg = p.Foreground.Alpha(0.8)
	}
	trig.Transition(colorFade(hoverDuration))
	trig.Children(func() {
		if ptype == "" {
			provLogo(c, p, "custom", "", iconSize, cmpChipLogoColor(p, "custom", ""))
		} else {
			provLogo(c, p, ptype, picon, iconSize, cmpChipLogoColor(p, ptype, picon))
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).MarginStart(5).MaxLines(1).Ellipsis("…").Shrink(1)
		ui.Icon(c, luChevronDown).Size(iconSize, iconSize).TextColor(p.Foreground).Opacity(0.4).MarginStart(4.9).Shrink(0)
	})
	if trig.Clicked() {
		ed.modelOpen = !ed.modelOpen
		ed.modelQ = ""
	}
	qwPaPopover(c, p, trig, &ed.modelOpen, &ed.modelPres, 288, func(panel ui.Element) {
		panel.Padding(0)
		panel.Children(func() {
			ui.Row(c).Padding(0, 9.75).Height(32.5).Gap(6.5).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, qwPaSearch).Size(13, 13).TextColor(p.MutedForeground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("q"), &ed.modelQ).Grow(1).Placeholder(T("chat.searchModels", "Search models…")).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm)
				in.Focus()
			})
			q := strings.ToLower(strings.TrimSpace(ed.modelQ))
			ui.Scroll(c.Key("list")).MaxHeight(300).Padding(3.25).Children(func() {
				lastProv := ""
				any := false
				for i := range a.cmp.models {
					m := &a.cmp.models[i]
					name := cmpModelLabel(m)
					prov := cmpProviderName(m)
					if !modelMatch(q, name, m.ID, prov) {
						continue
					}
					any = true
					if prov != lastProv {
						lastProv = prov
						ui.Text(c.Key("h-"+m.Key()), prov).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).Padding(4.875, 6.5)
					}
					key := m.Key()
					it := ui.ButtonBase(c.Key(key)).Height(26).Padding(0, 6.5).Radius(radiusSm).Gap(6.5).AlignItems(ui.Center).Label(name)
					if it.Hovered() {
						it.Background(p.Muted)
					}
					it.Children(func() {
						ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Grow(1).TextAlign(ui.Start)
						if key == ed.model {
							ui.Icon(c, qwPaCheck).Size(13, 13).TextColor(p.Foreground)
						}
					})
					if it.Clicked() {
						ed.model, ed.modelOpen = key, false
					}
				}
				if !any {
					ui.Text(c, T("chat.noModelsFound", "No models found")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Padding(19.5, 0).AlignSelf(ui.Center)
				}
			})
		})
	})
}

// qwPaPopover is PopoverContent: bg-popover, border, rounded-md,
// shadow-md, p-4, fading and zooming in under its trigger.
func qwPaPopover(c *ui.Context, p *theme.Palette, trig ui.Element, open *bool, pres *presence, w float32, fn func(panel ui.Element)) {
	shown := pres.shown(*open)
	if !shown {
		return
	}
	isOpen := *open
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		popShadow(panel.Margin(5, 0, 0, 0).Width(w).Padding(13).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border).
			TextColor(p.PopoverForeground), p)
		pres.radix(panel, isOpen, 0, -slide, 0.5, 0)
		fn(panel)
	})
	if isOpen && !shown {
		*open = false
	}
}

// ---- placeholders ----

var qwPaTypes = []string{"text", "textarea", "select", "number", "checkbox", "date", "image", "file"}

func qwPaTypeLabel(t string) string {
	r := []rune(t)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return i18n.T("promptApps.placeholder."+t, string(r))
}

func (a *App) qwPaEdPlaceholders(c *ui.Context, p *theme.Palette, ed *qwPaEditor) {
	T := i18n.T
	ui.Column(c.Key("phs")).Gap(9.75).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			sLabel(c, p, T("promptApps.editor.placeholders", "Placeholders")).LineHeight(1)
			b := g5Button(c.Key("add"), p, g5Btn{v: g5Outline, sm: true, icon: qwPaPlus, iconSize: 14}, T("promptApps.editor.addPlaceholder", "Add"))
			b.Gap(3.25)
			if b.Clicked() {
				ph := qwPaNewPlaceholder("")
				ed.phs = append(ed.phs, ph)
				ed.expanded = ph.ID
			}
		})
		if len(ed.phs) == 0 {
			ui.Box(c).Padding(13, 0).Radius(radiusMd).Border(1, p.Border).BorderStyle(ui.BorderDashed).Justify(ui.Center).Children(func() {
				ui.Text(c, T("promptApps.editor.noPlaceholders", "No placeholders configured. Add one to make your prompt dynamic.")).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
			})
			return
		}
		ui.Column(c).Gap(6.5).Children(func() {
			for i := 0; i < len(ed.phs); i++ {
				if a.qwPaPlaceholderEditor(c.Key(ed.phs[i].ID), p, ed, i) {
					id := ed.phs[i].ID
					ed.phs = append(ed.phs[:i:i], ed.phs[i+1:]...)
					if ed.expanded == id {
						ed.expanded = ""
					}
					i--
				}
			}
		})
	})
}

func (ed *qwPaEditor) draft(id, field, init string) *string {
	k := id + "/" + field
	d := ed.drafts[k]
	if d == nil {
		d = &init
		ed.drafts[k] = d
	}
	return d
}

func qwPaNumStr(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}

func qwPaAnyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		if x == 0 {
			return "" // String(0 || '')
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "true"
		}
		return ""
	}
	return fmt.Sprint(v)
}

// qwPaPlaceholderEditor is PlaceholderEditor. It reports Remove.
func (a *App) qwPaPlaceholderEditor(c *ui.Context, p *theme.Palette, ed *qwPaEditor, i int) bool {
	T := i18n.T
	ph := &ed.phs[i]
	removed := false
	expanded := ed.expanded == ph.ID
	ui.Column(c).Radius(radiusMd).Border(1, p.Border).Clip().Children(func() {
		head := ui.ButtonBase(c.Key("head")).Padding(6.5).Gap(6.5).AlignItems(ui.Center).Label(ph.Name)
		bg := p.Muted.Alpha(0.5)
		if head.Hovered() {
			bg = p.Muted.Alpha(0.7)
		}
		head.Background(bg).Transition(colorFade(hoverDuration))
		head.Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(6.5).AlignItems(ui.Center).Children(func() {
				n := ph.Name
				if n == "" {
					n = "(unnamed)"
				}
				ui.Text(c, n).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
				ui.Text(c, ph.Type).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Padding(1.625, 4.875).Radius(radiusSm).Background(p.Muted).Shrink(0)
				if ph.Required {
					ui.Text(c, "*").FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
				}
			})
			ins := ui.ButtonBase(c.Key("ins")).Height(26).Padding(0, 10.075).Radius(swCardRadius).AlignItems(ui.Center).Label("Insert").Disabled(ph.Name == "")
			if ph.Name == "" {
				// disabled:opacity-50 comes from Disabled
			} else if ins.Hovered() {
				ins.Background(rowHover(p))
			}
			ins.Children(func() { ui.Text(c, "Insert").FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground) })
			if ins.Clicked() && ph.Name != "" {
				ed.template += "{{" + ph.Name + "}}"
			}
			if qwPaGhost(c.Key("rm"), p, qwPaTrash2, 14, 22.75, T("common.delete", "Delete"), p.Destructive, false).Height(26).Clicked() {
				removed = true
			}
			chev := qwPaChevronDown
			if expanded {
				chev = qwPaChevronUp
			}
			ui.Icon(c, chev).Size(16, 16).TextColor(p.Foreground).Shrink(0)
		})
		if head.Clicked() && !removed {
			if expanded {
				ed.expanded = ""
			} else {
				ed.expanded = ph.ID
			}
		}
		if !expanded || removed {
			return
		}
		ui.Column(c.Key("body")).Padding(9.75).Gap(9.75).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			grid := func(l, r func()) {
				ui.Row(c).Gap(9.75).AlignItems(ui.Start).Children(func() {
					ui.Column(c.Key("l")).Grow(1).Basis(0).MinWidth(0).Children(l)
					ui.Column(c.Key("r")).Grow(1).Basis(0).MinWidth(0).Children(r)
				})
			}
			// m2: h-8 under the density CSS is 29.25 tall, rounded-md.
			small := func(e ui.Element) ui.Element { return e.Height(swControlH).Radius(radiusMd).FillWidth() }
			grid(func() {
				qwPaField(c, p, T("promptApps.placeholder.name", "Variable Name"), true, func() {
					in := small(g5Input(c.Key("name"), p, &ph.Name, "variable_name")).Font(theme.FontMono)
					_ = in
					ph.Name = strings.Map(func(r rune) rune {
						if unicode.IsSpace(r) {
							return '_'
						}
						return r
					}, ph.Name)
				})
			}, func() {
				qwPaField(c, p, T("promptApps.placeholder.type", "Type"), true, func() {
					opts := make([]selOpt, len(qwPaTypes))
					for j, t := range qwPaTypes {
						opts[j] = selOpt{t, qwPaTypeLabel(t)}
					}
					// SelectTrigger is w-fit: a row keeps it its own width.
					ui.Row(c).Children(func() {
						if v, ok := ed.sw.sSelect(c, p, "type-"+ph.ID, ph.Type, opts); ok {
							ph.Type = v
						}
					})
				})
			})
			grid(func() {
				qwPaField(c, p, T("promptApps.placeholder.label", "Display Label"), true, func() {
					small(g5Input(c.Key("label"), p, &ph.Label, T("promptApps.enterTopic", "Enter topic...")))
				})
			}, func() {
				qwPaField(c, p, T("promptApps.placeholder.placeholderText", "Placeholder Text"), true, func() {
					small(g5Input(c.Key("ph"), p, &ph.Placeholder, T("promptApps.typeHere", "Type here...")))
				})
			})
			if qwPaSwitchRowXs(c.Key("req"), p, ph.Required, T("promptApps.placeholder.required", "Required")) {
				ph.Required = !ph.Required
			}
			switch ph.Type {
			case "select":
				d := ed.draft(ph.ID, "options", strings.Join(ph.Options, "\n"))
				qwPaField(c.Key("opts"), p, T("promptApps.placeholder.options", "Options (one per line)"), true, func() {
					ta := g5Textarea(c, p, d, "Option 1\nOption 2\nOption 3", 80).Lines(1, 1000).Radius(radiusMd) // m2: min-h-[80px], field-sizing-content
					lines := strings.Split(strings.ReplaceAll(*d, "\r\n", "\n"), "\n")
					if ta.Focused() {
						ph.Options = lines
					} else {
						// onBlur: trimmed, empty lines dropped.
						var clean []string
						for _, l := range lines {
							if l = strings.TrimSpace(l); l != "" {
								clean = append(clean, l)
							}
						}
						ph.Options = clean
						if j := strings.Join(clean, "\n"); j != *d {
							*d = j
						}
					}
				})
			case "number":
				grid(func() {
					d := ed.draft(ph.ID, "min", qwPaNumStr(ph.Min))
					qwPaField(c, p, T("promptApps.placeholder.min", "Min"), true, func() {
						small(g5Input(c.Key("min"), p, d, ""))
					})
					ph.Min = qwPaParseNum(*d)
				}, func() {
					d := ed.draft(ph.ID, "max", qwPaNumStr(ph.Max))
					qwPaField(c, p, T("promptApps.placeholder.max", "Max"), true, func() {
						small(g5Input(c.Key("max"), p, d, ""))
					})
					ph.Max = qwPaParseNum(*d)
				})
			case "file", "image":
				grid(func() {
					ex := "*/*"
					if ph.Type == "image" {
						ex = "image/*"
					}
					qwPaField(c, p, T("promptApps.placeholder.accept", "Accept (MIME types)"), true, func() {
						small(g5Input(c.Key("accept"), p, &ph.Accept, ex))
					})
				}, func() {
					if ph.Type == "file" {
						ui.Box(c).Padding(16.25, 0, 0, 0).Children(func() {
							if qwPaSwitchRowXs(c.Key("multi"), p, ph.Multiple, T("promptApps.placeholder.multiple", "Allow Multiple")) {
								ph.Multiple = !ph.Multiple
							}
						})
					}
				})
			}
			switch ph.Type {
			case "text", "textarea", "number":
				d := ed.draft(ph.ID, "default", qwPaAnyStr(ph.DefaultValue))
				qwPaField(c.Key("def"), p, T("promptApps.placeholder.defaultValue", "Default Value"), true, func() {
					if ph.Type == "textarea" {
						g5Textarea(c, p, d, "", 60).Lines(1, 1000).Radius(radiusMd) // m2: min-h-[60px], field-sizing-content
					} else {
						small(g5Input(c, p, d, ""))
					}
				})
				if ph.Type == "number" {
					if f, err := strconv.ParseFloat(strings.TrimSpace(*d), 64); err == nil {
						ph.DefaultValue = f
					} else if *d == "" {
						if ph.DefaultValue != nil {
							ph.DefaultValue = float64(0) // Number('')
						}
					}
				} else if *d != "" || ph.DefaultValue != nil {
					ph.DefaultValue = *d
				}
			case "checkbox":
				on := ph.DefaultValue == true
				if qwPaSwitchRowXs(c.Key("defc"), p, on, T("promptApps.placeholder.defaultChecked", "Default Checked")) {
					ph.DefaultValue = !on
				}
			}
		})
	})
	return removed
}

func qwPaParseNum(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	return &f
}

// ---- save ----

func (a *App) qwPaSave(ed *qwPaEditor) {
	cl := a.client
	if cl == nil {
		return
	}
	m := a.cmpModel(ed.model)
	tools := ed.model != "" && m != nil && (m.Capabilities.FunctionCalling || m.Capabilities.FunctionCallingViaXML)
	reasoning := ed.model != "" && a.cmpSupportsReasoning(m)
	editing := ed.app != nil
	body := map[string]any{
		"name":               strings.TrimSpace(ed.name),
		"promptTemplate":     strings.TrimSpace(ed.template),
		"placeholders":       ed.phs,
		"enabled":            ed.enabled,
		"expectsImageResult": ed.expectsImage,
		"isIncognito":        ed.incognito,
	}
	if ed.phs == nil {
		body["placeholders"] = []api.QwPaPlaceholder{}
	}
	set := func(k string, v any, empty bool) {
		switch {
		case !empty:
			body[k] = v
		case editing:
			body[k] = nil // update: null clears it
		}
		// create: undefined (left out)
	}
	set("description", strings.TrimSpace(ed.desc), strings.TrimSpace(ed.desc) == "")
	set("icon", ed.icon, ed.icon == "")
	set("model", ed.model, ed.model == "")
	var tv any = "__auto__"
	if !ed.toolsAuto {
		tv = append([]string{}, ed.tools...)
	}
	set("tools", tv, !tools)
	set("reasoningEffort", ed.effort, !reasoning)
	set("shortcut", ed.shortcut, ed.shortcut == "")
	set("fontSize", ed.fontSize, ed.fontSize == 0)
	ed.saving = true
	id := ""
	if editing {
		id = ed.app.ID
	}
	go func() {
		var err error
		var saved *api.QwPaApp
		if editing {
			saved, err = cl.QwPaUpdate(a.ctx, id, body)
		} else {
			saved, err = cl.QwPaCreate(a.ctx, body)
		}
		a.update(func() {
			ed.saving = false
			if err != nil {
				a.showError(err.Error())
				return
			}
			if !editing && saved != nil {
				a.gb1Track("prompt_app_created", map[string]any{"promptAppId": saved.ID, "promptAppName": saved.Name}) // gb1_analytics.go
			}
			c2PaMarkSaved(saved) // c2_pa.go: the editor's save registers the shortcut
			a.qwPaCloseEditor()
		})
	}()
}

// ---- emoji ----

// qwPaEmojiPicker is the Popover holding EmojiPicker (350×400, native
// emoji, search, no skin tones).
func qwPaEmojiPicker(c *ui.Context, p *theme.Palette, trig ui.Element, ed *qwPaEditor) {
	szPaEmojiPopover(c, trig, ed) // the emoji-picker-react clone (sz_pa.go)
}
