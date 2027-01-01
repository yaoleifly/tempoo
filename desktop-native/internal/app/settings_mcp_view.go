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
	st := pageState[mcState](&a.sw, "mcp")
	if !st.asked && a.client != nil {
		st.asked = true
		a.mcLoad(st)
	}
	sgStack(c, func() {
		a.mcServers(c, p, st)
		a.mcMarket(c, p, st)
	})
	a.mcDialogs(c, p, st)
}

const (
	mcDot  = 6   // a server's status dot
	mcCatW = 160 // the marketplace's category select
)

// mcB is a server's badge: a status, a count.
type mcB = mgB

func mcBadge(c *ui.Context, p *theme.Palette, o mcB) ui.Element { return mgBadgeOf(c, p, o) }

func mcSecondary(label string, icon *ui.SVG) mcB { return mcB{label: label, icon: icon} }

// mcGreen is a badge for what works: the word plain, its tick green.
func mcGreen(p *theme.Palette, label string, icon *ui.SVG) mcB {
	return mcB{label: label, icon: icon, tint: plEmerald(p), strong: true}
}

// ---- Marketplace ----

// ---- Installed ----

// mcToolList is a connected server's tools under its row: each name in
// mono with its description under it, two lines at most (Discord: xinmm).
func mcToolList(c *ui.Context, p *theme.Palette, tools []api.CmpMCPTool) {
	ui.Column(c).Padding(sgNestPad).Radius(sgNestRadius).Background(p.Muted).Gap(sgNestGap).Children(func() {
		for _, t := range tools {
			ui.Column(c.Key("tl-" + t.Name)).Gap(sgTextY).MinWidth(0).Children(func() {
				ui.Text(c, t.Name).FontSize(textXs).LineHeight(lhXs).FontWeight(500).Font(theme.FontMono).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				if d := strings.TrimSpace(t.Description); d != "" {
					ui.Text(c, d).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
				}
			})
		}
	})
}

// mcServers is the servers that are set up here.
func (a *App) mcServers(c *ui.Context, p *theme.Palette, st *mcState) {
	T := g4T
	note := ""
	if len(st.servers) > 0 {
		note = strconv.Itoa(len(st.servers))
	}
	resCount := map[string]int{}
	for _, r := range st.resources {
		resCount[r.ServerName]++
	}
	tools := map[string][]api.CmpMCPTool{}
	for _, t := range st.tools {
		tools[t.ServerName] = append(tools[t.ServerName], t)
	}
	sGroupActs(c.Key("mc-servers"), p, T("settings.mcp.installed", "Installed"), note, func() {
		if len(st.resources) > 0 && sActText(c.Key("mc-res"), p, btnGhost, siMCFolderOpen, T("settings.mcp.viewResources", "Resources"), false) {
			st.resSel, st.resContent, st.resErr = "", nil, ""
			st.res.open = true
		}
		if sActText(c.Key("mc-add"), p, btnGhost, siMCPlus, T("settings.mcp.addServer", "Add server"), false) {
			a.mcOpenAdd(st)
		}
	}, func() {
		switch {
		case !st.loaded:
			sLoadingRow(c, p)
		case len(st.servers) == 0:
			sEmptyRow(c, p, T("settings.mcp.noServersInstalled", "No MCP servers installed"),
				T("settings.mcp.noServersHint", "Install one from the marketplace or add your own"))
		}
		for _, s := range st.servers {
			a.mcServerRow(c, p, st, s, resCount[s.Name], tools[s.Name])
		}
	})
}

// mcStatusDot says how a server is doing: a spinner while it connects, else
// a dot.
func mcStatusDot(c *ui.Context, p *theme.Palette, status string) {
	T := g4T
	label, tint := T("settings.mcp.statusDisconnected", "Disconnected"), p.MutedForeground.Alpha(0.4)
	switch status {
	case "connected":
		label, tint = T("settings.mcp.statusConnected", "Connected"), plEmerald(p)
	case "connecting":
		label = T("settings.mcp.statusConnecting", "Connecting")
	case "error":
		label, tint = T("settings.mcp.statusError", "Error"), p.Destructive
	}
	ui.Box(c).Size(16, 16).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Label(label).Tooltip(label).Children(func() {
		if status == "connecting" {
			ic := ui.Icon(c, siLoaderCircle).Size(12, 12).TextColor(p.MutedForeground)
			g4Spin(ic, ic)
			return
		}
		ui.Box(c).Size(mcDot, mcDot).Radius(mcDot / 2).Background(tint)
	})
}

func (a *App) mcServerRow(c *ui.Context, p *theme.Palette, st *mcState, s api.MCServer, nres int, tools []api.CmpMCPTool) {
	T := g4T
	busy := st.reconnecting[s.Name]
	open := st.toolsOpen[s.Name] && len(tools) > 0
	it := sItem{name: s.Name, sub: s.Description}
	if it.sub == "" {
		it.sub, it.subMono = s.Config.URL, true
		if s.Config.IsStdio() {
			it.sub = strings.Join(append([]string{s.Config.Command}, s.Config.Args...), " ")
		}
	}
	it.lead = func() {
		status := s.Status
		if busy {
			status = "connecting"
		}
		mcStatusDot(c, p, status)
	}
	it.badges = func() {
		if len(tools) > 0 {
			o := mcSecondary(i18n.Counted(strconv.Itoa(len(tools)), T("settings.mcp.toolsLabel", "tools")), siChevronDown)
			o.strong = open
			if mcBadge(c.Key("sv-tools"), p, o).Cursor(ui.CursorPointer).Clicked() {
				if st.toolsOpen == nil {
					st.toolsOpen = map[string]bool{}
				}
				st.toolsOpen[s.Name] = !open
			}
		}
		if nres > 0 {
			mcBadge(c, p, mcSecondary(i18n.Counted(strconv.Itoa(nres), T("settings.mcp.resourcesLabel", "resources")), nil))
		}
		a.brOaMCPBadge(c, p, st, s) // br_oa_mcp.go
	}
	it.acts = func(op float32) {
		if sItemAct(c.Key("sv-edit"), p, siMCSettings, T("settings.mcp.editServer", "Edit server"), op) {
			a.mcOpenEdit(st, s)
		}
		if sItemDel(c.Key("sv-del"), p, siMCTrash2, T("common.delete", "Delete"), op) {
			st.delS = s
			st.del.open = true
		}
	}
	if s.Status != "connected" && s.Status != "connecting" {
		it.tail = func() {
			if sButton(c.Key("sv-conn"), p, btnOutlineSm, T("settings.mcp.connect", "Connect"), busy).Clicked() {
				a.mcReconnect(st, s.Name)
			}
		}
	}
	if open || s.LastError != "" {
		it.below = func() {
			ui.Column(c).Padding(0, 0, 0, sgStep16+sgListItemPad).Gap(sgFieldY).Children(func() {
				if s.LastError != "" {
					ui.Text(c, s.LastError).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive)
				}
				if open {
					mcToolList(c, p, tools)
				}
			})
		}
	}
	sItemRow(c, p, "sv-"+s.ID, it)
}

func (a *App) mcMarket(c *ui.Context, p *theme.Palette, st *mcState) {
	T := g4T
	sGroupActs(c.Key("mc-market"), p, T("settings.mcp.marketplace", "Marketplace"), "", func() {
		if sAct(c.Key("mc-refresh"), p, siMCRefreshCw, T("common.refresh", "Refresh")) {
			a.mcLoadMarket(st)
		}
	}, func() {
		list := mcFiltered(st)
		if st.mkErr == "" && len(st.market) > 0 {
			sBlock(c, p, func() {
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
					sSearchField(c.Key("mc-search"), p, &st.search, T("settings.mcp.searchPlaceholder", "Search MCP servers…"))
					ui.Column(c).Width(mcCatW).Shrink(0).Children(func() {
						opts := []selOpt{{"all", T("settings.mcp.allCategories", "All categories")}}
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
				})
			}).Padding(sgRowPadY, sgCardPadX)
		}
		switch {
		case st.mkErr != "": // MCPMarketplace: an SWR error replaces the list
			sEmptyRow(c, p, T("settings.mcp.fetchError", "Failed to fetch MCP marketplace"), st.mkErr)
			return
		case st.mkLoading && len(st.market) == 0, !st.asked:
			sLoadingRow(c, p)
			return
		case len(list) == 0:
			sEmptyRow(c, p, T("settings.mcp.noServersFound", "No MCP servers found"), "")
			return
		}
		for _, s := range list {
			a.mcMarketRow(c, p, st, s)
		}
	})
}

func (a *App) mcMarketRow(c *ui.Context, p *theme.Palette, st *mcState, s api.MCRegistryServer) {
	T := g4T
	it := sItem{name: s.Name, sub: s.Description, subLines: 2}
	it.badges = func() {
		if s.Verified {
			label := T("settings.mcp.verified", "Verified")
			ui.Box(c).Shrink(0).Label(label).Tooltip(label).Children(func() {
				ui.Icon(c, siMCCircleCheckBig).Size(12, 12).TextColor(p.MutedForeground)
			})
		}
		if s.Author != "" {
			ui.Text(c, s.Author).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		}
	}
	if s.URL != "" {
		it.acts = func(op float32) {
			if sItemAct(c.Key("mk-ext"), p, siMCExternalLink, T("settings.mcp.viewDocs", "Documentation"), op) {
				openExternalWeb(s.URL)
			}
		}
	}
	it.tail = func() {
		if mcInstalled(st, s.Name) {
			sValue(c, p, T("settings.mcp.installed", "Installed"))
			return
		}
		if sButton(c.Key("mk-inst"), p, btnOutlineSm, T("settings.mcp.install", "Install"), false).Clicked() {
			a.mcOpenInstall(st, s)
		}
	}
	sItemRow(c, p, "mk-"+s.ID, it)
}
