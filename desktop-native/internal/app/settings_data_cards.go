package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Data section's lower cards: RearviewCard (the local trail ledger),
// CrystalCard and ThreadBriefCard (budget dials over a {config, defaults}
// endpoint, saved as they change).

// ---- Shared web pages ----

// dataSShared is the cards published as web pages, each with its link, and
// under a fold the server they are published on.
func (a *App) dataSShared(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	a.cardSharesEnsureLoaded()
	a.cardShareConfigEnsureLoaded()
	a.cardFlushClipboard(c)
	cs := a.cardShares()
	count := ""
	if len(cs.list) > 0 {
		count = strconv.Itoa(len(cs.list))
	}
	a2Mark(c, p, dataSharedPagesAnchor, sGroupActs(c, p, T("settings.data.sharedPages.title", "Shared web pages"), count, func() {
		if sAct(c.Key("dataS-shares-refresh"), p, bpgIcRefresh, T("common.refresh", "Refresh")) && !cs.loading {
			a.cardSharesReloadRefresh(true)
			a.cardShareConfigReload()
		}
	}, func() {
		if len(cs.list) == 0 {
			sEmptyRow(c.Key("none"), p, T("settings.data.sharedPages.empty", "No shared pages yet"),
				T("settings.data.sharedPages.description", "Share an interactive card to publish it as a web page"))
			return
		}
		for _, it := range cs.list {
			if it != nil {
				a.dataSSharedRow(c, p, it)
			}
		}
	}))
	sFold(c, p, "data-share-server", T("settings.data.sharedPages.serverConfig", "Share server"), map[string]bool{dataSharedPagesAnchor: true}, false, func() {
		a.dataSShareServer(c, p, cs)
	})
}

func (a *App) dataSSharedRow(c *ui.Context, p *theme.Palette, it *api.CardShare) {
	T := i18n.T
	name := strings.TrimSpace(it.Title)
	if name == "" {
		name = it.Slug
	}
	about := []string{cardViewsLabel(it.ViewCount)}
	if strings.TrimSpace(it.ExpiresAt) != "" {
		about = append(about, cardExpiryLabel(it.ExpiresAt))
	}
	if it.Visibility == "passcode" {
		about = append(about, T("cards.passcode", "Passcode"))
	}
	item := sItem{icon: bpgIcGlobe, name: name, sub: strings.Join(about, " · ")}
	if it.CurrentHash != "" && it.PublishedHash != "" && it.CurrentHash != it.PublishedHash {
		item.tail = func() { sValue(c, p, T("cards.updateAvailable", "Update available")).NoWrap() }
	}
	item.acts = func(op float32) {
		if sItemAct(c.Key("copy"), p, bpgIcCopy, T("common.copy", "Copy"), op) {
			c.WriteClipboard(it.ShareURL)
			a.showToast(T("cards.linkCopied", "Link copied to clipboard"))
		}
		if sItemAct(c.Key("open"), p, bpgIcExternal, T("cards.openInBrowser", "Open in browser"), op) {
			cardOpenExternal(it.ShareURL)
		}
		if sItemDel(c.Key("stop"), p, bpgIcTrash, T("cards.stopSharing", "Stop sharing"), op) {
			a.cardStopShare(it.SourceKey, it.Slug, bpgCardMeta{})
		}
	}
	sItemRow(c, p, "sh-"+it.Slug, item)
}

// dataSShareServer is where the pages are published: Alma's own server
// until another address is typed. Both fields save when they are left.
func (a *App) dataSShareServer(c *ui.Context, p *theme.Palette, cs *cardShareState) {
	T := i18n.T
	def := cs.defaultServerURL()
	addr := T("settings.data.sharedPages.serverUrl", "Address")
	spec := sRowSpec{title: addr, alert: cs.cfgErr, control: func() {
		if text, ok := sDraftField(c.Key("dataS-share-url"), p, &cs.urlDraft, cs.cfgURL, addr, def); ok && !cs.cfgSaving {
			cs.cfgURL = text
			a.cardShareConfigSave()
		}
	}}
	if cs.cfgURL != "" || cs.currentServerURL() != def {
		spec.reset = func() {
			cs.urlDraft = sDraft{}
			a.cardShareConfigReset()
		}
	}
	sRowOf(c.Key("share-url"), p, spec)

	token, hint := T("settings.data.sharedPages.apiToken", "API token"), T("settings.data.sharedPages.tokenPlaceholder", "For your own server")
	spec = sRowSpec{title: token}
	if cs.cfg != nil && cs.cfg.HasToken {
		hint = T("settings.data.sharedPages.tokenConfiguredPlaceholder", "Saved")
		spec.acts = func(op float32) {
			if sItemDel(c.Key("clear"), p, bpgIcTrash, T("settings.data.sharedPages.clearToken", "Remove token"), op) {
				a.cardShareConfigClearToken()
			}
		}
	}
	spec.control = func() {
		in, text, ok := sDraftInput(c.Key("dataS-share-token"), p, &cs.tokenDraft, "", token, hint)
		in.Password().Width(sTextW)
		if ok && !cs.cfgSaving {
			cs.cfgToken, cs.tokenDraft = text, sDraft{}
			a.cardShareConfigSave()
		}
	}
	sRowOf(c.Key("share-token"), p, spec)
}

// ---- Rearview ----

func (a *App) dataSLoadRearview(st *dataSState) {
	if a.client == nil {
		return
	}
	st.rvLoading = true
	client := a.client
	go func() {
		s, err := client.RearviewStatus(a.ctx)
		entries, _ := client.RearviewEntries(a.ctx, 5)
		a.update(func() {
			st.rvLoading, st.rvLoaded = false, true
			if err == nil {
				st.rvStatus = s
			}
			st.rvEntries = entries
		})
	}()
}

func (a *App) dataSFreeze(st *dataSState) {
	if a.client == nil {
		return
	}
	st.freezing, st.frozenPath = true, ""
	client := a.client
	go func() {
		path, err := client.RearviewFreeze(a.ctx)
		a.update(func() {
			st.freezing = false
			if err == nil && path != "" {
				st.frozenPath = path
			}
			a.dataSLoadRearview(st)
		})
	}()
}

// ---- Crystal / ThreadBrief ----

// dataSCfgCard is one dial card's endpoint state and its number drafts.
type dataSCfgCard struct {
	doc             *api.ConfigDoc
	loading, loaded bool
	saving          int // saves in flight
	drafts          map[string]*string
	focus           map[string]bool
}

// dataSCfgSpec says which card: its endpoint, keys and body.
type dataSCfgSpec struct {
	id, path      string
	title, desc   string // i18n keys
	reset         string
	fallbackTitle string
}

var dataSCrystalSpec = &dataSCfgSpec{
	id: "crystal", path: "/api/crystal/config",
	title: "crystal.settings.title", desc: "crystal.settings.description", reset: "crystal.settings.reset",
	fallbackTitle: "Crystallization",
}

var dataSBriefSpec = &dataSCfgSpec{
	id: "brief", path: "/api/thread-briefs/config",
	title: "threadBrief.settings.title", desc: "threadBrief.settings.description", reset: "threadBrief.settings.reset",
	fallbackTitle: "Conversation briefs",
}

func (a *App) dataSLoadCfg(cd *dataSCfgCard, path string) {
	if a.client == nil {
		return
	}
	cd.loading = true
	client := a.client
	go func() {
		doc, err := client.GetConfig(a.ctx, path)
		a.update(func() {
			cd.loading, cd.loaded = false, true
			if err == nil && doc.Config != nil {
				cd.doc = doc
			}
		})
	}()
}

// dataSSaveCfg is save(next): the draft becomes the config and goes to
// the server; a failed save re-reads it.
func (a *App) dataSSaveCfg(cd *dataSCfgCard, path string, next map[string]any) {
	if a.client == nil || cd.doc == nil {
		return
	}
	cd.doc.Config = next
	cd.saving++
	client := a.client
	body := dataSCloneMap(next)
	go func() {
		r, err := client.PutConfig(a.ctx, path, body)
		a.update(func() {
			cd.saving--
			if err != nil {
				cd.loaded = false
			}
			a2AdoptConfig(cd, r, err) // a2_settings.go: mutate() → the normalized config
		})
	}()
}

func dataSCloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if mm, ok := v.(map[string]any); ok {
			v = dataSCloneMap(mm)
		}
		out[k] = v
	}
	return out
}

// dataSCfgGet reads a dotted path of the config.
func dataSCfgGet(m map[string]any, path string) any {
	parts := strings.Split(path, ".")
	var cur any = m
	for _, k := range parts {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

// dataSCfgSet is the spread update of a dotted path, on a copy.
func dataSCfgSet(m map[string]any, path string, v any) map[string]any {
	out := dataSCloneMap(m)
	parts := strings.Split(path, ".")
	cur := out
	for _, k := range parts[:len(parts)-1] {
		mm, ok := cur[k].(map[string]any)
		if !ok {
			mm = map[string]any{}
			cur[k] = mm
		}
		cur = mm
	}
	cur[parts[len(parts)-1]] = v
	return out
}

func dataSCfgBool(m map[string]any, path string) bool {
	b, _ := dataSCfgGet(m, path).(bool)
	return b
}

func dataSNumString(v any) string {
	switch n := v.(type) {
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case int:
		return strconv.Itoa(n)
	case nil:
		return ""
	}
	return ""
}

// dataSCfgSwitch is a switch of the config as a row; it saves on toggle.
func (a *App) dataSCfgSwitch(c *ui.Context, p *theme.Palette, cd *dataSCfgCard, spec *dataSCfgSpec, path, title, hint string, disabled bool) {
	on := dataSCfgBool(cd.doc.Config, path)
	if sSwitchRow(c.Key("sw-"+path), p, title, hint, on, disabled) {
		a.dataSSaveCfg(cd, spec.path, dataSCfgSet(cd.doc.Config, path, !on))
	}
}

// dataSCfgNum is a number of the config, w wide. Typing edits the draft;
// leaving the field saves it.
func (a *App) dataSCfgNum(c *ui.Context, p *theme.Palette, cd *dataSCfgCard, spec *dataSCfgSpec, path, label string, w float32) {
	lo := 0.0
	if spec.id == "crystal" {
		lo = 1
	}
	d := cd.drafts[path]
	if d == nil {
		s := dataSNumString(dataSCfgGet(cd.doc.Config, path))
		d = &s
		cd.drafts[path] = d
	}
	if !cd.focus[path] {
		*d = dataSNumString(dataSCfgGet(cd.doc.Config, path))
	}
	in := dataSInput(c, p, "num-"+path, d, "", p.Foreground).Label(label).Width(w).Height(swControlH).Padding(0, sgStep8).Radius(swCardRadius).TextAlign(ui.End).Shrink(0)
	a2NumberStep(in, lo, 1e9, func(n float64) { *d = strconv.FormatFloat(n, 'f', -1, 64) }) // a2_shortcuts.go
	if in.Changed() {
		*d = strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, *d)
	}
	focused := in.Focused()
	if cd.focus[path] && !focused {
		n, err := strconv.ParseFloat(*d, 64)
		if err != nil {
			n = lo
		}
		a.dataSSaveCfg(cd, spec.path, dataSCfgSet(cd.doc.Config, path, n))
	}
	cd.focus[path] = focused
}

// dataSRearview is the local trail ledger, folded away.
func (a *App) dataSRearview(c *ui.Context, p *theme.Palette, st *dataSState) {
	T := i18n.T
	sFold(c, p, "data-rearview", T("settings.data.rearview.title", "Rearview"), nil, false, func() {
		if !st.rvLoaded && !st.rvLoading {
			a.dataSLoadRearview(st)
		}
		count := 0
		if st.rvStatus != nil {
			count = st.rvStatus.Count
		}
		spec := sRowSpec{
			title: T("settings.data.rearview.count", "{{count}} trails", "count", strconv.Itoa(count)),
			desc:  T("settings.data.rearview.description", "The places each run passed through, kept on this computer. Never prompts, names or output."),
			control: func() {
				if mgBtn(c.Key("dataS-freeze"), p, btnOpt{V: btnOutline, Icon: siDataLoader2If(st.freezing), Spin: st.freezing, Disabled: st.freezing || count == 0,
					Label: T("settings.data.rearview.freeze", "Save snapshot")}).Clicked() {
					a.dataSFreeze(st)
				}
			},
		}
		if st.rvStatus != nil && st.rvStatus.PendingMilestoneAck {
			spec.badge = func() {
				ui.Box(c).Size(sgDot-sgStep2, sgDot-sgStep2).Radius(sgPill).Background(ui.Hex("#b37c77")).Shrink(0)
			}
		}
		if len(st.rvEntries) > 0 || st.frozenPath != "" {
			spec.below = func() {
				if len(st.rvEntries) > 0 {
					ui.Column(c).Gap(sgTextY).Padding(sgNestPad).Radius(sgNestRadius).Background(p.Muted.Alpha(0.5)).Children(func() {
						for _, e := range st.rvEntries {
							ui.Text(c, e.T+" "+e.C+" "+e.M).Font(theme.FontMono).FontSize(11).LineHeight(1.5).
								TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…")
						}
					})
				}
				if st.frozenPath != "" {
					ui.Text(c, st.frozenPath).Font(theme.FontMono).FontSize(11).LineHeight(1.5).TextColor(p.MutedForeground).Selectable()
				}
			}
		}
		sRowOf(c.Key("rearview"), p, spec)
	})
}

// dataSCfg is a config's state, its load asked for; nil until it is read.
func (a *App) dataSCfg(st *dataSState, spec *dataSCfgSpec) *dataSCfgCard {
	cd := st.cards[spec.id]
	if cd == nil {
		cd = &dataSCfgCard{drafts: map[string]*string{}, focus: map[string]bool{}}
		st.cards[spec.id] = cd
	}
	if !cd.loaded && !cd.loading {
		a.dataSLoadCfg(cd, spec.path)
	}
	if cd.doc == nil {
		return nil
	}
	return cd
}

// dataSCfgReset puts the config's defaults back.
func (a *App) dataSCfgReset(cd *dataSCfgCard, spec *dataSCfgSpec) {
	if cd.doc.Defaults != nil {
		cd.drafts = map[string]*string{}
		a.dataSSaveCfg(cd, spec.path, dataSCloneMap(cd.doc.Defaults))
	}
}

// dataSCfgNumRow is one number of the config as a row.
func (a *App) dataSCfgNumRow(c *ui.Context, p *theme.Palette, cd *dataSCfgCard, spec *dataSCfgSpec, path, title, desc string) {
	sRow(c.Key("num-"+path), p, title, desc, func() { a.dataSCfgNum(c, p, cd, spec, path, title, sNumW) })
}

// dataSBriefs is Conversation briefs: what Alma does with them, and,
// folded, how much talk it takes.
func (a *App) dataSBriefs(c *ui.Context, p *theme.Palette, st *dataSState) {
	spec := dataSBriefSpec
	cd := a.dataSCfg(st, spec)
	if cd == nil {
		return
	}
	T := i18n.T
	enabled := dataSCfgBool(cd.doc.Config, "enabled")
	sGroupActs(c.Key("dataS-card-brief"), p, T(spec.title, spec.fallbackTitle), "", func() {
		if sAct(c.Key("reset"), p, siDataRotateCcw, T(spec.reset, "Reset")) {
			a.dataSCfgReset(cd, spec)
		}
	}, func() {
		a.dataSCfgSwitch(c, p, cd, spec, "enabled", T("threadBrief.settings.enabled", ""), T("threadBrief.settings.enabledHint", ""), false)
		a.dataSCfgSwitch(c, p, cd, spec, "autoTodo", T("threadBrief.settings.autoTodo", ""), T("threadBrief.settings.autoTodoHint", ""), !enabled)
		a.dataSCfgSwitch(c, p, cd, spec, "projectSuggestions", T("threadBrief.settings.projectSuggestions", ""),
			T("threadBrief.settings.projectSuggestionsHint", ""), !enabled)
	})
	sFold(c, p, "data-briefs", T("threadBrief.settings.limits", "When a brief is written"), nil, false, func() {
		a.dataSCfgNumRow(c, p, cd, spec, "minUserTurns", T("threadBrief.settings.minUserTurns", ""), "")
		a.dataSCfgNumRow(c, p, cd, spec, "minNewChars", T("threadBrief.settings.minNewChars", ""), "")
		a.dataSCfgNumRow(c, p, cd, spec, "cluster.threads", T("threadBrief.settings.clusterThreads", ""), "")
		a.dataSCfgNumRow(c, p, cd, spec, "cluster.spread", T("threadBrief.settings.clusterSpread", ""), "")
	})
}

// dataSCrystal is Crystallization, folded away: its switches, and how
// often a name has to come up.
func (a *App) dataSCrystal(c *ui.Context, p *theme.Palette, st *dataSState) {
	spec := dataSCrystalSpec
	cd := a.dataSCfg(st, spec)
	if cd == nil {
		return
	}
	T := i18n.T
	sFold(c, p, "data-crystal", T(spec.title, spec.fallbackTitle), nil, false, func() {
		a.dataSCfgSwitch(c, p, cd, spec, "passiveEnabled", T("crystal.settings.passive", ""), T("crystal.settings.passiveHint", ""), false)
		a.dataSCfgSwitch(c, p, cd, spec, "semanticScanEnabled", T("crystal.settings.semantic", ""), T("crystal.settings.semanticHint", ""), false)
		for _, which := range []string{"contour", "nucleus"} {
			title := T("crystal.settings."+which, which)
			sRow(c.Key("gate-"+which), p, title, T("crystal.settings."+which+"Hint", ""), func() {
				ui.Row(c).Gap(sgStep12).AlignItems(ui.Center).Children(func() {
					for _, f := range []string{"count", "turns", "spread"} {
						label := T("crystal.settings."+f, f)
						ui.Row(c.Key(f)).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
							ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
							a.dataSCfgNum(c, p, cd, spec, which+"."+f, title+" "+label, 44)
						})
					}
				})
			})
		}
		a.dataSCfgNumRow(c, p, cd, spec, "dormantDays", T("crystal.settings.dormant", "Dormant"), T("crystal.settings.days", ""))
		sBlock(c.Key("reset"), p, func() {
			if sButton(c, p, btnOutline, T(spec.reset, "Reset"), false).AlignSelf(ui.End).Clicked() {
				a.dataSCfgReset(cd, spec)
			}
		})
	})
}
