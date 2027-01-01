package app

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// cmpHover is a card's open state: a hover card of the composer's bar
// (composer_cards.go), or a click popover (More, the goal card, the slash
// and @ menus) opened and closed by its owner.
type cmpHover struct {
	open   bool
	want   bool // the pointer is on the trigger or the open card
	gen    int
	pres   presence
	h      float32 // the card's measured height, for the side it opens on
	top    bool    // side="top": over the anchor unless there is no room there
	beside bool    // beside the anchor (AnchorEnd→AnchorStart), clamped into the window vertically
	// owner is the composer (its thread key) the card belongs to: split
	// panes build one composer each over these shared cards.
	owner string

	// hover cards (track): when the pointer came or went, when it left
	// the open card (zero once closed, or opened by hand), an Escape
	// that keeps it closed while the pointer stays, the panel where it
	// was last built, the frame it was, and a frame to wait out.
	hover     bool
	at        time.Time
	leftAt    time.Time
	quiet     bool
	rect      ui.Rect
	drawn     uint64
	waitFrame uint64
}

// claim tells whether the composer key holds the card, which goes to the
// composer whose trigger the pointer is on. The others leave its state
// alone: with a side chat open, the main thread's composer said "not
// hovered" every frame after the side chat's said "hovered", and its
// Reasoning card never opened (Discord: Kayphoon).
func (h *cmpHover) claim(key string, hovered bool) bool {
	if hovered && h.owner != key {
		h.owner = key
		h.open, h.want = false, false
		h.gen++
	}
	return h.owner == key
}

type cmpCardKey struct{ h *cmpHover }

// cmpCard shows a HoverCardContent (or PopoverContent) under anchor, or
// over it where there is no room below: rounded-md border shadow-md
// bg-popover, sideOffset off, grown from the anchor (menuPop).
func (a *App) cmpCard(c *ui.Context, p *theme.Palette, anchor ui.Element, h *cmpHover, w, off float32, body func(panel ui.Element)) ui.Element {
	open := h.open
	if open && h.waitFrame != 0 && h.waitFrame == c.Frame() {
		// It took the bar from a card already drawn in this frame: it
		// shows from the next, never over that one.
		c.AnimationFrame()
		return ui.Element{}
	}
	shown := h.pres.shown(open)
	if !shown {
		return ui.Element{}
	}
	h.drawn = c.Frame()
	// Its own whatever else hangs from the anchor: a goal's card opened from
	// the + menu hangs from the menu's button.
	panel := ui.PopoverBase(c.Key(cmpCardKey{h}), anchor, &shown, func(panel ui.Element) {
		switch {
		case h.beside:
			panel.AttachTo(anchor, ui.AnchorEnd, ui.AnchorStart).Margin(0, 0, 0, off)
		case h.top:
			panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, off, 0)
		default:
			panel.Margin(off, 0, 0, 0)
		}
		menuPanel(panel, p, w).Padding(0)
		_, wh := c.Size()
		ab := anchor.Bounds()
		if hh := panel.Bounds().H; hh > 0 {
			h.h = hh
		}
		est := h.h
		if est == 0 {
			est = 300
		}
		if h.beside {
			h.pres.menuPop(panel, open, -slide, 0, 0, 0.5)
		} else {
			above := ab.Y+ab.H+off+est > wh
			if h.top {
				above = ab.Y-off-est >= 0
			}
			if above {
				h.pres.menuPop(panel, open, 0, slide, 0, 1)
			} else {
				h.pres.menuPop(panel, open, 0, -slide, 0, 0)
			}
		}
		body(panel)
	})
	if open {
		h.rect = panel.Bounds()
	}
	if open && !shown {
		switch {
		case h.hover && anchor.Pressed():
			// A press on a hover card's own trigger is no press outside:
			// a click opens a card, it never closes it.
		case h.hover:
			h.open, h.leftAt, h.quiet = false, time.Time{}, h.want // Escape, or a press elsewhere: closed while the pointer stays
			h.gen++
		default:
			h.open, h.want = false, false
			h.gen++
		}
	}
	return panel
}

// cmpAction is PromptInputAction's .composer-action: 26 high, at least
// 26 wide, 4.875 inline padding, rounded-md, muted until hovered, ghost
// hover bg-muted/50, opacity 50% disabled.
// m3: Gap 4.875 — gap-1.5 beats .composer-action's 0.3125rem (ref: icon→label 4.9).
func cmpAction(c *ui.Context, p *theme.Palette, label string, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Height(26).MinWidth(26).PaddingX(4.875).Gap(4.875).Radius(radiusMd).
		Justify(ui.Center).AlignItems(ui.Center).Label(label).Disabled(disabled)
	if b.Hovered() && !disabled {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	return b
}

var cmpEffortLabel = map[string]string{"off": "Off", "low": "Low", "medium": "Medium", "high": "High", "xhigh": "Extra High", "max": "Max", "ultra": "Ultra", "persistent": "Persistent"}
var cmpEffortShort = map[string]string{"off": "Off", "low": "Low", "medium": "Med", "high": "High", "xhigh": "XHigh", "max": "Max", "ultra": "Ultra", "persistent": "Persist"}

type cmpEffortFg struct{}

// cmpReasoning is ReasoningEffortAction: the lightbulb with the level's
// short label (and a filled zap when Fast is on), and its hover card.
func (a *App) cmpReasoning(c *ui.Context, p *theme.Palette, key string, m *api.CmpModel, disabled bool) {
	effort := a.cmpEffort(key, m)
	showFast := a.cmpSupportsFast(m)
	fastOn := showFast && a.cmpFast(key, m)
	ultraOn := fastOn && a.cmpUltra(key, m)
	active := effort != "off"
	fg := p.MutedForeground
	if active || fastOn {
		fg = p.Foreground.Alpha(0.85)
	}
	label := i18n.T("reasoning.button", "Reasoning")
	b := cmpAction(c, p, label, disabled)
	if b.Hovered() && !disabled {
		fg = p.Foreground
	}
	fg = fadeColor(b, cmpEffortFg{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, cmpLightbulb).Size(13, 13).TextColor(fg)
		if active {
			ui.Text(c, cmpEffortShort[effort]).FontSize(11).FontWeight(500).LineHeight(1).TextColor(fg)
		}
		switch {
		case ultraOn: // twice the mark of Fast
			ui.Row(c).Children(func() {
				ui.Icon(c, cmpZapFill).Size(9.75, 9.75).TextColor(fg).Label(i18n.T("reasoning.ultrafast", "Ultrafast"))
				ui.Icon(c, cmpZapFill).Size(9.75, 9.75).TextColor(fg).Margin(0, 0, 0, -1)
			})
		case fastOn:
			ui.Icon(c, cmpZapFill).Size(9.75, 9.75).TextColor(fg).Label(i18n.T("reasoning.fast", "Fast"))
		}
	})
	h := &a.cmp.effortP
	if !h.claim(key, b.Hovered() && !disabled) {
		return
	}
	in := (b.Hovered() && !disabled) || (h.open && a.cmp.effortIn)
	h.track(a, c, b, in, b.Clicked() && !disabled)
	width := float32(208)
	if showFast && cmpSupportsUltra(m) {
		width = 224 // the three speeds on one line
	}
	panel := a.cmpCard(c, p, b, h, width, 10, func(panel ui.Element) {
		panel.Children(func() {
			ui.Column(c).Padding(9.75, 13).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
				ui.Text(c, i18n.T("reasoning.description", "Adjust the reasoning effort for models that support extended thinking.")).
					FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground).Margin(3.25, 0, 0, 0)
			})
			opts := append([]string{"off"}, cmpAllowedEfforts(m)...)
			ui.Scroll(c).Grow(1).Shrink(1).Children(func() {
				ui.Column(c).Padding(6.5, 13).Gap(6.5).Children(func() {
					for _, o := range opts {
						a.cmpEffortRow(c.Key("eff-"+o), p, key, o, o == effort, disabled)
					}
				})
			})
			switch {
			case showFast && cmpSupportsUltra(m):
				a.cmpSpeedRow(c, p, key, m, disabled)
			case showFast:
				ui.Column(c).Padding(6.5, 13).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
					ui.Row(c).Margin(0, -6.5).Padding(4.875, 6.5).Gap(9.75).AlignItems(ui.Start).Children(func() {
						lb := ui.ButtonBase(c).Grow(1).Shrink(1).Label(i18n.T("reasoning.fast", "Fast")).Disabled(disabled).Children(func() {
							ui.Column(c).Children(func() {
								ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
									if fastOn {
										ui.Icon(c, cmpZapFill).Size(13, 13).TextColor(p.Foreground)
									} else {
										ui.Icon(c, cmpZap).Size(13, 13).TextColor(p.MutedForeground)
									}
									ui.Text(c, i18n.T("reasoning.fast", "Fast")).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
								})
								ui.Text(c, i18n.T("reasoning.fastDesc", "About 1.5× faster, uses plan limits faster. Subagents follow it.")).
									FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground)
							})
						})
						toggled := lb.Clicked()
						ui.Box(c).Margin(1.625, 0, 0, 0).Children(func() {
							if cmpSwitch(c, p, "reasoning-fast", fastOn, disabled) {
								toggled = true
							}
						})
						if toggled && !disabled {
							a.cmpSetFast(key, !fastOn)
						}
					})
				})
			}
		})
	})
	a.cmp.effortIn = panel.Hovered()
}

func (a *App) cmpEffortRow(c *ui.Context, p *theme.Palette, key, o string, sel, disabled bool) {
	row := ui.ButtonBase(c).Margin(0, -6.5).Padding(4.875, 6.5).Gap(9.75).Radius(radiusMd).AlignItems(ui.Start).
		Label(cmpEffortLabel[o]).Disabled(disabled)
	if row.Hovered() {
		row.Background(rowHover(p))
	}
	row.Transition(colorFade(hoverDuration)).Children(func() {
		cmpCheckBox(c, p, sel)
		ui.Column(c).Grow(1).Shrink(1).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				if o == "off" {
					ui.Icon(c, cmpBan).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
				} else {
					op := float32(1)
					switch o {
					case "low":
						op = 0.4
					case "medium":
						op = 0.7
					}
					ui.Icon(c, cmpLightbulb).Size(13, 13).TextColor(p.Foreground.Alpha(op)).Shrink(0)
				}
				ui.Text(c, cmpEffortLabel[o]).FontSize(textSm).FontWeight(500).LineHeight(1.25).TextColor(p.Foreground)
			})
			ui.Text(c, i18n.T("reasoning.effortDesc."+o, "")).FontSize(textXs).LineHeight(1.375).TextColor(p.MutedForeground)
		})
	})
	if row.Clicked() && !disabled && !sel {
		a.cmpSetEffort(key, o)
	}
}

// cmpCheckBox is the Radix Checkbox box (size-4, rounded 4px).
func cmpCheckBox(c *ui.Context, p *theme.Palette, on bool) {
	box := ui.Box(c).Size(13, 13).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	if on {
		box.Background(p.Primary).Border(1, p.Primary)
	} else {
		box.Border(1, p.Foreground.Alpha(0.5))
		if p.Dark {
			box.Background(p.Input.Alpha(0.3))
		}
	}
	box.Children(func() {
		if on {
			ui.Icon(c, siCheck).Size(11.375, 11.375).TextColor(p.PrimaryForeground)
		}
	})
}

// cmpSwitch is the switch (switchIn) that can be disabled.
func cmpSwitch(c *ui.Context, p *theme.Palette, label string, on, disabled bool) bool {
	b := ui.ButtonBase(c).Label(label).Shrink(0).Disabled(disabled)
	switchIn(c, p, b, on)
	return b.Clicked() && !disabled
}
