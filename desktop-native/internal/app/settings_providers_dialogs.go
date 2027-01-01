package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provCustomDlg is the "Add custom provider" dialog's form.
type provCustomDlg struct {
	open                     bool
	pres                     presence
	name, baseURL, apiKey    string
	apiFormat, headers, icon string
	maxTokens, async         bool
	busy                     bool
	more                     bool // Advanced is open
}

// provACPDlg is the "Add custom ACP provider" dialog's form.
type provACPDlg struct {
	open            bool
	pres            presence
	name, cmd, args string
	busy            bool
}

type provDlgKey struct{}

// provDialog is ui/dialog.tsx's Dialog: a fixed layer with a bg-black/30
// backdrop-blur-[3px] backdrop and a centered max-w-md rounded-xl
// shadow-2xl panel (max-h-[90vh], scrolling) that fades and scales from
// .95 over 200ms; Escape and a backdrop click close it.
func (a *App) provDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open *bool, maxW float32, title func(), body func(), footer func()) {
	shown := pres.shown(*open)
	if !shown {
		return
	}
	ww, wh := c.Size()
	pw := min(maxW, ww-26)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		v := pres.progress(root, *open, dialogDuration, cssEaseOut)
		if root.OverlayShortcut(0, ui.KeyEscape) {
			*open = false
		}
		root.Children(func() {
			back := ui.Box(c.Key("backdrop")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: the panel fades, not the root
			// The centering layer is positioned too, so it paints above the
			// positioned backdrop; a click on it outside the panel is the
			// backdrop click.
			layer := ui.Column(c.Key("layer")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center)
			bg, border := ui.RGBA(255, 255, 255, 1), ui.Hex("#e5e7eb").Alpha(0.6)
			if p.Dark {
				bg, border = ui.Hex("#262626"), ui.Hex("#404040").Alpha(0.5)
			}
			var panel ui.Element
			layer.Children(func() {
				panel = ui.Column(c.Key("panel")).Width(pw).MaxHeight(wh*0.9).Radius(radiusXl).Background(bg).Border(1, border).
					Shadow(n1DlgShadow(p.Dark)).TransformOrigin(0.5, 0.5).Clip().
					// Radix focuses the content, not its first input: the panel
					// takes the focus the modal moves in, without a ring.
					Focusable().FocusRing(false)
				pres.dialogPanel(panel, *open)
				panel.Children(func() {
					ui.Scroll(c.Key("panel-scroll")).Grow(1).Shrink(1).MinHeight(0).Children(func() {
						ui.Column(c).Children(func() {
							// DialogHeader: px-5 pt-5 pb-3 space-y-1.5.
							ui.Column(c.Key("hdr")).Padding(sgDialogPad, sgDialogPad, sgDialogGap, sgDialogPad).Gap(sgTight).Children(title)
							body()
							// DialogFooter: px-5 pb-5 pt-3, justify-end space-x-2.
							ui.Row(c.Key("ftr")).Padding(sgDialogGap, sgDialogPad, sgDialogPad, sgDialogPad).Gap(sgIconX).Justify(ui.End).AlignItems(ui.Center).Children(footer)
						})
					})
				})
			})
			if layer.Clicked() && *open {
				if _, _, over := panel.PointerPosition(); !over {
					*open = false
				}
			}
		})
	})
}

// provDialogTitle is a dialog's title.
func provDialogTitle(c *ui.Context, p *theme.Palette, s string) {
	sDlgTitle(c, p, s)
}

// provDialogDesc is DialogDescription: text-sm text-gray-500.
func provDialogDesc(c *ui.Context, p *theme.Palette, s string) {
	col := ui.Hex("#6a7282")
	if p.Dark {
		col = ui.Hex("#99a1af")
	}
	ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(col)
}

// provSwitchRow is a flex justify-between row of a text-sm font-medium
// title and its text-xs hint beside a Switch; boxed adds rounded-md
// border border-border/60 p-3. It reports a toggle.
func provSwitchRow(c *ui.Context, p *theme.Palette, title, hint string, on, boxed bool) bool {
	row := ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgStackY)
	if boxed {
		row.Radius(swCardRadius).Border(1, p.Border.Alpha(0.6)).Padding(sgListItemPad)
	}
	toggled := false
	row.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
			if hint != "" {
				ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			}
		})
		toggled = sSwitch(c.Key("sw"), p, title, on)
	})
	return toggled
}

// provAPIFormats is the API format Select's items.
var provAPIFormats = []selOpt{
	{"openai-chat", "Chat Completions (/chat/completions)"},
	{"openai-responses", "Responses (/responses)"},
	{"anthropic", "Anthropic Messages (/v1/messages)"},
}

// provOpenCustomDialog resets nothing: the TSX keeps the last draft
// until a provider is created.
func (a *App) provOpenCustomDialog(st *provState) {
	if st.custom.apiFormat == "" {
		st.custom.apiFormat = "openai-chat"
	}
	st.custom.open = true
}

// provCustomDialog is the dialog for a provider with an address of its own:
// what it is called, where it is and its key; the rest is under Advanced.
func (a *App) provCustomDialog(c *ui.Context, p *theme.Palette, st *provState) {
	d := &st.custom
	if d.apiFormat == "" {
		d.apiFormat = "openai-chat"
	}
	field := func(key, label string, fn func()) {
		ui.Column(c.Key(key)).Children(func() {
			provLabel(c, p, label)
			fn()
		})
	}
	a.provDialog(c, p, "prov-custom-dialog", &d.pres, &d.open, 364, func() {
		provDialogTitle(c, p, provT("settings.providersUi.addCustomProvider"))
	}, func() {
		ui.Column(c.Key("body")).Padding(0, sgDialogPad).Gap(sgStackY).Children(func() {
			field("name", provT("settings.providersUi.providerName"), func() {
				provInput(c.Key("cd-name"), p, &d.name, provT("settings.providersUi.myCustomProviderPlaceholder"))
			})
			field("base", provT("settings.providersUi.baseUrl"), func() {
				provInput(c.Key("cd-base"), p, &d.baseURL, "https://api.example.com/v1")
				if s := provVersionHint(d.baseURL); s != "" {
					sHint(c.Key("version"), p, s, sgTight)
				}
			})
			field("key", provT("settings.providersUi.apiKey"), func() {
				provInput(c.Key("cd-key"), p, &d.apiKey, i18n.T("common.optional", "optional")).Password()
			})
			field("format", provT("settings.providersUi.apiFormat"), func() {
				if v, ok := a.provFitSelect(c, p, "prov-cd-format", d.apiFormat, provAPIFormats); ok {
					d.apiFormat = v
				}
			})
			if sFoldLabel(c.Key("cd-more"), p, i18n.T("settings.advanced.title", "Advanced"), d.more, 0) {
				d.more = !d.more
			}
			if !d.more {
				return
			}
			ui.Row(c.Key("icon")).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgStackY).Children(func() {
				ui.Text(c, provT("settings.providersUi.icon")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
				if v, ok := a.provIconPicker(c, p, st, "custom-dialog", d.icon, false); ok {
					d.icon = v
				}
			})
			if d.apiFormat == "openai-chat" {
				if provSwitchRow(c.Key("maxtok"), p, provT("settings.providersUi.useMaxCompletionTokens"), provT("settings.providersUi.maxCompletionTokensHint"), d.maxTokens, false) {
					d.maxTokens = !d.maxTokens
				}
			}
			if provSwitchRow(c.Key("async"), p, provT("settings.providersUi.asyncImageGeneration"), provT("settings.providersUi.asyncImageGenerationHint"), d.async, false) {
				d.async = !d.async
			}
			field("headers", provT("settings.providersUi.customHeadersJson"), func() {
				provTextarea(c.Key("cd-headers"), p, &d.headers, "{\n  \"User-Agent\": \"claude-code/0.1.0\"\n}", 5, 12, true)
			})
		})
	}, func() {
		if sButton(c.Key("cd-cancel"), p, btnOutline, provT("settings.providersUi.cancel"), false).Clicked() {
			d.open = false
		}
		ok := strings.TrimSpace(d.name) != "" && strings.TrimSpace(d.baseURL) != ""
		if sButton(c.Key("cd-add"), p, btnPrimary, provT("settings.providersUi.addProvider"), !ok || d.busy).Clicked() && ok {
			a.provCreateCustom(st)
		}
	})
}

// provCreateCustom is createCustomProvider.
func (a *App) provCreateCustom(st *provState) {
	d := &st.custom
	if a.client == nil {
		return
	}
	mode := "sync"
	if d.async {
		mode = "async"
	}
	body := map[string]any{
		"name": strings.TrimSpace(d.name), "type": "custom", "apiKey": strings.TrimSpace(d.apiKey), "baseURL": strings.TrimSpace(d.baseURL), "apiFormat": d.apiFormat,
		"useMaxCompletionTokens": d.maxTokens, "imageGenerationMode": mode, "models": []string{}, "enabled": true,
	}
	if strings.TrimSpace(d.headers) != "" {
		body["customHeaders"] = strings.TrimSpace(d.headers)
	} else {
		body["customHeaders"] = nil
	}
	if d.icon != "" {
		body["icon"] = d.icon
	} else {
		body["icon"] = nil
	}
	d.busy = true
	client := a.client
	go func() {
		pr, err := client.ProvCreate(a.ctx, body)
		a.update(func() {
			d.busy = false
			if err != nil {
				a.showError(d6ErrText(err))
				return
			}
			a.gb1Track("provider_custom_added", map[string]any{"provider_name": body["name"]}) // gb1_analytics.go
			*d = provCustomDlg{apiFormat: "openai-chat", pres: d.pres}
			if pr != nil {
				st.active = pr.ID
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provACPDialog is the dialog for an agent started by a command.
func (a *App) provACPDialog(c *ui.Context, p *theme.Palette, st *provState) {
	d := &st.acpDlg
	field := func(key, label, hint string, fn func()) {
		ui.Column(c.Key(key)).Children(func() {
			provLabel(c, p, label)
			fn()
			if hint != "" {
				sHint(c, p, hint, sgTight)
			}
		})
	}
	a.provDialog(c, p, "prov-acp-dialog", &d.pres, &d.open, 364, func() {
		provDialogTitle(c, p, provT("settings.providersUi.addCustomAcpProvider"))
	}, func() {
		ui.Column(c.Key("body")).Padding(0, sgDialogPad).Gap(sgStackY).Children(func() {
			field("name", provT("settings.providersUi.providerName"), "", func() {
				provInput(c.Key("ad-name"), p, &d.name, provT("settings.providersUi.myCustomAcpProviderPlaceholder"))
			})
			field("cmd", provT("settings.providersUi.command"), "", func() {
				provInput(c.Key("ad-cmd"), p, &d.cmd, provT("settings.providersUi.commandPlaceholder"))
			})
			field("args", provT("settings.providersUi.argumentsOptional"), provT("settings.providersUi.argsHint"), func() {
				provInput(c.Key("ad-args"), p, &d.args, provT("settings.providersUi.argsPlaceholder"))
			})
			sHint(c.Key("note"), p, provT("settings.providersUi.acpNote"), 0)
		})
	}, func() {
		if sButton(c.Key("ad-cancel"), p, btnOutline, provT("settings.providersUi.cancel"), false).Clicked() {
			d.open = false
		}
		ok := strings.TrimSpace(d.name) != "" && strings.TrimSpace(d.cmd) != ""
		if sButton(c.Key("ad-add"), p, btnPrimary, provT("settings.providersUi.addProvider"), !ok || d.busy).Clicked() && ok {
			a.provCreateACP(st)
		}
	})
}

// provSplitArgs is acpArgs.split(' ').filter(Boolean).
func provSplitArgs(s string) []string {
	out := []string{}
	for _, f := range strings.Split(s, " ") {
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// provCreateACP is createCustomACPProvider.
func (a *App) provCreateACP(st *provState) {
	d := &st.acpDlg
	if a.client == nil {
		return
	}
	body := map[string]any{
		"name": strings.TrimSpace(d.name), "type": "acp", "apiKey": "acp-provider", "baseURL": "", "models": []string{}, "enabled": true,
		"acpCommand": strings.TrimSpace(d.cmd), "acpArgs": provSplitArgs(d.args),
	}
	d.busy = true
	client := a.client
	go func() {
		pr, err := client.ProvCreate(a.ctx, body)
		a.update(func() {
			d.busy = false
			if err != nil {
				a.showError(d6ErrText(err))
				return
			}
			d.open = false
			d.name, d.cmd, d.args = "", "", ""
			if pr != nil {
				st.active = pr.ID
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provConfirmDelete is the confirm() before deleteProvider.
func (a *App) provConfirmDelete(c *ui.Context, p *theme.Palette, st *provState) {
	if !st.confirmOpen {
		return
	}
	id := st.confirmDelete
	msg := provT("settings.providers.deleteProviderConfirm")
	if ui.AlertDialog(c, &st.confirmOpen, msg, "", provT("settings.providersUi.cancel"), i18n.T("common.delete", "Delete")) == 1 {
		a.provDelete(st, id)
	}
}

// provDelete is deleteProvider.
func (a *App) provDelete(st *provState, id string) {
	if a.client == nil {
		return
	}
	client := a.client
	go func() {
		err := client.ProvDelete(a.ctx, id)
		a.update(func() {
			if err != nil {
				a.showError(d6ErrText(err))
				return
			}
			if st.active == id {
				st.active = "openai"
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}
