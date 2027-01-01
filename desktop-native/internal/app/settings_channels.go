package app

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ChannelsSettings.tsx: a six-column TabsList (Telegram, Discord, 飞书,
// Lark, WeChat, Email) over each platform's settings. Telegram and
// Discord live here with the pieces they share (the default-model
// combobox, ID chips, ChannelWorkspaceBindings); Feishu/Lark and WeChat
// are in settings_channels_qr.go, Email in settings_channels_email.go.

func init() {
	settingsPages["channels"] = (*App).settingsChannels
}

// chState is the Channels section's own state.
type chState struct {
	tab string

	showToken map[string]bool   // per section
	idInput   map[string]string // per list key

	// Telegram
	tgTesting       bool
	tgTestOK        bool
	tgTestMsg       string
	tgDetecting     bool
	tgDetectMsg     string
	tgDetected      []api.CHTelegramUser
	scanStatus      string // "", "scanning", "confirm", "clearing"
	scanCount       int
	cleanupMsg      string
	pattern         string
	patternDeleting bool

	// the default-model combobox
	modelsAsked bool
	models      []chModelOpt
	picks       map[string]*chModelPick

	// ChannelWorkspaceBindings
	wsAsked    bool
	workspaces []api.WSWorkspace
	binds      map[string]*chBindState

	fs map[string]*chFeishuState
	wx chWeixinState
	rf chRaftState
	dt chDingtalkState
	em chEmailState
	pc chPluginState
}

func (st *chState) pick(key string) *chModelPick {
	if st.picks == nil {
		st.picks = map[string]*chModelPick{}
	}
	if st.picks[key] == nil {
		st.picks[key] = &chModelPick{}
	}
	return st.picks[key]
}

func (st *chState) bind(key string) *chBindState {
	if st.binds == nil {
		st.binds = map[string]*chBindState{}
	}
	if st.binds[key] == nil {
		st.binds[key] = &chBindState{}
	}
	return st.binds[key]
}

// chDefaults is each section's fallback object (settings.x || {...}).
var chDefaults = map[string]map[string]any{
	"telegram": {"enabled": false, "botToken": "", "allowedUserIds": []any{}, "defaultModel": ""},
	"discord":  {"enabled": false, "botToken": "", "allowedGuildIds": []any{}, "allowedChannelIds": []any{}, "defaultModel": ""},
	"feishu":   {"enabled": false, "defaultModel": "", "replyInThread": false, "allowlistOnly": false, "allowedUserIds": []any{}, "allowedChatIds": []any{}, "noMentionChatIds": []any{}},
	"lark":     {"enabled": false, "defaultModel": "", "replyInThread": false, "allowlistOnly": false, "allowedUserIds": []any{}, "allowedChatIds": []any{}, "noMentionChatIds": []any{}},
	"weixin":   {"enabled": false, "defaultModel": ""},
	"raft":     {"enabled": false, "credential": "", "defaultModel": ""},
	"dingtalk": {"enabled": false, "clientId": "", "clientSecret": "", "defaultModel": "", "allowlistOnly": false, "allowedUserIds": []any{}, "allowedChatIds": []any{}},

	"pluginChannels": {"chats": []any{}},
}

// chStrList is an ID list as the TSX normalises it: an array, or a JSON
// string holding one, else empty.
func chStrList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			} else if e != nil {
				out = append(out, fmt.Sprint(e))
			}
		}
	case []string:
		out = append(out, x...)
	case string:
		var arr []any
		if json.Unmarshal([]byte(x), &arr) == nil {
			return chStrList(arr)
		}
	}
	return out
}

func chAnyList(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// chUpdate is update<X>({key: v}): onUpdate({x: {...x, key: v}}), the
// section written whole.
func chUpdate(s *settingsWindow, section, key string, v any) {
	m := map[string]any{}
	if cur, ok := s.get(section).(map[string]any); ok {
		for k, e := range cur {
			m[k] = deepCopy(e)
		}
	} else {
		for k, e := range chDefaults[section] {
			m[k] = deepCopy(e)
		}
	}
	switch section {
	case "telegram":
		m["allowedUserIds"] = chAnyList(chStrList(m["allowedUserIds"]))
	case "discord":
		m["allowedGuildIds"] = chAnyList(chStrList(m["allowedGuildIds"]))
		m["allowedChannelIds"] = chAnyList(chStrList(m["allowedChannelIds"]))
	case "feishu", "lark":
		m["allowedUserIds"] = chAnyList(chStrList(m["allowedUserIds"]))
		m["allowedChatIds"] = chAnyList(chStrList(m["allowedChatIds"]))
		m["noMentionChatIds"] = chAnyList(chStrList(m["noMentionChatIds"]))
	case "dingtalk":
		m["allowedUserIds"] = chAnyList(chStrList(m["allowedUserIds"]))
		m["allowedChatIds"] = chAnyList(chStrList(m["allowedChatIds"]))
	}
	m[key] = v
	s.set(section, m)
}

func (a *App) settingsChannels(c *ui.Context, p *theme.Palette) {
	st := pageState[chState](&a.sw, "channels")
	if st.tab == "" {
		st.tab = "telegram"
	}
	a.chPluginPoll(c, st)
	a.w7ChFrame(st) // w7_reentry.go: a switched-to tab mounts afresh
	sgStack(c, func() {
		sgBlock(c, func() { chTabsList(c, p, st, chTabsNow(&a.sw, st)) })
		sgStack(c.Key("ch-"+st.tab), func() {
			switch st.tab {
			case "telegram":
				a.chTelegram(c, p, st)
			case "discord":
				a.chDiscord(c, p, st)
			case "feishu", "lark":
				a.chFeishu(c, p, st, st.tab)
			case "weixin":
				a.chWeixin(c, p, st)
			case "dingtalk":
				a.chDingtalk(c, p, st)
			case "raft":
				a.chRaft(c, p, st)
			case "email":
				a.chEmail(c, p, st)
			case chPluginTab:
				a.chPlugins(c, p, st)
			}
		})
	})
}

var chTabs = []chTab{
	{"telegram", "Telegram"}, {"discord", "Discord"}, {"feishu", "Feishu"},
	{"lark", "Lark"}, {"dingtalk", "DingTalk"}, {"weixin", "WeChat"}, {"raft", "Raft"}, {"email", "Email"},
}

type chTabBgKey struct{}

// chTabsList is the apps to set up, one segment each.
func chTabsList(c *ui.Context, p *theme.Palette, st *chState, tabs []chTab) {
	if z6rChTabs(c, st, tabs) { // z6: the retro tab strip (z6r_chrome.go)
		return
	}
	ui.Row(c).Height(32.5).Padding(sgTextY).Radius(7.375).Background(p.Muted).Children(func() {
		for _, t := range tabs {
			active := st.tab == t.id
			b := ui.ButtonBase(c.Key("tab-" + t.id)).Grow(1).Basis(0).Height(26).Radius(radiusSm).
				Justify(ui.Center).AlignItems(ui.Center).Label(t.label).Role(ui.RoleTab)
			fg := p.MutedForeground
			v := float32(0)
			if active {
				v = 1
				fg = ui.RGBA(26, 26, 26, 1)
				if p.Dark {
					fg = p.Foreground
				}
			}
			v = fadeValue(b, chTabBgKey{}, v, hoverDuration)
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			if v > 0 {
				b.Background(p.Background.Alpha(v)).
					Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.08*v))
			}
			b.Children(func() {
				ui.Text(c, t.label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(fg).MaxLines(1)
			})
			if b.Clicked() {
				st.tab = t.id
			}
		}
	})
}

// ---- shared pieces ----

// chLinkText is a link among a RichText's words.
func chLinkText(c *ui.Context, p *theme.Palette, label, url string) {
	l := ui.Text(c, label).TextColor(p.Primary).Cursor(ui.CursorPointer)
	if l.Hovered() {
		l.Underline()
	}
	if l.Clicked() {
		openExternal(url)
	}
}

// ---- Telegram ----

func (a *App) chTelegram(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := i18n.T
	on := s.on("telegram.enabled")
	token := s.str("telegram.botToken")
	sGroup(c.Key("tg-bot"), p, "", func() {
		if chBotRow(c, p, chBot{mark: chBrandTelegram, name: chBotName("Telegram"), desc: chBotDesc("Telegram"), on: on}) {
			chUpdate(s, "telegram", "enabled", !on)
		}
		if on {
			spec := sRowSpec{title: T("settings.telegram.botToken", "Bot token"), desc: T("settings.telegram.getTokenFrom", "Get one from"),
				link: "https://t.me/BotFather", linkText: "@BotFather"}
			chTested(c, &spec, st.tgTestMsg, st.tgTestOK)
			a.chSecretRow(c, p, st, "telegram", "botToken", "123456:ABC-DEF…", spec, func() {
				if wsButton(c.Key("test"), p, btnOutline, nil, sgTight, T("settings.telegram.sendTestMessage", "Test"), swControlH, token == "" || st.tgTesting, st.tgTesting).Clicked() {
					a.chTestTelegram(st, token, chStrList(s.get("telegram.allowedUserIds")))
				}
			})
			a.chModelRow(c, p, st, "telegram")
		}
		a.chShowInList(c, p)
	})
	if !on {
		return
	}
	chAccess(c, p, func() {
		a.chIDList(c, p, st, "telegram", "allowedUserIds", T("settings.telegram.allowedUserIds", "Allowed users"),
			T("settings.telegram.allowedUserIdsDescription", "Empty lets everyone in. In a group, everyone can talk to it once one of them has invited or mentioned it"),
			T("settings.telegram.userIdPlaceholder", "User ID"), func() {
				if wsButton(c.Key("detect"), p, btnOutline, nil, sgTight, T("settings.telegram.detect", "Detect"), swControlH, token == "" || st.tgDetecting, st.tgDetecting).Clicked() {
					a.chDetectUsers(st, token)
				}
			})
	})
	a.chBindings(c.Key("tg-bind"), p, st, "telegram", T("settings.telegram.chatId", "Chat ID"), T("settings.telegram.chatIdPlaceholder", "e.g. 123456789"))
	a.chCleanup(c.Key("tg-clean"), p, st)
}

func (a *App) chTestTelegram(st *chState, token string, ids []string) {
	client := a.client
	if client == nil || token == "" {
		return
	}
	T := i18n.T
	st.tgTesting, st.tgTestMsg = true, ""
	first := ""
	if len(ids) > 0 {
		first = ids[0]
	}
	go func() {
		r, err := client.CHTestTelegram(a.ctx, token, first)
		a.update(func() {
			st.tgTesting = false
			switch {
			case err != nil:
				st.tgTestOK, st.tgTestMsg = false, d6ErrText(err)
			case r.OK:
				st.tgTestOK = true
				user, name := "", ""
				if r.Bot != nil {
					user, name = r.Bot.Username, r.Bot.FirstName
				}
				parts := []string{"@" + user + " (" + name + ")"}
				if r.MessageSent {
					parts = append(parts, T("settings.telegram.testMessageSent", "Test message sent"))
				} else if r.SendError != "" {
					parts = append(parts, T("settings.telegram.sendFailed", "Send failed: {{error}}", "error", r.SendError))
				}
				st.tgTestMsg = strings.Join(parts, " · ")
			default:
				st.tgTestOK = false
				st.tgTestMsg = r.Error
				if st.tgTestMsg == "" {
					st.tgTestMsg = T("settings.telegram.testFailed", "Test failed")
				}
			}
		})
	}()
}

func (a *App) chDetectUsers(st *chState, token string) {
	client := a.client
	if client == nil || token == "" {
		return
	}
	T := i18n.T
	st.tgDetecting, st.tgDetected, st.tgDetectMsg = true, nil, ""
	go func() {
		ok, users, err := client.CHDetectTelegramUsers(a.ctx, token)
		a.update(func() {
			st.tgDetecting = false
			switch {
			case err != nil:
				st.tgDetectMsg = T("settings.telegram.detectionFailed", "Detection failed")
			case ok && len(users) > 0:
				st.tgDetected = users
				st.tgDetectMsg = T("settings.telegram.foundUsers", "Users found: {{num}}", "num", fmt.Sprint(len(users)))
			default:
				st.tgDetectMsg = T("settings.telegram.noUsersFound", "No users found. Send the bot a message first")
			}
		})
	}()
}

// chCleanup are the two ways to clear out Telegram's old chats.
func (a *App) chCleanup(c *ui.Context, p *theme.Palette, st *chState) {
	T := i18n.T
	sAdvanced(c, p, "ch-telegram", nil, func() {
		inactive := sRowSpec{title: T("settings.telegram.clearInactiveSessions", "Clear inactive chats"),
			desc: T("settings.telegram.sessionCleanupDescription", "Chats that were replaced and no longer belong to any Telegram chat")}
		if st.scanStatus == "confirm" {
			inactive.desc = T("settings.telegram.foundInactivePrefix", "Found") + " " +
				i18n.Counted(fmt.Sprint(st.scanCount), T("settings.telegram.foundInactiveSuffix", "inactive chats"))
		}
		inactive.control = func() {
			if st.scanStatus == "confirm" {
				if sButton(c.Key("no"), p, btnGhost, T("common.cancel", "Cancel"), false).Clicked() {
					st.scanStatus, st.scanCount = "", 0
				}
				if sButton(c.Key("yes"), p, btnDanger, T("settings.telegram.delete", "Delete"), false).Clicked() {
					a.chClearInactive(st, false)
				}
				return
			}
			busy := st.scanStatus != ""
			if wsButton(c.Key("scan"), p, btnOutline, nil, sgTight, T("settings.telegram.findInactive", "Find"), swControlH, busy, busy).Clicked() && !busy {
				a.chClearInactive(st, true)
			}
		}
		sRowOf(c.Key("inactive"), p, inactive)
		sRow(c.Key("by-title"), p, T("settings.telegram.batchDeleteByTitle", "Delete by title"),
			T("settings.telegram.batchDeleteDescription", "Every chat whose title contains this text"), func() {
				g2Input(c, p, &st.pattern, T("settings.telegram.patternPlaceholder", "e.g. Telegram:"), 0).Width(sTextW)
				off := strings.TrimSpace(st.pattern) == "" || st.patternDeleting
				if wsButton(c.Key("delete"), p, btnDanger, nil, sgTight, T("settings.telegram.deleteMatching", "Delete"), swControlH, off, st.patternDeleting).Clicked() && !off {
					a.chDeleteByPattern(st)
				}
			})
		if st.cleanupMsg != "" {
			sBlock(c.Key("cleanup-msg"), p, func() { sDesc(c, p, st.cleanupMsg, 0) })
		}
	})
}

func (a *App) chClearInactive(st *chState, dry bool) {
	client := a.client
	if client == nil {
		return
	}
	T := i18n.T
	if dry {
		st.cleanupMsg, st.scanStatus, st.scanCount = "", "scanning", 0
	} else {
		st.scanStatus = "clearing"
	}
	go func() {
		count, deleted, err := client.CHClearInactiveTelegram(a.ctx, dry)
		a.update(func() {
			switch {
			case err != nil:
				st.scanStatus, st.scanCount = "", 0
				st.cleanupMsg = d6ErrText(err)
			case dry && count == 0:
				st.scanStatus = ""
				st.cleanupMsg = T("settings.telegram.noInactiveSessions", "No inactive chats found")
			case dry:
				st.scanStatus, st.scanCount = "confirm", count
			default:
				st.scanStatus, st.scanCount = "", 0
				st.cleanupMsg = T("settings.telegram.deletedInactiveSessions", "Inactive chats deleted: {{num}}", "num", fmt.Sprint(deleted))
			}
		})
	}()
}

func (a *App) chDeleteByPattern(st *chState) {
	pattern := strings.TrimSpace(st.pattern)
	if pattern == "" || a.client == nil {
		return
	}
	T := i18n.T
	a.wsConfirm(T("settings.telegram.deleteByPatternConfirm", "Delete every chat whose title contains “{{pattern}}”? This can’t be undone", "pattern", pattern), func() {
		client := a.client
		st.patternDeleting, st.cleanupMsg = true, ""
		go func() {
			deleted, skipped, err := client.CHBatchDeleteByTitle(a.ctx, pattern)
			a.update(func() {
				st.patternDeleting = false
				switch {
				case err != nil:
					st.cleanupMsg = d6ErrText(err)
				case skipped > 0:
					st.cleanupMsg = T("settings.telegram.deletedThreadsWithSkipped", "Chats deleted: {{num}}, skipped while busy: {{skipped}}",
						"num", fmt.Sprint(deleted), "skipped", fmt.Sprint(skipped))
					st.pattern = ""
				default:
					st.cleanupMsg = T("settings.telegram.deletedThreads", "Chats deleted: {{num}}", "num", fmt.Sprint(deleted))
					st.pattern = ""
				}
			})
		}()
	})
}

// ---- Discord ----

const chDiscordPortal = "https://discord.com/developers/applications"

func (a *App) chDiscord(c *ui.Context, p *theme.Palette, st *chState) {
	s := &a.sw
	T := i18n.T
	on := s.on("discord.enabled")
	sGroup(c.Key("dc-bot"), p, "", func() {
		if chBotRow(c, p, chBot{mark: chBrandDiscord, name: chBotName("Discord"), desc: chBotDesc("Discord"), on: on}) {
			chUpdate(s, "discord", "enabled", !on)
		}
		if on {
			a.chSecretRow(c, p, st, "discord", "botToken", "MTIz…", sRowSpec{title: T("settings.discord.botToken", "Bot token"),
				desc: T("settings.discord.createBotAt", "Create a bot at"), link: chDiscordPortal, linkText: "Discord Developer Portal"}, nil)
			a.chModelRow(c, p, st, "discord")
		}
		a.chShowInList(c, p)
	})
	if !on {
		return
	}
	chAccess(c, p, func() {
		m := s.on("discord.ignoreNonMentionMessages")
		if sSwitchRow(c.Key("mention"), p, T("settings.discord.mentionOnlyMode", "Only when mentioned"),
			T("settings.discord.mentionOnlyDescription", "Also answers replies and direct messages"), m, false) {
			chUpdate(s, "discord", "ignoreNonMentionMessages", !m)
		}
		a.chIDList(c, p, st, "discord", "allowedGuildIds", T("settings.discord.allowedServerIds", "Allowed servers"),
			T("settings.discord.allowedServerIdsDescription", "Empty allows all, otherwise only their members can message it directly. Right-click a server to copy its ID"), T("settings.discord.serverIdPlaceholder", "Server ID"), nil)
		a.chIDList(c, p, st, "discord", "allowedChannelIds", T("settings.discord.allowedChannelIds", "Allowed channels"),
			T("settings.discord.allowedChannelIdsDescription", "Empty allows all. Right-click a channel to copy its ID"), T("settings.discord.channelIdPlaceholder", "Channel ID"), nil)
	})
	a.chBindings(c.Key("dc-bind"), p, st, "discord", T("settings.discord.channelId", "Channel ID"), T("settings.discord.bindingChannelPlaceholder", "e.g. 987654321"))
	sFold(c, p, "ch-discord-guide", T("settings.discord.setupGuide", "Setup guide"), nil, s.str("discord.botToken") == "", func() {
		sBlock(c, p, func() { chDiscordGuide(c, p) })
	})
}

// ---- default model (SafePromptInputModelCombobox) ----

type chModelOpt struct {
	value, label, modelID, providerID, providerName string
	reasoning                                       bool
	levels                                          []string
}

type chModelPick struct {
	open    bool
	pres    presence
	search  string
	hi      int
	h       float32
	focused bool
}

// chLoadModels builds modelOptions: every enabled, ready provider's
// GET /api/providers/:id/models, or its availableModels on error.
func (a *App) chLoadModels(st *chState) {
	if st.modelsAsked || a.client == nil {
		return
	}
	st.modelsAsked = true
	a.chFetchModels(func(opts []chModelOpt) { st.models = opts })
}

// chFetchModels loads the ready providers' models off the UI thread and
// hands them to done on it.
func (a *App) chFetchModels(done func([]chModelOpt)) { a.chFetchModelsFor(false, done) }

// chFetchAgentModels is chFetchModels with the enabled ACP providers' models
// too: an agent whose preferred model is one runs as that ACP agent
// (agentExecutor's resolveExplicitACPModel; Discord: tangcuyu).
func (a *App) chFetchAgentModels(done func([]chModelOpt)) { a.chFetchModelsFor(true, done) }

func (a *App) chFetchModelsFor(withACP bool, done func([]chModelOpt)) {
	client := a.client
	go func() {
		provs, err := client.CHProviders(a.ctx)
		if err != nil {
			a.update(func() { done(nil) })
			return
		}
		var opts []chModelOpt
		for _, pr := range provs {
			if !pr.Enabled || !(pr.Ready() || withACP && pr.Type == "acp") {
				continue
			}
			models, err := client.CHProviderModels(a.ctx, pr.ID)
			if err != nil {
				models = pr.CHAvailableModels()
			}
			for _, m := range models {
				label := m.Name
				if label == "" {
					label = m.ID
				}
				opts = append(opts, chModelOpt{value: pr.ID + ":" + m.ID, label: label, modelID: m.ID, providerID: pr.ID, providerName: pr.Name,
					reasoning: m.Capabilities.Reasoning, levels: m.Capabilities.ReasoningLevels})
			}
		}
		a.update(func() { done(opts) })
	}()
}

// chEffortSelect is the channel's thinking effort, beside its model as the
// composer's effort chip sits beside the model: empty keeps each thread's
// own (Discord: SleepyJoe). The server reads it (channel-effort.ts).
func (a *App) chEffortSelect(c *ui.Context, p *theme.Palette, section string) {
	s := &a.sw
	opts := []selOpt{{"", i18n.T("settings.channelEffort.default", "Default effort")}}
	for _, e := range cmpEffortOrder {
		opts = append(opts, selOpt{e, cmpEffortLabel[e]})
	}
	if v, ok := a.provFitSelect(c, p, "ch-effort-"+section, s.str(section+".reasoningEffort"), opts); ok {
		chUpdate(s, section, "reasoningEffort", v)
	}
}

// chModelCombo is PromptInputModelCombobox with showLabel: a ghost
// trigger (the className's border loses to the ghost variant) holding
// the label and a ChevronDown, opening a 300-wide Command popover.
func (a *App) chModelCombo(c *ui.Context, p *theme.Palette, st *chState, section, ph, searchPh, empty string) {
	s := &a.sw
	a.chLoadModels(st)
	pk := st.pick(section)
	value := s.str(section + ".defaultModel")
	if value == "" {
		value = s.str("chat.defaultModel")
	}
	display := ph
	for _, m := range st.models {
		if m.value == value {
			display = m.label
		}
	}
	trig := mgPick(c, p, "model-trigger", pickOpt{label: display, open: pk.open}).AlignSelf(ui.Start).MaxWidth(240)
	if trig.Clicked() {
		pk.open = !pk.open
		if pk.open {
			pk.search, pk.hi, pk.focused = "", 0, false
		}
	}
	for i := range st.models {
		if st.models[i].value == value {
			a.modelTip(c, p, trig, "channel", &st.models[i], pk.open) // model_tip.go
		}
	}
	a.chModelPopover(c, p, pk, trig, st.models, value, searchPh, empty, func(v string) {
		chUpdate(s, section, "defaultModel", v)
	})
}

type chRow struct {
	header string
	opt    *chModelOpt
}

func (a *App) chModelPopover(c *ui.Context, p *theme.Palette, pk *chModelPick, trig ui.Element, models []chModelOpt, value, searchPh, empty string, choose func(string)) {
	open := pk.open
	shown := pk.pres.shown(open)
	if !shown {
		return
	}
	q := strings.ToLower(strings.TrimSpace(pk.search))
	selProv := ""
	for _, m := range models {
		if m.value == value {
			selProv = m.providerName
		}
	}
	var order []string
	groups := map[string][]chModelOpt{}
	for _, m := range models {
		if !modelMatch(q, m.label, m.providerName, m.modelID) {
			continue
		}
		if _, ok := groups[m.providerName]; !ok {
			order = append(order, m.providerName)
		}
		groups[m.providerName] = append(groups[m.providerName], m)
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i] == selProv && order[j] != selProv })
	var rows []chRow
	for _, name := range order {
		g := groups[name]
		sort.SliceStable(g, func(i, j int) bool { return g[i].value == value && g[j].value != value })
		rows = append(rows, chRow{header: name})
		for i := range g {
			m := g[i]
			rows = append(rows, chRow{opt: &m})
		}
	}
	var selectable []int
	for i, r := range rows {
		if r.opt != nil {
			selectable = append(selectable, i)
		}
	}
	if pk.hi >= len(selectable) {
		pk.hi = max(len(selectable)-1, 0)
	}
	pickRow := func(r chRow) {
		if r.opt != nil {
			choose(r.opt.value)
		}
		pk.open = false
	}
	// As wide as a wide field or as the longest name, up to 440: a name cut
	// off in the field isn't cut off here too. The id goes where it fits
	// (the field's bubble says it, model_tip.go).
	const rowChrome float32 = 13 + sgIconX + 2*sgMenuItemPadX + 2*sgTextY + 2
	nameW, wide := map[*chModelOpt]float32{}, max(300, trig.Bounds().W)
	for _, r := range rows {
		if r.opt != nil {
			w, _ := c.MeasureText(0, ui.Span{Text: r.opt.label, Size: textSm})
			nameW[r.opt] = w
			wide = max(wide, w+rowChrome+4)
		}
	}
	wide = min(wide, 440)
	sPopUp(pk.open)
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap, 0, 0, 0)
		popShadow(panel.Width(wide).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		_, wh := c.Size()
		ab := trig.Bounds()
		if h := panel.Bounds().H; h > 0 {
			pk.h = h
		}
		if pk.h > 0 && ab.Y+ab.H+4+pk.h > wh {
			pk.pres.radix(panel, open, 0, slide, 0, 1)
		} else {
			pk.pres.radix(panel, open, 0, -slide, 0, 0)
		}
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("model-search"), &pk.search).PlainSelection().Placeholder(searchPh).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					Grow(1).Height(32.5).Padding(0, sgIconX).Background(ui.Transparent).BorderWidth(0)
				if !pk.focused {
					in.Focus()
					pk.focused = true
				}
				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods != 0 {
						return false
					}
					switch k.Key {
					case ui.KeyDown:
						pk.hi = min(pk.hi+1, len(selectable)-1)
					case ui.KeyUp:
						pk.hi = max(pk.hi-1, 0)
					case ui.KeyEnter:
						if pk.hi < len(selectable) {
							pickRow(rows[selectable[pk.hi]])
						}
					case ui.KeyEscape:
						pk.open = false
					default:
						return false
					}
					return true
				})
			})
			if len(rows) == 0 {
				ui.Text(c, empty).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).
					FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				return
			}
			ui.Scroll(c.Key("model-list")).MaxHeight(300).Padding(sgTextY).Children(func() {
				si := 0
				for i, r := range rows {
					if r.opt == nil {
						ui.Text(c.Key(fmt.Sprint("h", i)), r.header).Padding(sgMenuItemPadY, sgMenuItemPadX).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
							TextColor(p.MutedForeground)
						continue
					}
					idx := si
					si++
					it := ui.ButtonBase(c.Key(fmt.Sprint("r", i))).Padding(sgMenuItemPadY, sgMenuItemPadX).Gap(sgIconX).Radius(radiusSm).AlignItems(ui.Center).Justify(ui.Start).Label(r.opt.label)
					if idx == pk.hi {
						it.Background(hoverFill(p))
					}
					if it.Hovered() && pk.hi != idx {
						pk.hi = idx
					}
					it.Children(func() {
						op := float32(0)
						if r.opt.value == value {
							op = 1
						}
						ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
						ui.Text(c, r.opt.label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
						if r.opt.modelID == r.opt.label || nameW[r.opt]+rowChrome+sgIconX+60 > wide {
							return
						}
						ui.Text(c, r.opt.modelID).Font(theme.FontMono).FontSize(8.125).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(0.5)).
							MaxLines(1).Ellipsis("…").Grow(1).TextAlign(ui.End)
					})
					if it.Clicked() && open {
						pickRow(r)
					}
				}
			})
		})
	})
	if open && !shown {
		pk.open = false
	}
}

// ---- ChannelWorkspaceBindings ----

type chBindState struct {
	input     string
	workspace string
	prompt    string
	editKey   string
	editDraft string
	known     []api.CHKnownChannel
	asked     bool
	at        time.Time

	chanOpen    bool
	chanPres    presence
	chanSearch  string
	chanFocused bool

	adding bool // the form for a new one is open
}

func (a *App) chLoadWorkspaces(st *chState) {
	if st.wsAsked || a.client == nil {
		return
	}
	st.wsAsked = true
	client := a.client
	go func() {
		list, err := client.WSWorkspaces(a.ctx, false)
		if err != nil {
			return
		}
		a.update(func() { st.workspaces = list })
	}()
}

func (a *App) chLoadKnown(b *chBindState, platform string) {
	// useSWR with a 10s dedupe: refetched on a later visit.
	if a.client == nil || (b.asked && time.Since(b.at) < 10*time.Second) {
		return
	}
	b.asked, b.at = true, time.Now()
	client := a.client
	go func() {
		list, err := client.CHKnownChannels(a.ctx, platform)
		if err != nil {
			return
		}
		a.update(func() { b.known = list })
	}()
}

// chBindings are the chats that run in a project of their own, each with
// the words that go with it.
func (a *App) chBindings(c *ui.Context, p *theme.Palette, st *chState, platform, chanLabel, chanPh string) {
	s := &a.sw
	T := i18n.T
	a.chLoadWorkspaces(st)
	b := st.bind(platform)
	if !b.asked {
		a.chLoadKnown(b, platform)
	}
	words := func(key string) map[string]string {
		out := map[string]string{}
		m, _ := s.get(platform + "." + key).(map[string]any)
		for k, v := range m {
			if t, ok := v.(string); ok && strings.TrimSpace(t) != "" {
				out[k] = t
			}
		}
		return out
	}
	bound, prompts := words("channelWorkspaceMap"), words("channelPromptMap")
	with := func(m map[string]string, k, v string) map[string]string {
		m = maps.Clone(m)
		if m[k] = v; v == "" {
			delete(m, k)
		}
		return m
	}
	// What goes is written as null: the server merges what is left out.
	write := func(key string, m map[string]string, gone string) {
		chUpdate(s, platform, key, chBindingsMap(m, gone))
	}
	var avail []api.CHKnownChannel
	for _, ch := range b.known {
		if bound[ch.ExternalChatID] == "" {
			avail = append(avail, ch)
		}
	}
	chanName := func(id string) string {
		for _, ch := range b.known {
			if ch.ExternalChatID == id && ch.Label != id {
				return ch.Label + " (" + id + ")"
			}
		}
		return id
	}
	project := func(id string) string {
		for _, w := range st.workspaces {
			if w.ID == id {
				return w.Name
			}
		}
		return id
	}
	promptPh := T("settings.channelBindings.promptPlaceholder", "Extra instructions for this chat (optional)")
	sGroupActs(c, p, T("settings.channelBindings.title", "Projects"), "", func() {
		if sActText(c.Key("bind-open"), p, btnGhost, siChPlus, T("settings.channelBindings.add", "Add chat"), b.adding) {
			b.adding = true
		}
	}, func() {
		if b.adding {
			sBlock(c.Key("bind-new"), p, func() {
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
						if len(avail) > 0 {
							a.chChannelCombo(c.Key("chan-combo"), p, b, avail, chanLabel, chanPh, chanName)
						} else {
							g2Input(c.Key("chan-input"), p, &b.input, chanPh, 0).Font(theme.FontMono).FontSize(textXs).Label(chanLabel)
						}
					})
					opts := []selOpt{{"", T("settings.channelBindings.selectWorkspace", "Select project…")}}
					for _, w := range st.workspaces {
						if !w.IsTemporary {
							opts = append(opts, selOpt{w.ID, w.Name})
						}
					}
					if v, ok := a.provFitSelect(c, p, "ch-bind-ws-"+platform, b.workspace, opts); ok {
						b.workspace = v
					}
				})
				g3Textarea(c.Key("bind-prompt"), p, &b.prompt, promptPh, 4)
				ui.Row(c).Justify(ui.End).Gap(sgInlineX).Children(func() {
					if sButton(c.Key("bind-cancel"), p, btnGhost, T("common.cancel", "Cancel"), false).Clicked() {
						b.input, b.workspace, b.prompt, b.adding = "", "", "", false
					}
					id := strings.TrimSpace(b.input)
					if sButton(c.Key("bind-add"), p, btnPrimary, T("common.add", "Add"), id == "" || b.workspace == "").Clicked() && bound[id] == "" {
						write("channelWorkspaceMap", with(bound, id, b.workspace), "")
						if t := strings.TrimSpace(b.prompt); t != "" {
							write("channelPromptMap", with(prompts, id, t), "")
						}
						b.input, b.workspace, b.prompt, b.adding = "", "", "", false
					}
				})
			}).Gap(sgInlineX)
		} else if len(bound) == 0 {
			sEmptyRow(c, p, T("settings.channelBindings.empty", "Every chat uses the default project"),
				T("settings.channelBindings.desc", "Add a chat to have its tools run in a project of its own"))
		}
		for _, k := range slices.Sorted(maps.Keys(bound)) {
			editing := b.editKey == k
			it := sItem{name: chanName(k), sub: project(bound[k]), keep: editing}
			if t := strings.TrimSpace(prompts[k]); t != "" && !editing {
				it.sub += " · " + t
			}
			it.acts = func(op float32) {
				label := T("settings.channelBindings.promptButton", "Add prompt")
				if prompts[k] != "" {
					label = T("settings.channelBindings.editPromptButton", "Edit prompt")
				}
				if sItemAct(c.Key("prompt"), p, luPencil, label, op) {
					if editing {
						b.editKey, b.editDraft = "", ""
					} else {
						b.editKey, b.editDraft = k, prompts[k]
					}
				}
				if sItemDel(c.Key("remove"), p, siChTrash2, T("settings.channelBindings.remove", "Remove binding"), op) {
					write("channelWorkspaceMap", with(bound, k, ""), k)
					if prompts[k] != "" {
						write("channelPromptMap", with(prompts, k, ""), k)
					}
					if editing {
						b.editKey, b.editDraft = "", ""
					}
				}
			}
			if editing {
				it.below = func() {
					ui.Column(c.Key("prompt-edit")).Gap(sgInlineX).Children(func() {
						g3Textarea(c.Key("edit-prompt-ta"), p, &b.editDraft, promptPh, 6)
						ui.Row(c).Justify(ui.End).Gap(sgInlineX).Children(func() {
							if sButton(c.Key("prompt-cancel"), p, btnGhost, T("common.cancel", "Cancel"), false).Clicked() {
								b.editKey, b.editDraft = "", ""
							}
							if sButton(c.Key("prompt-save"), p, btnPrimary, T("common.save", "Save"), false).Clicked() {
								t := strings.TrimSpace(b.editDraft)
								gone := ""
								if t == "" {
									gone = k
								}
								write("channelPromptMap", with(prompts, k, t), gone)
								b.editKey, b.editDraft = "", ""
							}
						})
					})
				}
			}
			sItemRow(c, p, "b-"+k, it)
		}
	})
}

// chBindingsMap is the channelWorkspaceMap written for bindings, with
// removed (when set) as null. The server deep-merges settings, so a key
// only left out of the map keeps its old workspace and the binding comes
// back; null is the documented unbind (`alma config set
// <platform>.channelWorkspaceMap.<id> null`), and every reader takes it as
// unbound.
func chBindingsMap(bindings map[string]string, removed string) map[string]any {
	out := make(map[string]any, len(bindings)+1)
	for k, v := range bindings {
		out[k] = v
	}
	if removed != "" {
		out[removed] = nil
	}
	return out
}

// chChannelCombo is the known-channels Popover + Command: an outline
// font-mono trigger with ChevronsUpDown, a trigger-wide list with a
// search, and a footer input for a typed ID.
func (a *App) chChannelCombo(c *ui.Context, p *theme.Palette, b *chBindState, avail []api.CHKnownChannel, chanLabel, ph string, labelOf func(string) string) {
	T := i18n.T
	cur := ph
	if b.input != "" {
		cur = labelOf(b.input)
	}
	trig := mgPick(c, p, "chan-trigger", pickOpt{label: cur, font: theme.FontMono, open: b.chanOpen, empty: b.input == ""})
	if trig.Clicked() {
		b.chanOpen = !b.chanOpen
		if b.chanOpen {
			b.chanSearch, b.chanFocused = "", false
		}
	}
	open := b.chanOpen
	shown := b.chanPres.shown(open)
	if !shown {
		return
	}
	q := strings.ToLower(strings.TrimSpace(b.chanSearch))
	ui.PopoverBase(c, trig, &shown, func(panel ui.Element) {
		panel.Margin(sgMenuGap, 0, 0, 0)
		popShadow(panel.Width(max(trig.Bounds().W, 260)).Radius(radiusMd).Clip().Background(p.Popover).Border(1, p.Border), p)
		b.chanPres.radix(panel, open, 0, -slide, 0, 0)
		panel.Children(func() {
			ui.Row(c).Padding(0, sgListItemPad).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(p.Border).Children(func() {
				ui.Icon(c, siSearch).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(0.5)
				in := ui.TextInputBase(c.Key("chan-search"), &b.chanSearch).PlainSelection().
					Placeholder(T("settings.channelBindings.searchChannel", "Search {{label}}…", "label", strings.ToLower(chanLabel))).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).
					Grow(1).Height(32.5).Padding(0, sgIconX).Background(ui.Transparent).BorderWidth(0)
				if !b.chanFocused {
					in.Focus()
					b.chanFocused = true
				}
				if in.Submitted() {
					b.chanOpen = false
				}
			})
			ui.Scroll(c.Key("chan-list")).MaxHeight(300).Padding(sgTextY).Children(func() {
				n := 0
				for _, ch := range avail {
					if q != "" && !strings.Contains(strings.ToLower(ch.Label+" "+ch.ExternalChatID), q) {
						continue
					}
					n++
					it := ui.ButtonBase(c.Key("k-"+ch.ExternalChatID)).Padding(sgMenuItemPadY, sgMenuItemPadX).Gap(sgIconX).Radius(radiusSm).AlignItems(ui.Center).Label(ch.Label)
					if it.Hovered() {
						it.Background(hoverFill(p))
					}
					it.Children(func() {
						op := float32(0)
						if b.input == ch.ExternalChatID {
							op = 1
						}
						ui.Icon(c, siChCheck).Size(13, 13).Shrink(0).TextColor(p.Foreground).Opacity(op)
						ui.Text(c, ch.Label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1)
						if ch.Label != ch.ExternalChatID {
							ui.Text(c, ch.ExternalChatID).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
								MaxLines(1).Grow(1).TextAlign(ui.End)
						}
					})
					if it.Clicked() && open {
						b.input = ch.ExternalChatID
						b.chanOpen = false
					}
				}
				if n == 0 {
					ui.Text(c, T("settings.channelBindings.noChannelsFound", "No channels found. Type an ID below")).Padding(sgEmptyPadY, 0).TextAlign(ui.Center).
						FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				}
			})
			ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(p.Border).Padding(sgIconX).Children(func() {
				g2Input(c.Key("chan-manual"), p, &b.input, T("settings.channelBindings.typeIdManually", "Or type ID manually…"), 0).
					Font(theme.FontMono).Height(26)
			})
		})
	})
	if open && !shown {
		b.chanOpen = false
	}
}

// chTested puts how a test of the row's secret went under its title: a green
// dot and what answered, or what was wrong.
func chTested(c *ui.Context, spec *sRowSpec, msg string, ok bool) {
	switch {
	case msg == "":
	case ok:
		spec.desc, spec.link, spec.mark = msg, "", func() { g5Dot(c, g5Green500) }
	default:
		spec.alert = msg
	}
}

// chTelegramFound are the people who wrote to the bot lately and aren't on
// the list, under what the search for them said.
func chTelegramFound(st *chState, ids []string) (found []chFound, note string) {
	if len(st.tgDetected) == 0 {
		return nil, st.tgDetectMsg
	}
	for _, u := range st.tgDetected {
		if chHasID(ids, u.ID) {
			continue
		}
		label := u.FirstName
		if u.Username != "" {
			label += " (@" + u.Username + ")"
		}
		found = append(found, chFound{u.ID, label + " · " + u.ID})
	}
	if len(found) == 0 {
		return nil, ""
	}
	return found, i18n.T("settings.telegram.detectedUsersHint", "Click a user to add them")
}

// chDiscordGuide is how to make a Discord bot, step by step.
func chDiscordGuide(c *ui.Context, p *theme.Palette) {
	k := func(key string) string { return i18n.T("settings.discord."+key, "") }
	steps := []func(){
		func() {
			ui.Text(c, k("setupStep1Before")+" ")
			chLinkText(c, p, "Discord Developer Portal", chDiscordPortal)
			ui.Text(c, " "+k("setupStep1After"))
		},
		func() { ui.Text(c, k("setupStep2")) },
		func() {
			ui.Text(c, k("setupStep3Before")+" ")
			ui.Text(c, "MESSAGE CONTENT Intent").FontWeight(600).TextColor(p.Foreground)
			ui.Text(c, " "+k("setupStep3After"))
		},
		func() {
			ui.Text(c, k("setupStep4Before")+" ")
			ui.Text(c, "bot").FontWeight(600).TextColor(p.Foreground)
			ui.Text(c, " "+k("setupStep4After"))
		},
		func() { ui.Text(c, k("setupStep5")) },
		func() { ui.Text(c, k("setupStep6")) },
	}
	ui.Column(c).Gap(sgIconX).Children(func() {
		for i, step := range steps {
			ui.Row(c.Key(fmt.Sprint("step", i))).Gap(sgInlineX).Children(func() {
				ui.Text(c, fmt.Sprint(i+1)).Width(sgStep10).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
				ui.RichText(c).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Grow(1).Shrink(1).MinWidth(0).Children(step)
			})
		}
	})
}
