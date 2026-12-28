import { randomUUID } from 'node:crypto';
import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { homedir } from 'node:os';
import { syncTaskResultToCrew, syncTaskStatusToCrew } from './agentCrewService';
import { getWorkspaceRoot } from './utils';
import type { ReasoningEffort } from '../database-schema';

export type SubagentType = 'general-purpose' | 'statusline-setup' | 'Explore' | 'Plan' | 'alma-guide' | 'alma-operator' | 'coder';

export type TaskStatus = 'created' | 'resumed' | 'running' | 'completed' | 'failed';

export type TaskResult = {
    success: boolean;
    result: string;
    error?: string;
    completedAt: string;
    /**
     * Why it failed, in enough detail to act on. A bare `error` string is not
     * enough: a failed subagent used to record "An error occurred." and
     * nothing else, so the only way to guess at a cause was to correlate
     * timestamps against whatever else was being watched at the time.
     */
    failure?: {
        /** Error constructor name (AbortError, TypeError, APICallError…). */
        name?: string;
        /** Trimmed stack — where it threw, not just what it said. */
        stack?: string;
        /** The last tool the agent invoked before it died, and with what. */
        lastToolCall?: { name: string; state?: string; input?: string; output?: string };
        /** How many tool calls it got through — "died on the 10th" is a clue. */
        toolCallCount?: number;
    };
};

/**
 * Render an error's `cause` chain (plus undici-style `code` fields) as a
 * one-line suffix. Undici surfaces every mid-body death as the same opaque
 * `TypeError: terminated` — the actual reason (UND_ERR_BODY_TIMEOUT, SocketError
 * 'other side closed', an abort reason…) lives ONLY in the cause chain, and a
 * 0.0.973 field report of a subagent batch dying with nothing but 'terminated'
 * proved that dropping it makes the failure undiagnosable.
 */
export function formatCauseChain(error: unknown): string {
    const parts: string[] = [];
    let cur: unknown = error instanceof Error ? (error as Error & { cause?: unknown }).cause : undefined;
    let depth = 0;
    while (cur && depth < 4) {
        const e = cur as { name?: string; code?: string; message?: string; cause?: unknown };
        const name = typeof e.name === 'string' ? e.name : 'Error';
        const code = typeof e.code === 'string' ? ` [${e.code}]` : '';
        const msg = typeof e.message === 'string' ? e.message.slice(0, 200) : String(cur).slice(0, 200);
        parts.push(`${name}${code}: ${msg}`);
        cur = e.cause;
        depth += 1;
    }
    return parts.length ? ` ← ${parts.join(' ← ')}` : '';
}

/** Trim a value to a loggable one-liner without dragging a whole payload along. */
const briefValue = (v: unknown, max: number): string | undefined => {
    if (v === undefined || v === null) return undefined;
    const s = typeof v === 'string' ? v : JSON.stringify(v);
    if (!s) return undefined;
    return s.length > max ? `${s.slice(0, max)}…` : s;
};

/**
 * Turn whatever was thrown into a failure record worth reading.
 *
 * Kept here, and pure, because the interesting part is a judgement call that
 * should be made the same way everywhere and be testable on its own: an
 * abort is not a crash, the SDK's masked "An error occurred." is not a
 * message, and the tool the agent was in the middle of is usually the whole
 * answer.
 */
export function describeFailure(
    cause: unknown,
    ctx: { lastToolCall?: { name: string; state?: string; input?: unknown; output?: unknown }; toolCallCount?: number } = {}
): { message: string; isAbort: boolean; failure: NonNullable<TaskResult['failure']> } {
    const isAbort = cause instanceof Error && (cause.name === 'AbortError' || cause.message.includes('aborted'));
    const raw = cause instanceof Error ? cause.message : typeof cause === 'string' ? cause : '';
    // "An error occurred." is the AI SDK's placeholder for an error it refused
    // to disclose. Passing it along as the message is how a failure becomes
    // undiagnosable, so say plainly that the detail was lost upstream.
    const masked = /^an error occurred\.?$/i.test(raw.trim());
    const causeSuffix = formatCauseChain(cause);
    const message = isAbort
        ? 'Generation stopped'
        : masked
          ? `An error occurred (the provider stream reported no detail — see failure.lastToolCall and the task log)${causeSuffix}`
          : `${raw || 'Unknown error occurred'}${causeSuffix}`;

    return {
        message,
        isAbort,
        failure: {
            name: cause instanceof Error ? cause.name : typeof cause,
            stack: cause instanceof Error && cause.stack ? cause.stack.split('\n').slice(0, 12).join('\n') : undefined,
            lastToolCall: ctx.lastToolCall
                ? {
                      name: ctx.lastToolCall.name,
                      state: ctx.lastToolCall.state,
                      input: briefValue(ctx.lastToolCall.input, 400),
                      output: briefValue(ctx.lastToolCall.output, 400),
                  }
                : undefined,
            toolCallCount: ctx.toolCallCount,
        },
    };
}

/** A stream error as an Error: the provider's may be a plain `{message}` object. */
export function streamErrorOf(error: unknown): Error {
    if (error instanceof Error) return error;
    if (typeof error === 'string') return new Error(error);
    const message = (error as { message?: unknown } | null)?.message;
    if (typeof message === 'string' && message) return new Error(message);
    try {
        return new Error(JSON.stringify(error) ?? String(error));
    } catch {
        return new Error(String(error));
    }
}

const abortLike = (e: unknown) => e instanceof Error && (e.name === 'AbortError' || e.message.includes('aborted'));

/**
 * What a failed run is described by: a run that ends as an abort after the
 * provider's stream reported an error, with no one having stopped it (the
 * inbound signal never fired), failed because of that error — a 429 told as
 * "Generation stopped" sends the caller looking for who stopped it instead
 * of backing off (Discord: SongRenShuo).
 */
export function providerErrorWins(cause: unknown, providerError: Error | undefined, signal?: AbortSignal): unknown {
    // A real Stop during retry can leave an earlier transport error in the
    // stream observer. Only an explicit abort signal supersedes that error.
    if (signal?.aborted && signal.reason instanceof Error && signal.reason.name === 'AbortError') return signal.reason;
    if (!providerError || signal?.aborted || !abortLike(cause) || abortLike(providerError)) return cause;
    return providerError;
}

export type TaskRecord = {
    id: string;
    description: string;
    prompt: string;
    subagentType: SubagentType;
    agentProfileId?: string;
    agentProfileName?: string;
    agentExecutionMode?: SubagentType;
    missionId?: string;
    runId?: string;
    handoffId?: string;
    model?: string;
    /** Reasoning effort for `model` (from the managed agent profile); unset = provider default. */
    reasoningEffort?: ReasoningEffort;
    /**
     * The Task call's own reasoning_effort: applies to whichever model the run
     * gets (an inherited one too), where a profile's effort only goes with the
     * profile's own model.
     */
    reasoningEffortFromCaller?: boolean;
    /** The Task call's max_steps; unset = Settings → Agents (resolveSubagentMaxSteps). */
    maxSteps?: number;
    resumeFrom?: string;
    runInBackground?: boolean;
    parentThreadId?: string;
    parentMessageId?: string;
    parentToolCallId?: string;
    /**
     * Absolute workspace directory this task belongs to, captured at creation time.
     * Subagents resolve their cwd from this so they keep the parent thread's
     * workspace even when executed outside the originating AsyncLocalStorage
     * context (e.g. background resume after the turn ended or an app restart).
     */
    workspacePath?: string;
    status: TaskStatus;
    result?: TaskResult;
    createdAt: string;
    startedAt?: string;
    lastActivityAt?: string;
    updatedAt: string;
    /** Agent messages / execution log entries */
    messages?: Array<{ role: string; content: string; timestamp: string }>;
};

const TASKS_DIR = join(homedir(), '.config', 'alma', 'tasks');
const TASKS_FILE = join(TASKS_DIR, 'tasks.json');

const tasks = new Map<string, TaskRecord>();

// go-bridge(tasks): the Go server keeps a copy of these records
// (go-tasks-mirror.ts, server-go/internal/tasks). Every change below tells
// the listener which record changed; `messagesOnly` marks the in-memory log
// entries, which change on every streamed delta and may be sent coalesced.
type TaskChangeListener = (taskId: string, messagesOnly: boolean) => void;
let changeListener: TaskChangeListener | null = null;
const runningAgentIds = new Set<string>();

export function onTaskRecordChange(listener: TaskChangeListener | null): void {
    changeListener = listener;
}

function changed(taskId: string, messagesOnly = false): void {
    try {
        changeListener?.(taskId, messagesOnly);
    } catch (err) {
        console.error('[TaskManager] change listener error:', err);
    }
}

/** agentExecutor's runningAgents, as the Go copy needs it (isAgentRunning). */
export function noteTaskAgentRunning(taskId: string, running: boolean): void {
    if (running) runningAgentIds.add(taskId);
    else runningAgentIds.delete(taskId);
    changed(taskId);
}

export function isTaskAgentRunning(taskId: string): boolean {
    return runningAgentIds.has(taskId);
}

// ─── Persistence ────────────────────────────────────────────

// go-bridge(tasks): when the Go server writes these files (go-tasks-mirror.ts,
// server-go/internal/tasks/store.go), persistTasks and the log appends ask it
// to; a push it could not write comes back to persistTasksLocally and
// appendTaskLogLocally.
type TaskPersistence = { persist(): void; log(taskId: string, line: string): void };
let persistence: TaskPersistence | null = null;

export function setTaskPersistence(p: TaskPersistence | null): void {
    persistence = p;
}

function persistTasks(): void {
    if (persistence) persistence.persist();
    else persistTasksLocally();
}

export function persistTasksLocally(): void {
    try {
        if (!existsSync(TASKS_DIR)) mkdirSync(TASKS_DIR, { recursive: true });
        // Only persist recent tasks (last 7 days) to avoid unbounded growth
        const cutoff = Date.now() - 7 * 24 * 60 * 60 * 1000;
        const recent = Array.from(tasks.values()).filter(t => new Date(t.updatedAt).getTime() > cutoff);
        writeFileSync(TASKS_FILE, JSON.stringify(recent, null, 2));
    } catch (err) {
        console.error('[TaskManager] Failed to persist tasks:', err);
    }
}

function loadTasks(): void {
    try {
        if (!existsSync(TASKS_FILE)) return;
        const data = JSON.parse(readFileSync(TASKS_FILE, 'utf-8'));
        if (!Array.isArray(data)) return;
        for (const t of data) {
            if (t.id) tasks.set(t.id, t);
        }
        console.log(`[TaskManager] Loaded ${tasks.size} tasks from disk`);
    } catch (err) {
        console.error('[TaskManager] Failed to load tasks:', err);
    }
}

// Load on module init
loadTasks();

// Startup cleanup: mark all running/created tasks as failed
// (process died on restart, these agents are gone). A run the Go server
// drives alone (G32a, ALMA_GO_LIVE_TASKS) is alive: Node was woken mid-run.
const goLiveTasks = new Set((process.env.ALMA_GO_LIVE_TASKS ?? '').split(',').filter(Boolean));
let cleanedCount = 0;
for (const [, task] of tasks) {
    if (goLiveTasks.has(task.id)) continue;
    // resumed too: a resumed run is a running one (Discord: SongRenShuo)
    if (task.status === 'running' || task.status === 'created' || task.status === 'resumed') {
        task.status = 'completed';
        task.result = {
            success: false,
            result: '',
            error: 'Process terminated on app restart',
            completedAt: new Date().toISOString(),
        };
        syncTaskResultToCrew(task.id, task.result);
        cleanedCount++;
    }
}
if (cleanedCount > 0) {
    persistTasks();
    console.log(`[TaskManager] Cleaned up ${cleanedCount} zombie tasks from previous session`);
}

export function createTask(
    description: string,
    prompt: string,
    subagentType: SubagentType,
    model?: string,
    resumeFrom?: string,
    runInBackground?: boolean,
    metadata?: {
        agentProfileId?: string;
        agentProfileName?: string;
        agentExecutionMode?: SubagentType;
        missionId?: string;
        runId?: string;
        handoffId?: string;
        parentThreadId?: string;
        parentMessageId?: string;
        parentToolCallId?: string;
        workspacePath?: string;
        reasoningEffort?: ReasoningEffort;
        reasoningEffortFromCaller?: boolean;
        maxSteps?: number;
    }
): TaskRecord {
    const now = new Date().toISOString();
    const task: TaskRecord = {
        id: randomUUID(),
        description,
        prompt,
        subagentType,
        agentProfileId: metadata?.agentProfileId,
        agentProfileName: metadata?.agentProfileName,
        agentExecutionMode: metadata?.agentExecutionMode,
        missionId: metadata?.missionId,
        runId: metadata?.runId,
        handoffId: metadata?.handoffId,
        model,
        reasoningEffort: metadata?.reasoningEffort,
        ...(metadata?.reasoningEffortFromCaller ? { reasoningEffortFromCaller: true } : {}),
        resumeFrom,
        runInBackground,
        parentThreadId: metadata?.parentThreadId,
        parentMessageId: metadata?.parentMessageId,
        parentToolCallId: metadata?.parentToolCallId,
        // Capture the workspace from the ambient context at creation time. Callers
        // outside the workspace AsyncLocalStorage (e.g. resume) pass it explicitly.
        workspacePath: metadata?.workspacePath ?? getWorkspaceRoot(),
        status: resumeFrom ? 'resumed' : 'created',
        createdAt: now,
        updatedAt: now,
        // Last and only when set, so a record without one reads as before (the Go mirror's key order).
        ...(metadata?.maxSteps !== undefined ? { maxSteps: metadata.maxSteps } : {}),
    };
    tasks.set(task.id, task);
    persistTasks();
    changed(task.id);
    return task;
}

/**
 * go-bridge(task): a record the Go server built (native_task.go) — a new
 * task's keys in createTask's order, or the keys resumeTask and
 * updateTaskMetadata set on an existing one — goes into the map.
 */
export function adoptTaskFields(taskId: string, fields: Array<[string, unknown]>): TaskRecord {
    const task = (tasks.get(taskId) ?? {}) as Record<string, unknown>;
    for (const [k, v] of fields) task[k] = v;
    tasks.set(taskId, task as unknown as TaskRecord);
    persistTasks();
    changed(taskId);
    return task as unknown as TaskRecord;
}

/** The most of an earlier run's answer a resume carries back. */
export const RESUME_ANSWER_LIMIT = 20_000;

/**
 * What a resumed agent is told: its own earlier instructions and answer,
 * then the follow-up. The model call starts from the prompt alone, so a
 * resume that only swapped the prompt left the agent with no memory of its
 * run, while the Task tool promises its context is kept (Discord: jujuxia,
 * issue #786). Mirrored by resumedTaskPrompt in server-go/internal/turns.
 */
export function resumedTaskPrompt(earlier: string | undefined, result: TaskResult | undefined, followUp: string): string {
    if (!earlier?.trim()) return followUp;
    let answer = '';
    if (result?.success && result.result) {
        answer = result.result.length > RESUME_ANSWER_LIMIT ? result.result.slice(0, RESUME_ANSWER_LIMIT) + '\n[…cut]' : result.result;
        answer = `<your_answer>\n${answer}\n</your_answer>`;
    } else if (result && !result.success && result.error) {
        answer = `<how_it_ended>\nThe run stopped before it finished: ${result.error}\nIts work so far may be in the workspace; check before repeating anything with side effects.\n</how_it_ended>`;
    }
    return [
        'You are continuing your own earlier run of this task. Below is what you were asked then and what you answered; treat it as your memory of that run.',
        `<earlier_run>\n<instructions>\n${earlier}\n</instructions>${answer ? '\n' + answer : ''}\n</earlier_run>`,
        'Follow-up instructions:',
        followUp,
    ].join('\n\n');
}

export function resumeTask(taskId: string, prompt: string, runInBackground?: boolean): TaskRecord | undefined {
    const existing = tasks.get(taskId);
    if (!existing) return undefined;
    existing.prompt = resumedTaskPrompt(existing.prompt, existing.result, prompt);
    existing.status = 'resumed';
    // The last run's result belongs to that run: kept, TaskOutput would
    // report the new run as running with the old run's error (Discord:
    // SongRenShuo). Left undefined, not deleted: the key keeps its place,
    // as Go's copy keeps it (native_task.go).
    existing.result = undefined;
    existing.runInBackground = runInBackground;
    existing.updatedAt = new Date().toISOString();
    tasks.set(taskId, existing);
    persistTasks();
    changed(taskId);
    return existing;
}

export function isTaskStatusActive(status: TaskStatus | undefined): boolean {
    return status === 'running' || status === 'created' || status === 'resumed';
}

export function getTask(taskId: string): TaskRecord | undefined {
    return tasks.get(taskId);
}

/**
 * Refresh a task record from ~/.config/alma/tasks/tasks.json when the Go server
 * may have created or settled it without pushing into Node's in-memory Map
 * (e.g. a Node-less turn's subagent when Node was already up or woke mid-run).
 * Read-only with respect to disk: never overwrites a live Node run or newer
 * in-memory state.
 */
export function syncTaskFromDisk(taskId: string): TaskRecord | undefined {
    const existing = tasks.get(taskId);
    let diskTask: TaskRecord | undefined;
    try {
        if (existsSync(TASKS_FILE)) {
            const data = JSON.parse(readFileSync(TASKS_FILE, 'utf-8'));
            if (Array.isArray(data)) {
                // Match loadTasks() Map.set semantics: last record with matching id wins.
                for (const item of data) {
                    if (item && typeof item === 'object' && item.id === taskId) {
                        diskTask = item as TaskRecord;
                    }
                }
            }
        }
    } catch (err) {
        console.warn(`[TaskManager] Failed to sync task ${taskId} from disk:`, err);
    }

    if (!diskTask) return existing;
    if (!existing) {
        tasks.set(taskId, diskTask);
        return diskTask;
    }

    const diskMs = Date.parse(diskTask.updatedAt || '');
    const memMs = Date.parse(existing.updatedAt || '');
    const diskIsNewer = Number.isFinite(diskMs) && (!Number.isFinite(memMs) || diskMs > memMs);
    const diskSettledStaleRunning =
        !isTaskAgentRunning(taskId) &&
        isTaskStatusActive(existing.status) &&
        !isTaskStatusActive(diskTask.status) &&
        (!Number.isFinite(diskMs) || !Number.isFinite(memMs) || diskMs >= memMs);

    if (diskIsNewer || diskSettledStaleRunning) {
        if ((!diskTask.messages || diskTask.messages.length === 0) && existing.messages && existing.messages.length > 0) {
            diskTask.messages = existing.messages;
        }
        tasks.set(taskId, diskTask);
        return diskTask;
    }

    return existing;
}

export function updateTaskMetadata(
    taskId: string,
    metadata: Partial<
        Pick<
            TaskRecord,
            | 'missionId'
            | 'runId'
            | 'handoffId'
            | 'agentProfileId'
            | 'agentProfileName'
            | 'agentExecutionMode'
            | 'parentThreadId'
            | 'parentMessageId'
            | 'parentToolCallId'
        >
    >
): TaskRecord | undefined {
    const existing = tasks.get(taskId);
    if (!existing) return undefined;

    Object.assign(existing, metadata);
    existing.updatedAt = new Date().toISOString();
    tasks.set(taskId, existing);
    persistTasks();
    changed(taskId);
    return existing;
}

export function listTasks(): TaskRecord[] {
    return Array.from(tasks.values());
}

/** Find the subagent task spawned by a parent assistant message's Task tool call. */
export function findTaskByParentToolCallId(toolCallId: string, parentMessageId?: string): TaskRecord | undefined {
    if (!toolCallId) return undefined;
    let best: TaskRecord | undefined;
    let bestExact = false;
    for (const t of tasks.values()) {
        if (t.parentToolCallId !== toolCallId) continue;
        const exact = Boolean(parentMessageId && t.parentMessageId === parentMessageId);
        if (!best || (exact && !bestExact) || (exact === bestExact && (t.updatedAt || '') > (best.updatedAt || ''))) {
            best = t;
            bestExact = exact;
        }
    }
    return best;
}

export function updateTaskStatus(taskId: string, status: TaskStatus): TaskRecord | undefined {
    const existing = tasks.get(taskId);
    if (!existing) return undefined;
    const now = new Date().toISOString();
    existing.status = status;
    if (status === 'running') {
        existing.startedAt = now;
        existing.lastActivityAt = now;
    }
    existing.updatedAt = now;
    tasks.set(taskId, existing);
    persistTasks();
    changed(taskId);
    syncTaskStatusToCrew(taskId, status);
    return existing;
}

/**
 * A foreground run a steer moved to the background (foregroundTaskPromotion):
 * from now on it is a background task — its completion resumes the thread
 * (setupBackgroundTaskResume) and its live transcript is kept.
 */
export function markTaskRunInBackground(taskId: string): TaskRecord | undefined {
    const existing = tasks.get(taskId);
    if (!existing) return undefined;
    existing.runInBackground = true;
    existing.updatedAt = new Date().toISOString();
    persistTasks();
    changed(taskId);
    return existing;
}

const TASK_LOGS_DIR = join(TASKS_DIR, 'logs');

/** Append a message to a task's execution log — written immediately to per-task JSONL file. */
export function appendTaskMessage(taskId: string, role: string, content: string): void {
    const existing = tasks.get(taskId);
    if (!existing) return;
    if (!existing.messages) existing.messages = [];
    const now = new Date().toISOString();
    const entry = { role, content, timestamp: now };
    existing.messages.push(entry);
    existing.lastActivityAt = now;
    existing.updatedAt = now;
    changed(taskId, true);

    // Append to per-task JSONL file on disk (survives restarts)
    appendTaskLog(taskId, JSON.stringify(entry) + '\n');
}

function appendTaskLog(taskId: string, line: string): void {
    if (persistence) persistence.log(taskId, line);
    else appendTaskLogLocally(taskId, line);
}

export function appendTaskLogLocally(taskId: string, line: string): void {
    try {
        if (!existsSync(TASK_LOGS_DIR)) mkdirSync(TASK_LOGS_DIR, { recursive: true });
        appendFileSync(join(TASK_LOGS_DIR, `${taskId}.jsonl`), line);
    } catch (err) {
        console.error(`[TaskManager] Failed to append log for ${taskId}:`, err);
    }
}

/** Update the last message in-memory if it has the same role, otherwise append.
 *  Does NOT write to JSONL (streaming updates are transient; final value written on flush). */
export function updateLastTaskMessage(taskId: string, role: string, content: string): void {
    const existing = tasks.get(taskId);
    if (!existing) return;
    if (!existing.messages) existing.messages = [];

    const now = new Date().toISOString();
    const last = existing.messages[existing.messages.length - 1];
    if (last && last.role === role) {
        last.content = content;
        last.timestamp = now;
    } else {
        existing.messages.push({ role, content, timestamp: now });
    }
    existing.lastActivityAt = now;
    existing.updatedAt = now;
    changed(taskId, true);
}

/** Persist the last in-memory message to JSONL on disk (call when streaming text is finalized). */
export function flushLastTaskMessage(taskId: string): void {
    const existing = tasks.get(taskId);
    if (!existing?.messages?.length) return;
    const last = existing.messages[existing.messages.length - 1];
    appendTaskLog(taskId, JSON.stringify(last) + '\n');
}

/** Read persisted log entries for a task from disk. */
export function getTaskMessages(taskId: string): Array<{ role: string; content: string; timestamp: string }> {
    const logFile = join(TASK_LOGS_DIR, `${taskId}.jsonl`);
    if (!existsSync(logFile)) return [];
    try {
        return readFileSync(logFile, 'utf-8')
            .split('\n')
            .filter(Boolean)
            .map(line => JSON.parse(line));
    } catch {
        return [];
    }
}

// Task completion listeners for event-driven systems (e.g. MissionExecutor)
type TaskCompletionListener = (taskId: string, result: TaskResult) => void;
const completionListeners: TaskCompletionListener[] = [];
export function onTaskCompletion(listener: TaskCompletionListener): () => void {
    completionListeners.push(listener);
    return () => {
        const idx = completionListeners.indexOf(listener);
        if (idx >= 0) completionListeners.splice(idx, 1);
    };
}

export function updateTaskResult(taskId: string, result: TaskResult): TaskRecord | undefined {
    const existing = tasks.get(taskId);
    if (!existing) return undefined;
    const now = result.completedAt || new Date().toISOString();
    existing.result = result;
    existing.status = result.success ? 'completed' : 'failed';
    existing.lastActivityAt = now;
    existing.updatedAt = now;
    tasks.set(taskId, existing);
    persistTasks();
    changed(taskId);
    syncTaskResultToCrew(taskId, result);

    // Notify listeners (event-driven mission execution)
    notifyTaskCompletion(taskId, result);

    return existing;
}

/** updateTaskResult's completion listeners, for a result the Go server wrote (go-task-run.ts). */
export function notifyTaskCompletion(taskId: string, result: TaskResult): void {
    for (const listener of completionListeners) {
        try {
            listener(taskId, result);
        } catch (err) {
            console.error('[TaskManager] Completion listener error:', err);
        }
    }
}
