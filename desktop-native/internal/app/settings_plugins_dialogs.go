package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Plugins page's Install Plugin and Configuration dialogs (the custom
// Dialog: white panel, gray text) and the Uninstall AlertDialog.

// plDlgColors are a dialog's text, title and description colours.
func plDlgColors(p *theme.Palette) (fg, title, desc ui.Color) {
	return p.Foreground, p.Foreground, p.MutedForeground
}

// plDlgHeader is the dialogs' title.
func plDlgHeader(c *ui.Context, p *theme.Palette, title string) {
	ui.Box(c).Padding(sgStep16, sgStep16, sgStep10, sgStep16).Shrink(0).Children(func() {
		sDlgTitle(c, p, title)
	})
}

// plDlgInput is the dialogs' Input: rounded-md, the given height.
func plDlgInput(c *ui.Context, p *theme.Palette, v *string, placeholder string, h float32) ui.Element {
	fg, _, _ := plDlgColors(p)
	return g4Input(c, p, v, placeholder).Height(h).Radius(6.125).TextColor(fg)
}

// plErrBox is what went wrong, in a dialog.
func plErrBox(c *ui.Context, p *theme.Palette, msg string) ui.Element {
	return g4Sm(c, msg, p.Destructive)
}

func (a *App) plDialogs(c *ui.Context, p *theme.Palette, st *plState) {
	T := g4T
	fg, _, _ := plDlgColors(p)

	st.inst.w = 480
	a.g4Modal(c, p, "pl-install", &st.inst, false, func(panel ui.Element) {
		plDlgHeader(c, p, T("settings.plugins.installPlugin", "Install plugin"))
		ui.Row(c).Padding(sgStep6, sgStep16, 0, sgStep16).Children(func() {
			if v, ok := sSegmented(c, p, "pl-src", st.instSrc, []selOpt{{"url", "URL"}, {"npm", "NPM"},
				{"local", T("settings.plugins.local", "Local")}}); ok {
				st.instSrc = v
			}
		})
		ui.Column(c).Padding(sgStep16, sgStep16, sgStep6, sgStep16).Children(func() {
			var label, ph, hint string
			switch st.instSrc {
			case "npm":
				label, ph, hint = T("settings.plugins.npmPackage", "NPM package name"), "@alma/plugin-example", ""
			case "local":
				label, ph, hint = T("settings.plugins.localPath", "Local folder"), "/path/to/plugin",
					T("settings.plugins.localPathHint", "The folder with the plugin’s manifest.json")
			default:
				label, ph, hint = T("settings.plugins.gitUrl", "Git repository URL"), "https://github.com/user/alma-plugin", ""
			}
			g4Text(c, label, textSm, 16.25, 500, fg).Margin(0, 0, sgStep10, 0)
			ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Margin(0, 0, sgStep6, 0).Children(func() {
				in := plDlgInput(c.Key("pl-in-"+st.instSrc), p, &st.instInput, ph, 32.5).Grow(1).Shrink(1).MinWidth(0)
				if in.Submitted() && strings.TrimSpace(st.instInput) != "" {
					a.plInstall(st)
				}
				if st.instSrc == "local" {
					if g4Btn(c.Key("pl-choose"), p, g4B{v: g4Outline, h: 32.5, px: 8.45, icon: siPLFolderOpen, gap: 11.375,
						label: T("settings.plugins.chooseFolder", "Choose…")}).Clicked() {
						a.plPickFolder(st)
					}
				}
			})
			if hint != "" {
				g4Xs(c, hint, p.MutedForeground)
			}
			if st.instErr != "" {
				plErrBox(c, p, st.instErr).Margin(sgStep12, 0, 0, 0)
			}
		})
		g4DlgFooter(c, func() {
			if g4Btn(c.Key("pl-in-cancel"), p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: st.instBusy}).Clicked() {
				st.inst.open = false
			}
			var ic *ui.SVG
			lbl := T("settings.plugins.install", "Install")
			if st.instBusy {
				ic, lbl = siLoaderCircle, T("settings.plugins.installing", "Installing…")
			}
			if g4Btn(c.Key("pl-in-ok"), p, g4B{v: g4Primary, px: 8.45, icon: ic, gap: 13, spin: st.instBusy, label: lbl,
				disabled: st.instBusy || strings.TrimSpace(st.instInput) == ""}).Clicked() && st.inst.open {
				a.plInstall(st)
			}
		})
	})

	a.g4Modal(c, p, "pl-uninstall", &st.del, true, func(panel ui.Element) {
		g4AlertHeader(c, p, T("settings.plugins.uninstallConfirmTitle", "Uninstall plugin"), func() {
			g4Sm(c, T("settings.plugins.uninstallConfirmDesc", `Are you sure you want to uninstall "{{name}}"? This action cannot be undone.`,
				"name", st.delP.Name), p.MutedForeground)
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("pl-del-cancel"), p, g4B{v: g4Outline, px: 13, label: T("common.cancel", "Cancel"), disabled: st.deleting}).Clicked() {
				st.del.open = false
			}
			var ic *ui.SVG
			if st.deleting {
				ic = siLoaderCircle
			}
			if g4Btn(c.Key("pl-del-ok"), p, g4B{v: g4Danger, px: 9.75, icon: ic, spin: st.deleting, gap: 13,
				label: T("common.uninstall", "Uninstall"), disabled: st.deleting}).Clicked() && st.del.open {
				a.plDelete(st)
			}
		})
	})

	st.cfg.w, st.cfg.maxH = 500, 0.8
	a.g4Modal(c, p, "pl-config", &st.cfg, false, func(panel ui.Element) {
		pl := st.cfgP
		var schema *api.PLConfigSchema
		if pl.Manifest.Contributes != nil {
			schema = pl.Manifest.Contributes.Configuration
		}
		title := pl.Name
		if schema != nil && schema.Title != "" {
			title = schema.Title
		}
		plDlgHeader(c, p, title)
		ui.Scroll(c.Key("pl-cfg-body")).Margin(0, sgStep12).Padding(0, sgStep6, 0, 0).Grow(1).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Padding(sgStep4, sgStep6, sgStep6, sgStep6).Gap(sgStep4).Children(func() {
				if schema == nil {
					return
				}
				for _, prop := range schema.Properties {
					a.plConfigRow(c.Key("cfg-"+prop.Key), p, st, prop)
				}
			})
		})
		if st.cfgErr != "" {
			ui.Box(c).Padding(0, sgStep16).Shrink(0).Children(func() { plErrBox(c, p, st.cfgErr) })
		}
		g4DlgFooter(c, func() {
			if g4Btn(c.Key("pl-cfg-cancel"), p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: st.cfgSaving}).Clicked() {
				st.cfg.open = false
			}
			o := g4B{v: g4Primary, label: T("common.save", "Save"), disabled: st.cfgSaving}
			if st.cfgSaving {
				o.icon, o.spin, o.gap, o.label = siLoaderCircle, true, 13, T("common.saving", "Saving...")
			}
			if g4Btn(c.Key("pl-cfg-save"), p, o).Clicked() && st.cfg.open {
				a.plSaveConfig(st)
			}
		})
	})
}

// plPickFolder is window.selectDirectory: the native folder picker. It
// blocks, so it runs off the UI goroutine.
func (a *App) plPickFolder(st *plState) {
	if !mygo.App.IsReady() {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Directory: true, CreateDirectories: true})
		if err != nil || len(paths) == 0 || paths[0] == "" {
			return
		}
		a.update(func() { st.instInput = paths[0] })
	}()
}

func plNum(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func plFmtNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// plConfigRow is one property of the Configuration dialog (py-3).
func (a *App) plConfigRow(c *ui.Context, p *theme.Palette, st *plState, prop api.PLConfigProp) {
	fg, _, _ := plDlgColors(p)
	key := prop.Key
	cur, ok := st.cfgVals[key]
	if !ok || cur == nil {
		cur = prop.Default
	}
	label := plConfigLabel(key)
	ui.Column(c).Padding(sgStep10, 0).Children(func() {
		if prop.Type == "boolean" {
			on, _ := cur.(bool)
			ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgStep12).Children(func() {
				ui.Column(c).Gap(sgStep2).Shrink(1).MinWidth(0).Children(func() {
					g4Text(c, label, textSm, 16.25, 500, fg)
					if prop.Description != "" {
						g4Xs(c, prop.Description, p.MutedForeground)
					}
				})
				if sSwitch(c.Key("sw"), p, label, on) {
					st.cfgVals[key] = !on
				}
			})
			return
		}
		g4Text(c, label, textSm, 16.25, 500, fg)
		if prop.Description != "" {
			g4Xs(c, prop.Description, p.MutedForeground).Margin(sgStep6, 0, 0, 0)
			ui.Box(c).Height(6.5)
		} else {
			ui.Box(c).Height(9.75)
		}
		switch {
		case prop.Type == "string" && len(prop.Enum) > 0:
			s, _ := cur.(string)
			opts := make([]selOpt, len(prop.Enum))
			for i, o := range prop.Enum {
				opts[i] = selOpt{o, plCap(o)}
			}
			if v, changed := a.sw.sSelect(c, p, "pl-cfg-"+key, s, opts); changed {
				st.cfgVals[key] = v
			}
		case prop.Type == "string":
			s, _ := cur.(string)
			v := s
			g4Area(c.Key("ta"), p, &v, g4T("settings.plugins.enterValue", "Enter a value")).MinHeight(80).Radius(6.125).TextColor(fg)
			if v != s {
				st.cfgVals[key] = v
			}
		case prop.Type == "number":
			a.plNumberField(c, p, st, prop, cur)
		}
	})
}

// plNumberField is NumberField (integer=false): the text is a draft; a
// complete in-range number applies live, and on blur or Enter the draft
// is clamped, or reverted when empty.
func (a *App) plNumberField(c *ui.Context, p *theme.Palette, st *plState, prop api.PLConfigProp, cur any) {
	key := prop.Key
	shown := ""
	val, hasVal := plNum(cur)
	if hasVal {
		shown = plFmtNum(val)
	}
	wasFocused := st.cfgFocus[key]
	draft, ok := st.cfgText[key]
	if !wasFocused || !ok {
		draft = shown
	}
	parse := func(t string) (float64, bool) {
		t = strings.TrimSpace(t)
		if t == "" {
			return 0, false
		}
		n, err := strconv.ParseFloat(t, 64)
		return n, err == nil
	}
	inRange := func(n float64) bool {
		return (prop.Minimum == nil || n >= *prop.Minimum) && (prop.Maximum == nil || n <= *prop.Maximum)
	}
	clamp := func(n float64) float64 {
		if prop.Maximum != nil && n > *prop.Maximum {
			n = *prop.Maximum
		}
		if prop.Minimum != nil && n < *prop.Minimum {
			n = *prop.Minimum
		}
		return n
	}
	before := draft
	in := plDlgInput(c.Key("num"), p, &draft, "", swControlH)
	focused := in.Focused()
	if draft != before {
		if n, ok := parse(draft); ok && inRange(n) && (!hasVal || n != val) {
			st.cfgVals[key] = n
			val, hasVal = n, true
		}
	}
	if n, ok := x2PlNumStep(in, prop, func(s string) { st.cfgText[key] = s }); ok && (!hasVal || n != val) { // x2_numstep.go: ArrowUp/Down
		st.cfgVals[key] = n
		val, hasVal = n, true
	}
	if (wasFocused && !focused) || in.Submitted() {
		if n, ok := parse(draft); !ok {
			draft = shown
		} else {
			next := clamp(n)
			draft = plFmtNum(next)
			if !hasVal || next != val {
				st.cfgVals[key] = next
			}
		}
	}
	st.cfgText[key] = draft
	st.cfgFocus[key] = focused
}
