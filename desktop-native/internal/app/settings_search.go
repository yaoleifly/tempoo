package app

import (
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Settings sidebar's grouping and its search of single settings
// (after T3Code's SettingsSidebarNav and settingsSearch): the sections sit
// under a few headings, and while the search box has text, the settings
// that match replace the section list. Each result is the setting's title
// over its section's name; choosing one opens the section and scrolls to
// the setting's card, which pulses (a2_anchor.go).

// settingsNavGroup is one run of sections in the sidebar, under a heading
// unless key is empty. A folded group sits under More (settingsNavFold).
type settingsNavGroup struct {
	key, fallback string
	ids           []string
	folded        bool
}

// settingsNavGroups orders every settingsTabs entry once (a test holds it
// to that); settingsTabs keeps its own order for the retro tab strip. The
// sections people open often come first, without headings; the rest fold
// under More, closed until opened, so the list reads short at a glance
// (X: @Alex540545947 — "好多功能不知道是啥…是不是做做减法").
var settingsNavGroups = []settingsNavGroup{
	{"", "", []string{"general", "providers", "chat", "ui", "themeConfig", "keybindings"}, false},
	{"", "", []string{"agents", "workspace", "skills", "mcp"}, false},
	{"", "", []string{"about"}, false},
	{"settings.navGroups.ai", "AI", []string{"prompts", "memory", "plugins", "hooks", "cron", "imageGen", "websearch", "whisper", "rtkSavings"}, true},
	{"settings.navGroups.computer", "Computer", []string{"computer-use", "activity", "appshots", "chromeRelay"}, true},
	{"settings.navGroups.connect", "Connect", []string{"channels", "mobileRelay", "people", "team", "personal", "bots"}, true},
	{"settings.navGroups.system", "System", []string{"git", "network", "secrets", "permissions", "data", "usage"}, true},
}

// settingsTabFolded: the section is under More.
func settingsTabFolded(id string) bool {
	for _, g := range settingsNavGroups {
		if !g.folded {
			continue
		}
		for _, x := range g.ids {
			if x == id {
				return true
			}
		}
	}
	return false
}

// settingsFoldPref keeps More open or closed across windows and launches,
// as it was last clicked.
const settingsFoldPref = "alma:settings-nav-more-open"

// settingsTabByID finds a section by id.
func settingsTabByID(id string) (settingsTab, bool) {
	for _, t := range settingsTabs {
		if t.id == id {
			return t, true
		}
	}
	return settingsTab{}, false
}

// settingsNavList draws the grouped section list.
func (a *App) settingsNavList(c *ui.Context, p *theme.Palette) {
	list := ui.Column(c.Key("nav-list"))
	a.sw.glide.begin(p, mgRowRadius) // the sliding selection (mg_glide.go)
	list.Children(func() { a.settingsNavRows(c, p) })
	a.sw.glide.end(list)
}

func (a *App) settingsNavRows(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	if a.swClientOnly() { // six sections: nothing to group or fold
		for _, id := range gd1ClientTabs {
			if t, ok := settingsTabByID(id); ok {
				if id == "about" {
					ui.Box(c.Key("about-gap")).Height(sgStep10)
				}
				a.settingsNavRow(c, p, t)
			}
		}
		return
	}
	if !s.foldInit {
		s.foldInit = true
		s.foldOpen = artPrefBool(settingsFoldPref, false)
	}
	// A section under More opened from elsewhere (search, a deep link, a
	// menu) opens More and brings its row into view; the stored state is
	// the user's click alone.
	if s.tab != s.foldTab {
		s.foldTab = s.tab
		if settingsTabFolded(s.tab) {
			s.foldOpen, s.navReveal = true, true
		}
	}
	listed := map[string]bool{}
	group := func(gi int, g settingsNavGroup) {
		if !slices.ContainsFunc(g.ids, a.swTabShown) {
			return // none of it here (a remote chat's Settings): no gap either
		}
		if g.key != "" {
			settingsNavHeading(c.Key(gi), p, i18n.T(g.key, g.fallback))
		} else if gi > 0 {
			ui.Box(c.Key(gi)).Height(sgStep10)
		}
		for _, id := range g.ids {
			if t, ok := settingsTabByID(id); ok && a.swTabShown(id) {
				listed[id] = true
				a.settingsNavRow(c, p, t)
			}
		}
	}
	anyFolded := false
	for gi, g := range settingsNavGroups {
		if !g.folded {
			group(gi, g)
			continue
		}
		for _, id := range g.ids {
			anyFolded = anyFolded || a.swTabShown(id)
		}
	}
	if anyFolded {
		ui.Box(c.Key("fold-gap")).Height(sgStep10)
		a.settingsNavFold(c, p)
		if s.foldOpen {
			for gi, g := range settingsNavGroups {
				if g.folded {
					group(gi, g)
				}
			}
		}
	}
	for _, t := range settingsTabs { // a section added later still shows
		if !listed[t.id] && a.swTabShown(t.id) && !settingsTabFolded(t.id) {
			a.settingsNavRow(c, p, t)
		}
	}
	a.swMineRows(c, p) // rc_settings_pick.go
}

type navFoldChevKey struct{}

// settingsNavFold is More's row: a nav row in --muted whose chevron turns
// down as it opens (120ms, strong ease-out), as a page's Advanced fold
// does (sAdvanced); the sections under it appear at once.
func (a *App) settingsNavFold(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	open := s.foldOpen
	label := i18n.T("settings.navGroups.more", "More")
	b := ui.ButtonBase(c.Key("nav-fold")).Height(swNavH).Margin(swNavSeam, sgStep10).Padding(0, sgStep8).Radius(mgRowRadius).
		Gap(mgNavGap).AlignItems(ui.Center).Label(label)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(sbHoverFill(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	deg := float32(-90)
	if open {
		deg = 0
	}
	deg = b.AnimateWith(navFoldChevKey{}, deg, hoverDuration, a2PulseEase)
	b.Children(func() {
		ui.Box(c).Size(swNavIcon, swNavIcon).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, siChevronDown).Size(13, 13).TextColor(fg).Rotate(deg)
		})
		ui.Text(c, label).Grow(1).TextAlign(ui.Start).FontSize(mgText).FontWeight(sbRowWeight(false)).LineHeight(1.25).
			TextColor(fg).MaxLines(1).Ellipsis("…")
	})
	if b.Clicked() {
		s.foldOpen = !open
		artPrefSet(settingsFoldPref, s.foldOpen)
	}
}

// settingsNavHeading is Magpie's .nav-gl: an 11px --muted group label at
// 500, 14 above and 4 below, in line with the rows' icons.
func settingsNavHeading(c *ui.Context, p *theme.Palette, label string) {
	mgLabelText(c, p, label).LineHeight(1.3).Padding(mgNavGlTop, sgStep10+sgStep8, sgStep4, sgStep10+sgStep8).TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
}

// ---- search ----

// settingsHit is one searchable setting: its title, the section it is in,
// the card anchor it scrolls to (a2Card / a2Mark ids, or none), and for a
// provider the one to select.
type settingsHit struct {
	id, title, tab, anchor, provider string
	page                             bool // the section itself
	hay                              string
}

// settingsExtra are settings with their own anchor or line that the
// command palette's deep links (paletteDeep) do not name.
var settingsExtra = []struct {
	tab, anchor, key, fallback, keywords string
	goos                                 string // only on this OS, when set
}{
	{"general", "settings-general-vision-model", "settings.visionModel.title", "Vision model", "image vision model", ""},
	{"general", "settings-general-translate-to", "settings.translateTo.title", "Translate into", "translate translation", ""},
	{"general", "settings-general-startup", "settings.startup.autoStart", "Launch at login", "startup boot autostart login", ""},
	{"general", "settings-general-daemon", "settings.daemon.title", "Background daemon", "daemon headless background service launchd systemd quit channels cron 后台 常驻 守护进程 退出 保持运行 バックグラウンド デーモン фоновая служба демон", ""},
	{"general", "settings-general-start-minimized", "settings.startup.startMinimized", "Start minimized", "startup minimized hidden", ""},
	{"general", "settings-general-window", "settings.window.minimizeToTray", "Minimize to tray", "window tray minimize", ""},
	{"general", "settings-general-close-to-tray", "settings.window.closeToTray", "Close to tray", "window tray close", ""},
	{"general", "settings-general-hide-dock-icon", "settings.window.hideDockIcon", "Hide Dock icon", "dock icon hide", "darwin"},
	{"general", "settings-general-dock-icon-with-windows", "settings.window.dockIconWithWindows", "Show in Dock while a window is open", "dock icon window open", "darwin"},
	{"general", "settings-general-hide-tray-icon", "settings.window.hideTrayIcon", "Hide tray icon", "tray menu bar icon hide", ""},
	{"general", "settings-general-tray-icon-style", "settings.trayIconStyle.title", "Tray icon style", "tray icon style monochrome silhouette portrait original 托盘 图标 样式 剪影 黑白 トレイ アイコン", "windows"},
	{"general", "settings-general-confirm-quit", "settings.window.confirmQuit", "Hold ⌘Q or press it twice to quit", "quit cmd q confirm", "darwin"},
	{"general", "settings-general-windows-shell", "settings.windowsShell.title", "Windows shell", "shell bash powershell git", "windows"},
	{"workspace", "settings-workspace-chats-dir", "workspace.chatsDir", "Chat folder", "chat folder outputs files session workspace root path location directory drive disk documents 聊天 产物 位置 目录 路径 文件夹 磁盘 チャット 場所 フォルダ чат папка", ""},
	{"workspace", "settings-workspace-worktrees-dir", "workspace.worktreesDir", "Worktree folder", "worktree folder path location directory drive disk 工作树 位置 目录 路径 文件夹 磁盘 ワークツリー 場所 フォルダ рабочее дерево папка", ""},
	{"workspace", "settings-workspace-default-remote", "settings.git.defaultRemote", "Default Git remote", "git default remote origin upstream 默认远程仓库 リモート удалённый репозиторий", ""},
	{"workspace", "settings-workspace-default-base-branch", "settings.git.defaultBaseBranch", "Default base branch", "git worktree default base branch HEAD 默认基准分支 基础分支 ベースブランチ базовая ветка", ""},
	{"workspace", "settings-workspace-branch-prefix", "settings.git.branchPrefix", "Branch prefix", "git worktree branch prefix 分支前缀 ブランチ 接頭辞 префикс ветки", ""},
	{"workspace", "settings-workspace-push-after-commit", "settings.git.pushAfterCommit", "Push after commit", "git auto push after commit 提交后自动推送 コミット 自動プッシュ отправлять после коммита", ""},
	{"workspace", "settings-workspace-commit-instructions", "settings.git.commitInstructions", "Commit message instructions", "git ai commit message instructions prompt 提交信息 指令 提示词 コミットメッセージ 指示 инструкции коммита", ""},
	{"general", "settings-general-herdr", "settings.general.use.herdrOnly", "Herdr only", "use alma herdr only hide 隐藏 只用 仅 のみ 隠す", ""},
	{"general", hiddenFeaturesAnchor, "settings.features.title", "Features to show", "features hide show simplify clean declutter minimal sidebar menu panel bots boards legion gallery 功能 显示 隐藏 精简 简洁 自定义 开关 去掉 機能 表示 非表示 シンプル функции скрыть показать", ""},
	{"general", "settings-general-herdr-new-workspaces", "settings.general.herdrNewWorkspaces", "New workspaces open in", "herdr core tui workspace backend default 工作区 默认 ワークスペース", ""},
	{"general", "settings-general-herdr-recaps", "settings.general.herdrRecaps", "Recap an agent chat when you come back to it", "recap summary agent herdr tool model 回顾 摘要 振り返り", ""},
	{"general", "settings-general-herdr-show-perm-button", "settings.general.herdrShowPermissionButton", "Show Herdr permission mode button", "permission mode shield button hide herdr sidebar toolbar 权限 盾牌 按钮 隐藏 権限 シールド ボタン", ""},
	{"general", "settings-general-auto-switch-sidebar", "settings.general.autoSwitchSidebar", "Auto-switch sidebar between Alma and Herdr", "auto switch sidebar jump herdr alma legion cross 自动 跳转 切换 侧边栏 军团 工兵 自動切替 サイドバー", ""},
	{"general", "settings-general-sync-sidebar-host", "settings.general.syncSidebarHost", "Sync computer switch between Alma and Herdr", "sync computer host switch remote herdr alma independent 同步 联动 切换 电脑 主机 远程 独立 コンピュータ 同期", ""},
	{"general", hdsAgentsAnchor, "settings.general.codingAgents", "Coding agents", "coding agents install installed detect cli claude code codex antigravity agy opencode amp 安装 检测 编程 智能体 インストール", ""},
	{"general", hdsAccountsAnchor, "settings.general.agentAccounts", "Agent accounts", "account accounts login profile switch multiple claude code codex subscription CLAUDE_CONFIG_DIR CODEX_HOME 账号 账户 多账号 切换 登录 アカウント 切り替え аккаунт", ""},
	{"general", hdsDefaultAgentAnchor, "settings.general.herdrDefaultAgent", "Default agent for new Herdr chats", "default agent new tab chat herdr claude code codex pi omp terminal 默认 智能体 新建 会话 聊天 デフォルト エージェント", ""},
	{"general", "settings-general-chat-notifications", "herdr.notify.chat", "Notify when a chat finishes", "chat reply notification notifications desktop alma 对话 回复 完成 通知 提醒 チャット 返信 通知", ""},
	{"general", "settings-general-herdr-notifications", "herdr.notify.setting", "Notify when an agent asks or finishes", "herdr notification agent notifications", ""},
	{"general", "settings-general-agent-sleep", "settings.general.agentSleep.title", "Put idle agents to sleep", "idle agent sleep quit exit herdr 空闲 休眠 退出 自动 スリープ 終了", ""},
	{"general", "settings-general-keep-awake", "settings.general.keepAwake", "Keep the computer awake while agents work", "keep awake sleep prevent caffeinate power laptop idle", ""},
	{"general", "settings-general-auto-resume-limit", "settings.general.autoResumeUsageLimit", "Resume after usage limits", "rate limit usage limit 429 snooze auto resume continue 限流 额度 延后 自动恢复 继续 上限 スヌーズ 再開", ""},
	{"general", "settings-general-notification-sound", "herdr.notify.sound", "Notification sound", "notification sound chime", ""},
	{"general", "settings-general-mute-lead-children", "herdr.notify.muteLeadChildren", "Mute Lead child threads", "lead child thread mute notifications silence 静音 子线程 通知 子スレッド ミュート 通知", ""},
	{"general", "settings-general-screen-context", "settings.generalUi.injectScreenContext", "Inject live screen context", "quick chat screen context ocr", "darwin"},
	{"general", "settings-general-ambient-mode", "settings.generalUi.ambientMode", "Start in ambient (click-through) mode", "quick chat ambient click-through", ""},
	{"general", "settings-general-title-follows", "settings.toolModel.titleFollows", "Update titles as the conversation moves on", "thread title follows conversation rename auto", ""},
	{"general", "settings-general-title-instructions", "settings.toolModel.titleInstructions", "Title instructions", "thread title naming prompt", ""},
	{"general", "settings-general-tool-thinking", "settings.toolModel.thinking", "Tool model thinking", "tool model thinking reasoning effort 工具模型 工具模型思考强度 思考 强度 推理 思考レベル", ""},
	{"general", "settings-general-plugin-badge", "settings.plugins.sidebarBadge", "Show plugin update badge in the sidebar", "plugin update badge sidebar 插件 更新 プラグイン", ""},
	{"general", "settings-general-logs", "settings.general.openLogFolder", "Open log folder", "logs log folder debug crash 日志 ログ", ""},
	{"general", "settings-general-editor", "settings.codingAgent.editor", "Open workspaces in", "editor ide workspace open", ""},
	{"agents", "settings-agents-subagents", "settings.agents.subagents", "Sub-agents", "subagent sub-agent task tool delegate 子代理 サブエージェント", ""},
	{"about", "settings-about-update-schedule", "settings.about.schedule.title", "Check for updates", "update updates schedule daily time interval manual 更新 检查 每天 アップデート 毎日", ""},
	{"about", "settings-about-auto-restart", "settings.about.autoRestart", "Restart automatically after updating", "update restart relaunch automatic 更新 重启 自动 再起動", ""},
	{"about", "settings-about-auto-download", "settings.about.autoDownload", "Download updates automatically", "update download automatic 更新 下载 ダウンロード", ""},
	{"general", "settings-general-analytics", "settings.general.analytics.enable", "Enable anonymous analytics", "analytics telemetry privacy", ""},
	{"chat", "settings-chat-selection-actions", "settings.chat.selectionActions.title", "Ask about selected text", "selection actions selected text", ""},
	{"chat", "settings-chat-auto-settle", "settings.chat.autoSettle.title", "Mark inactive threads Done", "auto settle inactive done inbox", ""},
	{"chat", "settings-chat-auto-archive", "settings.chat.autoArchive.title", "Auto-archive inactive chats", "auto archive inactive old idle chats threads", ""},
	{"network", "settings-network-llm", "settings.network.llmTimeouts", "AI generation timeouts", "timeout stream idle llm tool model background 超时 工具模型 后台 タイムアウト", ""},
	{"network", "settings-network-remote-routes", "settings.network.remoteRoutes", "Remote computers", "remote computer route lan local network tailscale tailnet vpn easytier zerotier wireguard relay direct 虚拟局域网 远程 路线 中继 リモート", ""},
	{"ui", "settings-ui-haptics", "settings.ui.haptics", "Trackpad haptics", "haptics trackpad feedback", "darwin"},
	{"ui", "settings-ui-haptics-style", "settings.ui.hapticsStyle", "Ratchet style", "haptics trackpad style", "darwin"},
	{"ui", "settings-ui-haptics-strength", "settings.ui.hapticsStrength", "Strength", "haptics trackpad strength", "darwin"},
	{"ui", "settings-ui-code-font", "settings.ui.codeFontFamily", "Code font", "code font monospace mono inline block 代码字体 代码 等宽 コードフォント моноширинный", ""},
	{"ui", "settings-ui-font-size", "settings.ui.fontSize", "Font size", "font size text", ""},
	{"ui", "settings-ui-chat-width", "settings.ui.chatWidth", "Chat width", "chat width column max narrow wide centre center layout 聊天宽度 居中 收窄 布局", ""},
	{"ui", "settings-ui-reply-style", "settings.ui.replyStyle", "Reply style", "reply style classic reading typography font size line height compact 回复排版 经典 阅读 字号 行距 紧凑", ""},
	{"ui", "settings-ui-strong-color", "settings.ui.strongColor", "Bold text color", "bold strong text color colour highlight emphasis 加粗 粗体 文字 颜色 强调", ""},
	{"ui", "settings-ui-diff-preview", "settings.ui.showEditDiffPreview", "Show edit diff preview", "diff edit preview", ""},
	{"ui", "settings-ui-confirm-close", "settings.ui.terminalConfirmClose", "Ask before closing a running terminal", "terminal close confirm kill running process", ""},
	{"ui", "settings-ui-terminal-font-size", "settings.ui.terminalFontSize", "Font size", "terminal font size", ""},
	{"ui", "settings-ui-terminal-shell", "settings.ui.terminalShell", "Shell", "terminal shell zsh bash fish powershell pwsh cmd git bash program", ""},
	{"ui", "settings-ui-large-corners", "settings.ui.largeWindowCorners", "Large window corners (26px)", "window corners radius rounded large 26 窗口 圆角 大圆角", "darwin"},
	{"ui", "settings-ui-translucent-glass", "settings.ui.translucentGlass", "Translucent glass", "glass vibrancy frosted translucent blur macos 玻璃 毛玻璃 透明 磨砂 半透明", "darwin"},
	{"ui", "settings-ui-project-recent", "settings.ui.projectRecentLimit", "Recent chats per project", "recent chats per project sidebar limit count 最近 对话 项目 数量", ""},
	{"ui", "settings-ui-project-thread-sort", "settings.ui.projectThreadSort", "Project chat order", "project chat order sort recent activity manual drag top sidebar 项目 聊天 排序 最近 活动 手动 拖动 置顶 並び替え", ""},
	{"ui", "settings-ui-show-lead-unread", "settings.ui.showLeadChildrenInUnread", "Show lead child chats in Unread", "lead child sub chats sessions unread list badge notification 子会话 未读 清单 提醒 リード 子セッション 未読", ""},
	{"ui", "settings-ui-fold-lead", "settings.ui.foldLeadThreads", "Fold a lead's chats under it", "lead sub chats threads children fold collapse nested sidebar default 子会话 收起 折叠 主会话 サブ 折りたたむ", ""},
	{"ui", "settings-ui-bot-dm-view", "settings.ui.botDMChatView", "Bot DMs in the chat view", "bot dm direct message private chat view bubble bubbles classic normal font 机器人 私聊 私信 气泡 普通 聊天 视图 字体 排版 ボット 吹き出し 表示", ""},
	{"ui", "settings-ui-merge-agents", "settings.ui.sidebarMergeAgents", "Herdr agents in Alma's sidebar", "herdr agents merge merged unified combine one sidebar list alma threads together 合并 侧边栏 统一 エージェント 統合 サイドバー", ""},
	{"ui", "settings-ui-switcher-track", "settings.ui.sidebarSwitcherTrack", "Sidebar switcher background", "sidebar switcher toggle capsule pill background track alma herdr 胶囊 背景", ""},
	{"ui", "settings-ui-reset-layout", "layout.reset", "Reset Layout", "layout reset width panel", ""},
	{"chat", "settings-chat-collapse-reasoning", "settings.chat.autoCollapseReasoning", "Fold thinking", "reasoning thinking thoughts collapse fold expand default 思考 推理 折叠 收起 展开 默认 思考プロセス 折りたたむ", ""},
	{"chat", "settings-chat-new-chat-suggestions", "settings.chat.showNewChatSuggestions", "Show suggested prompts on new chats", "suggested prompts new chat suggestions pills empty hero 推荐 提示词 新对话 おすすめ プロンプト", ""},
	{"chat", "settings-chat-incognito-default", "settings.chat.incognitoByDefault", "Start new chats in incognito", "incognito private memory new chat default 无痕 隐身 默认 シークレット", ""},
	{"chat", "settings-chat-open-links", "settings.chat.openLinksInApp", "Open links in the built-in browser", "links browser open", ""},
	{"chat", "settings-chat-copy-on-select", "settings.chat.copyOnSelect", "Copy text as you select it", "copy on select selection clipboard terminal mouse drag auto copy 划选 选择 选中 复制 剪贴板 终端 自动 選取 複製 選択 コピー 복사", ""},
	{"chat", "settings-chat-click-code", "settings.chat.clickCodeToCopy", "Click inline code to copy it", "copy inline code click clipboard backtick path 行内代码 单击 点击 复制 行內 按一下 複製 インラインコード クリック コピー 복사", ""},
	{"chat", "settings-chat-agent-follow-up", "settings.chat.agentFollowUpBehavior.title", "Enter while an agent works", "enter agent working follow-up steer queue interrupt stop send 回车 智能体 打断 停下 发送 排队 エージェント 停止 送信", ""},
	{"chat", "settings-chat-browser-pip", "settings.chat.browserAutoPip", "Show a floating browser while the AI uses it", "pip picture-in-picture browser floating 画中画 悬浮 浏览器 ピクチャーインピクチャー", ""},
	{"chat", "settings-chat-browser-pip-top", "settings.chat.browserPipAboveApps", "Keep picture-in-picture above other apps", "pip picture browser floating always on top other apps 画中画 置顶 悬浮 最前 前面", ""},
	{"computer-use", "settings-cu-pip", "settings.computerUse.pipTitle", "Picture-in-picture", "pip picture computer use desktop screen floating 画中画 悬浮 操控电脑 桌面 ピクチャーインピクチャー", "darwin"},
	{"chat", "settings-chat-sound-preset", "settings.chatUi.soundPreset", "Sound preset", "sound preset synth", ""},
	{"chat", "settings-chat-sound-volume", "settings.chatUi.volume", "Volume", "sound volume", ""},
	{"chat", "settings-chat-max-turn-minutes", "settings.chat.maxTurnMinutes", "Turn time limit", "run limit turn time minutes duration cap stop 运行限制 时长 上限 分钟", ""},
	{"chat", "settings-chat-max-turn-cost", "settings.chat.maxTurnCostUsd", "Turn cost limit", "run limit turn cost usd dollars credits budget cap stop 运行限制 费用 上限 美元 预算", ""},
	{"chat", "settings-chat-acp-idle-timeout", "settings.chat.acpIdleTimeoutMinutes", "ACP agent idle timeout", "acp agent idle timeout reap reclaim session resume prompt cache claude codex 空闲 回收 超时 会话 缓存", ""},
	{"chat", "settings-chat-alma-card", "settings.chat.sidebarAlmaCard", "Alma card at the top of the sidebar", "alma card sidebar top main conversation hide 侧边栏 卡片 顶部 隐藏 主对话", ""},
	{"chat", "settings-chat-companion", "settings.chat.companionEnabled", "Companion persona", "companion persona emotion fatigue selfie personality evolution soul plain assistant 拟人 陪伴 情绪 疲劳 自拍 性格 纯助手", ""},
	{"chat", "settings-chat-acp-max-idle", "settings.chat.acpMaxIdleSessions", "Idle ACP agents kept", "acp agent idle processes cap limit kept warm 空闲 进程 上限 数量", ""},
	{"chat", "settings-chat-codex-ephemeral-chats", "settings.chat.codexEphemeralChats", "Temporary Codex sessions in chats", "codex acp ephemeral temporary session history record rollout ~/.codex/sessions 临时 会话 记录 聊天 一時 セッション 履歴", ""},
	{"chat", "settings-chat-codex-ephemeral-scheduled", "settings.chat.codexEphemeralScheduled", "Temporary Codex sessions in scheduled tasks", "codex acp ephemeral temporary session history record rollout ~/.codex/sessions cron heartbeat 临时 会话 记录 定时任务 一時 セッション 履歴 スケジュール", ""},
	{"chat", "settings-chat-image-offload", "settings.chat.imageOffloadAt", "Images kept in a request", "image images offload screenshots context cache relay limit threshold path 图片 截图 上下文 缓存 卸载 阈值 数量", ""},
	{"chat", "settings-chat-fallback-models", "settings.chat.fallbackModels.title", "Backup models", "backup model fallback failover priority order switch next limit quota unavailable 备用 模型 优先级 自动切换 顺序 额度 不可用", ""},
	{"chat", "settings-chat-compact-threshold", "settings.chat.autoCompact.threshold", "Compaction threshold", "compact threshold context", ""},
	{"chat", "settings-chat-compact-keep", "settings.chat.autoCompact.keepRecentMessages", "Keep recent turns", "compact keep recent turns", ""},
	{"chat", "settings-chat-compact-model", "settings.chat.autoCompact.summaryModel", "Compaction model", "compact summary model", ""},
	{"chat", "settings-chat-live-mode", "liveTranslate.mode.title", "Agent replies", "live translation translate bilingual original agent replies 实时翻译 翻译 双语 译文 原文 emphasize highlight fade 突出 强调 变淡", ""},
	{"chat", "settings-chat-live-lang", "liveTranslate.languages", "Languages", "live translation language source target translate from into auto detect 实时翻译 源语言 目标语言 自动检测 语言", ""},
	{"chat", "settings-chat-live-model", "liveTranslate.model", "Live translation model", "live translation model 翻译 模型", ""},
	{"whisper", "settings-whisper-enabled", "settings.whisper.enableWhisper", "Enable speech input", "speech voice input microphone whisper", ""},
	{"whisper", "settings-whisper-language", "settings.whisper.language", "Recognition language", "speech language whisper", ""},
	{"whisper", "settings-tts-auto-read", "settings.readAloud.autoReadReplies", "Auto-read chat replies", "read aloud tts speak replies", ""},
	{"whisper", "settings-tts-read-notifications", "settings.readAloud.readNotifications", "Read notifications aloud", "read aloud tts notifications", ""},
	{"bots", "settings-bots-roster", "settings.bots.heading", "Personal bots", "personal bots soul persona dm template 个人 机器人 人格 私聊 模板 ボット боты", ""},
	{"bots", "settings-bots-rooms", "settings.bots.roomsHeading", "Bot rooms", "bot rooms collaborative group goal board 协作 房间 群聊 目标看板 ルーム комнаты", ""},
	{"data", dataSharedPagesAnchor, "settings.data.sharedPages.title", "Shared web pages", "shared web pages cards share server url token link passcode 分享 网页 卡片 服务器 链接 访问密码 共有 ページ", ""},
}

// settingsDeepAnchors moves the command palette's deep links (paletteDeep,
// generated) from the old cards to the rows that now hold each setting.
var settingsDeepAnchors = map[string]string{
	"deep:chat.streaming":         "settings-chat-streaming",
	"deep:chat.tokenUsage":        "settings-chat-token-usage",
	"deep:chat.markdown":          "settings-chat-markdown",
	"deep:chat.singleDollarMath":  "settings-chat-single-dollar",
	"deep:chat.infographic":       "settings-chat-infographic",
	"deep:chat.autoSuggestions":   "settings-chat-suggestions",
	"deep:ui.density":             "settings-ui-density",
	"deep:ui.sidebarWidth":        "settings-ui-sidebar-width",
	"deep:ui.lineNumbers":         "settings-ui-line-numbers",
	"deep:ui.wordWrap":            "settings-ui-word-wrap",
	"deep:ui.minimap":             "settings-ui-minimap",
	"deep:ui.systemCaret":         "settings-ui-system-caret",
	"deep:ui.toolCardExpand":      "settings-chat-tool-calls",
	"deep:ui.persistTerminals":    "settings-ui-persist-terminal",
	"deep:ui.terminalCursorBlink": "settings-ui-cursor-blink",
	"deep:whisper.model":          "settings-whisper-model",
	"deep:tts.provider":           "settings-tts-provider",
}

// deepAnchor is it's anchor on the page as drawn now.
func deepAnchor(it paletteDeepItem) string {
	if a, ok := settingsDeepAnchors[it.id]; ok {
		return a
	}
	return it.anchor
}

// settingsIndex is every searchable setting, in the language in use:
// the sections, the cards and lines with anchors, the shortcuts and the
// providers the window has loaded.
func (a *App) settingsIndex() []settingsHit {
	var out []settingsHit
	add := func(h settingsHit, kw ...string) {
		if !a.swTabShown(h.tab) && !a.swMineTab(h.tab) || !a.swAnchorShown(h.tab, h.anchor) {
			return
		}
		pageName := ""
		if t, ok := settingsTabByID(h.tab); ok {
			pageName = t.name()
		}
		h.hay = strings.ToLower(h.title + " " + pageName + " " + strings.Join(kw, " "))
		out = append(out, h)
	}
	for _, t := range settingsTabs {
		add(settingsHit{id: "page:" + t.id, title: t.name(), tab: t.id, page: true}, t.id, settingsSearchKeywords[t.id])
	}
	for _, it := range paletteDeep {
		add(settingsHit{id: it.id, title: i18n.T(it.labelKey, it.label), tab: it.tab, anchor: deepAnchor(it)}, it.keywords...)
	}
	for _, it := range settingsExtra {
		if it.goos != "" && it.goos != runtime.GOOS ||
			it.anchor == "settings-ui-large-corners" && !n1LargeCornersOffered() ||
			it.anchor == "settings-general-daemon" && !a.daemonRowShown() {
			continue
		}
		add(settingsHit{id: "extra:" + it.key, title: i18n.T(it.key, it.fallback), tab: it.tab, anchor: it.anchor}, it.keywords, it.fallback)
	}
	for _, k := range kbSConfigs {
		name, _ := k.name()
		add(settingsHit{id: "kb:" + k.id, title: name, tab: "keybindings", anchor: kbSAnchor(k.id)}, "shortcut keybinding", k.label)
	}
	// Each scheduled task by its name, so a search for it lands on its card
	// (beyond T3Code #35715, which finds the page). The list loads with the
	// first search, as it does when the page opens.
	cs := pageState[cronState](&a.sw, "cron")
	if !cs.asked && a.client != nil {
		cs.asked = true
		a.cronLoad(cs)
	}
	for _, j := range cs.jobs {
		if j.Name != "" {
			add(settingsHit{id: "cron:" + j.ID, title: j.Name, tab: "cron", anchor: "settings-cron-" + j.ID}, "scheduled task cron")
		}
	}
	for _, pr := range a.sw.providers {
		if pr.Name != "" {
			add(settingsHit{id: "provider:" + pr.ID, title: pr.Name, tab: "providers", provider: pr.ID}, pr.ID, pr.Type)
		}
	}
	return out
}

// settingsSearch is the index's hits for query: every term in the title,
// the section's name or the keywords; titles that start with the query
// come first, then titles that hold it, then the rest, in index order.
func (a *App) settingsSearch(query string) []settingsHit {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	terms := strings.Fields(q)
	var hits []settingsHit
	var rank []int
	seen := map[string]bool{}
next:
	for _, h := range a.settingsIndex() {
		for _, term := range terms {
			if !strings.Contains(h.hay, term) {
				continue next
			}
		}
		key := h.tab + "\x00" + h.title
		if seen[key] {
			continue
		}
		seen[key] = true
		title := strings.ToLower(h.title)
		r := 2
		switch {
		case strings.HasPrefix(title, q):
			r = 0
		case strings.Contains(title, q):
			r = 1
		}
		hits = append(hits, h)
		rank = append(rank, r)
	}
	idx := make([]int, len(hits))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return rank[idx[i]] < rank[idx[j]] })
	out := make([]settingsHit, len(hits))
	for i, k := range idx {
		out[i] = hits[k]
	}
	return out
}

// settingsSearchState is the search box's: the keyboard's row, the query
// it was for, and requests to focus the box or bring the row into view.
type settingsSearchState struct {
	sel    int
	query  string
	focus  bool
	scroll bool
	hits   []settingsHit // this frame's results
}

// settingsSearchKeys is / and ⌘F: the search box takes the focus, on /
// only when no text field has it (it is typed there), on ⌘F from
// anywhere.
func (a *App) settingsSearchKeys(c *ui.Context) {
	if c.Shortcut(ui.Cmd, ui.KeyF) || (!c.TextFocused() && c.Shortcut(0, ui.KeySlash)) {
		a.sw.srch.focus = true
	}
}

// settingsJump opens a hit: its section, its card (scrolled to and
// pulsed), and for a provider that provider. The results stay, as macOS
// Settings keeps them (Discord: Ian): the hit opened is the row marked,
// another is one click away, and Esc or the box's × ends the search.
func (a *App) settingsJump(h settingsHit) {
	s := &a.sw
	if a.swMineTab(h.tab) {
		a.swSwitchTo(herdr.LocalHostID, h.tab, h.anchor) // rc_settings_pick.go
		return
	}
	s.tab, a.settingsTab = h.tab, h.tab
	a.settingsAnchor = h.anchor
	if h.provider != "" {
		st := pageState[provState](s, "providers")
		st.active, st.activeInit = h.provider, true
	}
	for i, x := range s.srch.hits {
		if x.id == h.id {
			s.srch.sel = i
		}
	}
	if s.win != nil {
		s.win.Invalidate()
	}
}

// settingsSearchInputKeys is the search box's Up, Down, Enter and Esc.
func (a *App) settingsSearchInputKeys(in ui.Element) {
	s := &a.sw
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Mods != 0 {
			return false
		}
		n := len(s.srch.hits)
		switch k.Key {
		case ui.KeyDown:
			if n > 0 {
				s.srch.sel = (s.srch.sel + 1) % n
				s.srch.scroll = true
			}
		case ui.KeyUp:
			if n > 0 {
				s.srch.sel = (s.srch.sel - 1 + n) % n
				s.srch.scroll = true
			}
		case ui.KeyEnter:
			if s.srch.sel < n {
				a.settingsJump(s.srch.hits[s.srch.sel])
			}
		case ui.KeyEscape:
			if s.search == "" {
				return false // the window's Esc closes it
			}
			s.search = ""
		default:
			return false
		}
		return true
	})
}

// settingsResults draws the hits in place of the section list.
func (a *App) settingsResults(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	s.loadProviders(a) // providers are searchable too
	if s.search != s.srch.query {
		s.srch.query, s.srch.sel = s.search, 0
	}
	s.srch.hits = a.settingsSearch(s.search)
	if s.srch.sel >= len(s.srch.hits) {
		s.srch.sel = 0
	}
	if len(s.srch.hits) == 0 {
		ui.Text(c, i18n.T("settings.noSettingsFound", "No settings found")).Padding(sgStep12, sgStep20).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Start)
		return
	}
	ui.Column(c).Padding(0, 0, sgStep6, 0).Children(func() {
		for i, h := range s.srch.hits {
			a.settingsResultRow(c.Key("hit-"+h.id), p, h, i == s.srch.sel)
		}
	})
	s.srch.scroll = false
}

func (a *App) settingsResultRow(c *ui.Context, p *theme.Palette, h settingsHit, sel bool) {
	s := &a.sw
	b := ui.ButtonBase(c).Padding(sgStep6, sgStep20).Gap(sgStep2).Column().AlignItems(ui.Stretch).Label(h.title)
	fg := p.SidebarForeground
	if sel || b.Hovered() {
		b.Background(p.SidebarAccent)
		fg = p.SidebarAccFg
	}
	b.Transition(colorFade(hoverDuration))
	if sel && s.srch.scroll {
		b.ScrollIntoView()
	}
	b.Children(func() {
		ui.Text(c, h.title).FontSize(textSm).FontWeight(500).LineHeight(1.25).LetterSpacing(-0.025 * textSm).
			TextColor(fg).TextAlign(ui.Start).MaxLines(2).Ellipsis("…")
		if !h.page {
			if t, ok := settingsTabByID(h.tab); ok {
				ui.Text(c, t.name()).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
					TextAlign(ui.Start).MaxLines(1).Ellipsis("…")
			}
		}
	})
	if b.Clicked() {
		a.settingsJump(h)
	}
}
