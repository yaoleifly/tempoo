// Ported from the React renderer's useCommandPaletteItems.ts (since removed): this file is the source now.

package app

import "github.com/yetone/alma/desktop-native/internal/i18n"

var paletteNav = []paletteNavItem{
	{id: "general", labelKey: "settings.general.title", label: "General", keywords: []string{"general", "language", "theme", "tray", "autostart"}, icon: piCog},
	{id: "providers", labelKey: "settings.providers.title", label: "Providers", keywords: []string{"providers", "api", "keys", "openai", "anthropic", "gemini"}, icon: piBot},
	{id: "agents", labelKey: "settings.agents.title", label: "Agents", keywords: []string{"agents", "orchestration"}, icon: piGitBranch},
	{id: "channels", labelKey: "settings.channels.title", label: "Channels", keywords: []string{"channels", "telegram", "discord", "feishu", "dingtalk"}, icon: piRadio},
	{id: "workspace", labelKey: "workspace.title", label: "Projects", keywords: []string{"workspace", "project", "worktree"}, icon: piFolderOpen},
	{id: "chat", labelKey: "settings.chat.title", label: "Chat", keywords: []string{"chat", "temperature", "tokens", "model", "streaming"}, icon: piMessageCircleMore},
	{id: "rtkSavings", labelKey: "settings.rtk.title", label: "Token savings", keywords: []string{"rtk", "savings", "token", "efficiency"}, icon: piZap},
	{id: "prompts", labelKey: "settings.prompts.title", label: "Prompts", keywords: []string{"prompts", "library", "quick"}, icon: piSparkles},
	{id: "memory", labelKey: "settings.memory.title", label: "Memory", keywords: []string{"memory", "rag", "embedding", "semantic"}, icon: piBrain},
	{id: "mcp", labelKey: "settings.mcp.title", label: "MCP servers", keywords: []string{"mcp", "server", "model context protocol"}, icon: piPlug},
	{id: "skills", labelKey: "settings.skills.title", label: "Skills", keywords: []string{"skills", "library"}, icon: piWand2},
	{id: "plugins", labelKey: "settings.plugins.title", label: "plugins", keywords: []string{"plugins", "extensions"}, icon: piPuzzle},
	{id: "hooks", labelKey: "settings.hooks.title", label: "Hooks", keywords: []string{"hooks", "automation", "triggers"}, icon: piWebhook},
	{id: "whisper", labelKey: "settings.whisper.title", label: "Voice", keywords: []string{"whisper", "speech", "voice", "stt", "tts", "text to speech", "read aloud", "elevenlabs"}, icon: piMic},
	{id: "people", labelKey: "commandPalette.settings.people", label: "People", keywords: []string{"people", "users", "profiles"}, icon: piUsers},
	{id: "websearch", labelKey: "settings.webSearch.title", label: "Web search", keywords: []string{"web", "search", "google"}, icon: piSearch},
	{id: "chromeRelay", labelKey: "commandPalette.settings.chromeRelay", label: "Browser extension", keywords: []string{"chrome", "relay", "browser", "extension"}, icon: piMonitorSmartphone},
	{id: "ui", labelKey: "settings.ui.title", label: "User interface", keywords: []string{"ui", "interface", "font", "sidebar", "density"}, icon: piPalette},
	{id: "themeConfig", labelKey: "settings.themeConfig.title", label: "Color scheme", keywords: []string{"theme", "color", "scheme", "nvchad"}, icon: piBrush},
	{id: "network", labelKey: "settings.network.title", label: "Network", keywords: []string{"network", "proxy", "timeout"}, icon: piGlobe},
	{id: "keybindings", labelKey: "settings.keybindings.title", label: "Keybindings", keywords: []string{"keybindings", "keyboard", "shortcuts", "hotkeys"}, icon: piKeyboard},
	{id: "data", labelKey: "settings.data.title", label: "Data", keywords: []string{"data", "backup", "sync", "storage"}, icon: piHardDrive},
	{id: "usage", labelKey: "settings.usage.title", label: "Usage", keywords: []string{"usage", "analytics", "statistics"}, icon: piBarChart3},
	{id: "about", labelKey: "settings.about.title", label: "About", keywords: []string{"about", "version", "update"}, icon: piInfo},
}

var paletteActions = []paletteActionItem{
	{id: "action:capture-window", labelKey: "capture.title", label: "Capture Window", keywords: []string{"capture", "screenshot", "window", "redact", "privacy", "share"}, icon: piCamera, win98: false},
	{id: "action:new-chat", labelKey: "chat.newChat", label: "New Chat", keywords: []string{"new", "chat", "thread", "conversation", "create"}, icon: piMessageSquarePlus, win98: false},
	{id: "action:quick-chat", labelKey: "settings.quickChat.title", label: "Quick chat", keywords: []string{"quick", "chat", "popup", "floating"}, icon: piZap, win98: false},
	{id: "action:gallery", labelKey: "gallery.title", label: "Gallery", keywords: []string{"gallery", "images", "pictures", "media"}, icon: piImage, win98: false},
	{id: "action:live-coding", labelKey: "liveCoding.title", label: "Live Coding", keywords: []string{"live", "coding", "music", "strudel"}, icon: piMusic, win98: false},
	{id: "action:time-clues", labelKey: "timeClues.title", label: "Time clues", keywords: []string{"time", "clues", "dates", "reminders", "schedule", "calendar", "day"}, icon: piCalendarClock, win98: false},
	{id: "action:references", labelKey: "references.scratch.title", label: "References", keywords: []string{"references", "scratch", "saved", "clips", "snippets", "attach"}, icon: piPaperclip, win98: false},
	{id: "action:prompt-apps", labelKey: "promptApps.manage", label: "Manage Prompt Apps", keywords: []string{"prompt", "apps", "manage", "library"}, icon: piLayoutGrid, win98: false},
	{id: "action:reset-layout", labelKey: "layout.reset", label: "Reset Layout", keywords: []string{"layout", "reset", "restore", "default", "sidebar", "width", "panel", "columns"}, icon: piColumns3, win98: false},
	{id: "action:check-updates", labelKey: "commandPalette.action.checkUpdates", label: "Check for updates", keywords: []string{"update", "upgrade", "version", "release", "check"}, icon: piDownload, win98: false},
	{id: "action:minesweeper", labelKey: "minesweeper.title", label: "Minesweeper", keywords: []string{"minesweeper", "game", "win98"}, icon: piBomb, win98: true},
}

var paletteToggles = []paletteToggleItem{
	{id: "toggle:general.theme", labelKey: "commandPalette.toggle.theme", label: "Theme", keywords: []string{"theme", "dark", "light", "appearance", "mode"}, icon: piMoon, path: "general.theme", cycle: []string{"light", "soft-dark", "dark", "system"}, cycleLabels: map[string]string{"light": "Light", "soft-dark": "Soft dark", "dark": "Dark", "system": "System"}, cycleKeys: map[string]string{"light": "commandPalette.theme.light", "soft-dark": "commandPalette.theme.softDark", "dark": "commandPalette.theme.dark", "system": "commandPalette.theme.system"}},
	{id: "toggle:chat.streamResponse", labelKey: "commandPalette.toggle.streamResponse", label: "Streaming response", keywords: []string{"stream", "streaming", "response", "realtime"}, icon: piPlay, path: "chat.streamResponse", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:chat.showTokenUsage", labelKey: "commandPalette.toggle.showTokenUsage", label: "Show token usage", keywords: []string{"token", "usage", "count", "statistics"}, icon: piEye, path: "chat.showTokenUsage", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:chat.enableMarkdown", labelKey: "commandPalette.toggle.enableMarkdown", label: "Markdown rendering", keywords: []string{"markdown", "render", "format"}, icon: piFileCode, path: "chat.enableMarkdown", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:chat.infographicEnabled", labelKey: "commandPalette.toggle.infographic", label: "Infographic visualization", keywords: []string{"infographic", "visualization", "chart"}, icon: piImage, path: "chat.infographicEnabled", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:chat.soundEffects.enabled", labelKey: "commandPalette.toggle.soundEffects", label: "Sound effects", keywords: []string{"sound", "effects", "audio", "notification"}, icon: piMusic, path: "chat.soundEffects.enabled", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:memory.enabled", labelKey: "commandPalette.toggle.memory", label: "Memory", keywords: []string{"memory", "rag", "remember"}, icon: piBrain, path: "memory.enabled", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:ui.showLineNumbers", labelKey: "commandPalette.toggle.lineNumbers", label: "Show line numbers", keywords: []string{"line", "numbers", "code"}, icon: piType, path: "ui.showLineNumbers", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:ui.wordWrap", labelKey: "commandPalette.toggle.wordWrap", label: "Word wrap", keywords: []string{"word", "wrap", "text"}, icon: piWrapText, path: "ui.wordWrap", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:ui.useSystemCaret", labelKey: "commandPalette.toggle.systemCaret", label: "System caret", keywords: []string{"caret", "cursor", "system", "input"}, icon: piPointer, path: "ui.useSystemCaret", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:whisper.enabled", labelKey: "commandPalette.toggle.whisper", label: "Speech input", keywords: []string{"whisper", "speech", "voice", "stt"}, icon: piMic, path: "whisper.enabled", cycle: nil, cycleLabels: nil, cycleKeys: nil},
	{id: "toggle:advanced.debugMode", labelKey: "commandPalette.toggle.debugMode", label: "Debug mode", keywords: []string{"debug", "developer", "dev"}, icon: piBug, path: "advanced.debugMode", cycle: nil, cycleLabels: nil, cycleKeys: nil},
}

var paletteDeep = []paletteDeepItem{
	{id: "deep:general.toolModel", labelKey: "commandPalette.deep.toolModel", label: "Tool model", keywords: []string{"tool", "model", "agent"}, tab: "general", anchor: "settings-general-tool-model", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.codingAgent", labelKey: "commandPalette.deep.codingAgent", label: "Coding agent", keywords: []string{"coding", "agent", "acp", "claude code"}, tab: "general", anchor: "settings-general-coding-agent", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.language", labelKey: "commandPalette.deep.language", label: "Language", keywords: []string{"language", "locale", "i18n"}, tab: "general", anchor: "settings-general-language", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.appIcon", labelKey: "commandPalette.deep.appIcon", label: "App icon", keywords: []string{"icon", "app", "logo"}, tab: "general", anchor: "settings-general-app-icon", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.startup", labelKey: "commandPalette.deep.startup", label: "Startup behavior", keywords: []string{"startup", "autostart", "boot", "launch"}, tab: "general", anchor: "settings-general-startup", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.window", labelKey: "commandPalette.deep.window", label: "Window & tray behavior", keywords: []string{"window", "tray", "minimize", "close"}, tab: "general", anchor: "settings-general-window", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.quickChat", labelKey: "commandPalette.deep.quickChat", label: "Quick chat", keywords: []string{"quick", "chat", "blur", "hide"}, tab: "general", anchor: "settings-general-quick-chat", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:general.permissions", labelKey: "commandPalette.deep.permissions", label: "Permission & Auto-Approve", keywords: []string{"permission", "approve", "auto", "tool"}, tab: "general", anchor: "settings-general-permissions", tabKey: "settings.general.title", tabLabel: "General"},
	{id: "deep:chat.streaming", labelKey: "commandPalette.deep.streaming", label: "Streaming response", keywords: []string{"stream", "streaming", "realtime", "response"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.tokenUsage", labelKey: "commandPalette.deep.tokenUsage", label: "Token usage display", keywords: []string{"token", "usage", "count", "display"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.markdown", labelKey: "commandPalette.deep.markdown", label: "Markdown rendering", keywords: []string{"markdown", "render", "format"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.singleDollarMath", labelKey: "commandPalette.deep.singleDollarMath", label: "Single dollar math", keywords: []string{"math", "latex", "dollar", "equation"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.infographic", labelKey: "commandPalette.deep.infographic", label: "Infographic visualization", keywords: []string{"infographic", "visualization", "chart"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.autoSuggestions", labelKey: "commandPalette.deep.autoSuggestions", label: "Auto suggestions", keywords: []string{"suggestion", "auto", "recommend"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.toolSelection", labelKey: "commandPalette.deep.toolSelection", label: "Default tool selection", keywords: []string{"tool", "selection", "auto", "default"}, tab: "chat", anchor: "settings-chat-tool-selection", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.skillSelection", labelKey: "commandPalette.deep.skillSelection", label: "Default skill selection", keywords: []string{"skill", "selection", "auto", "default"}, tab: "chat", anchor: "settings-chat-skill-selection", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.soundEffects", labelKey: "commandPalette.deep.soundEffects", label: "Sound effects & presets", keywords: []string{"sound", "effects", "audio", "preset", "volume"}, tab: "chat", anchor: "settings-chat-sound-effects", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.autoCompact", labelKey: "commandPalette.deep.autoCompact", label: "Auto context compaction", keywords: []string{"compact", "auto", "context", "compress"}, tab: "chat", anchor: "settings-chat-auto-compact", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.hashlineEdit", labelKey: "commandPalette.deep.hashlineEdit", label: "Hashline edit mode", keywords: []string{"hashline", "edit", "mode"}, tab: "chat", anchor: "settings-chat-hashline-edit", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.skillModel", labelKey: "commandPalette.deep.skillModel", label: "Skill model", keywords: []string{"skill", "model", "routing", "router"}, tab: "chat", anchor: "settings-chat-skill-model", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.listUnpickedSkills", labelKey: "commandPalette.deep.listUnpickedSkills", label: "List unpicked skills", keywords: []string{"skill", "unpicked", "names", "context"}, tab: "chat", anchor: "settings-chat-unpicked-skills", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:chat.autoSelectWaitSeconds", labelKey: "commandPalette.deep.pickWait", label: "Wait for tool & skill picks", keywords: []string{"skill", "tool", "auto", "wait", "timeout", "select"}, tab: "chat", anchor: "settings-chat-pick-wait", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:ui.theme", labelKey: "commandPalette.deep.uiTheme", label: "Theme appearance", keywords: []string{"theme", "dark", "light", "appearance"}, tab: "ui", anchor: "settings-ui-theme", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.font", labelKey: "commandPalette.deep.font", label: "Font family & size", keywords: []string{"font", "family", "size", "typography"}, tab: "ui", anchor: "settings-ui-font", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.density", labelKey: "commandPalette.deep.density", label: "Interface density", keywords: []string{"density", "compact", "spacious", "comfortable", "layout"}, tab: "ui", anchor: "settings-ui-layout", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.sidebarWidth", labelKey: "commandPalette.deep.sidebarWidth", label: "Sidebar width", keywords: []string{"sidebar", "width", "layout"}, tab: "ui", anchor: "settings-ui-layout", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.sidebarMode", labelKey: "commandPalette.deep.sidebarMode", label: "Sidebar mode", keywords: []string{"sidebar", "mode", "simple", "gtd", "project", "smart", "classify", "ai"}, tab: "ui", anchor: "settings-ui-sidebar", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.lineNumbers", labelKey: "commandPalette.deep.lineNumbers", label: "Show line numbers", keywords: []string{"line", "numbers", "code", "editor"}, tab: "ui", anchor: "settings-ui-editor", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.wordWrap", labelKey: "commandPalette.deep.uiWordWrap", label: "Word wrap", keywords: []string{"word", "wrap", "text", "editor"}, tab: "ui", anchor: "settings-ui-editor", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.minimap", labelKey: "commandPalette.deep.minimap", label: "Show minimap", keywords: []string{"minimap", "navigation", "code"}, tab: "ui", anchor: "settings-ui-editor", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.systemCaret", labelKey: "commandPalette.deep.systemCaret", label: "System caret", keywords: []string{"caret", "cursor", "system", "native"}, tab: "ui", anchor: "settings-ui-editor", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.toolCardExpand", labelKey: "commandPalette.deep.toolCardExpand", label: "Tool calls: Expanded or folded", keywords: []string{"tool", "card", "calls", "expand", "collapse", "fold", "default"}, tab: "chat", anchor: "settings-chat-response", tabKey: "settings.chat.title", tabLabel: "Chat"},
	{id: "deep:ui.terminalFont", labelKey: "commandPalette.deep.terminalFont", label: "Terminal font", keywords: []string{"terminal", "font", "console"}, tab: "ui", anchor: "settings-ui-terminal", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.persistTerminals", labelKey: "commandPalette.deep.persistTerminals", label: "Persist terminals", keywords: []string{"terminal", "persist", "keep", "session"}, tab: "ui", anchor: "settings-ui-terminal", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:ui.terminalCursorBlink", labelKey: "commandPalette.deep.terminalCursorBlink", label: "Terminal cursor blink", keywords: []string{"terminal", "cursor", "blink", "caret"}, tab: "ui", anchor: "settings-ui-terminal", tabKey: "settings.ui.title", tabLabel: "User interface"},
	{id: "deep:network.proxy", labelKey: "commandPalette.deep.proxy", label: "Proxy Settings", keywords: []string{"proxy", "http", "socks", "host", "port"}, tab: "network", anchor: "settings-network-proxy", tabKey: "settings.network.title", tabLabel: "Network"},
	{id: "deep:network.timeout", labelKey: "commandPalette.deep.timeout", label: "Request timeout & retry", keywords: []string{"timeout", "retry", "request", "network"}, tab: "network", anchor: "settings-network-parameters", tabKey: "settings.network.title", tabLabel: "Network"},
	{id: "deep:memory.config", labelKey: "commandPalette.deep.memoryConfig", label: "Memory configuration", keywords: []string{"memory", "rag", "embedding", "similarity", "threshold"}, tab: "memory", anchor: "", tabKey: "settings.memory.title", tabLabel: "Memory"},
	{id: "deep:keybindings.shortcuts", labelKey: "commandPalette.deep.shortcuts", label: "Keyboard shortcuts", keywords: []string{"keybinding", "shortcut", "hotkey", "keyboard"}, tab: "keybindings", anchor: "", tabKey: "settings.keybindings.title", tabLabel: "Keybindings"},
	{id: "deep:whisper.model", labelKey: "commandPalette.deep.whisperModel", label: "Speech model & language", keywords: []string{"whisper", "model", "speech", "language", "download"}, tab: "whisper", anchor: "", tabKey: "settings.whisper.title", tabLabel: "Voice"},
	{id: "deep:tts.provider", labelKey: "commandPalette.deep.ttsProvider", label: "TTS provider & voice", keywords: []string{"tts", "voice", "provider", "elevenlabs", "openai", "local"}, tab: "whisper", anchor: "", tabKey: "settings.whisper.title", tabLabel: "Voice"},
	{id: "deep:websearch.engine", labelKey: "commandPalette.deep.searchEngine", label: "Search engine", keywords: []string{"search", "engine", "google", "xiaohongshu", "deepseek"}, tab: "websearch", anchor: "", tabKey: "settings.webSearch.title", tabLabel: "Web search"},
	{id: "deep:data.backup", labelKey: "commandPalette.deep.backup", label: "Data backup & restore", keywords: []string{"backup", "restore", "export", "import", "data"}, tab: "data", anchor: "", tabKey: "settings.data.title", tabLabel: "Data"},
	{id: "deep:data.sync", labelKey: "commandPalette.deep.cloudSync", label: "Cloud sync", keywords: []string{"cloud", "sync", "icloud"}, tab: "data", anchor: "", tabKey: "settings.data.title", tabLabel: "Data"},
	{id: "deep:themeConfig.dark", labelKey: "commandPalette.deep.darkTheme", label: "Dark mode theme", keywords: []string{"dark", "theme", "color", "scheme"}, tab: "themeConfig", anchor: "", tabKey: "settings.themeConfig.title", tabLabel: "Color scheme"},
	{id: "deep:themeConfig.light", labelKey: "commandPalette.deep.lightTheme", label: "Light mode theme", keywords: []string{"light", "theme", "color", "scheme"}, tab: "themeConfig", anchor: "", tabKey: "settings.themeConfig.title", tabLabel: "Color scheme"},
}

// paletteTexts are the strings the palette shows, in one language.
type paletteTexts struct {
	placeholder    string
	searching      string
	noResults      string
	searchFailed   string
	recent         string
	removeRecent   string
	on             string
	off            string
	actions        string
	quickActions   string
	settings       string
	projectFiles   string
	threads        string
	openBeside     string
	hintNavigate   string
	hintSelect     string
	hintOpenBeside string
	hintClose      string
	filesIn        string
}

// paletteTextLoad reads them in the current language.
func paletteTextLoad() paletteTexts {
	return paletteTexts{
		placeholder:    i18n.T("commandPalette.placeholder", "Search threads, files, settings, actions..."),
		searching:      i18n.T("commandPalette.searching", "Searching..."),
		noResults:      i18n.T("commandPalette.noResults", "No results found."),
		searchFailed:   i18n.T("commandPalette.searchFailed", "Couldn't search conversations. Type again to retry."),
		recent:         i18n.T("commandPalette.group.recent", "Recent searches"),
		removeRecent:   i18n.T("commandPalette.removeRecent", "Remove from history"),
		on:             i18n.T("commandPalette.on", "On"),
		off:            i18n.T("commandPalette.off", "Off"),
		actions:        i18n.T("commandPalette.group.actions", "Actions"),
		quickActions:   i18n.T("commandPalette.group.quickActions", "Quick actions"),
		settings:       i18n.T("navigation.settings", "Settings"),
		projectFiles:   i18n.T("commandPalette.group.projectFiles", "Project files"),
		threads:        i18n.T("commandPalette.group.threads", "Threads"),
		openBeside:     i18n.T("commandPalette.openBeside", "Open beside"),
		hintNavigate:   i18n.T("commandPalette.hint.navigate", "navigate"),
		hintSelect:     i18n.T("commandPalette.hint.select", "select"),
		hintOpenBeside: i18n.T("commandPalette.hint.openBeside", "open beside"),
		hintClose:      i18n.T("commandPalette.hint.close", "close"),
		filesIn:        i18n.T("commandPalette.group.projectFilesIn", "Files in {{name}}"),
	}
}

// The Lucide icons the palette draws.
var (
	piBarChart3         = lucide(`<path d="M3 3v16a2 2 0 0 0 2 2h16"></path><path d="M18 17V9"></path><path d="M13 17V5"></path><path d="M8 17v-3"></path>`)
	piBomb              = lucide(`<circle cx="11" cy="13" r="9"></circle><path d="M14.35 4.65 16.3 2.7a2.41 2.41 0 0 1 3.4 0l1.6 1.6a2.4 2.4 0 0 1 0 3.4l-1.95 1.95"></path><path d="m22 2-1.5 1.5"></path>`)
	piBot               = lucide(`<path d="M12 8V4H8"></path><rect width="16" height="12" x="4" y="8" rx="2"></rect><path d="M2 14h2"></path><path d="M20 14h2"></path><path d="M15 13v2"></path><path d="M9 13v2"></path>`)
	piBrain             = lucide(`<path d="M12 18V5"></path><path d="M15 13a4.17 4.17 0 0 1-3-4 4.17 4.17 0 0 1-3 4"></path><path d="M17.598 6.5A3 3 0 1 0 12 5a3 3 0 1 0-5.598 1.5"></path><path d="M17.997 5.125a4 4 0 0 1 2.526 5.77"></path><path d="M18 18a4 4 0 0 0 2-7.464"></path><path d="M19.967 17.483A4 4 0 1 1 12 18a4 4 0 1 1-7.967-.517"></path><path d="M6 18a4 4 0 0 1-2-7.464"></path><path d="M6.003 5.125a4 4 0 0 0-2.526 5.77"></path>`)
	piBrush             = lucide(`<path d="m11 10 3 3"></path><path d="M6.5 21A3.5 3.5 0 1 0 3 17.5a2.62 2.62 0 0 1-.708 1.792A1 1 0 0 0 3 21z"></path><path d="M9.969 17.031 21.378 5.624a1 1 0 0 0-3.002-3.002L6.967 14.031"></path>`)
	piBug               = lucide(`<path d="m8 2 1.88 1.88"></path><path d="M14.12 3.88 16 2"></path><path d="M9 7.13v-1a3.003 3.003 0 1 1 6 0v1"></path><path d="M12 20c-3.3 0-6-2.7-6-6v-3a4 4 0 0 1 4-4h4a4 4 0 0 1 4 4v3c0 3.3-2.7 6-6 6"></path><path d="M12 20v-9"></path><path d="M6.53 9C4.6 8.8 3 7.1 3 5"></path><path d="M6 13H2"></path><path d="M3 21c0-2.1 1.7-3.9 3.8-4"></path><path d="M20.97 5c0 2.1-1.6 3.8-3.5 4"></path><path d="M22 13h-4"></path><path d="M17.2 17c2.1.1 3.8 1.9 3.8 4"></path>`)
	piCalendarClock     = lucide(`<path d="M16 14v2.2l1.6 1"></path><path d="M16 2v4"></path><path d="M21 7.5V6a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h3.5"></path><path d="M3 10h5"></path><path d="M8 2v4"></path><circle cx="16" cy="16" r="6"></circle>`)
	piCamera            = lucide(`<path d="M14.5 4h-5L7 7H4a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V9a2 2 0 0 0-2-2h-3l-2.5-3z"></path><circle cx="12" cy="13" r="3"></circle>`)
	piChevronRight      = lucide(`<path d="m9 18 6-6-6-6"></path>`)
	piCog               = lucide(`<path d="M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16Z"></path><path d="M12 14a2 2 0 1 0 0-4 2 2 0 0 0 0 4Z"></path><path d="M12 2v2"></path><path d="M12 22v-2"></path><path d="m17 20.66-1-1.73"></path><path d="M11 10.27 7 3.34"></path><path d="m20.66 17-1.73-1"></path><path d="m3.34 7 1.73 1"></path><path d="M14 12h8"></path><path d="M2 12h2"></path><path d="m20.66 7-1.73 1"></path><path d="m3.34 17 1.73-1"></path><path d="m17 3.34-1 1.73"></path><path d="m11 13.73-4 6.93"></path>`)
	piColumns2          = lucide(`<rect width="18" height="18" x="3" y="3" rx="2"></rect><path d="M12 3v18"></path>`)
	piColumns3          = lucide(`<rect width="18" height="18" x="3" y="3" rx="2"></rect><path d="M9 3v18"></path><path d="M15 3v18"></path>`)
	piDownload          = lucide(`<path d="M12 15V3"></path><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path><path d="m7 10 5 5 5-5"></path>`)
	piEye               = lucide(`<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"></path><circle cx="12" cy="12" r="3"></circle>`)
	piFileCode          = lucide(`<path d="M10 12.5 8 15l2 2.5"></path><path d="m14 12.5 2 2.5-2 2.5"></path><path d="M14 2v4a2 2 0 0 0 2 2h4"></path><path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7z"></path>`)
	piFileText          = lucide(`<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z"></path><path d="M14 2v4a2 2 0 0 0 2 2h4"></path><path d="M10 9H8"></path><path d="M16 13H8"></path><path d="M16 17H8"></path>`)
	piFolderOpen        = lucide(`<path d="m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"></path>`)
	piGitBranch         = lucide(`<line x1="6" x2="6" y1="3" y2="15"></line><circle cx="18" cy="6" r="3"></circle><circle cx="6" cy="18" r="3"></circle><path d="M18 9a9 9 0 0 1-9 9"></path>`)
	piGlobe             = lucide(`<circle cx="12" cy="12" r="10"></circle><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"></path><path d="M2 12h20"></path>`)
	piHardDrive         = lucide(`<line x1="22" x2="2" y1="12" y2="12"></line><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"></path><line x1="6" x2="6.01" y1="16" y2="16"></line><line x1="10" x2="10.01" y1="16" y2="16"></line>`)
	piHistory           = lucide(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"></path><path d="M3 3v5h5"></path><path d="M12 7v5l4 2"></path>`)
	piImage             = lucide(`<rect width="18" height="18" x="3" y="3" rx="2" ry="2"></rect><circle cx="9" cy="9" r="2"></circle><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21"></path>`)
	piInfo              = lucide(`<circle cx="12" cy="12" r="10"></circle><path d="M12 16v-4"></path><path d="M12 8h.01"></path>`)
	piKeyboard          = lucide(`<path d="M10 8h.01"></path><path d="M12 12h.01"></path><path d="M14 8h.01"></path><path d="M16 12h.01"></path><path d="M18 8h.01"></path><path d="M6 8h.01"></path><path d="M7 16h10"></path><path d="M8 12h.01"></path><rect width="20" height="16" x="2" y="4" rx="2"></rect>`)
	piLayoutGrid        = lucide(`<rect width="7" height="7" x="3" y="3" rx="1"></rect><rect width="7" height="7" x="14" y="3" rx="1"></rect><rect width="7" height="7" x="14" y="14" rx="1"></rect><rect width="7" height="7" x="3" y="14" rx="1"></rect>`)
	piLoader2           = lucide(`<path d="M21 12a9 9 0 1 1-6.219-8.56"></path>`)
	piMessageCircleMore = lucide(`<path d="M2.992 16.342a2 2 0 0 1 .094 1.167l-1.065 3.29a1 1 0 0 0 1.236 1.168l3.413-.998a2 2 0 0 1 1.099.092 10 10 0 1 0-4.777-4.719"></path><path d="M8 12h.01"></path><path d="M12 12h.01"></path><path d="M16 12h.01"></path>`)
	piMessageSquare     = lucide(`<path d="M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"></path>`)
	piMessageSquarePlus = lucide(`<path d="M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z"></path><path d="M12 8v6"></path><path d="M9 11h6"></path>`)
	piMic               = lucide(`<path d="M12 19v3"></path><path d="M19 10v2a7 7 0 0 1-14 0v-2"></path><rect x="9" y="2" width="6" height="13" rx="3"></rect>`)
	piMonitorSmartphone = lucide(`<path d="M18 8V6a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h8"></path><path d="M10 19v-3.96 3.15"></path><path d="M7 19h5"></path><rect width="6" height="10" x="16" y="12" rx="2"></rect>`)
	piMoon              = lucide(`<path d="M20.985 12.486a9 9 0 1 1-9.473-9.472c.405-.022.617.46.402.803a6 6 0 0 0 8.268 8.268c.344-.215.825-.004.803.401"></path>`)
	piMusic             = lucide(`<path d="M9 18V5l12-2v13"></path><circle cx="6" cy="18" r="3"></circle><circle cx="18" cy="16" r="3"></circle>`)
	piPalette           = lucide(`<path d="M12 22a1 1 0 0 1 0-20 10 9 0 0 1 10 9 5 5 0 0 1-5 5h-2.25a1.75 1.75 0 0 0-1.4 2.8l.3.4a1.75 1.75 0 0 1-1.4 2.8z"></path><circle cx="13.5" cy="6.5" r=".5" fill="currentColor"></circle><circle cx="17.5" cy="10.5" r=".5" fill="currentColor"></circle><circle cx="6.5" cy="12.5" r=".5" fill="currentColor"></circle><circle cx="8.5" cy="7.5" r=".5" fill="currentColor"></circle>`)
	piPaperclip         = lucide(`<path d="m16 6-8.414 8.586a2 2 0 0 0 2.829 2.829l8.414-8.586a4 4 0 1 0-5.657-5.657l-8.379 8.551a6 6 0 1 0 8.485 8.485l8.379-8.551"></path>`)
	piPlay              = lucide(`<path d="M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z"></path>`)
	piPlug              = lucide(`<path d="M12 22v-5"></path><path d="M9 8V2"></path><path d="M15 8V2"></path><path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z"></path>`)
	piPointer           = lucide(`<path d="M22 14a8 8 0 0 1-8 8"></path><path d="M18 11v-1a2 2 0 0 0-2-2a2 2 0 0 0-2 2"></path><path d="M14 10V9a2 2 0 0 0-2-2a2 2 0 0 0-2 2v1"></path><path d="M10 9.5V4a2 2 0 0 0-2-2a2 2 0 0 0-2 2v10"></path><path d="M18 11a2 2 0 1 1 4 0v3a8 8 0 0 1-8 8h-2c-2.8 0-4.5-.86-5.99-2.34l-3.6-3.6a2 2 0 0 1 2.83-2.82L7 15"></path>`)
	piPuzzle            = lucide(`<path d="M15.39 4.39a1 1 0 0 0 1.68-.474 2.5 2.5 0 1 1 3.014 3.015 1 1 0 0 0-.474 1.68l1.683 1.682a2.414 2.414 0 0 1 0 3.414L19.61 15.39a1 1 0 0 1-1.68-.474 2.5 2.5 0 1 0-3.014 3.015 1 1 0 0 1 .474 1.68l-1.683 1.682a2.414 2.414 0 0 1-3.414 0L8.61 19.61a1 1 0 0 0-1.68.474 2.5 2.5 0 1 1-3.014-3.015 1 1 0 0 0 .474-1.68l-1.683-1.682a2.414 2.414 0 0 1 0-3.414L4.39 8.61a1 1 0 0 1 1.68.474 2.5 2.5 0 1 0 3.014-3.015 1 1 0 0 1-.474-1.68l1.683-1.682a2.414 2.414 0 0 1 3.414 0z"></path>`)
	piRadio             = lucide(`<path d="M16.247 7.761a6 6 0 0 1 0 8.478"></path><path d="M19.075 4.933a10 10 0 0 1 0 14.134"></path><path d="M4.925 19.067a10 10 0 0 1 0-14.134"></path><path d="M7.753 16.239a6 6 0 0 1 0-8.478"></path><circle cx="12" cy="12" r="2"></circle>`)
	piSearch            = lucide(`<path d="m21 21-4.34-4.34"></path><circle cx="11" cy="11" r="8"></circle>`)
	piSettings          = lucide(`<path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"></path><circle cx="12" cy="12" r="3"></circle>`)
	piSparkles          = lucide(`<path d="M11.017 2.814a1 1 0 0 1 1.966 0l1.051 5.558a2 2 0 0 0 1.594 1.594l5.558 1.051a1 1 0 0 1 0 1.966l-5.558 1.051a2 2 0 0 0-1.594 1.594l-1.051 5.558a1 1 0 0 1-1.966 0l-1.051-5.558a2 2 0 0 0-1.594-1.594l-5.558-1.051a1 1 0 0 1 0-1.966l5.558-1.051a2 2 0 0 0 1.594-1.594z"></path><path d="M20 2v4"></path><path d="M22 4h-4"></path><circle cx="4" cy="20" r="2"></circle>`)
	piToggleLeft        = lucide(`<circle cx="9" cy="12" r="3"></circle><rect width="20" height="14" x="2" y="5" rx="7"></rect>`)
	piToggleRight       = lucide(`<circle cx="15" cy="12" r="3"></circle><rect width="20" height="14" x="2" y="5" rx="7"></rect>`)
	piType              = lucide(`<path d="M12 4v16"></path><path d="M4 7V5a1 1 0 0 1 1-1h14a1 1 0 0 1 1 1v2"></path><path d="M9 20h6"></path>`)
	piUsers             = lucide(`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"></path><path d="M16 3.128a4 4 0 0 1 0 7.744"></path><path d="M22 21v-2a4 4 0 0 0-3-3.87"></path><circle cx="9" cy="7" r="4"></circle>`)
	piVolume2           = lucide(`<path d="M11 4.702a.705.705 0 0 0-1.203-.498L6.413 7.587A1.4 1.4 0 0 1 5.416 8H3a1 1 0 0 0-1 1v6a1 1 0 0 0 1 1h2.416a1.4 1.4 0 0 1 .997.413l3.383 3.384A.705.705 0 0 0 11 19.298z"></path><path d="M16 9a5 5 0 0 1 0 6"></path><path d="M19.364 18.364a9 9 0 0 0 0-12.728"></path>`)
	piWand2             = lucide(`<path d="m21.64 3.64-1.28-1.28a1.21 1.21 0 0 0-1.72 0L2.36 18.64a1.21 1.21 0 0 0 0 1.72l1.28 1.28a1.2 1.2 0 0 0 1.72 0L21.64 5.36a1.2 1.2 0 0 0 0-1.72"></path><path d="m14 7 3 3"></path><path d="M5 6v4"></path><path d="M19 14v4"></path><path d="M10 2v2"></path><path d="M7 8H3"></path><path d="M21 16h-4"></path><path d="M11 3H9"></path>`)
	piWebhook           = lucide(`<path d="M18 16.98h-5.99c-1.1 0-1.95.94-2.48 1.9A4 4 0 0 1 2 17c.01-.7.2-1.4.57-2"></path><path d="m6 17 3.13-5.78c.53-.97.1-2.18-.5-3.1a4 4 0 1 1 6.89-4.06"></path><path d="m12 6 3.13 5.73C15.66 12.7 16.9 13 18 13a4 4 0 0 1 0 8"></path>`)
	piWrapText          = lucide(`<path d="m16 16-2 2 2 2"></path><path d="M3 12h15a3 3 0 1 1 0 6h-4"></path><path d="M3 18h7"></path><path d="M3 6h18"></path>`)
	piX                 = lucide(`<path d="M18 6 6 18"></path><path d="m6 6 12 12"></path>`)
	piZap               = lucide(`<path d="M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z"></path>`)
)
