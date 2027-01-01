package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// What a provider's page is made of: its heading, the groups under it, and
// rows that come and go with its settings.

const (
	// provWideW is the window's width from which a place to type sits at its
	// row's end; under it, it goes below the row's title.
	provWideW float32 = 960
	// provFieldW is how wide that place is there.
	provFieldW float32 = 260
	// provLogoSize is the logo beside a provider's name.
	provLogoSize float32 = 22
	// provQuotaBarW and provQuotaBarH are the bar of what is left of a plan.
	provQuotaBarW float32 = 96
	provQuotaBarH float32 = 4
	// provQuotaLeftW holds "100% left", so the bars of a group line up.
	provQuotaLeftW float32 = 64
)

// provACPInstall is how to get the agent behind a command.
var provACPInstall = map[string]string{
	"claude-code-acp": "npm i -g acp-extension-claude",
	"codex-acp":       "npm i -g @agentclientprotocol/codex-acp",
	"gemini":          "npm i -g @google/gemini-cli",
	"agy":             "curl -fsSL https://antigravity.google/cli/install.sh | bash",
	"codebuddy":       "npm i -g @tencent-ai/codebuddy-code",
}

// provHeading is the top of a provider's page.
type provHeading struct {
	name, desc     string
	ptype, icon    string // its logo
	link, linkText string // a page of the provider's own, after desc
	test           string // the provider whose last test is told under the name
	acts           func() // at the right end
}

// provFrame is a provider's page: the heading stays, and what is under it
// scrolls to the window's edge.
func (a *App) provFrame(c *ui.Context, p *theme.Palette, st *provState, h provHeading, body func()) {
	ui.Column(c).Grow(1).MinHeight(0).Gap(sgCardGap).Children(func() {
		ui.Column(c.Key("head")).Shrink(0).Padding(0, sgTitlePadX).Children(func() {
			ui.Row(c).Gap(sgStackY).AlignItems(ui.Center).MinHeight(swControlH).Children(func() {
				provLogo(c, p, h.ptype, h.icon, provLogoSize, p.Foreground.Alpha(0.8))
				ui.Column(c.Key("who")).Grow(1).Shrink(1).MinWidth(0).Gap(sgTextY).Children(func() {
					ui.Text(c, h.name).FontSize(textBody).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Tooltip(h.name)
					if h.desc == "" && h.link == "" {
						return
					}
					ui.Row(c).Wrap().GapX(sgIconX).AlignItems(ui.Center).Children(func() {
						if h.desc != "" {
							sDesc(c, p, h.desc, 0).TextAlign(ui.Start)
						}
						if h.link != "" && sLink(c.Key("link"), p, h.linkText).Clicked() {
							provOpenExternal(h.link)
						}
					})
				})
				ui.Row(c.Key("acts")).Shrink(0).Gap(sgIconX).AlignItems(ui.Center).Children(h.acts)
			})
			if h.test != "" {
				provTestLine(c, p, st, h.test)
			}
		})
		if body == nil {
			return
		}
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Margin(0, -sgPagePadX, -sgPagePadY, 0).Children(func() {
			ui.Column(c).Padding(0, sgPagePadX, sgPagePadY, 0).Gap(sgCardGap).Children(body)
		})
	})
}

// provRow is a row that may come and go, so it has a key of its own.
func provRow(c *ui.Context, p *theme.Palette, key string, spec sRowSpec) {
	ui.Column(c.Key(key)).Children(func() { sRowOf(c, p, spec) })
}

// provFieldRow is a row with a place to type in: at its end while there is
// room, under its title in a narrow window.
func provFieldRow(c *ui.Context, p *theme.Palette, key string, spec sRowSpec, field func()) {
	box := func() ui.Element { return ui.Row(c.Key("field")).Gap(sgIconX).AlignItems(ui.Center) }
	if w, _ := c.Size(); w < provWideW {
		spec.below = func() { box().Children(field) }
	} else {
		spec.control = func() { box().Width(provFieldW).Children(field) }
	}
	provRow(c, p, key, spec)
}

// provBusyRow says what is being waited for.
func provBusyRow(c *ui.Context, p *theme.Palette, key, text string) {
	provRow(c, p, key, sRowSpec{title: text, control: func() { g5Spinner(c, 13, p.MutedForeground) }})
}

// provMore are the rows a provider rarely needs, folded.
func provMore(c *ui.Context, p *theme.Palette, id string, rows []func()) {
	if len(rows) == 0 {
		return
	}
	sFold(c, p, "prov-adv-"+id, i18n.T("settings.advanced.title", "Advanced"), nil, false, func() {
		for _, row := range rows {
			row()
		}
	})
}

// provQuotas is what is left of the plan a provider runs on, where it tells.
func (a *App) provQuotas(c *ui.Context, p *theme.Palette, st *provState, prov *api.ProvConfig) {
	a.agyQuotaBox(c, p, st, prov) // agy_quota.go
	a.ccQuotaBox(c, p, st, prov)
	a.gwQuotaBox(c, p, st, prov) // magpie_quota.go
}

// provQuotaGroup is one plan's quota, with the button that reads it again.
func provQuotaGroup(c *ui.Context, p *theme.Palette, loading bool, refresh, rows func()) {
	sGroupActs(c, p, brOaClT("usageQuota", "Usage quota"), "", func() {
		label := i18n.T("common.refresh", "Refresh")
		if loading {
			ui.Row(c.Key("busy")).Size(sgActH, sgActH).Justify(ui.Center).AlignItems(ui.Center).Label(label).Children(func() {
				g5Spinner(c, 13, p.MutedForeground)
			})
			return
		}
		if sAct(c.Key("refresh"), p, brOaIRefreshCw, label) {
			refresh()
		}
	}, rows)
}

// provQuotaRow is one window of a plan: when it starts again under its name,
// and what is left of it at the end.
func provQuotaRow(c *ui.Context, p *theme.Palette, key, name, resetsAt string, used float64) {
	spec := sRowSpec{title: name, control: func() {
		remFrac, hasPace := quotaPacingRemFrac(api.GatewayQuotaWindow{Name: name, ResetsAt: resetsAt}, time.Now())
		provQuotaBarPaced(c, p, used, remFrac, hasPace).Width(provQuotaBarW)
		ui.Text(c, brOaClT("left", "{{pct}} left", "pct", brOaPct(100-used))).MinWidth(provQuotaLeftW).TextAlign(ui.End).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
	}}
	if resetsAt != "" {
		spec.desc = brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(resetsAt, time.Now()))
	}
	provRow(c, p, key, spec)
}

// provQuotaBar is filled to what is left, as the words beside it say. It has
// a colour only once little is left.
func provQuotaBar(c *ui.Context, p *theme.Palette, used float64) ui.Element {
	return provQuotaBarPaced(c, p, used, 0, false)
}

func provQuotaBarPaced(c *ui.Context, p *theme.Palette, used, remFrac float64, hasPace bool) ui.Element {
	col := p.Foreground.Alpha(0.55)
	if used >= 70 {
		col = brOaQuotaColor(used)
	}
	left := float32(1 - max(0, min(100, used))/100)
	return ui.Box(c).Height(provQuotaBarH + 4).Justify(ui.Center).Children(func() {
		ui.Row(c).Height(provQuotaBarH).FillWidth().Radius(provQuotaBarH / 2).Background(p.Muted).Clip().Children(func() {
			ui.Box(c).Height(provQuotaBarH).Grow(left).Background(col)
			ui.Box(c).Height(provQuotaBarH).Grow(1 - left)
		})
		if hasPace {
			ui.Box(c).Absolute().LeftPercent(float32(remFrac * 100)).Top(0).Bottom(0).
				Width(1.25).Radius(1).Background(p.Foreground.Alpha(0.55)).PassThrough()
		}
	})
}
