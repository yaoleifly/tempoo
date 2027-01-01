package app

// The Legion page's other views (docs/legion.md): the barracks — every
// unit with its record, abilities, kit and support, recruiting and
// importing — the bases, and the squad's editable orders (formation,
// orders with an Advanced fold, objectives, support links between slots).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	lgViewSquad    = "squad"
	lgViewBarracks = "barracks"
	lgViewBases    = "bases"
)

type lgxState struct {
	view string

	// barracks
	filter   string
	unit     string // the unit whose card is open
	unitPres presence
	skillNew string
	modelBuf string
	modelFor string
	nameBuf  string // its callsign, being written
	// CLI agents' models and efforts (lg_models.go)
	launches    map[string]herdr.AgentLaunch
	launchAsked map[string]bool
	launchRetry map[string]time.Time // when an agent's empty or failed answer is asked again
	modelPick   map[string]*chModelPick
	recruit     lgRecruitForm
	slotsW      float32 // the slot grid's width, last frame
	formW       float32 // the formation cards' grid's width, last frame

	// the squad's From barracks dialog
	pickOpen bool
	pickPres presence

	// bases
	bases        *api.LegionBases
	basesAt      time.Time
	basesLoading bool

	// the squad editor's buffers, for squad edSquad
	edSquad  string
	budget   string
	timeMin  string
	objNew   string
	advanced bool
}

type lgRecruitForm struct {
	open     bool
	pres     presence
	role     string
	agent    string
	model    string
	effort   string
	callsign string
	from     string // a chat ref to take the unit from, or ""
	err      string
}

var (
	lgxMu     sync.Mutex
	lgxStates = map[lgKey]*lgxState{}
)

// lgRecruitRole is the role Recruit opens on: the one the barracks is
// showing, so Recruit under Reviewers recruits a reviewer (Discord: jym).
func lgRecruitRole(filter string) string {
	switch filter {
	case "eng", "rev", "sco", "cmd":
		return filter
	}
	return "eng"
}

func (a *App) lgx() *lgxState {
	k := lgKey{a, a.lgHost()} // each computer's barracks, bases and editor state (lg_page.go)
	lgxMu.Lock()
	defer lgxMu.Unlock()
	st := lgxStates[k]
	if st == nil {
		st = &lgxState{view: lgViewSquad, filter: "all"}
		lgxStates[k] = st
	}
	return st
}

// lgViewSwitch is the header's Squad / Barracks / Bases.
func (a *App) lgViewSwitch(c *ui.Context, p *theme.Palette) {
	x := a.lgx()
	if v, ok := sSegmented(c, p, "lg-view", x.view, []selOpt{
		{lgViewSquad, i18n.T("legion.view.squad", "Squad")},
		{lgViewBarracks, i18n.T("legion.view.barracks", "Barracks")},
		{lgViewBases, i18n.T("legion.view.bases", "Bases")},
	}); ok {
		x.view = v
	}
}

// ---- 03 the squad editor ----

// lgFormationRow picks the formation, how the commander fights: four
// cards, each drawn as its play and said in a line, the whole play on
// hover. A segmented control of four bare names said nothing about them
// (Discord: Freedom). Under way, the formation is fixed: the others dim.
func (a *App) lgFormationRow(c *ui.Context, p *theme.Palette, s *api.LegionSquad) {
	st := a.lg()
	x := a.lgx()
	locked := s.ActiveOp != nil
	lgSection(c, p, "lg-sec-form", i18n.T("legion.formationLabel", "Formation"), func() {
		cols := 4
		if x.formW > 0 && x.formW < 4*lgFormMinW+3*lgSlotGap {
			cols = 2
		}
		grid := ui.Grid(c.Key("lg-forms")).Columns(cols).Gap(lgSlotGap).FillWidth()
		if r := grid.Bounds(); r.W > 0 && r.W != x.formW {
			x.formW = r.W
			c.AnimationFrame()
		}
		grid.Children(func() {
			for _, f := range lgFormations {
				if lgFormationCard(c, p, f, s.Formation == f, locked) && !locked && f != s.Formation && st.busy == "" {
					a.lgSquadSet(s, "formation", map[string]any{"formation": f})
				}
			}
		})
	})
}

var lgFormations = []string{"relay", "pincer", "race", "cover"}

const lgFormMinW = 150 // a formation card's least width, four to a row

// The formations' plays, drawn small: one after another; split and
// joined; side by side to one line; a step, a check, a step.
var lgFormIcons = map[string]*ui.SVG{
	"relay":  lucide(`<circle cx="4" cy="12" r="2"/><circle cx="12" cy="12" r="2"/><circle cx="20" cy="12" r="2"/><path d="M6 12h4"/><path d="M14 12h4"/>`),
	"pincer": lucide(`<circle cx="3.5" cy="12" r="1.5"/><circle cx="20.5" cy="12" r="1.5"/><path d="M5 11 9 6h6l4 5"/><path d="M5 13l4 5h6l4-5"/>`),
	"race":   lucide(`<path d="M3 6h13"/><path d="M3 12h13"/><path d="M3 18h13"/><path d="M20 3v18"/>`),
	"cover":  lucide(`<path d="M2 12h5"/><path d="m9 12 2.5 2.5L16 10"/><path d="M18 12h4"/>`),
}

// lgFormationShort is a formation's play in a few words, under its name.
func lgFormationShort(f string) string {
	switch f {
	case "relay":
		return i18n.T("legion.formationShort.relay", "One at a time, each checked")
	case "pincer":
		return i18n.T("legion.formationShort.pincer", "Split by area, all at once")
	case "race":
		return i18n.T("legion.formationShort.race", "Same task, the best one kept")
	case "cover":
		return i18n.T("legion.formationShort.cover", "Every step checked")
	}
	return ""
}

// lgFormationCard is one formation; it reports a click.
func lgFormationCard(c *ui.Context, p *theme.Palette, f string, on, locked bool) bool {
	b := ui.ButtonBase(c.Key("form-"+f)).Column().FillWidth().FillHeight().AlignItems(ui.Start).Justify(ui.Start).Gap(10).Padding(12, 12, 13, 12).
		Radius(lgCardR).Label(lgFormation(f)).Tooltip(lgFormationTip(f))
	border, bg := p.Border, p.Card
	switch {
	case on:
		border, bg = p.Foreground.Alpha(.6), p.Card.Mix(p.Foreground, .05)
	case !locked && b.Hovered():
		border, bg = p.Foreground.Alpha(.22), p.Card.Mix(p.Foreground, .025)
	}
	b.Border(1, border).Background(bg).Transition(colorFade(hoverDuration))
	if locked && !on {
		b.Opacity(.45)
	}
	if !locked && !on {
		sc := float32(1)
		if b.Pressed() {
			sc = .97
		}
		if sc = b.AnimateWith(bdPressKey{}, sc, bdPressDur, bdEaseOut); sc != 1 {
			b.TransformOrigin(.5, .5).Scale(sc, sc)
		}
	}
	b.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ink := p.MutedForeground
			if on {
				ink = p.Foreground
			}
			ui.Row(c).Size(30, 30).Radius(8).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Background(p.Foreground.Alpha(.055)).Children(func() {
				ui.Icon(c, lgFormIcons[f]).Size(18, 18).TextColor(ink)
			})
			ui.Spacer(c).Grow(1)
			if on {
				ui.Row(c).Size(16, 16).Radius(8).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Background(p.Foreground).Children(func() {
					ui.Icon(c, bdICheck).Size(10, 10).TextColor(p.Background)
				})
			}
		})
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Text(c, lgFormation(f)).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).SingleLine().Ellipsis("…")
			ui.Text(c, lgFormationShort(f)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
		})
	})
	return b.Clicked()
}

// lgSquadSet posts a squad change and puts its answer in place.
func (a *App) lgSquadSet(s *api.LegionSquad, busy string, body map[string]any) {
	st := a.lg()
	id := s.ID
	var out *api.LegionSquad
	a.lgDo(busy, func(ctx context.Context, cl *api.Client) (err error) {
		out, err = cl.LegionUpdateSquad(ctx, id, body)
		return err
	}, func(err error) {
		if err == nil && out != nil {
			a.lgPutOf(st, out)
		}
	})
}

// lgMembers is who is in the squad: their cards, and a tile after them
// to add someone — recruited new, or from the barracks. Empty, the tile
// is the whole row and says so.
func (a *App) lgMembers(c *ui.Context, p *theme.Palette, s *api.LegionSquad) {
	lgSection(c, p, "lg-sec-squad", i18n.T("legion.members", "Members"), func() {
		switch {
		case len(s.Slots) > 0:
			a.lgSlots(c, p, s)
		case s.ActiveOp != nil:
			ui.Text(c, i18n.T("legion.noSlotsShort", "No one in this squad yet")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
		default:
			ui.Column(c.Key("lg-add-empty")).FillWidth().MinHeight(132).AlignItems(ui.Center).Justify(ui.Center).Gap(12).Padding(20).
				Radius(lgCardR).Border(1, p.Border).BorderStyle(ui.BorderDashed).Children(func() {
				ui.Icon(c, lgIUsers).Size(20, 20).TextColor(p.MutedForeground)
				ui.Text(c, i18n.T("legion.noSlotsShort", "No one in this squad yet")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					a.lgAddButtons(c, p, g4Outline)
				})
			})
		}
	})
}

var lgIUsers = lucide(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>`)

// lgAddButtons are Recruit (the first, as v) and From barracks; someone
// already in the barracks joins from here, without going over to the
// barracks for them (Discord: Freedom).
func (a *App) lgAddButtons(c *ui.Context, p *theme.Palette, v g4BtnV) {
	x := a.lgx()
	if g4Btn(c.Key("lg-add"), p, g4B{v: v, sm: true, icon: bdIPlus, iconSize: 12, label: i18n.T("legion.recruit", "Recruit")}).Clicked() {
		x.recruit = lgRecruitForm{open: true, pres: x.recruit.pres, role: "eng", agent: "claude"}
	}
	if g4Btn(c.Key("lg-pick"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.fromBarracks", "From barracks")}).Clicked() {
		x.pickOpen = true
	}
}

// lgSlots is the squad's slots, the commander first, in a grid of equal
// columns: cards of one width whose rows line up. They were a wrapping row
// of cards that grew to fill each line, so a short last line's cards came
// out wider than the ones above them and out of step with them (Discord:
// Freedom). A short line between two marks a support link (they win more
// together); it sits in the gap, and only between cards on one line. Out
// of an operation the last cell is the tile that adds someone.
func (a *App) lgSlots(c *ui.Context, p *theme.Palette, s *api.LegionSquad) {
	x := a.lgx()
	cols := lgSlotCols(x.slotsW)
	grid := ui.Grid(c.Key("lg-slots")).Columns(cols).Gap(lgSlotGap).FillWidth()
	if b := grid.Bounds(); b.W > 0 && b.W != x.slotsW {
		x.slotsW = b.W
		c.AnimationFrame()
	}
	grid.Children(func() {
		for i, sl := range s.Slots {
			ui.Box(c.Key("cell-" + strconv.Itoa(i))).FillWidth().FillHeight().MinWidth(0).Children(func() {
				if a.lgSlotCard(c, p, i, sl) && sl.Unit != nil {
					x.unit = sl.Unit.ID
				}
				if i > 0 && i%cols != 0 && slices.Contains(s.Links, i-1) {
					ui.Box(c.Key("lk")).Absolute().Left(-lgSlotGap+2).Top(20).Size(lgSlotGap-4, 2).Radius(1).
						Background(p.Foreground.Alpha(.6)).Tooltip(i18n.T("legion.support.tip", "Support: these two win more side by side"))
				}
			})
		}
		if s.ActiveOp == nil {
			ui.Column(c.Key("cell-add")).FillWidth().FillHeight().MinWidth(0).MinHeight(96).AlignItems(ui.Center).Justify(ui.Center).Gap(2).Padding(10).
				Radius(lgCardR).Border(1, p.Border).BorderStyle(ui.BorderDashed).Children(func() {
				a.lgAddButtons(c, p, g4Ghost)
			})
		}
	})
}

const lgCardR = 10 // the squad page's cards' corners

const (
	lgSlotGap   = 12
	lgSlotTrack = 190 // a card's least width
)

// lgSlotCols is how many slot columns fit w: as many lgSlotTrack-wide ones
// as fit, at least one. A squad of fewer keeps the same columns, so its
// cards are as wide as a full squad's.
func lgSlotCols(w float32) int {
	if w <= 0 {
		return 3
	}
	return max(1, int((w+lgSlotGap)/(lgSlotTrack+lgSlotGap)))
}

// lgOrdersEdit is the standing orders: one card of rows, the budget and
// time limit with their units beside the field, the three rules used
// most, and Advanced as the card's last row, its rows opening under it.
func (a *App) lgOrdersEdit(c *ui.Context, p *theme.Palette, s *api.LegionSquad) {
	st := a.lg()
	x := a.lgx()
	o := s.Orders
	if x.edSquad != s.ID {
		x.edSquad = s.ID
		x.budget = strconv.FormatFloat(o.Budget, 'f', -1, 64)
		x.timeMin = strconv.Itoa(o.TimeLimit)
		x.objNew = ""
	}
	set := func(k string, v any) {
		if st.busy == "" {
			a.lgSquadSet(s, "orders", map[string]any{"orders": map[string]any{k: v}})
		}
	}
	locked := s.ActiveOp != nil
	num := func(key, pre, unit string, buf *string, save func(float64)) {
		ui.Row(c.Key(key)).Gap(6).AlignItems(ui.Center).Children(func() {
			if pre != "" {
				ui.Text(c, pre).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).NoWrap()
			}
			in := g3Input(c.Key("in"), p, buf, "").Width(76)
			commit := func() {
				v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(*buf, "$")), 64)
				if err == nil && v > 0 && !locked {
					save(v)
				}
			}
			if in.Submitted() {
				commit()
			}
			if lgBlurred(key, in.Focused()) {
				commit()
			}
			if unit != "" {
				ui.Text(c, unit).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).NoWrap()
			}
		})
	}
	sw := func(label string, on bool, field string) {
		sRow(c, p, label, "", func() {
			if sSwitch(c, p, label, on) && !locked {
				set(field, !on)
			}
		})
	}
	lgSection(c, p, "lg-sec-orders", i18n.T("legion.orders", "Standing orders"), func() {
		sGroup(c, p, "", func() {
			sRow(c, p, i18n.T("legion.order.budgetLabel", "Budget"), "", func() {
				num("o-budget", "$", "", &x.budget, func(v float64) {
					if v != o.Budget {
						set("budget", v)
					}
				})
			})
			sRow(c, p, i18n.T("legion.order.timeLabel", "Time limit"), "", func() {
				num("o-time", "", i18n.T("legion.order.min", "min"), &x.timeMin, func(v float64) {
					if int(v) != o.TimeLimit {
						set("timeLimit", int(v))
					}
				})
			})
			sw(i18n.T("legion.order.ask", "Asks only for permissions"), o.AskOnlyForPermissions, "askOnlyForPermissions")
			sw(i18n.T("legion.order.worktrees", "A worktree each"), o.Worktrees, "worktrees")
			sw(i18n.T("legion.order.noPushMain", "Never pushes main"), o.NoPushMain, "noPushMain")
			lgAdvancedRow(c, p, &x.advanced)
			if !x.advanced {
				return
			}
			sRow(c, p, i18n.T("legion.order.base", "Base"), "", func() {
				opts := []selOpt{{"auto", i18n.T("legion.order.baseAuto", "By load, automatically")}}
				if b := a.lgBasesWant(); b != nil {
					for _, x := range b.Bases {
						id := x.ID
						if x.Local || id == "" {
							// This computer: its own value, apart from auto (yetone/alma-releases#951).
							id = "here"
						}
						opts = append(opts, selOpt{id, x.Label})
					}
				}
				cur := o.Base
				if cur == "" {
					cur = "auto"
				}
				if v, ok := netSNativeSelect(c, p, "a-base-sel", cur, opts); ok && !locked {
					set("base", v)
				}
			})
			sRow(c, p, i18n.T("legion.order.maxRework", "Reviewer sends back at most"), "", func() {
				opts := []selOpt{}
				for _, n := range []int{0, 1, 2, 3, 5, 9} {
					opts = append(opts, selOpt{strconv.Itoa(n), i18n.T("legion.order.times", "{{n}}×", "n", strconv.Itoa(n))})
				}
				if v, ok := netSNativeSelect(c, p, "a-rework-sel", strconv.Itoa(o.MaxRework), opts); ok && !locked {
					n, _ := strconv.Atoi(v)
					set("maxRework", n)
				}
			})
			sRow(c, p, i18n.T("legion.order.overBudget", "Over budget"), "", func() {
				if v, ok := netSNativeSelect(c, p, "a-over-sel", lgOr(o.OverBudget, "pause"), []selOpt{
					{"pause", i18n.T("legion.order.over.pause", "Pause the squad and ask")},
					{"ask", i18n.T("legion.order.over.ask", "Ask, keep going")},
					{"continue", i18n.T("legion.order.over.continue", "Keep going")},
				}); ok && !locked {
					set("overBudget", v)
				}
			})
			sRow(c, p, i18n.T("legion.order.reportsLabel", "Reports"), "", func() {
				if v, ok := netSNativeSelect(c, p, "a-rep-sel", lgOr(o.Reports, "rounds"), []selOpt{
					{"rounds", i18n.T("legion.order.reports.rounds", "Rounds and questions only")},
					{"all", i18n.T("legion.order.reports.all", "Everything")},
				}); ok && !locked {
					set("reports", v)
				}
			})
			sRow(c, p, i18n.T("legion.order.onFailLabel", "When one line fails"), "", func() {
				if v, ok := netSNativeSelect(c, p, "a-fail-sel", lgOr(o.OnFail, "continue"), []selOpt{
					{"continue", i18n.T("legion.order.onFail.continue", "The rest go on; decide at debrief")},
					{"halt", i18n.T("legion.order.onFail.halt", "Halt the squad")},
				}); ok && !locked {
					set("onFail", v)
				}
			})
			brief := o.ConfirmBrief == nil || *o.ConfirmBrief
			sw(i18n.T("legion.order.confirmBrief", "Confirm the briefing first"), brief, "confirmBrief")
		})
	})
}

type lgAdvChevKey struct{}

// lgAdvancedRow is Advanced as a row of the card being drawn: muted, its
// chevron turning down as it opens; the rows after it show once open.
func lgAdvancedRow(c *ui.Context, p *theme.Palette, open *bool) {
	sgRowRule(c, p)
	label := i18n.T("settings.advanced.title", "Advanced")
	b := ui.ButtonBase(c.Key("lg-adv")).FillWidth().MinHeight(40).Padding(0, sgCardPadX).Gap(6).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground
	if b.Hovered() || *open {
		fg = p.Foreground
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	rot := float32(-90)
	if *open {
		rot = 0
	}
	b.Children(func() {
		ui.Text(c, label).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(fg)
		ic := ui.Icon(c, bdIChevron).Size(12, 12).Shrink(0).TextColor(fg)
		ic.Rotate(ic.AnimateWith(lgAdvChevKey{}, rot, 150*time.Millisecond, bdEaseOut))
	})
	if b.Clicked() {
		*open = !*open
	}
}

func lgOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// lgBlurred reports the frame a field lost focus.
func lgBlurred(key string, focused bool) bool {
	was := lgFocusWas[key]
	lgFocusWas[key] = focused
	return was && !focused
}

var lgFocusWas = map[string]bool{}

// lgObjectivesEdit is what wins an operation: natural-language acceptance
// goals (automatically verified by AI) or legacy commands, a row each, a
// field to add one, and the reviewer's sign-off, all one card.
func (a *App) lgObjectivesEdit(c *ui.Context, p *theme.Palette, s *api.LegionSquad) {
	st := a.lg()
	x := a.lgx()
	locked := s.ActiveOp != nil
	objs := func(list []api.LegionObjective) []map[string]any {
		out := make([]map[string]any, len(list))
		for i, o := range list {
			m := map[string]any{}
			if o.Goal != "" {
				m["goal"] = o.Goal
			}
			if o.Cmd != "" {
				m["cmd"] = o.Cmd
			}
			if o.Dir != "" {
				m["dir"] = o.Dir
			}
			out[i] = m
		}
		return out
	}
	lgSection(c, p, "lg-sec-obj", i18n.T("legion.objectives", "Objectives"), func() {
		sGroup(c, p, "", func() {
			for i, o := range s.Objectives {
				sgRowRule(c, p)
				ui.Row(c.Key("obj-"+strconv.Itoa(i))).FillWidth().MinHeight(40).Padding(6, sgCardPadX).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, lgITarget).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
					if o.Goal != "" {
						ui.Text(c, o.Goal).FontSize(13).LineHeight(1.45).TextColor(p.Foreground).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
						if o.Cmd != "" {
							ui.Text(c, o.Cmd).Font(theme.FontMono).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground).Shrink(1).SingleLine().Ellipsis("…").MaxWidth(180)
						}
					} else {
						ui.Text(c, o.Cmd).Font(theme.FontMono).FontSize(12.5).LineHeight(1.5).TextColor(p.Foreground).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
					}
					if o.Dir != "" {
						ui.Text(c, o.Dir+"/").Font(theme.FontMono).FontSize(12).LineHeight(1.5).TextColor(p.MutedForeground).Shrink(0)
					}
					ui.Spacer(c).Grow(1)
					if !locked {
						g := ghostIcon{w: 24, radius: radiusSm, icon: 12, fg: p.MutedForeground, hoverFg: p.Foreground}
						if g.build(c.Key("rm"), p, lgIX, i18n.T("legion.obj.remove", "Remove")).Clicked() && st.busy == "" {
							list := slices.Delete(slices.Clone(s.Objectives), i, i+1)
							a.lgSquadSet(s, "objectives", map[string]any{"objectives": objs(list)})
						}
					}
				})
			}
			if !locked {
				sgRowRule(c, p)
				ui.Row(c.Key("obj-add")).FillWidth().Padding(10, sgCardPadX).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, bdIPlus).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
					in := g3Input(c.Key("obj-in"), p, &x.objNew, i18n.T("legion.obj.add", "Describe what counts as done, e.g. all unit tests pass and build succeeds")).Grow(1).MinWidth(0)
					if in.Submitted() && strings.TrimSpace(x.objNew) != "" && st.busy == "" {
						text := strings.TrimSpace(x.objNew)
						list := append(slices.Clone(s.Objectives), api.LegionObjective{Goal: text})
						x.objNew = ""
						a.lgSquadSet(s, "objectives", map[string]any{"objectives": objs(list)})
					}
				})
			}
			label := i18n.T("legion.signoff", "The reviewer signs off")
			sRow(c, p, label, "", func() {
				if sSwitch(c, p, label, s.Signoff) && st.busy == "" && !locked {
					a.lgSquadSet(s, "signoff", map[string]any{"signoff": !s.Signoff})
				}
			})
		})
		if len(s.Objectives) == 0 {
			ui.Text(c, i18n.T("legion.noObjectives", "None: an operation is won when you sign it off.")).PaddingStart(2).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		}
	})
}

// ---- 01 the barracks ----

func (a *App) lgBarracks(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	x := a.lgx()
	ui.Scroll(c.Key("lg-bk-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c.Key("lg-bk")).FillWidth().MaxWidth(820).AlignSelf(ui.Center).Gap(14).Padding(8, 20, 32, 20).Children(func() {
			ui.Row(c.Key("lg-bk-bar")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if v, ok := sSegmented(c, p, "lg-bk-filter", x.filter, []selOpt{
					{"all", i18n.T("legion.filter.all", "All")},
					{"eng", lgRole("eng")}, {"rev", lgRole("rev")}, {"sco", lgRole("sco")}, {"cmd", lgRole("cmd")},
				}); ok {
					x.filter = v
				}
				ui.Spacer(c).Grow(1)
				if g4Btn(c.Key("lg-bk-import"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.import", "Import"), disabled: st.busy != ""}).Clicked() {
					a.lgImportUnit()
				}
				if g4Btn(c.Key("lg-bk-recruit"), p, g4B{v: g4Outline, sm: true, icon: bdIPlus, iconSize: 12, label: i18n.T("legion.recruit", "Recruit")}).Clicked() {
					x.recruit = lgRecruitForm{open: true, pres: x.recruit.pres, role: lgRecruitRole(x.filter), agent: "claude"}
				}
			})
			n := 0
			ui.Column(c.Key("lg-bk-list")).FillWidth().Children(func() {
				for _, u := range st.roster {
					if x.filter != "all" && u.Role != x.filter {
						continue
					}
					n++
					if a.lgUnitRow(c, p, u) {
						x.unit = u.ID
					}
				}
			})
			if n == 0 {
				ui.Text(c, i18n.T("legion.bk.empty", "No one here yet.")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			}
		})
	})
}

// lgUnitRow is a unit in the barracks: callsign, role, agent and model,
// its base, rank, record; a dot when a promotion waits for a pick.
func (a *App) lgUnitRow(c *ui.Context, p *theme.Palette, u api.LegionUnit) bool {
	b := ui.ButtonBase(c.Key("u-"+u.ID)).FillWidth().Height(40).Gap(10).Padding(0, 8).Radius(8).AlignItems(ui.Center).Label(lgCallsign(u.Callsign))
	if b.Hovered() {
		b.Background(p.Foreground.Alpha(.04))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Row(c).Width(96).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, lgCallsign(u.Callsign)).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			if u.PendingPerk != nil {
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Primary).Tooltip(i18n.T("legion.perk.waiting", "a new ability to pick"))
			}
		})
		who := lgRole(u.Role) + " · " + a.lgAgentModel(u.Agent, u.Model)
		if u.Computer != nil && u.Computer.Label != "" {
			who += " · " + u.Computer.Label
		}
		ui.Text(c, who).Grow(1).MinWidth(0).Shrink(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
		if u.Busy {
			lgChip(c, p, "busy", i18n.T("legion.busyShort", "In operation"))
		}
		lgPips(c, p, u.Rank)
		ui.Text(c, lgRank(u.Rank, u.RankName)).Width(96).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…")
		rec := ""
		if u.Stats.Ops > 0 {
			rec = i18n.T("legion.record", "{{wins}}/{{ops}} won", "wins", strconv.Itoa(u.Stats.Wins), "ops", strconv.Itoa(u.Stats.Ops))
		}
		ui.Text(c, rec).Width(68).TextAlign(ui.End).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
	})
	return b.Clicked()
}

// lgUnitDialog is a unit's card: record, abilities, lessons, kit,
// support; join the squad, export, dismiss.
func (a *App) lgUnitDialog(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	x := a.lgx()
	var u *api.LegionUnit
	for i := range st.roster {
		if st.roster[i].ID == x.unit {
			u = &st.roster[i]
		}
	}
	close := func() { x.unit = "" }
	title, desc := "", ""
	if u != nil {
		title = lgCallsign(u.Callsign)
		desc = lgRole(u.Role) + " · " + a.lgAgentModel(u.Agent, u.Model)
		if u.Computer != nil && u.Computer.Label != "" {
			desc += " · " + i18n.T("legion.unit.base", "on {{name}}", "name", u.Computer.Label)
		}
		if x.modelFor != u.ID {
			x.modelFor, x.modelBuf, x.skillNew, x.nameBuf = u.ID, u.Model, "", title
		}
	}
	set := func(body map[string]any) {
		id := u.ID
		a.lgDo("unit", func(ctx context.Context, cl *api.Client) error {
			_, err := cl.LegionUpdateUnit(ctx, id, body)
			return err
		}, nil)
	}
	bdDialog(c, p, "lg-unit-dlg", &x.unitPres, u != nil, close, 540, func() {
		g4DlgHeader(c, p, title, desc)
		ui.Scroll(c.Key("lg-unit-scroll")).MaxHeight(560).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(16).Padding(sgStep6, sgStep16, 4, sgStep16).Children(func() {
				if u == nil {
					return
				}
				ui.Row(c.Key("rank")).Gap(8).AlignItems(ui.Center).Children(func() {
					lgPips(c, p, u.Rank)
					ui.Text(c, lgRank(u.Rank, u.RankName)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
				})
				// The record.
				ui.Row(c.Key("stats")).FillWidth().Gap(8).Children(func() {
					stat := func(k, v, label string) {
						ui.Column(c.Key(k)).Grow(1).Basis(0).MinWidth(0).Gap(2).Padding(8, 10).Radius(8).Background(p.Foreground.Alpha(.035)).Children(func() {
							ui.Text(c, v).FontSize(15).FontWeight(600).LineHeight(1.3).FontFeatures("tnum").TextColor(p.Foreground).NoWrap()
							ui.Text(c, label).FontSize(11).LineHeight(1.35).TextColor(p.MutedForeground).NoWrap()
						})
					}
					r := u.Record
					stat("s-ops", strconv.Itoa(u.Stats.Ops), i18n.T("legion.stat.ops", "Operations"))
					stat("s-rate", lgPct(r.Rate, u.Stats.Ops), i18n.T("legion.stat.rate", "Won"))
					stat("s-rework", lgPct(r.ReworkRate, u.Stats.Ops), i18n.T("legion.stat.rework", "Reworked"))
					med := "—"
					if r.MedianMinutes > 0 {
						med = lgMins(r.MedianMinutes)
					}
					stat("s-med", med, i18n.T("legion.stat.median", "Median time"))
					cost := "—"
					if r.CostPerOp > 0 {
						cost = lgMoney(r.CostPerOp)
					}
					stat("s-cost", cost, i18n.T("legion.stat.cost", "Per operation"))
				})
				if pk := u.PendingPerk; pk != nil {
					ui.Row(c.Key("perk")).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 10).Radius(8).Border(1, p.Primary.Alpha(.45)).Children(func() {
						ui.Text(c, i18n.T("legion.perk.banner", "Promoted to {{rank}}: pick a new ability", "rank", lgRank(pk.Rank, ""))).
							Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
						if g4Btn(c.Key("perk-go"), p, g4B{v: g4Primary, sm: true, label: i18n.T("legion.perk.pick", "Pick")}).Clicked() {
							a.lgb().perk = u.ID
							close() // one dialog at a time: the choice replaces the card
						}
					})
				}
				if len(u.Abilities) > 0 {
					lgSection(c, p, "abil", i18n.T("legion.abilities", "Abilities"), func() {
						for i, ab := range u.Abilities {
							ui.Row(c.Key("ab-" + strconv.Itoa(i))).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
								ui.Text(c, lgPerkText(ab.ID, ab.Text)).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(3)
								ui.Text(c, lgRank(ab.Rank, "")).Shrink(0).FontSize(textXs).LineHeight(lhSm).TextColor(p.MutedForeground)
							})
						}
					})
				}
				if len(u.Lessons) > 0 {
					lgSection(c, p, "less", i18n.T("legion.lessons", "Lessons"), func() {
						for i, l := range u.Lessons {
							ui.Row(c.Key("ls-" + strconv.Itoa(i))).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
								ui.Text(c, l.Text).Grow(1).MinWidth(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(.86)).MaxLines(3)
								if l.At > 0 {
									ui.Text(c, time.UnixMilli(l.At).Format("01-02")).Shrink(0).FontSize(textXs).LineHeight(lhSm).TextColor(p.MutedForeground)
								}
							})
						}
					})
				}
				// Kit: skills it takes on every operation.
				lgSection(c, p, "kit", i18n.T("legion.kit.title", "Kit"), func() {
					ui.Row(c.Key("kit-row")).FillWidth().Wrap().GapX(6).GapY(6).AlignItems(ui.Center).Children(func() {
						for i, sk := range u.Skills {
							ui.Row(c.Key("sk-"+strconv.Itoa(i))).Height(24).Gap(4).Padding(0, 4, 0, 9).Radius(12).Border(1, p.Border).AlignItems(ui.Center).Children(func() {
								ui.Text(c, sk).Font(theme.FontMono).FontSize(11.5).TextColor(p.Foreground).NoWrap()
								g := ghostIcon{w: 16, radius: 8, icon: 9, fg: p.MutedForeground, hoverFg: p.Foreground}
								if g.build(c.Key("x"), p, lgIX, i18n.T("legion.obj.remove", "Remove")).Clicked() && st.busy == "" {
									set(map[string]any{"skills": slices.Delete(slices.Clone(u.Skills), i, i+1)})
								}
							})
						}
						in := g3Input(c.Key("kit-in"), p, &x.skillNew, i18n.T("legion.kit.add", "Add a skill")).Width(140)
						if in.Submitted() && strings.TrimSpace(x.skillNew) != "" && st.busy == "" {
							sk := strings.TrimSpace(x.skillNew)
							x.skillNew = ""
							if !slices.Contains(u.Skills, sk) {
								set(map[string]any{"skills": append(slices.Clone(u.Skills), sk)})
							}
						}
					})
				})
				if len(u.Support) > 0 {
					lgSection(c, p, "sup", i18n.T("legion.support.title", "Support"), func() {
						for _, sp := range u.Support {
							ui.Row(c.Key("sp-" + sp.Callsign)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								mark := p.Foreground.Alpha(.15)
								if sp.Link {
									mark = p.Foreground.Alpha(.6)
								}
								ui.Box(c).Size(10, 2).Radius(1).Background(mark).Shrink(0)
								ui.Text(c, lgCallsign(sp.Callsign)).Width(72).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
								line := i18n.T("legion.support.together", "{{n}} together", "n", strconv.Itoa(sp.Ops))
								if sp.Ops > 0 {
									line += " · " + i18n.T("legion.support.rate", "won {{p}}", "p", lgPct(float64(sp.Wins)/float64(sp.Ops), sp.Ops))
								}
								ui.Text(c, line).Grow(1).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
							})
						}
					})
				}
				// Its callsign, in any language; the one an operation started
				// with stays to its end.
				lgSection(c, p, "name", i18n.T("legion.unit.callsign", "Callsign"), func() {
					in := g3Input(c.Key("name-in"), p, &x.nameBuf, title).FillWidth()
					if u.Busy {
						in.Disabled(true)
						return
					}
					if !in.Submitted() && !lgBlurred("lg-unit-name", in.Focused()) || st.busy != "" {
						return
					}
					cs := strings.ToLower(strings.TrimSpace(x.nameBuf))
					if cs == "" || cs == u.Callsign {
						x.nameBuf = title
						return
					}
					id, was := u.ID, title
					a.lgDo("unit", func(ctx context.Context, cl *api.Client) error {
						_, err := cl.LegionUpdateUnit(ctx, id, map[string]any{"callsign": cs})
						return err
					}, func(err error) {
						if x.modelFor != id {
							return
						}
						if x.nameBuf = lgCallsign(cs); err != nil {
							x.nameBuf = was
						}
					})
				})
				// The agent can change on a unit that has served: its record,
				// kit and lessons stay, the next operation starts it on the
				// new one (Discord: Asty — alma to pi took a new recruit).
				lgSection(c, p, "agent", i18n.T("legion.unit.agent", "Agent"), func() {
					if agent, model, changed := a.lgAgentSelect(c, p, "agent-sel", u.Agent, u.Model); changed && st.busy == "" {
						body := map[string]any{"agent": agent, "effort": ""}
						if model != u.Model {
							body["model"] = model
							x.modelBuf = model
						}
						set(body)
					}
				})
				cwd := st.lgUnitCwd(u.ID)
				lgSection(c, p, "model", i18n.T("legion.unit.model", "Model"), func() {
					if u.Agent == "alma" {
						if v, ok := netSNativeSelect(c, p, "model-sel", u.Model, a.lgAlmaModels(u.Model)); ok && v != u.Model && st.busy == "" {
							x.modelBuf = v
							set(map[string]any{"model": v})
						}
						return
					}
					pick := func(v string) {
						if v != u.Model && st.busy == "" {
							x.modelBuf = v
							body := map[string]any{"model": v}
							if !a.lgEffortOK(x, cwd, u.Agent, v, u.Effort) {
								body["effort"] = ""
							}
							set(body)
						}
					}
					if a.lgModelPicker(c, p, x, "lg-unit-model-pick", cwd, u.Agent, u.Model, pick) {
						return
					}
					in := g3Input(c.Key("model-in"), p, &x.modelBuf, lgAgent(u.Agent)).FillWidth()
					if (in.Submitted() || lgBlurred("lg-unit-model", in.Focused())) && strings.TrimSpace(x.modelBuf) != u.Model && st.busy == "" {
						set(map[string]any{"model": strings.TrimSpace(x.modelBuf)})
					}
					a.lgModelProblem(c, p, x, cwd, u.Agent)
				})
				// A commander starts on its effort too, as its chat is opened (Discord: jym).
				if a.lgEfforts(x, cwd, u.Agent, u.Model, u.Effort) != nil {
					lgSection(c, p, "effort", i18n.T("board.reasoningEffort", "Thinking effort"), func() {
						a.lgEffortRow(c, p, x, cwd, u.Agent, u.Model, u.Effort, func(v string) {
							if v != u.Effort && st.busy == "" {
								set(map[string]any{"effort": v})
							}
						})
					})
				}
				if u.Origin != nil && u.Origin.Title != "" {
					g4Xs(c, i18n.T("legion.unit.origin", "Taken from “{{title}}”", "title", u.Origin.Title), p.MutedForeground)
				}
			})
		})
		g4DlgFooter(c, func() {
			if g4Btn(c.Key("u-dismiss"), p, g4B{v: g4Ghost, label: i18n.T("legion.dismiss", "Dismiss"), fg: p.Destructive, disabled: st.busy != "" || u == nil || u.Busy}).Clicked() && u != nil {
				id := u.ID
				a.lgDo("dismiss", func(ctx context.Context, cl *api.Client) error { return cl.LegionDismiss(ctx, id) }, func(err error) {
					if err == nil {
						close()
					}
				})
			}
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("u-export"), p, g4B{v: g4Outline, label: i18n.T("legion.export", "Export")}).Clicked() && u != nil {
				a.lgExportUnit(u.ID, u.Callsign)
			}
			if s := st.squad(); s != nil && u != nil && s.ActiveOp == nil && !slices.ContainsFunc(s.Slots, func(sl api.LegionSlot) bool { return sl.UnitID == u.ID }) {
				if g4Btn(c.Key("u-join"), p, g4B{v: g4Primary, label: i18n.T("legion.join", "Add to {{name}}", "name", s.Name), disabled: st.busy != ""}).Clicked() {
					a.lgSquadSet(s, "slots", map[string]any{"slots": lgSlotsWith(s, u.ID)})
					close()
				}
			} else if s != nil && u != nil && s.ActiveOp == nil {
				if g4Btn(c.Key("u-leave"), p, g4B{v: g4Outline, label: i18n.T("legion.leave", "Take out of {{name}}", "name", s.Name), disabled: st.busy != ""}).Clicked() {
					slots := []map[string]any{}
					for _, sl := range s.Slots {
						if sl.UnitID != u.ID {
							slots = append(slots, map[string]any{"unitId": sl.UnitID, "area": sl.Area})
						}
					}
					a.lgSquadSet(s, "slots", map[string]any{"slots": slots})
					close()
				}
			}
		})
	})
}

func lgPct(v float64, n int) string {
	if n == 0 {
		return "—"
	}
	return strconv.Itoa(int(v*100+.5)) + "%"
}

// lgExportHook and lgImportHook stand in for the save and open pickers in
// tests.
var (
	lgExportHook func(name string) string
	lgImportHook func() string
)

// lgExportUnit saves a unit as a file someone else can import.
func (a *App) lgExportUnit(id, callsign string) {
	cl := a.lgClient()
	if cl == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		file, err := cl.LegionExportUnit(ctx, id)
		if err != nil {
			a.update(func() { a.showError(lgErrText(err)) })
			return
		}
		name := callsign + ".legion-unit.json"
		var path string
		switch {
		case lgExportHook != nil:
			path = lgExportHook(name)
		case bdPickReady():
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{DefaultPath: name})
		}
		if err != nil || path == "" {
			return
		}
		data, _ := json.MarshalIndent(file, "", "  ")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			a.update(func() { a.showError(err.Error()) })
			return
		}
		a.update(func() { a.showToast(i18n.T("legion.exported", "Saved {{name}}", "name", lgCallsign(callsign))) })
	}()
}

// lgImportUnit takes a unit someone exported onto the roster.
func (a *App) lgImportUnit() {
	cl := a.lgClient()
	if cl == nil {
		return
	}
	go func() {
		var path string
		switch {
		case lgImportHook != nil:
			path = lgImportHook()
		case bdPickReady():
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{})
			if err == nil && len(paths) > 0 {
				path = paths[0]
			}
		}
		if path == "" {
			return
		}
		data, err := os.ReadFile(path)
		var file map[string]any
		if err == nil {
			err = json.Unmarshal(data, &file)
		}
		if err != nil {
			a.update(func() { a.showError(i18n.T("legion.importBad", "Not a Legion unit file")) })
			return
		}
		a.update(func() {
			var u *api.LegionUnit
			a.lgDo("import", func(ctx context.Context, cl *api.Client) (err error) {
				u, err = cl.LegionImportUnit(ctx, file)
				return err
			}, func(err error) {
				if err == nil && u != nil {
					a.showToast(i18n.T("legion.imported", "{{name}} joined the barracks", "name", lgCallsign(u.Callsign)))
				}
			})
		})
	}()
}

// lgRecruitDialog recruits a unit: from a role's template, or from a chat
// lgPickDialog is the squad's From barracks: everyone in the barracks who
// is not in this squad yet, each added with a click; the list stays open
// for the next.
func (a *App) lgPickDialog(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	x := a.lgx()
	s := st.squad()
	open := x.pickOpen && s != nil && s.ActiveOp == nil && x.view == lgViewSquad
	close := func() { x.pickOpen = false }
	bdDialog(c, p, "lg-pick-dlg", &x.pickPres, open, close, 460, func() {
		if s == nil {
			return
		}
		g4DlgHeader(c, p, i18n.T("legion.fromBarracks", "From barracks"), "")
		free := lgNotIn(st.roster, s)
		ui.Scroll(c.Key("lg-pick-scroll")).MaxHeight(420).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Gap(2).Padding(4, 13, 13, 13).Children(func() {
				if len(free) == 0 {
					ui.Text(c, i18n.T("legion.fromBarracksEmpty", "Everyone in the barracks is already in this squad.")).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Padding(6.5)
					return
				}
				for _, u := range free {
					b := ui.ButtonBase(c.Key("pk-"+u.ID)).FillWidth().Gap(10).AlignItems(ui.Center).Padding(8, 10).Radius(7).Label(lgCallsign(u.Callsign))
					if st.busy != "" {
						b.Disabled(true)
					}
					if b.Hovered() {
						b.Background(p.Foreground.Alpha(.05))
					}
					b.Transition(colorFade(hoverDuration)).Children(func() {
						ui.Text(c, lgCallsign(u.Callsign)).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).Shrink(0)
						who := a.lgAgentModel(u.Agent, u.Model)
						ui.Text(c, who).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
						ui.Spacer(c).Grow(1)
						lgPips(c, p, u.Rank)
						ui.Text(c, lgRole(u.Role)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
					})
					if b.Clicked() && st.busy == "" {
						a.lgSquadSet(s, "slots", map[string]any{"slots": lgSlotsWith(s, u.ID)})
					}
				}
			})
		})
		g4DlgFooter(c, func() {
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("pk-done"), p, g4B{v: g4Outline, label: i18n.T("common.close", "Close")}).Clicked() {
				close()
			}
		})
	})
}

// lgNotIn is the roster less the squad's members, in roster order.
func lgNotIn(roster []api.LegionUnit, s *api.LegionSquad) []api.LegionUnit {
	out := []api.LegionUnit{}
	for _, u := range roster {
		if !slices.ContainsFunc(s.Slots, func(sl api.LegionSlot) bool { return sl.UnitID == u.ID }) {
			out = append(out, u)
		}
	}
	return out
}

// lgSlotsWith is the squad's slots, as the server takes them, with unit
// added at the end.
func lgSlotsWith(s *api.LegionSquad, unit string) []map[string]any {
	slots := []map[string]any{}
	for _, sl := range s.Slots {
		slots = append(slots, map[string]any{"unitId": sl.UnitID, "area": sl.Area})
	}
	return append(slots, map[string]any{"unitId": unit})
}

// that went well.
func (a *App) lgRecruitDialog(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	x := a.lgx()
	f := &x.recruit
	cwd := st.lgUnitCwd("")
	close := func() { f.open = false }
	bdDialog(c, p, "lg-recruit-dlg", &f.pres, f.open, close, 460, func() {
		g4DlgHeader(c, p, i18n.T("legion.recruit", "Recruit"), "")
		ui.Column(c).Gap(12).Padding(sgStep6, sgStep16).Children(func() {
			if v, ok := sSegmented(c, p, "rc-role", f.role, []selOpt{{"eng", lgRole("eng")}, {"rev", lgRole("rev")}, {"sco", lgRole("sco")}, {"cmd", lgRole("cmd")}}); ok {
				f.role = v
			}
			row := func(key, label string, fn func()) {
				ui.Row(c.Key(key)).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, label).Width(84).Shrink(0).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					fn()
				})
			}
			row("rc-agent", i18n.T("legion.unit.agent", "Agent"), func() {
				if agent, model, changed := a.lgAgentSelect(c, p, "rc-agent-sel", f.agent, f.model); changed {
					f.agent, f.model, f.effort = agent, model, ""
				}
			})
			row("rc-model", i18n.T("legion.unit.model", "Model"), func() {
				if f.agent == "alma" {
					if v, ok := netSNativeSelect(c, p, "rc-model-sel", f.model, a.lgAlmaModels(f.model)); ok {
						f.model = v
					}
					return
				}
				pick := func(v string) {
					f.model = v
					if !a.lgEffortOK(x, cwd, f.agent, v, f.effort) {
						f.effort = ""
					}
				}
				if l, ok := a.lgLaunch(x, cwd, f.agent); ok && len(l.Models) > 0 {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						a.lgModelPicker(c, p, x, "lg-rc-model-pick", cwd, f.agent, f.model, pick)
					})
				} else {
					g3Input(c.Key("rc-model-in"), p, &f.model, i18n.T("legion.unit.modelDefault", "The agent's default")).Grow(1)
				}
			})
			if l, _ := a.lgLaunch(x, cwd, f.agent); f.agent != "alma" && l.Problem != nil {
				ui.Row(c.Key("rc-model-why")).Margin(-6, 0, 0, 94).Children(func() { a.lgModelProblem(c, p, x, cwd, f.agent) })
			}
			if a.lgEfforts(x, cwd, f.agent, strings.TrimSpace(f.model), f.effort) != nil {
				row("rc-effort", i18n.T("board.reasoningEffort", "Thinking effort"), func() {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						a.lgEffortRow(c, p, x, cwd, f.agent, strings.TrimSpace(f.model), f.effort, func(v string) { f.effort = v })
					})
				})
			}
			row("rc-cs", i18n.T("legion.unit.callsign", "Callsign"), func() {
				g3Input(c.Key("rc-cs-in"), p, &f.callsign, i18n.T("legion.unit.callsignNext", "Next in the alphabet")).Grow(1)
			})
			if froms := a.lgRecruitSources(); len(froms) > 1 {
				row("rc-from", i18n.T("legion.unit.from", "From a chat"), func() {
					if v, ok := netSNativeSelect(c, p, "rc-from-sel", f.from, froms); ok {
						f.from = v
					}
				})
			}
			if f.err != "" {
				g4Xs(c, f.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("rc-cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				close()
			}
			if g4Btn(c.Key("rc-go"), p, g4B{v: g4Primary, label: i18n.T("legion.recruit", "Recruit"), spin: st.busy == "recruit", disabled: st.busy != ""}).Clicked() {
				body := map[string]any{"role": f.role, "agent": f.agent}
				if m := strings.TrimSpace(f.model); m != "" {
					body["model"] = m
				}
				if f.effort != "" && f.role != "cmd" {
					body["effort"] = f.effort
				}
				if cs := strings.ToLower(strings.TrimSpace(f.callsign)); cs != "" {
					body["callsign"] = cs
				}
				if f.from != "" {
					body["fromRef"] = f.from
					body["fromTitle"] = a.lgRefTitle(f.from)
				}
				if s := st.squad(); s != nil && s.ActiveOp == nil && x.view == lgViewSquad {
					body["squad"] = s.ID
				}
				f.err = ""
				var u *api.LegionUnit
				a.lgDo("recruit", func(ctx context.Context, cl *api.Client) (err error) {
					u, err = cl.LegionRecruit(ctx, body)
					return err
				}, func(err error) {
					if err != nil {
						f.err = lgErrText(err)
						return
					}
					close()
					if u != nil {
						a.showToast(i18n.T("legion.recruited", "{{name}} joined the barracks", "name", lgCallsign(u.Callsign)))
					}
				})
			}
		})
	})
}

// lgRecruitSources are the chats on the Legion's computer a unit can be
// taken from: its sidebar's first threads (or its loaded threads when its
// Alma sidebar hasn't been drawn yet).
func (a *App) lgRecruitSources() []selOpt {
	out := []selOpt{{"", i18n.T("legion.unit.fromNone", "None, a fresh recruit")}}
	target := a.lgApp()
	if target == nil {
		return out
	}
	n := 0
	for _, t := range target.ux3.order {
		if t.Thread == "" { // a herdr agent in the merged sidebar (hds_merge.go)
			continue
		}
		if n++; n > 12 {
			break
		}
		ref := leadAlmaRef(t.Thread)
		out = append(out, selOpt{ref, a.lgRefTitle(ref)})
	}
	if n == 0 {
		for _, t := range target.threads {
			if hiddenFromThreadList(t) {
				continue
			}
			if n++; n > 12 {
				break
			}
			ref := leadAlmaRef(t.ID)
			out = append(out, selOpt{ref, a.lgRefTitle(ref)})
		}
	}
	return out
}

func (a *App) lgRefTitle(ref string) string {
	if id, ok := strings.CutPrefix(ref, "alma:"); ok {
		if target := a.lgApp(); target != nil {
			if t := target.threadByID(id); t != nil && t.Title != "" {
				return t.Title
			}
		}
	}
	return ref
}

// ---- 08 the bases ----

// lgBasesWant is the bases, fetched when shown and at most every 10 s.
func (a *App) lgBasesWant() *api.LegionBases {
	x := a.lgx()
	cl := a.lgClient()
	if cl != nil && !x.basesLoading && time.Since(x.basesAt) > 10*time.Second {
		x.basesLoading = true
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
			defer cancel()
			b, err := cl.LegionBases(ctx)
			a.update(func() {
				x.basesLoading, x.basesAt = false, time.Now()
				if err == nil {
					x.bases = b
				}
			})
		}()
	}
	return x.bases
}

func (a *App) lgBases(c *ui.Context, p *theme.Palette) {
	b := a.lgBasesWant()
	ui.Scroll(c.Key("lg-bs-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c.Key("lg-bs")).FillWidth().MaxWidth(820).AlignSelf(ui.Center).Gap(18).Padding(8, 20, 32, 20).Children(func() {
			if b == nil {
				hdsEmpty(c, p, nil, true, i18n.T("herdr.empty.connecting", "Connecting…"), "")
				return
			}
			active := 0
			for _, o := range b.Ops {
				if o.State == "active" {
					active++
				}
			}
			ui.Text(c, i18n.T("legion.bases.summary", "{{n}} bases · {{ops}} in operation · {{cost}} this week",
				"n", strconv.Itoa(len(b.Bases)), "ops", strconv.Itoa(active), "cost", lgMoney(b.WeekCost))).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			ui.Row(c.Key("lg-bs-grid")).FillWidth().Wrap().GapX(10).GapY(10).Children(func() {
				for _, base := range b.Bases {
					lgBaseCard(c, p, base)
				}
			})
			if len(b.Ops) > 0 {
				lgSection(c, p, "lg-bs-ops", i18n.T("legion.bases.ops", "Operations"), func() {
					ui.Column(c.Key("ops")).FillWidth().Children(func() {
						for _, o := range b.Ops {
							a.lgBaseOpRow(c, p, b, o)
						}
					})
				})
			}
		})
	})
}

// lgBaseCard is a computer: its size, load, memory, toolchains, and a cell
// for each member it can run at once (grey: taken by another session).
func lgBaseCard(c *ui.Context, p *theme.Palette, b api.LegionBase) {
	ui.Column(c.Key("b-"+b.ID)).Width(180).Grow(1).MaxWidth(260).Gap(7).Padding(10, 12).Radius(9).Border(1, p.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, b.Label).FontSize(14).FontWeight(600).LineHeight(1.3).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			ui.Spacer(c).Grow(1)
			if b.Local {
				ui.Text(c, i18n.T("legion.bases.hq", "Command post")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
			}
		})
		size := []string{}
		if b.Cores > 0 {
			size = append(size, i18n.T("legion.bases.cores", "{{n}} cores", "n", strconv.Itoa(b.Cores)))
		}
		if b.MemTotal > 0 {
			size = append(size, fmt.Sprintf("%.0f GB", b.MemTotal/(1<<30)))
		}
		if b.State != "" && b.State != "online" && b.State != "ok" {
			size = append(size, b.State)
		}
		if len(size) > 0 {
			g4Xs(c, strings.Join(size, " · "), p.MutedForeground)
		}
		load := i18n.T("legion.bases.load", "Load {{p}}", "p", strconv.Itoa(int(b.Load*100+.5))+"%")
		if b.MemTotal > 0 {
			free := 1 - b.MemUsed/b.MemTotal
			if free > .3 {
				load += " · " + i18n.T("legion.bases.memOK", "memory to spare")
			} else {
				load += " · " + i18n.T("legion.bases.memTight", "memory tight")
			}
		}
		fg := p.Foreground.Alpha(.86)
		if b.Load > .85 {
			fg = p.Destructive
		}
		ui.Text(c, load).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		if len(b.Tools) > 0 {
			ui.Text(c, strings.Join(b.Tools, " · ")).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
		}
		ui.Row(c.Key("slots")).Wrap().GapX(3).GapY(3).Children(func() {
			for i := 0; i < b.Slots; i++ {
				col := p.Foreground.Alpha(.08)
				if i < b.Busy {
					col = p.Foreground.Alpha(.3)
				}
				ui.Box(c.Key("s"+strconv.Itoa(i))).Size(12, 12).Radius(3).Background(col).Border(1, p.Border.Alpha(.6))
			}
		})
	})
}

func (a *App) lgBaseOpRow(c *ui.Context, p *theme.Palette, b *api.LegionBases, o api.LegionBaseOp) {
	label := func(id string) string {
		for _, x := range b.Bases {
			if x.ID == id {
				return x.Label
			}
		}
		return id
	}
	row := ui.ButtonBase(c.Key("op-"+o.ID)).FillWidth().MinHeight(36).Gap(10).Padding(4, 8).Radius(8).AlignItems(ui.Center).Label(o.Task)
	if row.Hovered() {
		row.Background(p.Foreground.Alpha(.04))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		ui.Text(c, o.Task).Grow(1).MinWidth(0).Shrink(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Ellipsis("…")
		ui.Row(c.Key("bs")).Shrink(0).Gap(4).Children(func() {
			for _, id := range o.Bases {
				lgChip(c, p, "b-"+id, label(id))
			}
		})
		state := ""
		fg := p.MutedForeground
		switch o.State {
		case "active":
			state, fg = i18n.T("legion.op.active", "In operation"), p.Foreground
		case "won":
			state = "✓ " + i18n.T("legion.op.wonShort", "Won")
		case "lost":
			state, fg = i18n.T("legion.op.lostShort", "Lost"), p.Destructive
		case "ended":
			state = i18n.T("legion.op.endedShort", "Ended")
		}
		if o.At > 0 && o.State != "active" {
			state += " · " + time.UnixMilli(o.At).Format("01-02")
		}
		ui.Text(c, state).Width(110).TextAlign(ui.End).Shrink(0).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
		ui.Text(c, lgMoney(o.Cost)).Width(52).TextAlign(ui.End).Shrink(0).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground).NoWrap()
	})
	if row.Clicked() {
		x := a.lgx()
		st := a.lg()
		for _, s := range st.squads {
			if (s.ActiveOp != nil && s.ActiveOp.ID == o.ID) || (s.LastOp != nil && s.LastOp.ID == o.ID) {
				a.lgSelect(s.ID)
				x.view = lgViewSquad
				return
			}
		}
		if v := a.lgOpWant("op:" + o.ID); v != nil {
			a.lgOpenRef(v.Op.Lead)
		}
	}
}

// lgAgentOpts are the agents a unit can run on.
func lgAgentOpts() []selOpt {
	opts := []selOpt{}
	for _, ag := range []string{"claude", "codex", "pi", "omp", "agy", "opencode", "alma"} {
		opts = append(opts, selOpt{ag, lgAgent(ag)})
	}
	return opts
}

// Each ACP choice carries its first enabled model. The model picker can
// then change it without changing the selected provider.
func (a *App) lgAgentMenu(agent, model string) (string, []selOpt) {
	selected := agent
	if first, ok := a.lgACP(agent, model); ok {
		selected = first.Key()
	}
	opts := lgAgentOpts()
	seen := map[string]bool{}
	for _, m := range a.lgModels() {
		if m.ProviderType == "acp" && !seen[m.ProviderID] {
			opts = append(opts, selOpt{m.Key(), lgACPName(m)})
			seen[m.ProviderID] = true
		}
	}
	return selected, opts
}

func (a *App) lgAgentSelect(c *ui.Context, p *theme.Palette, key, agent, model string) (string, string, bool) {
	selected, opts := a.lgAgentMenu(agent, model)
	v, ok := netSNativeSelect(c, p, key, selected, opts)
	if !ok || v == selected {
		return agent, model, false
	}
	if strings.Contains(v, ":") {
		return "alma", v, true
	}
	if v == "alma" || agent == "alma" {
		model = "" // An Alma provider:model means nothing to a CLI agent, and back.
	}
	return v, model, true
}
