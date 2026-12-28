/**
 * go-bridge(personal, B86b): the Go server owns the personal agent —
 * state.json, the gate and approval cards, runs, triage, the notice queue,
 * the cron observer and check-in routine, and every /api/personal route
 * (server-go/internal/personal). This process keeps a thin GoPersonalAgent
 * for its call sites and answers Go's narrow host ops (start a turn, post a
 * notice, read the DB, a quick model completion, open a settings pane…).
 *
 * Synchronous reads (settings, mainThreadId, ownsNotification…) come from
 * the snapshot Go pushes on every change, plus this process's own DB reads.
 * Nothing here ever writes state.json.
 */

import { isBackgroundSource, normalizePersonalSettings, type InboundMessage, type PersonalSettings, type SideReply, type TriageDecision } from './policy';
import { stopBrief, type HerdrTaskStop } from '../herdr/watch';
import {
    PersonalError,
    type AsyncCheckInCron,
    type BackgroundRun,
    type CheckInCron,
    type PersonalHost,
    type PersonalNoticeMeta,
    type RoutineJob,
    type ThreadEventData,
} from './personalAgent';
import type { ChatMessageReplyTo } from '../database-schema';

/** What the server and tool hooks use of a personal agent: the TS PersonalAgent or the Go one. */
export interface PersonalAgentApi {
    /** G178: Go turns ack and gate their own tool calls (personalGate). */
    readonly gatesInGoTurns?: boolean;
    settings(): PersonalSettings;
    mainThreadId(): string | null;
    isBackgroundTurn(threadId: string | undefined, source: string | undefined): boolean;
    ownsNotification(threadId: string): boolean;
    repeatOf(threadId: string, messageId: string): string | null;
    replyTarget(threadId: string, opts: Parameters<NonNullable<PersonalHost['replyTarget']>>[1]): ReturnType<NonNullable<PersonalHost['replyTarget']>>;
    contextFor(threadId: string, source: string | undefined): string | null;
    gate(toolName: string, input: unknown, ctx: { threadId?: string; source?: string }): Promise<string | null>;
    noteToolCall(ctx: { threadId?: string; source?: string; userMessageId?: string }): void;
    sideReplyFor(userMessageId: string, text: string, context: string): Promise<SideReply | null>;
    dispatchWhileBusy(threadId: string, text: string, contextFile?: string | null, userMessageId?: string): Promise<BackgroundRun | null>;
    busyDispatchWords(userMessageId: string, text: string, side: { reply: string } | null): string | null | Promise<string | null>;
    herdrStopped(stop: HerdrTaskStop, contextFile?: string | null): Promise<BackgroundRun | null>;
    onThreadEvent(type: string, data: ThreadEventData | null | undefined): void;
    onRecoveryAborted?(threadId: string): void;
    onRecoverySettled?(threadId: string): void;
    inbound(m: InboundMessage): Promise<{ run: BackgroundRun; decision: TriageDecision }>;
    onNotifications(batch: { bundleId: string; app: string; subject?: string; text: string; threadKey?: string }): Promise<void>;
    setNotificationInfo(info: { status: string; apps: { bundleId: string; app: string; count: number; lastAt: string }[] }): void;
    notifyChanged(): void;
    cronObserver(): {
        beforeRun(job: { id: string; name: string }): string | null;
        onRunStart(job: { id: string; name: string }, runId: string, threadId: string): void;
        onRunEnd(job: RoutineJob, runId: string, result: string | null, error: string | null, threadId?: string): void;
    };
    attachCron(cron: CheckInCron): void;
    attachCronAsync(cron: AsyncCheckInCron): Promise<void>;
}

/** What Go pushes after every change (internal/personal Agent.snapshotLocked). */
export interface PersonalSnapshot {
    settings: unknown;
    overBudget: boolean;
    budgetText: string;
    /** Go's contextFor texts, read synchronously at turn start. */
    context?: { main: string; mainNoHerdr: string; background: string };
}

/** Go's answer: {result} or {error, status?}. */
export type GoPersonalPost = (body: Record<string, unknown>) => Promise<any>;

export class GoPersonalAgent implements PersonalAgentApi {
    /** G178: a Go turn acks and gates its own tool calls on this agent. */
    readonly gatesInGoTurns = true;
    private snap: PersonalSnapshot = { settings: undefined, overBudget: false, budgetText: '' };
    private snapSeq = 0;
    private readonly ready: Promise<void>;
    /** Fire-and-forget ops reach Go one at a time, in call order, after start. */
    private chain: Promise<unknown>;
    /** The cron service the check-in routine lives in (Go asks for it one step at a time). */
    cron: CheckInCron | AsyncCheckInCron | null = null;

    constructor(
        private readonly post: GoPersonalPost,
        readonly host: PersonalHost,
        dir: string,
        recoveringThreadIds?: string[]
    ) {
        this.ready = this.call({ op: 'start', dir, ...(recoveringThreadIds ? { recoveringThreadIds } : {}) })
            .then(s => this.setSnapshot(s))
            .catch(err => console.error('[Personal] Go personal agent did not start:', err instanceof Error ? err.message : err));
        this.chain = this.ready;
    }

    onRecoveryAborted(threadId: string): void {
        if (!threadId) return;
        this.send({ op: 'recoveryAborted', threadId });
    }

    onRecoverySettled(threadId: string): void {
        if (!threadId) return;
        this.send({ op: 'recoverySettled', threadId });
    }

    /** One op, after start; throws Go's error (with its status) back. */
    private async call(body: Record<string, unknown>): Promise<any> {
        if (body.op !== 'start') await this.ready;
        const r = await this.post(body);
        if (r && typeof r === 'object' && typeof r.error === 'string') throw new PersonalError(typeof r.status === 'number' ? r.status : 500, r.error);
        return r?.result ?? null;
    }

    private send(body: Record<string, unknown>): void {
        this.chain = this.chain
            .then(() => this.call(body))
            .catch(err => console.warn(`[Personal] ${String(body.op)} failed:`, err instanceof Error ? err.message : err));
    }

    /** Notice keys Go sent → the message each one posted, newest last. */
    private readonly posted = new Map<string, string>();

    /**
     * Go's postNotice: once per key. A call that timed out on Go's side
     * still runs here, and Go retries it under the same key, so a key seen
     * before answers its message again (Discord: 顺子, 28 copies of one
     * report). Synchronous from lookup to insert: overlapping retries
     * cannot both post. The host also finds a keyed notice in the DB, which
     * covers a restart in between.
     */
    postNoticeOnce(threadId: string, text: string, meta: PersonalNoticeMeta, replyTo?: ChatMessageReplyTo, noticeId?: string): string | null {
        const seen = noticeId ? this.posted.get(noticeId) : undefined;
        if (seen) return seen;
        const id = this.host.postNotice(threadId, text, meta, replyTo, noticeId);
        if (id && noticeId) {
            this.posted.set(noticeId, id);
            if (this.posted.size > 500) this.posted.delete(this.posted.keys().next().value!);
        }
        return id;
    }

    /** Settles once every op sent so far has been answered (tests, shutdown). */
    idle(): Promise<void> {
        return this.chain.then(() => undefined);
    }

    setSnapshot(s: unknown): void {
        if (!s || typeof s !== 'object') return;
        const o = s as Partial<PersonalSnapshot> & { seq?: number };
        // Pushes can arrive out of order; keep the newest.
        if (typeof o.seq === 'number') {
            if (o.seq <= this.snapSeq) return;
            this.snapSeq = o.seq;
        }
        const c = o.context;
        this.snap = {
            settings: o.settings,
            overBudget: !!o.overBudget,
            budgetText: typeof o.budgetText === 'string' ? o.budgetText : '',
            context:
                c && typeof c.main === 'string' && typeof c.mainNoHerdr === 'string' && typeof c.background === 'string'
                    ? { main: c.main, mainNoHerdr: c.mainNoHerdr, background: c.background }
                    : undefined,
        };
    }

    snapshot(): PersonalSnapshot {
        return this.snap;
    }

    settings(): PersonalSettings {
        return normalizePersonalSettings(this.snap.settings);
    }

    mainThreadId(): string | null {
        const id = this.settings().threadId;
        return id && this.host.threadExists(id) ? id : null;
    }

    private isBackgroundThread(threadId: string): boolean {
        const m = this.host.threadMetadata(threadId);
        return !!(m?.isCron || m?.personalRun);
    }

    isBackgroundTurn(threadId: string | undefined, source: string | undefined): boolean {
        if (isBackgroundSource(source)) return true;
        if (!threadId || source !== 'background-resume') return false;
        return this.isBackgroundThread(threadId);
    }

    ownsNotification(threadId: string): boolean {
        const s = this.settings();
        return !!(s.threadId && s.reportResults && threadId !== s.threadId && this.isBackgroundThread(threadId) && this.mainThreadId());
    }

    repeatOf(threadId: string, messageId: string): string | null {
        const main = this.mainThreadId();
        if (!this.host.repeatOf || !main || threadId !== main) return null;
        try {
            return this.host.repeatOf(threadId, messageId);
        } catch {
            return null;
        }
    }

    replyTarget(threadId: string, opts: Parameters<NonNullable<PersonalHost['replyTarget']>>[1]) {
        try {
            return this.host.replyTarget?.(threadId, opts) ?? null;
        } catch {
            return null;
        }
    }

    /**
     * Synchronous, from Go's snapshot texts: turn start must not wait a round
     * trip (a superseded turn would end before its replacement registers).
     */
    contextFor(threadId: string, source: string | undefined): string | null {
        const c = this.snap.context;
        if (!c) return null;
        const s = this.settings();
        if (s.threadId && threadId === s.threadId && !isBackgroundSource(source)) {
            let herdr = true;
            try {
                herdr = this.host.herdrAvailable ? this.host.herdrAvailable() : true;
            } catch {}
            return herdr ? c.main : c.mainNoHerdr;
        }
        return this.isBackgroundTurn(threadId, source) ? c.background : null;
    }

    async gate(toolName: string, input: unknown, ctx: { threadId?: string; source?: string }): Promise<string | null> {
        if (!ctx.threadId) return null;
        return this.call({ op: 'gate', toolName, input, threadId: ctx.threadId, source: ctx.source ?? '' });
    }

    noteToolCall(ctx: { threadId?: string; source?: string; userMessageId?: string }): void {
        this.send({ op: 'noteToolCall', threadId: ctx.threadId ?? '', source: ctx.source ?? '', userMessageId: ctx.userMessageId ?? '' });
    }

    sideReplyFor(userMessageId: string, text: string, context: string): Promise<SideReply | null> {
        return this.call({ op: 'sideReplyFor', userMessageId, text, context });
    }

    dispatchWhileBusy(threadId: string, text: string, contextFile?: string | null, userMessageId?: string): Promise<BackgroundRun | null> {
        return this.call({ op: 'dispatchWhileBusy', threadId, text, contextFile: contextFile ?? '', userMessageId: userMessageId ?? '' });
    }

    busyDispatchWords(userMessageId: string, text: string, side: { reply: string } | null): Promise<string | null> {
        return this.call({ op: 'busyDispatchWords', userMessageId, text, sideReply: side?.reply ?? '' });
    }

    async herdrStopped(stop: HerdrTaskStop, contextFile?: string | null): Promise<BackgroundRun | null> {
        const w = stop.watch;
        return this.call({
            op: 'herdrStopped',
            brief: stopBrief(stop),
            watch: {
                threadId: w.threadId,
                paneId: w.paneId,
                workspaceId: w.workspaceId ?? '',
                workspace: w.workspace,
                task: w.task ?? '',
                startedAt: w.startedAt,
                projectId: w.projectId ?? '',
            },
            contextFile: contextFile ?? '',
        });
    }

    onThreadEvent(type: string, data: ThreadEventData | null | undefined): void {
        if (data) this.send({ op: 'threadEvent', type, data });
    }

    inbound(m: InboundMessage): Promise<{ run: BackgroundRun; decision: TriageDecision }> {
        return this.call({ op: 'inbound', ...m });
    }

    async onNotifications(batch: { bundleId: string; app: string; subject?: string; text: string; threadKey?: string }): Promise<void> {
        await this.call({ op: 'onNotifications', ...batch });
    }

    setNotificationInfo(info: { status: string; apps: { bundleId: string; app: string; count: number; lastAt: string }[] }): void {
        this.send({ op: 'setNotificationInfo', info });
    }

    notifyChanged(): void {
        this.send({ op: 'notifyChanged' });
    }

    /**
     * beforeRun answers from the snapshot (the cron services ask
     * synchronously); Go records the budget notice for it.
     */
    cronObserver() {
        return {
            beforeRun: (_job: { id: string; name: string }): string | null => {
                if (!this.snap.overBudget) return null;
                this.send({ op: 'cronBefore' });
                return this.snap.budgetText;
            },
            onRunStart: (job: { id: string; name: string }, runId: string, threadId: string) =>
                this.send({ op: 'cronStart', job: { id: job.id, name: job.name }, runId, threadId: threadId ?? '' }),
            onRunEnd: (job: RoutineJob, runId: string, result: string | null, error: string | null, threadId?: string) =>
                this.send({ op: 'cronEnd', job, runId, result, error, threadId: threadId ?? '' }),
        };
    }

    attachCron(cron: CheckInCron): void {
        this.cron = cron;
        this.send({ op: 'attachCron' });
    }

    attachCronAsync(cron: AsyncCheckInCron): Promise<void> {
        this.cron = cron;
        this.send({ op: 'attachCron' });
        return this.idle();
    }
}

/** The ops only this process can do, beside the agent's host lambdas. */
export interface PersonalHostExtras {
    herdrChats?: () => unknown[];
    attachTask?: (task: string, threadId: string, messageId: string) => Promise<string>;
    pollNotifications?: () => unknown;
    openAccess?: () => Promise<void>;
}

const num = (v: unknown) => (typeof v === 'number' ? v : undefined);
const str = (v: unknown) => (typeof v === 'string' ? v : '');

/** One check-in step on the cron service (sync or Go's, over its bridge). */
async function cronStep(cron: CheckInCron | AsyncCheckInCron | null, step: Record<string, any>): Promise<unknown> {
    if (!cron) throw new Error('no cron service');
    switch (step?.op) {
        case 'listJobs':
            return cron.listJobs();
        case 'addJob':
            return cron.addJob(step.opts);
        case 'updateJob':
            return cron.updateJob(str(step.id), step.patch);
        case 'removeJob':
            return cron.removeJob(str(step.id));
    }
    throw new Error(`unknown cron step ${String(step?.op)}`);
}

/**
 * go-bridge(personal): Go's host ops (server-go/internal/personal/node.go
 * NodeHost), answered with this process's lambdas. Never awaits a Go
 * personal op.
 */
export async function personalHostOp(agent: GoPersonalAgent, extras: PersonalHostExtras, b: Record<string, any>): Promise<unknown> {
    const h = agent.host;
    switch (b.op) {
        case 'threadExists':
            return h.threadExists(str(b.threadId));
        case 'threadMetadata':
            return h.threadMetadata(str(b.threadId));
        case 'isGenerating':
            return h.isGenerating(str(b.threadId));
        case 'threadModel':
            return h.threadModel(str(b.threadId));
        case 'defaultModel':
            return h.defaultModel();
        case 'startTurn':
            await h.startTurn(
                str(b.threadId),
                str(b.model),
                str(b.text),
                str(b.source),
                b.metadata ?? undefined,
                typeof b.reasoningEffort === 'string' && b.reasoningEffort ? b.reasoningEffort : undefined
            );
            return null;
        case 'postNotice':
            return agent.postNoticeOnce(
                str(b.threadId),
                str(b.text),
                b.meta ?? {},
                b.replyTo ?? undefined,
                typeof b.noticeId === 'string' ? b.noticeId : undefined
            );
        case 'updateNoticeMeta':
            h.updateNoticeMeta(str(b.messageId), b.meta ?? {});
            return null;
        case 'createThread':
            return h.createThread(str(b.title), str(b.model), b.metadata ?? {});
        case 'messageText':
            return h.messageText(str(b.messageId));
        case 'endedOnCompletion':
            return h.endedOnCompletion?.(str(b.messageId)) ?? false;
        case 'stopGeneration':
            h.stopGeneration?.(str(b.threadId));
            return null;
        case 'pushPhone':
            h.pushPhone(str(b.threadId), str(b.title), str(b.body));
            return null;
        case 'costOf': {
            const u = (b.usage ?? {}) as Record<string, unknown>;
            const usage: Record<string, number | undefined> = {};
            for (const k of Object.keys(u)) usage[k] = num(u[k]);
            return h.costOf(str(b.model), usage);
        }
        case 'smallText':
            return h.smallText(str(b.system), str(b.prompt), str(b.model) || undefined);
        case 'recentThreads':
            return h.recentThreads();
        case 'relatedMemories':
            return (await h.relatedMemories?.(str(b.query)).catch(() => [])) ?? [];
        case 'broadcast':
            h.broadcast(str(b.type), b.data ?? {});
            return null;
        case 'stateChanged':
            agent.setSnapshot(b.snapshot);
            h.broadcast('personal_state_changed', {});
            return null;
        case 'recentUserText':
            return h.recentUserText?.(str(b.threadId)) ?? null;
        case 'replyTarget':
            return h.replyTarget?.(str(b.threadId), b.opts ?? {}) ?? null;
        case 'setReplyTo':
            h.setReplyTo?.(str(b.messageId), b.replyTo);
            return null;
        case 'voiceReply':
            h.voiceReply?.(str(b.threadId), str(b.messageId));
            return null;
        case 'repeatOf':
            return h.repeatOf?.(str(b.threadId), str(b.messageId)) ?? null;
        case 'hideRepeat':
            h.hideRepeat?.(str(b.messageId), str(b.ofId));
            return null;
        case 'conversationFile':
            return h.conversationFile?.(str(b.threadId), str(b.name)) ?? null;
        case 'herdrAvailable':
            return h.herdrAvailable ? h.herdrAvailable() : true;
        case 'ackMessage':
            return h.ackMessage?.(str(b.messageId), str(b.emoji)) ?? false;
        case 'herdrChats':
            return extras.herdrChats?.() ?? [];
        case 'cron':
            return cronStep(agent.cron, b.step);
        case 'attachTask':
            return extras.attachTask ? extras.attachTask(str(b.task), str(b.threadId), str(b.messageId)) : str(b.task);
        case 'pollNotifications':
            return extras.pollNotifications?.() ?? null;
        case 'openAccess':
            if (!extras.openAccess) throw new Error('Only on macOS');
            await extras.openAccess();
            return null;
    }
    throw new Error(`unknown op ${String(b.op)}`);
}
