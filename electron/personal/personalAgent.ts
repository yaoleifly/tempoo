/**
 * The personal agent: the user's main conversation and everything that runs
 * in the background on its behalf.
 *
 *   1. Results come back: a routine, a dispatched job or a routed message
 *      that finishes posts a short conclusion into the main conversation,
 *      linked to the run's own thread.
 *   2. Dispatch: the main conversation hands a big job to a work thread
 *      (`alma personal dispatch`) and keeps only its conclusion.
 *   3. Routing: an external message (new mail, `alma personal inbound`) is
 *      triaged for the main conversation: ignore it, tell the user (and
 *      whether to interrupt them), or hand it to a new or existing thread.
 *   4. Governance: background runs follow the user's rules (allow / ask /
 *      never per kind of action), stop at a daily budget, and every run is
 *      listed in one place (`/api/personal/runs`).
 *
 * The decisions are in policy.ts; this file keeps state and talks to the
 * server through the narrow PersonalHost interface. State that is not a
 * setting (runs, approvals, spend, routes) lives in a JSON file next to the
 * cron store, so it is shared by nothing else and survives restarts.
 */

import { conversationFileNote } from '../conversationFile';
import type { PersonalAgentApi } from './goBridge';
import { DONE_MEANS, stopBrief, type HerdrTaskStop } from '../herdr/watch';
import type { ChatMessageReplyTo } from '../database-schema';
import { routineReplyTo, type ReplyTargetOptions } from './replyTarget';
import { VALID_REASONING_EFFORTS, normalizeReasoningEffort } from './reasoningEffort';
import { isQuietRunReply } from '../services/heartbeatReply';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { randomUUID } from 'crypto';
import {
    type ActionCategory,
    type InboundMessage,
    type PersonalSettings,
    type TriageCandidate,
    type TriageDecision,
    CATEGORY_LABELS,
    backgroundRulesText,
    buildRoutineDigestPrompt,
    buildTriagePrompt,
    classifyToolCall,
    codingCommandKind,
    codingWorkBlockText,
    DIRECT_CODING_MARKER,
    clip,
    conclusionOf,
    decide,
    reportOf,
    describeToolCall,
    escapeMarkdown,
    summarizeToolCall,
    fallbackTriage,
    inboundKey,
    isBackgroundSource,
    isCommitment,
    localDay,
    commitmentPrompt,
    mainThreadContextText,
    normalizePersonalSettings,
    overBudget,
    parseSideReply,
    parseTriage,
    sideReplyPrompt,
    type SideReply,
    stringField,
    systemReminder,
    WRITTEN_BY_ALMA,
    triageMemoryQuery,
    routineDigestMemoryQuery,
    turnEndFailure,
} from './policy';

export type RunKind = 'routine' | 'dispatch' | 'inbound';
export type RunStatus = 'running' | 'waiting' | 'done' | 'failed' | 'skipped';

export interface BackgroundRun {
    id: string;
    kind: RunKind;
    title: string;
    status: RunStatus;
    /** The thread the work happens in (absent for an ignored message or a skipped routine). */
    threadId?: string;
    /** Turn source used to start / resume the run. */
    source: string;
    startedAt: string;
    completedAt?: string;
    summary?: string;
    error?: string;
    /** A routine run via the agent: told in the agent's words, whatever Report results says. */
    viaAgent?: boolean;
    costUsd: number;
    jobId?: string;
    cronRunId?: string;
    /** Inbound only: where it came from and what triage decided. */
    inbound?: { source: string; from?: string; subject?: string; action: string; interrupt: boolean; reason: string };
    /** An approval resumed this run: its next completion is ours to report. */
    resumed?: boolean;
    /** Stopped from the main conversation (`alma personal stop`): nothing of it is reported. */
    stopped?: boolean;
    /** The report message in the main conversation, once posted. */
    reportMessageId?: string;
    /** Whether the run's report reached the main conversation (`delivered`), is waiting (`queued`), or was skipped (`skipped`). */
    reportStatus?: 'queued' | 'delivered' | 'skipped';
    /** Why a finished run did not post a report (`quiet`, `report_results_off`, `no_main_thread`, `suppressed`). */
    reportSkipReason?: string;
    /** Tool calls the run has made so far. */
    steps?: number;
    /** Dispatch only: the source conversation, exported for the run to read (`<snapshots>/<thread>-<run>.md`). */
    contextFile?: string;
    /** The latest thing it did, and the latest milestone it reported (`alma personal progress`). */
    lastStep?: string;
    milestone?: string;
    milestoneAt?: string;
    /** Milestones told to the user so far, and when the last one was. */
    told?: number;
    toldAt?: number;
    /**
     * The user message that asked for this run (dispatch: the message being
     * answered; routine: the one that set it up). Snapshot taken when the run
     * starts; every message about the run quotes it (replyTarget.ts).
     */
    replyTo?: ChatMessageReplyTo;
    /** A follow-up on a herdr chat: the chat it is about, so a client can open it rather than this run's thread. */
    herdr?: HerdrChatRef;
}

/** A herdr chat (pane) a run or notice is about. */
export interface HerdrChatRef {
    paneId: string;
    workspaceId?: string;
}

export type ApprovalStatus = 'pending' | 'approved' | 'denied' | 'expired';

export interface Approval {
    id: string;
    runId?: string;
    threadId: string;
    category: ActionCategory;
    action: string;
    /** One line for the card (summarizeToolCall); absent on requests from before it. */
    summary?: string;
    status: ApprovalStatus;
    createdAt: string;
    decidedAt?: string;
    messageId?: string;
}

interface Grant {
    threadId: string;
    category: ActionCategory;
    expiresAt: number;
}

interface PendingNotice {
    text: string;
    meta: PersonalNoticeMeta;
    push?: { title: string; body: string };
    /** Called with the posted message id. */
    onPosted?: string; // 'run:<id>' | 'approval:<id>'
    /** The user message this notice answers (results of work they asked for). */
    replyTo?: ChatMessageReplyTo;
}

interface State {
    settings?: Partial<PersonalSettings>;
    runs: BackgroundRun[];
    approvals: Approval[];
    spend: Record<string, number>;
    routes: Record<string, string>;
    grants: Grant[];
    queue: PendingNotice[];
    /** The "Check in" routine this agent keeps for the main conversation. */
    checkInJobId?: string;
    /** Conversations that were the main one before, oldest first: a new main conversation keeps the old ones reachable. */
    pastMain?: PastMain[];
}

/** A conversation that was the main one until `until`. */
export interface PastMain {
    threadId: string;
    until: string;
}

/** A past main conversation as GET /api/personal/past lists it. */
export interface PastMainThread extends PastMain {
    title: string;
}

/** How many past main conversations are remembered. */
const MAX_PAST_MAIN = 50;

/** Stored on a report / approval message so clients can draw it as a card. */
export interface PersonalNoticeMeta {
    /** `message`: just something Alma says (an ack, a milestone); no card, no buttons. */
    type: 'report' | 'approval' | 'inbound' | 'progress' | 'message';
    runId?: string;
    kind?: RunKind;
    /** The routine a `routine` run's report came from. */
    jobId?: string;
    status?: string;
    threadId?: string;
    title?: string;
    approvalId?: string;
    category?: ActionCategory;
    /** An approval's whole held call; the card shows a one-line summary and opens this on tap. */
    action?: string;
    /** The herdr chat behind the message: the phone's session chip opens it directly. */
    herdrPaneId?: string;
    herdrWorkspaceId?: string;
}

/** The notice fields naming the herdr chat a run follows up on. */
function herdrMeta(ref: HerdrChatRef | undefined): Pick<PersonalNoticeMeta, 'herdrPaneId' | 'herdrWorkspaceId'> {
    if (!ref?.paneId) return {};
    return { herdrPaneId: ref.paneId, ...(ref.workspaceId ? { herdrWorkspaceId: ref.workspaceId } : {}) };
}

/** Thread metadata fields the personal agent reads. */
export interface ThreadMeta {
    title?: string;
    isCron?: boolean;
    personalRun?: unknown;
    [key: string]: unknown;
}

/** The fields of a generation_completed / generation_error broadcast used here. */
export interface ThreadEventData {
    threadId: string;
    source?: string;
    /** The last step's raw finish reason (generation_completed). */
    turnEndReason?: string;
    model?: string;
    providerId?: string;
    usage?: Record<string, number | undefined>;
    assistantMessageId?: string;
    error?: unknown;
    message?: unknown;
}

export interface PersonalHost {
    threadExists(threadId: string): boolean;
    threadMetadata(threadId: string): ThreadMeta | null;
    threadModel(threadId: string): string | null;
    defaultModel(): string | null;
    isGenerating(threadId: string): boolean;
    /** Whether startup recovery has claimed this thread and will resume it after boot delay. */
    isRecovering?(threadId: string): boolean;
    /**
     * Append an assistant notice; null when the thread is mid-turn (try later).
     * noticeId (Go's queued-notice key, the same on every retry): a notice
     * already saved under it answers its id again instead of a second copy.
     */
    postNotice(threadId: string, text: string, meta: PersonalNoticeMeta, replyTo?: ChatMessageReplyTo, noticeId?: string): string | null;
    updateNoticeMeta(messageId: string, meta: PersonalNoticeMeta): void;
    createThread(title: string, model: string, metadata: Record<string, unknown>): string;
    /** Start a turn (or fold into the running one). */
    startTurn(
        threadId: string,
        model: string,
        text: string,
        source: string,
        metadata?: Record<string, unknown>,
        reasoningEffort?: string
    ): Promise<void>;
    messageText(messageId: string): string | null;
    /** Whether the stored reply ended through AttemptCompletion with a result. */
    endedOnCompletion?(messageId: string): boolean;
    /** Abort the thread's running turn, as the Stop button does. */
    stopGeneration?(threadId: string): void;
    pushPhone(threadId: string, title: string, body: string): void;
    costOf(model: string, usage: Record<string, number | undefined>): number;
    /** A quick completion from the tool model, or from `model` when given. */
    smallText(system: string, prompt: string, model?: string): Promise<string | null>;
    recentThreads(): TriageCandidate[];
    /** What memory holds about `query` (Settings → Memory), [] when memory is off or finds nothing. */
    relatedMemories?(query: string): Promise<string[]>;
    broadcast(type: string, data: unknown): void;
    /** The user's latest words in a thread (to answer in their language). */
    recentUserText?(threadId: string): string | null;
    /** Settings → General → Language (`zh`, `en`, `auto`…), null when unread. */
    uiLanguage?(): string | null;
    /** The user message a message in `threadId` answers (replyTarget.ts), or null. */
    replyTarget?(threadId: string, opts: ReplyTargetOptions): ChatMessageReplyTo | null;
    /** Mark an existing message as a reply (metadata.replyTo). */
    setReplyTo?(messageId: string, replyTo: ChatMessageReplyTo): void;
    /** The earlier reply on `threadId`'s active path that `messageId` repeats (replyTarget.ts repeatedReply), or null. */
    repeatOf?(threadId: string, messageId: string): string | null;
    /** Mark `messageId` as a repeat of `ofId` (metadata.personalDuplicateOf): the clients hide it. */
    hideRepeat?(messageId: string, ofId: string): void;
    /**
     * Exports a conversation (credentials masked) to a file named `name`
     * in the snapshot directory and returns its path; null when empty or
     * the write fails.
     */
    conversationFile?(threadId: string, name: string): string | null;
    /**
     * Whether herdr answers on this Mac. When it doesn't (never installed,
     * deleted, not running), coding work is not routed to it: the agent does
     * it itself. Unset = available.
     */
    herdrAvailable?(): boolean;
    /**
     * Put `emoji` on a user message as Alma's "on it" ack, only when it has
     * no reaction yet (messageReactions.ts ackReactions), stored and synced
     * to every client. True when it was written.
     */
    ackMessage?(messageId: string, emoji: string): boolean;
    /**
     * A finished reply in the main conversation: the host reads it out into
     * a voice capsule (metadata.voice) when the user's settings want one —
     * always for an answer to a voice message. Fire and forget.
     */
    voiceReply?(threadId: string, assistantMessageId: string): void;
}

type CheckInPatch = { threadId?: string; systemEvent?: string };

/** What the agent needs of the cron service to keep its check-in routine. */
export interface CheckInCron {
    listJobs(): { id: string; enabled: boolean; payload?: { personalCheckIn?: boolean; threadId?: string; systemEvent?: string } }[];
    addJob(opts: {
        name: string;
        scheduleType: 'cron';
        schedule: string;
        executionMode: 'main';
        payload: { systemEvent: string; threadId: string; personalCheckIn: boolean };
        enabled: boolean;
    }): { id: string };
    /** Payload fields given are merged into the job's. */
    updateJob(id: string, patch: { payload: CheckInPatch }): unknown;
    removeJob(id: string): boolean;
}

/**
 * The same service owned by another process (the Go server): every call is a
 * round trip. Check-in syncs are chained, one at a time, in call order.
 */
export type AsyncCheckInCron = { [K in keyof CheckInCron]: (...args: Parameters<CheckInCron[K]>) => Promise<ReturnType<CheckInCron[K]>> };

type CheckInStep =
    | { op: 'listJobs' }
    | { op: 'addJob'; opts: Parameters<CheckInCron['addJob']>[0] }
    | { op: 'updateJob'; id: string; patch: { payload: CheckInPatch } }
    | { op: 'removeJob'; id: string };

/** A follow-up turn that makes Alma keep a promise she just made. */
export const FOLLOWUP_SOURCE = 'personal-followup';
export const FOLLOWUP_TEXT =
    '[System: Your last message told the user you would do something. Do it now with your tools (or dispatch it with `alma personal dispatch` if it is a long job). Do not send another message about what you are going to do. When it is done, text the user in a sentence or two what you did or found. If it is already done, or it is already under way and waiting on something (a job you handed off, CI, a build), do not start it again and do not restate your last message: reply exactly "(no output)".]';

/** When Alma looks around and decides whether to text first. */
export const CHECK_IN_SCHEDULE = '30 9,13,17,21 * * *';
const CHECK_IN_CALENDAR =
    "- their calendar, reminders or anything else you can check that matters today. A calendar event is today's only when today is between its startDay and endDay; a date range you ask for includes its last day.";
export const CHECK_IN_PROMPT = [
    "Check in on the user the way a close friend who also handles things for them would. Look at what's going on before deciding:",
    '- the conversation above: anything you promised to follow up on, a plan or deadline they mentioned, something they were worried about;',
    '- `alma personal runs` for background work that finished, failed or is waiting for them;',
    CHECK_IN_CALENDAR,
    'If there is something genuinely worth saying — a reminder at the right moment, a follow-up on what they told you, a heads-up, a result — text them about it in one or two short sentences, in the language you two use.',
    'Do not text if there is nothing specific to say, if you already texted them in the last few hours and they have not replied, or if it would just be a greeting or small talk. In that case reply exactly "(no output)".',
].join('\n');
/** What a routine made before 0.4.2987 was given; one the user rewrote is theirs. */
export const CHECK_IN_PROMPT_BEFORE = CHECK_IN_PROMPT.replace(
    CHECK_IN_CALENDAR,
    '- their calendar, reminders or anything else you can check that matters today.'
);

/** Next to the cron store; `devDataDir` is the dev-only ALMA_USER_DATA_DIR override. */
export function personalStateDir(devDataDir?: string | null): string {
    return devDataDir ? path.join(devDataDir, 'personal') : path.join(os.homedir(), '.config', 'alma', 'personal');
}

const MAX_RUNS = 500;
/** A report posted to the main conversation: whole, short of a runaway reply. */
const REPORT_IN_CHAT_MAX = 200_000;
const SELF_APPROVAL_RE = /\balma\s+personal\s+(approve|deny|settings|main)\b|\/api\/personal\/(approvals|settings|main)\b/;
const GRANT_TTL_MS = 30 * 60_000;
const APPROVAL_TTL_MS = 24 * 3600_000;
const INBOUND_PER_HOUR = 30;

/** ~/.config/alma/USER.md, which triage reads to know what matters to the user. */
function readUserProfile(): string {
    try {
        return fs.readFileSync(path.join(os.homedir(), '.config', 'alma', 'USER.md'), 'utf8');
    } catch {
        return '';
    }
}
const PROGRESS_EVERY_MS = 15_000;
/** Milestones of one run told to the user: at most this many, this far apart. */
const MILESTONES_PER_RUN = 3;
const MILESTONE_GAP_MS = 3 * 60_000;
const CJK_RE = /[\u3040-\u30ff\u3400-\u9fff\uac00-\ud7af]/;
/** How long a message sent mid-turn waits for its side reply before taking the old path. */
const SIDE_REPLY_TIMEOUT_MS = 20_000;

export class PersonalAgent implements PersonalAgentApi {
    private state: State = { runs: [], approvals: [], spend: {}, routes: {}, grants: [], queue: [] };
    private flushTimer: ReturnType<typeof setTimeout> | null = null;
    private inboundTimes: number[] = [];
    private host: PersonalHost | null = null;
    private readonly file: string;
    private progressTimers = new Map<string, ReturnType<typeof setTimeout>>();
    private progressAt = new Map<string, number>();
    private notificationInfo: { status: string; apps: { bundleId: string; app: string; count: number; lastAt: string }[] } = { status: 'off', apps: [] };
    private cron: CheckInCron | null = null;
    private asyncCron: AsyncCheckInCron | null = null;
    private checkInChain: Promise<void> = Promise.resolve();
    /** When the main conversation last handed work to a run (a promise kept by dispatching). */
    private lastDispatchAt = 0;
    /** User messages an ack was already tried for: one try per message, whatever happens. */
    private ackTried = new Set<string>();
    /** …and the ones it landed on. */
    private ackDone = new Set<string>();

    constructor(dir: string) {
        this.file = path.join(dir, 'state.json');
        this.load();
    }

    attach(host: PersonalHost): void {
        this.host = host;
        // Runs that were mid-flight when the app quit will never report:
        // whatever its age, a run no turn carries any more ends now, so the
        // phones' "N running in the background" counts no ghosts after a
        // restart (Discord: SongRenShuo).
        let changed = false;
        for (const r of this.state.runs) {
            if (r.status === 'running' && !(r.threadId && (host.isGenerating(r.threadId) || host.isRecovering?.(r.threadId)))) {
                r.status = 'failed';
                r.error = 'Interrupted (Alma quit while it ran)';
                r.completedAt = new Date().toISOString();
                r.resumed = false;
                changed = true;
            }
        }
        if (changed) this.save();
        if (this.state.queue.length) this.scheduleFlush();
        // The quit-time sweep above only runs at launch; a Mac that is never
        // restarted needs the same cleanup while it runs.
        if (!this.staleSweep) {
            this.staleSweep = setInterval(() => this.failStaleRuns(), 30 * 60_000);
            this.staleSweep.unref?.();
        }
    }

    onRecoveryAborted(threadId: string): void {
        if (!threadId || this.host?.isGenerating(threadId)) return;
        let changed = false;
        for (const r of this.state.runs) {
            if (r.status === 'running' && r.threadId === threadId) {
                r.status = 'failed';
                r.error = 'Interrupted (Alma quit while it ran)';
                r.completedAt = new Date().toISOString();
                r.resumed = false;
                changed = true;
            }
        }
        if (changed) {
            this.save();
            this.changed();
        }
    }

    private staleSweep: ReturnType<typeof setInterval> | null = null;

    private failStaleRuns(): void {
        let changed = false;
        for (const r of this.state.runs) {
            if (r.status === 'running' && r.threadId && (this.host?.isGenerating(r.threadId) || this.host?.isRecovering?.(r.threadId))) continue;
            if (r.status === 'running' && Date.now() - Date.parse(r.startedAt) > 6 * 3600_000) {
                r.status = 'failed';
                r.error = 'Timed out';
                r.completedAt = new Date().toISOString();
                r.resumed = false;
                changed = true;
            }
        }
        if (changed) {
            this.save();
            this.changed();
        }
    }

    // ── settings & summary ─────────────────────────────────────────────

    settings(): PersonalSettings {
        return normalizePersonalSettings(this.state.settings);
    }

    mainThreadId(): string | null {
        const id = this.settings().threadId;
        return id && this.host?.threadExists(id) ? id : null;
    }

    setMainThread(threadId: string): void {
        const host = this.need();
        if (!host.threadExists(threadId)) throw new PersonalError(404, 'Thread not found');
        const prev = this.settings().threadId;
        if (prev !== threadId) {
            // The one it replaces stays reachable (Settings → Personal agent → Past conversations).
            const past = (this.state.pastMain ?? []).filter(p => p.threadId !== threadId && p.threadId !== prev);
            if (prev) past.push({ threadId: prev, until: new Date().toISOString() });
            this.state.pastMain = past.slice(-MAX_PAST_MAIN);
        }
        this.state.settings = { ...this.settings(), threadId };
        this.save();
        this.syncCheckIn();
        this.changed();
    }

    updateSettings(patch: Partial<PersonalSettings>): PersonalSettings {
        const cur = this.settings();
        const next = normalizePersonalSettings({
            ...cur,
            ...patch,
            threadId: cur.threadId,
            permissions: { ...cur.permissions, ...(patch.permissions ?? {}) },
            routing: { ...cur.routing, ...(patch.routing ?? {}) },
        });
        this.state.settings = next;
        this.save();
        this.syncCheckIn();
        this.changed();
        return next;
    }

    /** The conversations that were the main one before, newest first; deleted ones are left out. */
    pastMainThreads(): PastMainThread[] {
        const host = this.need();
        const main = this.settings().threadId;
        const out: PastMainThread[] = [];
        for (const p of [...(this.state.pastMain ?? [])].reverse()) {
            if (p.threadId === main) continue;
            const meta = host.threadMetadata(p.threadId);
            if (!meta) continue;
            out.push({ threadId: p.threadId, until: p.until, title: typeof meta.title === 'string' ? meta.title : '' });
        }
        return out;
    }

    spentToday(): number {
        return this.state.spend[localDay()] ?? 0;
    }

    overview() {
        const s = this.settings();
        return {
            threadId: this.mainThreadId(),
            settings: s,
            today: { spentUsd: round(this.spentToday()), budgetUsd: s.dailyBudgetUsd, over: overBudget(this.spentToday(), s.dailyBudgetUsd) },
            running: this.state.runs.filter(r => r.status === 'running').length,
            pendingApprovals: this.pendingApprovals().length,
            /** Mac notification routing: off | ok | needs_access | unsupported | error. */
            notifications: this.notificationInfo,
        };
    }

    setNotificationInfo(info: { status: string; apps: { bundleId: string; app: string; count: number; lastAt: string }[] }): void {
        this.notificationInfo = info;
        this.changed();
    }

    listRuns(limit = 50, kind?: RunKind): BackgroundRun[] {
        return this.state.runs
            .filter(r => !kind || r.kind === kind)
            .slice(-Math.max(1, Math.min(limit, MAX_RUNS)))
            .reverse();
    }

    getRun(id: string): BackgroundRun | null {
        return this.state.runs.find(r => r.id === id || r.id.startsWith(id)) ?? null;
    }

    pendingApprovals(): Approval[] {
        this.expireApprovals();
        return this.state.approvals.filter(a => a.status === 'pending');
    }

    // ── what a turn is told ────────────────────────────────────────────

    /** Extra prompt text for a turn: the main conversation's role, or a background run's rules. */
    contextFor(threadId: string, source: string | undefined): string | null {
        if (!this.host) return null;
        const s = this.settings();
        if (s.threadId && threadId === s.threadId && !isBackgroundSource(source)) {
            const pending = this.pendingApprovals().map(a => ({ id: a.id, action: a.action, runTitle: this.runTitle(a.runId) }));
            return mainThreadContextText(s, pending, { herdr: this.herdrAvailable() });
        }
        if (this.isBackgroundTurn(threadId, source)) return backgroundRulesText(s);
        return null;
    }

    /** Nobody is watching this turn: a background source, or a resume inside a background run's thread. */
    isBackgroundTurn(threadId: string | undefined, source: string | undefined): boolean {
        if (isBackgroundSource(source)) return true;
        if (!threadId || source !== 'background-resume') return false;
        return this.isBackgroundThread(threadId);
    }

    isBackgroundThread(threadId: string): boolean {
        const m = this.host?.threadMetadata(threadId);
        return !!(m?.isCron || m?.personalRun);
    }

    /**
     * Phone pushes for background threads are replaced by the report in the
     * main conversation (one ping, in the place the user reads).
     */
    ownsNotification(threadId: string): boolean {
        const s = this.settings();
        return !!(s.threadId && s.reportResults && threadId !== s.threadId && this.isBackgroundThread(threadId) && this.mainThreadId());
    }

    // ── the gate every tool call passes ────────────────────────────────

    /**
     * Returns a message for the model when the call must not run, else null.
     * Only background turns are gated: a person at the keyboard decides for
     * themselves.
     */
    async gate(toolName: string, input: unknown, ctx: { threadId?: string; source?: string }): Promise<string | null> {
        if (!this.host || !ctx.threadId) return null;
        const coding = this.codingGate(toolName, input, ctx.threadId);
        if (coding) return coding;
        if (!this.isBackgroundTurn(ctx.threadId, ctx.source)) return null;
        this.noteStep(ctx.threadId, toolName, input);
        const s = this.settings();
        if (overBudget(this.spentToday(), s.dailyBudgetUsd)) {
            return `[Blocked: daily budget] Background runs have used today's $${s.dailyBudgetUsd?.toFixed(2)} budget. Stop now and end your reply with a short summary of where you got to.`;
        }
        // A run may not approve its own requests or loosen the rules it runs under.
        if (toolName === 'Bash' && SELF_APPROVAL_RE.test(stringField(input, 'command') ?? '')) {
            return "[Blocked] Background runs cannot approve requests or change the personal agent's rules; only the user can.";
        }
        const categories = classifyToolCall(toolName, input);
        if (!categories.length) return null;
        const { mode, category } = decide(categories, s.permissions);
        if (mode === 'allow' || !category) return null;
        const label = CATEGORY_LABELS[category];
        if (mode === 'never') {
            return `[Blocked by the user's rules] Background runs may not ${label}. Do not look for another way to do it; finish and say what you would have done.`;
        }
        if (this.consumeGrant(ctx.threadId, category)) return null;
        const approval = this.requestApproval(ctx.threadId, category, describeToolCall(toolName, input), summarizeToolCall(toolName, input));
        return `[Held for the user's approval] This step would ${label}. Request ${approval.id} was sent to the user. Stop here: end your reply with one line saying what you were about to do. If they approve, this run resumes and you may do it then.`;
    }

    /**
     * The main conversation and the runs it dispatches hand coding work to
     * herdr; a build, git write or release run from there is sent back with
     * how to hand it off. The user's own routines (cron) are not personal
     * runs and are left alone.
     */
    private codingGate(toolName: string, input: unknown, threadId: string): string | null {
        if (toolName !== 'Bash') return null;
        // No herdr to hand it to: the work is done here, not refused.
        if (!this.herdrAvailable()) return null;
        const s = this.settings();
        const personal = (!!s.threadId && threadId === s.threadId) || !!this.host?.threadMetadata(threadId)?.personalRun;
        if (!personal) return null;
        const command = stringField(input, 'command') ?? '';
        if (command.includes(DIRECT_CODING_MARKER)) return null;
        const kind = codingCommandKind(command);
        return kind ? codingWorkBlockText(command, kind) : null;
    }

    private herdrAvailable(): boolean {
        return this.host?.herdrAvailable?.() ?? true;
    }

    private consumeGrant(threadId: string, category: ActionCategory): boolean {
        const now = Date.now();
        this.state.grants = this.state.grants.filter(g => g.expiresAt > now);
        const i = this.state.grants.findIndex(g => g.threadId === threadId && g.category === category);
        if (i < 0) return false;
        this.state.grants.splice(i, 1);
        this.save();
        return true;
    }

    private requestApproval(threadId: string, category: ActionCategory, action: string, summary: string): Approval {
        const run = this.runForThread(threadId);
        const existing = this.pendingApprovals().find(a => a.threadId === threadId && a.category === category && a.action === action);
        if (existing) return existing;
        const approval: Approval = {
            id: shortId(),
            runId: run?.id,
            threadId,
            category,
            action,
            summary,
            status: 'pending',
            createdAt: new Date().toISOString(),
        };
        this.state.approvals.push(approval);
        if (run && run.status === 'running') run.status = 'waiting';
        this.save();
        if (run) this.updateProgress(run, true);
        const title = run?.title ?? this.host?.threadMetadata(threadId)?.title ?? 'A background run';
        // What it would do in one line; the whole call rides in the metadata
        // and the card opens it on tap. A script in a fence here stood a
        // screen tall, and one carrying its own ``` broke out of the fence.
        const text = [
            `**Needs your OK:** ${title} wants to ${CATEGORY_LABELS[category]}.`,
            '',
            escapeMarkdown(summary),
            '',
            `Approve or decline here, or just tell me. (request ${approval.id}) @[Open the run](alma://thread/${threadId})`,
        ].join('\n');
        this.notify(
            text,
            { type: 'approval', approvalId: approval.id, runId: run?.id, threadId, category, status: 'pending', title, action },
            { title: 'Needs your OK', body: `${title} wants to ${CATEGORY_LABELS[category]}` },
            `approval:${approval.id}`,
            run?.replyTo
        );
        this.changed();
        return approval;
    }

    async decideApproval(id: string, approve: boolean): Promise<Approval> {
        const host = this.need();
        this.expireApprovals();
        const approval = this.state.approvals.find(a => a.id === id || a.id.startsWith(id));
        if (!approval) throw new PersonalError(404, 'No such request');
        if (approval.status !== 'pending') throw new PersonalError(409, `Already ${approval.status}`);
        approval.status = approve ? 'approved' : 'denied';
        approval.decidedAt = new Date().toISOString();
        const run = approval.runId ? this.getRun(approval.runId) : this.runForThread(approval.threadId);
        if (approval.messageId) {
            host.updateNoticeMeta(approval.messageId, {
                type: 'approval',
                approvalId: approval.id,
                runId: run?.id,
                threadId: approval.threadId,
                category: approval.category,
                status: approval.status,
                title: run?.title,
                action: approval.action,
            });
        }
        if (approve) {
            this.state.grants.push({ threadId: approval.threadId, category: approval.category, expiresAt: Date.now() + GRANT_TTL_MS });
            if (run) {
                run.status = 'running';
                run.resumed = true;
                this.updateProgress(run, true);
            }
            this.save();
            const model = host.threadModel(approval.threadId) ?? host.defaultModel();
            if (model) {
                const text = `[The user approved request ${approval.id}] You may now ${CATEGORY_LABELS[approval.category]}: ${approval.action}\nDo exactly that, then finish with your conclusion.`;
                await this.whenIdle(approval.threadId);
                await host.startTurn(approval.threadId, model, text, run?.source ?? 'dispatch', { personalApprovalId: approval.id });
            }
        } else {
            if (run && run.status === 'waiting' && !this.pendingApprovals().some(a => a.runId === run.id)) {
                this.finishRun(run, 'done', `Declined: ${clip(approval.action, 160)}`, undefined, false);
            }
            this.save();
        }
        this.changed();
        return approval;
    }

    private expireApprovals(): void {
        const now = Date.now();
        let changed = false;
        for (const a of this.state.approvals) {
            if (a.status === 'pending' && now - Date.parse(a.createdAt) > APPROVAL_TTL_MS) {
                a.status = 'expired';
                changed = true;
            }
        }
        if (this.state.approvals.length > 300) {
            this.state.approvals = this.state.approvals.slice(-300);
            changed = true;
        }
        if (changed) this.save();
    }

    // ── routines (cron) ────────────────────────────────────────────────

    /** Called before a routine fires. A string means skip, with that reason. */
    beforeRoutine(_job: { id: string; name: string }): string | null {
        const s = this.settings();
        if (!overBudget(this.spentToday(), s.dailyBudgetUsd)) return null;
        // The cron service records the skip, which reaches onRoutineEnd.
        this.budgetNoticeOnce();
        return `Daily background budget ($${s.dailyBudgetUsd?.toFixed(2)}) reached`;
    }

    onRoutineStart(job: { id: string; name: string }, cronRunId: string, threadId: string | undefined): void {
        const existing = this.state.runs.find(r => r.cronRunId === cronRunId);
        if (existing) {
            // A retry runs in a new thread.
            if (threadId) existing.threadId = threadId;
            this.save();
            return;
        }
        this.newRun({ kind: 'routine', title: job.name, source: 'cron', jobId: job.id, cronRunId, threadId });
    }

    onRoutineEnd(job: RoutineJob, cronRunId: string, result: string | null, error: string | null, threadId?: string): void {
        let run = this.state.runs.find(r => r.cronRunId === cronRunId);
        // Stopped from the main conversation: nothing of it is reported.
        if (run?.stopped) return;
        if (!run) run = this.newRun({ kind: 'routine', title: job.name, source: 'cron', jobId: job.id, cronRunId, threadId });
        if (threadId) run.threadId = threadId;
        // A routine the user asked for answers that ask; a check-in is Alma texting first.
        if (!run.replyTo) run.replyTo = routineReplyTo(job.payload, this.settings().threadId);
        if (error?.startsWith('[Skipped]')) {
            this.finishRun(run, 'skipped', error.replace(/^\[Skipped\]\s*/, ''), undefined, false);
            return;
        }
        const nothing = isQuietRunReply(result) || !!error?.startsWith('[Delivery Skipped]');
        // Cron already delivered this run to its own destination (external channel,
        // another target thread, or the main thread via executeMainSession fallback),
        // so don't copy/double-post it into Alma's main conversation.
        const delivered = !!error?.startsWith('[Delivery Success]');
        // A routine that already speaks in the main conversation needs no report of itself.
        const main = this.settings().threadId;
        const inMain = !!main && ((!!run.threadId && run.threadId === main) || job.payload?.threadId === main);
        if (this.state.approvals.some(a => a.runId === run!.id && a.status === 'pending')) {
            run.status = 'waiting';
            this.save();
            this.changed();
            return;
        }
        const failed = !!error && !/^\[Delivery (Success|Skipped)\]/.test(error);
        if (!failed && !nothing && !inMain && !delivered && job.payload?.viaAgent && this.host) {
            void this.digestRoutine(run, job, result ?? '');
            return;
        }
        this.finishRun(
            run,
            failed ? 'failed' : 'done',
            failed ? undefined : nothing ? 'Nothing to report' : reportOf(result),
            failed ? error! : undefined,
            // A failure always speaks (no words is not "nothing to report" when it broke).
            !inMain && (failed || (!nothing && !delivered)),
            failed || nothing ? undefined : reportOf(result, REPORT_IN_CHAT_MAX)
        );
    }

    /**
     * A routine run via the agent is not posted as it came. The agent reads the
     * result with USER.md and what it remembers, then stays quiet or tells the
     * user in its own words (Discord: Aice). A model that gives nothing back
     * leaves the report as it came.
     */
    private async digestRoutine(run: BackgroundRun, job: RoutineJob, result: string): Promise<void> {
        run.viaAgent = true;
        const host = this.host!;
        const ended = run.completedAt;
        const memories = (await host.relatedMemories?.(routineDigestMemoryQuery(job.name, result)).catch(() => [])) ?? [];
        const { system, prompt } = buildRoutineDigestPrompt(job.name, job.payload?.agentTurn ?? '', result, readUserProfile(), memories);
        const out = ((await host.smallText(system, prompt).catch(() => '')) ?? '').trim();
        // Stopped or closed while the agent read it.
        if (run.stopped || run.completedAt !== ended) return;
        if (!out) this.finishRun(run, 'done', reportOf(result), undefined, true, reportOf(result, REPORT_IN_CHAT_MAX));
        else if (isQuietRunReply(out)) this.finishRun(run, 'done', 'Nothing to report', undefined, false);
        else this.finishRun(run, 'done', reportOf(result), undefined, true, out);
    }

    /** The cron service, for the check-in routine. */
    attachCron(cron: CheckInCron): void {
        this.asyncCron = null;
        this.cron = cron;
        this.syncCheckIn();
    }

    /**
     * 主动开口: while proactive is on, one main-session routine looks around
     * a few times a day and texts the user only when there is something
     * worth saying. It follows the main conversation; turning proactive off
     * removes it, and deleting it from Routines turns proactive off.
     */
    syncCheckIn(): void {
        const cron = this.cron;
        if (cron) {
            try {
                const steps = this.checkInSteps();
                let r = steps.next();
                while (!r.done) r = steps.next(runCheckInStep(cron, r.value));
            } catch (err) {
                console.warn('[Personal] check-in routine sync failed:', err instanceof Error ? err.message : err);
            }
            return;
        }
        const remote = this.asyncCron;
        if (!remote) return;
        this.checkInChain = this.checkInChain.then(async () => {
            try {
                const steps = this.checkInSteps();
                let r = steps.next();
                while (!r.done) r = steps.next(await runCheckInStep(remote, r.value));
            } catch (err) {
                console.warn('[Personal] check-in routine sync failed:', err instanceof Error ? err.message : err);
            }
        });
    }

    /** The cron service in another process, for the check-in routine. */
    attachCronAsync(cron: AsyncCheckInCron): Promise<void> {
        this.cron = null;
        this.asyncCron = cron;
        this.syncCheckIn();
        return this.checkInChain;
    }

    /** syncCheckIn's decisions; each yield is one cron call, answered by its result. */
    // eslint-disable-next-line @typescript-eslint/no-explicit-any -- what each yield gets back depends on its op
    private *checkInSteps(): Generator<CheckInStep, void, any> {
        const s = this.settings();
        const main = this.mainThreadId();
        const all: ReturnType<CheckInCron['listJobs']> = yield { op: 'listJobs' };
        const ours = all.filter(j => j.payload?.personalCheckIn);
        if (!s.proactive || !main) {
            for (const j of ours) yield { op: 'removeJob', id: j.id };
            if (!s.proactive && this.state.checkInJobId) {
                this.state.checkInJobId = undefined;
                this.save();
            }
            return;
        }
        if (this.state.checkInJobId && !ours.some(j => j.id === this.state.checkInJobId)) {
            // The user deleted it: they don't want her texting first.
            this.state.checkInJobId = undefined;
            this.state.settings = { ...s, proactive: false };
            this.save();
            this.changed();
            return;
        }
        const [keep, ...extra] = ours;
        for (const j of extra) yield { op: 'removeJob', id: j.id };
        if (keep) {
            const patch: CheckInPatch = {};
            if (keep.payload?.threadId !== main) patch.threadId = main;
            if (keep.payload?.systemEvent === CHECK_IN_PROMPT_BEFORE) patch.systemEvent = CHECK_IN_PROMPT;
            if (Object.keys(patch).length > 0) yield { op: 'updateJob', id: keep.id, patch: { payload: patch } };
            if (this.state.checkInJobId !== keep.id) {
                this.state.checkInJobId = keep.id;
                this.save();
            }
            return;
        }
        const job: { id: string } = yield {
            op: 'addJob',
            opts: {
                name: 'Check in',
                scheduleType: 'cron',
                schedule: CHECK_IN_SCHEDULE,
                executionMode: 'main',
                payload: { systemEvent: CHECK_IN_PROMPT, threadId: main, personalCheckIn: true },
                enabled: true,
            },
        };
        this.state.checkInJobId = job.id;
        this.save();
    }

    /** The cron service's view of this agent. */
    cronObserver() {
        return {
            beforeRun: (job: { id: string; name: string }) => this.beforeRoutine(job),
            onRunStart: (job: { id: string; name: string }, runId: string, threadId: string) => this.onRoutineStart(job, runId, threadId),
            onRunEnd: (job: RoutineJob, runId: string, result: string | null, error: string | null, threadId?: string) =>
                this.onRoutineEnd(job, runId, result, error, threadId),
            mainThreadId: () => this.mainThreadId(),
        };
    }

    // ── dispatch ───────────────────────────────────────────────────────

    /**
     * A message the user sends to the main conversation while it is busy
     * never waits on, or bends, the turn in progress: it becomes its own
     * background run, whose progress and conclusion come back here.
     * Null when this is not the main conversation or no run can start.
     */
    async dispatchWhileBusy(threadId: string, text: string, contextFile?: string | null, userMessageId?: string): Promise<BackgroundRun | null> {
        const main = this.mainThreadId();
        const ask = text.trim();
        if (!main || threadId !== main || !ask) return null;
        const task = [
            ask,
            '',
            systemReminder(
                "The user sent this in the main conversation while you were busy with something else there, so it runs here on its own. Treat it as the user's request and answer it fully; your conclusion is posted back to them.",
                // Discord: xsw — "可以", then "提个 issue。" 8 s later: the turn and this run each filed one.
                'That turn is still running and does what its latest messages asked. If this message asks for the same thing (repeats or confirms a request made there), do not do it here: check whether it has already been done (an issue, a commit, a message that now exists) and report that instead of doing it a second time.',
                // The conversation is a file the run reads for itself, never pasted
                // in: pasted, the other work in it pollutes the run's context.
                ...(contextFile ? ['', conversationFileNote(contextFile, 'The main conversation so far')] : [])
            ),
        ].join('\n');
        try {
            return await this.dispatch({
                title: clip(conclusionOf(ask, 60) || ask, 60),
                task,
                sourceThreadId: threadId,
                busy: true,
                replyTo: this.replyTarget(threadId, { to: userMessageId, always: true }),
            });
        } catch (err) {
            console.warn('[Personal] busy dispatch failed:', err instanceof Error ? err.message : err);
            return null;
        }
    }

    /**
     * A herdr chat the main conversation handed a coding task to has
     * stopped. Stopped is not finished: it may be asking something. A run of
     * its own reads what it said and reports the result, answers it for the
     * user, or asks the user (watch.ts has the brief).
     */
    async herdrStopped(stop: HerdrTaskStop, contextFile?: string | null): Promise<BackgroundRun | null> {
        const main = this.mainThreadId();
        if (!main || stop.watch.threadId !== main) return null;
        // All of it is Alma's own brief: the thread shows it as a system note.
        const task = systemReminder(stopBrief(stop), ...(contextFile ? ['', conversationFileNote(contextFile, 'The main conversation so far')] : []));
        const herdr: HerdrChatRef = { paneId: stop.watch.paneId, ...(stop.watch.workspaceId ? { workspaceId: stop.watch.workspaceId } : {}) };
        try {
            // Every stop of one follow is looked at in one thread (Discord: lioders).
            const prev = this.followUpRun(herdr, stop.watch.startedAt);
            if (prev) return this.followUpAgain(prev, task);
            return await this.dispatch({
                title: clip(`herdr · ${stop.watch.workspace}`, 60),
                task,
                sourceThreadId: main,
                busy: true,
                followUp: true,
                herdr,
                ...(stop.watch.projectId ? { projectId: stop.watch.projectId } : {}),
            });
        } catch (err) {
            console.warn('[Personal] herdr follow-up failed:', err instanceof Error ? err.message : err);
            // Nobody can look at it for the user: say it stopped, without claiming it finished.
            const ws = stop.watch.workspace;
            const said = this.speaksCJK(stop.watch.task)
                ? `「${ws}」里的 herdr 对话停下了，可能在等你回答，去看一眼？`
                : `The herdr chat in “${ws}” stopped; it may be waiting on you.`;
            this.notify(said, { type: 'message', status: 'progress', title: ws, ...herdrMeta(herdr) }, { title: 'Alma', body: clip(said, 140) });
            return null;
        }
    }

    /** The run that looked at an earlier stop of this follow (since `since`), while its thread is still there. */
    private followUpRun(herdr: HerdrChatRef, since: number): BackgroundRun | undefined {
        const host = this.need();
        const main = this.mainThreadId();
        for (let i = this.state.runs.length - 1; i >= 0; i--) {
            const r = this.state.runs[i];
            if (r.herdr?.paneId !== herdr.paneId || (r.herdr.workspaceId ?? '') !== (herdr.workspaceId ?? '')) continue;
            if (!r.threadId || r.threadId === main || !host.threadExists(r.threadId)) return undefined;
            return Date.parse(r.startedAt) >= since ? r : undefined;
        }
        return undefined;
    }

    /** The next stop of a followed chat, looked at in the thread that looked at the last one. */
    private followUpAgain(run: BackgroundRun, task: string): BackgroundRun {
        const host = this.need();
        const threadId = run.threadId as string;
        const model = host.threadModel(threadId) || host.defaultModel();
        if (!model) throw new PersonalError(400, 'No model configured');
        if (run.status !== 'running' && run.status !== 'waiting') {
            run.status = 'running';
            run.resumed = true;
            run.startedAt = new Date().toISOString();
            delete run.completedAt;
            delete run.summary;
            delete run.error;
            delete run.stopped;
            delete run.reportMessageId;
            delete run.reportStatus;
            delete run.reportSkipReason;
            this.save();
            this.updateProgress(run, true);
        }
        host.startTurn(threadId, model, task, run.source ?? 'dispatch', { personalRunId: run.id }).catch(err => {
            if (run.stopped) return;
            this.finishRun(run, 'failed', undefined, err instanceof Error ? err.message : String(err), true);
        });
        this.changed();
        return run;
    }

    async dispatch(input: {
        title?: string;
        task: string;
        model?: string;
        reasoningEffort?: string;
        sourceThreadId?: string;
        busy?: boolean;
        /** The task says all it needs; no dispatch note after it. */
        followUp?: boolean;
        /** The message of the main conversation's turn that dispatched it (ALMA_MESSAGE_ID). */
        sourceMessageId?: string;
        /** The user message it answers, when the caller already knows (a message sent mid-turn). */
        replyTo?: ChatMessageReplyTo | null;
        /** A follow-up on this herdr chat. */
        herdr?: HerdrChatRef;
        /** The Alma project the run's thread goes in; the default one when unset. */
        projectId?: string;
    }): Promise<BackgroundRun> {
        const host = this.need();
        const task = (input.task ?? '').trim();
        if (!task) throw new PersonalError(400, 'task is required');
        const s = this.settings();
        if (overBudget(this.spentToday(), s.dailyBudgetUsd)) {
            throw new PersonalError(402, `Daily background budget ($${s.dailyBudgetUsd?.toFixed(2)}) reached; raise it or wait until tomorrow`);
        }
        const reasoningEffort = parsePersonalEffort(input.reasoningEffort);
        const title = clip((input.title ?? '').trim() || conclusionOf(task, 60) || 'Work', 80);
        const model = input.model || (s.threadId ? host.threadModel(s.threadId) : null) || host.defaultModel();
        if (!model) throw new PersonalError(400, 'No model configured');
        // What the user asked for, so its result quotes it. A herdr follow-up
        // answers no message of theirs; a dispatch from another thread has
        // nothing in the main conversation to point at.
        const main = this.mainThreadId();
        const replyTo =
            input.replyTo ??
            (!input.followUp && main && (input.sourceThreadId ?? main) === main
                ? this.replyTarget(main, { before: input.sourceMessageId, always: true })
                : null);
        const run = this.newRun({
            kind: 'dispatch',
            title,
            source: 'dispatch',
            ...(replyTo ? { replyTo } : {}),
            ...(input.herdr ? { herdr: input.herdr } : {}),
        });
        const threadId = host.createThread(title, model, {
            // A herdr follow-up is Alma's own bookkeeping: its result is posted
            // back to the main conversation, so the thread stays out of the
            // chat lists (X: @khoilv); Settings → runs still opens it.
            personalRun: {
                runId: run.id,
                kind: 'dispatch',
                parentThreadId: input.sourceThreadId ?? s.threadId ?? null,
                ...(input.followUp && input.herdr ? { herdrFollowUp: true } : {}),
            },
            ...(input.projectId ? { projectId: input.projectId } : {}),
            ...(reasoningEffort ? { reasoningEffort } : {}),
        });
        run.threadId = threadId;
        // An explicit dispatch carries only its task. The conversation it came
        // from (other jobs, other topics) is a file the run greps when the
        // task refers back to something — not text poured into its prompt.
        // Busy and follow-up dispatches bring their own file in the task.
        const sourceThreadId = input.sourceThreadId ?? s.threadId;
        if (!input.busy && !input.followUp && sourceThreadId && host.conversationFile) {
            try {
                run.contextFile = host.conversationFile(sourceThreadId, `${sourceThreadId}-${run.id}`) ?? undefined;
            } catch {
                /* context is a courtesy */
            }
        }
        this.save();
        const contextNote = run.contextFile ? [conversationFileNote(run.contextFile, 'The conversation this was dispatched from'), ''] : [];
        // The task shows as the user's words; what Alma adds to it is a system note.
        const text = input.followUp
            ? task
            : [
                  task,
                  '',
                  systemReminder(
                      ...contextNote,
                      "Dispatched from the user's main conversation. Work on your own until it is done; nobody is watching this thread.",
                      WRITTEN_BY_ALMA,
                      `${DONE_MEANS} Don't stop at a plan, a branch or an open PR when finishing is yours to do. Coding you hand to a herdr chat (\`alma herdr new\`/\`send\`) is followed by the main conversation until it is done; say in your conclusion which chat has it.`,
                      'Only if it runs long and you reach a real milestone the user would want to hear about (found the options, hit a blocker), run `alma personal progress "<one short line>"`: it is texted to the user as is, so write it to them, in their language, the way a friend would. At most once or twice; never for routine steps.'
                  ),
              ].join('\n');
        // The main conversation keeping its word by handing the work off.
        if (!input.busy) this.lastDispatchAt = Date.now();
        host.startTurn(threadId, model, text, 'dispatch', { personalRunId: run.id }, reasoningEffort).catch(err => {
            if (run.stopped) return;
            this.finishRun(run, 'failed', undefined, err instanceof Error ? err.message : String(err), true);
        });
        this.changed();
        return run;
    }

    // ── send and stop: the main conversation talking to a run ─────────────

    /** The run send and stop act on: never one in the main conversation itself (that is this very turn). */
    private runToTouch(id: string): BackgroundRun {
        const runId = (id ?? '').trim();
        if (!runId) throw new PersonalError(400, 'run id is required (alma personal runs lists them)');
        const run = this.getRun(runId);
        if (!run) throw new PersonalError(404, 'No such run');
        if (run.threadId && run.threadId === this.mainThreadId()) throw new PersonalError(409, `Run ${run.id} runs in the main conversation itself`);
        return run;
    }

    /**
     * A message from the main conversation for a run already handed off. It
     * goes to the run's own work thread: a run that is generating takes it into
     * the turn it is on (a steer); a finished one picks the job up again with a
     * follow-up turn there and is tracked again, so its conclusion comes back as
     * a dispatch's does. It never makes a new run: one job keeps one thread.
     */
    async send(input: {
        runId: string;
        text: string;
        reasoningEffort?: string;
        sourceThreadId?: string;
        sourceMessageId?: string;
    }): Promise<{ run: BackgroundRun; steered: boolean; ignored?: string[]; warning?: string }> {
        const host = this.need();
        const text = (input.text ?? '').trim();
        if (!text) throw new PersonalError(400, 'text is required');
        const reasoningEffort = parsePersonalEffort(input.reasoningEffort);
        const run = this.runToTouch(input.runId);
        const threadId = run.threadId;
        if (!threadId || !host.threadExists(threadId)) throw new PersonalError(409, `Run ${run.id} has no work thread left to send to`);
        const s = this.settings();
        if (overBudget(this.spentToday(), s.dailyBudgetUsd)) {
            throw new PersonalError(402, `Daily background budget ($${s.dailyBudgetUsd?.toFixed(2)}) reached; raise it or wait until tomorrow`);
        }
        const model = host.threadModel(threadId) || host.defaultModel();
        if (!model) throw new PersonalError(400, 'No model configured');
        const live = run.status === 'running' || run.status === 'waiting';
        const steered = live && host.isGenerating(threadId);
        if (!live) {
            // Picked up again: the next completion is this run's to report,
            // quoting the message that asked for more. startedAt is this
            // turn's, so the stale sweep does not end it as hours old.
            run.status = 'running';
            run.resumed = true;
            run.startedAt = new Date().toISOString();
            delete run.completedAt;
            delete run.summary;
            delete run.error;
            delete run.stopped;
            delete run.reportMessageId;
            delete run.reportStatus;
            delete run.reportSkipReason;
            const main = this.mainThreadId();
            if (main && (input.sourceThreadId ?? main) === main) {
                const replyTo = this.replyTarget(main, { before: input.sourceMessageId, always: true });
                if (replyTo) run.replyTo = replyTo;
            }
            this.save();
            this.updateProgress(run, true);
        }
        const turn = steered
            ? `${systemReminder("From the user's main conversation, about the job you are on. Take it into account and carry on.", WRITTEN_BY_ALMA)}\n\n${text}`
            : `${text}\n\n${systemReminder("Sent from the user's main conversation about this job. Do what it asks, building on the work above; your conclusion is posted back to them.", WRITTEN_BY_ALMA)}`;
        // Handing work to a run keeps the main conversation's word, as a dispatch does.
        this.lastDispatchAt = Date.now();
        host.startTurn(threadId, model, turn, run.source ?? 'dispatch', { personalRunId: run.id }, steered ? undefined : reasoningEffort).catch(err => {
            if (run.stopped) return;
            this.finishRun(run, 'failed', undefined, err instanceof Error ? err.message : String(err), true);
        });
        this.changed();
        if (steered && reasoningEffort) {
            return {
                run,
                steered,
                ignored: ['reasoningEffort'],
                warning: 'Run is mid-turn (steered); reasoningEffort ignored for the active turn',
            };
        }
        return { run, steered };
    }

    /** Stops one run, or (all) every running one: its turn is aborted and it ends as stopped, with nothing posted back. */
    stop(input: { runId?: string; all?: boolean }): { stopped: BackgroundRun[] } {
        const host = this.need();
        let runs: BackgroundRun[];
        if (input.all) {
            const main = this.mainThreadId();
            runs = this.state.runs.filter(r => (r.status === 'running' || r.status === 'waiting') && (!main || r.threadId !== main));
        } else {
            const run = this.runToTouch(input.runId ?? '');
            if (run.status !== 'running' && run.status !== 'waiting') throw new PersonalError(409, `Run ${run.id} is not running (it is ${run.status})`);
            runs = [run];
        }
        for (const run of runs) {
            // Approving one of its requests later must not start it again.
            for (const a of this.state.approvals) {
                if (a.runId !== run.id || a.status !== 'pending') continue;
                a.status = 'expired';
                a.decidedAt = new Date().toISOString();
                if (a.messageId) {
                    host.updateNoticeMeta(a.messageId, {
                        type: 'approval',
                        approvalId: a.id,
                        runId: run.id,
                        threadId: a.threadId,
                        category: a.category,
                        status: 'expired',
                        title: run.title,
                        action: a.action,
                    });
                }
            }
            // Ended first, so the generation_stopped that follows finds it over.
            run.stopped = true;
            this.finishRun(run, 'failed', undefined, 'Stopped', false);
        }
        for (const run of runs) {
            if (run.threadId && host.isGenerating(run.threadId)) host.stopGeneration?.(run.threadId);
        }
        return { stopped: runs };
    }

    // ── progress ───────────────────────────────────────────────────────

    /** A milestone the run reported itself (`alma personal progress`). */
    reportProgress(threadId: string, text: string): BackgroundRun {
        const run = this.runForThread(threadId);
        if (!run || (run.status !== 'running' && run.status !== 'waiting')) throw new PersonalError(404, 'This thread is not a running background run');
        const line = clip(text.replace(/\s+/g, ' ').trim(), 200);
        if (!line) throw new PersonalError(400, 'text is required');
        run.milestone = line;
        run.milestoneAt = new Date().toISOString();
        this.save();
        this.updateProgress(run, true);
        this.tellMilestone(run, line);
        this.changed();
        return run;
    }

    /** A milestone reaches the user as a short text from Alma, now and then — never a card. */
    private tellMilestone(run: BackgroundRun, line: string): void {
        if (run.kind !== 'dispatch' || !this.settings().reportResults || !this.mainThreadId()) return;
        if ((run.told ?? 0) >= MILESTONES_PER_RUN || Date.now() - (run.toldAt ?? 0) < MILESTONE_GAP_MS) return;
        run.told = (run.told ?? 0) + 1;
        run.toldAt = Date.now();
        this.notify(
            line,
            { type: 'message', status: 'progress', runId: run.id, kind: run.kind, threadId: run.threadId, ...herdrMeta(run.herdr) },
            undefined,
            undefined,
            run.replyTo
        );
    }

    /**
     * Answers a message sent while the main conversation is mid-turn, at
     * once: a reply, and whether it asks for work that must run on its own.
     * The tool model answers; when it can't (down, slow, off-format), the
     * main conversation's own model does. Null when neither answered in
     * time: then nothing is said, rather than a stock line (the work's own
     * answer comes when it is done).
     */
    async sideReply(text: string, context: string): Promise<SideReply | null> {
        const host = this.host;
        if (!host) return null;
        const { system, prompt } = sideReplyPrompt(text, context);
        const main = this.mainThreadId();
        const mainModel = (main && host.threadModel(main)) || host.defaultModel();
        const ask = (model: string | undefined, ms: number): Promise<SideReply | null> => {
            let timer: ReturnType<typeof setTimeout> | undefined;
            const late = new Promise<null>(resolve => {
                timer = setTimeout(() => resolve(null), ms);
                timer.unref?.();
            });
            return Promise.race([host.smallText(system, prompt, model).catch(() => null), late]).then(said => {
                if (timer) clearTimeout(timer);
                return parseSideReply(said);
            });
        };
        // The tool model is the quick one; if it is slow, the main model gets the rest of the wait.
        const first = await ask(undefined, SIDE_REPLY_TIMEOUT_MS / 2);
        if (first) return first;
        console.warn('[Personal] side reply: the tool model gave nothing usable; asking the main model');
        return mainModel ? ask(mainModel, SIDE_REPLY_TIMEOUT_MS) : null;
    }

    // ── "on it" ack ────────────────────────────────────────────────────

    /**
     * A tool is about to run. When it is the first of a turn the user started
     * in the main conversation, their message gets the ack reaction now,
     * before the work, so they know it was picked up. Text-only replies never
     * get here, so chat and quick answers stay unmarked. Background runs,
     * follow-ups, check-ins (all carry a source) and turns with no new user
     * message never ack.
     */
    noteToolCall(ctx: { threadId?: string; source?: string; userMessageId?: string }): void {
        if (!ctx.threadId || !ctx.userMessageId || ctx.source) return;
        if (ctx.threadId !== this.mainThreadId()) return;
        this.ack(ctx.userMessageId);
    }

    /**
     * The side reply to a message sent while the main conversation is busy.
     * A message that is work (or that could not be judged, and so becomes a
     * run) is acked before anything is dispatched; chat is not.
     */
    async sideReplyFor(userMessageId: string, text: string, context: string): Promise<SideReply | null> {
        const side = await this.sideReply(text, context);
        if (!side || side.work) this.ack(userMessageId);
        return side;
    }

    /** Whether the ack reaction landed on this message: something the user can already see. */
    acked(messageId: string): boolean {
        return this.ackDone.has(messageId);
    }

    /**
     * What to say at once when a message sent mid-turn has become a
     * background run. The side reply's own words when it had any; else, when
     * no ack reaction landed either (turned off, or it failed), a line that
     * the run has it — otherwise the user sees nothing until the run is done,
     * which can be many minutes. Null when the ack already shows it was taken.
     */
    busyDispatchWords(userMessageId: string, text: string, side: { reply: string } | null): string | null {
        if (side?.reply) return side.reply;
        if (this.acked(userMessageId)) return null;
        return this.speaksCJK(text)
            ? '这条我另开了一个后台任务在弄，弄完把结果发你。'
            : "I've started on this one separately; I'll send you what I find when it's done.";
    }

    private ack(messageId: string): boolean {
        const host = this.host;
        const emoji = this.settings().ackReaction;
        if (!host?.ackMessage || !emoji || this.ackTried.has(messageId)) return false;
        this.ackTried.add(messageId);
        if (this.ackTried.size > 500) this.ackTried.delete(this.ackTried.values().next().value as string);
        try {
            const done = host.ackMessage(messageId, emoji);
            if (done) {
                this.ackDone.add(messageId);
                if (this.ackDone.size > 500) this.ackDone.delete(this.ackDone.values().next().value as string);
            }
            return done;
        } catch (err) {
            console.warn('[Personal] ack reaction failed:', err instanceof Error ? err.message : err);
            return false;
        }
    }

    private noteStep(threadId: string, toolName: string, input: unknown): void {
        const run = this.runForThread(threadId);
        if (!run || run.status !== 'running') return;
        run.steps = (run.steps ?? 0) + 1;
        run.lastStep = clip(describeToolCall(toolName, input).replace(/\s+/g, ' '), 120);
        this.updateProgress(run, false);
    }

    /** Steps are kept for the runs list; saved now (a milestone) or at most every 15 s. */
    private updateProgress(run: BackgroundRun, now: boolean): void {
        if (run.kind !== 'dispatch') return;
        const due = (this.progressAt.get(run.id) ?? 0) + PROGRESS_EVERY_MS;
        if (!now && Date.now() < due) {
            if (!this.progressTimers.has(run.id)) {
                const t = setTimeout(() => {
                    this.progressTimers.delete(run.id);
                    this.updateProgress(run, true);
                }, due - Date.now());
                t.unref?.();
                this.progressTimers.set(run.id, t);
            }
            return;
        }
        const pending = this.progressTimers.get(run.id);
        if (pending) clearTimeout(pending);
        this.progressTimers.delete(run.id);
        this.progressAt.set(run.id, Date.now());
        this.save();
    }

    // ── routing ────────────────────────────────────────────────────────

    async inbound(m: InboundMessage): Promise<{ run: BackgroundRun; decision: TriageDecision }> {
        const host = this.need();
        const text = (m.text ?? '').trim();
        if (!text && !m.subject) throw new PersonalError(400, 'text is required');
        const msg: InboundMessage = { ...m, source: (m.source || 'external').slice(0, 40), text };
        const s = this.settings();
        // "Chrome", not "Notification from Chrome": the app is who it is from.
        const sender = msg.source === 'notification' && msg.from ? msg.from : `${capitalize(msg.source)}${msg.from ? ` from ${msg.from}` : ''}`;
        const title = clip(msg.subject?.trim() || sender, 80);
        const run = this.newRun({ kind: 'inbound', title, source: 'routed' });

        // A flood (a mailing-list storm, a script in a loop) must not become a bill.
        const now = Date.now();
        this.inboundTimes = this.inboundTimes.filter(t => now - t < 3600_000);
        this.inboundTimes.push(now);
        const flooded = this.inboundTimes.length > INBOUND_PER_HOUR;
        const broke = overBudget(this.spentToday(), s.dailyBudgetUsd);

        const key = inboundKey(msg);
        const knownThread = this.state.routes[key] && host.threadExists(this.state.routes[key]) ? this.state.routes[key] : undefined;
        const candidates = host.recentThreads().filter(c => c.id !== s.threadId);
        if (knownThread && !candidates.some(c => c.id === knownThread)) {
            candidates.unshift({ id: knownThread, title: host.threadMetadata(knownThread)?.title ?? 'Earlier conversation' });
        }

        let decision: TriageDecision;
        if (flooded || broke) {
            decision = { ...fallbackTriage(msg), interrupt: false };
            decision.reason = flooded ? 'too many messages this hour' : 'daily budget reached';
            if (decision.action !== 'ignore') decision.action = 'notify';
        } else {
            const memories = (await host.relatedMemories?.(triageMemoryQuery(msg)).catch(() => [])) ?? [];
            const { system, prompt } = buildTriagePrompt(msg, candidates, s.routing.autoHandle, readUserProfile(), memories);
            decision = parseTriage(await host.smallText(system, prompt), candidates, s.routing.autoHandle) ?? fallbackTriage(msg);
        }
        // The same conversation keeps going in the same thread.
        if (decision.action === 'new_thread' && knownThread) {
            decision.action = 'existing_thread';
            decision.threadId = knownThread;
        }
        run.inbound = {
            source: msg.source,
            from: msg.from,
            subject: msg.subject,
            action: decision.action,
            interrupt: decision.interrupt,
            reason: decision.reason,
        };
        const summary = decision.summary || clip(msg.subject || conclusionOf(text, 160), 200);

        if (decision.action === 'ignore') {
            this.finishRun(run, 'done', `Ignored: ${decision.reason || summary}`, undefined, false);
            // Most Mac notifications are chatter; listing every one would bury the runs that matter.
            if (msg.source === 'notification') {
                this.state.runs = this.state.runs.filter(r => r !== run);
                this.save();
                this.changed();
            }
            return { run, decision };
        }

        let workThread: string | undefined;
        if (decision.action === 'new_thread' || decision.action === 'existing_thread') {
            const model = (decision.threadId && host.threadModel(decision.threadId)) || (s.threadId && host.threadModel(s.threadId)) || host.defaultModel();
            if (model) {
                workThread =
                    decision.threadId ??
                    host.createThread(decision.title || title, model, { personalRun: { runId: run.id, kind: 'inbound', parentThreadId: s.threadId } });
                this.state.routes[key] = workThread;
                run.threadId = workThread;
                const body = [
                    `[Incoming ${msg.source}${msg.from ? ` from ${msg.from}` : ''}${msg.self ? ` to the user (${msg.self})` : ''}${msg.subject ? ` — ${msg.subject}` : ''}]`,
                    msg.url ? `Link: ${msg.url}` : '',
                    '',
                    clip(text, 12000),
                    '',
                    '[Routed here by the main conversation. Work out what it needs and do the parts you can; anything that sends a reply as the user needs their OK.]',
                ]
                    .filter((l, i, a) => l !== '' || (i > 0 && a[i - 1] !== ''))
                    .join('\n');
                this.save();
                await this.whenIdle(workThread, 2000);
                host.startTurn(workThread, model, body, 'routed', { personalRunId: run.id }).catch(err => {
                    this.finishRun(run, 'failed', undefined, err instanceof Error ? err.message : String(err), decision.interrupt);
                });
            } else {
                decision.action = 'notify';
            }
        }

        // The main conversation hears about it now only if it is worth it.
        if (decision.action === 'notify' || decision.interrupt) {
            const link = workThread ? ` @[${decision.action === 'existing_thread' ? 'Continues here' : 'Handling it here'}](alma://thread/${workThread})` : '';
            this.notify(
                `**${sender}:** ${summary}${link}`,
                { type: 'inbound', runId: run.id, kind: 'inbound', status: workThread ? 'running' : 'done', threadId: workThread, title },
                decision.interrupt ? { title: sender, body: summary } : undefined,
                `run:${run.id}`
            );
        }
        if (!workThread) this.finishRun(run, 'done', summary, undefined, false);
        this.changed();
        return { run, decision };
    }

    /** One app's new Mac notifications, from the watcher (Settings → Route Mac notifications). */
    async onNotifications(batch: { bundleId: string; app: string; subject?: string; text: string; threadKey?: string }): Promise<void> {
        const s = this.settings();
        if (!s.routing.notifications || !this.mainThreadId()) return;
        if (!batch.text.trim() && !batch.subject) return;
        await this.inbound({
            source: 'notification',
            from: batch.app,
            subject: batch.subject,
            threadKey: batch.threadKey,
            text: batch.text || batch.subject || '',
        });
    }

    // ── turn events ────────────────────────────────────────────────────

    /** Fed every thread broadcast (cheap: only two event types matter). */
    onThreadEvent(type: string, data: ThreadEventData | null | undefined): void {
        if (!this.host || !data?.threadId) return;
        try {
            if (type === 'generation_completed') {
                this.onCompleted(data);
                // A reply that only restates the one before it is hidden, and
                // neither quotes anything nor earns a follow-up of its own.
                if (this.hideIfRepeat(data)) return;
                this.tagReply(data);
                this.voiceReply(data);
                this.maybeFollowUp(data).catch(err => console.warn('[Personal] follow-up check failed:', err instanceof Error ? err.message : err));
            } else if (type === 'generation_error') this.onError(data);
            else if (type === 'generation_stopped') this.onStopped(data);
        } finally {
            if (this.state.queue.length > 0 && data.threadId === this.mainThreadId()) {
                this.flush();
            }
        }
    }

    /** A user stop sends neither completed nor error; without this the run stays "running" forever. */
    private onStopped(data: ThreadEventData): void {
        const run = this.runForThread(data.threadId);
        if (!run || (run.status !== 'running' && run.status !== 'waiting') || (run.kind === 'routine' && !run.resumed)) return;
        this.finishRun(run, 'failed', undefined, 'Stopped', false);
    }

    private onCompleted(data: ThreadEventData): void {
        const host = this.host!;
        const threadId = data.threadId;
        const bg = this.isBackgroundTurn(threadId, data.source) || this.isBackgroundThread(threadId);
        if (!bg) return;
        let cost = 0;
        if (data.usage && data.model) {
            const model = data.providerId ? `${data.providerId}:${data.model}` : data.model;
            try {
                cost = host.costOf(model, data.usage);
            } catch {
                cost = 0;
            }
        }
        if (cost > 0) {
            const day = localDay();
            this.state.spend[day] = (this.state.spend[day] ?? 0) + cost;
            // Keep a month of days.
            const days = Object.keys(this.state.spend).sort();
            for (const d of days.slice(0, Math.max(0, days.length - 40))) delete this.state.spend[d];
        }
        const run = this.runForThread(threadId);
        if (run) run.costUsd = round(run.costUsd + cost);
        this.save();
        if (!run) return;
        // Routines finish through the cron service (onRoutineEnd) unless an approval resumed them.
        if (run.kind === 'routine' && !run.resumed) return;
        if (run.status !== 'running' && run.status !== 'waiting') return;
        if (this.state.approvals.some(a => a.runId === run.id && a.status === 'pending')) {
            run.status = 'waiting';
            this.save();
            this.changed();
            return;
        }
        const text = data.assistantMessageId ? host.messageText(data.assistantMessageId) : null;
        // A turn cut short (a content filter, left on a tool call, the
        // output limit) failed: its words are no conclusion, and it says why.
        const completed = !!data.assistantMessageId && !!host.endedOnCompletion?.(data.assistantMessageId);
        const cut = turnEndFailure(data.turnEndReason, this.speaksCJK(run.title), completed);
        if (cut) {
            this.finishRun(run, 'failed', isQuietRunReply(text) ? undefined : reportOf(text), cut, true);
            return;
        }
        // A run with nothing to tell — no text at all (it only used tools), or
        // the no-output sentinel in any wording (a herdr chat it answered for
        // the user) — stays quiet: no bubble, no placeholder.
        if (isQuietRunReply(text)) {
            this.finishRun(run, 'done', 'Nothing to report', undefined, false);
            return;
        }
        const loud = run.kind !== 'inbound' || !!run.inbound?.interrupt;
        this.finishRun(run, 'done', reportOf(text), undefined, loud, reportOf(text, REPORT_IN_CHAT_MAX));
    }

    /**
     * The earlier reply that the main conversation's reply `messageId`
     * repeats, or null. Never throws (a push must not fail on it).
     */
    repeatOf(threadId: string, messageId: string): string | null {
        const main = this.mainThreadId();
        if (!this.host?.repeatOf || !main || threadId !== main) return null;
        try {
            return this.host.repeatOf(threadId, messageId);
        } catch {
            return null;
        }
    }

    /**
     * Alma saying the same thing twice in a row (the nudged turn restating
     * the answer it just gave, or answering it with "(no output)"): the
     * repeat is marked so the clients show one bubble, not two.
     */
    private hideIfRepeat(data: ThreadEventData): boolean {
        if (!data.assistantMessageId || !this.host?.hideRepeat) return false;
        const of = this.repeatOf(data.threadId, data.assistantMessageId);
        if (!of) return false;
        try {
            this.host.hideRepeat(data.assistantMessageId, of);
            console.log('[Personal] reply repeats the one before it; hidden');
        } catch (err) {
            console.warn('[Personal] hiding a repeated reply failed:', err instanceof Error ? err.message : err);
        }
        return true;
    }

    /**
     * 说到做到: a reply in the main conversation that ends by promising to
     * do something ("我去查一下") gets a follow-up turn that does it. Only
     * for the user's own turns, never for a follow-up (one nudge per
     * promise), and not when the promise was kept by dispatching the work.
     */
    async maybeFollowUp(data: ThreadEventData): Promise<boolean> {
        const host = this.host;
        const main = this.mainThreadId();
        if (!host || !main || data.threadId !== main || data.source || !data.assistantMessageId) return false;
        if (Date.now() - this.lastDispatchAt < 5 * 60_000) return false;
        const text = host.messageText(data.assistantMessageId);
        if (!text) return false;
        const verdict = await host.smallText('Reply with only YES or NO.', commitmentPrompt(text));
        if (!isCommitment(verdict)) return false;
        // The user may have said something meanwhile; their turn comes first.
        if (host.isGenerating(main) || Date.now() - this.lastDispatchAt < 5 * 60_000) return false;
        const model = host.threadModel(main) || host.defaultModel();
        if (!model) return false;
        console.log('[Personal] reply promised work it did not do; following up');
        await host.startTurn(main, model, FOLLOWUP_TEXT, FOLLOWUP_SOURCE, { personalNudge: true });
        return true;
    }

    /**
     * A reply in the main conversation to something the user said quotes it
     * when it does not sit right under it (a side reply, a steer, a notice
     * landed in between; the follow-up that keeps a promise). Only turns the
     * user started: a routine or a run's turn answers nobody.
     */
    private tagReply(data: ThreadEventData): void {
        const host = this.host;
        const main = this.mainThreadId();
        if (!host?.setReplyTo || !main || data.threadId !== main || !data.assistantMessageId) return;
        if (data.source && !REPLYING_SOURCES.has(data.source)) return;
        const replyTo = this.replyTarget(main, { before: data.assistantMessageId, always: false });
        if (!replyTo) return;
        try {
            host.setReplyTo(data.assistantMessageId, replyTo);
        } catch (err) {
            console.warn('[Personal] reply tag failed:', err instanceof Error ? err.message : err);
        }
    }

    /** A reply to the user in the main conversation may also be read out as a voice capsule (the host decides from the settings). */
    private voiceReply(data: ThreadEventData): void {
        const host = this.host;
        const main = this.mainThreadId();
        if (!host?.voiceReply || !main || data.threadId !== main || !data.assistantMessageId) return;
        if (data.source && !REPLYING_SOURCES.has(data.source)) return;
        try {
            host.voiceReply(main, data.assistantMessageId);
        } catch (err) {
            console.warn('[Personal] voice reply failed:', err instanceof Error ? err.message : err);
        }
    }

    /** The user message a message in `threadId` answers; null when there is none (never throws). */
    replyTarget(threadId: string, opts: ReplyTargetOptions): ChatMessageReplyTo | null {
        try {
            return this.host?.replyTarget?.(threadId, opts) ?? null;
        } catch {
            return null;
        }
    }

    private onError(data: ThreadEventData): void {
        const run = this.runForThread(data.threadId);
        if (!run || run.status !== 'running' || (run.kind === 'routine' && !run.resumed)) return;
        const message = typeof data.error === 'string' ? data.error : typeof data.message === 'string' ? data.message : 'Generation failed';
        this.finishRun(run, 'failed', undefined, clip(message, 300), run.kind !== 'inbound' || !!run.inbound?.interrupt);
    }

    // ── internals ──────────────────────────────────────────────────────

    private newRun(r: Partial<BackgroundRun> & { kind: RunKind; title: string; source: string }): BackgroundRun {
        const run: BackgroundRun = { id: shortId(), status: 'running', startedAt: new Date().toISOString(), costUsd: 0, ...r };
        this.state.runs.push(run);
        if (this.state.runs.length > MAX_RUNS) this.state.runs = this.state.runs.slice(-MAX_RUNS);
        this.save();
        this.changed();
        return run;
    }

    private runForThread(threadId: string): BackgroundRun | undefined {
        for (let i = this.state.runs.length - 1; i >= 0; i--) if (this.state.runs[i].threadId === threadId) return this.state.runs[i];
        return undefined;
    }

    private runTitle(runId?: string): string {
        return (runId && this.getRun(runId)?.title) || 'A background run';
    }

    /**
     * `said` is what the main conversation is told, when it is more than the
     * run's stored summary: a report goes in whole, so a long one is cut where
     * it is drawn and the client's Open full text has the rest to show. Cut
     * here to 1500 it read as complete (Discord: Taichi94).
     */
    private finishRun(run: BackgroundRun, status: RunStatus, summary: string | undefined, error: string | undefined, report: boolean, full?: string): void {
        run.status = status;
        run.completedAt = new Date().toISOString();
        run.summary = summary;
        run.error = error;
        run.resumed = false;
        this.save();
        this.updateProgress(run, true);
        this.changed();
        // A milestone still waiting for the main conversation is old news now.
        this.state.queue = this.state.queue.filter(n => !(n.meta.runId === run.id && n.meta.status === 'progress'));
        // A routine run via the agent, or a herdr follow-up watching work the
        // main conversation handed off, always reports back whatever Report
        // results says (Discord: Aice, 南京最清纯).
        const alwaysReport = Boolean(run.viaAgent || run.herdr);
        const skipReport = (reason: string, logSkip: boolean) => {
            run.reportStatus = 'skipped';
            run.reportSkipReason = reason;
            this.save();
            if (logSkip) console.log(`[Personal] run ${run.id} (${run.kind}): skipped report to main thread (${reason})`);
        };
        if (!report) {
            skipReport(status !== 'failed' && isQuietRunReply(summary) ? 'quiet' : 'suppressed', false);
            return;
        }
        if (!this.settings().reportResults && !alwaysReport) {
            skipReport('report_results_off', true);
            return;
        }
        if (!this.mainThreadId()) {
            skipReport('no_main_thread', true);
            return;
        }
        // A success with nothing to say posts nothing: no placeholder bubble.
        // A failure always speaks, so the user can see why.
        if (status !== 'failed' && isQuietRunReply(summary)) {
            skipReport('quiet', false);
            return;
        }
        run.reportStatus = 'queued';
        delete run.reportSkipReason;
        // Told as Alma would text it: what came of it, not a report about a
        // run. Just the message — no link in the text, no buttons under it.
        const zh = this.speaksCJK(run.title);
        const said =
            status === 'failed'
                ? zh
                    ? `「${run.title}」没弄成：${clip(error ?? '不知道哪里出了错', 300)}`
                    : `I couldn't finish “${run.title}”: ${clip(error ?? 'something went wrong', 300)}`
                : full || summary!;
        this.notify(
            said,
            // threadId lets a client offer the run as a quiet link (the phone's session chip); still no buttons.
            // jobId marks a routine's report, so it wears the routine's Cron chip as its in-conversation reply does.
            {
                type: 'message',
                runId: run.id,
                kind: run.kind,
                ...(run.jobId ? { jobId: run.jobId } : {}),
                status,
                title: run.title,
                threadId: run.threadId,
                ...herdrMeta(run.herdr),
            },
            { title: 'Alma', body: clip(said, 140) },
            `run:${run.id}`,
            run.replyTo
        );
    }

    /**
     * Whether to talk to the user in Chinese: Settings → General → Language
     * when it names one, else their latest words, else the hint. An English
     * app whose main chat once held a Chinese word got "「…」没弄成"
     * (Discord: humorce).
     */
    private speaksCJK(hint = ''): boolean {
        let ui: string | null = null;
        try {
            ui = this.host?.uiLanguage ? this.host.uiLanguage() : null;
        } catch {
            ui = null;
        }
        const tag = (ui ?? '').trim().toLowerCase();
        if (tag && tag !== 'auto' && tag !== 'system') return tag === 'zh' || tag.startsWith('zh-') || tag.startsWith('zh_');
        const main = this.mainThreadId();
        let latest: string | null = null;
        try {
            latest = main && this.host?.recentUserText ? this.host.recentUserText(main) : null;
        } catch {
            latest = null;
        }
        return CJK_RE.test(latest || hint);
    }

    private budgetDayNoticed: string | null = null;
    private budgetNoticeOnce(): void {
        const day = localDay();
        if (this.budgetDayNoticed === day) return;
        this.budgetDayNoticed = day;
        const s = this.settings();
        const usd = `$${s.dailyBudgetUsd?.toFixed(2)}`;
        const said = this.speaksCJK()
            ? `今天 ${usd} 的后台预算用完了，定时任务和另外在弄的活先停到明天。要继续的话去 Rules 里调高一点。`
            : `Today's ${usd} background budget is used up, so routines and side jobs are paused until tomorrow. Raise it in Rules if they should keep going.`;
        this.notify(said, { type: 'report', status: 'skipped', title: 'Budget' }, { title: 'Alma', body: clip(said, 140) });
    }

    /** Post into the main conversation now, or as soon as its current turn ends. */
    private notify(text: string, meta: PersonalNoticeMeta, push?: { title: string; body: string }, onPosted?: string, replyTo?: ChatMessageReplyTo): void {
        const main = this.mainThreadId();
        if (!main) return;
        // A quote of another conversation's message would point at nothing here.
        const quote = replyTo && replyTo.threadId === main ? replyTo : undefined;
        this.state.queue.push({ text, meta, push, onPosted, ...(quote ? { replyTo: quote } : {}) });
        this.save();
        this.flush();
        if (this.state.queue.length > 0) {
            console.log(`[Personal] notice for main thread ${main} queued (${this.state.queue.length} pending); will retry`);
        }
    }

    private flush(): void {
        const host = this.host;
        const main = this.mainThreadId();
        if (!host || !main) return;
        while (this.state.queue.length) {
            const n = this.state.queue[0];
            const id = host.postNotice(main, n.text, n.meta, n.replyTo && n.replyTo.threadId === main ? n.replyTo : undefined);
            if (!id) break;
            this.state.queue.shift();
            if (n.onPosted?.startsWith('run:')) {
                const run = this.getRun(n.onPosted.slice(4));
                if (run) {
                    run.reportMessageId = id;
                    run.reportStatus = 'delivered';
                    delete run.reportSkipReason;
                }
            } else if (n.onPosted?.startsWith('approval:')) {
                const a = this.state.approvals.find(x => x.id === n.onPosted!.slice(9));
                if (a) a.messageId = id;
            }
            if (n.push) host.pushPhone(main, n.push.title, n.push.body);
        }
        this.save();
        if (this.state.queue.length) this.scheduleFlush();
    }

    private scheduleFlush(): void {
        if (this.flushTimer) return;
        this.flushTimer = setTimeout(() => {
            this.flushTimer = null;
            this.flush();
        }, 4000);
    }

    private async whenIdle(threadId: string, maxMs = 5 * 60_000): Promise<void> {
        const host = this.need();
        const until = Date.now() + maxMs;
        while (host.isGenerating(threadId) && Date.now() < until) await new Promise(r => setTimeout(r, 1500));
    }

    private changed(): void {
        this.host?.broadcast('personal_state_changed', {});
    }

    /** Something it shows beside its runs changed (a herdr chat it follows): clients refetch. */
    notifyChanged(): void {
        this.changed();
    }

    private need(): PersonalHost {
        if (!this.host) throw new PersonalError(503, 'Personal agent is not ready');
        return this.host;
    }

    private load(): void {
        try {
            const raw = JSON.parse(fs.readFileSync(this.file, 'utf-8'));
            this.state = {
                settings: raw.settings && typeof raw.settings === 'object' ? raw.settings : undefined,
                runs: Array.isArray(raw.runs) ? raw.runs : [],
                approvals: Array.isArray(raw.approvals) ? raw.approvals : [],
                spend: raw.spend && typeof raw.spend === 'object' ? raw.spend : {},
                routes: raw.routes && typeof raw.routes === 'object' ? raw.routes : {},
                grants: Array.isArray(raw.grants) ? raw.grants : [],
                // Progress cards are gone; one queued by an older version stays unsaid.
                queue: Array.isArray(raw.queue) ? raw.queue.filter((n: PendingNotice) => n?.meta?.type !== 'progress') : [],
                checkInJobId: typeof raw.checkInJobId === 'string' ? raw.checkInJobId : undefined,
                pastMain: Array.isArray(raw.pastMain)
                    ? raw.pastMain.filter((p: PastMain) => typeof p?.threadId === 'string' && p.threadId && typeof p.until === 'string')
                    : undefined,
            };
        } catch {
            // First run, or an unreadable file: start empty.
        }
    }

    private save(): void {
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            const tmp = `${this.file}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(this.state));
            fs.renameSync(tmp, this.file);
        } catch (err) {
            console.error('[Personal] Failed to save state:', err);
        }
    }
}

export class PersonalError extends Error {
    constructor(
        readonly status: number,
        message: string
    ) {
        super(message);
    }
}

function shortId(): string {
    return randomUUID().replace(/-/g, '').slice(0, 10);
}

function round(n: number): number {
    return Math.round(n * 10000) / 10000;
}

const SOURCE_NAMES: Record<string, string> = {
    sms: 'SMS',
    imessage: 'iMessage',
    whatsapp: 'WhatsApp',
    email: 'Email',
    telegram: 'Telegram',
    notification: 'Notification',
};

function capitalize(s: string): string {
    const known = SOURCE_NAMES[s.toLowerCase()];
    if (known) return known;
    return s ? s[0].toUpperCase() + s.slice(1) : s;
}

/** Turn sources that answer the user (no source: they typed it). */
const REPLYING_SOURCES = new Set(['steering-followup', FOLLOWUP_SOURCE]);

/** The cron job fields the agent reads. */
export interface RoutineJob {
    id: string;
    name: string;
    payload?: { threadId?: string; personalCheckIn?: boolean; replyTo?: ChatMessageReplyTo; agentTurn?: string; viaAgent?: boolean };
}

let current: PersonalAgentApi | null = null;

/** The server's instance (null until the server starts; tests never set it): this one, or Go's (goBridge.ts). */
export function getPersonalAgent(): PersonalAgentApi | null {
    return current;
}

export function setPersonalAgent(agent: PersonalAgentApi | null): void {
    current = agent;
}

function parsePersonalEffort(raw: string | undefined): string | undefined {
    if (raw === undefined) return undefined;
    const trimmed = raw.trim();
    if (!trimmed) return undefined;
    const normalized = normalizeReasoningEffort(trimmed);
    if (!normalized) {
        throw new PersonalError(400, `reasoningEffort must be one of: ${VALID_REASONING_EFFORTS.join(', ')}`);
    }
    return normalized;
}

function runCheckInStep(cron: CheckInCron, step: CheckInStep): unknown;
function runCheckInStep(cron: AsyncCheckInCron, step: CheckInStep): Promise<unknown>;
function runCheckInStep(cron: CheckInCron | AsyncCheckInCron, step: CheckInStep): unknown {
    switch (step.op) {
        case 'listJobs':
            return cron.listJobs();
        case 'addJob':
            return cron.addJob(step.opts);
        case 'updateJob':
            return cron.updateJob(step.id, step.patch);
        case 'removeJob':
            return cron.removeJob(step.id);
    }
}
