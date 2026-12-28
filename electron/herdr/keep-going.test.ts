import Database from 'better-sqlite3';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { agyLoop, agyScreenCrons, codexGoalStatus, codexHomeOf, cronNext, CRON_ONE_SHOT_MS, CRON_RECURRING_MAX_MS, GOAL_ENDED_SHOWN_MS, GOAL_STALE_MS, ongoingKind, OngoingScan, PI_GOAL_GAP_MS, piGoalBetweenRounds, recentStart } from './keep-going';

let dir: string;
beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), 'keep-going-'));
});
afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

const T0 = Date.parse('2026-11-30T10:00:00.000Z');
const iso = (ms: number) => new Date(ms).toISOString();

const goal = (at: number, a: Record<string, unknown>) => ({ type: 'attachment', timestamp: iso(at), attachment: { type: 'goal_status', ...a } });
const use = (at: number, id: string, name: string, input: Record<string, unknown>) => ({
    type: 'assistant',
    timestamp: iso(at),
    message: { role: 'assistant', content: [{ type: 'tool_use', id, name, input }] },
});
const result = (at: number, id: string, content: unknown, isError = false) => ({
    type: 'user',
    timestamp: iso(at),
    message: { role: 'user', content: [{ type: 'tool_result', tool_use_id: id, content, ...(isError ? { is_error: true } : {}) }] },
});

function write(file: string, lines: unknown[], append = false) {
    const text = lines.map(l => JSON.stringify(l) + '\n').join('');
    if (append) fs.appendFileSync(file, text);
    else fs.writeFileSync(file, text);
}

describe('Claude Code', () => {
    it('keeps a chat with a goal not yet met, until it is met or cleared', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [goal(T0, { met: false, sentinel: true, condition: '全部做完' })]);
        expect(scan.of('claude', file, 's', T0 + 3_600_000)).toBe('goal');
        write(file, [goal(T0 + 1, { met: false, condition: '全部做完', reason: 'PR still open' })], true);
        expect(scan.of('claude', file, 's', T0 + 3_600_000)).toBe('goal');
        // `/goal clear` writes a sentinel with met: true.
        write(file, [goal(T0 + 2, { met: true, sentinel: true, condition: '全部做完' })], true);
        expect(scan.of('claude', file, 's', T0 + 3_600_000)).toBeNull();
        write(file, [goal(T0 + 3, { met: false, sentinel: true, condition: 'next' })], true);
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBe('goal');
        // Left behind for a week: no longer kept awake.
        expect(scan.of('claude', file, 's', T0 + 3 + GOAL_STALE_MS)).toBeNull();
        write(file, [goal(T0 + 4, { met: false, failed: true, condition: 'next' })], true);
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBeNull();
    });

    it('keeps a /loop while its next wakeup is still to come', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [use(T0, 'w1', 'ScheduleWakeup', { delaySeconds: 1800, prompt: '/loop check CI' }), result(T0, 'w1', 'Scheduled')]);
        expect(scan.of('claude', file, 's', T0 + 25 * 60_000)).toBe('loop');
        expect(scan.of('claude', file, 's', T0 + 39 * 60_000)).toBe('loop');
        // Not called again by then: the loop is over.
        expect(scan.of('claude', file, 's', T0 + 41 * 60_000)).toBeNull();
        write(file, [use(T0 + 30 * 60_000, 'w2', 'ScheduleWakeup', { delaySeconds: 3600 })], true);
        expect(scan.of('claude', file, 's', T0 + 80 * 60_000)).toBe('loop');
        write(file, [use(T0 + 31 * 60_000, 'w3', 'ScheduleWakeup', { stop: true })], true);
        expect(scan.of('claude', file, 's', T0 + 32 * 60_000)).toBeNull();
    });

    it("follows the session's own note of what it has armed: an interrupt cancels the wakeup", () => {
        // As Claude Code 2.1.327 wrote it: /loop scheduled a wakeup, then Esc cancelled it.
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        const carry = (at: number, a: Record<string, unknown>) => ({ type: 'attachment', timestamp: iso(at), attachment: { type: 'session_cron_carry', tasks: [], ...a } });
        write(file, [use(T0, 'w1', 'ScheduleWakeup', { delaySeconds: 1800 }), result(T0, 'w1', 'Next wakeup scheduled for 15:22:00 (in 1830s).')]);
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBe('loop');
        write(file, [carry(T0 + 60_000, {}), { type: 'user', timestamp: iso(T0 + 60_000), message: { role: 'user', content: [{ type: 'text', text: '[Request interrupted by user]' }] } }], true);
        expect(scan.of('claude', file, 's', T0 + 2 * 60_000)).toBeNull();
        // The note lists the crons and the wakeup still armed.
        write(file, [carry(T0 + 3 * 60_000, { tasks: [{ id: 'ab12', cron: '*/5 * * * *', prompt: 'p', createdAt: T0, recurring: true }] })], true);
        expect(scan.of('claude', file, 's', T0 + 4 * 60_000)).toBe('loop');
        write(file, [carry(T0 + 5 * 60_000, { wakeup: { scheduledFor: iso(T0 + 50 * 60_000) } })], true);
        expect(scan.of('claude', file, 's', T0 + 45 * 60_000)).toBe('loop');
        expect(scan.of('claude', file, 's', T0 + 61 * 60_000)).toBeNull();
    });

    it('drops a wakeup the tool refused', () => {
        const file = path.join(dir, 's.jsonl');
        write(file, [use(T0, 'w1', 'ScheduleWakeup', { delaySeconds: 600 }), result(T0, 'w1', 'not in /loop', true)]);
        expect(new OngoingScan().of('claude', file, 's', T0 + 60_000)).toBeNull();
    });

    it('keeps a chat with a cron job until it is cancelled or expires', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [
            use(T0, 'c1', 'CronCreate', { cron: '*/10 * * * *', prompt: 'check', recurring: true }),
            result(T0, 'c1', [
                {
                    type: 'text',
                    text: 'Scheduled recurring job 3f2a91bc (every 10 minutes). Next run: 10:10. Session-only (not written to disk, dies when Claude exits). Auto-expires after 7 days. Use CronDelete to cancel sooner.',
                },
            ]),
        ]);
        expect(scan.of('claude', file, 's', T0 + 2 * 24 * 3_600_000)).toBe('loop');
        expect(scan.of('claude', file, 's', T0 + CRON_RECURRING_MAX_MS + 1)).toBeNull();
        write(file, [use(T0 + 5, 'd1', 'CronDelete', { id: '3f2a91bc' }), result(T0 + 5, 'd1', 'Cancelled job 3f2a91bc.')], true);
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBeNull();
    });

    it('counts a one-time job as coming for a while only, and a failed create not at all', () => {
        const file = path.join(dir, 's.jsonl');
        write(file, [
            use(T0, 'c1', 'CronCreate', { cron: '30 14 30 11 *', prompt: 'remind', recurring: false }),
            result(T0, 'c1', 'Scheduled one-shot task 77aa01 (Nov 30 at 2:30pm). It will fire once then auto-delete.'),
            use(T0, 'c2', 'CronCreate', { cron: 'bad' }),
            result(T0, 'c2', 'Invalid cron expression', true),
        ]);
        const scan = new OngoingScan();
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBe('loop');
        expect(scan.of('claude', file, 's', T0 + CRON_ONE_SHOT_MS + 1)).toBeNull();
    });

    it('reads only what was added, a line cut mid-write included, and starts over on a rewritten file', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [use(T0, 'x', 'Bash', { command: 'ls' })]);
        expect(scan.of('claude', file, 's', T0)).toBeNull();
        const line = JSON.stringify(goal(T0, { met: false, condition: '目标：全部通过' }));
        const bytes = Buffer.from(line + '\n');
        const cut = bytes.indexOf(Buffer.from('标')) + 1; // inside a character
        fs.appendFileSync(file, bytes.subarray(0, cut));
        expect(scan.of('claude', file, 's', T0)).toBeNull();
        fs.appendFileSync(file, bytes.subarray(cut));
        expect(scan.of('claude', file, 's', T0)).toBe('goal');
        write(file, [use(T0, 'y', 'Bash', {})]);
        expect(scan.of('claude', file, 's', T0)).toBeNull();
    });

    it('has nothing to say about another agent or a missing file', () => {
        const scan = new OngoingScan();
        expect(scan.of('claude', path.join(dir, 'gone.jsonl'), 's')).toBeNull();
        const file = path.join(dir, 'p.jsonl');
        write(file, [goal(T0, { met: false, condition: 'x' })]);
        expect(scan.of('pi', file, 's')).toBeNull();
    });
});

describe('Codex', () => {
    const rolloutIn = (home: string) => {
        const d = path.join(home, 'sessions', '2026', '11', '30');
        fs.mkdirSync(d, { recursive: true });
        return path.join(d, 'rollout-2026-11-30T10-00-00-019a.jsonl');
    };

    it('finds the Codex home of a rollout', () => {
        const home = path.join(dir, '.codex');
        expect(codexHomeOf(rolloutIn(home))).toBe(home);
        expect(codexHomeOf(path.join(dir, 'elsewhere.jsonl'))).toBeNull();
    });

    it("reads the thread's goal from goals_1.sqlite", () => {
        const home = path.join(dir, '.codex');
        const file = rolloutIn(home);
        write(file, [{ type: 'session_meta', payload: { id: 't1' } }]);
        const db = new Database(path.join(home, 'goals_1.sqlite'));
        db.exec(
            "CREATE TABLE thread_goals (thread_id TEXT PRIMARY KEY NOT NULL, goal_id TEXT NOT NULL, objective TEXT NOT NULL, status TEXT NOT NULL, token_budget INTEGER, tokens_used INTEGER NOT NULL DEFAULT 0, time_used_seconds INTEGER NOT NULL DEFAULT 0, created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL)"
        );
        db.pragma('journal_mode = WAL');
        const set = db.prepare("INSERT OR REPLACE INTO thread_goals VALUES (?, 'g', 'ship it', ?, NULL, 0, 0, 0, ?)");
        set.run('t1', 'active', T0);
        const scan = new OngoingScan();
        expect(codexGoalStatus(home, 't1')).toEqual({ status: 'active', at: T0 });
        expect(scan.of('codex', file, 't1', T0 + 60_000)).toBe('goal');
        expect(scan.of('codex', file, 'other', T0 + 60_000)).toBeNull();
        expect(scan.of('codex', file, 't1', T0 + GOAL_STALE_MS)).toBeNull();
        set.run('t1', 'paused', T0);
        expect(scan.of('codex', file, 't1', T0 + 60_000)).toBeNull();
        set.run('t1', 'complete', T0);
        expect(scan.of('codex', file, 't1', T0 + 60_000)).toBeNull();
        db.close();
    });

    it("follows the rollout's thread_goal_updated where there is no goals database", () => {
        const home = path.join(dir, '.codex');
        const file = rolloutIn(home);
        const scan = new OngoingScan();
        const ev = (status: string) => ({ timestamp: iso(T0), type: 'event_msg', payload: { type: 'thread_goal_updated', thread_id: 't1', goal: { objective: 'x', status } } });
        write(file, [ev('active')]);
        expect(scan.of('codex', file, 't1', T0 + 60_000)).toBe('goal');
        write(file, [ev('complete')], true);
        expect(scan.of('codex', file, 't1', T0 + 60_000)).toBeNull();
    });
});

describe('omp goal mode', () => {
    // omp's session entries, as its goal mode writes them (X: @Orz_C).
    const modeChange = (at: number, mode: string, g: Record<string, unknown> | null) => ({
        type: 'mode_change',
        id: `m${at}`,
        parentId: null,
        timestamp: iso(at),
        mode,
        ...(g ? { data: { goal: { objective: '把测试全修好', status: 'active', tokensUsed: 0, timeUsedSeconds: 0, createdAt: T0, updatedAt: at, ...g } } } : {}),
    });
    const said = (at: number) => ({ type: 'message', id: `a${at}`, timestamp: iso(at), message: { role: 'assistant', content: [{ type: 'text', text: 'round done' }] } });

    it('reads omp and pi transcripts the same way', () => {
        expect(ongoingKind('omp')).toBe('pi');
        expect(ongoingKind('pi')).toBe('pi');
        expect(ongoingKind('claude')).toBe('claude');
        expect(ongoingKind('codex')).toBe('codex');
        expect(ongoingKind('agy')).toBeNull();
        expect(ongoingKind(undefined)).toBeNull();
    });

    it('keeps a session whose goal is active, round after round, until it is paused, met or dropped', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [{ type: 'session', version: 3, id: 's', timestamp: iso(T0) }, modeChange(T0, 'goal', {})]);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBe('goal');
        // Rounds come and go without a word on the goal: it still goes on.
        write(file, [said(T0 + 1000), said(T0 + 5000)], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBe('goal');
        expect(scan.of('pi', file, 's', T0 + 60_000)).toBe('goal');
        // Paused: the mode says so, the goal kept.
        write(file, [modeChange(T0 + 6000, 'goal_paused', { status: 'paused' })], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBeNull();
        write(file, [modeChange(T0 + 7000, 'goal', { status: 'active' })], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBe('goal');
        write(file, [modeChange(T0 + 8000, 'goal', { status: 'budget-limited' })], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBeNull();
        write(file, [modeChange(T0 + 9000, 'goal', { status: 'active' })], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBe('goal');
        write(file, [modeChange(T0 + 10_000, 'goal', { status: 'complete' })], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBeNull();
    });

    it('lets a goal go when the session leaves goal mode without a word on it, or it is left behind', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [modeChange(T0, 'goal', {})]);
        expect(scan.of('omp', file, 's', T0 + GOAL_STALE_MS + 1)).toBeNull();
        write(file, [modeChange(T0 + 1000, 'none', null)], true);
        expect(scan.of('omp', file, 's', T0 + 60_000)).toBeNull();
        expect(scan.detail('omp', file, 's', T0 + 60_000)?.goal?.status).toBe('paused');
    });

    it("gives the goal's objective and budget for the Goal chip", () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [modeChange(T0 + 2000, 'goal', { tokenBudget: 200_000, tokensUsed: 51_234, timeUsedSeconds: 312 })]);
        expect(scan.detail('omp', file, 's', T0 + 60_000)).toEqual({
            goal: {
                objective: '把测试全修好',
                status: 'active',
                since: T0,
                at: T0 + 2000,
                checks: 0,
                last: null,
                earlier: [],
                tokenBudget: 200_000,
                tokensUsed: 51_234,
                timeUsedSeconds: 312,
            },
            loop: null,
        });
    });

    it('takes a pane herdr calls done as between two rounds only while the goal goes on and the transcript was just written', () => {
        expect(piGoalBetweenRounds(true, T0, T0 + 900)).toBe(true);
        expect(piGoalBetweenRounds(true, T0, T0 + PI_GOAL_GAP_MS - 1)).toBe(true);
        // omp held the next round back (no progress, text in the composer): it has stopped.
        expect(piGoalBetweenRounds(true, T0, T0 + PI_GOAL_GAP_MS)).toBe(false);
        expect(piGoalBetweenRounds(false, T0, T0 + 900)).toBe(false);
    });
});

describe('detail, for the Goal chip', () => {
    const prompt = (at: number, text: string) => ({ type: 'user', timestamp: iso(at), message: { role: 'user', content: text } });

    it("keeps a Claude Code goal's set time, its checks and the last reason", () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [goal(T0, { met: false, sentinel: true, condition: 'CI green' })]);
        expect(scan.detail('claude', file, 's', T0 + 1000)).toEqual({
            goal: { objective: 'CI green', status: 'active', since: T0, at: T0, checks: 0, last: null, earlier: [] },
            loop: null,
        });
        write(file, [goal(T0 + 60_000, { met: false, condition: 'CI green', reason: 'one job red' }), goal(T0 + 120_000, { met: false, condition: 'CI green', reason: 'still red' })], true);
        const d = scan.detail('claude', file, 's', T0 + 130_000)!;
        expect(d.goal).toMatchObject({ since: T0, at: T0 + 120_000, checks: 2, last: { at: T0 + 120_000, met: false, reason: 'still red' } });
        expect(d.goal!.earlier).toEqual([{ at: T0 + 60_000, met: false, reason: 'one job red' }]);
        // Met: shown as met until the next prompt.
        write(file, [goal(T0 + 180_000, { met: true, condition: 'CI green', reason: 'all green' })], true);
        expect(scan.detail('claude', file, 's', T0 + 200_000)!.goal).toMatchObject({ status: 'met', since: T0, checks: 3, last: { met: true, reason: 'all green' } });
        expect(scan.detail('claude', file, 's', T0 + 180_000 + GOAL_ENDED_SHOWN_MS)).toBeNull();
        write(file, [prompt(T0 + 240_000, 'thanks')], true);
        expect(scan.detail('claude', file, 's', T0 + 250_000)).toBeNull();
    });

    it('shows nothing for a goal cleared, and a new condition starts over', () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [goal(T0, { met: false, condition: 'a', reason: 'no' }), goal(T0 + 1, { met: true, sentinel: true, condition: 'a' })]);
        expect(scan.detail('claude', file, 's', T0 + 10)).toBeNull();
        write(file, [goal(T0 + 2, { met: false, sentinel: true, condition: 'b' })], true);
        expect(scan.detail('claude', file, 's', T0 + 10)!.goal).toMatchObject({ objective: 'b', since: T0 + 2, checks: 0 });
    });

    it("counts a /loop's rounds and says when the next one comes", () => {
        const file = path.join(dir, 's.jsonl');
        const scan = new OngoingScan();
        write(file, [use(T0, 'w1', 'ScheduleWakeup', { delaySeconds: 1800, prompt: '/babysit-prs' }), result(T0, 'w1', 'Scheduled')]);
        expect(scan.detail('claude', file, 's', T0 + 60_000)!.loop).toEqual({ prompt: '/babysit-prs', every: 1800, cron: null, next: T0 + 1800_000, runs: 1, since: T0, last: T0 });
        // The round it woke for ran long, then scheduled the next.
        write(file, [use(T0 + 50 * 60_000, 'w2', 'ScheduleWakeup', { delaySeconds: 1800, prompt: '/babysit-prs' })], true);
        expect(scan.detail('claude', file, 's', T0 + 51 * 60_000)!.loop).toMatchObject({ runs: 2, since: T0, next: T0 + 80 * 60_000 });
        write(file, [use(T0 + 52 * 60_000, 'w3', 'ScheduleWakeup', { stop: true })], true);
        expect(scan.detail('claude', file, 's', T0 + 53 * 60_000)).toBeNull();
        write(file, [use(T0 + 60 * 60_000, 'w4', 'ScheduleWakeup', { delaySeconds: 600, prompt: 'again' })], true);
        expect(scan.detail('claude', file, 's', T0 + 61 * 60_000)!.loop).toMatchObject({ prompt: 'again', runs: 1, since: T0 + 60 * 60_000, every: 600 });
    });

    it("gives a cron job's expression, prompt and next time", () => {
        const file = path.join(dir, 's.jsonl');
        write(file, [
            use(T0, 'c1', 'CronCreate', { cron: '*/10 * * * *', prompt: 'check', recurring: true }),
            result(T0, 'c1', 'Scheduled recurring job 3f2a91bc (every 10 minutes).'),
        ]);
        const loop = new OngoingScan().detail('claude', file, 's', T0 + 3 * 60_000)!.loop!;
        expect(loop).toMatchObject({ prompt: 'check', cron: '*/10 * * * *', every: null, next: T0 + 10 * 60_000 });
    });

    it("reads a Codex goal's budget and time from goals_1.sqlite", () => {
        const home = path.join(dir, '.codex');
        const d = path.join(home, 'sessions', '2026', '11', '30');
        fs.mkdirSync(d, { recursive: true });
        const file = path.join(d, 'rollout-x.jsonl');
        write(file, [{ type: 'session_meta', payload: { id: 't1' } }]);
        const db = new Database(path.join(home, 'goals_1.sqlite'));
        db.exec(
            'CREATE TABLE thread_goals (thread_id TEXT PRIMARY KEY NOT NULL, goal_id TEXT NOT NULL, objective TEXT NOT NULL, status TEXT NOT NULL, token_budget INTEGER, tokens_used INTEGER NOT NULL DEFAULT 0, time_used_seconds INTEGER NOT NULL DEFAULT 0, created_at_ms INTEGER NOT NULL, updated_at_ms INTEGER NOT NULL)'
        );
        const set = db.prepare("INSERT OR REPLACE INTO thread_goals VALUES ('t1', 'g', 'ship it', ?, 500000, 182000, 1920, ?, ?)");
        set.run('budget_limited', T0 - 3_600_000, T0);
        const scan = new OngoingScan();
        expect(scan.detail('codex', file, 't1', T0 + 60_000)!.goal).toEqual({
            objective: 'ship it',
            status: 'budget_limited',
            since: T0 - 3_600_000,
            at: T0,
            checks: 0,
            last: null,
            earlier: [],
            tokenBudget: 500000,
            tokensUsed: 182000,
            timeUsedSeconds: 1920,
        });
        set.run('complete', T0 - 3_600_000, T0);
        expect(scan.detail('codex', file, 't1', T0 + 60_000)!.goal!.status).toBe('complete');
        expect(scan.detail('codex', file, 't1', T0 + 3_600_000)).toBeNull();
        db.close();
    });
});

describe('a long transcript', () => {
    // Filler shaped like an agent's long tool output: nothing the scan keeps.
    const filler = (at: number) => ({ type: 'assistant', timestamp: iso(at), message: { role: 'assistant', content: [{ type: 'text', text: 'x'.repeat(4000) }] } });

    it('is read in the background, never all on the request: the chip waits, the sleep sweep waits for it', async () => {
        const file = path.join(dir, 's.jsonl');
        const lines: unknown[] = [goal(T0, { met: false, sentinel: true, condition: 'ship it' })];
        for (let i = 0; i < 2600; i++) lines.push(filler(T0 + i)); // ~10 MB, over what is read at once
        write(file, lines);
        const scan = new OngoingScan();
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBeNull(); // still reading
        expect(await scan.ofWhole('claude', file, 's', T0 + 60_000)).toBe('goal');
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBe('goal');
        // What is written next is read at once again.
        write(file, [goal(T0 + 5000, { met: true, condition: 'ship it' })], true);
        expect(scan.of('claude', file, 's', T0 + 60_000)).toBeNull();
    });

    it('is begun about a lookback before its last line, at a line start', () => {
        const file = path.join(dir, 's.jsonl');
        const hour = 3_600_000;
        // 48 hours of lines, ~100 KB an hour.
        const lines: unknown[] = [];
        for (let i = 0; i < 48 * 25; i++) lines.push(filler(T0 + (i * hour) / 25));
        write(file, lines);
        const text = fs.readFileSync(file);
        const fd = fs.openSync(file, 'r');
        try {
            const from = recentStart(fd, text.length, 12 * hour);
            // The first line of the last 12 hours lies after `from`, and not much more than the search's 1 MB step after it.
            const since = T0 + 47.96 * hour - 12 * hour;
            const firstNew = lines.findIndex(l => Date.parse((l as { timestamp: string }).timestamp) >= since);
            const firstNewAt = Buffer.byteLength(lines.slice(0, firstNew).map(l => JSON.stringify(l) + '\n').join(''));
            expect(from).toBeLessThanOrEqual(firstNewAt);
            expect(firstNewAt - from).toBeLessThan(1024 * 1024 + 8192);
            expect(from).toBeGreaterThan(0);
        } finally {
            fs.closeSync(fd);
        }
    });
});

// agy 1.5.29's own lines, as its schedule and manage_task tools write them.
const AGY_CONV = '25216fba-2ab0-4471-8a6d-f98c22283703';
const agyStep = (at: number, type: string, content: string, status = 'DONE') => ({
    step_index: 0,
    source: type === 'SYSTEM_MESSAGE' ? 'SYSTEM' : 'MODEL',
    type,
    status,
    created_at: iso(at).replace(/\.\d+Z$/, 'Z'),
    content,
});
const agyStarted = (at: number, task: number, cron: string, prompt: string) =>
    agyStep(
        at,
        'GENERIC',
        `Created At: ${iso(at)}\nTool is running as a background task with task id: ${AGY_CONV}/task-${task}\nTask Description: Cron: ${cron}, Prompt: ${prompt}\nTask logs are available at: file:///Users/me/.gemini/antigravity-cli/brain/${AGY_CONV}/.system_generated/tasks/task-${task}.log\nYOU MUST TAKE ONE OF THE FOLLOWING TWO ACTIONS: …`,
        'RUNNING'
    );
const agyMessage = (at: number, sender: string, content: string) =>
    agyStep(
        at,
        'SYSTEM_MESSAGE',
        `The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\n[Message] timestamp=${iso(at).replace(/\.\d+Z$/, 'Z')} sender=${sender} priority=MESSAGE_PRIORITY_HIGH content=${content}\n</SYSTEM_MESSAGE>`
    );
const agyKill = (at: number, task: number) => [
    { step_index: 0, source: 'MODEL', type: 'PLANNER_RESPONSE', status: 'DONE', created_at: iso(at), tool_calls: [{ name: 'manage_task', args: { Action: '"kill"', TaskId: `"${AGY_CONV}/task-${task}"` } }] },
    agyStep(at + 2000, 'GENERIC', `Created At: ${iso(at)}\nCompleted At: ${iso(at + 2000)}\nTask "${AGY_CONV}/task-${task}" cancelled.`),
];

describe('agy cron jobs', () => {
    const file = () => path.join(dir, 'transcript.jsonl');

    it('keeps each started job until it is killed, finishes or agy restarts', () => {
        write(file(), [
            agyStarted(T0, 2, '*/30 * * * *', 'Reply with the single word: tick'),
            agyStarted(T0 + 30_000, 6, '* * * * *', 'Reply with the single word: tock'),
            agyMessage(T0 + 60_000, `${AGY_CONV}/task-6`, 'Reply with the single word: tock (iteration 1)'),
            agyMessage(T0 + 120_000, `${AGY_CONV}/task-6`, 'Reply with the single word: tock (iteration 2)'),
        ]);
        const scan = new OngoingScan();
        expect(scan.agyCrons(file()).map(c => [c.task.slice(-6), c.cron, c.prompt, c.runs, c.last])).toEqual([
            ['task-2', '*/30 * * * *', 'Reply with the single word: tick', 0, null],
            ['task-6', '* * * * *', 'Reply with the single word: tock', 2, T0 + 120_000],
        ]);
        write(file(), [agyMessage(T0 + 120_000, `${AGY_CONV}/task-6`, 'Cron schedule completed after reaching its maximum of 2 iterations.'), ...agyKill(T0 + 180_000, 2)], true);
        expect(scan.agyCrons(file())).toEqual([]);
        write(file(), [agyStarted(T0 + 240_000, 19, '0 9 * * *', 'Summarize the day')], true);
        expect(scan.agyCrons(file()).map(c => c.task.slice(-7))).toEqual(['task-19']);
        write(
            file(),
            [agyMessage(T0 + 300_000, 'system', '[Notice] All your subagents and background tasks have been stopped due to server restart. If you want a subagent to continue working, it needs to be revived by sending it a new message.')],
            true
        );
        expect(scan.agyCrons(file())).toEqual([]);
    });

    it('reads an expression with commas and a prompt over several lines', () => {
        write(file(), [agyStarted(T0, 3, '0,30 9-17 * * 1-5', 'Check the build.\nThen say done')]);
        const [job] = new OngoingScan().agyCrons(file());
        expect(job.cron).toBe('0,30 9-17 * * 1-5');
        expect(job.prompt).toBe('Check the build.\nThen say done');
    });

    it("counts the cron rows agy's task panel shows running", () => {
        const box = (rows: string[], footer: string) =>
            ['  answer', '─'.repeat(40), '>', '─'.repeat(40), ...rows, ...(rows.length ? ['─'.repeat(40)] : []), footer].join('\n');
        expect(agyScreenCrons(box(['  ● [08:59:24] cron (daily at 10:00) running'], '? for shortcuts      auto · Gemini · low · 1 task(s) · /tasks'))).toBe(1);
        expect(
            agyScreenCrons(
                box(
                    ['  ● [08:51:36] cron (every 30 minutes) running', '  ● [08:52:06] cron (28 */2 * * *) running', '  ● [08:53:00] npm test running'],
                    '? for shortcuts      auto · Gemini · low · 3 task(s) · /tasks'
                )
            )
        ).toBe(2);
        expect(agyScreenCrons(box(['  ● [08:52:06] cron (every minute) completed'], '? for shortcuts      auto · Gemini · low'))).toBe(0);
        expect(agyScreenCrons(box([], '? for shortcuts                       auto · Gemini 4 Hydrogen · low'))).toBe(0);
        // More tasks than rows, or no footer: the screen can't tell.
        expect(agyScreenCrons(box(['  ● [08:59:24] cron (daily at 10:00) running'], '? for shortcuts   auto · 4 task(s) · /tasks'))).toBeNull();
        expect(agyScreenCrons('  /tasks\n  Tasks\n  › task-19 cron running')).toBeNull();
        expect(agyScreenCrons('')).toBeNull();
    });

    it('takes the newest jobs the screen shows, and of them the one that fires next', () => {
        const at = (n: number, cron: string) => ({ task: `${AGY_CONV}/task-${n}`, cron, prompt: `p${n}`, at: T0 + n, runs: 0, last: null });
        const jobs = [at(1, '0 9 * * *'), at(2, '*/30 * * * *'), at(3, '0 10 * * *')];
        const now = T0 + 1000;
        // A kill from /tasks writes nothing: the screen shows one, so the newest is it.
        expect(agyLoop(jobs, 1, now)).toEqual({ prompt: 'p3', every: null, cron: '0 10 * * *', next: cronNext('0 10 * * *', now), runs: 0, since: T0 + 3, last: null });
        expect(agyLoop(jobs, 3, now)?.cron).toBe('*/30 * * * *');
        expect(agyLoop(jobs, null, now)?.cron).toBe('*/30 * * * *');
        expect(agyLoop(jobs, 0, now)).toBeNull();
        expect(agyLoop(jobs, null, T0 + CRON_RECURRING_MAX_MS + 10)).toBeNull();
    });
});
