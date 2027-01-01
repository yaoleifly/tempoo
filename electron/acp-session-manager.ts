/**
 * ACP Session Manager
 *
 * Manages per-conversation ACP (Agent Communication Protocol) sessions.
 * Each chat thread gets its own persistent session that is cleaned up when the thread is deleted.
 */

import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import type { createACPProvider } from '@mcpc-tech/acp-ai-provider';
import { loadAcpSdk } from './acp-sdk';
import { type AcpCompactionStatus, acpCompactionStatus, isAcpCompactionStatusOnly } from './acp-compaction-status';
import { acpPermissionToolName } from './acp-permission-tool-name';
import { isAcpProgressTick } from './acp-progress-tick';
import { acpContextWindowKey, claudeCodeSessionMeta, isClaudeCodeAcp, reportedWindowFromSessionUpdate } from './acp-context-window';
import { recordReportedContextWindow } from './contextLimits';
import { acpAgentPid, disposeAcpProvider } from './acp-dispose';
import { acpThreadEnv, acpTurnFilePath, removeAcpTurnFile, turnStateFor, writeAcpTurnState } from './acp-thread-env';
import { withReadableToolError } from './acp-tool-error';
import { agentTree, backgroundProcesses, formatBackgroundProcesses, killTurnCommands, listProcessesDetailed, turnCommands } from './acp-turn-processes';
import { CODEX_EPHEMERAL_META, installAcpSystemPrompt } from './acp-system-prompt';
import { acpCompactCommand, acpCompactDue, acpCompactWindowFor, acpCompactWindowOf, acpUsedOf } from './acp-compact-guard';
import { guardAcpModel, noteAcpSessionUpdate, getAcpTurnContextUsed, softCancelAcpPrompt } from './acp-turn-guard';
import {
    buildElicitationResponseContent,
    buildPermissionOutcomeMeta,
    parseAskUserQuestionElicitation,
    parseAskUserQuestionPermissionMeta,
    type AskUserQuestionParsed,
} from './acp-ask-user-question';
import { AgySubagentFolder } from './acp-agy-subagents';
import { buildAcpEnv, codexKeyLaunch, isAgyCommand } from './acp-launch';
import { pinAgentSpawnCwd, remoteAcpAgentScript, remoteAcpEnvLine, remoteAcpExitHint, remoteAcpSshCommand } from './acp-remote-launch';
import { AcpAgentExitedError, AcpAgentSpawnError, acpStartupFailureText, watchAcpAgentExit } from './acp-startup-error';
import { buildSshArgs, getRemoteHost, resolveHostIdForPath, sshBin } from './remote/remoteHostService';
import { claudeCodeExecutableOverrides } from './acp-claude-executable';
import type { MCPServer } from './database-schema';
import { isMCPStdioConfig } from './database-schema';
import { requestToolApproval } from './tool-approval';
import { toolHooksContext } from './tools/toolHooks';
import { getPersonalAgent } from './personal/personalAgent';
import { cancelPendingQuestionsForThread, requestUserQuestion } from './user-question';

export interface PersistedApprovalDecision {
    action: 'allow_once' | 'allow_always' | 'deny' | 'deny_with_reason';
    reason?: string;
    decidedAt: number;
}

/**
 * Callback data for tool_call_update session updates
 * This is called when ACP reports a tool execution result
 */
export interface ACPToolExecutionResult {
    toolCallId: string;
    toolName: string;
    output: unknown;
    isError: boolean;
    status: string;
    threadId: string;
    providerId: string;
    approvalDecision?: PersistedApprovalDecision;
    // Parent Task tool-call id for a subagent tool call (from acp-extension-claude's
    // forwarded parent_tool_use_id). Lets the update path nest a subagent tool call
    // even when its completion arrives after the stream ended (background/async agents).
    parentToolCallId?: string;
    // True when this Task/Agent tool call launched a background async subagent.
    asyncAgentLaunched?: boolean;
}

export type ACPToolExecutionResultCallback = (result: ACPToolExecutionResult) => void;

/** The agent's own context compaction, reported by the adapter (see acp-compaction-status.ts). */
export type ACPCompactionStatusCallback = (threadId: string, status: AcpCompactionStatus) => void;

// Type for the ACP provider instance returned by createACPProvider
type ACPProviderInstance = ReturnType<typeof createACPProvider>;

/**
 * ACP Available Command structure (from ACP protocol)
 * @see https://agentclientprotocol.com/protocol/slash-commands
 */
export interface ACPAvailableCommand {
    name: string;
    description: string;
    input?: {
        hint: string;
    } | null;
}

/**
 * Type for session update notifications from ACP protocol
 */
interface ACPSessionUpdateNotification {
    sessionId?: string;
    update: {
        sessionUpdate: string;
        availableCommands?: ACPAvailableCommand[];
        [key: string]: unknown;
    };
}

/**
 * ACP Permission Option kind
 * @see https://agentclientprotocol.com/protocol/tool-calls#permission-options
 */
/** The adapters' "allow always" answers that end with the agent's session (codex-acp). */
const SESSION_ALLOW_OPTIONS = new Set(['allow_for_session', 'allow_session', 'allow_permissions_session']);
type ACPPermissionOptionKind = 'allow_once' | 'allow_always' | 'reject_once' | 'reject_always';

/**
 * ACP Permission Option structure
 */
interface ACPPermissionOption {
    optionId: string;
    name: string;
    kind: ACPPermissionOptionKind;
}

/**
 * ACP Tool Call Update (partial, for permission requests)
 * @see https://agentclientprotocol.com/protocol/tool-calls#updating
 */
interface ACPToolCallUpdate {
    toolCallId: string;
    title?: string | null; // Human-readable title
    rawInput?: unknown; // Tool input arguments
    kind?: string | null; // Tool kind (e.g., 'bash', 'file', etc.)
}

/**
 * ACP Request Permission Request
 * @see https://agentclientprotocol.com/protocol/tool-calls#requesting-permission
 */
interface ACPRequestPermissionRequest {
    sessionId: string;
    toolCall: ACPToolCallUpdate;
    options: ACPPermissionOption[];
}

/**
 * ACP Request Permission Response
 */
interface ACPRequestPermissionResponse {
    outcome: {
        outcome: 'selected' | 'cancelled';
        optionId?: string;
    };
}

function formatRawInputForDisplay(rawInput: unknown): string | null {
    if (rawInput === null || rawInput === undefined) {
        return null;
    }
    if (typeof rawInput === 'string') {
        return rawInput;
    }
    try {
        return JSON.stringify(rawInput, null, 2);
    } catch {
        return String(rawInput);
    }
}

function toPersistedApprovalDecision(approval: { action: PersistedApprovalDecision['action']; denyReason?: string }): PersistedApprovalDecision {
    return {
        action: approval.action,
        reason: approval.denyReason,
        decidedAt: Date.now(),
    };
}

/** Whether two additional-folder lists are the same (absent = none). */
function sameDirs(a: string[] | undefined, b: string[] | undefined): boolean {
    return (a ?? []).join('\0') === (b ?? []).join('\0');
}

export interface ACPSessionConfig {
    command: string;
    args: string[];
    cwd: string;
    /** The agent as configured, before it was resolved to a local launch: what
     * runs on the host when cwd is an SSH project's (acp-remote-launch.ts). */
    agent?: { command: string; args: string[] };
    /** cwd is known to be on this computer, even when an SSH project has the
     * same path: its host is this very machine (remoteFolderIsHere). */
    folderHere?: boolean;
    mcpServers: MCPServer[];
    requestThreadId?: string; // Thread that should receive approvals / tool updates
    authMethodId?: string; // Authentication method ID (e.g., 'chatgpt', 'codex-api-key', 'openai-api-key')
    apiProviderEnv?: {
        // Environment variables for external API provider
        // For Claude Code ACP (Anthropic-compatible):
        ANTHROPIC_BASE_URL?: string;
        ANTHROPIC_AUTH_TOKEN?: string;
        // Note: Do NOT set ANTHROPIC_API_KEY when using ANTHROPIC_AUTH_TOKEN - causes auth conflict
        // Model mapping for Claude Code (when using third-party providers like Moonshot)
        ANTHROPIC_MODEL?: string;
        ANTHROPIC_DEFAULT_OPUS_MODEL?: string;
        ANTHROPIC_DEFAULT_SONNET_MODEL?: string;
        ANTHROPIC_DEFAULT_HAIKU_MODEL?: string;
        CLAUDE_CODE_SUBAGENT_MODEL?: string;
        CLAUDE_MODEL_CONFIG?: string; // the adapter's own (claudeCodeSessionMeta)
        // For Codex ACP (OpenAI-compatible):
        OPENAI_BASE_URL?: string;
        OPENAI_API_KEY?: string;
        // Command Code's own key (acpAgentKeyEnv)
        COMMAND_CODE_API_KEY?: string; CURSOR_API_KEY?: string;
    };
    // For Codex ACP: the linked provider ID and target model selected by user
    linkedProviderId?: string;
    targetModelId?: string;
    /** Models the linked provider serves that Claude Code may request by name (the
     * user's model mapping); the Anthropic proxy passes these through instead of
     * forcing targetModelId. See acp-proxy-model.ts. */
    passthroughModelIds?: string[];
    /** The project's additional folders (projectFolders.ts), ACP's session additionalDirectories. */
    additionalDirectories?: string[];
    /** Codex keeps the session in memory only, without a record in
     * ~/.codex/sessions (codex-ephemeral.ts). Part of the agent's
     * identity: switched, the next turn opens a new session with the history. */
    ephemeral?: boolean;
    /** The Context Window set on the model, for any agent: past it Alma compacts
     * the agent's session (acp-compact-guard.ts). Not part of the agent's
     * identity: changing it never restarts the agent by itself. */
    compactWindow?: number;
}

interface ACPSession {
    provider: ACPProviderInstance;
    threadId: string;
    providerId: string;
    createdAt: Date;
    config: ACPSessionConfig;
    availableCommands: ACPAvailableCommand[];
    handlerSetUp: boolean;
    /** agy only: folds its subagents' calls under Tasks (acp-agy-subagents.ts). */
    agyFolder?: AgySubagentFolder;
    /** Alma's id of the model this session is running, for keying what the agent reports about it. */
    currentModelId?: string;
    /** Prompt turns the agent has not ended yet (acp-turn-guard). An agent with one is never reaped. */
    activePrompts: number;
    /** Last time a prompt started or ended (or the session was created) — the idle clock. */
    lastActiveAt: number;
    /** The conversation the agent's commands belong to (ALMA_THREAD_ID; acp-thread-env.ts). */
    almaThreadId: string;
    /** Where the in-flight turn's message id is kept for the agent's commands (ALMA_TURN_FILE). */
    turnFile: string;
    /** The agent's process tree when the current prompt started — what Stop leaves running (acp-turn-processes.ts). */
    procBaseline?: Promise<Set<number> | null>;
    /** The agent's initial process tree when its first prompt started — preserved across turns so idle reaping detects surviving background jobs. */
    sessionBaseline?: Promise<Set<number> | null>;
    /** Which of the user's injected secrets (Settings → Secrets) the agent was started with. */
    secretsStamp?: string;
    /** The agent's last `usage_update.used`: the context it holds (acp-compact-guard.ts). */
    contextUsed?: number;
    /** Latest matching `usage_update.used` from this session's own prompt (never a child's). */
    liveContextUsed?: number;
    /** The thread's latest compaction by Alma when the agent started (useCompactionMark). */
    compactionMark?: string;
}

/**
 * Settings → Secrets marked "Inject into agent shells" reach Alma's own shells
 * (shellManager), and an ACP agent runs its commands in shells of its own, which
 * inherit the agent's environment: so they go into the agent's launch env too
 * (Discord: tangcuyu — a secret set for the agent was missing in ACP mode).
 * The stamp is what changes when a secret is added, removed or given a new value;
 * a running agent started without it is replaced at its next turn.
 */
export interface AcpSecretsSource {
    env(): Record<string, string>;
    redact(text: string): string;
}

/** Which variables differ, for the log. Names only: the values hold the provider's key. */
export function changedEnvNames(before: object | undefined, after: object | undefined): string {
    const a = new Map(Object.entries(before ?? {}));
    const b = new Map(Object.entries(after ?? {}));
    const names = [...new Set([...a.keys(), ...b.keys()])].filter(k => a.get(k) !== b.get(k));
    return names.join(', ') || 'order';
}

export function acpSecretsStamp(env: Record<string, string>): string {
    const entries = Object.keys(env)
        .sort()
        .map(k => [k, env[k]]);
    return entries.length ? createHash('sha256').update(JSON.stringify(entries)).digest('hex') : '';
}

/** A tool result with every secret value replaced, as Alma's own shells do. */
export function redactAcpToolOutput(output: unknown, redact: (text: string) => string): unknown {
    if (output === null || output === undefined) return output;
    if (typeof output === 'string') return redact(output);
    try {
        const json = JSON.stringify(output);
        const out = redact(json);
        return out === json ? output : JSON.parse(out);
    } catch {
        return output;
    }
}

/**
 * An ACP agent with no prompt in flight for this long is killed; the next turn
 * in its thread starts a fresh agent and replays the (bounded) history.
 *
 * Sessions are per thread, and threads are rarely deleted: every personal
 * dispatch run and every herdr follow wake-up is its own thread, so without
 * this each one left a codex-acp tree (~215 MB, 6 processes) running until
 * Alma quit (Discord: jplay0647 — 33 sets, 6.8 GB overnight).
 */
export const ACP_IDLE_TTL_MS = 10 * 60_000;
/** At most this many idle agents are kept warm; older idle ones go first. */
export const ACP_MAX_IDLE_SESSIONS = 4;
/**
 * The cap never takes an agent that went idle this recently: a session that was
 * just created or reused is idle too while its first prompt is being set up
 * (an npx cold start alone can take 90 s).
 */
export const ACP_MIN_IDLE_FOR_CAP_MS = 2 * 60_000;
const ACP_REAP_INTERVAL_MS = 60_000;

/**
 * Settings chat.acpIdleTimeoutMinutes / chat.acpMaxIdleSessions (Discord:
 * zkliang): how long an idle agent lives and how many idle agents are kept.
 * A missing or junk value is the default. Mirrors server-go
 * acpsession.IdleLimitsFromSettings.
 */
export function acpIdleLimitsFromSettings(settings: unknown): { ttlMs: number; maxIdle: number } {
    const chat = (settings as { chat?: Record<string, unknown> } | null | undefined)?.chat;
    const num = (v: unknown, lo: number, hi: number): number | null =>
        typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.min(Math.max(Math.round(v), lo), hi) : null;
    const minutes = num(chat?.acpIdleTimeoutMinutes, 1, 24 * 60);
    return {
        ttlMs: minutes === null ? ACP_IDLE_TTL_MS : minutes * 60_000,
        maxIdle: num(chat?.acpMaxIdleSessions, 1, 32) ?? ACP_MAX_IDLE_SESSIONS,
    };
}

/**
 * MCP server configuration in ACP's session/new shape (McpServerStdio has no
 * `type`, and its env is a list of { name, value }).
 */
type ACPMcpStdioServer = {
    name: string;
    command: string;
    args: string[];
    env: Array<{ name: string; value: string }>;
};

type ACPMcpSseServer = {
    type: 'sse';
    name: string;
    url: string;
    headers: Array<{ name: string; value: string }>;
};

export type ACPMcpServer = ACPMcpStdioServer | ACPMcpSseServer;

/**
 * A bare command name as this server's PATH finds it, the way Alma's own MCP
 * client spawns it; a path, or a name not found, stays as it is.
 */
export function resolveMcpCommand(command: string, env: NodeJS.ProcessEnv = process.env, platform: NodeJS.Platform = process.platform): string {
    if (!command || /[\\/]/.test(command)) return command;
    const exts = platform === 'win32' && !path.extname(command)
        ? (env.PATHEXT || '.COM;.EXE;.BAT;.CMD').split(';').filter(Boolean)
        : [''];
    const pathKey = platform === 'win32' ? Object.keys(env).find(k => k.toUpperCase() === 'PATH') ?? 'PATH' : 'PATH';
    for (const dir of (env[pathKey] || '').split(platform === 'win32' ? ';' : ':')) {
        if (!dir) continue;
        for (const ext of exts) {
            const candidate = path.join(dir, command + ext);
            try {
                const st = fs.statSync(candidate);
                if (!st.isFile()) continue;
                if (platform !== 'win32') fs.accessSync(candidate, fs.constants.X_OK);
                return candidate;
            } catch {
                // not here
            }
        }
    }
    return command;
}

/**
 * Convert MCP server database records to ACP's session/new mcpServers.
 * For an agent on this computer a stdio server's command is resolved to an
 * absolute path and it gets this server's PATH (unless its own env sets one),
 * so an agent that starts MCP servers with a narrower environment (a Finder
 * launch, a node only under nvm) still finds them (GitHub #308). An agent on
 * an SSH host gets the records as they are.
 */
export function convertMcpServersToACPFormat(mcpServers: MCPServer[], opts: { local?: boolean } = {}): ACPMcpServer[] {
    const local = opts.local ?? true;
    return mcpServers
        .filter(server => server.enabled)
        .map((server): ACPMcpServer => {
            if (isMCPStdioConfig(server.config)) {
                const stdioConfig = server.config as { command: string; args?: string[]; env?: Record<string, string> };
                const env: Record<string, string> = { ...(stdioConfig.env || {}) };
                if (local && process.env.PATH && !Object.keys(env).some(k => k.toUpperCase() === 'PATH')) {
                    env.PATH = process.env.PATH;
                }
                return {
                    name: server.name,
                    command: local ? resolveMcpCommand(stdioConfig.command) : stdioConfig.command,
                    args: stdioConfig.args || [],
                    env: Object.entries(env).map(([name, value]) => ({ name, value: String(value) })),
                };
            }
            const remoteConfig = server.config as { url: string };
            return {
                type: 'sse' as const,
                name: server.name,
                url: remoteConfig.url,
                headers: [],
            };
        });
}

export interface AgentLaunch {
    command: string;
    args: string[];
    /** Where the process starts, when that is not the session's cwd. */
    spawnCwd?: string;
    /** What the process reads before the protocol: an SSH project's agent's environment. */
    stdinFirst?: string;
    /** The agent and host, when it runs on an SSH project's host. */
    remote?: { command: string; target: string };
}

/**
 * How the agent starts for this session. An SSH project's agent runs on its
 * host, over ssh; a local project's folder must be here — a missing one made
 * the spawn fail and the chat wait on an agent that never started (Discord:
 * tovelo).
 */
export function agentLaunch(config: ACPSessionConfig): AgentLaunch {
    const hostId = config.folderHere ? null : resolveHostIdForPath(config.cwd);
    if (!hostId) {
        if (config.cwd && !fs.existsSync(config.cwd)) {
            throw new AcpAgentStartError(`The project folder ${config.cwd} is not on this computer, so the agent can't start in it.`);
        }
        return { command: config.command, args: config.args };
    }
    const host = getRemoteHost(hostId);
    const agent = config.agent ?? { command: config.command, args: config.args };
    const script = remoteAcpAgentScript(config.cwd, agent.command, agent.args, config.apiProviderEnv);
    return {
        command: sshBin(),
        args: [...buildSshArgs(host), '-T', host.sshTarget, remoteAcpSshCommand(script)],
        spawnCwd: os.homedir(),
        stdinFirst: remoteAcpEnvLine(config.apiProviderEnv) || undefined,
        remote: { command: agent.command, target: host.name },
    };
}

/** The agent could not start: the turn shows this, it does not wait. */
export class AcpAgentStartError extends Error {
    readonly acpAgentSaid = true;
    constructor(message: string) {
        super(message);
        this.name = 'AcpAgentStartError';
    }
}

class ACPSessionManager {
    private sessions: Map<string, ACPSession> = new Map();
    private commandUpdateListeners: Map<string, Set<(commands: ACPAvailableCommand[]) => void>> = new Map();
    // Maps an ACP tool call id → its parent Task's tool call id, captured from
    // `_meta.claudeCode.parentToolUseId` on subagent tool_call / tool_call_update
    // notifications (forwarded by acp-extension-claude; Zed's claude-code-acp drops it).
    // The stream layer reads this to nest subagent tool calls under their Task.
    private acpToolParents: Map<string, string> = new Map();
    // Parent Task tool call id → the ACP session it ran in (= the Claude session id),
    // so the stream layer can read that subagent's transcript for its text and
    // thinking, which acp-extension-claude does not forward (Discord: ferock).
    private acpTaskSessions: Map<string, string> = new Map();
    // Task tool call ids whose result was an ASYNC agent launch
    // (`_meta.claudeCode.toolResponse.isAsync === true`). The Task tool completes
    // immediately ("Async agent launched"), but the agent keeps working in the
    // background — the UI must not show the Task as finished while the turn streams.
    private acpAsyncLaunches: Set<string> = new Set();
    // Map from linkedProviderId to targetModelId (for Codex ACP Responses API proxy)
    private linkedProviderModelMap: Map<string, string> = new Map();
    // Map from linkedProviderId to the models requests may name directly (Anthropic proxy)
    private linkedProviderPassthroughModels: Map<string, string[]> = new Map();
    // Callback for tool_call_update session updates
    private toolExecutionResultCallback: ACPToolExecutionResultCallback | null = null;
    // Callback for the agent's own compaction status (shown with Alma's indicator)
    onContextUsage?: (threadId: string, totalTokens: number, contextWindow: number) => void;
    private compactionStatusCallback: ACPCompactionStatusCallback | null = null;
    private reapTimer: ReturnType<typeof setInterval> | null = null;
    private settingsSource: (() => unknown) | null = null;
    private secretsSource: AcpSecretsSource | null = null;

    /** Where the idle limits' settings come from (the app settings row). */
    useSettings(read: () => unknown): void {
        this.settingsSource = read;
    }

    /** Where the injected secrets come from (secretsService). */
    useSecrets(source: AcpSecretsSource): void {
        this.secretsSource = source;
    }

    private secretEnv(): Record<string, string> {
        try {
            return this.secretsSource?.env() ?? {};
        } catch {
            return {};
        }
    }

    private redactOutput(output: unknown): unknown {
        const source = this.secretsSource;
        if (!source) return output;
        try {
            return redactAcpToolOutput(output, text => source.redact(text));
        } catch {
            return output;
        }
    }

    private idleLimits(): { ttlMs: number; maxIdle: number } {
        let settings: unknown = null;
        try {
            settings = this.settingsSource?.() ?? null;
        } catch {}
        return acpIdleLimitsFromSettings(settings);
    }

    setCompactionStatusCallback(callback: ACPCompactionStatusCallback | null): void {
        this.compactionStatusCallback = callback;
    }

    /**
     * Set callback for tool_call_update session updates.
     * This is called when ACP reports a tool execution result.
     */
    setToolExecutionResultCallback(callback: ACPToolExecutionResultCallback | null): void {
        this.toolExecutionResultCallback = callback;
    }

    /**
     * Generate a unique session key from threadId and providerId
     */
    private getSessionKey(threadId: string, providerId: string): string {
        return `${threadId}:${providerId}`;
    }

    /**
     * Set up session update handler to capture available commands
     * Must be called AFTER initSession() has been called on the provider
     * Uses internal ACP provider client API
     *
     * Note: The ACP provider's doStream() sets a new handler on every message,
     * so we wrap the setSessionUpdateHandler method to intercept all notifications.
     */
    setupSessionUpdateHandler(threadId: string, providerId: string): boolean {
        const sessionKey = this.getSessionKey(threadId, providerId);
        const session = this.sessions.get(sessionKey);

        if (!session) {
            console.log(`[ACP] Cannot set up handler - session not found for ${sessionKey}`);
            return false;
        }

        // Check if handler is already set up
        if (session.handlerSetUp) {
            return true;
        }

        // Access internal client through the language model instance
        // The ACP provider stores the client internally but doesn't expose it publicly
        try {
            // Get the language model (should already be created after initSession)
            const languageModel = session.provider.languageModel();

            // Access the internal client (this is accessing internal implementation)
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const internalModel = languageModel as any;
            const client = internalModel.client;

            // Robust capture point for subagent parentage: patch `client.sessionUpdate`
            // — the ACP SDK's ClientSideConnection invokes this method for EVERY
            // session/update notification, regardless of whether/when the provider swaps
            // its own handler via setSessionUpdateHandler. acp-extension-claude forwards
            // the SDK's parent_tool_use_id as `_meta.claudeCode.parentToolUseId` on every
            // subagent tool_call / tool_call_update; we record it so the stream layer can
            // nest the child tool call under its Task.
            if (client && typeof client.sessionUpdate === 'function' && !client.__almaSessionUpdatePatched) {
                const originalSessionUpdate = client.sessionUpdate.bind(client);
                client.__almaSessionUpdatePatched = true;
                // agy's subagent calls fold under a Task of their own (acp-agy-subagents.ts).
                const agyFolder = isAgyCommand(session.config.agent?.command ?? session.config.command) ? new AgySubagentFolder() : null;
                session.agyFolder = agyFolder ?? undefined;
                client.sessionUpdate = (params: ACPSessionUpdateNotification) => {
                    // The agent's own compaction arrives as assistant text ("Compacting...",
                    // "Compacting completed."). Show it with Alma's compacting indicator and
                    // keep it out of the reply, which already sits under a compaction card;
                    // a failure line still goes through so the reason stays visible.
                    let compaction: AcpCompactionStatus | null = null;
                    try {
                        compaction = acpCompactionStatus(params?.update);
                        if (compaction) this.compactionStatusCallback?.(session.config.requestThreadId || session.threadId, compaction);
                    } catch {
                        /* status reporting must never break the notification flow */
                    }
                    if (isAcpCompactionStatusOnly(compaction)) return Promise.resolve();
                    // The failure line stays in the reply, with its reason code split
                    // from the message ("too_few_groupsPrompt is too long").
                    if (compaction?.kind === 'failed') {
                        const update = params.update as unknown as { content: { text: string } };
                        params = { ...params, update: { ...update, content: { ...update.content, text: `\n\n${compaction.text}` } } } as unknown as typeof params;
                    }
                    try {
                        const rawUpdate = params?.update as
                            | {
                                  toolCallId?: string;
                                  _meta?: { claudeCode?: { parentToolUseId?: string; toolResponse?: { isAsync?: boolean; status?: string } } };
                              }
                            | undefined;
                        const toolCallId = typeof rawUpdate?.toolCallId === 'string' && rawUpdate.toolCallId ? rawUpdate.toolCallId : undefined;
                        const parentToolUseId = rawUpdate?._meta?.claudeCode?.parentToolUseId;
                        if (typeof parentToolUseId === 'string' && parentToolUseId && toolCallId) {
                            if (this.acpToolParents.size > 5000) {
                                this.acpToolParents.clear();
                            }
                            this.acpToolParents.set(toolCallId, parentToolUseId);
                            if (typeof params?.sessionId === 'string' && params.sessionId) {
                                if (this.acpTaskSessions.size > 5000) {
                                    this.acpTaskSessions.clear();
                                }
                                this.acpTaskSessions.set(parentToolUseId, params.sessionId);
                            }
                        }
                        // Async agent launch marker: the Task's tool result reports
                        // isAsync=true (or status='async_launched') when detached to the background.
                        const toolResp = rawUpdate?._meta?.claudeCode?.toolResponse;
                        if ((toolResp?.isAsync === true || toolResp?.status === 'async_launched') && toolCallId) {
                            if (this.acpAsyncLaunches.size > 5000) {
                                this.acpAsyncLaunches.clear();
                            }
                            this.acpAsyncLaunches.add(toolCallId);
                        }
                        // The agent's own measure of the model's context window (Claude Code's
                        // modelUsage.contextWindow, forwarded on the end-of-turn usage_update).
                        // The catalog cannot know a custom/gateway model's window; this can.
                        const reportedWindow = reportedWindowFromSessionUpdate(
                            params?.update,
                            isClaudeCodeAcp(session.config.agent?.command ?? session.config.command, session.config.agent?.args ?? session.config.args)
                        );
                        if (reportedWindow !== null && session.currentModelId) {
                            recordReportedContextWindow(acpContextWindowKey(providerId, session.currentModelId), reportedWindow);
                        }
                        // The context the agent holds now, for the turn's usage (acp-turn-guard.ts).
                        const liveUsed = noteAcpSessionUpdate(internalModel, params);
                        // …and for compacting at the window the user set (acp-compact-guard.ts).
                        const used = acpUsedOf(params?.update);
                        if (used !== undefined) session.contextUsed = used;
                        // An agent can compact several times within one prompt. Publish its latest
                        // measurement even when it falls, never a child or replaced session's.
                        if (
                            liveUsed !== undefined &&
                            session.threadId === session.almaThreadId &&
                            this.sessions.get(sessionKey) === session
                        ) {
                            session.liveContextUsed = liveUsed;
                            if (reportedWindow !== null) {
                                this.onContextUsage?.(session.threadId, liveUsed, acpCompactWindowFor(session.config) ?? reportedWindow);
                            }
                        }
                    } catch {
                        /* capture must never break the notification flow */
                    }
                    // A bare elapsed-time tick would open a nameless tool row (acp-progress-tick.ts);
                    // what it said about parentage is kept above.
                    if (isAcpProgressTick(params?.update)) return Promise.resolve();
                    if (agyFolder && params?.update && typeof params.sessionId === 'string') {
                        let folded: ReturnType<AgySubagentFolder['fold']> | null = null;
                        try {
                            folded = agyFolder.fold(params.sessionId, params.update as unknown as Record<string, unknown>);
                            if (folded.parent) {
                                if (this.acpToolParents.size > 5000) this.acpToolParents.clear();
                                this.acpToolParents.set(folded.parent[0], folded.parent[1]);
                            }
                        } catch {
                            folded = null;
                        }
                        if (folded && (folded.updates.length !== 1 || folded.updates[0] !== (params.update as unknown))) {
                            const base = params;
                            // In order, synchronously: the Task before its first call.
                            const sent = folded.updates.map(update => originalSessionUpdate({ ...base, update } as unknown as typeof base));
                            return Promise.all(sent).then(() => undefined);
                        }
                    }
                    return originalSessionUpdate(params);
                };
                console.log(`[ACP] Patched client.sessionUpdate for ${sessionKey} (parentage capture)`);
            }

            // AskUserQuestion elicitation bridge. When we advertise
            // `clientCapabilities.elicitation.form`, the agent surfaces its
            // AskUserQuestion tool as an `elicitation/create` request. Alma's bundled
            // ACP SDK (0.14.1) predates elicitation, but its ClientSideConnection routes
            // any unknown agent→client method to `client.extMethod` — so we handle it
            // there, render the interactive question card, and fold the answers back.
            if (client && !client.__almaExtMethodPatched) {
                client.__almaExtMethodPatched = true;
                const requestThreadIdForElicit = () => session.config.requestThreadId || session.threadId;
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                const previousExtMethod = typeof client.extMethod === 'function' ? client.extMethod.bind(client) : null;
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                client.extMethod = async (method: string, params: any) => {
                    if (method === 'elicitation/create') {
                        return this.handleElicitationCreate(params, requestThreadIdForElicit(), providerId);
                    }
                    if (previousExtMethod) {
                        return previousExtMethod(method, params);
                    }
                    const error = new Error(`Method not found: ${method}`) as Error & { code?: number };
                    error.code = -32601;
                    throw error;
                };
                // The agent sends `elicitation/complete` (a notification) only for
                // url-mode elicitations, which we don't render — swallow it so the SDK
                // doesn't log a spurious method-not-found for the notification.
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                const previousExtNotification = typeof client.extNotification === 'function' ? client.extNotification.bind(client) : null;
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                client.extNotification = async (method: string, params: any) => {
                    if (method === 'elicitation/complete') return;
                    if (previousExtNotification) return previousExtNotification(method, params);
                };
                console.log(`[ACP] Patched client.extMethod for ${sessionKey} (elicitation bridge)`);
            }

            if (client && typeof client.setSessionUpdateHandler === 'function') {
                // Wrap the setSessionUpdateHandler method to intercept all notifications
                // This is necessary because doStream() sets a new handler on every message
                const originalSetHandler = client.setSessionUpdateHandler.bind(client);
                const commandUpdateListeners = this.commandUpdateListeners;

                client.setSessionUpdateHandler = (handler: (notification: ACPSessionUpdateNotification) => void) => {
                    // Wrap the handler to also capture available_commands_update.
                    // (Subagent parentage is captured on client.sessionUpdate above, which
                    // fires for every notification independent of this handler.)
                    const wrappedHandler = (notification: ACPSessionUpdateNotification) => {
                        // Skip high-frequency per-chunk/usage updates unless explicitly requested
                        // so concurrent ACP streams do not flood native.log (Discord: ajia).
                        const updateKind = notification.update?.sessionUpdate;
                        if (
                            process.env.ALMA_DEBUG_ACP === '1' ||
                            (updateKind !== 'agent_message_chunk' &&
                                updateKind !== 'agent_thought_chunk' &&
                                updateKind !== 'user_message_chunk' &&
                                updateKind !== 'usage_update')
                        ) {
                            console.log(`[ACP] Session update for ${sessionKey}:`, updateKind);
                        }

                        // Handle available_commands_update before passing to original handler
                        if (notification.update?.sessionUpdate === 'available_commands_update') {
                            const commands = notification.update.availableCommands || [];
                            console.log(
                                `[ACP] Received available commands update for ${sessionKey}:`,
                                commands.map(c => c.name)
                            );

                            // Update the session's available commands
                            session.availableCommands = commands;

                            // Notify listeners
                            const listeners = commandUpdateListeners.get(sessionKey);
                            if (listeners) {
                                for (const listener of listeners) {
                                    listener(commands);
                                }
                            }
                        }

                        const rawUpdate = notification.update as {
                            sessionUpdate?: string;
                            toolCallId?: string;
                            title?: string;
                            rawOutput?: unknown;
                            content?: unknown;
                            status?: string;
                        } | undefined;
                        // A polling adapter (e.g. agy-acp) may deliver a tool_call whose first
                        // packet is already completed/failed with no follow-up tool_call_update
                        // (Discord: wankeycheng).
                        const isTerminalToolCall =
                            rawUpdate?.sessionUpdate === 'tool_call' && (rawUpdate.status === 'completed' || rawUpdate.status === 'failed');

                        // Handle tool_call_update (and already-terminal tool_call) - notify callback to update tool state in database
                        if (rawUpdate?.sessionUpdate === 'tool_call_update' || isTerminalToolCall) {
                            const update = rawUpdate as {
                                sessionUpdate: string;
                                toolCallId: string;
                                title?: string;
                                rawOutput?: unknown;
                                content?: unknown;
                                status?: string;
                            };
                            const toolCallId = update.toolCallId;
                            const toolName = update.title || update.toolCallId;
                            const output = this.redactOutput(update.rawOutput ?? update.content ?? null);
                            // ACP tool_call_update is an incremental patch: omitted status means
                            // still in_progress, never completed.
                            const status = update.status || 'in_progress';
                            const isError = status === 'failed';

                            console.log(`[ACP] Tool call update for ${sessionKey}:`, toolCallId, status);

                            // Notify callback to update tool state
                            if (this.toolExecutionResultCallback) {
                                this.toolExecutionResultCallback({
                                    toolCallId,
                                    toolName,
                                    output,
                                    isError,
                                    status,
                                    threadId: session.config.requestThreadId || session.threadId,
                                    providerId,
                                    // Nesting: parent Task id for a subagent tool call (captured above).
                                    parentToolCallId: this.acpToolParents.get(toolCallId),
                                    ...(this.acpAsyncLaunches.has(toolCallId) ? { asyncAgentLaunched: true } : {}),
                                });
                            }
                        }

                        // Call the original handler
                        // Wrap in try-catch to handle "Controller is already closed" errors
                        // which occur when notifications arrive after the stream has completed
                        if (handler) {
                            try {
                                // A failed tool call's real error, not "Unknown tool error" (acp-tool-error.ts).
                                if (isTerminalToolCall && rawUpdate) {
                                    // Upstream acp-ai-provider only consumes tool results on tool_call_update:
                                    // emit the creation first, then a matching terminal update.
                                    const { rawOutput: _ro, content: _c, ...initUpdate } = rawUpdate;
                                    handler({ ...notification, update: { ...initUpdate, status: 'in_progress' } } as typeof notification);
                                    handler(
                                        withReadableToolError({
                                            ...notification,
                                            update: { ...rawUpdate, sessionUpdate: 'tool_call_update' },
                                        }) as typeof notification
                                    );
                                } else {
                                    handler(withReadableToolError(notification));
                                }
                            } catch (handlerError: unknown) {
                                // Ignore "Controller is already closed" errors - these are expected
                                // when session updates arrive after streaming has completed
                                const errorData = handlerError as { data?: { details?: string } };
                                const errorDetails = errorData?.data?.details || '';
                                const errorMessage = handlerError instanceof Error ? handlerError.message : String(handlerError);
                                const isControllerClosedError =
                                    errorMessage.includes('Controller is already closed') || errorDetails.includes('Controller is already closed');
                                if (!isControllerClosedError) {
                                    console.error(`[ACP] Error in session update handler for ${sessionKey}:`, handlerError);
                                }
                            }
                        }
                    };

                    // Call the original setSessionUpdateHandler with our wrapped handler
                    originalSetHandler(wrappedHandler);
                };

                session.handlerSetUp = true;
                console.log(`[ACP] Set up session update handler wrapper for ${sessionKey}`);

                // Immediately set our own handler to be ready for notifications
                // This triggers the wrapper and ensures we capture future notifications
                client.setSessionUpdateHandler((notification: ACPSessionUpdateNotification) => {
                    // The wrapper will handle this - this is just to register our interest
                    console.log(`[ACP] Received notification in initial handler:`, notification.update?.sessionUpdate);
                });

                // Set up permission request handler for ACP tool calls
                if (typeof client.setPermissionRequestHandler === 'function') {
                    client.setPermissionRequestHandler(async (params: ACPRequestPermissionRequest): Promise<ACPRequestPermissionResponse> => {
                        const toolName = acpPermissionToolName(params.toolCall);
                        const rawInputText = formatRawInputForDisplay(params.toolCall.rawInput);
                        const hooksContext = toolHooksContext.getContext();
                        const isSubagentExecution = hooksContext?.sessionId?.startsWith('subagent:') === true;
                        const requestThreadId = session.config.requestThreadId || session.threadId;

                        // AskUserQuestion surfaced as a permission request (older Claude, or
                        // Codex's requestUserInput): render the interactive question card
                        // instead of the binary allow/deny dialog and select the answer option.
                        const parsedQuestion = parseAskUserQuestionPermissionMeta((params as { _meta?: unknown })._meta);
                        if (parsedQuestion) {
                            return this.handlePermissionAskUserQuestion(parsedQuestion, params, requestThreadId, providerId, isSubagentExecution);
                        }

                        if (this.toolExecutionResultCallback) {
                            this.toolExecutionResultCallback({
                                toolCallId: params.toolCall.toolCallId,
                                toolName,
                                output: null,
                                isError: false,
                                status: 'permission-requested',
                                threadId: requestThreadId,
                                providerId,
                            });
                        }

                        const approvalMessage = [
                            `ACP requested permission for tool: ${toolName}`,
                            params.toolCall.kind ? `Kind: ${params.toolCall.kind}` : null,
                            rawInputText ? '' : null,
                            rawInputText ? 'Input:' : null,
                            rawInputText,
                        ]
                            .filter(Boolean)
                            .join('\n');

                        const approval = await requestToolApproval({
                            source: 'acp',
                            title: 'Allow ACP Tool Permission?',
                            message: approvalMessage,
                            confirmLabel: 'Allow',
                            cancelLabel: 'Deny',
                            type: 'warning',
                            threadId: requestThreadId,
                            metadata: {
                                providerId,
                                toolCallId: params.toolCall.toolCallId,
                                toolName,
                                kind: params.toolCall.kind,
                                isSubagent: isSubagentExecution,
                                source: hooksContext?.source,
                            },
                        });

                        // "Allow in This Chat" is Alma's own grant, kept by thread: the agent's
                        // allow_always is saved in its config for every chat (allowOption in
                        // server-go/internal/acpsession/updates.go; Discord: humorce).
                        const allowOption = params.options.find(o => o.kind === 'allow_once')
                            ?? params.options.find(o => o.kind === 'allow_always' && SESSION_ALLOW_OPTIONS.has(o.optionId))
                            ?? params.options.find(o => o.kind === 'allow_always');
                        const rejectOption = params.options.find(o => o.kind === 'reject_once') ?? params.options.find(o => o.kind === 'reject_always');
                        const approvalDecision = toPersistedApprovalDecision(approval);

                        if (approval.approved && allowOption) {
                            if (this.toolExecutionResultCallback) {
                                this.toolExecutionResultCallback({
                                    toolCallId: params.toolCall.toolCallId,
                                    toolName,
                                    output: null,
                                    isError: false,
                                    status: 'approval-responded',
                                    threadId: requestThreadId,
                                    providerId,
                                    approvalDecision,
                                });
                            }
                            console.log(`[ACP] Permission approved for ${sessionKey}:`, toolName, allowOption.kind);
                            return {
                                outcome: {
                                    outcome: 'selected',
                                    optionId: allowOption.optionId,
                                },
                            };
                        }

                        if (!approval.approved && rejectOption) {
                            if (this.toolExecutionResultCallback) {
                                this.toolExecutionResultCallback({
                                    toolCallId: params.toolCall.toolCallId,
                                    toolName,
                                    output: approval.denyReason || approval.reason,
                                    isError: true,
                                    status: 'permission-denied',
                                    threadId: requestThreadId,
                                    providerId,
                                    approvalDecision,
                                });
                            }
                            console.log(`[ACP] Permission denied for ${sessionKey}:`, toolName, approval.reason);
                            return {
                                outcome: {
                                    outcome: 'selected',
                                    optionId: rejectOption.optionId,
                                },
                            };
                        }

                        // Fallback when provider does not expose matching allow/reject options.
                        // Prefer a safe cancelled outcome over selecting an unintended option.
                        console.warn(`[ACP] No matching permission option found for ${sessionKey}:`, toolName, {
                            approved: approval.approved,
                            options: params.options.map(o => o.kind),
                        });
                        if (this.toolExecutionResultCallback) {
                            this.toolExecutionResultCallback({
                                toolCallId: params.toolCall.toolCallId,
                                toolName,
                                output: approval.approved ? 'missing-allow-option' : approval.reason,
                                isError: true,
                                status: 'permission-denied',
                                threadId: requestThreadId,
                                providerId,
                                approvalDecision,
                            });
                        }
                        return {
                            outcome: {
                                outcome: 'cancelled',
                            },
                        };
                    });
                    console.log(`[ACP] Set up permission request handler for ${sessionKey}`);
                }

                return true;
            } else {
                console.log(`[ACP] Could not set up session update handler - client not available yet for ${sessionKey}`);
                return false;
            }
        } catch (error) {
            console.error(`[ACP] Error setting up session update handler:`, error);
            return false;
        }
    }

    /**
     * Handle an `elicitation/create` request carrying a Claude AskUserQuestion form.
     * Renders the interactive question card and returns a `CreateElicitationResponse`
     * (`accept` with folded answers, or `decline`/`cancel`).
     */
    private async handleElicitationCreate(params: unknown, threadId: string, providerId: string): Promise<Record<string, unknown>> {
        const parsed = parseAskUserQuestionElicitation(params);
        if (!parsed) {
            // Not an AskUserQuestion-shaped form (url mode, or a generic MCP form we
            // can't render) — decline so the agent treats it as skipped, not aborted.
            return { action: 'decline' };
        }

        const toolCallId = this.extractToolCallId(params);
        const result = await requestUserQuestion({
            source: parsed.source,
            questions: parsed.questions,
            threadId,
            metadata: {
                providerId,
                ...(toolCallId ? { toolCallId } : {}),
                source: toolHooksContext.getContext()?.source,
                isSubagent: this.isSubagentContext(),
            },
        });

        if (result.action === 'cancel') return { action: 'cancel' };
        if (result.action === 'decline') return { action: 'decline' };
        return { action: 'accept', content: buildElicitationResponseContent(parsed, result.answers) };
    }

    /**
     * Handle an AskUserQuestion surfaced via `session/request_permission` (older
     * Claude, or Codex `requestUserInput`). Renders the same question card, then
     * selects an allow-style permission option and attaches the answers via `_meta`.
     */
    private async handlePermissionAskUserQuestion(
        parsed: AskUserQuestionParsed,
        params: ACPRequestPermissionRequest,
        threadId: string,
        providerId: string,
        isSubagent: boolean
    ): Promise<ACPRequestPermissionResponse> {
        if (this.toolExecutionResultCallback) {
            this.toolExecutionResultCallback({
                toolCallId: params.toolCall.toolCallId,
                toolName: params.toolCall.title || 'AskUserQuestion',
                output: null,
                isError: false,
                status: 'permission-requested',
                threadId,
                providerId,
            });
        }

        const result = await requestUserQuestion({
            source: parsed.source,
            questions: parsed.questions,
            threadId,
            metadata: { providerId, toolCallId: params.toolCall.toolCallId, source: toolHooksContext.getContext()?.source, isSubagent },
        });

        // Cancel → decline the permission (no selectable option). The agent aborts
        // the tool call, matching the "user dismissed the question" outcome.
        if (result.action === 'cancel') {
            return { outcome: { outcome: 'cancelled' } };
        }

        // Pick an option to satisfy the permission response. AskUserQuestion permission
        // requests expose a single proceed/allow option; prefer an allow-kind option,
        // else fall back to the first available option.
        const options = Array.isArray(params.options) ? params.options : [];
        const allowOption = options.find(o => o.kind === 'allow_once') ?? options.find(o => o.kind === 'allow_always') ?? options[0];
        if (!allowOption) {
            return { outcome: { outcome: 'cancelled' } };
        }

        const answersMeta = result.action === 'accept' ? buildPermissionOutcomeMeta(parsed, result.answers) : {};
        return {
            outcome: {
                outcome: 'selected',
                optionId: allowOption.optionId,
                ...(Object.keys(answersMeta).length > 0 ? { _meta: answersMeta } : {}),
            },
        } as ACPRequestPermissionResponse;
    }

    /** Extract a toolCallId from an elicitation request (agent forwards it verbatim). */
    private extractToolCallId(params: unknown): string | undefined {
        if (typeof params !== 'object' || params === null) return undefined;
        const value = (params as { toolCallId?: unknown }).toolCallId;
        return typeof value === 'string' && value ? value : undefined;
    }

    private isSubagentContext(): boolean {
        return toolHooksContext.getContext()?.sessionId?.startsWith('subagent:') === true;
    }

    private compactionMarkOf: ((threadId: string) => string | undefined) | null = null;

    /**
     * The thread's latest compaction by Alma: its indicator's id, '' for none,
     * undefined when it could not be read (the agent is kept). An agent started
     * before Alma compacted the thread still holds the long history, so the
     * next turn starts it afresh with the compacted thread (Discord:
     * xiaoyumuxi). server-go acpsession Deps.CompactionMark is the Go twin.
     */
    useCompactionMark(read: (threadId: string) => string | undefined): void {
        this.compactionMarkOf = read;
    }

    private isClaudeCodeSession(session: ACPSession): boolean {
        return isClaudeCodeAcp(session.config.agent?.command ?? session.config.command, session.config.agent?.args ?? session.config.args);
    }

    /**
     * Get an existing session or create a new one for a thread
     * If the cwd, apiProviderEnv or ephemeral has changed, recreate the session
     */
    async getOrCreateSession(threadId: string, providerId: string, wanted: ACPSessionConfig): Promise<ACPProviderInstance> {
        const sessionKey = this.getSessionKey(threadId, providerId);
        // Codex on a key: with the launch, never over the user's own Codex login.
        const keyed = codexKeyLaunch(!!wanted.linkedProviderId, wanted.authMethodId, wanted.command, wanted.args, wanted.apiProviderEnv);
        const config: ACPSessionConfig = { ...wanted, authMethodId: keyed.authMethodId, args: keyed.args, apiProviderEnv: keyed.env };
        // Probe the user's `claude` CLI (async `--version`) only when this call may spawn
        // an agent. It is the only await here: everything after it runs synchronously, so
        // a concurrent call that created the session meanwhile is found and reused below.
        const preexisting = this.sessions.get(sessionKey);
        const secretEnv = this.secretEnv();
        const secretsStamp = acpSecretsStamp(secretEnv);
        const mayCreate =
            !preexisting ||
            preexisting.config.cwd !== config.cwd ||
            !!preexisting.config.ephemeral !== !!config.ephemeral ||
            sameDirs(preexisting.config.additionalDirectories, config.additionalDirectories) === false ||
            (preexisting.secretsStamp ?? '') !== secretsStamp ||
            JSON.stringify(preexisting.config.apiProviderEnv || {}) !== JSON.stringify(config.apiProviderEnv || {});
        const claudeExecutableEnv = mayCreate ? await claudeCodeExecutableOverrides(config.command, config.args, { env: config.apiProviderEnv }) : {};
        const existingSession = this.sessions.get(sessionKey);
        const compactionMark = this.compactionMarkOf ? (this.compactionMarkOf(threadId) ?? existingSession?.compactionMark) : undefined;

        if (existingSession) {
            // Check if cwd has changed - if so, we need to recreate the session
            const cwdChanged =
                existingSession.config.cwd !== config.cwd || !sameDirs(existingSession.config.additionalDirectories, config.additionalDirectories);
            // Check if apiProviderEnv has changed (e.g., user selected a different API provider)
            const oldEnv = existingSession.config.apiProviderEnv;
            const newEnv = config.apiProviderEnv;
            const envChanged = JSON.stringify(oldEnv || {}) !== JSON.stringify(newEnv || {});
            const secretsChanged = (existingSession.secretsStamp ?? '') !== secretsStamp;
            const ephemeralChanged = !!existingSession.config.ephemeral !== !!config.ephemeral;

            // Past the window set on the model, an agent with no compact command
            // of its own starts afresh: the new session's first prompt replays
            // the thread within the replay budget (acp-compact-guard.ts).
            const overWindow =
                !acpCompactCommand(this.isClaudeCodeSession(existingSession), existingSession.availableCommands) &&
                acpCompactDue(existingSession.contextUsed, acpCompactWindowFor(config));
            // Alma compacted the thread since the agent started.
            const compacted = (existingSession.compactionMark ?? '') !== (compactionMark ?? '');
            if (cwdChanged || envChanged || secretsChanged || ephemeralChanged || overWindow || compacted) {
                if (ephemeralChanged) {
                    console.log(`[ACP] Codex temporary mode turned ${config.ephemeral ? 'on' : 'off'}, recreating session`);
                }
                if (compacted) {
                    console.log(`[ACP] Alma compacted the thread; starting a fresh session with the compacted history`);
                }
                if (overWindow) {
                    console.log(
                        `[ACP] Context ${existingSession.contextUsed} passed the window set on the model (${acpCompactWindowFor(config)}) and the agent has no compact command; starting a fresh session`
                    );
                }
                if (secretsChanged) {
                    console.log(`[ACP] Injected secrets changed, recreating session`);
                }
                if (cwdChanged) {
                    console.log(`[ACP] CWD changed from ${existingSession.config.cwd} to ${config.cwd}, recreating session`);
                }
                if (envChanged) {
                    console.log(`[ACP] API provider env changed (${changedEnvNames(oldEnv, newEnv)}), recreating session`);
                }
                // Clean up existing session (the whole agent tree, see acp-dispose.ts —
                // provider.cleanup() only SIGTERMs the npx wrapper)
                disposeAcpProvider(existingSession.provider, { log: msg => console.log(msg) });
                removeAcpTurnFile(existingSession.turnFile);
                this.sessions.delete(sessionKey);
                // Remove any command update listeners
                this.commandUpdateListeners.delete(sessionKey);
            } else {
                console.log(`[ACP] Reusing existing session for thread ${threadId}, provider ${providerId}`);
                existingSession.lastActiveAt = Date.now();
                return existingSession.provider;
            }
        }

        console.log(`[ACP] Creating new session for thread ${threadId}, provider ${providerId}`);
        console.log(`[ACP] Command: ${config.command}, Args: ${JSON.stringify(config.args)}`);
        console.log(`[ACP] CWD: ${config.cwd}`);
        console.log(`[ACP] MCP Servers: ${config.mcpServers.length}`);
        console.log(`[ACP] Auth Method ID: ${config.authMethodId || 'none'}`);
        console.log(`[ACP] API Provider Env: ${config.apiProviderEnv ? 'configured' : 'none'}`);

        const launch = agentLaunch(config);
        const mcpServersConfig = convertMcpServersToACPFormat(config.mcpServers, { local: !launch.remote });

        // The window set on the model, over what the user's Claude Code settings say.
        // A Codex session kept in memory only; an adapter before 2.17 saves it as before.
        const sessionMeta = config.ephemeral
            ? CODEX_EPHEMERAL_META
            : claudeCodeSessionMeta(
                  isClaudeCodeAcp(config.agent?.command ?? config.command, config.agent?.args ?? config.args),
                  acpCompactWindowOf(config.apiProviderEnv),
                  config.apiProviderEnv?.CLAUDE_MODEL_CONFIG ?? process.env.CLAUDE_MODEL_CONFIG
              );

        const providerOptions: Parameters<typeof createACPProvider>[0] = {
            command: launch.command,
            args: launch.args,
            session: {
                cwd: config.cwd,
                // Use type assertion as the runtime format matches the documented API
                // but TypeScript types may differ slightly
                mcpServers: mcpServersConfig as Parameters<typeof createACPProvider>[0]['session']['mcpServers'],
                // A project's additional folders (ACP session/new additionalDirectories).
                ...(config.additionalDirectories?.length ? { additionalDirectories: config.additionalDirectories } : {}),
                ...(sessionMeta ? { _meta: sessionMeta } : {}),
            },
            // Advertise form-elicitation support so the agent (acp-extension-claude)
            // enables the AskUserQuestion tool and surfaces its questions to us as an
            // `elicitation/create` request (handled via `client.extMethod` below).
            // Without this capability the agent hard-disables AskUserQuestion.
            // `form` is an object, as ACP has it: agy-acp takes anything else for "no
            // forms" and asks with a permission request instead (X: @Karmiator).
            // `elicitation` is newer than Alma's bundled SDK types, hence the cast; the
            // client-side `initialize` forwards clientCapabilities verbatim (no strip).
            initialize: {
                clientCapabilities: {
                    fs: { readTextFile: false, writeTextFile: false },
                    terminal: false,
                    elicitation: { form: {} },
                },
            } as unknown as Parameters<typeof createACPProvider>[0]['initialize'],
            persistSession: true,
        };

        // Add authMethodId if provided
        if (config.authMethodId) {
            (providerOptions as unknown as Record<string, unknown>).authMethodId = config.authMethodId;
        }

        // Build the launch environment (Lody-style, centralised in acp-launch):
        // PATH augmentation so npx/node/agent bins resolve under a stripped GUI
        // Electron env, an isolated npm cache for npx cold starts, the external
        // API-provider env, and a scrub of conflicting inherited auth keys.
        // Applies to EVERY session (not just ones with a linked API provider),
        // which is what makes an un-installed agent (npx fallback) actually launch.
        // The user's injected secrets first, so Alma's own launch vars win over a same-named one.
        const env = { ...secretEnv, ...buildAcpEnv(config.command, config.apiProviderEnv, config.args) };
        // Claude adapter: run the user's installed Claude Code when it's newer than the bundled one.
        Object.assign(env, claudeExecutableEnv);
        // Which conversation the agent's commands belong to: they inherit this env
        // (codex-acp → codex app-server → zsh -lc …), so `alma herdr new/follow`
        // run by the agent know their thread. The per-turn message id is in the
        // turn file, rewritten at each prompt (acp-thread-env.ts). A subagent
        // session's commands belong to the conversation that asked for it.
        const almaThreadId = config.requestThreadId || threadId;
        const turnFile = acpTurnFilePath(sessionKey);
        writeAcpTurnState(turnFile, { threadId: almaThreadId });
        Object.assign(env, acpThreadEnv(almaThreadId, turnFile));
        (providerOptions as unknown as Record<string, unknown>).env = env;
        console.log(`[ACP] Launch env overrides: ${Object.keys(env).join(', ')}`);

        const provider = (await loadAcpSdk()).createACPProvider(providerOptions);
        if (launch.spawnCwd) pinAgentSpawnCwd(provider, launch.spawnCwd, launch.stdinFirst);

        const session: ACPSession = {
            provider,
            threadId,
            providerId,
            createdAt: new Date(),
            config,
            availableCommands: [],
            handlerSetUp: false,
            activePrompts: 0,
            lastActiveAt: Date.now(),
            almaThreadId,
            turnFile,
            secretsStamp,
            compactionMark,
        };

        this.sessions.set(sessionKey, session);
        this.guardSession(sessionKey, session);
        // An agent that takes a system prompt gets Alma's as its own append, not as
        // "System:" user text it would file the session under (acp-system-prompt.ts).
        try {
            installAcpSystemPrompt(provider.languageModel(), { log: msg => console.log(`${msg} (${sessionKey})`) });
        } catch {
            /* the provider's inline system prompt still works */
        }
        this.ensureReaper();

        this.recordLinkedProviderModels(config);

        // Note: setupSessionUpdateHandler() must be called AFTER initSession() is called
        // from server.ts, as the internal client is only available after connection

        return provider;
    }

    /**
     * Carry Stop through to the agent and keep the idle clock (acp-turn-guard.ts).
     * An abort sends session/cancel; an agent that ignores it is killed.
     */
    private guardSession(sessionKey: string, session: ACPSession): void {
        let model: unknown;
        try {
            model = session.provider.languageModel();
        } catch {
            return;
        }
        guardAcpModel(model, {
            onPromptStart: () => {
                session.activePrompts++;
                session.agyFolder?.newTurn();
                session.lastActiveAt = Date.now();
                // The turn's message id, for `alma` commands the agent runs (ALMA_MESSAGE_ID).
                writeAcpTurnState(session.turnFile, turnStateFor(session.almaThreadId, toolHooksContext.getContext()));
                const treeRead = this.readAgentTree(session);
                session.procBaseline = treeRead;
                if (!session.sessionBaseline) {
                    const captured = treeRead.then(base => {
                        if (base === null && session.sessionBaseline === captured) {
                            session.sessionBaseline = undefined;
                        }
                        return base;
                    });
                    session.sessionBaseline = captured;
                }
            },
            onPromptSettled: () => {
                session.activePrompts = Math.max(0, session.activePrompts - 1);
                session.lastActiveAt = Date.now();
                if (session.activePrompts === 0) {
                    writeAcpTurnState(session.turnFile, { threadId: session.almaThreadId });
                    session.procBaseline = undefined;
                }
                // A run that just ended may push the idle count over the cap.
                void this.reapIdleSessions();
            },
            onCancel: () => {
                void this.killTurnCommands(sessionKey, session);
            },
            // A personal run nobody watches ends at Claude Code's reply; a chat
            // keeps the follow-ups its background tasks bring (acp-turn-guard.ts).
            endAtReply: () => {
                if (!isClaudeCodeAcp(session.config.agent?.command ?? session.config.command, session.config.agent?.args ?? session.config.args)) return false;
                const ctx = toolHooksContext.getContext();
                return !!getPersonalAgent()?.isBackgroundTurn(ctx?.threadId || session.almaThreadId, ctx?.source);
            },
            // Past the window set on the model the next prompt compacts first:
            // Claude Code before 2.1.304 ignores the window, and other agents
            // are never told it (acp-compact-guard.ts).
            compactFirst: () =>
                acpCompactDue(session.contextUsed, acpCompactWindowFor(session.config))
                    ? acpCompactCommand(this.isClaudeCodeSession(session), session.availableCommands)
                    : undefined,
            onCancelIgnored: () => {
                if (this.sessions.get(sessionKey) !== session) return;
                console.warn(`[ACP] Agent kept running after session/cancel — killing it (${sessionKey})`);
                this.disposeSession(sessionKey, session);
            },
            log: msg => console.log(`${msg} (${sessionKey})`),
        });
    }

    /** The agent's process tree now, or null when its pid or the table is unknown. */
    private async readAgentTree(session: ACPSession): Promise<Set<number> | null> {
        const pid = acpAgentPid(session.provider);
        if (!pid) return null;
        const table = await listProcessesDetailed();
        return table.length ? agentTree(pid, table) : null;
    }

    /**
     * Stop: session/cancel ends the agent's turn, not the command it started —
     * that ran to its end. Kill the shells the agent started since the prompt
     * began, with their process groups and descendants (acp-turn-processes.ts).
     */
    private async killTurnCommands(sessionKey: string, session: ACPSession): Promise<number> {
        if (process.platform === 'win32') return 0;
        const baseline = await session.procBaseline;
        const pid = acpAgentPid(session.provider);
        if (!baseline || !pid) return 0;
        const table = await listProcessesDetailed();
        // The agent is not spawned detached: it shares Alma's process group, which is never signalled.
        const ownPgid = table.find(p => p.pid === process.pid)?.pgid;
        const plan = turnCommands(pid, baseline, table, ownPgid);
        return killTurnCommands(plan, { log: msg => console.log(`${msg} (${sessionKey})`) });
    }

    private disposeSession(sessionKey: string, session: ACPSession, opts: { immediate?: boolean } = {}): void {
        disposeAcpProvider(session.provider, { log: msg => console.log(`${msg} (session ${sessionKey})`), immediate: opts.immediate });
        removeAcpTurnFile(session.turnFile);
        if (this.sessions.get(sessionKey) === session) this.sessions.delete(sessionKey);
        this.commandUpdateListeners.delete(sessionKey);
    }

    private ensureReaper(): void {
        if (this.reapTimer) return;
        this.reapTimer = setInterval(() => {
            void this.reapIdleSessions();
        }, ACP_REAP_INTERVAL_MS);
        this.reapTimer.unref?.();
    }

    /**
     * Kill agents that are idle past {@link ACP_IDLE_TTL_MS}, and the oldest idle
     * ones beyond {@link ACP_MAX_IDLE_SESSIONS}. Never one with a prompt in flight
     * or with active turn-spawned background processes still alive under its tree.
     * Returns the keys it reaped.
     */
    async reapIdleSessions(now: number = Date.now()): Promise<string[]> {
        const { ttlMs, maxIdle } = this.idleLimits();
        const idle = [...this.sessions.entries()]
            .filter(([, s]) => s.activePrompts === 0)
            .map(([key, session]) => ({ key, session, lastActiveAt: session.lastActiveAt }))
            .sort((a, b) => a.lastActiveAt - b.lastActiveAt || a.session.createdAt.getTime() - b.session.createdAt.getTime() || a.key.localeCompare(b.key));
        if (idle.length === 0) return [];

        const anyEligible = idle.some((e, index) => {
            const idleFor = now - e.lastActiveAt;
            const overCap = idle.length - index > maxIdle && idleFor >= ACP_MIN_IDLE_FOR_CAP_MS;
            return overCap || idleFor >= ttlMs;
        });
        if (!anyEligible) return [];

        const needsTable = idle.some(e => e.session.sessionBaseline !== undefined && acpAgentPid(e.session.provider) !== undefined);
        let trulyIdle = idle;
        if (needsTable) {
            const table = await listProcessesDetailed();
            if (table.length > 0) {
                trulyIdle = [];
                for (let index = 0; index < idle.length; index++) {
                    const entry = idle[index];
                    const pid = acpAgentPid(entry.session.provider);
                    if (pid && entry.session.sessionBaseline) {
                        const baseline = await entry.session.sessionBaseline;
                        if (baseline) {
                            const bg = backgroundProcesses(pid, baseline, table);
                            if (bg.length > 0) {
                                const idleFor = now - entry.lastActiveAt;
                                if (idleFor >= ttlMs || (idle.length - index > maxIdle && idleFor >= ACP_MIN_IDLE_FOR_CAP_MS)) {
                                    console.log(
                                        `[ACP] Deferring idle reap of ${entry.key} (idle ${Math.round(idleFor / 1000)}s): ${bg.length} background process(es) still running (${formatBackgroundProcesses(bg)})`
                                    );
                                }
                                continue;
                            }
                        }
                    }
                    trulyIdle.push(entry);
                }
            }
        }

        const reaped: string[] = [];
        trulyIdle.forEach(({ key, session, lastActiveAt }, index) => {
            const idleFor = now - lastActiveAt;
            const overCap = trulyIdle.length - index > maxIdle && idleFor >= ACP_MIN_IDLE_FOR_CAP_MS;
            if (!overCap && idleFor < ttlMs) return;
            // Re-verify after any async process-table read: a prompt may have started
            // or another cleanup may have already disposed this session.
            if (this.sessions.get(key) !== session || session.activePrompts > 0 || session.lastActiveAt !== lastActiveAt) return;
            console.log(`[ACP] Reaping idle agent ${key} (idle ${Math.round(idleFor / 1000)}s${overCap ? ', over idle cap' : ''})`);
            this.disposeSession(key, session);
            reaped.push(key);
        });
        return reaped;
    }

    /**
     * go-bridge(turns) B102: the session config's linked-provider models, for the
     * Anthropic / Responses proxies (getOrCreateSession records them; a Go-owned
     * ACP turn records them here, as its agent runs in the Go server).
     */
    recordLinkedProviderModels(config: Pick<ACPSessionConfig, 'linkedProviderId' | 'targetModelId' | 'passthroughModelIds'>): void {
        // Store linkedProviderId -> targetModelId mapping for Codex ACP Responses API proxy
        if (config.linkedProviderId && config.targetModelId) {
            this.linkedProviderModelMap.set(config.linkedProviderId, config.targetModelId);
            console.log(`[ACP] Stored model mapping: ${config.linkedProviderId} -> ${config.targetModelId}`);
        }
        if (config.linkedProviderId) {
            this.linkedProviderPassthroughModels.set(config.linkedProviderId, config.passthroughModelIds ?? []);
        }
    }

    /**
     * go-bridge(turns) B102: the Go server owns the chat turns' agents
     * (ALMA_GO_ACP_URL); a thread's or the app's cleanup reaches them too.
     * Node keeps its own sessions (subagents, a turn Node ran itself).
     */
    useGoServer(post: (body: Record<string, unknown>) => Promise<any>): void {
        this.goPost = post;
    }

    private goPost: ((body: Record<string, unknown>) => Promise<any>) | null = null;

    /** The Go server's agents (the slash-commands endpoint); null when Node owns them. */
    goSessions(): ((body: Record<string, unknown>) => Promise<any>) | null {
        return this.goPost;
    }

    /** The thread's agents in the Go server (none while Node owns them). */
    cleanupGoSessions(threadId: string): Promise<void> {
        return this.goCleanup({ op: 'cleanup-thread', threadId });
    }

    private goCleanup(body: Record<string, unknown>): Promise<void> {
        if (!this.goPost) return Promise.resolve();
        return this.goPost(body).then(
            res => {
                if (res && typeof res.error === 'string') console.warn(`[ACP] Go ${String(body.op)}: ${res.error}`);
            },
            error => console.warn(`[ACP] Go ${String(body.op)} failed:`, error)
        );
    }

    /**
     * Clean up a specific session by threadId
     * Called when a chat thread is deleted
     */
    async cleanupSession(threadId: string): Promise<void> {
        const goDone = this.goCleanup({ op: 'cleanup-thread', threadId });
        // Dismiss any pending question card for this thread so it can't outlive the session.
        cancelPendingQuestionsForThread(threadId);
        await this.cleanupLocalSessions(threadId);
        await goDone;
    }

    /**
     * The thread's sessions in this process only (go-bridge(turns) B102: a
     * Go-driven ACP turn's agent runs in the Go server, so one Node opened for
     * the thread — a retry it ran itself — gives way).
     */
    async cleanupLocalSessions(threadId: string): Promise<void> {
        const keysToDelete: string[] = [];
        for (const [key, session] of this.sessions.entries()) {
            if (session.threadId === threadId) {
                console.log(`[ACP] Cleaning up session for thread ${threadId}, provider ${session.providerId}`);
                disposeAcpProvider(session.provider, { log: msg => console.log(msg) });
                removeAcpTurnFile(session.turnFile);
                keysToDelete.push(key);
            }
        }

        for (const key of keysToDelete) {
            this.sessions.delete(key);
        }
    }

    /**
     * Clean up a specific session by threadId and providerId
     */
    async cleanupSessionForProvider(threadId: string, providerId: string): Promise<void> {
        const sessionKey = this.getSessionKey(threadId, providerId);
        const session = this.sessions.get(sessionKey);

        if (session) {
            console.log(`[ACP] Cleaning up session for thread ${threadId}, provider ${providerId}`);
            disposeAcpProvider(session.provider, { log: msg => console.log(msg) });
            removeAcpTurnFile(session.turnFile);
            this.sessions.delete(sessionKey);
            // Also remove command update listeners
            this.commandUpdateListeners.delete(sessionKey);
        }
    }

    /**
     * Clean up all sessions for a thread EXCEPT the specified provider
     * Called when switching providers within the same thread to free resources
     */
    async cleanupOtherProvidersForThread(threadId: string, keepProviderId: string): Promise<void> {
        const keysToDelete: string[] = [];

        for (const [key, session] of this.sessions.entries()) {
            if (session.threadId === threadId && session.providerId !== keepProviderId) {
                console.log(`[ACP] Cleaning up unused session for thread ${threadId}, provider ${session.providerId} (keeping ${keepProviderId})`);
                disposeAcpProvider(session.provider, { log: msg => console.log(msg) });
                removeAcpTurnFile(session.turnFile);
                keysToDelete.push(key);
            }
        }

        for (const key of keysToDelete) {
            this.sessions.delete(key);
            this.commandUpdateListeners.delete(key);
        }

        if (keysToDelete.length > 0) {
            console.log(`[ACP] Cleaned up ${keysToDelete.length} unused session(s) for thread ${threadId}`);
        }
    }

    /**
     * Clean up all sessions
     * Called when the application is shutting down
     */
    async cleanupAllSessions(): Promise<void> {
        console.log(`[ACP] Cleaning up all ${this.sessions.size} sessions`);
        const goDone = this.goCleanup({ op: 'cleanup-all' });

        // Quit: there is no later tick to escalate SIGTERM, so the trees are SIGKILLed now.
        for (const [key, session] of [...this.sessions.entries()]) {
            this.disposeSession(key, session, { immediate: true });
        }

        this.sessions.clear();
        if (this.reapTimer) {
            clearInterval(this.reapTimer);
            this.reapTimer = null;
        }
        await goDone;
    }

    /**
     * Get session info for debugging
     */
    getSessionInfo(): Array<{ threadId: string; providerId: string; createdAt: Date }> {
        return Array.from(this.sessions.values()).map(session => ({
            threadId: session.threadId,
            providerId: session.providerId,
            createdAt: session.createdAt,
        }));
    }

    /**
     * Check if a session exists for a thread
     */
    hasSession(threadId: string, providerId: string): boolean {
        return this.sessions.has(this.getSessionKey(threadId, providerId));
    }

    /**
     * Get available commands for a session
     */
    getAvailableCommands(threadId: string, providerId: string): ACPAvailableCommand[] {
        const sessionKey = this.getSessionKey(threadId, providerId);
        const session = this.sessions.get(sessionKey);
        return session?.availableCommands || [];
    }

    /**
     * Subscribe to command updates for a session
     * Returns an unsubscribe function
     */
    subscribeToCommandUpdates(threadId: string, providerId: string, callback: (commands: ACPAvailableCommand[]) => void): () => void {
        const sessionKey = this.getSessionKey(threadId, providerId);

        if (!this.commandUpdateListeners.has(sessionKey)) {
            this.commandUpdateListeners.set(sessionKey, new Set());
        }

        const listeners = this.commandUpdateListeners.get(sessionKey)!;
        listeners.add(callback);

        // Return unsubscribe function
        return () => {
            listeners.delete(callback);
            if (listeners.size === 0) {
                this.commandUpdateListeners.delete(sessionKey);
            }
        };
    }

    /**
     * Get session for accessing provider instance
     */
    /** Remember which Alma model id a session is running (see ACPSession.currentModelId). */
    setSessionModel(threadId: string, providerId: string, modelId: string): void {
        const session = this.sessions.get(this.getSessionKey(threadId, providerId));
        if (session) session.currentModelId = modelId;
    }

    /**
     * The session's initSession for a turn, failing at once with what went
     * wrong when the agent can't be spawned or exits before it is ready: the
     * SDK spawns it with stderr inherited and its connection waits on stdout,
     * so the turn waited forever (Discord: tovelo). Other init errors are the
     * caller's (the provider reconnects lazily in doStream).
     */
    async startSession(threadId: string, providerId: string): Promise<unknown> {
        const sessionKey = this.getSessionKey(threadId, providerId);
        const session = this.sessions.get(sessionKey);
        if (!session) throw new Error(`No ACP session for thread ${threadId}`);
        const config = session.config;
        const init = session.provider.initSession();
        const exit = watchAcpAgentExit(session.provider, config.agent?.command ?? config.command);
        try {
            return await Promise.race([init, exit.promise]);
        } catch (error) {
            if (!(error instanceof AcpAgentExitedError || error instanceof AcpAgentSpawnError)) throw error;
            init.catch(() => {});
            this.disposeSession(sessionKey, session);
            let launch: AgentLaunch | undefined;
            try {
                launch = agentLaunch(config);
            } catch {
                // Gone since the session started: the error below says enough.
            }
            const name = launch?.remote?.command ?? config.agent?.command ?? config.command;
            const hint =
                launch?.remote && error instanceof AcpAgentExitedError ? remoteAcpExitHint(error.exitCode, launch.remote.command, launch.remote.target) : undefined;
            const said =
                hint ??
                (launch
                    ? await acpStartupFailureText(error, {
                          command: launch.command,
                          args: launch.args,
                          env: buildAcpEnv(config.command, config.apiProviderEnv, config.args),
                          cwd: launch.spawnCwd ?? config.cwd,
                          stdinFirst: launch.stdinFirst,
                      })
                    : undefined);
            throw new AcpAgentStartError(said ? `"${name}" failed to start: ${said}` : error.message);
        } finally {
            exit.dispose();
        }
    }

    getSession(threadId: string, providerId: string): ACPSession | undefined {
        const sessionKey = this.getSessionKey(threadId, providerId);
        return this.sessions.get(sessionKey);
    }

    /**
     * Latest matching `usage_update.used` for the main thread's active session,
     * used by GET /context-usage while a turn is running (or when no stored
     * post-compaction usage exists) instead of falling back to character estimates.
     */
    getLiveContextUsage(threadId: string, providerId: string, modelId?: string): { used: number; inflight: boolean } | undefined {
        const session = this.sessions.get(this.getSessionKey(threadId, providerId));
        if (!session || session.threadId !== session.almaThreadId) return undefined;
        if (modelId && session.currentModelId && session.currentModelId !== modelId) return undefined;
        if (typeof session.liveContextUsed !== 'number' || session.liveContextUsed <= 0) return undefined;
        if (this.compactionMarkOf) {
            const currentMark = this.compactionMarkOf(threadId);
            if (currentMark === undefined || currentMark !== session.compactionMark) return undefined;
        }
        return { used: session.liveContextUsed, inflight: session.activePrompts > 0 };
    }

    /** Latest matching `usage_update.used` recorded during the session's most recent turn. */
    getTurnContextUsed(threadId: string, providerId: string): number | undefined {
        const session = this.sessions.get(this.getSessionKey(threadId, providerId));
        if (!session || session.threadId !== session.almaThreadId) return undefined;
        try {
            return getAcpTurnContextUsed(session.provider.languageModel());
        } catch {
            return undefined;
        }
    }

    /**
     * Send a soft ACP `session/cancel` to any active session for `threadId`
     * so a mid-turn steering message is folded promptly instead of waiting for
     * a long agent prompt to finish.
     */
    cancelForSteer(threadId: string): boolean {
        let cancelled = false;
        for (const session of this.sessions.values()) {
            const owner = session.config.requestThreadId || session.threadId;
            if (owner !== threadId && session.threadId !== threadId && session.almaThreadId !== threadId) continue;
            try {
                if (softCancelAcpPrompt(session.provider.languageModel())) cancelled = true;
            } catch {
                // Provider disconnected or not initialized yet.
            }
        }
        return cancelled;
    }

    /**
     * Get the target model ID for a linked provider (used by Codex ACP Responses API proxy)
     * Returns the model selected by the user in the chat UI
     */
    getTargetModelForLinkedProvider(linkedProviderId: string): string | undefined {
        return this.linkedProviderModelMap.get(linkedProviderId);
    }

    /** Models a request through the linked provider's Anthropic proxy may name directly. */
    getPassthroughModelsForLinkedProvider(linkedProviderId: string): string[] {
        return this.linkedProviderPassthroughModels.get(linkedProviderId) ?? [];
    }

    /**
     * Get the parent Task tool-call id for an ACP subagent tool call, if known.
     * Populated from `_meta.claudeCode.parentToolUseId` on subagent notifications
     * (see {@link acpToolParents}). Used by the stream layer to nest subagent tool
     * calls under their Task card.
     */
    getAcpToolParent(toolCallId: string): string | undefined {
        return this.acpToolParents.get(toolCallId);
    }

    /** The ACP (= Claude) session a subagent's Task tool call ran in, once one of its calls arrived. */
    getAcpTaskSession(taskToolCallId: string): string | undefined {
        return this.acpTaskSessions.get(taskToolCallId);
    }

    /**
     * Whether this Task tool call launched an ASYNC background agent
     * (`_meta.claudeCode.toolResponse.isAsync`). Used by the stream layer to tag
     * the part so the UI shows it as still running while the turn streams.
     */
    isAcpAsyncLaunch(toolCallId: string): boolean {
        return this.acpAsyncLaunches.has(toolCallId);
    }
}

// Export singleton instance
export const acpSessionManager = new ACPSessionManager();
