import { sqliteTable, text, integer } from 'drizzle-orm/sqlite-core';
import { relations, InferSelectModel, InferInsertModel } from 'drizzle-orm';
import { UIMessage } from 'ai';
import type {
    AgentHandoffPacket,
    AgentHandoffStatus,
    AgentMissionStatus,
    AgentRunStatus,
    ContractStatus,
    HarnessPhase,
    HarnessRole,
    NegotiationTurn,
    SprintCriterion,
    SprintGrade,
    SprintStatus,
} from '../shared/lib/agentCrew';

// ============================================================================
// Provider Type Constants
// ============================================================================

/**
 * Provider types stored in the database.
 * These are providers configured via the UI and stored in the providers table.
 */
export const DATABASE_PROVIDER_TYPES = [
    'openai',
    'anthropic',
    'google',
    'aihubmix',
    'openrouter',
    'deepseek',
    'copilot',
    'azure',
    'moonshot',
    'custom',
    'acp',
    'claude-subscription',
    'zai-coding-plan',
    'kimi-coding-plan',
    'opencode-go',
    'cloudflare-ai-gateway',
    'ollama',
    'volcengine',
] as const;

export type DatabaseProviderType = (typeof DATABASE_PROVIDER_TYPES)[number];

/**
 * All supported provider types including plugin providers.
 * This is the single source of truth for provider types throughout the application.
 * Note: 'plugin' providers are not stored in the database - they come from the plugin registry.
 */
export const PROVIDER_TYPES = [...DATABASE_PROVIDER_TYPES, 'plugin'] as const;

export type ProviderType = (typeof PROVIDER_TYPES)[number];

/**
 * Provider types that support embedding models.
 * These are providers whose APIs can generate vector embeddings.
 *
 * Note: 'plugin' is not included here because plugin embedding support depends on
 * the plugin's SDK type (openai/google/custom). Use isPluginEmbeddingCapable()
 * to check if a specific plugin provider supports embeddings.
 */
export const EMBEDDING_CAPABLE_PROVIDER_TYPES = [
    'openai',
    'google',
    'aihubmix',
    'openrouter',
    'deepseek',
    'azure',
    'moonshot',
    'volcengine',
    'custom',
    'ollama',
] as const;

export type EmbeddingCapableProviderType = (typeof EMBEDDING_CAPABLE_PROVIDER_TYPES)[number];

/**
 * Check if a provider type supports embedding models.
 * For plugin providers, use isPluginEmbeddingCapable() instead.
 */
export function isEmbeddingCapableProvider(type: string): type is EmbeddingCapableProviderType {
    return (EMBEDDING_CAPABLE_PROVIDER_TYPES as readonly string[]).includes(type);
}

/**
 * Check if a plugin provider supports embeddings based on its SDK type.
 * Plugin providers use underlying SDK types (openai, google, custom) that determine
 * their embedding capability.
 * @param sdkType - The plugin's SDK type (from providerRegistry.getSDKType())
 */
export function isPluginEmbeddingCapable(sdkType: string | null | undefined): boolean {
    if (!sdkType) return false;
    // Only openai and google SDK types support embeddings
    return sdkType === 'openai' || sdkType === 'google';
}

/**
 * Map a provider type to its embedding SDK type.
 * Used for creating embedding model instances.
 */
export function getEmbeddingSdkType(type: string): 'openai' | 'google' | 'custom' {
    if (
        type === 'openai' ||
        type === 'aihubmix' ||
        type === 'openrouter' ||
        type === 'deepseek' ||
        type === 'azure' ||
        type === 'moonshot' ||
        type === 'ollama'
    ) {
        return 'openai';
    }
    if (type === 'google') {
        return 'google';
    }
    return 'custom';
}

/**
 * Get enabled models as full StoredProviderModel objects.
 * This is a helper for transitioning from the old schema where models was StoredProviderModel[].
 * @param enabledModelIds - Array of enabled model IDs (from provider.models)
 * @param availableModels - Array of all available models (from provider.availableModels)
 * @returns Array of StoredProviderModel objects for the enabled models
 */
export function getEnabledModels(enabledModelIds: string[], availableModels: StoredProviderModel[]): StoredProviderModel[] {
    return enabledModelIds.map(id => availableModels.find(m => m.id === id)).filter((m): m is StoredProviderModel => m !== undefined);
}

/**
 * Get a single model from availableModels by ID.
 * @param modelId - The model ID to find
 * @param availableModels - Array of all available models
 * @returns The model or undefined if not found
 */
export function getModelById(modelId: string, availableModels: StoredProviderModel[]): StoredProviderModel | undefined {
    return availableModels.find(m => m.id === modelId);
}

export interface ChatMessageUsageMetadata {
    inputTokens?: number;
    outputTokens?: number;
    totalTokens?: number;
    /** Measured context size reported by an ACP agent (`usage_update.used`), excluding cumulative turn output. */
    contextTokens?: number;
    reasoningTokens?: number;
    cachedInputTokens?: number; // Cache read tokens (from cache_read_input_tokens)
    cacheWriteInputTokens?: number; // Cache write tokens (from cache_creation_input_tokens)
    timeToFirstTokenMs?: number;
    streamingDurationMs?: number;
    tokensPerSecond?: number;
    peakTokensPerSecond?: number;
}

export interface ChatMessageMemoryInfo {
    id: string;
    content: string;
    type: 'created' | 'updated' | 'used';
}

/**
 * A resource produced/touched during an assistant turn that should be surfaced
 * as a card at the bottom of the message (mirrors Codex's "endResources").
 * Populated by skills/tools/server logic; the renderer never inspects
 * markdown content to derive these.
 */
export interface AssistantEndResource {
    type: 'file' | 'website';
    /** Absolute filesystem path (file) */
    path?: string;
    /** URL or local path target (website) */
    target?: string;
    /** Optional human title (overrides derived basename / website title) */
    title?: string;
    /** Optional one-line summary of what this resource is / why the user should open it */
    description?: string;
}

/**
 * A reply to one earlier message (Telegram-style). `excerpt` is a snapshot of
 * the original's text taken when the reply was written, so the quote still
 * reads after the original is compacted, trimmed or deleted.
 * Built/validated by shared/lib/messageReply.ts; iOS reads the same field names.
 */
export interface ChatMessageReplyTo {
    messageId: string;
    threadId: string;
    role: 'user' | 'assistant';
    excerpt: string;
}

/** Author stamp for assistant messages written by a specific Bot persona. */
export interface BotAuthorMeta {
    botId: string;
    slug: string;
    name: string;
    avatar?: string | null;
    color?: string | null;
}

export interface ChatMessageMetadata {
    /**
     * Files the user sent with this message, saved under
     * `<userData>/attachments/<hash>/<filename>` whatever the model can read
     * (electron/services/turnAttachments.ts).
     */
    attachments?: { filename?: string; path: string; mediaType: string; size: number; width?: number; height?: number }[];
    /**
     * A notice the personal agent posted into the main conversation: a
     * background run's report, an approval request, or an incoming message.
     * Clients draw it as a card (electron/personal/personalAgent.ts).
     */
    personal?: {
        type: 'report' | 'approval' | 'inbound' | 'progress' | 'message' | 'routine';
        runId?: string;
        jobId?: string;
        kind?: 'routine' | 'dispatch' | 'inbound';
        status?: string;
        threadId?: string;
        title?: string;
        approvalId?: string;
        category?: 'web' | 'browser' | 'files' | 'send' | 'spend';
        /** An approval's whole held call; the text carries a one-line summary. */
        action?: string;
        herdrPaneId?: string;
        herdrWorkspaceId?: string;
        /** Which bot produced this notice/approval (multi-bot personal agent). */
        botId?: string;
        botName?: string;
        botAvatar?: string | null;
        botColor?: string | null;
    };
    /** Which bot authored this assistant message (in Bot Rooms, Bot DMs, Team channels, or group chats). */
    botAuthor?: BotAuthorMeta;
    /** Server repair revision for interrupted streaming tool/reasoning parts. */
    _stuckStateFixed?: number;
    /** Origin of the message; automation must not advance user participation time. */
    source?: string;
    /** Set on user messages posted by a teammate (electron/team/core.ts); absent = the organizer. */
    teamAuthor?: { memberId: string; name: string; avatar?: string | null };
    /** Team reply: the passage of an earlier message this one points at. */
    quote?: string;
    /** Reply to an earlier message in this thread (ChatMessageReplyTo). */
    replyTo?: ChatMessageReplyTo;
    /**
     * A voice capsule (electron/personal/voiceNote.ts): on a user message, what they
     * said (the text is its transcript); on an assistant message, the reply
     * read aloud or a voice note Alma sent.
     */
    voice?: { url: string; mediaType: string; durationMs: number; waveform: number[] };
    /**
     * Personal main chat: this reply repeats the earlier one with this id
     * (shared/lib/duplicateReply.ts). Clients render nothing for it; the row
     * stays for the model's context.
     */
    personalDuplicateOf?: string;
    sentAtTimeZone?: string;
    reasoningDuration?: number;
    usage?: ChatMessageUsageMetadata;
    turnEndReason?: string; // Why the LLM turn ended (e.g. "stop", "length", "error", "abort", etc.)
    // Set on an assistant row whose turn was cut off by Stop (or another abort).
    // Its trailing reasoning is unfinished thinking, never an answer, so the
    // renderer must not promote it to reply text (src/lib/trailingReasoningAnswer.ts).
    stopped?: boolean;
    // Snapshot ID for file rollback - created before assistant message generation
    snapshotId?: string;
    // Versioning/UI metadata (computed when reading)
    slotId?: string;
    depth?: number;
    versionIndex?: number;
    versionCount?: number;
    // Set on the optimistic user-message that src/pages/Main.tsx creates
    // before navigating to /chat/:id during the new-chat handshake. The
    // preview bubble in Main.tsx has already animated the bubble into place,
    // so ChatMessageCard reads this flag at first mount to skip its floatIn
    // and only sweep the sheen. Never set on real (server-produced) messages,
    // so it doesn't survive optimistic→real swap — but VirtualizedMessageList
    // keys user messages by `user-d${depth}` to preserve React identity, so
    // ChatMessageCard's lazy init runs once with the optimistic data and the
    // resulting animation choice sticks for the lifetime of the card.
    fromNewChatPreview?: boolean;
    // Echo of the client-side `optimistic-*` placeholder id this user message
    // was submitted with. The renderer reconciles the persisted row against its
    // optimistic bubble by EXACT id via this field; positional (depth) matching
    // is only the legacy fallback. Without it, any client/server list-length
    // drift — or a missed message_added broadcast later healed by a snapshot —
    // leaves the optimistic bubble next to the real row: two identical
    // adjacent user messages (0.0.891 field report).
    optimisticId?: string;
    // True on a user message inserted into a running turn (steer). The reply
    // above it is still streaming until the server folds it in, so the list
    // must not treat this row as the live tail (src/lib/liveTail.ts).
    steering?: boolean;
    // Delivery lifecycle of a steering message: 'delivered' once folded into
    // the model / follow-up turn, 'dropped' if the turn was stopped before it
    // reached the model. A JSON key: no migration.
    steeringState?: 'queued' | 'delivered' | 'dropped';
    // Memory associations
    createdMemories?: ChatMessageMemoryInfo[];
    usedMemories?: ChatMessageMemoryInfo[];
    deletedMemories?: ChatMessageMemoryInfo[]; // Memories deleted based on conversation content
    // Flag to indicate if memories have been extracted from this message (prevents duplicate extraction)
    memoryExtracted?: boolean;
    memoryExtractedAt?: string; // ISO timestamp of when memory was extracted
    // Auto-selected tools (when using auto tool selection mode)
    autoSelectedTools?: string[];
    // The tools the turn ended with active (auto tool selection), kept
    // active on later turns so the prompt cache's tool prefix only grows
    // (tools/activeToolSet.ts turnLoadedTools). A JSON key: no migration.
    loadedTools?: string[];
    // Auto-selected skills (when using auto skill selection mode)
    autoSelectedSkills?: string[];
    // Names for autoSelectedSkills, index-aligned. Skill ids hash the skill's
    // absolute path, so the same bundled skill has a different id in the
    // packaged app and in `pnpm dev`, and a renamed/removed skill has none;
    // the name is what history should show.
    autoSelectedSkillNames?: string[];
    // Skills selected via slash command picker (shown as inline badges)
    slashSelectedSkills?: Array<{ id: string; name: string }>;
    // Number of memories retrieved for context
    retrievedMemoriesCount?: number;
    // Quick reply suggestions generated by AI
    suggestions?: string[];
    // Auto skill extraction
    skillExtractionAnalyzed?: boolean;
    skillExtractionAnalyzedAt?: string;
    skillExtractionToolCallCount?: number; // cumulative tool calls at time of analysis
    skillExtractionNoToolModel?: boolean; // the analysis was due but no tool model is set: the reply says so
    extractedSkill?: {
        id: string;
        name: string;
        description: string;
        path: string;
        action: 'created' | 'updated';
    };
    // Context compaction metadata
    isCompactionIndicator?: boolean; // True if this message is a compaction indicator
    isRecoveryInjected?: boolean; // Startup recovery's injected user turn: clients show a chip, never the text
    isCompactionSummary?: boolean; // True if this message contains the summary of compacted messages (legacy, no longer used)
    isCompacted?: boolean; // True if this message has been compacted (should be skipped when sending to LLM)
    compactedPartsBefore?: number; // Parts [0, n) of this row were folded into a summary; the rest is still live
    liveTurnMessageId?: string; // Indicator persisted at turn end: the bubble whose kept tail this summary precedes (its usage is still the truth)
    compactedMessageCount?: number; // Number of messages that were compacted
    compactedMessageIds?: string[]; // IDs of messages that were compacted (stored in indicator message)
    compactionSummary?: string; // Summary text to use instead of compacted messages (stored in indicator message)
    originalTokens?: number; // Token count before compaction
    compactedTokens?: number; // Token count after compaction
    // Subagent message metadata
    subagentTaskId?: string;
    subagentParentMessageId?: string;
    /** The model a subagent run got, and its reasoning effort (Discord: xiaoyumuxi). */
    subagentModel?: string;
    subagentEffort?: string;
    // Files/websites the assistant turn produced — rendered as cards under the message.
    // Populated explicitly by skills/tools; not auto-derived from markdown.
    endResources?: AssistantEndResource[];
    // Emoji reactions the user put on this message (shared/lib/messageReactions.ts).
    // One entry per distinct emoji, in the order first added.
    reactions?: MessageReaction[];
}

export interface MessageReaction {
    emoji: string;
    reactedAt: string; // ISO timestamp
    /** 'assistant' when Alma put it there (the personal agent's "on it" ack); absent = the user. */
    by?: 'assistant';
}

export type ReasoningEffort = 'off' | 'low' | 'medium' | 'high' | 'xhigh' | 'max' | 'ultra' | 'persistent';

// Prompt Apps - reusable prompt templates with placeholders
export type PlaceholderType = 'text' | 'textarea' | 'select' | 'image' | 'file' | 'checkbox' | 'number' | 'date';

export interface PlaceholderConfig {
    id: string;
    name: string;
    type: PlaceholderType;
    label: string;
    required: boolean;
    defaultValue?: string | boolean | number;
    placeholder?: string;
    options?: string[];
    accept?: string;
    multiple?: boolean;
    min?: number;
    max?: number;
}

export const promptApps = sqliteTable('prompt_apps', {
    id: text('id').primaryKey(),
    name: text('name').notNull(),
    description: text('description'),
    icon: text('icon'),
    promptTemplate: text('prompt_template').notNull(),
    placeholders: text('placeholders', { mode: 'json' }).$type<PlaceholderConfig[]>().notNull().default([]),
    model: text('model'),
    tools: text('tools', { mode: 'json' }).$type<string[] | '__auto__'>(), // Tool selection: array of tool keys or '__auto__'
    reasoningEffort: text('reasoning_effort').$type<ReasoningEffort>(),
    expectsImageResult: integer('expects_image_result', { mode: 'boolean' }).notNull().default(false),
    isIncognito: integer('is_incognito', { mode: 'boolean' }).notNull().default(false), // Incognito mode for threads created by this app
    enabled: integer('enabled', { mode: 'boolean' }).notNull().default(true),
    shortcut: text('shortcut'), // Global shortcut to launch this prompt app, e.g. "Cmd+Shift+1"
    windowWidth: integer('window_width'), // Custom window width
    windowHeight: integer('window_height'), // Custom window height
    fontSize: integer('font_size'), // Custom font size for this prompt app
    sortOrder: integer('sort_order').notNull().default(0),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Quick Prompts - simple reusable prompt templates with name and content
export const prompts = sqliteTable('prompts', {
    id: text('id').primaryKey(),
    name: text('name').notNull(), // Unique trigger name (e.g., "commit")
    content: text('content').notNull(), // The prompt content to submit
    sortOrder: integer('sort_order').notNull().default(0),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Remote hosts - SSH targets for remote workspaces. Alma always drives the
// system `ssh` binary, so a row is either an ~/.ssh/config alias (everything
// resolved by ssh itself) or a manual user@host with optional port/identity.
export const remoteHosts = sqliteTable('remote_hosts', {
    id: text('id').primaryKey(),
    name: text('name').notNull(), // Display name (defaults to the target/alias)
    sshTarget: text('ssh_target').notNull(), // What gets passed to ssh: config alias or user@host
    port: integer('port'), // Optional -p override
    identityFile: text('identity_file'), // Optional -i override
    source: text('source').$type<'manual' | 'ssh_config'>().default('manual').notNull(),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Email accounts — mailboxes connected as a Channel (IMAP in, SMTP out).
// Alma is the single operator: one user connects, configures and confirms;
// recipients stay on plain email. Passwords are app-specific passwords stored
// like provider API keys (local sqlite).
export const emailAccounts = sqliteTable('email_accounts', {
    id: text('id').primaryKey(),
    name: text('name').notNull(), // Display name, e.g. 教研室邮箱
    email: text('email').notNull(), // The address itself (also the SMTP From)
    imapHost: text('imap_host').notNull(),
    imapPort: integer('imap_port').default(993).notNull(),
    imapSecure: integer('imap_secure', { mode: 'boolean' }).default(true).notNull(),
    smtpHost: text('smtp_host').notNull(),
    smtpPort: integer('smtp_port').default(465).notNull(),
    smtpSecure: integer('smtp_secure', { mode: 'boolean' }).default(true).notNull(),
    username: text('username').notNull(),
    password: text('password').notNull(),
    enabled: integer('enabled', { mode: 'boolean' }).default(true).notNull(),
    // Show a notification when new mail lands in the inbox
    notify: integer('notify', { mode: 'boolean' }).default(true).notNull(),
    // Highest IMAP UID already ingested (per-account cursor; UIDVALIDITY resets it)
    lastUid: integer('last_uid').default(0).notNull(),
    uidValidity: text('uid_validity'),
    lastCheckedAt: text('last_checked_at'),
    status: text('status').$type<'unknown' | 'connected' | 'error'>().default('unknown').notNull(),
    statusError: text('status_error'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Inbox items (原料仓) — one row per ingested email. Deliberately NOT a
// thread: mail lands here as raw material and is processed on demand via
// @-references. No assignee, no state machine beyond pending/dismissed/done —
// this must never grow into a ticketing system.
export const inboxItems = sqliteTable('inbox_items', {
    id: text('id').primaryKey(),
    accountId: text('account_id').notNull(),
    uid: integer('uid'), // IMAP UID within the account's mailbox
    messageId: text('message_id'), // RFC 5322 Message-ID (dedupe + reply threading)
    subject: text('subject'),
    fromAddr: text('from_addr'),
    toAddrs: text('to_addrs'), // JSON array of addresses
    ccAddrs: text('cc_addrs'), // JSON array of addresses
    date: text('date'),
    snippet: text('snippet'), // First ~300 chars of text body for cards/lists
    bodyText: text('body_text'),
    bodyHtml: text('body_html'),
    attachments: text('attachments'), // JSON [{filename,path,size,mime}] saved to disk
    status: text('status').$type<'pending' | 'dismissed' | 'done'>().default('pending').notNull(),
    // Reply/forward draft awaiting the user's confirmation: JSON
    // {to,cc,subject,body,inReplyTo} — written by `alma mail draft`, sent only
    // from the UI confirm (or the user's own non-tool CLI).
    draft: text('draft'),
    sentAt: text('sent_at'), // When the draft was actually sent via SMTP
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Workspaces - directories for tool execution context
export const workspaces = sqliteTable('workspaces', {
    id: text('id').primaryKey(),
    path: text('path').notNull(), // Actual filesystem path
    name: text('name').notNull(), // Display name
    icon: text('icon'), // User-picked emoji, or an installed app's icon as a PNG data URL, shown instead of the name's first letter (null = letter)
    remoteHostId: text('remote_host_id'), // Set when the path lives on a remote_hosts row (null = local)
    isTemporary: integer('is_temporary', { mode: 'boolean' }).default(false).notNull(), // Whether this is an auto-created temp workspace
    showInList: integer('show_in_list', { mode: 'boolean' }).default(true).notNull(), // Whether to show in workspace selector (for hiding temp workspaces)
    isSession: integer('is_session', { mode: 'boolean' }).default(false).notNull(), // Codex-style per-chat session workspace (~/Documents/Alma/<date>/<slug>) scaffolded with outputs/work/tmp
    // Worktree support
    isWorktree: integer('is_worktree', { mode: 'boolean' }).default(false).notNull(), // Whether this workspace is a git worktree
    parentWorkspaceId: text('parent_workspace_id'), // Reference to parent workspace if this is a worktree (self-referential, can't use .references() here)
    worktreeBranch: text('worktree_branch'), // Branch name for worktree workspaces
    autoWorktree: integer('auto_worktree', { mode: 'boolean' }).default(false).notNull(), // Auto-create worktrees for new threads
    autoWorktreeBaseBranch: text('auto_worktree_base_branch'), // Custom base branch for auto-created worktrees (e.g., 'develop')
    // PR tracking (for worktree workspaces)
    prNumber: integer('pr_number'), // GitHub PR number
    prUrl: text('pr_url'), // GitHub PR URL
    prState: text('pr_state'), // 'OPEN' | 'MERGED' | 'CLOSED'
    prBaseBranch: text('pr_base_branch'), // Base branch for the PR (e.g., 'main')
    // Pinned references (双链 scope): JSON array of {uri,label}. Every thread in
    // this workspace inherits these objects into <referenced_objects>. Set only
    // at the project level (settings UI / user CLI) — never from inside a thread.
    pinnedReferences: text('pinned_references'),
    // Project card (JSON, see electron/projectCard.ts): brief / current focus /
    // resume pointers + a pending agent proposal. Confirmed state is the USER's.
    projectCard: text('project_card'),
    // Project run configuration (JSON): preferred agents/skills, default
    // model/effort, restricted allow-lists, completion templates.
    projectConfig: text('project_config'),
    // Set when the user deletes a project that still has threads: the project
    // leaves the sidebar and pickers, its threads stay attached but hidden, and
    // adding the same folder again restores both.
    archivedAt: text('archived_at'),
    // More folders the project spans besides `path` (JSON array of absolute
    // paths, electron/projectFolders.ts). `path` stays the working directory;
    // these are handed to the agent as additional directories (--add-dir).
    additionalPaths: text('additional_paths'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const chatThreads = sqliteTable('chat_threads', {
    id: text('id').primaryKey(),
    title: text('title').notNull(),
    model: text('model'),
    tools: text('tools', { mode: 'json' }).$type<string[] | '__auto__'>(), // Tool selection: array of tool keys or '__auto__'
    toolsCompactView: integer('tools_compact_view', { mode: 'boolean' }), // Tool selector compact view preference
    promptAppId: text('prompt_app_id').references(() => promptApps.id, { onDelete: 'set null' }),
    workspaceId: text('workspace_id').references(() => workspaces.id, { onDelete: 'set null' }), // Workspace for tool execution context
    artifactWorkspaceId: text('artifact_workspace_id').references(() => workspaces.id, { onDelete: 'set null' }), // Dedicated workspace for artifact file operations
    isGenerating: integer('is_generating', { mode: 'boolean' }).default(false),
    isFavorited: integer('is_favorited', { mode: 'boolean' }).default(false),
    isFavoritePinned: integer('is_favorite_pinned', { mode: 'boolean' }).default(false),
    favoritePinnedOrder: integer('favorite_pinned_order'),
    sidebarPinSlot: integer('sidebar_pin_slot'),
    isIncognito: integer('is_incognito', { mode: 'boolean' }).default(false), // Incognito mode: disables all memory features
    enableArtifacts: integer('enable_artifacts', { mode: 'boolean' }).default(false), // Artifacts mode: enables rich content preview
    parentThreadId: text('parent_thread_id'), // Thread this was forked/branched from (for context continuity)
    reasoningEffort: text('reasoning_effort').$type<ReasoningEffort>().default('medium'),
    fastMode: integer('fast_mode', { mode: 'boolean' }), // Priority service tier on models that offer it; null = the provider's default
    skillIds: text('skill_ids', { mode: 'json' }).$type<string[] | '__auto_skill__'>(), // Skill selection: array of skill IDs or '__auto_skill__'
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    metadata: text('metadata', { mode: 'json' }).$type<any>().default({}),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const chatMessages = sqliteTable('chat_messages', {
    id: text('id').primaryKey(),
    threadId: text('thread_id')
        .notNull()
        .references(() => chatThreads.id, { onDelete: 'cascade' }),
    // Message graph fields
    parentId: text('parent_id'),
    // A logical slot grouping all versions of the same position in a thread
    slotId: text('slot_id'),
    // Depth from the start of the conversation (root = 0)
    depth: integer('depth').default(0).notNull(),
    // Subagent message fields - links to parent message's tool call
    parentToolCallId: text('parent_tool_call_id'), // toolCallId of the parent tool-Task part
    message: text('message', { mode: 'json' }).$type<UIMessage>().notNull(),
    timestamp: text('timestamp').notNull(),
    metadata: text('metadata', { mode: 'json' }).$type<ChatMessageMetadata>().default({}),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const appSettings = sqliteTable('app_settings', {
    id: text('id').primaryKey().default('default'),
    settingsData: text('settings_data').notNull(), // JSON string of all settings
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const agentMissions = sqliteTable('agent_missions', {
    id: text('id').primaryKey(),
    threadId: text('thread_id')
        .notNull()
        .references(() => chatThreads.id, { onDelete: 'cascade' }),
    rootMessageId: text('root_message_id').notNull(),
    title: text('title').notNull(),
    objective: text('objective').notNull(),
    status: text('status').$type<AgentMissionStatus>().notNull().default('running'),
    sharedSummary: text('shared_summary'),
    harnessMode: text('harness_mode'),
    specArtifactPath: text('spec_artifact_path'),
    maxIterations: integer('max_iterations'),
    currentPhase: text('current_phase').$type<HarnessPhase>(),
    currentSprintId: text('current_sprint_id'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const agentRuns = sqliteTable('agent_runs', {
    id: text('id').primaryKey(),
    missionId: text('mission_id')
        .notNull()
        .references(() => agentMissions.id, { onDelete: 'cascade' }),
    taskId: text('task_id').notNull().unique(),
    agentId: text('agent_id').notNull(),
    agentName: text('agent_name').notNull(),
    parentRunId: text('parent_run_id'),
    spawnedByHandoffId: text('spawned_by_handoff_id'),
    executionMode: text('execution_mode').notNull(),
    model: text('model'),
    status: text('status').$type<AgentRunStatus>().notNull().default('queued'),
    inputSummary: text('input_summary').notNull(),
    outputSummary: text('output_summary'),
    harnessRole: text('harness_role').$type<HarnessRole>(),
    sprintId: text('sprint_id'),
    attemptNumber: integer('attempt_number'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const agentHandoffs = sqliteTable('agent_handoffs', {
    id: text('id').primaryKey(),
    missionId: text('mission_id')
        .notNull()
        .references(() => agentMissions.id, { onDelete: 'cascade' }),
    fromRunId: text('from_run_id'),
    toAgentId: text('to_agent_id').notNull(),
    toAgentName: text('to_agent_name').notNull(),
    toRunId: text('to_run_id'),
    status: text('status').$type<AgentHandoffStatus>().notNull().default('created'),
    packet: text('packet', { mode: 'json' }).$type<AgentHandoffPacket>().notNull(),
    resultSummary: text('result_summary'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const missionSprints = sqliteTable('mission_sprints', {
    id: text('id').primaryKey(),
    missionId: text('mission_id')
        .notNull()
        .references(() => agentMissions.id, { onDelete: 'cascade' }),
    sprintNumber: integer('sprint_number').notNull(),
    title: text('title').notNull(),
    description: text('description').notNull(),
    agentId: text('agent_id'),
    status: text('status').$type<SprintStatus>().notNull().default('pending'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const sprintContracts = sqliteTable('sprint_contracts', {
    id: text('id').primaryKey(),
    sprintId: text('sprint_id')
        .notNull()
        .references(() => missionSprints.id, { onDelete: 'cascade' }),
    version: integer('version').notNull().default(1),
    criteria: text('criteria', { mode: 'json' }).$type<SprintCriterion[]>().notNull(),
    negotiationLog: text('negotiation_log', { mode: 'json' }).$type<NegotiationTurn[] | null>(),
    status: text('status').$type<ContractStatus>().notNull().default('draft'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const sprintEvaluations = sqliteTable('sprint_evaluations', {
    id: text('id').primaryKey(),
    sprintId: text('sprint_id')
        .notNull()
        .references(() => missionSprints.id, { onDelete: 'cascade' }),
    contractId: text('contract_id')
        .notNull()
        .references(() => sprintContracts.id, { onDelete: 'cascade' }),
    attemptNumber: integer('attempt_number').notNull().default(1),
    generatorRunId: text('generator_run_id'),
    evaluatorRunId: text('evaluator_run_id'),
    grades: text('grades', { mode: 'json' }).$type<SprintGrade[]>().notNull(),
    overallPassed: integer('overall_passed').notNull().default(0),
    feedbackSummary: text('feedback_summary'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type MissionSprint = InferSelectModel<typeof missionSprints>;
export type InsertMissionSprint = InferInsertModel<typeof missionSprints>;
export type SprintContract = InferSelectModel<typeof sprintContracts>;
export type InsertSprintContract = InferInsertModel<typeof sprintContracts>;
export type SprintEvaluation = InferSelectModel<typeof sprintEvaluations>;
export type InsertSprintEvaluation = InferInsertModel<typeof sprintEvaluations>;

// Pricing information for a model (costs are per million tokens in USD)
export interface StoredModelPricing {
    input?: number;
    output?: number;
    cacheRead?: number;
    cacheWrite?: number;
}

// Model capabilities stored per model
export interface StoredModelCapabilities {
    vision?: boolean;
    imageOutput?: boolean;
    functionCalling?: boolean;
    functionCallingViaXml?: boolean;
    jsonMode?: boolean;
    streaming?: boolean;
    reasoning?: boolean;
    /** Thinking levels the model offers (gateway hints); absent = the standard scale */
    reasoningLevels?: string[];
    /** ACP: the values of the agent's thinking-depth config option, as it advertised them */
    acpEffortLevels?: string[];
    /** ACP: the agent offers a Fast switch for the model (codex-acp "fast-mode"); the chat's Fast goes to it */
    acpFastMode?: boolean;
    /** ACP: it offers Ultrafast above Fast; false: a session had none, whatever Codex's catalog says */
    acpUltrafast?: boolean;
    /** Service tiers a gateway lists for the model (magpie's service_tiers); 'priority' offers Fast */
    serviceTiers?: string[];
    /** Model is an embedding model (for generating vector embeddings) */
    embedding?: boolean;
    contextWindow?: number;
    maxOutputTokens?: number;
    pricing?: StoredModelPricing;
}

export interface StoredProviderModel {
    id: string;
    name: string;
    /** Human-readable description/subtitle (e.g. ACP agents expose one per model). */
    description?: string;
    /** Auto-detected capabilities from models.dev or provider API (preserved from fetch) */
    capabilities?: StoredModelCapabilities;
    /** User-customized capability overrides (only stores fields explicitly set by user) */
    capabilityOverrides?: StoredModelCapabilities;
    isManual?: boolean; // true if manually added by user, won't be overwritten by fetch
    /** Per-model wire protocol for mixed-protocol providers such as OpenCode Go. */
    apiFormat?: 'openai-chat' | 'openai-responses' | 'anthropic' | 'google';
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    providerOptions?: Record<string, any>; // AI SDK provider-specific options (e.g., { thinking: { type: 'disabled' } })
    /** Per-model custom HTTP headers (JSON string) — merged over the provider-level customHeaders. */
    customHeaders?: string | null;
    /** Per-model extra JSON body fields (JSON string) — merged into every request body (model value wins). */
    extraBody?: string | null;
    /** Override the provider's image request mode for this model. */
    imageGenerationMode?: 'sync' | 'async' | null;
}

export const providers = sqliteTable('providers', {
    id: text('id').primaryKey(),
    name: text('name').notNull(),
    type: text('type', {
        enum: [
            'openai',
            'anthropic',
            'google',
            'aihubmix',
            'openrouter',
            'deepseek',
            'copilot',
            'azure',
            'moonshot',
            'custom',
            'acp',
            'claude-subscription',
            'zai-coding-plan',
            'kimi-coding-plan',
            'opencode-go',
            'cloudflare-ai-gateway',
            'ollama',
            'volcengine',
        ],
    }).notNull(),
    models: text('models', { mode: 'json' }).$type<string[]>().notNull(), // Enabled model IDs (references availableModels)
    availableModels: text('available_models', { mode: 'json' }).$type<StoredProviderModel[]>().notNull().default([]), // All available models with capabilities (single source of truth)
    apiKey: text('api_key').notNull(),
    baseURL: text('base_url'),
    apiVersion: text('api_version'), // API version for Azure OpenAI
    isResponseAPI: integer('is_response_api', { mode: 'boolean' }).default(false), // Use Azure OpenAI Responses API instead of Chat Completions API
    useMaxCompletionTokens: integer('use_max_completion_tokens', { mode: 'boolean' }).default(false), // Use max_completion_tokens instead of max_tokens for custom providers

    customHeaders: text('custom_headers'), // Custom HTTP headers in JSON format
    imageGenerationMode: text('image_generation_mode', { enum: ['sync', 'async'] }).default('sync'),
    apiFormat: text('api_format', { enum: ['openai-chat', 'openai-responses', 'anthropic'] }), // API format for custom providers
    // ACP (Agent Communication Protocol) provider fields
    acpCommand: text('acp_command'), // The command to run (e.g., 'claude-code-acp', 'gemini')
    acpArgs: text('acp_args', { mode: 'json' }).$type<string[]>(), // Command arguments (e.g., ['--experimental-acp'])
    acpEnv: text('acp_env', { mode: 'json' }).$type<Record<string, string>>(), // Environment variables for the agent process (acpUserEnv in acp-launch.ts)
    acpMcpServerIds: text('acp_mcp_server_ids', { mode: 'json' }).$type<string[]>(), // IDs of MCP servers to include in session
    acpAuthMethodId: text('acp_auth_method_id'), // Authentication method ID for ACP provider (e.g., 'chatgpt', 'codex-api-key', 'openai-api-key')
    acpApiProviderId: text('acp_api_provider_id'), // ID of a compatible API provider to use (e.g., Anthropic-compatible for Claude Code, OpenAI-compatible for Codex)
    // Model mapping for ACP providers using third-party APIs (e.g., Moonshot, OpenRouter)
    acpModelMapping: text('acp_model_mapping', { mode: 'json' }).$type<{
        defaultModel?: string; // ANTHROPIC_MODEL
        opusModel?: string; // ANTHROPIC_DEFAULT_OPUS_MODEL
        sonnetModel?: string; // ANTHROPIC_DEFAULT_SONNET_MODEL
        haikuModel?: string; // ANTHROPIC_DEFAULT_HAIKU_MODEL
        subagentModel?: string; // CLAUDE_CODE_SUBAGENT_MODEL
    }>(),
    // GitHub Copilot multi-account: links this provider to a specific GitHub account
    copilotAccountId: text('copilot_account_id'),
    // Custom provider icon: an @lobehub/icons brand id (e.g. 'Mistral'); falls back to default when unset
    icon: text('icon'),
    // Per-model API keys (provider-key-routes.ts): [{ id, name?, apiKey (sealed), models[], modelPatterns?[] }]
    keyRoutes: text('key_routes', { mode: 'json' }).$type<{ id: string; name?: string; apiKey: string; models: string[]; modelPatterns?: string[] }[]>(),
    enabled: integer('enabled', { mode: 'boolean' }).default(true).notNull(),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Prompt App Executions - history of prompt app runs
export const promptAppExecutions = sqliteTable('prompt_app_executions', {
    id: text('id').primaryKey(),
    promptAppId: text('prompt_app_id')
        .notNull()
        .references(() => promptApps.id, { onDelete: 'cascade' }),
    threadId: text('thread_id').references(() => chatThreads.id, { onDelete: 'set null' }),
    inputValues: text('input_values', { mode: 'json' }).$type<Record<string, unknown>>().notNull(),
    generatedPrompt: text('generated_prompt').notNull(),
    attachmentCount: integer('attachment_count').notNull().default(0),
    createdAt: text('created_at').notNull(),
});

// Preview servers for artifact workspaces
export type PreviewServerStatus = 'stopped' | 'installing' | 'starting' | 'running' | 'error';
export type PreviewProjectType = 'bun-vite' | 'bun-dev' | 'static' | 'unknown';

export const previewServers = sqliteTable('preview_servers', {
    id: text('id').primaryKey(),
    workspaceId: text('workspace_id')
        .notNull()
        .references(() => workspaces.id, { onDelete: 'cascade' }),
    port: integer('port').notNull(),
    projectType: text('project_type').$type<PreviewProjectType>().notNull(),
    command: text('command').notNull(), // The actual command being run
    pid: integer('pid'), // Process ID for management
    status: text('status').$type<PreviewServerStatus>().notNull().default('stopped'),
    lastError: text('last_error'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type PreviewServer = InferSelectModel<typeof previewServers>;
export type NewPreviewServer = InferInsertModel<typeof previewServers>;

// Relations
export const promptAppsRelations = relations(promptApps, ({ many }) => ({
    executions: many(promptAppExecutions),
    threads: many(chatThreads),
}));

export const chatThreadsRelations = relations(chatThreads, ({ many, one }) => ({
    messages: many(chatMessages),
    promptApp: one(promptApps, {
        fields: [chatThreads.promptAppId],
        references: [promptApps.id],
    }),
    workspace: one(workspaces, {
        fields: [chatThreads.workspaceId],
        references: [workspaces.id],
    }),
    artifactWorkspace: one(workspaces, {
        fields: [chatThreads.artifactWorkspaceId],
        references: [workspaces.id],
    }),
}));

export const workspacesRelations = relations(workspaces, ({ many, one }) => ({
    threads: many(chatThreads),
    previewServers: many(previewServers),
    // Worktree relations (self-referential)
    parentWorkspace: one(workspaces, {
        fields: [workspaces.parentWorkspaceId],
        references: [workspaces.id],
        relationName: 'worktreeParent',
    }),
    childWorktrees: many(workspaces, { relationName: 'worktreeParent' }),
}));

export const previewServersRelations = relations(previewServers, ({ one }) => ({
    workspace: one(workspaces, {
        fields: [previewServers.workspaceId],
        references: [workspaces.id],
    }),
}));

export const promptAppExecutionsRelations = relations(promptAppExecutions, ({ one }) => ({
    promptApp: one(promptApps, {
        fields: [promptAppExecutions.promptAppId],
        references: [promptApps.id],
    }),
    thread: one(chatThreads, {
        fields: [promptAppExecutions.threadId],
        references: [chatThreads.id],
    }),
}));

export const chatMessagesRelations = relations(chatMessages, ({ one }) => ({
    thread: one(chatThreads, {
        fields: [chatMessages.threadId],
        references: [chatThreads.id],
    }),
}));

// Types
export type ChatThread = InferSelectModel<typeof chatThreads>;
export type NewChatThread = InferInsertModel<typeof chatThreads>;
export type ChatMessage = InferSelectModel<typeof chatMessages>;
export type NewChatMessage = InferInsertModel<typeof chatMessages>;
export type AppSettings = InferSelectModel<typeof appSettings>;
export type NewAppSettings = InferInsertModel<typeof appSettings>;
export type AgentMission = InferSelectModel<typeof agentMissions>;
export type NewAgentMission = InferInsertModel<typeof agentMissions>;
export type AgentRun = InferSelectModel<typeof agentRuns>;
export type NewAgentRun = InferInsertModel<typeof agentRuns>;
export type AgentHandoff = InferSelectModel<typeof agentHandoffs>;
export type NewAgentHandoff = InferInsertModel<typeof agentHandoffs>;
export type Provider = InferSelectModel<typeof providers>;
export type NewProvider = InferInsertModel<typeof providers>;
export type PromptApp = InferSelectModel<typeof promptApps>;
export type NewPromptApp = InferInsertModel<typeof promptApps>;
export type PromptAppExecution = InferSelectModel<typeof promptAppExecutions>;
export type NewPromptAppExecution = InferInsertModel<typeof promptAppExecutions>;
export type Workspace = InferSelectModel<typeof workspaces>;
export type NewWorkspace = InferInsertModel<typeof workspaces>;
export type RemoteHost = InferSelectModel<typeof remoteHosts>;
export type NewRemoteHost = InferInsertModel<typeof remoteHosts>;
export type EmailAccount = InferSelectModel<typeof emailAccounts>;
export type NewEmailAccount = InferInsertModel<typeof emailAccounts>;
export type InboxItem = InferSelectModel<typeof inboxItems>;
export type NewInboxItem = InferInsertModel<typeof inboxItems>;
export type Prompt = InferSelectModel<typeof prompts>;
export type NewPrompt = InferInsertModel<typeof prompts>;

export interface ChatThreadWithMessages extends ChatThread {
    messages: ChatMessage[];
}

// Channel mappings for Telegram/Discord integration
export const channelMappings = sqliteTable('channel_mappings', {
    id: text('id').primaryKey(),
    platform: text('platform', { enum: ['telegram', 'discord', 'feishu', 'lark', 'weixin', 'raft'] }).notNull(),
    externalChatId: text('external_chat_id').notNull(),
    externalUserId: text('external_user_id').notNull(),
    threadId: text('thread_id')
        .notNull()
        .references(() => chatThreads.id, { onDelete: 'cascade' }),
    isActive: integer('is_active', { mode: 'boolean' }).default(true),
    // /continue: this chat follows a thread made in the Alma app, which stays a desktop thread.
    attached: integer('attached', { mode: 'boolean' }).notNull().default(false),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type ChannelMapping = InferSelectModel<typeof channelMappings>;
export type NewChannelMapping = InferInsertModel<typeof channelMappings>;

// Memory schema for semantic search with sqlite-vec
export const memories = sqliteTable('memories', {
    id: text('id').primaryKey(),
    content: text('content').notNull(), // The text content of the memory
    metadata: text('metadata', { mode: 'json' }).$type<MemoryMetadata>().notNull(),
    threadId: text('thread_id').references(() => chatThreads.id, { onDelete: 'set null' }), // Optional thread reference
    messageId: text('message_id'), // Optional message reference
    userId: text('user_id'), // Namespace for per-user memories (prevents cross-user contamination in group chats)
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

// Memory durability types
export type MemoryDurability = 'permanent' | 'temporary';

export interface MemoryMetadata {
    source?: 'chat' | 'manual' | 'auto'; // Where the memory came from
    tags?: string[]; // Optional tags for categorization
    importance?: number; // 0-1 scale for memory importance
    lastAccessedAt?: string; // When the memory was last retrieved
    accessCount?: number; // How many times the memory was retrieved
    durability?: MemoryDurability; // Whether the memory is long-term (permanent) or short-term (temporary)
    expiresAt?: string; // Optional expiration time for temporary memories
    [key: string]: unknown; // Allow additional metadata
}

export type Memory = InferSelectModel<typeof memories>;
export type NewMemory = InferInsertModel<typeof memories>;

export interface MemoryWithScore extends Memory {
    score: number; // Similarity score from vector search
}

// Archive table for soft-deleted memories produced by the sleep system.
// Lets users restore consolidations that ate too much.
export const memoryArchive = sqliteTable('memory_archive', {
    id: text('id').primaryKey(), // archive entry id (new)
    originalId: text('original_id').notNull(), // the memory id at delete time
    content: text('content').notNull(),
    metadata: text('metadata', { mode: 'json' }).$type<MemoryMetadata>().notNull(),
    threadId: text('thread_id'),
    messageId: text('message_id'),
    userId: text('user_id'),
    originalCreatedAt: text('original_created_at').notNull(),
    originalUpdatedAt: text('original_updated_at').notNull(),
    archivedAt: text('archived_at').notNull(),
    // Why it was removed: exact_dup | expired | orphan | similarity_merge | llm_merge | manual
    archivedReason: text('archived_reason').notNull(),
    // Sleep run id (for grouping / undo of an entire run), or 'manual'
    archivedBy: text('archived_by').notNull(),
    // If this memory got folded into another memory, point at the survivor.
    mergedInto: text('merged_into'),
});

export type MemoryArchiveEntry = InferSelectModel<typeof memoryArchive>;
export type NewMemoryArchiveEntry = InferInsertModel<typeof memoryArchive>;

// One row per sleep cycle. Powers the "last run" UI and rate limiting.
export const memorySleepRuns = sqliteTable('memory_sleep_runs', {
    id: text('id').primaryKey(), // run id, UUID-ish
    startedAt: text('started_at').notNull(),
    endedAt: text('ended_at'),
    status: text('status', { enum: ['running', 'completed', 'failed', 'cancelled'] }).notNull(),
    trigger: text('trigger', { enum: ['manual', 'idle', 'count', 'scheduled'] }).notNull(),
    // Per-layer counts so we can show "deduped X exact, Y near-dup, Z LLM-merged"
    examined: integer('examined').notNull().default(0),
    archivedExact: integer('archived_exact').notNull().default(0),
    archivedExpired: integer('archived_expired').notNull().default(0),
    archivedOrphan: integer('archived_orphan').notNull().default(0),
    archivedSimilarity: integer('archived_similarity').notNull().default(0),
    archivedLlm: integer('archived_llm').notNull().default(0),
    // LLM cost observability (Layer 3). Summed across all batches in a cycle.
    inputTokens: integer('input_tokens').notNull().default(0),
    outputTokens: integer('output_tokens').notNull().default(0),
    // Free-form error string if status='failed'
    error: text('error'),
});

export type MemorySleepRun = InferSelectModel<typeof memorySleepRuns>;
export type NewMemorySleepRun = InferInsertModel<typeof memorySleepRuns>;

// Reasons recorded in memory_archive.archived_reason
export type MemoryArchiveReason = 'exact_dup' | 'expired' | 'orphan' | 'similarity_merge' | 'llm_merge' | 'manual';

// Model capabilities cache table - stores capabilities fetched from models.dev API
export const modelCapabilitiesCache = sqliteTable('model_capabilities_cache', {
    id: text('id').primaryKey(), // model ID or provider:modelId
    capabilities: text('capabilities', { mode: 'json' }).$type<StoredModelCapabilities>().notNull(),
    fetchedAt: text('fetched_at').notNull(), // ISO timestamp of when it was fetched
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type ModelCapabilitiesCache = InferSelectModel<typeof modelCapabilitiesCache>;
export type NewModelCapabilitiesCache = InferInsertModel<typeof modelCapabilitiesCache>;

// Provider models cache table - stores models fetched from provider APIs
export const providerModelsCache = sqliteTable('provider_models_cache', {
    id: text('id').primaryKey(), // Cache key: providerId:apiKeyHash:baseURL
    providerId: text('provider_id').notNull(),
    models: text('models', { mode: 'json' }).$type<StoredProviderModel[]>().notNull(),
    fetchedAt: text('fetched_at').notNull(), // ISO timestamp of when it was fetched
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type ProviderModelsCache = InferSelectModel<typeof providerModelsCache>;
export type NewProviderModelsCache = InferInsertModel<typeof providerModelsCache>;

// Thread diff stats cache table - stores diff stats for threads to avoid recomputing on each app restart
export const threadDiffStatsCache = sqliteTable('thread_diff_stats_cache', {
    id: text('id').primaryKey(), // thread ID
    threadUpdatedAt: text('thread_updated_at').notNull(), // thread.updatedAt for cache invalidation
    additions: integer('additions').notNull().default(0),
    deletions: integer('deletions').notNull().default(0),
    filesChanged: integer('files_changed').notNull().default(0),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type ThreadDiffStatsCache = InferSelectModel<typeof threadDiffStatsCache>;
export type NewThreadDiffStatsCache = InferInsertModel<typeof threadDiffStatsCache>;

// Localized model-generated title for a group of consecutive tool calls.
export interface ToolGroupSummaryText {
    en: string;
    zh: string;
    ja: string;
    ru?: string;
    ko?: string;
}

// Persisted, model-generated summaries for tool-call groups. Keyed by a stable
// hash of the group's ordered tool-call ids so a summary is generated once and
// reused across reloads. See src/lib/toolGroupSummary.
// Encrypted secret store for third-party tokens the agent uses (values are
// safeStorage-encrypted; never returned by any API — env-injected into agent
// shells by the main process instead. See electron/services/secretsService.ts).
export const secrets = sqliteTable('secrets', {
    name: text('name').primaryKey(), // env-var style, e.g. GH_TOKEN
    encryptedValue: text('encrypted_value').notNull(), // 'enc:'+base64(safeStorage) or 'plain:'+base64 fallback
    note: text('note'),
    env: integer('env').notNull().default(1), // 1 = inject into agent shells
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type SecretRow = InferSelectModel<typeof secrets>;
export type NewSecretRow = InferInsertModel<typeof secrets>;

export const toolGroupSummaries = sqliteTable('tool_group_summaries', {
    segmentKey: text('segment_key').primaryKey(), // hash of ordered tool-call ids (client-computed)
    threadId: text('thread_id').notNull(),
    messageId: text('message_id').notNull(),
    toolSignature: text('tool_signature'), // debug aid, e.g. "Read,LS,Bash"
    summaries: text('summaries', { mode: 'json' }).$type<ToolGroupSummaryText>().notNull(),
    model: text('model'), // providerId:modelId used to generate
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type ToolGroupSummaryRow = InferSelectModel<typeof toolGroupSummaries>;
export type NewToolGroupSummaryRow = InferInsertModel<typeof toolGroupSummaries>;

// MCP Server configuration schema - supports both stdio and remote transports
/**
 * How long a server may take to start, in seconds: the connect handshake, then
 * each of tools/list, resources/list and resources/templates/list (all pages).
 * Unset: connect gets 60s (stdio) or 30s (remote), each list 120s. Codex's
 * spelling `startup_timeout_sec` is read too. The Go server reads the same.
 */
export interface MCPStartupTimeoutConfig {
    startupTimeoutSec?: number;
    startup_timeout_sec?: number;
}

export interface MCPStdioConfigData extends MCPStartupTimeoutConfig {
    command: string;
    args?: string[];
    env?: Record<string, string>;
    /** The child's working directory (Agent Plugins' cwd); unset: Alma's. */
    cwd?: string;
}

export type MCPRemoteTransport = 'sse' | 'streamable-http';

export interface MCPRemoteConfigData extends MCPStartupTimeoutConfig {
    url: string;
    headers?: Record<string, string>;
    transport?: MCPRemoteTransport; // 'streamable-http' (default, with SSE fallback) or 'sse' (SSE only)
}

export type MCPServerConfigData = MCPStdioConfigData | MCPRemoteConfigData;

// Type guards for MCP server config
export function isMCPStdioConfig(config: MCPServerConfigData): config is MCPStdioConfigData {
    return 'command' in config;
}

export function isMCPRemoteConfig(config: MCPServerConfigData): config is MCPRemoteConfigData {
    return 'url' in config;
}

export type MCPServerStatus = 'disconnected' | 'connecting' | 'connected' | 'error';

export const mcpServers = sqliteTable('mcp_servers', {
    id: text('id').primaryKey(),
    registryId: text('registry_id'), // Reference to registry server ID if installed from registry
    name: text('name').notNull(),
    description: text('description'),
    config: text('config', { mode: 'json' }).$type<MCPServerConfigData>().notNull(),
    enabled: integer('enabled', { mode: 'boolean' }).default(true).notNull(),
    status: text('status').$type<MCPServerStatus>().default('disconnected').notNull(),
    lastError: text('last_error'),
    installedAt: text('installed_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type MCPServer = InferSelectModel<typeof mcpServers>;
export type NewMCPServer = InferInsertModel<typeof mcpServers>;

// MCP OAuth token storage - one token set per server
export const mcpOAuthTokens = sqliteTable('mcp_oauth_tokens', {
    id: text('id').primaryKey(),
    serverId: text('server_id')
        .notNull()
        .references(() => mcpServers.id, { onDelete: 'cascade' }),
    // OAuth metadata discovered from the server
    authorizationServerUrl: text('authorization_server_url'),
    resourceUrl: text('resource_url'),
    // Client registration (may be dynamic)
    clientId: text('client_id'),
    clientSecret: text('client_secret'), // Encrypted via safeStorage
    clientIdIssuedAt: integer('client_id_issued_at'),
    clientSecretExpiresAt: integer('client_secret_expires_at'),
    // Tokens (encrypted via safeStorage)
    accessToken: text('access_token'),
    refreshToken: text('refresh_token'),
    tokenType: text('token_type'),
    expiresAt: integer('expires_at'), // Unix timestamp in seconds
    scope: text('scope'),
    // PKCE state (for pending authorizations)
    codeVerifier: text('code_verifier'),
    // Status tracking
    lastRefreshAt: text('last_refresh_at'),
    lastErrorAt: text('last_error_at'),
    lastError: text('last_error'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type MCPOAuthToken = InferSelectModel<typeof mcpOAuthTokens>;
export type NewMCPOAuthToken = InferInsertModel<typeof mcpOAuthTokens>;

// MCP OAuth relations
export const mcpOAuthTokensRelations = relations(mcpOAuthTokens, ({ one }) => ({
    server: one(mcpServers, {
        fields: [mcpOAuthTokens.serverId],
        references: [mcpServers.id],
    }),
}));

export const mcpServersRelations = relations(mcpServers, ({ one }) => ({
    oauthToken: one(mcpOAuthTokens, {
        fields: [mcpServers.id],
        references: [mcpOAuthTokens.serverId],
    }),
}));

// Skills - stores user preferences for Claude Skills
export const skills = sqliteTable('skills', {
    id: text('id').primaryKey(), // Hash of skill path
    path: text('path').notNull(), // Skill directory path
    enabled: integer('enabled', { mode: 'boolean' }).default(true).notNull(),
    sortOrder: integer('sort_order').default(0).notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type SkillDBRecord = InferSelectModel<typeof skills>;
export type NewSkillDBRecord = InferInsertModel<typeof skills>;

// Custom Themes - user-created base46 color themes
export interface CustomThemeBase30 {
    white: string;
    darker_black: string;
    black: string;
    black2: string;
    one_bg: string;
    one_bg2: string;
    one_bg3: string;
    grey: string;
    grey_fg: string;
    grey_fg2: string;
    light_grey: string;
    red: string;
    baby_pink: string;
    pink: string;
    line: string;
    green: string;
    vibrant_green: string;
    nord_blue: string;
    blue: string;
    yellow: string;
    sun: string;
    purple: string;
    dark_purple: string;
    teal: string;
    orange: string;
    cyan: string;
    statusline_bg: string;
    lightbg: string;
    pmenu_bg: string;
    folder_bg: string;
}

export interface CustomThemeBase16 {
    base00?: string;
    base01?: string;
    base02?: string;
    base03?: string;
    base04?: string;
    base05?: string;
    base06?: string;
    base07?: string;
    base08?: string;
    base09?: string;
    base0A?: string;
    base0B?: string;
    base0C?: string;
    base0D?: string;
    base0E?: string;
    base0F?: string;
}

export const customThemes = sqliteTable('custom_themes', {
    id: text('id').primaryKey(),
    name: text('name').notNull().unique(), // Internal name (used for selection)
    displayName: text('display_name').notNull(), // Display name in UI
    type: text('type', { enum: ['dark', 'light'] }).notNull(),
    base30: text('base_30', { mode: 'json' }).$type<CustomThemeBase30>().notNull(),
    base16: text('base_16', { mode: 'json' }).$type<CustomThemeBase16>().notNull(),
    basedOn: text('based_on'), // Name of built-in theme this was cloned from
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type CustomTheme = InferSelectModel<typeof customThemes>;
export type NewCustomTheme = InferInsertModel<typeof customThemes>;

// Usage Records - optimized table for fast usage statistics queries
export const usageRecords = sqliteTable('usage_records', {
    id: text('id').primaryKey(),
    messageId: text('message_id')
        .notNull()
        .references(() => chatMessages.id, { onDelete: 'cascade' }),
    threadId: text('thread_id')
        .notNull()
        .references(() => chatThreads.id, { onDelete: 'cascade' }),
    model: text('model'), // Denormalized from thread for fast queries
    providerId: text('provider_id'), // Extracted from model (providerId:modelId)
    date: text('date').notNull(), // Pre-computed date in YYYY-MM-DD format
    inputTokens: integer('input_tokens').default(0),
    outputTokens: integer('output_tokens').default(0),
    cachedInputTokens: integer('cached_input_tokens').default(0), // Cache read tokens
    cacheWriteInputTokens: integer('cache_write_input_tokens').default(0), // Cache write tokens
    reasoningTokens: integer('reasoning_tokens').default(0),
    totalTokens: integer('total_tokens').default(0),
    timestamp: text('timestamp').notNull(),
    createdAt: text('created_at').notNull(),
});

export type UsageRecord = InferSelectModel<typeof usageRecords>;
export type NewUsageRecord = InferInsertModel<typeof usageRecords>;

// Auxiliary usage records - token usage that has no chat message of its own:
// tool-model calls (titles, summaries, tool search…), subagent runs, vision.
// Deliberately FK-free so a deleted thread never wipes what was spent on it.
export const auxUsageRecords = sqliteTable('aux_usage_records', {
    id: text('id').primaryKey(),
    purpose: text('purpose').notNull(), // 'tool' | 'subagent' | 'vision' | 'channel'
    model: text('model'), // providerId:modelId
    providerId: text('provider_id'),
    threadId: text('thread_id'), // parent thread when known, no FK
    date: text('date').notNull(), // YYYY-MM-DD
    inputTokens: integer('input_tokens').default(0),
    outputTokens: integer('output_tokens').default(0),
    cachedInputTokens: integer('cached_input_tokens').default(0),
    cacheWriteInputTokens: integer('cache_write_input_tokens').default(0),
    reasoningTokens: integer('reasoning_tokens').default(0),
    totalTokens: integer('total_tokens').default(0),
    timestamp: text('timestamp').notNull(),
    createdAt: text('created_at').notNull(),
});

export type AuxUsageRecord = InferSelectModel<typeof auxUsageRecords>;
export type NewAuxUsageRecord = InferInsertModel<typeof auxUsageRecords>;

// Usage Migration Status - tracks background migration progress
export type UsageMigrationStatusType = 'pending' | 'running' | 'completed' | 'failed';

export const usageMigrationStatus = sqliteTable('usage_migration_status', {
    id: integer('id').primaryKey(), // Single row, always id = 1
    status: text('status').$type<UsageMigrationStatusType>().notNull().default('pending'),
    totalCount: integer('total_count').default(0),
    migratedCount: integer('migrated_count').default(0),
    lastMigratedId: text('last_migrated_id'),
    startedAt: text('started_at'),
    completedAt: text('completed_at'),
    errorMessage: text('error_message'),
});

export type UsageMigrationStatus = InferSelectModel<typeof usageMigrationStatus>;
export type NewUsageMigrationStatus = InferInsertModel<typeof usageMigrationStatus>;

// ============================================================================
// Plugin System Schema
// ============================================================================

export type PluginType = 'tool' | 'ui' | 'theme' | 'provider' | 'transform' | 'integration' | 'composite';
export type PluginSource = 'local' | 'global' | 'npm' | 'url' | 'marketplace';
export type PluginStatus = 'installed' | 'enabled' | 'disabled' | 'error' | 'updating';
export type PluginPermissionStatus = 'granted' | 'denied' | 'pending';

// Plugins table
export const plugins = sqliteTable('plugins', {
    id: text('id').primaryKey(),
    name: text('name').notNull(),
    version: text('version').notNull(),
    description: text('description').notNull(),
    author: text('author').notNull(),
    icon: text('icon'),
    source: text('source', { enum: ['local', 'global', 'npm', 'url', 'marketplace'] }).notNull(),
    sourcePath: text('source_path').notNull(),
    installUrl: text('install_url'), // Original install URL for update checks (GitHub URL or marketplace URL)
    manifest: text('manifest').notNull(), // JSON stringified manifest
    enabled: integer('enabled', { mode: 'boolean' }).notNull().default(true),
    settings: text('settings').notNull().default('{}'), // JSON stringified plugin-specific settings
    installedAt: text('installed_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type Plugin = InferSelectModel<typeof plugins>;
export type NewPlugin = InferInsertModel<typeof plugins>;

// Plugin permissions table
export const pluginPermissions = sqliteTable('plugin_permissions', {
    id: text('id').primaryKey(),
    pluginId: text('plugin_id')
        .notNull()
        .references(() => plugins.id, { onDelete: 'cascade' }),
    permission: text('permission').notNull(),
    status: text('status', { enum: ['granted', 'denied', 'pending'] })
        .notNull()
        .default('pending'),
    grantedAt: text('granted_at'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type PluginPermission = InferSelectModel<typeof pluginPermissions>;
export type NewPluginPermission = InferInsertModel<typeof pluginPermissions>;

// Plugin state table (for persistence across sessions)
export const pluginState = sqliteTable('plugin_state', {
    id: text('id').primaryKey(),
    pluginId: text('plugin_id')
        .notNull()
        .references(() => plugins.id, { onDelete: 'cascade' }),
    key: text('key').notNull(),
    value: text('value'), // JSON stringified value
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type PluginState = InferSelectModel<typeof pluginState>;
export type NewPluginState = InferInsertModel<typeof pluginState>;

// Plugin relations
export const pluginsRelations = relations(plugins, ({ many }) => ({
    permissions: many(pluginPermissions),
    state: many(pluginState),
}));

export const pluginPermissionsRelations = relations(pluginPermissions, ({ one }) => ({
    plugin: one(plugins, {
        fields: [pluginPermissions.pluginId],
        references: [plugins.id],
    }),
}));

export const pluginStateRelations = relations(pluginState, ({ one }) => ({
    plugin: one(plugins, {
        fields: [pluginState.pluginId],
        references: [plugins.id],
    }),
}));

// ============================================================================
// Thread Labels Schema (for GTD sidebar mode)
// ============================================================================

// Preset colors for labels
export const LABEL_COLORS = [
    '#ef4444', // red
    '#f97316', // orange
    '#eab308', // yellow
    '#22c55e', // green
    '#14b8a6', // teal
    '#3b82f6', // blue
    '#8b5cf6', // purple
    '#ec4899', // pink
    '#6b7280', // gray
] as const;

export type LabelColor = (typeof LABEL_COLORS)[number];

export const threadLabels = sqliteTable('thread_labels', {
    id: text('id').primaryKey(),
    name: text('name').notNull(),
    color: text('color').notNull(), // Hex color code
    sortOrder: integer('sort_order').notNull().default(0),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type ThreadLabel = InferSelectModel<typeof threadLabels>;
export type NewThreadLabel = InferInsertModel<typeof threadLabels>;

// ============================================================================
// Agent Operation Tracing Schema (first-class execution traces)
// ============================================================================
// One Execution Snapshot per generation turn (agent_op_traces), plus one row
// per step (agent_op_trace_steps). The trace is a non-droppable side-effect of
// streaming: the op row is born in the 'running'/'unrecorded' state the moment a
// generation starts, and each step's real provider finish reason is written from
// onStepFinish — independent of the fragile post-generation result.steps await.
// This guarantees a turn can never end with a silently empty record.

// How the turn-end reason was obtained — so a real provider 'end_turn' is never
// confused with a fallback we had to synthesize.
//   'pending'     — op created, no step finished yet
//   'step'        — captured from a step's rawFinishReason (authoritative)
//   'finish'      — captured from onFinish
//   'abort'       — generation aborted by user/system
//   'error'       — generation errored before any reason was recorded
//   'unrecorded'  — finalized but no reason was ever observed (data genuinely lost)
export type TurnEndReasonSource = 'pending' | 'step' | 'finish' | 'abort' | 'error' | 'unrecorded';

// Lifecycle status of the whole operation.
export type AgentOpTraceStatus = 'running' | 'completed' | 'aborted' | 'error';

export const agentOpTraces = sqliteTable('agent_op_traces', {
    id: text('id').primaryKey(), // op id, deterministic: `op_${messageId}`
    messageId: text('message_id').notNull(), // assistant message storage id (threadId--uiId)
    threadId: text('thread_id').notNull(),
    surface: text('surface').notNull().default('chat'), // 'chat' | 'subagent' | other entry points
    model: text('model'), // providerId:modelId (best-effort)
    providerId: text('provider_id'),
    status: text('status').$type<AgentOpTraceStatus>().notNull().default('running'),
    // 1:1 raw provider finish reason (e.g. 'end_turn', 'stop', 'MAX_TOKENS') or the
    // literal 'unrecorded' sentinel. Never fabricated.
    turnEndReason: text('turn_end_reason').notNull().default('unrecorded'),
    turnEndReasonNormalized: text('turn_end_reason_normalized'), // AI SDK FinishReason
    turnEndReasonSource: text('turn_end_reason_source').$type<TurnEndReasonSource>().notNull().default('pending'),
    stepCount: integer('step_count').notNull().default(0),
    inputTokens: integer('input_tokens').notNull().default(0),
    outputTokens: integer('output_tokens').notNull().default(0),
    cachedInputTokens: integer('cached_input_tokens').notNull().default(0),
    cacheWriteInputTokens: integer('cache_write_input_tokens').notNull().default(0),
    reasoningTokens: integer('reasoning_tokens').notNull().default(0),
    totalTokens: integer('total_tokens').notNull().default(0),
    contextTokens: integer('context_tokens').notNull().default(0), // last step input tokens = context size
    durationMs: integer('duration_ms').notNull().default(0),
    errorName: text('error_name'),
    errorMessage: text('error_message'),
    providerResponseId: text('provider_response_id'),
    metadata: text('metadata', { mode: 'json' }).$type<Record<string, unknown>>(),
    startedAt: text('started_at').notNull(),
    endedAt: text('ended_at'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type AgentOpTrace = InferSelectModel<typeof agentOpTraces>;
export type NewAgentOpTrace = InferInsertModel<typeof agentOpTraces>;

export const agentOpTraceSteps = sqliteTable('agent_op_trace_steps', {
    id: text('id').primaryKey(), // `${opId}__${seq}`
    opId: text('op_id').notNull(),
    messageId: text('message_id').notNull(),
    threadId: text('thread_id').notNull(),
    seq: integer('seq').notNull(), // monotonic per op (survives retries / restarts)
    stepNumber: integer('step_number').notNull(), // SDK stepNumber (resets across restarts)
    stepType: text('step_type').notNull(), // 'call_llm' | 'call_tool' (llm step that produced tool calls)
    rawFinishReason: text('raw_finish_reason'),
    finishReason: text('finish_reason'),
    inputTokens: integer('input_tokens').notNull().default(0),
    outputTokens: integer('output_tokens').notNull().default(0),
    cachedInputTokens: integer('cached_input_tokens').notNull().default(0),
    cacheWriteInputTokens: integer('cache_write_input_tokens').notNull().default(0),
    reasoningTokens: integer('reasoning_tokens').notNull().default(0),
    totalTokens: integer('total_tokens').notNull().default(0),
    toolCallCount: integer('tool_call_count').notNull().default(0),
    toolNames: text('tool_names', { mode: 'json' }).$type<string[]>(), // tool names called this step
    textPreview: text('text_preview'), // first ~200 chars of step text (like the article's Output line)
    warnings: text('warnings', { mode: 'json' }).$type<string[]>(),
    providerResponseId: text('provider_response_id'),
    durationMs: integer('duration_ms').notNull().default(0), // boundary-to-boundary wall clock
    metadata: text('metadata', { mode: 'json' }).$type<Record<string, unknown>>(),
    createdAt: text('created_at').notNull(),
});

export type AgentOpTraceStep = InferSelectModel<typeof agentOpTraceSteps>;
export type NewAgentOpTraceStep = InferInsertModel<typeof agentOpTraceSteps>;

// ============================================================================
// Multi-Bot Personal Agents, Collaborative Rooms, Goals & Group Memberships
// ============================================================================

export type BotRoomMode = 'manual' | 'lead' | 'roundtable';
export type BotRoomMemberRole = 'lead' | 'member' | 'reviewer';
export type BotGoalStatus = 'planning' | 'awaiting_plan_ok' | 'executing' | 'review' | 'done' | 'cancelled';
export type BotGoalTaskStatus = 'todo' | 'running' | 'waiting_approval' | 'review' | 'done' | 'failed' | 'blocked';
export type BotGroupTargetKind = 'team_channel' | 'external_group';
export type BotGroupPlatform = 'team' | 'telegram' | 'discord' | 'feishu' | 'lark' | 'weixin';
export type BotGroupMode = 'on_mention' | 'active' | 'silent';

export interface BotRoutingConfig {
    email?: boolean;
    telegram?: boolean;
    notifications?: boolean;
    keywords?: string[];
}

export interface BotChannelConfig {
    telegram?: {
        enabled?: boolean;
        botToken?: string;
        allowedUserIds?: string[];
        chats?: BotChannelChat[];
    };
    discord?: {
        enabled?: boolean;
        botToken?: string;
        allowedGuildIds?: string[];
        allowedChannelIds?: string[];
        chats?: BotChannelChat[];
    };
    feishu?: { chats?: BotChannelChat[] };
    lark?: { chats?: BotChannelChat[] };
    weixin?: { chats?: BotChannelChat[] };
}

/**
 * A chat bound to the bot (per platform, under `chats`): its messages go to
 * the bot's DM thread, one conversation across the app and every channel.
 * Telegram and Discord carry the same list next to their bot tokens.
 */
export interface BotChannelChat {
    chatId: string;
    name?: string;
}

export interface BotGoalDecision {
    id: string;
    text: string;
    byBotId: string;
    at: string;
}

export interface BotGoalTaskArtifact {
    label: string;
    uri: string;
}

export const bots = sqliteTable('bots', {
    id: text('id').primaryKey(),
    slug: text('slug').notNull().unique(),
    name: text('name').notNull(),
    avatar: text('avatar'),
    color: text('color').notNull().default('#6366f1'),
    description: text('description').notNull().default(''),
    isDefault: integer('is_default', { mode: 'boolean' }).notNull().default(false),
    soulPath: text('soul_path').notNull(),
    dmThreadId: text('dm_thread_id'),
    model: text('model'),
    reasoningEffort: text('reasoning_effort').$type<ReasoningEffort>(),
    workspaceId: text('workspace_id').references(() => workspaces.id, { onDelete: 'set null' }),
    skillIds: text('skill_ids', { mode: 'json' }).$type<string[] | '__auto_skill__'>(),
    permissions: text('permissions', { mode: 'json' }).$type<Record<string, string>>(),
    dailyBudgetUsd: text('daily_budget_usd'),
    proactive: integer('proactive', { mode: 'boolean' }).notNull().default(false),
    routing: text('routing', { mode: 'json' }).$type<BotRoutingConfig>(),
    channelConfig: text('channel_config', { mode: 'json' }).$type<BotChannelConfig>(),
    enabled: integer('enabled', { mode: 'boolean' }).notNull().default(true),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
    /** Place in the user's own order of bots; null = never arranged. */
    sortOrder: integer('sort_order'),
});

export type BotRow = InferSelectModel<typeof bots>;
export type NewBotRow = InferInsertModel<typeof bots>;

export const botRooms = sqliteTable('bot_rooms', {
    threadId: text('thread_id')
        .primaryKey()
        .references(() => chatThreads.id, { onDelete: 'cascade' }),
    title: text('title').notNull(),
    description: text('description').notNull().default(''),
    mode: text('mode').$type<BotRoomMode>().notNull().default('lead'),
    leadBotId: text('lead_bot_id').references(() => bots.id, { onDelete: 'set null' }),
    maxConsecutiveTurns: integer('max_consecutive_turns').notNull().default(8),
    budgetUsd: text('budget_usd'),
    spentUsd: text('spent_usd').notNull().default('0'),
    paused: integer('paused', { mode: 'boolean' }).notNull().default(false),
    pauseReason: text('pause_reason'),
    activeGoalId: text('active_goal_id'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export type BotRoomRow = InferSelectModel<typeof botRooms>;

export const botRoomMembers = sqliteTable('bot_room_members', {
    roomThreadId: text('room_thread_id')
        .notNull()
        .references(() => botRooms.threadId, { onDelete: 'cascade' }),
    botId: text('bot_id')
        .notNull()
        .references(() => bots.id, { onDelete: 'cascade' }),
    role: text('role').$type<BotRoomMemberRole>().notNull().default('member'),
    joinedAt: text('joined_at').notNull(),
});

export const botGoals = sqliteTable('bot_goals', {
    id: text('id').primaryKey(),
    roomThreadId: text('room_thread_id')
        .notNull()
        .references(() => botRooms.threadId, { onDelete: 'cascade' }),
    title: text('title').notNull(),
    objective: text('objective').notNull(),
    acceptanceCriteria: text('acceptance_criteria', { mode: 'json' }).$type<string[]>().notNull(),
    decisions: text('decisions', { mode: 'json' }).$type<BotGoalDecision[]>().notNull(),
    status: text('status').$type<BotGoalStatus>().notNull().default('planning'),
    leadBotId: text('lead_bot_id'),
    approvalId: text('approval_id'),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const botGoalTasks = sqliteTable('bot_goal_tasks', {
    id: text('id').primaryKey(),
    goalId: text('goal_id')
        .notNull()
        .references(() => botGoals.id, { onDelete: 'cascade' }),
    title: text('title').notNull(),
    description: text('description').notNull(),
    ownerBotId: text('owner_bot_id').notNull(),
    dependsOn: text('depends_on', { mode: 'json' }).$type<string[]>().notNull(),
    status: text('status').$type<BotGoalTaskStatus>().notNull().default('todo'),
    runId: text('run_id'),
    runThreadId: text('run_thread_id'),
    herdrPaneId: text('herdr_pane_id'),
    resultSummary: text('result_summary'),
    artifacts: text('artifacts', { mode: 'json' }).$type<BotGoalTaskArtifact[]>().notNull(),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});

export const botGroupMemberships = sqliteTable('bot_group_memberships', {
    id: text('id').primaryKey(),
    botId: text('bot_id')
        .notNull()
        .references(() => bots.id, { onDelete: 'cascade' }),
    targetKind: text('target_kind').$type<BotGroupTargetKind>().notNull(),
    platform: text('platform').$type<BotGroupPlatform>().notNull(),
    targetId: text('target_id').notNull(),
    targetName: text('target_name'),
    mode: text('mode').$type<BotGroupMode>().notNull().default('on_mention'),
    enabled: integer('enabled', { mode: 'boolean' }).notNull().default(true),
    createdAt: text('created_at').notNull(),
    updatedAt: text('updated_at').notNull(),
});
