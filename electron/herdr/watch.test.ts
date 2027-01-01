import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';
import { parsePrompt } from '../../shared/lib/herdr/prompt';
import type { HerdrChatItem } from './transcript';
import {
    HerdrTaskWatches,
    MAX_STOPS,
    OWN_WAIT_MS,
    STALL_MS,
    answerSteps,
    followedChats,
    isStop,
    lastReply,
    pendingQuestion,
    waitsOnAnswer,
    stopBrief,
    waitsOnItself,
} from './watch';

const ask: HerdrChatItem = {
    id: 't1',
    kind: 'tool',
    tool: {
        id: 'x',
        name: 'AskUserQuestion',
        input: { questions: [{ question: 'Which database?', options: [{ label: 'SQLite', description: 'local file' }, { label: 'Postgres' }] }] },
    },
};

describe('herdr task watches', () => {
    it('counts a stop only when work ended or something now waits on the user', () => {
        expect(isStop('working', 'done')).toBe(true);
        expect(isStop('working', 'idle')).toBe(true);
        expect(isStop('working', 'blocked')).toBe(true);
        expect(isStop('done', 'blocked')).toBe(true);
        expect(isStop('idle', 'done')).toBe(false);
        expect(isStop('blocked', 'working')).toBe(false);
        expect(isStop('blocked', 'blocked')).toBe(false);
    });

    it('persists watches, adds what is sent later to the task, and gives up after enough stops or days idle', () => {
        const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'watch-')), 'w.json');
        let now = 1_000;
        const w = new HerdrTaskWatches(file, () => now);
        w.watch({ paneId: 'p1', threadId: 'main', task: 'fix it', workspace: 'alma', agent: 'claude' });
        expect(w.stopped('p1')?.stops).toBe(1);
        expect(new HerdrTaskWatches(file, () => now).get('p1')?.stops).toBe(1);
        w.watch({ paneId: 'p1', threadId: 'main', task: 'and the test', workspace: 'alma', agent: 'claude' });
        // The first ask still says what done means; the answer sent later adds to it.
        expect(w.get('p1')?.task).toBe('fix it\n\n[Later sent to it:]\nand the test');
        expect(w.get('p1')?.stops).toBe(1);
        for (let i = 1; i < MAX_STOPS; i++) w.stopped('p1');
        expect(w.get('p1')).toBeUndefined();
        expect(w.stopped('nope')).toBeUndefined();
        w.watch({ paneId: 'p2', threadId: 'main', task: 't', workspace: 'alma', agent: 'claude' });
        now += 25 * 60 * 60 * 1000;
        expect(w.get('p2')).toBeDefined();
        now += 3 * 24 * 60 * 60 * 1000;
        expect(w.get('p2')).toBeUndefined();
    });

    it('checks on a chat that sat still after a stop, once per idle stretch', () => {
        let now = 0;
        const w = new HerdrTaskWatches(null, () => now);
        w.watch({ paneId: 'p1', threadId: 'main', task: 'ship it', workspace: 'alma', agent: 'claude' });
        w.stopped('p1');
        now += STALL_MS - 1;
        expect(w.idle()).toEqual([]);
        now += 1;
        expect(w.idle().map(x => x.paneId)).toEqual(['p1']);
        expect(w.checkedOn('p1')?.stops).toBe(2);
        now += STALL_MS * 4;
        expect(w.idle()).toEqual([]);
        // Working again starts a new stretch.
        w.active('p1');
        now += STALL_MS;
        expect(w.idle().map(x => x.paneId)).toEqual(['p1']);
        w.unwatch('p1');
        expect(w.idle()).toEqual([]);
    });

    it('briefs that a chat done on a branch or an open PR is not done, and tells it the next step', () => {
        const brief = stopBrief({
            watch: { paneId: 'w2:p9', threadId: 'main', task: 'Fix the login bug', workspace: 'alma', agent: 'claude', stops: 2, startedAt: 0 },
            status: 'done',
            lastReply: 'Fixed and committed on branch fix/login. PR #12 opened.',
            question: null,
            prompt: null,
            idleMinutes: 45,
        });
        expect(brief).toContain('sat still for 45 minutes');
        expect(brief).toContain('a PR it opened is merged by it');
        expect(brief).toContain('alma herdr send --pane w2:p9 "<the next step');
        expect(brief).toContain('alma herdr follow --pane w2:p9 --stop');
        expect(brief).toContain('Merging, releasing and checking a release are not such questions');
        // The report reaches the user with the chat's card (notice metadata herdrPaneId), not a bare pane id.
        expect(brief).toContain("is posted with this chat's card under it, which opens w2:p9");
        expect(brief).toContain('not by its pane id');
    });

    it('knows a chat still waits on an answer to its question (AskUserQuestion, pi/omp ask)', () => {
        const omp: HerdrChatItem = { id: '9', kind: 'tool', tool: { id: 't9', name: 'ask', input: { html: '<form/>' }, done: false } };
        expect(waitsOnAnswer([{ id: '1', kind: 'user', text: 'release it' }, { id: '2', kind: 'thinking', text: 'hm' }, omp])).toBe(true);
        expect(waitsOnAnswer([{ id: '1', kind: 'user', text: 'x' }, ask])).toBe(true);
        // Answered, cancelled, or the person spoke since.
        expect(waitsOnAnswer([omp].map(o => ({ ...o, tool: { ...o.tool!, result: 'Ask input was cancelled', done: true } })))).toBe(false);
        expect(waitsOnAnswer([omp, { id: '3', kind: 'user', text: 'go on' }])).toBe(false);
        // The last tool is something else: not a question.
        expect(waitsOnAnswer([omp, { id: '4', kind: 'tool', tool: { id: 't4', name: 'bash', done: true, result: 'ok' } }])).toBe(false);
        expect(waitsOnAnswer([])).toBe(false);
    });

    it("reads the chat's last reply and an unanswered AskUserQuestion", () => {
        const items: HerdrChatItem[] = [
            { id: '1', kind: 'user', text: 'fix it' },
            { id: '2', kind: 'assistant', text: 'Looking.' },
            { id: '3', kind: 'assistant', text: 'Two ways to do it.' },
            ask,
        ];
        expect(lastReply(items)).toBe('Two ways to do it.');
        expect(pendingQuestion(items)).toContain('Which database?');
        expect(pendingQuestion(items)).toContain('- SQLite — local file');
        expect(pendingQuestion([...items.slice(0, 3), { ...ask, tool: { ...ask.tool!, result: 'SQLite' } }])).toBeNull();
        expect(
            lastReply([
                { id: '1', kind: 'assistant', text: 'old' },
                { id: '2', kind: 'user', text: 'new ask' },
            ])
        ).toBeNull();
    });

    it('briefs the personal agent that a stop is not a finish', () => {
        const brief = stopBrief({
            watch: { paneId: 'w1:p3', threadId: 'main', task: 'Add a cache', workspace: 'alma', agent: 'claude', stops: 1, startedAt: 0 },
            status: 'blocked',
            lastReply: null,
            question: 'Which database?',
            prompt: parsePrompt('Which database?\n❯ 1. SQLite\n  2. Postgres\n  3. Type something.'),
        });
        expect(brief).toContain('waiting on an answer');
        expect(brief).toContain('Answer it yourself');
        expect(brief).toContain('alma herdr answer --pane w1:p3 --option <n>');
        expect(brief).toContain('1. SQLite   ← cursor');
        expect(brief).toContain('(no output)');
    });

    it('answers a choice with the keys the prompt banner presses', () => {
        const p = parsePrompt('Do you want to proceed?\n❯ 1. Yes\n  2. Yes, and don’t ask again\n  3. No')!;
        expect(answerSteps(p, { option: 3 })).toEqual([{ keys: ['down', 'down', 'enter'] }]);
        expect(answerSteps(p, { option: 1 })).toEqual([{ keys: ['enter'] }]);
        expect(answerSteps(p, { option: 9 })).toMatch(/1 to 3/);
        const free = parsePrompt('Which database?\n❯ 1. SQLite\n  2. Postgres\n  3. Type something.')!;
        expect(answerSteps(free, { option: 3 })).toMatch(/--text/);
        expect(answerSteps(free, { option: 3, text: 'DuckDB' })).toEqual([{ keys: ['down', 'down'] }, { text: 'DuckDB' }, { keys: ['enter'] }]);
        // agy's row opens a field first; the words wait for it on screen.
        const agy = 'Question 1/1: Which colour?\n\n> 1. Red\n  2. Blue\n  3. Write-in...\n\n  ↑/↓ Navigate · enter Select · esc Skip';
        expect(answerSteps(parsePrompt(agy)!, { option: 3, text: 'teal 2' })).toEqual([
            { keys: ['down', 'down', 'enter'] },
            { until: 'Write-in reply' },
            { text: 'teal 2' },
            { keys: ['enter'] }
        ]);
        expect(answerSteps(parsePrompt(agy)!, { option: 3 })).toMatch(/--text/);
        // No cursor on screen: type the option's number.
        const blind = parsePrompt('Pick one\n  1. A\n  2. B')!;
        expect(answerSteps(blind, { option: 2 })).toEqual([{ text: '2' }]);
        expect(answerSteps(blind, { submit: true })).toMatch(/no Submit/);
    });
});

describe('followed chats for the running-tasks list', () => {
    const watch = (paneId: string, at: number, task = 'Fix the login bug\nthen release') => ({
        paneId,
        threadId: 'main',
        task,
        workspace: 'alma',
        agent: 'claude',
        stops: 0,
        startedAt: at,
        activeAt: at,
    });
    const snapshot = {
        panes: [
            { pane_id: 'p1', workspace_id: 'w1', agent: 'claude', agent_status: 'working', turn_title: 'Login fix', cwd: '/code/alma' },
            { pane_id: 'p2', workspace_id: 'w1', agent: 'codex', agent_status: 'blocked', terminal_title_stripped: 'codex' },
        ],
        workspaces: [{ workspace_id: 'w1', label: 'alma-main' }],
    };

    it('lists followed chats still open with their live status, newest activity first', () => {
        const out = followedChats([watch('p1', 1_000), watch('p2', 2_000), watch('closed', 3_000)], snapshot, true);
        expect(out.map(c => c.paneId)).toEqual(['p2', 'p1']);
        expect(out[1]).toMatchObject({
            status: 'working',
            title: 'Login fix',
            workspace: 'alma-main',
            agent: 'claude',
            task: 'Fix the login bug',
            cwd: '/code/alma',
        });
        expect(out[0]).toMatchObject({ status: 'blocked', title: 'codex', agent: 'codex' });
    });

    it('lists none while herdr is down or has not answered yet', () => {
        expect(followedChats([watch('p1', 1_000)], snapshot, false)).toEqual([]);
        expect(followedChats([watch('p1', 1_000)], null, true)).toEqual([]);
    });

    it('says when the followed set changes', () => {
        let changes = 0;
        const w = new HerdrTaskWatches(
            null,
            () => 10_000,
            () => changes++
        );
        w.watch({ paneId: 'p1', threadId: 'main', task: 'x', workspace: 'alma', agent: 'claude' });
        expect(changes).toBe(1);
        w.stopped('p1');
        expect(changes).toBe(2);
        w.unwatch('p1');
        expect(changes).toBe(3);
        w.unwatch('p1');
        expect(changes).toBe(3);
    });
});

describe('following a chat that works on its own (Discord: lioders)', () => {
    const MIN = 60_000;
    it('checks on it after its own interval, at most its own number of times', () => {
        let now = 0;
        const w = new HerdrTaskWatches(null, () => now);
        w.watch({ paneId: 'p1', threadId: 'main', task: 'fix it', workspace: 'alma', agent: 'claude', nudgeMs: 10 * MIN, maxNudges: 2 });
        now = 9 * MIN;
        expect(w.idle()).toEqual([]);
        now = 10 * MIN;
        expect(w.idle().map(x => x.paneId)).toEqual(['p1']);
        expect(w.checkedOn('p1')?.nudges).toBe(1);
        w.active('p1');
        now += 10 * MIN;
        expect(w.checkedOn('p1')?.nudges).toBe(2);
        w.active('p1');
        now += 60 * MIN;
        expect(w.idle()).toEqual([]);
        expect(stopBrief({ watch: w.get('p1')!, status: 'idle', lastReply: null, question: null, prompt: null, idleMinutes: 10 })).toContain(
            'check-ons 2 of 2'
        );
        // Following it again may change them; leaving them out keeps them.
        w.watch({ paneId: 'p1', threadId: 'main', task: 'fix it', workspace: 'alma', agent: 'claude', maxNudges: 3 });
        w.watch({ paneId: 'p1', threadId: 'main', task: 'fix it', workspace: 'alma', agent: 'claude' });
        expect(w.get('p1')).toMatchObject({ nudgeMs: 10 * MIN, maxNudges: 3, nudges: 2 });
        expect(w.idle().map(x => x.paneId)).toEqual(['p1']);
        // Without options: STALL_MS, and no cap but MAX_STOPS.
        w.watch({ paneId: 'p2', threadId: 'main', task: 'x', workspace: 'alma', agent: 'claude', projectId: 'proj' });
        expect(w.idle().map(x => x.paneId)).not.toContain('p2');
        now += STALL_MS;
        expect(w.idle().map(x => x.paneId)).toContain('p2');
        expect(w.get('p2')?.projectId).toBe('proj');
    });

    it('a postponed check-on waits a whole interval again', () => {
        let now = 0;
        const w = new HerdrTaskWatches(null, () => now);
        w.watch({ paneId: 'p1', threadId: 'main', task: 'fix it', workspace: 'alma', agent: 'claude' });
        now = STALL_MS;
        w.postpone('p1');
        expect(w.idle()).toEqual([]);
        now += STALL_MS;
        expect(w.idle().map(x => x.paneId)).toEqual(['p1']);
        expect(w.get('p1')?.stops).toBe(0);
    });

    const at = (ms: number) => new Date(ms).toISOString();
    const T = Date.parse('2026-11-19T10:00:00Z');
    const user = (ms: number): HerdrChatItem => ({ id: `u${ms}`, kind: 'user', time: at(ms), text: 'go' });
    const tool = (ms: number, name: string, input: Record<string, unknown>, extra: Partial<HerdrChatItem['tool']> = {}): HerdrChatItem => ({
        id: `t${ms}`,
        kind: 'tool',
        time: at(ms),
        tool: { id: `c${ms}`, name, input, done: true, ...extra },
    });
    const ended = (ms: number): HerdrChatItem => ({
        id: `n${ms}`,
        kind: 'notice',
        time: at(ms),
        text: 'Background command finished',
        tool: { id: `j${ms}`, name: 'Bash', done: true },
    });

    it('knows when the agent waits on a background job or a wakeup of its own', () => {
        const bash = tool(T + 1_000, 'Bash', { command: 'pnpm test', run_in_background: true });
        expect(waitsOnItself([user(T), bash], T + 40 * MIN)).toBe(true);
        // Its end came back: nothing more of its own is coming.
        expect(waitsOnItself([user(T), bash, ended(T + 5 * MIN)], T + 40 * MIN)).toBe(false);
        // Long gone: a job that never reported in is not waited on forever.
        expect(waitsOnItself([user(T), bash], T + OWN_WAIT_MS + MIN)).toBe(false);
        // Started before the user's last message: that one moved it on.
        expect(waitsOnItself([bash, user(T + 2_000)], T + 40 * MIN)).toBe(false);
        // A background subagent still running.
        expect(waitsOnItself([user(T), tool(T + 1_000, 'Agent', { prompt: 'x' }, { background: true, done: false })], T + 40 * MIN)).toBe(true);
        expect(waitsOnItself([user(T), tool(T + 1_000, 'Agent', { prompt: 'x' }, { background: true, done: true })], T + 40 * MIN)).toBe(false);
        // A wakeup an hour away: waiting until then (and a little after).
        const wake = tool(T + 1_000, 'ScheduleWakeup', { delaySeconds: 3600 });
        expect(waitsOnItself([user(T), wake], T + 40 * MIN)).toBe(true);
        expect(waitsOnItself([user(T), wake], T + 65 * MIN)).toBe(true);
        expect(waitsOnItself([user(T), wake], T + 80 * MIN)).toBe(false);
        expect(waitsOnItself([user(T), tool(T + 1_000, 'ScheduleWakeup', { delaySeconds: 3600 }, { is_error: true })], T + 40 * MIN)).toBe(false);
        // An ordinary stop.
        expect(waitsOnItself([user(T), tool(T + 1_000, 'Bash', { command: 'ls' })], T + 40 * MIN)).toBe(false);
    });
});
