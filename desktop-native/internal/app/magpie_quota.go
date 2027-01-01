package app

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// gwQuotaState is what a Magpie provider's gateway last said of its
// accounts' allowances, shown on the provider's page (Discord: lzyleo.).
type gwQuotaState struct {
	at      time.Time // when it was last asked
	loading bool
	absent  bool // a server from before the route: no box
	failed  bool
	reason  string
	all     bool // every account, not the first few
	cards   []api.GatewayQuotaCard
}

const (
	gwQuotaShown = 4               // accounts before "Show all"
	gwQuotaStale = 2 * time.Minute // Magpie answers from what it has kept: cheap to ask again
	gwQuotaNameW = 128             // the windows' names, so every bar starts at one line
	gwQuotaLeftW = 190             // what is left and the reset, so every bar ends at one
)

// isMagpieProv is server-go's IsMagpieProvider.
func isMagpieProv(prov *api.ProvConfig) bool {
	return prov.ID == "magpie" || provAtMagpieGateway(prov.BaseURL) || strings.HasPrefix(strings.TrimSpace(prov.APIKey), "sk-magpie-")
}

func (a *App) gwQuotaFetch(s *gwQuotaState, provider string, refresh bool) {
	if a.client == nil || s.loading {
		return
	}
	s.at, s.loading = time.Now(), true
	client, ctx := a.client, a.ctx
	go func() {
		cards, reason, err := client.GatewayQuotas(ctx, provider, refresh)
		a.update(func() {
			s.at, s.loading = time.Now(), false
			s.absent = api.BrOaMissing(err)
			s.failed, s.reason = err != nil || reason != "", reason
			if !s.failed {
				s.cards = cards
			}
		})
	}()
}

func gwQuotaT(key, fallback string, args ...any) string {
	return i18n.T("settings.magpieQuota."+key, fallback, args...)
}

// gwQuotaWindowName says Magpie's window names in the UI language:
// "5 hours", "7 days · Fable", and a shared one under its group's name.
func gwQuotaWindowName(w api.GatewayQuotaWindow) string {
	head, rest, more := strings.Cut(w.Name, " · ")
	switch head {
	case "5 hours":
		head = brOaClT("fiveHour", "5-hour")
	case "7 days":
		head = brOaClT("sevenDay", "7-day")
	case "Weekly":
		head = brOaClT("weekly", "Weekly")
	case "Month", "Monthly":
		head = gwQuotaT("monthly", "Monthly")
	}
	if more {
		head += " · " + rest
	}
	if w.Group != "" {
		head = w.Group + " · " + head
	}
	return head
}

// gwQuotaWindowLeft is the row's figure: the vendor's own count when it
// gives one ("7.48 / 50"), else the share left.
func gwQuotaWindowLeft(w api.GatewayQuotaWindow) string {
	switch {
	case w.Text != "":
		return w.Text
	case w.Unlimited:
		return gwQuotaT("unlimited", "Unlimited")
	case w.Display != "":
		return w.Display
	}
	return brOaClT("left", "{{pct}} left", "pct", brOaPct(math.Round(100-w.Used)))
}

func (a *App) gwQuotaBox(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	if prov == nil || prov.APIKey == "" || !isMagpieProv(prov) {
		return
	}
	s := st.gwQuota[prov.ID]
	if s == nil {
		if st.gwQuota == nil {
			st.gwQuota = map[string]*gwQuotaState{}
		}
		s = &gwQuotaState{}
		st.gwQuota[prov.ID] = s
	}
	if time.Since(s.at) > gwQuotaStale {
		a.gwQuotaFetch(s, prov.ID, false)
	}
	if s.absent || (len(s.cards) == 0 && !s.failed) {
		return // nothing to tell, or not yet: no empty card between the others
	}
	provQuotaGroup(c.Key("gw-quota"), p, s.loading, func() { a.gwQuotaFetch(s, prov.ID, true) }, func() {
		if s.failed && !s.loading {
			sEmptyRow(c.Key("qfail"), p, gwQuotaWhy(s.reason), "")
		}
		if len(s.cards) == 0 {
			if s.loading {
				sLoadingRow(c.Key("qload"), p)
			}
			return
		}
		shown := s.cards
		if !s.all && len(shown) > gwQuotaShown+1 {
			shown = shown[:gwQuotaShown]
		}
		for i := range shown {
			gwQuotaCard(c, p, i, &shown[i])
		}
		if len(shown) < len(s.cards) {
			sBlock(c.Key("more"), p, func() {
				ui.Row(c).Children(func() {
					if g5TextLink(c.Key("all"), p, gwQuotaT("showAll", "Show all ({{count}})", "count", len(s.cards))).Clicked() {
						s.all = true
					}
				})
			})
		}
	})
}

// gwQuotaWhy says why Magpie told nothing, and what to do.
func gwQuotaWhy(reason string) string {
	switch reason {
	case "unreachable":
		return gwQuotaT("unreachable", "Magpie isn't answering. Open it, then refresh.")
	case "tooOld":
		return gwQuotaT("tooOld", "This Magpie is too old to tell its quotas. Update it, then refresh.")
	case "refused":
		return gwQuotaT("refused", "Magpie doesn't tell its quotas to this key or computer.")
	}
	return gwQuotaT("failed", "Couldn't read the quotas. Refresh to try again.")
}

// gwQuotaCard is one account: its name and plan, and a line for each window.
func gwQuotaCard(c *ui.Context, p *theme.Palette, i int, q *api.GatewayQuotaCard) {
	xs := func(text string, col ui.Color) ui.Element {
		return ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(col).MaxLines(1).Ellipsis("…")
	}
	var who []string
	for _, s := range []string{q.Plan, q.Account} {
		if s != "" {
			who = append(who, s)
		}
	}
	if q.AsOf != "" {
		who = append(who, gwQuotaT("asOf", "as of {{time}}", "time", brOaResetTime(q.AsOf, time.Now())))
	}
	spec := sRowSpec{title: q.Name, desc: strings.Join(who, " · ")}
	switch {
	case q.Balance != "":
		spec.control = func() { sValue(c, p, q.Balance) }
	case len(q.Windows) == 0:
		spec.control = func() { sValue(c, p, gwQuotaT("noData", "No data")) }
	}
	if len(q.Windows) > 0 {
		spec.below = func() {
			ui.Column(c).Gap(sgIconX).Children(func() {
				group := ""
				for j, w := range quotaByGroup(q.Windows) {
					// As in the sidebar's card (quotaRow): the group once, above.
					if w.Group != group {
						group = w.Group
						if group != "" {
							xs(group, p.Foreground.Alpha(0.8))
						}
					}
					w.Group = ""
					ui.Row(c.Key(fmt.Sprint("w", j))).AlignItems(ui.Center).Gap(sgCardListGap).Children(func() {
						xs(gwQuotaWindowName(w), p.MutedForeground).Width(gwQuotaNameW).Shrink(0)
						if w.Text != "" || w.Unlimited {
							ui.Box(c).Grow(1)
						} else {
							provQuotaBar(c, p, w.Used).Grow(1).MinWidth(0)
						}
						ui.Row(c).Width(gwQuotaLeftW).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
							xs(gwQuotaWindowLeft(w), p.Foreground)
							if w.ResetsAt != "" {
								xs(brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(w.ResetsAt, time.Now())), p.MutedForeground)
							}
						})
					})
				}
			})
		}
	}
	provRow(c, p, fmt.Sprint("q", i), spec)
}
