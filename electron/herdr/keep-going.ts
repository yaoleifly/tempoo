// Work a chat's agent goes on with by itself while it looks idle: a goal not
// yet reached, or a loop still scheduled. The sleep sweep (index.ts) leaves
// such a chat awake, since quitting the agent would end the loop or goal:
// Claude Code's session crons and wakeups die with the process, and neither
// Claude Code's nor Codex's goal moves while its agent is asleep.
//
// - Claude Code: `/goal` writes a `goal_status` attachment on every check
//   (`met`/`failed` end it; `/goal clear` writes one with `met: true`). `/loop`
//   is a ScheduleWakeup the agent calls again each round, or a CronCreate job
//   no CronDelete has cancelled (recurring jobs expire after 7 days). Claude
//   Code also notes what the session has armed in a `session_cron_carry`
//   attachment (its crons, its next wakeup), which wins over the calls before
//   it: an interrupt (Esc) cancels the pending wakeup with no call at all.
// - Codex: `/goal` keeps the thread's goal in `<CODEX_HOME>/goals_1.sqlite`
//   (thread_goals.status 'active' while it runs); its rollout's
//   `thread_goal_updated` events say the same where that database can't be read.
// - agy (Antigravity CLI): its schedule tool starts a cron job as a
//   background task, and its transcript notes it (`Task Description: Cron:
//   <expr>, Prompt: <text>`), each round (`sender=<task> … (iteration N)`),
//   and its end: a manage_task kill (`Task "<task>" cancelled.`), its last
//   round (`Cron schedule completed …`), or agy restarted (a notice on the
//   next turn). A kill from agy's /tasks view and a quit write nothing, so
//   the task panel on agy's screen (`● [08:51:36] cron (daily at 09:00)
//   running`) says which of them still run (agyScreenCrons).

import Database from 'better-sqlite3';
import { Cron } from 'croner';
import fs from 'fs';
import path from 'path';
import { type LineScan, scanLines } from './line-scan';

/** Why a chat stays awake, or null when nothing of its own is coming. */
export type OngoingWork = 'goal' | 'loop' | null;

/** The transcript format whose goal or loop `OngoingScan` reads for an agent; pi and omp write the same one. null: none read. */
export function ongoingKind(agent: string | null | undefined): 'claude' | 'codex' | 'pi' | null {
    if (agent === 'claude' || agent === 'codex') return agent;
    return agent === 'pi' || agent === 'omp' ? 'pi' : null;
}

/** One check of a Claude Code goal: whether it was met and why not. */
export interface GoalCheck {
    at: number;
    met: boolean;
    reason: string;
}

/** A chat's goal as its agent keeps it, for the chat's Goal chip (GET /api/herdr/ongoing). */
export interface OngoingGoal {
    objective: string;
    /** active, met, failed (Claude Code); active, paused, blocked, usage_limited, budget_limited, complete (Codex); active, paused, budget-limited, complete, dropped (omp). */
    status: string;
    /** When it was set, and when it last changed or was checked (ms). */
    since: number;
    at: number;
    /** Claude Code: the checks so far, the last one, and up to four before it (newest first). */
    checks: number;
    last: GoalCheck | null;
    earlier: GoalCheck[];
    /** Codex and omp: what it has spent of its budget. */
    tokenBudget?: number | null;
    tokensUsed?: number;
    timeUsedSeconds?: number;
}

/** A chat's loop: what it runs, how often, and when next (ms). */
export interface OngoingLoop {
    prompt: string;
    /** A /loop's wakeup: the seconds it last waited; null for a cron job. */
    every: number | null;
    cron: string | null;
    next: number | null;
    /** Rounds done, when the first began and the last ended. */
    runs: number;
    since: number;
    last: number | null;
}

export interface OngoingDetail {
    goal: OngoingGoal | null;
    loop: OngoingLoop | null;
}

/** A goal met or failed stays shown this long at most, or until the next prompt. */
export const GOAL_ENDED_SHOWN_MS = 24 * 60 * 60 * 1000;
/** Codex keeps no prompt time we read: a goal it completed stays shown this long. */
const CODEX_COMPLETE_SHOWN_MS = 30 * 60 * 1000;

/** Claude Code expires a recurring cron job after this long (recurringMaxAgeMs). */
export const CRON_RECURRING_MAX_MS = 7 * 24 * 60 * 60 * 1000;
/**
 * A goal neither reached nor cleared and not checked for this long was left
 * behind (the person stopped the agent and went on elsewhere): it no longer
 * keeps the chat awake, as Claude Code's recurring jobs end after as long.
 */
export const GOAL_STALE_MS = CRON_RECURRING_MAX_MS;
/** A one-time cron job fires once and is gone; it counts as coming this long at most. */
export const CRON_ONE_SHOT_MS = 6 * 60 * 60 * 1000;
/** ScheduleWakeup's delay is clamped to this. */
const WAKEUP_MAX_MS = 60 * 60 * 1000;
/** A loop's round that schedules the next wakeup this long after it came started a new loop. */
const LOOP_ROUND_MAX_MS = 6 * 60 * 60 * 1000;
/** A wakeup this late has not come (the agent was busy, or it was cancelled). */
const WAKEUP_SLACK_MS = 10 * 60 * 1000;

interface CronJob {
    at: number;
    recurring: boolean;
    cron?: string;
    prompt?: string;
}

interface ClaudeState {
    /** The goal's condition while one is set and not reached. */
    goal: string | null;
    /** When the goal was last set or checked. */
    goalAt: number;
    /** The goal's detail: set when, its checks; or the one just met or failed. */
    goalSince?: number;
    goalChecks?: GoalCheck[];
    goalCount?: number;
    goalEnded?: OngoingGoal | null;
    /** When the person last sent a prompt. */
    promptAt?: number;
    /** When the last scheduled wakeup is due. */
    wakeupDue: number | null;
    wakeupCall: string | null;
    /** The /loop the wakeups belong to: its prompt, delay, rounds. */
    wakeupPrompt?: string;
    wakeupEvery?: number | null;
    wakeupRuns?: number;
    wakeupSince?: number;
    wakeupLast?: number | null;
    /** Cron jobs created and not cancelled: id → when, and whether it repeats. */
    crons: Map<string, CronJob>;
    /** Calls waiting on their result: tool_use id → what it was. */
    pending: Map<string, { name: string; at: number; jobId?: string; cron?: string; prompt?: string; recurring?: boolean }>;
}

interface CodexState {
    status: string | null;
    at: number;
    objective?: string;
}

/** An omp (pi) session's goal mode, as its latest `mode_change` entry left it. */
interface PiState {
    /** goal, goal_paused, none, plan…: the session's mode. */
    mode: string | null;
    goal: OngoingGoal | null;
}

type Scan<S> = LineScan<S>;

/** A transcript longer than this is first read from LOOKBACK_MS before its last line, not from its start. */
const SKIP_OLD_OVER = 64 * 1024 * 1024;
/**
 * Nothing older than this keeps a chat going: a goal not checked for
 * GOAL_STALE_MS is stale, and a recurring cron job expires as soon.
 */
const LOOKBACK_MS = GOAL_STALE_MS + 24 * 60 * 60 * 1000;
const TIMESTAMP = Buffer.from('"timestamp":"');

/** The time of the first line starting in [pos, pos + 256 KB), or null. */
function timeAfter(fd: number, pos: number, size: number): number | null {
    const buf = Buffer.alloc(Math.min(256 * 1024, size - pos));
    const n = fs.readSync(fd, buf, 0, buf.length, pos);
    const b = buf.subarray(0, n);
    const nl = pos === 0 ? -1 : b.indexOf(0x0a);
    if (pos !== 0 && nl < 0) return null;
    return timeIn(b, nl + 1, false);
}

/** The first (or, with `last`, the last) timestamp in `b` from `from` on. */
function timeIn(b: Buffer, from: number, last: boolean): number | null {
    const i = last ? b.lastIndexOf(TIMESTAMP) : b.indexOf(TIMESTAMP, from);
    if (i < from) return null;
    const start = i + TIMESTAMP.length;
    const end = b.indexOf(0x22, start);
    if (end < 0 || end - start > 40) return null;
    const t = Date.parse(b.toString('latin1', start, end));
    return Number.isFinite(t) ? t : null;
}

/**
 * Where to begin reading a long transcript: about LOOKBACK_MS before its
 * last line, by its lines' timestamps (they only go forward). 0 when its
 * times can't be read.
 */
export function recentStart(fd: number, size: number, lookback = LOOKBACK_MS): number {
    const tail = Buffer.alloc(Math.min(size, 1024 * 1024));
    fs.readSync(fd, tail, 0, tail.length, size - tail.length);
    const last = timeIn(tail, 0, true);
    if (last === null) return 0;
    const since = last - lookback;
    // The last position whose next line is still older than `since`.
    let lo = 0;
    let hi = size;
    while (hi - lo > 1024 * 1024) {
        const mid = Math.floor((lo + hi) / 2);
        const t = timeAfter(fd, mid, size);
        if (t !== null && t < since) lo = mid;
        else hi = mid; // newer, or unknown: begin earlier rather than miss it
    }
    return lo;
}

const USER = Buffer.from('"type":"user"');
const TOOL_RESULT = Buffer.from('tool_result');
const CLAUDE_MARKS = ['goal_status', 'ScheduleWakeup', 'Cron', 'session_cron_carry'].map(m => Buffer.from(m));
/** foldClaudeLine's own first test, on the line's bytes: most lines are passed over unread. */
function claudeWants(s: ClaudeState, b: Buffer): boolean {
    const result = b.includes(TOOL_RESULT);
    if (result ? s.pending.size > 0 : b.includes(USER)) return true;
    return CLAUDE_MARKS.some(m => b.includes(m));
}

function textOf(content: unknown): string {
    if (typeof content === 'string') return content;
    if (Array.isArray(content))
        return content.map(c => (c && typeof c === 'object' && typeof (c as { text?: unknown }).text === 'string' ? (c as { text: string }).text : '')).join('\n');
    return '';
}

function timeOf(line: { timestamp?: unknown }): number {
    const t = typeof line.timestamp === 'string' ? Date.parse(line.timestamp) : NaN;
    return Number.isFinite(t) ? t : Date.now();
}

/** A time as Claude Code writes one: ms since the epoch or an ISO string. */
function msOf(v: unknown): number | null {
    const t = typeof v === 'number' ? v : typeof v === 'string' ? (/^\d+$/.test(v) ? Number(v) : Date.parse(v)) : NaN;
    return Number.isFinite(t) && t > 0 ? t : null;
}

/** Folds one Claude Code transcript line into the state. */
export function foldClaudeLine(s: ClaudeState, raw: string): void {
    const prompt = raw.includes('"type":"user"') && !raw.includes('tool_result');
    if (!prompt && !raw.includes('goal_status') && !raw.includes('ScheduleWakeup') && !raw.includes('Cron') && !raw.includes('session_cron_carry') && !(s.pending.size && raw.includes('tool_result'))) return;
    let line: {
        type?: string;
        isMeta?: unknown;
        timestamp?: unknown;
        attachment?: {
            type?: string;
            met?: unknown;
            failed?: unknown;
            sentinel?: unknown;
            condition?: unknown;
            reason?: unknown;
            tasks?: unknown;
            wakeup?: { scheduledFor?: unknown } | null;
        };
        message?: { content?: unknown };
    };
    try {
        line = JSON.parse(raw);
    } catch {
        return;
    }
    if (line.type === 'user' && line.isMeta !== true) {
        const text = textOf(line.message?.content).trim();
        // The person's own words, not a command's echo or a reminder.
        if (text && !text.startsWith('<')) s.promptAt = timeOf(line);
    }
    if (line.type === 'attachment' && line.attachment?.type === 'goal_status') {
        const a = line.attachment;
        const at = timeOf(line);
        const condition = typeof a.condition === 'string' ? a.condition : '';
        const reason = typeof a.reason === 'string' ? a.reason : '';
        const ended = a.met === true || a.failed === true || !condition;
        if (ended) {
            // `/goal clear` writes a sentinel with met: true: no outcome to show.
            s.goalEnded =
                condition && a.sentinel !== true
                    ? {
                          objective: condition,
                          status: a.failed === true ? 'failed' : 'met',
                          since: s.goal === condition ? (s.goalSince ?? at) : at,
                          at,
                          checks: (s.goal === condition ? (s.goalCount ?? 0) : 0) + 1,
                          last: { at, met: a.met === true, reason },
                          earlier: s.goal === condition ? [...(s.goalChecks ?? [])].reverse().slice(0, 4) : [],
                      }
                    : null;
            s.goal = null;
        } else {
            if (s.goal !== condition) {
                s.goalSince = at;
                s.goalChecks = [];
                s.goalCount = 0;
            }
            s.goal = condition;
            s.goalEnded = null;
            if (a.sentinel !== true) {
                s.goalCount = (s.goalCount ?? 0) + 1;
                s.goalChecks = [...(s.goalChecks ?? []), { at, met: false, reason }].slice(-5);
            }
        }
        s.goalAt = at;
        return;
    }
    if (line.type === 'attachment' && line.attachment?.type === 'session_cron_carry') {
        const a = line.attachment;
        const at = timeOf(line);
        s.crons = new Map();
        for (const t of Array.isArray(a.tasks) ? (a.tasks as { id?: unknown; createdAt?: unknown; recurring?: unknown; cron?: unknown; prompt?: unknown }[]) : []) {
            if (!t || typeof t.id !== 'string') continue;
            s.crons.set(t.id, {
                at: msOf(t.createdAt) ?? at,
                recurring: t.recurring === true,
                ...(typeof t.cron === 'string' ? { cron: t.cron } : {}),
                ...(typeof t.prompt === 'string' ? { prompt: t.prompt } : {}),
            });
        }
        s.wakeupDue = msOf(a.wakeup?.scheduledFor);
        s.wakeupCall = null;
        return;
    }
    const content = line.message?.content;
    if (!Array.isArray(content)) return;
    const at = timeOf(line);
    for (const b of content as { type?: string; id?: string; name?: string; input?: Record<string, unknown>; tool_use_id?: string; is_error?: unknown; content?: unknown }[]) {
        if (!b || typeof b !== 'object') continue;
        if (b.type === 'tool_use' && typeof b.id === 'string') {
            if (b.name === 'ScheduleWakeup') {
                if (b.input?.stop === true) {
                    s.wakeupDue = null;
                    s.wakeupCall = null;
                } else {
                    const delay = Number(b.input?.delaySeconds);
                    const wait = Math.min(Math.max(Number.isFinite(delay) ? delay : 0, 60) * 1000, WAKEUP_MAX_MS);
                    // A wakeup while none is pending starts the loop's count over
                    // (a round may take a while before it schedules the next).
                    if (s.wakeupDue === null || at > s.wakeupDue + LOOP_ROUND_MAX_MS || !s.wakeupRuns) {
                        s.wakeupRuns = 0;
                        s.wakeupSince = at;
                    }
                    s.wakeupRuns = (s.wakeupRuns ?? 0) + 1;
                    s.wakeupLast = at;
                    s.wakeupEvery = wait / 1000;
                    if (typeof b.input?.prompt === 'string') s.wakeupPrompt = b.input.prompt;
                    s.wakeupDue = at + wait;
                    s.wakeupCall = b.id;
                }
                s.pending.set(b.id, { name: 'ScheduleWakeup', at });
            } else if (b.name === 'CronCreate') {
                s.pending.set(b.id, {
                    name: 'CronCreate',
                    at,
                    ...(typeof b.input?.cron === 'string' ? { cron: b.input.cron } : {}),
                    ...(typeof b.input?.prompt === 'string' ? { prompt: b.input.prompt } : {}),
                });
            } else if (b.name === 'CronDelete' && typeof b.input?.id === 'string') {
                s.pending.set(b.id, { name: 'CronDelete', at, jobId: b.input.id });
            }
        } else if (b.type === 'tool_result' && typeof b.tool_use_id === 'string') {
            const call = s.pending.get(b.tool_use_id);
            if (!call) continue;
            s.pending.delete(b.tool_use_id);
            const failed = b.is_error === true;
            if (call.name === 'ScheduleWakeup') {
                if (failed && s.wakeupCall === b.tool_use_id) {
                    s.wakeupDue = null;
                    s.wakeupCall = null;
                }
            } else if (call.name === 'CronCreate') {
                const m = failed ? null : /Scheduled (recurring job|one-shot task) ([^\s(]+)/.exec(textOf(b.content));
                if (m)
                    s.crons.set(m[2].replace(/\.$/, ''), {
                        at: call.at,
                        recurring: m[1] === 'recurring job',
                        ...(call.cron ? { cron: call.cron } : {}),
                        ...(call.prompt ? { prompt: call.prompt } : {}),
                    });
            } else if (call.name === 'CronDelete' && !failed && call.jobId) {
                s.crons.delete(call.jobId);
            }
        }
    }
}

/** What a Claude Code transcript still has coming, as of `now`. */
export function claudeOngoing(s: ClaudeState, now: number): OngoingWork {
    if (s.goal && now - s.goalAt < GOAL_STALE_MS) return 'goal';
    if (s.wakeupDue !== null && now < s.wakeupDue + WAKEUP_SLACK_MS) return 'loop';
    for (const job of s.crons.values()) if (now - job.at < (job.recurring ? CRON_RECURRING_MAX_MS : CRON_ONE_SHOT_MS)) return 'loop';
    return null;
}

/** When a cron expression next fires after `now`, in local time; null when it can't be read. */
export function cronNext(expr: string, now: number): number | null {
    try {
        return new Cron(expr, { paused: true }).nextRun(new Date(now))?.getTime() ?? null;
    } catch {
        return null;
    }
}

/** What a Claude Code transcript's goal and loop are, as of `now`. */
export function claudeDetail(s: ClaudeState, now: number): OngoingDetail {
    let goal: OngoingGoal | null = null;
    if (s.goal && now - s.goalAt < GOAL_STALE_MS) {
        const checks = s.goalChecks ?? [];
        goal = {
            objective: s.goal,
            status: 'active',
            since: s.goalSince ?? s.goalAt,
            at: s.goalAt,
            checks: s.goalCount ?? 0,
            last: checks.length ? checks[checks.length - 1] : null,
            earlier: checks.slice(0, -1).reverse().slice(0, 4),
        };
    } else if (s.goalEnded && now - s.goalEnded.at < GOAL_ENDED_SHOWN_MS && !((s.promptAt ?? 0) > s.goalEnded.at)) {
        goal = s.goalEnded;
    }
    let loop: OngoingLoop | null = null;
    if (s.wakeupDue !== null && now < s.wakeupDue + WAKEUP_SLACK_MS) {
        loop = {
            prompt: s.wakeupPrompt ?? '',
            every: s.wakeupEvery ?? null,
            cron: null,
            next: s.wakeupDue,
            runs: s.wakeupRuns ?? 0,
            since: s.wakeupSince ?? s.wakeupDue,
            last: s.wakeupLast ?? null,
        };
    } else {
        let newest: CronJob | null = null;
        for (const job of s.crons.values())
            if (now - job.at < (job.recurring ? CRON_RECURRING_MAX_MS : CRON_ONE_SHOT_MS) && (!newest || job.at > newest.at)) newest = job;
        if (newest)
            loop = {
                prompt: newest.prompt ?? '',
                every: null,
                cron: newest.cron ?? null,
                next: newest.cron ? cronNext(newest.cron, now) : null,
                runs: 0,
                since: newest.at,
                last: null,
            };
    }
    return { goal, loop };
}

/** A Codex goal shown: one still going, or done a moment ago. */
function codexShown(g: OngoingGoal, now: number): boolean {
    if (g.status === 'complete') return now - g.at < CODEX_COMPLETE_SHOWN_MS;
    return now - g.at < GOAL_STALE_MS;
}

/** Folds one Codex rollout line into the state (thread_goal_updated). */
export function foldCodexLine(s: CodexState, raw: string): void {
    if (!raw.includes('thread_goal')) return;
    try {
        const line = JSON.parse(raw) as { type?: string; timestamp?: unknown; payload?: { type?: string; goal?: { status?: unknown; objective?: unknown } | null } };
        if (line.payload?.type !== 'thread_goal_updated') return;
        const status = line.payload.goal?.status;
        s.status = typeof status === 'string' ? status : null;
        const objective = line.payload.goal?.objective;
        s.objective = typeof objective === 'string' ? objective : undefined;
        s.at = timeOf(line as { timestamp?: unknown });
    } catch {
        /* not a whole line */
    }
}

const PI_MARK = Buffer.from('"mode_change"');

/**
 * Folds one omp session line into the state. omp's goal mode writes a
 * `mode_change` entry each time the goal is set, paused, resumed, met or
 * dropped: `{type:"mode_change", timestamp, mode:"goal"|"goal_paused"|"none"…,
 * data:{goal:{objective, status, tokensUsed, …, createdAt, updatedAt}}}`.
 * While the mode is `goal` and the goal `active`, omp starts the next round
 * by itself a moment after one ends (interactive-mode's goal continuation).
 */
export function foldPiLine(s: PiState, raw: string): void {
    if (!raw.includes('"mode_change"')) return;
    try {
        const line = JSON.parse(raw) as { type?: string; timestamp?: unknown; mode?: unknown; data?: { goal?: Record<string, unknown> | null } | null };
        if (line.type !== 'mode_change') return;
        s.mode = typeof line.mode === 'string' ? line.mode : null;
        const g = line.data?.goal;
        const at = timeOf(line);
        if (g && typeof g === 'object') {
            const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : undefined);
            s.goal = {
                objective: typeof g.objective === 'string' ? g.objective : '',
                status: typeof g.status === 'string' ? g.status : 'active',
                since: msOf(g.createdAt) ?? at,
                at: Math.max(msOf(g.updatedAt) ?? 0, at),
                checks: 0,
                last: null,
                earlier: [],
                tokenBudget: num(g.tokenBudget) ?? null,
                tokensUsed: num(g.tokensUsed) ?? 0,
                timeUsedSeconds: num(g.timeUsedSeconds) ?? 0,
            };
        } else if (s.goal && s.mode !== 'goal') {
            // Out of goal mode with no goal said: the one there was no longer runs.
            s.goal = { ...s.goal, status: s.goal.status === 'active' ? 'paused' : s.goal.status, at };
        }
    } catch {
        /* not a whole line */
    }
}

/** Whether an omp session's goal goes on: goal mode, the goal active, and not stale. */
export function piOngoing(s: PiState, now: number): boolean {
    return s.mode === 'goal' && s.goal?.status === 'active' && now - s.goal.at < GOAL_STALE_MS;
}

/**
 * How long after its transcript was last written an omp pane in an
 * ongoing goal is still taken as between two rounds: omp starts the next
 * round 800ms after one ends, but holds it back when the round before made
 * no progress or something waits in the composer, and then writes nothing.
 */
export const PI_GOAL_GAP_MS = 30_000;

/**
 * Whether an omp (or pi) pane herdr calls done is only between two rounds
 * of its goal: the goal goes on and the transcript was written to a moment
 * ago. The chat isn't settled then, and its end of round isn't "Finished"
 * (X: @Orz_C).
 */
export function piGoalBetweenRounds(goalGoesOn: boolean, writtenAt: number, now: number): boolean {
    return goalGoesOn && now - writtenAt < PI_GOAL_GAP_MS;
}

/** A Codex thread's goal in `<home>/goals_1.sqlite` (its status, when it last changed); undefined when that database can't be read. */
export function codexGoalStatus(home: string, threadId: string): { status: string; at: number } | null | undefined {
    const file = path.join(home, 'goals_1.sqlite');
    if (!fs.existsSync(file)) return undefined;
    let db: Database.Database | null = null;
    try {
        db = new Database(file, { readonly: true, fileMustExist: true });
        const row = db.prepare('SELECT status, updated_at_ms FROM thread_goals WHERE thread_id = ?').get(threadId) as
            | { status?: unknown; updated_at_ms?: unknown }
            | undefined;
        return typeof row?.status === 'string' ? { status: row.status, at: Number(row.updated_at_ms) || 0 } : null;
    } catch {
        return undefined;
    } finally {
        db?.close();
    }
}

/** A Codex thread's whole goal row in `<home>/goals_1.sqlite`; undefined when that database can't be read. */
export function codexGoal(home: string, threadId: string): OngoingGoal | null | undefined {
    const file = path.join(home, 'goals_1.sqlite');
    if (!fs.existsSync(file)) return undefined;
    let db: Database.Database | null = null;
    try {
        db = new Database(file, { readonly: true, fileMustExist: true });
        const row = db
            .prepare('SELECT objective, status, token_budget, tokens_used, time_used_seconds, created_at_ms, updated_at_ms FROM thread_goals WHERE thread_id = ?')
            .get(threadId) as Record<string, unknown> | undefined;
        if (!row || typeof row.status !== 'string') return null;
        const n = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : Number(v) || 0);
        return {
            objective: typeof row.objective === 'string' ? row.objective : '',
            status: row.status,
            since: n(row.created_at_ms),
            at: n(row.updated_at_ms),
            checks: 0,
            last: null,
            earlier: [],
            tokenBudget: row.token_budget === null || row.token_budget === undefined ? null : n(row.token_budget),
            tokensUsed: n(row.tokens_used),
            timeUsedSeconds: n(row.time_used_seconds),
        };
    } catch {
        return undefined;
    } finally {
        db?.close();
    }
}

/** The Codex home a rollout lies in (`<home>/sessions/YYYY/MM/DD/rollout-….jsonl`). */
export function codexHomeOf(rollout: string): string | null {
    const parts = path.resolve(rollout).split(path.sep);
    const i = parts.lastIndexOf('sessions');
    return i > 0 && parts.length - i === 5 ? parts.slice(0, i).join(path.sep) || path.sep : null;
}

/** An agy cron job its transcript has started and not seen end. */
export interface AgyCron {
    /** agy's task id, `<conversation>/task-N`. */
    task: string;
    cron: string;
    prompt: string;
    /** When it was started, and its rounds so far (ms). */
    at: number;
    runs: number;
    last: number | null;
}

interface AgyState {
    crons: Map<string, AgyCron>;
}

const AGY_MARKS = ['Task Description: Cron:', ' cancelled.', 'sender='].map(m => Buffer.from(m));
const AGY_STARTED = /task id: (\S+)\s*\nTask Description: Cron: (.+?), Prompt: ([\s\S]*?)(?:\nTask logs are available at:|$)/;
const AGY_CANCELLED = /^Task "([^"]+)" cancelled\./m;
const AGY_MESSAGE = /\[Message\] timestamp=(\S+) sender=(\S+) [^\n]*?content=([^\n]*)/g;
const AGY_RESTARTED = '[Notice] All your subagents and background tasks have been stopped';

/** Folds one agy transcript.jsonl line into its cron jobs. */
export function foldAgyLine(s: AgyState, raw: string): void {
    let line: { type?: unknown; created_at?: unknown; content?: unknown };
    try {
        line = JSON.parse(raw);
    } catch {
        return;
    }
    const content = typeof line.content === 'string' ? line.content : '';
    if (!content) return;
    const t = typeof line.created_at === 'string' ? Date.parse(line.created_at) : NaN;
    const at = Number.isFinite(t) ? t : Date.now();
    if (line.type === 'GENERIC') {
        const started = AGY_STARTED.exec(content);
        if (started) {
            s.crons.set(started[1], { task: started[1], cron: started[2].trim(), prompt: started[3].trim(), at, runs: 0, last: null });
            return;
        }
        const cancelled = AGY_CANCELLED.exec(content);
        if (cancelled) s.crons.delete(cancelled[1]);
        return;
    }
    if (line.type !== 'SYSTEM_MESSAGE') return;
    if (content.includes(AGY_RESTARTED)) {
        s.crons.clear();
        return;
    }
    for (const m of content.matchAll(AGY_MESSAGE)) {
        const job = s.crons.get(m[2]);
        if (!job) continue;
        if (m[3].startsWith('Cron schedule completed')) {
            s.crons.delete(m[2]);
            continue;
        }
        const round = /\(iteration (\d+)\)\s*$/.exec(m[3]);
        if (!round) continue;
        const when = Date.parse(m[1]);
        job.runs = Number(round[1]);
        job.last = Number.isFinite(when) ? when : at;
    }
}

/**
 * How many cron jobs agy's task panel shows running, from its screen; null
 * when the screen can't tell (no footer, or more tasks than rows shown).
 */
export function agyScreenCrons(screen: string): number | null {
    let rows = 0;
    let crons = 0;
    let footer = false;
    let tasks: number | null = null;
    for (const raw of screen.split('\n')) {
        const t = raw.replace(/[│┃║]/g, '').trim();
        if (!t) continue;
        if (/^[●○◉◌•]\s*\[\d{1,2}:\d{2}(:\d{2})?\]\s/.test(t)) {
            rows++;
            if (/\]\s+cron\b/.test(t) && !/\b(completed|cancell?ed|failed|killed|stopped)\s*$/.test(t)) crons++;
            continue;
        }
        if (t.startsWith('? for shortcuts')) footer = true;
        const n = /\b(\d+) task\(s\)/.exec(t);
        if (n) tasks = Number(n[1]);
    }
    if (tasks !== null && tasks > rows) return null;
    if (rows > 0) return crons;
    return footer && tasks === null ? 0 : null;
}

/**
 * An agy chat's loop: of the cron jobs its transcript has running (oldest
 * first), the newest `onScreen` (as many as its screen shows; null: all),
 * the one that fires next.
 */
export function agyLoop(crons: AgyCron[], onScreen: number | null, now: number): OngoingLoop | null {
    const live = onScreen === null ? crons.filter(c => now - c.at < CRON_RECURRING_MAX_MS) : onScreen > 0 ? crons.slice(-onScreen) : [];
    let pick: { job: AgyCron; next: number | null } | null = null;
    for (const job of live) {
        const next = cronNext(job.cron, now);
        if (!pick || (next !== null && (pick.next === null || next < pick.next))) pick = { job, next };
    }
    if (!pick) return null;
    const { job, next } = pick;
    return { prompt: job.prompt, every: null, cron: job.cron, next, runs: job.runs, since: job.at, last: job.last };
}

/**
 * Reads transcripts for loops and goals, each from where it was left: a
 * session file only grows, so a sweep reads only what was added.
 */
export class OngoingScan {
    private readonly claude = new Map<string, Scan<ClaudeState>>();
    private readonly codex = new Map<string, Scan<CodexState>>();
    private readonly agy = new Map<string, Scan<AgyState>>();
    private readonly pi = new Map<string, Scan<PiState>>();

    /** The cron jobs an agy transcript has running, oldest first. */
    agyCrons(file: string): AgyCron[] {
        const scan = this.read(this.agy, file, () => ({ crons: new Map() }), foldAgyLine, (_s, b) => AGY_MARKS.some(m => b.includes(m)));
        return scan ? [...scan.state.crons.values()].sort((a, b) => a.at - b.at) : [];
    }

    /** The same, for the sleep sweep: a long transcript is read whole first. */
    async agyCronsWhole(file: string): Promise<AgyCron[]> {
        const crons = this.agyCrons(file);
        const reading = this.agy.get(file)?.reading;
        if (!reading) return crons;
        await reading;
        return this.agyCrons(file);
    }

    /** A chat's ongoing work: `agent` is the pane's, `file` its transcript, `sessionId` the agent's id. */
    of(agent: string, file: string, sessionId: string, now = Date.now()): OngoingWork {
        if (agent === 'claude') {
            const scan = this.readClaude(file);
            return scan ? claudeOngoing(scan.state, now) : null;
        }
        if (agent === 'codex') {
            const home = codexHomeOf(file);
            // Codex counts the goal's time while it works, so a running goal's row moves.
            const active = (g: { status: string | null; at: number } | null | undefined) => g?.status === 'active' && now - g.at < GOAL_STALE_MS;
            const row = home ? codexGoalStatus(home, sessionId) : undefined;
            if (row !== undefined) return active(row) ? 'goal' : null;
            const scan = this.read(this.codex, file, () => ({ status: null, at: 0 }), foldCodexLine);
            return active(scan?.state) ? 'goal' : null;
        }
        if (agent === 'pi' || agent === 'omp') {
            const scan = this.readPi(file);
            return scan && piOngoing(scan.state, now) ? 'goal' : null;
        }
        return null;
    }

    /** A chat's goal and loop in full, for its Goal chip; null when it has neither. */
    detail(agent: string, file: string, sessionId: string, now = Date.now()): OngoingDetail | null {
        let d: OngoingDetail | null = null;
        if (agent === 'claude') {
            const scan = this.readClaude(file);
            d = scan ? claudeDetail(scan.state, now) : null;
        } else if (agent === 'codex') {
            const home = codexHomeOf(file);
            let goal = home ? codexGoal(home, sessionId) : undefined;
            if (goal === undefined) {
                const scan = this.read(this.codex, file, () => ({ status: null, at: 0 }), foldCodexLine);
                const st = scan?.state;
                goal = st?.status
                    ? { objective: st.objective ?? '', status: st.status, since: st.at, at: st.at, checks: 0, last: null, earlier: [] }
                    : null;
            }
            d = { goal: goal && codexShown(goal, now) ? goal : null, loop: null };
        } else if (agent === 'pi' || agent === 'omp') {
            const goal = this.readPi(file)?.state.goal ?? null;
            d = { goal: goal && codexShown(goal, now) ? goal : null, loop: null };
        }
        return d && (d.goal || d.loop) ? d : null;
    }

    /**
     * The same as `of`, for the sleep sweep: while a long transcript is
     * still being read it waits for it, so a loop not yet read is never
     * taken for none.
     */
    async ofWhole(agent: string, file: string, sessionId: string, now?: number): Promise<OngoingWork> {
        const work = this.of(agent, file, sessionId, now);
        const reading = (this.claude.get(file) ?? this.codex.get(file) ?? this.pi.get(file))?.reading;
        if (!reading) return work;
        await reading;
        return this.of(agent, file, sessionId, now);
    }

    private readClaude(file: string): Scan<ClaudeState> | null {
        return this.read(this.claude, file, () => ({ goal: null, goalAt: 0, wakeupDue: null, wakeupCall: null, crons: new Map(), pending: new Map() }), foldClaudeLine, claudeWants);
    }

    private readPi(file: string): Scan<PiState> | null {
        return this.read(this.pi, file, () => ({ mode: null, goal: null }), foldPiLine, (_s, b) => b.includes(PI_MARK));
    }

    private read<S>(cache: Map<string, Scan<S>>, file: string, fresh: () => S, fold: (s: S, line: string) => void, wants?: (s: S, line: Buffer) => boolean): Scan<S> | null {
        // Lines are cut at newline bytes, which never fall inside a UTF-8
        // character; only a line the fold wants is made a string.
        return scanLines(cache, file, fresh, (st, line) => {
            if (!wants || wants(st, line)) fold(st, line.toString('utf8'));
        }, { startAt: (fd, size) => (size > SKIP_OLD_OVER ? recentStart(fd, size) : 0) });
    }
}
