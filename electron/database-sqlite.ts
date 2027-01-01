/* eslint-disable @typescript-eslint/no-explicit-any */
/* eslint-disable no-empty */
import { windowActivePath, type ThreadWindowRequest } from './threadWindow';
import { threadTurns, type ThreadTurn } from './threadTurns';
import { dedupeDuplicateRepliesInDb, findRecentDuplicateNoticeInDb, type DedupeRepliesResult } from './dedupeReplies';
import { normalizeEnabledModelIds } from './enabledModelIds';
import { normalizeProviderCustomHeaders } from './providerCustomHeaders';
import Database from 'better-sqlite3';
import path from 'path';
import fs from 'fs';
import os from 'os';
import { app } from './headless/electron-shim';
import { createRequire } from 'module';
import { drizzle } from 'drizzle-orm/better-sqlite3';
import { eq, desc, asc, isNull, isNotNull, inArray, and, or, sql, getTableColumns } from 'drizzle-orm';
import imageSize from 'image-size';
import { extractInlineReferences, formatMessageUri, formatReferenceUri } from '../shared/lib/references/core';
import { AIHUBMIX_OPENAI_BASE_URL, isLegacyAihubmixBaseURL } from '../shared/lib/aihubmix';
import { conversationChronology, isUserParticipation } from '../shared/lib/conversationTime';
import { isRecoveryInjected } from '../shared/lib/recoveryMessage';
import { TEMPORAL_INDEX_MIGRATION } from './references/temporalIndex';
import { indexMessageTimeClues, TIME_CLUES_MIGRATION } from './references/timeClues';
import { TEAM_TIME_CLUES_MIGRATION } from './references/teamTimeClues';
import type { MobilePushDevice } from './mobile-push';
import { readPushPrefs, writePushPrefs } from './mobile-push-prefs';
import { OPTIMISTIC_ROW_SQL } from './send-dedupe';
import { BOT_LANE_IDS_SQL, notBotLaneSql } from './bot-lane';

/** Raw row shapes for the reference tables (managed with prepared statements, not Drizzle). */
export interface ReferenceLinkRow {
    id: number;
    from_uri: string;
    to_uri: string;
    to_kind: string;
    label: string | null;
    thread_id: string | null;
    message_id: string | null;
    slot_id: string | null;
    role: string | null;
    source: string;
    created_at: string;
}

export interface ReferenceSnippetRow {
    id: string;
    thread_id: string;
    message_id: string | null;
    slot_id: string | null;
    text: string;
    text_hash: string;
    title: string | null;
    created_at: string;
}

/**
 * A temporary reference (「加入参考」): material gathered for the discussion at
 * hand, alive for 30 minutes. `payload` is JSON (see ScratchReferencePayload);
 * expiry empties it and sets expired_at, so an old @ in the history resolves
 * to "expired" rather than vanishing. `expires_at` NULL = kept for good.
 * `cited_at` set = a sent message @-mentions it: it left the tray at expiry
 * but its payload (and stored copy) stay, as part of the conversation record.
 */
export interface ScratchReferenceRow {
    id: string;
    kind: string;
    label: string;
    payload: string;
    thread_id: string | null;
    workspace_id: string | null;
    created_at: string;
    expires_at: string | null;
    expired_at: string | null;
    reminded_at: string | null;
    promoted_uri: string | null;
    cited_at: string | null;
}

export interface CrystalTermRow {
    id: string;
    term: string;
    status: string; // latent | contour | nucleus
    count: number;
    turn_ids: string; // JSON string[]
    thread_ids: string; // JSON string[]
    days: string; // JSON string[]
    occurrences: string; // JSON {threadId, anchorId, day}[]
    crystal_id: string | null;
    created_at: string;
    updated_at: string;
}

export interface ProjectSuggestionRow {
    id: string;
    kind: string; // 'link' (to an existing project) | 'create' (a new one)
    workspace_id: string | null;
    thread_ids: string; // JSON string[]
    draft: string; // JSON ProjectDraft
    reason: string;
    status: string; // open | dismissed | accepted
    signature: string;
    created_at: string;
    updated_at: string;
}

export interface ThreadBriefRow {
    thread_id: string;
    brief: string; // JSON ThreadBrief
    content_hash: string;
    material_len: number;
    user_turns: number;
    model: string | null;
    created_at: string;
    updated_at: string;
}

export interface CrystalRow {
    id: string;
    origin: string; // nucleus | seed
    stage: string; // candidate | formal
    name: string;
    type: string | null;
    dormant: number;
    slot: number | null;
    term_id: string | null;
    checklist: string; // JSON {field: {value, sources[], conflict?}}
    notified: number;
    created_at: string;
    updated_at: string;
    formal_at: string | null;
}

export interface CrystalBundleRow {
    id: string;
    name: string | null;
    thread_id: string;
    anchor_ids: string; // JSON string[]
    created_at: string;
}

export interface CrystalMaterialRow {
    id: number;
    crystal_id: string;
    kind: string; // turn | bundle | note
    ref: string; // JSON payload
    source: string; // auto | user
    created_at: string;
}
import {
    chatThreads,
    chatMessages,
    appSettings,
    agentMissions,
    agentRuns,
    agentHandoffs,
    missionSprints,
    sprintContracts,
    sprintEvaluations,
    providers,
    modelCapabilitiesCache,
    providerModelsCache,
    promptApps,
    promptAppExecutions,
    mcpServers,
    workspaces,
    remoteHosts,
    emailAccounts,
    inboxItems,
    prompts,
    type ChatThread,
    type NewChatThread,
    type ChatMessage,
    type NewChatMessage,
    type ChatThreadWithMessages,
    type AppSettings,
    type NewAppSettings,
    type AgentMission,
    type NewAgentMission,
    type AgentRun,
    type NewAgentRun,
    type AgentHandoff,
    type NewAgentHandoff,
    type Provider,
    type NewProvider,
    type DatabaseProviderType,
    type ModelCapabilitiesCache,
    type NewModelCapabilitiesCache,
    type ProviderModelsCache,
    type NewProviderModelsCache,
    type StoredModelCapabilities,
    type StoredProviderModel,
    type PromptApp,
    type NewPromptApp,
    type PromptAppExecution,
    type NewPromptAppExecution,
    type PlaceholderConfig,
    type ReasoningEffort,
    type MCPServer,
    type NewMCPServer,
    type MCPServerConfigData,
    type MCPServerStatus,
    type Workspace,
    type NewWorkspace,
    type RemoteHost,
    type EmailAccount,
    type NewEmailAccount,
    type InboxItem,
    type NewInboxItem,
    type NewRemoteHost,
    type Prompt,
    type NewPrompt,
    ChatMessageMetadata,
    skills,
    type SkillDBRecord,
    type NewSkillDBRecord,
    plugins,
    type Plugin,
    type NewPlugin,
    pluginPermissions,
    type PluginPermission,
    type PluginPermissionStatus,
    mcpOAuthTokens,
    type MCPOAuthToken,
    type NewMCPOAuthToken,
    customThemes,
    type CustomTheme,
    type NewCustomTheme,
    type CustomThemeBase30,
    type CustomThemeBase16,
    usageRecords,
    type UsageRecord,
    type NewUsageRecord,
    auxUsageRecords,
    type AuxUsageRecord,
    type NewAuxUsageRecord,
    usageMigrationStatus,
    type UsageMigrationStatus,
    type UsageMigrationStatusType,
    threadLabels,
    type ThreadLabel,
    type NewThreadLabel,
    agentOpTraces,
    type AgentOpTrace,
    type NewAgentOpTrace,
    agentOpTraceSteps,
    type AgentOpTraceStep,
    type NewAgentOpTraceStep,
    threadDiffStatsCache,
    type ThreadDiffStatsCache,
    type NewThreadDiffStatsCache,
    toolGroupSummaries,
    secrets,
    type ToolGroupSummaryRow,
    type SecretRow,
    type NewToolGroupSummaryRow,
    type ToolGroupSummaryText,
    channelMappings,
    type ChannelMapping,
    type NewChannelMapping,
    type MissionSprint,
    type InsertMissionSprint,
    type SprintContract,
    type InsertSprintContract,
    type SprintEvaluation,
    type InsertSprintEvaluation,
} from './database-schema';
import { UIMessage } from 'ai';
import { memoryService } from './memory-service';
import { tokenizeForIndex, tokenizeForSearch } from './tokenizer';
import { isImageModelForPicker } from './image-model-selection';
import { buildAgentMissionSummary, type AgentCrewTimeline, type AgentMissionWithTimeline } from '../shared/lib/agentCrew';
import { removeNoOutputNotices } from './personal/noOutputCleanup';

const _require = createRequire(import.meta.url);
const DatabaseConstructor = _require('better-sqlite3');

/** Recently Deleted: how long a deleted thread stays restorable. */
export const THREAD_TRASH_RETENTION_DAYS = 30;
/**
 * The tables whose `thread_id` rows go to Recently Deleted with the thread
 * (deleteThread removes them, or the foreign key cascades: usage_records).
 * server-go/internal/threadshttp/trash.go keeps the same list.
 */
const THREAD_TRASH_TABLES = ['chat_messages', 'turn_contexts', 'reference_links', 'reference_snippets', 'usage_records'] as const;

/** One Recently Deleted entry, as GET /api/trash/threads lists it. */
export interface TrashedThread {
    id: string;
    title: string;
    messageCount: number;
    deletedAt: string;
    expiresAt: string;
}

export function trashExpiry(deletedAt: string): string {
    const t = Date.parse(deletedAt);
    return new Date((Number.isNaN(t) ? Date.now() : t) + THREAD_TRASH_RETENTION_DAYS * 24 * 60 * 60 * 1000).toISOString();
}

interface GalleryImageRecord {
    id: string;
    messageId: string;
    threadId: string;
    threadTitle: string;
    partIndex: number;
    mediaType: string;
    filename?: string | null;
    createdAt: string;
    width?: number | null;
    height?: number | null;
    aspectRatio?: number | null;
    filePath?: string | null;
}

// Re-export types for backward compatibility
export type {
    ChatThread,
    EmailAccount,
    InboxItem,
    ChatMessage,
    ChatThreadWithMessages,
    Provider,
    PromptApp,
    PromptAppExecution,
    PlaceholderConfig,
    MCPServer,
    MCPServerConfigData,
    MCPServerStatus,
    Workspace,
    Prompt,
    SkillDBRecord,
    CustomTheme,
    CustomThemeBase30,
    CustomThemeBase16,
};

export interface ThreadSearchResult {
    id: string;
    title: string;
    workspaceId: string | null;
    workspaceName: string | null;
    model: string | null;
    isGenerating: boolean;
    createdAt: string;
    updatedAt: string;
    matchCount: number;
    messages: ChatMessage[];
    /** The best-ranked matching messages, each as a short excerpt; only when asked for. */
    hits?: { messageId: string; role: string; snippet: string }[];
}

/**
 * A short excerpt of `text` around the first place the query (or one of its
 * words) appears, so a caller can tell which thread is the one it wants
 * without reading whole transcripts (Discord: Been).
 */
export function searchHitSnippet(text: string, query: string, before = 60, after = 140): string {
    const flat = text.replace(/\s+/g, ' ').trim();
    const lower = flat.toLowerCase();
    const terms = [query.trim(), ...query.trim().split(/\s+/)].map(t => t.toLowerCase()).filter(Boolean);
    let at = -1;
    for (const term of terms) {
        at = lower.indexOf(term);
        if (at >= 0) break;
    }
    if (at < 0) return flat.length > before + after ? `${flat.slice(0, before + after)}…` : flat;
    const start = Math.max(0, at - before);
    const end = Math.min(flat.length, at + after);
    return `${start > 0 ? '…' : ''}${flat.slice(start, end)}${end < flat.length ? '…' : ''}`;
}

export interface ComputerUseAppApproval {
    bundleId: string;
    appName: string | null;
    approvedAt: string | null;
    revokedAt: string | null;
    useCount: number;
    lastUsedAt: string | null;
}

export interface ComputerUseActionLogEntry {
    id: number;
    loggedAt: string;
    toolName: string;
    bundleId: string | null;
    pid: number | null;
    args: unknown;
    durationMs: number;
    screenshotSha: string | null;
    errorCode: string | null;
}

/**
 * The platform a mobile_push_devices row is sent through. The column is what
 * the phone registered with; a row marked 'ios' (the column default) whose
 * token can only be an FCM token is an Android phone, so it still goes
 * through FCM — an APNs token is lowercase hex, an FCM token never is.
 */
export function storedPushPlatform(platform: string, token: string): 'ios' | 'android' {
    if (platform === 'android') return 'android';
    if (!/^[0-9a-f]{64,200}$/.test(token) && /^[A-Za-z0-9_:-]{100,4096}$/.test(token)) return 'android';
    return 'ios';
}

export class DatabaseService {
    private sqlite: Database.Database | null = null;
    private db: ReturnType<typeof drizzle> | null = null;
    private dbPath: string;

    constructor() {
        const userDataPath = app?.getPath ? app.getPath('userData') : process.cwd();
        this.dbPath = path.join(userDataPath, 'chat_threads.db');
    }

    async initialize(): Promise<void> {
        try {
            console.log('Connecting to SQLite database at:', this.dbPath);
            const isNewDatabase = !fs.existsSync(this.dbPath) || fs.statSync(this.dbPath).size === 0;
            const sqlite = new DatabaseConstructor(this.dbPath);
            // Incremental auto-vacuum must be selected before a database has
            // tables. It prevents new profiles from growing forever after
            // image/tool-history churn without ever doing a stop-the-world
            // full VACUUM on the Electron main thread. Existing databases need
            // an explicit offline compaction and are deliberately untouched.
            if (isNewDatabase) sqlite.pragma('auto_vacuum = INCREMENTAL');
            // Enable WAL mode for better concurrency - allows concurrent reads during writes
            sqlite.pragma('journal_mode = WAL');
            // Set busy timeout to wait up to 5 seconds when database is locked
            sqlite.pragma('busy_timeout = 5000');
            sqlite.pragma('foreign_keys = ON');
            // NORMAL is durable enough under WAL (no fsync per commit, only per
            // checkpoint) and removes a per-write fsync from every hot path —
            // better-sqlite3 is synchronous, so each fsync directly blocks the
            // Electron main process.
            sqlite.pragma('synchronous = NORMAL');
            // 64MB page cache: chat_messages rows are large JSON blobs and the
            // default ~2MB cache forces constant re-reads from disk. Behind the
            // Go server (ALMA_GO_DB_READS) Go answers the reads from its own
            // cache, and a second 64MB here would only hold the same pages.
            sqlite.pragma(process.env.ALMA_GO_DB_READS === '1' ? 'cache_size = -8000' : 'cache_size = -64000');
            sqlite.pragma('temp_store = MEMORY');
            this.sqlite = sqlite;
            this.db = drizzle(sqlite);
            console.log('Connected to SQLite database at:', this.dbPath);
            this.createTables();
            this.ensureGalleryCacheReady();

            // Incremental auto-vacuum only reclaims pages when explicitly
            // asked. Keep each maintenance slice tiny so it cannot become a
            // new main-process pause; future launches continue where the
            // previous one stopped. This is a no-op for existing mode=NONE
            // databases, which require a deliberate offline full VACUUM first.
            const maintenanceTimer = setTimeout(() => {
                try {
                    if (Number(sqlite.pragma('auto_vacuum', { simple: true })) === 2) {
                        sqlite.pragma('incremental_vacuum(256)');
                    }
                } catch (error) {
                    console.warn('[Database] Incremental vacuum slice failed:', error);
                }
            }, 60_000);
            maintenanceTimer.unref();

            // Initialize memory service and embedding service in background
            // — don't block server startup, these are not needed to serve requests
            this.initializeMemoryAndEmbeddings(sqlite);
        } catch (err) {
            console.error('Error opening database:', err);
            throw err;
        }
    }

    private initializeMemoryAndEmbeddings(sqlite: Database.Database): void {
        // Run in background — don't block server startup
        (async () => {
            try {
                await memoryService.initialize(sqlite);
                // Start the sleep scheduler. The service no-ops when the
                // user hasn't enabled sleep in settings, so this is cheap.
                try {
                    const { memorySleepService } = await import('./memory-sleep-service');
                    memorySleepService.start();
                } catch (err) {
                    console.error('Failed to start memory sleep service:', err);
                }
            } catch (memoryErr) {
                console.error('Failed to initialize memory service (sqlite-vec). Memory features will be disabled:', memoryErr);
            }
            try {
                const { localEmbeddingService } = await import('./local-embedding-service');
                localEmbeddingService.initialize();
            } catch (err) {
                console.error('Failed to initialize local embedding service:', err);
            }
        })();
    }

    getSqlite(): Database.Database | null {
        return this.sqlite;
    }

    // Mirrored in Go: server-go/internal/schema (tables.go, migrations.go)
    // creates and migrates this database before Node starts (G18b). Any new
    // table, column, index or migration here must be added there too, in
    // the same place; server-go/scripts/schema-golden.sh checks they match.
    private createTables(): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }

        const createThreadsTable = `
            CREATE TABLE IF NOT EXISTS chat_threads (
                id TEXT PRIMARY KEY,
                title TEXT NOT NULL,
                model TEXT,
                is_generating BOOLEAN DEFAULT FALSE,
                reasoning_effort TEXT DEFAULT 'medium',
                metadata TEXT DEFAULT '{}',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createMessagesTable = `
            CREATE TABLE IF NOT EXISTS chat_messages (
                id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                parent_id TEXT,
                slot_id TEXT,
                depth INTEGER NOT NULL DEFAULT 0,
                message TEXT NOT NULL,
                timestamp TEXT NOT NULL,
                metadata TEXT DEFAULT '{}',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE CASCADE
            )
        `;

        const createSettingsTable = `
            CREATE TABLE IF NOT EXISTS app_settings (
                id TEXT PRIMARY KEY DEFAULT 'default',
                settings_data TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createAgentMissionsTable = `
            CREATE TABLE IF NOT EXISTS agent_missions (
                id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
                root_message_id TEXT NOT NULL,
                title TEXT NOT NULL,
                objective TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'running',
                shared_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createAgentRunsTable = `
            CREATE TABLE IF NOT EXISTS agent_runs (
                id TEXT PRIMARY KEY,
                mission_id TEXT NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
                task_id TEXT NOT NULL UNIQUE,
                agent_id TEXT NOT NULL,
                agent_name TEXT NOT NULL,
                parent_run_id TEXT,
                spawned_by_handoff_id TEXT,
                execution_mode TEXT NOT NULL,
                model TEXT,
                status TEXT NOT NULL DEFAULT 'queued',
                input_summary TEXT NOT NULL,
                output_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createAgentHandoffsTable = `
            CREATE TABLE IF NOT EXISTS agent_handoffs (
                id TEXT PRIMARY KEY,
                mission_id TEXT NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
                from_run_id TEXT,
                to_agent_id TEXT NOT NULL,
                to_agent_name TEXT NOT NULL,
                to_run_id TEXT,
                status TEXT NOT NULL DEFAULT 'created',
                packet TEXT NOT NULL,
                result_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createMissionSprintsTable = `
            CREATE TABLE IF NOT EXISTS mission_sprints (
                id TEXT PRIMARY KEY,
                mission_id TEXT NOT NULL REFERENCES agent_missions(id) ON DELETE CASCADE,
                sprint_number INTEGER NOT NULL,
                title TEXT NOT NULL,
                description TEXT NOT NULL,
                agent_id TEXT,
                status TEXT NOT NULL DEFAULT 'pending',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createSprintContractsTable = `
            CREATE TABLE IF NOT EXISTS sprint_contracts (
                id TEXT PRIMARY KEY,
                sprint_id TEXT NOT NULL REFERENCES mission_sprints(id) ON DELETE CASCADE,
                version INTEGER NOT NULL DEFAULT 1,
                criteria TEXT NOT NULL,
                negotiation_log TEXT,
                status TEXT NOT NULL DEFAULT 'draft',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createSprintEvaluationsTable = `
            CREATE TABLE IF NOT EXISTS sprint_evaluations (
                id TEXT PRIMARY KEY,
                sprint_id TEXT NOT NULL REFERENCES mission_sprints(id) ON DELETE CASCADE,
                contract_id TEXT NOT NULL REFERENCES sprint_contracts(id) ON DELETE CASCADE,
                attempt_number INTEGER NOT NULL DEFAULT 1,
                generator_run_id TEXT,
                evaluator_run_id TEXT,
                grades TEXT NOT NULL,
                overall_passed INTEGER NOT NULL DEFAULT 0,
                feedback_summary TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createProvidersTable = `
            CREATE TABLE IF NOT EXISTS providers (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                type TEXT NOT NULL,
                api_key TEXT NOT NULL,
                models TEXT NOT NULL,
                base_url TEXT,
                api_version TEXT,
                enabled BOOLEAN NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createModelCapabilitiesCacheTable = `
            CREATE TABLE IF NOT EXISTS model_capabilities_cache (
                id TEXT PRIMARY KEY,
                capabilities TEXT NOT NULL,
                fetched_at TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createProviderModelsCacheTable = `
            CREATE TABLE IF NOT EXISTS provider_models_cache (
                id TEXT PRIMARY KEY,
                provider_id TEXT NOT NULL,
                models TEXT NOT NULL,
                fetched_at TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createThreadDiffStatsCacheTable = `
            CREATE TABLE IF NOT EXISTS thread_diff_stats_cache (
                id TEXT PRIMARY KEY,
                thread_updated_at TEXT NOT NULL,
                additions INTEGER NOT NULL DEFAULT 0,
                deletions INTEGER NOT NULL DEFAULT 0,
                files_changed INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createToolGroupSummariesTable = `
            CREATE TABLE IF NOT EXISTS tool_group_summaries (
                segment_key TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                message_id TEXT NOT NULL,
                tool_signature TEXT,
                summaries TEXT NOT NULL,
                model TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createPromptAppsTable = `
            CREATE TABLE IF NOT EXISTS prompt_apps (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                description TEXT,
                icon TEXT,
                prompt_template TEXT NOT NULL,
                placeholders TEXT NOT NULL DEFAULT '[]',
                model TEXT,
                enabled INTEGER NOT NULL DEFAULT 1,
                shortcut TEXT,
                sort_order INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createPromptAppExecutionsTable = `
            CREATE TABLE IF NOT EXISTS prompt_app_executions (
                id TEXT PRIMARY KEY,
                prompt_app_id TEXT NOT NULL,
                thread_id TEXT,
                input_values TEXT NOT NULL,
                generated_prompt TEXT NOT NULL,
                attachment_count INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                FOREIGN KEY (prompt_app_id) REFERENCES prompt_apps(id) ON DELETE CASCADE,
                FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE SET NULL
            )
        `;

        // Derived cache table for gallery images (assistant image parts).
        // Safe to rebuild at any time; no user-authored data is stored here.
        const createGalleryImagesTable = `
            CREATE TABLE IF NOT EXISTS gallery_images (
                id TEXT PRIMARY KEY,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                thread_title TEXT NOT NULL,
                part_index INTEGER NOT NULL,
                media_type TEXT NOT NULL,
                filename TEXT,
                width INTEGER,
                height INTEGER,
                aspect_ratio REAL,
                file_path TEXT,
                created_at TEXT NOT NULL,
                FOREIGN KEY (message_id) REFERENCES chat_messages(id) ON DELETE CASCADE
            )
        `;

        // MCP servers table for storing installed MCP server configurations
        const createMCPServersTable = `
            CREATE TABLE IF NOT EXISTS mcp_servers (
                id TEXT PRIMARY KEY,
                registry_id TEXT,
                name TEXT NOT NULL,
                description TEXT,
                config TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                status TEXT NOT NULL DEFAULT 'disconnected',
                last_error TEXT,
                installed_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Workspaces table for tool execution context directories
        const createWorkspacesTable = `
            CREATE TABLE IF NOT EXISTS workspaces (
                id TEXT PRIMARY KEY,
                path TEXT NOT NULL,
                name TEXT NOT NULL,
                is_temporary INTEGER NOT NULL DEFAULT 0,
                show_in_list INTEGER NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Remote hosts table for SSH-backed remote workspaces
        const createRemoteHostsTable = `
            CREATE TABLE IF NOT EXISTS remote_hosts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                ssh_target TEXT NOT NULL,
                port INTEGER,
                identity_file TEXT,
                source TEXT NOT NULL DEFAULT 'manual',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Email accounts (mailboxes connected as a Channel)
        const createEmailAccountsTable = `
            CREATE TABLE IF NOT EXISTS email_accounts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                email TEXT NOT NULL,
                imap_host TEXT NOT NULL,
                imap_port INTEGER NOT NULL DEFAULT 993,
                imap_secure INTEGER NOT NULL DEFAULT 1,
                smtp_host TEXT NOT NULL,
                smtp_port INTEGER NOT NULL DEFAULT 465,
                smtp_secure INTEGER NOT NULL DEFAULT 1,
                username TEXT NOT NULL,
                password TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                notify INTEGER NOT NULL DEFAULT 1,
                last_uid INTEGER NOT NULL DEFAULT 0,
                uid_validity TEXT,
                last_checked_at TEXT,
                status TEXT NOT NULL DEFAULT 'unknown',
                status_error TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Inbox items (原料仓) — ingested emails, processed via @-references
        const createInboxItemsTable = `
            CREATE TABLE IF NOT EXISTS inbox_items (
                id TEXT PRIMARY KEY,
                account_id TEXT NOT NULL,
                uid INTEGER,
                message_id TEXT,
                subject TEXT,
                from_addr TEXT,
                to_addrs TEXT,
                cc_addrs TEXT,
                date TEXT,
                snippet TEXT,
                body_text TEXT,
                body_html TEXT,
                attachments TEXT,
                status TEXT NOT NULL DEFAULT 'pending',
                draft TEXT,
                sent_at TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Quick Prompts table for simple reusable prompts
        const createPromptsTable = `
            CREATE TABLE IF NOT EXISTS prompts (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL UNIQUE,
                content TEXT NOT NULL,
                sort_order INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Skills table for storing Claude Skills preferences
        const createSkillsTable = `
            CREATE TABLE IF NOT EXISTS skills (
                id TEXT PRIMARY KEY,
                path TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                sort_order INTEGER NOT NULL DEFAULT 0,
                updated_at TEXT NOT NULL
            )
        `;

        // Plugins table for storing plugin installation states
        const createPluginsTable = `
            CREATE TABLE IF NOT EXISTS plugins (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                version TEXT NOT NULL,
                description TEXT NOT NULL,
                author TEXT NOT NULL,
                icon TEXT,
                source TEXT NOT NULL,
                source_path TEXT NOT NULL,
                install_url TEXT,
                manifest TEXT NOT NULL,
                enabled INTEGER NOT NULL DEFAULT 1,
                settings TEXT NOT NULL DEFAULT '{}',
                installed_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Plugin permissions table
        const createPluginPermissionsTable = `
            CREATE TABLE IF NOT EXISTS plugin_permissions (
                id TEXT PRIMARY KEY,
                plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
                permission TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'pending',
                granted_at TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                UNIQUE(plugin_id, permission)
            )
        `;

        // MCP OAuth tokens table for storing OAuth credentials per MCP server
        // Note: No foreign key constraint because servers can come from config file (not just database)
        const createMCPOAuthTokensTable = `
            CREATE TABLE IF NOT EXISTS mcp_oauth_tokens (
                id TEXT PRIMARY KEY,
                server_id TEXT NOT NULL,
                authorization_server_url TEXT,
                resource_url TEXT,
                client_id TEXT,
                client_secret TEXT,
                client_id_issued_at INTEGER,
                client_secret_expires_at INTEGER,
                access_token TEXT,
                refresh_token TEXT,
                token_type TEXT,
                expires_at INTEGER,
                scope TEXT,
                code_verifier TEXT,
                last_refresh_at TEXT,
                last_error_at TEXT,
                last_error TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Custom themes table for user-created base46 color themes
        const createCustomThemesTable = `
            CREATE TABLE IF NOT EXISTS custom_themes (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL UNIQUE,
                display_name TEXT NOT NULL,
                type TEXT NOT NULL CHECK(type IN ('dark', 'light')),
                base_30 TEXT NOT NULL,
                base_16 TEXT NOT NULL,
                based_on TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Thread labels table for GTD sidebar mode
        const createThreadLabelsTable = `
            CREATE TABLE IF NOT EXISTS thread_labels (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                color TEXT NOT NULL,
                sort_order INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Channel mappings table for Telegram/Discord integration
        const createChannelMappingsTable = `
            CREATE TABLE IF NOT EXISTS channel_mappings (
                id TEXT PRIMARY KEY,
                platform TEXT NOT NULL,
                external_chat_id TEXT NOT NULL,
                external_user_id TEXT NOT NULL,
                thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
                is_active INTEGER DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        // Migrations tracking table
        const createMigrationsTable = `
            CREATE TABLE IF NOT EXISTS migrations (
                name TEXT PRIMARY KEY,
                executed_at TEXT NOT NULL
            )
        `;

        // Agent Operation Tracing: one Execution Snapshot per generation turn.
        // The op row is created the instant a generation starts (status 'running',
        // reason 'unrecorded'); per-step truth is written from onStepFinish. This is
        // a non-droppable side-effect of streaming, so a turn can never end with a
        // silently empty record (the bug this infra was built to kill).
        const createAgentOpTracesTable = `
            CREATE TABLE IF NOT EXISTS agent_op_traces (
                id TEXT PRIMARY KEY,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                surface TEXT NOT NULL DEFAULT 'chat',
                model TEXT,
                provider_id TEXT,
                status TEXT NOT NULL DEFAULT 'running',
                turn_end_reason TEXT NOT NULL DEFAULT 'unrecorded',
                turn_end_reason_normalized TEXT,
                turn_end_reason_source TEXT NOT NULL DEFAULT 'pending',
                step_count INTEGER NOT NULL DEFAULT 0,
                input_tokens INTEGER NOT NULL DEFAULT 0,
                output_tokens INTEGER NOT NULL DEFAULT 0,
                cached_input_tokens INTEGER NOT NULL DEFAULT 0,
                cache_write_input_tokens INTEGER NOT NULL DEFAULT 0,
                reasoning_tokens INTEGER NOT NULL DEFAULT 0,
                total_tokens INTEGER NOT NULL DEFAULT 0,
                context_tokens INTEGER NOT NULL DEFAULT 0,
                duration_ms INTEGER NOT NULL DEFAULT 0,
                error_name TEXT,
                error_message TEXT,
                provider_response_id TEXT,
                metadata TEXT,
                started_at TEXT NOT NULL,
                ended_at TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `;

        const createAgentOpTraceStepsTable = `
            CREATE TABLE IF NOT EXISTS agent_op_trace_steps (
                id TEXT PRIMARY KEY,
                op_id TEXT NOT NULL,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                seq INTEGER NOT NULL,
                step_number INTEGER NOT NULL,
                step_type TEXT NOT NULL,
                raw_finish_reason TEXT,
                finish_reason TEXT,
                input_tokens INTEGER NOT NULL DEFAULT 0,
                output_tokens INTEGER NOT NULL DEFAULT 0,
                cached_input_tokens INTEGER NOT NULL DEFAULT 0,
                cache_write_input_tokens INTEGER NOT NULL DEFAULT 0,
                reasoning_tokens INTEGER NOT NULL DEFAULT 0,
                total_tokens INTEGER NOT NULL DEFAULT 0,
                tool_call_count INTEGER NOT NULL DEFAULT 0,
                tool_names TEXT,
                text_preview TEXT,
                warnings TEXT,
                provider_response_id TEXT,
                duration_ms INTEGER NOT NULL DEFAULT 0,
                metadata TEXT,
                created_at TEXT NOT NULL
            )
        `;

        // Usage records table for optimized usage statistics queries
        const createUsageRecordsTable = `
            CREATE TABLE IF NOT EXISTS usage_records (
                id TEXT PRIMARY KEY,
                message_id TEXT NOT NULL,
                thread_id TEXT NOT NULL,
                model TEXT,
                provider_id TEXT,
                date TEXT NOT NULL,
                input_tokens INTEGER DEFAULT 0,
                output_tokens INTEGER DEFAULT 0,
                cached_input_tokens INTEGER DEFAULT 0,
                cache_write_input_tokens INTEGER DEFAULT 0,
                reasoning_tokens INTEGER DEFAULT 0,
                total_tokens INTEGER DEFAULT 0,
                timestamp TEXT NOT NULL,
                created_at TEXT NOT NULL,
                FOREIGN KEY (message_id) REFERENCES chat_messages(id) ON DELETE CASCADE,
                FOREIGN KEY (thread_id) REFERENCES chat_threads(id) ON DELETE CASCADE
            )
        `;

        // Token usage with no chat message of its own (tool model, subagents,
        // vision). FK-free on purpose: deleting a thread must not erase spend.
        const createAuxUsageRecordsTable = `
            CREATE TABLE IF NOT EXISTS aux_usage_records (
                id TEXT PRIMARY KEY,
                purpose TEXT NOT NULL,
                model TEXT,
                provider_id TEXT,
                thread_id TEXT,
                date TEXT NOT NULL,
                input_tokens INTEGER DEFAULT 0,
                output_tokens INTEGER DEFAULT 0,
                cached_input_tokens INTEGER DEFAULT 0,
                cache_write_input_tokens INTEGER DEFAULT 0,
                reasoning_tokens INTEGER DEFAULT 0,
                total_tokens INTEGER DEFAULT 0,
                timestamp TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `;

        // Usage migration status table for tracking background migration progress
        const createUsageMigrationStatusTable = `
            CREATE TABLE IF NOT EXISTS usage_migration_status (
                id INTEGER PRIMARY KEY CHECK (id = 1),
                status TEXT NOT NULL DEFAULT 'pending',
                total_count INTEGER DEFAULT 0,
                migrated_count INTEGER DEFAULT 0,
                last_migrated_id TEXT,
                started_at TEXT,
                completed_at TEXT,
                error_message TEXT
            )
        `;

        // ── Activity Recorder tables ─────────────────────────────
        const createActivitySessionsTable = `
            CREATE TABLE IF NOT EXISTS activity_sessions (
                id TEXT PRIMARY KEY,
                started_at INTEGER NOT NULL,
                ended_at INTEGER,
                duration_ms INTEGER,
                trigger_kind TEXT NOT NULL DEFAULT 'idle',
                app_names TEXT NOT NULL DEFAULT '[]',
                event_count INTEGER NOT NULL DEFAULT 0,
                snapshot_count INTEGER NOT NULL DEFAULT 0,
                total_bytes INTEGER NOT NULL DEFAULT 0,
                analysis_status TEXT NOT NULL DEFAULT 'pending',
                analysis_title TEXT,
                analysis_description TEXT,
                analysis_model TEXT,
                analysis_error TEXT,
                analyzed_at INTEGER,
                worth_memory INTEGER NOT NULL DEFAULT 0,
                worth_knowledge INTEGER NOT NULL DEFAULT 0,
                is_meeting INTEGER NOT NULL DEFAULT 0,
                storage_tier TEXT NOT NULL DEFAULT 'hot',
                entities TEXT NOT NULL DEFAULT '{}',
                topics TEXT NOT NULL DEFAULT '[]',
                project TEXT,
                highlights TEXT NOT NULL DEFAULT '[]',
                analysis_attempts INTEGER NOT NULL DEFAULT 0,
                analysis_retry_at INTEGER,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL
            )
        `;

        const createActivityEventsTable = `
            CREATE TABLE IF NOT EXISTS activity_events (
                id TEXT PRIMARY KEY,
                session_id TEXT NOT NULL,
                timestamp INTEGER NOT NULL,
                kind TEXT NOT NULL,
                app_name TEXT,
                data TEXT NOT NULL DEFAULT '{}',
                created_at INTEGER NOT NULL,
                FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
            )
        `;

        const createActivitySnapshotsTable = `
            CREATE TABLE IF NOT EXISTS activity_snapshots (
                id TEXT PRIMARY KEY,
                session_id TEXT NOT NULL,
                timestamp INTEGER NOT NULL,
                file_path TEXT NOT NULL,
                width INTEGER NOT NULL DEFAULT 0,
                height INTEGER NOT NULL DEFAULT 0,
                size_bytes INTEGER NOT NULL DEFAULT 0,
                trigger TEXT NOT NULL DEFAULT 'heartbeat',
                app_name TEXT,
                window_title TEXT,
                hash_hex TEXT,
                histogram TEXT,
                diff_pct REAL,
                storage_tier TEXT NOT NULL DEFAULT 'hot',
                created_at INTEGER NOT NULL,
                FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
            )
        `;

        const createActivityOcrFramesTable = `
            CREATE TABLE IF NOT EXISTS activity_ocr_frames (
                id TEXT PRIMARY KEY,
                snapshot_id TEXT NOT NULL,
                session_id TEXT NOT NULL,
                text TEXT NOT NULL,
                char_count INTEGER NOT NULL DEFAULT 0,
                token_count INTEGER NOT NULL DEFAULT 0,
                embedding BLOB,
                embedding_model TEXT,
                embedding_dim INTEGER,
                created_at INTEGER NOT NULL,
                FOREIGN KEY (snapshot_id) REFERENCES activity_snapshots(id) ON DELETE CASCADE,
                FOREIGN KEY (session_id) REFERENCES activity_sessions(id) ON DELETE CASCADE
            )
        `;

        const createActivitySummariesTable = `
            CREATE TABLE IF NOT EXISTS activity_summaries (
                id TEXT PRIMARY KEY,
                kind TEXT NOT NULL,
                date_key TEXT NOT NULL,
                summary TEXT,
                stats TEXT NOT NULL DEFAULT '{}',
                model TEXT,
                is_partial INTEGER NOT NULL DEFAULT 1,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL,
                UNIQUE(kind, date_key)
            )
        `;

        // Base indexes that don't depend on migrations
        const createBaseIndexes = [
            'CREATE INDEX IF NOT EXISTS idx_messages_thread_id ON chat_messages(thread_id)',
            'CREATE INDEX IF NOT EXISTS idx_messages_timestamp ON chat_messages(timestamp)',
            // Covering index for versionInfo query - allows fetching id, slot_id, created_at without reading the main table (which contains large message JSON)
            'CREATE INDEX IF NOT EXISTS idx_messages_version_info ON chat_messages(thread_id, timestamp, id, slot_id, created_at)',
            'CREATE INDEX IF NOT EXISTS idx_messages_parent_id ON chat_messages(parent_id)',
            'CREATE INDEX IF NOT EXISTS idx_messages_slot_id ON chat_messages(slot_id)',
            'CREATE INDEX IF NOT EXISTS idx_messages_depth ON chat_messages(depth)',
            'CREATE INDEX IF NOT EXISTS idx_threads_updated_at ON chat_threads(updated_at)',
            'CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_missions_thread_root ON agent_missions(thread_id, root_message_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_missions_thread_id ON agent_missions(thread_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_missions_updated_at ON agent_missions(updated_at)',
            'CREATE INDEX IF NOT EXISTS idx_agent_runs_mission_id ON agent_runs(mission_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_runs_parent_run_id ON agent_runs(parent_run_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_runs_status ON agent_runs(status)',
            'CREATE INDEX IF NOT EXISTS idx_agent_handoffs_mission_id ON agent_handoffs(mission_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_handoffs_from_run_id ON agent_handoffs(from_run_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_handoffs_to_run_id ON agent_handoffs(to_run_id)',
            'CREATE INDEX IF NOT EXISTS idx_providers_type ON providers(type)',
            'CREATE INDEX IF NOT EXISTS idx_providers_enabled ON providers(enabled)',
            'CREATE INDEX IF NOT EXISTS idx_provider_models_cache_provider_id ON provider_models_cache(provider_id)',
            'CREATE INDEX IF NOT EXISTS idx_prompt_apps_enabled ON prompt_apps(enabled)',
            'CREATE INDEX IF NOT EXISTS idx_prompt_apps_sort_order ON prompt_apps(sort_order)',
            'CREATE INDEX IF NOT EXISTS idx_prompt_app_executions_prompt_app_id ON prompt_app_executions(prompt_app_id)',
            'CREATE INDEX IF NOT EXISTS idx_prompt_app_executions_thread_id ON prompt_app_executions(thread_id)',
            'CREATE INDEX IF NOT EXISTS idx_prompt_app_executions_created_at ON prompt_app_executions(created_at)',
            'CREATE INDEX IF NOT EXISTS idx_gallery_created_at ON gallery_images(created_at DESC)',
            'CREATE INDEX IF NOT EXISTS idx_gallery_message_id ON gallery_images(message_id)',
            'CREATE INDEX IF NOT EXISTS idx_mcp_servers_enabled ON mcp_servers(enabled)',
            'CREATE INDEX IF NOT EXISTS idx_mcp_servers_registry_id ON mcp_servers(registry_id)',
            'CREATE INDEX IF NOT EXISTS idx_workspaces_is_temporary ON workspaces(is_temporary)',
            'CREATE INDEX IF NOT EXISTS idx_workspaces_show_in_list ON workspaces(show_in_list)',
            'CREATE INDEX IF NOT EXISTS idx_prompts_sort_order ON prompts(sort_order)',
            'CREATE INDEX IF NOT EXISTS idx_prompts_name ON prompts(name)',
            'CREATE INDEX IF NOT EXISTS idx_skills_enabled ON skills(enabled)',
            'CREATE INDEX IF NOT EXISTS idx_skills_path ON skills(path)',
            'CREATE INDEX IF NOT EXISTS idx_plugins_enabled ON plugins(enabled)',
            'CREATE INDEX IF NOT EXISTS idx_plugins_source ON plugins(source)',
            'CREATE INDEX IF NOT EXISTS idx_plugin_permissions_plugin_id ON plugin_permissions(plugin_id)',
            'CREATE INDEX IF NOT EXISTS idx_mcp_oauth_tokens_server_id ON mcp_oauth_tokens(server_id)',
            'CREATE INDEX IF NOT EXISTS idx_custom_themes_name ON custom_themes(name)',
            'CREATE INDEX IF NOT EXISTS idx_custom_themes_type ON custom_themes(type)',
            // Usage records indexes for fast aggregation queries
            'CREATE INDEX IF NOT EXISTS idx_usage_records_date ON usage_records(date)',
            'CREATE INDEX IF NOT EXISTS idx_usage_records_model_date ON usage_records(model, date)',
            'CREATE INDEX IF NOT EXISTS idx_usage_records_provider_date ON usage_records(provider_id, date)',
            'CREATE INDEX IF NOT EXISTS idx_usage_records_message_id ON usage_records(message_id)',
            'CREATE INDEX IF NOT EXISTS idx_usage_records_thread_id ON usage_records(thread_id)',
            'CREATE INDEX IF NOT EXISTS idx_aux_usage_records_date ON aux_usage_records(date)',
            'CREATE INDEX IF NOT EXISTS idx_aux_usage_records_model_date ON aux_usage_records(model, date)',
            'CREATE INDEX IF NOT EXISTS idx_aux_usage_records_provider_date ON aux_usage_records(provider_id, date)',
            // Agent operation tracing indexes
            'CREATE INDEX IF NOT EXISTS idx_agent_op_traces_message ON agent_op_traces(message_id)',
            'CREATE INDEX IF NOT EXISTS idx_agent_op_traces_thread ON agent_op_traces(thread_id, started_at DESC)',
            'CREATE INDEX IF NOT EXISTS idx_agent_op_traces_status ON agent_op_traces(status)',
            'CREATE INDEX IF NOT EXISTS idx_agent_op_trace_steps_op ON agent_op_trace_steps(op_id, seq)',
            'CREATE INDEX IF NOT EXISTS idx_agent_op_trace_steps_thread ON agent_op_trace_steps(thread_id)',
            // Activity Recorder indexes
            'CREATE INDEX IF NOT EXISTS idx_activity_sessions_started_at ON activity_sessions(started_at DESC)',
            'CREATE INDEX IF NOT EXISTS idx_activity_sessions_ended_at ON activity_sessions(ended_at DESC)',
            'CREATE INDEX IF NOT EXISTS idx_activity_sessions_analysis_status ON activity_sessions(analysis_status)',
            'CREATE INDEX IF NOT EXISTS idx_activity_sessions_storage_tier ON activity_sessions(storage_tier)',
            'CREATE INDEX IF NOT EXISTS idx_activity_events_session ON activity_events(session_id, timestamp)',
            'CREATE INDEX IF NOT EXISTS idx_activity_events_kind ON activity_events(kind)',
            'CREATE INDEX IF NOT EXISTS idx_activity_snapshots_session ON activity_snapshots(session_id, timestamp)',
            'CREATE INDEX IF NOT EXISTS idx_activity_snapshots_storage_tier ON activity_snapshots(storage_tier)',
            'CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_session ON activity_ocr_frames(session_id)',
            'CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_snapshot ON activity_ocr_frames(snapshot_id)',
            'CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_embedding_null ON activity_ocr_frames(session_id) WHERE embedding IS NULL',
            'CREATE INDEX IF NOT EXISTS idx_activity_summaries_date ON activity_summaries(kind, date_key)',
            'CREATE INDEX IF NOT EXISTS idx_activity_sessions_project ON activity_sessions(project)',
        ];

        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS secrets (
                name TEXT PRIMARY KEY,
                encrypted_value TEXT NOT NULL,
                note TEXT,
                env INTEGER NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        this.sqlite.exec(createThreadsTable);
        this.sqlite.exec(createMessagesTable);
        this.sqlite.exec(createSettingsTable);
        this.sqlite.exec(createAgentMissionsTable);
        this.sqlite.exec(createAgentRunsTable);
        this.sqlite.exec(createAgentHandoffsTable);
        this.sqlite.exec(createMissionSprintsTable);
        this.sqlite.exec(createSprintContractsTable);
        this.sqlite.exec(createSprintEvaluationsTable);
        this.sqlite.exec(createProvidersTable);
        this.sqlite.exec(createModelCapabilitiesCacheTable);
        this.sqlite.exec(createProviderModelsCacheTable);
        this.sqlite.exec(createThreadDiffStatsCacheTable);
        this.sqlite.exec(createToolGroupSummariesTable);
        this.sqlite.exec(createPromptAppsTable);
        this.sqlite.exec(createPromptAppExecutionsTable);
        this.sqlite.exec(createGalleryImagesTable);
        this.sqlite.exec(createMCPServersTable);
        this.sqlite.exec(createWorkspacesTable);
        this.sqlite.exec(createRemoteHostsTable);
        this.sqlite.exec(createEmailAccountsTable);
        this.sqlite.exec(createInboxItemsTable);
        this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_inbox_items_account_status ON inbox_items(account_id, status)');
        this.sqlite.exec('CREATE UNIQUE INDEX IF NOT EXISTS idx_inbox_items_message ON inbox_items(account_id, message_id)');
        this.sqlite.exec(createPromptsTable);
        this.sqlite.exec(createSkillsTable);
        this.sqlite.exec(createPluginsTable);
        this.sqlite.exec(createPluginPermissionsTable);
        this.sqlite.exec(createMCPOAuthTokensTable);
        this.sqlite.exec(createCustomThemesTable);
        this.sqlite.exec(createThreadLabelsTable);
        this.sqlite.exec(createChannelMappingsTable);
        this.sqlite.exec(createMigrationsTable);
        this.sqlite.exec(createUsageRecordsTable);
        this.sqlite.exec(createAuxUsageRecordsTable);
        this.sqlite.exec(createUsageMigrationStatusTable);
        this.sqlite.exec(createActivitySessionsTable);
        this.sqlite.exec(createActivityEventsTable);
        this.sqlite.exec(createActivitySnapshotsTable);
        this.sqlite.exec(createActivityOcrFramesTable);
        this.sqlite.exec(createActivitySummariesTable);
        this.sqlite.exec(createAgentOpTracesTable);
        this.sqlite.exec(createAgentOpTraceStepsTable);

        // References (双链): who mentions what. Plain text columns, no foreign
        // keys on purpose (see postmortem/091) — rows are reaped explicitly in
        // deleteThread/deleteMessage. `to_uri` is the canonical alma:// form.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS reference_links (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                from_uri TEXT NOT NULL,
                to_uri TEXT NOT NULL,
                to_kind TEXT NOT NULL,
                label TEXT,
                thread_id TEXT,
                message_id TEXT,
                slot_id TEXT,
                role TEXT,
                source TEXT NOT NULL DEFAULT 'message',
                created_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_reference_links_to ON reference_links (to_uri, created_at)');
        } catch {}
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_reference_links_from ON reference_links (from_uri)');
        } catch {}
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_reference_links_message ON reference_links (message_id)');
        } catch {}
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_reference_links_thread ON reference_links (thread_id)');
        } catch {}
        // Migration: earlier builds had UNIQUE(from_uri, to_uri). Manual/body edges
        // can now share a from_uri with different sources, so the uniqueness key
        // grows a source column. Drop the old index first (no-op on fresh DBs).
        try {
            this.sqlite.exec("ALTER TABLE reference_links ADD COLUMN source TEXT NOT NULL DEFAULT 'message'");
        } catch {}
        try {
            this.sqlite.exec('DROP INDEX IF EXISTS idx_reference_links_unique');
        } catch {}
        try {
            this.sqlite.exec('CREATE UNIQUE INDEX IF NOT EXISTS idx_reference_links_unique ON reference_links (from_uri, to_uri, source)');
        } catch {}

        // A snippet is a user-captured text selection from a message. It is a
        // first-class object so it can be @-mentioned, resolved and back-linked
        // even after the source message is edited (hash lets us flag drift).
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS reference_snippets (
                id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                message_id TEXT,
                slot_id TEXT,
                text TEXT NOT NULL,
                text_hash TEXT NOT NULL,
                title TEXT,
                created_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_reference_snippets_thread ON reference_snippets (thread_id, created_at)');
        } catch {}

        // Temporary references (「加入参考」): see ScratchReferenceRow.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS scratch_references (
                id TEXT PRIMARY KEY,
                kind TEXT NOT NULL,
                label TEXT NOT NULL,
                payload TEXT NOT NULL DEFAULT '{}',
                thread_id TEXT,
                workspace_id TEXT,
                created_at TEXT NOT NULL,
                expires_at TEXT,
                expired_at TEXT,
                reminded_at TEXT,
                promoted_uri TEXT,
                cited_at TEXT
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_scratch_references_expires ON scratch_references (expired_at, expires_at)');
        } catch {}
        // Migration: a scratch reference cited by a sent message keeps its content past expiry.
        try {
            this.sqlite.exec('ALTER TABLE scratch_references ADD COLUMN cited_at TEXT');
        } catch {}

        // The context injected in front of each user message, replayed verbatim
        // on later turns so the prompt cache prefix holds (see turnContext.ts).
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS turn_contexts (
                message_id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                memory TEXT NOT NULL,
                dynamic TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_turn_contexts_thread ON turn_contexts (thread_id)');
        } catch {}

        // Recently Deleted: a deleted chat's rows (the thread row, its
        // messages and side tables, as JSON in `payload`), restorable for
        // THREAD_TRASH_RETENTION_DAYS. server-go's schema creates the same table.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS thread_trash (
                thread_id TEXT PRIMARY KEY,
                title TEXT NOT NULL,
                workspace_id TEXT,
                artifact_workspace_id TEXT,
                message_count INTEGER NOT NULL DEFAULT 0,
                deleted_at TEXT NOT NULL,
                payload TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_thread_trash_deleted ON thread_trash (deleted_at)');
        } catch {}

        // 结晶 (crystallization): the pre-object stage of @-objects.
        // crystal_terms is the PASSIVE ledger — appellations the user keeps
        // using, counted with dispersion, NO object identity until nucleus.
        // crystals holds nuclei/seeds → candidates → formal objects (same id
        // through the whole lifecycle so trails survive the upgrade).
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS crystal_terms (
                id TEXT PRIMARY KEY,
                term TEXT NOT NULL,
                status TEXT NOT NULL DEFAULT 'latent',
                count INTEGER NOT NULL DEFAULT 0,
                turn_ids TEXT NOT NULL DEFAULT '[]',
                thread_ids TEXT NOT NULL DEFAULT '[]',
                days TEXT NOT NULL DEFAULT '[]',
                occurrences TEXT NOT NULL DEFAULT '[]',
                crystal_id TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_crystal_terms_status ON crystal_terms (status, updated_at)');
        } catch {}
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS crystals (
                id TEXT PRIMARY KEY,
                origin TEXT NOT NULL,
                stage TEXT NOT NULL DEFAULT 'candidate',
                name TEXT NOT NULL,
                type TEXT,
                dormant INTEGER NOT NULL DEFAULT 0,
                slot INTEGER,
                term_id TEXT,
                checklist TEXT NOT NULL DEFAULT '{}',
                notified INTEGER NOT NULL DEFAULT 0,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                formal_at TEXT
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_crystals_stage ON crystals (stage, dormant, updated_at)');
        } catch {}
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS crystal_bundles (
                id TEXT PRIMARY KEY,
                name TEXT,
                thread_id TEXT NOT NULL,
                anchor_ids TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `);
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS crystal_materials (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                crystal_id TEXT NOT NULL,
                kind TEXT NOT NULL,
                ref TEXT NOT NULL,
                source TEXT NOT NULL,
                created_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_crystal_materials_crystal ON crystal_materials (crystal_id, created_at)');
        } catch {}
        try {
            this.sqlite.exec('CREATE UNIQUE INDEX IF NOT EXISTS idx_crystal_materials_unique ON crystal_materials (crystal_id, kind, ref)');
        } catch {}
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS crystal_processed_anchors (
                anchor_id TEXT PRIMARY KEY,
                processed_at TEXT NOT NULL
            )
        `);

        // Thread briefs — the lightweight background summary of what a thread
        // is ABOUT (topic/goal/objects/conclusions), plus the one follow-up
        // commitment the user voiced. Written only at turn end, only when the
        // material actually grew; `content_hash` is what makes "no new content
        // → reuse, don't re-spend a model call" mechanical rather than a
        // heuristic. Everything downstream (GTD todo, project clustering)
        // reads these rows and never calls a model of its own.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS thread_briefs (
                thread_id TEXT PRIMARY KEY,
                brief TEXT NOT NULL,
                content_hash TEXT NOT NULL,
                material_len INTEGER NOT NULL DEFAULT 0,
                user_turns INTEGER NOT NULL DEFAULT 0,
                model TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_thread_briefs_updated ON thread_briefs (updated_at)');
        } catch {}
        // Small kv for the brief pipeline's own bookkeeping (same shape as
        // gallery_cache_meta). Holds `enabledAt`: threads created before the
        // user switched the feature on are never swept up automatically —
        // they come in only through an explicit backfill.
        this.sqlite.exec('CREATE TABLE IF NOT EXISTS thread_brief_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)');

        // Project suggestions — a draft the USER judges, never an applied change.
        // `signature` is what the suggestion was computed from (the sorted thread
        // ids): a dismissed suggestion only comes back when that set actually
        // grew, so "no new evidence" means no repeat nagging.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS project_suggestions (
                id TEXT PRIMARY KEY,
                kind TEXT NOT NULL,
                workspace_id TEXT,
                thread_ids TEXT NOT NULL DEFAULT '[]',
                draft TEXT NOT NULL,
                reason TEXT NOT NULL DEFAULT '',
                status TEXT NOT NULL DEFAULT 'open',
                signature TEXT NOT NULL,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_project_suggestions_status ON project_suggestions (status, updated_at)');
        } catch {}

        // Phones that asked to be notified (APNs device tokens). Keyed by
        // token: the phone re-registers on every launch and the row simply
        // refreshes. `environment` says which APNs host the relay must use.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS mobile_push_devices (
                token TEXT PRIMARY KEY,
                platform TEXT NOT NULL DEFAULT 'ios',
                environment TEXT NOT NULL DEFAULT 'production',
                device_name TEXT,
                app_version TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        // Migration: the phone's own stable id. Rows were keyed by APNs token
        // alone, so a reinstall or a debug/TestFlight switch (new token) left
        // the old row behind and Settings listed one phone twice. When the
        // column is first added, merge those legacy duplicates once: rows
        // under the same name keep only the most recently seen.
        try {
            this.sqlite.exec('ALTER TABLE mobile_push_devices ADD COLUMN device_id TEXT');
            this.sqlite.exec(`
                DELETE FROM mobile_push_devices
                WHERE device_name IS NOT NULL
                  AND EXISTS (
                    SELECT 1 FROM mobile_push_devices newer
                    WHERE newer.device_name = mobile_push_devices.device_name
                      AND newer.platform = mobile_push_devices.platform
                      AND (newer.updated_at > mobile_push_devices.updated_at
                        OR (newer.updated_at = mobile_push_devices.updated_at AND newer.token > mobile_push_devices.token))
                  )
            `);
        } catch {}
        // Migration: what the phone asked to be told (mobile-push-prefs.ts),
        // as JSON; null on rows from before it: everything, at once.
        try {
            this.sqlite.exec('ALTER TABLE mobile_push_devices ADD COLUMN notify_prefs TEXT');
        } catch {}
        // Phones removed from Settings → Remote Access. `key` is
        // `device:<id>` (that phone is refused on every request) or
        // `token:<apns token>` (an old build: its token may not re-register).
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS mobile_revoked_devices (
                key TEXT PRIMARY KEY,
                device_name TEXT,
                revoked_at TEXT NOT NULL
            )
        `);

        // Tool approvals: a thread's "Always Allow" grants (tool-approval.ts
        // policy keys, e.g. `bash:thread:<id>:all`). Kept here so a long task
        // that spans an app restart is not asked again for what the user
        // already allowed in that thread. Threadless grants stay in memory.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS tool_approval_grants (
                policy_key TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                granted_at TEXT NOT NULL
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_tool_approval_grants_thread ON tool_approval_grants (thread_id)');
        } catch {}

        // Computer Use: per-app approval gate. Matches Codex's
        // computer_use_mcp_app_approval_requested flow — the first time
        // a session targets a new app, the user must approve.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS computer_use_app_approvals (
                bundle_id TEXT PRIMARY KEY,
                app_name TEXT,
                approved_at TEXT,
                revoked_at TEXT,
                use_count INTEGER NOT NULL DEFAULT 0,
                last_used_at TEXT
            )
        `);

        // Computer Use: opt-in action log for debugging / training traces.
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS computer_use_action_log (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                logged_at TEXT NOT NULL,
                tool_name TEXT NOT NULL,
                bundle_id TEXT,
                pid INTEGER,
                args_json TEXT NOT NULL,
                duration_ms INTEGER NOT NULL,
                screenshot_sha TEXT,
                error_code TEXT
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_cu_action_log_bundle_time ON computer_use_action_log (bundle_id, logged_at)');
        } catch {}

        // Migration: rename legacy "crystal_*" columns to "analysis_*" on
        // databases that were created with the older schema. SQLite 3.25+
        // supports RENAME COLUMN. Each statement is independently try-catched
        // because repeated startups would otherwise always throw.
        const legacyActivityRenames: Array<[string, string]> = [
            ['crystal_status', 'analysis_status'],
            ['crystal_title', 'analysis_title'],
            ['crystal_description', 'analysis_description'],
            ['crystal_model', 'analysis_model'],
            ['crystal_error', 'analysis_error'],
            ['crystallized_at', 'analyzed_at'],
        ];
        for (const [oldCol, newCol] of legacyActivityRenames) {
            try {
                this.sqlite.exec(`ALTER TABLE activity_sessions RENAME COLUMN ${oldCol} TO ${newCol}`);
            } catch {
                /* already renamed on fresh installs — no-op */
            }
        }
        // Migration: also flip the literal status value.
        try {
            this.sqlite.exec("UPDATE activity_sessions SET analysis_status = 'analyzed' WHERE analysis_status = 'crystallized'");
        } catch {
            /* ignore */
        }
        // Drop the old index name if it exists; the new one is created below.
        try {
            this.sqlite.exec('DROP INDEX IF EXISTS idx_activity_sessions_crystal_status');
        } catch {
            /* ignore */
        }

        // Migration: add entity-extraction columns for rich activity reporting.
        // These are populated by activityAnalyzer with structured extraction
        // (PRs, people, identifiers, versions, URLs, decisions, project).
        try {
            this.sqlite.exec("ALTER TABLE activity_sessions ADD COLUMN entities TEXT NOT NULL DEFAULT '{}'");
        } catch {}
        try {
            this.sqlite.exec("ALTER TABLE activity_sessions ADD COLUMN topics TEXT NOT NULL DEFAULT '[]'");
        } catch {}

        // One-time repair of trace identity, so history groups the same way new
        // rows will. Reported: 136 grok rows carried a doubled `plugin-` prefix
        // and a `.chat` suffix from the AI SDK's own provider label, splitting one
        // provider into two rows in every GROUP BY; and the same finish reason
        // was written as both `tool-calls` and `tool_calls` depending on who sent
        // it. Both are now normalised on write; these fix what is already stored.
        try {
            this.sqlite.exec(`
                UPDATE agent_op_traces
                SET provider_id = REPLACE(REPLACE(provider_id, 'plugin-plugin:', 'plugin:'), '.chat', '')
                WHERE provider_id LIKE 'plugin-plugin:%'
            `);
        } catch {}
        try {
            this.sqlite.exec(`
                UPDATE agent_op_traces SET turn_end_reason = REPLACE(turn_end_reason, '_', '-')
                WHERE turn_end_reason LIKE '%!_%' ESCAPE '!'
            `);
        } catch {}
        try {
            this.sqlite.exec(`
                UPDATE agent_op_traces SET turn_end_reason_normalized = REPLACE(turn_end_reason_normalized, '_', '-')
                WHERE turn_end_reason_normalized LIKE '%!_%' ESCAPE '!'
            `);
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE activity_sessions ADD COLUMN project TEXT');
        } catch {}
        try {
            this.sqlite.exec("ALTER TABLE activity_sessions ADD COLUMN highlights TEXT NOT NULL DEFAULT '[]'");
        } catch {}
        // A failed analysis is retried with a bounded backoff (alma-releases#620):
        // how many retries it has had, and when the next one is due.
        try {
            this.sqlite.exec('ALTER TABLE activity_sessions ADD COLUMN analysis_attempts INTEGER NOT NULL DEFAULT 0');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE activity_sessions ADD COLUMN analysis_retry_at INTEGER');
        } catch {}

        createBaseIndexes.forEach(index => this.sqlite!.exec(index));

        // What the user removed from the Gallery: single images by id, and a
        // "Clear all" cutoff (gallery_cache_meta 'cleared_before', the newest
        // created_at cleared). gallery_images is derived and rebuilt, so the
        // removal has to live beside it, or a rebuild/re-sync brings it back.
        try {
            this.sqlite.exec('CREATE TABLE IF NOT EXISTS gallery_hidden (id TEXT PRIMARY KEY, hidden_at TEXT NOT NULL)');
            this.sqlite.exec('CREATE TABLE IF NOT EXISTS gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)');
        } catch {}

        // Migration: add thread_title to gallery_images if missing (derived data, safe to rebuild)
        try {
            const columns = this.sqlite.prepare("PRAGMA table_info('gallery_images')").all() as { name: string }[];
            const hasThreadTitle = columns.some(col => col.name === 'thread_title');
            const hasWidth = columns.some(col => col.name === 'width');
            const hasHeight = columns.some(col => col.name === 'height');
            const hasAspectRatio = columns.some(col => col.name === 'aspect_ratio');
            const hasFilePath = columns.some(col => col.name === 'file_path');

            let needsRebuild = false;

            if (!hasThreadTitle) {
                this.sqlite.exec("ALTER TABLE gallery_images ADD COLUMN thread_title TEXT NOT NULL DEFAULT ''");
                needsRebuild = true;
            }
            if (!hasWidth) {
                this.sqlite.exec('ALTER TABLE gallery_images ADD COLUMN width INTEGER');
                needsRebuild = true;
            }
            if (!hasHeight) {
                this.sqlite.exec('ALTER TABLE gallery_images ADD COLUMN height INTEGER');
                needsRebuild = true;
            }
            if (!hasAspectRatio) {
                this.sqlite.exec('ALTER TABLE gallery_images ADD COLUMN aspect_ratio REAL');
                needsRebuild = true;
            }
            if (!hasFilePath) {
                this.sqlite.exec('ALTER TABLE gallery_images ADD COLUMN file_path TEXT');
                needsRebuild = true;
            }

            if (needsRebuild) {
                this.rebuildGalleryImagesCache();
            }
        } catch (e) {
            console.error('Error migrating gallery_images.thread_title:', e);
        }

        // Best-effort lightweight migrations for existing DBs

        // Fix dirty data: cron bug left NULL metadata/updated_at in chat_messages.
        // This used to be two whole-table UPDATEs here on every launch; it is
        // now fixNullMessageFieldsInRange(), run once per database in rowid
        // chunks after the server is listening (server.ts).

        // Clean up any leftover temp table from a previous failed migration attempt
        try {
            this.sqlite.exec('DROP TABLE IF EXISTS chat_messages_new');
        } catch {}
        // Fix: if id column lost PRIMARY KEY from a prior migration, add index as workaround
        try {
            this.sqlite.exec('CREATE UNIQUE INDEX IF NOT EXISTS idx_chat_messages_id ON chat_messages(id)');
        } catch {}
        // Multi-Bot Personal Agents, Collaborative Rooms, Goals & Group Memberships
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS bots (
                id TEXT PRIMARY KEY,
                slug TEXT NOT NULL UNIQUE,
                name TEXT NOT NULL,
                avatar TEXT,
                color TEXT NOT NULL DEFAULT '#6366f1',
                description TEXT NOT NULL DEFAULT '',
                is_default INTEGER NOT NULL DEFAULT 0,
                soul_path TEXT NOT NULL,
                dm_thread_id TEXT,
                model TEXT,
                reasoning_effort TEXT,
                workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL,
                skill_ids TEXT,
                permissions TEXT,
                daily_budget_usd REAL,
                proactive INTEGER NOT NULL DEFAULT 0,
                routing TEXT,
                channel_config TEXT,
                enabled INTEGER NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS bot_rooms (
                thread_id TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE,
                title TEXT NOT NULL,
                description TEXT NOT NULL DEFAULT '',
                mode TEXT NOT NULL DEFAULT 'lead',
                lead_bot_id TEXT REFERENCES bots(id) ON DELETE SET NULL,
                max_consecutive_turns INTEGER NOT NULL DEFAULT 8,
                budget_usd REAL,
                spent_usd REAL NOT NULL DEFAULT 0,
                paused INTEGER NOT NULL DEFAULT 0,
                pause_reason TEXT,
                active_goal_id TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS bot_room_members (
                room_thread_id TEXT NOT NULL REFERENCES bot_rooms(thread_id) ON DELETE CASCADE,
                bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
                role TEXT NOT NULL DEFAULT 'member',
                joined_at TEXT NOT NULL,
                PRIMARY KEY (room_thread_id, bot_id)
            )
        `);
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS bot_goals (
                id TEXT PRIMARY KEY,
                room_thread_id TEXT NOT NULL REFERENCES bot_rooms(thread_id) ON DELETE CASCADE,
                title TEXT NOT NULL,
                objective TEXT NOT NULL,
                acceptance_criteria TEXT NOT NULL DEFAULT '[]',
                decisions TEXT NOT NULL DEFAULT '[]',
                status TEXT NOT NULL DEFAULT 'planning',
                lead_bot_id TEXT,
                approval_id TEXT,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS bot_goal_tasks (
                id TEXT PRIMARY KEY,
                goal_id TEXT NOT NULL REFERENCES bot_goals(id) ON DELETE CASCADE,
                title TEXT NOT NULL,
                description TEXT NOT NULL,
                owner_bot_id TEXT NOT NULL,
                depends_on TEXT NOT NULL DEFAULT '[]',
                status TEXT NOT NULL DEFAULT 'todo',
                run_id TEXT,
                run_thread_id TEXT,
                herdr_pane_id TEXT,
                result_summary TEXT,
                artifacts TEXT NOT NULL DEFAULT '[]',
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL
            )
        `);
        this.sqlite.exec(`
            CREATE TABLE IF NOT EXISTS bot_group_memberships (
                id TEXT PRIMARY KEY,
                bot_id TEXT NOT NULL REFERENCES bots(id) ON DELETE CASCADE,
                target_kind TEXT NOT NULL,
                platform TEXT NOT NULL,
                target_id TEXT NOT NULL,
                target_name TEXT,
                mode TEXT NOT NULL DEFAULT 'on_mention',
                enabled INTEGER NOT NULL DEFAULT 1,
                created_at TEXT NOT NULL,
                updated_at TEXT NOT NULL,
                UNIQUE (bot_id, target_kind, platform, target_id)
            )
        `);
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bots_slug ON bots(slug)');
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bots_dm_thread ON bots(dm_thread_id)');
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bot_room_members_bot ON bot_room_members(bot_id)');
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bot_goals_room ON bot_goals(room_thread_id)');
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bot_goal_tasks_goal ON bot_goal_tasks(goal_id)');
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bot_group_memberships_target ON bot_group_memberships(target_kind, platform, target_id)');
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_bot_group_memberships_bot ON bot_group_memberships(bot_id)');
        } catch {}
        // Fix: prior metadata migration left FK references pointing to "chat_messages_old"
        // in gallery_images and usage_records tables. Recreate those tables with correct FK.
        try {
            const brokenFk = this.sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND sql LIKE '%chat_messages_old%'").all() as {
                name: string;
            }[];
            if (brokenFk.length > 0) {
                this.sqlite.exec('PRAGMA foreign_keys=OFF');
                this.sqlite.exec('BEGIN TRANSACTION');
                for (const { name } of brokenFk) {
                    const orig = this.sqlite.prepare("SELECT sql FROM sqlite_master WHERE type='table' AND name=?").get(name) as { sql: string } | undefined;
                    if (!orig?.sql) continue;
                    const fixedSql = orig.sql.replace(/["']?chat_messages_old["']?/g, 'chat_messages').replace(name, `${name}_fk_fix`);
                    const cols = (this.sqlite.prepare(`PRAGMA table_info('${name}')`).all() as { name: string }[]).map(c => c.name);
                    const colList = cols.join(', ');
                    this.sqlite.exec(fixedSql);
                    this.sqlite.exec(`INSERT INTO ${name}_fk_fix (${colList}) SELECT ${colList} FROM ${name}`);
                    this.sqlite.exec(`DROP TABLE ${name}`);
                    this.sqlite.exec(`ALTER TABLE ${name}_fk_fix RENAME TO ${name}`);
                }
                this.sqlite.exec('COMMIT');
                this.sqlite.exec('PRAGMA foreign_keys=ON');
                console.log(`[DB] Fixed broken FK references in: ${brokenFk.map(t => t.name).join(', ')}`);
            }
        } catch (err) {
            console.error('[DB] Failed to fix broken FK references:', err);
            try {
                this.sqlite.exec('ROLLBACK');
            } catch {}
            try {
                this.sqlite.exec('PRAGMA foreign_keys=ON');
            } catch {}
        }

        try {
            this.sqlite.exec('ALTER TABLE chat_messages ADD COLUMN parent_id TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE chat_messages ADD COLUMN slot_id TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE chat_messages ADD COLUMN depth INTEGER NOT NULL DEFAULT 0');
        } catch {}
        // Migration: Add parent_tool_call_id for subagent message linking
        try {
            this.sqlite.exec('ALTER TABLE chat_messages ADD COLUMN parent_tool_call_id TEXT');
        } catch {}
        // Depends on the migration above, including on a fresh database.
        // Date discovery must not scan the image/tool-heavy message table.
        this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_messages_sent_time_sources ON chat_messages(created_at, thread_id, id, parent_tool_call_id)');
        this.sqlite.exec(TEMPORAL_INDEX_MIGRATION);
        this.sqlite.exec(TIME_CLUES_MIGRATION);
        this.sqlite.exec(TEAM_TIME_CLUES_MIGRATION);
        // Migration: date spans (10月12日至10月14日) carry an inclusive end day.
        try {
            this.sqlite.exec('ALTER TABLE message_time_clues ADD COLUMN end_date TEXT');
        } catch {}
        // Migration: clues the user dismissed stay indexed but never surface again.
        try {
            this.sqlite.exec('ALTER TABLE message_time_clues ADD COLUMN ignored INTEGER NOT NULL DEFAULT 0');
        } catch {}
        try {
            this.sqlite.exec("ALTER TABLE chat_threads ADD COLUMN reasoning_effort TEXT DEFAULT 'medium'");
        } catch {}
        // Migration: per-thread Fast mode (priority service tier)
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN fast_mode INTEGER');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN prompt_app_id TEXT REFERENCES prompt_apps(id) ON DELETE SET NULL');
        } catch {}
        // Migration: Add tools and reasoning_effort columns to prompt_apps
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN tools TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN reasoning_effort TEXT');
        } catch {}
        // Migration: Add expects_image_result column to prompt_apps
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN expects_image_result INTEGER NOT NULL DEFAULT 0');
        } catch {}
        // Migration: Add is_incognito column to prompt_apps
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN is_incognito INTEGER NOT NULL DEFAULT 0');
        } catch {}
        // Migration: Add shortcut column to prompt_apps for global hotkey
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN shortcut TEXT');
        } catch {}
        // Migration: Add window size and font size columns to prompt_apps
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN window_width INTEGER');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN window_height INTEGER');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE prompt_apps ADD COLUMN font_size INTEGER');
        } catch {}
        // Migration: Add tools column to chat_threads
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN tools TEXT');
        } catch {}
        // Migration: Add is_favorited column to chat_threads
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN is_favorited INTEGER DEFAULT 0');
        } catch {}
        // Migration: Add is_incognito column to chat_threads
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN is_incognito INTEGER DEFAULT 0');
        } catch {}
        // Migration: Add pinned favorites columns to chat_threads
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN is_favorite_pinned INTEGER DEFAULT 0');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN favorite_pinned_order INTEGER');
        } catch {}
        // Independent from favorites/project-card stars: three stable slots for
        // cross-project shortcuts in the project sidebar.
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN sidebar_pin_slot INTEGER');
        } catch {}
        // Migration: Add enable_artifacts column to chat_threads
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN enable_artifacts INTEGER DEFAULT 0');
        } catch {}
        // Migration: Add workspace_id column to chat_threads
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL');
        } catch {}
        // Migration: Add artifact_workspace_id column to chat_threads for dedicated artifact workspaces
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN artifact_workspace_id TEXT REFERENCES workspaces(id) ON DELETE SET NULL');
        } catch {}
        // Migration: Add skill_ids column to chat_threads for Claude Skills support
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN skill_ids TEXT');
        } catch {}
        // Migration: Add tools_compact_view column to chat_threads for tool selector view preference
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN tools_compact_view INTEGER');
        } catch {}
        // Migration: Add parent_thread_id for thread lineage tracking
        try {
            this.sqlite.exec('ALTER TABLE chat_threads ADD COLUMN parent_thread_id TEXT');
        } catch {}
        // Migration: Create preview_servers table for artifact workspace live preview
        try {
            this.sqlite.exec(`
                CREATE TABLE IF NOT EXISTS preview_servers (
                    id TEXT PRIMARY KEY,
                    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
                    port INTEGER NOT NULL,
                    project_type TEXT NOT NULL,
                    command TEXT NOT NULL,
                    pid INTEGER,
                    status TEXT NOT NULL DEFAULT 'stopped',
                    last_error TEXT,
                    created_at TEXT NOT NULL,
                    updated_at TEXT NOT NULL
                )
            `);
        } catch {}
        // Migration: Add worktree support columns to workspaces table
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN is_worktree INTEGER NOT NULL DEFAULT 0');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN parent_workspace_id TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN worktree_branch TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN auto_worktree INTEGER NOT NULL DEFAULT 0');
        } catch {}
        // Migration: Add custom base branch for auto-created worktrees
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN auto_worktree_base_branch TEXT');
        } catch {}
        // Migration: Add PR tracking columns to workspaces for GitHub workflow integration
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN pr_number INTEGER');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN pr_url TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN pr_state TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN pr_base_branch TEXT');
        } catch {}
        // Migration: Add is_session column to workspaces (Codex-style per-chat session workspaces)
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN is_session INTEGER NOT NULL DEFAULT 0');
        } catch {}
        // Migration: Remove CHECK constraint from providers.type to allow any provider type
        // This replaces the old deepseek/copilot specific migrations. It copies
        // the table with its first columns only, so it goes before every column
        // added below.
        this.migrateProvidersTableRemoveTypeConstraint();
        // Migration: Add api_version column to providers for Azure OpenAI
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN api_version TEXT');
        } catch {}
        // Migration: Add is_response_api column to providers for Azure OpenAI Responses API
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN is_response_api INTEGER DEFAULT 0');
        } catch {}
        // Migration: Add ACP (Agent Communication Protocol) provider columns
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_command TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_args TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_mcp_server_ids TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_auth_method_id TEXT');
        } catch {}
        // Migration: Add acp_api_provider_id column for ACP providers using external API provider
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_api_provider_id TEXT');
        } catch {}
        // Migration: Add acp_model_mapping column for ACP model mapping configuration
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_model_mapping TEXT');
        } catch {}
        // Migration: Add use_max_completion_tokens column for custom providers using newer OpenAI models
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN use_max_completion_tokens INTEGER DEFAULT 0');
        } catch {}
        // Migration: Add api_format column for custom providers to support different API protocols
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN api_format TEXT');
            // Migrate existing custom providers: isResponseAPI=1 → 'openai-responses', else → 'openai-chat'
            this.sqlite.exec(
                "UPDATE providers SET api_format = CASE WHEN is_response_api = 1 THEN 'openai-responses' ELSE 'openai-chat' END WHERE type = 'custom' AND api_format IS NULL"
            );
        } catch {}

        // Migration: Add custom_headers column for custom providers
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN custom_headers TEXT');
        } catch {}
        // Migration: Add copilot_account_id column for multi-account GitHub Copilot support
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN copilot_account_id TEXT');
        } catch {}
        // Migration: Add icon column for custom provider icon selection (@lobehub/icons id)
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN icon TEXT');
        } catch {}
        // Migration: per-model API keys (provider-key-routes.ts; alma-releases#894)
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN key_routes TEXT');
        } catch {}
        // Migration: an ACP agent's own environment variables (acpUserEnv in acp-launch.ts)
        try {
            this.sqlite.exec('ALTER TABLE providers ADD COLUMN acp_env TEXT');
        } catch {}
        // Migration: Add install_url column to plugins table for update checks
        try {
            this.sqlite.exec('ALTER TABLE plugins ADD COLUMN install_url TEXT');
        } catch {
            // Column may already exist
        }

        // Migration: Recreate plugin_permissions table with new schema (TEXT id, created_at, updated_at)
        try {
            // Check if table exists with old schema (INTEGER id, no created_at)
            const tableInfo = this.sqlite.prepare('PRAGMA table_info(plugin_permissions)').all() as { name: string }[];
            const hasCreatedAt = tableInfo.some(col => col.name === 'created_at');

            if (tableInfo.length > 0 && !hasCreatedAt) {
                // Drop old table and recreate with new schema
                this.sqlite.exec('DROP TABLE IF EXISTS plugin_permissions');
                this.sqlite.exec(`
                    CREATE TABLE IF NOT EXISTS plugin_permissions (
                        id TEXT PRIMARY KEY,
                        plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
                        permission TEXT NOT NULL,
                        status TEXT NOT NULL DEFAULT 'pending',
                        granted_at TEXT,
                        created_at TEXT NOT NULL,
                        updated_at TEXT NOT NULL,
                        UNIQUE(plugin_id, permission)
                    )
                `);
                console.log('Migrated plugin_permissions table to new schema');
            }
        } catch (e) {
            console.error('Error migrating plugin_permissions table:', e);
        }
        // Migration: Add cache_write_input_tokens column to usage_records for tracking cache write tokens
        try {
            this.sqlite.exec('ALTER TABLE usage_records ADD COLUMN cache_write_input_tokens INTEGER DEFAULT 0');
        } catch {}

        // Create indexes that depend on migrated columns
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_threads_prompt_app_id ON chat_threads(prompt_app_id)');
        } catch {}
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_threads_workspace_id ON chat_threads(workspace_id)');
        } catch {}
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_threads_artifact_workspace_id ON chat_threads(artifact_workspace_id)');
        } catch {}
        try {
            this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_preview_servers_workspace_id ON preview_servers(workspace_id)');
        } catch {}

        // Create FTS5 virtual table for full-text search on messages
        this.createFtsTable();

        // Custom image services may submit a task first and require status polling.
        try {
            this.sqlite.exec("ALTER TABLE providers ADD COLUMN image_generation_mode TEXT DEFAULT 'sync'");
        } catch {}

        // Migration: move only the old/implicit built-in AiHubMix endpoint to
        // the accessible backup domain. Preserve user-supplied proxy URLs.
        this.migrateAihubmixBackupDomain();

        // Migration: Fix duplicate predefined providers
        // This handles the bug where modifying baseURL caused new providers to be created
        this.migrateDuplicatePredefinedProviders();

        // Migration: Add available_models column and migrate data from provider_models_cache
        this.migrateProviderAvailableModels();

        // Migration: Convert models from StoredProviderModel[] to string[] (just IDs)
        this.migrateProviderModelsToIds();

        // Migration: Remove foreign key constraint from mcp_oauth_tokens table
        // Servers can come from config file (not just database), so we can't enforce referential integrity
        this.migrateMCPOAuthTokensRemoveForeignKey();

        // Migration: Rename 'capabilities' to 'capabilityOverrides' in availableModels
        // This clarifies that it stores user overrides, not full auto-detected capabilities
        this.migrateCapabilitiesToCapabilityOverrides();

        // Migration: Drop imageOutput that a bare "imagen" substring put on text models
        this.migrateUnboundedImagenImageOutput();

        // Migration: splice out the "（无输出）" bubbles background runs posted
        this.migrateRemoveNoOutputNotices();

        // Migration: Add harness columns to agent_missions
        try {
            this.sqlite.exec('ALTER TABLE agent_missions ADD COLUMN harness_mode TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE agent_missions ADD COLUMN spec_artifact_path TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE agent_missions ADD COLUMN max_iterations INTEGER');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE agent_missions ADD COLUMN current_phase TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE agent_missions ADD COLUMN current_sprint_id TEXT');
        } catch {}
        // Migration: Add harness columns to agent_runs
        try {
            this.sqlite.exec('ALTER TABLE agent_runs ADD COLUMN harness_role TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE agent_runs ADD COLUMN sprint_id TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE agent_runs ADD COLUMN attempt_number INTEGER');
        } catch {}

        // Migration: Add agent_id column to mission_sprints for managed agent routing
        try {
            this.sqlite.exec('ALTER TABLE mission_sprints ADD COLUMN agent_id TEXT');
        } catch {}

        // Migration: Add remote_host_id to workspaces for SSH remote projects
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN remote_host_id TEXT');
        } catch {}

        // Migration: Add pinned_references to workspaces (双链 project scope)
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN pinned_references TEXT');
        } catch {}
        // Migration: project card + config (project-as-resumable-work-scene)
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN project_card TEXT');
        } catch {}
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN project_config TEXT');
        } catch {}
        // Migration: archived projects (removed from the sidebar, threads kept hidden)
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN archived_at TEXT');
        } catch {} // column already exists
        // Migration: user-picked project icon (emoji)
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN icon TEXT');
        } catch {} // column already exists
        // Migration: a project's additional folders (JSON array, projectFolders.ts)
        try {
            this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN additional_paths TEXT');
        } catch {} // column already exists
        // Migration: per-mailbox new-mail notification (on unless turned off)
        try {
            this.sqlite.exec('ALTER TABLE email_accounts ADD COLUMN notify INTEGER NOT NULL DEFAULT 1');
        } catch {} // column already exists
        // Migration: a chat that /continue attached to a desktop thread (channel-continue.ts)
        try {
            this.sqlite.exec('ALTER TABLE channel_mappings ADD COLUMN attached INTEGER NOT NULL DEFAULT 0');
        } catch {} // column already exists
        // Migration: the order the user arranged the bots in (null = never arranged)
        try {
            this.sqlite.exec('ALTER TABLE bots ADD COLUMN sort_order INTEGER');
        } catch {} // column already exists
    }

    private migrateProvidersTableRemoveTypeConstraint(): void {
        if (!this.sqlite) return;

        try {
            // Check if migration is needed by trying to insert a test provider with an arbitrary type
            // If CHECK constraint exists, this will fail
            const testStmt = this.sqlite.prepare(`
                INSERT INTO providers (id, name, type, api_key, models, enabled, created_at, updated_at)
                VALUES ('__type_constraint_test__', 'test', '__test_type__', '', '[]', 0, '', '')
            `);

            // The probe row never commits: the Go server may already be
            // reading providers (it migrates the database before Node, G18b).
            this.sqlite.exec('BEGIN');
            try {
                testStmt.run();
                // If successful, delete the test row and return - no CHECK constraint exists
                this.sqlite.prepare(`DELETE FROM providers WHERE id = '__type_constraint_test__'`).run();
                this.sqlite.exec('COMMIT');
                return;
            } catch (e: unknown) {
                this.sqlite.exec('ROLLBACK');
                // Check constraint failed - need to migrate to remove it
                if (e instanceof Error && e.message.includes('CHECK constraint failed')) {
                    console.log('Migrating providers table to remove type CHECK constraint...');
                } else {
                    throw e;
                }
            }

            // SQLite doesn't support ALTER CHECK, so we need to recreate the table without the constraint
            this.sqlite.exec('BEGIN TRANSACTION');

            try {
                // 1. Create new table without CHECK constraint on type
                this.sqlite.exec(`
                    CREATE TABLE providers_new (
                        id TEXT PRIMARY KEY,
                        name TEXT NOT NULL,
                        type TEXT NOT NULL,
                        api_key TEXT NOT NULL,
                        models TEXT NOT NULL,
                        base_url TEXT,
                        enabled BOOLEAN NOT NULL DEFAULT 1,
                        created_at TEXT NOT NULL,
                        updated_at TEXT NOT NULL
                    )
                `);

                // 2. Copy data from old table
                this.sqlite.exec(`
                    INSERT INTO providers_new (id, name, type, api_key, models, base_url, enabled, created_at, updated_at)
                    SELECT id, name, type, api_key, models, base_url, enabled, created_at, updated_at FROM providers
                `);

                // 3. Drop old table
                this.sqlite.exec('DROP TABLE providers');

                // 4. Rename new table
                this.sqlite.exec('ALTER TABLE providers_new RENAME TO providers');

                // 5. Recreate indexes
                this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_providers_type ON providers(type)');
                this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_providers_enabled ON providers(enabled)');

                this.sqlite.exec('COMMIT');
                console.log('Successfully removed type CHECK constraint from providers table');
            } catch (e) {
                this.sqlite.exec('ROLLBACK');
                throw e;
            }
        } catch (e) {
            console.error('Error during providers table migration to remove type constraint:', e);
        }
    }

    /**
     * Patches NULL metadata/updated_at left by an old cron bug, for one rowid
     * range. (It also stands in for removing NOT NULL from
     * chat_messages.metadata: the NULLs are patched, and every INSERT provides
     * metadata.) Both columns sit after the large `message` column and have no
     * index, so a whole-table pass walked every row's overflow chain: 1.86 s
     * measured on a 900 MB profile, before the first window. The server walks
     * it once per database (fixNullMessageFieldsOnce); this is its main-thread fallback.
     */
    fixNullMessageFieldsInRange(afterRowid: number, upToRowid: number): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        const a = this.sqlite
            .prepare("UPDATE chat_messages SET metadata = '{}' WHERE rowid > ? AND rowid <= ? AND metadata IS NULL")
            .run(afterRowid, upToRowid);
        const b = this.sqlite
            .prepare('UPDATE chat_messages SET updated_at = created_at WHERE rowid > ? AND rowid <= ? AND updated_at IS NULL')
            .run(afterRowid, upToRowid);
        return a.changes + b.changes;
    }

    private hasMigrationRun(migrationName: string): boolean {
        if (!this.sqlite) return false;
        try {
            const result = this.sqlite.prepare('SELECT 1 FROM migrations WHERE name = ?').get(migrationName);
            return !!result;
        } catch {
            return false;
        }
    }

    private migrateAihubmixBackupDomain(): void {
        if (!this.sqlite) return;

        const MIGRATION_NAME = 'aihubmix_backup_domain_v1';
        if (this.hasMigrationRun(MIGRATION_NAME)) return;

        try {
            const candidates = this.sqlite.prepare("SELECT id, base_url FROM providers WHERE type = 'aihubmix'").all() as {
                id: string;
                base_url: string | null;
            }[];
            const update = this.sqlite.prepare('UPDATE providers SET base_url = ? WHERE id = ?');
            let migratedCount = 0;
            for (const candidate of candidates) {
                if (!isLegacyAihubmixBaseURL(candidate.base_url)) continue;
                migratedCount += update.run(AIHUBMIX_OPENAI_BASE_URL, candidate.id).changes;
            }
            if (migratedCount > 0) {
                console.log(`Migrated ${migratedCount} AiHubMix provider(s) to the backup request domain`);
            }
            this.markMigrationComplete(MIGRATION_NAME);
        } catch (error) {
            console.error('Error migrating AiHubMix request domain:', error);
        }
    }

    /** Splice out the "（无输出）" bubbles background runs used to post (see noOutputCleanup). */
    private migrateRemoveNoOutputNotices(): void {
        if (!this.sqlite) return;
        // v2: the sentinel also matches a bracket with a stray token in it
        // ("(no output京)"), so run the cleanup once more.
        const MIGRATION_NAME = 'remove_no_output_notices_v2';
        if (this.hasMigrationRun(MIGRATION_NAME)) return;
        try {
            const { removed, threads } = removeNoOutputNotices(this.sqlite, id => {
                this.deleteFtsForMessage(id);
                this.deleteReferenceLinksForMessage(id);
            });
            if (removed > 0) console.log(`Removed ${removed} empty "(no output)" notice(s) from ${threads} thread(s)`);
            this.markMigrationComplete(MIGRATION_NAME);
        } catch (error) {
            console.error('Error removing no-output notices:', error);
        }
    }

    private markMigrationComplete(migrationName: string): void {
        if (!this.sqlite) return;
        try {
            this.sqlite.prepare('INSERT OR REPLACE INTO migrations (name, executed_at) VALUES (?, ?)').run(migrationName, new Date().toISOString());
        } catch (e) {
            console.error(`Failed to mark migration ${migrationName} as complete:`, e);
        }
    }

    private migrateDuplicatePredefinedProviders(): void {
        if (!this.sqlite) return;

        const MIGRATION_NAME = 'duplicate_predefined_providers_v1';

        // Skip if migration has already been run
        if (this.hasMigrationRun(MIGRATION_NAME)) {
            return;
        }

        const PREDEFINED_PROVIDER_IDS = ['openai', 'anthropic', 'gemini', 'openrouter'];

        for (const predefinedId of PREDEFINED_PROVIDER_IDS) {
            try {
                // For most types, match by type. For google/gemini, match type='google'
                const typeToMatch = predefinedId === 'gemini' ? 'google' : predefinedId;

                // Find all providers of this type
                const allProvidersOfType = this.sqlite.prepare('SELECT * FROM providers WHERE type = ? ORDER BY created_at ASC').all(typeToMatch) as any[];

                // Only run migration if there are duplicates (more than 1 provider of same type)
                // If there's only 1 provider, no migration needed - user's data should not be touched
                if (allProvidersOfType.length <= 1) {
                    continue;
                }

                console.log(`Found ${allProvidersOfType.length} duplicate providers of type ${typeToMatch}, cleaning up...`);

                // Check if predefined provider with correct ID exists
                const correctProvider = allProvidersOfType.find((p: any) => p.id === predefinedId);

                if (correctProvider) {
                    // Provider with correct ID already exists
                    // Delete all other duplicates of the same type
                    for (const dup of allProvidersOfType) {
                        if (dup.id === predefinedId) continue;

                        // If duplicate has better config (apiKey set), merge it first
                        // Note: Don't overwrite enabled state - preserve the correct provider's enabled state
                        // or keep enabled if either provider was enabled (to not lose user intent)
                        if (dup.api_key && !correctProvider.api_key) {
                            const shouldBeEnabled = correctProvider.enabled || dup.enabled ? 1 : 0;
                            this.sqlite
                                .prepare('UPDATE providers SET api_key = ?, base_url = ?, models = ?, enabled = ? WHERE id = ?')
                                .run(dup.api_key, dup.base_url, dup.models, shouldBeEnabled, predefinedId);
                            console.log(`Merged config from duplicate ${dup.id} into ${predefinedId}`);
                        }

                        // Delete the duplicate
                        this.sqlite.prepare('DELETE FROM providers WHERE id = ?').run(dup.id);
                        console.log(`Deleted duplicate provider ${dup.id} (type: ${typeToMatch})`);
                    }
                } else {
                    // No provider with correct ID exists, need to rename one
                    // Find the best candidate: prefer one with apiKey set, otherwise use the oldest
                    const candidateWithApiKey = allProvidersOfType.find((p: any) => p.api_key);
                    const canonicalProvider = candidateWithApiKey || allProvidersOfType[0];

                    // Update the canonical provider to have the correct predefined ID
                    this.sqlite.prepare('UPDATE providers SET id = ? WHERE id = ?').run(predefinedId, canonicalProvider.id);

                    console.log(`Migrated provider ${canonicalProvider.id} -> ${predefinedId}`);

                    // Delete any remaining duplicates
                    for (const dup of allProvidersOfType) {
                        if (dup.id === canonicalProvider.id) continue;

                        // If duplicate has apiKey and canonical doesn't, merge the config
                        // Note: Don't overwrite enabled state - keep enabled if either provider was enabled
                        if (dup.api_key) {
                            const canonical = this.sqlite.prepare('SELECT * FROM providers WHERE id = ?').get(predefinedId) as any;

                            if (!canonical.api_key) {
                                const shouldBeEnabled = canonical.enabled || dup.enabled ? 1 : 0;
                                this.sqlite
                                    .prepare('UPDATE providers SET api_key = ?, base_url = ?, models = ?, enabled = ? WHERE id = ?')
                                    .run(dup.api_key, dup.base_url, dup.models, shouldBeEnabled, predefinedId);
                                console.log(`Merged config from duplicate ${dup.id} into ${predefinedId}`);
                            }
                        }

                        // Delete the duplicate
                        this.sqlite.prepare('DELETE FROM providers WHERE id = ?').run(dup.id);
                        console.log(`Deleted duplicate provider ${dup.id} (type: ${typeToMatch})`);
                    }
                }
            } catch (err) {
                console.error(`Error migrating provider ${predefinedId}:`, err);
            }
        }

        // Mark migration as complete so it doesn't run again on next startup
        this.markMigrationComplete(MIGRATION_NAME);
    }

    /**
     * Migration: Add available_models column to providers table and migrate data from provider_models_cache.
     *
     * This migration handles:
     * 1. Adding the available_models column if it doesn't exist
     * 2. Migrating cached models from provider_models_cache to providers.available_models
     * 3. Ensuring enabled models (models column) are included in available_models
     * 4. Preserving manual model entries by not overwriting them
     */
    private migrateProviderAvailableModels(): void {
        if (!this.sqlite) return;

        try {
            // Step 1: Add available_models column if it doesn't exist
            try {
                this.sqlite.exec("ALTER TABLE providers ADD COLUMN available_models TEXT NOT NULL DEFAULT '[]'");
                console.log('Added available_models column to providers table');
            } catch (e) {
                // Column already exists, which is fine
            }

            // Step 2: Check if we need to migrate data from provider_models_cache
            // Only migrate if available_models is empty for any provider
            const allProviders = this.sqlite.prepare('SELECT * FROM providers').all() as any[];

            for (const provider of allProviders) {
                try {
                    // Parse current available_models
                    let currentAvailableModels: StoredProviderModel[] = [];
                    try {
                        currentAvailableModels = JSON.parse(provider.available_models || '[]');
                    } catch {
                        currentAvailableModels = [];
                    }

                    // Parse enabled models (old format may have 'capabilities' field)

                    let enabledModels: any[] = [];
                    try {
                        enabledModels = JSON.parse(provider.models || '[]');
                    } catch {
                        enabledModels = [];
                    }
                    // `models` holds plain ids since migrateProviderModelsToIds; only rows from
                    // before it hold objects. Reading an id string as an object wrote an
                    // id-less `{ isManual: true }` entry, which crashed GET /api/providers.
                    enabledModels = (Array.isArray(enabledModels) ? enabledModels : [])
                        .map(m => (typeof m === 'string' ? { id: m } : m))
                        .filter(m => typeof m?.id === 'string' && m.id.length > 0);

                    // If available_models is already populated, only ensure enabled models are included
                    if (currentAvailableModels.length > 0) {
                        // Drop the id-less entries that bug left behind.
                        const validAvailableModels = currentAvailableModels.filter(m => typeof m?.id === 'string' && m.id.length > 0);
                        let updated = validAvailableModels.length !== currentAvailableModels.length;
                        currentAvailableModels = validAvailableModels;
                        // Ensure all enabled models are in available_models
                        const availableModelIds = new Set(currentAvailableModels.map(m => m.id));

                        for (const enabledModel of enabledModels) {
                            if (!availableModelIds.has(enabledModel.id)) {
                                // Add enabled model to available_models (mark as manual since it was manually enabled)
                                // Note: old format used 'capabilities', new format uses 'capabilityOverrides'
                                currentAvailableModels.push({
                                    id: enabledModel.id,
                                    name: enabledModel.name || enabledModel.id,
                                    capabilityOverrides: enabledModel.capabilities || enabledModel.capabilityOverrides,
                                    isManual: true,
                                });
                                updated = true;
                                console.log(`Added missing enabled model ${enabledModel.id} to available_models for provider ${provider.id}`);
                            }
                        }

                        if (updated) {
                            this.sqlite
                                .prepare('UPDATE providers SET available_models = ? WHERE id = ?')
                                .run(JSON.stringify(currentAvailableModels), provider.id);
                        }
                        continue;
                    }

                    // Step 3: Try to migrate from provider_models_cache
                    const cachedModels = this.sqlite
                        .prepare('SELECT * FROM provider_models_cache WHERE provider_id = ? ORDER BY fetched_at DESC LIMIT 1')
                        .get(provider.id) as any;

                    let migratedModels: StoredProviderModel[] = [];

                    if (cachedModels) {
                        try {
                            migratedModels = JSON.parse(cachedModels.models || '[]');
                            console.log(`Migrated ${migratedModels.length} models from cache for provider ${provider.id}`);
                        } catch {
                            migratedModels = [];
                        }
                    }

                    // Step 4: Ensure all enabled models are included in available_models
                    const migratedModelIds = new Set(migratedModels.map(m => m.id));

                    for (const enabledModel of enabledModels) {
                        if (!migratedModelIds.has(enabledModel.id)) {
                            // Add enabled model to available_models (mark as manual since it was manually enabled before migration)
                            // Note: old format used 'capabilities', new format uses 'capabilityOverrides'
                            migratedModels.push({
                                id: enabledModel.id,
                                name: enabledModel.name || enabledModel.id,
                                capabilityOverrides: enabledModel.capabilities || enabledModel.capabilityOverrides,
                                isManual: true,
                            });
                            console.log(`Added enabled model ${enabledModel.id} as manual model for provider ${provider.id}`);
                        }
                    }

                    // Step 5: Save migrated models to available_models column
                    if (migratedModels.length > 0) {
                        this.sqlite.prepare('UPDATE providers SET available_models = ? WHERE id = ?').run(JSON.stringify(migratedModels), provider.id);
                        console.log(`Saved ${migratedModels.length} available models for provider ${provider.id}`);
                    }
                } catch (err) {
                    console.error(`Error migrating available_models for provider ${provider.id}:`, err);
                }
            }

            console.log('Provider available_models migration completed');
        } catch (err) {
            console.error('Error during provider available_models migration:', err);
        }
    }

    /**
     * Migration: Convert models field from StoredProviderModel[] to string[] (just IDs).
     *
     * This migration changes the models field to only store model IDs, making availableModels
     * the single source of truth for model data and capabilities.
     *
     * Old format: [{ id: "model-1", name: "Model 1", capabilities: {...} }, ...]
     * New format: ["model-1", "model-2", ...]
     */
    private migrateProviderModelsToIds(): void {
        if (!this.sqlite) return;

        // v2: also collapses lists saved mixed (objects + IDs) after v1 had run.
        const MIGRATION_NAME = 'provider_models_to_ids_v2';

        // Skip if migration has already been run
        if (this.hasMigrationRun(MIGRATION_NAME)) {
            return;
        }

        try {
            const allProviders = this.sqlite.prepare('SELECT id, models, available_models FROM providers').all() as any[];

            for (const provider of allProviders) {
                try {
                    // Parse current models
                    let models: any[] = [];
                    try {
                        models = JSON.parse(provider.models || '[]');
                    } catch {
                        models = [];
                    }

                    // Extract model IDs from objects. Lists written mixed (objects and IDs,
                    // possibly the same model twice) are collapsed too, not just all-object ones.
                    const modelIds = normalizeEnabledModelIds(models);
                    if (models.length === modelIds.length && models.every(m => typeof m === 'string')) {
                        // Already migrated or empty, skip
                        continue;
                    }

                    // Parse availableModels to merge capabilities from old models format
                    let availableModels: StoredProviderModel[] = [];
                    try {
                        availableModels = JSON.parse(provider.available_models || '[]');
                    } catch {
                        availableModels = [];
                    }

                    // Ensure any model-specific data (capabilities, providerOptions) from old models
                    // is merged into availableModels before we lose it
                    const availableModelMap = new Map(availableModels.map(m => [m.id, m]));
                    let availableModelsUpdated = false;

                    for (const oldModel of models) {
                        if (typeof oldModel !== 'object' || !oldModel.id) continue;

                        const existing = availableModelMap.get(oldModel.id);
                        if (existing) {
                            // Merge capabilityOverrides and providerOptions from old models format
                            if (oldModel.capabilities && Object.keys(oldModel.capabilities).length > 0) {
                                existing.capabilityOverrides = { ...existing.capabilityOverrides, ...oldModel.capabilities };
                                availableModelsUpdated = true;
                            }
                            if (oldModel.providerOptions && Object.keys(oldModel.providerOptions).length > 0) {
                                existing.providerOptions = { ...existing.providerOptions, ...oldModel.providerOptions };
                                availableModelsUpdated = true;
                            }
                        } else {
                            // Model exists in models but not in availableModels, add it
                            availableModels.push({
                                id: oldModel.id,
                                name: oldModel.name || oldModel.id,
                                capabilityOverrides: oldModel.capabilities,
                                providerOptions: oldModel.providerOptions,
                                isManual: true,
                            });
                            availableModelsUpdated = true;
                        }
                    }

                    // Update the provider with new models format (string[]) and potentially updated availableModels
                    if (availableModelsUpdated) {
                        this.sqlite
                            .prepare('UPDATE providers SET models = ?, available_models = ? WHERE id = ?')
                            .run(JSON.stringify(modelIds), JSON.stringify(availableModels), provider.id);
                    } else {
                        this.sqlite.prepare('UPDATE providers SET models = ? WHERE id = ?').run(JSON.stringify(modelIds), provider.id);
                    }

                    console.log(`Migrated provider ${provider.id}: models converted from ${models.length} objects to ${modelIds.length} IDs`);
                } catch (err) {
                    console.error(`Error migrating models for provider ${provider.id}:`, err);
                }
            }

            // Mark migration as complete
            this.markMigrationComplete(MIGRATION_NAME);
            console.log('Provider models to IDs migration completed');
        } catch (err) {
            console.error('Error during provider models to IDs migration:', err);
        }
    }

    /**
     * Migration: Remove foreign key constraint from mcp_oauth_tokens table.
     * Servers can come from config file (not just database), so we can't enforce referential integrity.
     */
    private migrateMCPOAuthTokensRemoveForeignKey(): void {
        if (!this.sqlite) return;

        const MIGRATION_NAME = 'mcp_oauth_tokens_remove_fk_v1';

        // Skip if migration has already been run
        if (this.hasMigrationRun(MIGRATION_NAME)) {
            return;
        }

        try {
            // Check if the table exists
            const tableExists = this.sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='mcp_oauth_tokens'").get();

            if (!tableExists) {
                // Table doesn't exist yet - it will be created without FK by initializeDatabase
                this.markMigrationComplete(MIGRATION_NAME);
                return;
            }

            // Check if the table has a foreign key constraint
            const tableInfo = this.sqlite.prepare("SELECT sql FROM sqlite_master WHERE type='table' AND name='mcp_oauth_tokens'").get() as
                | { sql: string }
                | undefined;

            if (!tableInfo || !tableInfo.sql.includes('REFERENCES')) {
                // No foreign key constraint exists
                this.markMigrationComplete(MIGRATION_NAME);
                return;
            }

            console.log('Migrating mcp_oauth_tokens table to remove foreign key constraint...');

            this.sqlite.exec('BEGIN TRANSACTION');

            try {
                // 1. Create new table without FK constraint
                this.sqlite.exec(`
                    CREATE TABLE mcp_oauth_tokens_new (
                        id TEXT PRIMARY KEY,
                        server_id TEXT NOT NULL,
                        authorization_server_url TEXT,
                        resource_url TEXT,
                        client_id TEXT,
                        client_secret TEXT,
                        client_id_issued_at INTEGER,
                        client_secret_expires_at INTEGER,
                        access_token TEXT,
                        refresh_token TEXT,
                        token_type TEXT,
                        expires_at INTEGER,
                        scope TEXT,
                        code_verifier TEXT,
                        last_refresh_at TEXT,
                        last_error_at TEXT,
                        last_error TEXT,
                        created_at TEXT NOT NULL,
                        updated_at TEXT NOT NULL
                    )
                `);

                // 2. Copy data from old table
                this.sqlite.exec(`
                    INSERT INTO mcp_oauth_tokens_new
                    SELECT * FROM mcp_oauth_tokens
                `);

                // 3. Drop old table
                this.sqlite.exec('DROP TABLE mcp_oauth_tokens');

                // 4. Rename new table
                this.sqlite.exec('ALTER TABLE mcp_oauth_tokens_new RENAME TO mcp_oauth_tokens');

                // 5. Recreate index
                this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_mcp_oauth_tokens_server_id ON mcp_oauth_tokens(server_id)');

                this.sqlite.exec('COMMIT');

                this.markMigrationComplete(MIGRATION_NAME);
                console.log('Successfully removed foreign key constraint from mcp_oauth_tokens table');
            } catch (e) {
                this.sqlite.exec('ROLLBACK');
                throw e;
            }
        } catch (e) {
            console.error('Error during mcp_oauth_tokens foreign key migration:', e);
        }
    }

    /**
     * Migration: Rename 'capabilities' to 'capabilityOverrides' in availableModels JSON.
     *
     * This clarifies that availableModels[].capabilityOverrides stores USER customizations only,
     * not the full auto-detected capabilities (which come from model_capabilities_cache).
     */
    private migrateCapabilitiesToCapabilityOverrides(): void {
        if (!this.sqlite) return;

        const MIGRATION_NAME = 'capabilities_to_capability_overrides_v1';

        // Skip if migration has already been run
        if (this.hasMigrationRun(MIGRATION_NAME)) {
            return;
        }

        try {
            const allProviders = this.sqlite.prepare('SELECT id, available_models FROM providers').all() as any[];

            for (const provider of allProviders) {
                try {
                    let availableModels: any[] = [];
                    try {
                        availableModels = JSON.parse(provider.available_models || '[]');
                    } catch {
                        availableModels = [];
                    }

                    if (availableModels.length === 0) continue;

                    // Check if any model has the old 'capabilities' field
                    let needsUpdate = false;
                    for (const model of availableModels) {
                        if (model.capabilities !== undefined) {
                            // Rename capabilities to capabilityOverrides
                            model.capabilityOverrides = model.capabilities;
                            delete model.capabilities;
                            needsUpdate = true;
                        }
                    }

                    if (needsUpdate) {
                        this.sqlite.prepare('UPDATE providers SET available_models = ? WHERE id = ?').run(JSON.stringify(availableModels), provider.id);
                        console.log(`Migrated provider ${provider.id}: renamed capabilities to capabilityOverrides`);
                    }
                } catch (err) {
                    console.error(`Error migrating capabilities for provider ${provider.id}:`, err);
                }
            }

            this.markMigrationComplete(MIGRATION_NAME);
            console.log('Capabilities to capabilityOverrides migration completed');
        } catch (err) {
            console.error('Error during capabilities to capabilityOverrides migration:', err);
        }
    }

    /**
     * Migration: drop the `imageOutput: true` that the old name guess saved on
     * models whose id merely contains the letters "imagen" (`teamimagenai/qwen3`).
     * A fetch stores the guessed capabilities, so fixing the guess alone left
     * those models routing every chat message to image generation. Only the
     * auto-detected `capabilities` is touched; a user's own override stays.
     */
    private migrateUnboundedImagenImageOutput(): void {
        if (!this.sqlite) return;

        const MIGRATION_NAME = 'unbounded_imagen_image_output_v1';
        if (this.hasMigrationRun(MIGRATION_NAME)) return;

        try {
            const allProviders = this.sqlite.prepare('SELECT id, available_models FROM providers').all() as Array<{
                id: string;
                available_models: string | null;
            }>;
            for (const provider of allProviders) {
                let availableModels: StoredProviderModel[];
                try {
                    availableModels = JSON.parse(provider.available_models || '[]');
                } catch {
                    continue;
                }
                if (!Array.isArray(availableModels)) continue;

                let needsUpdate = false;
                for (const model of availableModels) {
                    if (
                        model?.capabilities?.imageOutput === true &&
                        typeof model.id === 'string' &&
                        /imagen/i.test(model.id) &&
                        !isImageModelForPicker(model.id)
                    ) {
                        delete model.capabilities.imageOutput;
                        needsUpdate = true;
                    }
                }
                if (needsUpdate) {
                    this.sqlite.prepare('UPDATE providers SET available_models = ? WHERE id = ?').run(JSON.stringify(availableModels), provider.id);
                    console.log(`Migrated provider ${provider.id}: cleared imageOutput guessed from an "imagen" substring`);
                }
            }
            this.markMigrationComplete(MIGRATION_NAME);
        } catch (err) {
            console.error('Error during unbounded imagen imageOutput migration:', err);
        }
    }

    /**
     * Create FTS5 virtual table for full-text search on messages.
     * The FTS table stores extracted text content from message parts for fast searching.
     *
     * Migration/compatibility notes:
     * - For new users: FTS table is created empty, no rebuild needed
     * - For existing users upgrading: FTS table is created, then populated from existing messages
     * - For already upgraded users: FTS table exists and is in sync, no action needed
     */
    private createFtsTable(): void {
        if (!this.sqlite) return;

        // FTS schema version - increment this to force a rebuild when schema/logic changes
        // v2: Initial FTS implementation
        // v3: Force rebuild to fix missing messages after v2 migration bug
        // v4: Remove contentless mode to support LIKE queries on content column
        // v5: Use trigram tokenizer for CJK language support with proper FTS5 MATCH performance
        // v6: Use jieba segmentation for Chinese text, switch back to default tokenizer
        const FTS_VERSION = 6;

        try {
            // Check if FTS table already exists and if we need to recreate it
            const tableExists = this.sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='messages_fts'").get();

            // Check FTS version first to determine if we need to drop and recreate
            let needsRecreate = false;
            if (tableExists) {
                this.sqlite.exec(`
                    CREATE TABLE IF NOT EXISTS fts_metadata (
                        key TEXT PRIMARY KEY,
                        value TEXT NOT NULL
                    )
                `);
                const versionRow = this.sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'version'").get() as { value: string } | undefined;
                const currentVersion = versionRow ? parseInt(versionRow.value, 10) : 0;
                // v6 changed to jieba segmentation, need to recreate
                if (currentVersion < 6) {
                    needsRecreate = true;
                    this.sqlite.exec('DROP TABLE IF EXISTS messages_fts');
                    this.ftsMapReadyCache = false;
                    this.ftsContentlessCache = false;
                    try {
                        this.sqlite.prepare("DELETE FROM fts_metadata WHERE key IN ('fts_map_v1', 'messages_fts_contentless')").run();
                        this.sqlite.exec('DELETE FROM messages_fts_map');
                    } catch {}
                    console.log('Dropping old FTS table for recreation with jieba segmentation');
                }
            }

            const isNewTable = !tableExists || needsRecreate;

            // Create FTS5 virtual table with default tokenizer
            // Chinese text is pre-segmented using jieba before indexing
            this.sqlite.exec(`
                CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(
                    message_id UNINDEXED,
                    thread_id UNINDEXED,
                    content
                )
            `);

            // Create a simple key-value table to track FTS version
            this.sqlite.exec(`
                CREATE TABLE IF NOT EXISTS fts_metadata (
                    key TEXT PRIMARY KEY,
                    value TEXT NOT NULL
                )
            `);

            // Check current FTS version
            const versionRow = this.sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'version'").get() as { value: string } | undefined;
            const currentVersion = versionRow ? parseInt(versionRow.value, 10) : 0;

            // Rebuild if:
            // 1. This is a new FTS table and we have existing messages
            // 2. FTS version has changed (schema/logic update)
            const needsRebuild = isNewTable || currentVersion < FTS_VERSION;

            if (needsRebuild) {
                const messagesCount = this.sqlite.prepare('SELECT COUNT(*) as count FROM chat_messages').get() as { count: number };
                if (messagesCount.count > 0 || currentVersion < FTS_VERSION) {
                    console.log(`FTS rebuild needed: isNewTable=${isNewTable}, currentVersion=${currentVersion}, targetVersion=${FTS_VERSION}`);
                    this.rebuildFtsIndex();
                }

                // Update version
                this.sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('version', ?)").run(String(FTS_VERSION));
            }

            // Once: startup-recovery injections indexed before they were kept
            // out (extractTextFromMessageObject) leave the index. A rebuild
            // above already left them out.
            if (!this.sqlite.prepare("SELECT 1 FROM fts_metadata WHERE key = 'recovery_purged'").get()) {
                if (!needsRebuild) this.purgeRecoveryFromFts();
                this.sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('recovery_purged', '1')").run();
            }
        } catch (err) {
            console.error('Error creating FTS table:', err);
        }
    }

    /** Drops startup-recovery injections from the FTS index (see isRecoveryInjected). */
    purgeRecoveryFromFts(): number {
        if (!this.sqlite) return 0;
        const rows = this.sqlite
            .prepare(
                `SELECT id, message, metadata FROM chat_messages
                 WHERE metadata LIKE '%"source":"recovery"%' OR message LIKE '%[System: The app was restarted%'`
            )
            .all() as Array<{ id: string; message: string; metadata: string | null }>;
        let purged = 0;
        for (const row of rows) {
            try {
                if (!isRecoveryInjected(JSON.parse(row.message), row.metadata ? JSON.parse(row.metadata) : null)) continue;
            } catch {
                continue;
            }
            this.deleteFtsRowForMessage(row.id);
            purged++;
        }
        if (purged) console.log(`[FTS] removed ${purged} startup-recovery message(s) from the search index`);
        return purged;
    }

    /**
     * Rebuild the FTS index from all existing messages.
     */
    private rebuildFtsIndex(): void {
        if (!this.sqlite) return;

        try {
            // ID-probe first, then load one message at a time. Loading every
            // message JSON blob in a single .all() materialised the whole table
            // in the JS heap at once — the same pattern that OOMed the main
            // process in PM-135 (legacy image migration).
            const ids = this.sqlite.prepare('SELECT id, thread_id FROM chat_messages').all() as Array<{ id: string; thread_id: string }>;
            const getMessage = this.sqlite.prepare('SELECT message FROM chat_messages WHERE id = ?');
            const insertFts = this.sqlite.prepare('INSERT INTO messages_fts(message_id, thread_id, content) VALUES (?, ?, ?)');
            const mapReady = this.isFtsMapReady();
            const putMap = mapReady
                ? this.sqlite.prepare('INSERT OR REPLACE INTO messages_fts_map (message_id, thread_id, fts_rowid) VALUES (?, ?, ?)')
                : null;
            let indexedCount = 0;
            const tx = this.sqlite.transaction(() => {
                // Clear existing FTS data and keep messages_fts_map synchronized
                // so future rowid deletes cannot hit reassigned FTS5 rowids.
                if (!putMap && this.isFtsContentless()) {
                    this.sqlite!.exec('DROP TABLE IF EXISTS messages_fts');
                    this.sqlite!.exec(`
                        CREATE VIRTUAL TABLE messages_fts USING fts5(
                            message_id UNINDEXED,
                            thread_id UNINDEXED,
                            content
                        )
                    `);
                    this.ftsContentlessCache = false;
                    try {
                        this.sqlite!.prepare("DELETE FROM fts_metadata WHERE key = 'messages_fts_contentless'").run();
                    } catch {}
                } else {
                    this.sqlite!.exec('DELETE FROM messages_fts');
                }
                this.ftsRowids.clear();
                if (putMap) {
                    this.sqlite!.exec('DELETE FROM messages_fts_map');
                } else {
                    this.ftsMapReadyCache = false;
                    try {
                        this.sqlite!.prepare("DELETE FROM fts_metadata WHERE key = 'fts_map_v1'").run();
                    } catch {}
                }

                for (const { id, thread_id } of ids) {
                    const row = getMessage.get(id) as { message?: string } | undefined;
                    if (!row?.message) continue;
                    const content = this.extractTextFromMessageJson(row.message);
                    if (content) {
                        // Tokenize content for CJK support
                        const tokenizedContent = tokenizeForIndex(content);
                        const info = insertFts.run(id, thread_id, tokenizedContent);
                        const rowid = Number(info.lastInsertRowid);
                        this.rememberFtsRowid(id, rowid);
                        if (putMap && Number.isFinite(rowid) && rowid > 0) {
                            putMap.run(id, thread_id, rowid);
                        }
                        indexedCount++;
                    }
                }
            });

            tx.immediate();
            console.log(`FTS index rebuilt: ${indexedCount} indexed out of ${ids.length} total messages`);
        } catch (err) {
            console.error('Error rebuilding FTS index:', err);
        }
    }

    /**
     * Extract plain text from a message JSON string for FTS indexing.
     */
    private extractTextFromMessageJson(messageJson: string): string {
        try {
            return this.extractTextFromMessageObject(JSON.parse(messageJson));
        } catch {
            return '';
        }
    }

    /**
     * Extract plain text from an already-parsed message for FTS indexing.
     * Hot write paths must pass the object directly — serializing the message
     * just to re-parse it costs two O(payload) passes, which is multi-MB when
     * the message embeds base64 images.
     */
    private extractTextFromMessageObject(msg: unknown): string {
        const m = msg as { role?: unknown; parts?: unknown; content?: unknown } | null;
        // A startup-recovery injection is the server talking to the model:
        // nothing in it is the user's to find (search, hits, references).
        if (isRecoveryInjected(m)) return '';
        const segments =
            (Array.isArray(m?.parts) ? (m.parts as Array<{ type: string; text?: string }>) : undefined) ||
            (Array.isArray(m?.content) ? (m.content as Array<{ type: string; text?: string }>) : undefined);

        if (!segments) return '';

        return segments
            .map(part => {
                if (typeof part !== 'object' || part === null) return '';
                if (part.type === 'text' && typeof part.text === 'string') return part.text;
                return '';
            })
            .filter(Boolean)
            .join('\n');
    }

    /**
     * In-memory message_id → messages_fts.rowid cache (bounded).
     * messages_fts declares `message_id UNINDEXED`, so `DELETE ... WHERE message_id = ?`
     * linearly scans the entire FTS5 virtual table (~30-70 ms on 25k-40k rows).
     * When we know the rowid from a prior insert in this process, we verify it matches
     * `message_id` via an O(log N) PK lookup and delete by `rowid` instead.
     */
    private ftsRowids = new Map<string, number>();
    private static readonly FTS_ROWID_CACHE_MAX = 50_000;
    private ftsMapReadyCache: boolean | null = null;
    private ftsContentlessCache: boolean | null = null;
    private threadTitleFtsReadyCache: boolean | null = null;

    private isFtsMapReady(): boolean {
        if (this.ftsMapReadyCache === true) return true;
        if (!this.sqlite) return false;
        try {
            const row = this.sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'fts_map_v1'").get() as { value?: string } | undefined;
            if (row?.value === '1') {
                this.ftsMapReadyCache = true;
                return true;
            }
        } catch {}
        return false;
    }

    private isFtsContentless(): boolean {
        if (this.ftsContentlessCache === true) return true;
        if (!this.sqlite) return false;
        try {
            const row = this.sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'messages_fts_contentless'").get() as
                | { value?: string }
                | undefined;
            if (row?.value === '1') {
                this.ftsContentlessCache = true;
                return true;
            }
        } catch {}
        return false;
    }

    private isThreadTitleFtsReady(): boolean {
        if (process.env.ALMA_NO_THREAD_TITLE_FTS === '1') return false;
        if (this.threadTitleFtsReadyCache === true) return true;
        if (!this.sqlite) return false;
        try {
            const row = this.sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'threads_title_fts_trigram'").get() as
                | { value?: string }
                | undefined;
            if (row?.value === '1') {
                this.threadTitleFtsReadyCache = true;
                return true;
            }
        } catch {}
        return false;
    }

    private rememberFtsRowid(messageId: string, rowid: number, threadId?: string): void {
        if (!Number.isFinite(rowid) || rowid <= 0) return;
        if (this.ftsRowids.size >= DatabaseService.FTS_ROWID_CACHE_MAX && !this.ftsRowids.has(messageId)) {
            const oldest = this.ftsRowids.keys().next().value;
            if (oldest !== undefined) this.ftsRowids.delete(oldest);
        }
        this.ftsRowids.set(messageId, rowid);
        if (this.sqlite && threadId && this.isFtsMapReady()) {
            try {
                this.sqlite
                    .prepare('INSERT OR REPLACE INTO messages_fts_map (message_id, thread_id, fts_rowid) VALUES (?, ?, ?)')
                    .run(messageId, threadId, rowid);
            } catch {}
        }
    }

    private deleteFtsRowForMessage(messageId: string): void {
        if (!this.sqlite) return;
        if (this.isFtsContentless()) {
            this.ftsRowids.delete(messageId);
            if (!this.isFtsMapReady()) return;
            const mapped = this.sqlite.prepare('SELECT fts_rowid FROM messages_fts_map WHERE message_id = ?').get(messageId) as
                | { fts_rowid?: number }
                | undefined;
            if (mapped?.fts_rowid != null) {
                this.sqlite.prepare('DELETE FROM messages_fts WHERE rowid = ?').run(mapped.fts_rowid);
                this.sqlite.prepare('DELETE FROM messages_fts_map WHERE message_id = ?').run(messageId);
            }
            return;
        }
        const cachedRowid = this.ftsRowids.get(messageId);
        if (cachedRowid !== undefined) {
            this.ftsRowids.delete(messageId);
            const row = this.sqlite.prepare('SELECT message_id FROM messages_fts WHERE rowid = ?').get(cachedRowid) as { message_id?: string } | undefined;
            if (row?.message_id === messageId) {
                this.sqlite.prepare('DELETE FROM messages_fts WHERE rowid = ?').run(cachedRowid);
                if (this.isFtsMapReady()) {
                    try {
                        this.sqlite.prepare('DELETE FROM messages_fts_map WHERE message_id = ?').run(messageId);
                    } catch {}
                }
                return;
            }
        }
        // Persistent cross-process rowid map (survives restarts; O(log N) vs full FTS5 scan)
        if (this.isFtsMapReady()) {
            try {
                const mapped = this.sqlite.prepare('SELECT fts_rowid FROM messages_fts_map WHERE message_id = ?').get(messageId) as
                    | { fts_rowid?: number }
                    | undefined;
                if (mapped?.fts_rowid != null) {
                    const row = this.sqlite.prepare('SELECT message_id FROM messages_fts WHERE rowid = ?').get(mapped.fts_rowid) as
                        | { message_id?: string }
                        | undefined;
                    if (row?.message_id === messageId) {
                        this.sqlite.prepare('DELETE FROM messages_fts WHERE rowid = ?').run(mapped.fts_rowid);
                        this.sqlite.prepare('DELETE FROM messages_fts_map WHERE message_id = ?').run(messageId);
                        return;
                    }
                    this.sqlite.prepare('DELETE FROM messages_fts_map WHERE message_id = ?').run(messageId);
                } else {
                    // Map is authoritative (backfilled): absent means no FTS row exists.
                    return;
                }
            } catch {}
        }
        this.sqlite.prepare('DELETE FROM messages_fts WHERE message_id = ?').run(messageId);
    }

    /**
     * Update FTS index when a message is added or updated.
     */
    private updateFtsForMessage(messageId: string, threadId: string, message: UIMessage | string, options?: { skipDelete?: boolean }): void {
        if (!this.sqlite) return;

        try {
            const content = typeof message === 'string' ? this.extractTextFromMessageJson(message) : this.extractTextFromMessageObject(message);

            // Delete existing entry if any (skipped for brand-new chat_messages rows).
            if (!options?.skipDelete) {
                this.deleteFtsRowForMessage(messageId);
            }

            // Insert new entry if there's content
            if (content) {
                // Tokenize content for CJK support
                const tokenizedContent = tokenizeForIndex(content);
                const info = this.sqlite
                    .prepare('INSERT INTO messages_fts(message_id, thread_id, content) VALUES (?, ?, ?)')
                    .run(messageId, threadId, tokenizedContent);
                this.rememberFtsRowid(messageId, Number(info.lastInsertRowid), threadId);
            }
        } catch (err) {
            console.error('Error updating FTS for message:', err);
        }

        this.indexReferenceLinksForMessage(messageId, threadId, message);
    }

    /**
     * References (双链): keep `reference_links` in step with every message
     * write. Rides on the FTS hook so every persistence path (insert, edit,
     * stream finalise, import) is covered without touching each caller. The
     * substring probe keeps the no-reference path at one string scan.
     */
    private indexReferenceLinksForMessage(messageId: string, threadId: string, message: UIMessage | string): void {
        if (!this.sqlite) return;
        try {
            const content = typeof message === 'string' ? this.extractTextFromMessageJson(message) : this.extractTextFromMessageObject(message);
            if (!content || !content.includes('](alma://')) {
                this.sqlite.prepare('DELETE FROM reference_links WHERE message_id = ?').run(messageId);
                return;
            }
            const row = this.sqlite.prepare('SELECT slot_id FROM chat_messages WHERE id = ?').get(messageId) as { slot_id: string | null } | undefined;
            const slotId = row?.slot_id || messageId;
            const role = typeof message === 'string' ? 'user' : (message.role as string);
            const fromUri = formatMessageUri(threadId, slotId);
            const byUri = new Map<string, { kind: string; label: string }>();
            for (const t of extractInlineReferences(content)) {
                if (t.ref.uri === fromUri) continue;
                if (!byUri.has(t.ref.uri)) byUri.set(t.ref.uri, { kind: t.ref.kind, label: t.label });
            }
            this.replaceReferenceLinks(
                { fromUri, threadId, messageId, slotId, role },
                Array.from(byUri.entries()).map(([toUri, v]) => ({ toUri, toKind: v.kind, label: v.label })),
                'message'
            );
        } catch (err) {
            console.error('Error indexing reference links for message:', err);
        }
    }

    /**
     * Re-run FTS + reference-link indexing for one stored message. The
     * streaming path persists every throttled write with skipFtsIndex (a full
     * reindex per delta would run synchronously on the stream-draining
     * thread) — but the final flush reuses the same closure, so without this
     * settle-time call a streamed assistant message kept the index state of
     * its FIRST chunk: stale full-text search and, notably, zero
     * reference_links for any @[..](alma://..) token the model wrote.
     */
    reindexMessageSearchIndex(messageId: string): void {
        if (!this.sqlite) return;
        const row = this.getMessageById(messageId);
        if (!row) return;
        this.updateFtsForMessage(messageId, row.threadId, row.message);
    }

    /**
     * addMessage's post-commit indexing, for a row the Go server inserted
     * (POST /api/threads/:id/branch, B22, over /__alma_go/threads-rt): the
     * gallery cache, FTS + reference links and, for a user participation,
     * the time clues — the same calls in the same order as addMessage.
     */
    indexInsertedMessage(messageId: string): void {
        const row = this.getMessageById(messageId);
        if (!row) return;
        this.syncGalleryImagesForMessage(row);
        this.updateFtsForMessage(messageId, row.threadId, row.message);
        if (isUserParticipation(row)) void indexMessageTimeClues(this, row.id).catch(() => {});
    }

    /**
     * Remove a message from the FTS index.
     */
    private deleteFtsForMessage(messageId: string): void {
        if (!this.sqlite) return;

        try {
            this.deleteFtsRowForMessage(messageId);
        } catch (err) {
            console.error('Error deleting FTS for message:', err);
        }
    }

    /**
     * Remove all FTS entries for a thread.
     * When `messages_fts_map` is backfilled, deletes exclusively by O(log N)
     * `rowid` lookup (~0.05 ms) instead of scanning all UNINDEXED `messages_fts`
     * rows (~90 ms per deleted thread on a 40k-row index).
     */
    private deleteFtsForThread(threadId: string): void {
        if (!this.sqlite) return;

        try {
            let usedMap = false;
            if (this.isFtsMapReady()) {
                try {
                    const rows = this.sqlite.prepare('SELECT message_id, fts_rowid FROM messages_fts_map WHERE thread_id = ?').all(threadId) as Array<{
                        message_id: string;
                        fts_rowid: number;
                    }>;
                    if (rows.length > 0) {
                        const contentless = this.isFtsContentless();
                        const delFts = contentless
                            ? this.sqlite.prepare('DELETE FROM messages_fts WHERE rowid = ?')
                            : this.sqlite.prepare('DELETE FROM messages_fts WHERE rowid = ? AND thread_id = ?');
                        for (const r of rows) {
                            if (contentless) delFts.run(r.fts_rowid);
                            else delFts.run(r.fts_rowid, threadId);
                            this.ftsRowids.delete(r.message_id);
                        }
                        this.sqlite.prepare('DELETE FROM messages_fts_map WHERE thread_id = ?').run(threadId);
                    }
                    usedMap = true;
                } catch {}
            }
            if (!usedMap) {
                this.sqlite.prepare('DELETE FROM messages_fts WHERE thread_id = ?').run(threadId);
                const prefix = `${threadId}--`;
                for (const key of this.ftsRowids.keys()) {
                    if (key.startsWith(prefix)) this.ftsRowids.delete(key);
                }
            }
        } catch (err) {
            console.error('Error deleting FTS for thread:', err);
        }
    }

    /**
     * Derived gallery cache rebuild. Safe to run repeatedly; deletes and repopulates from assistant messages.
     */
    private rebuildGalleryImagesCache(): void {
        if (!this.sqlite || !this.db) {
            throw new Error('Database not initialized');
        }

        console.log('Rebuilding gallery_images cache...');
        const deleteStmt = this.sqlite.prepare('DELETE FROM gallery_images');

        // ID-probe first, then load one row at a time (PM-135 pattern): a single
        // .all() over every message JSON blob materialises the whole table in the
        // JS heap at once. The LIKE prefilters skip the vast majority of rows —
        // only assistant messages containing file parts can produce gallery rows.
        const candidates = this.sqlite
            .prepare(
                `SELECT m.id AS id, t.title AS thread_title
                 FROM chat_messages m INNER JOIN chat_threads t ON m.thread_id = t.id
                 WHERE (m.message LIKE '%"type":"file"%' OR m.message LIKE '%"image_base64"%') AND m.message LIKE '%"role":"assistant"%'
                 ORDER BY m.created_at DESC`
            )
            .all() as Array<{ id: string; thread_title: string }>;
        const getRow = this.sqlite.prepare('SELECT id, thread_id, message, created_at FROM chat_messages WHERE id = ?');

        const tx = this.sqlite.transaction(() => {
            deleteStmt.run();
            for (const { id, thread_title } of candidates) {
                const row = getRow.get(id) as { id: string; thread_id: string; message: string; created_at: string } | undefined;
                if (!row?.message) continue;
                let parsed: UIMessage;
                try {
                    parsed = JSON.parse(row.message) as UIMessage;
                } catch {
                    continue;
                }
                this.syncGalleryImagesForMessage({
                    id: row.id,
                    threadId: row.thread_id,
                    message: parsed,
                    createdAt: row.created_at,
                    threadTitle: thread_title,
                });
            }
        });

        tx.immediate();
        console.log(`Finished rebuilding gallery_images cache (${candidates.length} candidate message(s))`);
    }

    /**
     * Ensure gallery cache table exists and is populated at least once.
     * Memoized: this is called from per-image hot paths (every gallery lookup
     * during thread loads), so the sqlite_master + COUNT probes must run only
     * once per process, not once per image.
     */
    private galleryCacheReadyChecked = false;

    /**
     * Bump when the derived-row extraction logic changes shape (e.g. v2 added
     * tool-result images), so existing populated caches rebuild once and pick
     * up rows the old scan missed.
     */
    private static readonly GALLERY_CACHE_SCHEMA_VERSION = '2';

    private ensureGalleryCacheReady(): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        if (this.galleryCacheReadyChecked) return;
        const row = this.sqlite.prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'gallery_images'").get();
        if (!row) return;
        this.galleryCacheReadyChecked = true;
        this.sqlite.exec('CREATE TABLE IF NOT EXISTS gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)');
        const version = (this.sqlite.prepare("SELECT value FROM gallery_cache_meta WHERE key = 'schema_version'").get() as { value?: string } | undefined)
            ?.value;
        const probe = this.sqlite.prepare('SELECT 1 FROM gallery_images LIMIT 1').get();
        // A Gallery the user cleared is empty on purpose: no rebuild scan for it.
        const cleared = this.galleryClearedBefore() !== undefined;
        if ((!probe && !cleared) || version !== DatabaseService.GALLERY_CACHE_SCHEMA_VERSION) {
            this.rebuildGalleryImagesCache();
            this.sqlite
                .prepare("INSERT OR REPLACE INTO gallery_cache_meta (key, value) VALUES ('schema_version', ?)")
                .run(DatabaseService.GALLERY_CACHE_SCHEMA_VERSION);
        }
    }

    /**
     * Sync derived gallery rows for a single message (idempotent).
     */
    private syncGalleryImagesForMessage(message: { id: string; threadId: string; message: UIMessage; createdAt: string; threadTitle?: string }): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }

        const deleteStmt = this.sqlite.prepare('DELETE FROM gallery_images WHERE message_id = ?');
        const insertStmt = this.sqlite.prepare(`
            INSERT OR REPLACE INTO gallery_images (id, message_id, thread_id, thread_title, part_index, media_type, filename, width, height, aspect_ratio, file_path, created_at)
            VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        `);

        // Snapshot prior rows so re-syncs (every throttled streaming snapshot
        // lands here) reuse already-computed dimensions/file paths instead of
        // re-decoding multi-MB base64 payloads on each call.
        const priorRows =
            message.message.role === 'assistant'
                ? (this.sqlite.prepare('SELECT id, width, height, aspect_ratio, file_path FROM gallery_images WHERE message_id = ?').all(message.id) as Array<{
                      id: string;
                      width: number | null;
                      height: number | null;
                      aspect_ratio: number | null;
                      file_path: string | null;
                  }>)
                : [];
        const priorById = new Map(priorRows.map(r => [r.id, r]));
        const isHidden = this.galleryHiddenFilter();

        const tx = this.sqlite.transaction(() => {
            deleteStmt.run(message.id);

            if (message.message.role !== 'assistant') {
                return;
            }

            // Thread title is needed for overlay; fetch once per sync
            const threadTitleRow = (message as any).threadTitle
                ? { title: (message as any).threadTitle as string }
                : (this.sqlite!.prepare('SELECT title FROM chat_threads WHERE id = ?').get(message.threadId) as { title?: string } | undefined);
            const threadTitle = threadTitleRow?.title || '';

            const parts = message.message.parts;
            if (!Array.isArray(parts)) {
                return;
            }

            let imageIndex = 0;
            for (const part of parts) {
                // Two gallery sources, sharing one index space (part order):
                // file parts with an image mediaType, and tool results carrying
                // an image payload (Read on an image file, screenshots, …).
                let mediaType: string;
                let filename: string | null;
                let url: string | null;
                if (
                    part &&
                    typeof part === 'object' &&
                    'type' in part &&
                    (part as { type?: string }).type === 'file' &&
                    'mediaType' in part &&
                    typeof (part as { mediaType?: string }).mediaType === 'string' &&
                    (part as { mediaType: string }).mediaType.includes('image')
                ) {
                    mediaType = (part as { mediaType: string }).mediaType;
                    filename =
                        'filename' in part && typeof (part as { filename?: unknown }).filename === 'string' ? (part as { filename?: string }).filename! : null;
                    url = 'url' in part && typeof (part as { url?: unknown }).url === 'string' ? (part as { url?: string }).url! : null;
                } else {
                    const toolImage = this.extractToolPartImage(part);
                    if (!toolImage) continue;
                    ({ mediaType, filename, url } = toolImage);
                }

                const id = `${message.id}-${imageIndex}`;
                if (isHidden(id, message.createdAt)) {
                    imageIndex++;
                    continue;
                }
                const meta = this.computeImageMetadataForPart(id, url, mediaType, priorById.get(id));
                insertStmt.run(
                    id,
                    message.id,
                    message.threadId,
                    threadTitle,
                    imageIndex,
                    mediaType,
                    filename,
                    meta?.width ?? null,
                    meta?.height ?? null,
                    meta?.aspectRatio ?? null,
                    meta?.filePath ?? null,
                    message.createdAt
                );
                imageIndex++;
            }
        });

        tx.immediate();
    }

    /**
     * A completed tool part whose output carries an inline image (Alma's flat
     * shape: { is_image, image_base64, mime_type } — Read on an image file,
     * screenshots, etc.). Returns a synthetic data: URL so the shared
     * computeImageMetadataForPart path decodes/persists it like any file part.
     */
    private extractToolPartImage(part: unknown): { mediaType: string; filename: string | null; url: string } | null {
        if (!part || typeof part !== 'object') return null;
        const p = part as { type?: unknown; state?: unknown; output?: unknown; input?: unknown };
        if (typeof p.type !== 'string' || !(p.type.startsWith('tool-') || p.type === 'dynamic-tool')) return null;
        if (typeof p.state === 'string' && p.state !== 'output-available') return null;
        if (!p.output || typeof p.output !== 'object') return null;
        const output = p.output as { image_base64?: unknown; image_cache_file?: unknown; mime_type?: unknown };
        const mediaType = typeof output.mime_type === 'string' && output.mime_type.startsWith('image/') ? output.mime_type : 'image/jpeg';
        const input = p.input as { file_path?: unknown } | undefined;
        const filename = input && typeof input.file_path === 'string' ? path.basename(input.file_path) : null;
        if (typeof output.image_base64 === 'string' && output.image_base64.length >= 16) {
            return { mediaType, filename, url: `data:${mediaType};base64,${output.image_base64}` };
        }
        if (typeof output.image_cache_file === 'string' && output.image_cache_file === path.basename(output.image_cache_file)) {
            return { mediaType, filename, url: `http://localhost/api/gallery/cache/${output.image_cache_file}` };
        }
        return null;
    }

    /** The Gallery's "Clear all" cutoff: images created at or before it stay out. */
    private galleryClearedBefore(): string | undefined {
        try {
            const row = this.sqlite!.prepare("SELECT value FROM gallery_cache_meta WHERE key = 'cleared_before'").get() as { value?: string } | undefined;
            return row?.value || undefined;
        } catch {
            return undefined;
        }
    }

    /** Whether a gallery row was removed by the user (one image, or Clear all). */
    private galleryHiddenFilter(): (id: string, createdAt: string) => boolean {
        const clearedBefore = this.galleryClearedBefore();
        let hiddenStmt: Database.Statement | undefined;
        try {
            hiddenStmt = this.sqlite!.prepare('SELECT 1 FROM gallery_hidden WHERE id = ?');
        } catch {
            hiddenStmt = undefined;
        }
        return (id, createdAt) => {
            if (clearedBefore !== undefined && String(createdAt) <= clearedBefore) return true;
            return !!hiddenStmt?.get(id);
        };
    }

    /**
     * Remove one image from the Gallery. The message (and the image in its
     * conversation) stays; the id is remembered so a re-sync or rebuild of the
     * derived index does not bring it back. Returns whether a row was removed.
     */
    hideGalleryImage(id: string): boolean {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.ensureGalleryCacheReady();
        let removed = false;
        this.sqlite.transaction(() => {
            this.sqlite!.prepare('INSERT OR IGNORE INTO gallery_hidden (id, hidden_at) VALUES (?, ?)').run(id, new Date().toISOString());
            removed = this.sqlite!.prepare('DELETE FROM gallery_images WHERE id = ?').run(id).changes > 0;
        }).immediate();
        return removed;
    }

    /**
     * Clear the Gallery: every image listed now leaves it (conversations keep
     * theirs); images made afterwards show as before. Returns how many left.
     */
    clearGalleryImages(): number {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.ensureGalleryCacheReady();
        let deleted = 0;
        this.sqlite.transaction(() => {
            const newest = (this.sqlite!.prepare('SELECT MAX(created_at) AS v FROM gallery_images').get() as { v?: string | null } | undefined)?.v;
            const prev = this.galleryClearedBefore();
            if (newest && (prev === undefined || String(newest) > prev)) {
                this.sqlite!.prepare("INSERT OR REPLACE INTO gallery_cache_meta (key, value) VALUES ('cleared_before', ?)").run(String(newest));
            }
            deleted = this.sqlite!.prepare('DELETE FROM gallery_images').run().changes;
        }).immediate();
        return deleted;
    }

    private removeGalleryImagesForMessage(messageId: string): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.sqlite.prepare('DELETE FROM gallery_images WHERE message_id = ?').run(messageId);
    }

    getGalleryImagesCached(options?: { limit?: number; offset?: number }): { images: GalleryImageRecord[]; total: number } {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }

        this.ensureGalleryCacheReady();

        const limit = options?.limit;
        const offset = options?.offset ?? 0;

        let rows: any[];
        if (typeof limit === 'number') {
            rows = this.sqlite.prepare('SELECT * FROM gallery_images ORDER BY created_at DESC LIMIT ? OFFSET ?').all(limit, offset) as any[];
        } else {
            rows = this.sqlite.prepare('SELECT * FROM gallery_images ORDER BY created_at DESC').all() as any[];
        }

        const totalRow = this.sqlite.prepare('SELECT COUNT(1) AS count FROM gallery_images').get() as { count?: number } | undefined;

        const images: GalleryImageRecord[] = rows.map(row => ({
            id: row.id,
            messageId: row.message_id,
            threadId: row.thread_id,
            threadTitle: row.thread_title,
            partIndex: row.part_index,
            mediaType: row.media_type,
            filename: row.filename,
            width: row.width,
            height: row.height,
            aspectRatio: row.aspect_ratio,
            filePath: row.file_path,
            createdAt: row.created_at,
        }));

        return { images, total: totalRow?.count ?? 0 };
    }

    getGalleryImageByIdCached(id: string): GalleryImageRecord | undefined {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.ensureGalleryCacheReady();
        const row = this.sqlite.prepare('SELECT * FROM gallery_images WHERE id = ?').get(id) as any;
        if (!row) return undefined;
        return {
            id: row.id,
            messageId: row.message_id,
            threadId: row.thread_id,
            threadTitle: row.thread_title,
            partIndex: row.part_index,
            mediaType: row.media_type,
            filename: row.filename,
            width: row.width,
            height: row.height,
            aspectRatio: row.aspect_ratio,
            filePath: row.file_path,
            createdAt: row.created_at,
        };
    }

    /**
     * Derive image metadata (dimensions, aspect ratio, cached file path) from a message part.
     * Writes decoded data URLs to disk for reuse and performance.
     */
    private computeImageMetadataForPart(
        cacheId: string,
        url: string | null,
        mediaType: string | null,
        prior?: { width: number | null; height: number | null; aspect_ratio: number | null; file_path: string | null }
    ): { width?: number | null; height?: number | null; aspectRatio?: number | null; filePath?: string | null } | null {
        if (!url || !mediaType) return null;

        // Gallery-cache HTTP URLs: the binary already lives on disk, so derive
        // the file path from the URL. Without this, re-syncing a message whose
        // parts were migrated from base64 to cache URLs nulled out file_path
        // (and dimensions) in gallery_images.
        const cacheMarker = '/api/gallery/cache/';
        const cacheMarkerIdx = url.indexOf(cacheMarker);
        if (cacheMarkerIdx !== -1) {
            const filename = url.slice(cacheMarkerIdx + cacheMarker.length).split(/[?#]/)[0];
            if (!filename) return null;
            const userDataPath = app?.getPath ? app.getPath('userData') : process.cwd();
            const filePath = path.join(userDataPath, 'gallery_cache', filename);
            if (prior && prior.file_path === filePath && prior.width != null && prior.height != null) {
                return { width: prior.width, height: prior.height, aspectRatio: prior.aspect_ratio, filePath };
            }
            let width: number | undefined;
            let height: number | undefined;
            try {
                const dims = imageSize(fs.readFileSync(filePath));
                width = dims.width || undefined;
                height = dims.height || undefined;
            } catch {
                // File may not exist (yet); keep the path so the gallery can still resolve it later
            }
            const aspectRatio = width && height ? height / width : undefined;
            return { width: width ?? null, height: height ?? null, aspectRatio: aspectRatio ?? null, filePath };
        }

        // Only handle data URLs beyond this point; other http(s) URLs are left untouched
        if (!url.startsWith('data:')) return null;

        // Re-syncs are hot (every throttled streaming snapshot): if this part was
        // already decoded and its cache file is still on disk, reuse the stored
        // metadata instead of re-decoding a multi-MB base64 string.
        if (prior?.file_path && prior.width != null && prior.height != null && fs.existsSync(prior.file_path)) {
            return { width: prior.width, height: prior.height, aspectRatio: prior.aspect_ratio, filePath: prior.file_path };
        }

        const match = url.match(/^data:(.+?);base64,(.+)$/);
        if (!match) return null;

        const mime = match[1];
        const base64 = match[2];
        let buffer: Buffer;
        try {
            buffer = Buffer.from(base64, 'base64');
        } catch {
            return null;
        }

        // Compute dimensions
        let width: number | undefined;
        let height: number | undefined;
        try {
            const dims = imageSize(buffer);
            width = dims.width || undefined;
            height = dims.height || undefined;
        } catch {
            // Ignore failures
        }

        const aspectRatio = width && height ? height / width : undefined;

        // Persist binary to disk for faster future access
        const userDataPath = app?.getPath ? app.getPath('userData') : process.cwd();
        const dir = path.join(userDataPath, 'gallery_cache');
        const ext = this.mimeToExtension(mime);
        const filePath = path.join(dir, `${cacheId}.${ext}`);

        try {
            fs.mkdirSync(dir, { recursive: true });
            if (!fs.existsSync(filePath)) {
                fs.writeFileSync(filePath, buffer);
            }
        } catch (e) {
            console.error('Failed to persist gallery image binary:', e);
        }

        return { width: width ?? null, height: height ?? null, aspectRatio: aspectRatio ?? null, filePath };
    }

    private mimeToExtension(mime: string): string {
        const map: Record<string, string> = {
            'image/png': 'png',
            'image/jpeg': 'jpg',
            'image/jpg': 'jpg',
            'image/webp': 'webp',
            'image/gif': 'gif',
        };
        return map[mime.toLowerCase()] || 'bin';
    }

    // Chat Threads CRUD
    getAllThreads(): ChatThread[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        // Filter out threads created by prompt apps (they have promptAppId set)
        return (
            this.db
                .select()
                .from(chatThreads)
                .where(isNull(chatThreads.promptAppId))
                // Favorites: pinned first (manual order), then by recency; others by recency
                .orderBy(desc(chatThreads.isFavorited), desc(chatThreads.isFavoritePinned), desc(chatThreads.favoritePinnedOrder), desc(chatThreads.updatedAt))
                .all()
        );
    }

    /**
     * getAllThreads for a sidebar list: the same rows and order, but metadata
     * without the per-message bookkeeping a list never reads — `activePath`
     * (one id per message on the path) and `savedTails`. On a 6.6k-thread
     * profile those are 1.64 MB of the 1.83 MB of metadata, and parsing them
     * made GET /api/threads 180–520 ms of synchronous main-process time;
     * without them it is ~25 ms. Thread views fetch GET /api/threads/:id.
     */
    getThreadListItems(): ChatThread[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db
            .select({
                ...getTableColumns(chatThreads),
                metadata:
                    sql`CASE WHEN json_valid(${chatThreads.metadata}) THEN json_remove(${chatThreads.metadata}, '$.activePath', '$.savedTails') ELSE ${chatThreads.metadata} END`.mapWith(
                        chatThreads.metadata
                    ),
            })
            .from(chatThreads)
            .where(isNull(chatThreads.promptAppId))
            .orderBy(desc(chatThreads.isFavorited), desc(chatThreads.isFavoritePinned), desc(chatThreads.favoritePinnedOrder), desc(chatThreads.updatedAt))
            .all() as ChatThread[];
    }

    /**
     * Distinct models of the most recently updated threads, newest first —
     * excluding `excludeThreadId`, prompt-app threads and team channels (which
     * have no model of their own). Feeds the model fallback for turns nobody
     * picked a model for (see automated-turn-model.ts).
     */
    getRecentThreadModels(excludeThreadId: string | null, limit = 5): string[] {
        if (!this.sqlite) return [];
        try {
            const rows = this.sqlite
                .prepare(
                    `SELECT model, MAX(updated_at) AS last_used FROM chat_threads
                     WHERE model IS NOT NULL AND model != '' AND id != ? AND prompt_app_id IS NULL
                       AND COALESCE(CASE WHEN json_valid(metadata) THEN json_extract(metadata, '$.teamChannel') END, 0) != 1
                       AND ${notBotLaneSql()}
                     GROUP BY model ORDER BY last_used DESC LIMIT ?`
                )
                .all(excludeThreadId ?? '', limit) as Array<{ model: string }>;
            return rows.map(r => r.model);
        } catch (err) {
            console.warn('[DB] getRecentThreadModels failed:', err);
            return [];
        }
    }

    /**
     * The id of the thread's latest compaction indicator ('' for none; undefined
     * when the read failed): what an ACP agent is checked against to start
     * afresh after Alma compacted the thread (acp-session-manager.ts).
     */
    getLatestCompactionIndicatorId(threadId: string): string | undefined {
        if (!this.sqlite) return undefined;
        try {
            const row = this.sqlite
                .prepare(
                    `SELECT id FROM chat_messages WHERE thread_id = ? AND metadata LIKE '%"isCompactionIndicator":true%' ORDER BY created_at DESC, id DESC LIMIT 1`
                )
                .get(threadId) as { id: string } | undefined;
            return row?.id ?? '';
        } catch {
            return undefined;
        }
    }

    getThreadById(id: string): ChatThread | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.select().from(chatThreads).where(eq(chatThreads.id, id)).get();
        return result;
    }

    // ---- Mobile push devices (see electron/mobile-push.ts) ----

    listMobilePushDevices(): MobilePushDevice[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const rows = this.sqlite
            .prepare(
                'SELECT token, platform, environment, device_id, device_name, app_version, created_at, updated_at, notify_prefs FROM mobile_push_devices ORDER BY created_at'
            )
            .all() as Array<{
            token: string;
            platform: string;
            environment: string;
            device_id: string | null;
            device_name: string | null;
            app_version: string | null;
            created_at: string;
            updated_at: string;
            notify_prefs: string | null;
        }>;
        return rows.map(r => ({
            token: r.token,
            platform: storedPushPlatform(r.platform, r.token),
            environment: r.environment === 'development' ? 'development' : 'production',
            deviceId: r.device_id,
            deviceName: r.device_name,
            appVersion: r.app_version,
            createdAt: r.created_at,
            updatedAt: r.updated_at,
            notify: r.notify_prefs ? readPushPrefs(r.notify_prefs) : null,
        }));
    }

    upsertMobilePushDevice(device: MobilePushDevice): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.sqlite
            .prepare(
                `INSERT INTO mobile_push_devices (token, platform, environment, device_id, device_name, app_version, created_at, updated_at, notify_prefs)
                 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
                 ON CONFLICT(token) DO UPDATE SET platform = excluded.platform, environment = excluded.environment,
                   device_id = excluded.device_id, device_name = excluded.device_name, app_version = excluded.app_version,
                   created_at = excluded.created_at, updated_at = excluded.updated_at, notify_prefs = excluded.notify_prefs`
            )
            .run(
                device.token,
                device.platform,
                device.environment,
                device.deviceId,
                device.deviceName,
                device.appVersion,
                device.createdAt,
                device.updatedAt,
                writePushPrefs(device.notify)
            );
    }

    deleteMobilePushDevice(token: string): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.sqlite.prepare('DELETE FROM mobile_push_devices WHERE token = ?').run(token);
    }

    listRevokedMobileDevices(): string[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return (this.sqlite.prepare('SELECT key FROM mobile_revoked_devices').all() as Array<{ key: string }>).map(r => r.key);
    }

    /**
     * One IMMEDIATE transaction around writes no reader may see half done
     * (the Go server reads this database from its own connection). Nested
     * transactions (addMessage's) become savepoints.
     */
    writeTransaction<T>(fn: () => T): T {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.transaction(fn).immediate();
    }

    /** One IMMEDIATE transaction around a push-device read-then-write (see MobilePushStore). */
    mobilePushTransaction<T>(fn: () => T): T {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.transaction(fn).immediate();
    }

    addRevokedMobileDevice(key: string, deviceName: string | null): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.sqlite
            .prepare('INSERT OR REPLACE INTO mobile_revoked_devices (key, device_name, revoked_at) VALUES (?, ?, ?)')
            .run(key, deviceName, new Date().toISOString());
    }

    setThreadSidebarPin(id: string, slot: number | null): { thread: ChatThread; replacedThreadId: string | null } | undefined {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        return this.sqlite.transaction(() => {
            const existing = this.getThreadById(id);
            if (!existing) return undefined;

            let replacedThreadId: string | null = null;
            if (slot !== null) {
                const occupant = this.sqlite!.prepare('SELECT id FROM chat_threads WHERE sidebar_pin_slot = ? AND id <> ? LIMIT 1').get(slot, id) as
                    | { id: string }
                    | undefined;
                replacedThreadId = occupant?.id ?? null;
                this.sqlite!.prepare('UPDATE chat_threads SET sidebar_pin_slot = NULL WHERE sidebar_pin_slot = ? AND id <> ?').run(slot, id);
            }

            this.sqlite!.prepare('UPDATE chat_threads SET sidebar_pin_slot = ? WHERE id = ?').run(slot, id);
            return { thread: this.getThreadById(id)!, replacedThreadId };
        }).immediate();
    }

    getThreadsByIds(ids: string[]): ChatThread[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        if (ids.length === 0) return [];

        return this.db.select().from(chatThreads).where(inArray(chatThreads.id, ids)).all();
    }

    getMessageById(id: string): ChatMessage | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.select().from(chatMessages).where(eq(chatMessages.id, id)).get();
        return result;
    }

    /**
     * The row a client send with this optimistic id already wrote (send-dedupe.ts).
     * Only rows since `sinceIso`, through the (thread_id, timestamp) index: a
     * 14k-message thread is not scanned for a send that is seconds old.
     */
    findRecentMessageByOptimisticId(threadId: string, optimisticId: string, sinceIso: string, exceptId?: string): ChatMessage | undefined {
        const sqlite = this.getSqlite();
        if (!sqlite) throw new Error('Database not initialized');
        // exceptId: the row this very send wrote already (Go's entry) is not
        // proof of an earlier send (send-dedupe.ts).
        const row = sqlite
            .prepare(OPTIMISTIC_ROW_SQL)
            .get(threadId, sinceIso, optimisticId, exceptId ?? '') as { id: string } | undefined;
        return row ? this.getMessageById(row.id) : undefined;
    }

    /**
     * The thread with its active-path messages, read from ONE snapshot. The
     * reads below (thread row, version info, path rows) are separate
     * statements; another process — the Go server, which since B25 commits a
     * Go turn's retry/edit replacement (truncate + insert + append, one
     * transaction) — can commit between two of them, and a reader would then
     * pair the new activePath with the old rows: the destructive midpoint
     * CLAUDE.md rule 9 forbids, seen from the read side. A deferred
     * transaction pins the snapshot; if the read path's own normalization
     * write then finds the snapshot stale (SQLITE_BUSY*), it is redone under
     * the write lock.
     */
    getThreadWithMessages(id: string): ChatThreadWithMessages | undefined;
    getThreadWithMessages(id: string, window: ThreadWindowRequest): (ChatThreadWithMessages & { messagesOffset: number; messagesTotal: number }) | null | undefined;
    getThreadWithMessages(
        id: string,
        window?: ThreadWindowRequest
    ): (ChatThreadWithMessages & { messagesOffset?: number; messagesTotal?: number }) | null | undefined {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }
        const read = this.sqlite.transaction(() => this.readThreadWithMessages(id, window));
        try {
            return read();
        } catch (err) {
            if (!String((err as { code?: unknown })?.code ?? '').startsWith('SQLITE_BUSY')) throw err;
            return read.immediate();
        }
    }

    // `window` (threadWindow.ts) reads only a slice of the path: the repairs
    // above it still run over the whole tree, but only the slice's rows are
    // loaded with their content. null: the window's anchor is not on the path.
    private readThreadWithMessages(
        id: string,
        window?: ThreadWindowRequest
    ): (ChatThreadWithMessages & { messagesOffset?: number; messagesTotal?: number }) | null | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const thread = this.db.select().from(chatThreads).where(eq(chatThreads.id, id)).get();
        if (!thread) return undefined;

        // Single lightweight full-thread scan (ordered by timestamp ASC) reused across
        // activePath lazy-init, tree audit, version metadata, orphan check, and dead-id
        // pruning — collapsing 4–5 redundant scans of chat_messages per thread open into 1.
        const allThreadRows = this.sqlite
            ? (this.sqlite
                  .prepare(
                      'SELECT id, slot_id AS slotId, parent_id AS parentId, parent_tool_call_id AS parentToolCallId, created_at AS createdAt FROM chat_messages WHERE thread_id = ? ORDER BY timestamp ASC'
                  )
                  .all(id) as Array<{
                  id: string;
                  slotId: string | null;
                  parentId: string | null;
                  parentToolCallId: string | null;
                  createdAt: string;
              }>)
            : this.db
                  .select({
                      id: chatMessages.id,
                      slotId: chatMessages.slotId,
                      parentId: chatMessages.parentId,
                      parentToolCallId: chatMessages.parentToolCallId,
                      createdAt: chatMessages.createdAt,
                  })
                  .from(chatMessages)
                  .where(eq(chatMessages.threadId, id))
                  .orderBy(asc(chatMessages.timestamp))
                  .all();

        // Determine active path from metadata or initialize
        let activePath: string[] = [];
        const metadata = (thread.metadata || {}) as any;
        if (Array.isArray(metadata.activePath)) {
            activePath = metadata.activePath;
        } else {
            // Fallback: linearize by timestamp order (reusing allThreadRows)
            activePath = allThreadRows.map(m => m.id);
            // Save back for future use. skipUpdatedAt: this is internal data
            // normalization (lazy migration), not a user-driven change — bumping
            // updatedAt would shuffle the thread to the top of the list on every
            // open.
            const newMeta = { ...(thread.metadata || {}), activePath } as any;
            this.updateThread(thread.id, { metadata: newMeta }, { skipUpdatedAt: true });
        }

        // Rebuild activePath from the message tree to fix corruption caused by a
        // removed integrity check that re-added retry siblings and old branch
        // tails. Settled threads are also audited after the one-time migration:
        // the 2026-07-20 P0 proved a retry could persist a valid-but-truncated
        // prefix after `_activePathRebuilt` was already set. Continuous repair is
        // deliberately extension-only, so it can restore a missing suffix but
        // can never change the user's selected branch/version.
        const isOneTimeActivePathMigration = !metadata._activePathRebuilt;
        const shouldAuditSettledPrefix = !isOneTimeActivePathMigration && !thread.isGenerating && activePath.length > 0;
        if (isOneTimeActivePathMigration || shouldAuditSettledPrefix) {
            const topLevel = allThreadRows.filter(m => !m.parentToolCallId);

            // Safety check: verify the message tree is well-formed before rebuilding.
            // Group root messages (parentId=null) by slotId. A well-formed tree has
            // exactly one root slot. Legacy threads without parentId would have ALL
            // messages as roots (multiple slots) — rebuilding those would destroy data.
            const roots = topLevel.filter(m => m.parentId == null);
            const rootSlots = new Set(roots.map(m => m.slotId || m.id));
            const treeIsReliable = rootSlots.size === 1;

            if (treeIsReliable) {
                // Build parent → children map
                const activePathSet = new Set(activePath);
                const childrenOf = new Map<string | null, (typeof topLevel)[number][]>();
                for (const m of topLevel) {
                    if (!childrenOf.has(m.parentId)) childrenOf.set(m.parentId, []);
                    childrenOf.get(m.parentId)!.push(m);
                }

                // Walk tree from root, picking active retry version at each slot
                const rebuilt: string[] = [];
                let currentParent: string | null = null;

                // eslint-disable-next-line no-constant-condition
                while (true) {
                    const children = childrenOf.get(currentParent);
                    if (!children || children.length === 0) break;

                    // Group children by slot (retries share a slot)
                    const bySlot = new Map<string, (typeof topLevel)[number][]>();
                    for (const c of children) {
                        const slot = c.slotId || c.id;
                        if (!bySlot.has(slot)) bySlot.set(slot, []);
                        bySlot.get(slot)!.push(c);
                    }

                    // Pick the active version for each slot
                    const picks: (typeof topLevel)[number][] = [];
                    for (const siblings of bySlot.values()) {
                        if (siblings.length === 1) {
                            picks.push(siblings[0]);
                        } else {
                            // Multiple retries: prefer the one in activePath, else latest
                            const inPath = siblings.filter(s => activePathSet.has(s.id));
                            if (inPath.length === 1) {
                                picks.push(inPath[0]);
                            } else {
                                const pool = inPath.length > 1 ? inPath : siblings;
                                picks.push(pool.sort((a, b) => b.createdAt.localeCompare(a.createdAt))[0]);
                            }
                        }
                    }

                    // Normally one slot per parent; if multiple, prefer in-path or latest
                    const pick =
                        picks.length === 1
                            ? picks[0]
                            : (picks.find(p => activePathSet.has(p.id)) ?? picks.sort((a, b) => b.createdAt.localeCompare(a.createdAt))[0]);

                    rebuilt.push(pick.id);
                    currentParent = pick.id;
                }

                const changed = rebuilt.length !== activePath.length || rebuilt.some((mid, i) => mid !== activePath[i]);
                const isStrictExtension = rebuilt.length > activePath.length && activePath.every((mid, i) => rebuilt[i] === mid);
                if (changed && (isOneTimeActivePathMigration || isStrictExtension)) {
                    console.warn(`[getThreadWithMessages] Rebuilt corrupted activePath for thread ${id}: ${activePath.length} → ${rebuilt.length} messages`);
                    activePath = rebuilt;
                }
            }

            const activePathChanged =
                activePath.length !== (Array.isArray(metadata.activePath) ? metadata.activePath.length : 0) ||
                activePath.some((mid, i) => mid !== metadata.activePath?.[i]);
            if (isOneTimeActivePathMigration || activePathChanged) {
                // Internal normalization, not a user-driven change.
                const migratedMeta = { ...metadata, activePath, _activePathRebuilt: true } as any;
                this.updateThread(thread.id, { metadata: migratedMeta }, { skipUpdatedAt: true });
            }
        }

        // Build version metadata and id/slot indices from the single lightweight scan
        const bySlot = new Map<string, { id: string; createdAt: string }[]>();
        const slotOf = new Map<string, string>();
        const present = new Set<string>();
        for (const m of allThreadRows) {
            present.add(m.id);
            const slot = m.slotId || m.id;
            slotOf.set(m.id, slot);
            let list = bySlot.get(slot);
            if (!list) {
                list = [];
                bySlot.set(slot, list);
            }
            list.push({ id: m.id, createdAt: m.createdAt });
        }
        for (const [, siblings] of bySlot) {
            if (siblings.length > 1) {
                siblings.sort((a, b) => a.createdAt.localeCompare(b.createdAt));
            }
        }

        // Sanitize: a legal activePath holds AT MOST ONE member per slot (retry/
        // edit versions share a slot; selectVersion swaps which member is in the
        // path).
        {
            const lastIndexPerSlot = new Map<string, number>();
            activePath.forEach((mid, i) => {
                const slot = slotOf.get(mid);
                if (slot) lastIndexPerSlot.set(slot, i);
            });
            const deduped = activePath.filter((mid, i) => {
                const slot = slotOf.get(mid);
                return !slot || lastIndexPerSlot.get(slot) === i;
            });
            if (deduped.length !== activePath.length) {
                console.warn(`[getThreadWithMessages] Removed ${activePath.length - deduped.length} duplicate slot member(s) from activePath for thread ${id}`);
                activePath = deduped;
                const healedMeta = { ...((this.getThreadById(id)?.metadata || {}) as object), activePath } as any;
                this.updateThread(thread.id, { metadata: healedMeta }, { skipUpdatedAt: true });
            }
        }

        // Re-attach messages whose parent no longer exists (only sorts mainChain if an orphan exists).
        {
            let hasBroken = false;
            for (const r of allThreadRows) {
                if (!r.parentToolCallId && r.parentId && !present.has(r.parentId)) {
                    hasBroken = true;
                    break;
                }
            }
            if (hasBroken) {
                const mainChain = allThreadRows.filter(r => !r.parentToolCallId).sort((a, b) => a.createdAt.localeCompare(b.createdAt));
                const broken = mainChain.filter(r => r.parentId && !present.has(r.parentId));
                for (const orphan of broken) {
                    const newParent = [...mainChain]
                        .reverse()
                        .find(cand => cand.id !== orphan.id && cand.createdAt < orphan.createdAt && (!cand.parentId || present.has(cand.parentId)));
                    this.db
                        .update(chatMessages)
                        .set({ parentId: newParent ? newParent.id : null })
                        .where(eq(chatMessages.id, orphan.id))
                        .run();
                    console.warn(
                        `[getThreadWithMessages] Thread ${id}: re-parented ${orphan.id} (parent ${orphan.parentId} missing) → ${newParent?.id ?? 'root'}`
                    );
                }
            }
        }

        // Drop path entries whose message does not exist (reusing `present`).
        if (activePath.length > 0) {
            const resolvable = activePath.filter(mid => present.has(mid));
            if (resolvable.length !== activePath.length) {
                const dropped = activePath.filter(mid => !present.has(mid));
                console.warn(
                    `[getThreadWithMessages] Thread ${id}: dropped ${dropped.length} activePath entr${dropped.length === 1 ? 'y' : 'ies'} with no message row (${dropped
                        .slice(0, 3)
                        .join(', ')}${dropped.length > 3 ? ', …' : ''})`
                );
                activePath = resolvable;
                const currentMeta = (this.getThreadById(id)?.metadata || {}) as Record<string, unknown>;
                const healedMeta = { ...currentMeta, activePath, _activePathRebuilt: false } as any;
                this.updateThread(thread.id, { metadata: healedMeta }, { skipUpdatedAt: true });
            }
        }

        let pathIds = activePath;
        let offset = 0;
        if (window) {
            const w = windowActivePath(activePath, window);
            if (!w) return null;
            pathIds = w.ids;
            offset = w.offset;
        }

        // Now fetch ONLY the messages in activePath (with full content) using IN clause
        let messages: ChatMessage[] = [];
        if (pathIds.length > 0) {
            const fetchedMessages = this.db.select().from(chatMessages).where(inArray(chatMessages.id, pathIds)).all();
            // Sort by activePath order
            const mapById = new Map(fetchedMessages.map(m => [m.id, m]));
            messages = pathIds.map(mid => mapById.get(mid)).filter((m): m is ChatMessage => m !== undefined);
        }

        // Enrich metadata for version UI
        for (let i = 0; i < messages.length; i++) {
            const m = messages[i];
            const slot = m.slotId || m.id;
            const siblings = bySlot.get(slot) || [{ id: m.id, createdAt: m.createdAt }];
            const idx = siblings.findIndex(s => s.id === m.id);
            const meta = (m.metadata || {}) as any;
            m.metadata = {
                ...meta,
                slotId: slot,
                depth: typeof m.depth === 'number' ? m.depth : offset + i,
                versionIndex: idx === -1 ? 0 : idx,
                versionCount: siblings.length,
            };
        }

        if (window) {
            // A slice cannot say how the whole conversation runs, so the stored
            // chronology stays as the last full read left it.
            return { ...thread, metadata: this.getThreadById(id)?.metadata || {}, messages, messagesOffset: offset, messagesTotal: activePath.length };
        }

        const chronology = conversationChronology(messages);
        const currentMeta = this.getThreadById(id)?.metadata || {};
        if (JSON.stringify(currentMeta.chronology) !== JSON.stringify(chronology)) {
            // Reuse already-loaded rows; no extra full-history scan or model call.
            this.updateThread(id, { metadata: { chronology } }, { skipUpdatedAt: true });
        }
        return { ...thread, metadata: { ...currentMeta, chronology }, messages };
    }

    // Every user message on the thread's active path (threadTurns.ts), for a
    // client holding only the latest page. undefined: no such thread. A thread
    // whose path was never written (read before any window) lists none, and
    // the client keeps to what it has loaded.
    getThreadUserTurns(id: string): ThreadTurn[] | undefined {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const thread = this.getThreadById(id);
        if (!thread) return undefined;
        return threadTurns(this.sqlite, id, ((thread.metadata || {}) as { activePath?: unknown }).activePath);
    }

    getAgentMissionByThreadAndRootMessage(threadId: string, rootMessageId: string): AgentMission | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select()
            .from(agentMissions)
            .where(and(eq(agentMissions.threadId, threadId), eq(agentMissions.rootMessageId, rootMessageId)))
            .get();
    }

    getAgentMissionById(id: string): AgentMission | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(agentMissions).where(eq(agentMissions.id, id)).get();
    }

    /**
     * Most recent still-running sprint-harness mission for a thread. Used to RESUME a harness
     * that exited mid-run (process restart, stop, interruption) on the next turn instead of
     * starting a brand-new mission and re-planning from scratch. Only 'running' missions
     * qualify — 'completed'/'failed'/'cancelled' are terminal and must not be reopened.
     */
    getRunningHarnessMissionForThread(threadId: string): AgentMission | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select()
            .from(agentMissions)
            .where(and(eq(agentMissions.threadId, threadId), eq(agentMissions.harnessMode, 'sprint-harness'), eq(agentMissions.status, 'running')))
            .orderBy(desc(agentMissions.createdAt))
            .limit(1)
            .get();
    }

    /**
     * Most recent CONTINUABLE sprint-harness mission for a thread: still 'running'
     * (exited mid-run) OR 'failed' (halted by a generator/evaluator error or a
     * sprint running out of attempts). A failed mission's plan, passed-sprint
     * statuses, and on-disk artifacts all persist, so a follow-up harness turn can
     * reopen it and continue from the first non-passed sprint instead of
     * re-planning from scratch. 'completed'/'cancelled' stay terminal.
     */
    getResumableHarnessMissionForThread(threadId: string): AgentMission | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select()
            .from(agentMissions)
            .where(
                and(eq(agentMissions.threadId, threadId), eq(agentMissions.harnessMode, 'sprint-harness'), inArray(agentMissions.status, ['running', 'failed']))
            )
            .orderBy(desc(agentMissions.createdAt))
            .limit(1)
            .get();
    }

    createAgentMission(data: {
        threadId: string;
        rootMessageId: string;
        title: string;
        objective: string;
        status?: AgentMission['status'];
        sharedSummary?: string | null;
    }): AgentMission {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newMission: NewAgentMission = {
            id: this.generateId(),
            threadId: data.threadId,
            rootMessageId: data.rootMessageId,
            title: data.title,
            objective: data.objective,
            status: data.status || 'running',
            sharedSummary: data.sharedSummary || null,
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(agentMissions).values(newMission).returning().get();
    }

    getOrCreateAgentMission(data: { threadId: string; rootMessageId: string; title: string; objective: string }): AgentMission {
        const existing = this.getAgentMissionByThreadAndRootMessage(data.threadId, data.rootMessageId);
        if (existing) {
            return existing;
        }

        try {
            return this.createAgentMission(data);
        } catch (error) {
            if (error instanceof Error && error.message.includes('UNIQUE constraint failed')) {
                const raced = this.getAgentMissionByThreadAndRootMessage(data.threadId, data.rootMessageId);
                if (raced) {
                    return raced;
                }
            }

            throw error;
        }
    }

    updateAgentMission(id: string, updates: Partial<Omit<AgentMission, 'id' | 'threadId' | 'rootMessageId' | 'createdAt'>>): AgentMission | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db
            .update(agentMissions)
            .set({
                ...updates,
                updatedAt: new Date().toISOString(),
            })
            .where(eq(agentMissions.id, id))
            .returning()
            .get();

        return result;
    }

    getAgentRunByTaskId(taskId: string): AgentRun | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(agentRuns).where(eq(agentRuns.taskId, taskId)).get();
    }

    createAgentRun(data: {
        missionId: string;
        taskId: string;
        agentId: string;
        agentName: string;
        parentRunId?: string | null;
        spawnedByHandoffId?: string | null;
        executionMode: string;
        model?: string | null;
        status?: AgentRun['status'];
        inputSummary: string;
        outputSummary?: string | null;
    }): AgentRun {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newRun: NewAgentRun = {
            id: this.generateId(),
            missionId: data.missionId,
            taskId: data.taskId,
            agentId: data.agentId,
            agentName: data.agentName,
            parentRunId: data.parentRunId || null,
            spawnedByHandoffId: data.spawnedByHandoffId || null,
            executionMode: data.executionMode,
            model: data.model || null,
            status: data.status || 'queued',
            inputSummary: data.inputSummary,
            outputSummary: data.outputSummary || null,
            createdAt: now,
            updatedAt: now,
        };

        const run = this.db.insert(agentRuns).values(newRun).returning().get();

        if (run.spawnedByHandoffId) {
            this.updateAgentHandoff(run.spawnedByHandoffId, {
                toRunId: run.id,
                status: 'accepted',
            });
        }

        this.refreshAgentMissionStatus(run.missionId);
        return run;
    }

    updateAgentRun(id: string, updates: Partial<Omit<AgentRun, 'id' | 'taskId' | 'missionId' | 'createdAt'>>): AgentRun | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.db.select().from(agentRuns).where(eq(agentRuns.id, id)).get();
        if (!existing) {
            return undefined;
        }

        const result = this.db
            .update(agentRuns)
            .set({
                ...updates,
                updatedAt: new Date().toISOString(),
            })
            .where(eq(agentRuns.id, id))
            .returning()
            .get();

        if (!result) {
            return undefined;
        }

        if (result.spawnedByHandoffId && (updates.status || updates.outputSummary)) {
            const handoffStatus =
                result.status === 'completed'
                    ? 'completed'
                    : result.status === 'failed' || result.status === 'cancelled'
                      ? 'failed'
                      : result.status === 'running'
                        ? 'accepted'
                        : undefined;
            this.updateAgentHandoff(result.spawnedByHandoffId, {
                ...(handoffStatus ? { status: handoffStatus } : {}),
                ...(updates.outputSummary !== undefined ? { resultSummary: updates.outputSummary } : {}),
            });
        }

        this.refreshAgentMissionStatus(result.missionId);
        return result;
    }

    updateAgentRunByTaskId(taskId: string, updates: Partial<Omit<AgentRun, 'id' | 'taskId' | 'missionId' | 'createdAt'>>): AgentRun | undefined {
        const run = this.getAgentRunByTaskId(taskId);
        if (!run) {
            return undefined;
        }

        return this.updateAgentRun(run.id, updates);
    }

    createAgentHandoff(data: {
        missionId: string;
        fromRunId?: string | null;
        toAgentId: string;
        toAgentName: string;
        toRunId?: string | null;
        status?: AgentHandoff['status'];
        packet: AgentHandoff['packet'];
        resultSummary?: string | null;
    }): AgentHandoff {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newHandoff: NewAgentHandoff = {
            id: this.generateId(),
            missionId: data.missionId,
            fromRunId: data.fromRunId || null,
            toAgentId: data.toAgentId,
            toAgentName: data.toAgentName,
            toRunId: data.toRunId || null,
            status: data.status || 'created',
            packet: data.packet,
            resultSummary: data.resultSummary || null,
            createdAt: now,
            updatedAt: now,
        };

        const handoff = this.db.insert(agentHandoffs).values(newHandoff).returning().get();
        this.touchAgentMission(handoff.missionId);
        return handoff;
    }

    updateAgentHandoff(id: string, updates: Partial<Omit<AgentHandoff, 'id' | 'missionId' | 'createdAt'>>): AgentHandoff | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.db.select().from(agentHandoffs).where(eq(agentHandoffs.id, id)).get();
        if (!existing) {
            return undefined;
        }

        const result = this.db
            .update(agentHandoffs)
            .set({
                ...updates,
                updatedAt: new Date().toISOString(),
            })
            .where(eq(agentHandoffs.id, id))
            .returning()
            .get();

        if (result) {
            this.touchAgentMission(result.missionId);
        }

        return result;
    }

    getAgentCrewTimelineByThreadId(threadId: string): AgentCrewTimeline {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const missions = this.db.select().from(agentMissions).where(eq(agentMissions.threadId, threadId)).orderBy(desc(agentMissions.updatedAt)).all();

        if (missions.length === 0) {
            return { missions: [] };
        }

        const missionIds = missions.map(mission => mission.id);
        const runs = this.db.select().from(agentRuns).where(inArray(agentRuns.missionId, missionIds)).orderBy(asc(agentRuns.createdAt)).all();
        const handoffs = this.db.select().from(agentHandoffs).where(inArray(agentHandoffs.missionId, missionIds)).orderBy(asc(agentHandoffs.createdAt)).all();

        const runsByMission = new Map<string, AgentRun[]>();
        const handoffsByMission = new Map<string, AgentHandoff[]>();

        for (const run of runs) {
            const bucket = runsByMission.get(run.missionId) || [];
            bucket.push(run);
            runsByMission.set(run.missionId, bucket);
        }

        for (const handoff of handoffs) {
            const bucket = handoffsByMission.get(handoff.missionId) || [];
            bucket.push(handoff);
            handoffsByMission.set(handoff.missionId, bucket);
        }

        const timelineMissions: AgentMissionWithTimeline[] = missions.map(mission => {
            const missionRuns = runsByMission.get(mission.id) || [];
            const missionHandoffs = handoffsByMission.get(mission.id) || [];

            return {
                ...mission,
                runs: missionRuns,
                handoffs: missionHandoffs,
                summary: buildAgentMissionSummary(missionRuns),
            };
        });

        return { missions: timelineMissions };
    }

    private touchAgentMission(missionId: string): void {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        this.db.update(agentMissions).set({ updatedAt: new Date().toISOString() }).where(eq(agentMissions.id, missionId)).run();
    }

    private refreshAgentMissionStatus(missionId: string): void {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const mission = this.db.select().from(agentMissions).where(eq(agentMissions.id, missionId)).get();
        if (!mission) {
            return;
        }

        const runs = this.db.select({ status: agentRuns.status }).from(agentRuns).where(eq(agentRuns.missionId, missionId)).all();
        if (runs.length === 0) {
            return;
        }

        let nextStatus: AgentMission['status'] = 'running';
        if (runs.some(run => run.status === 'running' || run.status === 'queued')) {
            nextStatus = 'running';
        } else if (runs.some(run => run.status === 'failed' || run.status === 'cancelled')) {
            nextStatus = 'failed';
        } else if (runs.every(run => run.status === 'completed')) {
            nextStatus = 'completed';
        }

        this.db
            .update(agentMissions)
            .set({
                status: nextStatus,
                updatedAt: new Date().toISOString(),
            })
            .where(eq(agentMissions.id, missionId))
            .run();
    }

    // =========================================================================
    // Mission Sprints CRUD
    // =========================================================================

    createMissionSprint(data: {
        missionId: string;
        sprintNumber: number;
        title: string;
        description: string;
        agentId?: string | null;
        status?: MissionSprint['status'];
    }): MissionSprint {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newSprint: InsertMissionSprint = {
            id: this.generateId(),
            missionId: data.missionId,
            sprintNumber: data.sprintNumber,
            title: data.title,
            description: data.description,
            agentId: data.agentId || null,
            status: data.status || 'pending',
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(missionSprints).values(newSprint).returning().get();
    }

    updateMissionSprint(id: string, updates: Partial<Omit<MissionSprint, 'id' | 'missionId' | 'createdAt'>>): MissionSprint | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.db.select().from(missionSprints).where(eq(missionSprints.id, id)).get();
        if (!existing) {
            return undefined;
        }

        return this.db
            .update(missionSprints)
            .set({ ...updates, updatedAt: new Date().toISOString() })
            .where(eq(missionSprints.id, id))
            .returning()
            .get();
    }

    getSprintsByMissionId(missionId: string): MissionSprint[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(missionSprints).where(eq(missionSprints.missionId, missionId)).orderBy(asc(missionSprints.sprintNumber)).all();
    }

    getMissionSprintById(id: string): MissionSprint | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(missionSprints).where(eq(missionSprints.id, id)).get();
    }

    // =========================================================================
    // Sprint Contracts CRUD
    // =========================================================================

    createSprintContract(data: {
        sprintId: string;
        version?: number;
        criteria: SprintContract['criteria'];
        negotiationLog?: SprintContract['negotiationLog'];
        status?: SprintContract['status'];
    }): SprintContract {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newContract: InsertSprintContract = {
            id: this.generateId(),
            sprintId: data.sprintId,
            version: data.version || 1,
            criteria: data.criteria,
            negotiationLog: data.negotiationLog || null,
            status: data.status || 'draft',
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(sprintContracts).values(newContract).returning().get();
    }

    updateSprintContract(id: string, updates: Partial<Omit<SprintContract, 'id' | 'sprintId' | 'createdAt'>>): SprintContract | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.db.select().from(sprintContracts).where(eq(sprintContracts.id, id)).get();
        if (!existing) {
            return undefined;
        }

        return this.db
            .update(sprintContracts)
            .set({ ...updates, updatedAt: new Date().toISOString() })
            .where(eq(sprintContracts.id, id))
            .returning()
            .get();
    }

    getContractsBySprintId(sprintId: string): SprintContract[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(sprintContracts).where(eq(sprintContracts.sprintId, sprintId)).orderBy(desc(sprintContracts.version)).all();
    }

    getActiveContractForSprint(sprintId: string): SprintContract | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select()
            .from(sprintContracts)
            .where(and(eq(sprintContracts.sprintId, sprintId), eq(sprintContracts.status, 'agreed')))
            .orderBy(desc(sprintContracts.version))
            .get();
    }

    // =========================================================================
    // Sprint Evaluations CRUD
    // =========================================================================

    createSprintEvaluation(data: {
        sprintId: string;
        contractId: string;
        attemptNumber?: number;
        generatorRunId?: string | null;
        evaluatorRunId?: string | null;
        grades: SprintEvaluation['grades'];
        overallPassed: boolean;
        feedbackSummary?: string | null;
    }): SprintEvaluation {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newEvaluation: InsertSprintEvaluation = {
            id: this.generateId(),
            sprintId: data.sprintId,
            contractId: data.contractId,
            attemptNumber: data.attemptNumber || 1,
            generatorRunId: data.generatorRunId || null,
            evaluatorRunId: data.evaluatorRunId || null,
            grades: data.grades,
            overallPassed: data.overallPassed ? 1 : 0,
            feedbackSummary: data.feedbackSummary || null,
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(sprintEvaluations).values(newEvaluation).returning().get();
    }

    getEvaluationsBySprintId(sprintId: string): SprintEvaluation[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(sprintEvaluations).where(eq(sprintEvaluations.sprintId, sprintId)).orderBy(asc(sprintEvaluations.attemptNumber)).all();
    }

    getHarnessDataByMissionId(missionId: string): {
        sprints: MissionSprint[];
        contracts: SprintContract[];
        evaluations: SprintEvaluation[];
    } {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const sprints = this.getSprintsByMissionId(missionId);
        if (sprints.length === 0) {
            return { sprints: [], contracts: [], evaluations: [] };
        }

        const sprintIds = sprints.map(s => s.id);
        const contracts = this.db
            .select()
            .from(sprintContracts)
            .where(inArray(sprintContracts.sprintId, sprintIds))
            .orderBy(asc(sprintContracts.createdAt))
            .all();
        const evaluations = this.db
            .select()
            .from(sprintEvaluations)
            .where(inArray(sprintEvaluations.sprintId, sprintIds))
            .orderBy(asc(sprintEvaluations.attemptNumber))
            .all();

        return { sprints, contracts, evaluations };
    }

    createThread(
        title: string,
        model?: string,
        workspaceId?: string,
        enableArtifacts?: boolean,
        parentThreadId?: string,
        reasoningEffort?: ReasoningEffort
    ): ChatThread {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        // If artifacts mode is enabled, create a dedicated artifact workspace
        let artifactWorkspaceId: string | null = null;
        if (enableArtifacts) {
            const artifactWorkspace = this.createArtifactWorkspace(`Artifacts - ${title}`);
            artifactWorkspaceId = artifactWorkspace.id;
        }

        const newThread: NewChatThread = {
            id,
            title,
            model: model || null,
            workspaceId: workspaceId || null,
            artifactWorkspaceId,
            enableArtifacts: enableArtifacts || false,
            parentThreadId: parentThreadId || null,
            ...(reasoningEffort ? { reasoningEffort } : {}),
            isGenerating: false,
            metadata: {},
            createdAt: now,
            updatedAt: now,
        };

        const result = this.db.insert(chatThreads).values(newThread).returning().get();
        return result;
    }

    updateThread(id: string, updates: Partial<Omit<ChatThread, 'id' | 'createdAt'>>, options?: { skipUpdatedAt?: boolean }): ChatThread | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const updateData: Partial<NewChatThread> = {
            ...updates,
        };

        // Merge metadata instead of replacing
        if (updates.metadata !== undefined) {
            const existingThread = this.getThreadById(id);
            if (existingThread) {
                updateData.metadata = {
                    ...(existingThread.metadata || {}),
                    ...updates.metadata,
                };

                // An activePath entry with no message row is how a thread dies:
                // it cannot be removed later (path repair is extension-only, so
                // it never shrinks a path the user may have chosen), the thread
                // ends up with no resolvable head, generation fails silently,
                // and every message sent afterwards disappears. Rejecting it at
                // the one place paths are written means no caller can create
                // that state, whatever it thinks it is doing — an optimistic id
                // whose insert has not landed, or a subagent message that never
                // merged back.
                const nextPath = (updateData.metadata as { activePath?: unknown }).activePath;
                if (Array.isArray(nextPath) && nextPath.length > 0) {
                    const known = new Set(
                        this.db
                            .select({ id: chatMessages.id })
                            .from(chatMessages)
                            .where(eq(chatMessages.threadId, id))
                            .all()
                            .map(r => r.id)
                    );
                    const kept = (nextPath as string[]).filter(mid => known.has(mid));
                    if (kept.length !== nextPath.length) {
                        const dropped = (nextPath as string[]).filter(mid => !known.has(mid));
                        console.warn(
                            `[updateThread] Thread ${id}: refused ${dropped.length} activePath entr${dropped.length === 1 ? 'y' : 'ies'} with no message row (${dropped
                                .slice(0, 3)
                                .join(', ')}${dropped.length > 3 ? ', …' : ''})`
                        );
                        (updateData.metadata as { activePath?: unknown }).activePath = kept;
                    }
                }
            }
        }

        // If enabling artifacts and no valid artifact workspace exists, create one
        if (updates.enableArtifacts === true) {
            const existingThread = this.getThreadById(id);
            if (existingThread) {
                // Check if workspace exists and is valid
                let needsNewWorkspace = !existingThread.artifactWorkspaceId;
                if (existingThread.artifactWorkspaceId) {
                    const existingWorkspace = this.getWorkspaceById(existingThread.artifactWorkspaceId);
                    if (!existingWorkspace) {
                        console.log(`[updateThread] Artifact workspace ${existingThread.artifactWorkspaceId} not found, creating new one`);
                        needsNewWorkspace = true;
                    }
                }
                if (needsNewWorkspace) {
                    const artifactWorkspace = this.createArtifactWorkspace(`Artifacts - ${existingThread.title}`);
                    updateData.artifactWorkspaceId = artifactWorkspace.id;
                }
            }
        }

        if (!options?.skipUpdatedAt) {
            updateData.updatedAt = new Date().toISOString();
        }

        const result = this.db.update(chatThreads).set(updateData).where(eq(chatThreads.id, id)).returning().get();

        return result;
    }

    /**
     * Deletes a thread. Unless `permanent` (or the chat is incognito) its rows
     * are first copied to Recently Deleted (thread_trash), in the same
     * transaction, so restoreTrashedThread can bring it back for
     * THREAD_TRASH_RETENTION_DAYS. server-go's deleteThreadRows does the same.
     */
    deleteThread(id: string, options?: { permanent?: boolean }): boolean {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }
        const db = this.db;
        const sqlite = this.sqlite;

        return sqlite.transaction(() => {
            const row = sqlite.prepare('SELECT * FROM chat_threads WHERE id = ?').get(id) as Record<string, unknown> | undefined;
            if (row && !options?.permanent && !row.is_incognito) this.snapshotThreadToTrash(row);

            // Delete messages first (cascade should handle this, but let's be explicit)
            db.delete(chatMessages).where(eq(chatMessages.threadId, id)).run();

            // Remove FTS entries for the thread
            this.deleteFtsForThread(id);

            // Reap reference links/snippets that originate in this thread
            this.deleteReferenceDataForThread(id);
            try {
                sqlite.prepare('DELETE FROM turn_contexts WHERE thread_id = ?').run(id);
            } catch {}
            try {
                sqlite.prepare('DELETE FROM tool_approval_grants WHERE thread_id = ?').run(id);
            } catch {}

            // Then delete the thread
            const result = db.delete(chatThreads).where(eq(chatThreads.id, id)).run();

            return result.changes > 0;
        }).immediate();
    }

    /** The rows of one thread, as stored: the thread row plus THREAD_TRASH_TABLES. */
    private snapshotThreadToTrash(row: Record<string, unknown>): void {
        const sqlite = this.sqlite!;
        const threadId = String(row.id);
        const tables: Record<string, unknown[]> = { chat_threads: [row] };
        for (const table of THREAD_TRASH_TABLES) {
            try {
                tables[table] = sqlite.prepare(`SELECT * FROM ${table} WHERE thread_id = ?`).all(threadId);
            } catch {
                tables[table] = [];
            }
        }
        const messageCount = (tables.chat_messages as Array<{ parent_tool_call_id?: unknown }>).filter(m => !m.parent_tool_call_id).length;
        sqlite
            .prepare(
                `INSERT OR REPLACE INTO thread_trash (thread_id, title, workspace_id, artifact_workspace_id, message_count, deleted_at, payload)
                 VALUES (?, ?, ?, ?, ?, ?, ?)`
            )
            .run(
                threadId,
                typeof row.title === 'string' ? row.title : '',
                typeof row.workspace_id === 'string' ? row.workspace_id : null,
                typeof row.artifact_workspace_id === 'string' ? row.artifact_workspace_id : null,
                messageCount,
                new Date().toISOString(),
                JSON.stringify({ version: 1, tables })
            );
    }

    /** Recently Deleted, newest first. */
    listTrashedThreads(): TrashedThread[] {
        if (!this.sqlite) throw new Error('Database not initialized');
        const rows = this.sqlite
            .prepare('SELECT thread_id, title, message_count, deleted_at FROM thread_trash ORDER BY deleted_at DESC')
            .all() as Array<{ thread_id: string; title: string; message_count: number; deleted_at: string }>;
        return rows.map(r => ({
            id: r.thread_id,
            title: r.title,
            messageCount: r.message_count,
            deletedAt: r.deleted_at,
            expiresAt: trashExpiry(r.deleted_at),
        }));
    }

    isThreadTrashed(threadId: string): boolean {
        if (!this.sqlite) return false;
        return !!this.sqlite.prepare('SELECT 1 FROM thread_trash WHERE thread_id = ?').get(threadId);
    }

    /**
     * Puts a trashed thread back: its rows are re-inserted (columns the schema
     * no longer has are dropped; a workspace or prompt app deleted meanwhile is
     * detached) and its search index rebuilt. 'exists' = a thread with that id
     * is live (nothing written).
     */
    restoreTrashedThread(threadId: string): { status: 'restored'; thread: ChatThread } | { status: 'missing' | 'exists' } {
        if (!this.sqlite) throw new Error('Database not initialized');
        const sqlite = this.sqlite;
        const restored = sqlite.transaction((): { status: 'restored'; messages: Array<{ id: string; message: string }> } | { status: 'missing' | 'exists' } => {
            const entry = sqlite.prepare('SELECT payload FROM thread_trash WHERE thread_id = ?').get(threadId) as { payload: string } | undefined;
            if (!entry) return { status: 'missing' };
            if (sqlite.prepare('SELECT 1 FROM chat_threads WHERE id = ?').get(threadId)) return { status: 'exists' };
            const payload = JSON.parse(entry.payload) as { tables?: Record<string, Array<Record<string, unknown>>> };
            const tables = payload.tables ?? {};
            const threadRow: Record<string, unknown> = { ...(tables.chat_threads?.[0] ?? {}), id: threadId, is_generating: 0 };
            const exists = (table: string, id: unknown) => typeof id === 'string' && !!sqlite.prepare(`SELECT 1 FROM ${table} WHERE id = ?`).get(id);
            for (const col of ['workspace_id', 'artifact_workspace_id']) {
                if (threadRow[col] != null && !exists('workspaces', threadRow[col])) threadRow[col] = null;
            }
            if (threadRow.prompt_app_id != null && !exists('prompt_apps', threadRow.prompt_app_id)) threadRow.prompt_app_id = null;
            this.insertRawRows('chat_threads', [threadRow], false);
            const messages = (tables.chat_messages ?? []).filter(m => m.thread_id === threadId);
            this.insertRawRows('chat_messages', messages, false);
            for (const table of THREAD_TRASH_TABLES) {
                if (table === 'chat_messages') continue;
                try {
                    this.insertRawRows(
                        table,
                        (tables[table] ?? []).filter(r => r.thread_id === threadId),
                        true
                    );
                } catch (err) {
                    console.warn(`[ThreadTrash] restore ${threadId}: ${table} rows not restored:`, err);
                }
            }
            sqlite.prepare('DELETE FROM thread_trash WHERE thread_id = ?').run(threadId);
            return { status: 'restored', messages: messages.map(m => ({ id: String(m.id), message: String(m.message ?? '') })) };
        }).immediate();
        if (restored.status !== 'restored') return restored;
        // Derived indexes, after the commit (as addMessage does).
        for (const m of restored.messages) {
            this.updateFtsForMessage(m.id, threadId, m.message);
            const row = this.getMessageById(m.id);
            if (row) {
                try {
                    this.syncGalleryImagesForMessage(row);
                } catch {}
            }
        }
        const thread = this.getThreadById(threadId);
        if (!thread) return { status: 'missing' };
        return { status: 'restored', thread };
    }

    /** Inserts rows read with SELECT *, keeping only the columns `table` has now. */
    private insertRawRows(table: string, rows: Array<Record<string, unknown>>, orIgnore: boolean): void {
        if (rows.length === 0) return;
        const sqlite = this.sqlite!;
        const have = new Set((sqlite.prepare(`PRAGMA table_info(${table})`).all() as Array<{ name: string }>).map(c => c.name));
        const statements = new Map<string, Database.Statement>();
        for (const row of rows) {
            const cols = Object.keys(row).filter(c => have.has(c));
            if (cols.length === 0) continue;
            const key = cols.join(',');
            let stmt = statements.get(key);
            if (!stmt) {
                stmt = sqlite.prepare(
                    `INSERT ${orIgnore ? 'OR IGNORE ' : ''}INTO ${table} (${cols.map(c => `"${c}"`).join(', ')}) VALUES (${cols.map(() => '?').join(', ')})`
                );
                statements.set(key, stmt);
            }
            stmt.run(
                ...cols.map(c => {
                    const v = row[c];
                    if (v === undefined) return null;
                    if (typeof v === 'boolean') return v ? 1 : 0;
                    if (v !== null && typeof v === 'object') return JSON.stringify(v);
                    return v;
                })
            );
        }
    }

    /**
     * Drops a Recently Deleted entry for good. Returns the workspaces the
     * thread used (the caller trashes a chat-only folder nobody uses any more),
     * or null when there was no such entry.
     */
    purgeTrashedThread(threadId: string): { workspaceIds: string[] } | null {
        if (!this.sqlite) throw new Error('Database not initialized');
        const row = this.sqlite.prepare('DELETE FROM thread_trash WHERE thread_id = ? RETURNING workspace_id, artifact_workspace_id').get(threadId) as
            | { workspace_id: string | null; artifact_workspace_id: string | null }
            | undefined;
        if (!row) return null;
        return { workspaceIds: [row.workspace_id, row.artifact_workspace_id].filter((w): w is string => !!w) };
    }

    /** Purges entries deleted more than THREAD_TRASH_RETENTION_DAYS before `now`. */
    purgeExpiredTrashedThreads(now: number = Date.now()): Array<{ threadId: string; workspaceIds: string[] }> {
        if (!this.sqlite) throw new Error('Database not initialized');
        const cutoff = new Date(now - THREAD_TRASH_RETENTION_DAYS * 24 * 60 * 60 * 1000).toISOString();
        const rows = this.sqlite.prepare('DELETE FROM thread_trash WHERE deleted_at < ? RETURNING thread_id, workspace_id, artifact_workspace_id').all(cutoff) as Array<{
            thread_id: string;
            workspace_id: string | null;
            artifact_workspace_id: string | null;
        }>;
        return rows.map(r => ({ threadId: r.thread_id, workspaceIds: [r.workspace_id, r.artifact_workspace_id].filter((w): w is string => !!w) }));
    }

    // Chat Messages CRUD
    /** A thread's messages created in [from, to) (ISO strings), oldest first: /api/personal/today. */
    getMessagesCreatedBetween(threadId: string, from: string, to: string): ChatMessage[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db
            .select()
            .from(chatMessages)
            .where(and(eq(chatMessages.threadId, threadId), sql`${chatMessages.createdAt} >= ${from}`, sql`${chatMessages.createdAt} < ${to}`))
            .orderBy(asc(chatMessages.createdAt))
            .limit(5000)
            .all();
    }

    getMessagesByThreadId(threadId: string): ChatMessage[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(chatMessages).where(eq(chatMessages.threadId, threadId)).orderBy(asc(chatMessages.timestamp)).all();
    }

    /**
     * The rows the model actually sees: the thread's active path, in path order.
     * Every row of a thread also holds subagent transcripts and abandoned
     * branches; anything that measures or compacts the context must read this,
     * not getMessagesByThreadId (a 104-row thread with an 84-row path gauged 468%).
     */
    getActivePathMessages(threadId: string): ChatMessage[] {
        return this.getThreadWithMessages(threadId)?.messages ?? [];
    }

    getThreadsInMessageTimeRange(startAt: string, endAt: string, limit = 100) {
        if (!this.sqlite) throw new Error('Database not initialized');
        // Timestamps/IDs only. Never scan/parse multi-MB message bodies in JS.
        return this.sqlite
            .prepare(
                `SELECT t.id, t.title, t.workspace_id AS workspaceId,
            MIN(m.created_at) AS firstMessageAt, MAX(m.created_at) AS lastMessageAt
            FROM chat_messages m JOIN chat_threads t ON t.id = m.thread_id
            WHERE m.created_at >= ? AND m.created_at < ? AND m.parent_tool_call_id IS NULL
              AND COALESCE(t.is_incognito, 0) = 0 AND COALESCE(json_extract(t.metadata, '$.isCron'), 0) = 0
              AND (json_type(t.metadata, '$.activePath') IS NULL OR EXISTS (
                  SELECT 1 FROM json_each(t.metadata, '$.activePath') p WHERE p.value = m.id))
            GROUP BY t.id ORDER BY lastMessageAt DESC LIMIT ?`
            )
            .all(startAt, endAt, limit) as Array<{
            id: string;
            title: string;
            workspaceId: string | null;
            firstMessageAt: string;
            lastMessageAt: string;
        }>;
    }

    /** Bounded original-text retrieval; never load a whole image-heavy thread to page it. */
    getMessagePageByThreadId(threadId: string, offset: number, limit: number) {
        if (!this.db) throw new Error('Database not initialized');
        const thread = this.getThreadById(threadId);
        const path = thread?.metadata?.activePath;
        if (Array.isArray(path)) {
            const ids = path.filter((id): id is string => typeof id === 'string');
            const pageIds = ids.slice(offset, offset + limit);
            const rows = pageIds.length
                ? this.db
                      .select()
                      .from(chatMessages)
                      .where(and(eq(chatMessages.threadId, threadId), inArray(chatMessages.id, pageIds)))
                      .all()
                : [];
            const byId = new Map(rows.map(row => [row.id, row]));
            return {
                messages: pageIds.flatMap(id => (byId.has(id) ? [byId.get(id)!] : [])),
                total: ids.length,
                scope: 'active-path' as const,
                missingMessageIds: pageIds.filter(id => !byId.has(id)),
            };
        }
        const condition = and(eq(chatMessages.threadId, threadId), isNull(chatMessages.parentToolCallId));
        const total =
            this.db
                .select({ count: sql<number>`count(*)` })
                .from(chatMessages)
                .where(condition)
                .get()?.count ?? 0;
        return {
            messages: this.db
                .select()
                .from(chatMessages)
                .where(condition)
                .orderBy(asc(chatMessages.timestamp), asc(chatMessages.id))
                .limit(limit)
                .offset(offset)
                .all(),
            total,
            scope: 'stored-versions' as const,
            missingMessageIds: [] as string[],
        };
    }

    /**
     * Fetch only the newest message of a thread. Startup recovery inspects just
     * the last message of recently-active threads — loading the whole thread
     * (every multi-MB JSON row) for that check froze the main process at launch.
     */
    getLastMessageByThreadId(threadId: string): ChatMessage | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(chatMessages).where(eq(chatMessages.threadId, threadId)).orderBy(desc(chatMessages.timestamp)).limit(1).get();
    }

    /**
     * Fetch the newest N messages of a thread in descending timestamp order
     * (used by startup recovery's crash-loop guard).
     */
    getRecentMessagesByThreadId(threadId: string, limit: number): ChatMessage[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(chatMessages).where(eq(chatMessages.threadId, threadId)).orderBy(desc(chatMessages.timestamp)).limit(limit).all();
    }
    /**
     * Fetch only the messages that can contribute to diff stats (Edit/Write tool
     * calls), including subagent messages. The SQL LIKE prefilter lets SQLite
     * scan the JSON in C instead of materialising and JSON-parsing every row in
     * JS — most threads have zero matches. False positives (a message merely
     * mentioning "tool-Edit" in text) are harmless: the caller inspects parts.
     */
    getDiffToolMessagesByThreadId(threadId: string): ChatMessage[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select()
            .from(chatMessages)
            .where(and(eq(chatMessages.threadId, threadId), sql`(${chatMessages.message} LIKE '%tool-Edit%' OR ${chatMessages.message} LIKE '%tool-Write%')`))
            .orderBy(asc(chatMessages.timestamp))
            .all();
    }

    // Lightweight version info query - only fetches id, slotId, createdAt (no message content)
    getMessageVersionInfoByThreadId(threadId: string): Array<{ id: string; slotId: string | null; createdAt: string }> {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select({
                id: chatMessages.id,
                slotId: chatMessages.slotId,
                createdAt: chatMessages.createdAt,
            })
            .from(chatMessages)
            .where(eq(chatMessages.threadId, threadId))
            .orderBy(asc(chatMessages.timestamp))
            .all();
    }

    // Lightweight metadata query - only fetches id and metadata (no message content)
    // Used for accumulating autoSelectedSkills without loading full message data
    getMessageMetadataByThreadId(threadId: string): Array<{ id: string; metadata: any }> {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select({
                id: chatMessages.id,
                metadata: chatMessages.metadata,
            })
            .from(chatMessages)
            .where(eq(chatMessages.threadId, threadId))
            .orderBy(asc(chatMessages.timestamp))
            .all();
    }

    // Get assistant messages with thread info for gallery (with pagination support)
    // Returns messages that contain image parts
    getAssistantMessagesWithImages(options?: { limit?: number; offset?: number }): {
        messages: Array<ChatMessage & { threadTitle: string }>;
        total: number;
    } {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        // Join messages with threads to get thread title in one query
        // Filter for messages that likely contain images (assistant messages with parts)
        const results = this.db
            .select({
                id: chatMessages.id,
                threadId: chatMessages.threadId,
                message: chatMessages.message,
                timestamp: chatMessages.timestamp,
                metadata: chatMessages.metadata,
                parentId: chatMessages.parentId,
                slotId: chatMessages.slotId,
                depth: chatMessages.depth,
                parentToolCallId: chatMessages.parentToolCallId,
                createdAt: chatMessages.createdAt,
                updatedAt: chatMessages.updatedAt,
                threadTitle: chatThreads.title,
            })
            .from(chatMessages)
            .innerJoin(chatThreads, eq(chatMessages.threadId, chatThreads.id))
            .orderBy(desc(chatMessages.createdAt))
            .all();

        // Filter for assistant messages with image parts in memory
        // This is more efficient than parsing JSON in SQL
        const filtered = results.filter(msg => {
            if (msg.message.role !== 'assistant') return false;
            const parts = msg.message.parts;
            if (!parts || !Array.isArray(parts)) return false;

            return parts.some(
                part =>
                    typeof part === 'object' &&
                    part !== null &&
                    'type' in part &&
                    part.type === 'file' &&
                    'mediaType' in part &&
                    typeof part.mediaType === 'string' &&
                    part.mediaType.includes('image')
            );
        });

        const total = filtered.length;

        // Apply pagination if provided
        if (options?.limit !== undefined) {
            const offset = options.offset ?? 0;
            return {
                messages: filtered.slice(offset, offset + options.limit),
                total,
            };
        }

        return { messages: filtered, total };
    }

    // Legacy method for backward compatibility
    getAllAssistantMessagesWithImages(): Array<ChatMessage & { threadTitle: string }> {
        return this.getAssistantMessagesWithImages().messages;
    }

    addMessage(
        threadId: string,
        uiMesssage: UIMessage,
        options?: {
            parentId?: string | null;
            slotId?: string | null;
            depth?: number | null;
            appendToActivePath?: boolean;
            replaceAtMessageId?: string;
            metadata?: ChatMessageMetadata;
            parentToolCallId?: string | null;
            /**
             * Skip the full-text index rebuild. Mid-stream writes land about
             * once a second, and each one DELETEs the FTS row, re-tokenises the
             * entire message text (CJK segmentation included) and INSERTs it
             * back — synchronously, on the main thread, while that same thread
             * is the only consumer draining the model stream. Nobody can search
             * a message that is still being written, so the index only has to
             * be correct once the turn ends.
             */
            skipFtsIndex?: boolean;
        }
    ): [ChatMessage, boolean] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        if (!this.sqlite) {
            throw new Error('SQLite database not initialized');
        }

        const messageId = `${threadId}--${uiMesssage.id}`;
        const message = this.getMessageById(messageId);

        if (message) {
            this.db.update(chatMessages).set({ message: uiMesssage }).where(eq(chatMessages.id, messageId)).run();
            const updated = { ...message, message: uiMesssage };
            // Keep gallery cache in sync for updated assistant messages (e.g., image arrives late in stream)
            this.syncGalleryImagesForMessage(updated);
            // Update FTS index — unless the caller is mid-stream and will
            // reindex when the message settles.
            if (!options?.skipFtsIndex) this.updateFtsForMessage(messageId, threadId, uiMesssage);
            return [updated, true];
        }

        const resolvedMetadata = options?.metadata ?? {};
        const newMessage: NewChatMessage = {
            id: messageId,
            threadId,
            message: uiMesssage,
            timestamp: new Date().toISOString(),
            metadata: resolvedMetadata && typeof resolvedMetadata === 'object' ? resolvedMetadata : {},
            createdAt: new Date().toISOString(),
            updatedAt: new Date().toISOString(),
            parentId: options?.parentId ?? null,
            slotId: options?.slotId ?? messageId,
            depth: options?.depth ?? 0,
            parentToolCallId: options?.parentToolCallId ?? null,
        };

        // Retrying/editing used to truncate activePath at generation START and
        // insert the replacement only on the first stream chunk (or, for image
        // models, after a minutes-long request). Entering the thread during that
        // window made the DB itself return only the prefix. Make truncation + row
        // insert + path append one SQLite transaction so no reader can observe a
        // destructive intermediate state and a crash cannot strand the path.
        const persist = this.sqlite.transaction(() => {
            if (options?.replaceAtMessageId) {
                this.beginReplaceAtSlot(threadId, options.replaceAtMessageId);
            }

            const inserted = this.db!.insert(chatMessages).values(newMessage).returning().get();
            if (isUserParticipation(inserted)) {
                const thread = this.getThreadById(threadId)!;
                const previous = thread.metadata?.chronology;
                this.updateThread(
                    threadId,
                    {
                        metadata: {
                            chronology: {
                                firstUserMessageAt: previous?.firstUserMessageAt || inserted.createdAt,
                                lastUserMessageAt: inserted.createdAt,
                                // Existing threads without a full read have an unknown first
                                // boundary until getThreadWithMessages computes the active path.
                                coverage: previous?.coverage || 'observed-since-update',
                            },
                        },
                    },
                    { skipUpdatedAt: true }
                );
            }

            // Update thread's updated_at timestamp
            this.db!.update(chatThreads).set({ updatedAt: new Date().toISOString() }).where(eq(chatThreads.id, threadId)).run();

            // Append to active path if requested (used for normal sends and retries)
            if (options?.appendToActivePath) {
                const thread = this.getThreadById(threadId)!;
                const meta = (thread.metadata || {}) as any;
                const activePath: string[] = Array.isArray(meta.activePath) ? [...meta.activePath] : [];
                activePath.push(inserted.id);
                const newMeta = { ...meta, activePath };
                this.updateThread(threadId, { metadata: newMeta });
            }

            return inserted;
        });
        const result = persist.immediate();

        // Keep gallery cache in sync (only assistant images will be stored)
        this.syncGalleryImagesForMessage(result);

        // Update FTS index (brand-new row: no prior FTS entry to delete)
        if (!options?.skipFtsIndex) {
            this.updateFtsForMessage(messageId, threadId, uiMesssage, { skipDelete: true });
        }

        if (isUserParticipation(result)) void indexMessageTimeClues(this, result.id).catch(() => {});

        return [result, false];
    }

    /**
     * Find a bounded batch of legacy messages whose stored JSON still contains a
     * either a `data:...;base64,` file URL or a tool-result
     * `image_base64` field. Used by the one-shot startup migration in server.ts
     * to convert legacy base64 image payloads into gallery_cache references.
     * Returns the raw ChatMessage rows; the caller passes each to
     * extractAndPersistImages({ persistToDb: true }).
     *
     * Uses LIKE — fast enough on the typical local DB; bounded so a huge legacy
     * DB doesn't stall startup.
     */
    findMessagesWithLegacyBase64Images(limit: number): ChatMessage[] {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.db
            .select()
            .from(chatMessages)
            .where(sql`${chatMessages.message} LIKE '%;base64,%' OR ${chatMessages.message} LIKE '%"image_base64"%'`)
            .limit(limit)
            .all();
    }

    /**
     * Cheap row-id probe: returns IDs of messages whose JSON contains a
     * legacy base64 payload, without loading the giant `message` column. Used
     * by the legacy-image migration to walk candidates one at a time
     * instead of loading hundreds of MB in a single `.all()` call.
     */
    findMessageIdsWithLegacyBase64Images(limit: number): string[] {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.db
            .select({ id: chatMessages.id })
            .from(chatMessages)
            .where(sql`${chatMessages.message} LIKE '%;base64,%' OR ${chatMessages.message} LIKE '%"image_base64"%'`)
            .limit(limit)
            .all()
            .map(r => r.id);
    }

    /** Highest chat_messages rowid (0 when empty); bounds a ranged scan. */
    getDatabasePath(): string {
        return this.dbPath;
    }

    /**
     * Serves the activity rotator's "oldest N of a tier" (ORDER BY timestamp
     * LIMIT) without reading the whole tier into a temp B-tree: 520 ms
     * cold-cache on 25k snapshots. Building it reads every snapshot row once
     * (463 ms measured), so it is created after the first screen
     * (server.ts startup steps), not in createTables.
     */
    ensureActivitySnapshotTierTimeIndex(): void {
        if (!this.sqlite) throw new Error('Database not initialized');
        this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_activity_snapshots_tier_time ON activity_snapshots(storage_tier, timestamp)');
    }

    /**
     * Serves ActivityStore.listOcrWithEmbeddings (ORDER BY created_at DESC LIMIT N
     * WHERE embedding IS NOT NULL) without scanning & temp-sorting every OCR frame.
     * Created after first paint (same deferred pattern as idx_activity_snapshots_tier_time).
     */
    ensureActivityOcrEmbeddedTimeIndex(): void {
        if (!this.sqlite) throw new Error('Database not initialized');
        this.sqlite.exec(
            'CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_embedded_time ON activity_ocr_frames(created_at DESC) WHERE embedding IS NOT NULL'
        );
    }

    /**
     * Serves ActivityStore.getSession short-prefix lookups with an ASCII
     * case-insensitive B-tree range seek instead of scanning activity_sessions.
     * Created after first paint so schema golden snapshots stay untouched.
     */
    ensureActivitySessionIdLowerIndex(): void {
        if (!this.sqlite) throw new Error('Database not initialized');
        this.sqlite.exec('CREATE INDEX IF NOT EXISTS idx_activity_sessions_id_lower ON activity_sessions(LOWER(id))');
    }

    /**
     * Post-first-paint B-tree indexes matching Go `ensureDeferredQueryIndexes`:
     * eliminates full table scans on usage timestamp windows, idle TTL pruning,
     * `channel_mappings` lookups + unindexed FK `ON DELETE CASCADE`, and sorted
     * snapshot/thread/memory listings without modifying `schema.golden`.
     */
    ensureDeferredQueryIndexes(): void {
        if (!this.sqlite) throw new Error('Database not initialized');
        const ddls: Array<[string, string]> = [
            ['activity_snapshots', 'CREATE INDEX IF NOT EXISTS idx_activity_snapshots_session_created ON activity_snapshots(session_id, created_at)'],
            ['aux_usage_records', 'CREATE INDEX IF NOT EXISTS idx_aux_usage_records_timestamp ON aux_usage_records(timestamp)'],
            ['aux_usage_records', 'CREATE INDEX IF NOT EXISTS idx_aux_usage_records_created_at ON aux_usage_records(created_at)'],
            ['usage_records', 'CREATE INDEX IF NOT EXISTS idx_usage_records_timestamp ON usage_records(timestamp)'],
            ['agent_op_trace_steps', 'CREATE INDEX IF NOT EXISTS idx_agent_op_trace_steps_created_at ON agent_op_trace_steps(created_at)'],
            ['model_capabilities_cache', 'CREATE INDEX IF NOT EXISTS idx_model_capabilities_cache_updated_at ON model_capabilities_cache(updated_at)'],
            ['channel_mappings', 'CREATE INDEX IF NOT EXISTS idx_channel_mappings_thread_active ON channel_mappings(thread_id, is_active)'],
            [
                'channel_mappings',
                'CREATE INDEX IF NOT EXISTS idx_channel_mappings_platform_chat_user ON channel_mappings(platform, external_chat_id, external_user_id)',
            ],
            ['channel_mappings', 'CREATE INDEX IF NOT EXISTS idx_channel_mappings_ext_chat_active ON channel_mappings(external_chat_id, is_active)'],
            ['chat_threads', 'CREATE INDEX IF NOT EXISTS idx_threads_workspace_updated ON chat_threads(workspace_id, updated_at)'],
            ['memories', 'CREATE INDEX IF NOT EXISTS idx_memories_user_updated ON memories(user_id, updated_at)'],
            ['activity_events', 'CREATE INDEX IF NOT EXISTS idx_activity_events_session_kind_ts ON activity_events(session_id, kind, timestamp, app_name)'],
        ];
        const tableCheck = this.sqlite.prepare("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ? LIMIT 1");
        const checked = new Map<string, boolean>();
        for (const [table, ddl] of ddls) {
            let exists = checked.get(table);
            if (exists === undefined) {
                exists = !!tableCheck.get(table);
                checked.set(table, exists);
            }
            if (!exists) continue;
            try {
                this.sqlite.exec(ddl);
            } catch {
                // Non-fatal: deferred optimization index may be skipped on older schemas.
            }
        }
        // Populate sqlite_stat1 once for usage tables so SQLite chooses
        // idx_*_timestamp range seeks over scanning idx_*_model_date on
        // open-ended `WHERE timestamp >= ? GROUP BY model, day` queries.
        const hasStat1 = !!tableCheck.get('sqlite_stat1');
        const statCheck = hasStat1 ? this.sqlite.prepare('SELECT 1 FROM sqlite_stat1 WHERE idx = ? LIMIT 1') : null;
        for (const [table, idx] of [
            ['aux_usage_records', 'idx_aux_usage_records_timestamp'],
            ['usage_records', 'idx_usage_records_timestamp'],
            ['activity_events', 'idx_activity_events_session_kind_ts'],
        ] as const) {
            if (!checked.get(table)) continue;
            if (statCheck && statCheck.get(idx)) continue;
            try {
                this.sqlite.exec(`ANALYZE ${table}`);
            } catch {
                // Non-fatal on read-only or restricted connections.
            }
        }
    }

    /**
     * Deferred persistent `messages_fts_map(message_id, thread_id, fts_rowid)` table
     * + one-time orphan cleanup. Created after first paint so startup is never
     * blocked and `server-go/internal/schema` golden snapshots stay byte-identical.
     * Eliminates O(N) UNINDEXED FTS5 scans on thread delete (~1,800x) and cold
     * post-restart message updates, while reaping dead orphan rows from `messages_fts`.
     */
    ensureMessagesFtsMap(): { mapped: number; orphansReaped: number } {
        if (!this.sqlite) throw new Error('Database not initialized');
        const sqlite = this.sqlite;
        sqlite.exec(`
            CREATE TABLE IF NOT EXISTS messages_fts_map (
                message_id TEXT PRIMARY KEY,
                thread_id TEXT NOT NULL,
                fts_rowid INTEGER NOT NULL
            );
            CREATE INDEX IF NOT EXISTS idx_messages_fts_map_thread ON messages_fts_map(thread_id);
            CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_fts_map_rowid ON messages_fts_map(fts_rowid);
        `);
        if (this.isFtsMapReady() || this.isFtsContentless()) {
            return { mapped: 0, orphansReaped: 0 };
        }
        const liveIds = new Set<string>();
        for (const r of sqlite.prepare('SELECT id FROM chat_messages').all() as Array<{ id: string }>) {
            liveIds.add(r.id);
        }
        const ftsRows = sqlite.prepare('SELECT rowid, message_id, thread_id FROM messages_fts').all() as Array<{
            rowid: number;
            message_id: string;
            thread_id: string;
        }>;
        // Keep newest rowid per live message_id; reap orphans and historical duplicates.
        const latestByMsg = new Map<string, { rowid: number; thread_id: string }>();
        const deadRowids: number[] = [];
        for (const r of ftsRows) {
            if (!liveIds.has(r.message_id)) {
                deadRowids.push(r.rowid);
                continue;
            }
            const prev = latestByMsg.get(r.message_id);
            if (prev) {
                if (r.rowid > prev.rowid) {
                    deadRowids.push(prev.rowid);
                    latestByMsg.set(r.message_id, { rowid: r.rowid, thread_id: r.thread_id });
                } else {
                    deadRowids.push(r.rowid);
                }
            } else {
                latestByMsg.set(r.message_id, { rowid: r.rowid, thread_id: r.thread_id });
            }
        }
        const delFts = sqlite.prepare('DELETE FROM messages_fts WHERE rowid = ?');
        const putMap = sqlite.prepare('INSERT OR REPLACE INTO messages_fts_map (message_id, thread_id, fts_rowid) VALUES (?, ?, ?)');
        sqlite.transaction(() => {
            for (const rid of deadRowids) delFts.run(rid);
            sqlite.prepare('DELETE FROM messages_fts_map').run();
            for (const [mid, v] of latestByMsg) {
                putMap.run(mid, v.thread_id, v.rowid);
            }
            sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('fts_map_v1', '1')").run();
        }).immediate();
        this.ftsMapReadyCache = true;
        return { mapped: latestByMsg.size, orphansReaped: deadRowids.length };
    }

    /**
     * Deferred upgrade of `messages_fts` to `content='', contentless_delete=1`
     * (~53 MiB saved by eliminating `messages_fts_content`). Preserves every
     * `fts_rowid` identically without re-running jieba tokenization; searches
     * and deletes join via `idx_messages_fts_map_rowid`.
     * Set `ALMA_NO_MESSAGES_FTS_CONTENTLESS=1` to skip upgrading.
     */
    ensureMessagesFtsContentless(): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        if (process.env.ALMA_NO_MESSAGES_FTS_CONTENTLESS === '1') return 0;
        const sqlite = this.sqlite;
        if (!this.isFtsMapReady()) return 0;
        sqlite.exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_fts_map_rowid ON messages_fts_map(fts_rowid)`);
        if (this.isFtsContentless()) return 0;
        const tbl = sqlite.prepare("SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'messages_fts'").get() as
            | { sql?: string }
            | undefined;
        if (!tbl?.sql) return 0;
        if (tbl.sql.toLowerCase().includes("content=''")) {
            sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('messages_fts_contentless', '1')").run();
            this.ftsContentlessCache = true;
            return 0;
        }
        let migrated = 0;
        sqlite.transaction(() => {
            const check = sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'messages_fts_contentless'").get() as
                | { value?: string }
                | undefined;
            if (check?.value === '1') return;
            sqlite.exec('DROP TABLE IF EXISTS messages_fts_new');
            sqlite.exec(`
                CREATE VIRTUAL TABLE messages_fts_new USING fts5(
                    message_id UNINDEXED,
                    thread_id UNINDEXED,
                    content,
                    content='',
                    contentless_delete=1
                )
            `);
            const res = sqlite
                .prepare(
                    `INSERT INTO messages_fts_new(rowid, message_id, thread_id, content)
                     SELECT f.rowid, m.message_id, m.thread_id, f.content
                     FROM messages_fts f
                     JOIN messages_fts_map m ON m.fts_rowid = f.rowid`
                )
                .run();
            sqlite.exec('DROP TABLE messages_fts');
            sqlite.exec('ALTER TABLE messages_fts_new RENAME TO messages_fts');
            sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('messages_fts_contentless', '1')").run();
            migrated = Number(res.changes) || 0;
        }).immediate();
        this.ftsContentlessCache = true;
        return migrated;
    }

    /**
     * Deferred trigram FTS5 index over `activity_ocr_frames(text)`.
     * Defaults to external-content (`ocr_fts_trigram = '2'`, trigger-synced)
     * to eliminate `activity_ocr_fts_content` (~16.4 MiB on real DBs).
     * Set `ALMA_NO_OCR_FTS_EXT_CONTENT=1` to keep/create standalone v1 (`'1'`).
     */
    ensureActivityOcrFts(): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        const sqlite = this.sqlite;
        sqlite.exec(`CREATE INDEX IF NOT EXISTS idx_activity_ocr_frames_session_created ON activity_ocr_frames(session_id, created_at)`);
        const done = sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'ocr_fts_trigram'").get() as { value?: string } | undefined;
        if (process.env.ALMA_NO_OCR_FTS_EXT_CONTENT === '1') {
            if (done?.value === '1' || done?.value === '2') return 0;
            sqlite.exec(`CREATE VIRTUAL TABLE IF NOT EXISTS activity_ocr_fts USING fts5(frame_id UNINDEXED, text, tokenize='trigram')`);
            const rows = sqlite.prepare("SELECT id, text FROM activity_ocr_frames WHERE text != ''").all() as Array<{ id: string; text: string }>;
            const ins = sqlite.prepare('INSERT INTO activity_ocr_fts (frame_id, text) VALUES (?, ?)');
            sqlite.transaction(() => {
                sqlite.prepare('DELETE FROM activity_ocr_fts').run();
                for (const r of rows) ins.run(r.id, r.text);
                sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('ocr_fts_trigram', '1')").run();
            }).immediate();
            return rows.length;
        }
        const trigCount = sqlite
            .prepare(
                `SELECT COUNT(*) AS c FROM sqlite_master WHERE type = 'trigger'
                 AND name IN ('trg_activity_ocr_fts_ai','trg_activity_ocr_fts_ad','trg_activity_ocr_fts_au')`
            )
            .get() as { c?: number } | undefined;
        if (done?.value === '2' && trigCount?.c === 3) return 0;
        let indexed = 0;
        sqlite.transaction(() => {
            sqlite.exec(`
                DROP TRIGGER IF EXISTS trg_activity_ocr_fts_ai;
                DROP TRIGGER IF EXISTS trg_activity_ocr_fts_ad;
                DROP TRIGGER IF EXISTS trg_activity_ocr_fts_au;
                DROP TABLE IF EXISTS activity_ocr_fts;
                CREATE VIRTUAL TABLE activity_ocr_fts USING fts5(
                    text,
                    content='activity_ocr_frames',
                    content_rowid='rowid',
                    tokenize='trigram'
                );
                CREATE TRIGGER trg_activity_ocr_fts_ai
                AFTER INSERT ON activity_ocr_frames
                WHEN COALESCE(NEW.text, '') != ''
                BEGIN
                    INSERT INTO activity_ocr_fts(rowid, text) VALUES (NEW.rowid, NEW.text);
                END;
                CREATE TRIGGER trg_activity_ocr_fts_ad
                AFTER DELETE ON activity_ocr_frames
                WHEN COALESCE(OLD.text, '') != ''
                BEGIN
                    INSERT INTO activity_ocr_fts(activity_ocr_fts, rowid, text) VALUES ('delete', OLD.rowid, OLD.text);
                END;
                CREATE TRIGGER trg_activity_ocr_fts_au
                AFTER UPDATE OF text ON activity_ocr_frames
                WHEN COALESCE(OLD.text, '') != COALESCE(NEW.text, '')
                BEGIN
                    INSERT INTO activity_ocr_fts(activity_ocr_fts, rowid, text)
                    SELECT 'delete', OLD.rowid, OLD.text WHERE COALESCE(OLD.text, '') != '';
                    INSERT INTO activity_ocr_fts(rowid, text)
                    SELECT NEW.rowid, NEW.text WHERE COALESCE(NEW.text, '') != '';
                END;
            `);
            const res = sqlite
                .prepare("INSERT INTO activity_ocr_fts(rowid, text) SELECT rowid, text FROM activity_ocr_frames WHERE COALESCE(text, '') != ''")
                .run();
            sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('ocr_fts_trigram', '2')").run();
            indexed = Number(res.changes) || 0;
        }).immediate();
        return indexed;
    }

    /**
     * Deferred O(1) total `size_bytes` counter for `activity_snapshots` kept in
     * sync by SQLite triggers (including ON DELETE CASCADE from `activity_sessions`).
     */
    ensureActivitySnapshotStats(): boolean {
        if (!this.sqlite) throw new Error('Database not initialized');
        const sqlite = this.sqlite;
        const hasVal = sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'activity_snapshots_total_bytes'").get() as
            | { value?: string }
            | undefined;
        const trigCount = sqlite
            .prepare(
                `SELECT COUNT(*) AS c FROM sqlite_master WHERE type = 'trigger'
                 AND name IN ('trg_activity_snapshots_bytes_ai','trg_activity_snapshots_bytes_ad','trg_activity_snapshots_bytes_au')`
            )
            .get() as { c?: number } | undefined;
        if (hasVal?.value !== undefined && trigCount?.c === 3) return false;
        sqlite.transaction(() => {
            sqlite.exec(`
                CREATE TRIGGER IF NOT EXISTS trg_activity_snapshots_bytes_ai
                AFTER INSERT ON activity_snapshots
                BEGIN
                    UPDATE fts_metadata
                       SET value = CAST(CAST(value AS INTEGER) + COALESCE(NEW.size_bytes, 0) AS TEXT)
                     WHERE key = 'activity_snapshots_total_bytes';
                END;
                CREATE TRIGGER IF NOT EXISTS trg_activity_snapshots_bytes_ad
                AFTER DELETE ON activity_snapshots
                BEGIN
                    UPDATE fts_metadata
                       SET value = CAST(MAX(0, CAST(value AS INTEGER) - COALESCE(OLD.size_bytes, 0)) AS TEXT)
                     WHERE key = 'activity_snapshots_total_bytes';
                END;
                CREATE TRIGGER IF NOT EXISTS trg_activity_snapshots_bytes_au
                AFTER UPDATE OF size_bytes ON activity_snapshots
                WHEN COALESCE(OLD.size_bytes, 0) != COALESCE(NEW.size_bytes, 0)
                BEGIN
                    UPDATE fts_metadata
                       SET value = CAST(MAX(0, CAST(value AS INTEGER) - COALESCE(OLD.size_bytes, 0) + COALESCE(NEW.size_bytes, 0)) AS TEXT)
                     WHERE key = 'activity_snapshots_total_bytes';
                END;
                INSERT OR REPLACE INTO fts_metadata (key, value)
                VALUES ('activity_snapshots_total_bytes', CAST((SELECT COALESCE(SUM(size_bytes), 0) FROM activity_snapshots) AS TEXT));
            `);
        }).immediate();
        return true;
    }

    /**
     * Deferred trigram FTS5 index over `chat_threads(title)` with O(log N)
     * rowid-keyed sync triggers so title substring searches avoid full scans.
     */
    ensureChatThreadsTitleFts(): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        const sqlite = this.sqlite;
        const done = sqlite.prepare("SELECT value FROM fts_metadata WHERE key = 'threads_title_fts_trigram'").get() as
            | { value?: string }
            | undefined;
        if (done?.value === '1') return 0;
        sqlite.exec(`CREATE VIRTUAL TABLE IF NOT EXISTS chat_threads_title_fts USING fts5(thread_id UNINDEXED, title, tokenize='trigram')`);
        let count = 0;
        sqlite.transaction(() => {
            sqlite.exec(`
                CREATE TRIGGER IF NOT EXISTS trg_chat_threads_title_fts_ai
                AFTER INSERT ON chat_threads
                WHEN NEW.title IS NOT NULL AND NEW.title != ''
                BEGIN
                    INSERT OR REPLACE INTO chat_threads_title_fts (rowid, thread_id, title) VALUES (NEW.rowid, NEW.id, NEW.title);
                END;
                CREATE TRIGGER IF NOT EXISTS trg_chat_threads_title_fts_ad
                AFTER DELETE ON chat_threads
                BEGIN
                    DELETE FROM chat_threads_title_fts WHERE rowid = OLD.rowid;
                END;
                CREATE TRIGGER IF NOT EXISTS trg_chat_threads_title_fts_au
                AFTER UPDATE OF title ON chat_threads
                WHEN COALESCE(OLD.title, '') != COALESCE(NEW.title, '')
                BEGIN
                    DELETE FROM chat_threads_title_fts WHERE rowid = OLD.rowid;
                    INSERT OR REPLACE INTO chat_threads_title_fts (rowid, thread_id, title)
                    SELECT NEW.rowid, NEW.id, NEW.title WHERE NEW.title IS NOT NULL AND NEW.title != '';
                END;
                DELETE FROM chat_threads_title_fts;
            `);
            const res = sqlite
                .prepare(
                    `INSERT INTO chat_threads_title_fts (rowid, thread_id, title)
                     SELECT rowid, id, title FROM chat_threads WHERE title IS NOT NULL AND title != ''`
                )
                .run();
            count = Number(res.changes) || 0;
            sqlite.prepare("INSERT OR REPLACE INTO fts_metadata (key, value) VALUES ('threads_title_fts_trigram', '1')").run();
        }).immediate();
        return count;
    }

    /** NULL metadata/updated_at fix for rows found by the off-thread scan (messageScan.worker.ts). */
    fixNullMessageFieldsByRowids(rowids: number[]): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        const fixMeta = this.sqlite.prepare("UPDATE chat_messages SET metadata = '{}' WHERE rowid = ? AND metadata IS NULL");
        const fixUpdated = this.sqlite.prepare('UPDATE chat_messages SET updated_at = created_at WHERE rowid = ? AND updated_at IS NULL');
        let changes = 0;
        this.sqlite.transaction(() => {
            for (const rowid of rowids) changes += fixMeta.run(rowid).changes + fixUpdated.run(rowid).changes;
        }).immediate();
        return changes;
    }

    getMaxMessageRowid(): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        const row = this.sqlite.prepare('SELECT COALESCE(MAX(rowid), 0) AS m FROM chat_messages').get() as { m: number };
        return row.m;
    }

    /**
     * findMessageIdsWithLegacyBase64Images over one rowid range
     * (afterRowid, upToRowid]. The full probe is a LIKE over every message
     * (no index serves it) and took 1.3–4 s as one statement; walking it in
     * ranges lets the caller yield between them.
     */
    findMessageIdsWithLegacyBase64ImagesInRange(afterRowid: number, upToRowid: number): string[] {
        if (!this.sqlite) throw new Error('Database not initialized');
        const rows = this.sqlite
            .prepare(
                `SELECT id FROM chat_messages
                 WHERE rowid > ? AND rowid <= ?
                   AND (message LIKE '%;base64,%' OR message LIKE '%"image_base64"%')`
            )
            .all(afterRowid, upToRowid) as Array<{ id: string }>;
        return rows.map(r => r.id);
    }

    /**
     * Get all subagent messages associated with a parent tool call
     */
    getMessagesByToolCallId(parentToolCallId: string): ChatMessage[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(chatMessages).where(eq(chatMessages.parentToolCallId, parentToolCallId)).orderBy(chatMessages.timestamp).all();
    }

    /**
     * Get all subagent messages for a thread (messages with non-null parentToolCallId)
     */
    getSubagentMessagesByThreadId(threadId: string): ChatMessage[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db
            .select()
            .from(chatMessages)
            .where(and(eq(chatMessages.threadId, threadId), isNotNull(chatMessages.parentToolCallId)))
            .orderBy(chatMessages.timestamp)
            .all();
    }

    addTextMessage(threadId: string, role: 'user' | 'assistant', content: string): ChatMessage {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const uiMessage: UIMessage = {
            id: this.generateId(),
            role,
            parts: [{ type: 'text', text: content }],
        };

        return this.addMessage(threadId, uiMessage)[0];
    }

    updateMessageMetadata(messageId: string, metadata: ChatMessageMetadata): ChatMessage | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.getMessageById(messageId);
        if (!existing) {
            return undefined;
        }

        const now = new Date().toISOString();
        const currentMetadata = (existing.metadata || {}) as ChatMessageMetadata;
        const mergedMetadata: ChatMessageMetadata = { ...currentMetadata, ...metadata };

        if (currentMetadata.usage || metadata.usage) {
            mergedMetadata.usage = {
                ...(currentMetadata.usage || {}),
                ...(metadata.usage || {}),
            };
        }

        const result = this.db.update(chatMessages).set({ metadata: mergedMetadata, updatedAt: now }).where(eq(chatMessages.id, messageId)).returning().get();

        if (!result) {
            return undefined;
        }

        if (isUserParticipation(result)) void indexMessageTimeClues(this, result.id).catch(() => {});
        return result;
    }

    updateMessageContentAndMetadata(messageId: string, message: UIMessage, metadata: ChatMessageMetadata): ChatMessage | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.getMessageById(messageId);
        if (!existing) {
            return undefined;
        }

        const now = new Date().toISOString();
        const currentMetadata = (existing.metadata || {}) as ChatMessageMetadata;
        const mergedMetadata: ChatMessageMetadata = { ...currentMetadata, ...metadata };
        if (currentMetadata.usage || metadata.usage) {
            mergedMetadata.usage = {
                ...(currentMetadata.usage || {}),
                ...(metadata.usage || {}),
            };
        }

        const result = this.db
            .update(chatMessages)
            .set({ message, metadata: mergedMetadata, updatedAt: now })
            .where(eq(chatMessages.id, messageId))
            .returning()
            .get();

        if (!result) {
            return undefined;
        }

        this.syncGalleryImagesForMessage(result);
        this.updateFtsForMessage(messageId, existing.threadId, message);

        if (isUserParticipation(result)) void indexMessageTimeClues(this, result.id).catch(() => {});

        return result;
    }

    updateMessageContent(messageId: string, message: UIMessage, options?: { skipFtsIndex?: boolean }): ChatMessage | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.getMessageById(messageId);
        if (!existing) {
            return undefined;
        }

        const now = new Date().toISOString();
        const result = this.db.update(chatMessages).set({ message, updatedAt: now }).where(eq(chatMessages.id, messageId)).returning().get();

        if (!result) {
            return undefined;
        }

        // Refresh gallery cache for this message (idempotent)
        this.syncGalleryImagesForMessage(result);

        // Update FTS index — unless mid-stream (caller reindexes on completion).
        if (!options?.skipFtsIndex) {
            this.updateFtsForMessage(messageId, existing.threadId, message);
        }

        if (isUserParticipation(result)) void indexMessageTimeClues(this, result.id).catch(() => {});

        return result;
    }

    deleteMessage(messageId: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        // First get the message to know which thread to update
        const message = this.db.select({ threadId: chatMessages.threadId }).from(chatMessages).where(eq(chatMessages.id, messageId)).get();

        if (!message) {
            return false;
        }

        // Delete the message
        const result = this.db.delete(chatMessages).where(eq(chatMessages.id, messageId)).run();

        if (result.changes > 0) {
            // Clean derived gallery cache (cascade should handle, but keep deterministic)
            this.removeGalleryImagesForMessage(messageId);

            // Remove from FTS index
            this.deleteFtsForMessage(messageId);

            // Reap outgoing reference links of this message
            this.deleteReferenceLinksForMessage(messageId);

            // Update thread's updated_at timestamp
            this.db.update(chatThreads).set({ updatedAt: new Date().toISOString() }).where(eq(chatThreads.id, message.threadId)).run();
            return true;
        }

        return false;
    }

    /**
     * Atomically remove duplicate assistant replies on a thread's active path and cleanly
     * re-link surviving neighbors' parent_id + thread metadata.activePath/savedTails.
     */
    dedupeDuplicateReplies(threadId: string, options?: { messageId?: string }): DedupeRepliesResult {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return dedupeDuplicateRepliesInDb(this.sqlite, threadId, {
            messageId: options?.messageId,
            deleteFts: id => this.deleteFtsForMessage(id),
        });
    }

    /**
     * Burst-dedup guard for automated/daemon notifications (POST /api/threads/:threadId/notify
     * and personal notices).
     */
    findRecentDuplicateNotice(threadId: string, text: string, nowMs = Date.now()): string | null {
        if (!this.sqlite) return null;
        return findRecentDuplicateNoticeInDb(this.sqlite, threadId, text, nowMs);
    }

    // =====================================================================
    // References (双链) — links + snippets + slot resolution
    // =====================================================================

    /**
     * Resolve the message currently occupying a slot. Prefers the version on
     * the thread's active path; falls back to the newest version in the slot
     * (the slot may live on an inactive branch). Accepts a plain message id
     * too, since a message's default slotId is its own id.
     */
    resolveMessageBySlot(threadId: string, slotId: string): ChatMessage | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const candidates = this.db
            .select()
            .from(chatMessages)
            .where(and(eq(chatMessages.threadId, threadId), or(eq(chatMessages.slotId, slotId), eq(chatMessages.id, slotId))))
            .orderBy(desc(chatMessages.createdAt))
            .all();
        if (candidates.length === 0) return undefined;
        const thread = this.getThreadById(threadId);
        const meta = (thread?.metadata || {}) as Record<string, unknown>;
        const activePath: string[] = Array.isArray(meta.activePath) ? (meta.activePath as string[]) : [];
        if (activePath.length > 0) {
            const onPath = candidates.find(m => activePath.includes(m.id));
            if (onPath) return onPath;
        }
        return candidates[0];
    }

    /** Missions across all threads, optionally filtered by text; current thread's missions first. */
    searchAgentMissions(query: string, options?: { limit?: number; preferThreadId?: string }): AgentMission[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const limit = options?.limit ?? 20;
        let rows = this.db.select().from(agentMissions).orderBy(desc(agentMissions.updatedAt)).limit(400).all();
        const q = query.trim().toLowerCase();
        if (q) rows = rows.filter(m => m.title.toLowerCase().includes(q) || m.objective.toLowerCase().includes(q) || m.id === query.trim());
        if (options?.preferThreadId) {
            const pref = options.preferThreadId;
            rows.sort((a, b) => Number(b.threadId === pref) - Number(a.threadId === pref));
        }
        return rows.slice(0, limit);
    }

    /** Subagent runs across all missions, newest first, optional text filter. */
    searchAgentRuns(query: string, options?: { limit?: number }): AgentRun[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        let rows = this.db.select().from(agentRuns).orderBy(desc(agentRuns.updatedAt)).limit(300).all();
        const q = query.trim().toLowerCase();
        if (q)
            rows = rows.filter(
                r => r.agentName.toLowerCase().includes(q) || r.inputSummary.toLowerCase().includes(q) || r.taskId === query.trim() || r.id === query.trim()
            );
        return rows.slice(0, options?.limit ?? 20);
    }

    getAgentMissionStats(missionId: string): { runs: number; sprints: number } {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const runs = (this.sqlite.prepare('SELECT COUNT(*) AS n FROM agent_runs WHERE mission_id = ?').get(missionId) as { n: number } | undefined)?.n ?? 0;
        let sprints = 0;
        try {
            sprints =
                (this.sqlite.prepare('SELECT COUNT(*) AS n FROM mission_sprints WHERE mission_id = ?').get(missionId) as { n: number } | undefined)?.n ?? 0;
        } catch {}
        return { runs, sprints };
    }

    /**
     * Messages that contain at least one inline reference token. SQL LIKE
     * prefilter so SQLite scans the JSON in C; only matching rows are
     * materialised (the diff-stats pattern — see getDiffStatsMessages).
     */
    getMessagesWithReferenceTokens(limit = 5000): Array<Pick<ChatMessage, 'id' | 'threadId' | 'slotId' | 'message'>> {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db
            .select({ id: chatMessages.id, threadId: chatMessages.threadId, slotId: chatMessages.slotId, message: chatMessages.message })
            .from(chatMessages)
            .where(sql`${chatMessages.message} LIKE '%](alma://%'`)
            .limit(limit)
            .all();
    }

    hasNamedMigrationRun(name: string): boolean {
        return this.hasMigrationRun(name);
    }

    markNamedMigrationComplete(name: string): void {
        this.markMigrationComplete(name);
    }

    /** Replace the outgoing links of one message with a fresh set (idempotent re-index). */
    replaceReferenceLinks(
        from: { fromUri: string; threadId: string | null; messageId: string | null; slotId: string | null; role: string },
        links: Array<{ toUri: string; toKind: string; label?: string | null }>,
        source: 'message' | 'body' = 'message'
    ): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const now = new Date().toISOString();
        // Replace only same-source edges: re-indexing a prompt body must not
        // touch a user's manual links, and vice versa.
        const del = this.sqlite.prepare('DELETE FROM reference_links WHERE from_uri = ? AND source = ?');
        const ins = this.sqlite.prepare(
            'INSERT OR IGNORE INTO reference_links (from_uri, to_uri, to_kind, label, thread_id, message_id, slot_id, role, source, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)'
        );
        const tx = this.sqlite.transaction(() => {
            del.run(from.fromUri, source);
            for (const l of links) {
                ins.run(from.fromUri, l.toUri, l.toKind, l.label ?? null, from.threadId, from.messageId, from.slotId, from.role, source, now);
            }
        });
        tx.immediate();
    }

    /**
     * Index the outgoing references authored INSIDE an object's own body
     * (a prompt/snippet/memory/skill whose text contains @[..](alma://..)).
     * The object itself is the `from`. source='body' so it coexists with
     * manual edges. Called from the object's write path.
     */
    indexBodyReferences(fromUri: string, text: string | null | undefined, opts?: { threadId?: string | null }): void {
        if (!this.sqlite) return;
        try {
            if (!text || !text.includes('](alma://')) {
                this.sqlite.prepare("DELETE FROM reference_links WHERE from_uri = ? AND source = 'body'").run(fromUri);
                return;
            }
            const byUri = new Map<string, { kind: string; label: string }>();
            for (const t of extractInlineReferences(text)) {
                if (t.ref.uri === fromUri) continue;
                if (!byUri.has(t.ref.uri)) byUri.set(t.ref.uri, { kind: t.ref.kind, label: t.label });
            }
            this.replaceReferenceLinks(
                { fromUri, threadId: opts?.threadId ?? null, messageId: null, slotId: null, role: 'body' },
                Array.from(byUri.entries()).map(([toUri, v]) => ({ toUri, toKind: v.kind, label: v.label })),
                'body'
            );
        } catch (err) {
            console.error('Error indexing body references:', err);
        }
    }

    /** Create/replace a user-asserted object↔object edge (source='manual'). */
    addManualReferenceLink(input: { fromUri: string; toUri: string; toKind: string; label?: string | null }): void {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        if (input.fromUri === input.toUri) return;
        const now = new Date().toISOString();
        this.sqlite
            .prepare(
                "INSERT OR REPLACE INTO reference_links (from_uri, to_uri, to_kind, label, thread_id, message_id, slot_id, role, source, created_at) VALUES (?, ?, ?, ?, NULL, NULL, NULL, 'manual', 'manual', ?)"
            )
            .run(input.fromUri, input.toUri, input.toKind, input.label ?? null, now);
    }

    deleteManualReferenceLink(fromUri: string, toUri: string): boolean {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare("DELETE FROM reference_links WHERE from_uri = ? AND to_uri = ? AND source = 'manual'").run(fromUri, toUri).changes > 0;
    }

    /** All manual/body edges touching a uri, either direction. */
    getRelatedReferenceLinks(uri: string): ReferenceLinkRow[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite
            .prepare("SELECT * FROM reference_links WHERE (from_uri = ? OR to_uri = ?) AND source IN ('manual', 'body') ORDER BY created_at DESC")
            .all(uri, uri) as ReferenceLinkRow[];
    }

    /** Remove every edge touching a uri (used when the underlying object is deleted). */
    deleteReferenceLinksForUri(uri: string): void {
        if (!this.sqlite) return;
        try {
            this.sqlite.prepare('DELETE FROM reference_links WHERE from_uri = ? OR to_uri = ?').run(uri, uri);
        } catch {}
    }

    /** Objects whose own text carries reference tokens (SQL prefilter, cheap). */
    getPromptsWithReferenceTokens(): Array<{ id: string; content: string }> {
        if (!this.sqlite) return [];
        return this.sqlite.prepare("SELECT id, content FROM prompts WHERE content LIKE '%](alma://%'").all() as Array<{ id: string; content: string }>;
    }

    getMemoriesWithReferenceTokens(): Array<{ id: string; content: string }> {
        if (!this.sqlite) return [];
        try {
            return this.sqlite.prepare("SELECT id, content FROM memories WHERE content LIKE '%](alma://%'").all() as Array<{ id: string; content: string }>;
        } catch {
            return [];
        }
    }

    getSnippetsWithReferenceTokens(): Array<{ id: string; text: string; thread_id: string }> {
        if (!this.sqlite) return [];
        return this.sqlite.prepare("SELECT id, text, thread_id FROM reference_snippets WHERE text LIKE '%](alma://%'").all() as Array<{
            id: string;
            text: string;
            thread_id: string;
        }>;
    }

    deleteReferenceLinksForMessage(messageId: string): void {
        if (!this.sqlite) return;
        try {
            this.sqlite.prepare('DELETE FROM reference_links WHERE message_id = ?').run(messageId);
        } catch {}
    }

    /**
     * The thread a branch was forked from at the root: its parents followed
     * up (parentThreadId is set only by a branch); the thread itself when it
     * is no branch.
     */
    getBranchRoot(threadId: string): string {
        let id = threadId;
        const seen = new Set([id]);
        for (let i = 0; i < 32; i++) {
            const parent = this.getThreadById(id)?.parentThreadId;
            if (!parent || seen.has(parent) || !this.getThreadById(parent)) break;
            seen.add(parent);
            id = parent;
        }
        return id;
    }

    getTurnContexts(threadId: string): Map<string, { memory: string; dynamic: string }> {
        const contexts = new Map<string, { memory: string; dynamic: string }>();
        if (!this.sqlite) return contexts;
        const rows = this.sqlite.prepare('SELECT message_id, memory, dynamic FROM turn_contexts WHERE thread_id = ?').all(threadId) as {
            message_id: string;
            memory: string;
            dynamic: string;
        }[];
        for (const row of rows) contexts.set(row.message_id, { memory: row.memory, dynamic: row.dynamic });
        return contexts;
    }

    /** The first context sent with a message wins; a retry replays it. */
    saveTurnContext(threadId: string, messageId: string, context: { memory: string; dynamic: string }): void {
        if (!this.sqlite) return;
        this.sqlite
            .prepare('INSERT OR IGNORE INTO turn_contexts (message_id, thread_id, memory, dynamic, created_at) VALUES (?, ?, ?, ?, ?)')
            .run(messageId, threadId, context.memory, context.dynamic, new Date().toISOString());
    }

    deleteReferenceDataForThread(threadId: string): void {
        if (!this.sqlite) return;
        try {
            this.sqlite.prepare('DELETE FROM reference_links WHERE thread_id = ?').run(threadId);
            this.sqlite.prepare('DELETE FROM reference_snippets WHERE thread_id = ?').run(threadId);
        } catch {}
    }

    /** Messages that mention `toUri`, newest first. */
    getReferenceBacklinks(toUri: string, limit = 50): ReferenceLinkRow[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('SELECT * FROM reference_links WHERE to_uri = ? ORDER BY created_at DESC LIMIT ?').all(toUri, limit) as ReferenceLinkRow[];
    }

    /** Everything `fromUri` mentions. */
    getReferenceOutlinks(fromUri: string): ReferenceLinkRow[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('SELECT * FROM reference_links WHERE from_uri = ? ORDER BY id ASC').all(fromUri) as ReferenceLinkRow[];
    }

    /** All links originating in a thread (for the thread-level graph). */
    getReferenceLinksForThread(threadId: string): ReferenceLinkRow[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('SELECT * FROM reference_links WHERE thread_id = ? ORDER BY id ASC').all(threadId) as ReferenceLinkRow[];
    }

    countReferenceBacklinks(toUris: string[]): Record<string, number> {
        if (!this.sqlite || toUris.length === 0) return {};
        const placeholders = toUris.map(() => '?').join(',');
        const rows = this.sqlite
            .prepare(`SELECT to_uri AS uri, COUNT(*) AS n FROM reference_links WHERE to_uri IN (${placeholders}) GROUP BY to_uri`)
            .all(...toUris) as Array<{ uri: string; n: number }>;
        const out: Record<string, number> = {};
        for (const r of rows) out[r.uri] = r.n;
        return out;
    }

    /** Most-referenced targets overall (for the picker's "recent/popular" section). */
    getTopReferencedUris(limit = 20, kind?: string): Array<{ uri: string; kind: string; label: string | null; count: number; lastAt: string }> {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const where = kind ? 'WHERE to_kind = ?' : '';
        const params: unknown[] = kind ? [kind, limit] : [limit];
        return this.sqlite
            .prepare(
                `SELECT to_uri AS uri, to_kind AS kind, MAX(label) AS label, COUNT(*) AS count, MAX(created_at) AS lastAt FROM reference_links ${where} GROUP BY to_uri ORDER BY lastAt DESC LIMIT ?`
            )
            .all(...params) as Array<{ uri: string; kind: string; label: string | null; count: number; lastAt: string }>;
    }

    createReferenceSnippet(input: {
        id: string;
        threadId: string;
        messageId?: string | null;
        slotId?: string | null;
        text: string;
        textHash: string;
        title?: string | null;
    }): ReferenceSnippetRow {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const createdAt = new Date().toISOString();
        this.sqlite
            .prepare('INSERT INTO reference_snippets (id, thread_id, message_id, slot_id, text, text_hash, title, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)')
            .run(input.id, input.threadId, input.messageId ?? null, input.slotId ?? null, input.text, input.textHash, input.title ?? null, createdAt);
        this.indexBodyReferences(formatReferenceUri('snippet', input.id), input.text, { threadId: input.threadId });
        return this.getReferenceSnippet(input.id)!;
    }

    getReferenceSnippet(id: string): ReferenceSnippetRow | undefined {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('SELECT * FROM reference_snippets WHERE id = ?').get(id) as ReferenceSnippetRow | undefined;
    }

    listReferenceSnippets(options?: { threadId?: string; query?: string; limit?: number }): ReferenceSnippetRow[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const clauses: string[] = [];
        const params: unknown[] = [];
        if (options?.threadId) {
            clauses.push('thread_id = ?');
            params.push(options.threadId);
        }
        if (options?.query) {
            clauses.push('(text LIKE ? OR title LIKE ?)');
            const like = `%${options.query.replace(/[%_]/g, '')}%`;
            params.push(like, like);
        }
        const where = clauses.length ? `WHERE ${clauses.join(' AND ')}` : '';
        params.push(options?.limit ?? 50);
        return this.sqlite.prepare(`SELECT * FROM reference_snippets ${where} ORDER BY created_at DESC LIMIT ?`).all(...params) as ReferenceSnippetRow[];
    }

    updateReferenceSnippetTitle(id: string, title: string | null): ReferenceSnippetRow | undefined {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const changed = this.sqlite.prepare('UPDATE reference_snippets SET title = ? WHERE id = ?').run(title, id).changes > 0;
        return changed ? this.getReferenceSnippet(id) : undefined;
    }

    deleteReferenceSnippet(id: string): boolean {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const changed = this.sqlite.prepare('DELETE FROM reference_snippets WHERE id = ?').run(id).changes > 0;
        if (changed) this.deleteReferenceLinksForUri(formatReferenceUri('snippet', id));
        return changed;
    }

    // --- temporary references (「加入参考」) ---
    // Rows only; lifetime rules (TTL, reminder, promotion) live in
    // electron/references/scratch.ts.

    createScratchReference(input: {
        id: string;
        kind: string;
        label: string;
        payload: string;
        threadId?: string | null;
        workspaceId?: string | null;
        expiresAt: string | null;
    }): ScratchReferenceRow {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        this.sqlite
            .prepare(
                'INSERT INTO scratch_references (id, kind, label, payload, thread_id, workspace_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)'
            )
            .run(
                input.id,
                input.kind,
                input.label,
                input.payload,
                input.threadId ?? null,
                input.workspaceId ?? null,
                new Date().toISOString(),
                input.expiresAt
            );
        return this.getScratchReference(input.id)!;
    }

    getScratchReference(id: string): ScratchReferenceRow | undefined {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('SELECT * FROM scratch_references WHERE id = ?').get(id) as ScratchReferenceRow | undefined;
    }

    /** Live rows (not expired), newest first. */
    listScratchReferences(): ScratchReferenceRow[] {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('SELECT * FROM scratch_references WHERE expired_at IS NULL ORDER BY created_at DESC').all() as ScratchReferenceRow[];
    }

    updateScratchReference(
        id: string,
        patch: Partial<Pick<ScratchReferenceRow, 'label' | 'payload' | 'expires_at' | 'expired_at' | 'reminded_at' | 'promoted_uri' | 'cited_at'>>
    ): ScratchReferenceRow | undefined {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        const keys = Object.keys(patch) as Array<keyof typeof patch>;
        if (!keys.length) return this.getScratchReference(id);
        const sets = keys.map(k => `${k} = ?`).join(', ');
        const changed = this.sqlite.prepare(`UPDATE scratch_references SET ${sets} WHERE id = ?`).run(...keys.map(k => patch[k] ?? null), id).changes > 0;
        return changed ? this.getScratchReference(id) : undefined;
    }

    deleteScratchReference(id: string): boolean {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite.prepare('DELETE FROM scratch_references WHERE id = ?').run(id).changes > 0;
    }

    /**
     * Does any stored message @-mention this scratch reference? Inline tokens
     * are `@[label](alma://scratch/<id>)` in the message text. Uses the indexed
     * `reference_links(to_uri)` table (~0.03 ms vs ~450 ms full-table scan of
     * `chat_messages`), falling back to a time-bounded `chat_messages` scan only
     * if `reference_links_backfill_v1` has not yet run.
     */
    isScratchReferenceCited(uri: string, sinceCreatedAt?: string | null): boolean {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        try {
            if (this.sqlite.prepare('SELECT 1 FROM reference_links WHERE to_uri = ? LIMIT 1').get(uri)) {
                return true;
            }
            const backfilled = this.sqlite.prepare("SELECT 1 FROM migrations WHERE name = 'reference_links_backfill_v1' LIMIT 1").get();
            if (backfilled) {
                return false;
            }
        } catch {}
        const like = `%${uri.replace(/[%_\\]/g, ch => `\\${ch}`)}%`;
        if (sinceCreatedAt) {
            return !!this.sqlite
                .prepare("SELECT 1 FROM chat_messages WHERE created_at >= ? AND message LIKE ? ESCAPE '\\' LIMIT 1")
                .get(sinceCreatedAt, like);
        }
        return !!this.sqlite.prepare("SELECT 1 FROM chat_messages WHERE message LIKE ? ESCAPE '\\' LIMIT 1").get(like);
    }

    // --- 结晶 (crystallization) ---
    // Thin typed rows only; all lifecycle logic (dispersion, thresholds,
    // nucleation, slots, validation) lives in electron/crystal/service.ts.

    // --- Project suggestions (draft projects awaiting the user's judgement) ---

    getProjectSuggestion(id: string): ProjectSuggestionRow | undefined {
        return this.briefDb().prepare('SELECT * FROM project_suggestions WHERE id = ?').get(id) as ProjectSuggestionRow | undefined;
    }

    listProjectSuggestions(status?: string): ProjectSuggestionRow[] {
        if (status)
            return this.briefDb()
                .prepare('SELECT * FROM project_suggestions WHERE status = ? ORDER BY updated_at DESC LIMIT 100')
                .all(status) as ProjectSuggestionRow[];
        return this.briefDb().prepare('SELECT * FROM project_suggestions ORDER BY updated_at DESC LIMIT 100').all() as ProjectSuggestionRow[];
    }

    /** Any suggestion (open OR dismissed) whose evidence set equals this signature. */
    findProjectSuggestionBySignature(signature: string): ProjectSuggestionRow | undefined {
        return this.briefDb().prepare('SELECT * FROM project_suggestions WHERE signature = ?').get(signature) as ProjectSuggestionRow | undefined;
    }

    putProjectSuggestion(row: ProjectSuggestionRow): void {
        this.briefDb()
            .prepare(
                `INSERT INTO project_suggestions (id, kind, workspace_id, thread_ids, draft, reason, status, signature, created_at, updated_at)
                 VALUES (@id, @kind, @workspace_id, @thread_ids, @draft, @reason, @status, @signature, @created_at, @updated_at)
                 ON CONFLICT(id) DO UPDATE SET kind=@kind, workspace_id=@workspace_id, thread_ids=@thread_ids, draft=@draft,
                 reason=@reason, status=@status, signature=@signature, updated_at=@updated_at`
            )
            .run(row as unknown as Record<string, unknown>);
    }

    /** Root for auto-provisioned workspaces, honouring the user's override. */
    getWorkspaceRootPath(): string {
        return this.getSessionWorkspaceRoot();
    }

    /** Filesystem-friendly folder name (keeps unicode letters). */
    slugifyWorkspaceName(hint?: string): string {
        return this.slugifySessionName(hint);
    }

    // --- Thread briefs (background lightweight summaries) ---

    private briefDb(): NonNullable<typeof this.sqlite> {
        if (!this.sqlite) throw new Error('Database not initialized');
        return this.sqlite;
    }

    getThreadBrief(threadId: string): ThreadBriefRow | undefined {
        return this.briefDb().prepare('SELECT * FROM thread_briefs WHERE thread_id = ?').get(threadId) as ThreadBriefRow | undefined;
    }

    listThreadBriefs(limit = 500): ThreadBriefRow[] {
        return this.briefDb().prepare('SELECT * FROM thread_briefs ORDER BY updated_at DESC LIMIT ?').all(limit) as ThreadBriefRow[];
    }

    upsertThreadBrief(input: { threadId: string; brief: string; contentHash: string; materialLen: number; userTurns: number; model: string | null }): void {
        const now = new Date().toISOString();
        this.briefDb()
            .prepare(
                `INSERT INTO thread_briefs (thread_id, brief, content_hash, material_len, user_turns, model, created_at, updated_at)
                 VALUES (@thread_id, @brief, @content_hash, @material_len, @user_turns, @model, @now, @now)
                 ON CONFLICT(thread_id) DO UPDATE SET brief=@brief, content_hash=@content_hash, material_len=@material_len,
                 user_turns=@user_turns, model=@model, updated_at=@now`
            )
            .run({
                thread_id: input.threadId,
                brief: input.brief,
                content_hash: input.contentHash,
                material_len: input.materialLen,
                user_turns: input.userTurns,
                model: input.model,
                now,
            });
    }

    deleteThreadBrief(threadId: string): void {
        this.briefDb().prepare('DELETE FROM thread_briefs WHERE thread_id = ?').run(threadId);
    }

    getThreadBriefMeta(key: string): string | undefined {
        const row = this.briefDb().prepare('SELECT value FROM thread_brief_meta WHERE key = ?').get(key) as { value: string } | undefined;
        return row?.value;
    }

    setThreadBriefMeta(key: string, value: string): void {
        this.briefDb().prepare('INSERT INTO thread_brief_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = ?').run(key, value, value);
    }

    private crystalDb(): NonNullable<typeof this.sqlite> {
        if (!this.sqlite) throw new Error('Database not initialized');
        return this.sqlite;
    }

    crystalGetTerm(id: string): CrystalTermRow | undefined {
        return this.crystalDb().prepare('SELECT * FROM crystal_terms WHERE id = ?').get(id) as CrystalTermRow | undefined;
    }

    crystalPutTerm(row: CrystalTermRow): void {
        this.crystalDb()
            .prepare(
                `INSERT INTO crystal_terms (id, term, status, count, turn_ids, thread_ids, days, occurrences, crystal_id, created_at, updated_at)
                 VALUES (@id, @term, @status, @count, @turn_ids, @thread_ids, @days, @occurrences, @crystal_id, @created_at, @updated_at)
                 ON CONFLICT(id) DO UPDATE SET term=@term, status=@status, count=@count, turn_ids=@turn_ids, thread_ids=@thread_ids,
                 days=@days, occurrences=@occurrences, crystal_id=@crystal_id, updated_at=@updated_at`
            )
            .run(row as unknown as Record<string, unknown>);
    }

    crystalListTerms(status?: string): CrystalTermRow[] {
        if (status) return this.crystalDb().prepare('SELECT * FROM crystal_terms WHERE status = ? ORDER BY updated_at DESC').all(status) as CrystalTermRow[];
        return this.crystalDb().prepare('SELECT * FROM crystal_terms ORDER BY updated_at DESC').all() as CrystalTermRow[];
    }

    crystalGet(id: string): CrystalRow | undefined {
        return this.crystalDb().prepare('SELECT * FROM crystals WHERE id = ?').get(id) as CrystalRow | undefined;
    }

    crystalPut(row: CrystalRow): void {
        this.crystalDb()
            .prepare(
                `INSERT INTO crystals (id, origin, stage, name, type, dormant, slot, term_id, checklist, notified, created_at, updated_at, formal_at)
                 VALUES (@id, @origin, @stage, @name, @type, @dormant, @slot, @term_id, @checklist, @notified, @created_at, @updated_at, @formal_at)
                 ON CONFLICT(id) DO UPDATE SET origin=@origin, stage=@stage, name=@name, type=@type, dormant=@dormant, slot=@slot,
                 term_id=@term_id, checklist=@checklist, notified=@notified, updated_at=@updated_at, formal_at=@formal_at`
            )
            .run(row as unknown as Record<string, unknown>);
    }

    crystalList(): CrystalRow[] {
        return this.crystalDb().prepare('SELECT * FROM crystals ORDER BY updated_at DESC').all() as CrystalRow[];
    }

    crystalInsertBundle(row: CrystalBundleRow): void {
        this.crystalDb()
            .prepare('INSERT INTO crystal_bundles (id, name, thread_id, anchor_ids, created_at) VALUES (@id, @name, @thread_id, @anchor_ids, @created_at)')
            .run(row as unknown as Record<string, unknown>);
    }

    crystalGetBundle(id: string): CrystalBundleRow | undefined {
        return this.crystalDb().prepare('SELECT * FROM crystal_bundles WHERE id = ?').get(id) as CrystalBundleRow | undefined;
    }

    crystalListBundles(threadId?: string): CrystalBundleRow[] {
        if (threadId)
            return this.crystalDb().prepare('SELECT * FROM crystal_bundles WHERE thread_id = ? ORDER BY created_at DESC').all(threadId) as CrystalBundleRow[];
        return this.crystalDb().prepare('SELECT * FROM crystal_bundles ORDER BY created_at DESC LIMIT 200').all() as CrystalBundleRow[];
    }

    crystalAddMaterial(input: { crystalId: string; kind: string; ref: string; source: string }): boolean {
        const res = this.crystalDb()
            .prepare('INSERT OR IGNORE INTO crystal_materials (crystal_id, kind, ref, source, created_at) VALUES (?, ?, ?, ?, ?)')
            .run(input.crystalId, input.kind, input.ref, input.source, new Date().toISOString());
        return res.changes > 0;
    }

    crystalRemoveMaterial(crystalId: string, materialId: number): boolean {
        return this.crystalDb().prepare('DELETE FROM crystal_materials WHERE crystal_id = ? AND id = ?').run(crystalId, materialId).changes > 0;
    }

    crystalListMaterials(crystalId: string): CrystalMaterialRow[] {
        return this.crystalDb().prepare('SELECT * FROM crystal_materials WHERE crystal_id = ? ORDER BY created_at ASC').all(crystalId) as CrystalMaterialRow[];
    }

    crystalAnchorProcessed(anchorId: string): boolean {
        return !!this.crystalDb().prepare('SELECT 1 FROM crystal_processed_anchors WHERE anchor_id = ?').get(anchorId);
    }

    crystalMarkAnchorProcessed(anchorId: string): void {
        this.crystalDb()
            .prepare('INSERT OR IGNORE INTO crystal_processed_anchors (anchor_id, processed_at) VALUES (?, ?)')
            .run(anchorId, new Date().toISOString());
    }

    // --- Conversation branching helpers ---
    /**
     * Truncate activePath at the position of target message, saving its tail under savedTails[targetId].
     * Returns the index where it was truncated and the new activePath after truncation.
     */
    beginReplaceAtSlot(threadId: string, targetMessageId: string): { index: number; activePath: string[] } {
        const thread = this.getThreadById(threadId);
        if (!thread) throw new Error('Thread not found');
        const meta = (thread.metadata || {}) as any;
        const activePath: string[] = Array.isArray(meta.activePath) ? [...meta.activePath] : [];
        const idx = activePath.indexOf(targetMessageId);
        if (idx === -1) {
            // If not in active path, no-op
            return { index: -1, activePath };
        }
        const tail = activePath.slice(idx + 1);
        const savedTails = { ...(meta.savedTails || {}) } as Record<string, string[]>;
        savedTails[targetMessageId] = tail;
        const newActive = activePath.slice(0, idx);
        const newMeta = { ...meta, activePath: newActive, savedTails };
        this.updateThread(threadId, { metadata: newMeta });
        return { index: idx, activePath: newActive };
    }

    /**
     * Undo a replacement that never produced a usable response. The path
     * restoration and provisional-row deletion are one transaction so readers
     * can observe either branch, never a broken prefix between them.
     */
    rollbackFailedReplacement(threadId: string, targetMessageId: string, replacementMessageId: string): boolean {
        if (!this.db || !this.sqlite) throw new Error('Database not initialized');

        const rollback = this.sqlite.transaction(() => {
            const target = this.getMessageById(targetMessageId);
            const replacement = this.getMessageById(replacementMessageId);
            if (!target || !replacement || target.threadId !== threadId || replacement.threadId !== threadId) return false;
            if ((target.slotId ?? target.id) !== (replacement.slotId ?? replacement.id)) return false;

            const thread = this.getThreadById(threadId);
            if (!thread) return false;
            const meta = (thread.metadata || {}) as any;
            const activePath: string[] = Array.isArray(meta.activePath) ? [...meta.activePath] : [];
            const replacementIndex = activePath.indexOf(replacementMessageId);
            if (replacementIndex === -1 || activePath.includes(targetMessageId)) return false;

            const savedTails = { ...(meta.savedTails || {}) } as Record<string, string[]>;
            const restoredTail = Array.isArray(savedTails[targetMessageId]) ? savedTails[targetMessageId] : [];
            const newActive = [...activePath.slice(0, replacementIndex), targetMessageId, ...restoredTail];
            delete savedTails[targetMessageId];
            delete savedTails[replacementMessageId];

            this.updateThread(threadId, { metadata: { ...meta, activePath: newActive, savedTails } });
            this.db!.delete(chatMessages).where(eq(chatMessages.id, replacementMessageId)).run();
            return true;
        });

        const rolledBack = rollback.immediate();
        if (rolledBack) {
            this.removeGalleryImagesForMessage(replacementMessageId);
            this.deleteFtsForMessage(replacementMessageId);
            this.deleteReferenceLinksForMessage(replacementMessageId);
        }
        return rolledBack;
    }

    /**
     * Remove a provisional assistant message that ended without any
     * user-visible output. Only the active tail is eligible: if another write
     * has already extended or switched the branch, leave it untouched.
     */
    discardFailedAssistantMessage(threadId: string, messageId: string): boolean {
        if (!this.db || !this.sqlite) throw new Error('Database not initialized');

        const discard = this.sqlite.transaction(() => {
            const message = this.getMessageById(messageId);
            if (!message || message.threadId !== threadId || message.message.role !== 'assistant') return false;

            const thread = this.getThreadById(threadId);
            if (!thread) return false;
            const meta = (thread.metadata || {}) as any;
            const activePath: string[] = Array.isArray(meta.activePath) ? [...meta.activePath] : [];
            if (activePath[activePath.length - 1] !== messageId) return false;

            const savedTails = { ...(meta.savedTails || {}) } as Record<string, string[]>;
            delete savedTails[messageId];
            this.updateThread(threadId, {
                metadata: { ...meta, activePath: activePath.slice(0, -1), savedTails },
            });
            this.db!.delete(chatMessages).where(eq(chatMessages.id, messageId)).run();
            return true;
        });

        const discarded = discard.immediate();
        if (discarded) {
            this.removeGalleryImagesForMessage(messageId);
            this.deleteFtsForMessage(messageId);
            this.deleteReferenceLinksForMessage(messageId);
        }
        return discarded;
    }

    /**
     * Select a different version for the same slot, restoring its saved tail if available.
     */
    selectVersion(threadId: string, currentMessageId: string, newMessageId: string): string[] {
        const thread = this.getThreadById(threadId);
        if (!thread) throw new Error('Thread not found');
        const meta = (thread.metadata || {}) as any;
        const activePath: string[] = Array.isArray(meta.activePath) ? [...meta.activePath] : [];
        const idx = activePath.indexOf(currentMessageId);
        if (idx === -1) return activePath;
        const savedTails = { ...(meta.savedTails || {}) } as Record<string, string[]>;
        // Save current tail for current message
        const currentTail = activePath.slice(idx + 1);
        savedTails[currentMessageId] = currentTail;
        const restoredTail = Array.isArray(savedTails[newMessageId]) ? savedTails[newMessageId] : [];
        const newActive = [...activePath.slice(0, idx), newMessageId, ...restoredTail];
        const newMeta = { ...meta, activePath: newActive, savedTails };
        this.updateThread(threadId, { metadata: newMeta });
        return newActive;
    }

    // Providers CRUD
    getAllProviders(): Provider[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(providers).orderBy(desc(providers.createdAt)).all();
    }

    /**
     * Get a provider by ID from DATABASE ONLY.
     *
     * ⚠️ WARNING: This does NOT include plugin providers!
     * For most use cases, use `getUnifiedProvider()` from ai-model.ts instead,
     * which handles both database providers AND plugin providers.
     *
     * Only use this method when you specifically need database-only operations
     * (e.g., updating provider config, importing settings).
     */
    getProviderByIdFromDatabaseOnly(id: string): Provider | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.select().from(providers).where(eq(providers.id, id)).get();
        if (!result) return undefined;

        return result;
    }

    getEnabledProviders(): Provider[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(providers).where(eq(providers.enabled, true)).orderBy(desc(providers.createdAt)).all();
    }

    createProvider(name: string, type: DatabaseProviderType, apiKey: string, baseURL?: string, customId?: string): Provider {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = customId || this.generateId();
        const now = new Date().toISOString();

        const newProvider: NewProvider = {
            id,
            name,
            type,
            apiKey,
            models: [],
            baseURL: baseURL || null,
            enabled: true,
            createdAt: now,
            updatedAt: now,
        };

        const result = this.db.insert(providers).values(newProvider).returning().get();
        return result;
    }

    updateProvider(id: string, updates: Partial<Omit<Provider, 'id' | 'createdAt'>>): Provider | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateData: Partial<NewProvider> = {
            ...updates,
            ...(updates.models !== undefined ? { models: normalizeEnabledModelIds(updates.models) } : {}),
            ...(updates.customHeaders !== undefined
                ? { customHeaders: normalizeProviderCustomHeaders(updates.customHeaders) }
                : {}),
            updatedAt: now,
        };

        const result = this.db.update(providers).set(updateData).where(eq(providers.id, id)).returning().get();

        return result;
    }

    deleteProvider(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(providers).where(eq(providers.id, id)).run();

        return result.changes > 0;
    }

    /**
     * Update enabled model IDs for a provider.
     * @param providerId - The provider ID
     * @param modelIds - Array of enabled model IDs (references availableModels)
     */
    updateProviderModels(providerId: string, modelIds: string[]): Provider | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const provider = this.getProviderByIdFromDatabaseOnly(providerId);
        if (!provider) {
            return undefined;
        }

        const ids = normalizeEnabledModelIds(modelIds);
        this.db.update(providers).set({ models: ids }).where(eq(providers.id, providerId)).run();

        provider.models = ids;
        return provider;
    }

    updateProviderAvailableModels(providerId: string, availableModels: StoredProviderModel[]): Provider | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const provider = this.getProviderByIdFromDatabaseOnly(providerId);
        if (!provider) {
            return undefined;
        }

        // Filter out invalid models (missing id) to prevent data corruption
        const validModels = availableModels.filter(m => m && typeof m.id === 'string' && m.id.length > 0);

        this.db.update(providers).set({ availableModels: validModels }).where(eq(providers.id, providerId)).run();

        provider.availableModels = validModels;
        return provider;
    }

    // Settings CRUD
    /** storageBytes is the database's size on disk, its WAL included. */
    storageBytes(): number {
        let n = 0;
        for (const f of [this.dbPath, `${this.dbPath}-wal`]) {
            try {
                n += fs.statSync(f).size;
            } catch {}
        }
        return n;
    }

    /**
     * reclaimSpace is Settings → Data → Reclaim space (as T3Code): a full
     * VACUUM, asked for by hand so its pause is expected, which also turns
     * on incremental auto-vacuum for a database made before it was the
     * default, so the launch-time slices keep it small from then on.
     */
    reclaimSpace(): { before: number; after: number } {
        const db = this.sqlite;
        if (!db) throw new Error('Database not initialized');
        db.pragma('wal_checkpoint(TRUNCATE)');
        const before = this.storageBytes();
        // PRAGMA auto_vacuum answers this connection's copy of the header, read
        // when its last read transaction began; another connection (the Go
        // server's, a tool's) may have VACUUMed since. A read refreshes it
        // first, as server-go/internal/datastorage Reclaim does.
        db.prepare('SELECT count(*) FROM sqlite_master').get();
        if (Number(db.pragma('auto_vacuum', { simple: true })) !== 2) {
            db.pragma('auto_vacuum = INCREMENTAL');
        }
        db.exec('VACUUM');
        db.pragma('wal_checkpoint(TRUNCATE)');
        return { before, after: this.storageBytes() };
    }

    getSettings(): { settingsData: string } | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.select().from(appSettings).where(eq(appSettings.id, 'default')).get();
        return result ? { settingsData: result.settingsData } : undefined;
    }

    saveSettings(settingsData: string): AppSettings {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const existingSettings = this.db.select().from(appSettings).where(eq(appSettings.id, 'default')).get();

        if (existingSettings) {
            // Update existing settings
            const result = this.db
                .update(appSettings)
                .set({
                    settingsData,
                    updatedAt: now,
                })
                .where(eq(appSettings.id, 'default'))
                .returning()
                .get();
            return result;
        } else {
            // Create new settings
            const newSettings: NewAppSettings = {
                id: 'default',
                settingsData,
                createdAt: now,
                updatedAt: now,
            };
            const result = this.db.insert(appSettings).values(newSettings).returning().get();
            return result;
        }
    }

    resetSettings(): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(appSettings).where(eq(appSettings.id, 'default')).run();
        return result.changes > 0;
    }

    // ========================================================================
    // Channel Mappings (Telegram/Discord integration)
    // ========================================================================

    getActiveChannelMapping(platform: string, externalChatId: string, externalUserId: string): ChannelMapping | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db
            .select()
            .from(channelMappings)
            .where(
                and(
                    eq(channelMappings.platform, platform as any),
                    eq(channelMappings.externalChatId, externalChatId),
                    eq(channelMappings.externalUserId, externalUserId),
                    eq(channelMappings.isActive, true)
                )
            )
            .get();
    }

    createChannelMapping(mapping: NewChannelMapping): ChannelMapping {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.insert(channelMappings).values(mapping).returning().get();
    }

    setActiveChannelMapping(platform: string, externalChatId: string, externalUserId: string, threadId: string): void {
        if (!this.db) throw new Error('Database not initialized');

        // Deactivate all mappings for this chat/user
        this.db
            .update(channelMappings)
            .set({ isActive: false, updatedAt: new Date().toISOString() })
            .where(
                and(
                    eq(channelMappings.platform, platform as any),
                    eq(channelMappings.externalChatId, externalChatId),
                    eq(channelMappings.externalUserId, externalUserId)
                )
            )
            .run();

        // Try to activate existing mapping for this thread
        const result = this.db
            .update(channelMappings)
            .set({ isActive: true, updatedAt: new Date().toISOString() })
            .where(
                and(
                    eq(channelMappings.platform, platform as any),
                    eq(channelMappings.externalChatId, externalChatId),
                    eq(channelMappings.externalUserId, externalUserId),
                    eq(channelMappings.threadId, threadId)
                )
            )
            .run();

        // If no existing mapping, create one
        if (result.changes === 0) {
            const now = new Date().toISOString();
            this.db
                .insert(channelMappings)
                .values({
                    id: this.generateId(),
                    platform: platform as any,
                    externalChatId,
                    externalUserId,
                    threadId,
                    isActive: true,
                    createdAt: now,
                    updatedAt: now,
                })
                .run();
        }
    }

    getChannelMappingsByThreadId(threadId: string): ChannelMapping[] {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(channelMappings).where(eq(channelMappings.threadId, threadId)).all();
    }

    /**
     * Get distinct channels for a platform with their most recent thread title for display.
     */
    getDistinctChannels(platform: string): Array<{ externalChatId: string; label: string; lastActive: string }> {
        if (!this.db) throw new Error('Database not initialized');
        const sqlite = this.getSqlite();
        if (!sqlite) throw new Error('Database not initialized');
        const rows = sqlite
            .prepare(
                `SELECT cm.external_chat_id, ct.title, cm.updated_at
                 FROM channel_mappings cm
                 LEFT JOIN chat_threads ct ON cm.thread_id = ct.id
                 WHERE cm.platform = ?
                 GROUP BY cm.external_chat_id
                 ORDER BY cm.updated_at DESC`
            )
            .all(platform) as Array<{ external_chat_id: string; title: string | null; updated_at: string }>;
        return rows.map(r => ({
            externalChatId: r.external_chat_id,
            label: r.title || r.external_chat_id,
            lastActive: r.updated_at,
        }));
    }

    getChannelMappingsForUser(platform: string, externalUserId: string): ChannelMapping[] {
        if (!this.db) throw new Error('Database not initialized');
        return this.db
            .select()
            .from(channelMappings)
            .where(and(eq(channelMappings.platform, platform as any), eq(channelMappings.externalUserId, externalUserId)))
            .orderBy(desc(channelMappings.updatedAt))
            .all();
    }

    // Utility methods
    generateId(): string {
        return Date.now().toString(36) + Math.random().toString(36).substr(2);
    }

    close(): void {
        this.ftsRowids.clear();
        if (this.sqlite) {
            this.sqlite.close();
            console.log('Database connection closed');
            this.sqlite = null;
            this.db = null;
        }
    }

    // Migration and maintenance
    clearAllData(): void {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        this.db.delete(chatMessages).run();
        this.db.delete(chatThreads).run();
        this.db.delete(appSettings).run();
        this.db.delete(providers).run();
        this.db.delete(modelCapabilitiesCache).run();
        this.db.delete(providerModelsCache).run();
    }

    // Model Capabilities Cache CRUD
    getAllModelCapabilitiesCache(): ModelCapabilitiesCache[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(modelCapabilitiesCache).all();
    }

    /** Direct better-sqlite3 read skipping Drizzle mapping and eager JSON.parse of ~16k rows. */
    getAllModelCapabilitiesCacheRaw(): Array<{ id: string; capabilities: string; fetchedAt: string }> {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }
        return this.sqlite
            .prepare('SELECT id, capabilities, fetched_at AS fetchedAt FROM model_capabilities_cache')
            .all() as Array<{ id: string; capabilities: string; fetchedAt: string }>;
    }

    getModelCapabilitiesFromCache(modelId: string): ModelCapabilitiesCache | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(modelCapabilitiesCache).where(eq(modelCapabilitiesCache.id, modelId)).get();
    }

    setModelCapabilitiesCache(modelId: string, capabilities: StoredModelCapabilities, fetchedAt: string): ModelCapabilitiesCache {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const existing = this.getModelCapabilitiesFromCache(modelId);

        if (existing) {
            const result = this.db
                .update(modelCapabilitiesCache)
                .set({
                    capabilities,
                    fetchedAt,
                    updatedAt: now,
                })
                .where(eq(modelCapabilitiesCache.id, modelId))
                .returning()
                .get();
            return result;
        } else {
            const newEntry: NewModelCapabilitiesCache = {
                id: modelId,
                capabilities,
                fetchedAt,
                createdAt: now,
                updatedAt: now,
            };
            const result = this.db.insert(modelCapabilitiesCache).values(newEntry).returning().get();
            return result;
        }
    }

    bulkSetModelCapabilitiesCache(entries: Array<{ modelId: string; capabilities: StoredModelCapabilities }>, fetchedAt: string): void {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();

        // Use a transaction for bulk insert/update
        const insertOrUpdate = this.sqlite.prepare(`
            INSERT INTO model_capabilities_cache (id, capabilities, fetched_at, created_at, updated_at)
            VALUES (?, ?, ?, ?, ?)
            ON CONFLICT(id) DO UPDATE SET
                capabilities = excluded.capabilities,
                fetched_at = excluded.fetched_at,
                updated_at = excluded.updated_at
        `);

        const transaction = this.sqlite.transaction(() => {
            for (const entry of entries) {
                insertOrUpdate.run(entry.modelId, JSON.stringify(entry.capabilities), fetchedAt, now, now);
            }
        });

        transaction.immediate();
    }

    clearModelCapabilitiesCache(): void {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        this.db.delete(modelCapabilitiesCache).run();
    }

    // Provider Models Cache CRUD
    getProviderModelsCacheById(cacheKey: string): ProviderModelsCache | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(providerModelsCache).where(eq(providerModelsCache.id, cacheKey)).get();
    }

    getProviderModelsCacheByProviderId(providerId: string): ProviderModelsCache | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(providerModelsCache).where(eq(providerModelsCache.providerId, providerId)).get();
    }

    setProviderModelsCache(cacheKey: string, providerId: string, models: StoredProviderModel[], fetchedAt: string): ProviderModelsCache {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const existing = this.getProviderModelsCacheById(cacheKey);

        if (existing) {
            const result = this.db
                .update(providerModelsCache)
                .set({
                    providerId,
                    models,
                    fetchedAt,
                    updatedAt: now,
                })
                .where(eq(providerModelsCache.id, cacheKey))
                .returning()
                .get();
            return result;
        } else {
            const newEntry: NewProviderModelsCache = {
                id: cacheKey,
                providerId,
                models,
                fetchedAt,
                createdAt: now,
                updatedAt: now,
            };
            const result = this.db.insert(providerModelsCache).values(newEntry).returning().get();
            return result;
        }
    }

    deleteProviderModelsCache(cacheKey: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const result = this.db.delete(providerModelsCache).where(eq(providerModelsCache.id, cacheKey)).run();
        return result.changes > 0;
    }

    deleteProviderModelsCacheByProviderId(providerId: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const result = this.db.delete(providerModelsCache).where(eq(providerModelsCache.providerId, providerId)).run();
        return result.changes > 0;
    }

    clearProviderModelsCache(): void {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        this.db.delete(providerModelsCache).run();
    }

    // Thread Diff Stats Cache CRUD
    getThreadDiffStatsCache(threadId: string): ThreadDiffStatsCache | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(threadDiffStatsCache).where(eq(threadDiffStatsCache.id, threadId)).get();
    }

    setThreadDiffStatsCache(
        threadId: string,
        threadUpdatedAt: string,
        stats: { additions: number; deletions: number; filesChanged: number }
    ): ThreadDiffStatsCache {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const existing = this.getThreadDiffStatsCache(threadId);

        if (existing) {
            const result = this.db
                .update(threadDiffStatsCache)
                .set({
                    threadUpdatedAt,
                    additions: stats.additions,
                    deletions: stats.deletions,
                    filesChanged: stats.filesChanged,
                    updatedAt: now,
                })
                .where(eq(threadDiffStatsCache.id, threadId))
                .returning()
                .get();
            return result;
        } else {
            const newEntry: NewThreadDiffStatsCache = {
                id: threadId,
                threadUpdatedAt,
                additions: stats.additions,
                deletions: stats.deletions,
                filesChanged: stats.filesChanged,
                createdAt: now,
                updatedAt: now,
            };
            const result = this.db.insert(threadDiffStatsCache).values(newEntry).returning().get();
            return result;
        }
    }

    deleteThreadDiffStatsCache(threadId: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const result = this.db.delete(threadDiffStatsCache).where(eq(threadDiffStatsCache.id, threadId)).run();
        return result.changes > 0;
    }

    // --- Secrets (encrypted third-party tokens; see secretsService) ---

    listSecrets(): SecretRow[] {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(secrets).all();
    }

    getSecret(name: string): SecretRow | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(secrets).where(eq(secrets.name, name)).get();
    }

    upsertSecret(entry: { name: string; encryptedValue: string; note: string | null; env: number }): SecretRow {
        if (!this.db) throw new Error('Database not initialized');
        const now = new Date().toISOString();
        const existing = this.getSecret(entry.name);
        if (existing) {
            return this.db
                .update(secrets)
                .set({ encryptedValue: entry.encryptedValue, note: entry.note, env: entry.env, updatedAt: now })
                .where(eq(secrets.name, entry.name))
                .returning()
                .get();
        }
        return this.db
            .insert(secrets)
            .values({ name: entry.name, encryptedValue: entry.encryptedValue, note: entry.note, env: entry.env, createdAt: now, updatedAt: now })
            .returning()
            .get();
    }

    deleteSecret(name: string): boolean {
        if (!this.db) throw new Error('Database not initialized');
        const result = this.db.delete(secrets).where(eq(secrets.name, name)).run();
        return result.changes > 0;
    }

    // --- Tool-call group summaries (model-generated, localized) ---

    getToolGroupSummary(segmentKey: string): ToolGroupSummaryRow | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(toolGroupSummaries).where(eq(toolGroupSummaries.segmentKey, segmentKey)).get();
    }

    getToolGroupSummariesBatch(segmentKeys: string[]): Record<string, ToolGroupSummaryText> {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const out: Record<string, ToolGroupSummaryText> = {};
        const unique = [...new Set(segmentKeys.filter(Boolean))];
        const chunk = 200;
        for (let i = 0; i < unique.length; i += chunk) {
            const rows = this.db
                .select()
                .from(toolGroupSummaries)
                .where(inArray(toolGroupSummaries.segmentKey, unique.slice(i, i + chunk)))
                .all();
            for (const row of rows) {
                if (row.summaries) out[row.segmentKey] = row.summaries;
            }
        }
        return out;
    }

    upsertToolGroupSummary(entry: {
        segmentKey: string;
        threadId: string;
        messageId: string;
        toolSignature?: string;
        summaries: ToolGroupSummaryText;
        model?: string | null;
    }): ToolGroupSummaryRow {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        const now = new Date().toISOString();
        const existing = this.getToolGroupSummary(entry.segmentKey);
        if (existing) {
            return this.db
                .update(toolGroupSummaries)
                .set({
                    threadId: entry.threadId,
                    messageId: entry.messageId,
                    toolSignature: entry.toolSignature ?? null,
                    summaries: entry.summaries,
                    model: entry.model ?? null,
                    updatedAt: now,
                })
                .where(eq(toolGroupSummaries.segmentKey, entry.segmentKey))
                .returning()
                .get();
        }
        const newEntry: NewToolGroupSummaryRow = {
            segmentKey: entry.segmentKey,
            threadId: entry.threadId,
            messageId: entry.messageId,
            toolSignature: entry.toolSignature ?? null,
            summaries: entry.summaries,
            model: entry.model ?? null,
            createdAt: now,
            updatedAt: now,
        };
        return this.db.insert(toolGroupSummaries).values(newEntry).returning().get();
    }

    searchThreads(
        keyword: string,
        options?: {
            limit?: number;
            contextSize?: number;
            maxMessagesPerThread?: number;
            workspaceId?: string;
            metadataOnly?: boolean;
            /** Excerpts of up to this many matching messages per thread (0–5). */
            hits?: number;
        }
    ): ThreadSearchResult[] {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const query = keyword.trim();
        if (!query) {
            return [];
        }

        const limit = Math.max(1, Math.min(50, options?.limit ?? 20));
        const contextSize = Math.max(0, Math.min(10, options?.contextSize ?? 3));
        const minMaxMessages = contextSize * 2 + 1;
        const maxMessagesPerThread = Math.max(minMaxMessages, Math.min(200, options?.maxMessagesPerThread ?? 50));

        // Tokenize search query for CJK support (same tokenization as indexing)
        const tokenizedQuery = tokenizeForSearch(query);

        // Build FTS5 query - each token should match
        // For "今天 天气" we want to find documents containing both tokens
        const tokens = tokenizedQuery.split(/\s+/).filter(Boolean);
        const ftsQuery = tokens.map(t => `"${t.replace(/"/g, '""')}"`).join(' ');

        // The project scope goes into the queries, ahead of the candidate caps:
        // filtering after them let other projects fill the 1000 message and
        // 100 title candidates, and a project's own match went unfound
        // (Discord: Been).
        const scoped = options?.workspaceId !== undefined;
        const contentless = this.isFtsContentless();
        const ftsSql = contentless
            ? `
            SELECT m.thread_id, m.message_id
            FROM messages_fts
            JOIN messages_fts_map m ON m.fts_rowid = messages_fts.rowid
            WHERE messages_fts MATCH ? AND m.thread_id NOT IN (${BOT_LANE_IDS_SQL})${scoped ? ' AND m.thread_id IN (SELECT id FROM chat_threads WHERE workspace_id = ?)' : ''}
            ORDER BY messages_fts.rank
            LIMIT 1000
        `
            : `
            SELECT thread_id, message_id
            FROM messages_fts
            WHERE messages_fts MATCH ? AND thread_id NOT IN (${BOT_LANE_IDS_SQL})${scoped ? ' AND thread_id IN (SELECT id FROM chat_threads WHERE workspace_id = ?)' : ''}
            ORDER BY rank
            LIMIT 1000
        `;
        const ftsResults = this.sqlite
            .prepare(ftsSql)
            .all(...(scoped ? [ftsQuery, options!.workspaceId] : [ftsQuery])) as { thread_id: string; message_id: string }[];

        // Group matches by thread and count
        const threadMatches = new Map<string, Set<string>>();
        for (const row of ftsResults) {
            if (!threadMatches.has(row.thread_id)) {
                threadMatches.set(row.thread_id, new Set());
            }
            threadMatches.get(row.thread_id)!.add(row.message_id);
        }

        // Also search thread titles — use deferred trigram FTS5 when ready (>= 3 codepoints, no LIKE wildcards)
        const normalizedQuery = query.toLowerCase();
        const useTitleFts =
            Array.from(normalizedQuery).length >= 3 &&
            !normalizedQuery.includes('%') &&
            !normalizedQuery.includes('_') &&
            this.isThreadTitleFtsReady();
        const titleMatches = (
            useTitleFts
                ? this.sqlite
                      .prepare(
                          `
            SELECT t.id FROM chat_threads_title_fts f
            JOIN chat_threads t ON t.rowid = f.rowid
            WHERE chat_threads_title_fts MATCH ? AND LOWER(t.title) LIKE ? AND ${notBotLaneSql('t.')}${scoped ? ' AND t.workspace_id = ?' : ''}
            LIMIT 100
        `
                      )
                      .all(
                          ...(scoped
                              ? [`"${normalizedQuery.replace(/"/g, '""')}"`, `%${normalizedQuery}%`, options!.workspaceId]
                              : [`"${normalizedQuery.replace(/"/g, '""')}"`, `%${normalizedQuery}%`])
                      )
                : this.sqlite
                      .prepare(
                          `
            SELECT id FROM chat_threads
            WHERE LOWER(title) LIKE ? AND ${notBotLaneSql()}${scoped ? ' AND workspace_id = ?' : ''}
            LIMIT 100
        `
                      )
                      .all(...(scoped ? [`%${normalizedQuery}%`, options!.workspaceId] : [`%${normalizedQuery}%`]))
        ) as { id: string }[];

        for (const row of titleMatches) {
            if (!threadMatches.has(row.id)) {
                threadMatches.set(row.id, new Set());
            }
        }

        if (threadMatches.size === 0) {
            return [];
        }

        const hitCount = Math.max(0, Math.min(5, options?.hits ?? 0));
        const readMessage = hitCount > 0 ? this.sqlite.prepare('SELECT message FROM chat_messages WHERE id = ?') : null;

        // Batch-fetch candidate thread metadata in chunks instead of N+1 getThreadById
        // calls, then sort by (matchCount DESC, updatedAt DESC) BEFORE hydrating
        // full message bodies. Only the winning top-`limit` threads load messages.
        const candidateIds = Array.from(threadMatches.keys());
        const threadById = new Map<string, ChatThread>();
        const CHUNK = 500;
        for (let i = 0; i < candidateIds.length; i += CHUNK) {
            for (const t of this.getThreadsByIds(candidateIds.slice(i, i + CHUNK))) {
                threadById.set(t.id, t);
            }
        }

        const candidates: Array<{ thread: ChatThread; matchedMessageIds: Set<string>; matchCount: number; updatedMs: number }> = [];
        for (const [threadId, matchedMessageIds] of threadMatches) {
            const thread = threadById.get(threadId);
            if (!thread) continue;
            // Filter before loading any message bodies. A project is a container,
            // not a thread with a similar title.
            if (options?.workspaceId !== undefined && thread.workspaceId !== options.workspaceId) continue;
            candidates.push({
                thread,
                matchedMessageIds,
                matchCount: matchedMessageIds.size || 1, // At least 1 for title match
                updatedMs: new Date(thread.updatedAt).getTime(),
            });
        }

        // Sort by match count (descending), then by updated date (descending)
        candidates.sort((a, b) => {
            if (b.matchCount !== a.matchCount) {
                return b.matchCount - a.matchCount;
            }
            return b.updatedMs - a.updatedMs;
        });

        const results: ThreadSearchResult[] = [];
        const workspaceNameCache = new Map<string, string | null>();
        const getWorkspaceName = (wsId: string | null | undefined): string | null => {
            if (!wsId) return null;
            if (workspaceNameCache.has(wsId)) return workspaceNameCache.get(wsId)!;
            const name = this.getWorkspaceById(wsId)?.name ?? null;
            workspaceNameCache.set(wsId, name);
            return name;
        };

        for (const { thread, matchedMessageIds, matchCount } of candidates) {
            if (results.length >= limit) break;

            const messages = options?.metadataOnly ? [] : this.getMessagesByThreadId(thread.id);
            if (!options?.metadataOnly && messages.length === 0 && matchedMessageIds.size === 0) continue;

            // Build a set of indices for matched messages
            const matchedIndices = new Set<number>();
            for (let i = 0; i < messages.length; i++) {
                if (matchedMessageIds.has(messages[i].id)) {
                    matchedIndices.add(i);
                }
            }

            // Include context around matched messages
            const included = new Set<number>();
            for (const idx of matchedIndices) {
                const start = Math.max(0, idx - contextSize);
                const end = Math.min(messages.length - 1, idx + contextSize);
                for (let i = start; i <= end; i++) {
                    included.add(i);
                    if (included.size >= maxMessagesPerThread) break;
                }
                if (included.size >= maxMessagesPerThread) break;
            }

            // If no message matches but title matched, include first few messages
            if (included.size === 0 && messages.length > 0) {
                for (let i = 0; i < Math.min(3, messages.length); i++) {
                    included.add(i);
                }
            }

            const sortedIndices = Array.from(included).sort((a, b) => a - b);
            const subset = sortedIndices.map(index => messages[index]);

            results.push({
                id: thread.id,
                title: thread.title,
                workspaceId: thread.workspaceId ?? null,
                workspaceName: getWorkspaceName(thread.workspaceId),
                model: thread.model ?? null,
                isGenerating: Boolean(thread.isGenerating),
                createdAt: thread.createdAt,
                updatedAt: thread.updatedAt,
                matchCount,
                messages: subset,
                ...(readMessage ? { hits: this.searchHits(readMessage, [...matchedMessageIds].slice(0, hitCount), query) } : {}),
            });
        }

        return results;
    }

    /** Excerpts of these matching messages, in the order given (best rank first). */
    private searchHits(readMessage: Database.Statement, messageIds: string[], query: string): NonNullable<ThreadSearchResult['hits']> {
        const hits: NonNullable<ThreadSearchResult['hits']> = [];
        for (const messageId of messageIds) {
            const row = readMessage.get(messageId) as { message?: string } | undefined;
            if (!row?.message) continue;
            let parsed: unknown;
            try {
                parsed = JSON.parse(row.message);
            } catch {
                continue;
            }
            const text = this.extractTextFromMessageObject(parsed);
            if (!text) continue;
            // Rows are keyed `${threadId}--${uiMessageId}`; report the UI message id.
            let id = messageId.includes('--') ? messageId.slice(messageId.indexOf('--') + 2) : messageId;
            let role = 'unknown';
            if (parsed && typeof parsed === 'object') {
                const obj = parsed as { id?: unknown; role?: unknown };
                if (typeof obj.id === 'string' && obj.id) id = obj.id;
                if (typeof obj.role === 'string') role = obj.role;
            }
            hits.push({ messageId: id, role, snippet: searchHitSnippet(text, query) });
        }
        return hits;
    }

    // Prompt Apps CRUD
    getAllPromptApps(): PromptApp[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(promptApps).orderBy(asc(promptApps.sortOrder), desc(promptApps.createdAt)).all();
    }

    getEnabledPromptApps(): PromptApp[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(promptApps).where(eq(promptApps.enabled, true)).orderBy(asc(promptApps.sortOrder), desc(promptApps.createdAt)).all();
    }

    getPromptAppById(id: string): PromptApp | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(promptApps).where(eq(promptApps.id, id)).get();
    }

    createPromptApp(data: {
        name: string;
        description?: string;
        icon?: string;
        promptTemplate: string;
        placeholders?: PlaceholderConfig[];
        model?: string;
        tools?: string[] | '__auto__';
        reasoningEffort?: ReasoningEffort;
        expectsImageResult?: boolean;
        isIncognito?: boolean;
        enabled?: boolean;
        shortcut?: string;
    }): PromptApp {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        // Get max sort order
        const maxSortOrder = this.db.select({ maxSort: promptApps.sortOrder }).from(promptApps).orderBy(desc(promptApps.sortOrder)).limit(1).get();
        const sortOrder = (maxSortOrder?.maxSort ?? -1) + 1;

        const newPromptApp: NewPromptApp = {
            id,
            name: data.name,
            description: data.description || null,
            icon: data.icon || null,
            promptTemplate: data.promptTemplate,
            placeholders: data.placeholders || [],
            model: data.model || null,
            tools: data.tools || null,
            reasoningEffort: data.reasoningEffort || null,
            expectsImageResult: data.expectsImageResult ?? false,
            isIncognito: data.isIncognito ?? false,
            enabled: data.enabled ?? true,
            shortcut: data.shortcut || null,
            sortOrder,
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(promptApps).values(newPromptApp).returning().get();
    }

    updatePromptApp(id: string, updates: Partial<Omit<PromptApp, 'id' | 'createdAt'>>): PromptApp | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateData: Partial<NewPromptApp> = {
            ...updates,
            updatedAt: now,
        };

        return this.db.update(promptApps).set(updateData).where(eq(promptApps.id, id)).returning().get();
    }

    updatePromptAppWindowSize(id: string, width: number, height: number): PromptApp | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        return this.db
            .update(promptApps)
            .set({
                windowWidth: width,
                windowHeight: height,
                updatedAt: now,
            })
            .where(eq(promptApps.id, id))
            .returning()
            .get();
    }

    deletePromptApp(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        // Executions will be cascade deleted
        const result = this.db.delete(promptApps).where(eq(promptApps.id, id)).run();
        return result.changes > 0;
    }

    reorderPromptApps(orderedIds: string[]): void {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateStmt = this.sqlite.prepare('UPDATE prompt_apps SET sort_order = ?, updated_at = ? WHERE id = ?');

        const transaction = this.sqlite.transaction(() => {
            orderedIds.forEach((id, index) => {
                updateStmt.run(index, now, id);
            });
        });

        transaction.immediate();
    }

    // Prompt App Executions CRUD
    getPromptAppExecutions(promptAppId: string, limit?: number): PromptAppExecution[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const query = this.db
            .select()
            .from(promptAppExecutions)
            .where(eq(promptAppExecutions.promptAppId, promptAppId))
            .orderBy(desc(promptAppExecutions.createdAt));

        if (limit) {
            return query.limit(limit).all();
        }
        return query.all();
    }

    getPromptAppExecutionById(id: string): PromptAppExecution | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(promptAppExecutions).where(eq(promptAppExecutions.id, id)).get();
    }

    createPromptAppExecution(data: {
        promptAppId: string;
        threadId?: string;
        inputValues: Record<string, unknown>;
        generatedPrompt: string;
        attachmentCount?: number;
    }): PromptAppExecution {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        const newExecution: NewPromptAppExecution = {
            id,
            promptAppId: data.promptAppId,
            threadId: data.threadId || null,
            inputValues: data.inputValues,
            generatedPrompt: data.generatedPrompt,
            attachmentCount: data.attachmentCount ?? 0,
            createdAt: now,
        };

        return this.db.insert(promptAppExecutions).values(newExecution).returning().get();
    }

    deletePromptAppExecution(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(promptAppExecutions).where(eq(promptAppExecutions.id, id)).run();
        return result.changes > 0;
    }

    // Get threads by prompt app ID
    getThreadsByPromptAppId(promptAppId: string): ChatThread[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(chatThreads).where(eq(chatThreads.promptAppId, promptAppId)).orderBy(desc(chatThreads.updatedAt)).all();
    }

    // Create thread with prompt app association
    createThreadWithPromptApp(
        title: string,
        promptAppId: string,
        options?: {
            model?: string;
            tools?: string[] | '__auto__' | null;
            reasoningEffort?: ReasoningEffort | null;
            isIncognito?: boolean;
        }
    ): ChatThread {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        // Use default workspace for prompt app threads
        const defaultWorkspace = this.getOrCreateDefaultWorkspace();

        const newThread: NewChatThread = {
            id,
            title,
            model: options?.model || null,
            tools: options?.tools || null,
            reasoningEffort: options?.reasoningEffort || 'medium',
            isIncognito: options?.isIncognito || false,
            promptAppId,
            workspaceId: defaultWorkspace.id,
            isGenerating: false,
            metadata: {},
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(chatThreads).values(newThread).returning().get();
    }

    // MCP Server CRUD operations
    getAllMCPServers(): MCPServer[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpServers).orderBy(desc(mcpServers.installedAt)).all();
    }

    getEnabledMCPServers(): MCPServer[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpServers).where(eq(mcpServers.enabled, true)).orderBy(desc(mcpServers.installedAt)).all();
    }

    getMCPServerById(id: string): MCPServer | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpServers).where(eq(mcpServers.id, id)).get();
    }

    getMCPServerByRegistryId(registryId: string): MCPServer | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpServers).where(eq(mcpServers.registryId, registryId)).get();
    }

    getMCPServerByName(name: string): MCPServer | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpServers).where(eq(mcpServers.name, name)).get();
    }

    createMCPServer(data: { name: string; description?: string; registryId?: string; config: MCPServerConfigData; enabled?: boolean }): MCPServer {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        const newServer: NewMCPServer = {
            id,
            registryId: data.registryId || null,
            name: data.name,
            description: data.description || null,
            config: data.config,
            enabled: data.enabled !== false,
            status: 'disconnected',
            lastError: null,
            installedAt: now,
            updatedAt: now,
        };

        return this.db.insert(mcpServers).values(newServer).returning().get();
    }

    updateMCPServer(id: string, updates: Partial<Omit<MCPServer, 'id' | 'installedAt'>>): MCPServer | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateData: Partial<NewMCPServer> = {
            ...updates,
            updatedAt: now,
        };

        return this.db.update(mcpServers).set(updateData).where(eq(mcpServers.id, id)).returning().get();
    }

    updateMCPServerStatus(id: string, status: MCPServerStatus, lastError?: string): MCPServer | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        return this.db
            .update(mcpServers)
            .set({
                status,
                lastError: lastError || null,
                updatedAt: now,
            })
            .where(eq(mcpServers.id, id))
            .returning()
            .get();
    }

    deleteMCPServer(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(mcpServers).where(eq(mcpServers.id, id)).run();
        return result.changes > 0;
    }

    // Tool approvals — a thread's "Always Allow" grants (tool-approval.ts)

    addToolApprovalGrants(threadId: string, policyKeys: string[]): void {
        if (!this.sqlite || policyKeys.length === 0) return;
        const now = new Date().toISOString();
        const insert = this.sqlite.prepare('INSERT OR IGNORE INTO tool_approval_grants (policy_key, thread_id, granted_at) VALUES (?, ?, ?)');
        this.sqlite.transaction(() => {
            for (const key of policyKeys) insert.run(key, threadId, now);
        }).immediate();
    }

    hasToolApprovalGrant(policyKeys: string[]): boolean {
        if (!this.sqlite || policyKeys.length === 0) return false;
        const placeholders = policyKeys.map(() => '?').join(', ');
        return !!this.sqlite.prepare(`SELECT 1 FROM tool_approval_grants WHERE policy_key IN (${placeholders}) LIMIT 1`).get(...policyKeys);
    }

    // Computer Use — per-app approval gate (P10)

    getComputerUseAppApproval(bundleId: string): ComputerUseAppApproval | undefined {
        if (!this.sqlite) throw new Error('Database not initialized');
        const row = this.sqlite.prepare('SELECT * FROM computer_use_app_approvals WHERE bundle_id = ?').get(bundleId) as any;
        if (!row) return undefined;
        return {
            bundleId: row.bundle_id,
            appName: row.app_name,
            approvedAt: row.approved_at,
            revokedAt: row.revoked_at,
            useCount: row.use_count,
            lastUsedAt: row.last_used_at,
        };
    }

    listComputerUseAppApprovals(): ComputerUseAppApproval[] {
        if (!this.sqlite) throw new Error('Database not initialized');
        const rows = this.sqlite.prepare('SELECT * FROM computer_use_app_approvals ORDER BY approved_at DESC').all() as any[];
        return rows.map(r => ({
            bundleId: r.bundle_id,
            appName: r.app_name,
            approvedAt: r.approved_at,
            revokedAt: r.revoked_at,
            useCount: r.use_count,
            lastUsedAt: r.last_used_at,
        }));
    }

    approveComputerUseApp(bundleId: string, appName?: string): void {
        if (!this.sqlite) throw new Error('Database not initialized');
        const now = new Date().toISOString();
        this.sqlite
            .prepare(
                `INSERT INTO computer_use_app_approvals (bundle_id, app_name, approved_at, revoked_at, use_count, last_used_at)
                 VALUES (?, ?, ?, NULL, 0, NULL)
                 ON CONFLICT(bundle_id) DO UPDATE SET approved_at = excluded.approved_at, revoked_at = NULL, app_name = COALESCE(excluded.app_name, app_name)`
            )
            .run(bundleId, appName ?? null, now);
    }

    revokeComputerUseApp(bundleId: string): void {
        if (!this.sqlite) throw new Error('Database not initialized');
        const now = new Date().toISOString();
        this.sqlite.prepare(`UPDATE computer_use_app_approvals SET revoked_at = ? WHERE bundle_id = ?`).run(now, bundleId);
    }

    bumpComputerUseAppUsage(bundleId: string): void {
        if (!this.sqlite) return;
        const now = new Date().toISOString();
        this.sqlite.prepare(`UPDATE computer_use_app_approvals SET use_count = use_count + 1, last_used_at = ? WHERE bundle_id = ?`).run(now, bundleId);
    }

    // Computer Use — action log (P11)

    logComputerUseAction(entry: {
        toolName: string;
        bundleId?: string;
        pid?: number;
        args: unknown;
        durationMs: number;
        screenshotSha?: string;
        errorCode?: string;
    }): void {
        if (!this.sqlite) return;
        const now = new Date().toISOString();
        this.sqlite
            .prepare(
                `INSERT INTO computer_use_action_log (logged_at, tool_name, bundle_id, pid, args_json, duration_ms, screenshot_sha, error_code)
                 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
            )
            .run(
                now,
                entry.toolName,
                entry.bundleId ?? null,
                entry.pid ?? null,
                JSON.stringify(entry.args),
                entry.durationMs,
                entry.screenshotSha ?? null,
                entry.errorCode ?? null
            );
    }

    listComputerUseActionLog(limit = 100): ComputerUseActionLogEntry[] {
        if (!this.sqlite) throw new Error('Database not initialized');
        const rows = this.sqlite.prepare('SELECT * FROM computer_use_action_log ORDER BY id DESC LIMIT ?').all(limit) as any[];
        return rows.map(r => ({
            id: r.id,
            loggedAt: r.logged_at,
            toolName: r.tool_name,
            bundleId: r.bundle_id,
            pid: r.pid,
            args: JSON.parse(r.args_json || 'null'),
            durationMs: r.duration_ms,
            screenshotSha: r.screenshot_sha,
            errorCode: r.error_code,
        }));
    }

    trimComputerUseActionLog(maxRows = 5000): void {
        if (!this.sqlite) return;
        this.sqlite
            .prepare(`DELETE FROM computer_use_action_log WHERE id NOT IN (SELECT id FROM computer_use_action_log ORDER BY id DESC LIMIT ?)`)
            .run(maxRows);
    }

    // MCP OAuth Token CRUD operations
    getMCPOAuthTokenByServerId(serverId: string): MCPOAuthToken | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpOAuthTokens).where(eq(mcpOAuthTokens.serverId, serverId)).get();
    }

    getAllMCPOAuthTokens(): MCPOAuthToken[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(mcpOAuthTokens).all();
    }

    saveMCPOAuthToken(serverId: string, data: Partial<Omit<MCPOAuthToken, 'id' | 'serverId' | 'createdAt' | 'updatedAt'>>): MCPOAuthToken {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const existing = this.getMCPOAuthTokenByServerId(serverId);

        if (existing) {
            // Update existing token
            return this.db
                .update(mcpOAuthTokens)
                .set({
                    ...data,
                    updatedAt: now,
                })
                .where(eq(mcpOAuthTokens.serverId, serverId))
                .returning()
                .get();
        } else {
            // Create new token
            const id = this.generateId();
            const newToken: NewMCPOAuthToken = {
                id,
                serverId,
                ...data,
                createdAt: now,
                updatedAt: now,
            };
            return this.db.insert(mcpOAuthTokens).values(newToken).returning().get();
        }
    }

    updateMCPOAuthToken(serverId: string, updates: Partial<Omit<MCPOAuthToken, 'id' | 'serverId' | 'createdAt'>>): MCPOAuthToken | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        return this.db
            .update(mcpOAuthTokens)
            .set({
                ...updates,
                updatedAt: now,
            })
            .where(eq(mcpOAuthTokens.serverId, serverId))
            .returning()
            .get();
    }

    deleteMCPOAuthToken(serverId: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(mcpOAuthTokens).where(eq(mcpOAuthTokens.serverId, serverId)).run();
        return result.changes > 0;
    }

    /**
     * Migrate OAuth tokens from one serverId to another
     * Used when creating a server to migrate tokens from pending:URL to actual server ID
     * If target already has a partial record, merge the tokens from source
     */
    migrateMCPOAuthToken(fromServerId: string, toServerId: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const source = this.getMCPOAuthTokenByServerId(fromServerId);
        if (!source) {
            return false;
        }

        const target = this.getMCPOAuthTokenByServerId(toServerId);
        const now = new Date().toISOString();

        if (target) {
            // Target exists - merge tokens from source
            // Priority: ALWAYS use source's tokens if they exist (source is the fresh auth result)
            const updates: Partial<MCPOAuthToken> = {
                updatedAt: now,
            };

            // Always copy tokens from source if they exist (source has fresh auth data)
            if (source.accessToken) {
                updates.accessToken = source.accessToken;
            }
            if (source.refreshToken) {
                updates.refreshToken = source.refreshToken;
            }
            if (source.tokenType) {
                updates.tokenType = source.tokenType;
            }
            if (source.expiresAt) {
                updates.expiresAt = source.expiresAt;
            }
            if (source.scope) {
                updates.scope = source.scope;
            }
            if (source.clientId) {
                updates.clientId = source.clientId;
            }
            if (source.clientSecret) {
                updates.clientSecret = source.clientSecret;
            }
            // Clear any previous error since we have fresh tokens
            updates.lastError = null;
            updates.lastErrorAt = null;

            // Update target with merged data
            this.db.update(mcpOAuthTokens).set(updates).where(eq(mcpOAuthTokens.serverId, toServerId)).run();

            // Delete source after merging
            this.deleteMCPOAuthToken(fromServerId);
            return true;
        }

        // No target - just update the serverId
        const result = this.db
            .update(mcpOAuthTokens)
            .set({
                serverId: toServerId,
                updatedAt: now,
            })
            .where(eq(mcpOAuthTokens.serverId, fromServerId))
            .run();

        return result.changes > 0;
    }

    // Workspace CRUD operations
    getAllWorkspaces(options?: { includeHiddenTemporary?: boolean; includeWorktrees?: boolean; includeArchived?: boolean }): Workspace[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const conditions: (ReturnType<typeof eq> | ReturnType<typeof or>)[] = [];

        // By default, exclude worktrees (they are auto-created per thread)
        // Use or(eq, isNull) to handle existing rows where isWorktree might be NULL
        if (!options?.includeWorktrees) {
            conditions.push(or(eq(workspaces.isWorktree, false), isNull(workspaces.isWorktree)));
        }

        // By default, only return workspaces where showInList is true
        if (!options?.includeHiddenTemporary) {
            conditions.push(eq(workspaces.showInList, true));
        }

        // Archived projects are out of every picker unless asked for.
        if (!options?.includeArchived) {
            conditions.push(isNull(workspaces.archivedAt));
        }

        if (conditions.length === 0) {
            return this.db.select().from(workspaces).orderBy(desc(workspaces.createdAt)).all();
        }

        return this.db
            .select()
            .from(workspaces)
            .where(and(...conditions))
            .orderBy(desc(workspaces.createdAt))
            .all();
    }

    getWorkspaceById(id: string): Workspace | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(workspaces).where(eq(workspaces.id, id)).get();
    }

    /**
     * Look up a workspace by path. `remoteHostId` disambiguates when the same
     * path exists both locally and on a remote host: undefined = any host
     * (first match), null = local only, string = that specific remote host.
     */
    getWorkspaceByPath(workspacePath: string, remoteHostId?: string | null): Workspace | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        if (remoteHostId === undefined) {
            return this.db.select().from(workspaces).where(eq(workspaces.path, workspacePath)).get();
        }
        const hostCondition = remoteHostId === null ? isNull(workspaces.remoteHostId) : eq(workspaces.remoteHostId, remoteHostId);
        return this.db
            .select()
            .from(workspaces)
            .where(and(eq(workspaces.path, workspacePath), hostCondition))
            .get();
    }

    /**
     * Parsed pinned references for a workspace (双链 project scope), walking up
     * the worktree parent chain so auto-worktrees inherit the project's pins.
     * Parent pins come first; duplicates (by uri) collapse to the first seen.
     */
    getWorkspacePinnedReferences(workspaceId: string): Array<{ uri: string; label: string }> {
        const chain: Workspace[] = [];
        let id: string | null | undefined = workspaceId;
        let hops = 0;
        while (id && hops++ < 5) {
            const ws = this.getWorkspaceById(id);
            if (!ws) break;
            chain.push(ws);
            id = ws.parentWorkspaceId;
        }
        const out: Array<{ uri: string; label: string }> = [];
        const seen = new Set<string>();
        for (const ws of chain.reverse()) {
            if (!ws.pinnedReferences) continue;
            try {
                const parsed = JSON.parse(ws.pinnedReferences) as Array<{ uri?: unknown; label?: unknown }>;
                if (!Array.isArray(parsed)) continue;
                for (const p of parsed) {
                    const uri = typeof p?.uri === 'string' ? p.uri : null;
                    if (!uri || seen.has(uri)) continue;
                    seen.add(uri);
                    out.push({ uri, label: typeof p?.label === 'string' && p.label ? p.label : uri });
                }
            } catch {
                /* malformed JSON — ignore that workspace's pins */
            }
        }
        return out;
    }

    // ------------------------------------------------------------------
    // Remote hosts (SSH targets for remote workspaces)
    // ------------------------------------------------------------------

    getAllRemoteHosts(): RemoteHost[] {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(remoteHosts).orderBy(desc(remoteHosts.createdAt)).all();
    }

    getRemoteHostById(id: string): RemoteHost | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(remoteHosts).where(eq(remoteHosts.id, id)).get();
    }

    // ------------------------------------------------------------------
    // Email accounts + inbox items (邮箱 Channel / 原料仓)
    // ------------------------------------------------------------------

    getAllEmailAccounts(): EmailAccount[] {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(emailAccounts).orderBy(desc(emailAccounts.createdAt)).all();
    }

    getEmailAccountById(id: string): EmailAccount | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(emailAccounts).where(eq(emailAccounts.id, id)).get();
    }

    createEmailAccount(input: Omit<NewEmailAccount, 'id' | 'createdAt' | 'updatedAt'>): EmailAccount {
        if (!this.db) throw new Error('Database not initialized');
        const now = new Date().toISOString();
        return this.db
            .insert(emailAccounts)
            .values({ ...input, id: `em_${Math.random().toString(36).slice(2, 10)}`, createdAt: now, updatedAt: now })
            .returning()
            .get();
    }

    updateEmailAccount(id: string, updates: Partial<Omit<EmailAccount, 'id' | 'createdAt'>>): EmailAccount | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db
            .update(emailAccounts)
            .set({ ...updates, updatedAt: new Date().toISOString() })
            .where(eq(emailAccounts.id, id))
            .returning()
            .get();
    }

    deleteEmailAccount(id: string): boolean {
        if (!this.db) throw new Error('Database not initialized');
        this.db.delete(inboxItems).where(eq(inboxItems.accountId, id)).run();
        return this.db.delete(emailAccounts).where(eq(emailAccounts.id, id)).run().changes > 0;
    }

    createInboxItem(input: Omit<NewInboxItem, 'id' | 'createdAt' | 'updatedAt'>): InboxItem {
        if (!this.db) throw new Error('Database not initialized');
        const now = new Date().toISOString();
        return this.db
            .insert(inboxItems)
            .values({ ...input, id: `mail_${Math.random().toString(36).slice(2, 12)}`, createdAt: now, updatedAt: now })
            .returning()
            .get();
    }

    hasInboxItemByMessageId(accountId: string, messageId: string): boolean {
        if (!this.db) throw new Error('Database not initialized');
        return !!this.db
            .select({ id: inboxItems.id })
            .from(inboxItems)
            .where(and(eq(inboxItems.accountId, accountId), eq(inboxItems.messageId, messageId)))
            .get();
    }

    getInboxItems(options: { accountId?: string; status?: 'pending' | 'dismissed' | 'done'; limit?: number } = {}): InboxItem[] {
        if (!this.db) throw new Error('Database not initialized');
        const conds = [];
        if (options.accountId) conds.push(eq(inboxItems.accountId, options.accountId));
        if (options.status) conds.push(eq(inboxItems.status, options.status));
        const base = this.db.select().from(inboxItems);
        const filtered = conds.length ? base.where(conds.length === 1 ? conds[0] : and(...conds)) : base;
        return filtered
            .orderBy(desc(inboxItems.createdAt))
            .limit(options.limit ?? 50)
            .all();
    }

    getInboxItemById(id: string): InboxItem | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(inboxItems).where(eq(inboxItems.id, id)).get();
    }

    updateInboxItem(id: string, updates: Partial<Omit<InboxItem, 'id' | 'createdAt'>>): InboxItem | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db
            .update(inboxItems)
            .set({ ...updates, updatedAt: new Date().toISOString() })
            .where(eq(inboxItems.id, id))
            .returning()
            .get();
    }

    /** Count of pending inbox items per account (for badges). */
    getInboxPendingCounts(): Record<string, number> {
        if (!this.db) throw new Error('Database not initialized');
        const rows = this.db
            .select({ accountId: inboxItems.accountId, n: sql<number>`count(*)` })
            .from(inboxItems)
            .where(eq(inboxItems.status, 'pending'))
            .groupBy(inboxItems.accountId)
            .all();
        const out: Record<string, number> = {};
        for (const r of rows) out[r.accountId] = r.n;
        return out;
    }

    getRemoteHostByTarget(sshTarget: string): RemoteHost | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(remoteHosts).where(eq(remoteHosts.sshTarget, sshTarget)).get();
    }

    createRemoteHost(data: {
        name?: string;
        sshTarget: string;
        port?: number | null;
        identityFile?: string | null;
        source?: 'manual' | 'ssh_config';
    }): RemoteHost {
        if (!this.db) throw new Error('Database not initialized');
        const now = new Date().toISOString();
        const newHost: NewRemoteHost = {
            id: this.generateId(),
            name: data.name?.trim() || data.sshTarget,
            sshTarget: data.sshTarget,
            port: data.port ?? null,
            identityFile: data.identityFile ?? null,
            source: data.source ?? 'manual',
            createdAt: now,
            updatedAt: now,
        };
        return this.db.insert(remoteHosts).values(newHost).returning().get();
    }

    updateRemoteHost(id: string, updates: Partial<Pick<RemoteHost, 'name' | 'sshTarget' | 'port' | 'identityFile'>>): RemoteHost | undefined {
        if (!this.db) throw new Error('Database not initialized');
        return this.db
            .update(remoteHosts)
            .set({ ...updates, updatedAt: new Date().toISOString() })
            .where(eq(remoteHosts.id, id))
            .returning()
            .get();
    }

    deleteRemoteHost(id: string): boolean {
        if (!this.db) throw new Error('Database not initialized');
        const result = this.db.delete(remoteHosts).where(eq(remoteHosts.id, id)).run();
        return result.changes > 0;
    }

    getWorkspaceCountByRemoteHostId(remoteHostId: string): number {
        if (!this.db) throw new Error('Database not initialized');
        return this.db.select().from(workspaces).where(eq(workspaces.remoteHostId, remoteHostId)).all().length;
    }

    createWorkspace(data: {
        path: string;
        name: string;
        remoteHostId?: string | null;
        isTemporary?: boolean;
        showInList?: boolean;
        isWorktree?: boolean;
        parentWorkspaceId?: string;
        worktreeBranch?: string;
        createdAt?: string;
        updatedAt?: string;
    }): Workspace {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        const newWorkspace: NewWorkspace = {
            id,
            path: data.path,
            name: data.name,
            remoteHostId: data.remoteHostId ?? null,
            isTemporary: data.isTemporary ?? false,
            showInList: data.showInList ?? true,
            isWorktree: data.isWorktree ?? false,
            parentWorkspaceId: data.parentWorkspaceId ?? null,
            worktreeBranch: data.worktreeBranch ?? null,
            createdAt: data.createdAt ?? now,
            updatedAt: data.updatedAt ?? now,
        };

        return this.db.insert(workspaces).values(newWorkspace).returning().get();
    }

    createTemporaryWorkspace(): Workspace {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const userDataPath = app?.getPath ? app.getPath('userData') : process.cwd();
        const workspacesDir = path.join(userDataPath, 'workspaces');

        // Ensure workspaces directory exists
        if (!fs.existsSync(workspacesDir)) {
            fs.mkdirSync(workspacesDir, { recursive: true });
        }

        // Create a unique temp workspace directory
        const id = this.generateId();
        const tempDir = path.join(workspacesDir, `temp-${id}`);
        fs.mkdirSync(tempDir, { recursive: true });

        const now = new Date().toISOString();
        const newWorkspace: NewWorkspace = {
            id,
            path: tempDir,
            name: `Temp Workspace`,
            isTemporary: true,
            showInList: false, // Temporary workspaces are hidden by default
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(workspaces).values(newWorkspace).returning().get();
    }

    /**
     * Root directory for auto-provisioned per-chat session workspaces.
     * Mirrors Codex's ~/Documents/Codex layout so artifacts stay browsable and
     * "unified" in Finder. Overridable via settings.general.sessionWorkspaceRoot.
     */
    private getSessionWorkspaceRoot(): string {
        try {
            const settingsResult = this.getSettings();
            if (settingsResult?.settingsData) {
                const settings = JSON.parse(settingsResult.settingsData);
                const custom = settings?.general?.sessionWorkspaceRoot;
                if (typeof custom === 'string' && custom.trim()) {
                    return custom.trim().replace(/^~(?=$|[/\\])/, os.homedir());
                }
            }
        } catch {
            // fall through to default
        }
        const documents = app?.getPath ? app.getPath('documents') : path.join(os.homedir(), 'Documents');
        return path.join(documents, 'Alma');
    }

    /** Normalize a tool-model slug into a filesystem-friendly folder name. Keeps unicode letters (Chinese stays readable). */
    private slugifySessionName(hint?: string): string {
        const raw = (hint || '').replace(/\s+/g, ' ').trim();
        let slug = raw
            .replace(/[\\/:*?"<>|]+/g, ' ') // drop filesystem-illegal chars
            .replace(/[\p{Cc}\p{Cf}]/gu, '') // drop control/format chars
            .replace(/\s+/g, '-')
            .replace(/-+/g, '-')
            .replace(/^-+|-+$/g, '')
            .toLowerCase();
        // Limit to ~40 code points so paths stay sane (count by code points, not UTF-16 units).
        const cps = Array.from(slug);
        if (cps.length > 40) {
            slug = cps.slice(0, 40).join('').replace(/-+$/g, '');
        }
        return slug;
    }

    /**
     * Provision a Codex-style per-chat session workspace:
     *   <root>/<YYYY-MM-DD>/<slug>[-N]/{outputs,work,tmp}
     * Final deliverables belong in outputs/, scratch code in work/, intermediates in tmp/.
     * The directory is browsable in Finder for "unified" artifact management.
     */
    createSessionWorkspace(nameHint?: string, slugOverride?: string): Workspace {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const root = this.getSessionWorkspaceRoot();
        // Local-date day bucket (not UTC) so folders match the user's calendar day.
        const now = new Date();
        const day = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`;
        const dayDir = path.join(root, day);
        fs.mkdirSync(dayDir, { recursive: true });

        const id = this.generateId();
        // Folder name is EITHER the tool model's semantic, ASCII-safe slug, OR the
        // previous generic id-based format (`chat-<id>`). The raw user message is
        // never used as a directory name — if the tool model can't name it, we fall
        // back to the old format rather than dumping the message into the path.
        const overrideSlug = this.slugifySessionName(slugOverride);
        const baseSlug = overrideSlug || `chat-${id.slice(0, 8)}`;

        // Dedup: append -2, -3, ... if the slug directory already exists that day.
        let slug = baseSlug;
        let n = 2;
        while (fs.existsSync(path.join(dayDir, slug))) {
            slug = `${baseSlug}-${n}`;
            n += 1;
        }

        const workspaceDir = path.join(dayDir, slug);
        // Scaffold the outputs/work/tmp layout up front.
        for (const sub of ['outputs', 'work', 'tmp']) {
            fs.mkdirSync(path.join(workspaceDir, sub), { recursive: true });
        }

        const nowIso = now.toISOString();
        // Prefer the readable raw hint for the UI label; fall back to the semantic
        // slug, then to a generic name when there's nothing meaningful to show.
        const trimmedHint = (nameHint || '').replace(/\s+/g, ' ').trim();
        const displayName = trimmedHint ? trimmedHint.slice(0, 60) : overrideSlug || 'Session';
        const newWorkspace: NewWorkspace = {
            id,
            path: workspaceDir,
            name: displayName,
            isTemporary: false,
            isSession: true,
            showInList: false, // browsable on disk + surfaced via TitleBar, but kept out of the project picker
            createdAt: nowIso,
            updatedAt: nowIso,
        };

        return this.db.insert(workspaces).values(newWorkspace).returning().get();
    }

    createArtifactWorkspace(name: string): Workspace {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const userDataPath = app?.getPath ? app.getPath('userData') : process.cwd();
        const artifactsDir = path.join(userDataPath, 'artifacts');
        console.log(`[createArtifactWorkspace] User data path: ${userDataPath}`);
        console.log(`[createArtifactWorkspace] Artifacts dir: ${artifactsDir}`);

        // Ensure artifacts directory exists
        if (!fs.existsSync(artifactsDir)) {
            fs.mkdirSync(artifactsDir, { recursive: true });
        }

        // Create a unique artifact workspace directory
        const id = this.generateId();
        const workspaceDir = path.join(artifactsDir, id);
        fs.mkdirSync(workspaceDir, { recursive: true });
        console.log(`[createArtifactWorkspace] Created workspace dir: ${workspaceDir}`);

        const now = new Date().toISOString();
        const newWorkspace: NewWorkspace = {
            id,
            path: workspaceDir,
            name,
            isTemporary: false,
            showInList: false, // Artifact workspaces are hidden from main list
            createdAt: now,
            updatedAt: now,
        };

        const result = this.db.insert(workspaces).values(newWorkspace).returning().get();
        console.log(`[createArtifactWorkspace] Inserted workspace with ID: ${result.id}`);
        return result;
    }

    getOrCreateDefaultWorkspace(): Workspace {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        // Default workspace is in app data directory for safety
        const userDataPath = app?.getPath ? app.getPath('userData') : process.cwd();
        const defaultPath = path.join(userDataPath, 'workspaces', 'default');

        // Check if default workspace already exists
        const existing = this.db.select().from(workspaces).where(eq(workspaces.path, defaultPath)).get();

        if (existing) {
            return existing;
        }

        // Ensure default workspace directory exists
        if (!fs.existsSync(defaultPath)) {
            fs.mkdirSync(defaultPath, { recursive: true });
        }

        // Create default workspace
        const id = this.generateId();
        const now = new Date().toISOString();

        const newWorkspace: NewWorkspace = {
            id,
            path: defaultPath,
            name: 'Default',
            isTemporary: false,
            showInList: true,
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(workspaces).values(newWorkspace).returning().get();
    }

    updateWorkspace(id: string, updates: Partial<Omit<Workspace, 'id' | 'createdAt'>>): Workspace | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        return this.db
            .update(workspaces)
            .set({
                ...updates,
                updatedAt: now,
            })
            .where(eq(workspaces.id, id))
            .returning()
            .get();
    }

    deleteWorkspace(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        // Get workspace to check if we need to delete directory
        const workspace = this.getWorkspaceById(id);
        // Threads survive the delete (see below), so a temporary directory
        // they still point at keeps their files and is left in place.
        if (workspace?.isTemporary && workspace.path && this.getThreadCountByWorkspaceId(id) === 0) {
            // Delete the temporary directory if it exists
            try {
                if (fs.existsSync(workspace.path)) {
                    fs.rmSync(workspace.path, { recursive: true, force: true });
                }
            } catch (e) {
                console.error('Failed to delete temporary workspace directory:', e);
            }
        }

        // Threads outlive their project and fall back to Uncategorized. The
        // foreign keys' ON DELETE SET NULL does the same, but only while the
        // foreign_keys pragma is on, so detach them explicitly in one transaction.
        const db = this.db;
        if (!this.sqlite) throw new Error('Database not initialized');
        return this.sqlite.transaction(() => {
            db.update(chatThreads).set({ workspaceId: null }).where(eq(chatThreads.workspaceId, id)).run();
            db.update(chatThreads).set({ artifactWorkspaceId: null }).where(eq(chatThreads.artifactWorkspaceId, id)).run();
            return db.delete(workspaces).where(eq(workspaces.id, id)).run().changes > 0;
        }).immediate();
    }

    getThreadCountByWorkspaceId(workspaceId: string): number {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.select().from(chatThreads).where(eq(chatThreads.workspaceId, workspaceId)).all();

        return result.length;
    }

    /**
     * The project's API-visible threads: its own and every worktree's, but not
     * a bot room's hidden ones (bot-lane.ts). The sidebar walks a thread's
     * workspace up to its project; this keeps workspace threadCount in step.
     */
    getShownThreadCountByWorkspaceId(workspaceId: string): number {
        if (!this.sqlite) throw new Error('Database not initialized');
        const row = this.sqlite
            .prepare(
                `WITH RECURSIVE project_tree(id, path) AS (
                    SELECT id, ',' || id || ',' FROM workspaces WHERE id = ?
                    UNION ALL
                    SELECT w.id, project_tree.path || w.id || ','
                    FROM workspaces w JOIN project_tree ON w.parent_workspace_id = project_tree.id
                    WHERE instr(project_tree.path, ',' || w.id || ',') = 0
                )
                SELECT count(*) AS n
                FROM chat_threads t JOIN project_tree ON t.workspace_id = project_tree.id
                WHERE ${notBotLaneSql('t.')}`
            )
            .get(workspaceId) as { n: number };
        return row.n;
    }

    /**
     * The folder of a workspace that existed only for chats (a per-chat session
     * workspace or an incognito temp dir), once no thread uses it any more; null
     * for anything else. Projects the user added, and folders outside Alma's own
     * roots, are never returned: the caller moves the result to the Trash.
     */
    orphanedChatWorkspace(workspaceId: string): Workspace | null {
        if (!this.db) throw new Error('Database not initialized');
        const workspace = this.getWorkspaceById(workspaceId);
        if (!workspace?.path || workspace.showInList || workspace.isWorktree) return null;
        if (!workspace.isSession && !workspace.isTemporary) return null;
        const users = this.db
            .select({ id: chatThreads.id })
            .from(chatThreads)
            .where(or(eq(chatThreads.workspaceId, workspaceId), eq(chatThreads.artifactWorkspaceId, workspaceId)))
            .all();
        if (users.length > 0) return null;
        // A chat in Recently Deleted still owns its folder until it is purged.
        try {
            if (this.sqlite?.prepare('SELECT 1 FROM thread_trash WHERE workspace_id = ? OR artifact_workspace_id = ? LIMIT 1').get(workspaceId, workspaceId)) return null;
        } catch {}
        const userData = app?.getPath ? app.getPath('userData') : process.cwd();
        const documents = app?.getPath ? app.getPath('documents') : path.join(os.homedir(), 'Documents');
        const roots = workspace.isSession ? [this.getSessionWorkspaceRoot(), path.join(documents, 'Alma')] : [path.join(userData, 'workspaces')];
        const resolved = path.resolve(workspace.path);
        return roots.some(root => resolved.startsWith(path.resolve(root) + path.sep)) ? workspace : null;
    }

    getThreadsByWorkspaceId(workspaceId: string): ChatThread[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        return this.db.select().from(chatThreads).where(eq(chatThreads.workspaceId, workspaceId)).orderBy(desc(chatThreads.updatedAt)).all();
    }

    // Quick Prompts CRUD
    getAllPrompts(): Prompt[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(prompts).orderBy(asc(prompts.sortOrder), desc(prompts.createdAt)).all();
    }

    getPromptById(id: string): Prompt | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(prompts).where(eq(prompts.id, id)).get();
    }

    getPromptByName(name: string): Prompt | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(prompts).where(eq(prompts.name, name)).get();
    }

    createPrompt(data: { name: string; content: string }): Prompt {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        // Get max sort order
        const maxSortOrder = this.db.select({ maxSort: prompts.sortOrder }).from(prompts).orderBy(desc(prompts.sortOrder)).limit(1).get();
        const sortOrder = (maxSortOrder?.maxSort ?? -1) + 1;

        const newPrompt: NewPrompt = {
            id,
            name: data.name,
            content: data.content,
            sortOrder,
            createdAt: now,
            updatedAt: now,
        };

        const created = this.db.insert(prompts).values(newPrompt).returning().get();
        this.indexBodyReferences(formatReferenceUri('prompt', created.id), created.content);
        return created;
    }

    updatePrompt(id: string, updates: Partial<Omit<Prompt, 'id' | 'createdAt'>>): Prompt | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateData: Partial<NewPrompt> = {
            ...updates,
            updatedAt: now,
        };

        const updated = this.db.update(prompts).set(updateData).where(eq(prompts.id, id)).returning().get();
        if (updated) this.indexBodyReferences(formatReferenceUri('prompt', id), updated.content);
        return updated;
    }

    deletePrompt(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(prompts).where(eq(prompts.id, id)).run();
        if (result.changes > 0) this.deleteReferenceLinksForUri(formatReferenceUri('prompt', id));
        return result.changes > 0;
    }

    reorderPrompts(orderedIds: string[]): void {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateStmt = this.sqlite.prepare('UPDATE prompts SET sort_order = ?, updated_at = ? WHERE id = ?');

        const transaction = this.sqlite.transaction(() => {
            orderedIds.forEach((id, index) => {
                updateStmt.run(index, now, id);
            });
        });

        transaction.immediate();
    }

    // Thread Labels CRUD (for GTD sidebar mode)
    getAllThreadLabels(): ThreadLabel[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(threadLabels).orderBy(asc(threadLabels.sortOrder), desc(threadLabels.createdAt)).all();
    }

    getThreadLabelById(id: string): ThreadLabel | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(threadLabels).where(eq(threadLabels.id, id)).get();
    }

    createThreadLabel(data: { name: string; color: string }): ThreadLabel {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        // Get max sort order
        const maxSortOrder = this.db.select({ maxSort: threadLabels.sortOrder }).from(threadLabels).orderBy(desc(threadLabels.sortOrder)).limit(1).get();
        const sortOrder = (maxSortOrder?.maxSort ?? -1) + 1;

        const newLabel: NewThreadLabel = {
            id,
            name: data.name,
            color: data.color,
            sortOrder,
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(threadLabels).values(newLabel).returning().get();
    }

    updateThreadLabel(id: string, updates: Partial<Omit<ThreadLabel, 'id' | 'createdAt'>>): ThreadLabel | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateData: Partial<NewThreadLabel> = {
            ...updates,
            updatedAt: now,
        };

        return this.db.update(threadLabels).set(updateData).where(eq(threadLabels.id, id)).returning().get();
    }

    deleteThreadLabel(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(threadLabels).where(eq(threadLabels.id, id)).run();
        return result.changes > 0;
    }

    reorderThreadLabels(orderedIds: string[]): void {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateStmt = this.sqlite.prepare('UPDATE thread_labels SET sort_order = ?, updated_at = ? WHERE id = ?');

        const transaction = this.sqlite.transaction(() => {
            orderedIds.forEach((id, index) => {
                updateStmt.run(index, now, id);
            });
        });

        transaction.immediate();
    }

    // Skills CRUD
    getAllSkillStates(): SkillDBRecord[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(skills).orderBy(asc(skills.sortOrder)).all();
    }

    getSkillStateById(id: string): SkillDBRecord | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(skills).where(eq(skills.id, id)).get();
    }

    getSkillStateByPath(path: string): SkillDBRecord | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(skills).where(eq(skills.path, path)).get();
    }

    upsertSkillState(data: { id: string; path: string; enabled?: boolean; sortOrder?: number }): SkillDBRecord {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const existing = this.getSkillStateById(data.id);

        if (existing) {
            // Update existing record
            return this.db
                .update(skills)
                .set({
                    path: data.path,
                    enabled: data.enabled ?? existing.enabled,
                    sortOrder: data.sortOrder ?? existing.sortOrder,
                    updatedAt: now,
                })
                .where(eq(skills.id, data.id))
                .returning()
                .get();
        } else {
            // Insert new record
            const newRecord: NewSkillDBRecord = {
                id: data.id,
                path: data.path,
                enabled: data.enabled ?? true,
                sortOrder: data.sortOrder ?? 0,
                updatedAt: now,
            };
            return this.db.insert(skills).values(newRecord).returning().get();
        }
    }

    updateSkillState(id: string, updates: Partial<Omit<SkillDBRecord, 'id'>>): SkillDBRecord | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        return this.db
            .update(skills)
            .set({
                ...updates,
                updatedAt: now,
            })
            .where(eq(skills.id, id))
            .returning()
            .get();
    }

    deleteSkillState(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(skills).where(eq(skills.id, id)).run();
        return result.changes > 0;
    }

    reorderSkills(orderedIds: string[]): void {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const updateStmt = this.sqlite.prepare('UPDATE skills SET sort_order = ?, updated_at = ? WHERE id = ?');

        const transaction = this.sqlite.transaction(() => {
            orderedIds.forEach((id, index) => {
                updateStmt.run(index, now, id);
            });
        });

        transaction.immediate();
    }

    // Plugins CRUD
    getAllPluginStates(): Plugin[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(plugins).all();
    }

    getPluginStateById(id: string): Plugin | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(plugins).where(eq(plugins.id, id)).get();
    }

    upsertPluginState(data: {
        id: string;
        name: string;
        version: string;
        description: string;
        author: string;
        icon?: string;
        source: 'local' | 'global' | 'npm' | 'url' | 'marketplace';
        sourcePath: string;
        installUrl?: string;
        manifest: string;
        enabled: boolean;
        settings: string;
        installedAt: string;
        updatedAt: string;
    }): Plugin {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const existing = this.getPluginStateById(data.id);

        if (existing) {
            // Update existing record
            return this.db
                .update(plugins)
                .set({
                    name: data.name,
                    version: data.version,
                    description: data.description,
                    author: data.author,
                    icon: data.icon,
                    source: data.source,
                    sourcePath: data.sourcePath,
                    installUrl: data.installUrl,
                    manifest: data.manifest,
                    enabled: data.enabled,
                    settings: data.settings,
                    updatedAt: data.updatedAt,
                })
                .where(eq(plugins.id, data.id))
                .returning()
                .get();
        } else {
            // Insert new record
            const newRecord: NewPlugin = {
                id: data.id,
                name: data.name,
                version: data.version,
                description: data.description,
                author: data.author,
                icon: data.icon,
                source: data.source,
                sourcePath: data.sourcePath,
                installUrl: data.installUrl,
                manifest: data.manifest,
                enabled: data.enabled,
                settings: data.settings,
                installedAt: data.installedAt,
                updatedAt: data.updatedAt,
            };
            return this.db.insert(plugins).values(newRecord).returning().get();
        }
    }

    deletePluginState(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(plugins).where(eq(plugins.id, id)).run();
        return result.changes > 0;
    }

    // Plugin Permissions CRUD
    getPluginPermissions(pluginId: string): PluginPermission[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(pluginPermissions).where(eq(pluginPermissions.pluginId, pluginId)).all();
    }

    upsertPluginPermission(data: { pluginId: string; permission: string; status: PluginPermissionStatus; grantedAt?: string }): PluginPermission {
        if (!this.db || !this.sqlite) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();

        // Check if permission exists
        const existing = this.db
            .select()
            .from(pluginPermissions)
            .where(and(eq(pluginPermissions.pluginId, data.pluginId), eq(pluginPermissions.permission, data.permission)))
            .get();

        if (existing) {
            return this.db
                .update(pluginPermissions)
                .set({
                    status: data.status,
                    grantedAt: data.grantedAt,
                    updatedAt: now,
                })
                .where(eq(pluginPermissions.id, existing.id))
                .returning()
                .get();
        } else {
            return this.db
                .insert(pluginPermissions)
                .values({
                    id: crypto.randomUUID(),
                    pluginId: data.pluginId,
                    permission: data.permission,
                    status: data.status,
                    grantedAt: data.grantedAt,
                    createdAt: now,
                    updatedAt: now,
                })
                .returning()
                .get();
        }
    }

    // Custom Themes CRUD
    getAllCustomThemes(): CustomTheme[] {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(customThemes).orderBy(desc(customThemes.createdAt)).all();
    }

    getCustomThemeById(id: string): CustomTheme | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(customThemes).where(eq(customThemes.id, id)).get();
    }

    getCustomThemeByName(name: string): CustomTheme | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }
        return this.db.select().from(customThemes).where(eq(customThemes.name, name)).get();
    }

    createCustomTheme(data: {
        name: string;
        displayName: string;
        type: 'dark' | 'light';
        base30: CustomThemeBase30;
        base16: CustomThemeBase16;
        basedOn?: string;
    }): CustomTheme {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const id = this.generateId();
        const now = new Date().toISOString();

        const newTheme: NewCustomTheme = {
            id,
            name: data.name,
            displayName: data.displayName,
            type: data.type,
            base30: data.base30,
            base16: data.base16,
            basedOn: data.basedOn ?? null,
            createdAt: now,
            updatedAt: now,
        };

        return this.db.insert(customThemes).values(newTheme).returning().get();
    }

    updateCustomTheme(id: string, updates: Partial<Omit<CustomTheme, 'id' | 'createdAt'>>): CustomTheme | undefined {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        // The Omit<> above is type-only: an HTTP body arrives as is. Never let
        // it rewrite the key or the creation time.
        const { id: _id, createdAt: _createdAt, updatedAt: _updatedAt, ...fields } = updates as Partial<CustomTheme>;
        const updateData: Partial<NewCustomTheme> = {
            ...fields,
            updatedAt: now,
        };

        return this.db.update(customThemes).set(updateData).where(eq(customThemes.id, id)).returning().get();
    }

    deleteCustomTheme(id: string): boolean {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const result = this.db.delete(customThemes).where(eq(customThemes.id, id)).run();
        return result.changes > 0;
    }

    // ==================== Import Methods (for backup restoration) ====================

    importThread(data: {
        id: string;
        title: string;
        model?: string | null;
        promptAppId?: string | null;
        workspaceId?: string | null;
        artifactWorkspaceId?: string | null;
        enableArtifacts?: boolean;
        metadata?: any;
        createdAt?: string;
        updatedAt?: string;
    }): ChatThread {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newThread: NewChatThread = {
            id: data.id,
            title: data.title,
            model: data.model || null,
            workspaceId: data.workspaceId || null,
            artifactWorkspaceId: null,
            enableArtifacts: data.enableArtifacts || false,
            isGenerating: false,
            metadata: data.metadata || {},
            createdAt: data.createdAt || now,
            updatedAt: data.updatedAt || now,
        };

        return this.db.insert(chatThreads).values(newThread).returning().get();
    }

    importMessage(data: {
        id: string;
        threadId: string;
        message: any;
        parentId?: string | null;
        slotId?: string | null;
        depth?: number;
        metadata?: any;
        createdAt?: string;
    }): ChatMessage {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newMessage: NewChatMessage = {
            id: data.id,
            threadId: data.threadId,
            message: data.message,
            createdAt: data.createdAt || now,
            updatedAt: data.createdAt || now,
            timestamp: data.createdAt || now,
            parentId: data.parentId ?? null,
            slotId: data.slotId ?? null,
            depth: data.depth ?? 0,
            metadata: data.metadata && typeof data.metadata === 'object' ? data.metadata : {},
        };

        return this.db
            .insert(chatMessages)
            .values(newMessage)
            .onConflictDoUpdate({
                target: chatMessages.id,
                set: {
                    message: newMessage.message,
                    parentId: newMessage.parentId,
                    slotId: newMessage.slotId,
                    depth: newMessage.depth,
                    metadata: newMessage.metadata,
                    updatedAt: now,
                },
            })
            .returning()
            .get();
    }

    importPromptApp(data: {
        id: string;
        name: string;
        description?: string | null;
        icon?: string | null;
        promptTemplate: string;
        placeholders?: PlaceholderConfig[];
        model?: string | null;
        sortOrder?: number;
        reasoningEffort?: ReasoningEffort | null;
        shortcut?: string | null;
        createdAt?: string;
        updatedAt?: string;
    }): PromptApp {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newPromptApp: NewPromptApp = {
            id: data.id,
            name: data.name,
            description: data.description || null,
            icon: data.icon || null,
            promptTemplate: data.promptTemplate,
            placeholders: data.placeholders || [],
            model: data.model || null,
            sortOrder: data.sortOrder ?? 0,
            reasoningEffort: data.reasoningEffort || null,
            shortcut: data.shortcut || null,
            createdAt: data.createdAt || now,
            updatedAt: data.updatedAt || now,
        };

        return this.db.insert(promptApps).values(newPromptApp).returning().get();
    }

    importPrompt(data: { id: string; name: string; content: string; sortOrder?: number; createdAt?: string; updatedAt?: string }): Prompt {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newPrompt: NewPrompt = {
            id: data.id,
            name: data.name,
            content: data.content,
            sortOrder: data.sortOrder ?? 0,
            createdAt: data.createdAt || now,
            updatedAt: data.updatedAt || now,
        };

        const created = this.db.insert(prompts).values(newPrompt).returning().get();
        this.indexBodyReferences(formatReferenceUri('prompt', created.id), created.content);
        return created;
    }

    importWorkspace(data: { id: string; name: string; path: string; isHiddenTemporary?: boolean; createdAt?: string; updatedAt?: string }): Workspace {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newWorkspace: NewWorkspace = {
            id: data.id,
            name: data.name,
            path: data.path,
            showInList: !data.isHiddenTemporary,
            isTemporary: data.isHiddenTemporary || false,
            createdAt: data.createdAt || now,
            updatedAt: data.updatedAt || now,
        };

        return this.db.insert(workspaces).values(newWorkspace).returning().get();
    }

    importMCPServer(data: {
        id: string;
        name: string;
        description?: string | null;
        registryId?: string | null;
        config: MCPServerConfigData;
        enabled?: boolean;
        installedAt?: string;
        updatedAt?: string;
    }): MCPServer {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newMCPServer: NewMCPServer = {
            id: data.id,
            name: data.name,
            description: data.description || null,
            registryId: data.registryId || null,
            config: data.config,
            enabled: data.enabled ?? true,
            status: 'disconnected' as MCPServerStatus,
            lastError: null,
            installedAt: data.installedAt || now,
            updatedAt: data.updatedAt || now,
        };

        return this.db.insert(mcpServers).values(newMCPServer).returning().get();
    }

    importCustomTheme(data: {
        id: string;
        name: string;
        displayName?: string;
        type?: 'dark' | 'light';
        base30: CustomThemeBase30;
        base16: CustomThemeBase16;
        basedOn?: string | null;
        createdAt?: string;
        updatedAt?: string;
    }): CustomTheme {
        if (!this.db) {
            throw new Error('Database not initialized');
        }

        const now = new Date().toISOString();
        const newCustomTheme: NewCustomTheme = {
            id: data.id,
            name: data.name,
            displayName: data.displayName || data.name,
            type: data.type || 'dark',
            base30: data.base30,
            base16: data.base16,
            basedOn: data.basedOn || null,
            createdAt: data.createdAt || now,
            updatedAt: data.updatedAt || now,
        };

        return this.db.insert(customThemes).values(newCustomTheme).returning().get();
    }

    // Usage statistics aggregation using raw SQL for performance
    getUsageStatsAggregated(options?: { fromDate?: string | null; toDate?: string | null; providerId?: string | null; modelId?: string | null }): {
        byModelAndDate: Array<{
            model: string;
            date: string;
            inputTokens: number;
            outputTokens: number;
            cachedTokens: number;
            cacheWriteTokens: number;
            reasoningTokens: number;
            totalTokens: number;
            messageCount: number;
        }>;
        activityByDate: Array<{
            date: string;
            totalTokens: number;
        }>;
    } {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }

        // Build WHERE clause for filters
        const conditions: string[] = ["json_extract(m.metadata, '$.usage') IS NOT NULL"];
        const params: (string | null)[] = [];

        if (options?.fromDate) {
            conditions.push('m.timestamp >= ?');
            params.push(options.fromDate);
        }
        if (options?.toDate) {
            conditions.push('m.timestamp <= ?');
            params.push(options.toDate);
        }

        // Provider/model filter applied in JavaScript since model is stored as "providerId:modelId"
        const whereClause = conditions.length > 0 ? `WHERE ${conditions.join(' AND ')}` : '';

        // Main aggregation query: group by model and date
        const aggregationQuery = `
            SELECT
                t.model as model,
                date(m.timestamp, 'localtime') as date,
                SUM(COALESCE(CAST(json_extract(m.metadata, '$.usage.inputTokens') AS INTEGER), 0)) as inputTokens,
                SUM(COALESCE(CAST(json_extract(m.metadata, '$.usage.outputTokens') AS INTEGER), 0)) as outputTokens,
                SUM(COALESCE(CAST(json_extract(m.metadata, '$.usage.cachedInputTokens') AS INTEGER), 0)) as cachedTokens,
                SUM(COALESCE(CAST(json_extract(m.metadata, '$.usage.cacheWriteInputTokens') AS INTEGER), 0)) as cacheWriteTokens,
                SUM(COALESCE(CAST(json_extract(m.metadata, '$.usage.reasoningTokens') AS INTEGER), 0)) as reasoningTokens,
                SUM(
                    COALESCE(CAST(json_extract(m.metadata, '$.usage.totalTokens') AS INTEGER), 0) +
                    CASE WHEN json_extract(m.metadata, '$.usage.totalTokens') IS NULL THEN
                        COALESCE(CAST(json_extract(m.metadata, '$.usage.inputTokens') AS INTEGER), 0) +
                        COALESCE(CAST(json_extract(m.metadata, '$.usage.outputTokens') AS INTEGER), 0)
                    ELSE 0 END
                ) as totalTokens,
                COUNT(*) as messageCount
            FROM chat_messages m
            JOIN chat_threads t ON m.thread_id = t.id
            ${whereClause}
            GROUP BY t.model, date(m.timestamp, 'localtime')
            ORDER BY date ASC, t.model ASC
        `;

        const byModelAndDate = this.sqlite.prepare(aggregationQuery).all(...params) as Array<{
            model: string | null;
            date: string;
            inputTokens: number;
            outputTokens: number;
            cachedTokens: number;
            cacheWriteTokens: number;
            reasoningTokens: number;
            totalTokens: number;
            messageCount: number;
        }>;

        // Activity data query for heatmap (no filters, past year of all token usage)
        const oneYearAgo = new Date();
        oneYearAgo.setFullYear(oneYearAgo.getFullYear() - 1);
        const oneYearAgoStr = `${oneYearAgo.getFullYear()}-${String(oneYearAgo.getMonth() + 1).padStart(2, '0')}-${String(oneYearAgo.getDate()).padStart(2, '0')}`;

        const activityQuery = `
            SELECT
                date(m.timestamp, 'localtime') as date,
                SUM(
                    COALESCE(CAST(json_extract(m.metadata, '$.usage.inputTokens') AS INTEGER), 0) +
                    COALESCE(CAST(json_extract(m.metadata, '$.usage.outputTokens') AS INTEGER), 0)
                ) as totalTokens
            FROM chat_messages m
            WHERE json_extract(m.metadata, '$.usage') IS NOT NULL
              AND date(m.timestamp, 'localtime') >= ?
            GROUP BY date(m.timestamp, 'localtime')
            ORDER BY date ASC
        `;

        const activityByDate = this.sqlite.prepare(activityQuery).all(oneYearAgoStr) as Array<{
            date: string;
            totalTokens: number;
        }>;

        // Filter by provider/model in JavaScript if specified
        let filteredByModelAndDate = byModelAndDate.map(row => ({
            ...row,
            model: row.model || 'unknown',
        }));

        if (options?.providerId || options?.modelId) {
            filteredByModelAndDate = filteredByModelAndDate.filter(row => {
                const [pId, mId] = row.model.includes(':') ? [row.model.split(':')[0], row.model.split(':').slice(1).join(':')] : ['', row.model];
                if (options?.providerId && pId !== options.providerId) return false;
                if (options?.modelId && mId !== options.modelId) return false;
                return true;
            });
        }

        return this.mergeAuxUsageStats(
            {
                byModelAndDate: filteredByModelAndDate,
                activityByDate,
            },
            options
        );
    }

    // ============================================================================
    // Usage Records Methods
    // ============================================================================

    /**
     * Save a usage record for a message
     */
    saveUsageRecord(params: {
        messageId: string;
        threadId: string;
        model: string | null;
        usage: {
            inputTokens?: number;
            outputTokens?: number;
            cachedInputTokens?: number;
            cacheWriteInputTokens?: number;
            reasoningTokens?: number;
            totalTokens?: number;
        };
        timestamp: string;
    }): UsageRecord | null {
        if (!this.db || !this.sqlite) return null;

        const { messageId, threadId, model, usage, timestamp } = params;

        // Extract provider ID from model (format: providerId:modelId)
        const providerId = model?.includes(':') ? model.split(':')[0] : null;

        // Extract date from timestamp (format: YYYY-MM-DD)
        const date = timestamp.split('T')[0];

        // Calculate total tokens if not provided
        const totalTokens = usage.totalTokens ?? (usage.inputTokens ?? 0) + (usage.outputTokens ?? 0);

        const now = new Date().toISOString();
        const id = `usage_${messageId}`;

        const newRecord: NewUsageRecord = {
            id,
            messageId,
            threadId,
            model,
            providerId,
            date,
            inputTokens: usage.inputTokens ?? 0,
            outputTokens: usage.outputTokens ?? 0,
            cachedInputTokens: usage.cachedInputTokens ?? 0,
            cacheWriteInputTokens: usage.cacheWriteInputTokens ?? 0,
            reasoningTokens: usage.reasoningTokens ?? 0,
            totalTokens,
            timestamp,
            createdAt: now,
        };

        try {
            // Use INSERT OR REPLACE to handle re-saves
            return this.db
                .insert(usageRecords)
                .values(newRecord)
                .onConflictDoUpdate({
                    target: usageRecords.id,
                    set: {
                        inputTokens: newRecord.inputTokens,
                        outputTokens: newRecord.outputTokens,
                        cachedInputTokens: newRecord.cachedInputTokens,
                        cacheWriteInputTokens: newRecord.cacheWriteInputTokens,
                        reasoningTokens: newRecord.reasoningTokens,
                        totalTokens: newRecord.totalTokens,
                    },
                })
                .returning()
                .get();
        } catch (err) {
            console.error('Error saving usage record:', err);
            return null;
        }
    }

    /**
     * Record token usage that belongs to no chat message: tool-model calls,
     * subagent runs, vision. Shows up in the usage page next to main-model spend.
     */
    saveAuxUsageRecord(params: {
        purpose: string;
        model: string | null;
        threadId?: string | null;
        usage: {
            inputTokens?: number;
            outputTokens?: number;
            cachedInputTokens?: number;
            cacheWriteInputTokens?: number;
            reasoningTokens?: number;
            totalTokens?: number;
        };
        timestamp: string;
    }): AuxUsageRecord | null {
        if (!this.db || !this.sqlite) return null;

        const { purpose, model, threadId, usage, timestamp } = params;
        const providerId = model?.includes(':') ? model.split(':')[0] : null;
        const date = timestamp.split('T')[0];
        const totalTokens = usage.totalTokens ?? (usage.inputTokens ?? 0) + (usage.outputTokens ?? 0);
        if (totalTokens <= 0 && !(usage.inputTokens || usage.outputTokens)) return null;

        const record: NewAuxUsageRecord = {
            id: `aux_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`,
            purpose,
            model,
            providerId,
            threadId: threadId ?? null,
            date,
            inputTokens: usage.inputTokens ?? 0,
            outputTokens: usage.outputTokens ?? 0,
            cachedInputTokens: usage.cachedInputTokens ?? 0,
            cacheWriteInputTokens: usage.cacheWriteInputTokens ?? 0,
            reasoningTokens: usage.reasoningTokens ?? 0,
            totalTokens,
            timestamp,
            createdAt: new Date().toISOString(),
        };

        try {
            return this.db.insert(auxUsageRecords).values(record).returning().get();
        } catch (err) {
            console.error('Error saving aux usage record:', err);
            return null;
        }
    }

    /**
     * Aux usage rows aggregated with the same filters as the main stats, so
     * both stats paths can fold them in. Rows carry `messageCount` = calls.
     */
    /**
     * Loose-index-scan (recursive CTE) over `idx_*_model_date` to find all stored
     * `model` values matching `modelId` (exact or `provider:modelId`). Replaces
     * unindexable `model LIKE '%:' || ?` full-table scans (~100x-500x faster).
     */
    private resolveMatchingUsageModels(table: 'usage_records' | 'aux_usage_records', modelId: string): string[] {
        if (!this.sqlite) return [];
        const rows = this.sqlite
            .prepare(
                `WITH RECURSIVE dm(m) AS (
                    SELECT MIN(model) FROM ${table} WHERE model IS NOT NULL
                    UNION ALL
                    SELECT (SELECT MIN(model) FROM ${table} WHERE model > dm.m) FROM dm WHERE dm.m IS NOT NULL
                ) SELECT m FROM dm WHERE m IS NOT NULL`
            )
            .all() as Array<{ m: string }>;
        const suffix = `:${modelId}`;
        const out: string[] = [];
        for (const r of rows) {
            if (r.m === modelId || r.m.endsWith(suffix)) out.push(r.m);
        }
        return out;
    }

    private getAuxUsageStats(options?: { fromDate?: string | null; toDate?: string | null; providerId?: string | null; modelId?: string | null }): {
        byModelAndDate: Array<{
            model: string;
            date: string;
            inputTokens: number;
            outputTokens: number;
            cachedTokens: number;
            cacheWriteTokens: number;
            reasoningTokens: number;
            totalTokens: number;
            messageCount: number;
        }>;
        activityByDate: Array<{ date: string; totalTokens: number }>;
    } {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }

        const conditions: string[] = [];
        const params: (string | null)[] = [];
        if (options?.fromDate) {
            conditions.push('timestamp >= ?');
            params.push(options.fromDate);
        }
        if (options?.toDate) {
            conditions.push('timestamp <= ?');
            params.push(options.toDate);
        }
        if (options?.providerId) {
            conditions.push('provider_id = ?');
            params.push(options.providerId);
        }
        if (options?.modelId) {
            const matched = this.resolveMatchingUsageModels('aux_usage_records', options.modelId);
            if (matched.length === 0) {
                const oneYearAgo = new Date();
                oneYearAgo.setFullYear(oneYearAgo.getFullYear() - 1);
                oneYearAgo.setHours(0, 0, 0, 0);
                const activityByDate = this.sqlite
                    .prepare(
                        `SELECT COALESCE(date(timestamp, 'localtime'), date) as date, SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)) as totalTokens
                         FROM aux_usage_records WHERE timestamp >= ? GROUP BY COALESCE(date(timestamp, 'localtime'), date)`
                    )
                    .all(oneYearAgo.toISOString()) as Array<{ date: string; totalTokens: number }>;
                return { byModelAndDate: [], activityByDate };
            }
            conditions.push(`model IN (${matched.map(() => '?').join(', ')})`);
            params.push(...matched);
        }
        const whereClause = conditions.length > 0 ? `WHERE ${conditions.join(' AND ')}` : '';

        const oneYearAgo = new Date();
        oneYearAgo.setFullYear(oneYearAgo.getFullYear() - 1);
        oneYearAgo.setHours(0, 0, 0, 0);
        const oneYearAgoStr = oneYearAgo.toISOString(); // local midnight; rows are bucketed by local day

        const singlePass = !options?.toDate && !options?.providerId && !options?.modelId && (!options?.fromDate || options.fromDate <= oneYearAgoStr);
        if (singlePass) {
            const combined = this.sqlite
                .prepare(
                    `
            SELECT
                COALESCE(model, 'unknown') as model,
                COALESCE(date(timestamp, 'localtime'), date) as date,
                SUM(COALESCE(input_tokens, 0)) as inputTokens,
                SUM(COALESCE(output_tokens, 0)) as outputTokens,
                SUM(COALESCE(cached_input_tokens, 0)) as cachedTokens,
                SUM(COALESCE(cache_write_input_tokens, 0)) as cacheWriteTokens,
                SUM(COALESCE(reasoning_tokens, 0)) as reasoningTokens,
                SUM(COALESCE(total_tokens, 0)) as totalTokens,
                COUNT(*) as messageCount,
                SUM(CASE WHEN timestamp >= ? THEN COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) ELSE 0 END) as actTokens,
                SUM(CASE WHEN timestamp >= ? THEN 1 ELSE 0 END) as actCount
            FROM aux_usage_records
            ${whereClause}
            GROUP BY model, COALESCE(date(timestamp, 'localtime'), date)
        `
                )
                .all(oneYearAgoStr, oneYearAgoStr, ...params) as Array<{
                model: string;
                date: string;
                inputTokens: number;
                outputTokens: number;
                cachedTokens: number;
                cacheWriteTokens: number;
                reasoningTokens: number;
                totalTokens: number;
                messageCount: number;
                actTokens: number;
                actCount: number;
            }>;
            const actMap = new Map<string, number>();
            const byModelAndDate = combined.map(r => {
                if (r.actCount > 0) {
                    actMap.set(r.date, (actMap.get(r.date) ?? 0) + r.actTokens);
                }
                return {
                    model: r.model,
                    date: r.date,
                    inputTokens: r.inputTokens,
                    outputTokens: r.outputTokens,
                    cachedTokens: r.cachedTokens,
                    cacheWriteTokens: r.cacheWriteTokens,
                    reasoningTokens: r.reasoningTokens,
                    totalTokens: r.totalTokens,
                    messageCount: r.messageCount,
                };
            });
            const activityByDate = Array.from(actMap.entries())
                .sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))
                .map(([date, totalTokens]) => ({ date, totalTokens }));
            return { byModelAndDate, activityByDate };
        }

        const byModelAndDate = this.sqlite
            .prepare(
                `
            SELECT
                COALESCE(model, 'unknown') as model,
                COALESCE(date(timestamp, 'localtime'), date) as date,
                SUM(COALESCE(input_tokens, 0)) as inputTokens,
                SUM(COALESCE(output_tokens, 0)) as outputTokens,
                SUM(COALESCE(cached_input_tokens, 0)) as cachedTokens,
                SUM(COALESCE(cache_write_input_tokens, 0)) as cacheWriteTokens,
                SUM(COALESCE(reasoning_tokens, 0)) as reasoningTokens,
                SUM(COALESCE(total_tokens, 0)) as totalTokens,
                COUNT(*) as messageCount
            FROM aux_usage_records
            ${whereClause}
            GROUP BY model, COALESCE(date(timestamp, 'localtime'), date)
        `
            )
            .all(...params) as Array<{
            model: string;
            date: string;
            inputTokens: number;
            outputTokens: number;
            cachedTokens: number;
            cacheWriteTokens: number;
            reasoningTokens: number;
            totalTokens: number;
            messageCount: number;
        }>;

        const activityByDate = this.sqlite
            .prepare(
                `
            SELECT COALESCE(date(timestamp, 'localtime'), date) as date, SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)) as totalTokens
            FROM aux_usage_records
            WHERE timestamp >= ?
            GROUP BY COALESCE(date(timestamp, 'localtime'), date)
        `
            )
            .all(oneYearAgoStr) as Array<{ date: string; totalTokens: number }>;

        return { byModelAndDate, activityByDate };
    }

    /**
     * Merge aux usage into a stats result: same (model, date) rows are summed,
     * new rows appended, and everything re-sorted by date then model.
     */
    private mergeAuxUsageStats<
        T extends {
            byModelAndDate: Array<{
                model: string;
                date: string;
                inputTokens: number;
                outputTokens: number;
                cachedTokens: number;
                cacheWriteTokens: number;
                reasoningTokens: number;
                totalTokens: number;
                messageCount: number;
            }>;
            activityByDate: Array<{ date: string; totalTokens: number }>;
        },
    >(main: T, options?: { fromDate?: string | null; toDate?: string | null; providerId?: string | null; modelId?: string | null }): T {
        let aux: ReturnType<DatabaseService['getAuxUsageStats']>;
        try {
            aux = this.getAuxUsageStats(options);
        } catch (err) {
            console.error('Error reading aux usage stats:', err);
            return main;
        }
        if (aux.byModelAndDate.length === 0 && aux.activityByDate.length === 0) return main;

        const rows = new Map<string, T['byModelAndDate'][number]>();
        for (const row of main.byModelAndDate) rows.set(`${row.model}\u0000${row.date}`, { ...row });
        for (const row of aux.byModelAndDate) {
            const key = `${row.model}\u0000${row.date}`;
            const prev = rows.get(key);
            if (!prev) {
                rows.set(key, { ...row });
                continue;
            }
            prev.inputTokens += row.inputTokens;
            prev.outputTokens += row.outputTokens;
            prev.cachedTokens += row.cachedTokens;
            prev.cacheWriteTokens += row.cacheWriteTokens;
            prev.reasoningTokens += row.reasoningTokens;
            prev.totalTokens += row.totalTokens;
            prev.messageCount += row.messageCount;
        }
        const byModelAndDate = [...rows.values()].sort((a, b) =>
            a.date < b.date ? -1 : a.date > b.date ? 1 : a.model < b.model ? -1 : a.model > b.model ? 1 : 0
        );

        const activity = new Map<string, number>();
        for (const row of main.activityByDate) activity.set(row.date, row.totalTokens);
        for (const row of aux.activityByDate) activity.set(row.date, (activity.get(row.date) ?? 0) + row.totalTokens);
        const activityByDate = [...activity.entries()]
            .map(([date, totalTokens]) => ({ date, totalTokens }))
            .sort((a, b) => (a.date < b.date ? -1 : a.date > b.date ? 1 : 0));

        return { ...main, byModelAndDate, activityByDate };
    }

    // ========================================================================
    // Agent Operation Tracing (first-class, non-droppable execution traces)
    // ========================================================================

    /**
     * Create the op trace row if it does not exist yet. Idempotent: an existing
     * row (possibly already advanced by onStepFinish) is never clobbered. This is
     * called at generation start so a row is guaranteed to exist before any step.
     */
    createAgentOpTrace(record: NewAgentOpTrace): void {
        if (!this.db) return;
        try {
            this.db.insert(agentOpTraces).values(record).onConflictDoNothing({ target: agentOpTraces.id }).run();
        } catch (err) {
            console.error('[Trace] createAgentOpTrace failed:', err);
        }
    }

    /** Patch fields on an existing op trace row (partial update). */
    updateAgentOpTrace(id: string, patch: Partial<NewAgentOpTrace>): void {
        if (!this.db) return;
        try {
            this.db
                .update(agentOpTraces)
                .set({ ...patch, updatedAt: new Date().toISOString() })
                .where(eq(agentOpTraces.id, id))
                .run();
        } catch (err) {
            console.error('[Trace] updateAgentOpTrace failed:', err);
        }
    }

    /** Insert one step row. Idempotent on (op_id, seq) via the deterministic id. */
    insertAgentOpTraceStep(record: NewAgentOpTraceStep): void {
        if (!this.db) return;
        try {
            this.db.insert(agentOpTraceSteps).values(record).onConflictDoNothing({ target: agentOpTraceSteps.id }).run();
        } catch (err) {
            console.error('[Trace] insertAgentOpTraceStep failed:', err);
        }
    }

    /**
     * Startup: op traces a previous process left 'running'. A row is born
     * 'running' and only its turn's hooks stamp it, so a turn the process
     * died in (a crash, a quit mid-reply) stayed 'running' for good (field
     * report: 182 such rows, all over a day old; X: @ajia1206). Rows started
     * before `beforeIso` are stamped as finalize would have: error when an
     * error was recorded, else aborted; ended at their last write; a reason
     * no step recorded becomes unrecorded with the status' source. Same
     * statement as server-go/internal/startup StaleOpTracesSQL.
     */
    finalizeStaleAgentOpTraces(beforeIso: string): number {
        if (!this.sqlite) return 0;
        try {
            const now = new Date().toISOString();
            const r = this.sqlite
                .prepare(
                    `UPDATE agent_op_traces SET
                        status = CASE WHEN error_name IS NOT NULL THEN 'error' ELSE 'aborted' END,
                        ended_at = COALESCE(ended_at, updated_at),
                        duration_ms = MAX(duration_ms, COALESCE(CAST(ROUND((julianday(updated_at) - julianday(started_at)) * 86400000) AS INTEGER), 0)),
                        turn_end_reason = CASE WHEN turn_end_reason_source = 'step' THEN turn_end_reason ELSE 'unrecorded' END,
                        turn_end_reason_source = CASE WHEN turn_end_reason_source = 'step' THEN 'step'
                            WHEN error_name IS NOT NULL THEN 'error' ELSE 'abort' END,
                        error_message = CASE WHEN error_name IS NOT NULL THEN error_message ELSE COALESCE(error_message, 'Interrupted (app restarted)') END,
                        updated_at = ?
                    WHERE status = 'running' AND started_at < ?`
                )
                .run(now, beforeIso);
            return Number(r.changes) || 0;
        } catch (err) {
            console.error('[Trace] finalizeStaleAgentOpTraces failed:', err);
            return 0;
        }
    }

    getAgentOpTrace(id: string): AgentOpTrace | undefined {
        if (!this.db) return undefined;
        try {
            return this.db.select().from(agentOpTraces).where(eq(agentOpTraces.id, id)).get();
        } catch (err) {
            console.error('[Trace] getAgentOpTrace failed:', err);
            return undefined;
        }
    }

    getAgentOpTraceByMessageId(messageId: string): AgentOpTrace | undefined {
        if (!this.db) return undefined;
        try {
            return this.db.select().from(agentOpTraces).where(eq(agentOpTraces.messageId, messageId)).get();
        } catch (err) {
            console.error('[Trace] getAgentOpTraceByMessageId failed:', err);
            return undefined;
        }
    }

    getAgentOpTraceSteps(opId: string): AgentOpTraceStep[] {
        if (!this.db) return [];
        try {
            return this.db.select().from(agentOpTraceSteps).where(eq(agentOpTraceSteps.opId, opId)).orderBy(agentOpTraceSteps.seq).all();
        } catch (err) {
            console.error('[Trace] getAgentOpTraceSteps failed:', err);
            return [];
        }
    }

    getThreadAgentOpTraces(threadId: string, limit = 100): AgentOpTrace[] {
        if (!this.db) return [];
        try {
            return this.db.select().from(agentOpTraces).where(eq(agentOpTraces.threadId, threadId)).orderBy(desc(agentOpTraces.startedAt)).limit(limit).all();
        } catch (err) {
            console.error('[Trace] getThreadAgentOpTraces failed:', err);
            return [];
        }
    }

    /**
     * Get usage statistics from the optimized usage_records table
     */
    /** One thread's tokens per model since a time (ISO), for Legion's spend. */
    getThreadUsageSince(
        threadId: string,
        sinceIso: string
    ): Array<{ model: string; inputTokens: number; outputTokens: number; cachedTokens: number; cacheWriteTokens: number }> {
        if (!this.sqlite) return [];
        try {
            return this.sqlite
                .prepare(
                    `SELECT COALESCE(model, '') AS model, SUM(input_tokens) AS inputTokens, SUM(output_tokens) AS outputTokens,
                            SUM(cached_input_tokens) AS cachedTokens, SUM(cache_write_input_tokens) AS cacheWriteTokens
                     FROM usage_records WHERE thread_id = ? AND timestamp >= ? GROUP BY model`
                )
                .all(threadId, sinceIso) as Array<{ model: string; inputTokens: number; outputTokens: number; cachedTokens: number; cacheWriteTokens: number }>;
        } catch {
            return [];
        }
    }

    getUsageStatsFromTable(options?: { fromDate?: string | null; toDate?: string | null; providerId?: string | null; modelId?: string | null }): {
        byModelAndDate: Array<{
            model: string;
            date: string;
            inputTokens: number;
            outputTokens: number;
            cachedTokens: number;
            cacheWriteTokens: number;
            reasoningTokens: number;
            totalTokens: number;
            messageCount: number;
        }>;
        activityByDate: Array<{
            date: string;
            totalTokens: number;
        }>;
    } {
        if (!this.sqlite) {
            throw new Error('Database not initialized');
        }

        // Build WHERE clause for filters
        const conditions: string[] = [];
        const params: (string | null)[] = [];

        if (options?.fromDate) {
            conditions.push('timestamp >= ?');
            params.push(options.fromDate);
        }
        if (options?.toDate) {
            conditions.push('timestamp <= ?');
            params.push(options.toDate);
        }
        if (options?.providerId) {
            conditions.push('provider_id = ?');
            params.push(options.providerId);
        }
        if (options?.modelId) {
            const matched = this.resolveMatchingUsageModels('usage_records', options.modelId);
            if (matched.length === 0) {
                conditions.push('1 = 0');
            } else {
                conditions.push(`model IN (${matched.map(() => '?').join(', ')})`);
                params.push(...matched);
            }
        }

        const whereClause = conditions.length > 0 ? `WHERE ${conditions.join(' AND ')}` : '';

        // Activity data query for heatmap (no filters, past year of all token usage)
        const oneYearAgo = new Date();
        oneYearAgo.setFullYear(oneYearAgo.getFullYear() - 1);
        oneYearAgo.setHours(0, 0, 0, 0);
        const oneYearAgoStr = oneYearAgo.toISOString(); // local midnight; rows are bucketed by local day

        const singlePass = !options?.toDate && !options?.providerId && !options?.modelId && (!options?.fromDate || options.fromDate <= oneYearAgoStr);
        if (singlePass) {
            const combined = this.sqlite
                .prepare(
                    `
            SELECT
                COALESCE(model, 'unknown') as model,
                COALESCE(date(timestamp, 'localtime'), date) as date,
                SUM(COALESCE(input_tokens, 0)) as inputTokens,
                SUM(COALESCE(output_tokens, 0)) as outputTokens,
                SUM(COALESCE(cached_input_tokens, 0)) as cachedTokens,
                SUM(COALESCE(cache_write_input_tokens, 0)) as cacheWriteTokens,
                SUM(COALESCE(reasoning_tokens, 0)) as reasoningTokens,
                SUM(COALESCE(total_tokens, 0)) as totalTokens,
                COUNT(*) as messageCount,
                SUM(CASE WHEN timestamp >= ? THEN COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) ELSE 0 END) as actTokens,
                SUM(CASE WHEN timestamp >= ? THEN 1 ELSE 0 END) as actCount
            FROM usage_records
            ${whereClause}
            GROUP BY model, COALESCE(date(timestamp, 'localtime'), date)
            ORDER BY date ASC, model ASC
        `
                )
                .all(oneYearAgoStr, oneYearAgoStr, ...params) as Array<{
                model: string;
                date: string;
                inputTokens: number;
                outputTokens: number;
                cachedTokens: number;
                cacheWriteTokens: number;
                reasoningTokens: number;
                totalTokens: number;
                messageCount: number;
                actTokens: number;
                actCount: number;
            }>;
            const actMap = new Map<string, number>();
            const byModelAndDate = combined.map(r => {
                if (r.actCount > 0) {
                    actMap.set(r.date, (actMap.get(r.date) ?? 0) + r.actTokens);
                }
                return {
                    model: r.model,
                    date: r.date,
                    inputTokens: r.inputTokens,
                    outputTokens: r.outputTokens,
                    cachedTokens: r.cachedTokens,
                    cacheWriteTokens: r.cacheWriteTokens,
                    reasoningTokens: r.reasoningTokens,
                    totalTokens: r.totalTokens,
                    messageCount: r.messageCount,
                };
            });
            const activityByDate = Array.from(actMap.entries()).map(([date, totalTokens]) => ({ date, totalTokens }));
            return this.mergeAuxUsageStats(
                {
                    byModelAndDate,
                    activityByDate,
                },
                options
            );
        }

        // Main aggregation query: group by model and date
        const aggregationQuery = `
            SELECT
                COALESCE(model, 'unknown') as model,
                COALESCE(date(timestamp, 'localtime'), date) as date,
                SUM(COALESCE(input_tokens, 0)) as inputTokens,
                SUM(COALESCE(output_tokens, 0)) as outputTokens,
                SUM(COALESCE(cached_input_tokens, 0)) as cachedTokens,
                SUM(COALESCE(cache_write_input_tokens, 0)) as cacheWriteTokens,
                SUM(COALESCE(reasoning_tokens, 0)) as reasoningTokens,
                SUM(COALESCE(total_tokens, 0)) as totalTokens,
                COUNT(*) as messageCount
            FROM usage_records
            ${whereClause}
            GROUP BY model, COALESCE(date(timestamp, 'localtime'), date)
            ORDER BY date ASC, model ASC
        `;

        const byModelAndDate = this.sqlite.prepare(aggregationQuery).all(...params) as Array<{
            model: string;
            date: string;
            inputTokens: number;
            outputTokens: number;
            cachedTokens: number;
            cacheWriteTokens: number;
            reasoningTokens: number;
            totalTokens: number;
            messageCount: number;
        }>;

        const activityQuery = `
            SELECT
                COALESCE(date(timestamp, 'localtime'), date) as date,
                SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)) as totalTokens
            FROM usage_records
            WHERE timestamp >= ?
            GROUP BY COALESCE(date(timestamp, 'localtime'), date)
            ORDER BY date ASC
        `;

        const activityByDate = this.sqlite.prepare(activityQuery).all(oneYearAgoStr) as Array<{
            date: string;
            totalTokens: number;
        }>;

        return this.mergeAuxUsageStats(
            {
                byModelAndDate,
                activityByDate,
            },
            options
        );
    }

    // ============================================================================
    // Usage Migration Methods
    // ============================================================================

    /**
     * Get the current migration status
     */
    getUsageMigrationStatus(): UsageMigrationStatus | null {
        if (!this.db) return null;
        return this.db.select().from(usageMigrationStatus).where(eq(usageMigrationStatus.id, 1)).get() || null;
    }

    /**
     * Check if usage migration is completed
     */
    isUsageMigrationComplete(): boolean {
        const status = this.getUsageMigrationStatus();
        return status?.status === 'completed';
    }

    /**
     * Initialize migration status if not exists
     */
    private initMigrationStatus(): void {
        if (!this.sqlite) return;

        const existing = this.getUsageMigrationStatus();
        if (!existing) {
            this.sqlite.exec(`
                INSERT INTO usage_migration_status (id, status, total_count, migrated_count)
                VALUES (1, 'pending', 0, 0)
            `);
        }
    }

    /**
     * Update migration status
     */
    updateMigrationStatus(
        update: Partial<{
            status: UsageMigrationStatusType;
            totalCount: number;
            migratedCount: number;
            lastMigratedId: string | null;
            startedAt: string | null;
            completedAt: string | null;
            errorMessage: string | null;
        }>
    ): void {
        if (!this.db) return;

        this.initMigrationStatus();

        const updateData: Record<string, unknown> = {};
        if (update.status !== undefined) updateData.status = update.status;
        if (update.totalCount !== undefined) updateData.totalCount = update.totalCount;
        if (update.migratedCount !== undefined) updateData.migratedCount = update.migratedCount;
        if (update.lastMigratedId !== undefined) updateData.lastMigratedId = update.lastMigratedId;
        if (update.startedAt !== undefined) updateData.startedAt = update.startedAt;
        if (update.completedAt !== undefined) updateData.completedAt = update.completedAt;
        if (update.errorMessage !== undefined) updateData.errorMessage = update.errorMessage;

        this.db.update(usageMigrationStatus).set(updateData).where(eq(usageMigrationStatus.id, 1)).run();
    }

    /**
     * Get count of messages with usage metadata that need migration
     */
    getMessagesWithUsageCount(): number {
        if (!this.sqlite) return 0;

        const result = this.sqlite
            .prepare(
                `
            SELECT COUNT(*) as count
            FROM chat_messages
            WHERE json_extract(metadata, '$.usage') IS NOT NULL
        `
            )
            .get() as { count: number };

        return result?.count ?? 0;
    }

    /**
     * Get the next batch of messages to migrate
     */
    getNextBatchToMigrate(
        lastId: string | null,
        batchSize: number
    ): Array<{
        messageId: string;
        threadId: string;
        model: string | null;
        timestamp: string;
        usage: {
            inputTokens?: number;
            outputTokens?: number;
            cachedInputTokens?: number;
            reasoningTokens?: number;
            totalTokens?: number;
        };
    }> {
        if (!this.sqlite) return [];

        const query = lastId
            ? `
                SELECT m.id, m.thread_id as threadId, t.model, m.timestamp, m.metadata
                FROM chat_messages m
                JOIN chat_threads t ON m.thread_id = t.id
                WHERE json_extract(m.metadata, '$.usage') IS NOT NULL
                  AND m.id > ?
                ORDER BY m.id ASC
                LIMIT ?
            `
            : `
                SELECT m.id, m.thread_id as threadId, t.model, m.timestamp, m.metadata
                FROM chat_messages m
                JOIN chat_threads t ON m.thread_id = t.id
                WHERE json_extract(m.metadata, '$.usage') IS NOT NULL
                ORDER BY m.id ASC
                LIMIT ?
            `;

        const params = lastId ? [lastId, batchSize] : [batchSize];
        const rows = this.sqlite.prepare(query).all(...params) as Array<{
            id: string;
            threadId: string;
            model: string | null;
            timestamp: string;
            metadata: string;
        }>;

        return rows.map(row => {
            const metadata = JSON.parse(row.metadata);
            return {
                messageId: row.id,
                threadId: row.threadId,
                model: row.model,
                timestamp: row.timestamp,
                usage: metadata.usage || {},
            };
        });
    }

    /**
     * Check if a usage record already exists for a message
     */
    hasUsageRecord(messageId: string): boolean {
        if (!this.sqlite) return false;

        const result = this.sqlite
            .prepare(
                `
            SELECT 1 FROM usage_records WHERE message_id = ? LIMIT 1
        `
            )
            .get(messageId);

        return !!result;
    }

    /**
     * Insert multiple usage records in a batch (for migration)
     */
    insertUsageRecordsBatch(
        records: Array<{
            messageId: string;
            threadId: string;
            model: string | null;
            timestamp: string;
            usage: {
                inputTokens?: number;
                outputTokens?: number;
                cachedInputTokens?: number;
                cacheWriteInputTokens?: number;
                reasoningTokens?: number;
                totalTokens?: number;
            };
        }>
    ): void {
        if (!this.sqlite || records.length === 0) return;

        const now = new Date().toISOString();

        const insertStmt = this.sqlite.prepare(`
            INSERT OR IGNORE INTO usage_records (
                id, message_id, thread_id, model, provider_id, date,
                input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens,
                reasoning_tokens, total_tokens, timestamp, created_at
            ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        `);

        const insertMany = this.sqlite.transaction((rows: typeof records) => {
            for (const row of rows) {
                const providerId = row.model?.includes(':') ? row.model.split(':')[0] : null;
                const date = row.timestamp.split('T')[0];
                const totalTokens = row.usage.totalTokens ?? (row.usage.inputTokens ?? 0) + (row.usage.outputTokens ?? 0);

                insertStmt.run(
                    `usage_${row.messageId}`,
                    row.messageId,
                    row.threadId,
                    row.model,
                    providerId,
                    date,
                    row.usage.inputTokens ?? 0,
                    row.usage.outputTokens ?? 0,
                    row.usage.cachedInputTokens ?? 0,
                    row.usage.cacheWriteInputTokens ?? 0,
                    row.usage.reasoningTokens ?? 0,
                    totalTokens,
                    row.timestamp,
                    now
                );
            }
        });

        insertMany.immediate(records);
    }

    /**
     * Get migrated record count from usage_records table
     */
    getUsageRecordsCount(): number {
        if (!this.sqlite) return 0;

        const result = this.sqlite
            .prepare(
                `
            SELECT COUNT(*) as count FROM usage_records
        `
            )
            .get() as { count: number };

        return result?.count ?? 0;
    }
}

export const databaseService = new DatabaseService();
