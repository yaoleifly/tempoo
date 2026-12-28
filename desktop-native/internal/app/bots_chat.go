package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botAuthorBadge renders the bot identity header above an assistant message
// whenever metadata.botAuthor is set (Bot Rooms, custom Bot DMs, Team).
func (a *App) botAuthorBadge(c *ui.Context, p *theme.Palette, m *api.Message, streaming, last bool) {
	if m.Role() != "assistant" {
		return
	}
	var ba api.BotAuthorMeta
	if !m.Metadata.Get("botAuthor", &ba) || ba.Name == "" {
		return
	}
	colorHex := ""
	if ba.Color != nil {
		colorHex = *ba.Color
	}
	seed := ba.Slug
	if seed == "" {
		seed = ba.Name
	}
	a.botPicNeed(ba.Avatar)
	ui.Row(c.Key("bot-author-"+m.ID)).Padding(0, 13, 0, 13).Margin(0, 0, 3.25, 0).Gap(6).AlignItems(ui.Center).Children(func() {
		botAvatarLive(c.Key("av"), p, ba.Avatar, colorHex, seed, 18, a.botMessageMood(m, streaming, last), "msg-"+m.ID, false)
		ui.Text(c, ba.Name).FontSize(textXs).FontWeight(600).LineHeight(lhXs).TextColor(p.Foreground).Unselectable()
		// What wrote it, once the server says; the handle before that.
		by := botRanLabel(ba.Name, ba.Harness, ba.ModelName)
		if by == "" && ba.Slug != "" {
			by = "@" + ba.Slug
		}
		if by != "" {
			ui.Text(c, by).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0).Unselectable()
		}
	})
}

// botTypingBanner is the speaking capsule above the composer, in a bot room
// and in a bot DM alike: the speaker's avatar, who is thinking, the turn's
// elapsed time and the working spinner, in one pill. It is the turn's only
// timer — a room's member chips carry a pulse and nothing else.
//
// A room's members think at once, so its capsule names all of them, the way
// a group chat says who is typing: "A is thinking", "A and B are thinking",
// "A and 3 more are thinking", with up to three avatars stacked.
func (a *App) botTypingBanner(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts == nil {
		return
	}
	// A room is at work while a member thinks: the members think in threads
	// of their own, and a server from before postmortem 539 leaves the room
	// out of generating_snapshot.
	room := a.botRoomFor(ts.id)
	if room == nil && !a.generating[ts.id] {
		return
	}
	var who []api.BotAuthorMeta
	if room != nil {
		for _, id := range a.botRoomThinking(room) {
			if ba, ok := a.botCapsuleAuthor(room, id); ok {
				who = append(who, ba)
			}
		}
	} else if ba := a.bots.speaking[ts.id]; ba != nil && ba.Name != "" {
		who = []api.BotAuthorMeta{*ba}
	}
	if len(who) == 0 {
		return
	}
	// AlignSelf(Start): the pill hugs its words instead of spanning the
	// composer column, the way the phone's capsule does.
	fill := p.Muted.Alpha(.45)
	row := ui.Row(c.Key("bot-typing-"+ts.id)).AlignSelf(ui.Start).Margin(0, 0, 6.5, 0).Padding(4, 9.75).Gap(6.5).AlignItems(ui.Center).
		Radius(radiusMd).Background(fill).Border(1, p.Border.Alpha(.5))
	row.Children(func() {
		botCapsuleAvatars(c, p, who, fill.Over(p.Background))
		label := botThinkingLine(who)
		if step := a.botTypingStep(ts); step != "" && len(who) == 1 {
			label = who[0].Name + " · " + step
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			MaxLines(1).Ellipsis("…").MaxWidth(420).Shrink(1).MinWidth(0).Unselectable()
		botSpeakingClock(c, p, ts.id)
		p3ClockSpinner(c)
	})
}

// botThinkingLine is who is thinking, as a group chat says who is typing.
func botThinkingLine(who []api.BotAuthorMeta) string {
	switch len(who) {
	case 0:
		return ""
	case 1:
		return i18n.T("bots.thinking", "{{name}} is thinking", "name", who[0].Name)
	case 2:
		return i18n.T("bots.thinkingTwo", "{{a}} and {{b}} are thinking", "a", who[0].Name, "b", who[1].Name)
	}
	return i18n.T("bots.thinkingMore", "{{a}} and {{n}} more are thinking", "a", who[0].Name, "n", len(who)-1)
}

// botCapsuleAvatars is the capsule's faces: the first three thinkers, each
// overlapping the one before by a third, ringed in the capsule's fill so the
// edges stay apart.
func botCapsuleAvatars(c *ui.Context, p *theme.Palette, who []api.BotAuthorMeta, ring ui.Color) {
	const size, step, rim = 18, 12, 1.5
	n := min(len(who), 3)
	if n == 1 {
		botCapsuleFace(c.Key("av"), p, who[0], size)
		return
	}
	w := float32(size + step*(n-1))
	ui.Box(c.Key("avs")).Size(w, size).Shrink(0).Children(func() {
		for i := n - 1; i >= 0; i-- {
			ui.Box(c.Key(fmt.Sprintf("av-%d", i))).Absolute().Left(float32(step*i)-rim).Top(-rim).
				Size(size+2*rim, size+2*rim).Radius(999).Background(ring).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				botCapsuleFace(c.Key(peerBotID(who[i])), p, who[i], size)
			})
		}
	})
}

func botCapsuleFace(c *ui.Context, p *theme.Palette, ba api.BotAuthorMeta, size float32) {
	colorHex := ""
	if ba.Color != nil {
		colorHex = *ba.Color
	}
	seed := ba.Slug
	if seed == "" {
		seed = ba.Name
	}
	botAvatar(c, p, ba.Avatar, colorHex, seed, size, true)
}

// botRoomThinking is who in a room is thinking now, longest first: what the
// newest room_state_changed said, else the room as last read, else the one
// speaker a server from before concurrent rooms names.
func (a *App) botRoomThinking(room *api.BotRoom) []string {
	if room == nil {
		return nil
	}
	if ids, ok := a.bots.thinking[room.ThreadID]; ok {
		return ids
	}
	if room.Runtime.ThinkingBotIDs != nil {
		return room.Runtime.ThinkingBotIDs
	}
	if ba := a.bots.speaking[room.ThreadID]; ba != nil && ba.BotID != "" {
		return []string{ba.BotID}
	}
	if room.Runtime.SpeakingBotID != nil && *room.Runtime.SpeakingBotID != "" {
		return []string{*room.Runtime.SpeakingBotID}
	}
	return nil
}

// botTypingStep is the step the turn is on, for the capsule: the live tool
// call's verb and object ("Running git status", "Exploring main.go"), ""
// while the bot thinks or writes. A bot DM's stream draws no tool rows, so
// through a long run the capsule only ever said "is thinking" and nobody
// could tell how far the bot had got (Discord: fan).
func (a *App) botTypingStep(ts *threadState) string {
	if ts == nil || ts.data == nil {
		return ""
	}
	msgs := ts.data.Messages
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		switch m.Role() {
		case "user":
			return ""
		case "assistant":
		default:
			continue
		}
		parts := m.Message.Parts
		for j := len(parts) - 1; j >= 0; j-- {
			pt := &parts[j]
			if pt.Type == "step-start" {
				continue
			}
			if !pt.IsTool() {
				return ""
			}
			ph := msgPhase{kind: msgPhaseKind(pt), items: []int{j}}
			verb, rest := msgPhaseLabelHeld(m, &ph, true, 0, a.msgHeld)
			if obj := strings.Join(strings.Fields(msgRowHeld(pt, a.msgHeld(pt)).object), " "); obj != "" {
				rest = obj
			}
			return strings.TrimSpace(verb + " " + rest)
		}
		return ""
	}
	return ""
}

// peerBotID is the bot a BotAuthorMeta names.
func peerBotID(ba api.BotAuthorMeta) string {
	if ba.BotID != "" {
		return ba.BotID
	}
	return ba.Slug
}

// botCapsuleAuthor is a room member as the capsule draws it: its profile when
// the roster has one, else the member the room carries.
func (a *App) botCapsuleAuthor(room *api.BotRoom, botID string) (api.BotAuthorMeta, bool) {
	if b := a.botByID(botID); b != nil {
		return botAuthorMetaOf(b), true
	}
	for _, m := range room.Members {
		if m.BotID != botID {
			continue
		}
		color := m.Color
		return api.BotAuthorMeta{BotID: m.BotID, Slug: m.Slug, Name: m.Name, Avatar: m.Avatar, Color: &color}, true
	}
	return api.BotAuthorMeta{}, false
}

// botRoomBanner renders the multi-bot Room header, member roster, floor controls,
// and collapsible Goal Blackboard above the message list.
func (a *App) botRoomBanner(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts == nil {
		return
	}
	room := a.botRoomFor(ts.id)
	if room == nil {
		return
	}
	a.botsEnsureMaps()
	T := i18n.T
	// Every member thinking now lights up: they think at once.
	thinking := map[string]bool{}
	for _, id := range a.botRoomThinking(room) {
		thinking[id] = true
	}

	ui.Column(c.Key("room-banner-"+room.ThreadID)).Shrink(0).Margin(0, 13, 6.5, 13).Padding(8.5, 11).Gap(6.5).
		Radius(8.125).Background(p.Card).Border(1, p.Border).Children(func() {
		// Row 1: Room controls + member chips
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Wrap().Children(func() {
			// Member chips
			ui.Row(c).AlignItems(ui.Center).Gap(5.5).Wrap().Grow(1).MinWidth(0).Children(func() {
				for _, m := range room.Members {
					col := botReadableAccent(botAccentColor(m.Color, ui.Hex(botAvatarDefaultColor)), p)
					isSpeaking := thinking[m.BotID]
					bg := p.Muted.Alpha(.45)
					border := p.Border.Alpha(.6)
					if isSpeaking {
						bg = p.Foreground.Alpha(.08)
						border = col.Alpha(.75)
					}
					chip := ui.ButtonBase(c.Key("rm-mem-"+m.BotID)).Padding(2.5, 8).Gap(5).AlignItems(ui.Center).
						Radius(999).Border(1, border).Label(m.Name)
					if chip.Hovered() {
						bg = p.Foreground.Alpha(.08)
					}
					chip.Background(bg).Transition(colorFade(hoverDuration))
					if chip.Clicked() {
						a.botsOpenEditor(m.BotID) // its model and the rest
					}
					a.botRoomMemberTip(c, p, chip, room, &m)
					chip.Children(func() {
						// A speaking bot's state is a pulsing dot on its avatar;
						// the turn's clock and the spinner live in the capsule
						// above the composer (botTypingBanner), one per turn.
						av := ui.Box(c.Key("mem-av-"+m.BotID)).Size(16, 16).Shrink(0)
						av.Children(func() {
							botAvatarLive(c.Key("av"), p, m.Avatar, m.Color, m.Slug, 16, botMemberMood(room, m, isSpeaking), "chip-"+room.ThreadID, false)
							if isSpeaking {
								botSpeakingDot(c, room.ThreadID, m.BotID, col, p.Card)
							}
						})
						label := m.Name
						label += botRoomRoleSuffix(room.Mode, m.Role)
						ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).Unselectable()
						if runs := a.botRoomRuns(room, &m); runs != "" {
							ui.Text(c, runs).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
								MaxWidth(180).MaxLines(1).Ellipsis("…").Unselectable()
						}
					})
				}
				// Add member toggle button
				addLabel := T("bots.room.addMember", "+ Member")
				if a.bots.roomMemberAddOpen == room.ThreadID {
					addLabel = T("bots.room.done", "Done")
				}
				if d6SmButton(c.Key("rm-add-toggle"), p, btnOutline, addLabel, false).Clicked() {
					if a.bots.roomMemberAddOpen == room.ThreadID {
						a.bots.roomMemberAddOpen = ""
					} else {
						a.bots.roomMemberAddOpen = room.ThreadID
					}
				}
			})

			// Budget / Pause controls. A room is a group chat: who speaks
			// next is up to the bots, so there is no mode or turn count.
			ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
				if room.BudgetUsd != nil {
					ui.Text(c, fmt.Sprintf("%s/%s", d6Money(room.SpentUsd), d6Money(*room.BudgetUsd))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Unselectable()
				}

				if room.Paused {
					if d6SmButton(c.Key("rm-resume"), p, btnPrimary, T("bots.room.resume", "Resume"), false).Clicked() {
						tid := room.ThreadID
						go func() {
							if a.client != nil {
								_, _ = a.client.ResumeRoom(a.ctx, tid)
								a.update(func() { a.botsChanged() })
							}
						}()
					}
				} else {
					if d6SmButton(c.Key("rm-pause"), p, btnOutline, T("bots.room.pause", "Pause"), false).Clicked() {
						tid := room.ThreadID
						go func() {
							if a.client != nil {
								_, _ = a.client.PauseRoom(a.ctx, tid, "Paused by user")
								a.update(func() { a.botsChanged() })
							}
						}()
					}
				}
				if room.Goal != nil {
					collapsed := a.bots.goalCollapsed[room.ThreadID]
					gl := T("bots.room.hideGoal", "Hide Goal")
					if collapsed {
						gl = T("bots.room.showGoal", "Show Goal")
					}
					if d6SmButton(c.Key("rm-goal-tog"), p, btnOutline, gl, false).Clicked() {
						a.bots.goalCollapsed[room.ThreadID] = !collapsed
					}
				}
			})
		})

		if room.Paused && room.PauseReason != nil && *room.PauseReason != "" {
			reason := *room.PauseReason
			if reason == "Paused by user" {
				reason = T("bots.room.pausedByUser", "Paused by user")
			}
			ui.Text(c, T("bots.room.pausedReason", "Paused: {{reason}}", "reason", reason)).FontSize(textXs).LineHeight(lhXs).TextColor(d6Amber(p))
		}

		// Inline member add/remove bar when open
		if a.bots.roomMemberAddOpen == room.ThreadID {
			inRoom := map[string]bool{}
			for _, m := range room.Members {
				inRoom[m.BotID] = true
			}
			ui.Row(c.Key("rm-mem-edit")).Padding(6, 0, 2, 0).Gap(6).Wrap().AlignItems(ui.Center).
				BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.6)).Children(func() {
				ui.Text(c, T("bots.room.manageMembers", "Manage members:")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				for _, b := range a.bots.bots {
					if !b.Enabled {
						continue
					}
					botID := b.ID
					tid := room.ThreadID
					if inRoom[botID] {
						if len(room.Members) > 1 {
							if botChipButton(c.Key("rm-rem-"+botID), p, btnOutline, b.Avatar, b.Color, b.Slug, "× "+b.Name, false).Clicked() {
								go func() {
									if a.client != nil {
										_, _ = a.client.RemoveRoomMember(a.ctx, tid, botID)
										a.update(func() { a.botsChanged() })
									}
								}()
							}
						}
					} else {
						if botChipButton(c.Key("rm-add-"+botID), p, btnOutline, b.Avatar, b.Color, b.Slug, "+ "+b.Name, false).Clicked() {
							go func() {
								if a.client != nil {
									_, _ = a.client.AddRoomMember(a.ctx, tid, botID, "member")
									a.update(func() { a.botsChanged() })
								}
							}()
						}
					}
				}
				if d6SmButton(c.Key("rm-create"), p, btnGhost, T("settings.bots.createBot", "Create Bot")+"…", false).Clicked() {
					a.botRoomCreateOpen(room.ThreadID)
				}
			})
		}

		// Goal Blackboard panel
		if g := room.Goal; g != nil && !a.bots.goalCollapsed[room.ThreadID] {
			a.botRoomGoalBoard(c, p, room, g)
		}
	})
	a.botRoomCreateDialog(c, p, room)
}

func (a *App) botRoomGoalBoard(c *ui.Context, p *theme.Palette, room *api.BotRoom, g *api.BotGoal) {
	T := i18n.T
	ui.Column(c.Key("rm-goal-"+g.ID)).Padding(7.5, 0, 0, 0).Gap(5.5).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.7)).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, T("bots.goal.title", "Goal: {{title}}", "title", g.Title)).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				ui.Box(c).Padding(1.5, 6.5).Radius(999).Background(p.Muted).Children(func() {
					ui.Text(c, botGoalStatusLabel(g.Status)).FontSize(10).LineHeight(1.3).TextColor(p.MutedForeground).Unselectable()
				})
			})
			ui.Row(c).AlignItems(ui.Center).Gap(5.5).Shrink(0).Children(func() {
				tid := room.ThreadID
				if g.Status == "planning" || g.Status == "awaiting_plan_ok" {
					if d6SmButton(c.Key("goal-start-"+g.ID), p, btnPrimary, T("bots.goal.start", "Start Goal"), false).Clicked() {
						go func() {
							if a.client != nil {
								_ = a.client.StartRoomGoal(a.ctx, tid)
								a.update(func() { a.botsChanged() })
							}
						}()
					}
				}
				if g.Status == "executing" || g.Status == "review" {
					if d6SmButton(c.Key("goal-done-"+g.ID), p, btnOutline, T("bots.goal.markDone", "Mark Done"), false).Clicked() {
						go func() {
							if a.client != nil {
								_ = a.client.SetRoomGoalStatus(a.ctx, tid, "done")
								a.update(func() { a.botsChanged() })
							}
						}()
					}
				}
			})
		})
		if strings.TrimSpace(g.Objective) != "" {
			ui.Text(c, g.Objective).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
		}
		if len(g.Tasks) > 0 {
			ui.Column(c).Gap(3.5).Children(func() {
				for _, t := range g.Tasks {
					icon := "○"
					col := p.MutedForeground
					switch t.Status {
					case "running":
						icon, col = "◐", p.Primary
					case "waiting_approval":
						icon, col = "⏸", d6Amber(p)
					case "review":
						icon, col = "◎", d6Amber(p)
					case "done":
						icon, col = "✓", ui.Hex("#16a34a")
					case "failed", "blocked":
						icon, col = "!", p.Destructive
					}
					ownerLabel := t.OwnerBotID
					if b := a.botByID(t.OwnerBotID); b != nil {
						ownerLabel = "@" + b.Slug
					}
					task := t
					ui.Row(c.Key("gt-"+task.ID)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).
						Padding(3.5, 7.5).Radius(radiusMd).Background(p.Muted.Alpha(.35)).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Grow(1).MinWidth(0).Children(func() {
							ui.Text(c, icon).FontSize(textXs).FontWeight(700).TextColor(col).Shrink(0)
							ui.Text(c, task.Title).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
							ui.Text(c, ownerLabel).FontSize(10).LineHeight(1.3).TextColor(p.MutedForeground).Shrink(0)
							if len(task.DependsOn) > 0 {
								ui.Text(c, "← "+strings.Join(task.DependsOn, ",")).FontSize(10).LineHeight(1.3).TextColor(p.MutedForeground).Shrink(0)
							}
						})
						ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
							ui.Text(c, botTaskStatusLabel(task.Status)).FontSize(10).LineHeight(1.3).TextColor(col).Unselectable()
							if task.RunThreadID != nil && *task.RunThreadID != "" {
								runTID := *task.RunThreadID
								if d6SmButton(c.Key("gt-open-"+task.ID), p, btnOutline, T("bots.goal.run", "Run"), false).Clicked() {
									a.navigate(runTID)
								}
							}
						})
					})
				}
			})
		}
	})
}

// sbBotsUnderCard reports whether Bots and Rooms go under Alma's card in
// the list (sbBotsGroups at each card), so her conversation stays on top
// (Discord: 一个喷嚏是思念): whenever the list draws her card.
func (a *App) sbBotsUnderCard() bool {
	if !a.persCardShown() {
		return false
	}
	switch a.sidebarMode {
	case "project", "gtd":
		return !a.selectMode
	}
	return a.threadsReady
}

// sbBotsListed are the bots the Bots group lists. Alma's own row is left
// out while her card is on top of the list: she showed twice, in her
// picture and among the bots (Discord: Kayphoon). With the card off
// (Settings → Chat) her row is the way to her.
func (a *App) sbBotsListed() []api.BotProfile {
	card := a.sbBotsUnderCard()
	out := make([]api.BotProfile, 0, len(a.bots.bots))
	for _, b := range botsInOrder(a.bots.bots, a.bots.order.local) {
		if b.Enabled && !(b.IsDefault && card) {
			out = append(out, b)
		}
	}
	return out
}

// sbBotsShown reports whether the sidebar has Bots and Rooms: with a
// server, unless they are hidden in Settings (features_shown.go). The bots
// are read either way, since their chats stay out of the list by them.
func (a *App) sbBotsShown() bool {
	if a.client == nil {
		return false
	}
	if !a.bots.loaded && !a.bots.loading {
		a.botsRefresh()
	}
	return a.featOn(featBots)
}

// sbBotsGroups is Bots and Rooms as two groups that fold on their own, as
// a project does, each remembering it (settings.ui.botsSidebarSections):
// eight bots fold away and the rooms stay in view (Discord: 一个喷嚏是思念).
// Rooms shows once there is one.
func (a *App) sbBotsGroups(c *ui.Context, p *theme.Palette) {
	if !a.sbBotsShown() {
		return
	}
	T := i18n.T
	ui.Column(c.Key("sb-bots")).Shrink(0).Padding(0, 0, 4, 0).Gap(2).Children(func() {
		title := T("bots.sidebar.bots", "Bots")
		if n := len(a.bots.proposals); n > 0 {
			title = T("bots.sidebar.botsWithNew", "Bots ({{count}} new)", "count", n)
		}
		bots := a.sbBotsListed()
		if a.sbBotsHeader(c, p, "bots", title, true, len(bots) == 0) {
			for _, bot := range bots {
				active := bot.DmThreadID != nil && *bot.DmThreadID != "" && a.current == *bot.DmThreadID
				row := a.sbBotsRow(c, p, "sb-bot-"+bot.ID, bot.Name, active)
				a.sbBotRowDrag(row, &bot, bots)
				if row.Clicked() {
					a.openBotDM(bot.ID)
				}
				row.ContextMenu(func(m *ui.Menu) {
					if m.Item(T("settings.bots.openDM", "Open 1:1 DM")).Chosen() {
						a.openBotDM(bot.ID)
					}
					a.botChatsMenu(m, &bot) // bots_new_chat.go
					if m.Item(T("settings.bots.editBotMenu", "Edit Bot…")).Chosen() {
						a.botsOpenEditor(bot.ID)
					}
					if m.Item(T("bots.sidebar.newRoomWith", "New room with @{{slug}}", "slug", bot.Slug)).Chosen() {
						a.botsNewRoomOpen("bots", bot.ID)
					}
					if view, _ := a.botDMViewLabel(); m.Item(view).Chosen() { // bots_dm_view.go
						a.botDMSetChatView(!a.botDMChatView())
					}
					a.botsOrderMenu(m)
					if !bot.IsDefault {
						m.Separator()
						if m.Item(T("settings.bots.deleteBotMenu", "Delete Bot…")).Chosen() {
							a.bots.del.ask(bot)
						}
					}
				})
				row.Children(func() {
					botAvatarLive(c.Key("av"), p, bot.Avatar, bot.Color, bot.Slug, 16, a.botMoodOf(&bot), "sb", true)
					sbBotsRowText(c, p, bot.Name, active)
					if bot.IsDefault {
						ui.Text(c, T("bots.sidebar.main", "main")).FontSize(mgTextSub).LineHeight(1.4).TextColor(p.MutedForeground).Shrink(0)
					}
				})
			}
		}
		if len(a.bots.rooms) == 0 {
			return
		}
		if !a.sbBotsHeader(c, p, "rooms", T("bots.sidebar.rooms", "Rooms"), false, false) {
			return
		}
		for _, r := range a.bots.rooms {
			room := r
			active := a.current == room.ThreadID
			row := a.sbBotsRow(c, p, "sb-room-"+room.ThreadID, room.Title, active)
			if row.Clicked() {
				a.navigate(room.ThreadID)
			}
			row.Children(func() {
				ui.Box(c).Size(16, 16).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, luHash).Size(13, 13).TextColor(p.MutedForeground.Alpha(0.75))
				})
				sbBotsRowText(c, p, room.Title, active)
				ui.Text(c, fmt.Sprintf("%d", len(room.Members))).FontSize(mgTextSub).LineHeight(1.4).TextColor(p.MutedForeground).Shrink(0)
			})
		}
	})
}

// sbBotsHeader draws a group's header, Manage after Bots', and reports
// whether the group is open; a click folds or opens it. Under the pointer
// a + shows before Manage (or at Rooms' end): New room, whose popover
// drops from the header (bots_newroom.go). A group with nothing to list
// (empty) stays folded, and a click opens its settings.
func (a *App) sbBotsHeader(c *ui.Context, p *theme.Palette, key, title string, manage, empty bool) bool {
	open := !empty && a.sbBotsOpen(key)
	// Laid out as a project's header (sbGroupHeader): a 30 row from the
	// list's edge, the fold chevron where a project's folder is and the
	// title at a project's name size, so Bots reads as one more group of
	// the list, not a smaller label over it (Discord: WuSix).
	row := ui.Row(c.Key("sb-bots-h-" + key)).Height(mgRowH).Radius(mgRowRadius).PaddingStart(7.5).PaddingEnd(8).AlignItems(ui.Center).Gap(2)
	hov := row.Hovered()
	if hov {
		row.Background(sbHoverFill(p))
	}
	row.Transition(colorFade(200 * time.Millisecond))
	row.Children(func() {
		hdr := ui.ButtonBase(c.Key("sb-bots-toggle-" + key)).Height(mgRowH).AlignItems(ui.Center).Justify(ui.Start).Gap(7).Grow(1).MinWidth(0).Label(title)
		if hdr.Clicked() {
			if empty {
				a.showSettings("bots", "")
			} else {
				open = !open
				a.sbBotsSetOpen(key, open)
			}
		}
		hdr.Children(func() {
			ui.Box(c).Size(18, 18).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ch := ui.Icon(c.Key("chev"), sbIChevronRight).Size(11, 11).TextColor(p.MutedForeground.Alpha(0.7))
				rot := float32(0)
				if open {
					rot = 90
				}
				ch.Rotate(ch.AnimateWith(sbChevKey{}, rot, sbProjChevDur, twEaseOut))
			})
			ui.Text(c, title).FontSize(sbProjHeaderFs).LineHeight(1.4).FontWeight(sbProjHeaderWeight()).TextColor(sbProjHeaderFg(p)).MaxLines(1).Ellipsis("…").Unselectable()
		})
		a.sbBotsAddButton(c, p, key, hov)
		if !manage {
			return
		}
		manageLabel := i18n.T("bots.sidebar.manage", "Manage")
		m := ui.ButtonBase(c.Key("sb-bots-manage")).Height(22).PaddingX(6).Radius(radiusMd).Shrink(0).AlignItems(ui.Center).Label(manageLabel)
		fg := p.MutedForeground
		if m.Hovered() {
			m.Background(p.Foreground.Alpha(0.06))
			fg = p.Foreground
		}
		if m.Clicked() {
			a.showSettings("bots", "")
		}
		m.Children(func() {
			ui.Text(c, manageLabel).FontSize(mgTextMenu).LineHeight(1.4).TextColor(fg).Unselectable()
		})
	})
	a.botsNewRoomPopover(c, p, row, key)
	return open
}

// sbBotsRow is a bot's or a room's row under its header, laid out as a
// chat under its project: inset past the guide rule, 28 tall, the open
// one in a chat's selected look, so their capsules share one left edge
// and size (Discord: WuSix).
func (a *App) sbBotsRow(c *ui.Context, p *theme.Palette, key, label string, active bool) ui.Element {
	var row ui.Element
	ui.Box(c.Key(key+"-box")).Padding(0, 0, 1, sbNavSubInset).Children(func() {
		ui.Box(c.Key("navsub")).Absolute().Left(sbNavSubRuleX).Top(0).Bottom(0).Width(1).Background(lineSoft(p)).PassThrough()
		row = ui.ButtonBase(c.Key(key)).FillWidth().Height(28).PaddingStart(8).PaddingEnd(8).Gap(7).AlignItems(ui.Center).Radius(mgNavSubRadius).Label(label)
		// The list's sliding pill lives in the projects' track, which
		// this row is outside of: the open one is filled as the pill
		// fills a chat under its project (projGlide's wash).
		switch {
		case active && glideOn():
			row.Background(mgNavHl(p))
		case active:
			sbOnLook(row, p)
		case row.Hovered():
			row.Background(sbHoverFill(p))
		}
		row.Transition(colorFade(rowDuration))
	})
	return row
}

// sbBotsRowText is a bot's or room's name at a chat title's size.
func sbBotsRowText(c *ui.Context, p *theme.Palette, s string, active bool) {
	fg := p.SidebarForeground
	if active {
		fg = p.SidebarAccFg
	}
	ui.Text(c, s).FontSize(mgText).LineHeight(1.4).FontWeight(sbRowWeight(active)).TextColor(fg).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0)
}

// sbBotsUIKey is settings.ui's {bots, rooms} → open, this computer's.
const sbBotsUIKey = "botsSidebarSections"

// sbBotsOpen is whether the group key is open: as last left, else open
// when it holds something of the user's (a bot of their own or a
// proposal; any room).
func (a *App) sbBotsOpen(key string) bool {
	if u, _ := a.rcRoot().settingsTree["ui"].(map[string]any); u != nil {
		if m, _ := u[sbBotsUIKey].(map[string]any); m != nil {
			if v, ok := m[key].(bool); ok {
				return v
			}
		}
	}
	if key == "rooms" {
		return len(a.bots.rooms) > 0
	}
	return a.botsHasExtras()
}

// sbBotsSetOpen keeps group key open or folded across launches.
func (a *App) sbBotsSetOpen(key string, open bool) {
	r := a.rcRoot()
	m := map[string]any{}
	if u, _ := r.settingsTree["ui"].(map[string]any); u != nil {
		if cur, _ := u[sbBotsUIKey].(map[string]any); cur != nil {
			for k, v := range cur {
				m[k] = v
			}
		}
	}
	m[key] = open
	r.sbSaveLocalUI(map[string]any{sbBotsUIKey: m})
}

// botsOpenEditor opens Settings → Bots with botID's editor showing.
func (a *App) botsOpenEditor(botID string) {
	st := pageState[botsSettingsState](&a.sw, "bots")
	st.selectedBotID, st.loadedBotID = botID, ""
	a.showSettings("bots", "")
}

// botsSidebarDeleteDialog is the sidebar's "Delete {{bot}}?" alert.
func (a *App) botsSidebarDeleteDialog(c *ui.Context, p *theme.Palette) {
	a.botDeleteDialog(c, p, "sb-bot-del", &a.bots.del, func(id string) {
		client := a.client
		if client == nil {
			return
		}
		go func() {
			err := client.DeleteBot(a.ctx, id)
			a.update(func() {
				if err != nil {
					a.showError(err.Error())
					return
				}
				a.botDrop(id)
				a.botsChanged()
				if st, ok := a.sw.pages["bots"].(*botsSettingsState); ok {
					st.stale = true
				}
			})
		}()
	})
}

// botRoomRoleSuffix labels a member's role in an old lead/roundtable room. A
// group chat has no roles, so its members show their names only.
func botRoomRoleSuffix(mode, role string) string {
	if mode == "group" {
		return ""
	}
	switch role {
	case "lead":
		return " · " + i18n.T("bots.room.roleLead", "Lead")
	case "reviewer":
		return " · " + i18n.T("bots.room.roleReviewer", "Rev")
	}
	return ""
}

// msgFoldsWhileLive: the message's live thinking stays folded until opened
// by hand. Settings → Chat "Fold thinking" asks it of every turn;
// a bot's message in a room always does, since a relay where each bot thinks
// in turn laid every bot's thinking out one after another (yetone, room
// "all").
func (a *App) msgFoldsWhileLive(m *api.Message) bool {
	if truthy(a.settingAt("chat.autoCollapseReasoning")) {
		return true
	}
	var ba api.BotAuthorMeta
	return m != nil && m.Role() == "assistant" && m.Metadata.Get("botAuthor", &ba) && ba.Name != ""
}
