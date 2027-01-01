package app

import (
	"context"
	"encoding/json"
	"maps"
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
	quotaWinKey  = "alma-quota-windows"

	quotaPanelW = 332
	quotaNameW  = 96 // the windows' names, so every bar starts at one line
	quotaLeftW  = 34
	quotaResetW = 88
)

type quotaGlance struct {
	from     map[string]*quotaFrom // by computer; "" is this one
	open     bool
	machOpen bool // collapsible Machine (CPU / Memory / Disk) section inside quotaPanel
	pres     presence
	pins     []string // the accounts chosen for the foot, by id; nil until read
	// wins are the windows chosen as an account's figures, by its id
	// (quotaWinID); an account without any shows its tightest.
	wins map[string][]string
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
// it counts by group. Antigravity's is Gemini's: what it lends of Claude and
// GPT hid that Gemini was nearly used up (X: @Gordo_Cheung). A window of one
// model only ("7 days · Fable") is not the account's. ok is false when no
// window gives a figure.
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
	if quotaVendor(q) == "agy" {
		own := slices.DeleteFunc(slices.Clone(groups), func(g string) bool { return !strings.Contains(strings.ToLower(g), "gemini") })
		if len(own) > 0 {
			groups = own
		}
	}
	for i, g := range groups {
		if t := least[g]; i == 0 || t.left > left {
			left, by, ok = t.left, t.by, true
		}
	}
	return left, by, ok
}

// quotaWinID names a window within its account.
func quotaWinID(w api.GatewayQuotaWindow) string { return w.Group + "|" + w.Name }

// quotaMark is one figure in the foot, and the window it is of.
type quotaMark struct {
	text string
	low  bool
	by   api.GatewayQuotaWindow
	win  bool // by is set
}

// quotaFigures are the account's figures in the foot: the windows chosen for
// it, in the panel's order, else the one that says what is left.
func quotaFigures(q *api.QuotaAccount, wins []string) (out []quotaMark) {
	if len(wins) > 0 {
		for _, w := range quotaByGroup(q.Windows) {
			if w.Text == "" && !w.Unlimited && slices.Contains(wins, quotaWinID(w)) {
				left := max(0, min(100, 100-w.Used))
				out = append(out, quotaMark{brOaPct(math.Round(left)), left <= quotaLow, w, true})
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	text, low := quotaFigure(q)
	if text == "" {
		return nil
	}
	_, by, ok := quotaLeft(q)
	return []quotaMark{{text, low, by, ok}}
}

// quotaFigure is the account's figure in the foot when none is chosen.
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
// vendor's: those with a window chosen, or the one with the most left, which
// is the one to go on with. This computer's logins stand before another's:
// work here can't go on with those.
func quotaChosen(list []*api.QuotaAccount, pins []string, wins map[string][]string) (out []*api.QuotaAccount) {
	for _, q := range list {
		if text, _ := quotaFigure(q); text != "" && slices.Contains(pins, q.ID) {
			out = append(out, q)
		}
	}
	if len(out) > 0 {
		return out
	}
	at, picked := map[string]int{}, map[string]bool{}
	for _, q := range list {
		if len(wins[q.ID]) > 0 {
			picked[quotaVendor(q)] = true
		}
	}
	for _, q := range list {
		left, _, ok := quotaLeft(q)
		if !ok {
			continue // a bare balance only when asked for
		}
		v := quotaVendor(q)
		i, seen := at[v]
		if picked[v] {
			if len(wins[q.ID]) > 0 {
				out = append(out, q)
			}
		} else if !seen {
			at[v] = len(out)
			out = append(out, q)
		} else if far := q.Machine != ""; far != (out[i].Machine != "") {
			if !far {
				out[i] = q
			}
		} else if most, _, _ := quotaLeft(out[i]); left > most {
			out[i] = q
		}
	}
	return out
}

func (g *quotaGlance) load() {
	if g.read {
		return
	}
	g.read = true
	if raw, ok := cvLocalGet(quotaPinKey); ok {
		_ = json.Unmarshal([]byte(raw), &g.pins)
	}
	if raw, ok := cvLocalGet(quotaWinKey); ok {
		_ = json.Unmarshal([]byte(raw), &g.wins)
	}
}

func (g *quotaGlance) pinned() []string {
	g.load()
	return g.pins
}

func (g *quotaGlance) windows() map[string][]string {
	g.load()
	return g.wins
}

func (g *quotaGlance) keep(pins []string, wins map[string][]string) {
	g.pins, g.wins = pins, wins
	raw, _ := json.Marshal(pins)
	cvLocalSet(quotaPinKey, string(raw))
	raw, _ = json.Marshal(wins)
	cvLocalSet(quotaWinKey, string(raw))
}

// togglePin puts an account in the foot or takes it out, with the windows
// chosen of it. The first one pinned keeps the accounts that already have a
// window chosen: theirs were put there too.
func (g *quotaGlance) togglePin(id string) {
	pins, wins := slices.Clone(g.pinned()), maps.Clone(g.windows())
	if i := slices.Index(pins, id); i >= 0 {
		pins = slices.Delete(pins, i, i+1)
		delete(wins, id)
	} else {
		if len(pins) == 0 {
			pins = slices.Sorted(maps.Keys(wins))
		}
		if !slices.Contains(pins, id) {
			pins = append(pins, id)
		}
	}
	g.keep(pins, wins)
}

// toggleWindow makes a window one of its account's figures in the foot, or
// no longer one. With accounts pinned, the account is pinned with it.
func (g *quotaGlance) toggleWindow(id, win string) {
	pins, wins := slices.Clone(g.pinned()), maps.Clone(g.windows())
	if wins == nil {
		wins = map[string][]string{}
	}
	of := slices.Clone(wins[id])
	if i := slices.Index(of, win); i >= 0 {
		of = slices.Delete(of, i, i+1)
	} else {
		of = append(of, win)
		if len(pins) > 0 && !slices.Contains(pins, id) {
			pins = append(pins, id)
		}
	}
	if wins[id] = of; len(of) == 0 {
		delete(wins, id)
	}
	g.keep(pins, wins)
}

// quotaTip is a figure's line in the tooltip.
func quotaTip(q *api.QuotaAccount, m quotaMark, now time.Time) string {
	s := q.Name
	if q.Label != "" {
		s += " · " + q.Label
	}
	if m.win {
		s += " · " + gwQuotaWindowName(m.by) + " · " + brOaClT("left", "{{pct}} left", "pct", m.text)
		if m.by.ResetsAt != "" {
			s += " · " + brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(m.by.ResetsAt, now))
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
	quotaMarkFig = 5 // between two figures of one account
	quotaMarkSep = 8
	quotaMarkPad = 5.6875
)

// quotaShown is an account in the foot with its figures.
type quotaShown struct {
	q      *api.QuotaAccount
	figs   []quotaMark
	chosen bool // the figures were, in the panel
}

// quotaFit leaves out what a foot with room for that much has no place for,
// from the end: the accounts Alma picked itself before a figure someone
// chose.
func quotaFit(marks []quotaShown, room float32, wide func(text string) float32) []quotaShown {
	if len(marks) > quotaMarkMax {
		marks = marks[:quotaMarkMax]
	}
	marks = slices.Clone(marks) // what is left out here is asked for again
	for len(marks) > 0 {
		need := float32(len(marks)-1) * quotaMarkSep
		last := len(marks) - 1
		for i, m := range marks {
			need += quotaMarkBox + quotaMarkGap + float32(len(m.figs)-1)*quotaMarkFig
			for _, f := range m.figs {
				need += wide(f.text)
			}
			if !m.chosen {
				last = i
			}
		}
		if need <= room {
			break
		}
		if m := &marks[last]; m.chosen && len(m.figs) > 1 {
			m.figs = m.figs[:len(m.figs)-1]
		} else {
			marks = slices.Delete(marks, last, last+1)
		}
	}
	return marks
}

// listed is the chosen accounts with their figures.
func (g *quotaGlance) listed(list []*api.QuotaAccount) []quotaShown {
	var marks []quotaShown
	for _, q := range quotaChosen(list, g.pinned(), g.windows()) {
		wins := g.windows()[q.ID]
		if figs := quotaFigures(q, wins); len(figs) > 0 {
			marks = append(marks, quotaShown{q, figs, len(wins) > 0})
		}
	}
	return marks
}

func quotaWide(c *ui.Context) func(text string) float32 {
	return func(text string) float32 {
		tw, _ := c.MeasureText(0, ui.Span{Text: text, Size: 11, Weight: 500})
		return tw + 1
	}
}

// quotaRoomFor is how many figures a foot with room for that much shows.
func (a *App) quotaRoomFor(c *ui.Context, f *quotaFrom, room float32) int {
	if f == nil || len(f.accounts) == 0 {
		return 0
	}
	n := 0
	for _, m := range quotaFit(a.sb.quota.listed(quotaOrder(f.accounts)), room-2*quotaMarkPad, quotaWide(c)) {
		n += len(m.figs)
	}
	return n
}

// quotaMarks draws as many of the chosen accounts as fit in a foot w wide
// with taken of it in use.
func (a *App) quotaMarks(c *ui.Context, p *theme.Palette, f *quotaFrom, w, taken float32) {
	g := &a.sb.quota
	if f == nil || len(f.accounts) == 0 {
		g.open = false
		return
	}
	list := quotaOrder(f.accounts)
	marks := quotaFit(g.listed(list), w-taken-2*quotaMarkPad, quotaWide(c))
	var tips []string
	now := time.Now()
	for _, m := range marks {
		for _, f := range m.figs {
			tips = append(tips, quotaTip(m.q, f, now))
		}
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
				for i, f := range m.figs {
					fg := p.MutedForeground
					if f.low {
						fg = brOaRed500
					}
					if m.q.AsOf != "" {
						fg = fg.Alpha(0.55) // the figure of an earlier day
					}
					t := ui.Text(c, f.text).FontSize(11).FontWeight(500).LineHeight(lhXs).TextColor(fg).NoWrap()
					if i > 0 {
						t.Margin(0, 0, 0, quotaMarkFig-quotaMarkGap)
					}
				}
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
				// Off is here, where the figures are: in Settings alone nobody
				// found it (X: @daijie).
				off := i18n.T("sidebar.quota.off", "Turn off")
				ob := ui.ButtonBase(c.Key("off")).Size(22.75, 22.75).Shrink(0).Radius(radiusSm).Justify(ui.Center).AlignItems(ui.Center).
					Label(off).Tooltip(off)
				if ob.Hovered() {
					ob.Background(p.Muted)
				}
				ob.Children(func() {
					ui.Icon(c, sbIEyeOff).Size(11.375, 11.375).TextColor(p.MutedForeground)
				})
				if ob.Clicked() {
					a.quotaTurn(false)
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
					if f == g.from[""] {
						a.quotaMachineSection(c, p, g, len(list) > 0)
					}
				})
			})
		})
	})
	if !keep {
		g.open = false
	}
}

// quotaTurn shows the figures, or takes them away: the same check as Settings
// → General → Features to show. Hidden, no server asks a vendor for them.
func (a *App) quotaTurn(on bool) {
	r := a.rcRoot()
	was, _ := r.localTree()["general"].(map[string]any)
	next := maps.Clone(was)
	if next == nil {
		next = map[string]any{}
	}
	ids := []any{}
	if l, ok := was["hiddenFeatures"].([]any); ok {
		ids = slices.DeleteFunc(slices.Clone(l), func(v any) bool { return v == featQuota })
	}
	if !on {
		ids = append(ids, featQuota)
	}
	next["hiddenFeatures"] = ids
	write := r.settingsWrite(map[string]any{"general": next})
	if write == nil {
		return
	}
	a.sb.quota.open = false
	r.localTreeSet("general", next)
	if s := &r.sw; s.saved != nil { // an open settings window shows it, and does not write it back
		if g, ok := s.saved["general"].(map[string]any); ok {
			g["hiddenFeatures"] = slices.Clone(ids)
		}
		if s.local != nil {
			s.set(hiddenFeaturesPath, slices.Clone(ids))
		}
	}
	go func() {
		if err := write(); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
	if on {
		return
	}
	it := a.pushToast(toastPlain, i18n.T("sidebar.quota.offDone", "Quota left is off"),
		i18n.T("sidebar.quota.offHint", "Nothing is read any more. Turn it on again in Settings → General → Features to show."))
	it.action = i18n.T("common.undo", "Undo")
	it.onAction = func() { a.quotaTurn(true) }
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
			id := quotaWinID(w)
			w.Group = ""
			if w.Text != "" || w.Unlimited {
				ui.Row(c.Key(i)).Height(16.25).Gap(8).AlignItems(ui.Center).PaddingStart(20.5).Children(func() {
					small(gwQuotaWindowName(w), p.MutedForeground).Grow(1).MinWidth(0)
					small(gwQuotaWindowLeft(w), p.MutedForeground).Shrink(1).MinWidth(0)
				})
				continue
			}
			// The whole line is the window's pin; its mark stands under the
			// account's own.
			on := slices.Contains(g.windows()[q.ID], id)
			icon, label := sbIPin, i18n.T("sidebar.quota.pin", "Show in the sidebar")
			if on {
				icon, label = sbIPinFill, i18n.T("sidebar.quota.unpin", "Take out of the sidebar")
			}
			line := ui.ButtonBase(c.Key(i)).Height(16.25).Gap(8).Justify(ui.Start).AlignItems(ui.Center).
				Label(gwQuotaWindowName(w) + ": " + label).Tooltip(label)
			if line.Clicked() {
				g.toggleWindow(q.ID, id)
			}
			name := p.MutedForeground
			if line.Hovered() {
				name = p.Foreground
			}
			line.Children(func() {
				ui.Row(c).Size(12.5, 14).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					if on || line.Hovered() {
						ui.Icon(c, icon).Size(10, 10).TextColor(p.MutedForeground)
					}
				})
				left := max(0, min(100, 100-w.Used))
				ink := p.Foreground.Alpha(0.55)
				switch {
				case left <= quotaLow:
					ink = brOaRed500
				case left <= 30:
					ink = brOaYellow
				}
				small(gwQuotaWindowName(w), name).Width(quotaNameW).Shrink(0)
				now := time.Now()
				remFrac, hasPace := quotaPacingRemFrac(w, now)
				ui.Box(c).Height(7).Grow(1).MinWidth(0).Justify(ui.Center).Children(func() {
					ui.Row(c).Height(3).FillWidth().Radius(999).Background(p.Foreground.Alpha(0.08)).Clip().Children(func() {
						ui.Box(c).Height(3).Grow(float32(left / 100)).Background(ink)
						ui.Box(c).Height(3).Grow(float32(1 - left/100))
					})
					if hasPace {
						ui.Box(c).Absolute().LeftPercent(float32(remFrac * 100)).Top(0).Bottom(0).
							Width(1.25).Radius(1).Background(p.Foreground.Alpha(0.55)).PassThrough()
					}
				})
				small(brOaPct(math.Round(left)), p.Foreground).FontWeight(500).Width(quotaLeftW).Shrink(0).TextAlign(ui.End)
				reset, full := "", ""
				if w.ResetsAt != "" {
					reset = brOaClT("resetsAt", "resets {{time}}", "time", quotaResetTime(w.ResetsAt, now))
					full = brOaClT("resetsAt", "resets {{time}}", "time", brOaResetTime(w.ResetsAt, now))
					if hasPace {
						full += " · " + i18n.T("sidebar.quota.windowLeft", "{{pct}} of window left", "pct", brOaPct(math.Round(remFrac*100)))
					}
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

var quotaICpu = lucide(`<rect width="16" height="16" x="4" y="4" rx="2"/><rect width="6" height="6" x="9" y="9" rx="1"/><path d="M15 2v2"/><path d="M15 20v2"/><path d="M2 15h2"/><path d="M2 9h2"/><path d="M20 15h2"/><path d="M20 9h2"/><path d="M9 2v2"/><path d="M9 20v2"/>`)

// quotaWindowDuration resolves a quota window's total duration from its
// explicit WindowSeconds or well-known window name.
func quotaWindowDuration(name string, windowSecs int) time.Duration {
	if windowSecs > 0 {
		return time.Duration(windowSecs) * time.Second
	}
	low := strings.ToLower(strings.TrimSpace(name))
	if _, after, ok := strings.Cut(low, " · "); ok {
		low = strings.TrimSpace(after)
	}
	switch {
	case strings.Contains(low, "5 hour") || strings.Contains(low, "5h") || low == "session":
		return 5 * time.Hour
	case strings.Contains(low, "24 hour") || strings.Contains(low, "1 day") || strings.Contains(low, "daily"):
		return 24 * time.Hour
	case strings.Contains(low, "7 day") || strings.Contains(low, "7d") || strings.Contains(low, "weekly"):
		return 7 * 24 * time.Hour
	case strings.Contains(low, "30 day") || strings.Contains(low, "monthly"):
		return 30 * 24 * time.Hour
	}
	return 0
}

// quotaPacingRemFrac returns the fraction of the reset window remaining
// (strictly in (0, 1)) so a hairline pacing tick can mark elapsed time
// against remaining quota on the bar.
func quotaPacingRemFrac(w api.GatewayQuotaWindow, now time.Time) (float64, bool) {
	if w.ResetsAt == "" {
		return 0, false
	}
	dur := quotaWindowDuration(w.Name, w.WindowSeconds)
	if dur <= 0 {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, w.ResetsAt)
	if err != nil {
		return 0, false
	}
	rem := t.Sub(now)
	if rem <= 0 || rem >= dur {
		return 0, false
	}
	return float64(rem) / float64(dur), true
}

// quotaMachineSection renders real local CPU / Memory / Disk telemetry at the
// bottom of the Quota popover (sampled lazily only while the popover is open).
func (a *App) quotaMachineSection(c *ui.Context, p *theme.Palette, g *quotaGlance, divider bool) {
	if !sysStatsSupported() {
		return
	}
	st := a.sysStatsRead()
	if g.open {
		c.After(sysStatsInterval)
	}
	if !st.OK {
		return
	}
	if divider {
		ui.Box(c.Key("line-machine")).Height(1).Shrink(0).Margin(0, 6.5).Background(p.Border.Alpha(0.6))
	}
	small := func(text string, fg ui.Color) ui.Element {
		return ui.Text(c, text).FontSize(11).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…")
	}
	barRow := func(key, label, value string, frac float64) {
		frac = max(0, min(1, frac))
		ink := p.Foreground.Alpha(0.55)
		if frac >= 0.90 {
			ink = brOaRed500
		} else if frac >= 0.75 {
			ink = brOaYellow
		}
		ui.Column(c.Key(key)).Gap(3).PaddingStart(20.5).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				small(label, p.MutedForeground).Grow(1).MinWidth(0)
				small(value, p.Foreground).FontWeight(500).FontFeatures("tnum").Shrink(0)
			})
			ui.Row(c).Height(3).FillWidth().Radius(999).Background(p.Foreground.Alpha(0.08)).Clip().Children(func() {
				ui.Box(c).Height(3).Grow(float32(frac)).Background(ink)
				ui.Box(c).Height(3).Grow(float32(1 - frac))
			})
		})
	}
	ui.Column(c.Key("quota-machine")).Padding(6.5).Gap(4.5).Children(func() {
		hdr := ui.ButtonBase(c.Key("mach-toggle")).Height(19.5).Gap(6.5).Radius(radiusSm).AlignItems(ui.Center).FillWidth().
			Label(i18n.T("sidebar.quota.machine", "Machine"))
		if hdr.Hovered() {
			hdr.Background(p.Muted.Alpha(0.45))
		}
		hdr.Children(func() {
			ui.Icon(c, quotaICpu).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, i18n.T("sidebar.quota.machine", "Machine")).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).NoWrap().Shrink(0)
			if !g.machOpen {
				small(i18n.T("sidebar.quota.cpu", "CPU"), p.MutedForeground).Shrink(0)
			}
			ui.Spacer(c)
			if !g.machOpen {
				small(brOaPct(math.Round(st.CPUPct)), p.Foreground).FontWeight(500).FontFeatures("tnum").Shrink(0)
			}
			ch := ui.Icon(c, luChevronRight).Size(11, 11).TextColor(p.MutedForeground).Shrink(0)
			if g.machOpen {
				ch.Rotate(90)
			}
		})
		if hdr.Clicked() {
			g.machOpen = !g.machOpen
		}
		if g.machOpen {
			barRow("m-cpu", i18n.T("sidebar.quota.cpu", "CPU"), brOaPct(math.Round(st.CPUPct)), st.CPUPct/100)
			if st.MemTotalGB > 0 {
				barRow("m-mem", i18n.T("sidebar.quota.memory", "Memory"), fmtGB(st.MemUsedGB)+" / "+fmtGB(st.MemTotalGB), st.MemUsedGB/st.MemTotalGB)
			}
			if st.DiskTotalGB > 0 {
				barRow("m-disk", i18n.T("sidebar.quota.disk", "Disk"), fmtGB(st.DiskUsedGB)+" / "+fmtGB(st.DiskTotalGB), st.DiskUsedGB/st.DiskTotalGB)
			}
		}
	})
}
