/**
 * Cron Job Service
 *
 * Manages scheduled jobs stored in JSON files (~/.config/alma/cron/).
 * Supports three schedule types: at (one-shot), every (interval), cron (cron expression).
 * Two execution modes: main session (inject into existing thread) and isolated (temp thread).
 */

import { app } from '../headless/electron-shim';
import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';
import { Cron } from 'croner';
import { databaseService } from '../database-sqlite';
import { getAssistantResponseText, getFinalResponseText, getRoutineCardParts } from '../assistantOutput';
import { WebSocket } from 'ws';
import { randomUUID } from 'crypto';
import { isQuietRunReply } from './heartbeatReply';
import { conversationFileNote, writeConversationFile } from '../conversationFile';
import { forgetIntervalPhase, observeIntervalPhase, validateNativeInterval } from './liveIntervalPhases';
import { routineReplyTo } from '../personal/replyTarget';
import { getProjectRunDefaults } from '../projectCard';
import type { ChatMessageReplyTo, ReasoningEffort } from '../database-schema';

export type ScheduleType = 'at' | 'every' | 'cron';
export type ExecutionMode = 'main' | 'isolated';
export type DeliveryPlatform = 'telegram' | 'discord' | 'weixin' | 'feishu' | 'lark' | PluginChannel;
/** A plugin's channel (#512): Go sends to it, as to DingTalk. */
type PluginChannel = `plugin:${string}`;

const DELIVERY_CHANNEL: Record<DeliveryPlatform, string> = { telegram: 'Telegram', discord: 'Discord', weixin: 'WeChat', feishu: 'Feishu', lark: 'Lark' };

export interface CronJobPayload {
    /** System event text injected as user message */
    systemEvent?: string;
    /** Agent turn prompt (for isolated mode) */
    agentTurn?: string;
    /** Model override */
    model?: string;
    /** Reasoning effort override for this job's runs */
    reasoningEffort?: ReasoningEffort | null;
    /** Thread ID for main session mode */
    threadId?: string;
    /** Conversation the job was created from (stamped by `alma cron add` from
     * ALMA_THREAD_ID). A link back for the time clues dialog, never a dispatch
     * target. */
    sourceThreadId?: string;
    /** Deliver result to an explicitly authorized external chat/channel ID */
    deliverTo?: string;
    /** The result goes to the personal agent, which decides whether and how
     * to tell the user, in place of deliverTo (`alma cron --via-agent`). */
    viaAgent?: boolean;
    /** Existing jobs default to Telegram; never infer the platform from the target ID. */
    deliveryPlatform?: DeliveryPlatform;
    /** Timezone for cron schedule, e.g. "Asia/Shanghai" */
    timezone?: string;
    /** Time limit for one run, in seconds. 0 = no limit; null/absent = the
     * global default (settings `cron.defaultTimeoutSeconds`, else 600). */
    timeoutSeconds?: number | null;
    /** The personal agent's own check-in routine (personalAgent.syncCheckIn). */
    personalCheckIn?: boolean;
    /** The in-flight message of the turn that ran `alma cron add` (ALMA_MESSAGE_ID); resolved to `replyTo` on create. */
    sourceMessageId?: string;
    /** The user message that asked for this routine; its results quote it (personal/replyTarget.ts). */
    replyTo?: ChatMessageReplyTo;
}

export interface CronJobRecord {
    id: string;
    name: string;
    scheduleType: ScheduleType;
    schedule: string; // cron expression, ISO date, or interval like "30m"
    executionMode: ExecutionMode;
    payload: CronJobPayload;
    enabled: boolean;
    createdAt: string;
    updatedAt: string;
    lastRunAt: string | null;
    lastRunResult: string | null;
    runCount: number;
}

export interface CronJobRunRecord {
    id: string;
    jobId: string;
    startedAt: string;
    completedAt: string | null;
    result: string | null;
    error: string | null;
    /** The conversation the run was written in (its own "⏰ Cron" thread, or the job's). */
    threadId?: string;
    /** The backend restarted mid-run; the run follows its thread's recovery turn (adoptRestartedRuns). */
    resumedAfterRestart?: boolean;
}

/** Recorded on a run whose backend restarted and whose turn was never resumed. */
export const RESTARTED_RUN_ERROR = 'Backend restarted before completion was verified';

// An isolated profile (ALMA_USER_DATA_DIR — dev/E2E instances) must own its
// cron state too: sharing ~/.config/alma/cron with the real app meant every
// dev instance loaded the user's jobs and fired them a second time.
// (Same dev-only gate as devUserDataOverride.ts.)
export interface CronRunObserver {
    /** A reason to skip this run (e.g. the daily budget), or null to run it. */
    beforeRun(job: { id: string; name: string }): string | null;
    onRunStart(job: { id: string; name: string }, runId: string, threadId: string): void;
    onRunEnd(
        job: { id: string; name: string; payload?: { threadId?: string } },
        runId: string,
        result: string | null,
        error: string | null,
        threadId?: string
    ): void;
    /** The main conversation, where a main-session job with no chat of its own posts. */
    mainThreadId?(): string | null;
}

export const CRON_DIR =
    !app.isPackaged && process.env.ALMA_USER_DATA_DIR ? path.join(process.env.ALMA_USER_DATA_DIR, 'cron') : path.join(os.homedir(), '.config', 'alma', 'cron');
const JOBS_FILE = path.join(CRON_DIR, 'jobs.json');
const RUNS_FILE = path.join(CRON_DIR, 'runs.json');

/**
 * Parse interval string like "30m", "2h", "1d" to milliseconds.
 */
function parseInterval(interval: string): number {
    const match = interval.match(/^(\d+)(s|m|h|d)$/);
    if (!match) throw new Error(`Invalid interval: ${interval}`);
    const value = parseInt(match[1]);
    const unit = match[2];
    switch (unit) {
        case 's':
            return value * 1000;
        case 'm':
            return value * 60 * 1000;
        case 'h':
            return value * 60 * 60 * 1000;
        case 'd':
            return value * 24 * 60 * 60 * 1000;
        default:
            throw new Error(`Unknown unit: ${unit}`);
    }
}

// Node clamps any timer delay above 2^31-1 ms (~24.86 days) to 1 ms, so a
// one-shot 25+ days out fired the moment it was created. Arm in chunks and
// re-derive the remaining delay from the absolute due time each hop, so long
// waits neither overflow nor drift.
const MAX_TIMER_DELAY_MS = 2_147_483_647;

function setLongTimeout(dueAt: number, callback: () => void): { clear: () => void } {
    let timer: ReturnType<typeof setTimeout> | null = null;
    const arm = () => {
        const remaining = dueAt - Date.now();
        if (remaining > MAX_TIMER_DELAY_MS) {
            timer = setTimeout(arm, MAX_TIMER_DELAY_MS);
            return;
        }
        timer = setTimeout(callback, Math.max(0, remaining));
    };
    arm();
    return {
        clear: () => {
            if (timer) clearTimeout(timer);
            timer = null;
        },
    };
}

export function getLocalTimezone(): string | undefined {
    try {
        return Intl.DateTimeFormat().resolvedOptions().timeZone || undefined;
    } catch {
        return undefined;
    }
}

function zoneAccepted(timezone: string): boolean {
    try {
        new Intl.DateTimeFormat('en-US', { timeZone: timezone }).format(new Date());
        return true;
    } catch {
        return false;
    }
}

/**
 * A job's timezone must be one this runtime can schedule in; the zone the
 * machine itself is in always is, as local time.
 */
export function validateCronTimezone(timezone: unknown): void {
    if (timezone === undefined || timezone === null || timezone === '') return;
    if (typeof timezone !== 'string' || (timezone !== getLocalTimezone() && !zoneAccepted(timezone.trim()))) {
        throw new Error(`Invalid timezone "${String(timezone)}": use an IANA name such as Asia/Shanghai or America/New_York`);
    }
}

function applyDefaultCronTimezone(scheduleType: ScheduleType, payload?: CronJobPayload): CronJobPayload {
    const nextPayload = payload ? { ...payload } : {};
    if (scheduleType === 'cron' && !nextPayload.timezone) {
        const timezone = getLocalTimezone();
        if (timezone) {
            nextPayload.timezone = timezone;
        }
    }
    return nextPayload;
}

/** A run via the personal agent tells the agent who reads its reply. */
const VIA_AGENT_NOTE =
    '[System: This is a scheduled task. Your final reply goes to the user\'s personal agent, not to the user: the agent decides whether and how to tell them. Report what you found plainly and completely, with the facts, numbers, names, dates and links it needs, and no meta-commentary. If there is NOTHING worth reporting, output EXACTLY "(no output)" and nothing else.]';

/** The job's external target. A job run via the personal agent has none: its
 * result goes to the agent, which decides whether and how to tell the user
 * (Discord: Aice). */
export function deliverTarget(payload?: CronJobPayload): string | undefined {
    return payload?.viaAgent ? undefined : payload?.deliverTo || undefined;
}

export const VALID_CRON_REASONING_EFFORTS: readonly ReasoningEffort[] = ['off', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'];
const VALID_CRON_REASONING_EFFORT_SET = new Set<string>(VALID_CRON_REASONING_EFFORTS);
const REASONING_EFFORT_ERR = `reasoningEffort must be one of ${VALID_CRON_REASONING_EFFORTS.join(', ')}`;

/** Validate payload.reasoningEffort: undefined/null/"" clears back to automatic. */
export function validateReasoningEffort(value: unknown): ReasoningEffort | null | undefined {
    if (value === undefined || value === null) return value;
    if (typeof value !== 'string') throw new Error(REASONING_EFFORT_ERR);
    const norm = value.trim().toLowerCase();
    if (norm === '') return null;
    if (!VALID_CRON_REASONING_EFFORT_SET.has(norm)) throw new Error(REASONING_EFFORT_ERR);
    return norm as ReasoningEffort;
}

/** Canonical valid reasoningEffort, or undefined (safe for hand-edited jobs.json). */
export function normalizeCronReasoningEffort(value: unknown): ReasoningEffort | undefined {
    if (typeof value !== 'string') return undefined;
    const norm = value.trim().toLowerCase();
    return VALID_CRON_REASONING_EFFORT_SET.has(norm) ? (norm as ReasoningEffort) : undefined;
}

function getDeliveryPlatform(payload?: CronJobPayload): DeliveryPlatform {
    const platform = payload?.deliveryPlatform;
    if (platform === undefined || platform === 'telegram') return 'telegram';
    if (platform === 'discord' || platform === 'weixin' || platform === 'feishu' || platform === 'lark') return platform;
    if (typeof platform === 'string' && platform.startsWith('plugin:')) return platform;
    throw new Error('deliveryPlatform must be telegram, discord, weixin, feishu or lark');
}

// ── Run time limit ──
//
// A run that outlives its limit is stopped and reported as failed. The limit
// is wall-clock on purpose: it is the user's budget for one run, and an agent
// that keeps streaming (a tool loop) is exactly what it has to bound. A run
// that is merely long is solved by raising the limit, per job or globally.
// Stream activity is tracked separately, to release a run whose generation
// already ended without its completion event (see evaluateActiveGeneration).
export const DEFAULT_CRON_TIMEOUT_SECONDS = 600;
export const MIN_CRON_TIMEOUT_SECONDS = 30;
// One day: a run blocks every later tick of its job, and the watchdog's
// precision (15 s) makes anything shorter than 30 s meaningless.
export const MAX_CRON_TIMEOUT_SECONDS = 24 * 60 * 60;
/** A run whose thread is no longer generating, with no stream activity for this long, lost its end event. */
export const ORPHANED_RUN_IDLE_MS = 5 * 60 * 1000;
const WATCHDOG_INTERVAL_MS = 15_000;
const WS_RECONNECT_DELAY_MS = 5_000;
const WS_ENSURE_TIMEOUT_MS = 10_000;

/** Validate a time limit from a job or setting. undefined/null pass through (= use the default). */
export function validateTimeoutSeconds(value: unknown, label = 'timeoutSeconds'): number | null | undefined {
    if (value === undefined || value === null) return value;
    if (typeof value !== 'number' || !Number.isInteger(value) || (value !== 0 && (value < MIN_CRON_TIMEOUT_SECONDS || value > MAX_CRON_TIMEOUT_SECONDS)))
        throw new Error(`${label} must be 0 (no limit) or a whole number of seconds from ${MIN_CRON_TIMEOUT_SECONDS} to ${MAX_CRON_TIMEOUT_SECONDS}`);
    return value;
}

/** The limit that applies to a run: the job's own, else the global setting, else 600 s. 0 = no limit. */
export function resolveTimeoutSeconds(
    payload: CronJobPayload | undefined,
    settings: { cron?: { defaultTimeoutSeconds?: unknown } } | null | undefined
): number {
    const own = payload?.timeoutSeconds;
    if (own !== undefined && own !== null) {
        try {
            return validateTimeoutSeconds(own) as number;
        } catch {
            // A hand-edited jobs.json must not disable the limit; fall through.
        }
    }
    const global = settings?.cron?.defaultTimeoutSeconds;
    if (global !== undefined && global !== null) {
        try {
            return validateTimeoutSeconds(global, 'cron.defaultTimeoutSeconds') as number;
        } catch {
            console.warn(`[CronService] Ignoring invalid cron.defaultTimeoutSeconds: ${JSON.stringify(global)}`);
        }
    }
    return DEFAULT_CRON_TIMEOUT_SECONDS;
}

export function formatSeconds(seconds: number): string {
    const s = Math.max(0, Math.round(seconds));
    if (s < 60) return `${s}s`;
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const rest = s % 60;
    return [h ? `${h}h` : '', m ? `${m}m` : '', rest ? `${rest}s` : ''].join('') || '0s';
}

export interface ActiveGeneration {
    threadId: string;
    jobId: string;
    startedAt: number;
    /** Last stream event (delta, message write, generation start) seen for this run's thread. */
    lastActivityAt: number;
    retryCount: number;
    runId?: string;
    attemptId?: string;
    settling?: boolean;
    /**
     * A main-session run works in a hidden side thread (threadId) and posts
     * only its reply, if it has one, into the conversation it belongs to.
     */
    deliverThreadId?: string;
    /**
     * Adopted at startup: the backend restarted mid-run, and startup recovery
     * resumes the run's thread with a turn of its own (source 'recovery').
     * That turn's end closes the run, as the cron turn's would have.
     */
    recovering?: boolean;
}

/** What a routine's reply carries into the conversation (metadata.personal). */
export interface RoutineReplyMeta {
    type: 'routine';
    jobId: string;
    runId?: string;
    title: string;
    /** The hidden thread the run worked in. */
    threadId: string;
    /** The personal agent's check-in: Alma texting first, shown as a plain message. */
    checkIn?: boolean;
}

/** The reply of a background run that has nothing to say (one rule, in heartbeatReply). */
export { isQuietRunReply };

/** Where conversations handed to background runs are written. */
export function conversationSnapshotDir(): string {
    return path.join(app.getPath('userData'), 'conversation-snapshots');
}

/** Over `max`, the first quarter and the last three, no surrogate pair cut in two. */
function clipMiddle(text: string, max: number): string {
    if (text.length <= max) return text;
    let head = Math.floor(max / 4);
    let tail = text.length - (max - head);
    if (/[\uD800-\uDBFF]/.test(text[head - 1])) head--;
    if (/[\uDC00-\uDFFF]/.test(text[tail])) tail++;
    return `${text.slice(0, head)} … ${text.slice(tail)}`;
}

/**
 * The last few things said in a conversation, for a run that works beside it.
 * A long one keeps its start and its end, where the question or the offer is;
 * the newest reply gets the most room.
 */
export function recentConversation(
    messages: Array<{ message: { role?: string; parts?: unknown } }>,
    max = 8,
    clipAt = 400,
    lastReplyAt = 1600
): string {
    const said: Array<{ role: string; text: string }> = [];
    for (const m of messages.slice(-24)) {
        const role = m.message?.role;
        if (role !== 'user' && role !== 'assistant') continue;
        const parts = Array.isArray(m.message.parts) ? m.message.parts : [];
        const text = parts
            .filter((p): p is { type: 'text'; text: string } => (p as { type?: string })?.type === 'text' && typeof (p as { text?: unknown }).text === 'string')
            .map(p => p.text)
            .join(' ')
            .replace(/\s+/g, ' ')
            .trim();
        // Earlier routine prompts are not the conversation.
        if (!text || /^\[System Event - CronJob /.test(text)) continue;
        said.push({ role, text });
    }
    const recent = said.slice(-max);
    const last = recent.map(s => s.role).lastIndexOf('assistant');
    return recent.map((s, i) => `${s.role}: ${clipMiddle(s.text, i === last ? lastReplyAt : clipAt)}`).join('\n');
}

export type StuckVerdict = { kind: 'timeout'; limitSeconds: number } | { kind: 'orphaned'; idleMs: number };

/**
 * Whether an active run must be ended now. A run over its limit is timed out
 * however busy it is. Without a limit (or below it), a run is only released
 * when the backend no longer generates in its thread AND nothing has streamed
 * for ORPHANED_RUN_IDLE_MS — a lost completion event, not a slow run.
 */
export function evaluateActiveGeneration(
    info: Pick<ActiveGeneration, 'startedAt' | 'lastActivityAt' | 'settling'>,
    opts: { now: number; limitSeconds: number; isThreadGenerating: () => boolean }
): StuckVerdict | null {
    if (info.settling) return null;
    if (opts.limitSeconds > 0 && opts.now - info.startedAt >= opts.limitSeconds * 1000) return { kind: 'timeout', limitSeconds: opts.limitSeconds };
    const idleMs = opts.now - (info.lastActivityAt ?? info.startedAt);
    if (idleMs >= ORPHANED_RUN_IDLE_MS && !opts.isThreadGenerating()) return { kind: 'orphaned', idleMs };
    return null;
}

/** The workspace a cron run's thread is created in. */
export function defaultCronWorkspaceId(): string | undefined {
    try {
        const settingsResult = databaseService.getSettings();
        if (settingsResult?.settingsData) {
            const settings = JSON.parse(settingsResult.settingsData);
            const id = settings?.general?.defaultWorkspaceId;
            if (id && databaseService.getWorkspaceById(id)) return id;
        }
        return databaseService.getOrCreateDefaultWorkspace().id;
    } catch {
        return undefined;
    }
}

/**
 * A main-session run's prompt (the routine, its instructions and the
 * conversation so far) and model. Null when the conversation is gone.
 */
export function prepareMainSession(
    job: CronJobRecord,
    threadId: string
): {
    thread: NonNullable<ReturnType<typeof databaseService.getThreadById>>;
    messageText: string;
    model: string | undefined;
    reasoningEffort: ReasoningEffort | undefined;
} | null {
    const thread = databaseService.getThreadById(threadId);
    if (!thread) return null;

    const rawMessage = job.payload.systemEvent || job.payload.agentTurn || `[CronJob: ${job.name}]`;
    let context = '';
    let contextFile: string | null = null;
    try {
        const messages = databaseService.getActivePathMessages(threadId);
        contextFile = writeConversationFile(conversationSnapshotDir(), threadId, messages);
        if (!contextFile) context = recentConversation(messages);
    } catch {
        /* context is a courtesy */
    }
    // The run works out of sight; only its reply reaches the conversation.
    const messageText = [
        rawMessage,
        '',
        job.payload.deliverTo
            ? `[System: This is your scheduled routine "${job.name}". Your ENTIRE response will be sent directly to ${getDeliveryPlatform(job.payload)} target ${job.payload.deliverTo}. Output ONLY the final content — no meta-commentary. If there is NOTHING to report, output EXACTLY "(no output)" and nothing else.]`
            : `[System: This is your scheduled routine "${job.name}", running quietly in the background; the user never sees this thread. Do what it asks, silently. Your final reply is posted into your conversation with the user as a message from you, so write exactly that message, in the conversation's language and voice — no meta-commentary, no mention of routines, cron or this thread. If there is nothing worth telling the user right now, reply EXACTLY "(no output)" and nothing else.]`,
        ...(contextFile ? ['', conversationFileNote(contextFile)] : context ? ['', 'The conversation so far (latest last), for context only:', context] : []),
    ].join('\n');

    // Resolve model for this thread
    const settingsRow2 = databaseService.getSettings();
    const settings2 = settingsRow2 ? JSON.parse(settingsRow2.settingsData) : {};
    const model = job.payload.model || thread.model || settings2?.chat?.defaultModel;
    const reasoningEffort = normalizeCronReasoningEffort(job.payload.reasoningEffort) ?? normalizeCronReasoningEffort(thread.reasoningEffort);
    return { thread, messageText, model, reasoningEffort };
}

export class CronService {
    private activeJobs = new Map<string, Cron | { clear: () => void }>();
    private port: number;
    private ws: WebSocket | null = null;
    private wsReconnectTimer: ReturnType<typeof setTimeout> | null = null;
    private sendToTelegram: ((chatId: string, text: string) => Promise<void>) | null = null;
    private sendToDiscord: ((channelId: string, text: string) => Promise<void>) | null = null;
    private sendToWeixin: ((userId: string, text: string) => Promise<void>) | null = null;
    /** Feishu and Lark: the chat id (oc_…) a bot of that brand can post to (Discord: _hyvex_a). */
    private sendToFeishu: ((chatId: string, text: string) => Promise<void>) | null = null;
    private sendToLark: ((chatId: string, text: string) => Promise<void>) | null = null;
    /** Posts a routine's reply into a conversation; null while that conversation is busy. */
    private postToThread: ((threadId: string, text: string, meta: RoutineReplyMeta, replyTo?: ChatMessageReplyTo, cards?: Record<string, unknown>[]) => string | null) | null = null;
    // Track active isolated generations: jobId -> threadId
    private activeIsolatedGenerations = new Map<string, ActiveGeneration>();
    private consumedOneShots = new Set<string>();
    private retryTimers = new Map<string, ReturnType<typeof setTimeout>>();
    private pendingMainDispatches = new Map<string, { threadId: string; runId: string; reserved: boolean }>();
    private stopped = false;
    private stuckGenerationCleanupTimer?: ReturnType<typeof setInterval>;

    // In-memory stores backed by JSON files
    private jobs: CronJobRecord[] = [];
    private runs: CronJobRunRecord[] = [];
    /** Watches runs for the personal agent (budget, the run list, reports). */
    private observer: CronRunObserver | null = null;
    /** Run id → the thread it ran in, until the run closes. */
    private runThreads = new Map<string, string>();

    constructor(
        port: number,
        private readonly onStateChanged?: () => void
    ) {
        this.port = port;
    }

    setObserver(observer: CronRunObserver | null): void {
        this.observer = observer;
    }

    private skipReason(job: CronJobRecord): string | null {
        try {
            return this.observer?.beforeRun(job) ?? null;
        } catch (error) {
            console.error('[CronService] Run observer failed:', error);
            return null;
        }
    }

    private observe(fn: (o: CronRunObserver) => void): void {
        if (!this.observer) return;
        try {
            fn(this.observer);
        } catch (error) {
            console.error('[CronService] Run observer failed:', error);
        }
    }

    private notifyStateChanged(): void {
        try {
            this.onStateChanged?.();
        } catch (error) {
            // A disconnected UI must never prevent persistence or scheduling.
            console.error('[CronService] State notification failed:', error);
        }
    }

    private getDefaultWorkspaceId(): string | undefined {
        return defaultCronWorkspaceId();
    }

    // ── JSON File Storage ──

    private ensureDir(): void {
        fs.mkdirSync(CRON_DIR, { recursive: true });
    }

    private jobsWriteChain: Promise<void> = Promise.resolve();
    private jobsPendingPayload: string | null = null;
    private jobsWriteScheduled = false;

    private saveJobsSync(): void {
        const payload = JSON.stringify(this.jobs, null, 2);
        let fsp: typeof fs.promises | undefined;
        if (process.env.ALMA_SYNC_CRON_WRITE !== '1') {
            try {
                fsp = fs.promises;
            } catch {
                fsp = undefined;
            }
        }
        if (!fsp || typeof fsp.writeFile !== 'function' || typeof fsp.rename !== 'function') {
            this.ensureDir();
            fs.writeFileSync(JOBS_FILE, payload, 'utf-8');
            this.notifyStateChanged();
            return;
        }
        const promises = fsp;
        this.jobsPendingPayload = payload;
        if (!this.jobsWriteScheduled) {
            this.jobsWriteScheduled = true;
            this.jobsWriteChain = this.jobsWriteChain.then(async () => {
                try {
                    while (this.jobsPendingPayload !== null) {
                        const data = this.jobsPendingPayload;
                        this.jobsPendingPayload = null;
                        const tmp = `${JOBS_FILE}.${process.pid}.tmp`;
                        try {
                            await promises.mkdir(CRON_DIR, { recursive: true });
                            await promises.writeFile(tmp, data, 'utf-8');
                            await promises.rename(tmp, JOBS_FILE);
                        } catch (err) {
                            console.error('[CronService] Failed to persist jobs.json:', err);
                        }
                    }
                } finally {
                    this.jobsWriteScheduled = false;
                }
            });
        }
        this.notifyStateChanged();
    }

    /**
     * Re-read jobs.json from disk so the in-memory array reflects external changes.
     * Called before every mutation to prevent overwriting jobs added by other processes.
     * Skipped while our own coalesced async write is pending/in-flight so stale disk
     * bytes cannot clobber newer in-memory mutations.
     */
    private reloadJobsFromFile(): void {
        if (this.jobsWriteScheduled || this.jobsPendingPayload !== null) return;
        if (fs.existsSync(JOBS_FILE)) {
            try {
                this.jobs = JSON.parse(fs.readFileSync(JOBS_FILE, 'utf-8'));
            } catch {
                console.error('[CronService] Failed to reload jobs.json, keeping in-memory state');
            }
        }
    }

    private runsWriteChain: Promise<void> = Promise.resolve();
    private runsPendingPayload: string | null = null;
    private runsWriteScheduled = false;

    private scheduleRunsWrite(payload: string): void {
        let fsp: typeof fs.promises | undefined;
        try {
            fsp = fs.promises;
        } catch {
            fsp = undefined;
        }
        if (!fsp || typeof fsp.writeFile !== 'function') {
            this.ensureDir();
            fs.writeFileSync(RUNS_FILE, payload, 'utf-8');
            return;
        }
        const promises = fsp;
        this.runsPendingPayload = payload;
        if (this.runsWriteScheduled) return;
        this.runsWriteScheduled = true;
        this.runsWriteChain = this.runsWriteChain
            .then(async () => {
                while (this.runsPendingPayload !== null) {
                    const data = this.runsPendingPayload;
                    this.runsPendingPayload = null;
                    const tmp = `${RUNS_FILE}.${process.pid}.tmp`;
                    try {
                        await promises.mkdir(CRON_DIR, { recursive: true });
                        await promises.writeFile(tmp, data, 'utf-8');
                        await promises.rename(tmp, RUNS_FILE);
                    } catch {
                        await promises.writeFile(RUNS_FILE, data, 'utf-8').catch(err => {
                            console.error('[CronService] Failed to persist runs.json:', err);
                        });
                    }
                }
            })
            .finally(() => {
                this.runsWriteScheduled = false;
                if (this.runsPendingPayload !== null) {
                    const pending = this.runsPendingPayload;
                    this.runsPendingPayload = null;
                    this.scheduleRunsWrite(pending);
                }
            });
    }

    private saveRunsSync(): void {
        // Limit to 100 runs per job
        const runsByJob = new Map<string, CronJobRunRecord[]>();
        for (const run of this.runs) {
            const arr = runsByJob.get(run.jobId) || [];
            arr.push(run);
            runsByJob.set(run.jobId, arr);
        }
        const trimmed: CronJobRunRecord[] = [];
        for (const [, arr] of runsByJob) {
            // Sort newest first, keep 100
            arr.sort((a, b) => (b.startedAt > a.startedAt ? 1 : -1));
            trimmed.push(...arr.slice(0, 100));
        }
        this.runs = trimmed;
        this.scheduleRunsWrite(JSON.stringify(this.runs, null, 2));
        this.notifyStateChanged();
    }

    /**
     * Load jobs and runs from JSON files. Migrates from SQLite on first run.
     */
    private loadFromFile(): void {
        this.ensureDir();

        if (fs.existsSync(JOBS_FILE)) {
            try {
                this.jobs = JSON.parse(fs.readFileSync(JOBS_FILE, 'utf-8'));
            } catch {
                console.error('[CronService] Failed to parse jobs.json, starting fresh');
                this.jobs = [];
            }
        } else {
            // One-time migration from SQLite
            this.jobs = this.migrateFromSqlite();
            this.saveJobsSync();
        }

        if (fs.existsSync(RUNS_FILE)) {
            try {
                this.runs = JSON.parse(fs.readFileSync(RUNS_FILE, 'utf-8'));
            } catch {
                console.error('[CronService] Failed to parse runs.json, starting fresh');
                this.runs = [];
            }
        } else {
            // Migrate runs from SQLite
            this.runs = this.migrateRunsFromSqlite();
            this.saveRunsSync();
        }

        if (this.adoptRestartedRuns()) this.saveRunsSync();
        console.log(`[CronService] Loaded ${this.jobs.length} jobs, ${this.runs.length} runs from JSON`);
    }

    /**
     * Runs left open by a backend that stopped mid-run. One that had started
     * its turn is kept open and follows its thread instead: startup recovery
     * resumes that thread (source 'recovery'), and the recovery turn's end
     * closes the run with its result, delivered as usual. The watchdog closes
     * it as restarted when no turn resumes. A run that never reached its
     * thread is closed as restarted at once. Returns whether runs changed.
     */
    private adoptRestartedRuns(): boolean {
        const now = new Date().toISOString();
        const startedAt = Date.now();
        let changed = false;
        // Newest first: a job has one run in flight, the rest are leftovers.
        for (const run of [...this.runs].reverse()) {
            if (run.completedAt) continue;
            changed = true;
            const job = this.jobs.find(j => j.id === run.jobId);
            const thread = run.threadId ? this.readThread(run.threadId) : null;
            if (!job || !thread || this.activeIsolatedGenerations.has(job.id)) {
                run.completedAt = now;
                run.error = RESTARTED_RUN_ERROR;
                continue;
            }
            run.resumedAfterRestart = true;
            const cronFor = (thread.metadata as { cronFor?: unknown } | undefined)?.cronFor;
            this.activeIsolatedGenerations.set(job.id, {
                threadId: run.threadId!,
                ...(typeof cronFor === 'string' && cronFor ? { deliverThreadId: cronFor } : {}),
                jobId: job.id,
                startedAt,
                lastActivityAt: startedAt,
                retryCount: 0,
                runId: run.id,
                recovering: true,
            });
            this.runThreads.set(run.id, run.threadId!);
            console.log(`[CronService] Run ${run.id} of job "${job.name}" was cut off by a restart; following its thread ${run.threadId} for the resumed turn`);
        }
        return changed;
    }

    private readThread(threadId: string): { metadata?: unknown } | null {
        try {
            return databaseService.getThreadById(threadId) ?? null;
        } catch {
            return null;
        }
    }

    /** Whether a generation event belongs to this run: its own cron turn, or the recovery turn of a run cut off by a restart. */
    private ownsGeneration(info: ActiveGeneration, data: { source?: unknown; cronRunId?: unknown; cronAttemptId?: unknown } | undefined): boolean {
        if (info.recovering) return data?.source === 'recovery';
        return data?.source === 'cron' && data?.cronRunId === info.runId && data?.cronAttemptId === info.attemptId;
    }

    private migrateFromSqlite(): CronJobRecord[] {
        try {
            const sqlite = databaseService.getSqlite();
            if (!sqlite) return [];

            // Check if table exists
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const tableCheck = sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='cron_jobs'").get() as any;
            if (!tableCheck) return [];

            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const rows = sqlite.prepare('SELECT * FROM cron_jobs ORDER BY created_at DESC').all() as any[];
            const migrated = rows.map(row => ({
                id: row.id,
                name: row.name,
                scheduleType: row.schedule_type as ScheduleType,
                schedule: row.schedule,
                executionMode: row.execution_mode as ExecutionMode,
                payload: JSON.parse(row.payload || '{}'),
                enabled: !!row.enabled,
                createdAt: row.created_at,
                updatedAt: row.updated_at,
                lastRunAt: row.last_run_at,
                lastRunResult: row.last_run_result,
                runCount: row.run_count || 0,
            }));
            if (migrated.length > 0) {
                console.log(`[CronService] Migrated ${migrated.length} jobs from SQLite`);
            }
            return migrated;
        } catch (err) {
            console.error('[CronService] SQLite migration failed:', err);
            return [];
        }
    }

    private migrateRunsFromSqlite(): CronJobRunRecord[] {
        try {
            const sqlite = databaseService.getSqlite();
            if (!sqlite) return [];

            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const tableCheck = sqlite.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name='cron_job_runs'").get() as any;
            if (!tableCheck) return [];

            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const rows = sqlite.prepare('SELECT * FROM cron_job_runs ORDER BY started_at DESC').all() as any[];
            const migrated = rows.map(row => ({
                id: row.id,
                jobId: row.job_id,
                startedAt: row.started_at,
                completedAt: row.completed_at,
                result: row.result,
                error: row.error,
            }));
            if (migrated.length > 0) {
                console.log(`[CronService] Migrated ${migrated.length} runs from SQLite`);
            }
            return migrated;
        } catch {
            return [];
        }
    }

    /**
     * Set callback for sending messages to Telegram.
     */
    setSendToTelegram(fn: (chatId: string, text: string) => Promise<void>): void {
        this.sendToTelegram = fn;
    }

    setSendToDiscord(fn: (channelId: string, text: string) => Promise<void>): void {
        this.sendToDiscord = fn;
    }

    setSendToWeixin(fn: (userId: string, text: string) => Promise<void>): void {
        this.sendToWeixin = fn;
    }

    setSendToFeishu(fn: (chatId: string, text: string) => Promise<void>): void {
        this.sendToFeishu = fn;
    }

    setSendToLark(fn: (chatId: string, text: string) => Promise<void>): void {
        this.sendToLark = fn;
    }

    private deliveryFn(platform: DeliveryPlatform): ((target: string, text: string) => Promise<void>) | null {
        switch (platform) {
            case 'discord':
                return this.sendToDiscord;
            case 'weixin':
                return this.sendToWeixin;
            case 'feishu':
                return this.sendToFeishu;
            case 'lark':
                return this.sendToLark;
            default:
                if (platform !== 'telegram') return null;
                return this.sendToTelegram;
        }
    }

    setPostToThread(fn: (threadId: string, text: string, meta: RoutineReplyMeta, replyTo?: ChatMessageReplyTo, cards?: Record<string, unknown>[]) => string | null): void {
        this.postToThread = fn;
    }

    /**
     * Start the cron service - load all enabled jobs and schedule them.
     */
    start(): void {
        this.stopped = false;
        this.loadFromFile();
        this.connectWebSocket();
        this.loadAndScheduleAll();

        // Safety net: periodically clean up stuck generations that block future cron runs
        this.stuckGenerationCleanupTimer = setInterval(() => this.cleanupStuckGenerations(), WATCHDOG_INTERVAL_MS);

        console.log('[CronService] Started');
    }

    /**
     * Stop the cron service.
     */
    stop(): void {
        this.stopped = true;
        for (const [jobId] of this.pendingMainDispatches) this.recordRun(jobId, null, 'Service stopped before dispatch');
        this.pendingMainDispatches.clear();
        for (const [id, job] of this.activeJobs) {
            forgetIntervalPhase(this, id);
            if (job instanceof Cron) {
                job.stop();
            } else {
                job.clear();
            }
        }
        this.activeJobs.clear();
        for (const timer of this.retryTimers.values()) clearTimeout(timer);
        this.retryTimers.clear();
        for (const [jobId] of this.activeIsolatedGenerations) this.recordRun(jobId, null, 'Service stopped before completion was verified');
        this.activeIsolatedGenerations.clear();

        if (this.wsReconnectTimer) {
            clearTimeout(this.wsReconnectTimer);
            this.wsReconnectTimer = null;
        }
        if (this.ws) {
            this.ws.close();
            this.ws = null;
        }

        if (this.stuckGenerationCleanupTimer) {
            clearInterval(this.stuckGenerationCleanupTimer);
            this.stuckGenerationCleanupTimer = undefined;
        }

        console.log('[CronService] Stopped');
    }

    /**
     * Watchdog: end runs that hit their time limit, and release runs whose
     * generation ended without a completion event. Either way the run is
     * recorded as failed and the job's delivery target is told — a run that
     * dies must never be silent (user report: killed at 600 s, nothing sent).
     */
    private cleanupStuckGenerations(now = Date.now()): void {
        this.reviveWebSocket();
        for (const [jobId, info] of [...this.activeIsolatedGenerations]) {
            const verdict = this.evaluateRun(info, now);
            if (verdict) this.endStuckRun(jobId, info, verdict, now);
        }
    }

    private readSettings(): { cron?: { defaultTimeoutSeconds?: unknown } } | null {
        try {
            const row = databaseService.getSettings();
            return row?.settingsData ? JSON.parse(row.settingsData) : null;
        } catch {
            return null;
        }
    }

    /** The time limit (seconds, 0 = none) that applies to a job's runs right now. */
    getJobTimeoutSeconds(job: Pick<CronJobRecord, 'payload'> | null): number {
        return resolveTimeoutSeconds(job?.payload, this.readSettings());
    }

    private evaluateRun(info: ActiveGeneration, now: number): StuckVerdict | null {
        // Resolved live, so raising a job's limit also extends its running run.
        return evaluateActiveGeneration(info, {
            now,
            limitSeconds: this.getJobTimeoutSeconds(this.getJob(info.jobId)),
            isThreadGenerating: () => {
                try {
                    return !!databaseService.getThreadById(info.threadId)?.isGenerating;
                } catch {
                    return true; // unknown: never release on a failed read
                }
            },
        });
    }

    private endStuckRun(jobId: string, info: ActiveGeneration, verdict: StuckVerdict, now: number): void {
        if (this.activeIsolatedGenerations.get(jobId) !== info || info.settling) return;
        const ageSeconds = (now - info.startedAt) / 1000;
        const idleSeconds = (now - info.lastActivityAt) / 1000;
        console.warn(
            `[CronService] Ending run of job "${jobId}" (${verdict.kind}; thread: ${info.threadId}, age: ${Math.round(ageSeconds)}s, idle: ${Math.round(idleSeconds)}s)`
        );
        // Stop first, scoped to this run's attempt so a later user turn in the
        // same thread is never aborted. Then free the slot for the next tick.
        this.stopOwnedGeneration(info);
        const retryTimer = this.retryTimers.get(jobId);
        if (retryTimer) clearTimeout(retryTimer);
        this.retryTimers.delete(jobId);
        this.activeIsolatedGenerations.delete(jobId);
        this.consumedOneShots.delete(jobId);

        const job = this.getJob(jobId);
        if (verdict.kind === 'timeout') {
            const limit = formatSeconds(verdict.limitSeconds);
            const error = `Timed out after ${limit} (time limit ${limit}; last activity ${formatSeconds(idleSeconds)} before) — generation stopped`;
            const notice = job
                ? `Timed out after ${limit} and was stopped, so there is no result this time. ` +
                  `To give it longer: alma cron update ${job.id.slice(0, 8)} --timeout 30m (or --timeout 0 for no limit).`
                : error;
            this.failRun(jobId, error, info.runId, notice);
        } else if (info.recovering) {
            this.failRun(jobId, RESTARTED_RUN_ERROR, info.runId, 'Alma restarted during this run, and the run was not resumed.');
        } else {
            this.failRun(
                jobId,
                `Generation ended without a completion event (no activity for ${formatSeconds(verdict.idleMs / 1000)}) — no result`,
                info.runId,
                'Its generation ended without producing a result.'
            );
        }
    }

    /**
     * Close a run as failed and tell the job's delivery target, through the
     * same channel that would have carried its result.
     */
    private failRun(jobId: string, error: string, runId?: string, notice?: string): void {
        const closedRunId = this.recordRun(jobId, null, error, runId);
        const job = this.getJob(jobId);
        if (job && closedRunId) void this.deliverFailureNotice(job, closedRunId, notice ?? error);
    }

    private async deliverFailureNotice(job: CronJobRecord, runId: string, reason: string): Promise<void> {
        const target = deliverTarget(job.payload);
        if (!target) {
            this.failureNoticeInThread(job, runId, reason);
            return;
        }
        let outcome: string;
        try {
            const platform = getDeliveryPlatform(job.payload);
            const deliver = this.deliveryFn(platform);
            if (!deliver) {
                outcome = `[Failure Notice Not Sent] ${DELIVERY_CHANNEL[platform] ?? platform} bot not configured or active`;
            } else {
                await deliver(target, `⚠️ Scheduled task "${job.name}" failed: ${reason}`);
                outcome = '[Failure Notice Sent]';
            }
        } catch (err) {
            outcome = `[Failure Notice Failed] ${err instanceof Error ? err.message : String(err)}`;
        }
        this.annotateRun(job.id, runId, outcome);
    }

    /**
     * A main-session job with no delivery target says it failed in the
     * conversation it works for, where its replies would have gone (one
     * try; a busy or deleted conversation gets none). Without it a main
     * job's failure was silent outside Settings (yetone/alma-releases#789).
     */
    private failureNoticeInThread(job: CronJobRecord, runId: string, reason: string): void {
        // Check in is an internal silent proactive routine: failures stay in
        // cron_runs rather than spamming error cards into Alma's personal chat.
        if (job.payload?.personalCheckIn) return;
        const threadId = job.payload?.threadId;
        const post = this.postToThread;
        if (job.executionMode !== 'main' || !threadId || !post || !databaseService.getThreadById(threadId)) return;
        const run = this.runs.find(r => r.id === runId);
        const meta: RoutineReplyMeta = { type: 'routine', jobId: job.id, runId, title: job.name, threadId: run?.threadId || threadId };
        let outcome: string;
        try {
            outcome = post(threadId, `⚠️ Scheduled task "${job.name}" failed: ${reason}`, meta)
                ? '[Failure Notice Sent]'
                : '[Failure Notice Not Sent] The conversation was busy';
        } catch (err) {
            outcome = `[Failure Notice Failed] ${err instanceof Error ? err.message : String(err)}`;
        }
        this.annotateRun(job.id, runId, outcome);
    }

    /** Append an outcome to a closed run's error (e.g. whether its failure notice arrived). */
    private annotateRun(jobId: string, runId: string, note: string): void {
        const run = this.runs.find(r => r.id === runId);
        if (!run) return;
        const before = run.error;
        run.error = before ? `${before} ${note}` : note;
        const job = this.jobs.find(j => j.id === jobId);
        if (job && before && job.lastRunResult === before) job.lastRunResult = run.error;
        try {
            this.saveJobsSync();
            this.saveRunsSync();
        } catch (err) {
            console.error('[CronService] Failed to record failure notice outcome:', err);
        }
    }

    private stopOwnedGeneration(info: { threadId: string; runId?: string; attemptId?: string; recovering?: boolean }): void {
        if (this.ws?.readyState === WebSocket.OPEN)
            this.ws.send(
                JSON.stringify({
                    type: 'stop_generation',
                    // A recovery turn carries no cron ids; the thread is the
                    // run's own hidden one, so the stop is not scoped.
                    data: info.recovering
                        ? { threadId: info.threadId }
                        : {
                              threadId: info.threadId,
                              expectedCronGeneration: { cronRunId: info.runId, cronAttemptId: info.attemptId },
                          },
                })
            );
    }

    /**
     * Connect WebSocket for triggering agent turns.
     *
     * Each socket's handlers act only while it is the current one, so a stale
     * socket closing late cannot schedule a reconnect over a live one.
     */
    private connectWebSocket(): void {
        const prev = this.ws;
        if (prev) {
            // close() is a no-op on a socket already CLOSING — the state a
            // socket the server dropped mid-frame can sit in without ever
            // emitting 'close' — so tear it down outright.
            try {
                prev.terminate();
            } catch {
                // already gone
            }
        }
        if (this.wsReconnectTimer) {
            clearTimeout(this.wsReconnectTimer);
            this.wsReconnectTimer = null;
        }

        const ws = new WebSocket(`ws://127.0.0.1:${this.port}/ws/threads`);
        this.ws = ws;

        ws.on('open', () => {
            if (this.ws === ws) console.log('[CronService] WebSocket connected');
        });

        ws.on('message', data => {
            if (this.ws !== ws) return;
            try {
                const msg = JSON.parse(data.toString());
                this.handleWsMessage(msg);
            } catch {
                // ignore
            }
        });

        ws.on('close', code => {
            if (this.stopped || this.ws !== ws) return;
            console.warn(`[CronService] WebSocket closed (${code}) — reconnecting`);
            this.scheduleReconnect();
        });

        // (ws's own message names a refused handshake's status, e.g. "Unexpected server response: 503")
        ws.on('error', error => {
            if (this.ws === ws) console.warn(`[CronService] WebSocket error: ${error.message}`);
        });
    }

    private scheduleReconnect(delayMs = WS_RECONNECT_DELAY_MS): void {
        if (this.stopped || this.wsReconnectTimer) return;
        this.wsReconnectTimer = setTimeout(() => {
            this.wsReconnectTimer = null;
            if (!this.stopped) this.connectWebSocket();
        }, delayMs);
    }

    /**
     * Reconnects a socket that is neither open nor opening and has no
     * reconnect pending. 'close' is what normally schedules that, and it is
     * not guaranteed: a socket the server terminated while a large frame was
     * half-read can stay CLOSING for good, which left every later run failing
     * with "WebSocket not connected" until Alma restarted.
     */
    private reviveWebSocket(): void {
        if (this.stopped || this.wsReconnectTimer) return;
        const state = this.ws?.readyState;
        if (state === WebSocket.OPEN || state === WebSocket.CONNECTING) return;
        if (this.ws) console.warn(`[CronService] WebSocket stuck in state ${state} — reconnecting`);
        this.connectWebSocket();
    }

    /** The open socket, reconnecting first when it is down; null if it does not open in time. */
    private async ensureWebSocket(timeoutMs = WS_ENSURE_TIMEOUT_MS): Promise<WebSocket | null> {
        if (this.ws?.readyState === WebSocket.OPEN) return this.ws;
        if (this.stopped) return null;
        if (this.ws?.readyState !== WebSocket.CONNECTING) this.connectWebSocket();
        const ws = this.ws;
        if (!ws) return null;
        if ((ws.readyState as number) === WebSocket.OPEN) return ws;
        await new Promise<void>(resolve => {
            const done = () => {
                clearTimeout(timer);
                ws.off('open', done);
                ws.off('close', done);
                resolve();
            };
            const timer = setTimeout(done, timeoutMs);
            ws.once('open', done);
            ws.once('close', done);
        });
        return this.ws === ws && ws.readyState === WebSocket.OPEN ? ws : null;
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private handleWsMessage(msg: { type: string; data: any }): void {
        if (msg.type === 'message_delta' || msg.type === 'message_added' || msg.type === 'message_updated' || msg.type === 'thread_generating') {
            // Progress of a run's thread: what tells a lost completion event
            // apart from a long tool call (see evaluateActiveGeneration).
            if (msg.type === 'thread_generating' && msg.data?.isGenerating !== true) return;
            const threadId = msg.type === 'thread_generating' ? msg.data?.id : msg.data?.threadId;
            if (!threadId) return;
            for (const info of this.activeIsolatedGenerations.values()) if (info.threadId === threadId) info.lastActivityAt = Date.now();
            return;
        }
        if (msg.type === 'generation_completed') {
            // Check if this is an isolated cron job generation
            for (const [, info] of this.activeIsolatedGenerations) {
                if (info.threadId === msg.data?.threadId) {
                    if (info.settling) return;
                    if (!this.ownsGeneration(info, msg.data)) continue;
                    // This is a terminal, run-correlated event, not a generic
                    // flag transition. A new user turn may already be running.
                    // Delivery/DB flush is asynchronous too. Keep ownership until
                    // the receipt is persisted, and ignore duplicate end events.
                    info.settling = true;
                    void this.handleIsolatedJobResponse(info.jobId, info.threadId, msg.data?.assistantMessageId).finally(() => {
                        if (this.activeIsolatedGenerations.get(info.jobId) === info) {
                            this.activeIsolatedGenerations.delete(info.jobId);
                            this.consumedOneShots.delete(info.jobId);
                        }
                    });
                    break;
                }
            }
        } else if (msg.type === 'generation_error') {
            // Handle generation errors for isolated cron jobs — clean up temp threads
            for (const [, info] of this.activeIsolatedGenerations) {
                if (info.threadId === msg.data?.threadId) {
                    if (info.settling) return;
                    if (!this.ownsGeneration(info, msg.data)) continue;
                    info.settling = true;
                    const errorMsg = msg.data?.error || msg.data?.message || 'Unknown generation error';
                    console.error(`[CronService] Generation error for job "${info.jobId}": ${errorMsg}`);

                    if (info.recovering) {
                        // The resumed turn failed: that is the run's outcome.
                        this.failRun(info.jobId, `Resumed after a restart, then failed: ${errorMsg}`, info.runId);
                        this.activeIsolatedGenerations.delete(info.jobId);
                        this.consumedOneShots.delete(info.jobId);
                    } else if (info.retryCount < 3) {
                        const delayMs = (info.retryCount + 1) * 5000;
                        console.log(`[CronService] Retrying job "${info.jobId}" in ${delayMs}ms (attempt ${info.retryCount + 1}/3)...`);
                        const timer = setTimeout(() => {
                            this.retryTimers.delete(info.jobId);
                            if (this.activeIsolatedGenerations.get(info.jobId) !== info) return;
                            const job = this.getJob(info.jobId);
                            if (job && (job.enabled || this.consumedOneShots.has(job.id))) {
                                const retry =
                                    job.executionMode === 'main'
                                        ? this.executeMainSession(job, info.retryCount + 1)
                                        : this.executeIsolated(job, info.retryCount + 1);
                                retry.catch(err => {
                                    console.error(`[CronService] Failed to start retry for job "${info.jobId}":`, err);
                                    this.failRun(info.jobId, `Retry could not start: ${err instanceof Error ? err.message : String(err)}`, info.runId);
                                    this.activeIsolatedGenerations.delete(info.jobId);
                                    this.consumedOneShots.delete(info.jobId);
                                });
                            } else {
                                this.recordRun(info.jobId, null, 'Job disabled before retry');
                                this.activeIsolatedGenerations.delete(info.jobId);
                                this.consumedOneShots.delete(info.jobId);
                            }
                        }, delayMs);
                        this.retryTimers.set(info.jobId, timer);
                    } else {
                        console.error(`[CronService] Job "${info.jobId}" failed permanently after ${info.retryCount} retries.`);
                        this.failRun(info.jobId, `[Failed after ${info.retryCount} retries] ${errorMsg}`, info.runId);
                        this.activeIsolatedGenerations.delete(info.jobId);
                        this.consumedOneShots.delete(info.jobId);
                    }

                    // Keep error threads too for debugging/diary review
                    break;
                }
            }
        }
    }

    /**
     * Handle completion of an isolated cron job generation.
     */
    private async handleIsolatedJobResponse(jobId: string, threadId: string, assistantMessageId?: string): Promise<void> {
        const active = this.activeIsolatedGenerations.get(jobId);
        const stillCurrent = () => !!this.getJob(jobId) && !!active && this.activeIsolatedGenerations.get(jobId) === active;
        if (!stillCurrent() || active?.threadId !== threadId) return;
        try {
            const job = this.getJob(jobId);
            if (!job) return;

            // The end event is emitted AFTER the final message is persisted.
            // Capture that exact row before awaiting delivery. Never scan old
            // replies or poll/reset the flag of a subsequent user generation.
            const response = assistantMessageId ? databaseService.getMessageById(assistantMessageId) : null;
            if (!response || response.threadId !== threadId || response.message.role !== 'assistant') {
                this.failRun(jobId, 'Completed generation has no persisted assistant result', active?.runId);
                return;
            }
            // AttemptCompletion carries the final answer for models that end the
            // turn through it; reading only text parts dropped those reminders.
            const responseText = getAssistantResponseText(response.message);
            // A main-session run that only worked through tools has nothing to
            // say: that is a quiet success, not a failure to report. A reply
            // with no parts at all is still a broken generation.
            const parts = Array.isArray(response.message.parts) ? response.message.parts : [];
            // The cards the run drew go to its conversation with the text.
            const cards = active?.deliverThreadId ? getRoutineCardParts(response.message) : [];
            if (!responseText && active?.deliverThreadId && parts.length > 0) {
                await this.deliverToThread(job, active, '', stillCurrent, cards);
                return;
            }
            if (!responseText) {
                this.failRun(jobId, 'Generation completed without a text result', active?.runId);
                return;
            }

            // Only an explicit platform selects Discord. Legacy targets remain
            // Telegram; the numeric ID format cannot distinguish these channels.
            const platform = getDeliveryPlatform(job.payload);
            const deliver = this.deliveryFn(platform);
            const target = deliverTarget(job.payload);
            console.log(`[CronService] Delivery check: platform=${platform}, hasTarget=${!!target}, hasSendFn=${!!deliver}`);
            if (target || active?.deliverThreadId) {
                // Deliver what the turn finally said after its last tool call,
                // falling back to the full response when nothing follows it.
                const deliveryText = getFinalResponseText(response.message) || responseText;
                if (target && deliver) {
                    // The job prompt defines a sentinel (matched whole, in any
                    // language/punctuation the model writes it). Natural-language
                    // substring guessing also suppressed real reminders containing
                    // words such as "无需" or "skip".
                    const shouldSkip = isQuietRunReply(deliveryText);
                    if (shouldSkip) {
                        console.log(`[CronService] Skipping delivery — response indicates nothing to report: ${deliveryText.substring(0, 80)}`);
                        this.recordRun(jobId, deliveryText, '[Delivery Skipped] Nothing to report');
                    } else {
                        try {
                            // The channel adapter handles message-size limits and
                            // must reject unless every chunk has a real receipt.
                            await deliver(target, deliveryText);
                            if (!stillCurrent()) return;
                            console.log(`[CronService] Delivered to ${target}`);
                            this.recordRun(jobId, deliveryText, '[Delivery Success]');
                        } catch (deliveryErr) {
                            if (!stillCurrent()) return;
                            const errMsg = deliveryErr instanceof Error ? deliveryErr.message : String(deliveryErr);
                            console.error(`[CronService] Delivery failed to ${target}:`, errMsg);
                            this.recordRun(jobId, deliveryText, `[Delivery Failed] ${errMsg}`);
                        }
                    }
                } else if (target) {
                    // A deliver-to target with no way to reach it is a failed
                    // delivery, not a plain success (the run history is the only
                    // place the user can learn why nothing arrived).
                    const channel = DELIVERY_CHANNEL[platform] ?? platform;
                    console.error(`[CronService] ${channel} delivery is unavailable — result not delivered`);
                    this.recordRun(jobId, deliveryText, `[Delivery Failed] ${channel} bot not configured or active (Settings → ${channel})`);
                } else if (active?.deliverThreadId) {
                    // A message in the conversation is what she finally says, not
                    // her narration between tool calls.
                    await this.deliverToThread(job, active, deliveryText, stillCurrent, cards);
                }
            } else {
                this.recordRun(jobId, responseText || '(no output)', null);
            }

            // Keep cron threads for daily diary review (marked with isCron metadata, hidden from sidebar)
            // Old cron threads can be cleaned up during daily diary/memory maintenance
            console.log(`[CronService] Keeping cron thread ${threadId} for diary review`);
        } catch (err) {
            if (!stillCurrent()) return;
            console.error(`[CronService] Failed to handle isolated job response for ${jobId}:`, err);
            this.failRun(jobId, `Failed to finalize response: ${String(err)}`, active?.runId);
        }
    }

    /**
     * A main-session run's reply, posted into its conversation once that
     * conversation is free. Nothing to say means nothing is posted.
     */
    private async deliverToThread(
        job: CronJobRecord,
        active: ActiveGeneration,
        text: string,
        stillCurrent: () => boolean,
        cards: Record<string, unknown>[] = []
    ): Promise<void> {
        // A run that drew a card and said nothing (or "nothing to report")
        // still has the card to show.
        if (isQuietRunReply(text) && cards.length === 0) {
            this.recordRun(job.id, text, '[Delivery Skipped] Nothing to report');
            return;
        }
        const body = isQuietRunReply(text) ? '' : text;
        const post = this.postToThread;
        if (!post) {
            this.recordRun(job.id, text, '[Delivery Failed] The conversation is not reachable');
            return;
        }
        const meta: RoutineReplyMeta = {
            type: 'routine',
            jobId: job.id,
            runId: active.runId,
            title: job.name,
            threadId: active.threadId,
            ...(job.payload.personalCheckIn ? { checkIn: true } : {}),
        };
        const deadline = Date.now() + 10 * 60_000;
        for (;;) {
            if (!stillCurrent()) return;
            if (!databaseService.getThreadById(active.deliverThreadId!)) {
                this.recordRun(job.id, text, '[Delivery Failed] The conversation was deleted');
                return;
            }
            // Never cut into a turn the user is having: wait for it to end.
            // The quote of the message that asked for this routine (none for a check-in).
            const replyTo = routineReplyTo(job.payload, active.deliverThreadId!);
            const id = cards.length
                ? post(active.deliverThreadId!, body, meta, replyTo, cards)
                : replyTo
                  ? post(active.deliverThreadId!, body, meta, replyTo)
                  : post(active.deliverThreadId!, body, meta);
            if (id) {
                this.recordRun(job.id, text, '[Delivery Success]');
                return;
            }
            if (Date.now() >= deadline) {
                this.recordRun(job.id, text, '[Delivery Failed] The conversation stayed busy');
                return;
            }
            await new Promise(resolve => setTimeout(resolve, 2000));
        }
    }

    /**
     * Load all enabled jobs and schedule them.
     */
    private loadAndScheduleAll(): void {
        const jobs = this.listJobs();
        let updated = false;
        for (const job of jobs) {
            const nextPayload = applyDefaultCronTimezone(job.scheduleType, job.payload);
            if (JSON.stringify(nextPayload) !== JSON.stringify(job.payload)) {
                job.payload = nextPayload;
                updated = true;
            }
            if (job.enabled) {
                this.scheduleJob(job);
            }
        }
        if (updated) {
            this.saveJobsSync();
        }
        console.log(`[CronService] Loaded ${jobs.filter(j => j.enabled).length}/${jobs.length} jobs`);
    }

    /**
     * Schedule a single job.
     */
    private scheduleJob(job: CronJobRecord): void {
        // Clear existing schedule
        this.unscheduleJob(job.id);

        try {
            switch (job.scheduleType) {
                case 'at': {
                    let dueAt: number;
                    // Normalize: schedule can be string or object { at: "..." }
                    const atStr =
                        typeof job.schedule === 'string' ? job.schedule : ((job.schedule as Record<string, unknown>)?.at as string) || String(job.schedule);
                    // Support relative time strings like "20m", "2h", "1d"
                    if (/^\d+(s|m|h|d)$/.test(atStr)) {
                        dueAt = Date.parse(job.createdAt) + parseInterval(atStr);
                    } else {
                        dueAt = new Date(atStr).getTime();
                        if (isNaN(dueAt)) {
                            console.error(`[CronService] Invalid schedule for at job "${job.name}": ${job.schedule}`);
                            return;
                        }
                    }
                    if (dueAt - Date.now() <= 0) {
                        // If already ran before, skip — don't re-execute stale one-shots
                        if (job.lastRunAt) {
                            console.log(`[CronService] One-shot job "${job.name}" already ran at ${job.lastRunAt}, auto-disabling`);
                            this.toggleJob(job.id, false);
                            return;
                        }
                        console.log(`[CronService] One-shot job "${job.name}" is in the past, executing now`);
                        void this.executeOneShot(job);
                        return;
                    }
                    const timer = setLongTimeout(dueAt, async () => {
                        try {
                            await this.executeOneShot(job);
                        } catch (err) {
                            console.error(`[CronService] One-shot job "${job.name}" error:`, err);
                        }
                        // Consumed jobs remain disabled, with their run receipt.
                        // Dispatch is NOT completion: removing here aborts the LLM.
                    });
                    this.activeJobs.set(job.id, timer);
                    console.log(`[CronService] Scheduled one-shot "${job.name}" at ${job.schedule}`);
                    break;
                }
                case 'every': {
                    // Normalize: schedule can be string "5m" or object { every: "5m" }
                    const everyStr = typeof job.schedule === 'string' ? job.schedule : ((job.schedule as Record<string, unknown>)?.every as string);
                    if (!everyStr || typeof everyStr !== 'string') {
                        console.error(`[CronService] Invalid schedule for every job "${job.name}":`, job.schedule);
                        return;
                    }
                    const intervalMs = parseInterval(everyStr);
                    observeIntervalPhase(this, job.id, everyStr, intervalMs);
                    let isRunning = false;
                    const interval = setInterval(async () => {
                        observeIntervalPhase(this, job.id, everyStr, intervalMs);
                        this.notifyStateChanged();
                        if (isRunning) {
                            console.warn(`[CronService] Interval job "${job.name}" is still running, skipping tick.`);
                            return;
                        }
                        isRunning = true;
                        try {
                            await this.executeJob(job);
                        } catch (err) {
                            console.error(`[CronService] Interval job "${job.name}" error:`, err);
                        } finally {
                            isRunning = false;
                        }
                    }, intervalMs);
                    this.activeJobs.set(job.id, { clear: () => clearInterval(interval) });
                    console.log(`[CronService] Scheduled interval "${job.name}" every ${job.schedule}`);
                    break;
                }
                case 'cron': {
                    // Normalize: schedule can be string or object { cron: "..." }
                    const cronStr =
                        typeof job.schedule === 'string' ? job.schedule : ((job.schedule as Record<string, unknown>)?.cron as string) || String(job.schedule);

                    const options: Record<string, unknown> = { protect: true };
                    if (job.payload.timezone) {
                        options.timezone = job.payload.timezone;
                    }

                    const run = async () => {
                        try {
                            await this.executeJob(job);
                        } catch (err) {
                            console.error(`[CronService] Cron job "${job.name}" error:`, err);
                        }
                    };
                    let cronJob: Cron;
                    try {
                        cronJob = new Cron(cronStr, options, run);
                    } catch (err) {
                        // The runtime's Intl refused the zone the machine is in
                        // (Windows, "Invalid time zone specified: Asia/Shanghai";
                        // Discord: Asty): that zone is local time, so the job runs
                        // on local time instead of never.
                        if (!options.timezone || options.timezone !== getLocalTimezone()) throw err;
                        console.warn(`[CronService] Timezone ${String(options.timezone)} refused for "${job.name}"; scheduling on local time:`, err);
                        delete options.timezone;
                        cronJob = new Cron(cronStr, options, run);
                    }
                    this.activeJobs.set(job.id, cronJob);
                    console.log(
                        `[CronService] Scheduled cron "${job.name}" with pattern ${cronStr}${job.payload.timezone ? ` (TZ: ${job.payload.timezone})` : ''}`
                    );
                    break;
                }
            }
        } catch (err) {
            console.error(`[CronService] Failed to schedule job "${job.name}":`, err);
        }
    }

    /**
     * Unschedule a job.
     */
    private unscheduleJob(id: string): void {
        forgetIntervalPhase(this, id);
        const existing = this.activeJobs.get(id);
        if (existing) {
            if (existing instanceof Cron) {
                existing.stop();
            } else {
                existing.clear();
            }
            this.activeJobs.delete(id);
        }
    }

    private async executeOneShot(job: CronJobRecord): Promise<void> {
        // Persist consumption before dispatch so restarting cannot fire it twice.
        // Disabling the schedule must not cancel this execution or its retries.
        this.consumedOneShots.add(job.id);
        this.toggleJob(job.id, false);
        try {
            await this.executeJob(job);
        } catch (error) {
            this.failRun(job.id, error instanceof Error ? error.message : String(error), this.activeIsolatedGenerations.get(job.id)?.runId);
            this.activeIsolatedGenerations.delete(job.id);
            this.pendingMainDispatches.delete(job.id);
        } finally {
            if (!this.activeIsolatedGenerations.has(job.id)) this.consumedOneShots.delete(job.id);
        }
    }

    /**
     * Execute a job.
     */
    private async executeJob(job: CronJobRecord): Promise<void> {
        // Skip if this job already has an active generation in progress —
        // unless that run is over its time limit or lost its end event, which
        // the watchdog would end on its next pass anyway.
        const activeGen = this.activeIsolatedGenerations.get(job.id);
        if (activeGen) {
            const now = Date.now();
            const verdict = this.evaluateRun(activeGen, now);
            if (!verdict) {
                console.log(`[CronService] Job "${job.name}" is still running (${Math.round((now - activeGen.startedAt) / 1000)}s), skipping this tick`);
                return;
            }
            this.endStuckRun(job.id, activeGen, verdict, now);
        }

        const skip = this.skipReason(job);
        if (skip) {
            console.log(`[CronService] Job "${job.name}" skipped: ${skip}`);
            this.recordRun(job.id, null, `[Skipped] ${skip}`);
            return;
        }

        console.log(`[CronService] Executing job "${job.name}" (${job.executionMode})`);

        try {
            if (job.executionMode === 'main') {
                await this.executeMainSession(job);
            } else {
                await this.executeIsolated(job);
            }
        } catch (err) {
            const errorMsg = err instanceof Error ? err.message : String(err);
            console.error(`[CronService] Job "${job.name}" failed:`, errorMsg);
            const active = this.activeIsolatedGenerations.get(job.id);
            this.failRun(job.id, errorMsg, active?.runId);
            if (active && !active.settling) this.activeIsolatedGenerations.delete(job.id);
        }
    }

    /**
     * Execute in main session mode - inject into existing thread.
     */
    private async executeMainSession(job: CronJobRecord, retryCount = 0): Promise<void> {
        let threadId = job.payload.threadId;
        // A job with no chat of its own follows the main conversation
        // (Discord: humorce), else the heartbeat thread.
        if (!threadId) {
            try {
                threadId = this.observer?.mainThreadId?.() || undefined;
            } catch {
                /* ignore */
            }
        }
        if (!threadId) {
            try {
                const settingsRow = databaseService.getSettings();
                const settings = settingsRow ? JSON.parse(settingsRow.settingsData) : {};
                threadId = settings?.heartbeat?.threadId;
            } catch {
                /* ignore */
            }
        }
        if (!threadId) {
            throw new Error('No threadId specified for main session execution and no heartbeat thread found');
        }

        const prepared = prepareMainSession(job, threadId);
        if (!prepared) {
            throw new Error(`Thread ${threadId} not found`);
        }
        const { thread, messageText, model, reasoningEffort } = prepared;
        if (!model) {
            throw new Error('No model configured for main session cron job');
        }

        // A scheduled turn must not be steered into an unrelated user turn:
        // its result/receipt needs its own run correlation. Queue without ever
        // stopping or force-resetting the user's generation.
        const runId = await this.waitForMainDispatch(job.id, threadId, retryCount);
        if (!runId) return;
        const socket = await this.ensureWebSocket();
        if (!socket) {
            this.pendingMainDispatches.delete(job.id);
            this.failRun(job.id, 'Backend disconnected before dispatch', runId);
            this.activeIsolatedGenerations.delete(job.id);
            this.consumedOneShots.delete(job.id);
            return;
        }
        const workspaceId = thread.workspaceId || this.getDefaultWorkspaceId();
        const threadEffort = reasoningEffort ?? normalizeCronReasoningEffort(getProjectRunDefaults(workspaceId)?.reasoningEffort);
        const side = databaseService.createThread(`⏰ Cron: ${job.name}`, model, workspaceId, undefined, undefined, threadEffort);
        databaseService.updateThread(side.id, { metadata: { isCron: true, cronFor: threadId } });
        const startedAt = Date.now();
        this.activeIsolatedGenerations.set(job.id, {
            threadId: side.id,
            deliverThreadId: threadId,
            jobId: job.id,
            startedAt,
            lastActivityAt: startedAt,
            retryCount,
            runId,
            attemptId: randomUUID(),
        });
        this.pendingMainDispatches.delete(job.id);
        this.runThreads.set(runId, side.id);
        this.setRunThread(runId, side.id);
        this.observe(o => o.onRunStart(job, runId, side.id));

        socket.send(
            JSON.stringify({
                type: 'generate_response',
                data: {
                    threadId: side.id,
                    model,
                    ...(reasoningEffort ? { reasoningEffort } : {}),
                    userMessage: {
                        role: 'user',
                        parts: [{ type: 'text', text: messageText }],
                    },
                    source: 'cron',
                    userMessageMetadata: {
                        sentAtTimeZone: getLocalTimezone(),
                        cronRunId: this.activeIsolatedGenerations.get(job.id)?.runId,
                        cronAttemptId: this.activeIsolatedGenerations.get(job.id)?.attemptId,
                    },
                },
            })
        );

        console.log(`[CronService] Main session job "${job.name}" running in side thread ${side.id} for ${threadId} with model ${model}`);
        // The run was opened at trigger time; the response handler closes it.
    }

    private async waitForMainDispatch(jobId: string, threadId: string, retryCount: number): Promise<string | null> {
        const runId = (retryCount > 0 ? this.activeIsolatedGenerations.get(jobId)?.runId : undefined) || this.startRun(jobId);
        const pending = { threadId, runId, reserved: false };
        this.pendingMainDispatches.set(jobId, pending);
        const deadline = Date.now() + 180_000;
        while (Date.now() < deadline) {
            if (this.pendingMainDispatches.get(jobId) !== pending || !this.getJob(jobId) || this.stopped) return null;
            if (!databaseService.getThreadById(threadId)) break;
            // The run works in its own side thread, so neither the user's
            // turn nor another routine for this conversation has to finish
            // first; only its reply waits for the conversation to be idle
            // (deliverToThread). Waiting here made a routine fail
            // whenever it shared a slot with a long one.
            if (this.ws?.readyState === WebSocket.OPEN) {
                pending.reserved = true;
                return runId;
            }
            await new Promise(resolve => setTimeout(resolve, 1000));
        }
        if (this.pendingMainDispatches.get(jobId) === pending) {
            this.pendingMainDispatches.delete(jobId);
            this.failRun(jobId, 'Timed out waiting for a connected backend', runId);
            this.activeIsolatedGenerations.delete(jobId);
            this.consumedOneShots.delete(jobId);
        }
        return null;
    }

    /**
     * Execute in isolated mode - create temp thread, run, deliver result.
     */
    private async executeIsolated(job: CronJobRecord, retryCount = 0): Promise<void> {
        const socket = await this.ensureWebSocket();
        if (!socket) {
            throw new Error('WebSocket not connected');
        }

        const settingsRow = databaseService.getSettings();
        const settings = settingsRow ? JSON.parse(settingsRow.settingsData) : {};
        const model = job.payload.model || settings?.chat?.defaultModel;

        if (!model) {
            throw new Error('No model configured');
        }

        // Create temporary thread with default workspace
        const workspaceId = this.getDefaultWorkspaceId();
        const reasoningEffort = normalizeCronReasoningEffort(job.payload.reasoningEffort);
        const threadEffort = reasoningEffort ?? normalizeCronReasoningEffort(getProjectRunDefaults(workspaceId)?.reasoningEffort);
        const thread = databaseService.createThread(
            `⏰ Cron: ${job.name}${retryCount > 0 ? ` (Retry ${retryCount})` : ''}`,
            model,
            workspaceId,
            undefined,
            undefined,
            threadEffort
        );
        const threadId = thread.id;

        // Mark as cron thread so it's hidden from sidebar
        databaseService.updateThread(threadId, { metadata: { isCron: true } });

        // Track for response handling
        const runId = retryCount > 0 ? this.activeIsolatedGenerations.get(job.id)?.runId : undefined;
        const startedAt = Date.now();
        this.activeIsolatedGenerations.set(job.id, {
            threadId,
            jobId: job.id,
            startedAt,
            lastActivityAt: startedAt,
            retryCount,
            runId: runId ?? this.startRun(job.id),
            attemptId: randomUUID(),
        });
        const openRunId = this.activeIsolatedGenerations.get(job.id)!.runId!;
        this.runThreads.set(openRunId, threadId);
        this.setRunThread(openRunId, threadId);
        this.observe(o => o.onRunStart(job, openRunId, threadId));

        const rawMessage = job.payload.agentTurn || job.payload.systemEvent || `[CronJob: ${job.name}]`;
        const messageText = job.payload.viaAgent
            ? `${rawMessage}\n\n${VIA_AGENT_NOTE}`
            : job.payload.deliverTo
              ? `${rawMessage}\n\n[System: This is a cron job. Your ENTIRE response will be sent directly to ${getDeliveryPlatform(job.payload)} target ${job.payload.deliverTo}. Output ONLY the final content — no meta-commentary, no "行", no "我去做了", no explanation of what you're doing. If you need to run commands, do so silently and output only the result. If there is NOTHING to report (e.g., no new version found, no updates), output EXACTLY "(no output)" and nothing else — do NOT explain why there is nothing to report.]`
              : rawMessage;

        socket.send(
            JSON.stringify({
                type: 'generate_response',
                data: {
                    threadId,
                    model,
                    ...(reasoningEffort ? { reasoningEffort } : {}),
                    userMessage: {
                        role: 'user',
                        parts: [{ type: 'text', text: messageText }],
                    },
                    source: 'cron',
                    userMessageMetadata: {
                        sentAtTimeZone: getLocalTimezone(),
                        cronRunId: this.activeIsolatedGenerations.get(job.id)?.runId,
                        cronAttemptId: this.activeIsolatedGenerations.get(job.id)?.attemptId,
                    },
                },
            })
        );

        console.log(`[CronService] Isolated job "${job.name}" triggered in thread ${threadId}`);
    }

    /**
     * Open a run record at trigger time. Returns the run id; recordRun()
     * closes it with the outcome.
     */
    private startRun(jobId: string): string {
        const id = randomUUID();
        this.runs.push({ id, jobId, startedAt: new Date().toISOString(), completedAt: null, result: null, error: null });
        try {
            this.saveRunsSync();
        } catch (err) {
            console.error('[CronService] Failed to persist run start:', err);
        }
        return id;
    }

    /** Names the conversation a run is written in, so its history can open it. */
    private setRunThread(runId: string | undefined, threadId: string): void {
        const run = runId ? this.runs.find(r => r.id === runId) : undefined;
        if (!run || run.threadId === threadId) return;
        run.threadId = threadId;
        try {
            this.saveRunsSync();
        } catch (err) {
            console.error('[CronService] Failed to persist run thread:', err);
        }
    }

    /**
     * Record a job run.
     */
    private recordRun(jobId: string, result: string | null, error: string | null, runId?: string): string | null {
        const now = new Date().toISOString();
        let closedId: string | null = null;

        try {
            // Two-phase lifecycle: startRun() opened a record when the job was
            // triggered (startedAt = trigger time, completedAt = null, so
            // `alma cron history` shows it as RUNNING); here we close it. The
            // old single-shot record wrote the same completion timestamp into
            // both fields, so queue time and real duration were unrecoverable
            // and the run was invisible until it finished (user report).
            // A known run id closes exactly that run: a late failure must never
            // close a newer run of the same job, nor reopen a closed one.
            const open = runId
                ? this.runs.find(r => r.id === runId && r.completedAt === null)
                : [...this.runs].reverse().find(r => r.jobId === jobId && r.completedAt === null);
            if (open) {
                open.completedAt = now;
                open.result = result;
                open.error = error;
                closedId = open.id;
            } else if (runId && this.runs.some(r => r.id === runId)) {
                return null;
            } else {
                // No open record (e.g. cleanup after a restart): fall back to a
                // single-shot record so the outcome is never lost.
                closedId = randomUUID();
                this.runs.push({
                    id: closedId,
                    jobId,
                    startedAt: now,
                    completedAt: now,
                    result,
                    error,
                });
            }

            // Update job stats
            const job = this.jobs.find(j => j.id === jobId);
            if (job) {
                job.lastRunAt = now;
                const rawResult = error || result || 'ok';
                // Cap lastRunResult to prevent context explosion when it's persisted to jobs.json
                const MAX_RESULT_LENGTH = 4000;
                job.lastRunResult = rawResult.length > MAX_RESULT_LENGTH ? rawResult.substring(0, MAX_RESULT_LENGTH) + '... (truncated)' : rawResult;
                job.runCount += 1;
                job.updatedAt = now;
            }

            this.saveJobsSync();
            this.saveRunsSync();
        } catch (err) {
            console.error('[CronService] Failed to record run:', err);
        }
        if (closedId) {
            const runThread = this.runThreads.get(closedId);
            this.runThreads.delete(closedId);
            const job = this.jobs.find(j => j.id === jobId) ?? { id: jobId, name: 'Routine', payload: {} };
            this.observe(o => o.onRunEnd(job, closedId!, result, error, runThread));
        }
        return closedId;
    }

    // ── CRUD Operations ──

    /**
     * List all cron jobs.
     */
    listJobs(): CronJobRecord[] {
        this.reloadJobsFromFile();
        return [...this.jobs];
    }

    /**
     * Get a single job by ID.
     */
    getJob(id: string): CronJobRecord | null {
        return this.jobs.find(j => j.id === id) || null;
    }

    /**
     * Add a new cron job.
     */
    addJob(opts: {
        name: string;
        scheduleType: ScheduleType;
        schedule: string;
        executionMode?: ExecutionMode;
        payload?: CronJobPayload;
        enabled?: boolean;
    }): CronJobRecord {
        getDeliveryPlatform(opts.payload);
        validateTimeoutSeconds(opts.payload?.timeoutSeconds);
        const normalizedEffort = validateReasoningEffort(opts.payload?.reasoningEffort);
        validateCronTimezone(opts.payload?.timezone);
        if (opts.scheduleType === 'every') validateNativeInterval(parseInterval(opts.schedule));
        this.reloadJobsFromFile();
        const id = randomUUID();
        const now = new Date().toISOString();

        const nextPayload = applyDefaultCronTimezone(opts.scheduleType, opts.payload);
        if (opts.payload && typeof opts.payload === 'object' && 'reasoningEffort' in opts.payload) {
            if (normalizedEffort) nextPayload.reasoningEffort = normalizedEffort;
            else delete nextPayload.reasoningEffort;
        }

        const job: CronJobRecord = {
            id,
            name: opts.name,
            scheduleType: opts.scheduleType,
            schedule:
                opts.scheduleType === 'at' && /^\d+(s|m|h|d)$/.test(opts.schedule)
                    ? new Date(Date.now() + parseInterval(opts.schedule)).toISOString()
                    : opts.schedule,
            executionMode: opts.executionMode || 'isolated',
            payload: nextPayload,
            enabled: opts.enabled !== false,
            createdAt: now,
            updatedAt: now,
            lastRunAt: null,
            lastRunResult: null,
            runCount: 0,
        };

        this.jobs.push(job);
        this.saveJobsSync();

        // Schedule if enabled
        if (job.enabled) {
            this.scheduleJob(job);
        }

        return job;
    }

    /**
     * Remove a cron job.
     */
    removeJob(id: string): boolean {
        this.reloadJobsFromFile();
        this.unscheduleJob(id);
        const retryTimer = this.retryTimers.get(id);
        if (retryTimer) clearTimeout(retryTimer);
        this.retryTimers.delete(id);
        this.consumedOneShots.delete(id);
        this.pendingMainDispatches.delete(id);

        // Cancel any in-progress isolated generation for this job
        const activeGen = this.activeIsolatedGenerations.get(id);
        if (activeGen) {
            // Send stop_generation to abort the running generation
            if (!activeGen.settling && this.ws && this.ws.readyState === WebSocket.OPEN) {
                this.stopOwnedGeneration(activeGen);
                console.log(`[CronService] Stopped active generation for deleted job "${id}" (thread: ${activeGen.threadId})`);
            }
            this.activeIsolatedGenerations.delete(id);
        }

        const idx = this.jobs.findIndex(j => j.id === id);
        if (idx === -1) return false;

        this.jobs.splice(idx, 1);
        // Run history is a receipt of work that actually happened — it survives
        // the job's removal (user report: deleting a job made its completed
        // runs vanish, indistinguishable from "never ran"). An in-flight run is
        // closed as aborted rather than left open forever.
        for (const run of this.runs) {
            if (run.jobId === id && run.completedAt === null) {
                run.completedAt = new Date().toISOString();
                run.error = 'Job removed while running';
            }
        }

        this.saveJobsSync();
        this.saveRunsSync();
        return true;
    }

    /**
     * Enable/disable a job.
     */
    updateJob(id: string, patch: Partial<CronJobRecord>): CronJobRecord | null {
        this.reloadJobsFromFile();
        const job = this.jobs.find(j => j.id === id);
        if (!job) return null;
        getDeliveryPlatform({ ...job.payload, ...patch.payload });
        if (patch.payload && 'timeoutSeconds' in patch.payload) validateTimeoutSeconds(patch.payload.timeoutSeconds);
        const hasEffortPatch = Boolean(patch.payload && 'reasoningEffort' in patch.payload);
        const normalizedEffort = hasEffortPatch ? validateReasoningEffort(patch.payload?.reasoningEffort) : undefined;
        if (patch.payload && 'timezone' in patch.payload) validateCronTimezone(patch.payload.timezone);

        // Update allowed fields
        if ((patch.scheduleType ?? job.scheduleType) === 'every') validateNativeInterval(parseInterval(patch.schedule ?? job.schedule));
        if (patch.name !== undefined) job.name = patch.name;
        if (patch.schedule !== undefined) job.schedule = patch.schedule;
        if (patch.scheduleType !== undefined) job.scheduleType = patch.scheduleType;
        if (patch.schedule !== undefined && job.scheduleType === 'at' && /^\d+(s|m|h|d)$/.test(job.schedule)) {
            job.schedule = new Date(Date.now() + parseInterval(job.schedule)).toISOString();
        }
        if (patch.executionMode !== undefined) job.executionMode = patch.executionMode;
        if (patch.enabled !== undefined) job.enabled = patch.enabled;
        if (patch.payload !== undefined) {
            // Deep merge payload; timeoutSeconds: null and reasoningEffort: null/"" clear back to automatic.
            job.payload = { ...job.payload, ...patch.payload };
            if (job.payload.timeoutSeconds === null) delete job.payload.timeoutSeconds;
            if (hasEffortPatch) {
                if (normalizedEffort) job.payload.reasoningEffort = normalizedEffort;
                else delete job.payload.reasoningEffort;
            }
        }
        job.payload = applyDefaultCronTimezone(job.scheduleType, job.payload);
        job.updatedAt = new Date().toISOString();
        this.saveJobsSync();

        // Reschedule
        this.unscheduleJob(id);
        if (job.enabled) {
            this.scheduleJob(job);
        }

        return job;
    }

    toggleJob(id: string, enabled: boolean): CronJobRecord | null {
        this.reloadJobsFromFile();
        const job = this.jobs.find(j => j.id === id);
        if (!job) return null;

        job.enabled = enabled;
        job.updatedAt = new Date().toISOString();
        this.saveJobsSync();

        if (enabled) {
            this.scheduleJob(job);
        } else {
            this.unscheduleJob(id);
        }

        return job;
    }

    /**
     * Run a job immediately (regardless of schedule).
     */
    async runJobNow(id: string): Promise<void> {
        const job = this.getJob(id);
        if (!job) throw new Error(`Job ${id} not found`);
        // A run started by hand is held like a one-shot's last run: a paused
        // job's schedule being off must not cancel its retries — the first
        // "Cannot connect to API" ended it with "Job disabled before retry"
        // (Discord: pseudoyu).
        const held = !job.enabled && !this.consumedOneShots.has(id);
        if (held) this.consumedOneShots.add(id);
        try {
            await this.executeJob(job);
        } finally {
            if (held && !this.activeIsolatedGenerations.has(id)) this.consumedOneShots.delete(id);
        }
    }

    /**
     * Get run history for a job.
     */
    getJobRuns(jobId: string, limit = 20): CronJobRunRecord[] {
        return this.runs
            .filter(r => r.jobId === jobId)
            .sort((a, b) => (b.startedAt > a.startedAt ? 1 : -1))
            .slice(0, limit);
    }
}
