/**
 * Which threads startup recovery resumes.
 *
 * Recovery used to resume a thread only when its newest assistant message had
 * a tool call cut off by the restart. A turn killed anywhere else — while the
 * model was streaming text, or between steps after every tool call had already
 * finished (the common case for a long agentic task) — left nothing
 * "interrupted" behind, so after an update the user had to tell each thread to
 * continue by hand (Discord #bug-report: 8ugMak1r). A thread still flagged
 * isGenerating at startup was mid-turn when the app died, whatever its newest
 * message looks like, so that flag alone is enough to resume it.
 */

import { isRecoveryInjected } from '../shared/lib/recoveryMessage';

/** Interrupted tool calls only count when the thread was touched this recently. */
export const INTERRUPTED_TOOL_WINDOW_MS = 30 * 60 * 1000;
/** A thread left generating resumes within this window; older ones only get the flag cleared. */
export const STUCK_GENERATION_WINDOW_MS = 2 * 60 * 60 * 1000;
/** Crash-loop circuit breaker (Discord: radishzz, zvc): stop auto-resuming after N recovery injections inside this window with no real user message in between. */
export const RECOVERY_LOOP_WINDOW_MS = 10 * 60 * 1000;
export const RECOVERY_MAX_ATTEMPTS = 2;
export const RECOVERY_LOOP_SCAN = 12;
type Part = Record<string, unknown>;

export function hasInterruptedToolCall(parts: Part[] | undefined): boolean {
    return (parts ?? []).some(
        p =>
            typeof p.type === 'string' &&
            (p.type.startsWith('tool-') || p.type === 'dynamic-tool') &&
            (p.state === 'input-available' || p.state === 'input-streaming' || (p.state === 'output-error' && p.errorText === 'Interrupted (app restarted)'))
    );
}

export function shouldResumeAfterRestart(args: {
    /**
     * The thread is a bot room's lane (bot-lane.ts). Its answer would stay in
     * the hidden thread, so the room resumes it (server-go roomlane_resume.go).
     */
    botLane?: boolean;
    wasGenerating: boolean;
    updatedAtMs: number;
    nowMs: number;
    lastMessage: { role?: string; parts?: Part[] } | null | undefined;
}): boolean {
    const { wasGenerating, updatedAtMs, nowMs, lastMessage } = args;
    if (args.botLane || !lastMessage) return false;
    const age = nowMs - updatedAtMs;
    if (wasGenerating && age <= STUCK_GENERATION_WINDOW_MS && (lastMessage.role === 'assistant' || lastMessage.role === 'user')) return true;
    if (age > INTERRUPTED_TOOL_WINDOW_MS) return false;
    return lastMessage.role === 'assistant' && hasInterruptedToolCall(lastMessage.parts);
}

export interface RecentRecoveryRow {
    message: unknown;
    metadata?: unknown;
    timestamp?: string | number | null;
}

function parseMaybeJson(value: unknown): unknown {
    if (typeof value !== 'string') return value;
    try {
        const parsed = JSON.parse(value);
        if (typeof parsed === 'string') {
            try {
                return JSON.parse(parsed);
            } catch {
                return parsed;
            }
        }
        return parsed;
    } catch {
        return undefined;
    }
}

/**
 * Counts startup-recovery user messages injected within RECOVERY_LOOP_WINDOW_MS,
 * walking newest-to-oldest rows and stopping at the first genuine user message
 * or once timestamps age past the window. Mirrors recentRecoveryAttempts in
 * server-go/internal/server/g51_recovery.go.
 */
export function countRecentRecoveryAttempts(rowsNewestFirst: RecentRecoveryRow[], nowMs: number): number {
    let attempts = 0;
    for (const row of rowsNewestFirst) {
        if (row.timestamp !== undefined && row.timestamp !== null && row.timestamp !== '') {
            const tsMs = typeof row.timestamp === 'number' ? row.timestamp : new Date(row.timestamp).getTime();
            if (Number.isFinite(tsMs) && nowMs - tsMs > RECOVERY_LOOP_WINDOW_MS) break;
        }
        const msg = parseMaybeJson(row.message) as { role?: unknown; parts?: unknown; content?: unknown } | null | undefined;
        if (!msg || typeof msg !== 'object' || msg.role !== 'user') continue;
        const metaRaw = parseMaybeJson(row.metadata);
        const meta = metaRaw && typeof metaRaw === 'object' ? (metaRaw as Record<string, unknown>) : undefined;
        if (isRecoveryInjected(msg, meta)) {
            attempts++;
            if (attempts >= RECOVERY_MAX_ATTEMPTS) return attempts;
        } else {
            break;
        }
    }
    return attempts;
}
/**
 * A quit (an update's relaunch included) aborts every running turn, and each
 * aborted turn's finalize writes isGenerating:false — the very flag startup
 * recovery reads to know what to resume. stop() takes the threads that were
 * running before it aborts them and, once every await of the shutdown has
 * let those finalizers run, sets the flag back for them just before the
 * database closes. A turn the user stopped is gone from the running set
 * before the quit, so it stays stopped.
 */
export function keepGeneratingAcrossShutdown(interrupted: Iterable<string>, setGenerating: (threadId: string) => void): number {
    let n = 0;
    for (const id of new Set(interrupted)) {
        try {
            setGenerating(id);
            n++;
        } catch (err) {
            console.error(`[StartupRecovery] Could not keep thread ${id} flagged for resume:`, err);
        }
    }
    return n;
}

export interface RecoveryTurnDeps {
    /** A turn already runs (or is claimed) for the thread: the user got there first. */
    isBusy(threadId: string): boolean;
    /** The thread's model, or the next usable one (resolveAutomatedTurnModel). */
    resolveModel(threadId: string, preferred?: string): Promise<string | undefined>;
    /** generateChatResponse with a user message. */
    startTurn(threadId: string, model: string, message: { role: 'user'; parts: Array<{ type: 'text'; text: string }> }): Promise<void>;
}

/**
 * Starts the recovery turn in-process. It used to be a self-request to
 * POST /api/chat/completions with { threadId, message } — but that is the
 * OpenAI-compatible endpoint, which answers 400 "Messages array is required"
 * to that body, and the .then() logged "Resuming" without reading the
 * status. No interrupted task ever resumed (Discord: 8ugMak1r).
 */
export async function startRecoveryTurn(
    thread: { id: string; model?: string },
    text: string,
    deps: RecoveryTurnDeps
): Promise<'started' | 'busy' | 'no-model'> {
    if (deps.isBusy(thread.id)) return 'busy';
    const model = await deps.resolveModel(thread.id, thread.model);
    if (!model) return 'no-model';
    if (deps.isBusy(thread.id)) return 'busy';
    void deps.startTurn(thread.id, model, { role: 'user', parts: [{ type: 'text', text }] }).catch(err => {
        console.error(`[StartupRecovery] Resumed turn in thread ${thread.id} failed:`, err);
    });
    return 'started';
}

/**
 * Whether the thread's cut-off run goes on after its recovery. A turn that was
 * started counts at once: it is prepared for a while before the thread reads
 * as busy, and asking only that marked the run it had just resumed as failed.
 */
export function recoveryHolds(outcome: 'started' | 'busy' | 'no-model' | undefined, busyNow: boolean): boolean {
    return outcome === 'started' || busyNow;
}

export interface SubagentRecoveryDeps {
    /** The thread has subagents the restart cut off that can be resumed from their transcripts. */
    hasInterruptedSubagents(threadId: string): boolean;
    /**
     * Shows the thread as working — isGenerating plus a thread_generating
     * broadcast, so the sidebar and the composer's Stop see it. The caller
     * settles it again when no recovery turn takes over (a reset sync, never a
     * "turn finished").
     */
    markWorking(threadId: string): void;
    /** Resumes the interrupted subagents one by one; returns the ids that finished. */
    resume(threadId: string, signal: AbortSignal): Promise<string[]>;
}

/**
 * Resumes a thread's interrupted subagents before its recovery turn. They run
 * outside any generation, so without this the thread looked idle for as long
 * as they took — no status in the sidebar, no Stop — while the reply said an
 * agent was "still running · continues automatically", and a resumed agent
 * that hung kept the thread (and the turn waiting on it) stuck for good
 * (Discord: Lifesign). The thread shows as working for that phase, and Stop
 * reaches it through `controllers`: the running agent is aborted, the rest are
 * left for the card's Resume, and no recovery turn follows (`stopped`).
 */
export async function resumeSubagentsVisibly(
    threadId: string,
    controllers: Map<string, AbortController>,
    deps: SubagentRecoveryDeps
): Promise<{ resumed: string[]; stopped: boolean }> {
    if (!deps.hasInterruptedSubagents(threadId)) return { resumed: [], stopped: false };
    const controller = new AbortController();
    controllers.set(threadId, controller);
    deps.markWorking(threadId);
    try {
        const resumed = await deps.resume(threadId, controller.signal);
        return { resumed, stopped: controller.signal.aborted };
    } finally {
        if (controllers.get(threadId) === controller) controllers.delete(threadId);
    }
}
