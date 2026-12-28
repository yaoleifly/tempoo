package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Every Bots & Rooms settings and chat i18n key must exist across en/zh/ja/ru,
// and rendering the Bots & Rooms settings page under non-English locales must
// translate its headings, labels, buttons, badges, and modes rather than
// falling back to hardcoded English.
func TestSettingsBotsI18nAllLocalesAndRender(t *testing.T) {
	// Registered first, so it runs after the harness's own, which puts back
	// the language this test was in when it was made.
	prev := i18n.Tag()
	t.Cleanup(func() { i18n.SetLanguage(prev) })
	keys := []string{
		"settings.bots.title",
		"settings.bots.defaultModel",
		"settings.bots.proposals",
		"settings.bots.approve",
		"settings.bots.dismiss",
		"settings.bots.heading",
		"settings.bots.intro",
		"settings.bots.badgeDefault",
		"settings.bots.badgeDisabled",
		"settings.bots.spentBudget",
		"settings.bots.groupCount_one",
		"settings.bots.groupCount_other",
		"settings.bots.dm",
		"settings.bots.edit",
		"settings.bots.selected",
		"settings.bots.quickCreateTemplate",
		"settings.bots.templates.designer",
		"settings.bots.templates.product-manager",
		"settings.bots.templates.developer",
		"settings.bots.templates.researcher",
		"settings.bots.templates.operator",
		"settings.bots.templates.planner",
		"settings.bots.templates.evaluator",
		"settings.bots.createCustom",
		"settings.bots.namePlaceholder",
		"settings.bots.rolePlaceholder",
		"settings.bots.createBot",
		"settings.bots.editHeading",
		"settings.bots.openDM",
		"settings.bots.deleteBot",
		"settings.bots.deleteBotMenu",
		"settings.bots.editBotMenu",
		"settings.bots.deleteConfirmTitle",
		"settings.bots.deleteConfirmDesc",
		"settings.bots.name",
		"settings.bots.description",
		"settings.bots.color",
		"settings.bots.avatar",
		"settings.bots.avatarFace",
		"settings.bots.avatarEmoji",
		"settings.bots.shape",
		"settings.bots.expression",
		"settings.bots.colorLabel",
		"settings.bots.randomize",
		"settings.bots.customEmojiPlaceholder",
		"settings.bots.shapes.orb",
		"settings.bots.shapes.squircle",
		"settings.bots.shapes.pebble",
		"settings.bots.shapes.pill",
		"settings.bots.shapes.bean",
		"settings.bots.shapes.dome",
		"settings.bots.shapes.egg",
		"settings.bots.shapes.drop",
		"settings.bots.shapes.cloud",
		"settings.bots.shapes.hex",
		"settings.bots.shapes.diamond",
		"settings.bots.shapes.shield",
		"settings.bots.expressions.calm",
		"settings.bots.expressions.happy",
		"settings.bots.expressions.wink",
		"settings.bots.expressions.keen",
		"settings.bots.expressions.focus",
		"settings.bots.expressions.wow",
		"settings.bots.expressions.doze",
		"settings.bots.expressions.curio",
		"settings.bots.model",
		"settings.bots.dailyBudget",
		"settings.bots.noLimit",
		"settings.bots.enabled",
		"settings.bots.enabledHint",
		"settings.bots.proactive",
		"settings.bots.proactiveHint",
		"settings.bots.saveProfile",
		"settings.bots.soulPlaceholder",
		"settings.bots.saveSoul",
		"settings.bots.groupMode.on_mention",
		"settings.bots.groupMode.active",
		"settings.bots.groupMode.silent",
		"settings.bots.platform.telegram",
		"settings.bots.platform.discord",
		"settings.bots.platform.feishu",
		"settings.bots.platform.lark",
		"settings.bots.platform.weixin",
		"settings.bots.platform.team",
		"settings.bots.groupChats",
		"settings.bots.groupChatsHint",
		"settings.bots.leave",
		"settings.bots.noGroups",
		"settings.bots.availableGroups",
		"settings.bots.externalGroupIdPlaceholder",
		"settings.bots.groupLabelPlaceholder",
		"settings.bots.joinGroup",
		"settings.bots.roomsHeading",
		"settings.bots.roomsIntro",
		"settings.bots.paused",
		"settings.bots.open",
		"settings.bots.delete",
		"settings.bots.noRooms",
		"settings.bots.newRoom",
		"settings.bots.roomTitlePlaceholder",
		"settings.bots.budget",
		"settings.bots.none",
		"settings.bots.members",
		"settings.bots.createRoom",
		"settings.bots.msgCreated",
		"settings.bots.msgSavedProfile",
		"settings.bots.msgSavedSoul",
		"settings.bots.msgDeleted",
		"settings.bots.msgProposalApproved",
		"settings.bots.msgProposalDismissed",
		"settings.bots.msgJoinedGroup",
		"settings.bots.msgLeftGroup",
		"settings.bots.errPickMember",
		"settings.bots.msgDeletedRoom",
		"bots.responding",
		"bots.errOpenDM",
		"bots.sidebar.title",
		"bots.sidebar.titleWithNew",
		"bots.sidebar.manage",
		"bots.sidebar.main",
		"bots.sidebar.bots",
		"bots.sidebar.botsWithNew",
		"bots.sidebar.rooms",
		"bots.room.roleLead",
		"bots.room.roleReviewer",
		"bots.room.members",
		"bots.room.addToRoom",
		"bots.room.removeMember",
		"settings.bots.channels",
		"settings.bots.channelsHint",
		"settings.bots.unbind",
		"settings.bots.noChannels",
		"settings.bots.bindById",
		"settings.bots.chatIdPlaceholder",
		"settings.bots.bind",
		"settings.bots.msgBound",
		"settings.bots.msgUnbound",
		"bots.room.resume",
		"bots.room.pause",
		"bots.room.pausedByUser",
		"bots.room.pausedReason",
		"bots.room.hideGoal",
		"bots.room.showGoal",
		"bots.goal.title",
		"bots.goal.start",
		"bots.goal.markDone",
		"bots.goal.run",
		"bots.goal.status.planning",
		"bots.goal.status.awaiting_plan_ok",
		"bots.goal.status.executing",
		"bots.goal.status.review",
		"bots.goal.status.done",
		"bots.goal.status.cancelled",
		"bots.goal.taskStatus.todo",
		"bots.goal.taskStatus.running",
		"bots.goal.taskStatus.waiting_approval",
		"bots.goal.taskStatus.review",
		"bots.goal.taskStatus.done",
		"bots.goal.taskStatus.failed",
		"bots.goal.taskStatus.blocked",
		"settings.bots.routines.title",
		"settings.bots.routines.new",
		"settings.bots.routines.empty",
		"settings.bots.routines.newTitle",
		"settings.bots.routines.editTitle",
		"settings.bots.routines.deleteTitle",
		"settings.bots.routines.deleteDesc",
		"settings.bots.routines.deliverTo",
		"settings.bots.routines.toDM",
		"settings.bots.routines.everyMinute",
		"settings.bots.routines.everyHour",
		"settings.bots.routines.everyDay",
		"settings.bots.routines.everyMinutes_other",
		"settings.bots.routines.everyHours_other",
		"settings.bots.routines.everyDays_other",
		"settings.bots.memory.title",
		"settings.bots.memory.saved",
		"settings.bots.memory.save",
		"settings.bots.memory.searchPlaceholder",
		"settings.bots.memory.placeholder",
		"settings.bots.memory.notes",
		"settings.bots.memory.noNotes",
		"settings.bots.memory.showAll",
		"settings.bots.memory.people",
		"settings.bots.memory.noResults",
	}

	// Keys that legitimately stay identical to English in some locales (proper nouns).
	sameOK := map[string]bool{
		"settings.bots.platform.telegram": true,
		"settings.bots.platform.discord":  true,
		"settings.bots.platform.feishu":   true,
		"settings.bots.platform.lark":     true,
		"settings.bots.platform.weixin":   true,
		"settings.bots.dm":                true,
	}
	koreanKeepsEnglish := map[string]bool{"bots.room.roleLead": true, "bots.goal.title": true}

	enVals := map[string]string{}
	i18n.SetLanguage("en")
	for _, k := range keys {
		if !i18n.Has(k) {
			t.Errorf("missing English key %q", k)
		}
		enVals[k] = i18n.T(k, "__MISSING__")
		if enVals[k] == "__MISSING__" || enVals[k] == "" {
			t.Errorf("empty English translation for %q", k)
		}
	}

	for _, lang := range []string{"zh-CN", "ja", "ru-RU", "ko-KR"} {
		i18n.SetLanguage(lang)
		for _, k := range keys {
			got := i18n.T(k, "__MISSING__")
			if got == "__MISSING__" || got == "" {
				t.Errorf("%s: missing key %q", lang, k)
			}
			if !sameOK[k] && !(lang == "ko-KR" && koreanKeepsEnglish[k]) && got == enVals[k] {
				t.Errorf("%s: key %q was not translated (still %q)", lang, k, got)
			}
		}
	}

	// Render the Bots & Rooms settings page in zh-CN and verify localized text appears
	// and untranslated English labels do not leak.
	sh := newSettingsHarness(t, "bots", 2400)
	sh.frames(2) // let initial stub settings load finish before switching language
	i18n.SetLanguage("zh-CN")
	sh.a.client = nil // keep seeded bots state instead of overwriting from stub server
	sh.a.bots.loaded = true
	sh.a.bots.bots = []api.BotProfile{
		{
			ID:             "alma",
			Slug:           "alma",
			Name:           "Alma",
			Avatar:         new("f:pebble:calm"),
			Color:          "#1f1f23",
			Description:    "Main assistant",
			IsDefault:      true,
			Enabled:        true,
			DailyBudgetUsd: new(5.0),
			SpentTodayUsd:  1.25,
			Groups: []api.BotGroupMembership{
				{ID: "gm1", BotID: "alma", Platform: "feishu", TargetID: "oc_1", TargetName: new("产品群"), Mode: "on_mention", Enabled: true},
			},
		},
		{
			ID:      "designer",
			Slug:    "designer",
			Name:    "Designer",
			Avatar:  new("🎨"),
			Color:   "#ec4899",
			Enabled: false,
		},
	}
	prop := api.BotProposal{ID: "p1", Reason: "Need design help"}
	prop.Input.Avatar, prop.Input.Name = "🧪", "QA"
	sh.a.bots.proposals = []api.BotProposal{prop}
	sh.a.bots.templates = []api.BotTemplate{
		{ID: "designer", Name: "Designer", Avatar: "f:cloud:happy", Color: "#9a6374"},
	}
	sh.a.bots.groupTargets = []api.GroupTarget{
		{TargetKind: "team_channel", Platform: "team", TargetID: "t1", TargetName: "General"},
	}
	sh.a.bots.rooms = []api.BotRoom{
		{
			ThreadID:            "room-1",
			Title:               "Launch Squad",
			Mode:                "lead",
			MaxConsecutiveTurns: 8,
			Paused:              true,
			Members:             []api.BotRoomMember{{BotID: "alma", Slug: "alma", Name: "Alma", Role: "lead"}},
		},
	}
	sh.frames(5)

	wantZh := []string{
		"机器人与房间",
		"待审批的机器人提案",
		"批准",
		"忽略",
		"个人机器人",
		"从模板快速创建：",
		"+ 设计师",
		"创建自定义机器人",
		"创建机器人",
		"打开私聊",
		"头像",
		"几何",
		"表情符号",
		"随机",
		"形状",
		"表情",
		"颜色",
		"保存配置",
		"保存 SOUL.md",
		"群聊（团队频道与外部群组）",
		"[飞书] 产品群 · 被 @ 时回复",
		"退出",
		"可加入的频道与群组：",
		"+ [团队] General",
		"加入群聊",
		"协作房间",
		"@alma · 已暂停",
		"新建协作房间",
		"创建房间",
	}
	for _, s := range wantZh {
		if !sh.tt.HasText(s) {
			t.Errorf("zh-CN Bots & Rooms page missing %q\ntexts: %q", s, sh.tt.Texts())
		}
	}

	forbidEn := []string{
		"f:pebble:calm",
		"f:cloud:happy",
		"Bots & Rooms",
		"Pending bot proposals",
		"Personal Bots",
		"Quick create from template:",
		"Create custom bot",
		"Create Bot",
		"Open 1:1 DM",
		"Geometric",
		"Randomize",
		"Save Profile",
		"Save SOUL.md",
		"Group Chats (Team Channels & External Groups)",
		"Available channels & groups:",
		"Join Group",
		"Collaborative Bot Rooms",
		"New Bot Room",
		"Create Room",
	}
	for _, s := range forbidEn {
		if sh.tt.HasText(s) {
			t.Errorf("zh-CN Bots & Rooms page leaked untranslated English %q", s)
		}
	}

	// Settings search in zh-CN finds the page and both cards.
	for _, q := range []string{"机器人与房间", "个人机器人", "协作房间"} {
		hits := sh.a.settingsSearch(q)
		found := false
		for _, h := range hits {
			if h.tab == "bots" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("settingsSearch(%q) returned no bots tab hit: %+v", q, hits)
		}
	}

	// Verify Russian plural forms for group count and chat status/mode labels.
	i18n.SetLanguage("ru-RU")
	if got := i18n.T("settings.bots.groupCount_other", "", "count", 1); got != "1 группа" {
		t.Errorf("ru groupCount(1) = %q, want %q", got, "1 группа")
	}
	if got := i18n.T("settings.bots.groupCount_other", "", "count", 3); got != "3 группы" {
		t.Errorf("ru groupCount(3) = %q, want %q", got, "3 группы")
	}
	if got := i18n.T("settings.bots.groupCount_other", "", "count", 5); got != "5 групп" {
		t.Errorf("ru groupCount(5) = %q, want %q", got, "5 групп")
	}
	if got := botGoalStatusLabel("executing"); got != "Выполняется" {
		t.Errorf("ru botGoalStatusLabel(executing) = %q", got)
	}
	if got := botTaskStatusLabel("waiting_approval"); got != "Ждёт одобрения" {
		t.Errorf("ru botTaskStatusLabel(waiting_approval) = %q", got)
	}
}
