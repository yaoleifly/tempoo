package app

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// GoalLoopComposerAction (src/components/GoalLoopComposerAction.tsx): the
// Target button and its Popover, where a goal ("work until a condition
// holds") or a loop ("repeat on a schedule") is started for the thread.
// On the home composer there is no thread yet, so the intent is parked
// (lib/pendingGoal) and applied when the first message creates one.

type cmpPendingGoal struct {
	kind  string // "goal" | "loop"
	text  string
	model string
}

type cmpGoalFg struct{}

const cmpGoalW = 340 // w-[340px] (px, not rem)

// cmpGoalAction is the card, and its trigger once a goal is parked: the
// Target with the pending text (max-w-[7rem] truncate) in text-primary.
// Before that the action lives in the + menu (composer_more.go), and
// the card hangs from its button.
func (a *App) cmpGoalAction(c *ui.Context, p *theme.Palette, key, model string, disabled bool, more ui.Element) {
	pend := a.cmp.goalPending
	if key != "" {
		pend = nil // the hand-off belongs to the next new chat only
	}
	h := &a.cmp.goalP
	b := more
	if pend != nil {
		title := strings.ReplaceAll(i18n.T("goalLoop.pendingTitle", "Set, applies when the new chat is created: {{text}}"), "{{text}}", pend.text)
		b = ui.ButtonBase(c).Height(iconBtn).MinWidth(29.3).PaddingX(6.5).Gap(3.25).Radius(radiusMd).
			Justify(ui.Center).AlignItems(ui.Center).Label(title).Tooltip(title).Disabled(disabled)
		if (b.Hovered() || h.open) && !disabled {
			b.Background(p.Muted)
		}
		b.Transition(colorFade(hoverDuration))
		fg := fadeColor(b, cmpGoalFg{}, p.Primary, hoverDuration)
		b.Children(func() {
			ui.Icon(c, luTarget).Size(iconSize, iconSize).TextColor(fg).Shrink(0)
			ui.Text(c, pend.text).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MaxLines(1).Ellipsis("…").MaxWidth(91)
		})
	}
	if pend != nil && b.Clicked() && !disabled {
		if a.cmp.goalSkipClick {
			a.cmp.goalSkipClick = false
		} else {
			h.open = !h.open || h.owner != key
			h.owner = key
			h.gen++
		}
	}
	if h.owner != key {
		return // another composer's card (a side chat's, or the main thread's)
	}
	if disabled {
		h.open = false
	}
	wasOpen := h.open
	a.cmpCard(c, p, b, h, cmpGoalW, 4, func(panel ui.Element) {
		panel.Children(func() {
			a.cmpGoalBody(c, p, key, model, pend)
		})
	})
	if wasOpen && !h.open && b.Hovered() && pend != nil {
		a.cmp.goalSkipClick = true
	}
}

// cmpGoalBody is the PopoverContent: p-3 space-y-3.
func (a *App) cmpGoalBody(c *ui.Context, p *theme.Palette, key, model string, pend *cmpPendingGoal) {
	ui.Column(c).Padding(9.75).Gap(9.75).Children(func() {
		if key == "" {
			ui.Text(c, i18n.T("goalLoop.appliesToNextChat", "No chat here yet — what you set is applied automatically when your first message creates one.")).
				FontSize(11).LineHeight(1.375).TextColor(p.MutedForeground)
		}
		if pend != nil {
			ui.Row(c).Gap(4.875).Padding(4.875, 6.5).Radius(radiusMd).Background(p.Primary.Alpha(0.1)).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, luTarget).Size(11, 11).TextColor(p.Primary).Shrink(0)
				k, d := "goalLoop.pendingGoal", "Goal pending: {{text}}"
				if pend.kind == "loop" {
					k, d = "goalLoop.pendingLoop", "Loop pending: {{text}}"
				}
				ui.Text(c, strings.ReplaceAll(i18n.T(k, d), "{{text}}", pend.text)).FontSize(11).LineHeight(lhXs).
					TextColor(p.Primary).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				x := ui.ButtonBase(c).Label(i18n.T("common.cancel", "Cancel")).Shrink(0)
				if x.Hovered() {
					x.Opacity(0.7)
				}
				x.Children(func() { ui.Icon(c, luX).Size(11, 11).TextColor(p.Primary) })
				if x.Clicked() {
					a.cmp.goalPending = nil
				}
			})
		}
		a.cmpGoalField(c, p, i18n.T("goalLoop.untilCondition", "Work until a condition holds"), &a.cmp.goalCond,
			i18n.T("goalLoop.conditionPlaceholder", "npm test exits 0 and lint is clean"),
			i18n.T("goalLoop.conditionHint", "Checked after every turn by a separate model. Name evidence it can see in the conversation."), pend == nil,
			func() { a.cmpGoalSubmit(key, model, "goal") })
		ui.Box(c).Height(1).Background(p.Border).Shrink(0)
		a.cmpGoalField(c, p, i18n.T("goalLoop.repeatSchedule", "Repeat on a schedule"), &a.cmp.goalLoop,
			i18n.T("goalLoop.schedulePlaceholder", "5m check whether the deploy finished"),
			i18n.T("goalLoop.scheduleHint", "Lead with an interval — 5m, 2h, 1d. Stops after 7 days."), false,
			func() { a.cmpGoalSubmit(key, model, "loop") })
		ui.Row(c).Justify(ui.End).Gap(6.5).Children(func() {
			if cmpGoalButton(c, p, i18n.T("common.cancel", "Cancel"), false, false).Clicked() {
				a.cmp.goalP.open = false
				a.cmp.goalP.gen++
			}
			cond, loop := strings.TrimSpace(a.cmp.goalCond), strings.TrimSpace(a.cmp.goalLoop)
			dis := a.cmp.goalBusy || (cond == "" && loop == "")
			if cmpGoalButton(c, p, i18n.T("goalLoop.start", "Start"), true, dis).Clicked() && !dis {
				if cond != "" {
					a.cmpGoalSubmit(key, model, "goal")
				} else {
					a.cmpGoalSubmit(key, model, "loop")
				}
			}
		})
	})
}

// cmpGoalField is a space-y-1.5 group: text-xs font-medium label, the h-8
// text-xs Input (Enter submits; the UI density makes it 29.25 high and
// text-sm) and the text-[11px] hint.
func (a *App) cmpGoalField(c *ui.Context, p *theme.Palette, label string, v *string, ph, hint string, focus bool, submit func()) {
	ui.Column(c).Gap(4.875).Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground)
		in := ui.TextInputBase(c, v).Placeholder(ph).PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).
			FontSize(textSm).LineHeight(lhSm).Height(29.25).Padding(0, 9.75).Radius(radiusMd).Border(1, p.Input).MinWidth(0).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					submit()
					return true
				}
				return false
			})
		if focus {
			// Radix Popover focuses the first tabbable element on open
			in.AutoFocus()
		}
		if p.Dark {
			in.Background(p.Input.Alpha(0.3))
		}
		if in.Focused() {
			in.BorderColor(p.Ring).InsetShadow(0, 0, 0, 3, p.Ring.Alpha(0.5))
		}
		in.Transition(colorFade(hoverDuration))
		ui.Text(c, hint).FontSize(11).LineHeight(1.375).TextColor(p.MutedForeground)
	})
}

// cmpGoalButton is the goal form's small button (mgBtn): primary or ghost.
func cmpGoalButton(c *ui.Context, p *theme.Palette, label string, primary, disabled bool) ui.Element {
	v := btnGhost
	if primary {
		v = btnPrimary
	}
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Label: label, Disabled: disabled}).Shrink(0)
}

// cmpGoalSubmit is submitGoal / submitLoop.
func (a *App) cmpGoalSubmit(key, model, kind string) {
	v := &a.cmp.goalCond
	if kind == "loop" {
		v = &a.cmp.goalLoop
	}
	text := strings.TrimSpace(*v)
	if text == "" || a.cmp.goalBusy {
		return
	}
	if key == "" {
		a.cmp.goalPending = &cmpPendingGoal{kind: kind, text: text, model: model}
		*v = ""
		a.cmp.goalP.open = false
		a.cmp.goalP.gen++
		return
	}
	c := a.client
	if c == nil {
		return
	}
	a.cmp.goalBusy = true
	go func() {
		err := cmpApplyGoal(a, c, key, kind, text, model)
		a.update(func() {
			a.cmp.goalBusy = false
			if err != nil {
				a.showError(err.Error())
				return
			}
			*v = ""
			a.cmp.goalP.open = false
			a.cmp.goalP.gen++
		})
	}()
}

// cmpApplyGoal runs off the UI thread.
func cmpApplyGoal(a *App, c *api.Client, threadID, kind, text, model string) error {
	if kind == "loop" {
		return c.CmpSetLoop(a.ctx, threadID, text, model)
	}
	return c.CmpSetGoal(a.ctx, threadID, text, model)
}
