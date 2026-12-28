package app

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// cmpModelItem is one row of PromptInputModelCombobox's flat list: a
// group header (m == nil) or a model.
type cmpModelItem struct {
	header  string
	fav     bool // the Favorites header, or a row in that section
	ptype   string
	picon   string
	m       *api.CmpModel
	starred bool
	// pid is a provider header's key in collapsedModelProviders, and
	// collapsed says its models are folded away (Discord: lxcontract).
	pid       string
	collapsed bool
	// group is a row that opens its models beside it (cmpCascade): a
	// provider's key, or a router's vendor as pid+"\x00"+vendor; gms are
	// those models and hasCur says the selected one is among them.
	group  string
	gms    []*api.CmpModel
	hasCur bool
	// brand is a vendor's icon (a group row or a vendor header), vsub a
	// vendor's header inside its router's models (X: @Xezn_w).
	brand string
	vsub  bool
}

// cmpIsHeader says the row is a header: neither a model nor a group row.
func (it cmpModelItem) cmpIsHeader() bool { return it.m == nil && it.group == "" }

// cmpProviderKey is the provider's id, which a rename does not change.
func cmpProviderKey(m *api.CmpModel) string {
	if m.ProviderID != "" {
		return m.ProviderID
	}
	return cmpProviderName(m)
}

// cmpToggleProvider folds or unfolds a provider's models in the picker,
// kept in settings as collapsedModelProviders so it lasts.
func (a *App) cmpToggleProvider(pid string) {
	out := []string{}
	found := false
	for _, v := range a.collapsedProv {
		if v == pid {
			found = true
			continue
		}
		out = append(out, v)
	}
	if !found {
		out = append(out, pid)
	}
	a.collapsedProv = out
	if a.client == nil {
		return
	}
	client := a.client
	go func() { _ = client.UpdateSettings(a.ctx, map[string]any{"collapsedModelProviders": out}) }()
}

func (a *App) cmpProviderCollapsed(pid string) bool {
	for _, v := range a.collapsedProv {
		if v == pid {
			return true
		}
	}
	return false
}

type cmpStarKey struct{}

// cmpModelLabel is buildModelOptions' label: the name unless it is the id.
func cmpModelLabel(m *api.CmpModel) string {
	if m.Name != "" && m.Name != m.ID {
		return m.Name
	}
	return m.ID
}

func cmpProviderName(m *api.CmpModel) string {
	if m.ProviderName != "" {
		return m.ProviderName
	}
	if m.ProviderID != "" {
		return m.ProviderID
	}
	return "Unknown"
}

func cmpIcon(m *api.CmpModel) string {
	if m.ProviderIcon != nil {
		return *m.ProviderIcon
	}
	return ""
}

// cmpModelItems is flatItems: favorites first (in starred order), then
// the provider groups with the selected provider and model first.
func (a *App) cmpModelItems(cur string) []cmpModelItem {
	q := strings.ToLower(strings.TrimSpace(a.cmp.modelQ))
	var list []*api.CmpModel
	var selProvider string
	// A model a provider reports twice is listed once (after T3Code
	// #31590): two rows with one key would highlight and step together.
	seen := map[string]bool{}
	for i := range a.cmp.models {
		m := &a.cmp.models[i]
		if seen[m.Key()] {
			continue
		}
		seen[m.Key()] = true
		if m.Key() == cur {
			selProvider = cmpProviderName(m)
		}
		list = append(list, m)
	}
	if q != "" {
		list = ux26RankModels(list, q) // ux26_modelq.go
		selProvider, cur = "", ""      // the best match leads, not the selection
	}
	var order []string
	groups := map[string][]*api.CmpModel{}
	for _, m := range list {
		g := cmpProviderName(m)
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], m)
	}
	// The stable sort's comparator only lifts the selected provider/model.
	for i, g := range order {
		if g == selProvider && i > 0 {
			copy(order[1:i+1], order[:i])
			order[0] = g
			break
		}
	}
	for _, ms := range groups {
		monkSortGroup(ms)
		for i, m := range ms {
			if m.Key() == cur && i > 0 {
				copy(ms[1:i+1], ms[:i])
				ms[0] = m
				break
			}
		}
	}
	fav := map[string]bool{}
	for _, f := range a.favoriteModel {
		fav[f] = true
	}
	var items []cmpModelItem
	var starred []*api.CmpModel
	starSeen := map[string]bool{}
	for _, f := range a.favoriteModel {
		if starSeen[f] {
			continue
		}
		starSeen[f] = true
		for _, m := range list {
			if m.Key() == f {
				starred = append(starred, m)
				break
			}
		}
	}
	if len(starred) > 0 {
		items = append(items, cmpModelItem{header: i18n.T("chat.modelPicker.favorites", "Favorites"), fav: true})
		for _, m := range starred {
			items = append(items, cmpModelItem{m: m, fav: true, starred: true})
		}
	}
	// Many providers or models: each provider (a router: each of its
	// vendors) is one row whose models open beside it. A search lists every
	// match as before (X: @Xezn_w).
	cascade := q == "" && cmpCascade(len(order), len(list))
	has := func(ms []*api.CmpModel) bool {
		for _, m := range ms {
			if m.Key() == cur {
				return true
			}
		}
		return false
	}
	vendorsOf := map[string][]cmpVendorGroup{}
	if q == "" { // a search leads with the best match, not by vendor
		for _, g := range order {
			vendorsOf[g] = cmpVendorGroups(groups[g])
		}
	}
	// Cascading, a provider is one row; those rows come first, so a
	// router's header heads only its own vendors' rows below it.
	if cascade {
		for _, g := range order {
			if ms := groups[g]; len(vendorsOf[g]) == 0 {
				items = append(items, cmpModelItem{header: g, ptype: ms[0].ProviderType, picon: cmpIcon(ms[0]), pid: cmpProviderKey(ms[0]), group: cmpProviderKey(ms[0]), gms: ms, hasCur: has(ms)})
			}
		}
	}
	for _, g := range order {
		ms := groups[g]
		pid := cmpProviderKey(ms[0])
		vendors := vendorsOf[g]
		if cascade && len(vendors) == 0 {
			continue // listed above
		}
		// A search shows every match; folding only tidies the full list.
		folded := q == "" && a.cmpProviderCollapsed(pid)
		items = append(items, cmpModelItem{header: g, ptype: ms[0].ProviderType, picon: cmpIcon(ms[0]), pid: pid, collapsed: folded})
		if folded {
			continue
		}
		if len(vendors) == 0 {
			if q == "" && len(ms) > 0 && isMonkCmpModel(ms[0]) {
				if monthly, pro := monkSplitBillingTiers(ms); len(monthly) > 0 && len(pro) > 0 {
					items = append(items, cmpModelItem{header: tempooPick("月卡池 · 不扣钱包", "Monthly · No Pro spend"), vsub: true})
					for _, m := range monthly {
						items = append(items, cmpModelItem{m: m, starred: fav[m.Key()]})
					}
					items = append(items, cmpModelItem{header: tempooPick("Monk Pro · 按量计费", "Monk Pro · Pay-as-you-go"), vsub: true})
					for _, m := range pro {
						items = append(items, cmpModelItem{m: m, starred: fav[m.Key()]})
					}
					continue
				}
			}
			for _, m := range ms {
				items = append(items, cmpModelItem{m: m, starred: fav[m.Key()]})
			}
			continue
		}
		for _, v := range vendors {
			name := v.name
			if v.key == "" {
				name = i18n.T("chat.modelPicker.other", "Other")
			}
			if cascade {
				items = append(items, cmpModelItem{header: name, brand: v.brand, pid: pid, group: pid + "\x00" + v.key, gms: v.models, hasCur: has(v.models)})
				continue
			}
			items = append(items, cmpModelItem{header: name, brand: v.brand, vsub: true})
			for _, m := range v.models {
				items = append(items, cmpModelItem{m: m, starred: fav[m.Key()]})
			}
		}
	}
	return items
}

// cmpPickModel is onModelChange: the thread's model, or the draft's.
func (a *App) cmpPickModel(key, model string) {
	a.setThreadModel(key, model)
	if key != "" && !ux34IsDraftKey(key) && !a.qwQuickChat() {
		a.rememberNewChatModel(model)
	}
	a.qwQcRecordUsage(model) // Quick Chat's recordModelUsage (qw_qc_compact.go)
	a.cmp.modelOpen = false
	a.cmpCloseSub()
}

// cmpCloseSub closes the group whose models are open beside the picker.
func (a *App) cmpCloseSub() {
	a.cmp.modelSub, a.cmp.modelInSub, a.cmp.modelSubHi = "", false, -1
	a.cmp.modelCoyote.reset()
}

// cmpIsFavorite says the model (its key) is starred.
func (a *App) cmpIsFavorite(k string) bool {
	for _, f := range a.favoriteModel {
		if f == k {
			return true
		}
	}
	return false
}

// cmpModelMenu is PromptInputModelCombobox's PopoverContent: w-[300px],
// the search row, then the list (min(n*45, 300) high, p-1).
func (a *App) cmpModelMenu(c *ui.Context, p *theme.Palette, anchor ui.Element, key, cur string) {
	if a.cmp.modelFor != key { // another pane's composer has it
		return
	}
	open := a.cmp.modelOpen
	shown := a.cmp.modelPres.shown(open)
	if !shown {
		if a.cmp.modelSub != "" {
			a.cmpCloseSub()
		}
		return
	}
	const off = 4.0 // sideOffset 4
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		panel.Margin(off, 0, 0, 0)
		menuPanel(panel, p, 300).Padding(0)
		_, wh := c.Size()
		ab := anchor.Bounds()
		if h := panel.Bounds().H; h > 0 {
			a.cmp.modelH = h
		}
		h := a.cmp.modelH
		if h == 0 {
			h = 32.5 + 300
		}
		if ab.Y+ab.H+off+h > wh {
			a.cmp.modelPres.menuPop(panel, open, 0, slide, 0, 1)
		} else {
			a.cmp.modelPres.menuPop(panel, open, 0, -slide, 0, 0)
		}
		items := a.cmpModelItems(cur)
		var sel []int
		subAt := -1 // the open group's row
		for i, it := range items {
			if !it.cmpIsHeader() {
				sel = append(sel, i)
			}
			if it.group != "" && it.group == a.cmp.modelSub {
				subAt = i
			}
		}
		if subAt < 0 && a.cmp.modelSub != "" {
			a.cmpCloseSub() // its group is gone (a search, a fold)
		}
		var subMs []*api.CmpModel
		if subAt >= 0 {
			subMs = items[subAt].gms
			if a.cmp.modelSubHi >= len(subMs) {
				a.cmp.modelSubHi = len(subMs) - 1
			}
		}
		if a.cmp.modelHi >= len(sel) {
			a.cmp.modelHi = max(len(sel)-1, 0)
		}
		// The pointer in the window, for the way to an open group's models.
		px, py, ptrOK := panel.PointerPosition()
		if ptrOK {
			pb := panel.Bounds()
			px += pb.X
			py += pb.Y
		}
		now := c.Now()
		openSub := func(i int, kbd bool) {
			it := items[i]
			if a.cmp.modelSub != it.group || kbd && a.cmp.modelSubHi < 0 {
				// By key the highlight starts on the selected model (or the
				// first); by pointer on none until a row is hovered.
				a.cmp.modelSubHi = -1
				if kbd {
					a.cmp.modelSubHi = 0
					for j, m := range it.gms {
						if m.Key() == cur {
							a.cmp.modelSubHi = j
						}
					}
				}
			}
			a.cmp.modelSub, a.cmp.modelInSub = it.group, kbd
			a.cmp.modelSubKbd = kbd
		}
		panel.Children(func() {
			ui.Row(c).Padding(0, 9.75).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, luSearch).Size(13, 13).TextColor(p.Foreground).Opacity(0.5).Margin(0, 6.5, 0, 0).Shrink(0)
				prev := a.cmp.modelQ
				ui.TextInputBase(c, &a.cmp.modelQ).PlainSelection().TextColor(p.Foreground).AutoFocus().
					Placeholder(i18n.T("chat.searchModels", "Search models...")).Grow(1).Height(32.5).
					Padding(9.75, 0).Background(ui.Transparent).BorderWidth(0).FontSize(textSm).LineHeight(lhSm).
					OnTextKey(func(k ui.TextKey) bool {
						if len(sel) == 0 && k.Key != ui.KeyEscape {
							return false
						}
						// The keys move in an open group's models, ← back out.
						if a.cmp.modelInSub && subAt >= 0 && k.Mods == 0 {
							switch k.Key {
							case ui.KeyDown:
								a.cmp.modelSubHi = min(a.cmp.modelSubHi+1, len(subMs)-1)
								a.cmp.modelSubKbd = true
								return true
							case ui.KeyUp:
								a.cmp.modelSubHi = max(a.cmp.modelSubHi-1, 0)
								a.cmp.modelSubKbd = true
								return true
							case ui.KeyEnter:
								if a.cmp.modelSubHi >= 0 && a.cmp.modelSubHi < len(subMs) {
									a.cmpPickModel(key, subMs[a.cmp.modelSubHi].Key())
								}
								return true
							case ui.KeyLeft, ui.KeyEscape:
								a.cmpCloseSub()
								return true
							}
						}
						onGroup := a.cmp.modelHi < len(sel) && items[sel[a.cmp.modelHi]].group != ""
						switch {
						case k.Key == ui.KeyDown && k.Mods == 0:
							a.cmp.modelHi = min(a.cmp.modelHi+1, len(sel)-1)
							a.cmp.modelKbd = true
							a.cmpCloseSub()
						case k.Key == ui.KeyUp && k.Mods == 0:
							a.cmp.modelHi = max(a.cmp.modelHi-1, 0)
							a.cmp.modelKbd = true
							a.cmpCloseSub()
						case (k.Key == ui.KeyDown || k.Key == ui.KeyUp) && k.Mods == ui.Cmd|ui.Shift:
							// ⌘⇧↓ / ⌘⇧↑: the next or previous provider's first model
							// (T3Code's modelPicker.nextProvider / previousProvider).
							d := 1
							if k.Key == ui.KeyUp {
								d = -1
							}
							a.cmp.modelHi = cmpModelSectionStep(items, sel, a.cmp.modelHi, d)
							a.cmp.modelKbd = true
							a.cmpCloseSub()
						case (k.Key == ui.KeyRight || k.Key == ui.KeyEnter) && k.Mods == 0 && onGroup:
							openSub(sel[a.cmp.modelHi], true)
						case k.Key == ui.KeyEnter:
							if a.cmp.modelHi < len(sel) {
								a.cmpPickModel(key, items[sel[a.cmp.modelHi]].m.Key())
							}
						case k.Key == ui.KeyEscape:
							a.cmp.modelOpen = false
						default:
							return false
						}
						return true
					})
				if a.cmp.modelQ != prev {
					a.cmp.modelHi = 0
					a.cmpCloseSub()
				}
			})
			if len(items) == 0 {
				ui.Text(c, i18n.T("chat.noModelFound", "No model found.")).FontSize(textSm).LineHeight(lhSm).
					TextColor(p.MutedForeground).TextAlign(ui.Center).Padding(19.5, 0)
				return
			}
			hi := -1
			if a.cmp.modelHi < len(sel) {
				hi = sel[a.cmp.modelHi]
			}
			kbd := a.cmp.modelKbd
			a.cmp.modelKbd = false
			listH := cmpModelListH(items)
			// A List, not a Scroll of every row: with a few hundred models
			// (OpenRouter) building them all each frame made the picker lag.
			a.cmp.modelRows = items
			a.cmp.modelList.Key = func(i int) any {
				if i >= len(a.cmp.modelRows) {
					return i
				}
				it := a.cmp.modelRows[i]
				switch {
				case it.m != nil && it.fav:
					return "f:" + it.m.Key()
				case it.m != nil:
					return "p:" + it.m.Key()
				case it.group != "":
					return "g:" + it.group
				}
				return fmt.Sprint("h", i, it.header)
			}
			if kbd && hi >= 0 {
				a.cmp.modelList.ScrollIntoView(hi)
			}
			// Hovering a row other than the open group's closes it, unless the
			// pointer is on its way there (the sidebar menu's safe triangle).
			leave := func() bool {
				if a.cmp.modelSub == "" || a.cmp.modelInSub {
					return false
				}
				if a.cmp.modelCoyote.shouldHold(now, px, py, ptrOK) {
					a.cmp.modelCoyote.again(c)
					return false
				}
				a.cmpCloseSub()
				return true
			}
			// The open group's row, where its models open once the rows are
			// built: a row the pointer reaches below the open one opens its
			// group mid-build, after the open one's row was built, and two
			// menus of models in one frame share the "model-sub" key and
			// modelSubList, a panic that took the app down (X: @Xezn_w).
			var subAnchor ui.Element
			var subItem cmpModelItem
			ui.List(c.Key("model-list"), &a.cmp.modelList, len(items), func(i int) {
				if i >= len(items) {
					return
				}
				it := items[i]
				top, bottom := float32(0), float32(0)
				if i == 0 {
					top = 3.25
				}
				if i == len(items)-1 {
					bottom = 3.25
				}
				if it.cmpIsHeader() {
					hc := c.Key(fmt.Sprint("h", i, it.header))
					ui.Column(hc).FillWidth().Padding(top, 3.25, bottom, 3.25).Children(func() { a.cmpModelHeader(hc, p, it) })
					return
				}
				if it.group != "" {
					gc := c.Key("g:" + it.group)
					col := ui.Column(gc).FillWidth().Padding(top, 3.25, bottom, 3.25)
					col.Children(func() {
						isOpen := it.group == a.cmp.modelSub
						row := a.cmpGroupRow(gc, p, it, i == hi && !isOpen, isOpen)
						switch {
						case row.Clicked() && !isOpen:
							openSub(i, false)
							a.cmp.modelCoyote.noteTrigger(it.group, px, py, ptrOK)
						case row.Hovered() && !kbd:
							if a.cmp.modelSub == "" || isOpen || leave() {
								if !isOpen {
									openSub(i, false)
								}
								a.cmp.modelCoyote.noteTrigger(it.group, px, py, ptrOK)
							}
							for j, s := range sel {
								if s == i && a.cmp.modelHi != j {
									a.cmp.modelHi = j
								}
							}
						}
					})
					if it.group == a.cmp.modelSub {
						subAnchor, subItem = col, it
					}
					return
				}
				sec := "p:"
				if it.fav {
					sec = "f:"
				}
				rc := c.Key(sec + it.m.Key())
				ui.Column(rc).FillWidth().Padding(top, 3.25, bottom, 3.25).Children(func() {
					row := a.cmpModelRow(rc, p, key, it, it.m.Key() == cur, i == hi && !a.cmp.modelInSub)
					if row.Hovered() && !kbd {
						leave()
						for j, s := range sel {
							if s == i && a.cmp.modelHi != j {
								a.cmp.modelHi = j
							}
						}
					}
				})
			}).Height(listH).FillWidth()
			// One menu of models: the group open now, beside its row while
			// the list shows it (a group opened from none plays its enter).
			subOn := subItem.group != "" && subItem.group == a.cmp.modelSub && subAnchor.Valid()
			a.cmp.modelSubPres.shown(subOn)
			if subOn {
				a.cmpModelSub(c, p, subAnchor, key, cur, subItem)
			}
		})
	})
	if open && !shown {
		a.cmp.modelOpen = false
	}
}

// cmpGroupRow is a group's row (cmpCascade): its logo, its name and the
// chevron of the models it opens beside it, the check where the selected
// model is among them. Leading logos line up on the same left axis as
// search and provider headers (Discord: Shovelry).
func (a *App) cmpGroupRow(c *ui.Context, p *theme.Palette, it cmpModelItem, highlighted, open bool) ui.Element {
	outer := ui.ButtonBase(c).Padding(1, 0).Label(it.header).Justify(ui.Start).AlignItems(ui.Stretch)
	outer.Children(func() {
		inner := ui.Row(c).Grow(1).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).AlignItems(ui.Center)
		if strings.Contains(it.group, "\x00") {
			// A router's vendor group sits nested under its provider header.
			inner.Padding(4.875, 6.5, 4.875, 6.5+19.5)
		}
		if highlighted || open {
			inner.Background(p.Muted.Alpha(0.5))
		}
		inner.Children(func() {
			cmpGroupLogo(c, p, it, 13)
			ui.Text(c, it.header).FontSize(textSm).LineHeight(lhSm).TextColor(p.PopoverForeground).
				MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			if it.hasCur {
				ui.Icon(c, luCheck).Size(13, 13).TextColor(p.PopoverForeground).Shrink(0)
			}
			ui.Icon(c, luChevronRight).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
		})
	})
	return outer
}

func cmpModelRowH(m *api.CmpModel) float32 {
	if monkModelDesc(m) != "" {
		return 64
	}
	return 46
}

func cmpModelListH(items []cmpModelItem) float32 {
	total := float32(6.5)
	for _, it := range items {
		switch {
		case it.m != nil:
			total += cmpModelRowH(it.m)
		case it.group != "":
			total += 29
		default:
			total += 27
		}
	}
	return min(total, 300)
}

func cmpModelSubH(ms []*api.CmpModel) float32 {
	total := float32(6.5)
	for _, m := range ms {
		total += cmpModelRowH(m)
	}
	return min(total, 300)
}

// cmpGroupLogo is a provider's logo, or a vendor's brand where there is one.
func cmpGroupLogo(c *ui.Context, p *theme.Palette, it cmpModelItem, size float32) {
	switch {
	case it.brand != "" && provBrand(it.brand) != nil:
		ui.Icon(c, provBrand(it.brand)).Size(size, size).Shrink(0).TextColor(p.MutedForeground)
	case it.ptype != "":
		provLogo(c, p, it.ptype, it.picon, size, p.MutedForeground)
	default:
		ui.Box(c).Size(size, size).Shrink(0)
	}
}

// cmpModelSub is the open group's models, beside its row: the picker's
// rows, star and all, in a menu of their own that opens as the picker
// does (menuPop) and goes at once when another group takes its place.
func (a *App) cmpModelSub(c *ui.Context, p *theme.Palette, anchor ui.Element, key, cur string, it cmpModelItem) {
	ms := it.gms
	open := true
	panel := ui.PopoverBase(c.Key("model-sub"), anchor, &open, func(panel ui.Element) {
		// Its first row lined up with the group's (the list's p-1 and the edge).
		panel.AttachTo(anchor, ui.AnchorTopEnd, ui.AnchorTopStart).Margin(-4.25, 0, 0, 0).MarginStart(4)
		menuPanel(panel, p, 300).Padding(0)
		a.cmp.modelSubPres.menuPop(panel, true, -slide, 0, 0, 0)
		a.cmp.modelSubRows = ms
		a.cmp.modelSubList.Key = func(i int) any {
			if i < len(a.cmp.modelSubRows) {
				return a.cmp.modelSubRows[i].Key()
			}
			return i
		}
		kbd := a.cmp.modelSubKbd
		a.cmp.modelSubKbd = false
		if kbd && a.cmp.modelSubHi >= 0 {
			a.cmp.modelSubList.ScrollIntoView(a.cmp.modelSubHi)
		}
		panel.Children(func() {
			listH := cmpModelSubH(ms)
			ui.List(c.Key("model-sub-list"), &a.cmp.modelSubList, len(ms), func(i int) {
				if i >= len(ms) {
					return
				}
				m := ms[i]
				top, bottom := float32(0), float32(0)
				if i == 0 {
					top = 3.25
				}
				if i == len(ms)-1 {
					bottom = 3.25
				}
				rc := c.Key("s:" + m.Key())
				ui.Column(rc).FillWidth().Padding(top, 3.25, bottom, 3.25).Children(func() {
					row := a.cmpModelRow(rc, p, key, cmpModelItem{m: m, starred: a.cmpIsFavorite(m.Key())}, m.Key() == cur, i == a.cmp.modelSubHi)
					if row.Hovered() && !kbd && a.cmp.modelSubHi != i {
						a.cmp.modelSubHi = i
					}
				})
			}).Height(listH).FillWidth()
		})
	})
	if b := panel.Bounds(); b.W > 0 {
		a.cmp.modelCoyote.subRect = b
	}
	if panel.Hovered() {
		a.cmp.modelCoyote.pendingDrop = false
	}
	if !open && a.cmp.modelSub == it.group {
		a.cmpCloseSub()
	}
}

func (a *App) cmpModelHeader(c *ui.Context, p *theme.Palette, it cmpModelItem) {
	var hdr ui.Element
	if it.pid != "" && strings.TrimSpace(a.cmp.modelQ) == "" {
		// A provider's header folds its models (Discord: lxcontract).
		b := ui.ButtonBase(c).Padding(4.875, 6.5).Radius(radiusSm).Justify(ui.Start).AlignItems(ui.Center).Label(it.header)
		if b.Clicked() {
			a.cmpToggleProvider(it.pid)
		}
		if b.Hovered() {
			b.Background(p.Muted.Alpha(0.5))
		}
		hdr = b
	} else {
		hdr = ui.Row(c).Padding(4.875, 6.5)
	}
	if it.vsub {
		// A vendor inside its router's models: under the provider, quieter.
		hdr.Padding(4.875, 6.5, 1.625, 6.5+19.5)
	}
	hdr.Children(func() {
		ui.Row(c).Height(16.5).Gap(6.5).Grow(1).AlignItems(ui.Center).Children(func() {
			switch {
			case it.fav:
				ui.Box(c).Size(13, 13).Padding(1.625).Shrink(0).Children(func() {
					ui.Icon(c, luStar).Size(9.75, 9.75).TextColor(p.MutedForeground)
				})
			case it.vsub:
				if it.brand != "" && provBrand(it.brand) != nil {
					ui.Icon(c, provBrand(it.brand)).Size(11.375, 11.375).Shrink(0).TextColor(p.MutedForeground.Alpha(0.8))
				}
			default:
				provLogo(c, p, it.ptype, it.picon, 13, p.MutedForeground)
			}
			wt := 500
			fg := p.MutedForeground
			if it.vsub {
				wt, fg = 400, p.MutedForeground.Alpha(0.8)
			}
			ui.Text(c, it.header).FontSize(textXs).LineHeight(lhXs).FontWeight(wt).TextColor(fg).Grow(1)
			if it.pid != "" && strings.TrimSpace(a.cmp.modelQ) == "" {
				ic := luChevronDown
				if it.collapsed {
					ic = luChevronRight
				}
				ui.Icon(c, ic).Size(12, 12).TextColor(p.MutedForeground).Shrink(0)
			}
		})
	})
}

// cmpModelRow is one model: check, label with the star, then the
// capability icons and the model id.
func (a *App) cmpModelRow(c *ui.Context, p *theme.Palette, key string, it cmpModelItem, selected, highlighted bool) ui.Element {
	m := it.m
	label := cmpModelLabel(m)
	outer := ui.ButtonBase(c).Padding(1, 0).Label(label).Justify(ui.Start).AlignItems(ui.Stretch)
	hovered := outer.Hovered()
	starClicked := false
	outer.Children(func() {
		inner := ui.Row(c).Grow(1).Gap(6.5).Padding(4.875, 6.5).Radius(radiusSm).AlignItems(ui.Start)
		switch {
		case highlighted:
			inner.Background(p.Muted.Alpha(0.5))
		case selected:
			inner.Background(p.Muted.Alpha(0.6))
		}
		inner.Children(func() {
			ck := ui.Icon(c, luCheck).Size(13, 13).TextColor(p.PopoverForeground).Shrink(0).Margin(1.625, 0, 0, 0)
			if !selected {
				ck.Opacity(0)
			}
			ui.Column(c).Gap(1.625).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.PopoverForeground).
						TextAlign(ui.Start).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
					monkModelTierBadge(c, p, m)
					tip := i18n.T("chat.modelPicker.favorite", "Add to favorites")
					if it.starred {
						tip = i18n.T("chat.modelPicker.unfavorite", "Remove from favorites")
					}
					sb := ui.ButtonBase(c).Padding(1.625).Radius(radiusXs).Shrink(0).Label(tip)
					fg := p.MutedForeground.Alpha(0.7)
					if it.starred {
						fg = p.MutedForeground
					}
					if sb.Hovered() {
						fg = p.Foreground
					}
					o := float32(0)
					if it.starred || hovered {
						o = 1
					}
					sb.Opacity(fadeValue(sb, cmpStarKey{}, o, hoverDuration)).Children(func() {
						ic := luStar
						if it.starred {
							ic = provStarFilled
						}
						ui.Icon(c, ic).Size(11.375, 11.375).TextColor(fg)
					})
					if sb.Clicked() {
						starClicked = true
						a.provToggleFavorite(m.Key())
					}
				})
				if d := monkModelDesc(m); d != "" {
					ui.Text(c, d).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(0.8)).MaxLines(1).Ellipsis("…")
				}
				ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
					cmpCapIcons(c, p, m.Capabilities)
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
						monkModelHealthDot(c, p, m)
						ui.Text(c, m.ID).Font(theme.FontMono).FontSize(11).LineHeight(20.0 / 14).
							TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
					})
				})
			})
		})
	})
	if outer.Clicked() && !starClicked {
		a.cmpPickModel(key, m.Key())
	}
	return outer
}

// cmpCapIcons is the model's capabilities: h-3 icons and its context
// window in muted, gap-1.5. getModelCapabilityIcons' scale-[0.75] h-2.5 at
// muted/40 and the id at muted/50 in 10px were too small and too faint to
// read (Discord: ndemonctur, 这个颜色淡而且字体小，都看不清).
func cmpCapIcons(c *ui.Context, p *theme.Palette, caps api.CmpCaps) {
	fg := p.MutedForeground
	ui.Row(c).Gap(4.875).AlignItems(ui.Center).Shrink(0).Children(func() {
		icon := func(ic *ui.SVG, tip string) {
			ui.Icon(c, ic).Size(9.75, 9.75).TextColor(fg).Tooltip(tip)
		}
		if caps.Vision {
			icon(luEye, "Vision")
		}
		if caps.FunctionCalling {
			icon(luWrench, "Tools")
		} else if caps.FunctionCallingViaXML {
			icon(cmpCodeXml, "Tools (via XML)")
		}
		if caps.Reasoning {
			icon(cmpBrain, "Reasoning")
		}
		if n := caps.ContextWindow; n > 0 {
			l := fmt.Sprintf("%dK", int(math.Round(float64(n)/1000)))
			if n >= 1000000 {
				l = fmt.Sprintf("%dM", int(math.Round(float64(n)/1000000)))
			}
			ui.Text(c, l).FontSize(10.5).FontWeight(500).LineHeight(1.25).TextColor(fg).Tooltip(fmt.Sprintf("%d tokens", n))
		}
	})
}

// cmpModelSectionStep is the highlight on the first model of the section
// (Favorites, then each provider) d sections from the one holding hi, an
// index into sel; it stays at the first or last section.
func cmpModelSectionStep(items []cmpModelItem, sel []int, hi, d int) int {
	if len(sel) == 0 {
		return 0
	}
	group := make([]int, len(sel)) // each selectable row's section
	g, j := -1, 0
	for i, it := range items {
		if it.cmpIsHeader() {
			g++
			continue
		}
		if j < len(sel) && sel[j] == i {
			group[j] = g
			j++
		}
	}
	want := group[min(max(hi, 0), len(sel)-1)] + d
	if want < group[0] {
		want = group[0]
	}
	if last := group[len(sel)-1]; want > last {
		want = last
	}
	// A folded provider's section has no rows: step on past it.
	for ; want >= group[0] && want <= group[len(sel)-1]; want += d {
		for j, gj := range group {
			if gj == want {
				return j
			}
		}
	}
	return hi
}
