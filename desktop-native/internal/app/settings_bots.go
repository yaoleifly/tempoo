package app

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func init() { settingsPages["bots"] = (*App).settingsBots }

type botsSettingsState struct {
	stale bool
	busy  bool
	msg   string
	err   string

	// Selected bot for editing
	selectedBotID string
	loadedBotID   string
	editName      string
	editAvatar    string
	editColor     string
	editDesc      string
	editModel     string
	editBudget    string
	editEnabled   bool
	editProactive bool
	soulDraft     string
	soulLoading   bool
	soulOf        string // the bot whose SOUL.md soulDraft was read from
	editPicker    botAvatarPickerState

	// The selected bot's Routines and Memory (bots_routines.go,
	// bots_memory.go): a fresh state each when another bot is picked.
	rt  *cronState
	mem *botMemState

	// The selected bot's own USER.md (bots_user.go).
	user *botUserState

	// Create new bot form
	newName       string
	newAvatar     string
	newColor      string
	newDesc       string
	newModel      string
	newPickerOpen bool
	newPicker     botAvatarPickerState

	// Group chat join form (manual external group + mode)
	groupMode       string
	manualPlatform  string
	manualTargetID  string
	manualGroupName string

	// Channel binding: the manual entry (folded)
	chanManualOpen bool
	chanPlatform   string
	chanChatID     string
	chanName       string

	// Create room form
	roomTitle   string
	roomBudget  string
	roomMembers map[string]bool

	// "Delete Bot…" confirmation
	del botDeleteConfirm
}

func (st *botsSettingsState) ensureDefaults() {
	if st.groupMode == "" {
		st.groupMode = "on_mention"
	}
	if st.manualPlatform == "" {
		st.manualPlatform = "telegram"
	}
	if st.roomMembers == nil {
		st.roomMembers = map[string]bool{"alma": true}
	}
	if st.newAvatar == "" && !st.newPicker.emojiMode {
		st.newAvatar = "f:orb:calm"
	}
	if st.newColor == "" {
		st.newColor = botAvatarDefaultColor
	}
}

func (a *App) botsSettingsSyncSelected(st *botsSettingsState) {
	if st.selectedBotID == "" && len(a.bots.bots) > 0 {
		st.selectedBotID = a.bots.bots[0].ID
	}
	b := a.botByID(st.selectedBotID)
	if b == nil {
		if len(a.bots.bots) > 0 {
			b = &a.bots.bots[0]
			st.selectedBotID = b.ID
		} else {
			return
		}
	}
	if st.loadedBotID == b.ID {
		return
	}
	st.loadedBotID = b.ID
	st.fill(botEditOf(b))
	st.soulDraft = b.Soul
	st.user = nil
	a.botsLoadSoul(st, b.ID)
}

// botEdit is what the editor's fields hold, Save Profile's part of them.
type botEdit struct {
	name, avatar, color, desc, model, budget string
	enabled, proactive                       bool
}

func botEditOf(b *api.BotProfile) botEdit {
	e := botEdit{name: b.Name, color: b.Color, desc: b.Description, enabled: b.Enabled, proactive: b.Proactive}
	if b.Avatar != nil {
		e.avatar = *b.Avatar
	}
	if b.Model != nil {
		e.model = *b.Model
	}
	if b.DailyBudgetUsd != nil {
		e.budget = d6BudgetString(b.DailyBudgetUsd)
	}
	return e
}

func (st *botsSettingsState) edit() botEdit {
	return botEdit{name: st.editName, avatar: st.editAvatar, color: st.editColor, desc: st.editDesc,
		model: st.editModel, budget: st.editBudget, enabled: st.editEnabled, proactive: st.editProactive}
}

func (st *botsSettingsState) fill(e botEdit) {
	st.editName, st.editAvatar, st.editColor, st.editDesc = e.name, e.avatar, e.color, e.desc
	st.editModel, st.editBudget = e.model, e.budget
	st.editEnabled, st.editProactive = e.enabled, e.proactive
	st.editPicker.syncedFor = ""
}

// soulReady is whether SOUL.md is the selected bot's, read: until then it
// can't be typed in or saved, or an empty box would replace it.
func (st *botsSettingsState) soulReady() bool {
	return !st.soulLoading && st.soulOf != "" && st.soulOf == st.selectedBotID
}

func (a *App) botsLoadSoul(st *botsSettingsState, botID string) {
	st.soulOf = ""
	if a.client == nil {
		return
	}
	st.soulLoading = true
	go func() {
		soul, err := a.client.GetBotSoul(a.ctx, botID)
		a.update(func() {
			if st.selectedBotID != botID {
				return
			}
			st.soulLoading = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.soulDraft, st.soulOf = soul, botID
		})
	}()
}

func (a *App) settingsBots(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	st := pageState[botsSettingsState](&a.sw, "bots")
	st.ensureDefaults()
	page := ui.Column(c.Key("bots-page")).Gap(19.5)
	if g3Mounted(page) || st.stale || !a.bots.loaded {
		st.stale = false
		a.botsRefresh()
	}
	a.botsSettingsSyncSelected(st)

	modelOpts := []selOpt{{value: "", label: T("settings.bots.defaultModel", "Default model")}}
	for i := range a.models {
		m := &a.models[i]
		lbl := m.Name
		if lbl == "" {
			lbl = m.ID
		}
		if h := botHarness(m); h != almaHarness {
			lbl = botRanLabel("", h, lbl) // the same model may be on offer in both
		}
		// "providerId:modelId", as every model setting: a bare id read its
		// first ":" as the provider's end, so an Ollama tag
		// "deepseek-v4.1-flash:1214" named no provider (Discord: Pin).
		modelOpts = append(modelOpts, selOpt{value: m.ProviderID + ":" + m.ID, label: lbl})
	}
	st.editModel = botsQualifyModel(a.models, st.editModel)

	page.Children(func() {
		a.botsFailureCard(c, p) // server_problem.go
		// Status / feedback banner
		if st.err != "" {
			sCard(c.Key("bots-err"), p, func() {
				ui.Text(c, st.err).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive)
			})
		} else if st.msg != "" {
			sCard(c.Key("bots-msg"), p, func() {
				ui.Text(c, st.msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
			})
		}

		// Card 1: Pending Bot Proposals
		if len(a.bots.proposals) > 0 {
			sCard(c.Key("bots-proposals"), p, func() {
				d6H3(c, p, T("settings.bots.proposals", "Pending bot proposals"))
				d6Divided(c, p, len(a.bots.proposals), func(i int, first bool) {
					prop := a.bots.proposals[i]
					row := ui.Row(c.Key("prop-"+prop.ID)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Padding(8, 0)
					if !first {
						row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
					}
					row.Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Grow(1).MinWidth(0).Children(func() {
							var propAv *string
							if strings.TrimSpace(prop.Input.Avatar) != "" {
								propAv = &prop.Input.Avatar
							}
							botAvatar(c.Key("av"), p, propAv, "", prop.Input.Name, 26, false)
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								d6Sm(c, p, prop.Input.Name)
								d6Xs(c, p, prop.Reason)
							})
						})
						ui.Row(c).Gap(6).Shrink(0).Children(func() {
							pid := prop.ID
							if d6SmButton(c.Key("prop-ok-"+pid), p, btnPrimary, T("settings.bots.approve", "Approve"), st.busy).Clicked() {
								a.botsDecideProposal(st, pid, "approve")
							}
							if d6SmButton(c.Key("prop-no-"+pid), p, btnOutline, T("settings.bots.dismiss", "Dismiss"), st.busy).Clicked() {
								a.botsDecideProposal(st, pid, "deny")
							}
						})
					})
				})
			})
		}

		// Card 2: Personal Bots Roster + Create
		a2Card("settings-bots-roster", c.Key("bots-roster"), p, func() {
			ui.Column(c).Gap(3.25).Children(func() {
				sH3(c, p, T("settings.bots.heading", "Personal Bots"), 0)
				d6Xs(c, p, T("settings.bots.intro", "Each bot has its own SOUL.md personality, isolated memory, 1:1 DM thread, and can join collaborative Rooms or group chats."))
			})

			// Existing bots list
			d6Divided(c, p, len(a.bots.bots), func(i int, first bool) {
				b := a.bots.bots[i]
				sel := b.ID == st.selectedBotID
				row := ui.Row(c.Key("bot-row-"+b.ID)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Padding(8, 6).Radius(radiusMd)
				if !first {
					row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
				}
				if sel {
					row.Background(p.Accent.Alpha(.45))
				}
				row.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(10).Grow(1).MinWidth(0).Children(func() {
						botAvatarLive(c.Key("av"), p, b.Avatar, b.Color, b.Slug, 30, a.botMoodOf(&b), "set", true)
						ui.Column(c).Grow(1).MinWidth(0).Gap(1.5).Children(func() {
							lbl := b.Name + "  @" + b.Slug
							if b.IsDefault {
								lbl += "  " + T("settings.bots.badgeDefault", "(Default)")
							}
							if !b.Enabled {
								lbl += "  " + T("settings.bots.badgeDisabled", "[Disabled]")
							}
							d6Sm(c, p, lbl)
							meta := a.botRunsLabel(&b)
							if b.Description != "" {
								meta += " · " + b.Description
							}
							if b.DailyBudgetUsd != nil {
								meta += " · " + T("settings.bots.spentBudget", "Spent {{spent}} / {{budget}}", "spent", d6Money(b.SpentTodayUsd), "budget", d6Money(*b.DailyBudgetUsd))
							}
							if len(b.Groups) > 0 {
								gKey, gFallback := "settings.bots.groupCount_other", "{{count}} groups"
								if len(b.Groups) == 1 {
									gKey, gFallback = "settings.bots.groupCount_one", "{{count}} group"
								}
								meta += " · " + T(gKey, gFallback, "count", len(b.Groups))
							}
							if strings.TrimSpace(meta) != "" {
								d6Xs(c, p, strings.TrimPrefix(meta, " · "))
							}
						})
					})
					ui.Row(c).Gap(6).Shrink(0).Children(func() {
						bid := b.ID
						if d6SmButton(c.Key("bot-dm-"+bid), p, btnOutline, T("settings.bots.dm", "DM"), false).Clicked() {
							a.openBotDM(bid)
						}
						editLabel := T("settings.bots.edit", "Edit")
						if sel {
							editLabel = T("settings.bots.selected", "Selected")
						}
						if d6SmButton(c.Key("bot-sel-"+bid), p, btnOutline, editLabel, sel).Clicked() {
							st.selectedBotID = bid
							st.loadedBotID = ""
						}
						// Delete sits on the row itself: the editor below opens on
						// the default bot, which can't be deleted, so a Delete
						// only there went unseen (X: @AXmake110).
						if !b.IsDefault {
							if d6SmButton(c.Key("bot-del-"+bid), p, btnOutline, T("settings.bots.delete", "Delete"), st.busy).Clicked() {
								st.del.ask(b)
							}
						}
					})
				})
				row.ContextMenu(func(m *ui.Menu) {
					bid := b.ID
					if m.Item(T("settings.bots.openDM", "Open 1:1 DM")).Disabled(!b.Enabled).Chosen() {
						a.openBotDM(bid)
					}
					if m.Item(T("settings.bots.edit", "Edit")).Chosen() {
						st.selectedBotID = bid
						st.loadedBotID = ""
					}
					if !b.IsDefault {
						m.Separator()
						if m.Item(T("settings.bots.deleteBotMenu", "Delete Bot…")).Disabled(st.busy).Chosen() {
							st.del.ask(b)
						}
					}
				})
			})

			// Quick create from template
			if len(a.bots.templates) > 0 {
				ui.Column(c).Margin(13, 0, 0, 0).Gap(6).Children(func() {
					d6Xs(c, p, T("settings.bots.quickCreateTemplate", "Quick create from template:"))
					ui.Row(c).Gap(6).Wrap().Children(func() {
						for _, tpl := range a.bots.templates {
							t := tpl
							av := t.Avatar
							if botChipButton(c.Key("tpl-"+t.ID), p, btnOutline, &av, t.Color, t.ID, "+ "+botTemplateLabel(t), st.busy).Clicked() {
								a.botsCreateFromTemplate(st, t.ID)
							}
						}
					})
				})
			}

			// Custom bot creation row
			ui.Column(c).Margin(13, 0, 0, 0).Gap(8).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
				d6H3(c, p, T("settings.bots.createCustom", "Create custom bot"))
				ui.Row(c).Gap(6.5).AlignItems(ui.Center).Wrap().Children(func() {
					pickBtn := ui.ButtonBase(c.Key("nb-avatar-pick")).Size(34, 34).Radius(radiusSm).
						AlignItems(ui.Center).Justify(ui.Center).
						Background(p.Background).
						Label(T("settings.bots.avatar", "Avatar")).
						Tooltip(T("settings.bots.avatar", "Avatar"))
					if st.newPickerOpen {
						pickBtn.Border(1.5, p.Foreground.Alpha(0.65))
					} else {
						pickBtn.Border(1, p.Border)
					}
					if pickBtn.Clicked() {
						st.newPickerOpen = !st.newPickerOpen
					}
					pickBtn.Children(func() {
						av := st.newAvatar
						botAvatar(c.Key("av"), p, &av, st.newColor, "new", 24, false)
					})
					g3ShellInput(c.Key("nb-name"), p, &st.newName, T("settings.bots.namePlaceholder", "Bot name (e.g. Designer)")).Width(200)
					g3ShellInput(c.Key("nb-desc"), p, &st.newDesc, T("settings.bots.rolePlaceholder", "Role / specialty")).Grow(1).MinWidth(160)
					if d6SmButton(c.Key("nb-create"), p, btnPrimary, T("settings.bots.createBot", "Create Bot"), st.busy || strings.TrimSpace(st.newName) == "").Clicked() {
						a.botsCreateCustom(st)
					}
				})
				if st.newPickerOpen {
					botAvatarPicker(c, p, "nb-picker", a.botPicPick, &st.newPicker, &st.newAvatar, &st.newColor, "new")
				}
			})
		})

		// Card 3: Selected Bot Editor + SOUL.md + Group Chat Memberships
		if selBot := a.botByID(st.selectedBotID); selBot != nil {
			sCard(c.Key("bots-editor"), p, func() {
				ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(10).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						edAv := st.editAvatar
						botAvatarLive(c.Key("ed-hdr-av"), p, &edAv, st.editColor, selBot.Slug, 24, a.botMoodOf(selBot), "ed", true)
						d6H3(c, p, T("settings.bots.editHeading", "Edit {{bot}} (@{{slug}})", "bot", selBot.Name, "slug", selBot.Slug))
					})
					ui.Row(c).Gap(6).Children(func() {
						if d6SmButton(c.Key("ed-dm"), p, btnOutline, T("settings.bots.openDM", "Open 1:1 DM"), false).Clicked() {
							a.openBotDM(selBot.ID)
						}
						if !selBot.IsDefault {
							if d6SmButton(c.Key("ed-del"), p, btnOutline, T("settings.bots.deleteBot", "Delete Bot"), st.busy).Clicked() {
								st.del.ask(*selBot)
							}
						}
					})
				})

				ui.Column(c).Margin(10, 0, 0, 0).Gap(10).Children(func() {
					botAvatarPicker(c, p, "ed-picker-"+selBot.ID, a.botPicPick, &st.editPicker, &st.editAvatar, &st.editColor, selBot.Slug)
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						g3ShellInput(c.Key("ed-name"), p, &st.editName, T("settings.bots.name", "Name")).Width(180)
						g3ShellInput(c.Key("ed-desc"), p, &st.editDesc, T("settings.bots.description", "Description")).Grow(1).MinWidth(180)
					})
					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, T("settings.bots.model", "Model:")).FontSize(textXs).TextColor(p.MutedForeground)
						ui.Column(c).Width(240).Children(func() {
							if v, ok := a.sw.sSelect(c, p, "bot-model-"+selBot.ID, st.editModel, modelOpts); ok {
								st.editModel = v
							}
						})
						ui.Text(c, T("settings.bots.dailyBudget", "Daily $:")).FontSize(textXs).TextColor(p.MutedForeground).Margin(0, 0, 0, 6)
						g3ShellInput(c.Key("ed-budget"), p, &st.editBudget, T("settings.bots.noLimit", "No limit")).Width(92)
					})

					if d6SwitchRow(c.Key("ed-enabled"), p, T("settings.bots.enabled", "Enabled"), T("settings.bots.enabledHint", "Disabled bots do not answer mentions or join rooms."), st.editEnabled) {
						st.editEnabled = !st.editEnabled
					}
					if d6SwitchRow(c.Key("ed-proactive"), p, T("settings.bots.proactive", "Proactive"), T("settings.bots.proactiveHint", "Allow this bot to run scheduled check-ins and background tasks."), st.editProactive) {
						st.editProactive = !st.editProactive
					}

					ui.Row(c).Justify(ui.End).Children(func() {
						if d6SmButton(c.Key("ed-save"), p, btnPrimary, T("settings.bots.saveProfile", "Save Profile"), st.busy).Clicked() {
							a.botsSaveProfile(st, selBot.ID)
						}
					})
				})

				// SOUL.md editor
				ui.Column(c).Margin(12, 0, 0, 0).Gap(6.5).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						d6H3(c, p, "SOUL.md")
						d6Xs(c, p, selBot.SoulPath)
					})
					ui.Box(c).FillWidth().Radius(radiusMd).Border(1, p.Border).Background(p.Background).Padding(6, 8).Children(func() {
						ui.TextAreaBase(c.Key("ed-soul-"+selBot.ID), &st.soulDraft).Lines(5, 14).MinHeight(110).FillWidth().
							ReadOnly(!st.soulReady()).FontSize(textXs).TextColor(p.Foreground).Placeholder(T("settings.bots.soulPlaceholder", "Define this bot's persona, role, strengths, and boundaries…"))
					})
					ui.Row(c).Justify(ui.End).Children(func() {
						if a.client != nil && !st.soulLoading && !st.soulReady() {
							if d6SmButton(c.Key("ed-soul-retry"), p, btnOutline, T("common.retry", "Retry"), false).Clicked() {
								st.err = ""
								a.botsLoadSoul(st, selBot.ID)
							}
							return
						}
						if d6SmButton(c.Key("ed-soul-save"), p, btnPrimary, T("settings.bots.saveSoul", "Save SOUL.md"), st.busy || !st.soulReady()).Clicked() {
							a.botsSaveSoul(st, selBot.ID)
						}
					})
				})

				a.botsUserSection(c, p, st, selBot)

				// Its own routines and memory
				a.botsRoutinesSection(c, p, st, selBot)
				a.botsMemorySection(c, p, st, selBot)

				// Chats that belong to this bot (one conversation everywhere)
				a.botsChannelSection(c, p, st, selBot)

				// Group Chat Memberships for this bot
				a.botsGroupSection(c, p, st, selBot)
			})
		}

		// Card 4: Collaborative Bot Rooms
		a.botsRoomsCard(c, p, st)

		a.botDeleteDialog(c, p, "bots-del", &st.del, func(id string) { a.botsDelete(st, id) })
		if st.rt != nil {
			a.cronEditDialog(c, p, st.rt)
			a.cronDeleteDialog(c, p, st.rt)
		}
		if st.mem != nil {
			a.botsMemoryNoteDialog(c, p, st.mem)
		}
	})
}

// botDeleteConfirm is one window's "Delete {{bot}}?" alert: the editor's
// Delete Bot button and the bot rows' Delete and context menus ask it.
type botDeleteConfirm struct {
	id   string // the bot asked about; "" once answered
	name string // kept for the title while the alert fades out
	pres presence
}

func (d *botDeleteConfirm) ask(b api.BotProfile) {
	if b.IsDefault || b.ID == "" {
		return
	}
	d.id, d.name = b.ID, b.Name
}

// botDeleteDialog draws d's alert; Delete runs del with the bot's id.
func (a *App) botDeleteDialog(c *ui.Context, p *theme.Palette, key string, d *botDeleteConfirm, del func(id string)) {
	T := i18n.T
	g3AlertDialog(c, p, key, &d.pres, d.id != "", func() { d.id = "" },
		T("settings.bots.deleteConfirmTitle", "Delete {{bot}}?", "bot", d.name),
		T("settings.bots.deleteConfirmDesc", "It leaves its rooms and group chats. Its 1:1 chat stays in your threads."),
		func() {
			if g3AlertButton(c, p, false, T("common.cancel", "Cancel")).Clicked() {
				d.id = ""
			}
			if g3AlertButton(c, p, true, T("common.delete", "Delete")).Clicked() && d.id != "" {
				id := d.id
				d.id = ""
				del(id)
			}
		})
}

// botsChannelSection lists the chats that belong to the bot: their messages
// continue the bot's DM thread, so the user keeps one conversation with it
// in the app and in Telegram/Discord/Feishu/Lark/WeChat (X: Ari_Yin_).
func (a *App) botsChannelSection(c *ui.Context, p *theme.Palette, st *botsSettingsState, bot *api.BotProfile) {
	T := i18n.T
	owner := map[string]string{} // platform:chatId → bot name
	for _, b := range a.bots.channelBindings {
		for i := range a.bots.bots {
			if a.bots.bots[i].ID == b.BotID {
				owner[b.Platform+":"+b.ChatID] = a.bots.bots[i].Name
			}
		}
	}
	mine := map[string]bool{}
	for _, b := range bot.Channels {
		mine[b.Platform+":"+b.ChatID] = true
	}
	chats, others := a.botPluginChats(bot)
	ui.Column(c.Key("bot-chans-"+bot.ID)).Margin(12, 0, 0, 0).Gap(8).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			d6H3(c, p, T("settings.bots.channels", "Channels"))
			d6Xs(c, p, T("settings.bots.channelsHint", "Chats here continue this bot's conversation in Alma — one context everywhere."))
			if len(chats)+len(others) > 0 {
				d6Xs(c, p, T("settings.bots.pluginChatsHint", "A plugin's chats keep a conversation of their own with it."))
			}
		})
		for _, b := range bot.Channels {
			ch := b
			name := ch.Name
			if name == "" {
				name = ch.ChatID
			}
			ui.Row(c.Key("chan-"+ch.Platform+":"+ch.ChatID)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).
				Padding(5, 8).Radius(radiusMd).Background(p.Muted.Alpha(.35)).Children(func() {
				d6Sm(c, p, fmt.Sprintf("[%s] %s", botPlatformLabel(ch.Platform), name))
				if d6SmButton(c.Key("chan-unbind-"+ch.Platform+":"+ch.ChatID), p, btnOutline, T("settings.bots.unbind", "Unbind"), st.busy).Clicked() {
					a.botsUnbindChannel(st, bot.ID, ch.Platform, ch.ChatID)
				}
			})
		}
		for _, m := range chats {
			channel, chat := chStr(m, "channel"), chStr(m, "chat")
			ui.Row(c.Key("chan-"+channel+":"+chat)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).
				Padding(5, 8).Radius(radiusMd).Background(p.Muted.Alpha(.35)).Children(func() {
				d6Sm(c, p, chPluginLabel(m))
				if !bot.IsDefault && d6SmButton(c.Key("chan-unbind-"+channel+":"+chat), p, btnOutline, T("settings.bots.unbind", "Unbind"), st.busy).Clicked() {
					chPluginSet(&a.sw, channel, chat, func(m map[string]any) { delete(m, "bot") })
				}
			})
		}
		var avail []api.GroupTarget
		for _, t := range a.bots.groupTargets {
			if t.TargetKind == "team_channel" || t.Platform == "team" || mine[t.Platform+":"+t.TargetID] {
				continue
			}
			avail = append(avail, t)
		}
		if len(avail)+len(others) > 0 {
			ui.Row(c).Gap(6).Wrap().Children(func() {
				for _, m := range others {
					channel, chat := chStr(m, "channel"), chStr(m, "chat")
					label := "+ " + chPluginLabel(m)
					for i := range a.bots.bots {
						if b := &a.bots.bots[i]; b.ID == chStr(m, "bot") || b.IsDefault && chStr(m, "bot") == "" {
							label += " · " + b.Name
						}
					}
					if d6SmButton(c.Key("chan-bind-"+channel+":"+chat), p, btnOutline, label, st.busy).Clicked() {
						chPluginSet(&a.sw, channel, chat, func(m map[string]any) { m["bot"] = bot.ID })
					}
				}
				for _, t := range avail {
					tgt := t
					key := tgt.Platform + ":" + tgt.TargetID
					label := fmt.Sprintf("+ [%s] %s", botPlatformLabel(tgt.Platform), tgt.TargetName)
					if o := owner[key]; o != "" {
						label += " · " + o
					}
					if d6SmButton(c.Key("chan-bind-"+key), p, btnOutline, label, st.busy).Clicked() {
						a.botsBindChannel(st, bot.ID, tgt.Platform, tgt.TargetID, tgt.TargetName)
					}
				}
			})
		} else if len(bot.Channels)+len(chats) == 0 {
			d6Xs(c, p, T("settings.bots.noChannels", "No chats yet — message the Telegram, Discord, Feishu or WeChat bot first."))
		}
		if !st.chanManualOpen {
			ui.Row(c).Justify(ui.Start).Children(func() {
				if d6SmButton(c.Key("chan-manual"), p, btnGhost, T("settings.bots.bindById", "Add by chat ID…"), st.busy).Clicked() {
					st.chanManualOpen = true
				}
			})
			return
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			plat := st.chanPlatform
			if plat == "" {
				plat = "feishu"
			}
			ui.Column(c).Width(110).Children(func() {
				opts := []selOpt{}
				for _, pl := range []string{"telegram", "discord", "feishu", "lark", "weixin"} {
					opts = append(opts, selOpt{value: pl, label: botPlatformLabel(pl)})
				}
				if v, ok := a.sw.sSelect(c, p, "chan-plat-"+bot.ID, plat, opts); ok {
					st.chanPlatform = v
				}
			})
			g3ShellInput(c.Key("chan-id"), p, &st.chanChatID, T("settings.bots.chatIdPlaceholder", "Chat ID")).Width(190)
			g3ShellInput(c.Key("chan-name"), p, &st.chanName, T("settings.bots.groupLabelPlaceholder", "Label (optional)")).Grow(1).MinWidth(110)
			if d6SmButton(c.Key("chan-add"), p, btnOutline, T("settings.bots.bind", "Bind"), st.busy || strings.TrimSpace(st.chanChatID) == "").Clicked() {
				a.botsBindChannel(st, bot.ID, plat, strings.TrimSpace(st.chanChatID), strings.TrimSpace(st.chanName))
				st.chanChatID, st.chanName = "", ""
			}
		})
	})
}

// botPluginChats splits the allowed chats of plugin channels into those bot
// answers in and the others. A chat nobody was picked for is the default
// bot's.
func (a *App) botPluginChats(bot *api.BotProfile) (its, others []map[string]any) {
	for _, m := range chPluginChats(&a.sw) {
		if id := chStr(m, "bot"); id == bot.ID || id == "" && bot.IsDefault {
			its = append(its, m)
		} else {
			others = append(others, m)
		}
	}
	return its, others
}

// chPluginLabel names an allowed chat: "[QQ] Reading club".
func chPluginLabel(m map[string]any) string {
	return fmt.Sprintf("[%s] %s", cmp.Or(chStr(m, "channelName"), chStr(m, "channel")), cmp.Or(chStr(m, "name"), chStr(m, "chat")))
}

func (a *App) botsBindChannel(st *botsSettingsState, botID, platform, chatID, name string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		_, err := a.client.BindBotChannel(a.ctx, botID, platform, chatID, name)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgBound", "Chat bound")
			a.botsChanged()
		})
	}()
}

func (a *App) botsUnbindChannel(st *botsSettingsState, botID, platform, chatID string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.UnbindBotChannel(a.ctx, botID, platform, chatID)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgUnbound", "Chat unbound")
			a.botsChanged()
		})
	}()
}

func (a *App) botsGroupSection(c *ui.Context, p *theme.Palette, st *botsSettingsState, bot *api.BotProfile) {
	T := i18n.T
	modeOpts := []selOpt{
		{value: "on_mention", label: botGroupModeLabel("on_mention")},
		{value: "active", label: botGroupModeLabel("active")},
		{value: "silent", label: botGroupModeLabel("silent")},
	}
	platOpts := []selOpt{
		{value: "telegram", label: botPlatformLabel("telegram")},
		{value: "discord", label: botPlatformLabel("discord")},
		{value: "feishu", label: botPlatformLabel("feishu")},
		{value: "lark", label: botPlatformLabel("lark")},
		{value: "weixin", label: botPlatformLabel("weixin")},
	}

	ui.Column(c.Key("bot-groups-"+bot.ID)).Margin(12, 0, 0, 0).Gap(8).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				d6H3(c, p, T("settings.bots.groupChats", "Group Chats (Team Channels & External Groups)"))
				d6Xs(c, p, T("settings.bots.groupChatsHint", "Let this bot join Alma Team channels or Telegram/Discord/Feishu/Lark/WeChat groups."))
			})
			ui.Column(c).Width(185).Shrink(0).Children(func() {
				if v, ok := a.sw.sSelect(c, p, "grp-mode-"+bot.ID, st.groupMode, modeOpts); ok {
					st.groupMode = v
				}
			})
		})

		// Current memberships
		if len(bot.Groups) > 0 {
			for _, g := range bot.Groups {
				mem := g
				name := mem.TargetID
				if mem.TargetName != nil && *mem.TargetName != "" {
					name = *mem.TargetName
				}
				ui.Row(c.Key("gmem-"+mem.ID)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).
					Padding(5, 8).Radius(radiusMd).Background(p.Muted.Alpha(.35)).Children(func() {
					d6Sm(c, p, fmt.Sprintf("[%s] %s · %s", botPlatformLabel(mem.Platform), name, botGroupModeLabel(mem.Mode)))
					if d6SmButton(c.Key("gleave-"+mem.ID), p, btnOutline, T("settings.bots.leave", "Leave"), st.busy).Clicked() {
						a.botsLeaveGroup(st, bot.ID, mem.ID)
					}
				})
			}
		} else {
			d6Xs(c, p, T("settings.bots.noGroups", "Not joined to any group chats yet."))
		}

		// Discoverable targets (Team channels & known external groups)
		if len(a.bots.groupTargets) > 0 {
			joined := map[string]bool{}
			for _, g := range bot.Groups {
				joined[g.Platform+":"+g.TargetID] = true
			}
			ui.Column(c).Gap(4).Children(func() {
				d6Xs(c, p, T("settings.bots.availableGroups", "Available channels & groups:"))
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for _, t := range a.bots.groupTargets {
						tgt := t
						key := tgt.Platform + ":" + tgt.TargetID
						if joined[key] {
							continue
						}
						if d6SmButton(c.Key("gjoin-"+key), p, btnOutline, fmt.Sprintf("+ [%s] %s", botPlatformLabel(tgt.Platform), tgt.TargetName), st.busy).Clicked() {
							a.botsJoinGroup(st, bot.ID, map[string]any{
								"targetKind": tgt.TargetKind,
								"platform":   tgt.Platform,
								"targetId":   tgt.TargetID,
								"targetName": tgt.TargetName,
								"mode":       st.groupMode,
							})
						}
					}
				})
			})
		}

		// Manual external group entry
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Column(c).Width(110).Children(func() {
				if v, ok := a.sw.sSelect(c, p, "grp-plat-"+bot.ID, st.manualPlatform, platOpts); ok {
					st.manualPlatform = v
				}
			})
			g3ShellInput(c.Key("grp-tid"), p, &st.manualTargetID, T("settings.bots.externalGroupIdPlaceholder", "External group chat ID")).Width(190)
			g3ShellInput(c.Key("grp-tname"), p, &st.manualGroupName, T("settings.bots.groupLabelPlaceholder", "Label (optional)")).Grow(1).MinWidth(110)
			if d6SmButton(c.Key("grp-add"), p, btnOutline, T("settings.bots.joinGroup", "Join Group"), st.busy || strings.TrimSpace(st.manualTargetID) == "").Clicked() {
				a.botsJoinGroup(st, bot.ID, map[string]any{
					"targetKind": "external_group",
					"platform":   st.manualPlatform,
					"targetId":   strings.TrimSpace(st.manualTargetID),
					"targetName": strings.TrimSpace(st.manualGroupName),
					"mode":       st.groupMode,
				})
				st.manualTargetID = ""
				st.manualGroupName = ""
			}
		})
	})
}

func (a *App) botsRoomsCard(c *ui.Context, p *theme.Palette, st *botsSettingsState) {
	T := i18n.T
	a2Card("settings-bots-rooms", c.Key("bots-rooms"), p, func() {
		ui.Column(c).Gap(3.25).Children(func() {
			sH3(c, p, T("settings.bots.roomsHeading", "Collaborative Bot Rooms"), 0)
			d6Xs(c, p, T("settings.bots.roomsIntro", "Shared group rooms where multiple bots plan goals, debate, and execute tasks in parallel."))
		})

		// Existing rooms
		if len(a.bots.rooms) > 0 {
			d6Divided(c, p, len(a.bots.rooms), func(i int, first bool) {
				r := a.bots.rooms[i]
				row := ui.Row(c.Key("room-row-"+r.ThreadID)).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Padding(8, 0)
				if !first {
					row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
				}
				row.Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						d6Sm(c, p, "# "+r.Title)
						var names []string
						for _, m := range r.Members {
							names = append(names, "@"+m.Slug)
						}
						sub := strings.Join(names, ", ")
						if r.Paused {
							sub += " · " + T("settings.bots.paused", "Paused")
						}
						d6Xs(c, p, sub)
					})
					ui.Row(c).Gap(6).Shrink(0).Children(func() {
						tid := r.ThreadID
						if d6SmButton(c.Key("room-open-"+tid), p, btnOutline, T("settings.bots.open", "Open"), false).Clicked() {
							a.d6OpenThread(tid)
						}
						if d6SmButton(c.Key("room-del-"+tid), p, btnOutline, T("settings.bots.delete", "Delete"), st.busy).Clicked() {
							a.botsDeleteRoom(st, tid)
						}
					})
				})
			})
		} else {
			d6Xs(c, p, T("settings.bots.noRooms", "No Bot Rooms yet.")).Margin(8, 0, 0, 0)
		}

		// Create room form
		ui.Column(c).Margin(12, 0, 0, 0).Gap(8).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Children(func() {
			d6H3(c, p, T("settings.bots.newRoom", "New Bot Room"))
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				g3ShellInput(c.Key("nr-title"), p, &st.roomTitle, T("settings.bots.roomTitlePlaceholder", "Room title (e.g. Launch Squad)")).Width(220)
				ui.Text(c, T("settings.bots.budget", "Budget $:")).FontSize(textXs).TextColor(p.MutedForeground)
				g3ShellInput(c.Key("nr-budget"), p, &st.roomBudget, T("settings.bots.none", "None")).Width(68)
			})
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, T("settings.bots.members", "Members:")).FontSize(textXs).TextColor(p.MutedForeground)
				for _, b := range a.bots.bots {
					if !b.Enabled {
						continue
					}
					bid := b.ID
					checked := st.roomMembers[bid]
					lbl := b.Name
					if checked {
						lbl = "✓ " + lbl
					}
					v := btnOutline
					if checked {
						v = btnPrimary
					}
					if botChipButton(c.Key("nr-mem-"+bid), p, v, b.Avatar, b.Color, b.Slug, lbl, false).Clicked() {
						st.roomMembers[bid] = !checked
					}
				}
			})
			ui.Row(c).Justify(ui.End).Children(func() {
				if d6SmButton(c.Key("nr-create"), p, btnPrimary, T("settings.bots.createRoom", "Create Room"), st.busy || strings.TrimSpace(st.roomTitle) == "").Clicked() {
					a.botsCreateRoom(st)
				}
			})
		})
	})
}

func (a *App) botsCreateFromTemplate(st *botsSettingsState, templateID string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		b, err := a.client.CreateBotFromTemplate(a.ctx, templateID)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			a.botPut(b)
			st.selectedBotID = b.ID
			st.loadedBotID = ""
			st.msg = i18n.T("settings.bots.msgCreated", "Created bot {{name}}", "name", b.Name)
			a.botsChanged()
		})
	}()
}

func (a *App) botsCreateCustom(st *botsSettingsState) {
	if a.client == nil {
		return
	}
	body := map[string]any{
		"name":        strings.TrimSpace(st.newName),
		"avatar":      strings.TrimSpace(st.newAvatar),
		"description": strings.TrimSpace(st.newDesc),
	}
	if strings.TrimSpace(st.newColor) != "" {
		body["color"] = strings.TrimSpace(st.newColor)
	}
	if strings.TrimSpace(st.newModel) != "" {
		body["model"] = strings.TrimSpace(st.newModel)
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		b, err := a.client.CreateBot(a.ctx, body)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.newName, st.newAvatar, st.newColor, st.newDesc = "", "", "", ""
			st.newPickerOpen = false
			st.newPicker = botAvatarPickerState{}
			a.botPut(b)
			st.selectedBotID = b.ID
			st.loadedBotID = ""
			st.msg = i18n.T("settings.bots.msgCreated", "Created bot {{name}}", "name", b.Name)
			a.botsChanged()
		})
	}()
}

func (a *App) botsSaveProfile(st *botsSettingsState, botID string) {
	if a.client == nil {
		return
	}
	patch := map[string]any{
		"name":        strings.TrimSpace(st.editName),
		"avatar":      strings.TrimSpace(st.editAvatar),
		"color":       strings.TrimSpace(st.editColor),
		"description": strings.TrimSpace(st.editDesc),
		"enabled":     st.editEnabled,
		"proactive":   st.editProactive,
	}
	if strings.TrimSpace(st.editModel) == "" {
		patch["model"] = nil
	} else {
		patch["model"] = strings.TrimSpace(st.editModel)
	}
	if strings.TrimSpace(st.editBudget) == "" {
		patch["dailyBudgetUsd"] = nil
	} else if v, err := strconv.ParseFloat(strings.TrimSpace(st.editBudget), 64); err == nil && v >= 0 {
		patch["dailyBudgetUsd"] = v
	}
	sent := st.edit()
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		b, err := a.client.UpdateBot(a.ctx, botID, patch)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgSavedProfile", "Saved bot profile")
			// The fields show what the server kept, unless they were changed
			// again meanwhile. They never go back to the list: it is the old
			// one until it is read again, and the next Save would write it
			// back (Discord: Ringe).
			untouched := st.edit() == sent
			if old := a.botByID(botID); old != nil {
				untouched = untouched || st.edit() == botEditOf(old) // left and picked again
			}
			a.botPut(b)
			if st.selectedBotID == botID && st.loadedBotID == botID && untouched && b.ID == botID {
				st.fill(botEditOf(b))
			}
			a.botsChanged()
		})
	}()
}

func (a *App) botsSaveSoul(st *botsSettingsState, botID string) {
	if a.client == nil {
		return
	}
	content := st.soulDraft
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.UpdateBotSoul(a.ctx, botID, content)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgSavedSoul", "Saved SOUL.md")
			a.botsChanged()
		})
	}()
}

func (a *App) botsDelete(st *botsSettingsState, botID string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.DeleteBot(a.ctx, botID)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			a.botDrop(botID)
			st.selectedBotID = ""
			st.loadedBotID = ""
			st.msg = i18n.T("settings.bots.msgDeleted", "Deleted bot")
			a.botsChanged()
		})
	}()
}

func (a *App) botsDecideProposal(st *botsSettingsState, proposalID, decision string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.DecideBotProposal(a.ctx, proposalID, decision)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			if decision == "approve" {
				st.msg = i18n.T("settings.bots.msgProposalApproved", "Proposal approved")
			} else {
				st.msg = i18n.T("settings.bots.msgProposalDismissed", "Proposal dismissed")
			}
			a.botsChanged()
		})
	}()
}

func (a *App) botsJoinGroup(st *botsSettingsState, botID string, body map[string]any) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		_, err := a.client.JoinBotGroup(a.ctx, botID, body)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgJoinedGroup", "Bot joined group chat")
			a.botsChanged()
		})
	}()
}

func (a *App) botsLeaveGroup(st *botsSettingsState, botID, membershipID string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.LeaveBotGroup(a.ctx, botID, membershipID)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgLeftGroup", "Bot left group chat")
			a.botsChanged()
		})
	}()
}

func (a *App) botsCreateRoom(st *botsSettingsState) {
	if a.client == nil {
		return
	}
	var members []string
	for id, on := range st.roomMembers {
		if on {
			members = append(members, id)
		}
	}
	if len(members) == 0 {
		st.err = i18n.T("settings.bots.errPickMember", "Pick at least one bot member")
		return
	}
	body := map[string]any{
		"title":        strings.TrimSpace(st.roomTitle),
		"memberBotIds": members,
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(st.roomBudget), 64); err == nil && v >= 0 {
		body["budgetUsd"] = v
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		room, err := a.client.CreateRoom(a.ctx, body)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.roomTitle = ""
			a.fetchThreads()
			a.botsChanged()
			a.d6OpenThread(room.ThreadID)
		})
	}()
}

func (a *App) botsDeleteRoom(st *botsSettingsState, threadID string) {
	if a.client == nil {
		return
	}
	st.busy, st.err, st.msg = true, "", ""
	go func() {
		err := a.client.DeleteRoom(a.ctx, threadID, false)
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.msg = i18n.T("settings.bots.msgDeletedRoom", "Deleted room")
			a.botsChanged()
		})
	}()
}

func botTemplateLabel(t api.BotTemplate) string {
	return i18n.T("settings.bots.templates."+t.ID, t.Name)
}

func botGroupModeLabel(mode string) string {
	switch mode {
	case "on_mention":
		return i18n.T("settings.bots.groupMode.on_mention", "On @mention")
	case "active":
		return i18n.T("settings.bots.groupMode.active", "Active (all messages)")
	case "silent":
		return i18n.T("settings.bots.groupMode.silent", "Silent (observe)")
	default:
		return mode
	}
}

func botPlatformLabel(platform string) string {
	switch platform {
	case "telegram":
		return i18n.T("settings.bots.platform.telegram", "Telegram")
	case "discord":
		return i18n.T("settings.bots.platform.discord", "Discord")
	case "feishu":
		return i18n.T("settings.bots.platform.feishu", "Feishu")
	case "lark":
		return i18n.T("settings.bots.platform.lark", "Lark")
	case "weixin":
		return i18n.T("settings.bots.platform.weixin", "WeChat")
	case "team":
		return i18n.T("settings.bots.platform.team", "Team")
	default:
		return platform
	}
}

func botGoalStatusLabel(status string) string {
	switch status {
	case "planning":
		return i18n.T("bots.goal.status.planning", "Planning")
	case "awaiting_plan_ok":
		return i18n.T("bots.goal.status.awaiting_plan_ok", "Awaiting approval")
	case "executing":
		return i18n.T("bots.goal.status.executing", "Executing")
	case "review":
		return i18n.T("bots.goal.status.review", "In review")
	case "done":
		return i18n.T("bots.goal.status.done", "Done")
	case "cancelled":
		return i18n.T("bots.goal.status.cancelled", "Cancelled")
	default:
		return status
	}
}

func botTaskStatusLabel(status string) string {
	switch status {
	case "todo":
		return i18n.T("bots.goal.taskStatus.todo", "To do")
	case "running":
		return i18n.T("bots.goal.taskStatus.running", "Running")
	case "waiting_approval":
		return i18n.T("bots.goal.taskStatus.waiting_approval", "Waiting approval")
	case "review":
		return i18n.T("bots.goal.taskStatus.review", "In review")
	case "done":
		return i18n.T("bots.goal.taskStatus.done", "Done")
	case "failed":
		return i18n.T("bots.goal.taskStatus.failed", "Failed")
	case "blocked":
		return i18n.T("bots.goal.taskStatus.blocked", "Blocked")
	default:
		return status
	}
}

// botsQualifyModel is a bot model saved by its bare id (before the editor
// saved "providerId:modelId") as the one model it names, so the picker
// shows it and the next save stores it whole; else model as it is.
func botsQualifyModel(models []api.Model, model string) string {
	if model == "" {
		return model
	}
	var hit string
	for _, m := range models {
		full := m.ProviderID + ":" + m.ID
		if full == model {
			return model
		}
		if m.ID == model {
			if hit != "" {
				return model // more than one provider has it
			}
			hit = full
		}
	}
	if hit != "" {
		return hit
	}
	return model
}
