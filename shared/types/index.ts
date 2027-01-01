import type { AgentOrchestrationSettings } from '../lib/managedAgents';

// Application settings type definitions
export interface AppSettings {
    // General settings
    general: {
        language: 'zh' | 'en' | 'ja';
        theme: 'light' | 'dark' | 'system';
        autoStart: boolean;
        minimizeToTray: boolean;
        closeToTray: boolean;
        startMinimized: boolean;
        hideDockIcon: boolean;
        // Remove the menu bar (macOS) / system tray icon entirely.
        hideTrayIcon?: boolean;
        // Quick chat behavior
        quickChatHideOnBlur: boolean;
        // Inject a fresh "right now on screen" snippet (frontmost app, browser
        // URL, latest OCR, last analyzed session) into every QuickChat user
        // message. Requires the activity recorder to be enabled. Default: true.
        quickChatInjectScreenContext?: boolean;
        // Default state for QuickChat ambient (click-through) mode on launch.
        quickChatClickThroughDefault?: boolean;
        // Default workspace for new threads (if not set, creates temporary workspace)
        defaultWorkspaceId?: string;
        // New chats in every git project start in a worktree (per-project autoWorktree otherwise)
        autoWorktreeAll?: boolean;
        /** Remove a worktree's folder once all its chats are archived or deleted (electron/worktree-auto-cleanup.ts). */
        autoCleanupWorktrees?: boolean;
        /** Where this computer's worktrees go; unset = ~/alma/worktrees (electron/worktrees-dir.ts). */
        worktreesDir?: string;
        // App icon selection
        appIcon?: 'default' | 'alt1';
        // Language selected text is translated into; unset or 'auto' = the UI language.
        translateTo?: string;
        // Enable anonymous analytics (PostHog). When false, no telemetry is sent.
        analyticsEnabled?: boolean;
        // Windows only: which shell the Bash tool uses. 'auto' = Git Bash when
        // installed, PowerShell otherwise.
        windowsShell?: 'auto' | 'gitbash' | 'powershell';
        // Download a newly found version in the background, then prompt to
        // restart. Default: false (the user starts downloads).
        autoDownloadUpdates?: boolean;
        // Native desktop (desktop-native upd_schedule.go): when the background
        // update checks run. Unset = 'auto' (every 30 minutes); 'daily' checks
        // once a day at updateTime ('HH:MM' local, default '04:00'); 'manual'
        // only when asked.
        updateSchedule?: 'auto' | 'hours' | 'daily' | 'manual';
        updateTime?: string;
        // 'hours': the gap between background checks, 1–24. Default: 4.
        updateEveryHours?: number;
        // Restart into a downloaded update at the scheduled check, once no
        // reply, scheduled task or herdr agent is running. Default: false.
        autoRestartUpdates?: boolean;
        // Desktop notifications when a regular Alma chat reply finishes. Default: true.
        chatNotifications?: boolean;
        // Desktop notifications when a herdr agent asks or finishes a turn.
        // Default: true. Read by the main process (electron/herdr/desktop-alerts.ts).
        herdrNotifications?: boolean;
        // Show inline Herdr permission shield buttons in the sidebar and chat toolbar.
        // Default: true. Read by desktop-native (hds_perm.go).
        herdrShowPermissionButton?: boolean;
        // Default agent for new Herdr chats ('': ask every time, 'terminal', or an AgentKind like 'claude').
        // Read by desktop-native (hds_default_agent.go).
        herdrDefaultAgent?: string;
    };

    // Chat settings
    chat: {
        defaultModel: string;
        temperature: number;
        maxTokens: number;
        streamResponse: boolean;
        autoSaveHistory: boolean;
        historyRetentionDays: number;
        showTokenUsage: boolean;
        enableMarkdown: boolean;
        singleDollarTextMath: boolean; // Enable single dollar sign LaTeX rendering (e.g., $x = y$)
        infographicEnabled: boolean; // Enable infographic visualization feature
        companionEnabled?: boolean; // false: plain assistant, no emotion/fatigue/selfie/personality-evolution prompts
        sidebarAlmaCard?: boolean; // desktop: Alma's card at the sidebar's top; unset follows companionEnabled
        imageOffloadAt?: number; // images in a request that start sending the oldest half as paths (default 16); 0: never
        autoCollapseReasoning: boolean; // Keep reasoning process collapsed by default (even during streaming)
        modelUsageHistory: Record<string, number>; // modelId -> last used timestamp
        defaultToolSelection: 'auto' | 'all' | 'none'; // Default tool selection for new conversations
        defaultSkillSelection: 'auto' | 'all' | 'none'; // Default skill selection for new conversations
        listUnpickedSkills?: boolean; // false: auto skill selection lists only its picks (no <other_skills>)
        skillModel?: string; // Model that picks skills in auto mode (format: providerId:modelId); empty = tool model
        fallbackModels?: string[]; // Models a reply moves on to, in order, when its own fails for good (providerId:modelId; server-go turns/fallback.go)
        agentFollowUpBehavior?: 'agent' | 'stop'; // Enter while a coding agent works: hand it the message (default) or stop its turn first; Cmd+Enter does the other (native desktop)
        followUpBehavior?: 'queue' | 'steer'; // Enter while a reply runs: queue (default) or steer; Cmd+Enter does the other (native desktop)
        coderAgentProviderId?: string; // '__auto__' | '__claude_code__' | '__builtin__' | ACP provider ID
        soundEffects: {
            enabled: boolean;
            volume: number;
            synthPreset: 'classic' | 'ethereal' | 'digital' | 'retro' | 'off';
        };
        // Auto compact settings for context window management
        autoCompact: {
            enabled: boolean; // Enable automatic context compaction
            threshold: number; // Trigger compaction when context usage exceeds this % (60-95)
            keepRecentMessages: number; // Number of recent conversational turns to always keep (2-20)
            summaryModel?: string; // Model for generating summaries (format: providerId:modelId)
        };
        // Open http(s) links from chat in the built-in dock browser (default true).
        openLinksInApp?: boolean;
        // Desktop: copy what the pointer selects, in chats and terminals, as the
        // button is let go (default false).
        copyOnSelect?: boolean;
        // Desktop: a click on inline code copies it, and Cmd/Ctrl-click opens the
        // file or link it names (default false).
        clickCodeToCopy?: boolean;
        // Pop up the floating picture-in-picture mirror when the agent drives the
        // built-in browser while its panel is out of view (default true).
        browserAutoPip?: boolean;
        // User-defined "@ask about this" buttons shown beside "reference selection"
        // when text is selected in a message: one click sends `prompt` with the
        // selection attached as a snippet reference.
        selectionActions?: Array<{ label: string; prompt: string }>;
        // Extra instructions for naming threads (the tool model's title prompt).
        titleInstructions?: string;
        // Rename a thread whose title the tool model chose as its topic moves on
        // (never one a person named).
        titleFollowsConversation?: boolean;
        // Auto suggestions settings
        autoSuggestions: {
            enabled: boolean; // Enable automatic quick reply suggestions
        };
    };

    // UI settings
    ui: {
        fontFamily?: string; // Global font family for the application
        codeFontFamily?: string; // Monospace font family for inline code and code blocks
        fontSize: number;
        density: 'compact' | 'comfortable' | 'spacious';
        sidebarWidth: number;
        artifactPanelWidth?: number;
        showLineNumbers: boolean;
        wordWrap: boolean;
        showMinimap: boolean;
        useSystemCaret: boolean; // Use system caret instead of custom animated caret in prompt input
        sidebarMode: 'simple' | 'gtd' | 'project' | 'smart'; // Sidebar display mode: simple (default), GTD (advanced with status/labels), project (grouped by workspace), or smart (AI semantic categories)
        // Include completed Lead child sessions in unread lists/badges (default false; approval & question alerts always show)
        showLeadChildrenInUnread?: boolean;
        // GTD sidebar section collapse states (persisted across restarts)
        gtdSidebarSections?: {
            favorites?: boolean;
            inbox?: boolean;
            todo?: boolean;
            in_progress?: boolean;
            done?: boolean;
            archived?: boolean;
            labels?: Record<string, boolean>; // Label ID -> expanded state
        };
        // Project sidebar section collapse states (persisted across restarts)
        projectSidebarSections?: Record<string, boolean>; // Workspace ID -> collapsed state
        // Project sidebar custom order (Workspace IDs, and optional '__uncategorized__')
        projectSidebarOrder?: string[];
        // Tool card default expand behavior: 'auto' = Edit/Write/Bash expanded, others collapsed; 'always' = all expanded; 'never' = all collapsed (SubAgent always auto-expands regardless)
        toolCardDefaultExpand?: 'auto' | 'always' | 'never';
        // Render Edit/Write tool calls as full syntax-highlighted diff views (default true);
        // disable on low-end hardware to avoid streaming jank — a lightweight summary is shown instead
        showEditDiffPreview?: boolean;
        // Trackpad haptic feedback for the conversation timeline rail (macOS Force Touch only)
        haptics?: {
            enabled: boolean;
            style: 'edc' | 'single' | 'double' | 'engage' | 'triple' | 'soft';
            strength: 'weak' | 'medium' | 'strong';
        };
    };

    // Network settings
    network: {
        proxy: {
            enabled: boolean;
            type: 'http' | 'https' | 'socks5' | 'system';
            host: string;
            port: number;
            username?: string;
            password?: string;
        };
        timeout: number;
        retryAttempts: number;
        // First-byte timeout for LLM generation requests (ms); 0 = none
        llmTimeout?: number;
        // Stream idle timeout for LLM generation (ms); 0 = automatic tiers
        streamIdleTimeout?: number;
        // Limit of one background tool-model call (ms); 0 = each call's own
        toolModelTimeout?: number;
        // Log one line per HTTP attempt to <userData>/network-requests.log
        requestLog?: boolean;
        userAgent?: string;
        preferIpv4?: boolean;
        // PEM CA bundle path for corporate TLS-intercepting proxies (Zscaler etc.)
        caCertPath?: string;
    };

    // Data settings
    data: {
        dataPath: string;
        enableBackup: boolean;
        backupInterval: 'daily' | 'weekly' | 'monthly';
        maxBackups: number;
        enableSync: boolean;
        syncProvider?: 'icloud' | 'dropbox' | 'google-drive';
    };

    // Tools settings
    tools: {
        hashlineEdit: boolean; // Use LINE#HASH reference-based editing instead of str_replace
    };

    // Security settings
    security: {
        encryptApiKeys: boolean;
        requirePassword: boolean;
        sessionTimeout: number; // minutes
        enableLogging: boolean;
        logLevel: 'error' | 'warn' | 'info' | 'debug';
        autoApproveToolRequests: boolean; // Auto-approve all tool permission requests
        /** The permission mode of chats without one of their own; absent: ask. */
        defaultToolMode?: 'ask' | 'auto' | 'bypass';
        askOnlyForHighRiskCommands?: boolean; // Bash: only commands the tool model rates high risk ask
        // Sandbox settings for Bash tool
    };

    // Advanced settings
    advanced: {
        enableExperimentalFeatures: boolean;
        debugMode: boolean;
        developerMode: boolean;
        customCss?: string;
        customJs?: string;
        /** Programmatic Tool Calling: let any model orchestrate tools via the run_script sandbox. Defaults to true. */
        programmaticToolCalling?: boolean;
        /** RTK: compress supported Bash commands' output with the bundled rtk CLI. Defaults to true. */
        rtkEnabled?: boolean;
    };

    // Keybinding settings
    keybindings: {
        newChatThread: string;
        quickChat: string;
        searchThreads: string;
        sendMessage: string;
        openSettings: string;
        toggleSidebar: string;
        toggleWhisper: string;
        nextThread: string;
        previousThread: string;
        goBack: string;
        goForward: string;
    };

    // Memory settings (for semantic memory/RAG)
    memory: {
        enabled: boolean; // Master toggle for memory features
        autoSummarize: boolean; // Automatically summarize conversations and store memories
        autoRetrieve: boolean; // Automatically retrieve relevant memories before chat
        maxRetrievedMemories: number; // Maximum number of memories to inject (1-20)
        similarityThreshold: number; // Minimum similarity score for retrieval (0-1)
        queryRewriting?: boolean; // Use tool model to optimize search queries before embedding (default: true)
        summarizationModel?: string; // Optional model override for summarization
        toolModel?: string; // Optional tool model override for memory operations (format: providerId:modelId)
        embeddingModel?: string; // Optional embedding model override (default: text-embedding-3-small)
        // Sleep system: once-per-day dedup + archive of stale memories.
        // Modeled after biological sleep — fires at dailyTime in the local
        // timezone, missed nights run on the next app start.
        sleep?: {
            enabled: boolean; // master toggle for the sleep cycle
            dailyTime: string; // HH:MM 24h, local time
            temporaryTtlDays: number; // archive temp memories older than this
            archiveRetentionDays: number; // drop archive entries older than this
            similarityMergeThreshold: number; // Layer 2 cosine threshold (0-1)
            llmMergeLow: number; // Layer 3 lower cosine bound (0-1)
            llmEnabled: boolean; // run Layer 3 LLM merge
            llmBatchSize: number; // max cluster size sent to LLM per call
            // Collapse exact-content duplicates across userId namespaces: into the
            // owner's copy, or one person's accounts. Default true.
            dedupAcrossUserIds: boolean;
        };
    };

    // Skill extraction settings
    skillExtraction: {
        enabled: boolean; // Master toggle for auto skill extraction
        minToolCalls: number; // Minimum tool calls to trigger analysis (default: 5)
    };

    // Other tools' skill folders Alma reads; false turns one off (default: all on)
    skillFolders?: Partial<Record<'claudeCode' | 'codex' | 'agents' | 'claudePlugins', boolean>>;

    // Tool model settings
    toolModel: {
        model?: string; // Tool model for fast operations like title generation (format: providerId:modelId)
        // How much its calls may think: 'least' (default), 'medium', 'high', or 'model' (the model's own default)
        thinking?: 'least' | 'medium' | 'high' | 'model';
    };

    // Live translation of agent output (Alma Chat + Herdr Chat, every client).
    // mode 'original' (default) is off: no requests at all.
    liveTranslation?: {
        mode?: 'original' | 'translation' | 'bilingual';
        emphasis?: 'original' | 'translation'; // bilingual: the one that stands out (default 'original'); the other is faded
        source?: string; // 'auto' (default) or a language code: only blocks detected in it are translated
        target?: string; // 'zh-Hans' (default), 'zh-Hant', 'ja', 'ko', 'en', …
        model?: string; // providerId:modelId; empty = the tool model
    };

    // Vision model settings (opt-in fallback for non-vision main models)
    visionModel: {
        // Master toggle. Default off: when disabled, the main model is treated as
        // vision-capable and images are sent straight to it (no preprocessing).
        enabled?: boolean;
        // When enabled and the main model can't see images, describe them with this
        // model first and pass the text to the main model (format: providerId:modelId).
        model?: string;
    };

    // Onboarding state
    onboarding?: {
        dismissed: boolean;
        // Set once the user has acknowledged the Permissions step (either by
        // clicking Continue or having every required perm already granted).
        // We keep it separate from `dismissed` so we can ship the Permissions
        // step to existing users without rerunning the cinematic intro.
        permissionsDismissed?: boolean;
    };

    // Whisper settings (for speech-to-text)
    whisper: {
        enabled: boolean; // Master toggle for whisper features
        model: string; // Selected model name (e.g., 'base', 'small', 'medium')
        language: string; // Language code (e.g., 'en', 'zh', 'auto')
    };

    // Telegram Bot settings
    telegram: {
        enabled: boolean;
        botToken: string;
        allowedUserIds: string[]; // Telegram user IDs allowed to use the bot (empty = all)
        defaultModel?: string;
        channelWorkspaceMap?: Record<string, string>; // chatId -> workspaceId binding
        channelPromptMap?: Record<string, string>; // chatId -> optional custom prompt for bound workspace
    };

    // The name phones and other devices see for this computer (Remote Access
    // settings). Empty or missing: the machine's own name (ComputerName/hostname).
    deviceName?: string;

    // Mobile Relay settings — phone remote-controls this desktop through a
    // self-hosted reverse tunnel (relay-server/). The connect code is a
    // 256-bit secret; the phone's base URL becomes `${serverUrl}/c/${code}`.
    mobileRelay?: {
        enabled: boolean;
        serverUrl: string;
        connectCode: string;
        registrationKey?: string;
        // When true the phone↔desktop traffic is end-to-end encrypted
        // (authenticated ECDH keyed by the connect code) so the relay only
        // ever sees ciphertext, and the desktop registers under a one-way
        // routing token instead of the raw code's hash.
        e2eEncryption?: boolean;
    };

    // What opens on launch / Dock click (electron/remoteLaunch.ts). `lastHostId`
    // and `lastWindow` are written by main only; a settings save keeps the stored ones.
    remoteLaunch?: {
        openOnLaunch: 'lastRemote' | 'local' | 'ask';
        // This computer runs no Alma backend and connects straight to a remembered host.
        clientOnly: boolean;
        lastHostId?: string | null;
        lastWindow?: 'local' | 'remote';
    };

    // Team host (团队主机) — this desktop hosts channels other Almas can join
    // over the LAN. Members hold their own membership row outside settings.
    team?: {
        host?: {
            enabled: boolean;
            port: number;
            name: string;
        };
    };

    // Scheduled tasks (cron jobs). Set with `alma config set cron.defaultTimeoutSeconds 1800`.
    cron?: {
        /** Time limit for one run when the job sets none: 0 = no limit, else 30..86400. Default 600. */
        defaultTimeoutSeconds?: number;
    };

    // Discord settings
    discord?: {
        enabled: boolean;
        botToken: string;
        allowedGuildIds?: string[];
        allowedChannelIds?: string[];
        defaultModel?: string;
        channelWorkspaceMap?: Record<string, string>; // channelId -> workspaceId binding
        channelPromptMap?: Record<string, string>; // channelId -> optional custom prompt for bound workspace
        ignoreNonMentionMessages?: boolean; // Only respond when @mentioned, replied to, or DMed
    };

    // Feishu (飞书, CN) settings — connection is via lark-cli QR scan, no manual credentials
    feishu?: {
        enabled: boolean;
        /** @deprecated Legacy manual credentials, no longer used */
        appId?: string;
        /** @deprecated Legacy manual credentials, no longer used */
        appSecret?: string;
        /** @deprecated */
        verificationToken?: string;
        /** @deprecated */
        encryptKey?: string;
        defaultModel?: string;
        channelWorkspaceMap?: Record<string, string>; // chatId -> workspaceId binding
        channelPromptMap?: Record<string, string>; // chatId -> optional custom prompt for bound workspace
    };

    // Lark (international) settings — independent connection from Feishu (CN)
    lark?: {
        enabled: boolean;
        defaultModel?: string;
        channelWorkspaceMap?: Record<string, string>; // chatId -> workspaceId binding
        channelPromptMap?: Record<string, string>; // chatId -> optional custom prompt for bound workspace
    };

    // WeChat (微信) settings
    weixin?: {
        enabled: boolean;
        defaultModel?: string;
        channelWorkspaceMap?: Record<string, string>; // chatId -> workspaceId binding
        channelPromptMap?: Record<string, string>; // chatId -> optional custom prompt for bound workspace
    };

    // TTS settings (for text-to-speech in Telegram)
    tts: {
        provider: 'elevenlabs' | 'openai' | 'local';
        apiKey: string;
        voiceId: string;
        modelId?: string; // ElevenLabs model ID
        // On-device "Read Aloud" (sherpa-onnx) toggles
        autoReadReplies?: boolean; // auto-speak completed assistant replies
        readNotifications?: boolean; // read background notifications aloud
        // Read Aloud voice engine; unset = CosyVoice 2 on Apple Silicon, sherpa elsewhere
        engine?: 'cosyvoice2' | 'cosyvoice3' | 'qwen3' | 'sherpa';
        // CosyVoice reference clip; unset = the bundled voice. No refText → cross-lingual.
        cosyvoice?: {
            refAudioPath?: string;
            refText?: string;
        };
    };

    // Web Search settings
    webSearch: {
        engine: 'google' | 'xiaohongshu' | 'deepseek'; // Search engine to use (deepseek: DeepSeek's Search and Fetch APIs)
    };

    /** Show the floating Picture-in-Picture panel while the agent drives the desktop. Unset = on. */
    computerUsePipEnabled?: boolean;
    /**
     * Models the user starred (`providerId:modelId`), in the order they were
     * starred. Every model picker lists them in a「收藏」group at the top,
     * ahead of the per-provider groups. Unset = none.
     */
    favoriteModels?: string[];

    // Image generation settings
    imageGen?: {
        model?: string; // Preferred image model id; empty = auto-select best available
        aspectRatio?: string; // Preferred aspect ratio (e.g. '1:1', '16:9', '9:16'); 'auto'/empty = unconstrained
    };

    // Terminal settings
    terminal: {
        fontFamily: string; // Font family for terminal (e.g., 'Menlo', 'Fira Code')
        fontSize: number; // Font size in pixels (8-24)
        persistTerminals: boolean; // Keep terminals alive across thread switches
        cursorBlink: boolean; // Whether the terminal cursor should blink
        shell?: string; // Program a new terminal tab runs; '' or missing for the default (shellDetector.getTerminalShell)
    };

    // Theme settings (base46 integration)
    themeConfig: {
        // base46 theme for dark mode (null = use default built-in dark theme)
        darkTheme: string | null;
        // base46 theme for light mode (null = use default built-in light theme)
        lightTheme: string | null;
        // Plugin theme ID (null = no plugin theme applied)
        pluginThemeId: string | null;
        // Win98 easter egg: dragging the window leaves the classic frozen-frame
        // trail. Undefined counts as enabled (default on).
        win98Trail?: boolean;
        // A scheme's style beyond its colours, keyed by the scheme name
        // ("custom:<name>" for a custom theme): a retro window chrome
        // (win98 | winxp | longhorn | longhorn-dark), square corners and
        // the UI font. Drawn by the native desktop app.
        styles?: Record<string, { chrome?: string; square?: boolean; font?: string }>;
        // NvChad configuration sync
        nvchad: {
            enabled: boolean;
            configPath: string | null;
            autoSync: boolean;
        };
    };

    // Managed specialist agents
    agents: AgentOrchestrationSettings;

    // Appshots — double-modifier press to grab the user's frontmost window
    // (screenshot + AX text) and attach it to the next chat message.
    // 1:1 mirror of Codex's Appshots feature. macOS-only.
    /** In-app browser. */
    browser?: {
        /** Isolated environments (separate cookies/storage); the default environment is implicit. */
        environments?: Array<{ id: string; name: string; color: string }>;
    };
    appshots?: {
        /** `null` disables. Same vocabulary as Codex. */
        hotkey: 'DoubleCommand' | 'DoubleOption' | 'DoubleShift' | 'BothCommand' | 'BothOption' | 'BothShift' | null;
        /**
         * Where the captured shot lands:
         *   - 'current' — drop into the currently-open chat thread (default;
         *                 most appshots are taken while the user is already
         *                 mid-conversation about the window they're inspecting).
         *   - 'new'     — always start a fresh thread, matching Codex's
         *                 dedicated hotkey-window UX.
         */
        target?: 'new' | 'current';
    };

    // Activity Recorder — silent background capture, dedup, OCR, analysis
    activityRecorder?: {
        enabled: boolean;
        outputDir?: string;

        // Capture cadence & dedup
        snapshotDebounceMs: number;
        heartbeatIntervalMs: number;
        idleThresholdMs: number;
        typingPauseMs: number;
        visualCheckIntervalMs: number;
        histogramChangeThreshold: number;
        pixelDiffThreshold: number;
        pixelTolerance: number;

        // OCR / input
        enableOcr: boolean;
        ocrLanguages: string[];
        enableInputMonitor: boolean;
        sensitiveApps: string[];

        // Storage
        maxStorageBytes: number;
        captureFormat: 'jpg' | 'png';
        jpegQuality: number;

        // Chat integration is hard-wired: when the recorder is enabled, Alma
        // appends a static ~300-token capability notice to the system prompt so
        // the assistant can query activity on demand via `alma activity …`.
        // Dynamic digest injection is intentionally NOT supported — it would
        // bust Anthropic/Gemini prompt caches and bloat context every turn.

        /** Run OCR on 1 in every N snapshots (1 = every, 5 = every 5th). */
        ocrEveryN?: number;
        /** The user's own OCR redaction rules, one regex per entry. */
        ocrRedactRules?: string[];
    };
}

// Re-export API types
export type {
    ModelWithProvider,
    ProviderModel,
    ProviderConfig,
    APIChatMessage,
    ChatCompletionRequest,
    APIServerInfo,
    ModelCapabilities,
    ModelWithCapabilities,
    ProviderAccountInfo,
} from './api';

// Re-export Chat types
export type {
    BroadcastMessage,
    ChatMessage,
    ChatThread,
    ChatThreadWithMessages,
    ThreadSearchResult,
    ThreadFileWrite,
    ThreadFileWriteChange,
    ThreadFileEditChange,
    ThreadFileChange,
    ThreadFileChangeType,
    AgentCrewTimeline,
    AgentMissionWithTimeline,
    AgentRunRecord,
    AgentHandoffRecord,
    MissionSprintRecord,
    SprintContractRecord,
    SprintEvaluationRecord,
    SprintCriterion,
    SprintGrade,
    HarnessPhase,
    HarnessRole,
    HarnessProgressEvent,
    FileUIPart,
    TextUIPart,
    UIMessage,
    GenerationCompletedData,
} from './chat';

// Re-export auto-update types
export type { AutoUpdateStatus, AutoUpdateStatusPayload, ManualUpdateResult, AppInfo, UpdateInfoPayload } from './auto-update';

// Re-export MCP types
export type {
    MCPTransport,
    MCPParameter,
    MCPInstallationMethod,
    MCPRegistryServer,
    MCPServerConfig,
    MCPInstalledServer,
    MCPServerStatus,
    MCPTool,
    MCPResource,
    MCPPrompt,
    MCPServerCapabilities,
    MCPServerWithCapabilities,
    CreateMCPServerInput,
    UpdateMCPServerInput,
    MCPInstallRequest,
    MCPMarketplaceResponse,
} from './mcp';

// Re-export Prompt types
export type { Prompt, CreatePromptInput, UpdatePromptInput } from './prompt';
