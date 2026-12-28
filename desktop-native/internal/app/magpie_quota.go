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
	gwQuotaBarH  = 4
	gwQuotaNameW = 128 // the windows' names, so every bar starts at one line
	gwQuotaLeftW = 190 // what is left and the reset, so every bar ends at one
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
		return // nothing to tell, or not yet: no empty box between the fields
	}
	xs := func(text string, col ui.Color) ui.Element {
		return ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(col).MaxLines(1).Ellipsis("…")
	}
	brOaBox(c.Key("gw-quota"), p, false, sgCardListGap, func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, brOaClT("usageQuota", "Usage Quota")).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
			rb := ui.ButtonBase(c.Key("refresh")).Size(22.75, 22.75).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("common.refresh", "Refresh")).Disabled(s.loading)
			if rb.Hovered() && !s.loading {
				rb.Background(rowHover(p))
			}
			if s.loading {
				rb.Opacity(0.5)
			}
			rb.Children(func() {
				if s.loading {
					provSpinner(c, rb, brOaIRefreshCw, 11.375, p.Foreground)
				} else {
					ui.Icon(c, brOaIRefreshCw).Size(11.375, 11.375).TextColor(p.Foreground)
				}
			})
			if rb.Clicked() {
				a.gwQuotaFetch(s, prov.ID, true)
			}
		})
		if s.failed && !s.loading {
			ui.Text(c.Key("qfail"), gwQuotaWhy(s.reason)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Wrap()
		}
		switch {
		case len(s.cards) > 0:
			shown := s.cards
			if !s.all && len(shown) > gwQuotaShown+1 {
				shown = shown[:gwQuotaShown]
			}
			ui.Column(c.Key("cards")).Gap(sgStackY).Children(func() {
				for i := range shown {
					gwQuotaCard(c, p, i, &shown[i], xs)
				}
			})
			if len(shown) < len(s.cards) {
				ui.Row(c.Key("more")).Children(func() {
					if d6SmButton(c.Key("all"), p, btnGhost, gwQuotaT("showAll", "Show all ({{count}})", "count", len(s.cards)), false).Clicked() {
						s.all = true
					}
				})
			}
		case s.loading:
			r := ui.Row(c.Key("qload")).Gap(sgIconX).AlignItems(ui.Center)
			r.Children(func() {
				provSpinner(c, r, brOaILoaderCircle, 13, p.MutedForeground)
				xs(brOaClT("loadingQuota", "Loading quota..."), p.MutedForeground)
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

func gwQuotaCard(c *ui.Context, p *theme.Palette, i int, q *api.GatewayQuotaCard, xs func(string, ui.Color) ui.Element) {
	ui.Column(c.Key(fmt.Sprint("q", i))).Gap(sgTight).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(sgCardListGap).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, q.Name).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Shrink(0)
				who := q.Account
				if q.Plan != "" {
					if who != "" {
						who = " · " + who
					}
					who = q.Plan + who
				}
				if who != "" {
					xs(who, p.MutedForeground).Shrink(1).MinWidth(0)
				}
			})
			ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Shrink(0).Children(func() {
				if q.AsOf != "" {
					xs(gwQuotaT("asOf", "as of {{time}}", "time", brOaResetTime(q.AsOf, time.Now())), p.MutedForeground)
				}
				if q.Balance != "" {
					xs(q.Balance, p.Foreground).FontWeight(500)
				} else if len(q.Windows) == 0 {
					xs(gwQuotaT("noData", "No data"), p.MutedForeground)
				}
			})
		})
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
					left := float32(1 - max(0, min(100, w.Used))/100) // filled to what is left, as the figure reads
					ui.Row(c).Height(gwQuotaBarH).Grow(1).MinWidth(0).Radius(999).Background(p.Muted).Clip().Children(func() {
						ui.Box(c).Height(gwQuotaBarH).Grow(left).Background(brOaQuotaColor(w.Used))
						ui.Box(c).Height(gwQuotaBarH).Grow(1 - left)
					})
				}
				ui.Row(c).Width(gwQuotaLeftW).Shrink(0).Justify(ui.End).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
					xs(gwQuotaWindowLeft(w), p.Foreground).FontWeight(500)
					if w.ResetsAt != "" {
						xs(brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(w.ResetsAt, time.Now())), p.MutedForeground)
					}
				})
			})
		}
	})
}
