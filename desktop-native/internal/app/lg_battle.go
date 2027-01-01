package app

// The battle (docs/legion.md, "The battle"): one operation's view —
// briefing, battle, debrief — drawn by lgBattle wherever it shows: the
// dock's Legion tab beside the commander's or a member's chat, and the
// Legion page. The squad bar over a chat's composer opens the tab;
// ⌘1–9 open the members' chats and ⌘0 the commander's, with no motion.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const artTabLegion = "legion"

var (
	lgIStop  = lucide(`<rect x="5" y="5" width="14" height="14" rx="2"/>`)
	lgIPause = lucide(`<rect x="14" y="4" width="4" height="16" rx="1"/><rect x="6" y="4" width="4" height="16" rx="1"/>`)
	lgISend  = lucide(`<path d="m5 12 7-7 7 7"/><path d="M12 19V5"/>`)
)

// lgOpEntry is one cached operation view: by a chat's ref ("ref:…") or by
// the operation's id ("op:…").
type lgOpEntry struct {
	view     *api.LegionOpView
	at       time.Time
	fetching bool
	missing  bool // 404: no operation here
	stale    bool
	seq      int
}

// lgOpUI is the controls' state for one operation.
type lgOpUI struct {
	order    string
	to       string // the member the order goes to; "" is the commander
	focus    bool   // Order… was picked: the input takes focus once
	choices  map[string]string
	menu     string // the member whose menu is open
	menuOpen bool
	menuPres presence
	swap     string // the member Swap is open for
	swapPres presence
	model    string
	feedAll  bool
	retry    bool
	retPres  presence
	words    map[string]*string // a question's id → the answer being typed
	typing   string             // the question whose field takes the focus once
	reveal   string             // what the squad bar was pressed for: "asks", "go"
}

type lgBattleState struct {
	ops  map[string]*lgOpEntry
	ui   map[string]*lgOpUI
	busy string

	perk     string // the unit whose perk choice is open
	perkPres presence
}

var (
	lgBattlesMu sync.Mutex
	lgBattles   = map[lgKey]*lgBattleState{}
)

func (a *App) lgb() *lgBattleState {
	k := lgKey{a, a.lgHost()} // each computer's operations (lg_page.go)
	lgBattlesMu.Lock()
	defer lgBattlesMu.Unlock()
	st := lgBattles[k]
	if st == nil {
		st = &lgBattleState{ops: map[string]*lgOpEntry{}, ui: map[string]*lgOpUI{}}
		lgBattles[k] = st
	}
	return st
}

func (st *lgBattleState) opUI(id string) *lgOpUI {
	u := st.ui[id]
	if u == nil {
		u = &lgOpUI{choices: map[string]string{}, words: map[string]*string{}}
		st.ui[id] = u
	}
	return u
}

// ---- data ----

// lgOpRefresh is how often a shown operation in progress is fetched again
// without a legion_changed (a member's state is read every 4 s).
const lgOpRefresh = 8 * time.Second

// lgOpWant is the operation for key ("ref:<chat ref>" or "op:<id>"),
// fetching it when it is not here yet or is stale. nil while it loads or
// when there is none.
func (a *App) lgOpWant(key string) *api.LegionOpView {
	if key == "ref:" || key == "op:" || a.lgClient() == nil || a.lg().unsupported {
		return nil
	}
	st := a.lgb()
	e := st.ops[key]
	if e == nil {
		e = &lgOpEntry{}
		st.ops[key] = e
	}
	if !e.fetching && (e.at.IsZero() || e.stale) {
		a.lgOpFetch(key, e)
	}
	if e.missing {
		return nil
	}
	return e.view
}

func (a *App) lgOpFetch(key string, e *lgOpEntry) {
	st := a.lgb()
	cl := a.lgClient()
	e.fetching, e.stale = true, false
	e.seq++
	seq := e.seq
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		var v *api.LegionOpView
		var err error
		if id, ok := strings.CutPrefix(key, "op:"); ok {
			v, err = cl.LegionOpByID(ctx, id)
		} else {
			v, err = cl.LegionOpFor(ctx, strings.TrimPrefix(key, "ref:"))
		}
		a.update(func() {
			e.fetching = false
			if seq != e.seq {
				return
			}
			e.at = time.Now()
			var ae *api.Error
			switch {
			case errors.As(err, &ae) && ae.Status == 404:
				e.missing, e.view = true, nil
			case err != nil:
				// Keep what was shown; try again on the next refresh.
			default:
				e.missing, e.view = false, v
				lgOpShareOf(st, v)
			}
			if e.view != nil && e.view.Op.State == "active" {
				time.AfterFunc(lgOpRefresh, func() { a.update(func() { e.stale = true }) })
			}
		})
	}()
}

// lgOpShare puts a fresh view under every key that shows the same
// operation, so an action's answer shows at once everywhere.
func (a *App) lgOpShare(v *api.LegionOpView) {
	lgOpShareOf(a.lgb(), v)
}

func lgOpShareOf(st *lgBattleState, v *api.LegionOpView) {
	if st == nil || v == nil {
		return
	}
	for k, e := range st.ops {
		if e.view != nil && e.view.Op.ID == v.Op.ID || k == "op:"+v.Op.ID {
			e.view, e.missing = v, false
			if e.at.IsZero() {
				e.at = time.Now()
			}
		}
	}
}

// lgOpStale marks every cached operation for a fetch when next shown (on
// legion_changed).
func (a *App) lgOpStale() {
	a.lgOpStaleHost(a.lgHost())
}

func (a *App) lgOpStaleHost(host string) {
	lgBattlesMu.Lock()
	st := lgBattles[lgKey{a, host}]
	lgBattlesMu.Unlock()
	if st == nil {
		return
	}
	for _, e := range st.ops {
		e.stale = true
	}
}

// lgOpDo runs an operation action (POST /api/legion/<action>); its answer
// replaces the view. busy names the button that spins.
func (a *App) lgOpDo(v *api.LegionOpView, busy, action string, body map[string]any, done func()) {
	st := a.lgb()
	cl := a.lgClient()
	if cl == nil || v == nil || st.busy != "" {
		return
	}
	st.busy = busy
	id := v.Op.ID
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		out, err := cl.LegionOpAction(ctx, action, id, body)
		a.update(func() {
			st.busy = ""
			if err != nil {
				a.showError(lgErrText(err))
				return
			}
			lgOpShareOf(st, out)
			if done != nil {
				done()
			}
		})
	}()
}

// lgPausedText says that the operation rests: stopped by the user, or
// paused.
func lgPausedText(op *api.LegionOp) string {
	if op.Stopped() {
		return i18n.T("legion.op.stopped", "Stopped")
	}
	return i18n.T("legion.op.paused", "Paused")
}

// lgResumeBtn lets a paused or stopped operation go on.
func (a *App) lgResumeBtn(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	st := a.lgb()
	if g4Btn(c.Key("lg-resume"), p, g4B{v: g4Outline, sm: true, icon: lgIPlay, iconSize: 10, label: i18n.T("legion.resume", "Resume"), spin: st.busy == "pause", disabled: st.busy != ""}).Clicked() {
		a.lgOpDo(v, "pause", "pause", map[string]any{"paused": false}, nil)
	}
}

// lgStopWithLead is the Stop of an agent's chat for the operation that
// chat commands: the squad stops with its commander. Call it on the UI
// thread and run what it returns off it, once the commander's turn is
// stopped (or could not be). An Alma commander needs none of this: the
// server sees its stop itself.
func (a *App) lgStopWithLead(sel *hdcSel) func(leadStopped bool) {
	ref := lgRefForHost(leadSelRef(sel), a.lgHost())
	v, cl := a.lgOpWant("ref:"+ref), a.lgClient()
	if ref == "" || cl == nil || v == nil || v.Op.State != "active" || v.Op.Lead != ref {
		return func(bool) {}
	}
	id := v.Op.ID
	return func(leadStopped bool) {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), time.Minute)
		defer cancel()
		out, err := cl.LegionOpAction(ctx, "stop", id, map[string]any{"leadStopped": leadStopped})
		a.update(func() {
			if err != nil {
				a.showError(lgErrText(err))
				return
			}
			lgOpShareOf(a.lgb(), out)
		})
	}
}

// lgRefForHost puts a Lead ref in the terms of host's server: a pane of
// host's own herdr is "herdr:<pane>" there, not "herdr:<host>/<pane>".
func lgRefForHost(ref, host string) string {
	if host != "" {
		if pane, ok := strings.CutPrefix(ref, "herdr:"+host+"/"); ok {
			return "herdr:" + pane
		}
	}
	return ref
}

// lgHereRef is the chat on screen as a Lead ref on its Legion server: an
// Alma chat, or a herdr pane.
func (a *App) lgHereRef() string {
	if a.current != "" {
		return leadAlmaRef(a.current)
	}
	if a.hdsOn() {
		return lgRefForHost(leadSelRef(a.hdcSelection()), a.lgHost())
	}
	return ""
}

// lgHere is the operation in progress the chat on screen belongs to.
func (a *App) lgHere() *api.LegionOpView {
	ref := a.lgHereRef()
	if ref == "" {
		return nil
	}
	v := a.lgOpWant("ref:" + ref)
	if v == nil || v.Op.State != "active" {
		return nil
	}
	return v
}

// lgOpenRef opens a member's or the commander's chat: an Alma thread, or a
// herdr pane here or on another computer.
//
// On another computer's Legion a ref is that computer's: its Alma chat,
// shown through its remote chat, or a pane of its herdr.
func (a *App) lgOpenRef(ref string) {
	a.lgOpenRefOn(a.lg().host, ref)
}

func (a *App) lgOpenRefOn(on, ref string) {
	switch {
	case strings.HasPrefix(ref, "alma:"):
		route := strings.TrimPrefix(ref, "alma:")
		if on == "" {
			a.hdsHoldCurrentSideForCrossOpen(false)
			a.navigate(route)
			return
		}
		r := a.rcRoot()
		k := r.rcKid(on)
		if k == nil {
			return
		}
		r.rcPick(on, false) // leaves Herdr for Alma's side, showing that computer
		k.navigate(route)
	case strings.HasPrefix(ref, "herdr:"):
		rest := strings.TrimPrefix(ref, "herdr:")
		host := herdr.LocalHostID
		if on != "" {
			host = on
		} else if a.rc.parent != nil && a.rc.host != "" {
			host = a.rc.host
		}
		if i := strings.Index(rest, "/"); i > 0 {
			host, rest = rest[:i], rest[i+1:]
		}
		a.hdsHoldCurrentSideForCrossOpen(true)
		a.rcRoot().hdsOpenPane(host, rest)
	}
}

// ---- ⌘0–9 ----

// lgShortcuts: in a chat of an operation in progress, ⌘1–9 open the
// members' chats by their number and ⌘0 the commander's, at once. It
// reports whether it owns the digits this frame (the sidebar's ⌘1–9 then
// waits).
func (a *App) lgShortcuts(c *ui.Context) bool {
	if !a.lgOwnsDigits() {
		return false
	}
	v := a.lgHere()
	here := a.lgHereRef()
	if c.Shortcut(ui.Cmd, ui.Key0) {
		a.lgToCommander()
	}
	for i := 1; i <= 9; i++ {
		if !c.Shortcut(ui.Cmd, ui.Key1+ui.Key(i-1)) {
			continue
		}
		for _, m := range v.Op.Members {
			if m.N == i && m.Ref != "" && m.Ref != here {
				a.lgOpenRef(m.Ref)
			}
		}
	}
	return true
}

// lgOwnsDigits: the chat on screen is in an operation past its briefing,
// so ⌘1–9 are its members' rather than the sidebar's.
func (a *App) lgOwnsDigits() bool {
	v := a.lgHere()
	return v != nil && v.Op.Phase != "briefing" && !v.Op.ScoutOnly
}

// lgToCommander opens the commander's chat from a member's (⌘0; the View
// menu's Actual Size holds the key on macOS and asks here first). It
// reports whether the chat on screen is in an operation, where ⌘0 is
// this rather than the zoom.
func (a *App) lgToCommander() bool {
	v := a.lgHere()
	if v == nil || v.Op.Phase == "briefing" {
		return false
	}
	if v.Op.Lead != a.lgHereRef() {
		a.lgOpenRef(v.Op.Lead)
	}
	return true
}

// ---- labels ----

func lgMemberState(m api.LegionMember) string {
	switch m.State {
	case "pending":
		if m.Round > 0 {
			return i18n.T("legion.m.waitRound", "Waits for round {{n}}", "n", strconv.Itoa(m.Round))
		}
		return i18n.T("legion.m.pending", "Standing by")
	case "starting":
		return i18n.T("legion.m.starting", "Starting")
	case "working":
		if m.Reworking {
			return i18n.T("legion.m.reworking", "Reworking")
		}
		return i18n.T("legion.m.working", "Advancing")
	case "needs_you":
		return i18n.T("legion.m.needsYou", "Asking")
	case "done", "idle":
		return i18n.T("legion.m.done", "Done")
	case "error":
		return i18n.T("legion.m.error", "Error")
	case "stopped", "missing":
		return i18n.T("legion.m.stopped", "Stopped")
	case "withdrawn":
		return i18n.T("legion.m.withdrawn", "Withdrawn")
	}
	return m.State
}

func lgMoney(v float64) string { return "$" + strconv.FormatFloat(v, 'f', 2, 64) }

func lgMins(m float64) string {
	if m < 1 {
		return "<1m"
	}
	if m >= 60 {
		return fmt.Sprintf("%dh %dm", int(m)/60, int(m)%60)
	}
	return strconv.Itoa(int(m+.5)) + "m"
}

func lgClock(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Format("15:04")
}

// lgOpMinutes is how long the operation has run (or ran).
func lgOpMinutes(op *api.LegionOp) float64 {
	end := op.EndedAt
	if end == 0 {
		end = time.Now().UnixMilli()
	}
	return float64(end-op.StartedAt) / 60000
}

func lgCommander(v *api.LegionOpView) string {
	for _, m := range v.Op.Members {
		if m.Role == "cmd" {
			return m.Callsign
		}
	}
	return ""
}

func lgOpMember(v *api.LegionOpView, cs string) *api.LegionMember {
	for i := range v.Op.Members {
		if v.Op.Members[i].Callsign == cs {
			return &v.Op.Members[i]
		}
	}
	return nil
}

// ---- the panel ----

// lgBattle is one operation: its briefing, the battle, or its debrief.
func (a *App) lgBattle(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	if v == nil {
		return
	}
	switch {
	case v.Op.State != "active":
		a.lgDebriefCard(c, p, v)
	case v.Op.Phase == "briefing" || v.Op.ScoutOnly:
		a.lgBriefCard(c, p, v)
	default:
		a.lgFight(c, p, v)
	}
	a.lgSwapDialog(c, p, v)
}

// lgCardHead is a card's head: its kind, the operation's name, a state.
func lgCardHead(c *ui.Context, p *theme.Palette, kind, name, state string) {
	ui.Row(c.Key("lg-ch")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, lgIFlag).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
		ui.Text(c, kind).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Shrink(0)
		ui.Text(c, name).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		ui.Spacer(c).Grow(1)
		if state != "" {
			lgChip(c, p, "lg-ch-st", state)
		}
	})
}

// ---- 04 briefing ----

func (a *App) lgBriefCard(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	st := a.lgb()
	op := &v.Op
	u := st.opUI(op.ID)
	ui.Column(c.Key("lg-brief-"+op.ID)).FillWidth().Gap(12).Padding(12, 14).Radius(10).Border(1, p.Border).Children(func() {
		state := i18n.T("legion.brief.pending", "To confirm")
		if op.ScoutOnly && op.Scouting != nil {
			state = i18n.T("legion.brief.scouted", "Scouted")
		}
		if op.Stopped() {
			state = lgPausedText(op)
		}
		lgCardHead(c, p, i18n.T("legion.brief.title", "Briefing"), v.Squad.Name+" · "+lgFormation(v.Squad.Formation), state)
		ui.Text(c, op.Task).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(.86)).MaxLines(3).Ellipsis("…")
		a.lgAsks(c, p, v, u)
		if sc := op.Scouting; sc != nil {
			line := i18n.T("legion.brief.scoutDone", "{{name}} scouted · read {{n}} files · {{t}}", "name", lgCallsign(sc.By), "n", strconv.Itoa(sc.Files), "t", lgMins(float64(sc.Ms)/60000))
			g4Xs(c, "✓ "+line, p.MutedForeground)
		} else {
			for _, m := range op.Members {
				if m.Role == "sco" && m.State != "withdrawn" {
					g4Xs(c, i18n.T("legion.brief.scouting", "{{name}} is scouting…", "name", lgCallsign(m.Callsign)), p.MutedForeground)
					break
				}
			}
		}
		if op.Board != nil {
			lgBoard(c, p, "lg-brief-board", op.Board, op.Members, 150)
			lgBoardLegend(c, p, op.Board)
		}
		if len(op.Rounds) == 0 {
			g4Xs(c, i18n.T("legion.brief.planning", "The commander is drawing up the plan…"), p.MutedForeground)
		}
		for i, rd := range op.Rounds {
			lgRoundRow(c, p, i, rd)
		}
		for _, cf := range op.Conflicts {
			a.lgConflictRow(c, p, u, cf)
		}
		if e := op.Estimate; e != nil {
			line := i18n.T("legion.brief.estimate", "Estimate {{t}} · {{cost}} ± {{spread}}", "t", lgMins(e.Minutes), "cost", lgMoney(e.Cost), "spread", strconv.FormatFloat(e.Spread, 'f', 2, 64))
			line += " · " + i18n.T("legion.order.budget", "Budget ${{n}}", "n", strconv.FormatFloat(v.Squad.Orders.Budget, 'f', -1, 64))
			ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
		}
		btns := ui.Row(c.Key("lg-brief-btns")).FillWidth().Gap(6).AlignItems(ui.Center)
		if u.reveal == "go" {
			u.reveal = ""
			btns.ScrollIntoView()
		}
		btns.Children(func() {
			if g4Btn(c.Key("lg-brief-open"), p, g4B{v: g4Ghost, sm: true, icon: lgIOpen, iconSize: 12, label: i18n.T("legion.op.open", "Open commander")}).Clicked() {
				a.lgOpenRef(op.Lead)
			}
			ui.Spacer(c).Grow(1)
			if g4Btn(c.Key("lg-brief-end"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.op.retreat", "Retreat"), disabled: a.lg().busy != ""}).Clicked() {
				a.lgRunDebrief(op.ID, false, true)
			}
			if op.Stopped() { // stopped while it was being planned; Go lets it go on too
				a.lgResumeBtn(c, p, v)
			}
			if g4Btn(c.Key("lg-brief-go"), p, g4B{v: g4Primary, sm: true, icon: lgIPlay, iconSize: 10, label: i18n.T("legion.brief.go", "Go"), spin: st.busy == "confirm", disabled: st.busy != ""}).Clicked() {
				choices := map[string]any{}
				for _, cf := range op.Conflicts {
					if ch := lgConflictPick(u, cf); ch != "" {
						choices[cf.ID] = ch
					}
				}
				a.lgOpDo(v, "confirm", "confirm", map[string]any{"choices": choices}, nil)
			}
		})
	})
}

// lgRoundRow is one round of the plan: its title, then who does what,
// where, on which base, in how long.
func lgRoundRow(c *ui.Context, p *theme.Palette, i int, rd api.LegionRound) {
	ui.Row(c.Key("rd-" + strconv.Itoa(i))).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, i18n.T("legion.round.n", "Round {{n}}", "n", strconv.Itoa(i+1))).Width(54).Shrink(0).FontSize(textXs).LineHeight(lhSm).TextColor(p.MutedForeground)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			title := rd.Title
			if rd.MaxRework > 0 {
				title += " · " + i18n.T("legion.round.maxRework", "sent back at most {{n}}×", "n", strconv.Itoa(rd.MaxRework))
			}
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(2)
			for j, t := range rd.Tasks {
				ui.Row(c.Key("t-" + strconv.Itoa(j))).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, lgCallsign(t.Callsign)).Width(60).Shrink(0).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…")
					what := t.What
					if t.Area != "" {
						what = t.Area + " — " + what
					}
					ui.Text(c, what).Grow(1).MinWidth(0).Shrink(1).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
					if t.Base != "" {
						ui.Text(c, t.Base).Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
					}
					if t.Est > 0 {
						ui.Text(c, strconv.Itoa(t.Est)+"m").Shrink(0).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
					}
				})
			}
		})
	})
}

// lgConflictKey keeps a pick with its files: a plan filed again numbers
// its conflicts anew, and the server refuses a choice that isn't one.
func lgConflictKey(cf api.LegionConflict) string { return cf.ID + " " + cf.Path }

func lgConflictPick(u *lgOpUI, cf api.LegionConflict) string {
	if ch, ok := u.choices[lgConflictKey(cf)]; ok {
		if _, who, _ := strings.Cut(ch, ":"); ch == "ignore" || slices.Contains(cf.Callsigns, who) {
			return ch
		}
	}
	if cf.Choice != "" {
		return cf.Choice
	}
	if len(cf.Callsigns) > 0 {
		return "owner:" + cf.Callsigns[0]
	}
	return "ignore"
}

// lgConflictRow is two or more members on the same files: who changes
// them alone, who goes first, or leave it.
func (a *App) lgConflictRow(c *ui.Context, p *theme.Palette, u *lgOpUI, cf api.LegionConflict) {
	names := make([]string, len(cf.Callsigns))
	for i, cs := range cf.Callsigns {
		names[i] = lgCallsign(cs)
	}
	cur := lgConflictPick(u, cf)
	ui.Column(c.Key("cf-"+cf.ID)).FillWidth().Gap(6).Padding(8, 10).Radius(8).Background(p.Foreground.Alpha(.035)).Children(func() {
		ui.Text(c, i18n.T("legion.conflict.text", "Conflict: {{names}} all change {{path}}", "names", strings.Join(names, ", "), "path", cf.Path)).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(3)
		ui.Row(c.Key("cf-opts")).FillWidth().Wrap().GapX(6).GapY(6).Children(func() {
			opts := []selOpt{}
			for _, cs := range cf.Callsigns {
				opts = append(opts, selOpt{"owner:" + cs, i18n.T("legion.conflict.owner", "{{name}} alone", "name", lgCallsign(cs))})
			}
			if len(cf.Callsigns) > 0 {
				opts = append(opts, selOpt{"first:" + cf.Callsigns[0], i18n.T("legion.conflict.first", "{{name}} first in round 1", "name", lgCallsign(cf.Callsigns[0]))})
			}
			opts = append(opts, selOpt{"ignore", i18n.T("legion.conflict.ignore", "Leave it")})
			for _, o := range opts {
				if lgPill(c, p, "cfo-"+o.value, o.label, o.value == cur) {
					u.choices[lgConflictKey(cf)] = o.value
				}
			}
		})
	})
}

// lgPill is a small choice: bordered, filled while chosen.
func lgPill(c *ui.Context, p *theme.Palette, key, label string, on bool) bool {
	b := ui.ButtonBase(c.Key(key)).Height(24).Padding(0, 9).Radius(12).AlignItems(ui.Center).Label(label).Shrink(0)
	fg := p.Foreground.Alpha(.8)
	switch {
	case on:
		b.Background(p.Foreground).Border(1, p.Foreground)
		fg = p.Background
	case b.Hovered():
		b.Background(p.Foreground.Alpha(.05)).Border(1, p.Border)
	default:
		b.Border(1, p.Border)
	}
	b.Transition(colorFade(hoverDuration))
	if b.Pressed() {
		b.Scale(.97, .97)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
	})
	return b.Clicked()
}

// ---- 05 battle ----

func (a *App) lgFight(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	st := a.lgb()
	op := &v.Op
	u := st.opUI(op.ID)
	ui.Column(c.Key("lg-fight-" + op.ID)).FillWidth().Gap(12).Children(func() {
		// The head: the squad, the rounds, the money, Stop and Pause.
		ui.Column(c.Key("lg-f-head")).FillWidth().Gap(8).Children(func() {
			state := i18n.T("legion.op.active", "In operation") + " · " + lgSince(op.StartedAt)
			if op.Paused {
				state = lgPausedText(op)
			}
			lgCardHead(c, p, v.Squad.Name, op.Task, "")
			ui.Row(c.Key("lg-f-meta")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, state).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).MinWidth(0).Shrink(1)
				ui.Spacer(c).Grow(1)
				money := lgMoney(op.Cost) + " / " + strconv.FormatFloat(v.Squad.Orders.Budget, 'f', -1, 64)
				fg := p.MutedForeground
				if v.Squad.Orders.Budget > 0 && op.Cost >= v.Squad.Orders.Budget {
					fg = p.Destructive
				}
				ui.Text(c, money).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(fg).Shrink(0)
				// One button with words at a time: a dock is narrow.
				if !op.Stopped() {
					tip, words := i18n.T("legion.stopTip", "Ends everyone's current step. Nobody goes on until you resume."), i18n.T("legion.stop", "Stop all")
					if op.Paused {
						tip = words
					}
					if g4Btn(c.Key("lg-stop"), p, g4B{v: g4Outline, sm: true, icon: lgIStop, iconSize: 11, label: words, tip: tip, iconOnly: op.Paused, spin: st.busy == "stop", disabled: st.busy != ""}).Clicked() {
						a.lgOpDo(v, "stop", "stop", nil, nil)
					}
				}
				if op.Paused {
					a.lgResumeBtn(c, p, v)
				} else {
					words := i18n.T("legion.pause", "Pause all")
					tip := words + "\n" + i18n.T("legion.pauseTip", "Everyone finishes their current step, then waits.")
					if g4Btn(c.Key("lg-pause"), p, g4B{v: g4Outline, sm: true, icon: lgIPause, iconSize: 11, tip: tip, iconOnly: true, spin: st.busy == "pause", disabled: st.busy != ""}).Label(words).Clicked() {
						a.lgOpDo(v, "pause", "pause", map[string]any{"paused": true}, nil)
					}
				}
			})
			if len(op.Rounds) > 0 {
				lgRoundsBar(c, p, op)
			}
		})
		a.lgAsks(c, p, v, u)
		if op.Board != nil {
			lgBoard(c, p, "lg-f-board", op.Board, op.Members, 170)
			lgBoardLegend(c, p, op.Board)
		}
		// The members.
		ui.Row(c.Key("lg-f-members")).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Stretch).Children(func() {
			for _, m := range op.Members {
				a.lgMemberCard(c, p, v, u, m)
			}
		})
		// A failed debrief: again for one, someone else, or retreat.
		if n := len(op.Debriefs); n > 0 {
			a.lgFailedRuns(c, p, v, u, op.Debriefs[n-1])
		}
		a.lgFeed(c, p, v, u)
		a.lgOrderBox(c, p, v, u)
		ui.Row(c.Key("lg-f-btns")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if g4Btn(c.Key("lg-f-open"), p, g4B{v: g4Ghost, sm: true, icon: lgIOpen, iconSize: 12, label: i18n.T("legion.op.open", "Open commander")}).Clicked() {
				a.lgOpenRef(op.Lead)
			}
			ui.Spacer(c).Grow(1)
			lst := a.lg()
			if g4Btn(c.Key("lg-f-end"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.op.end", "End"), spin: lst.busy == "end", disabled: lst.busy != ""}).Clicked() {
				a.lgRunDebrief(op.ID, false, true)
			}
			signoff := len(v.Squad.Objectives) == 0
			label := i18n.T("legion.op.debrief", "Debrief")
			if signoff {
				label = i18n.T("legion.op.signoff", "Sign off")
			}
			if g4Btn(c.Key("lg-f-debrief"), p, g4B{v: g4Outline, sm: true, label: label, spin: lst.busy == "debrief", disabled: lst.busy != ""}).Clicked() {
				a.lgRunDebrief(op.ID, signoff, false)
			}
		})
	})
}

// lgRoundsBar is the plan's rounds in a row: done ones checked, the
// current one with how long it has run.
func lgRoundsBar(c *ui.Context, p *theme.Palette, op *api.LegionOp) {
	ui.Row(c.Key("lg-rounds")).FillWidth().Gap(4).Children(func() {
		for i, rd := range op.Rounds {
			cur := i+1 == op.Round
			done := rd.EndedAt > 0 || i+1 < op.Round
			ui.Column(c.Key("rb-" + strconv.Itoa(i))).Grow(1).Basis(0).MinWidth(0).Gap(4).Children(func() {
				col := p.Foreground.Alpha(.1)
				if done {
					col = p.Foreground.Alpha(.55)
				} else if cur {
					col = p.Foreground.Alpha(.3)
				}
				ui.Box(c).FillWidth().Height(3).Radius(1.5).Background(col)
				head := i18n.T("legion.round.n", "Round {{n}}", "n", strconv.Itoa(i+1))
				if done {
					head += " ✓"
				} else if cur && rd.StartedAt > 0 {
					head += " · " + lgSince(rd.StartedAt)
				}
				fg := p.MutedForeground
				if cur {
					fg = p.Foreground
				}
				ui.Text(c, head).FontSize(11).LineHeight(1.35).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
				ui.Text(c, rd.Title).FontSize(11).LineHeight(1.35).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
			})
		}
	})
}

// lgMemberCard is a member: callsign, ⌘n, state, a thin line for how far
// its regions have got, and a menu of orders.
func (a *App) lgMemberCard(c *ui.Context, p *theme.Palette, v *api.LegionOpView, u *lgOpUI, m api.LegionMember) {
	st := a.lgb()
	dim := m.State == "withdrawn" || m.State == "pending"
	b := ui.ButtonBase(c.Key("mc-"+m.Callsign)).Width(132).Grow(1).MaxWidth(200).Padding(8, 10, 7, 10).Radius(8).Gap(3).
		Column().AlignItems(ui.Stretch).Justify(ui.Start).Label(lgCallsign(m.Callsign))
	border := p.Border
	if m.State == "needs_you" {
		border = p.Primary.Alpha(.6)
	}
	b.Border(1, border)
	if b.Hovered() || (u.menuOpen && u.menu == m.Callsign) {
		b.Background(p.Foreground.Alpha(.04))
	}
	b.Transition(colorFade(hoverDuration))
	if b.Pressed() {
		b.Scale(.98, .98)
	}
	b.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			fg := p.Foreground
			if dim {
				fg = p.MutedForeground
			}
			ui.Text(c, lgCallsign(m.Callsign)).FontSize(13).FontWeight(600).LineHeight(1.3).TextColor(fg).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if m.Reinforces != "" {
				ui.Text(c, "+").FontSize(11).TextColor(p.MutedForeground).Shrink(0)
			}
			ui.Spacer(c).Grow(1)
			if m.N > 0 && m.N <= 9 {
				ui.Text(c, ux3Label(m.N)).FontSize(10.5).LineHeight(1.3).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
			}
		})
		line := lgMemberState(m)
		if m.Role == "cmd" {
			line = lgRole("cmd") + " · " + line
		}
		sfg := p.MutedForeground
		if m.State == "needs_you" {
			sfg = p.Primary
		} else if m.State == "error" {
			sfg = p.Destructive
		}
		ui.Text(c, line).FontSize(11).LineHeight(1.35).TextColor(sfg).SingleLine().Ellipsis("…")
		prog := v.Progress[m.Callsign]
		ui.Box(c.Key("pg")).FillWidth().Height(2).Radius(1).Background(p.Foreground.Alpha(.08)).Margin(3, 0, 0, 0).Children(func() {
			if prog > 0 {
				ui.Box(c).Height(2).Radius(1).Width(0).Grow(float32(prog)).Background(p.Foreground.Alpha(.6))
				if prog < 1 {
					ui.Box(c).Height(2).Width(0).Grow(float32(1 - prog))
				}
			}
		})
		if m.Cost > 0 {
			ui.Text(c, lgMoney(m.Cost)).FontSize(10.5).LineHeight(1.3).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.8))
		}
	})
	if b.Clicked() {
		u.menu, u.menuOpen = m.Callsign, true
	}
	if u.menu != m.Callsign {
		return
	}
	hdsPopover(c, p, b, &u.menuOpen, &u.menuPres, 200, false, func() {
		live := m.State != "withdrawn"
		if hdsPopItem(c, p, "mm-open", lgIOpen, i18n.T("legion.m.open", "Open chat"), p.Foreground, m.Ref == "").Clicked() && m.Ref != "" {
			u.menuOpen = false
			a.lgOpenRef(m.Ref)
		}
		if hdsPopItem(c, p, "mm-order", nil, i18n.T("legion.m.order", "Order…"), p.Foreground, !live).Clicked() && live {
			u.menuOpen = false
			u.to, u.focus = m.Callsign, true
			if m.Role == "cmd" {
				u.to = ""
			}
		}
		if m.Role == "cmd" {
			return
		}
		hdsPopSep(c, p)
		if hdsPopItem(c, p, "mm-swap", nil, i18n.T("legion.m.swap", "Swap unit or model"), p.Foreground, !live).Clicked() && live {
			u.menuOpen = false
			u.swap, u.model = m.Callsign, m.Model
		}
		if hdsPopItem(c, p, "mm-reinf", nil, i18n.T("legion.m.reinforce", "Send reinforcement"), p.Foreground, !live || st.busy != "").Clicked() && live {
			u.menuOpen = false
			a.lgOpDo(v, "reinforce", "reinforce", map[string]any{"callsign": m.Callsign}, nil)
		}
		if hdsPopItem(c, p, "mm-wd", nil, i18n.T("legion.m.withdraw", "Withdraw"), p.Destructive, !live || st.busy != "").Clicked() && live {
			u.menuOpen = false
			a.lgOpDo(v, "withdraw", "withdraw", map[string]any{"callsign": m.Callsign}, nil)
		}
	})
}

// lgAsks is what waits for the user, above everything else in the battle
// and in the briefing: below the members it was found only by scrolling,
// and the briefing had none (X: @GoodMan_Lee).
func (a *App) lgAsks(c *ui.Context, p *theme.Palette, v *api.LegionOpView, u *lgOpUI) {
	for _, q := range v.Op.Asks {
		if q.Open() {
			a.lgAskCard(c, p, v, u, q)
		}
	}
	if u.reveal == "asks" { // none is open any more
		u.reveal = ""
	}
}

// lgAskCard is a question for the user: one of its options or their own
// words. A member that waits in its chat (an approval) is answered there.
func (a *App) lgAskCard(c *ui.Context, p *theme.Palette, v *api.LegionOpView, u *lgOpUI, q api.LegionAsk) {
	st := a.lgb()
	card := ui.Column(c.Key("ask-"+q.ID)).FillWidth().Gap(8).Padding(10, 12).Radius(9).Border(1, p.Primary.Alpha(.45))
	if u.reveal == "asks" {
		u.reveal = ""
		card.ScrollIntoView()
	}
	inWords := !q.Auto && (q.Kind == "" || q.Kind == "stall")
	answer := func(busy, text string) {
		a.lgOpDo(v, "ans:"+q.ID+":"+busy, "answer", map[string]any{"ask": q.ID, "answer": text}, func() { delete(u.words, q.ID) })
	}
	card.Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, lgClock(q.At)).FontSize(11).LineHeight(1.35).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, lgCallsign(q.From)).FontSize(textXs).LineHeight(lhXs).FontWeight(600).TextColor(p.Foreground).Shrink(0)
			ui.Text(c, i18n.T("legion.ask.title", "asks")).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary).Shrink(0)
			if inWords {
				ui.Spacer(c).Grow(1)
				if g4Btn(c.Key("ask-close"), p, g4B{v: g4Ghost, sm: true, iconOnly: true, icon: lgIX, iconSize: 11, tip: i18n.T("legion.ask.close", "Already answered in the chat"), spin: st.busy == "ans:"+q.ID+":x", disabled: st.busy != ""}).Clicked() {
					a.lgOpDo(v, "ans:"+q.ID+":x", "answer", map[string]any{"ask": q.ID, "dismiss": true}, func() { delete(u.words, q.ID) })
				}
			}
		})
		ui.Text(c, q.Text).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(6).Ellipsis("…")
		// Options that are sentences go one under another, each as wide as
		// the card and wrapping: a single-line button is as wide as its
		// label and ran out past the card's edge (Discord: 毛丁).
		long := lgAskLongOptions(q)
		if long {
			ui.Column(c.Key("ask-rows")).FillWidth().Gap(6).Children(func() {
				for i, o := range q.Options {
					if a.lgAskOptionRow(c.Key("ar-"+strconv.Itoa(i)), p, lgAskOption(q, o), i == 0, st.busy == "ans:"+q.ID+":"+o, st.busy != "") {
						answer(o, o)
					}
				}
			})
		}
		m := lgOpMember(v, q.From)
		chat := q.Auto && m != nil && m.Ref != ""
		words := u.words[q.ID]
		if inWords && words == nil && len(q.Options) == 0 {
			words = new(string)
			u.words[q.ID] = words
		}
		other := inWords && words == nil
		if !long && len(q.Options) > 0 || chat || other {
			ui.Row(c.Key("ask-opts")).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Children(func() {
				for i, o := range q.Options {
					if long {
						break
					}
					vv := g4Outline
					if i == 0 {
						vv = g4Primary
					}
					if g4Btn(c.Key("ao-"+strconv.Itoa(i)), p, g4B{v: vv, sm: true, label: lgAskOption(q, o), spin: st.busy == "ans:"+q.ID+":"+o, disabled: st.busy != ""}).Clicked() {
						answer(o, o)
					}
				}
				if chat {
					vv := g4Primary
					if len(q.Options) > 0 {
						vv = g4Ghost
					}
					if g4Btn(c.Key("ao-open"), p, g4B{v: vv, sm: true, label: i18n.T("legion.m.open", "Open chat")}).Clicked() {
						a.lgOpenRef(m.Ref)
					}
				}
				if other {
					if g4Btn(c.Key("ao-other"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.ask.other", "Other…"), disabled: st.busy != ""}).Clicked() {
						u.words[q.ID] = new(string)
						u.typing = q.ID
					}
				}
			})
		}
		if inWords && words != nil {
			ui.Row(c.Key("ask-own")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				own := i18n.T("legion.ask.own", "Answer in your own words…")
				in := g3Input(c.Key("ask-own-in"), p, words, own).Label(own).Grow(1).MinWidth(0)
				if u.typing == q.ID {
					u.typing = ""
					in.Focus()
				}
				text := strings.TrimSpace(*words)
				spin := st.busy == "ans:"+q.ID+":own"
				sent := g4Btn(c.Key("ask-own-send"), p, g4B{v: g4Primary, iconOnly: true, icon: lgISend, iconSize: 13, tip: i18n.T("legion.order.send", "Send"), spin: spin, disabled: text == "" || st.busy != ""}).Clicked()
				if (in.Submitted() || sent) && text != "" {
					answer("own", text)
				}
			})
		}
	})
}

// lgAskLongOptions reports options too long for a row of buttons: any
// wider than about twelve CJK characters (twenty-four Latin ones).
func lgAskLongOptions(q api.LegionAsk) bool {
	for _, o := range q.Options {
		w := 0
		for _, r := range lgAskOption(q, o) {
			if r >= 0x1100 {
				w += 2
			} else {
				w++
			}
		}
		if w > 24 {
			return true
		}
	}
	return false
}

// lgAskOptionRow is one long option: a button the card's width whose
// label wraps, the first filled as the primary choice. It reports a click.
func (a *App) lgAskOptionRow(c *ui.Context, p *theme.Palette, label string, primary, spin, disabled bool) bool {
	v := btnOutline
	if primary {
		v = btnPrimary
	}
	b := ui.ButtonBase(c).FillWidth().MinHeight(28).Radius(radiusSm).Padding(5, 10).Gap(sgIconX).
		AlignItems(ui.Center).Label(label).Disabled(disabled)
	hovered := b.Hovered() && !disabled
	bg, fg := btnColors(p, v, hovered)
	b.Background(bg).Transition(colorFade(hoverDuration))
	mgPress(b, .98, b.Pressed() && !disabled)
	b.Children(func() {
		if spin {
			mcIconSwap(c, "ar-ic", luLoaderCircle, 13, fg, 0, 0, 900*time.Millisecond)
		}
		ui.Text(c.Key("ar-lbl"), label).Grow(1).MinWidth(0).Shrink(1).FontSize(textSm).FontWeight(500).LineHeight(lhSm).
			TextColor(fg).TextAlign(ui.Start)
	})
	return b.Clicked() && !disabled
}

// lgAskOption is an option's label; the server's own questions (budget,
// rework) carry ids.
func lgAskOption(q api.LegionAsk, o string) string {
	switch q.Kind + ":" + o {
	case "budget:raise":
		return i18n.T("legion.ask.raise", "Raise the budget")
	case "budget:end":
		return i18n.T("legion.ask.end", "End here")
	case "rework:once_more":
		return i18n.T("legion.ask.onceMore", "Once more")
	case "rework:withdraw":
		return i18n.T("legion.m.withdraw", "Withdraw")
	}
	return o
}

// lgFeed is the report, newest first.
func (a *App) lgFeed(c *ui.Context, p *theme.Palette, v *api.LegionOpView, u *lgOpUI) {
	feed := v.Op.Feed
	if len(feed) == 0 {
		return
	}
	n := len(feed)
	shown := min(n, 8)
	if u.feedAll {
		shown = n
	}
	ui.Column(c.Key("lg-feed")).FillWidth().Gap(5).Children(func() {
		for i := n - 1; i >= n-shown; i-- {
			it := feed[i]
			text := lgFeedText(v, it)
			if text == "" {
				continue
			}
			ui.Row(c.Key("fd-" + strconv.Itoa(i))).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Text(c, lgClock(it.At)).Width(34).Shrink(0).FontSize(11).LineHeight(1.45).FontFeatures("tnum").TextColor(p.MutedForeground)
				if it.Who != "" {
					ui.Text(c, lgCallsign(it.Who)).Width(56).Shrink(0).FontSize(11.5).LineHeight(1.4).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…")
				}
				ui.Text(c, text).Grow(1).MinWidth(0).Shrink(1).FontSize(11.5).LineHeight(1.4).TextColor(p.Foreground.Alpha(.8)).MaxLines(3).Ellipsis("…")
			})
		}
		if n > shown {
			if g4Btn(c.Key("lg-feed-more"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.feed.more", "{{n}} earlier", "n", strconv.Itoa(n-shown))}).Clicked() {
				u.feedAll = true
			}
		}
	})
}

func lgFeedText(v *api.LegionOpView, it api.LegionFeedItem) string {
	d := func(k string) string {
		if x, ok := it.Data[k]; ok {
			switch t := x.(type) {
			case string:
				return t
			case float64:
				return strconv.FormatFloat(t, 'f', -1, 64)
			}
		}
		return ""
	}
	switch it.Kind {
	case "spawn":
		return i18n.T("legion.feed.spawn", "set out: {{what}}", "what", it.Text)
	case "scout":
		return i18n.T("legion.feed.scout", "scouted {{n}} files", "n", d("files"))
	case "plan":
		return i18n.T("legion.feed.plan", "drew up {{n}} rounds", "n", d("rounds"))
	case "go":
		return i18n.T("legion.feed.go", "Go: the squad sets out")
	case "round":
		return i18n.T("legion.feed.round", "Round {{n}}: {{title}}", "n", d("round"), "title", it.Text)
	case "take":
		s := i18n.T("legion.feed.take", "took {{dir}}", "dir", d("dir"))
		if t := d("tests"); t != "" {
			s += " · " + t
		}
		return s
	case "report", "order":
		return it.Text
	case "rework":
		return i18n.T("legion.feed.rework", "sent back: {{why}}", "why", it.Text)
	case "ask":
		return i18n.T("legion.ask.title", "asks") + ": " + it.Text
	case "answer":
		return i18n.T("legion.feed.answer", "answered: {{a}}", "a", it.Text)
	case "swap":
		if f := d("for"); f != "" {
			return i18n.T("legion.feed.swapFor", "took over from {{name}}", "name", lgCallsign(f))
		}
		return i18n.T("legion.feed.swapModel", "now on {{model}}", "model", d("model"))
	case "reinforce":
		return i18n.T("legion.feed.reinforce", "reinforces {{name}}", "name", lgCallsign(d("for")))
	case "withdraw":
		return i18n.T("legion.feed.withdraw", "withdrawn")
	case "pause":
		if d("stop") == "1" {
			return i18n.T("legion.feed.stopped", "The squad was stopped")
		}
		if d("paused") == "1" {
			return i18n.T("legion.feed.paused", "The squad paused")
		}
		return i18n.T("legion.feed.resumed", "The squad resumed")
	case "state":
		if d("state") == "needs_you" || d("state") == "error" {
			m := api.LegionMember{State: d("state")}
			return lgMemberState(m)
		}
		return ""
	case "debrief":
		if f := d("failed"); f != "" && f != "0" {
			return i18n.T("legion.feed.failed", "Debrief: {{n}} of {{of}} objectives failed", "n", f, "of", d("of"))
		}
		return i18n.T("legion.feed.debrief", "Debrief")
	}
	return it.Text
}

// lgOrderBox is "Say to the commander…": an order to the commander, or
// to the member picked with Order….
func (a *App) lgOrderBox(c *ui.Context, p *theme.Palette, v *api.LegionOpView, u *lgOpUI) {
	st := a.lgb()
	send := func() {
		text := strings.TrimSpace(u.order)
		if text == "" || st.busy != "" {
			return
		}
		a.lgOpDo(v, "order", "order", map[string]any{"callsign": u.to, "text": text}, func() { u.order, u.to = "", "" })
	}
	ui.Row(c.Key("lg-order")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ph := i18n.T("legion.order.toCmd", "Say to the commander…")
		if u.to != "" {
			ph = i18n.T("legion.order.to", "Say to {{name}}…", "name", lgCallsign(u.to))
			b := ui.ButtonBase(c.Key("lg-order-to")).Height(24).Padding(0, 8).Gap(4).Radius(12).AlignItems(ui.Center).Shrink(0).
				Background(p.Foreground.Alpha(.06)).Label(i18n.T("common.cancel", "Cancel"))
			b.Children(func() {
				ui.Text(c, "→ "+lgCallsign(u.to)).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).NoWrap()
				ui.Icon(c, lgIX).Size(10, 10).TextColor(p.MutedForeground)
			})
			if b.Clicked() {
				u.to = ""
			}
		}
		in := g3Input(c.Key("lg-order-in-"+v.Op.ID), p, &u.order, ph).Grow(1).MinWidth(0)
		if u.focus {
			u.focus = false
			in.Focus()
		}
		if in.Submitted() {
			send()
		}
		if g4Btn(c.Key("lg-order-send"), p, g4B{v: g4Primary, iconOnly: true, icon: lgISend, iconSize: 13, tip: i18n.T("legion.order.send", "Send"), spin: st.busy == "order", disabled: strings.TrimSpace(u.order) == "" || st.busy != ""}).Clicked() {
			send()
		}
	})
}

// lgFailedRuns is the last debrief's objectives when some failed: do one
// member's part again, swap someone in, or retreat.
func (a *App) lgFailedRuns(c *ui.Context, p *theme.Palette, v *api.LegionOpView, u *lgOpUI, d api.LegionDebrief) {
	failed := 0
	for _, r := range d.Runs {
		if !r.OK {
			failed++
		}
	}
	if failed == 0 {
		return
	}
	st := a.lgb()
	ui.Column(c.Key("lg-failed")).FillWidth().Gap(8).Padding(10, 12).Radius(9).Border(1, p.Destructive.Alpha(.4)).Children(func() {
		ui.Text(c, i18n.T("legion.failed.title", "{{n}} of {{of}} objectives failed", "n", strconv.Itoa(failed), "of", strconv.Itoa(len(d.Runs)))).
			FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Destructive)
		lgRuns(c, p, d.Runs)
		ui.Row(c.Key("lg-failed-btns")).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Children(func() {
			rb := g4Btn(c.Key("lg-retry"), p, g4B{v: g4Outline, sm: true, label: i18n.T("legion.retryOne", "Redo only the failed part"), disabled: st.busy != ""})
			if rb.Clicked() {
				u.retry = true
			}
			hdsPopover(c, p, rb, &u.retry, &u.retPres, 200, false, func() {
				for _, m := range v.Op.Members {
					if m.Role == "cmd" || m.State == "withdrawn" {
						continue
					}
					label := lgCallsign(m.Callsign)
					if m.Area != "" {
						label += " · " + m.Area
					}
					if hdsPopItem(c, p, "rt-"+m.Callsign, nil, label, p.Foreground, false).Clicked() {
						u.retry = false
						a.lgOpDo(v, "retry", "retry", map[string]any{"callsign": m.Callsign}, nil)
					}
				}
			})
			if g4Btn(c.Key("lg-reswap"), p, g4B{v: g4Outline, sm: true, label: i18n.T("legion.swapRetry", "Swap and retry"), disabled: st.busy != ""}).Clicked() {
				for _, m := range v.Op.Members {
					if m.Role != "cmd" && m.State != "withdrawn" && (m.Reworked || m.State == "error") {
						u.swap, u.model = m.Callsign, m.Model
						break
					}
				}
				if u.swap == "" {
					for _, m := range v.Op.Members {
						if m.Role == "eng" && m.State != "withdrawn" {
							u.swap, u.model = m.Callsign, m.Model
							break
						}
					}
				}
			}
			ui.Spacer(c).Grow(1)
			if g4Btn(c.Key("lg-retreat"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.op.retreat", "Retreat"), disabled: a.lg().busy != ""}).Clicked() {
				a.lgRunDebrief(v.Op.ID, false, true)
			}
		})
	})
}

func lgRuns(c *ui.Context, p *theme.Palette, runs []api.LegionRun) {
	ui.Column(c.Key("lg-runs")).FillWidth().Gap(3).Children(func() {
		for i, r := range runs {
			mark := "✓"
			fg := p.Foreground.Alpha(.8)
			if !r.OK {
				mark, fg = "✗", p.Destructive
			}
			cmd := r.Cmd
			if r.Dir != "" {
				cmd += "  " + r.Dir + "/"
			}
			ui.Row(c.Key("run-" + strconv.Itoa(i))).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if r.Goal != "" {
					ui.Text(c, mark+" "+r.Goal).FontSize(12).LineHeight(1.5).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Shrink(1)
				} else {
					ui.Text(c, mark+" "+cmd).Font(theme.FontMono).FontSize(11.5).LineHeight(1.5).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Shrink(1)
				}
				if r.Ms > 0 {
					ui.Text(c, lgMins(float64(r.Ms)/60000)).FontSize(11).FontFeatures("tnum").TextColor(p.MutedForeground).Shrink(0)
				}
			})
		}
	})
}

// lgSwapDialog is Swap: another unit of the roster in the member's place,
// or the same one on another model.
func (a *App) lgSwapDialog(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	st := a.lgb()
	u := st.opUI(v.Op.ID)
	m := lgOpMember(v, u.swap)
	close := func() { u.swap = "" }
	name := ""
	if m != nil {
		name = lgCallsign(m.Callsign)
	}
	bdDialog(c, p, "lg-swap-"+v.Op.ID, &u.swapPres, m != nil, close, 420, func() {
		g4DlgHeader(c, p, i18n.T("legion.swap.title", "Swap {{name}}", "name", name), "")
		ui.Column(c).Gap(10).Padding(sgStep6, sgStep16).Children(func() {
			if m == nil {
				return
			}
			in := map[string]bool{}
			for _, x := range v.Op.Members {
				if x.State != "withdrawn" {
					in[x.UnitID] = true
				}
			}
			var others []api.LegionUnit
			for _, x := range a.lg().roster {
				if x.Role == m.Role && !in[x.ID] {
					others = append(others, x)
				}
			}
			if len(others) > 0 {
				bdFieldLabel(c, p, i18n.T("legion.swap.unit", "Another unit"))
				ui.Column(c.Key("sw-units")).FillWidth().Gap(2).Children(func() {
					for _, x := range others {
						who := lgCallsign(x.Callsign) + " · " + a.lgAgentModel(x.Agent, x.Model)
						if x.Busy {
							who += " · " + i18n.T("legion.busy", "in another operation")
						}
						if hdsPopItem(c, p, "sw-"+x.ID, nil, who, p.Foreground, st.busy != "" || x.Busy).Clicked() && !x.Busy {
							a.lgOpDo(v, "swap", "swap", map[string]any{"callsign": m.Callsign, "unit": x.ID}, close)
						}
					}
				})
			}
			bdFieldLabel(c, p, i18n.T("legion.swap.model", "Same unit, another model"))
			ui.Row(c.Key("sw-model")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				g3Input(c.Key("sw-model-in"), p, &u.model, lgAgent(m.Agent)).Grow(1).MinWidth(0)
				if g4Btn(c.Key("sw-model-go"), p, g4B{v: g4Primary, label: i18n.T("legion.swap.go", "Swap"), spin: st.busy == "swap", disabled: st.busy != "" || strings.TrimSpace(u.model) == "" || strings.TrimSpace(u.model) == m.Model}).Clicked() {
					a.lgOpDo(v, "swap", "swap", map[string]any{"callsign": m.Callsign, "model": strings.TrimSpace(u.model)}, close)
				}
			})
		})
		g4DlgFooter(c, func() {
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("sw-cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				close()
			}
		})
	})
}

// ---- 06 debrief ----

func (a *App) lgDebriefCard(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	st := a.lgb()
	op := &v.Op
	won := op.State == "won"
	ui.Column(c.Key("lg-deb-"+op.ID)).FillWidth().Gap(14).Padding(12, 14).Radius(10).Border(1, p.Border).Children(func() {
		head := i18n.T("legion.deb.won", "Operation won")
		switch {
		case op.State == "ended":
			head = i18n.T("legion.deb.ended", "Operation stopped")
		case !won:
			head = i18n.T("legion.deb.lost", "Operation ended")
		}
		lgCardHead(c, p, head, v.Squad.Name, "")
		ui.Text(c, op.Task).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(.86)).MaxLines(3).Ellipsis("…")
		line := lgMins(lgOpMinutes(op)) + " · " + lgMoney(op.Cost)
		if e := op.Estimate; e != nil {
			line += "   " + i18n.T("legion.deb.estimate", "estimated {{t}} · {{cost}}", "t", lgMins(e.Minutes), "cost", lgMoney(e.Cost))
		}
		ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
		if n := len(op.Debriefs); n > 0 {
			lgRuns(c, p, op.Debriefs[n-1].Runs)
		}
		if op.SignedOff {
			g4Xs(c, "✓ "+i18n.T("legion.deb.signed", "Signed off"), p.MutedForeground)
		}
		a.lgTimeline(c, p, v)
		if op.MVP != "" {
			ui.Column(c.Key("lg-mvp")).FillWidth().Gap(2).Children(func() {
				ui.Text(c, i18n.T("legion.op.mvp", "MVP {{name}}", "name", lgCallsign(op.MVP))).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground)
				if len(op.MVPWhy) > 0 {
					g4Xs(c, strings.Join(op.MVPWhy, " · "), p.MutedForeground)
				}
			})
		}
		a.lgPromotions(c, p, v)
		a.lgOpLessons(c, p, v)
		if ch := op.Changes; ch != nil && (ch.Files > 0 || len(ch.Branches) > 0) {
			line := i18n.T("legion.deb.changes", "{{n}} files · {{b}} branches to merge", "n", strconv.Itoa(ch.Files), "b", strconv.Itoa(len(ch.Branches)))
			g4Xs(c, line, p.MutedForeground)
		}
		ui.Row(c.Key("lg-deb-btns")).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Children(func() {
			if g4Btn(c.Key("lg-deb-retro"), p, g4B{v: g4Outline, sm: true, label: i18n.T("legion.deb.retro", "Retrospective"), spin: st.busy == "retro", disabled: st.busy != ""}).Clicked() {
				a.lgFollowup(op.ID, "retro")
			}
			if g4Btn(c.Key("lg-deb-open"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.deb.view", "View changes")}).Clicked() {
				a.lgOpenRef(op.Lead)
				a.artOpen(artTabDiff)
			}
			ui.Spacer(c).Grow(1)
			if won && op.Changes != nil && len(op.Changes.Branches) > 0 {
				if g4Btn(c.Key("lg-deb-merge"), p, g4B{v: g4Primary, sm: true, label: i18n.T("legion.deb.merge", "Merge and release"), spin: st.busy == "merge", disabled: st.busy != ""}).Clicked() {
					a.lgFollowup(op.ID, "merge")
				}
			}
		})
	})
}

func (a *App) lgFollowup(op, kind string) {
	st := a.lgb()
	cl := a.lgClient()
	if cl == nil || st.busy != "" {
		return
	}
	st.busy = kind
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		err := cl.LegionFollowup(ctx, op, kind)
		a.update(func() {
			st.busy = ""
			if err != nil {
				a.showError(lgErrText(err))
				return
			}
			a.showToast(i18n.T("legion.deb.sent", "Sent to the commander"))
		})
	}()
}

// lgTimeline is each member's time on a shared axis: work, waiting on
// you, rework; a row opens that member's chat.
func (a *App) lgTimeline(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	op := &v.Op
	start := op.StartedAt
	end := op.EndedAt
	if end == 0 {
		end = time.Now().UnixMilli()
	}
	span := float32(end - start)
	if span <= 0 || len(op.Members) == 0 {
		return
	}
	colOf := func(kind string) ui.Color {
		switch kind {
		case "wait":
			return p.Primary.Alpha(.45)
		case "rework":
			return p.Destructive.Alpha(.55)
		}
		return p.Foreground.Alpha(.5)
	}
	ui.Column(c.Key("lg-tl")).FillWidth().Gap(6).Children(func() {
		for _, m := range op.Members {
			mins := float64(0)
			for _, sg := range m.Segments {
				to := sg.To
				if to == 0 {
					to = end
				}
				if sg.Kind != "wait" {
					mins += float64(to-sg.From) / 60000
				}
			}
			b := ui.ButtonBase(c.Key("tl-"+m.Callsign)).FillWidth().Gap(10).AlignItems(ui.Center).Radius(6).Padding(2, 4).Label(lgCallsign(m.Callsign))
			if b.Hovered() && m.Ref != "" {
				b.Background(p.Foreground.Alpha(.04))
			}
			b.Children(func() {
				ui.Column(c).Width(96).Shrink(0).Children(func() {
					name := lgCallsign(m.Callsign)
					if m.Callsign == op.MVP {
						name += " · MVP"
					}
					ui.Text(c, name).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…")
					sub := lgMins(mins) + " · " + lgMoney(m.Cost)
					if n := op.Reworks[m.Callsign]; n > 0 {
						sub += " · " + i18n.T("legion.deb.sentBack", "sent back {{n}}", "n", strconv.Itoa(n))
					}
					ui.Text(c, sub).FontSize(10.5).LineHeight(1.35).FontFeatures("tnum").TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
				})
				segs := m.Segments
				ui.Box(c.Key("bar")).Grow(1).Height(10).Draw(func(pt *ui.Painter, r ui.Rect) {
					pt.Fill(r, p.Foreground.Alpha(.04), 2)
					for _, sg := range segs {
						to := sg.To
						if to == 0 {
							to = end
						}
						x0 := r.X + r.W*float32(sg.From-start)/span
						x1 := r.X + r.W*float32(to-start)/span
						if x1-x0 < 1 {
							x1 = x0 + 1
						}
						pt.Fill(ui.Rect{X: x0, Y: r.Y, W: x1 - x0, H: r.H}, colOf(sg.Kind), 2)
					}
				})
			})
			if b.Clicked() && m.Ref != "" {
				a.lgOpenRef(m.Ref)
			}
		}
		// The axis and the key.
		ui.Row(c.Key("tl-axis")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Width(104).Shrink(0)
			total := float64(span) / 60000
			for i := 0; i <= 4; i++ {
				ui.Text(c.Key("ax-"+strconv.Itoa(i)), lgMins(total*float64(i)/4)).FontSize(10).FontFeatures("tnum").TextColor(p.MutedForeground).Grow(1).Basis(0)
			}
		})
		ui.Row(c.Key("tl-key")).Gap(12).AlignItems(ui.Center).Children(func() {
			for _, k := range [][2]string{{"work", i18n.T("legion.tl.work", "Working")}, {"wait", i18n.T("legion.tl.wait", "Waiting on you")}, {"rework", i18n.T("legion.tl.rework", "Rework")}} {
				ui.Row(c.Key("k-" + k[0])).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(8, 8).Radius(2).Background(colOf(k[0]))
					ui.Text(c, k[1]).FontSize(10.5).TextColor(p.MutedForeground).NoWrap()
				})
			}
		})
	})
}

// lgPromotions are the members promoted by this operation, with Pick for
// a new ability waiting.
func (a *App) lgPromotions(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	if len(v.Op.Promotions) == 0 {
		return
	}
	st := a.lgb()
	names := make([]string, 0, len(v.Op.Promotions))
	for cs := range v.Op.Promotions {
		names = append(names, cs)
	}
	slices.Sort(names)
	ui.Column(c.Key("lg-promo")).FillWidth().Gap(6).Children(func() {
		for _, cs := range names {
			rank := v.Op.Promotions[cs]
			var unit *api.LegionUnit
			for i, x := range a.lg().roster {
				if x.Callsign == cs {
					unit = &a.lg().roster[i]
				}
			}
			ui.Row(c.Key("pr-" + cs)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				lgPips(c, p, rank)
				ui.Text(c, lgCallsign(cs)+" → "+lgRank(rank, "")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).Shrink(0)
				if unit != nil && unit.PendingPerk != nil {
					g4Xs(c, i18n.T("legion.perk.waiting", "a new ability to pick"), p.MutedForeground).Grow(1).MinWidth(0)
					if g4Btn(c.Key("pr-pick-"+cs), p, g4B{v: g4Outline, sm: true, label: i18n.T("legion.perk.pick", "Pick")}).Clicked() {
						st.perk = unit.ID
					}
				}
			})
		}
	})
}

// lgOpLessons are the lessons this operation left its members.
func (a *App) lgOpLessons(c *ui.Context, p *theme.Palette, v *api.LegionOpView) {
	type item struct{ who, text string }
	var out []item
	for _, u := range a.lg().roster {
		for _, l := range u.Lessons {
			if l.OpID == v.Op.ID {
				out = append(out, item{u.Callsign, l.Text})
			}
		}
	}
	if len(out) == 0 {
		return
	}
	ui.Column(c.Key("lg-lessons")).FillWidth().Gap(4).Children(func() {
		for i, it := range out {
			ui.Row(c.Key("ls-" + strconv.Itoa(i))).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Text(c, lgCallsign(it.who)).Width(60).Shrink(0).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground)
				ui.Text(c, it.text).Grow(1).MinWidth(0).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(3)
			})
		}
	})
}

// lgPerkDialog is a promotion's choice of two abilities (or skip).
func (a *App) lgPerkDialog(c *ui.Context, p *theme.Palette) {
	st := a.lgb()
	var u *api.LegionUnit
	for i, x := range a.lg().roster {
		if x.ID == st.perk && x.PendingPerk != nil {
			u = &a.lg().roster[i]
		}
	}
	close := func() { st.perk = "" }
	pick := func(choice string) {
		lst := a.lg()
		cl := a.lgClient()
		if cl == nil || st.busy != "" || u == nil {
			return
		}
		st.busy = "perk"
		id := u.ID
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
			defer cancel()
			_, err := cl.LegionPerk(ctx, id, choice)
			a.update(func() {
				st.busy = ""
				if err != nil {
					a.showError(lgErrText(err))
					return
				}
				close()
				a.lgFetchOf(lst)
			})
		}()
	}
	title, desc := "", ""
	if u != nil {
		title = i18n.T("legion.perk.title", "{{name}} is now {{rank}}", "name", lgCallsign(u.Callsign), "rank", lgRank(u.PendingPerk.Rank, ""))
		desc = i18n.T("legion.perk.desc", "Pick one ability; it goes on every operation.")
	}
	bdDialog(c, p, "lg-perk", &st.perkPres, u != nil, close, 460, func() {
		g4DlgHeader(c, p, title, desc)
		ui.Column(c).Gap(8).Padding(sgStep6, sgStep16).Children(func() {
			if u == nil {
				return
			}
			for _, o := range u.PendingPerk.Options {
				b := ui.ButtonBase(c.Key("pk-"+o.ID)).FillWidth().Column().AlignItems(ui.Stretch).Gap(3).Padding(10, 12).Radius(9).Border(1, p.Border).Label(lgPerkText(o.ID, o.Text))
				if b.Hovered() {
					b.Background(p.Foreground.Alpha(.04)).Border(1, p.Foreground.Alpha(.3))
				}
				b.Transition(colorFade(hoverDuration))
				if b.Pressed() {
					b.Scale(.985, .985)
				}
				b.Children(func() {
					ui.Text(c, lgPerkText(o.ID, o.Text)).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).MaxLines(4)
					if o.From != "" {
						g4Xs(c, o.From, p.MutedForeground)
					}
				})
				if b.Clicked() {
					pick(o.ID)
				}
			}
		})
		g4DlgFooter(c, func() {
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("pk-skip"), p, g4B{v: g4Ghost, label: i18n.T("legion.perk.skip", "Skip"), disabled: st.busy != ""}).Clicked() {
				pick("skip")
			}
		})
	})
}

// ---- the squad bar and the dock tab ----

// lgSquadBar is the bar over a chat's composer when the chat is in an
// operation: the squad, the round, each member's state, the money; a
// click opens the battle beside the chat. What waits on you has its own
// button, which leads to where it is answered. It reports
// whether it showed (the Lead strip then stays away).
func (a *App) lgSquadBar(c *ui.Context, p *theme.Palette, ref string, side float32) bool {
	if ref == "" {
		return false
	}
	ref = lgRefForHost(ref, a.lgHost())
	v := a.lgOpWant("ref:" + ref)
	if v == nil || v.Op.State != "active" {
		return false
	}
	op := &v.Op
	ui.Row(c.Key("lg-bar-pad")).FillWidth().Gap(6).AlignItems(ui.Center).Padding(0, side, 4.875, side).Children(func() {
		b := ui.ButtonBase(c.Key("lg-bar")).Grow(1).MinWidth(0).MinHeight(34).AlignItems(ui.Center).Gap(8).Radius(12).
			Padding(4.875, 9.75).Border(1, p.Border.Alpha(.7)).Label(i18n.T("legion.bar.open", "Open the battle"))
		bg := p.Background.Alpha(.95)
		if b.Hovered() {
			bg = p.Muted.Alpha(.6)
		}
		b.Background(bg).Transition(colorFade(hoverDuration))
		if b.Pressed() {
			b.Scale(.985, .985)
		}
		b.Children(func() {
			ui.Icon(c, lgIFlag).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
			ui.Text(c, v.Squad.Name).FontSize(12.5).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			where := ""
			switch {
			case op.Phase == "briefing" || op.ScoutOnly:
				where = i18n.T("legion.brief.title", "Briefing")
			case len(op.Rounds) > 0 && op.Round > 0:
				where = i18n.T("legion.bar.round", "Round {{n}}/{{of}}", "n", strconv.Itoa(op.Round), "of", strconv.Itoa(len(op.Rounds)))
			}
			if op.Paused {
				where = lgPausedText(op)
			}
			if where != "" {
				ui.Text(c, where).FontSize(12.5).LineHeight(1.4).TextColor(p.MutedForeground).Shrink(0)
			}
			ui.Row(c.Key("dots")).Shrink(0).Gap(3).AlignItems(ui.Center).Children(func() {
				for _, m := range op.Members {
					col := p.Foreground.Alpha(.2)
					switch m.State {
					case "working", "starting":
						col = p.Foreground.Alpha(.6)
					case "needs_you":
						col = p.Primary
					case "done", "idle":
						col = p.Foreground.Alpha(.85)
					case "error":
						col = p.Destructive
					}
					ui.Box(c.Key("d-"+m.Callsign)).Size(6, 6).Radius(3).Background(col).Tooltip(lgCallsign(m.Callsign) + " · " + lgMemberState(m))
				}
			})
			ui.Spacer(c).Grow(1)
			ui.Text(c, lgMoney(op.Cost)+"/"+strconv.FormatFloat(v.Squad.Orders.Budget, 'f', -1, 64)).FontSize(12).FontFeatures("tnum").LineHeight(1.4).TextColor(p.MutedForeground).Shrink(0)
			ui.Icon(c, leadIcChevronR).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.7)).Shrink(0)
		})
		if b.Clicked() {
			a.artOpen(artTabLegion)
		}
		a.lgBarWaits(c, p, v, ref)
		if ref != op.Lead && op.Phase != "briefing" {
			if g4Btn(c.Key("lg-bar-cmd"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.bar.commander", "Commander") + " " + ux3Label(0), tip: i18n.T("legion.op.open", "Open commander")}).Clicked() {
				a.lgOpenRef(op.Lead)
			}
		}
	})
	return true
}

// lgBarWaits is the squad bar's button for what waits on the user: a
// member's own approval opens that member's chat, questions and a plan
// to confirm open the battle right at them.
func (a *App) lgBarWaits(c *ui.Context, p *theme.Palette, v *api.LegionOpView, ref string) {
	op := &v.Op
	var open []api.LegionAsk
	for _, q := range op.Asks {
		if m := lgOpMember(v, q.From); q.Open() && !(q.Auto && m != nil && m.Ref == ref) { // it is on screen already
			open = append(open, q)
		}
	}
	label, show, chat := "", "", ""
	switch {
	case len(open) == 1 && open[0].Auto:
		if m := lgOpMember(v, open[0].From); m != nil {
			chat = m.Ref
		}
		label, show = i18n.T("legion.bar.member", "{{name}} asks", "name", lgCallsign(open[0].From)), "asks"
	case len(open) > 0:
		label, show = i18n.T("legion.bar.asks", "{{n}} asking", "n", strconv.Itoa(len(open))), "asks"
	case (op.Phase == "briefing" || op.ScoutOnly) && len(op.Rounds) > 0 && !op.Paused:
		label, show = i18n.T("legion.brief.pending", "To confirm"), "go"
	default:
		return
	}
	if g4Btn(c.Key("lg-bar-wait"), p, g4B{v: g4Primary, sm: true, label: label}).Clicked() {
		if chat != "" {
			a.lgOpenRef(chat)
			return
		}
		a.lgb().opUI(op.ID).reveal = show
		a.artOpen(artTabLegion)
	}
}

// lgDockFrame keeps the dock's Legion tab to chats in an operation.
func (a *App) lgDockFrame() {
	s := a.artS()
	s.legionVisible = a.lgHere() != nil
}

// lgDockTab is the dock's Legion tab: the battle beside the chat.
func (a *App) lgDockTab(c *ui.Context, p *theme.Palette) {
	v := a.lgHere()
	ui.Scroll(c.Key("art-legion")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c.Key("art-legion-in")).FillWidth().Padding(12, 14, 24, 14).Children(func() {
			if v == nil {
				hdsEmpty(c, p, lgIFlag, false, i18n.T("legion.dock.none", "This chat is not in an operation"), "")
				return
			}
			a.lgBattle(c, p, v)
		})
	})
	if a.cvRoute() != lgRoute { // the Legion page draws it itself (lgPage)
		a.lgPerkDialog(c, p)
	}
}
