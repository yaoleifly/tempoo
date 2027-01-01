package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The MCP page's dialogs: MCPInstallDialog, MCPAddServerDialog,
// MCPServerEditDialog (the custom Dialog with a muted header band and
// footer), the delete AlertDialog and MCPResourceViewer.

// sDlgTitle is the title of every settings dialog.
func sDlgTitle(c *ui.Context, p *theme.Palette, title string) ui.Element {
	return g4Text(c, title, swTitleSize, swTitleLH, 600, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
}

// mcDlgHead is the dialogs' header: the title, what is worth saying about
// it, and an action at the end.
func mcDlgHead(c *ui.Context, p *theme.Palette, title string, badge, act, body func()) {
	ui.Column(c).Padding(sgStep16, sgStep16, sgStep10, sgStep16).Gap(sgStep4).Shrink(0).Children(func() {
		ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).MinHeight(sgActH).Children(func() {
			sDlgTitle(c, p, title)
			if badge != nil {
				badge()
			}
			if act != nil {
				ui.Box(c).Grow(1)
				act()
			}
		})
		if body != nil {
			body()
		}
	})
}

// mcDlgBody is what scrolls between the title and the buttons.
func mcDlgBody(c *ui.Context, key string, fn func()) {
	ui.Scroll(c.Key(key)).Grow(1).Shrink(1).MinHeight(0).Children(func() {
		ui.Column(c).Padding(sgStep6, sgStep16).Gap(sgStackY).Children(fn)
	})
}

func mcDlgFoot(c *ui.Context, p *theme.Palette, fn func()) {
	g4DlgFooter(c, fn).Shrink(0)
}

// mcBusyIcon is the spinner a dialog's button shows while it works.
func mcBusyIcon(on bool) *ui.SVG {
	if on {
		return siLoaderCircle
	}
	return nil
}

// mcErrRow is what went wrong, in a dialog.
func mcErrRow(c *ui.Context, p *theme.Palette, msg string) {
	g4Sm(c, msg, p.Destructive)
}

// mcField is a label over its control, with what it means under it where
// the label can't say so.
func mcField(c *ui.Context, p *theme.Palette, label, hint string, ctl func()) {
	ui.Column(c).Children(func() {
		provLabel(c, p, label)
		ctl()
		if hint != "" {
			sHint(c.Key("hint"), p, hint, sgTight)
		}
	})
}

func mcMonoInput(c *ui.Context, p *theme.Palette, v *string, ph string) ui.Element {
	return plDlgInput(c, p, v, ph, swControlH).Font(theme.FontMono)
}

func mcMonoArea(c *ui.Context, p *theme.Palette, v *string, ph string) ui.Element {
	fg, _, _ := plDlgColors(p)
	return g4Area(c, p, v, ph).MinHeight(72).Radius(6.125).TextColor(fg).Font(theme.FontMono).PlaceholderColor(p.MutedForeground)
}

func (a *App) mcDialogs(c *ui.Context, p *theme.Palette, st *mcState) {
	T := g4T
	fg, _, _ := plDlgColors(p)

	// ---- Install ----
	st.inst.maxH = 0.85
	a.g4Modal(c, p, "mc-install", &st.inst, false, func(panel ui.Element) {
		s := st.instS
		m := st.mcMethod()
		var verified func()
		if s.Verified {
			verified = func() { mcBadge(c, p, mcSecondary(T("settings.mcp.verified", "Verified"), nil)) }
		}
		mcDlgHead(c, p, s.Name, verified, func() {
			if s.URL != "" && sLink(c.Key("mc-inst-docs"), p, T("settings.mcp.viewDocs", "Documentation")).Clicked() {
				openExternalWeb(s.URL)
			}
		}, func() {
			if s.Description != "" {
				g4Sm(c, s.Description, p.MutedForeground).MaxLines(2).Ellipsis("…")
			}
		})
		var req, opt []api.MCParam
		if m != nil {
			for _, x := range m.Parameters {
				if x.Required {
					req = append(req, x)
				} else {
					opt = append(opt, x)
				}
			}
		}
		filled := true
		for _, x := range req {
			if strings.TrimSpace(st.instParams[mcParamKey(x)]) == "" {
				filled = false
			}
		}
		valid := m != nil && m.Config != nil && (m.Config.IsStdio() || m.Config.IsRemote())
		params := func(list []api.MCParam) {
			for _, x := range list {
				k := mcParamKey(x)
				ui.Column(c.Key("mc-p-" + k)).Children(func() {
					mcField(c, p, x.Name, x.Description, func() {
						ph := x.Placeholder
						if ph == "" {
							ph = x.Default
						}
						v := st.instParams[k]
						plDlgInput(c.Key("in"), p, &v, ph, swControlH)
						st.instParams[k] = v
					})
				})
			}
		}
		mcDlgBody(c, "mc-inst-body", func() {
			if len(s.Installations) > 1 && m != nil {
				ui.Column(c.Key("method")).Children(func() {
					mcField(c, p, T("settings.mcp.installationMethod", "Install with"), m.Description, func() {
						var opts []selOpt
						for _, im := range s.Installations {
							opts = append(opts, selOpt{im.Name, im.Name})
						}
						if v, ok := a.provFitSelect(c, p, "mc-inst-method", m.Name, opts); ok {
							for i, im := range s.Installations {
								if im.Name == v {
									st.instMethod = i
									st.instParams = map[string]string{}
								}
							}
						}
					})
				})
			}
			if m != nil && len(m.Prerequisites) > 0 {
				ui.Row(c.Key("needs")).Wrap().Gap(sgStep4).AlignItems(ui.Center).Children(func() {
					provLabel(c, p, T("settings.mcp.prerequisites", "Needs")).Margin(0, sgStep4, 0, 0)
					for _, pr := range m.Prerequisites {
						mcBadge(c, p, mcB{label: pr, mono: true})
					}
				})
			}
			params(req)
			// What the server runs without is folded away.
			if len(opt) > 0 {
				if sFoldLabel(c.Key("mc-inst-more"), p, T("settings.advanced.title", "Advanced"), st.instMore, 0) {
					st.instMore = !st.instMore
				}
				if st.instMore {
					params(opt)
				}
			}
			if st.instErr != "" {
				mcErrRow(c.Key("err"), p, st.instErr)
			}
		})
		mcDlgFoot(c, p, func() {
			if g4Btn(c.Key("mc-inst-cancel"), p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: st.instBusy}).Clicked() {
				st.inst.open = false
			}
			if sButtonIcon(c.Key("mc-inst-ok"), p, btnPrimary, mcBusyIcon(st.instBusy), st.instBusy, T("settings.mcp.install", "Install"),
				st.instBusy || !valid || !filled).Clicked() && st.inst.open {
				a.mcInstall(st)
			}
		})
	})

	// ---- Add / Edit ----
	form := func(edit bool) {
		f := &st.form
		mcDlgBody(c, "mc-form-body", func() { a.mcFormFields(c, p, f, edit) })
		mcDlgFoot(c, p, func() {
			d := &st.add
			if edit {
				d = &st.edit
			}
			if g4Btn(c.Key("mc-f-cancel"), p, g4B{v: g4Outline, label: T("common.cancel", "Cancel"), disabled: f.saving}).Clicked() {
				d.open = false
			}
			lbl := T("common.add", "Add")
			if edit {
				lbl = T("common.save", "Save")
			}
			if sButtonIcon(c.Key("mc-f-ok"), p, btnPrimary, mcBusyIcon(f.saving), f.saving, lbl, f.saving || !f.mcValid()).Clicked() && d.open {
				a.mcSave(st, edit)
			}
		})
	}
	st.add.maxH = 0.85
	a.g4Modal(c, p, "mc-add", &st.add, false, func(panel ui.Element) {
		mcDlgHead(c, p, T("settings.mcp.addServer", "Add server"), nil, func() {
			if sActText(c.Key("mc-clip"), p, btnGhost, siMCClipboardPaste, T("settings.mcp.fromClipboard", "Paste a config"), false) {
				st.mcFromClipboard(c.ReadClipboard())
			}
		}, func() {
			if st.clipErr != "" {
				g4Xs(c, st.clipErr, p.Destructive)
			}
		})
		form(false)
	})
	st.edit.maxH = 0.85
	a.g4Modal(c, p, "mc-edit", &st.edit, false, func(panel ui.Element) {
		mcDlgHead(c, p, T("settings.mcp.editServer", "Edit server"), nil, nil, nil)
		form(true)
	})

	// ---- Delete ----
	a.g4Modal(c, p, "mc-delete", &st.del, true, func(panel ui.Element) {
		g4AlertHeader(c, p, T("settings.mcp.deleteConfirmTitle", "Delete server?"), func() {
			g4Sm(c, T("settings.mcp.deleteConfirmDesc", `Are you sure you want to delete "{{name}}"? This action cannot be undone.`,
				"name", st.delS.Name), p.MutedForeground)
		})
		g4AlertFooter(c, func() {
			if g4Btn(c.Key("mc-del-cancel"), p, g4B{v: g4Outline, px: 13, label: T("common.cancel", "Cancel"), disabled: st.deleting}).Clicked() {
				st.del.open = false
			}
			ic := siMCTrash2
			if st.deleting {
				ic = siLoaderCircle
			}
			if g4Btn(c.Key("mc-del-ok"), p, g4B{v: g4Danger, px: 9.75, icon: ic, spin: st.deleting, gap: 13,
				label: T("common.delete", "Delete"), disabled: st.deleting}).Clicked() && st.del.open {
				a.mcDelete(st)
			}
		})
	})

	// ---- Resource viewer ----
	st.res.w, st.res.maxH = 728, 0.8
	a.g4Modal(c, p, "mc-res", &st.res, false, func(panel ui.Element) {
		mcDlgHead(c, p, T("settings.mcp.resources", "Resources"), nil, nil, nil)
		ui.Row(c).Padding(0, sgStep16, sgStep16, sgStep16).Height(500).Gap(sgStep12).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Width((728-32.5-13)/3).FillHeight().Shrink(0).MinHeight(0).BorderWidth(0, 1, 0, 0).BorderColor(p.Border).Padding(0, sgStep12, 0, 0).Children(func() {
				ui.Scroll(c.Key("mc-res-list")).Grow(1).FillWidth().MinHeight(0).Children(func() {
					if !st.resLoaded {
						a2Spinner(c, p, 20, 26)
						return
					}
					if len(st.resources) == 0 {
						ui.Column(c).AlignItems(ui.Center).Padding(sgStep24, 0).Children(func() {
							ui.Icon(c, siMCFile).Size(32, 32).TextColor(p.MutedForeground).Opacity(0.5).Margin(0, 0, sgStep6, 0)
							g4Sm(c, T("settings.mcp.noResources", "No resources available"), p.MutedForeground)
						})
						return
					}
					groups := map[string][]api.MCResource{}
					var names []string
					for _, r := range st.resources {
						if _, ok := groups[r.ServerName]; !ok {
							names = append(names, r.ServerName)
						}
						groups[r.ServerName] = append(groups[r.ServerName], r)
					}
					ui.Column(c).Gap(sgStep12).Children(func() {
						for _, n := range names {
							ui.Column(c.Key("mc-rg-" + n)).Children(func() {
								g4Text(c, n, textSm, 16.25, 500, p.MutedForeground).Margin(0, 0, sgStep6, 0)
								ui.Column(c).Gap(sgStep4).Children(func() {
									for _, r := range groups[n] {
										r := r
										b := ui.ButtonBase(c.Key("mc-r-"+r.ID)).Padding(sgStep4, sgStep6).Radius(3.25).Label(r.Name)
										if st.resSel == r.ID || b.Hovered() {
											b.Background(p.Muted)
										}
										b.Transition(colorFade(hoverDuration))
										b.Children(func() {
											ui.Column(c).FillWidth().AlignItems(ui.Start).Children(func() {
												ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).MinWidth(0).Children(func() {
													ui.Icon(c, siMCFileText).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
													g4Sm(c, r.Name, fg).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
												})
												if r.MimeType != "" {
													b := ui.Row(c).Margin(sgStep4, 0, 0, 0).Padding(sgStep2, sgStep8).Radius(999).Border(1, p.Border)
													b.Children(func() { g4Text(c, r.MimeType, 10, 13, 600, p.Foreground).MaxLines(1) })
												}
											})
										})
										if b.Clicked() {
											a.mcSelectResource(st, r)
										}
									}
								})
							})
						}
					})
				})
			})
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().MinHeight(0).Children(func() {
				a.mcResourceContent(c, p, st)
			})
		})
	})
}

func (a *App) mcResourceContent(c *ui.Context, p *theme.Palette, st *mcState) {
	T := g4T
	fg, _, _ := plDlgColors(p)
	var r *api.MCResource
	for i := range st.resources {
		if st.resources[i].ID == st.resSel {
			r = &st.resources[i]
		}
	}
	center := func(fn func()) {
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(fn)
	}
	switch {
	case r == nil:
		center(func() {
			ui.Icon(c, siMCEye).Size(32, 32).TextColor(p.MutedForeground).Opacity(0.5).Margin(0, 0, sgStep6, 0)
			g4Sm(c, T("settings.mcp.selectResource", "Select a resource to view"), p.MutedForeground)
		})
		return
	case st.resLoading:
		center(func() {
			ic := ui.Icon(c, siLoaderCircle).Size(19.5, 19.5).TextColor(p.MutedForeground)
			g4Spin(ic, ic)
		})
		return
	case st.resErr != "":
		center(func() { g4Sm(c, st.resErr, p.Destructive) })
		return
	case st.resContent == nil:
		return
	}
	ct := st.resContent
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Padding(0, 0, sgStep6, 0).Margin(0, 0, sgStep6, 0).
		BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Shrink(0).Children(func() {
		ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
			g4Text(c, r.Name, 13, 19.5, 500, fg)
			if r.Description != "" {
				g4Xs(c, r.Description, p.MutedForeground)
			}
		})
		if ct.Text != nil {
			copied := time.Since(st.resCopied) < 2*time.Second
			ic, lbl := siMCCopy, T("common.copy", "Copy")
			if copied {
				ic, lbl = siMCCheck, T("common.copied", "Copied")
				c.After(2*time.Second - time.Since(st.resCopied))
			}
			if g4Btn(c.Key("mc-res-copy"), p, g4B{v: g4Ghost, sm: true, icon: ic, iconSize: 14, gap: 3.25, label: lbl}).Clicked() {
				c.WriteClipboard(*ct.Text)
				st.resCopied = time.Now()
			}
		}
	})
	ui.Scroll(c.Key("mc-res-body")).Grow(1).MinHeight(0).Children(func() {
		if ct.Text != nil {
			ui.Box(c).Padding(sgStep10).Radius(3.25).Background(p.Muted).Children(func() {
				ui.Text(c, *ct.Text).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
			})
			return
		}
		ui.Column(c).AlignItems(ui.Center).Padding(sgStep24, 0).Children(func() {
			ui.Icon(c, siMCFile).Size(32, 32).TextColor(p.MutedForeground).Opacity(0.5).Margin(0, 0, sgStep6, 0)
			g4Sm(c, T("settings.mcp.binaryContent", "Binary content cannot be displayed"), p.MutedForeground)
			mt := ct.MimeType
			if mt == "" {
				mt = "Unknown type"
			}
			g4Xs(c, mt+" - "+strconv.Itoa(len(ct.Blob))+" bytes (base64)", p.MutedForeground).Margin(sgStep4, 0, 0, 0)
		})
	})
}

// mcFormFields is a server the user describes by hand: its name and how it
// is reached. What few servers need is under Advanced.
func (a *App) mcFormFields(c *ui.Context, p *theme.Palette, f *mcForm, edit bool) {
	T := g4T
	field := func(key, label, hint string, ctl func()) {
		ui.Column(c.Key(key)).Children(func() { mcField(c, p, label, hint, ctl) })
	}
	field("name", T("settings.mcp.serverName", "Name"), "", func() {
		plDlgInput(c.Key("mc-f-name"), p, &f.name, T("settings.mcp.serverNamePlaceholder", "My MCP server"), swControlH)
	})
	if !edit {
		ui.Row(c.Key("type")).Children(func() {
			kind := "stdio"
			if f.remote {
				kind = "remote"
			}
			if v, ok := sSegmented(c, p, "mc-f-kind", kind, []selOpt{
				{"stdio", T("settings.mcp.kindLocal", "This computer")},
				{"remote", T("settings.mcp.kindRemote", "Remote")},
			}); ok {
				f.remote = v == "remote"
			}
		})
	}
	if f.remote {
		field("url", "URL", "", func() { mcMonoInput(c.Key("mc-f-url"), p, &f.url, "https://api.example.com/mcp/") })
		field("headers", T("settings.mcp.headers", "Headers"), "", func() {
			mcMonoArea(c.Key("mc-f-hdr"), p, &f.headers, "Authorization: Bearer your-token\nContent-Type: application/json")
		})
		if !edit {
			// window.mcpOAuth runs through the server (br_oa_mcp.go); the
			// Authorize row follows the switch.
			if provSwitchRow(c.Key("oauth"), p, T("settings.mcp.oauth.requiresOAuth", "Sign in with OAuth"), "", f.oauth, false) {
				f.oauth = !f.oauth
			}
			a.brOaMCPAddRow(c, p, f)
		}
	} else {
		field("cmd", T("settings.mcp.command", "Command"), "", func() {
			mcMonoInput(c.Key("mc-f-cmd"), p, &f.command, "npx -y @modelcontextprotocol/server-…")
		})
		field("args", T("settings.mcp.arguments", "Arguments"), "", func() {
			mcMonoInput(c.Key("mc-f-args"), p, &f.args, T("settings.mcp.argumentsPlaceholder", "arg1 arg2 arg3"))
		})
		field("env", T("settings.mcp.envVars", "Environment variables"), "", func() {
			mcMonoArea(c.Key("mc-f-env"), p, &f.env, "KEY=value\nANOTHER_KEY=another_value")
		})
	}
	if sFoldLabel(c.Key("mc-f-more"), p, T("settings.advanced.title", "Advanced"), f.more, 0) {
		f.more = !f.more
	}
	if f.more {
		field("desc", T("settings.mcp.serverDescription", "Description"), "", func() {
			plDlgInput(c.Key("mc-f-desc"), p, &f.desc, T("common.optional", "optional"), swControlH)
		})
		if f.remote {
			field("transport", T("settings.mcp.remoteTransportType", "Transport"), T("settings.mcp.remoteTransportHint", "SSE is for servers without Streamable HTTP"), func() {
				kind := "streamable-http"
				if f.transport == "sse" {
					kind = "sse"
				}
				ui.Row(c).Children(func() {
					if v, ok := sSegmented(c, p, "mc-f-transport", kind, []selOpt{{"streamable-http", "Streamable HTTP"}, {"sse", "SSE"}}); ok {
						f.transport = v
					}
				})
			})
		}
	}
	if f.err != "" {
		mcErrRow(c.Key("err"), p, f.err)
	}
}
