package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// MCPSettings.tsx: the h3 and description over the Marketplace /
// Installed tabs (MCPMarketplace.tsx, MCPInstalledServers.tsx).

func (a *App) settingsMCP(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[mcState](s, "mcp")
	T := g4T
	if st.tab == "" {
		st.tab = "marketplace"
	}
	if !st.asked && a.client != nil {
		st.asked = true
		a.mcLoad(st)
	}
	// The page's pieces sit on the page column (sgPage), sgCardGap apart:
	// the heading, the tab strip, the toolbar and the list. The custom
	// Dialog's backdrop-blur-[3px] is g4Modal's shade (it covers the whole
	// window, as Electron's fixed overlay does).
	sgInset(c, func() {
		sH3(c, p, T("settings.mcp.title", "MCP Servers"), 0).Shrink(0)
		g4Sm(c, T("settings.mcp.description", "Manage Model Context Protocol (MCP) servers for extended AI capabilities"), p.MutedForeground).Shrink(0)
	}).Gap(sgTextY)

	// TabsList grid-cols-2
	sgBlock(c, func() {
		sgTabs(c, p).Children(func() {
			if mcTrigger(c.Key("mc-tab-market"), p, siMCStore, T("settings.mcp.marketplace", "Marketplace"), st.tab == "marketplace") {
				st.tab = "marketplace"
			}
			if mcTrigger(c.Key("mc-tab-installed"), p, siMCServer, T("settings.mcp.installed", "Installed"), st.tab == "installed") {
				st.tab = "installed"
			}
		})
	})
	if st.tab == "installed" {
		a.mcInstalledTab(c, p, st)
	} else {
		a.mcMarketTab(c, p, st)
	}
	a.mcDialogs(c, p, st)
}

// mcTrigger is a TabsTrigger filling half the grid: icon 16, gap-2,
// centered.
func mcTrigger(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, active bool) bool {
	b := ui.ButtonBase(c).Height(26).Padding(sgTabPadY, sgTabPadX).Radius(sgTabRadius).Gap(sgIconX).AlignItems(ui.Center).Justify(ui.Center).
		Grow(1).Basis(0).Label(label)
	fg := p.MutedForeground
	if active {
		fg = p.Foreground
		if p.Dark {
			b.Background(p.Background) // dn: tabs.tsx is bg-background in dark too
		} else {
			b.Background(p.Background)
		}
		b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 1, 2, -1, ui.RGBA(0, 0, 0, 0.1))
	} else if b.Hovered() {
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, g4BtnFgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, icon).Size(16, 16).TextColor(fg)
		g4Text(c, label, textSm, 16.25, 500, fg).MaxLines(1)
	})
	return b.Clicked()
}

// mcB is a Badge with an icon of size isz (the MCP badges' icons are
// h-3 w-3 or h-2.5 w-2.5, not the kit's).
type mcB struct {
	fg, border, bg ui.Color
	label          string
	icon           *ui.SVG
	isz            float32
	spin           bool
	mono           bool
}

func mcBadge(c *ui.Context, o mcB) ui.Element {
	b := ui.Row(c).Padding(sgChipPadY, sgChipPadX).Radius(999).AlignItems(ui.Center).Gap(sgChipIconX).Shrink(0).Border(1, o.border).Background(o.bg)
	return b.Children(func() {
		if o.icon != nil {
			ic := ui.Icon(c, o.icon).Size(o.isz, o.isz).TextColor(o.fg).Shrink(0)
			if o.spin {
				g4Spin(b, ic)
			}
		}
		t := g4Text(c, o.label, textXs, 13, 600, o.fg).MaxLines(1)
		if o.mono {
			t.Font(theme.FontMono)
		}
	})
}

func mcSecondary(p *theme.Palette, label string, icon *ui.SVG, isz float32) mcB {
	return mcB{fg: p.SecondaryFg, bg: p.Secondary, label: label, icon: icon, isz: isz}
}

func mcOutline(p *theme.Palette, label string, icon *ui.SVG, isz float32) mcB {
	return mcB{fg: p.Foreground, border: p.Border, label: label, icon: icon, isz: isz}
}

func mcGreen(p *theme.Palette, label string, icon *ui.SVG) mcB {
	return mcB{fg: plEmerald(p).Alpha(0.8), border: plEmerald600.Alpha(0.3), label: label, icon: icon, isz: 12}
}

// mcIconBtn is a ghost size=sm icon button (h-8, the icon 13 in 4.9 sides).
func mcIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, tip string, fg ui.Color, spin, disabled bool) ui.Element {
	return g4Btn(c, p, g4B{v: g4Ghost, sm: true, icon: icon, px: 4.9, iconOnly: true, tip: tip, fg: fg, spin: spin, disabled: disabled})
}

func (a *App) mcAddServerBtn(c *ui.Context, p *theme.Palette, st *mcState) {
	if g4Btn(c.Key("mc-add"), p, g4B{v: g4Primary, px: 8.45, icon: siMCPlus, gap: 9.75,
		label: g4T("settings.mcp.addServer", "Add Server")}).Clicked() {
		a.mcOpenAdd(st)
	}
}

// ---- Marketplace ----

func (a *App) mcMarketTab(c *ui.Context, p *theme.Palette, st *mcState) {
	T := g4T
	if st.mkErr != "" { // MCPMarketplace: an SWR error replaces the list
		sgEmpty(c, func() {
			g4Sm(c, T("settings.mcp.fetchError", "Failed to fetch MCP marketplace"), g4Red500).Margin(0, 0, sgEmptyIconY, 0)
			if g4Btn(c.Key("mc-retry"), p, g4B{v: g4Outline, icon: siMCRefreshCw, gap: 9.75, px: 11.7,
				label: T("common.refresh", "Refresh")}).Clicked() {
				a.mcLoadMarket(st)
			}
		})
		return
	}
	sgToolbar(c, func() {
		ui.Box(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			g4Input(c.Key("mc-search"), p, &st.search, T("settings.mcp.searchPlaceholder", "Search MCP servers...")).
				Padding(sgInputPadY, sgInputPadX, sgInputPadY, sgInputIconPad)
			ui.Icon(c, siMCSearch).Size(13, 13).TextColor(p.MutedForeground).Absolute().Left(sgInputPadX).Top((swControlH - 13) / 2)
		})
		ui.Column(c).Width(180).Shrink(0).Children(func() {
			opts := []selOpt{{"all", T("settings.mcp.allCategories", "All Categories")}}
			for _, cat := range mcCategories(st) {
				opts = append(opts, selOpt{cat, cat})
			}
			cur := st.category
			if cur == "" {
				cur = "all"
			}
			if v, ok := a.sw.sSelect(c, p, "mc-category", cur, opts); ok {
				if v == "all" {
					v = ""
				}
				st.category = v
			}
		})
		if g4Btn(c.Key("mc-refresh"), p, g4B{v: g4Outline, icon: siMCRefreshCw, px: 7.15, iconOnly: true, spin: st.mkValidating,
			tip: T("common.refresh", "Refresh"), disabled: st.mkValidating}).Clicked() {
			a.mcLoadMarket(st)
		}
		a.mcAddServerBtn(c, p, st)
	})
	if st.mkLoading && len(st.market) == 0 {
		sgSpinner(c, p, 26)
		return
	}
	list := mcFiltered(st)
	if len(list) == 0 {
		sgEmpty(c, func() {
			g4Sm(c, T("settings.mcp.noServersFound", "No MCP servers found"), p.MutedForeground)
		})
		return
	}
	sgList(c, func() {
		for _, s := range list {
			a.mcMarketCard(c.Key("mk-"+s.ID), p, st, s)
		}
	})
}

func (a *App) mcMarketCard(c *ui.Context, p *theme.Palette, st *mcState, s api.MCRegistryServer) {
	T := g4T
	installed := mcInstalled(st, s.Name)
	sCard(c, p, func() {
		sgCardHead(c, func() {
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Children(func() {
				g4Text(c, s.Name, 13, 19.5, 600, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				if s.Verified {
					mcBadge(c, mcSecondary(p, T("settings.mcp.verified", "Verified"), siMCCircleCheckBig, 12))
				}
				if s.Featured {
					g4Badge(c, p, g4BadgeDefault, T("settings.mcp.featured", "Featured"), nil)
				}
			})
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				g4Xs(c, T("settings.mcp.by", "by")+" "+s.Author, p.MutedForeground).MaxLines(1)
				if s.Category != "" {
					g4Xs(c, "• "+s.Category, p.MutedForeground).MaxLines(1).Margin(0, 0, 0, sgBadgeX)
				}
			})
		}, func() {
			if s.URL != "" {
				if mcIconBtn(c.Key("mk-ext"), p, siMCExternalLink, T("settings.mcp.viewDocs", "View Documentation"), ui.Color{}, false, false).Clicked() {
					openExternalWeb(s.URL)
				}
			}
			if installed {
				mcBadge(c, mcGreen(p, T("settings.mcp.installed", "Installed"), siMCCircleCheckBig))
				return
			}
			if g4Btn(c.Key("mk-inst"), p, g4B{v: g4Primary, sm: true, icon: siMCDownload, gap: 8.125,
				label: T("settings.mcp.install", "Install")}).Clicked() {
				a.mcOpenInstall(st, s)
			}
		})
		ui.Column(c).Gap(sgFieldY).Children(func() {
			g4Sm(c, s.Description, p.MutedForeground).MaxLines(2).Ellipsis("…")
			if len(s.Tags) > 0 {
				ui.Row(c).Wrap().Gap(sgChipGap).Children(func() {
					for i, t := range s.Tags {
						if i == 5 {
							g4Badge(c, p, g4BadgeOutline, "+"+strconv.Itoa(len(s.Tags)-5), nil)
							break
						}
						g4Badge(c, p, g4BadgeOutline, t, nil)
					}
				})
			}
		})
	})
}

// ---- Installed ----

func (a *App) mcInstalledTab(c *ui.Context, p *theme.Palette, st *mcState) {
	T := g4T
	if !st.loaded { // MCPInstalledServers isLoading
		sgSpinner(c, p, 26)
		return
	}
	sgToolbar(c, func() {
		head := T("settings.mcp.serversCount", "{{count}} server(s) installed", "count", len(st.servers))
		if len(st.servers) == 0 {
			head = T("settings.mcp.noServersInstalled", "No MCP servers installed")
		}
		g4Sm(c, head, p.MutedForeground).Grow(1).Shrink(1).MinWidth(0)
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
			if len(st.resources) > 0 {
				if g4Btn(c.Key("mc-res"), p, g4B{v: g4Outline, px: 11.7, icon: siMCFolderOpen, gap: 9.75,
					label: T("settings.mcp.viewResources", "Resources") + " (" + strconv.Itoa(len(st.resources)) + ")"}).Clicked() {
					st.resSel, st.resContent, st.resErr = "", nil, ""
					st.res.open = true
				}
			}
			a.mcAddServerBtn(c, p, st)
		})
	}).Height(swControlH)
	if len(st.servers) == 0 {
		sgEmpty(c, func() {
			sgEmptyIcon(c, p, siMCServer, 39)
			g4Text(c, T("settings.mcp.noServersHint", "Install servers from the Marketplace or add one manually"), 13, 18.2, 0, p.MutedForeground)
		})
		return
	}
	resCount := map[string]int{}
	for _, r := range st.resources {
		resCount[r.ServerName]++
	}
	tools := map[string][]api.CmpMCPTool{}
	for _, t := range st.tools {
		tools[t.ServerName] = append(tools[t.ServerName], t)
	}
	sgList(c, func() {
		for _, s := range st.servers {
			a.mcServerCard(c.Key("sv-"+s.ID), p, st, s, resCount[s.Name], tools[s.Name])
		}
	})
}

func mcStatusBadge(c *ui.Context, p *theme.Palette, status string) {
	T := g4T
	switch status {
	case "connected":
		mcBadge(c, mcGreen(p, T("settings.mcp.statusConnected", "Connected"), siMCCircleCheck))
	case "connecting":
		o := mcSecondary(p, T("settings.mcp.statusConnecting", "Connecting"), siLoaderCircle, 12)
		o.spin = true
		mcBadge(c, o)
	case "error":
		mcBadge(c, mcB{fg: ui.Hex("#ffffff"), bg: p.Destructive, label: T("settings.mcp.statusError", "Error"), icon: siMCCircleAlert, isz: 12})
	default:
		mcBadge(c, mcOutline(p, T("settings.mcp.statusDisconnected", "Disconnected"), siMCServer, 12))
	}
}

func (a *App) mcServerCard(c *ui.Context, p *theme.Palette, st *mcState, s api.MCServer, nres int, tools []api.CmpMCPTool) {
	T := g4T
	busy := st.reconnecting[s.Name]
	open := st.toolsOpen[s.Name] && len(tools) > 0
	sCard(c, p, func() {
		ui.Column(c).Gap(sgTextY).Children(func() {
			ui.Row(c).Gap(sgBadgeX).AlignItems(ui.Center).MinWidth(0).Children(func() {
				g4Text(c, s.Name, 13, 19.5, 600, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				mcStatusBadge(c, p, s.Status)
				if len(tools) > 0 {
					o := mcSecondary(p, i18n.Counted(strconv.Itoa(len(tools)), T("settings.mcp.toolsLabel", "tools")), siChevronDown, 10)
					if open {
						o = mcOutline(p, o.label, siChevronDown, 10)
					}
					if mcBadge(c.Key("sv-tools"), o).Cursor(ui.CursorPointer).Clicked() {
						if st.toolsOpen == nil {
							st.toolsOpen = map[string]bool{}
						}
						st.toolsOpen[s.Name] = !open
					}
				}
				if nres > 0 {
					mcBadge(c, mcSecondary(p, i18n.Counted(strconv.Itoa(nres), T("settings.mcp.resourcesLabel", "resources")), siMCFolderOpen, 8.125))
				}
				a.brOaMCPBadge(c, p, st, s) // br_oa_mcp.go
			})
			if s.Description != "" {
				g4Xs(c, s.Description, p.MutedForeground)
			}
		})
		ui.Column(c).Gap(sgFieldY).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgInlineX).Children(func() {
				ui.Box(c).Padding(sgCodePadY, sgCodePadX).Radius(sgCodeRadius).Background(p.Muted).MaxWidth(654.5 * 0.6).Shrink(1).MinWidth(0).Children(func() {
					var spans []ui.Span
					if s.Config.IsStdio() {
						spans = append(spans, ui.Span{Text: s.Config.Command, Font: theme.FontMono, Size: textXs, Color: p.Foreground})
						if len(s.Config.Args) > 0 {
							spans = append(spans, ui.Span{Text: " " + strings.Join(s.Config.Args, " "), Font: theme.FontMono, Size: textXs, Color: p.MutedForeground})
						}
					} else {
						spans = append(spans, ui.Span{Text: s.Config.URL, Font: theme.FontMono, Size: textXs, Color: p.MutedForeground})
					}
					ui.RichText(c, spans...).FontSize(textXs).LineHeight(13 / textXs).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				})
				ui.Row(c).Gap(sgChipGap).AlignItems(ui.Center).Shrink(0).Children(func() {
					if s.Status != "connected" {
						ic := siMCPlugZap
						if busy {
							ic = siLoaderCircle
						}
						if mcIconBtn(c.Key("sv-conn"), p, ic, T("settings.mcp.connect", "Connect"), ui.Color{}, busy, busy).Clicked() {
							a.mcReconnect(st, s.Name)
						}
					}
					if mcIconBtn(c.Key("sv-edit"), p, siMCSettings, T("settings.mcp.editServer", "Edit MCP Server"), ui.Color{}, false, false).Clicked() {
						a.mcOpenEdit(st, s)
					}
					del := mcIconBtn(c.Key("sv-del"), p, siMCTrash2, T("common.delete", "Delete"), p.MutedForeground, false, false)
					if del.Hovered() {
						// hover:text-red-500 on the icon.
						del.TextColor(g4Red500)
					}
					if del.Clicked() {
						st.delS = s
						st.del.open = true
					}
				})
			})
			if open {
				mcToolList(c, p, tools)
			}
			if s.LastError != "" {
				sgNote(c, g4Red500.Alpha(0.2), g4Red500.Alpha(0.1)).Children(func() {
					ui.Icon(c, siMCCircleAlert).Size(12, 12).TextColor(g4Red500).Margin(sgNoteIconY, 0, 0, 0).Shrink(0)
					g4Xs(c, s.LastError, g4Red500).Shrink(1).MinWidth(0)
				})
			}
		})
	})
}

// mcToolList is a connected server's tools under its card: each name in
// mono with its description beside it, two lines at most (Discord: xinmm).
func mcToolList(c *ui.Context, p *theme.Palette, tools []api.CmpMCPTool) {
	ui.Column(c).Padding(6.5, sgCodePadX).Radius(sgCodeRadius).Background(p.Muted).Gap(6.5).Children(func() {
		for _, t := range tools {
			ui.Column(c.Key("tl-" + t.Name)).Gap(1).MinWidth(0).Children(func() {
				g4Text(c, t.Name, textXs, 16, 600, p.Foreground).Font(theme.FontMono).MaxLines(1).Ellipsis("…")
				if d := strings.TrimSpace(t.Description); d != "" {
					g4Xs(c, d, p.MutedForeground).MaxLines(2).Ellipsis("…")
				}
			})
		}
	})
}
