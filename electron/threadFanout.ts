/**
 * Fan-out / join across threads: `alma thread send` runs a prompt in another
 * thread as if the user had typed it there, and `alma thread wait` blocks until
 * those threads are idle, then reports how each one ended and its last reply.
 *
 * A main session splits a big plan into sub-plans, gives each its own thread
 * (`alma thread spawn`), waits on all of them, then verifies and merges their
 * work by the user's rules (X feedback: 主会话等待所有子会话完成后再验证、合并、提交).
 *
 * The server keeps no job record for this: a thread is "done" when nothing in
 * it is running or about to run, read from the state the server already keeps
 * (live generation, queued steers, a pending background-resume, its running
 * background shells / subagents, an active goal) plus one in-memory note of how
 * its last turn ended, taken from the same broadcasts every client reads.
 */
import { finalReplyText } from './personal/policy';

/** How long `alma thread send`'s text may be (a sub-plan brief, not a file dump). */
export const THREAD_SEND_MAX_LENGTH = 100_000;

export class ThreadSendError extends Error {
    constructor(
        public readonly status: number,
        message: string
    ) {
        super(message);
    }
}

export interface ThreadSendInput {
    text: string;
    model?: string;
    /** The thread that sent it (the coordinating session), when there is one. */
    fromThreadId?: string;
    /** This turn's reasoning effort, over the one the tool settings carry. */
    reasoningEffort?: ThreadSendEffort;
}

export const THREAD_SEND_EFFORTS = ['off', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'] as const;
export type ThreadSendEffort = (typeof THREAD_SEND_EFFORTS)[number];

export function parseThreadSend(body: unknown, targetThreadId: string): ThreadSendInput {
    const b = body && typeof body === 'object' ? (body as Record<string, unknown>) : {};
    const text = typeof b.text === 'string' ? b.text.trim() : '';
    if (!text) throw new ThreadSendError(400, 'text required');
    if (text.length > THREAD_SEND_MAX_LENGTH) throw new ThreadSendError(400, `text must be at most ${THREAD_SEND_MAX_LENGTH} characters`);
    const model = typeof b.model === 'string' && b.model.trim() ? b.model.trim() : undefined;
    const fromThreadId = typeof b.fromThreadId === 'string' && b.fromThreadId.trim() ? b.fromThreadId.trim() : undefined;
    // Sending to yourself folds the text into your own running turn: never what
    // a coordinating session means, and with `wait` after it, a deadlock.
    if (fromThreadId && fromThreadId === targetThreadId) throw new ThreadSendError(400, 'cannot send to the calling thread itself');
    const effort = typeof b.reasoningEffort === 'string' ? b.reasoningEffort.trim() : '';
    if (effort && !(THREAD_SEND_EFFORTS as readonly string[]).includes(effort)) {
        throw new ThreadSendError(400, `reasoningEffort is ${THREAD_SEND_EFFORTS.join(', ')}`);
    }
    return {
        text,
        ...(model ? { model } : {}),
        ...(fromThreadId ? { fromThreadId } : {}),
        ...(effort ? { reasoningEffort: effort as ThreadSendEffort } : {}),
    };
}

/**
 * The note the target thread's model gets with the message (this turn only,
 * never stored): who sent it and that its final reply is what gets read back.
 */
export function threadSendContext(from: { id: string; title?: string | null } | null): string | undefined {
    if (!from) return undefined;
    const title = from.title ? ` ("${from.title.slice(0, 120)}")` : '';
    return (
        `<system-notice>This message was sent by another Alma thread, ${from.id}${title}, with \`alma thread send\`: ` +
        'that session coordinates this work and reads your final reply when this thread goes idle. ' +
        'Do the task as scoped, then end with a short report: what you changed (files, branch/worktree, commits), ' +
        'how you verified it, and anything left open.</system-notice>'
    );
}

export type TurnOutcomeStatus = 'done' | 'error' | 'stopped';

export interface TurnOutcome {
    status: TurnOutcomeStatus;
    /** ms epoch. */
    at: number;
    error?: string;
    assistantMessageId?: string;
}

const OUTCOME_LOG_MAX = 2000;

/**
 * How each thread's last turn ended, from the thread-sync broadcasts
 * (generation_completed / generation_error / generation_stopped), the end
 * signals every client and the personal agent already read. In memory only:
 * after a restart the stored reply's turnEndReason stands in (outcomeFromReply).
 */
export class TurnOutcomeLog {
    private readonly outcomes = new Map<string, TurnOutcome>();

    onThreadEvent(type: string, data: unknown, now = Date.now()): void {
        const d = data && typeof data === 'object' ? (data as Record<string, unknown>) : {};
        if (type === 'thread_deleted') {
            if (typeof d.id === 'string') this.forget(d.id);
            return;
        }
        const threadId = typeof d.threadId === 'string' ? d.threadId : '';
        if (!threadId) return;
        if (type === 'generation_completed') {
            this.record(threadId, {
                status: 'done',
                at: now,
                ...(typeof d.assistantMessageId === 'string' ? { assistantMessageId: d.assistantMessageId } : {}),
            });
        } else if (type === 'generation_error') {
            const error = typeof d.error === 'string' ? d.error : typeof d.message === 'string' ? d.message : undefined;
            this.record(threadId, { status: 'error', at: now, ...(error ? { error: error.slice(0, 2000) } : {}) });
        } else if (type === 'generation_stopped') {
            this.record(threadId, { status: 'stopped', at: now });
        }
    }

    record(threadId: string, outcome: TurnOutcome): void {
        this.outcomes.delete(threadId);
        this.outcomes.set(threadId, outcome);
        if (this.outcomes.size > OUTCOME_LOG_MAX) {
            const oldest = this.outcomes.keys().next().value;
            if (oldest !== undefined) this.outcomes.delete(oldest);
        }
    }

    get(threadId: string): TurnOutcome | undefined {
        return this.outcomes.get(threadId);
    }

    /** A new turn starts: the last one's ending no longer describes the thread. */
    forget(threadId: string): void {
        this.outcomes.delete(threadId);
    }
}

/** A stored message row, as much of it as the reply lookup reads. */
export interface ReplyRow {
    id: string;
    createdAt?: string;
    message?: { role?: string; parts?: unknown[]; metadata?: unknown } | null;
    metadata?: Record<string, unknown> | null;
    parentToolCallId?: string | null;
}

export interface ThreadReply {
    messageId: string;
    text: string;
    createdAt?: string;
    turnEndReason?: string;
}

/** Notices posted into a thread from outside are not its reply. */
function isOutsideNotice(row: ReplyRow): boolean {
    const own = row.message?.metadata && typeof row.message.metadata === 'object' ? (row.message.metadata as Record<string, unknown>) : {};
    const meta = row.metadata ?? {};
    return own.threadNotice === true || meta.threadNotice === true || !!meta.personal;
}

/**
 * The thread's last assistant reply on its active path, walking back from the
 * end (`rowAt(id)` reads one row, so a long thread is not loaded whole).
 * `unanswered`: the path ends in a user message no reply follows (the turn
 * failed, or has not started).
 */
export function lastReplyOnPath(
    activePath: readonly string[],
    rowAt: (id: string) => ReplyRow | undefined,
    maxSteps = 200
): { reply: ThreadReply | null; unanswered: boolean } {
    for (let i = activePath.length - 1, steps = 0; i >= 0 && steps < maxSteps; i--, steps++) {
        const row = rowAt(activePath[i]);
        if (!row || row.parentToolCallId) continue;
        const role = row.message?.role;
        if (role === 'user') return { reply: null, unanswered: true };
        if (role !== 'assistant' || isOutsideNotice(row)) continue;
        const parts = Array.isArray(row.message?.parts) ? row.message!.parts! : [];
        const reason = typeof row.metadata?.turnEndReason === 'string' ? (row.metadata.turnEndReason as string) : undefined;
        return {
            reply: {
                messageId: row.id,
                text: finalReplyText(parts),
                ...(row.createdAt ? { createdAt: row.createdAt } : {}),
                ...(reason ? { turnEndReason: reason } : {}),
            },
            unanswered: false,
        };
    }
    return { reply: null, unanswered: false };
}

// The renderer reads stopped. Both run-status readers use turnEndReason
// once the live outcome is gone (including after Node parks). A model's
// normal finish reason "stop" is a successful answer. Keep existing reasons.
export function stoppedReplyMetadata(previous?: { turnEndReason?: string } | null) {
    return previous?.turnEndReason ? { stopped: true } : { stopped: true, turnEndReason: 'abort' };
}

/** A stored reply's ending, for a turn the outcome log did not see (a restart). */
export function outcomeFromReply(reply: ThreadReply | null): TurnOutcomeStatus | undefined {
    if (!reply) return undefined;
    const r = (reply.turnEndReason ?? '').toLowerCase();
    if (r === 'error') return 'error';
    if (r === 'abort' || r === 'aborted' || r === 'stopped' || r === 'cancelled') return 'stopped';
    return 'done';
}

/** What keeps a thread from being idle, each a reason name. */
export interface ThreadActivity {
    /** A generation holds the thread (or the Go server's claim on a send). */
    generating: boolean;
    /** `alma thread send` turns accepted and not yet ended. */
    sending: number;
    /** User messages queued to steer into the running turn. */
    queuedSteers: number;
    /** Background completions waiting to resume the thread. */
    pendingResumes: number;
    /** Background shells the thread started that still run (their exit resumes it). */
    backgroundShells: number;
    /** Background subagents of the thread still running. */
    backgroundTasks: number;
    /** An unpaused /goal: the thread keeps taking turns until it holds. */
    goalRunning: boolean;
}

export function busyReasons(a: ThreadActivity, opts: { ignoreShells?: boolean } = {}): string[] {
    const out: string[] = [];
    if (a.generating) out.push('generating');
    if (a.sending > 0) out.push('sending');
    if (a.queuedSteers > 0) out.push('queued');
    if (a.pendingResumes > 0) out.push('resume-pending');
    if (a.backgroundShells > 0 && !opts.ignoreShells) out.push('background-shell');
    if (a.backgroundTasks > 0) out.push('background-task');
    if (a.goalRunning) out.push('goal');
    return out;
}

export type ThreadRunState = 'running' | TurnOutcomeStatus | 'idle';

export interface ThreadRunStatus {
    id: string;
    title: string;
    busy: boolean;
    reasons: string[];
    activity: ThreadActivity;
    /** running while busy; else how the last turn ended; idle = never answered. */
    state: ThreadRunState;
    error?: string;
    endedAt?: string;
    reply?: ThreadReply | null;
}

export function threadRunStatus(input: {
    id: string;
    title?: string | null;
    activity: ThreadActivity;
    outcome?: TurnOutcome;
    reply: ThreadReply | null;
    /** The path ends in a user message with no reply after it. */
    unanswered?: boolean;
    includeReply: boolean;
    ignoreShells?: boolean;
}): ThreadRunStatus {
    const reasons = busyReasons(input.activity, { ignoreShells: input.ignoreShells });
    const busy = reasons.length > 0;
    // A last message nothing answered, with nothing running: the turn failed
    // without a stored reply (a UI-source error is not stored, and the
    // in-memory outcome is gone after a restart).
    const unansweredError = !busy && input.unanswered && input.outcome?.status !== 'stopped';
    const ended = unansweredError && input.outcome?.status !== 'error' ? 'error' : (input.outcome?.status ?? outcomeFromReply(input.reply));
    const state: ThreadRunState = busy ? 'running' : (ended ?? 'idle');
    const error = !busy && state === 'error' ? input.outcome?.error || (unansweredError ? 'the last message got no reply' : undefined) : undefined;
    return {
        id: input.id,
        title: input.title || '',
        busy,
        reasons,
        activity: input.activity,
        state,
        ...(error ? { error } : {}),
        ...(input.outcome ? { endedAt: new Date(input.outcome.at).toISOString() } : {}),
        ...(input.includeReply ? { reply: input.reply } : {}),
    };
}
