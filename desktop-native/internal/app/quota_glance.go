package app

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// What is left on the accounts the agents run on, in the sidebar's foot: a
// mark and a figure each, every account and window in the panel a click
// opens (X: @Coffee12s). The figures were one page deep in Settings, a
// provider at a time.

const (
	quotaEvery   = time.Minute     // the server answers from what it has kept
	quotaAgain   = 3 * time.Second // some were still being read
	quotaFresh   = 15 * time.Second
	quotaMarkMax = 4
	quotaLow     = 10 // percent left from which a figure stands out
	quotaPinKey  = "alma-quota-pins"

	quotaPanelW = 332
	quotaNameW  = 96 // the windows' names, so every bar starts at one line
	quotaLeftW  = 34
	quotaResetW = 88
)

type quotaGlance struct {
	from map[string]*quotaFrom // by computer; "" is this one
	open bool
	pres presence
	pins []string // the accounts chosen for the foot, by id; nil until read
	read bool
}

// quotaFrom is what one computer's server said.
type quotaFrom struct {
	at       time.Time // of the last answer or ask
	busy     bool
	spin     bool // asked by the refresh button
	off      bool // a server from before the route
	pending  bool
	armed    bool
	accounts []api.QuotaAccount
	ask      func(ctx context.Context, refresh bool) (api.QuotaReply, bool, error)
}

// quotaHere is this computer's.
func (a *App) quotaHere() *quotaFrom {
	return a.quotaBy("", func() func(context.Context, bool) (api.QuotaReply, bool, error) {
		if a.client == nil {
			return nil
		}
		client := a.client
		return func(ctx context.Context, refresh bool) (api.QuotaReply, bool, error) {
			r, err := client.Quotas(ctx, refresh)
			return r, api.BrOaMissing(err), err
		}
	})
}

// quotaOf is the selected computer's: another one's agents run on the
// accounts signed in there.
func (a *App) quotaOf(sel hdsSel) *quotaFrom {
	if sel.Host == nil || !sel.Host.Remote {
		return a.quotaHere()
	}
	if sel.Store == nil || !sel.State.Connected {
		return nil
	}
	be := sel.Store.Backend
	return a.quotaBy(sel.Host.ID, func() func(context.Context, bool) (api.QuotaReply, bool, error) {
		return func(ctx context.Context, refresh bool) (out api.QuotaReply, off bool, err error) {
			method, path := api.QuotaPath(refresh)
			r, err := be.Request(ctx, method, path, nil, nil)
			if err != nil {
				return out, false, err
			}
			if !r.OK {
				return out, r.Status == http.StatusNotFound || r.Status == http.StatusForbidden, errQuotaStatus
			}
			err = json.Unmarshal(r.Raw, &out)
			return out, false, err
		}
	})
}

type quotaError string

func (e quotaError) Error() string { return string(e) }

const errQuotaStatus = quotaError("quotas: not answered")

func (a *App) quotaBy(host string, ask func() func(context.Context, bool) (api.QuotaReply, bool, error)) *quotaFrom {
	if !a.featOn(featQuota) {
		return nil
	}
	fn := ask()
	if fn == nil {
		return nil
	}
	g := &a.sb.quota
	f := g.from[host]
	if f == nil {
		if g.from == nil {
			g.from = map[string]*quotaFrom{}
		}
		f = &quotaFrom{}
		g.from[host] = f
	}
	f.ask = fn // through the connection of now
	wait := quotaEvery
	if f.pending {
		wait = quotaAgain
	}
	if since := time.Since(f.at); !f.off && since >= wait {
		a.quotaFetch(f, false)
	} else if !f.off && !f.busy && !f.armed {
		// One frame when the next ask is due, which asks if the foot is
		// still shown; none while the window is out of sight.
		f.armed = true
		time.AfterFunc(wait-since, func() {
			a.updateIf(func() bool {
				f.armed = false
				return a.win == nil || (a.win.IsVisible() && !a.win.IsMinimized())
			})
		})
	}
	return f
}

func (a *App) quotaFetch(f *quotaFrom, refresh bool) {
	if f.busy {
		return
	}
	f.busy, f.spin, f.at = true, refresh, time.Now()
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ask := f.ask
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		r, off, err := ask(ctx, refresh)
		a.updateIf(func() bool {
			spun := f.spin
			f.busy, f.spin, f.at, f.off = false, false, time.Now(), off
			f.pending = err == nil && r.Pending
			if off {
				r.Accounts = nil
			} else if err != nil {
				return spun // the figures known stay
			}
			same := reflect.DeepEqual(f.accounts, r.Accounts)
			f.accounts = r.Accounts
			// Pending needs a frame too: it arms the next ask.
			return !same || spun || f.pending
		})
	}()
}

// ---- the figures ----

// quotaLeft is what is left of the account in percent, and the window that
// says so: its tightest one, of the group of models with the most left when
// it counts by group. A window of one model only ("7 days · Fable") is not
// the account's. ok is false when no window gives a figure.
func quotaLeft(q *api.QuotaAccount) (left float64, by api.GatewayQuotaWindow, ok bool) {
	type tight struct {
		left float64
		by   api.GatewayQuotaWindow
	}
	var groups []string
	least := map[string]tight{}
	for pass := 0; pass < 2 && len(groups) == 0; pass++ {
		for _, w := range q.Windows {
			if w.Text != "" || w.Unlimited || (pass == 0 && strings.Contains(w.Name, " · ")) {
				continue
			}
			l := max(0, min(100, 100-w.Used))
			t, seen := least[w.Group]
			if !seen {
				groups = append(groups, w.Group)
			}
			if !seen || l < t.left {
				least[w.Group] = tight{l, w}
			}
		}
	}
	for i, g := range groups {
		if t := least[g]; i == 0 || t.left > left {
			left, by, ok = t.left, t.by, true
		}
	}
	return left, by, ok
}

// quotaFigure is the account's figure in the foot.
func quotaFigure(q *api.QuotaAccount) (text string, low bool) {
	if left, _, ok := quotaLeft(q); ok {
		return brOaPct(math.Round(left)), left <= quotaLow
	}
	return q.Balance, false
}

// quotaVendor names whose account it is: the agent it is for when there is
// one.
func quotaVendor(q *api.QuotaAccount) string {
	switch p := strings.ToLower(q.Provider); p {
	case "claude", "anthropic", "claude-subscription":
		return "claude"
	case "codex", "openai", "chatgpt":
		return "codex"
	case "agy", "agy-cli", "agy-tui", "antigravity":
		return "agy"
	case "grok", "xai":
		return "grok"
	case "opencode", "opencode-go", "opencode-zen":
		return "opencode"
	default:
		return p
	}
}

// quotaOrder is the accounts as listed: the agents' own vendors first, each
// vendor's together.
func quotaOrder(all []api.QuotaAccount) []*api.QuotaAccount {
	rank := map[string]int{"claude": 0, "codex": 1, "agy": 2}
	out := make([]*api.QuotaAccount, len(all))
	for i := range all {
		out[i] = &all[i]
		if v := quotaVendor(&all[i]); !quotaRanked(rank, v) {
			rank[v] = len(rank)
		}
	}
	slices.SortStableFunc(out, func(x, y *api.QuotaAccount) int {
		return rank[quotaVendor(x)] - rank[quotaVendor(y)]
	})
	return out
}

func quotaRanked(rank map[string]int, v string) bool { _, ok := rank[v]; return ok }

// quotaChosen are the accounts for the foot: the ones pinned, else each
// vendor's account with the most left, which is the one to go on with.
func quotaChosen(list []*api.QuotaAccount, pins []string) (out []*api.QuotaAccount) {
	for _, q := range list {
		if text, _ := quotaFigure(q); text != "" && slices.Contains(pins, q.ID) {
			out = append(out, q)
		}
	}
	if len(out) > 0 {
		return out
	}
	at := map[string]int{}
	for _, q := range list {
		left, _, ok := quotaLeft(q)
		if !ok {
			continue // a bare balance only when asked for
		}
		v := quotaVendor(q)
		i, seen := at[v]
		if !seen {
			at[v] = len(out)
			out = append(out, q)
		} else if most, _, _ := quotaLeft(out[i]); left > most {
			out[i] = q
		}
	}
	return out
}

func (g *quotaGlance) pinned() []string {
	if !g.read {
		g.read = true
		if raw, ok := cvLocalGet(quotaPinKey); ok {
			_ = json.Unmarshal([]byte(raw), &g.pins)
		}
	}
	return g.pins
}

func (g *quotaGlance) togglePin(id string) {
	pins := slices.Clone(g.pinned())
	if i := slices.Index(pins, id); i >= 0 {
		pins = slices.Delete(pins, i, i+1)
	} else {
		pins = append(pins, id)
	}
	g.pins = pins
	raw, _ := json.Marshal(pins)
	cvLocalSet(quotaPinKey, string(raw))
}

// quotaTip is a mark's line in the tooltip.
func quotaTip(q *api.QuotaAccount, now time.Time) string {
	s := q.Name
	if q.Label != "" {
		s += " · " + q.Label
	}
	if _, by, ok := quotaLeft(q); ok {
		s += " · " + gwQuotaWindowName(by) + " · " + brOaClT("left", "{{pct}} left", "pct", brOaPct(math.Round(100-by.Used)))
		if by.ResetsAt != "" {
			s += " · " + brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(by.ResetsAt, now))
		}
	} else if q.Balance != "" {
		s += " · " + q.Balance
	}
	return s
}

// quotaIcon is the account's mark in one grey.
func quotaIcon(c *ui.Context, p *theme.Palette, q *api.QuotaAccount, box float32) {
	switch v := quotaVendor(q); v {
	case "claude", "codex", "agy", "grok", "opencode", "devin":
		hdsAgentMarkSized(c, p, v, box, true)
	default:
		ui.Row(c).Size(box, box).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, quotaBrand(q)).Size(box-1, box-1).TextColor(hdsAgentMarkInk(p))
		})
	}
}

var quotaBrands map[string]string // provBrand's ids, by lower case

// quotaBrand finds the vendor's mark by the icon a gateway names
// ("deepseek-color") or the provider's own name ("kimi-code-cn").
func quotaBrand(q *api.QuotaAccount) *ui.SVG {
	if quotaBrands == nil {
		quotaBrands = map[string]string{}
		for id := range provBrandData {
			quotaBrands[strings.ToLower(id)] = id
		}
	}
	head, _, _ := strings.Cut(strings.ToLower(q.Provider), "-")
	icon := strings.TrimSuffix(strings.ToLower(q.Icon), "-color")
	for _, k := range []string{icon, strings.ReplaceAll(strings.ToLower(q.Provider), "-", ""), head} {
		if id, ok := quotaBrands[k]; ok && k != "" {
			if b := provBrand(id); b != nil {
				return b
			}
		}
	}
	return siProvBlocks
}

// ---- the foot ----

const (
	quotaMarkBox = 12
	quotaMarkGap = 3.5
	quotaMarkSep = 8
	quotaMarkPad = 5.6875
)

// quotaMarks draws as many of the chosen accounts as fit in a foot w wide
// with taken of it in use.
func (a *App) quotaMarks(c *ui.Context, p *theme.Palette, f *quotaFrom, w, taken float32) {
	g := &a.sb.quota
	if f == nil || len(f.accounts) == 0 {
		g.open = false
		return
	}
	list := quotaOrder(f.accounts)
	type mark struct {
		q    *api.QuotaAccount
		text string
		low  bool
	}
	var marks []mark
	var tips []string
	used, now := float32(2*quotaMarkPad), time.Now()
	for _, q := range quotaChosen(list, g.pinned()) {
		text, low := quotaFigure(q)
		tw, _ := c.MeasureText(0, ui.Span{Text: text, Size: 11, Weight: 500})
		need := quotaMarkBox + quotaMarkGap + tw + 1
		if len(marks) > 0 {
			need += quotaMarkSep
		}
		if len(marks) == quotaMarkMax || used+need > w-taken {
			break
		}
		used += need
		marks = append(marks, mark{q, text, low})
		tips = append(tips, quotaTip(q, now))
	}
	title := i18n.T("sidebar.quota.title", "Quota left")
	if len(marks) == 0 {
		if w == 0 {
			c.AnimationFrame() // the row's first layout: no width to go by yet
		}
		if !g.open {
			return
		}
	}
	b := ui.ButtonBase(c.Key("quota")).Shrink(0).Height(iconBtn).Padding(0, quotaMarkPad).Gap(quotaMarkSep).Radius(8.125).
		AlignItems(ui.Center).Label(title + ": " + strings.Join(tips, ", "))
	if !g.open {
		b.Tooltip(strings.Join(tips, "\n"))
	}
	if b.Hovered() || g.open {
		b.Background(p.Muted.Alpha(0.5))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		for _, m := range marks {
			ui.Row(c.Key(m.q.ID)).Gap(quotaMarkGap).AlignItems(ui.Center).Shrink(0).Children(func() {
				quotaIcon(c, p, m.q, quotaMarkBox)
				fg := p.MutedForeground
				if m.low {
					fg = brOaRed500
				}
				if m.q.AsOf != "" {
					fg = fg.Alpha(0.55) // the figure of an earlier day
				}
				ui.Text(c, m.text).FontSize(11).FontWeight(500).LineHeight(lhXs).TextColor(fg).NoWrap()
			})
		}
	})
	if b.Clicked() {
		g.open = !g.open
		if g.open && time.Since(f.at) > quotaFresh {
			a.quotaFetch(f, false)
		}
	}
	a.quotaPanel(c, p, b, f, list, title)
}

// quotaPanel is every account with its windows, over the foot.
func (a *App) quotaPanel(c *ui.Context, p *theme.Palette, b ui.Element, f *quotaFrom, list []*api.QuotaAccount, title string) {
	g := &a.sb.quota
	if !g.pres.shown(g.open) {
		return
	}
	keep := true
	ui.PopoverBase(c, b, &keep, func(panel ui.Element) {
		menuPanel(panel, p, quotaPanelW).MaxHeight(460)
		panel.AttachTo(b, ui.AnchorTopLeft, ui.AnchorBottomLeft).Margin(0, 0, 6.5, 0)
		v := g.pres.progress(panel, g.open, radixDuration, ui.CubicBezier(.23, 1, .32, 1))
		sc := .95 + .05*v
		panel.TransformOrigin(0, 1).Opacity(v).Scale(sc, sc)
		if !g.open {
			panel.IgnoreInput(true)
		}
		panel.Children(func() {
			ui.Row(c.Key("quota-head")).Shrink(0).Padding(1.625, 1.625, 1.625, 6.5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).Grow(1).MinWidth(0)
				label := i18n.T("common.refresh", "Refresh")
				rb := ui.ButtonBase(c.Key("refresh")).Size(22.75, 22.75).Shrink(0).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
					Label(label).Tooltip(label).Disabled(f.busy)
				if rb.Hovered() && !f.busy {
					rb.Background(p.Muted)
				}
				rb.Children(func() {
					if f.spin {
						provSpinner(c, rb, brOaIRefreshCw, 11.375, p.MutedForeground)
					} else {
						ui.Icon(c, brOaIRefreshCw).Size(11.375, 11.375).TextColor(p.MutedForeground)
					}
				})
				if rb.Clicked() {
					a.quotaFetch(f, true)
				}
			})
			ui.Scroll(c.Key("quota-list")).Grow(1).Shrink(1).Children(func() {
				ui.Column(c).Children(func() {
					for i, q := range list {
						if i > 0 {
							ui.Box(c.Key("line-"+q.ID)).Height(1).Shrink(0).Margin(0, 6.5).Background(p.Border.Alpha(0.6))
						}
						a.quotaRow(c, p, q)
					}
				})
			})
		})
	})
	if !keep {
		g.open = false
	}
}

// quotaResetTime is short enough for its column: the hour within a day, the
// date after that. The tooltip has both.
func quotaResetTime(iso string, now time.Time) string {
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return iso
	}
	if t = t.Local(); t.Sub(now) < 24*time.Hour {
		return fxSysTime(t)
	}
	return fxSysMonthDay(t)
}

// quotaByGroup puts the windows of one group of models together, in the
// order the groups come in.
func quotaByGroup(all []api.GatewayQuotaWindow) []api.GatewayQuotaWindow {
	at := map[string]int{}
	for i, w := range all {
		if _, ok := at[w.Group]; !ok {
			at[w.Group] = i
		}
	}
	if len(at) < 2 {
		return all
	}
	out := slices.Clone(all)
	slices.SortStableFunc(out, func(x, y api.GatewayQuotaWindow) int { return at[x.Group] - at[y.Group] })
	return out
}

func (a *App) quotaRow(c *ui.Context, p *theme.Palette, q *api.QuotaAccount) {
	g := &a.sb.quota
	small := func(text string, fg ui.Color) ui.Element {
		return ui.Text(c, text).FontSize(11).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…")
	}
	row := ui.Column(c.Key("acct-" + q.ID)).Padding(6.5).Gap(3.25)
	row.Children(func() {
		ui.Row(c).Height(19.5).Gap(6.5).AlignItems(ui.Center).Children(func() {
			quotaIcon(c, p, q, 14)
			ui.Text(c, q.Name).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).NoWrap().Shrink(0)
			who := q.Account
			if q.Label != "" {
				who = q.Label
			}
			if q.Plan != "" {
				who = strings.TrimPrefix(who+" · "+q.Plan, " · ")
			}
			small(who, p.MutedForeground).Grow(1).Shrink(1).MinWidth(0)
			if q.Balance != "" {
				small(q.Balance, p.Foreground).FontWeight(500).Shrink(0)
			}
			on := slices.Contains(g.pinned(), q.ID)
			if on || row.Hovered() {
				icon, label := sbIPin, i18n.T("sidebar.quota.pin", "Show in the sidebar")
				if on {
					icon, label = sbIPinFill, i18n.T("sidebar.quota.unpin", "Take out of the sidebar")
				}
				pb := ui.ButtonBase(c.Key("pin")).Size(19.5, 19.5).Shrink(0).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
				if pb.Hovered() {
					pb.Background(p.Muted)
				}
				pb.Children(func() { ui.Icon(c, icon).Size(11, 11).TextColor(p.MutedForeground) })
				if pb.Clicked() {
					g.togglePin(q.ID)
				}
			}
		})
		group := ""
		for i, w := range quotaByGroup(q.Windows) {
			// The models a window is for stand once above their windows:
			// beside them there is only room for one of the two names.
			if w.Group != group {
				group = w.Group
				if group != "" {
					name := small(group, p.Foreground.Alpha(0.8)).PaddingStart(20.5)
					if i > 0 {
						name.Margin(3.25, 0, 0, 0)
					}
				}
			}
			w.Group = ""
			ui.Row(c.Key(i)).Height(16.25).Gap(8).AlignItems(ui.Center).PaddingStart(20.5).Children(func() {
				if w.Text != "" || w.Unlimited {
					small(gwQuotaWindowName(w), p.MutedForeground).Grow(1).MinWidth(0)
					small(gwQuotaWindowLeft(w), p.MutedForeground).Shrink(1).MinWidth(0)
					return
				}
				left := max(0, min(100, 100-w.Used))
				ink := p.Foreground.Alpha(0.55)
				switch {
				case left <= quotaLow:
					ink = brOaRed500
				case left <= 30:
					ink = brOaYellow
				}
				small(gwQuotaWindowName(w), p.MutedForeground).Width(quotaNameW).Shrink(0)
				ui.Row(c).Height(3).Grow(1).MinWidth(0).Radius(999).Background(p.Foreground.Alpha(0.08)).Clip().Children(func() {
					ui.Box(c).Height(3).Grow(float32(left / 100)).Background(ink)
					ui.Box(c).Height(3).Grow(float32(1 - left/100))
				})
				small(brOaPct(math.Round(left)), p.Foreground).FontWeight(500).Width(quotaLeftW).Shrink(0).TextAlign(ui.End)
				reset, full := "", ""
				if w.ResetsAt != "" {
					now := time.Now()
					reset = brOaClT("resetsAt", "resets {{time}}", "time", quotaResetTime(w.ResetsAt, now))
					full = brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(w.ResetsAt, now))
				}
				at := small(reset, p.MutedForeground).Width(quotaResetW).Shrink(0).TextAlign(ui.End)
				if full != reset {
					at.Tooltip(full)
				}
			})
		}
		if q.AsOf != "" {
			small(gwQuotaT("asOf", "as of {{time}}", "time", brOaResetTime(q.AsOf, time.Now())), p.MutedForeground).PaddingStart(20.5)
		}
	})
}
