package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A room's header is one quiet row under the title, as wide as the stream and
// the composer below it: who is in the room on the left, what can be done
// with it on the right. It was a bordered card across the whole pane, each
// member a capsule with the model it runs on beside its name, so a room of
// eight said "Alma · DeepSeek V4.1 Fl…" eight times over two or three rows.
// What a member runs on is in its tip and in the members popover, and a
// reply still says what it was written with (botAuthorBadge).

const (
	roomBarH     = 36
	roomBarFace  = 20
	roomBarCell  = 26 // a face with the room around it that lights under the pointer
	roomBarInset = (roomBarCell - roomBarFace) / 2
	roomBarChipR = 7 // after a name, before the chip ends
	roomBarGap   = 2
	roomBarNames = 4 // more members than this are faces alone: the title names the first ones
	roomBarSplit = 16
	roomBarIcon  = (tbToolW - tbToolIcon) / 2 // a tool's icon stands in from its edge by this
)

// roomBarFit is how a room's members go in the row: with their names, or as
// faces, the last of which says how many more there are.
type roomBarFit struct {
	names bool
	faces int
	w     float32 // as laid out, the first face's inset left out
}

// roomBarFitIn fits members, whose names are nameW wide, into room.
func roomBarFitIn(nameW []float32, room float32) roomBarFit {
	n := len(nameW)
	if n == 0 {
		return roomBarFit{}
	}
	if n <= roomBarNames {
		w := float32(roomBarGap*(n-1) - roomBarInset)
		for _, nw := range nameW {
			w += roomBarInset + roomBarFace + 6 + nw + roomBarChipR
		}
		if w <= room {
			return roomBarFit{names: true, faces: n, w: w}
		}
	}
	cells := func(k int) float32 { return float32(k*roomBarCell+(k-1)*roomBarGap) - roomBarInset }
	if w := cells(n); w <= room {
		return roomBarFit{faces: n, w: w}
	}
	k := int(math.Floor(float64((room + roomBarInset + roomBarGap) / (roomBarCell + roomBarGap))))
	k = min(max(k, 1), n)
	return roomBarFit{faces: k - 1, w: cells(k)}
}

// botRoomBanner is the room's header over the message list, with its goal
// board under it while that is open.
func (a *App) botRoomBanner(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts == nil {
		return
	}
	room := a.botRoomFor(ts.id)
	if room == nil {
		return
	}
	a.botsEnsureMaps()

	outer := ui.Column(c.Key("room-banner-" + room.ThreadID)).FillWidth().Shrink(0)
	split := cvSplitTreeOf(a.cvs.trees, a.current) != nil || a.cvTeamPaneBuilding()
	w := a.paneComposerW(outer, split)
	if w <= 0 {
		w = a.bots.imW[room.ThreadID]
	}
	el, er := ccwExtra(w, a.ccwMaxW(), botIMPadX, botIMPadX)
	colW := max(w-2*botIMPadX-el-er, 0)
	outer.Padding(0, botIMPadX+er, 0, botIMPadX+el).Children(func() {
		ui.Column(c.Key("room-bar")).FillWidth().BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
			a.botRoomBar(c, p, room, colW)
			if g := room.Goal; g != nil && !a.bots.goalCollapsed[room.ThreadID] {
				a.botRoomGoalBoard(c, p, room, g)
			}
		})
	})
	a.botRoomCreateDialog(c, p, room)
}

// botRoomPausedText is why the room stands still, "" while it does not.
func botRoomPausedText(room *api.BotRoom) string {
	if !room.Paused || room.PauseReason == nil {
		return ""
	}
	switch reason := strings.TrimSpace(*room.PauseReason); reason {
	case "":
		return ""
	case "Paused by user":
		return i18n.T("bots.room.pausedByUser", "Paused by user")
	default:
		return i18n.T("bots.room.pausedReason", "Paused: {{reason}}", "reason", reason)
	}
}

// botRoomBar is the row itself, colW wide, and under it why the room is
// paused when the row has no room for that.
func (a *App) botRoomBar(c *ui.Context, p *theme.Palette, room *api.BotRoom, colW float32) {
	T := i18n.T
	textW := func(s string, weight int) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: s, Size: textXs, Weight: weight})
		return float32(math.Ceil(float64(w)))
	}

	// The controls are measured first: the members get what they leave.
	budget := ""
	if room.BudgetUsd != nil {
		budget = fmt.Sprintf("%s / %s", d6Money(room.SpentUsd), d6Money(*room.BudgetUsd))
	}
	count := strconv.Itoa(len(room.Members))
	resume := T("bots.room.resume", "Resume")
	right := 2*float32(roomBarIcon) + tbToolIcon + 5 + textW(count, 500) + tbToolGap
	if room.Paused {
		right += roomPillW(textW(resume, 500)) + 4
	} else {
		right += tbToolW - roomBarIcon
	}
	if room.Goal != nil {
		right += tbToolW + tbToolGap
	}
	if budget != "" {
		right += textW(budget, 400) + 8
	}

	nameW := make([]float32, len(room.Members))
	for i := range room.Members {
		nameW[i] = textW(room.Members[i].Name+botRoomRoleSuffix(room.Mode, room.Members[i].Role), 400)
	}
	fit := roomBarFitIn(nameW, colW-right-roomBarSplit)
	why := botRoomPausedText(room)
	inline := why != "" && textW(why, 400) <= colW-right-fit.w-2*roomBarSplit

	open := a.bots.roomMemberAddOpen == room.ThreadID
	toggle := func() {
		if open {
			a.bots.roomMemberAddOpen = ""
		} else {
			a.bots.roomMemberAddOpen, a.bots.roomMembersFor = room.ThreadID, room.ThreadID
		}
	}
	overMore := false
	ui.Row(c.Key("room-row")).FillWidth().Height(roomBarH).AlignItems(ui.Center).Children(func() {
		ui.Row(c.Key("room-members")).Margin(0, 0, 0, -roomBarInset).Gap(roomBarGap).AlignItems(ui.Center).Shrink(0).Children(func() {
			thinking := map[string]bool{} // all of them light up: they think at once
			for _, id := range a.botRoomThinking(room) {
				thinking[id] = true
			}
			for i := range room.Members {
				if i < fit.faces {
					a.botRoomMemberChip(c, p, room, &room.Members[i], thinking[room.Members[i].BotID], fit.names)
				}
			}
			if more := room.Members[fit.faces:]; len(more) > 0 {
				b := a.botRoomMoreChip(c, p, room, more, thinking)
				overMore = b.Hovered()
				if b.Clicked() {
					toggle()
				}
			}
		})
		ui.Box(c).Grow(1).MinWidth(roomBarSplit)
		if inline {
			ui.Text(c.Key("room-why"), why).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				Shrink(0).Margin(0, 10, 0, 0)
		}
		if budget != "" {
			ui.Text(c.Key("room-budget"), budget).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").
				TextColor(p.MutedForeground).Unselectable().Shrink(0).Margin(0, 8, 0, 0)
		}
		if room.Goal != nil {
			hidden := a.bots.goalCollapsed[room.ThreadID]
			label := T("bots.room.hideGoal", "Hide Goal")
			if hidden {
				label = T("bots.room.showGoal", "Show Goal")
			}
			b := a.artRailIconIn(c.Key("rm-goal-tog"), p, luTarget, tbToolIcon, p.MutedForeground, label, true, nil).Margin(0, tbToolGap, 0, 0)
			if b.Clicked() {
				a.bots.goalCollapsed[room.ThreadID] = !hidden
			}
		}
		mb := a.botRoomMembersButton(c, p, count, open)
		if mb.Clicked() {
			toggle()
		}
		a.botRoomMembersPopover(c, p, room, mb, func() bool { return overMore })
		tid := room.ThreadID
		if room.Paused {
			if a.botRoomResumePill(c, p, resume).Clicked() {
				a.botRoomCall(tid, func(cl *api.Client) (*api.BotRoom, error) { return cl.ResumeRoom(a.ctx, tid) })
			}
		} else if a.artRailIconIn(c.Key("rm-pause"), p, apIPause, tbToolIcon, p.MutedForeground, T("bots.room.pause", "Pause"), true, nil).
			Margin(0, -roomBarIcon, 0, tbToolGap).Clicked() {
			a.botRoomCall(tid, func(cl *api.Client) (*api.BotRoom, error) { return cl.PauseRoom(a.ctx, tid, "Paused by user") })
		}
	})
	if why != "" && !inline {
		ui.Text(c.Key("room-why"), why).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			MaxLines(2).Ellipsis("…").Margin(0, 0, 8, 0)
	}
}

// botRoomCall has the server change the room and shows the room it answers
// with, not waiting for the list to be read again.
func (a *App) botRoomCall(threadID string, call func(*api.Client) (*api.BotRoom, error)) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		room, err := call(client)
		a.update(func() {
			if err != nil {
				a.showError(d6ErrText(err))
			}
			a.botRoomPut(threadID, room)
			a.botsChanged()
		})
	}()
}

// botRoomPut shows room as the server answered it.
func (a *App) botRoomPut(threadID string, room *api.BotRoom) {
	if room == nil || room.ThreadID != threadID {
		return
	}
	for i := range a.bots.rooms {
		if a.bots.rooms[i].ThreadID == threadID {
			a.bots.rooms[i] = *room
		}
	}
}

// botRoomMemberChip is one member: its face, with its name while the row has
// room for all of them. The faces stand in for the names here, so they keep
// their looks: one that thinks has the pulsing dot on it and its name in full
// ink, and those that won't answer (the room is paused, the bot is off) are
// dim. A click opens the bot in Settings.
func (a *App) botRoomMemberChip(c *ui.Context, p *theme.Palette, room *api.BotRoom, m *api.BotRoomMember, thinks, named bool) {
	label := m.Name + botRoomRoleSuffix(room.Mode, m.Role)
	chip := ui.ButtonBase(c.Key("rm-mem-" + m.BotID)).Height(roomBarCell).Radius(radiusMd).AlignItems(ui.Center).Shrink(0).Label(label)
	if named {
		chip.Padding(0, roomBarChipR, 0, roomBarInset).Gap(6)
	} else {
		chip.Width(roomBarCell).Justify(ui.Center)
	}
	fg := p.MutedForeground
	if thinks {
		fg = p.Foreground
	}
	if chip.Hovered() {
		fg = p.Foreground
		chip.Background(rowHover(p))
	}
	chip.Transition(colorFade(hoverDuration))
	fg = fadeColor(chip, fgKey{}, fg, hoverDuration)
	mgPress(chip, .97, chip.Pressed())
	if chip.Clicked() {
		a.botsOpenEditor(m.BotID) // its model and the rest
	}
	tipName := ""
	if !named {
		tipName = label
	}
	a.botRoomMemberTip(c, p, chip, room, m, tipName)
	chip.Children(func() {
		// The turn's clock and spinner live in the capsule above the composer
		// (botTypingBanner), one per turn.
		ui.Box(c.Key("mem-av-"+m.BotID)).Size(roomBarFace, roomBarFace).Shrink(0).Children(func() {
			face := ui.Box(c.Key("face")).Size(roomBarFace, roomBarFace)
			if !thinks && (room.Paused || !m.Enabled) {
				face.Opacity(.5)
			}
			face.Children(func() {
				botAvatarLive(c.Key("av"), p, m.Avatar, m.Color, m.Slug, roomBarFace, botMoodIdle, "chip-"+room.ThreadID, false)
			})
			if thinks {
				botSpeakingDot(c, room.ThreadID, m.BotID, botReadableAccent(botAccentColor(m.Color, ui.Hex(botAvatarDefaultColor)), p), p.Background)
			}
		})
		if named {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MaxLines(1).Unselectable()
		}
	})
}

// botRoomMoreChip stands for the members the row has no room for; its dot
// says that one of them thinks.
func (a *App) botRoomMoreChip(c *ui.Context, p *theme.Palette, room *api.BotRoom, more []api.BotRoomMember, thinking map[string]bool) ui.Element {
	names := make([]string, len(more))
	var busy *api.BotRoomMember
	for i := range more {
		names[i] = more[i].Name
		if busy == nil && thinking[more[i].BotID] {
			busy = &more[i]
		}
	}
	label := strings.Join(names, ", ")
	b := ui.ButtonBase(c.Key("rm-more")).Size(roomBarCell, roomBarCell).Radius(radiusMd).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(label)
	fg := p.MutedForeground
	if b.Hovered() || busy != nil {
		fg = p.Foreground
	}
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	mgPress(b, .97, b.Pressed())
	tbTip(c.Key("tip"), p, b, label, "")
	return b.Children(func() {
		// As big as a face, so that its dot is where theirs are.
		ui.Box(c).Size(roomBarFace, roomBarFace).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			ui.Text(c, "+"+strconv.Itoa(len(more))).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").
				TextColor(fg).Unselectable().Shrink(0)
			if busy != nil {
				botSpeakingDot(c, room.ThreadID, busy.BotID, botReadableAccent(botAccentColor(busy.Color, ui.Hex(botAvatarDefaultColor)), p), p.Background)
			}
		})
	})
}

// botRoomMembersButton opens the members popover: how many there are.
func (a *App) botRoomMembersButton(c *ui.Context, p *theme.Palette, count string, open bool) ui.Element {
	label := i18n.T("bots.room.members", "Members")
	b := ui.ButtonBase(c.Key("rm-members")).Height(tbToolW).Padding(0, roomBarIcon).Gap(5).Radius(radiusMd).
		AlignItems(ui.Center).Shrink(0).Label(label).Expanded(open)
	fg := p.MutedForeground
	if b.Hovered() || open {
		fg = p.Foreground
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	mgPress(b, .97, b.Pressed())
	if !open {
		tbTip(c.Key("tip"), p, b, label, "")
	}
	return b.Children(func() {
		ui.Icon(c, luUsers).Size(tbToolIcon, tbToolIcon).TextColor(fg)
		ui.Text(c, count).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(fg).Unselectable()
	})
}

// roomPillW is the Resume pill's width around a label textW wide.
func roomPillW(textW float32) float32 { return 7 + 12 + 5 + textW + 9 }

// botRoomResumePill is the one filled control of the row: a paused room
// waits for it.
func (a *App) botRoomResumePill(c *ui.Context, p *theme.Palette, label string) ui.Element {
	b := ui.ButtonBase(c.Key("rm-resume")).Height(tbToolW).Padding(0, 9, 0, 7).Gap(5).Margin(0, 0, 0, 4+tbToolGap).
		Radius(radiusMd).AlignItems(ui.Center).Shrink(0).Label(label)
	fill := d6Amber(p).Alpha(.16)
	if b.Hovered() {
		fill = d6Amber(p).Alpha(.26)
	}
	b.Background(fill).Transition(colorFade(hoverDuration))
	mgPress(b, .97, b.Pressed())
	return b.Children(func() {
		ui.Icon(c, apIPlay).Size(12, 12).TextColor(d6Amber(p))
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).Unselectable()
	})
}

// botRoomMembersPopover lists who is in the room and which bots could join
// it, each with the harness and model its next turn there runs on. inside
// says that a press outside the panel is on the row's other way to it, whose
// click closes it.
func (a *App) botRoomMembersPopover(c *ui.Context, p *theme.Palette, room *api.BotRoom, anchor ui.Element, inside func() bool) {
	open := a.bots.roomMemberAddOpen == room.ThreadID
	if open {
		a.bots.roomMembersFor = room.ThreadID
	}
	if a.bots.roomMembersFor != room.ThreadID {
		return // another room's, in the split next to this one
	}
	pres := &a.bots.roomMembersPres
	shown := pres.shown(open)
	if !shown {
		return
	}
	T, tid := i18n.T, room.ThreadID
	inRoom := map[string]bool{}
	for i := range room.Members {
		inRoom[room.Members[i].BotID] = true
	}
	var others []*api.BotProfile
	for i := range a.bots.bots {
		if b := &a.bots.bots[i]; b.Enabled && !inRoom[b.ID] {
			others = append(others, b)
		}
	}
	head := func(s string, top float32) {
		ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Unselectable().
			Margin(top, 8, 4, 8)
	}
	ui.PopoverBase(c.Key("rm-members-pop"), anchor, &shown, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(5, 0, 0, 0)
		pres.menuPop(panel, open, 0, -4, 1, 0)
		popShadow(panel.Width(344).Radius(radiusXl).Background(p.Popover).Border(1, p.Border).Clip(), p)
		panel.Role(ui.RoleDialog).Label(T("bots.room.members", "Members"))
		panel.Children(func() {
			ui.Scroll(c.Key("rm-list")).FillWidth().MaxHeight(348).Children(func() {
				ui.Column(c).FillWidth().Padding(9, 5, 5, 5).Gap(1).Children(func() {
					head(T("bots.room.members", "Members"), 0)
					for i := range room.Members {
						m := &room.Members[i]
						label := m.Name + botRoomRoleSuffix(room.Mode, m.Role)
						row, rm := a.botRoomMemberRow(c.Key("rm-row-"+m.BotID), p, m.Avatar, m.Color, m.Slug, label, a.botRoomRuns(room, m),
							luX, T("bots.room.removeMember", "Remove {{name}}", "name", m.Name), len(room.Members) > 1)
						switch {
						case rm:
							id := m.BotID
							a.botRoomCall(tid, func(cl *api.Client) (*api.BotRoom, error) { return cl.RemoveRoomMember(a.ctx, tid, id) })
						case row:
							a.bots.roomMemberAddOpen = ""
							a.botsOpenEditor(m.BotID)
						}
					}
					if len(others) > 0 {
						head(T("bots.room.addToRoom", "Add to room"), 9)
					}
					for _, b := range others {
						key, _ := a.botRoomModelKey(room, b.ID)
						row, add := a.botRoomMemberRow(c.Key("rm-add-"+b.ID), p, b.Avatar, b.Color, b.Slug, b.Name, a.botRuns(b.Name, key),
							sbIPlus, "", true)
						if row || add {
							id := b.ID
							a.botRoomCall(tid, func(cl *api.Client) (*api.BotRoom, error) { return cl.AddRoomMember(a.ctx, tid, id, "member") })
						}
					}
				})
			})
			ui.Column(c).FillWidth().Padding(5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
				label := T("settings.bots.createBot", "Create bot") + "…"
				b := ui.ButtonBase(c.Key("rm-create")).FillWidth().Height(32).Padding(0, 8).Gap(10).Radius(radiusMd).
					AlignItems(ui.Center).Justify(ui.Start).Label(label)
				if b.Hovered() {
					b.Background(menuHover(p))
				}
				b.Children(func() {
					ui.Box(c).Width(24).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, sbIPlus).Size(tbToolIcon, tbToolIcon).TextColor(p.MutedForeground)
					})
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Unselectable()
				})
				if b.Clicked() {
					a.bots.roomMemberAddOpen = ""
					a.botRoomCreateOpen(tid)
				}
			})
		})
		if open && (panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() && !inside()) {
			a.bots.roomMemberAddOpen = ""
		}
	})
}

// botRoomMemberRow is a bot in the members popover: its face, its name over
// what it runs on, and the button at its end (act: remove). With no tip that
// button is the row's own (add). It reports a click on either.
func (a *App) botRoomMemberRow(c *ui.Context, p *theme.Palette, avatar *string, color, slug, name, runs string, icon *ui.SVG, tip string, act bool) (row, button bool) {
	r := ui.Row(c).FillWidth().Height(42).Radius(radiusMd).AlignItems(ui.Center)
	over := r.Hovered()
	if over {
		r.Background(menuHover(p))
	}
	fg := p.MutedForeground.Alpha(.7)
	if over {
		fg = p.MutedForeground
	}
	r.Children(func() {
		b := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).FillHeight().Padding(0, 4, 0, 8).Gap(10).AlignItems(ui.Center).Label(name)
		b.Children(func() {
			botAvatar(c.Key("av"), p, avatar, color, slug, 24, false)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, name).FontSize(textSm).LineHeight(1.3).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Unselectable()
				if runs != "" {
					ui.Text(c, runs).FontSize(textXs).LineHeight(1.35).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Unselectable()
				}
			})
			if act && tip == "" {
				ui.Box(c).Size(tbToolW, tbToolW).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Margin(0, 2, 0, 0).Children(func() {
					ui.Icon(c, icon).Size(tbToolIcon, tbToolIcon).TextColor(fg)
				})
			}
		})
		row = b.Clicked()
		if act && tip != "" {
			button = a.artRailIconIn(c.Key("act"), p, icon, 13, fg, tip, true, nil).Margin(0, 6, 0, 0).Clicked()
		}
	})
	return row, button
}

// botGoalTaskIcon is a task's state as the board draws it.
func botGoalTaskIcon(p *theme.Palette, status string) (*ui.SVG, ui.Color) {
	switch status {
	case "running":
		return luLoaderCircle, p.Foreground
	case "waiting_approval":
		return luCirclePause, d6Amber(p)
	case "review":
		return luEye, d6Amber(p)
	case "done":
		return luCheck, p.MutedForeground
	case "failed", "blocked":
		return luCircleAlert, p.Destructive
	}
	return luCircleTodo, p.MutedForeground.Alpha(.7)
}

var (
	luCircleTodo  = lucide(`<circle cx="12" cy="12" r="9"/>`)
	luCirclePause = lucide(`<circle cx="12" cy="12" r="10"/><line x1="10" x2="10" y1="15" y2="9"/><line x1="14" x2="14" y1="15" y2="9"/>`)
)

// botRoomGoalBoard is the room's goal and its tasks, under the row.
func (a *App) botRoomGoalBoard(c *ui.Context, p *theme.Palette, room *api.BotRoom, g *api.BotGoal) {
	T, tid := i18n.T, room.ThreadID
	set := func(call func(*api.Client) error) {
		a.botRoomCall(tid, func(cl *api.Client) (*api.BotRoom, error) { return nil, call(cl) })
	}
	ui.Column(c.Key("rm-goal-"+g.ID)).FillWidth().Padding(8, 0, 9, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
		ui.Row(c).FillWidth().MinHeight(tbToolW).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, T("bots.goal.title", "Goal: {{title}}", "title", g.Title)).FontSize(textSm).FontWeight(500).LineHeight(lhSm).
				TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			ui.Text(c, botGoalStatusLabel(g.Status)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Unselectable().Shrink(0)
			ui.Box(c).Grow(1)
			switch g.Status {
			case "planning", "awaiting_plan_ok":
				if d6SmButton(c.Key("goal-start-"+g.ID), p, btnPrimary, T("bots.goal.start", "Start Goal"), false).Clicked() {
					set(func(cl *api.Client) error { return cl.StartRoomGoal(a.ctx, tid) })
				}
			case "executing", "review":
				if a.botRoomTextButton(c.Key("goal-done-"+g.ID), p, luCheck, T("bots.goal.markDone", "Mark Done")).Clicked() {
					set(func(cl *api.Client) error { return cl.SetRoomGoalStatus(a.ctx, tid, "done") })
				}
			}
		})
		if obj := strings.TrimSpace(g.Objective); obj != "" {
			ui.Text(c, obj).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
		}
		if len(g.Tasks) == 0 {
			return
		}
		runs := false
		for i := range g.Tasks {
			runs = runs || g.Tasks[i].RunThreadID != nil && *g.Tasks[i].RunThreadID != ""
		}
		ui.Scroll(c.Key("tasks")).FillWidth().MaxHeight(182).Margin(5, 0, 0, 0).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for i := range g.Tasks {
					a.botRoomGoalTask(c, p, &g.Tasks[i], runs)
				}
			})
		})
	})
}

// botRoomGoalTask is one task's line. runs: some task of the board has a run
// to open, so each line keeps the place of that button and the states align.
func (a *App) botRoomGoalTask(c *ui.Context, p *theme.Palette, t *api.BotGoalTask, runs bool) {
	icon, col := botGoalTaskIcon(p, t.Status)
	owner := t.OwnerBotID
	if b := a.botByID(t.OwnerBotID); b != nil {
		owner = "@" + b.Slug
	}
	title := p.Foreground
	if t.Status == "done" {
		title = p.MutedForeground
	}
	small := func(s string, fg ui.Color) ui.Element {
		return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Shrink(0)
	}
	ui.Row(c.Key("gt-" + t.ID)).FillWidth().Height(26).AlignItems(ui.Center).Gap(8).Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(col)
		ui.Text(c, t.Title).FontSize(textXs).LineHeight(lhXs).TextColor(title).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		small(owner, p.MutedForeground)
		if len(t.DependsOn) > 0 {
			small("← "+strings.Join(t.DependsOn, ", "), p.MutedForeground.Alpha(.7))
		}
		ui.Box(c).Grow(1)
		small(botTaskStatusLabel(t.Status), col).Unselectable()
		if !runs {
			return
		}
		if t.RunThreadID == nil || *t.RunThreadID == "" {
			ui.Box(c).Width(tbToolW - roomBarIcon).Shrink(0)
			return
		}
		run := *t.RunThreadID
		if a.artRailIconIn(c.Key("gt-open"), p, srcIcArrowUpRight, 13, p.MutedForeground, i18n.T("bots.goal.run", "Run"), true, nil).
			Margin(0, -roomBarIcon, 0, 0).Clicked() {
			a.navigate(run)
		}
	})
}

// botRoomTextButton is an action of the header said in words, as light as
// the icons beside it.
func (a *App) botRoomTextButton(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Height(tbToolW).Padding(0, 7).Margin(0, -7, 0, 0).Gap(5).Radius(radiusMd).AlignItems(ui.Center).Shrink(0).Label(label)
	fg := p.MutedForeground
	if b.Hovered() {
		fg = p.Foreground
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	mgPress(b, .97, b.Pressed())
	return b.Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(fg)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).Unselectable()
	})
}
