package app

import (
	"encoding/json"
	"fmt"
	"log"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The Settings window (src/pages/SettingsWindow.tsx): a second 980×740
// window with a floating, grouped section list on the left and the active
// section on the right. Edits go to a local copy of the settings, and
// every change is written back on its own (settingsAutosave): at once for
// a click, 300ms after the last keystroke in a text field.

// settingsWindow is the Settings window's state.
type settingsWindow struct {
	m2SelRadius float32 // m2: sSelect trigger radius when not swCardRadius
	win         *mygo.Window
	opening     bool
	viewTab     string   // the page view-in last played for
	pageTop     float32  // the page scroll area's top last frame: the header (or a retro look's tab strip) above it
	glide       navGlide // the nav's sliding selection

	base   uintptr        // the settingsTree local was copied from
	local  map[string]any // the edited copy of the settings
	saved  map[string]any // what the backend has, as local started from
	saving bool
	sent   map[string]any // the copy a save in flight writes
	search string
	tab    string

	// settingsAutosave: local as last seen changed, and when; the copy
	// whose save failed (not retried until it changes again).
	seen   map[string]any
	editAt time.Time
	failed map[string]any

	srch settingsSearchState // settings_search.go

	sel      map[string]*selectState // open Select dropdowns, by id
	navHover string

	// The computer menu over the section list (rc_settings_pick.go), and
	// the other computer's Settings window this one opens in place of.
	hostMenu bool
	hostPres presence
	replaces *mygo.Window

	// The sidebar's More fold (settings_search.go): open, read from the
	// prefs yet, the tab it last saw, and a row to bring into view.
	foldOpen, foldInit bool
	foldTab            string
	navReveal          bool

	toolPick, visionPick modelPick
	skillPick            modelPick // Chat → Tools: chat.skillModel
	fallbackPick         modelPick // Chat → Advanced: chat.fallbackModels (settings_fallback.go)
	ltPick               modelPick // Chat → Advanced: liveTranslation.model (lt_settings.go)
	providers            []api.Provider
	providersAsked       bool

	// pages holds each section's own state (see pageState), so a
	// settings_<tab>.go needs no field here. It goes with the window.
	pages map[string]any

	// kept is what sections left as an earlier Settings window closed
	// (swKeepers): a half-filled dialog, the provider that was open. A
	// section takes its own back on first use (pageState) and revived
	// lists those whose swRevivers have not run yet.
	kept    map[string]any
	revived []string
}

// pageState is a section's state of type T under key, made on first use
// and kept while the Settings window is open:
//
//	st := pageState[mcpState](&a.sw, "mcp")
func pageState[T any](s *settingsWindow, key string) *T {
	if s.pages == nil {
		s.pages = map[string]any{}
	}
	if v, ok := s.pages[key].(*T); ok {
		return v
	}
	if v, ok := s.kept[key].(*T); ok { // left by the window before (swKeep)
		delete(s.kept, key)
		s.pages[key] = v
		s.revived = append(s.revived, key)
		return v
	}
	v := new(T)
	s.pages[key] = v
	return v
}

// swKeepers say, as the Settings window closes, what of a section's state
// the next window starts from (X: @gpt666666): a dialog being filled in
// — a key copied from the browser, a sign-in finishing there — comes back
// as it was, on the page it was on. A keeper returns nil when there is
// nothing to keep (Cancel and a successful save close the dialog, so
// nothing is). It lives in memory only, for the app's lifetime.
var swKeepers = map[string]func(a *App, st any) any{}

// swRevivers refetch what a kept section shows, once it is drawn again in
// a new window: its lists may have changed meanwhile.
var swRevivers = map[string]func(a *App, st any){}

// swKeep is what the closing window's sections leave to the next one,
// with what an earlier window left that was not taken back yet.
func (a *App) swKeep() map[string]any {
	kept := map[string]any{}
	for k, v := range a.sw.kept {
		kept[k] = v
	}
	for key, st := range a.sw.pages {
		keep := swKeepers[key]
		if keep == nil {
			continue
		}
		if v := keep(a, st); v != nil {
			kept[key] = v
		} else {
			delete(kept, key)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// swRevive runs the revivers of the sections taken back since the last
// frame.
func (a *App) swRevive() {
	s := &a.sw
	for len(s.revived) > 0 {
		key := s.revived[0]
		s.revived = s.revived[1:]
		if fn := swRevivers[key]; fn != nil && s.pages[key] != nil {
			fn(a, s.pages[key])
		}
	}
}

// swClosed resets the window's state as it closes, keeping what the
// sections ask to (swKeepers).
func (a *App) swClosed() {
	a.tcEndHover()
	a.a2LeaveWindow()
	kept := a.swKeep()
	a.sw = settingsWindow{kept: kept}
	a.settingsOpen = false
}

type settingsTab struct {
	id, key, fallback string
	icon              *ui.SVG
}

// settingsTabs is allSettingsTabs, in order. key is the i18n key of the
// name, empty where the Electron build hardcodes it.
var settingsTabs = []settingsTab{
	{"general", "settings.general.title", "General", snCog},
	{"providers", "settings.providers.title", "Providers", snBot},
	{"agents", "settings.agents.title", "Agents", snGitBranch},
	{"channels", "settings.channels.title", "Channels", snRadio},
	{"workspace", "workspace.title", "Projects", snFolderOpen},
	{"git", "settings.git.title", "Git", snGitCommit},
	{"chat", "settings.chat.title", "Chat", snMessageCircleMore},
	{"imageGen", "settings.imageGen.title", "Image generation", snImage},
	{"rtkSavings", "settings.rtk.title", "Token savings", snZap},
	{"prompts", "settings.prompts.title", "Prompts", snSparkles},
	{"memory", "settings.memory.title", "Memory", snBrain},
	{"activity", "settings.activityRecorder.title", "Activity recorder", snActivity},
	{"computer-use", "settings.computerUse.title", "Computer use", snCpu},
	{"appshots", "", "Appshots", snCamera},
	{"mcp", "settings.mcp.title", "MCP servers", snPlug},
	{"skills", "settings.skills.title", "Skills", snWandSparkles},
	{"plugins", "settings.plugins.title", "Plugins", snPuzzle},
	{"hooks", "settings.hooks.title", "Hooks", snWebhook},
	{"cron", "settings.cron.title", "Scheduled tasks", snClock}, // ux25_cron.go
	// Voice: speech input and Read Aloud on one page (X: @gpt666666).
	{"whisper", "settings.whisper.title", "Voice", snMic},
	{"people", "settings.people.title", "People", snUsers},
	{"websearch", "settings.webSearch.title", "Web search", snSearch},
	{"chromeRelay", "settings.chromeRelay.title", "Browser extension", snMonitorSmartphone},
	{"mobileRelay", "settings.mobileRelay.title", "Remote access", snSmartphone},
	{"team", "team.settings.title", "Team", snUsers},
	{"ui", "settings.ui.title", "User interface", snPalette},
	{"themeConfig", "settings.themeConfig.title", "Color scheme", snBrush},
	{"network", "settings.network.title", "Network", snGlobe},
	{"keybindings", "settings.keybindings.title", "Keybindings", snKeyboard},
	{"secrets", "settings.secrets.title", "Secrets", snKeyRound},
	{"data", "settings.data.title", "Data", snHardDrive},
	{"personal", "settings.personal.title", "Personal agent", d6UserRoundCheck}, // d6_settings.go
	{"bots", "settings.bots.title", "Bots & rooms", snBot},                      // settings_bots.go
	{"permissions", "settings.permissions.title", "Permissions", snShield},
	{"usage", "settings.usage.title", "Usage", snChartColumn},
	{"about", "settings.about.title", "About", snInfo},
}

func (t settingsTab) name() string {
	n := t.fallback
	if t.key != "" {
		n = i18n.T(t.key, t.fallback)
	}
	return n
}

// settingsSearchKeywords is SETTINGS_SEARCH_KEYWORDS, keyed as the
// Electron build keys it (by tab id where they agree).
var settingsSearchKeywords = map[string]string{
	"general":           "tool model vision coding agent app icon language default notification herdr 通用 工具模型 视觉 语言 图标 通知 智能体",
	"providers":         "api key base url model openai anthropic gemini copilot provider 供应商 密钥 模型",
	"agents":            "agent subagent profile crew 智能体 代理",
	"channels":          "telegram discord feishu lark dingtalk weixin wechat raft bot channel 频道 飞书 钉钉 微信 external 外部对话 会话列表",
	"projects":          "project workspace folder 项目 工作区",
	"git":               "git commit message language 提交 信息 语言",
	"chat":              "auto compact context memory message stream 聊天 压缩 上下文 记忆",
	"image-generation":  "image generation draw picture 图片 生图 画图",
	"token-savings":     "token savings cost cache rtk 省钱 成本 缓存",
	"prompts":           "prompt template 提示词 模板",
	"memory":            "memory recall embedding 记忆 召回",
	"activity-recorder": "activity recorder screen tracking 活动 录制 屏幕",
	"computer-use":      "computer use automation control 电脑操作 自动化",
	"appshots":          "appshot screenshot capture 截图 快照",
	"mcp-servers":       "mcp server tool protocol 服务器 工具",
	"secrets":           "secret token api key credential env 密钥 令牌 凭证 环境变量",
	"skills":            "skill 技能",
	"plugins":           "plugin extension install update 插件 扩展 更新",
	"hooks":             "hook event 钩子 事件",
	"cron":              "cron schedule automation timer 定时 计划 任务 自动化",
	"speech":            "speech voice input whisper dictation tts text to speech read aloud voice output 语音 输入 听写 朗读 语音合成",
	"people":            "people contact person 联系人 人物",
	"web-search":        "web search engine 搜索 网络搜索",
	"chrome-relay":      "chrome relay edge browser use extension tab 浏览器 插件 扩展 中继 标签页",
	"remote-access":     "remote access mobile relay phone 远程 手机 移动",
	"user-interface":    "ui font size density interface appearance 界面 字体 密度 外观",
	"color-scheme":      "theme color dark light scheme win98 主题 颜色 深色 浅色 配色",
	"network":           "network proxy http socks 网络 代理",
	"keybindings":       "keyboard shortcut hotkey binding 快捷键 键位",
	"data":              "data export import backup database 数据 导出 导入 备份",
	"personal":          "personal agent background run routine budget approval dispatch routing 个人 后台 预算 审批 派发 路由",
	"bots":              "bots rooms multi-bot soul persona group chat goal board 机器人 房间 群聊 协作 目标看板 ボット ルーム グループチャット 目標ボード боты комнаты групповой чат доска целей",
	"permissions":       "permission tool approval allow 权限 批准",
	"usage":             "usage statistics tokens cost 用量 统计 花费",
	"about":             "about version update release 关于 版本 更新",
}

// settingsMatch is matchesSettingsSearch: every whitespace-separated term
// is in the name, the id or the section's keywords.
func settingsMatch(t settingsTab, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	hay := strings.ToLower(t.name() + " " + t.id + " " + settingsSearchKeywords[t.id])
	for _, term := range strings.Fields(q) {
		if !strings.Contains(hay, term) {
			return false
		}
	}
	return true
}

// ---- window ----

// showSettings opens the Settings window on tab (or keeps its tab when
// empty), or brings it forward when it is open.
func (a *App) showSettings(tab, anchor string) {
	if a.rc.dock { // the remote chat's window, one a computer
		if k := a.rc.parent.rcKid(a.rc.host); k != nil {
			k.showSettings(tab, anchor)
		}
		return
	}
	if a.rc.parent != nil { // the host's Settings (rc_settings.go)
		t, ok := a.rcSettingsTab(tab)
		if !ok {
			a.rc.parent.showSettings(tab, anchor)
			return
		}
		tab = t
		a.startRcSettingsLoad() // read again each time: the host may have changed them
	}
	if tab == "tts" { // Read Aloud is a group of the Voice page now
		tab = "whisper"
		if anchor == "" {
			anchor = "settings-tts-provider"
		}
	}
	if tab != "" {
		a.settingsTab = tab
		a.sw.tab = tab
	}
	a.settingsAnchor = anchor
	a.settingsOpen = true
	if a.rc.parent == nil && a.swTree() == nil {
		// Opening or reopening Settings while settings haven't loaded yet
		// forces a fresh fetch (if closed) or wakes an active retry.
		a.ensureSettingsLoaded(a.sw.win == nil)
	}
	if a.sw.win != nil {
		a.sw.win.Focus()
		a.sw.win.Invalidate()
		return
	}
	a.openSettingsWindow()
}

func (a *App) openSettingsWindow() {
	if a.win == nil || a.sw.opening {
		return // headless: SettingsView is driven by the tests
	}
	a.sw.opening = true
	a.provSortAfresh(a.sw.tab) // a window opened again sorts enabled models first afresh
	if a.rc.parent == nil {
		a.c3LoginSync(true) // c3_login.go: the login item as the OS has it
	}
	// Not from inside a frame: the main window's Update runs it next.
	go a.win.Update(func() {
		a.sw.opening = false
		mac := runtime.GOOS == "darwin"
		title := "Settings"
		if a.rcRemote() {
			title += " — " + a.rcHostName()
		}
		opts := mygo.WindowOptions{
			Title: title, Width: 980, Height: 740, MinWidth: 600, MinHeight: 640,
			TitleBarStyle:   mygo.TitleBarHidden,
			BackgroundColor: "light-dark(#ffffff, #282c34)",
			CornerRadius:    VbWindowCornerRadius(), // SettingsWindow.tsx rounded-[26px] on macOS
			Content:         ui.View(a.SettingsView),
			// Its size and place are kept, as the main window's are; and off
			// macOS it draws the main window's controls, in the theme's
			// colors, not the system's black or white ones (Discord: Xylo).
			StateKey:          "settings",
			HideWindowButtons: !mac,
		}
		a.gb1Pageview("/settings") // gb1_analytics.go
		if mac {
			opts.TrafficLightPosition = &mygo.Point{X: 20, Y: 20}
		}
		w := mygo.NewWindow(opts)
		a.sw.win = w
		if prev := a.sw.replaces; prev != nil { // a computer switched (rc_settings_pick.go)
			a.sw.replaces = nil
			prev.Close()
		}
		// An edit still waiting out its debounce is written before the
		// window goes.
		w.OnClose(func(*mygo.CloseEvent) { a.saveSettings() })
		w.OnClosed(func() { a.update(a.swClosed) })
	})
}

// closeSettings is handleCloseWindow; an edit not written yet is written
// first (the window's OnClose does it there).
func (a *App) closeSettings() {
	if a.sw.win != nil {
		a.sw.win.Close()
		return
	}
	a.saveSettings()
	a.swClosed()
}

// ---- local copy ----

func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = deepCopy(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = deepCopy(e)
		}
		return s
	}
	return v
}

func (s *settingsWindow) begin(tree map[string]any) {
	if s.local != nil && (s.dirty() || reflect.ValueOf(tree).Pointer() == s.base) {
		return
	}
	s.base = reflect.ValueOf(tree).Pointer()
	if tree == nil {
		tree = map[string]any{}
	}
	s.saved, _ = deepCopy(tree).(map[string]any)
	s.local, _ = deepCopy(tree).(map[string]any)
}

func (s *settingsWindow) dirty() bool {
	return s.local != nil && !reflect.DeepEqual(s.local, s.saved)
}

// raw reads a dotted path of the local copy without falling back to
// settingsDefaults (nil when unset).
func (s *settingsWindow) raw(path string) any {
	var cur any = s.local
	for _, k := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

// get reads a dotted path of the local copy, or the renderer's default.
func (s *settingsWindow) get(path string) any {
	if cur := s.raw(path); cur != nil {
		return cur
	}
	return settingsDefaults[path]
}

func (s *settingsWindow) str(path string) string {
	v, _ := s.get(path).(string)
	return v
}

func (s *settingsWindow) on(path string) bool { return truthy(s.get(path)) }

// set writes a dotted path of the local copy, as onUpdate's section
// spreads do.
func (s *settingsWindow) set(path string, v any) {
	if s.local == nil {
		s.local = map[string]any{}
	}
	setPath(s.local, path, v)
}

// seed fills in a default a page needs to bind to in both the local copy
// and saved, so the window does not take it for an edit and save it.
func (s *settingsWindow) seed(path string, v any) {
	s.set(path, v)
	if s.saved == nil {
		s.saved = map[string]any{}
	}
	setPath(s.saved, path, deepCopy(v))
}

// revert takes back the edit of a section's key: the local copy gets what the
// backend has, or is being sent. A key it lacks goes, so that nothing is left
// to save.
func (s *settingsWindow) revert(section, key string) {
	from := s.saved
	if s.sent != nil {
		from = s.sent
	}
	had, ok := from[section].(map[string]any)
	if v, ok := had[key]; ok {
		s.set(section+"."+key, deepCopy(v))
		return
	}
	local, _ := s.local[section].(map[string]any)
	delete(local, key)
	if !ok && len(local) == 0 {
		delete(s.local, section)
	}
}

// setPath writes a dotted path of m, making the maps on the way.
func setPath(m map[string]any, path string, v any) {
	keys := strings.Split(path, ".")
	for _, k := range keys[:len(keys)-1] {
		sub, ok := m[k].(map[string]any)
		if !ok {
			sub = map[string]any{}
			m[k] = sub
		}
		m = sub
	}
	m[keys[len(keys)-1]] = v
}

// settingsDefaults are the renderer's defaults for settings a fresh
// profile has not stored yet.
var settingsDefaults = map[string]any{
	// System: follow the system language until one is picked.
	"general.language":     "",
	"general.translateTo":  "auto",
	"general.appIcon":      "default",
	"general.windowsShell": "auto",

	"general.herdrNewWorkspacesOnTui": false,                            // send-skill.ts newWorkspacesOnTui: Herdr Core first
	hiddenFeaturesPath:                tempooDefaultHiddenFeaturesAny(), // tempoo_defaults.go: curated calm defaults

	"general.chatNotifications":   true,   // d1_herdr_notify.go: default on (Discord: watsonldac)
	"general.herdrNotifications":  true,   // d1_herdr_notify.go: default on
	"general.autoDownloadUpdates": true,   // ux_autoupd.go: default on
	"general.updateSchedule":      "auto", // upd_schedule.go: every 30 minutes, as before
	"general.updateTime":          "04:00",
	"general.autoRestartUpdates":  false,
	"general.notificationSound":   true,  // d1_herdr_notify.go: default on
	"general.notificationsStay":   false, // d1_herdr_notify.go: cards leave after 5s
	"general.systemNotifications": false, // hdn_notify.go: macOS shows the card

	"general.keepAwakeWhileAgentsWork":  true, // ux22_awake.go: default on
	"general.installAgentSkills":        true, // electron/herdr/send-skill.ts: default on
	"general.herdrRecaps":               true, // electron/herdr/send-skill.ts recapsOn: default on
	"general.autoResumeUsageLimit":      true, // electron/herdr/send-skill.ts autoResumeUsageLimitOn: default on
	"general.herdrEnabled":              true, // hds_off.go: default on
	"general.herdrShowPermissionButton": true, // hds_perm.go: default on (Discord: Ian)
	"general.herdrDefaultAgent":         "",   // hds_default_agent.go: ask every time by default (X: @DesperateGuts)
	"general.almaEnabled":               true, // hds_off.go: default on
	"general.autoSwitchSidebar":         true, // hds_merge.go: default on (Discord: 毛丁)
	"general.syncSidebarHost":           true, // rc_host.go: default on (#603; Discord: tangcuyu)
	"advanced.rtkEnabled":               true, // settings_rtk.go: electron/tools/rtkBridge.ts, default on
	"screen.relockWhenPhoneLeaves":      true, // screen_relock_setting.go: electron/screen-relock.ts, default on
}

// saveSettings writes the changed top-level sections back, and the main
// window picks them up. An edit made while it is in flight stays dirty
// and goes in the next save.
func (a *App) saveSettings() {
	s := &a.sw
	if !s.dirty() || s.saving {
		return
	}
	sent, _ := deepCopy(s.local).(map[string]any)
	patch := map[string]any{}
	for k, v := range sent {
		if !reflect.DeepEqual(v, s.saved[k]) {
			patch[k] = deepCopy(v)
		}
	}
	s.saving = true
	s.sent = sent
	s.failed = nil
	write := a.settingsWrite(patch)
	go func() {
		var err error
		if write != nil {
			err = write()
		}
		a.update(func() {
			s.saving = false
			s.sent = nil
			if s.win != nil {
				s.win.Invalidate() // an edit made meanwhile saves next
			}
			if err != nil {
				log.Printf("settings: save: %v", err)
				s.failed = sent
				a.a2SaveFailed(err) // a2_settings.go: alert() over the Settings window
				return
			}
			s.saved = sent
			a.applySettings(sent)
		})
	}()
}

// swAutosaveDelay is how long an edit in a text field waits for the next
// keystroke before it is written.
const swAutosaveDelay = 300 * time.Millisecond

// settingsAutosave ends each Settings frame: a change to the local copy is
// written at once, or swAutosaveDelay after the last one while a text
// field has the focus. A copy whose save failed is not sent again until it
// changes. Controls that write the backend themselves (the theme, launch
// at login, the project folder) keep saved in step, so nothing goes twice.
func (a *App) settingsAutosave(c *ui.Context) {
	s := &a.sw
	if !s.dirty() {
		s.seen = nil
		return
	}
	if !reflect.DeepEqual(s.local, s.seen) {
		s.seen, _ = deepCopy(s.local).(map[string]any)
		s.editAt = c.Now()
	}
	if s.saving || (s.failed != nil && reflect.DeepEqual(s.local, s.failed)) {
		return
	}
	if c.TextFocused() {
		if left := swAutosaveDelay - c.Now().Sub(s.editAt); left > 0 {
			c.After(left)
			return
		}
	}
	a.saveSettings()
}

// applySettings takes a saved settings tree into the main window's state.
func (a *App) applySettings(tree map[string]any) {
	if a.rc.parent != nil { // saved on the host (rc_settings.go)
		a.rcAdoptSettings(tree)
		return
	}
	next, _ := deepCopy(tree).(map[string]any)
	a.sw.base = reflect.ValueOf(next).Pointer()
	if a.swClientOnly() { // gd1_client_settings.go: no backend, the row is all
		a.gd1TakeTree(next)
		a.gd1ApplyNetwork()
	} else {
		a.settingsTree = next
	}
	a.sbApplySettings(next)
	a.a2OnSettings(next) // a2_update.go
	if b, err := json.Marshal(tree["general"]); err == nil {
		var g struct {
			Theme    string `json:"theme"`
			Language string `json:"language"`
		}
		if json.Unmarshal(b, &g) == nil {
			if g.Theme != "" {
				a.themeSetting = g.Theme
			}
			fxApplyLanguage(b) // fx_locale.go: "" keeps the detected language
		}
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

// ---- view ----

// Measured from the Electron Settings window (ref light-s-general).
const (
	swSidebarW    = 212 // Magpie's side-nav
	swGutter      = 0
	swNavH        = mgRowH
	swNavSeam     = 1      // half the gap between nav rows
	swNavIcon     = 15     // .side-nav button svg
	swSearchH     = 26     // .sess-filter
	swTitleSize   = 14.625 // text-lg
	swTitleLH     = 22.75
	swCardRadius  = 7    // a control's corners, and a box's inside a card: the pick's (mgPickRadius)
	swSearchIcon  = 13   // the sidebar search field's magnifier
	swClearIcon   = 12   // and its clear button
	swControlH    = 26   // a field, a pick, a button: one height, so a row's controls line up
	swSidebarRMac = 19.5 // calc(26px - 0.5rem)
)

// SettingsView builds the Settings window.
func (a *App) SettingsView(c *ui.Context) {
	n4Ctx.settings = true
	defer func() { n4Ctx.settings = false }()
	p := a.palette(c)
	// ui.fontSize (and View zoom) as in the main window: origin's
	// ThemeContext sets the root font size in every window, Settings
	// too (Discord: sayagoodbyeplz).
	a.uiSApply(c)
	s := &a.sw
	a.w3Begin(p, s.win) // w3_retro.go
	s.begin(a.swTree())
	if s.tab == "" {
		s.tab = a.settingsTab
		if s.tab == "" {
			s.tab = "general"
		}
	}
	if !a.swTabShown(s.tab) { // a macOS-only section asked for elsewhere
		s.tab = "general"
	}
	if c.Shortcut(0, ui.KeyEscape) && !s.anySelectOpen() && !a.w7PlSettingsModalOpen() {
		if s.search != "" {
			s.search = "" // Esc ends a search before it closes the window
		} else {
			a.closeSettings()
		}
	}
	if c.Shortcut(ui.Cmd, ui.KeyS) {
		a.saveSettings() // edits save themselves; this only flushes a pending one
	}
	a.settingsSearchKeys(c) // settings_search.go: / and ⌘F

	mac := runtime.GOOS == "darwin"
	cgKoreanRoot(ui.Box(c).Fill().Background(p.Background)).Children(func() {
		ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
			a.settingsSidebar(c, p, mac)
			a.settingsMain(c, p)
		})
		a.w3SettingsChrome(c) // w3_settings.go: title band, controls, frame
		if webBuild {
			// A browser stacks windows in its tab, with no frame to close
			// this one by: Esc or this button goes back to the chat.
			g := ghostIcon{w: 28, radius: 6, icon: 14, fg: p.MutedForeground}
			ui.Row(c).Absolute().Top((topBarH - 28) / 2).Right(sgStep12).Children(func() {
				if g.build(c.Key("sw-web-close"), p, gwmiX, i18n.T("windowControls.close", "Close")).Clicked() {
					a.closeSettings()
				}
			})
		}
		if !mac {
			// Windows/Linux: one hairline inside the bounds is the frame.
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Border(1, p.Border).PassThrough()
		}
	})
	a.settingsSelectMenus(c, p)
	a.w7SettingsPluginUI(c, p) // w7_plugin_ui.go: plugin modals + toaster
	a.swRevive()
	a.settingsAutosave(c)
}

func (a *App) settingsSidebar(c *ui.Context, p *theme.Palette, mac bool) {
	s := &a.sw
	// Magpie's side-nav: flat on the window's --bg, parted from the page by
	// one hairline, the open section a white row (no floating card, no shadow).
	card := ui.Column(c).Width(swSidebarW).Shrink(0).Background(p.Sidebar).BorderWidth(0, 0.5, 0, 0).BorderColor(p.Border)
	card.Children(func() {
		// The main window's title strip height: at 39 the search field sat
		// 7pt under the traffic lights ("这个间距太小了").
		// Under a retro theme the title band spans the window over it, so
		// the column starts under the band (Discord: Alex).
		drag := ui.Row(c).Height(w3Num(topBarH, w3SettingsBandH()+sgStep10)).Shrink(0).DragWindow().Justify(ui.End).AlignItems(ui.Center).Padding(0, sgStep12, 0, 0)
		if a.swHostShown() { // whose settings these are, and a switch (rc_settings_pick.go)
			drag.Children(func() { a.swHostPick(c, p) })
		}
		// Magpie's .sess-filter over the section list: a white field with a
		// hairline edge, the accent edge and a soft ring while typing.
		ui.Box(c).Padding(0, sgStep10, sgStep8, sgStep10).Shrink(0).Children(func() {
			ui.Box(c).Children(func() {
				in := ui.TextInputBase(c, &s.search).PlainSelection().Placeholder(i18n.T("settings.searchSettings", "Search")).
					PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(12.5).LineHeight(1.3).
					Height(swSearchH).Radius(mgRowRadius).Background(p.Card).Border(1, p.Border).
					Padding(0, sgStep4+swClearIcon+sgStep6, 0, sgStep8+swSearchIcon+sgStep6) // the clear button; the search icon
				if s.srch.focus {
					s.srch.focus = false
					in.Focus()
				}
				a.settingsSearchInputKeys(in) // settings_search.go
				if in.Focused() && !w3On() {
					in.Border(1, p.Ring).Shadow(0, 0, 0, 3, p.Ring.Alpha(0.22))
				}
				w3Field(in) // a sunken retro field
				ui.Icon(c, siSearch).Size(swSearchIcon, swSearchIcon).TextColor(p.MutedForeground).Absolute().Left(sgStep8 + 1).Top((swSearchH - swSearchIcon) / 2).PassThrough()
				if s.search != "" {
					x := ui.ButtonBase(c).Absolute().Right(sgStep6).Top((swSearchH-swClearIcon)/2).Size(swClearIcon, swClearIcon).Label(i18n.T("common.clear", "Clear"))
					fg := p.MutedForeground
					if x.Hovered() {
						fg = p.Foreground
					}
					x.Children(func() { ui.Icon(c, siX).Size(swClearIcon, swClearIcon).TextColor(fg) })
					if x.Clicked() {
						s.search = ""
					}
				}
			})
		})
		// The grouped sections; while there is a query, the settings that
		// match it (settings_search.go).
		// Room under the last row, as much as beside it: scrolled to the
		// end, About sat on the window's bottom edge, cut by its rounded
		// corner (the user: "滑不到最底部，导致这里被切边").
		if strings.TrimSpace(s.search) != "" {
			ui.Scroll(c.Key("settings-results")).Grow(1).Children(func() {
				ui.Column(c).Padding(0, 0, swNavEndPad, 0).Children(func() { a.settingsResults(c, p) })
			})
		} else {
			ui.Scroll(c.Key("settings-nav")).Grow(1).Children(func() {
				ui.Column(c).Padding(0, 0, swNavEndPad, 0).Children(func() { a.settingsNavList(c, p) })
			})
		}
	})
}

// swNavEndPad is the space under the section list's last row: the
// search field's inset from the sidebar's sides.
const swNavEndPad = sgStep10

type navIconKey struct{}

// settingsNavRow is Magpie's side-nav row: 30 tall, 13px --fg-2 with a
// 15px --muted icon; --pill under the pointer; the open section a white
// row with a hairline ring, its name at 500 and its icon --fg.
func (a *App) settingsNavRow(c *ui.Context, p *theme.Palette, t settingsTab) {
	s := &a.sw
	active := s.tab == t.id
	name := t.name()
	// 1 above and below: the open row and the one under the pointer keep a
	// 2pt seam between their fills instead of merging (Discord DM: Been).
	b := ui.ButtonBase(c.Key("nav-"+t.id)).Height(swNavH).Margin(swNavSeam, sgStep10).Padding(0, sgStep8).Radius(mgRowRadius).
		Gap(mgNavGap).AlignItems(ui.Center).Label(name)
	fg, ic := p.SidebarForeground, p.MutedForeground
	switch {
	case w3On() && active: // the retro looks keep their own selected row
		if qq2006On() {
			fg = w3SideRow(c, b, true, p.Foreground)
			ic = fg
		} else {
			sbOnLook(b, p)
			fg, ic = p.Foreground, p.Foreground
		}
	case s.glide.row(b, active) || active: // the sliding selection is under it (mg_glide.go)
		fg, ic = p.Foreground, p.Foreground
	case b.Hovered():
		b.Background(sbHoverFill(p))
		fg, ic = p.Foreground, p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	if active && s.navReveal {
		s.navReveal = false
		b.ScrollIntoView()
	}
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	ic = fadeColor(b, navIconKey{}, ic, hoverDuration)
	b.Children(func() {
		ui.Icon(c, t.icon).Size(swNavIcon, swNavIcon).TextColor(ic)
		ui.Text(c, name).Grow(1).TextAlign(ui.Start).FontSize(mgText).FontWeight(sbRowWeight(active)).LineHeight(1.25).
			TextColor(fg).MaxLines(1).Ellipsis("…")
		a.a2NavBadge(c, p, t.id) // a2_settings.go
		if active {
			a.settingsRestoreDefaults(c, p, t.id) // settings_reset.go
		}
	})
	if b.Clicked() {
		if a.swMineTab(t.id) {
			a.swSwitchTo(herdr.LocalHostID, t.id, "") // rc_settings_pick.go
			return
		}
		if t.id != s.tab {
			a.provSortAfresh(t.id) // settings_providers_models.go
		}
		s.tab = t.id
		a.settingsTab = t.id
		if a.swTree() == nil {
			a.ensureSettingsLoaded(false)
		}
	}
}

func (a *App) settingsMain(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	var cur settingsTab
	for _, t := range settingsTabs {
		if t.id == s.tab {
			cur = t
		}
	}
	ui.Column(c).Grow(1).MinWidth(0).Children(func() {
		// Header: the section's icon and name. The window's buttons
		// sit over its right end on Windows and Linux, so it keeps
		// clear of them and holds nothing there: Restore defaults is the
		// active nav row's ↺ (Discord: Malpl3naInk, Been).
		ui.Row(c).Shrink(0).Padding(sgHeaderPadY, sgPagePadX+max(c.TitleBar().Right, a.swControlsRoom()), sgHeaderPadY, sgPagePadX).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).DragWindow().Hidden(w3On()).Children(func() {
			// Magpie's .crumb: "Settings / General", the place in --muted,
			// the slash --faint, the page at 600; no rule under it.
			ui.Row(c).Gap(mgCrumbGap).AlignItems(ui.Center).Height(swTitleLH).Children(func() {
				ui.Text(c, i18n.T("settings.title", "Settings")).FontSize(13.5).LineHeight(swTitleLH / 13.5).TextColor(p.MutedForeground).MaxLines(1)
				ui.Text(c, "/").FontSize(13.5).LineHeight(swTitleLH / 13.5).TextColor(p.Scrollbar).MaxLines(1)
				ui.Text(c, cur.name()).FontSize(13.5).FontWeight(600).LineHeight(swTitleLH / 13.5).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
			})
		})
		a.w3SettingsStrip(c, p) // w3_settings.go
		sc := ui.Scroll(c.Key("settings-content-" + s.tab)).Grow(1)
		if b := sc.Bounds(); b.H > 0 {
			s.pageTop = b.Y // a page that fills the window (Providers) stops at its bottom
		}
		sc.Children(func() {
			page := ui.Column(c).Padding(sgPageTop, sgPagePadX, sgPagePadY, sgPagePadX)
			if s.viewTab != s.tab {
				s.viewTab = s.tab
				page.Jump(viewInKey{}, 0)
			}
			mgViewIn(page)
			page.Children(func() {
				sgPage(c, func() { a.settingsTabContent(c, p, s.tab) })
			})
		})
	})
}

// settingsTabContent builds the active section.
func (a *App) settingsTabContent(c *ui.Context, p *theme.Palette, tab string) {
	if tab != "themeConfig" {
		a.tcEndHover()
	}
	if a.a2PageEnter(c, p, tab) { // a2_settings.go: loading, remount on revisit, #anchor
		return
	}
	if page := settingsPages[tab]; page != nil {
		a.settingsTabBoundary(c, p, tab, page)
		return
	}
	a.settingsPending(c, p, tab)
}

// settingsTabErrs is each App's caught settings-page panic, and the tab
// it came from: SettingsWindow's per-tab ErrorBoundary, keyed by
// activeTab so switching tabs resets it.
var settingsTabErrs = map[*App][2]string{}

// settingsTabBoundary draws page; a panic in it leaves the rest of the
// window standing and shows ErrorBoundary's card (Try again re-renders).
func (a *App) settingsTabBoundary(c *ui.Context, p *theme.Palette, tab string, page func(*App, *ui.Context, *theme.Palette)) {
	if e, ok := settingsTabErrs[a]; ok {
		if e[0] == tab {
			a.settingsTabError(c, p, e[1])
			return
		}
		delete(settingsTabErrs, a)
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("settings tab %s: %v\n%s", tab, r, debug.Stack())
			settingsTabErrs[a] = [2]string{tab, fmt.Sprint(r)}
			if a.sw.win != nil {
				a.sw.win.Invalidate()
			}
		}
	}()
	page(a, c, p)
}

// settingsTabError is ErrorBoundary's default fallback: rounded-lg border
// border-destructive/20 bg-destructive/5 p-4, AlertCircle size-5, the
// message text-sm font-medium, the error text-xs mono muted truncate, and
// an outline sm Try again.
func (a *App) settingsTabError(c *ui.Context, p *theme.Palette, e string) {
	ui.Row(c.Key("tab-error")).Padding(sgCardPadY, sgCardPadX).Radius(sgRadius).Border(sgRule, p.Destructive.Alpha(.2)).Background(p.Destructive.Alpha(.05)).
		Gap(sgStep10).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, a1iCircleAlert).Size(16.25, 16.25).Shrink(0).Margin(sgStep2, 0, 0, 0).TextColor(p.Destructive)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, i18n.T("settings.tabRenderError", "This page failed to load. Try again, or pick another page.")).
				FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(p.Foreground).TextAlign(ui.Start)
			ui.Text(c, e).Margin(sgStep4, 0, 0, 0).FontSize(textXs).LineHeight(lhXs).Font(theme.FontMono).MaxLines(1).
				TextColor(p.MutedForeground).TextAlign(ui.Start)
			ui.Row(c).Margin(sgStep10, 0, 0, 0).Children(func() {
				if g5Button(c.Key("retry"), p, g5Btn{v: g5Outline, sm: true, icon: a1iRotateCcw, iconSize: 11.375, iconGap: sgStep4}, "Try again").Clicked() {
					delete(settingsTabErrs, a)
				}
			})
		})
	})
}

// settingsPages draws each section by tab id; every settings_<tab>.go
// registers its own in an init (a map literal naming them would be an
// initialization cycle through the views that open Settings).
var settingsPages = map[string]func(*App, *ui.Context, *theme.Palette){}

func init() { settingsPages["general"] = (*App).settingsGeneral }

// settingsPending stands in for a section not drawn natively yet.
func (a *App) settingsPending(c *ui.Context, p *theme.Palette, tab string) {
	sCard(c, p, func() {
		sH3(c, p, tab, 0)
		sDesc(c, p, "This section opens in the Electron build for now.", 0)
	})
}

// invalidateAll redraws the main and Settings windows, after a change
// both show (the UI language).
func (a *App) invalidateAll() {
	if a.win != nil {
		a.win.Invalidate()
	}
	if a.sw.win != nil {
		a.sw.win.Invalidate()
	}
}
