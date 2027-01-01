package app

import (
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Plugins page: what is installed or what the marketplace has, picked
// at the top with the kind of plugin under it, then one card with a row
// per plugin. An installed plugin's row opens on its permissions and
// facts.

// Tailwind v4's emerald.
var (
	plEmerald400 = ui.Hex("#8dbba3")
	plEmerald600 = ui.RGB(0, 153, 102)
)

func plEmerald(p *theme.Palette) ui.Color {
	if p.Dark {
		return plEmerald400
	}
	return plEmerald600
}

func (a *App) settingsPlugins(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	st := pageState[plState](s, "plugins")
	T := g4T
	if !st.asked && a.client != nil {
		st.asked = true
		a.plLoad(st)
	}
	if !st.mkAsked {
		a.plLoadMarket(st)
	}
	if st.tab == "" {
		st.tab = "installed"
	}
	if pc := a.a2St().pendingPluginCategory; pc != "" {
		st.category = pc // the one-shot intent from the Providers page
		a.a2St().pendingPluginCategory = ""
	}
	if st.category == "" {
		st.category = "all"
	}
	cats := plCategories(st)

	sgStack(c, func() {
		sgToolbar(c, func() {
			if v, ok := sSegmented(c, p, "pl-tab", st.tab, []selOpt{
				{"installed", T("settings.plugins.installed", "Installed")},
				{"marketplace", T("settings.plugins.marketplace", "Marketplace")}}); ok {
				st.tab = v
			}
			a.plActions(c, p, st)
		})
		if len(cats) > 1 {
			sgToolbar(c, func() {
				for _, cat := range cats {
					if plChip(c.Key("pl-cat-"+cat), p, plCategoryLabel(cat), st.category == cat) {
						st.category = cat
					}
				}
			}).Wrap().Gap(sgChipGap).Shrink(0)
		}
		if st.category == "provider" {
			a.plProviderHint(c, p)
		}
		if st.tab == "installed" {
			a.plInstalledList(c, p, st)
		} else {
			a.plMarketList(c, p, st)
		}
	})
	a.plDialogs(c, p, st)
}

// plActions is what can be done with the whole list, at the end of the
// tabs' line; it wraps in a narrow window.
func (a *App) plActions(c *ui.Context, p *theme.Palette, st *plState) {
	T := g4T
	ui.Row(c).Wrap().Gap(sgStep4).AlignItems(ui.Center).Justify(ui.End).Grow(1).Shrink(1).MinWidth(0).Children(func() {
		if n := len(st.updates); n > 0 {
			busy := len(st.updating) > 0
			var icon *ui.SVG
			if busy {
				icon = siLoaderCircle
			}
			if sButtonIcon(c.Key("pl-upall"), p, btnOutlineSm, icon, busy, T("settings.plugins.updateAll", "Update all")+" ("+strconv.Itoa(n)+")", busy).Clicked() {
				a.plUpdateAll(st)
			}
		}
		if st.refreshing {
			ui.Box(c).Size(swControlH, swControlH).Center().Children(func() {
				ic := ui.Icon(c, siPLRefreshCw).Size(14, 14).TextColor(p.MutedForeground)
				g4Spin(ic, ic)
			})
		} else if sIconButton(c.Key("pl-refresh"), p, siPLRefreshCw, T("settings.plugins.refresh", "Refresh"), swControlH, swControlH).Clicked() {
			a.plRefresh(st)
		}
		if st.path != "" && sIconButton(c.Key("pl-folder"), p, siSKFolderOpen, T("settings.plugins.openFolder", "Open folder"), swControlH, swControlH).Clicked() {
			openExternal("file://" + st.path)
		}
		if sButton(c.Key("pl-create-ai"), p, btnOutlineSm, T("settings.plugins.createWithAI", "Create with AI"), false).Clicked() {
			a.plCreateWithAI()
		}
		if sButton(c.Key("pl-install"), p, btnOutlineSm, T("settings.plugins.installPlugin", "Install plugin"), false).Clicked() {
			a.plOpenInstall(st)
		}
	})
}

// plChip is one of a set only one of which shows at a time (a category, a
// source): plain grey words, the picked one on a soft fill.
func plChip(c *ui.Context, p *theme.Palette, label string, active bool) bool {
	b := ui.ButtonBase(c).Height(sgChipH).Padding(0, sgStep8).Radius(mgBadgeRadius).AlignItems(ui.Center).Label(label)
	fg, bg := p.MutedForeground, ui.Transparent
	switch {
	case active:
		fg, bg = p.Foreground, p.Foreground.Alpha(0.08)
	case b.Hovered():
		fg, bg = p.Foreground, rowHover(p)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	fg = fadeColor(b, g4BtnFgKey{}, fg, hoverDuration)
	b.Children(func() { g4Text(c, label, textXs, 13, 500, fg).MaxLines(1) })
	return b.Clicked()
}

// plProviderHint says where a provider plugin is set up once it is in,
// with a link there.
func (a *App) plProviderHint(c *ui.Context, p *theme.Palette) {
	tmpl := g4T("settings.plugins.providerSetupHint", "Once a provider plugin is installed, finish setting it up on the {link}.")
	link := g4T("settings.plugins.providersPageLink", "Providers page")
	sgBlock(c, func() {
		ui.RichText(c).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, sgTitlePadX).Children(func() {
			before, after, ok := strings.Cut(tmpl, "{link}")
			ui.Text(c, before)
			if !ok {
				return
			}
			t := ui.Text(c.Key("pl-prov-link"), link).FontWeight(500).TextColor(p.Foreground)
			if t.Hovered() {
				t.Underline()
			}
			if t.Clicked() {
				a.a2GoTab("providers")
			}
			ui.Text(c, after)
		})
	})
}

// plSources is the order the installed plugins are listed in: the user's
// own before the marketplace's.
var plSources = []string{"global", "local", "npm", "marketplace"}

func (a *App) plInstalledList(c *ui.Context, p *theme.Palette, st *plState) {
	T := g4T
	sGroup(c.Key("pl-list"), p, "", func() {
		if !st.loaded {
			sLoadingRow(c, p)
			return
		}
		if len(st.plugins) == 0 {
			sEmptyRow(c, p, T("settings.plugins.noPluginsHint", "No plugins installed yet"),
				T("settings.plugins.browseMarketplace", "Find some in the marketplace, or create your own with AI"))
			return
		}
		n := 0
		for _, src := range plSources {
			for _, pl := range st.plugins {
				if pl.Source == src && plMatchInstalled(st.category, pl) {
					a.plRow(c.Key(pl.ID), p, st, pl)
					n++
				}
			}
		}
		if n == 0 {
			sEmptyRow(c, p, T("settings.plugins.noPluginsInCategory", "No plugins in this category"), "")
		}
	})
}

// plQuiet is a word after a plugin's name.
func plQuiet(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return g4Text(c, s, textXs, lhXs*textXs, 0, p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
}

// plGranted counts the permissions asked for that were given.
func plGranted(pl api.PLPlugin) (n int) {
	for _, perm := range pl.Manifest.Permissions {
		if plPermGranted(pl, perm) {
			n++
		}
	}
	return n
}

func plPermGranted(pl api.PLPlugin, perm string) bool {
	for _, r := range pl.Permissions {
		if r.Permission == perm && r.Status == "granted" {
			return true
		}
	}
	return false
}

// plRow is one installed plugin; a click on its words opens it.
func (a *App) plRow(c *ui.Context, p *theme.Palette, st *plState, pl api.PLPlugin) {
	T := g4T
	open := st.expanded == pl.ID
	up := plUpdateFor(st, pl.ID)
	it := sItem{keep: open}
	words := sItem{name: pl.Name, sub: pl.Description, subLines: 2}
	if pl.Status == "error" {
		words.alert = true
		if words.sub = pl.Error; words.sub == "" {
			words.sub = T("settings.plugins.failed", "This plugin could not start")
		}
	}
	words.badges = func() {
		plQuiet(c, p, pl.Version).Shrink(0)
		// All of them given is nothing to say.
		if n, all := plGranted(pl), len(pl.Manifest.Permissions); n < all {
			plQuiet(c, p, T("settings.plugins.permissionsGranted", "{{n}} of {{total}} permissions", "n", n, "total", all))
		}
	}
	it.body = func() {
		if sItemOpener(c.Key("pl-view"), p, T("settings.plugins.viewDetails", "View details"), open, words) {
			if open {
				st.expanded = ""
			} else {
				st.expanded = pl.ID
			}
		}
	}
	if pl.Source == "global" || pl.Source == "marketplace" {
		it.acts = func(op float32) {
			if sItemDel(c.Key("pl-trash"), p, siPLTrash2, T("common.uninstall", "Uninstall"), op) {
				st.delP = pl
				st.del.open = true
			}
		}
	}
	it.tail = func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
			if ct := pl.Manifest.Contributes; ct != nil && ct.Configuration != nil &&
				sIconButton(c.Key("pl-cfg"), p, siPLSettings2, T("settings.plugins.configuration", "Configuration"), swControlH, swControlH).Clicked() {
				a.plOpenConfig(st, pl)
			}
			if up != nil {
				busy := st.updating[pl.ID]
				var icon *ui.SVG
				if busy {
					icon = siLoaderCircle
				}
				b := sButtonIcon(c.Key("pl-up"), p, btnOutlineSm, icon, busy, T("settings.plugins.update", "Update"), busy).
					Tooltip(pl.Version + " → " + up.LatestVersion)
				if b.Clicked() {
					a.plUpdate(st, pl.ID, nil)
				}
			}
			if st.toggling[pl.ID] {
				ic := ui.Icon(c, siLoaderCircle).Size(16, 16).TextColor(p.MutedForeground)
				g4Spin(ic, ic)
			} else if sSwitch(c.Key("pl-sw"), p, pl.Name, pl.Enabled) {
				a.plToggle(st, pl.ID, !pl.Enabled)
			}
		})
	}
	if open {
		it.below = func() { a.plOpen(c, p, st, pl) }
	}
	sItemRow(c, p, "", it)
}

// plOpen is an opened plugin: what it may do, and where it comes from.
func (a *App) plOpen(c *ui.Context, p *theme.Palette, st *plState, pl api.PLPlugin) {
	T := g4T
	if len(pl.Manifest.Permissions) > 0 {
		ui.Column(c).Gap(sgStep6).Children(func() {
			plQuiet(c, p, T("settings.plugins.permissions", "Permissions"))
			ui.Row(c).Wrap().Gap(sgChipGap).Children(func() {
				for _, perm := range pl.Manifest.Permissions {
					on, busy := plPermGranted(pl, perm), st.permBusy[pl.ID+":"+perm]
					box := ui.Box(c.Key("pl-perm-" + perm))
					if busy {
						box.Opacity(0.5).IgnoreInput(true)
					}
					box.Children(func() {
						if sCheckChip(c, p, perm, on) && !busy {
							a.plTogglePerm(st, pl.ID, perm, on)
						}
					})
				}
			})
		})
	}
	ui.Column(c).Gap(sgTextY).Children(func() {
		fact := func(label, value string, draw func()) {
			if value == "" {
				return
			}
			ui.Row(c).Gap(sgFieldX).AlignItems(ui.Center).Children(func() {
				plQuiet(c, p, label).Width(plFactW).Shrink(0)
				if draw != nil {
					draw()
					return
				}
				g4Text(c, value, textXs, lhXs*textXs, 0, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
		fact(T("settings.plugins.author", "Author"), pl.Author.Name, nil)
		fact(T("settings.plugins.requires", "Requires"), pl.Manifest.Engines.Alma, func() {
			g4Text(c, "Alma "+pl.Manifest.Engines.Alma, textXs, lhXs*textXs, 0, p.Foreground).MaxLines(1)
		})
		fact("ID", pl.ID, nil)
		fact(T("settings.plugins.folder", "Folder"), pl.SourcePath, func() { g4PathChip(c, p, pl.SourcePath, 420) })
		hp := pl.Manifest.Homepage
		fact(T("settings.plugins.homepage", "Homepage"), hp, func() {
			b := ui.ButtonBase(c.Key("pl-home")).Label(hp).Shrink(1).MinWidth(0)
			b.Children(func() {
				t := g4Text(c, hp, textXs, lhXs*textXs, 0, p.Foreground).MaxLines(1).Ellipsis("…")
				if b.Hovered() {
					t.Underline()
				}
			})
			if b.Clicked() {
				openExternal(hp)
			}
		})
	})
}

// plFactW is the column the facts' names stand in.
const plFactW = 76

// plMarketList is the marketplace: its search, then what it has.
func (a *App) plMarketList(c *ui.Context, p *theme.Palette, st *plState) {
	T := g4T
	sGroup(c.Key("pl-mlist"), p, "", func() {
		switch {
		case st.mkLoading && len(st.market) == 0:
			sLoadingRow(c, p)
			return
		case st.mkErr != "": // an SWR error replaces the list
			sItemRow(c, p, "pl-mk-err", sItem{name: T("settings.plugins.marketplaceError", "Failed to load the marketplace"),
				sub: st.mkErr, alert: true, subLines: 2, tail: func() {
					if sButton(c.Key("pl-retry"), p, btnOutlineSm, T("settings.plugins.retry", "Retry"), false).Clicked() {
						a.plLoadMarket(st)
					}
				}})
			return
		}
		sBlock(c, p, func() {
			ui.Row(c).Children(func() {
				sSearchField(c.Key("pl-search"), p, &st.search, T("settings.plugins.searchPlugins", "Search plugins"))
			})
		}).Padding(sgRowPadY, sgCardPadX)
		var list []api.PLMarket
		for _, m := range st.market {
			if plMatchMarket(st.category, st.search, m) {
				list = append(list, m)
			}
		}
		if len(list) == 0 {
			sEmptyRow(c, p, T("settings.plugins.noPluginsFound", "No plugins found"), "")
			return
		}
		rank := func(m api.PLMarket) int {
			r := 0
			if plInstalled(st, m.ID) {
				r += 2
			}
			if m.Featured {
				r++
			}
			return r
		}
		sort.SliceStable(list, func(i, j int) bool { return rank(list[i]) > rank(list[j]) })
		for _, m := range list {
			a.plMarketRow(c, p, st, m)
		}
	})
}

// plMarketRow is one plugin of the marketplace.
func (a *App) plMarketRow(c *ui.Context, p *theme.Palette, st *plState, m api.PLMarket) {
	T := g4T
	it := sItem{name: m.Name, sub: m.Description, subLines: 2}
	if st.mkInstErr != "" && st.mkInstID == m.ID {
		it.sub, it.alert, it.subLines = T("settings.plugins.installErrorUnknown", "Failed to install plugin")+": "+st.mkInstErr, true, 4
	}
	it.badges = func() {
		if m.Featured {
			label := T("settings.plugins.featured", "Featured")
			ui.Box(c).Shrink(0).Label(label).Tooltip(label).Children(func() {
				ui.Icon(c, siPLStar).Size(12, 12).TextColor(p.MutedForeground)
			})
		}
		plQuiet(c, p, m.Version).Shrink(0)
		plQuiet(c, p, m.Author.Name)
	}
	it.acts = func(op float32) {
		if m.Homepage != "" && sItemAct(c.Key("pl-hp"), p, siPLGlobe, T("settings.plugins.homepage", "Homepage"), op) {
			openExternal(m.Homepage)
		}
		if sItemAct(c.Key("pl-src"), p, siPLExternalLink, T("settings.plugins.viewSource", "View source"), op) {
			openExternal(m.Repository + "/tree/main/" + m.Path)
		}
	}
	it.tail = func() {
		if plInstalled(st, m.ID) {
			sValue(c, p, T("settings.plugins.installed", "Installed"))
			return
		}
		busy := st.installing[m.ID]
		var icon *ui.SVG
		if busy {
			icon = siLoaderCircle
		}
		if sButtonIcon(c.Key("pl-minst"), p, btnOutlineSm, icon, busy, T("settings.plugins.install", "Install"), busy).Clicked() {
			a.plInstallMarket(st, m)
		}
	}
	sItemRow(c, p, "m-"+m.ID, it)
}
