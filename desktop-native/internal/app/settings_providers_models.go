package app

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// provModelsCfg picks the models section's pieces for one card variant:
// the four TSX copies differ in titles, spacing and which controls exist.
type provModelsCfg struct {
	title      string
	headerMb   float32
	fetch      bool
	manual     bool
	manualPh   string
	manualHint string
	search     bool // search box (predefined / custom)
	searchPh   string
	loading    string
	big        bool   // py-8 h-6 loader (else py-4 h-5 text-sm)
	showing    string // "showing N" key
	empty      bool   // noModelsAvailable block
	plugin     bool
}

// provFiltered is filteredModels: valid available models plus orphaned
// enabled ids, filtered by the search, enabled first then by id. An id
// stored twice is one row: Magpie listed a model that chats and draws twice
// under one id, and the two rows shared a key, so only one of them toggled
// (X: @iamforu_).
func (st *provState) provFiltered(prov *api.ProvConfig) []provModel {
	var out []provModel
	seen := map[string]bool{}
	for _, m := range prov.AvailableModels {
		if id := provMID(m); id != "" && !seen[id] {
			out = append(out, m)
			seen[id] = true
		}
	}
	enabled := map[string]bool{}
	for _, id := range prov.Models {
		enabled[id] = true
		if !seen[id] {
			out = append(out, provModel{"id": id, "name": id})
			seen[id] = true
		}
	}
	q := strings.ToLower(strings.TrimSpace(st.modelSearch))
	var res []provModel
	for _, m := range out {
		if modelMatch(q, provMID(m), provMName(m)) {
			res = append(res, m)
		}
	}
	snap := st.provSortSnap(prov.ID, seen, enabled)
	sort.SliceStable(res, func(i, j int) bool {
		a, b := provMID(res[i]), provMID(res[j])
		if fa, fb := snap.at[a], snap.at[b]; fa != fb {
			return fa
		}
		return provLocaleLess(a, b)
	})
	return res
}

// provSortAfresh drops the frozen order when the Providers page is
// entered again, so enabled models lead the list as it opens.
func (a *App) provSortAfresh(tab string) {
	if tab == "providers" {
		pageState[provState](&a.sw, "providers").sortAt = nil
	}
}

// provSortSnap is which of a provider's models were enabled when its
// card was opened, or when a model first showed (fetched, added by
// hand); the order follows it until the card is opened again.
type provSortSnap struct{ at map[string]bool }

func (st *provState) provSortSnap(id string, ids, enabled map[string]bool) *provSortSnap {
	if st.sortAt == nil {
		st.sortAt = map[string]*provSortSnap{}
	}
	snap := st.sortAt[id]
	if snap == nil {
		snap = &provSortSnap{at: make(map[string]bool, len(ids))}
		st.sortAt[id] = snap
	}
	for mid := range ids {
		if _, ok := snap.at[mid]; !ok {
			snap.at[mid] = enabled[mid]
		}
	}
	return snap
}

// provCapsFor is the availableModelsWithCapabilities entry for an id.
func (st *provState) provCapsFor(id, mid string) provModel {
	for _, m := range st.avail[id] {
		if provMID(m) == mid {
			return m
		}
	}
	return nil
}

// provModelsSection is one card's models block.
func (a *App) provModelsSection(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, cfg provModelsCfg) {
	id := prov.ID
	loading := st.loadingMod[id]
	merr, hasErr := st.modelsErr[id]
	has := len(prov.AvailableModels) > 0 || len(prov.Models) > 0
	// An ACP agent lists its models itself: with none yet, the card asks
	// it once, so a key pasted on Command Code is followed by its models
	// rather than an empty list behind a Fetch button (Discord: ndemonctur).
	if prov.Type == "acp" && prov.Enabled && cfg.fetch && !has && !loading && !hasErr && !st.acpAsked[id] {
		st.acpAsked[id] = true
		a.provFetchModels(st, id)
	}
	models := st.provFiltered(prov)
	ui.Column(c.Key("models-" + id)).Children(func() {
		ui.Row(c.Key("mh")).AlignItems(ui.Center).Justify(ui.SpaceBetween).Margin(0, 0, cfg.headerMb, 0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Shrink(1).MinWidth(0).Children(func() {
				sLabel(c, p, cfg.title)
				if cfg.plugin && len(prov.AvailableModels) > 0 {
					ui.Text(c, provT(cfg.showing, "num", len(models))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				}
			})
			if cfg.fetch && a.provFetchBtn(c, p, loading) {
				a.provFetchModels(st, id)
			}
		})
		if cfg.manual {
			a.provManualAdd(c, p, st, prov, cfg)
		}
		if cfg.plugin {
			a.provModelsLoading(c, p, cfg, loading)
			provModelsError(c, p, cfg, hasErr, merr)
			if has {
				provSearchBox(c, p, &st.modelSearch, cfg.searchPh).Margin(0, 0, sgListItemPad, 0)
			}
			switch {
			case !loading && len(prov.AvailableModels) > 0:
				ui.Row(c.Key("bulk")).Justify(ui.End).Margin(0, 0, sgIconX, 0).Children(func() {
					a.provBulkLinks(c, p, st, prov, models)
				})
				a.provModelList(c, p, st, prov, models, false)
			case !loading && !hasErr:
				ui.Text(c, provT("settings.providersUi.noModelsConnectFirst")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
			return
		}
		if cfg.search && has {
			provSearchBox(c, p, &st.modelSearch, cfg.searchPh).Margin(0, 0, sgListItemPad, 0)
		}
		a.provModelsLoading(c, p, cfg, loading)
		provModelsError(c, p, cfg, hasErr, merr)
		if !loading && has {
			ui.Column(c.Key("list")).Gap(sgIconX).Children(func() {
				ui.Row(c.Key("showing")).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgIconX).Children(func() {
					ui.Text(c, provT(cfg.showing, "num", len(models))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(1)
					a.provBulkLinks(c, p, st, prov, models)
				})
				a.provModelList(c, p, st, prov, models, true)
			})
		}
		if cfg.empty && !loading && !has && !hasErr {
			ui.Column(c.Key("empty")).Padding(sgEmptyPadY, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, provT("settings.providersUi.noModelsAvailable")).FontSize(textBody).LineHeight(lhSm).TextColor(p.MutedForeground)
				ui.Text(c, provT("settings.providersUi.checkApiKeyHint")).Margin(sgTextY, 0, 0, 0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		}
	})
}

// provBulkLinks is the Select all · Invert pair over the shown models.
func (a *App) provBulkLinks(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, models []provModel) {
	if len(models) == 0 {
		return
	}
	id := prov.ID
	ui.Row(c.Key("bulk-links")).AlignItems(ui.Center).Gap(sgListItemPad).Shrink(0).Children(func() {
		ui.Box(c.Key("b-all")).Children(func() {
			if provTextLink(c, p, provT("settings.providersUi.selectAllModels"), false).Clicked() {
				a.provBulkModels(st, id, models, false)
			}
		})
		ui.Box(c.Key("b-inv")).Children(func() {
			if provTextLink(c, p, provT("settings.providersUi.invertModels"), false).Clicked() {
				a.provBulkModels(st, id, models, true)
			}
		})
	})
}

// provFetchBtn is the outline sm Fetch button (Download / spinning Loader2).
func (a *App) provFetchBtn(c *ui.Context, p *theme.Palette, loading bool) bool {
	icon := siProvDownload
	if loading {
		icon = siProvLoader2
	}
	b := mgBtn(c.Key("fetch"), p, btnOpt{V: btnOutline, Sm: true, Icon: icon, Spin: loading,
		Label: provT("settings.providersUi.fetch"), Disabled: loading})
	return b.Clicked() && !loading
}

// provSearchBox is the relative Search-icon Input (pl-10).
func provSearchBox(c *ui.Context, p *theme.Palette, v *string, ph string) ui.Element {
	box := ui.Box(c.Key("msearch"))
	box.Children(func() {
		provInput(c, p, v, ph).Padding(sgTextY, sgListItemPad, sgTextY, sgSearchInsetX)
		ui.Icon(c, siProvSearch).Size(13, 13).TextColor(ui.Hex("#99a1af")).Absolute().Left(9.75).Top(8.125).PassThrough()
	})
	return box
}

func (a *App) provModelsLoading(c *ui.Context, p *theme.Palette, cfg provModelsCfg, loading bool) {
	if !loading {
		return
	}
	py, sz, fs := float32(13), float32(16.25), float32(textSm)
	if cfg.big {
		py, sz, fs = 26, 19.5, textBody
	}
	row := ui.Row(c.Key("loading")).Padding(py, 0).Justify(ui.Center).AlignItems(ui.Center).Gap(sgIconX)
	row.Children(func() {
		provSpinner(c, row, siProvRefreshCw, sz, ui.Hex("#99a1af"))
		ui.Text(c, cfg.loading).FontSize(fs).LineHeight(lhSm).TextColor(spGray600)
	})
}

func provModelsError(c *ui.Context, p *theme.Palette, cfg provModelsCfg, has bool, e provModelsErr) {
	if !has {
		return
	}
	py := float32(6.5)
	if cfg.big {
		py = 13
	}
	ui.Column(c.Key("merr")).Padding(py, 0).Children(func() {
		ui.Text(c, provT("settings.providersUi.errorLabel")+" "+e.msg).FontSize(textSm).LineHeight(lhSm).TextColor(spRed600).Wrap()
		if e.details != "" {
			ui.Text(c, e.details).Margin(sgTextY, 0, 0, 0).FontSize(textXs).LineHeight(lhXs).TextColor(spRed500).Wrap()
		}
	})
}

// provManualAdd is the id / display name / Add row (mb-3) and its hint.
func (a *App) provManualAdd(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, cfg provModelsCfg) {
	id := prov.ID
	in := st.manual[id]
	if in == nil {
		in = &[2]string{}
		st.manual[id] = in
	}
	ui.Column(c.Key("manual")).Margin(0, 0, sgListItemPad, 0).Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			e1 := provInput(c.Key("mid"), p, &in[0], cfg.manualPh).Grow(1).Basis(0).MinWidth(0)
			e2 := provInput(c.Key("mname"), p, &in[1], provT("settings.providersUi.displayNamePlaceholder")).Grow(1).Basis(0).MinWidth(0)
			empty := strings.TrimSpace(in[0]) == ""
			add := provIconBtn(c.Key("madd"), p, siProvPlus, 13, "", provT("settings.providersUi.add"), false, empty, 0, swControlH)
			if empty {
				add.Opacity(0.5)
			}
			if e1.Submitted() || e2.Submitted() || (add.Clicked() && !empty) {
				a.provAddManual(st, id)
			}
		})
		provHintText(c, p, cfg.manualHint)
	})
}

// provAddManual is handleAddManualModel.
func (a *App) provAddManual(st *provState, id string) {
	in := st.manual[id]
	prov := st.byID(id)
	if in == nil || prov == nil {
		return
	}
	mid := strings.TrimSpace(in[0])
	name := strings.TrimSpace(in[1])
	if name == "" {
		name = mid
	}
	if mid == "" {
		return
	}
	for _, m := range prov.AvailableModels {
		if provMID(m) == mid {
			*in = [2]string{}
			return
		}
	}
	list := append(append([]map[string]any{}, prov.AvailableModels...), map[string]any{"id": mid, "name": name, "isManual": true})
	if a.client == nil {
		return
	}
	client := a.client
	// Optimistic, so a second edit made before this one's reply builds on
	// it instead of writing a list without it (after T3Code #36906); a
	// failure takes back only this model, and the draft stays.
	prov.AvailableModels = list
	go func() {
		_, err := client.ProvUpdate(a.ctx, id, map[string]any{"availableModels": list})
		a.update(func() {
			if err != nil {
				if x := st.byID(id); x != nil {
					var back []map[string]any
					for _, m := range x.AvailableModels {
						if provMID(m) != mid {
							back = append(back, m)
						}
					}
					x.AvailableModels = back
				}
				return
			}
			st.avail[id] = append(st.avail[id], provModel{"id": mid, "name": name, "capabilities": map[string]any{}, "isManual": true})
			*in = [2]string{}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provDeleteManual is handleDeleteManualModel.
func (a *App) provDeleteManual(st *provState, id, mid string) {
	prov := st.byID(id)
	if prov == nil || a.client == nil {
		return
	}
	if m := st.provCapsFor(id, mid); m == nil || !provBool(m["isManual"]) {
		return
	}
	var list []map[string]any
	var removed map[string]any
	for _, m := range prov.AvailableModels {
		if provMID(m) != mid {
			list = append(list, m)
		} else {
			removed = m
		}
	}
	if list == nil {
		list = []map[string]any{}
	}
	enabled := []string{}
	for _, x := range prov.Models {
		if x != mid {
			enabled = append(enabled, x)
		}
	}
	client := a.client
	wasOn := len(enabled) != len(prov.Models)
	prov.AvailableModels, prov.Models = list, enabled // optimistic, as provAddManual
	go func() {
		_, err := client.ProvUpdate(a.ctx, id, map[string]any{"availableModels": list, "models": enabled})
		a.update(func() {
			if err != nil {
				if x := st.byID(id); x != nil && removed != nil {
					x.AvailableModels = append(x.AvailableModels, removed)
					if wasOn {
						x.Models = append(x.Models, mid)
					}
				}
				return
			}
			var av []provModel
			for _, m := range st.avail[id] {
				if provMID(m) != mid {
					av = append(av, m)
				}
			}
			st.avail[id] = av
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provToggleModel is handleModelToggle: optimistic, then
// updateProviderModels(id, models), reverted on failure.
func (a *App) provToggleModel(st *provState, id, mid string, on bool) {
	prov := st.byID(id)
	if prov == nil || a.client == nil {
		return
	}
	var models []string
	has := false
	for _, x := range prov.Models {
		if x == mid {
			has = true
			if on {
				models = append(models, x)
			}
			continue
		}
		models = append(models, x)
	}
	if on && !has {
		models = append(models, mid)
	}
	a.provSetModels(st, id, models)
}

// provBulkModels is the list's Select all / Invert: over the models the
// search shows, Select all enables every one and Invert flips each; models
// the search hides keep their state. (Discord: Lifesign)
func (a *App) provBulkModels(st *provState, id string, shown []provModel, invert bool) {
	prov := st.byID(id)
	if prov == nil {
		return
	}
	a.provSetModels(st, id, provBulkModelIDs(prov.Models, shown, invert))
}

// provBulkModelIDs is provBulkModels' new enabled list: the enabled ids in
// their order, minus the shown ones Invert turns off, then the shown ones
// turned on in list order.
func provBulkModelIDs(enabled []string, shown []provModel, invert bool) []string {
	vis := map[string]bool{}
	for _, m := range shown {
		vis[provMID(m)] = true
	}
	was := map[string]bool{}
	out := []string{}
	for _, x := range enabled {
		was[x] = true
		if invert && vis[x] {
			continue
		}
		out = append(out, x)
	}
	for _, m := range shown {
		if mid := provMID(m); mid != "" && !was[mid] {
			out = append(out, mid)
			was[mid] = true
		}
	}
	return out
}

// provSetModels saves a provider's enabled models: optimistic, then
// updateProviderModels(id, models), reverted on failure.
func (a *App) provSetModels(st *provState, id string, models []string) {
	prov := st.byID(id)
	if prov == nil || a.client == nil {
		return
	}
	if models == nil {
		models = []string{}
	}
	prev := prov.Models
	prov.Models = models
	st.updating[id] = time.Now().Add(2 * time.Second)
	client := a.client
	go func() {
		_, err := client.ProvUpdateModels(a.ctx, id, models, nil)
		a.update(func() {
			delete(st.updating, id)
			if err != nil {
				if x := st.byID(id); x != nil {
					x.Models = prev
				}
				return
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provFetchModels is fetchProviderModels.
func (a *App) provFetchModels(st *provState, id string) {
	if a.client == nil {
		return
	}
	st.loadingMod[id] = true
	delete(st.modelsErr, id)
	client := a.client
	go func() {
		r, err := client.ProvFetchModels(a.ctx, id)
		a.update(func() {
			st.loadingMod[id] = false
			if err != nil {
				e := provModelsErr{msg: err.Error()}
				var pe *api.ProvError
				if errors.As(err, &pe) {
					e.msg, e.details = pe.Message, pe.Details
				}
				if e.msg == "" {
					e.msg = provT("settings.providersUi.fetchModelsFailed")
				}
				st.modelsErr[id] = e
				return
			}
			if r.Warning != "" {
				a.showToast(r.Warning)
			}
			var ms []provModel
			if r.Models != nil {
				for _, m := range r.Models {
					ms = append(ms, provModel(m))
				}
			} else {
				for _, item := range r.Data {
					d, name := a2ModelIDName(item) // a2_settings.go: extractModelId
					ms = append(ms, provModel{"id": d, "name": name, "capabilities": map[string]any{}, "isManual": false})
				}
			}
			avail := make([]map[string]any, 0, len(ms))
			for _, m := range ms {
				avail = append(avail, map[string]any{"id": provMID(m), "name": provMName(m), "isManual": provBool(m["isManual"])})
			}
			x := st.byID(id)
			if x != nil {
				x.AvailableModels = avail
			}
			st.avail[id] = ms
			st.avail[id+"\x00fetched"] = nil
			// An ACP agent's list is the agent's own few models: with none
			// switched on yet, all of them go on, so the chat's model menu
			// has the agent's models without ticking each (Discord: ndemonctur).
			if x != nil && x.Type == "acp" && len(x.Models) == 0 && len(ms) > 0 {
				a.provSetModels(st, id, provBulkModelIDs(nil, ms, false))
				return
			}
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// ---- VirtualModelsList ----

// provModelList is VirtualModelsList: a bordered scroll of 48-tall rows;
// a row off screen keeps its height and skips its content.
func (a *App) provModelList(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, models []provModel, options bool) {
	_, wh := c.Size()
	maxH := wh - 520
	if maxH < 208 {
		maxH = 208
	}
	id := prov.ID
	enabled := map[string]bool{}
	for _, x := range prov.Models {
		enabled[x] = true
	}
	ui.Scroll(c.Key("vlist-"+id)).MaxHeight(maxH).Radius(swCardRadius).Border(1, p.Border).Children(func() {
		ui.Column(c).Children(func() {
			for i, m := range models {
				mid := provMID(m)
				row := ui.Row(c.Key("row-"+mid)).Height(48).Padding(sgIconX, sgListItemPad).Gap(sgCardListGap).AlignItems(ui.Center)
				if i < len(models)-1 {
					row.BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
				}
				hov := row.Hovered()
				if hov {
					row.Background(rowHover(p))
				}
				if !row.InView() {
					row.Children(func() {})
					continue
				}
				m := m
				row.Children(func() { a.provModelRow(c, p, st, prov, m, mid, enabled[mid], hov, options) })
			}
		})
	})
}

func (a *App) provModelRow(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig, m provModel, mid string, on, hov, options bool) {
	id := prov.ID
	caps := st.provCapsFor(id, mid)
	manual := caps != nil && provBool(caps["isManual"])
	var badges []provCapBadge
	if caps != nil {
		badges = provCapBadges(provMap(caps["capabilities"]))
	}
	ui.Column(c).Grow(1).MinWidth(0).Gap(sgTextY).Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
			name := provDisplayName(m)
			label := ui.Text(c, name).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
			if name != mid {
				label.Tooltip(mid)
			}
			if manual {
				ui.Box(c).Shrink(0).Height(13).Padding(0, sgTextY).Radius(999).Border(1, p.Border).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, provT("settings.providersUi.manualBadge")).FontSize(10).FontWeight(600).LineHeight(1).TextColor(p.Foreground)
				})
			}
		})
		ui.Row(c).Gap(sgTight).AlignItems(ui.Center).Children(func() {
			for _, b := range badges {
				if b.key == "context" {
					ui.Text(c.Key(b.key), b.label).FontSize(10).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(0.7)).Tooltip(b.tooltip)
				} else if b.icon != nil {
					ui.Icon(c.Key(b.key), b.icon).Size(9.75, 9.75).TextColor(p.MutedForeground.Alpha(0.7)).Tooltip(b.tooltip)
				}
			}
			ui.Box(c).Grow(1)
			ui.Text(c, mid).Font(theme.FontMono).FontSize(10).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(0.5)).MaxLines(1).Shrink(1)
		})
	})
	ui.Row(c).Shrink(0).Gap(sgTextY).AlignItems(ui.Center).Children(func() {
		fav := id + ":" + mid
		starred := false
		for _, f := range a.favoriteModel {
			if f == fav {
				starred = true
			}
		}
		tip := provT("chat.modelPicker.favorite")
		if starred {
			tip = provT("chat.modelPicker.unfavorite")
		}
		star := ui.ButtonBase(c.Key("star")).Size(19.5, 19.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(tip).Tooltip(tip)
		sh := star.Hovered()
		if sh {
			star.Background(rowHover(p))
		}
		if !starred && !hov {
			star.Opacity(0)
		}
		star.Children(func() {
			col := p.MutedForeground
			if sh {
				col = p.Foreground
			}
			ic := siProvStar
			if starred {
				ic = provStarFilled
			}
			ui.Icon(c, ic).Size(11.375, 11.375).TextColor(col)
		})
		if star.Clicked() {
			a.provToggleFavorite(fav)
		}
		if provRowIcon(c.Key("opts"), p, siProvSettings2, provT("settings.providersUi.providerOptionsTooltip"), false).Clicked() {
			a.provOpenOptions(st, id, m)
		}
		if manual && options && provRowIcon(c.Key("del"), p, siProvTrash2, "", true).Clicked() {
			a.provDeleteManual(st, id, mid)
		}
		if sSwitch(c.Key("sw"), p, mid, on) {
			a.provToggleModel(st, id, mid, !on)
		}
	})
}

// provRowIcon is a h-6 w-6 ghost icon button (text-muted-foreground,
// hover:text-foreground or hover:text-destructive).
func provRowIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG, tip string, destructive bool) ui.Element {
	b := ui.ButtonBase(c).Size(19.5, 19.5).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(tip)
	if tip != "" {
		b.Tooltip(tip)
	}
	h := b.Hovered()
	if h {
		b.Background(rowHover(p))
	}
	return b.Children(func() {
		col := p.MutedForeground
		if h {
			col = p.Foreground
			if destructive {
				col = p.Destructive
			}
		}
		ui.Icon(c, icon).Size(11.375, 11.375).TextColor(col)
	})
}

// provToggleFavorite is useFavoriteModels().toggleFavorite.
func (a *App) provToggleFavorite(v string) {
	var out []string
	found := false
	for _, f := range a.favoriteModel {
		if f == v {
			found = true
			continue
		}
		out = append(out, f)
	}
	if !found {
		out = append(out, v)
	}
	if out == nil {
		out = []string{}
	}
	a.favoriteModel = out
	if a.client == nil {
		return
	}
	client := a.client
	go func() { _ = client.UpdateSettings(a.ctx, map[string]any{"favoriteModels": out}) }()
}

// ---- Model options dialog ----

var (
	provPricingKeys    = []string{"input", "output", "cacheRead", "cacheWrite"}
	provLevels         = []string{"low", "medium", "high", "xhigh", "max"}
	provLevelOrder     = []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	provLevelLabels    = map[string]string{"low": "Low", "medium": "Medium", "high": "High", "xhigh": "XHigh", "max": "Max", "ultra": "Ultra", "persistent": "Persistent"}
	provStandardLevels = []string{"low", "medium", "high", "xhigh"}
	provCapBoolKeys    = []string{"vision", "imageOutput", "functionCalling", "reasoning", "embedding"}
)

// provOptsDlg is the model options dialog's state.
type provOptsDlg struct {
	open       bool
	pres       presence
	providerID string
	model      provModel
	json       string
	headers    string
	extraBody  string
	imageMode  string
	err        string
	caps       map[string]any // editingCapabilities
	auto       map[string]any // autoDetectedCapabilities
	base       map[string]any // caps as shown before any edit
	reset      bool           // Reset to Default: Save drops the stored overrides
	ctxText    string
	maxText    string
	priceText  map[string]string
}

func provIdx(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}

// provNormLevels is normalizeLevels against allowed (defaults to provLevelOrder).
func provNormLevels(v any) []string {
	return provNormLevelsIn(v, provLevelOrder)
}

func provNormLevelsIn(v any, allowed []string) []string {
	var raw []string
	switch x := v.(type) {
	case []string:
		raw = x
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				raw = append(raw, s)
			}
		}
	}
	var out []string
	for _, l := range allowed {
		if provIdx(raw, l) >= 0 {
			out = append(out, l)
		}
	}
	return out
}

// configurableLevels returns the standard five levels plus any model-declared
// extra levels (ultra, persistent) so models that don't support them never show them.
func (d *provOptsDlg) configurableLevels() []string {
	auto := provNormLevels(d.auto["reasoningLevels"])
	caps := provNormLevels(d.caps["reasoningLevels"])
	var out []string
	for _, l := range provLevelOrder {
		if provIdx(provLevels, l) >= 0 || provIdx(auto, l) >= 0 || provIdx(caps, l) >= 0 {
			out = append(out, l)
		}
	}
	return out
}

func provSameLevels(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// provSnapLevel is snapReasoningLevel.
func provSnapLevel(req string, levels []string) string {
	var listed []string
	for _, l := range levels {
		if provIdx(provLevelOrder, l) >= 0 {
			listed = append(listed, l)
		}
	}
	want := provIdx(provLevelOrder, req)
	if len(listed) == 0 || provIdx(listed, req) >= 0 || want < 0 {
		return req
	}
	abs := func(x int) int {
		if x < 0 {
			return -x
		}
		return x
	}
	best := listed[0]
	for _, l := range listed {
		d := abs(provIdx(provLevelOrder, l) - want)
		bd := abs(provIdx(provLevelOrder, best) - want)
		if d < bd || (d == bd && provIdx(provLevelOrder, l) > provIdx(provLevelOrder, best)) {
			best = l
		}
	}
	return best
}

func (d *provOptsDlg) autoLevels() []string {
	if l := provNormLevelsIn(d.auto["reasoningLevels"], d.configurableLevels()); len(l) > 0 {
		return l
	}
	return provStandardLevels
}

func (d *provOptsDlg) editLevels() []string {
	if l := provNormLevelsIn(d.caps["reasoningLevels"], d.configurableLevels()); len(l) > 0 {
		return l
	}
	return d.autoLevels()
}

// provEq is JS !== for the JSON values the dialog compares.
func provEq(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	return false
}

func (d *provOptsDlg) price(m map[string]any, k string) any {
	return provMap(m["pricing"])[k]
}

// syncTexts puts the number fields' text from caps.
func (d *provOptsDlg) syncTexts() {
	num := func(v any) string {
		if f, ok := v.(float64); ok && f != 0 {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return ""
	}
	d.ctxText = num(d.caps["contextWindow"])
	d.maxText = num(d.caps["maxOutputTokens"])
	d.priceText = map[string]string{}
	for _, k := range provPricingKeys {
		if f, ok := d.price(d.caps, k).(float64); ok {
			d.priceText[k] = strconv.FormatFloat(f, 'f', -1, 64)
		}
	}
}

func provCopyMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if mm, ok := v.(map[string]any); ok {
			v = provCopyMap(mm)
		}
		out[k] = v
	}
	return out
}

// overrides is stored (the model's capabilityOverrides) with the user's
// edits applied. A value that wasn't edited is left as stored, never saved
// for differing from the detected one: a limit the gateway reports would
// become the user's (#198). One edited to nothing, or to the detected
// value, drops its override.
func (d *provOptsDlg) overrides(stored map[string]any) map[string]any {
	over := provCopyMap(stored)
	if d.reset {
		over = map[string]any{}
	}
	apply := func(m map[string]any, k string, v, base, auto any) {
		switch {
		case provEq(v, base):
		case v == nil || provEq(v, auto):
			delete(m, k)
		default:
			m[k] = v
		}
	}
	for _, k := range append(append([]string{}, provCapBoolKeys...), "contextWindow", "maxOutputTokens") {
		apply(over, k, d.caps[k], d.base[k], d.auto[k])
	}
	pricing := provCopyMap(provMap(over["pricing"]))
	for _, k := range provPricingKeys {
		apply(pricing, k, d.price(d.caps, k), d.price(d.base, k), d.price(d.auto, k))
	}
	if len(pricing) > 0 {
		over["pricing"] = pricing
	} else {
		delete(over, "pricing")
	}
	if !provEq(d.caps["reasoning"], d.base["reasoning"]) || !provSameLevels(provNormLevels(d.caps["reasoningLevels"]), provNormLevels(d.base["reasoningLevels"])) {
		if provBool(d.caps["reasoning"]) && !provSameLevels(d.editLevels(), d.autoLevels()) {
			over["reasoningLevels"] = d.editLevels()
		} else {
			delete(over, "reasoningLevels")
		}
	}
	return over
}

// provOpenOptions is handleEditModelOptions.
func (a *App) provOpenOptions(st *provState, id string, model provModel) {
	d := &st.opts
	prov := st.byID(id)
	mid := provMID(model)
	*d = provOptsDlg{open: true, pres: d.pres, providerID: id, model: model, imageMode: "inherit"}
	var am map[string]any
	if prov != nil {
		for _, m := range prov.AvailableModels {
			if provMID(m) == mid {
				am = m
			}
		}
	}
	opts := provMap(am["providerOptions"])
	if opts == nil {
		opts = provMap(model["providerOptions"])
	}
	d.json = "{\n  \n}"
	if opts != nil {
		if b, err := json.MarshalIndent(opts, "", "  "); err == nil {
			d.json = string(b)
		}
	}
	if s, ok := am["customHeaders"].(string); ok {
		d.headers = s
	}
	if s, ok := am["extraBody"].(string); ok {
		d.extraBody = s
	}
	if s, ok := am["imageGenerationMode"].(string); ok && s != "" {
		d.imageMode = s
	}
	apply := func(mc provModel) {
		d.auto = provCopyMap(provMap(mc["autoDetectedCapabilities"]))
		d.caps = provCopyMap(provMap(mc["capabilities"]))
		// A list seeded from the stored record, or fetched before an
		// override was written elsewhere, doesn't have the overrides in it.
		for k, v := range provCopyMap(provMap(am["capabilityOverrides"])) {
			if pr := provMap(v); k == "pricing" && pr != nil {
				all := provCopyMap(provMap(d.caps[k]))
				for pk, pv := range pr {
					all[pk] = pv
				}
				v = all
			}
			d.caps[k] = v
		}
		d.base, d.reset = provCopyMap(d.caps), false
		d.syncTexts()
	}
	mc := st.provCapsFor(id, mid)
	apply(mc)
	if len(provMap(mc["autoDetectedCapabilities"])) > 0 || a.client == nil {
		return
	}
	client := a.client
	go func() {
		r, err := client.ProvModels(a.ctx, id)
		a.update(func() {
			if err != nil || r == nil || !d.open || d.providerID != id || provMID(d.model) != mid {
				return
			}
			for _, m := range r.Models {
				if provMID(m) != mid || len(provMap(m["autoDetectedCapabilities"])) == 0 {
					continue
				}
				for i, x := range st.avail[id] {
					if provMID(x) == mid {
						nx := provModel{}
						for k, v := range x {
							nx[k] = v
						}
						nx["autoDetectedCapabilities"] = m["autoDetectedCapabilities"]
						if m["capabilities"] != nil {
							nx["capabilities"] = m["capabilities"]
						}
						st.avail[id][i] = nx
					}
				}
				apply(provModel(m))
			}
		})
	}()
}

// provJSONObject validates an optional JSON object field.
func provJSONObject(s string) (map[string]any, bool, error) {
	t := strings.TrimSpace(s)
	if t == "" || t == "{}" || t == "{\n  \n}" {
		return nil, false, nil
	}
	var v any
	if err := json.Unmarshal([]byte(t), &v); err != nil {
		return nil, true, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, true, errors.New("not an object")
	}
	return m, true, nil
}

// provSaveOptions is handleSaveModelOptions.
func (a *App) provSaveOptions(st *provState) {
	d := &st.opts
	var parsed map[string]any
	if s := strings.TrimSpace(d.json); s != "" && s != "{}" && s != "{\n  \n}" {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			d.err = provT("settings.providersUi.invalidJson")
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			d.err = provT("settings.providersUi.providerOptionsMustBeObject")
			return
		}
		parsed = m
	}
	var headers, extra any
	if m, has, err := provJSONObject(d.headers); has {
		if err != nil {
			var se *json.SyntaxError
			if errors.As(err, &se) {
				d.err = provT("settings.providersUi.invalidJsonHeaders")
			} else {
				d.err = provT("settings.providersUi.customHeadersMustBeObject")
			}
			return
		}
		b, _ := json.Marshal(m)
		headers = string(b)
	}
	if m, has, err := provJSONObject(d.extraBody); has {
		if err != nil {
			var se *json.SyntaxError
			if errors.As(err, &se) {
				d.err = provT("settings.providersUi.invalidJsonExtraBody")
			} else {
				d.err = provT("settings.providersUi.extraBodyMustBeObject")
			}
			return
		}
		b, _ := json.Marshal(m)
		extra = string(b)
	}
	id := d.providerID
	prov := st.byID(id)
	if prov == nil {
		return
	}
	mid := provMID(d.model)
	var mode any
	if d.imageMode != "inherit" {
		mode = d.imageMode
	}
	edit := func(m map[string]any) map[string]any {
		nm := map[string]any{}
		for k, v := range m {
			nm[k] = v
		}
		if parsed != nil {
			nm["providerOptions"] = parsed
		} else {
			delete(nm, "providerOptions")
		}
		nm["capabilityOverrides"] = nil
		if over := d.overrides(provMap(m["capabilityOverrides"])); len(over) > 0 {
			nm["capabilityOverrides"] = over
		}
		nm["customHeaders"] = headers
		nm["extraBody"] = extra
		nm["imageGenerationMode"] = mode
		delete(nm, "capabilities")
		return nm
	}
	updated := make([]map[string]any, 0, len(prov.AvailableModels)+1)
	found := false
	for _, m := range prov.AvailableModels {
		if provMID(m) == mid {
			m, found = edit(m), true
		}
		updated = append(updated, m)
	}
	if !found {
		// An enabled model the stored list lacks (a refetch keeps only the
		// models the provider lists, and manual ones): its options need an
		// entry to live in, kept as manual so the next refetch keeps it too.
		// Without one the dialog closed on Save and nothing was saved.
		name := provMName(d.model)
		if name == "" {
			name = mid
		}
		updated = append(updated, edit(map[string]any{"id": mid, "name": name, "isManual": true}))
	}
	inAvail := false
	for i, x := range st.avail[id] {
		if provMID(x) == mid {
			nx := provModel{}
			for k, v := range x {
				nx[k] = v
			}
			nx["capabilities"] = provCopyMap(d.caps)
			st.avail[id][i] = nx
			inAvail = true
		}
	}
	if !inAvail && !found {
		st.avail[id] = append(st.avail[id], provModel{"id": mid, "name": provMName(d.model), "capabilities": provCopyMap(d.caps), "isManual": true})
	}
	prov.AvailableModels = updated
	if a.client == nil {
		return
	}
	models := prov.Models
	client := a.client
	go func() {
		_, err := client.ProvUpdateModels(a.ctx, id, models, updated)
		a.update(func() {
			if err != nil {
				d.err = provT("settings.providersUi.saveOptionsFailed")
				return
			}
			d.open = false
			a.provLoad(st)
			a.provModelsChanged()
		})
	}()
}

// provOptionsDialog is the Model Options Dialog (max-w-lg).
func (a *App) provOptionsDialog(c *ui.Context, p *theme.Palette, st *provState) {
	d := &st.opts
	if d.caps == nil && !d.open {
		return
	}
	prov := st.byID(d.providerID)
	ptype := ""
	if prov != nil {
		ptype = prov.Type
	}
	a.provDialog(c, p, "prov-options", &d.pres, &d.open, 416, func() {
		provDialogTitle(c, p, siProvSettings2, provT("settings.providersUi.modelOptions"))
	}, func() {
		ui.Column(c.Key("opts-body")).Padding(0, sgDialogPad, sgDialogPad, sgDialogPad).Gap(sgCardGap).Children(func() {
			ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, provT("settings.providersUi.configureOptionsFor")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				ui.Box(c).Padding(0, sgTextY).Radius(radiusXs).Background(p.Muted).Children(func() {
					ui.Text(c, provMID(d.model)).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
				})
			})
			a.provOptsCaps(c, p, d)
			if provBool(d.caps["imageOutput"]) {
				ui.Column(c.Key("imgmode")).Gap(sgIconX).Children(func() {
					sLabel(c, p, provT("settings.providersUi.imageGenerationRequestMode"))
					opts := []selOpt{
						{"inherit", provT("settings.providersUi.imageGenerationModeInherit")},
						{"sync", provT("settings.providersUi.imageGenerationModeSync")},
						{"async", provT("settings.providersUi.imageGenerationModeAsync")},
					}
					if v, ok := a.provFitSelect(c, p, "prov-opts-imgmode", d.imageMode, opts); ok {
						d.imageMode = v
					}
					ui.Text(c, provT("settings.providersUi.imageGenerationRequestModeHint")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
				})
			}
			if ptype != "plugin" {
				ui.Column(c.Key("pojson")).Gap(sgIconX).Children(func() {
					sLabel(c, p, provT("settings.providersUi.providerOptionsJson"))
					if provOptsArea(c.Key("json"), p, &d.json, "{\n  \"thinking\": { \"type\": \"disabled\" }\n}", 104).Changed() {
						d.err = ""
					}
					if d.err != "" {
						ui.Text(c, d.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive)
					}
					ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Wrap().Children(func() {
						provInfoText(c, p, provT("settings.providersUi.exampleLabel"))
						ui.Text(c, `{ "thinking": { "type": "disabled" } }`).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
						provInfoText(c, p, provT("settings.providersUi.disableReasoningExampleHint"))
					})
				})
			}
			if ptype == "custom" {
				ui.Column(c.Key("hjson")).Gap(sgIconX).Children(func() {
					sLabel(c, p, provT("settings.providersUi.customHeadersJson"))
					if provOptsArea(c.Key("headers"), p, &d.headers, "{\n  \"X-Custom-Header\": \"value\"\n}", 78).Changed() {
						d.err = ""
					}
					provInfoText(c, p, provT("settings.providersUi.perModelHeadersHint"))
				})
				ui.Column(c.Key("ejson")).Gap(sgIconX).Children(func() {
					sLabel(c, p, provT("settings.providersUi.extraBodyJson"))
					if provOptsArea(c.Key("extra"), p, &d.extraBody, "{\n  \"chat_template_kwargs\": { \"enable_thinking\": false }\n}", 78).Changed() {
						d.err = ""
					}
					ui.Row(c).Gap(sgTextY).AlignItems(ui.Center).Wrap().Children(func() {
						mono := func(s string) {
							ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
						}
						provInfoText(c, p, provT("settings.providersUi.extraBodyExampleBefore"))
						mono(`{ "chat_template_kwargs": { "enable_thinking": false } }`)
						provInfoText(c, p, provT("settings.providersUi.or"))
						mono(`{ "reasoning_effort": "none" }`)
						provInfoText(c, p, provT("settings.providersUi.extraBodyExampleAfter"))
					})
				})
			}
		})
	}, func() {
		if sButton(c.Key("cancel"), p, btnOutline, provT("settings.providersUi.cancel"), false).Clicked() {
			d.open = false
		}
		if sButton(c.Key("save"), p, btnPrimary, provT("settings.providersUi.save"), false).Clicked() {
			a.provSaveOptions(st)
		}
	})
}

// provOptsArea is the dialog's textarea: w-full h-N p-3 text-sm font-mono
// bg-muted border rounded-md, focus ring.
func provOptsArea(c *ui.Context, p *theme.Palette, v *string, ph string, h float32) ui.Element {
	in := ui.TextAreaBase(c, v).Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(0.6)).Height(h).
		Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Padding(sgListItemPad).Radius(radiusMd).
		Background(p.Muted).Border(1, p.Border)
	if in.Focused() {
		in.InsetShadow(0, 0, 0, 2, p.Ring)
	}
	return in
}

// provOptsCaps is the Model Capabilities section (space-y-3).
func (a *App) provOptsCaps(c *ui.Context, p *theme.Palette, d *provOptsDlg) {
	if d.caps == nil {
		d.caps = map[string]any{}
	}
	differs := false
	for _, k := range append(append([]string{}, provCapBoolKeys...), "contextWindow", "maxOutputTokens") {
		if !provEq(d.caps[k], d.auto[k]) {
			differs = true
		}
	}
	for _, k := range provPricingKeys {
		if !provEq(d.price(d.caps, k), d.price(d.auto, k)) {
			differs = true
		}
	}
	if !provSameLevels(d.editLevels(), d.autoLevels()) {
		differs = true
	}
	muted := p.MutedForeground
	ui.Column(c.Key("caps")).Gap(sgCardListGap).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Height(19.5).Children(func() {
			sLabel(c, p, provT("settings.providersUi.modelCapabilities"))
			if differs {
				label := provT("settings.providersUi.resetToDefault")
				b := ui.ButtonBase(c.Key("reset")).Height(19.5).Padding(0, sgIconX).Radius(radiusMd).Gap(sgTextY).AlignItems(ui.Center).Label(label)
				h := b.Hovered()
				if h {
					b.Background(rowHover(p))
				}
				b.Children(func() {
					col := muted
					if h {
						col = p.Foreground
					}
					ui.Icon(c, siProvRotateCcw).Size(9.75, 9.75).TextColor(col)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(col)
				})
				if b.Clicked() {
					d.caps = provCopyMap(d.auto)
					d.base, d.reset = provCopyMap(d.auto), true
					d.syncTexts()
				}
			}
		})
		ui.Text(c, provT("settings.providersUi.overrideCapabilitiesHint")).FontSize(textXs).LineHeight(lhXs).TextColor(muted).Wrap()
		type capRow struct {
			key, label string
			icon       *ui.SVG
		}
		rows := []capRow{
			{"vision", provT("settings.providersUi.capVision"), siProvEye},
			{"imageOutput", provT("settings.providersUi.imageOutput"), siProvImage},
			{"functionCalling", provT("settings.providersUi.toolCalling"), siProvWrench},
			{"reasoning", provT("settings.providersUi.capReasoning"), siProvBrain},
			{"embedding", provT("settings.providersUi.capEmbedding"), siProvDatabase},
		}
		ui.Grid(c.Key("capgrid")).Columns(2).Gap(sgCardListGap).Children(func() {
			for _, r := range rows {
				ui.Row(c.Key(r.key)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(sgIconX).Radius(radiusMd).Background(p.Muted.Alpha(0.5)).Children(func() {
					ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
						ui.Icon(c, r.icon).Size(11.375, 11.375).TextColor(muted)
						ui.Text(c, r.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
						if provEq(d.caps[r.key], d.auto[r.key]) && provBool(d.auto[r.key]) {
							ui.Text(c, provT("settings.providersUi.autoSuffix")).FontSize(10).LineHeight(1.4).TextColor(muted.Alpha(0.6))
						}
					})
					on := provBool(d.caps[r.key])
					if sSwitch(c.Key("sw"), p, r.label, on) {
						d.caps[r.key] = !on
					}
				})
			}
		})
		if provBool(d.caps["reasoning"]) {
			a.provOptsLevels(c, p, d)
		}
		ui.Grid(c.Key("numgrid")).Columns(2).Gap(sgCardListGap).Children(func() {
			num := func(key string, text *string, ex string) {
				ui.Column(c.Key(key)).Gap(sgTextY).Children(func() {
					label := provT("settings.providersUi." + key)
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
					ph := ex
					if f, ok := d.auto[key].(float64); ok && f != 0 {
						ph = provT("settings.providersUi.autoValue", "value", provGroup(int64(f)))
					}
					*text = fa2ProvNumText(*text) // fa2_prov_num.go: type="number"
					in := provInput(c.Key("in"), p, text, ph).Height(26)
					d.fa2ProvTokensStep(in, key, text)
					if in.Changed() {
						*text = fa2ProvNumText(*text)
						d.fa2ProvTokens(key, *text)
					}
				})
			}
			num("contextWindow", &d.ctxText, "e.g., 128000")
			num("maxOutputTokens", &d.maxText, "e.g., 4096")
		})
		ui.Column(c.Key("pricing")).Gap(sgTight).Margin(sgTextY, 0, 0, 0).Children(func() {
			ui.Row(c).AlignItems(ui.End).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, provT("settings.providersUi.pricing")).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
				ui.Text(c, provT("settings.providersUi.pricingUnit")).FontSize(11).LineHeight(1.4).TextColor(muted.Alpha(0.7))
			})
			ui.Grid(c.Key("pgrid")).Columns(4).Gap(sgCardListGap).Children(func() {
				for _, k := range provPricingKeys {
					txt := d.priceText[k]
					ui.Column(c.Key(k)).Gap(sgTextY).MinWidth(0).Children(func() {
						ui.Text(c, provT("settings.providersUi.pricing_"+k)).FontSize(11).LineHeight(1.4).TextColor(muted.Alpha(0.8)).MaxLines(1)
						ph := provT("settings.providersUi.pricingUnknown")
						if f, ok := d.price(d.auto, k).(float64); ok {
							ph = provT("settings.providersUi.autoValue", "value", "$"+strconv.FormatFloat(f, 'f', -1, 64))
						}
						txt = fa2ProvNumText(txt) // fa2_prov_num.go: type="number"
						in := provInput(c.Key("in"), p, &txt, ph).Height(26).MinWidth(0)
						d.fa2ProvPriceStep(in, k)
						if in.Changed() {
							d.fa2ProvPrice(k, fa2ProvNumText(txt))
						}
					})
				}
			})
		})
	})
}

// provOptsLevels is the reasoning levels toggles and mapping table.
func (a *App) provOptsLevels(c *ui.Context, p *theme.Palette, d *provOptsDlg) {
	muted := p.MutedForeground
	edit := d.editLevels()
	ui.Column(c.Key("levels")).Gap(sgTight).Children(func() {
		ui.Row(c).AlignItems(ui.End).Justify(ui.SpaceBetween).Gap(sgCardListGap).Children(func() {
			ui.Text(c, provT("settings.providersUi.reasoningLevels")).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
			if provSameLevels(edit, d.autoLevels()) {
				ui.Text(c, provT("settings.providersUi.autoSuffix")).FontSize(10).LineHeight(1.4).TextColor(muted.Alpha(0.6))
			}
		})
		levels := d.configurableLevels()
		ui.Row(c.Key("chips")).Gap(sgTight).Wrap().Children(func() {
			for _, l := range levels {
				on := provIdx(edit, l) >= 0
				dis := on && len(edit) == 1
				b := ui.ButtonBase(c.Key(l)).Height(22.75).Padding(0, sgInlineX).Radius(radiusMd).AlignItems(ui.Center).Label(provLevelLabels[l]).Disabled(dis)
				h := b.Hovered() && !dis
				fg := muted
				switch {
				case on:
					b.Border(1, p.Foreground.Alpha(0.2)).Background(p.Foreground.Alpha(0.07))
					fg = p.Foreground
				case h:
					b.Border(1, p.Border.Alpha(0.7)).Background(p.Muted)
					fg = p.Foreground
				default:
					b.Border(1, p.Border.Alpha(0.7))
				}
				b.Transition(colorFade(hoverDuration)).Children(func() {
					ui.Text(c, provLevelLabels[l]).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
				})
				if b.Clicked() && !dis {
					cur := provNormLevelsIn(d.caps["reasoningLevels"], levels)
					if _, ok := d.caps["reasoningLevels"]; !ok {
						cur = d.autoLevels()
					}
					set := map[string]bool{}
					for _, x := range cur {
						set[x] = true
					}
					set[l] = !set[l]
					var out []string
					for _, x := range levels {
						if set[x] {
							out = append(out, x)
						}
					}
					d.caps["reasoningLevels"] = out
				}
			}
		})
		ui.Text(c, provT("settings.providersUi.reasoningLevelsHint")).FontSize(textXs).LineHeight(lhXs).TextColor(muted.Alpha(0.8)).Wrap()
		if len(edit) < len(levels) {
			labelW := float32(45.5)
			if provIdx(levels, "persistent") >= 0 {
				labelW = 62
			}
			ui.Column(c.Key("mapping")).Gap(sgTextY).Padding(sgChipPadY, 0, 0, 0).Children(func() {
				ui.Text(c, provT("settings.providersUi.reasoningLevelsMapping")).FontSize(textXs).LineHeight(lhXs).TextColor(muted.Alpha(0.8)).Wrap()
				ui.Column(c).Radius(radiusMd).Border(1, p.Border.Alpha(0.6)).Children(func() {
					var missing []string
					for _, l := range levels {
						if provIdx(edit, l) < 0 {
							missing = append(missing, l)
						}
					}
					for i, l := range missing {
						row := ui.Row(c.Key(l)).Gap(sgIconX).AlignItems(ui.Center).Padding(sgTextY, sgInlineX)
						if i < len(missing)-1 {
							row.BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.5))
						}
						row.Children(func() {
							ui.Text(c, provLevelLabels[l]).Width(labelW).FontSize(textXs).LineHeight(lhXs).TextColor(muted)
							ui.Icon(c, siProvArrowRight).Size(9.75, 9.75).TextColor(muted.Alpha(0.6))
							ui.Text(c, provLevelLabels[provSnapLevel(l, edit)]).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground)
						})
					}
				})
			})
		}
	})
}
