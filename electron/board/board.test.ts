import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BoardHerdrHost } from '../herdr';
import { effortLaunchArgs } from '../herdr/agent-models';
import { BOARD_CONTEXT_MARKER, BoardError, BoardService, DEFAULT_PARALLEL, SETTLE_MS, cardPrompt, parsePause, pausedAt, taskText } from './board';
import { issueCardId, type CliResult, type CliRunner } from './issues';
import { renderProjectFile } from './project';

/** The task the person wrote: what a chat's text says before Alma's board context. */
const userPart = (text: string) => text.split(BOARD_CONTEXT_MARKER)[0];

interface Pane {
    pane_id: string;
    agent: string | null;
    agent_status: string;
    turn_title?: string;
}

function fakeHerdr() {
    const panes: Pane[] = [];
    const listeners: ((m: any) => void)[] = [];
    const started: any[] = [];
    let n = 0;
    let fail: string | null = null;
    const replies = new Map<string, string>();
    const archived: string[] = [];
    const host: BoardHerdrHost = {
        online: () => true,
        ensureOnline: async () => true,
        snapshot: () => ({ panes }),
        join: l => {
            listeners.push(l);
            return () => listeners.splice(listeners.indexOf(l), 1);
        },
        start: async (body, followTask) => {
            started.push({ ...body, followTask });
            if (fail) throw new Error(fail);
            if (body.pane) {
                const p = panes.find(x => x.pane_id === body.pane)!;
                p.agent_status = 'working';
                return { pane_id: p.pane_id, tab_id: 't', workspace_id: 'w1', workspace: 'alma', agent: 'claude', reused: true, cwd: null };
            }
            const id = `w1:p${++n}`;
            panes.push({ pane_id: id, agent: 'claude', agent_status: 'working' });
            return { pane_id: id, tab_id: `t${n}`, workspace_id: 'w1', workspace: 'alma', agent: (body.agent as string) ?? 'claude', reused: false, cwd: null };
        },
        lastReply: async pane => replies.get(pane) ?? null,
        mainThread: () => 'main-thread',
        archive: async pane => {
            archived.push(pane);
            panes.splice(panes.findIndex(p => p.pane_id === pane), 1);
        },
    };
    const status = (pane: string, to: string) => {
        const p = panes.find(x => x.pane_id === pane)!;
        const from = p.agent_status;
        p.agent_status = to;
        for (const l of listeners) l({ type: 'status', change: { pane_id: pane, from, to } });
    };
    return {
        host,
        panes,
        started,
        status,
        replies,
        archived,
        failWith: (m: string | null) => (fail = m),
    };
}

describe('BoardService', () => {
    let herdr: ReturnType<typeof fakeHerdr>;
    let changed: (string | undefined)[];
    let svc: BoardService;
    beforeEach(() => {
        vi.useFakeTimers();
        herdr = fakeHerdr();
        changed = [];
        svc = new BoardService({ file: null, herdr: () => herdr.host, changed: id => changed.push(id) });
        svc.start();
    });
    afterEach(() => {
        svc.stop();
        vi.useRealTimers();
    });

    // Hand-run unless a test turns auto-run on (new boards run DEFAULT_PARALLEL by themselves).
    const board = (extra: Record<string, unknown> = {}) => svc.createBoard({ name: 'Alma', workspace: 'alma', parallel: 0, ...extra });

    it('makes boards and finds them by id or name', () => {
        expect(svc.createBoard({ name: 'Defaults' }).parallel).toBe(DEFAULT_PARALLEL);
        const b = board();
        expect(b.id).toMatch(/^b_[0-9a-z]{6}$/);
        expect(b.parallel).toBe(0);
        expect(b.counts).toEqual({ todo: 0, doing: 0, review: 0, done: 0, needsYou: 0 });
        expect(svc.get('alma').board.id).toBe(b.id);
        expect(() => svc.createBoard({ name: 'ALMA' })).toThrow(BoardError);
        expect(() => svc.get('nope')).toThrow(/no board/);
        expect(() => svc.createBoard({ name: '  ' })).toThrow(/needs a name/);
        expect(() => svc.updateBoard(b.id, { parallel: -1 })).toThrow(/parallel/);
        expect(() => svc.updateBoard(b.id, { agent: 'gemini' })).toThrow(/agent/);
    });

    it('points a card id given as a board at the card command (Discord: pseudoyu)', async () => {
        const b = board();
        const c = (await svc.addCard(b.id, { title: 'A' })).card;
        expect(() => svc.get(c.id)).toThrow(`${c.id} is a card, not a board; run \`alma board card ${c.id}\``);
    });

    it('adds cards to To do in order and moves them within a column', async () => {
        const b = board();
        const a = (await svc.addCard(b.id, { title: 'A' })).card;
        const c = (await svc.addCard(b.id, { title: 'C' })).card;
        await svc.addCard(b.id, { title: 'B' });
        expect(svc.get(b.id).cards.map(x => x.title)).toEqual(['A', 'C', 'B']);
        await svc.updateCard(c.id, { index: 2 });
        expect(svc.get(b.id).cards.map(x => [x.title, x.order])).toEqual([
            ['A', 0],
            ['B', 1],
            ['C', 2],
        ]);
        await svc.updateCard(a.id, { column: 'done', index: 0 });
        const cards = svc.get(b.id).cards;
        expect(cards.map(x => [x.title, x.column, x.order])).toEqual([
            ['B', 'todo', 0],
            ['C', 'todo', 1],
            ['A', 'done', 0],
        ]);
        expect(cards[2].finishedAt).toBeTruthy();
        expect(herdr.started).toEqual([]);
    });

    it('starts a card moved into In progress in its own herdr chat, with the card as the task', async () => {
        const b = board({ agent: 'codex' });
        const card = (await svc.addCard(b.id, { title: 'Fix login', body: 'Make it 30s.' })).card;
        const { card: moved, error } = await svc.updateCard(card.id, { column: 'doing' });
        expect(error).toBeUndefined();
        expect(herdr.started[0]).toMatchObject({ workspace: 'alma', agent: 'codex', title: 'Fix login', new_workspace: true });
        expect(userPart(herdr.started[0].text)).toBe('Fix login\n\nMake it 30s.');
        expect(herdr.started[0].text).toContain(`card ${card.id} "Fix login" on the board "Alma" (${b.id}); when this chat started, the card stood in In progress`);
        // The personal agent following it is told the task, not the chat's board context.
        expect(herdr.started[0].followTask ?? '').not.toContain('[Board context]');
        expect(herdr.started[0].thread_id).toBeUndefined();
        expect(moved.column).toBe('doing');
        expect(moved.chat).toMatchObject({ paneId: 'w1:p1', workspace: 'alma', status: 'working' });
        expect(moved.startedAt).toBeTruthy();
        expect(changed).toContain(b.id);
    });

    it('runs a card on agy, Antigravity (Discord: tovelo)', async () => {
        const b = board({ agent: 'agy' });
        const card = (await svc.addCard(b.id, { title: 'Fix login' })).card;
        const { error } = await svc.updateCard(card.id, { column: 'doing' });
        expect(error).toBeUndefined();
        expect(herdr.started[0]).toMatchObject({ workspace: 'alma', agent: 'agy' });
        expect(() => svc.createBoard({ name: 'Other', agent: 'gemini' })).toThrow(/claude, codex, pi or agy/);
    });

    it("starts a card's chat on the card's model, else the board's while the card keeps the board's agent (Discord: minori)", async () => {
        const b = board({ agent: 'claude', model: 'opus' });
        expect(b.model).toBe('opus');
        const plain = (await svc.addCard(b.id, { title: 'A' })).card;
        const own = (await svc.addCard(b.id, { title: 'B', model: 'sonnet' })).card;
        const other = (await svc.addCard(b.id, { title: 'C', agent: 'codex' })).card;
        for (const c of [plain, own, other]) await svc.runCard(c.id, {});
        expect(herdr.started.map(s => s.args)).toEqual([['--model', 'opus'], ['--model', 'sonnet'], undefined]);
        expect(herdr.started[0].text).toContain('agent claude, model opus');
        expect(herdr.started[2].text).not.toContain('model');
        // Cleared with "": the board's again.
        expect((await svc.updateCard(own.id, { model: '' })).card.model).toBeUndefined();
        expect(() => svc.updateBoard(b.id, { model: 'opus --dangerously' })).toThrow(/model/);
    });

    it('continues a free chat with --pane on the model it already runs', async () => {
        const b = board({ model: 'opus' });
        const card = (await svc.addCard(b.id, { title: 'A' })).card;
        herdr.panes.push({ pane_id: 'w1:p9', agent: 'claude', agent_status: 'idle' });
        await svc.runCard(card.id, { pane: 'w1:p9' });
        expect(herdr.started[0].args).toBeUndefined();
        expect(herdr.started[0].new_workspace).toBeUndefined();
        expect(herdr.started[0].text).not.toContain('model opus');
    });

    it('stores, clears, persists and forwards optional reasoningEffort on cards', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-board-effort-'));
        const file = path.join(dir, 'boards.json');
        const proj = path.join(dir, 'proj');
        fs.mkdirSync(proj);
        const s1 = new BoardService({ file, herdr: () => herdr.host, changed: () => {} });
        try {
            const b = s1.createBoard({ name: 'Effort', cwd: proj, project: true, agent: 'codex', model: 'gpt-5.4', parallel: 0 });
            const plain = (await s1.addCard(b.id, { title: 'Plain', reasoningEffort: '   ' })).card;
            expect(plain.reasoningEffort).toBeUndefined();

            const deep = (await s1.addCard(b.id, { title: 'Deep', reasoningEffort: '  High ' })).card;
            expect(deep.reasoningEffort).toBe('high');
            expect(s1.get(b.id).cards.find(c => c.id === deep.id)?.reasoningEffort).toBe('high');
            expect(s1.cardWithBoard(deep.id).card.reasoningEffort).toBe('high');

            // Persisted in boards.json and .alma/boards.json.
            const s2 = new BoardService({ file, herdr: () => herdr.host, changed: () => {} });
            expect(s2.card(deep.id).reasoningEffort).toBe('high');
            const projJson = JSON.parse(fs.readFileSync(path.join(proj, '.alma', 'boards.json'), 'utf8'));
            expect(projJson.boards[0].cards.find((c: { id: string }) => c.id === deep.id).reasoningEffort).toBe('high');

            // Forwarded on runCard alongside agent and --model args, and exposed via byPane.
            await s1.runCard(deep.id, {});
            expect(herdr.started[0]).toMatchObject({ agent: 'codex', args: ['--model', 'gpt-5.4'], reasoningEffort: 'high' });
            expect(s1.byPane('w1:p1').card?.reasoningEffort).toBe('high');

            // Omitted when unset or when continuing an existing chat (--pane).
            await s1.runCard(plain.id, {});
            expect(herdr.started[1].reasoningEffort).toBeUndefined();
            herdr.panes.push({ pane_id: 'w1:p9', agent: 'codex', agent_status: 'idle' });
            await s1.runCard(deep.id, { pane: 'w1:p9' });
            expect(herdr.started[2].reasoningEffort).toBeUndefined();

            // Updated, cleared with "" / null, and validated.
            expect((await s1.updateCard(deep.id, { reasoningEffort: 'xhigh' })).card.reasoningEffort).toBe('xhigh');
            expect((await s1.updateCard(deep.id, { reasoningEffort: '' })).card.reasoningEffort).toBeUndefined();
            expect((await s1.updateCard(deep.id, { reasoningEffort: 'max' })).card.reasoningEffort).toBe('max');
            expect((await s1.updateCard(deep.id, { reasoningEffort: null })).card.reasoningEffort).toBeUndefined();
            await expect(s1.updateCard(deep.id, { reasoningEffort: 'high --yolo' })).rejects.toThrow(/reasoningEffort/);
            await expect(s1.updateCard(deep.id, { reasoningEffort: 123 })).rejects.toThrow(/reasoningEffort/);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('maps reasoningEffort to agent-specific CLI flags and omits unsupported levels', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-effort-args-'));
        try {
            const codexHome = path.join(dir, 'codex');
            fs.mkdirSync(codexHome);
            fs.writeFileSync(
                path.join(codexHome, 'models_cache.json'),
                JSON.stringify({
                    models: [
                        {
                            slug: 'gpt-5.3-codex-spark',
                            visibility: 'list',
                            supported_reasoning_levels: [{ effort: 'low' }, { effort: 'medium' }],
                        },
                        {
                            slug: 'gpt-5.4',
                            visibility: 'list',
                            supported_reasoning_levels: [{ effort: 'low' }, { effort: 'medium' }, { effort: 'high' }, { effort: 'xhigh' }],
                        },
                    ],
                })
            );
            const roots = { home: dir, env: { CODEX_HOME: codexHome } };

            expect(effortLaunchArgs('claude', 'max', { roots })).toEqual(['--effort', 'max']);
            expect(effortLaunchArgs('claude', 'off', { roots })).toEqual([]);
            expect(effortLaunchArgs('agy', 'high', { roots })).toEqual(['--effort', 'high']);
            expect(effortLaunchArgs('pi', 'minimal', { roots })).toEqual(['--thinking', 'minimal']);
            expect(effortLaunchArgs('codex', 'xhigh', { args: ['--model', 'gpt-5.4'], roots })).toEqual(['-c', 'model_reasoning_effort=xhigh']);
            // Unsupported by model or agent -> omitted cleanly.
            expect(effortLaunchArgs('codex', 'xhigh', { args: ['--model', 'gpt-5.3-codex-spark'], roots })).toEqual([]);
            expect(effortLaunchArgs('codex', 'max', { args: ['--model', 'gpt-5.4'], roots })).toEqual([]);
            expect(effortLaunchArgs('opencode', 'high', { roots })).toEqual([]);
            // Explicit effort flag already in args -> not duplicated.
            expect(effortLaunchArgs('claude', 'max', { args: ['--effort', 'low'], roots })).toEqual([]);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('puts a card that could not start back in To do with the error, and auto-run skips it until edited', async () => {
        const b = board({ parallel: 1 });
        herdr.failWith('herdr is not running');
        const card = (await svc.addCard(b.id, { title: 'X' })).card;
        await vi.advanceTimersByTimeAsync(0);
        let got = svc.card(card.id);
        expect(got.column).toBe('todo');
        expect(got.error).toBe('herdr is not running');
        const tries = herdr.started.length;
        await svc.autoRun(b.id);
        expect(herdr.started.length).toBe(tries);
        herdr.failWith(null);
        await svc.updateCard(card.id, { title: 'X2' });
        await vi.advanceTimersByTimeAsync(0);
        got = svc.card(card.id);
        expect(got.error).toBeUndefined();
        expect(got.column).toBe('doing');
    });

    it('needs a place to run', async () => {
        const b = svc.createBoard({ name: 'Nowhere' });
        const { card, error } = await svc.addCard(b.id, { title: 'X', column: 'doing' });
        expect(error).toMatch(/workspace or folder/);
        expect(card.column).toBe('todo');
        const ok = await svc.addCard(b.id, { title: 'Y', column: 'doing', cwd: '~/code/y' });
        expect(ok.error).toBeUndefined();
        expect(herdr.started.at(-1)).toMatchObject({ cwd: '~/code/y' });
    });

    it('moves a card to Review when its chat stops and holds still, with its last words', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        herdr.replies.set('w1:p1', 'Done: raised it to 30s, tests pass.');
        herdr.status('w1:p1', 'done');
        // Not before it held still.
        await vi.advanceTimersByTimeAsync(SETTLE_MS - 100);
        expect(svc.card(card.id).column).toBe('doing');
        await vi.advanceTimersByTimeAsync(200);
        const got = svc.card(card.id);
        expect(got.column).toBe('review');
        expect(got.lastReply).toBe('Done: raised it to 30s, tests pass.');
        expect(got.finishedAt).toBeTruthy();
        // Sent back to work: In progress again.
        herdr.status('w1:p1', 'working');
        expect(svc.card(card.id).column).toBe('doing');
    });

    it('a stop that does not hold (it starts working again) leaves the card in progress', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        herdr.status('w1:p1', 'idle');
        await vi.advanceTimersByTimeAsync(1_000);
        herdr.status('w1:p1', 'working');
        await vi.advanceTimersByTimeAsync(SETTLE_MS * 2);
        expect(svc.card(card.id).column).toBe('doing');
    });

    it('shows a chat waiting on a prompt as needing the person', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        herdr.status('w1:p1', 'blocked');
        await vi.advanceTimersByTimeAsync(SETTLE_MS * 2);
        const got = svc.card(card.id);
        expect(got.column).toBe('doing');
        expect(got.needsYou).toBe(true);
        expect(svc.list()[0].counts.needsYou).toBe(1);
    });

    it('auto-run keeps `parallel` cards in progress, starting the next when one stops', async () => {
        const b = board();
        for (const t of ['1', '2', '3', '4']) await svc.addCard(b.id, { title: t });
        svc.updateBoard(b.id, { parallel: 2 });
        await vi.advanceTimersByTimeAsync(0);
        let cards = svc.get(b.id).cards;
        expect(cards.filter(c => c.column === 'doing').map(c => c.title)).toEqual(['1', '2']);
        expect(herdr.started.length).toBe(2);
        herdr.status('w1:p1', 'done');
        await vi.advanceTimersByTimeAsync(SETTLE_MS + 10);
        cards = svc.get(b.id).cards;
        expect(cards.filter(c => c.column === 'doing').map(c => c.title)).toEqual(['2', '3']);
        expect(cards.find(c => c.title === '1')!.column).toBe('review');
        expect(cards.find(c => c.title === '4')!.column).toBe('todo');
    });

    // Discord: Nondirectional — a provider's peak hours are billed higher.
    it('auto-run starts nothing in the pause hours and picks up when they end', async () => {
        vi.setSystemTime(new Date(2026, 11, 9, 15, 0));
        const b = board();
        for (const t of ['1', '2', '3']) await svc.addCard(b.id, { title: t });
        expect(svc.updateBoard(b.id, { parallel: 2, pause: '9:00-12:00，14:00 - 18:00' }).pause).toBe('09:00-12:00, 14:00-18:00');
        await vi.advanceTimersByTimeAsync(0);
        expect(herdr.started.length).toBe(0);
        // A card moved by hand still starts.
        await svc.updateCard(svc.get(b.id).cards.find(c => c.title === '3')!.id, { column: 'doing' });
        await vi.advanceTimersByTimeAsync(0);
        expect(herdr.started.length).toBe(1);
        vi.setSystemTime(new Date(2026, 11, 9, 18, 0));
        await vi.advanceTimersByTimeAsync(10_000);
        expect(svc.get(b.id).cards.filter(c => c.column === 'doing').map(c => c.title).sort()).toEqual(['1', '3']);
        expect(svc.updateBoard(b.id, { pause: '' }).pause).toBeUndefined();
        expect(() => svc.updateBoard(b.id, { pause: 'afternoons' })).toThrow(/pause/);
    });

    it('pause hours: ranges past midnight, bare hours, and nonsense', () => {
        expect(parsePause('20-2 09:00-12:00')).toEqual([
            [1200, 120],
            [540, 720],
        ]);
        expect(parsePause('')).toEqual([]);
        expect(parsePause('12:00-12:00')).toBeNull();
        expect(parsePause('25:00-26:00')).toBeNull();
        const at = (h: number, m = 0) => new Date(2026, 11, 9, h, m);
        expect(pausedAt('20:00-02:00', at(23))).toBe(true);
        expect(pausedAt('20:00-02:00', at(1, 59))).toBe(true);
        expect(pausedAt('20:00-02:00', at(2))).toBe(false);
        expect(pausedAt('20:00-02:00', at(19, 59))).toBe(false);
        expect(pausedAt(undefined, at(12))).toBe(false);
    });

    it('a new board runs its To-do cards by itself, DEFAULT_PARALLEL at a time', async () => {
        const b = svc.createBoard({ name: 'Auto', workspace: 'alma' });
        for (let i = 0; i < DEFAULT_PARALLEL + 2; i++) await svc.addCard(b.id, { title: `T${i}` });
        await vi.advanceTimersByTimeAsync(0);
        const cards = svc.get(b.id).cards;
        expect(cards.filter(c => c.column === 'doing').length).toBe(DEFAULT_PARALLEL);
        expect(cards.filter(c => c.column === 'todo').map(c => c.title)).toEqual([`T${DEFAULT_PARALLEL}`, `T${DEFAULT_PARALLEL + 1}`]);
    });

    it('a closed chat sends its In-progress card to Review after two looks', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        herdr.panes.splice(0, 1);
        expect(svc.card(card.id).chat!.status).toBe('gone');
        svc.sweep();
        expect(svc.card(card.id).column).toBe('doing');
        svc.sweep();
        expect(svc.card(card.id).column).toBe('review');
    });

    it('send gives the chat more work and brings the card back to In progress; a gone chat gets a new one', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        herdr.status('w1:p1', 'done');
        await vi.advanceTimersByTimeAsync(SETTLE_MS + 10);
        expect(svc.card(card.id).column).toBe('review');
        await svc.sendCard(card.id, { text: 'Also handle empty input.' });
        expect(herdr.started.at(-1)).toMatchObject({ pane: 'w1:p1' });
        expect(userPart(herdr.started.at(-1).text)).toBe('Also handle empty input.');
        expect(herdr.started.at(-1).text).toContain(`${BOARD_CONTEXT_MARKER} Card ${card.id} "T" on the board "Alma" (${b.id}) is back in In progress (doing), column 2 of 4`);
        expect(svc.card(card.id).column).toBe('doing');
        herdr.panes.splice(0, 1);
        await svc.sendCard(card.id, { text: 'And docs.' });
        const got = svc.card(card.id);
        expect(got.chat!.paneId).toBe('w1:p2');
        expect(userPart(herdr.started.at(-1).text)).toBe('T\n\nAnd docs.');
        expect(herdr.started.at(-1).text).toContain(`alma board move ${card.id} review`);
    });

    it('a card added with only details is named from them: the tool model, else their first line (Discord: edc)', async () => {
        const b = board();
        await expect(svc.addCard(b.id, { title: '  ' })).rejects.toThrow(/title/);
        const first = (await svc.addCard(b.id, { body: '修一下登录页的按钮颜色\n深色模式下看不清' })).card;
        expect(first.title).toBe('修一下登录页的按钮颜色');
        expect(first.body).toBe('修一下登录页的按钮颜色\n深色模式下看不清');
        const asked: string[] = [];
        const named = new BoardService({
            file: null,
            herdr: () => herdr.host,
            changed: () => {},
            nameCard: async d => {
                asked.push(d);
                return '"Fix login button contrast"';
            },
        });
        const nb = named.createBoard({ name: 'N', workspace: 'alma', parallel: 0 });
        expect((await named.addCard(nb.id, { body: 'the login button is unreadable in dark mode' })).card.title).toBe('"Fix login button contrast"');
        expect(asked).toEqual(['the login button is unreadable in dark mode']);
        // A title given is kept; the model is not asked.
        expect((await named.addCard(nb.id, { title: 'Mine', body: 'x' })).card.title).toBe('Mine');
        expect(asked).toHaveLength(1);
        const failing = new BoardService({ file: null, herdr: () => herdr.host, changed: () => {}, nameCard: async () => { throw new Error('no model'); } });
        const fb = failing.createBoard({ name: 'F', workspace: 'alma', parallel: 0 });
        expect((await failing.addCard(fb.id, { body: 'x'.repeat(100) })).card.title).toBe(`${'x'.repeat(59)}…`);
    });

    it('a board set to archive accepted chats archives a card’s chat when it reaches Done, once (Discord: edc)', async () => {
        const b = board({ archiveDone: true });
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        herdr.status('w1:p1', 'done');
        await vi.advanceTimersByTimeAsync(SETTLE_MS + 10);
        await svc.updateCard(card.id, { column: 'done' });
        await vi.advanceTimersByTimeAsync(0);
        expect(herdr.archived).toEqual(['w1:p1']);
        expect(svc.card(card.id).history!.at(-1)).toMatchObject({ event: 'archived', paneId: 'w1:p1' });
        await svc.updateCard(card.id, { index: 0 });
        await vi.advanceTimersByTimeAsync(0);
        expect(herdr.archived).toEqual(['w1:p1']);
        // Off (the default), an accepted card's chat stays open.
        const plain = board({ name: 'Other' });
        const c2 = (await svc.addCard(plain.id, { title: 'U', column: 'doing' })).card;
        await svc.updateCard(c2.id, { column: 'done' });
        await vi.advanceTimersByTimeAsync(0);
        expect(herdr.archived).toEqual(['w1:p1']);
        expect(() => svc.updateBoard(b.id, { archiveDone: 'yes' })).toThrow(/archiveDone/);
        expect(svc.updateBoard(b.id, { archiveDone: false }).archiveDone).toBe(false);
    });

    it('starts each card in a git worktree of its own when the board says so', async () => {
        const b = board({ worktrees: true });
        await svc.addCard(b.id, { title: 'T', column: 'doing' });
        const plain = board({ name: 'Other' });
        await svc.addCard(plain.id, { title: 'U', column: 'doing' });
        const [first, second] = herdr.started;
        expect(first).toMatchObject({ worktree: true });
        expect(first.text).toContain('a git worktree and branch of its own');
        expect(second).not.toHaveProperty('worktree');
        expect(second.text).not.toContain('a git worktree and branch of its own');
        expect(() => svc.updateBoard(b.id, { worktrees: 'yes' })).toThrow(/worktrees/);
    });

    it('a followed board hands its chats to the main conversation; a CLI caller’s own thread wins', async () => {
        const b = board({ follow: true });
        const c1 = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        expect(herdr.started[0].thread_id).toBe('main-thread');
        expect(herdr.started[0].followTask).toContain(`alma board move ${c1.id} done`);
        await svc.addCard(b.id, { title: 'U', column: 'doing' }, { threadId: 'run-thread' });
        expect(herdr.started[1].thread_id).toBe('run-thread');
    });

    it('announces a board when a chat’s turn title changes, with no status change', async () => {
        const b = board();
        await svc.addCard(b.id, { title: 'T', column: 'doing' });
        svc.announceChatChanges();
        changed.length = 0;
        svc.announceChatChanges();
        expect(changed).toEqual([]);
        herdr.panes[0].turn_title = 'Raising the timeout';
        svc.announceChatChanges();
        expect(changed).toEqual([b.id]);
    });

    it('deleting a board deletes its cards', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T' })).card;
        svc.deleteBoard(b.id);
        expect(svc.list()).toEqual([]);
        expect(() => svc.card(card.id)).toThrow(/no card/);
    });

    it('keeps boards in its file', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'boards-'));
        const file = path.join(dir, 'boards.json');
        const a = new BoardService({ file, herdr: () => herdr.host, changed: () => {} });
        const b = a.createBoard({ name: 'Kept', cwd: '/tmp/x' });
        await a.addCard(b.id, { title: 'Card', body: 'Body' });
        const again = new BoardService({ file, herdr: () => herdr.host, changed: () => {} });
        expect(again.get('Kept').cards.map(c => [c.title, c.body, c.column])).toEqual([['Card', 'Body', 'todo']]);
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('herdr down: a chat is unknown, not gone, and nothing auto-starts', async () => {
        const b = board();
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        (herdr.host as any).online = () => false;
        expect(svc.card(card.id).chat!.status).toBe('unknown');
        svc.sweep();
        svc.sweep();
        expect(svc.card(card.id).column).toBe('doing');
    });

    it('gathers the agent chats: one card each, in the column of its state, and once', async () => {
        const b = board();
        const own = (await svc.addCard(b.id, { title: 'Own', column: 'doing' })).card;
        const ownPane = svc.card(own.id).chat!.paneId;
        herdr.panes.push(
            { pane_id: 'w2:p9', agent: 'codex', agent_status: 'idle', turn_title: 'Fix login' },
            { pane_id: 'w2:p3', agent: 'claude', agent_status: 'working', turn_title: 'Port the server' },
            { pane_id: 'w2:p5', agent: 'claude', agent_status: 'blocked' },
            { pane_id: 'w2:p7', agent: null, agent_status: 'unknown' }
        );
        const first = await svc.gather('Alma');
        expect(first.added).toBe(3);
        expect(first.error).toBeUndefined();
        const cards = svc.get(b.id).cards.filter(c => c.id !== own.id);
        expect(cards.map(c => [c.chat!.paneId, c.column, c.title])).toEqual([
            ['w2:p3', 'doing', 'Port the server'],
            ['w2:p5', 'doing', 'claude in herdr'],
            ['w2:p9', 'review', 'Fix login'],
        ]);
        expect(first.cards).toEqual(cards.map(c => c.id));
        // The sent chat is told every gathered card, and nothing about the board's own.
        const sent = herdr.started.at(-1);
        expect(sent.title).toBe('Sync “Alma” from agents');
        expect(sent.workspace).toBe('alma');
        for (const c of cards) expect(sent.text).toContain(`${c.id}  chat ${c.chat!.paneId}`);
        expect(sent.text).not.toContain(own.id);
        expect(sent.text).toContain('alma board edit');
        const gatherPane = first.paneId!;
        expect(gatherPane).not.toBe(ownPane);

        // Again while it works: nothing new, nothing sent.
        const startedBefore = herdr.started.length;
        const again = await svc.gather(b.id);
        expect(again.added).toBe(0);
        expect(again.paneId).toBe(gatherPane);
        expect(herdr.started.length).toBe(startedBefore);
        expect(svc.get(b.id).cards).toHaveLength(4);

        // Its chat done and a new agent chat opened: one more card, and the same chat is sent the board again.
        herdr.status(gatherPane, 'idle');
        herdr.panes.push({ pane_id: 'w3:p1', agent: 'gemini', agent_status: 'working' });
        const third = await svc.gather(b.id);
        expect(third.added).toBe(1);
        expect(herdr.started.at(-1).pane).toBe(gatherPane);
        expect(svc.get(b.id).cards).toHaveLength(5);
        expect(svc.get(b.id).cards.filter(c => c.chat?.paneId === gatherPane)).toHaveLength(0);

        // Another board finds every chat already on a card.
        const other = svc.createBoard({ name: 'Other', workspace: 'alma', parallel: 0 });
        expect((await svc.gather(other.id)).added).toBe(0);
    });

    it('gathers with nowhere to run: the cards still come, with why no chat was sent', async () => {
        const b = svc.createBoard({ name: 'Loose', parallel: 0 });
        herdr.panes.push({ pane_id: 'w2:p1', agent: 'claude', agent_status: 'working' });
        const r = await svc.gather(b.id);
        expect(r.added).toBe(1);
        expect(r.error).toMatch(/where it runs/);
        expect(herdr.started).toHaveLength(0);
        expect((await svc.gather(b.id)).added).toBe(0);
    });

    it('never archives a gathered chat: the board did not start it', async () => {
        const b = board({ archiveDone: true });
        herdr.panes.push({ pane_id: 'w2:p1', agent: 'claude', agent_status: 'idle' });
        const { cards } = await svc.gather(b.id);
        await svc.updateCard(cards[0], { column: 'done' });
        await vi.advanceTimersByTimeAsync(10);
        expect(herdr.archived).toEqual([]);
    });
});

describe('a card chat knows its board', () => {
    let herdr: ReturnType<typeof fakeHerdr>;
    let svc: BoardService;
    beforeEach(() => {
        vi.useFakeTimers();
        herdr = fakeHerdr();
        svc = new BoardService({ file: null, herdr: () => herdr.host, changed: () => {} });
        svc.start();
    });
    afterEach(() => {
        svc.stop();
        vi.useRealTimers();
    });

    it('its first message carries the board, its column, the cards beside it, where it runs and the commands', async () => {
        const b = svc.createBoard({ name: 'Naive AI', workspace: 'naive-ai', cwd: '/code/naive', agent: 'claude', parallel: 0 });
        const waiting = (await svc.addCard(b.id, { title: 'Write the docs' })).card;
        const busy = (await svc.addCard(b.id, { title: 'Port the API', column: 'doing' })).card;
        const review = (await svc.addCard(b.id, { title: 'Fix the login' })).card;
        await svc.updateCard(review.id, { column: 'review' });
        const done = (await svc.addCard(b.id, { title: 'Old thing' })).card;
        await svc.updateCard(done.id, { column: 'done' });
        const card = (await svc.addCard(b.id, { title: '测试一下这个卡片', body: '看看能不能跑起来' })).card;
        await svc.runCard(card.id, {});
        const text: string = herdr.started.at(-1).text;
        const [task, context] = text.split(BOARD_CONTEXT_MARKER);
        // The person's task first, untouched; the context apart under the marker.
        expect(task).toBe('测试一下这个卡片\n\n看看能不能跑起来');
        expect(context).toBeTruthy();
        expect(text.indexOf('\n\n---\n[Board context]')).toBe(task.length);
        for (const want of [
            `card ${card.id} "测试一下这个卡片"`,
            `the board "Naive AI" (${b.id})`,
            'stood in In progress (doing), column 2 of 4 (To do → In progress → Review → Done)',
            // It moves (to Review when the chat stops): asked where it is, the chat looks first.
            'when asked where it is now, run `alma board card` first',
            'workspace naive-ai, folder /code/naive, agent claude',
            `To do: ${waiting.id} "Write the docs"`,
            `In progress: ${busy.id} "Port the API"`,
            `Review: ${review.id} "Fix the login"`,
            `alma board card ${card.id}`,
            `alma board show ${b.id}`,
            `alma board move ${card.id} review`,
            `alma board add ${b.id} "<title>"`,
        ])
            expect(context).toContain(want);
        // Done cards and the card itself are not "other open cards".
        expect(context).not.toContain(done.id);
        expect(context.split(card.id).length - 1).toBe(3);
    });

    it('a card in a free chat (--pane) is not told the board’s place', () => {
        const text = cardPrompt(
            { id: 'c_1', title: 'T', body: '' },
            { id: 'b_1', name: 'B', workspace: 'alma', parallel: 0 },
            [{ id: 'c_1', title: 'T', column: 'todo' }],
            'doing',
            {}
        );
        expect(text).toContain('It runs in: workspace alma.');
        expect(text).toContain('No other open cards on this board.');
        expect(text).not.toContain('auto-run is on');
        const many = Array.from({ length: 20 }, (_, i) => ({ id: `c_${i + 2}`, title: `Card ${i}`, column: 'todo' as const }));
        expect(cardPrompt({ id: 'c_1', title: 'T', body: '' }, { id: 'b_1', name: 'B', parallel: 5 }, many, 'doing')).toContain('… 5 more');
    });

    it('a card keeps its history, and its chat finds it by pane', async () => {
        const b = svc.createBoard({ name: 'B', workspace: 'alma', parallel: 0 });
        const card = (await svc.addCard(b.id, { title: 'T' })).card;
        await svc.updateCard(card.id, { column: 'doing' });
        herdr.status('w1:p1', 'done');
        await vi.advanceTimersByTimeAsync(SETTLE_MS + 10);
        await svc.sendCard(card.id, { text: 'More, please.' });
        const got = svc.cardWithBoard(card.id);
        expect(got.board).toMatchObject({ id: b.id, name: 'B' });
        expect(got.card.history!.map(e => `${e.event}${e.to ? `:${e.to}` : ''}`)).toEqual(['created:todo', 'moved:doing', 'started', 'moved:review', 'sent', 'moved:doing']);
        expect(got.card.history!.find(e => e.event === 'started')).toMatchObject({ paneId: 'w1:p1' });
        expect(got.card.history!.find(e => e.event === 'sent')).toMatchObject({ note: 'More, please.' });
        // The board's list leaves history out; one card has it.
        expect(svc.get(b.id).cards[0]).not.toHaveProperty('history');
        expect(svc.byPane('w1:p1')).toMatchObject({ card: { id: card.id }, board: { id: b.id } });
        expect(svc.byPane('w9:p9')).toEqual({ card: null, board: null });
    });

    it('a start that fails is in the history', async () => {
        const b = svc.createBoard({ name: 'B', workspace: 'alma', parallel: 0 });
        herdr.failWith('herdr exploded');
        const card = (await svc.addCard(b.id, { title: 'T', column: 'doing' })).card;
        expect(svc.card(card.id).history!.at(-1)).toMatchObject({ event: 'error', note: 'herdr exploded' });
    });
});

describe('taskText', () => {
    it('is the title, then the body', () => {
        expect(taskText({ title: ' Fix ', body: '' })).toBe('Fix');
        expect(taskText({ title: 'Fix', body: ' Why \n' })).toBe('Fix\n\nWhy');
    });
});

describe('card attachments', () => {
    const PNG = Buffer.from('89504e470d0a1a0a0000000d49484452', 'hex');
    let dir: string;
    let file: string;
    let herdr: ReturnType<typeof fakeHerdr>;
    const service = () => new BoardService({ file, herdr: () => herdr.host, changed: () => {} });
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'board-files-'));
        file = path.join(dir, 'boards.json');
        herdr = fakeHerdr();
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    it('an upload waits in staging until a new card claims it, then lives in the card’s folder by its name', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'B', cwd: '/tmp/x', parallel: 0 });
        const shot = svc.stageAttachment(undefined, PNG, 'image/png');
        expect(shot).toMatchObject({ name: 'image.png', kind: 'image', bytes: PNG.length, mime: 'image/png' });
        const pdf = svc.stageAttachment('/Users/me/Desktop/spec.pdf', Buffer.from('%PDF-1.4 …'));
        expect(pdf).toMatchObject({ name: 'spec.pdf', kind: 'file', mime: 'application/pdf' });
        const { card } = await svc.addCard(b.id, { title: 'With files', attach: [shot.id, pdf.id] });
        expect(card.attachments.map(a => a.name)).toEqual(['image.png', 'spec.pdf']);
        const folder = path.join(dir, 'boards', b.id, 'attachments', card.id);
        expect(card.attachments.map(a => a.path)).toEqual([path.join(folder, 'image.png'), path.join(folder, 'spec.pdf')]);
        expect(fs.readFileSync(card.attachments[0].path)).toEqual(PNG);
        expect(fs.readdirSync(path.join(dir, 'boards', '.staging'))).toEqual([]);
        // Claimed once: a second claim is refused, and nothing was made.
        await expect(svc.addCard(b.id, { title: 'Again', attach: [shot.id] })).rejects.toThrow(/no uploaded file/);
        expect(svc.get(b.id).cards).toHaveLength(1);
    });

    it('a card’s chat is told each file by absolute path', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'B', cwd: '/tmp/x', parallel: 0 });
        const a1 = svc.stageAttachment('one.png', PNG);
        const a2 = svc.stageAttachment('two.png', PNG);
        const a3 = svc.stageAttachment('doc.pdf', Buffer.from('%PDF'));
        const { card } = await svc.addCard(b.id, { title: 'Look', body: 'See the shots', attach: [a1.id, a2.id, a3.id], column: 'doing' });
        const task = userPart(herdr.started[0].text);
        for (const a of card.attachments) expect(task).toContain(`\`${a.path}\``);
        expect(task).toMatch(/^Look\n\nSee the shots\n\nAttached files \(3\)/);
        expect(task).toContain('(image, 16 B)');
        expect(taskText(card)).toBe(task);
    });

    it('edit adds and removes files, the same name twice gets its own; both persist', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'B', cwd: '/tmp/x', parallel: 0 });
        const { card } = await svc.addCard(b.id, { title: 'T', attach: [svc.stageAttachment('a.png', PNG).id] });
        const more = await svc.updateCard(card.id, { attach: [svc.stageAttachment('a.png', PNG).id, svc.stageAttachment('notes.txt', Buffer.from('hi')).id] });
        expect(more.card.attachments.map(a => a.name)).toEqual(['a.png', 'a-2.png', 'notes.txt']);
        const first = more.card.attachments[0];
        const less = await svc.updateCard(card.id, { detach: [first.id] });
        expect(less.card.attachments.map(a => a.name)).toEqual(['a-2.png', 'notes.txt']);
        expect(fs.existsSync(first.path)).toBe(false);
        expect(svc.card(card.id).history!.map(e => e.event)).toEqual(['created', 'attached', 'attached', 'detached']);
        // A bad id stops the whole edit before anything is removed.
        await expect(svc.updateCard(card.id, { detach: [less.card.attachments[0].id], attach: ['a_nope00'] })).rejects.toThrow(/no uploaded file/);
        expect(svc.card(card.id).attachments).toHaveLength(2);
        const again = service();
        expect(again.card(card.id).attachments.map(a => a.name)).toEqual(['a-2.png', 'notes.txt']);
        expect(again.attachment(card.id, less.card.attachments[1].id).path).toBe(less.card.attachments[1].path);
    });

    it('deleting a card or its board deletes its files; a card without any shows an empty list', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'B', cwd: '/tmp/x', parallel: 0 });
        const { card } = await svc.addCard(b.id, { title: 'T', attach: [svc.stageAttachment('a.png', PNG).id] });
        const plain = (await svc.addCard(b.id, { title: 'Plain' })).card;
        expect(plain.attachments).toEqual([]);
        const p = card.attachments[0].path;
        svc.deleteCard(card.id);
        expect(fs.existsSync(path.dirname(p))).toBe(false);
        const c2 = (await svc.addCard(b.id, { title: 'T2', attach: [svc.stageAttachment('b.png', PNG).id] })).card;
        svc.deleteBoard(b.id);
        expect(fs.existsSync(c2.attachments[0].path)).toBe(false);
        expect(fs.existsSync(path.join(dir, 'boards', b.id))).toBe(false);
    });

    it('names stay one plain file name', () => {
        const svc = service();
        expect(svc.stageAttachment('../../etc/passwd', Buffer.from('x')).name).toBe('passwd');
        expect(svc.stageAttachment('C:\\Users\\me\\shot', PNG).name).toBe('shot.png');
        expect(svc.stageAttachment('bad\u0000name.txt', Buffer.from('x')).name).toBe('badname.txt');
        expect(() => svc.stageAttachment('empty.txt', Buffer.alloc(0))).toThrow(/empty/);
    });
});

describe('boards kept in their project', () => {
    let herdr: ReturnType<typeof fakeHerdr>;
    let root: string;
    let proj: string;
    let file: string;
    const projFile = () => path.join(proj, '.alma', 'boards.json');
    const read = () => JSON.parse(fs.readFileSync(projFile(), 'utf8'));
    const service = (global = file) => new BoardService({ file: global, herdr: () => herdr.host, changed: () => {} });
    /** Something else edits the file (a pull): a new mtime, whatever the size. */
    const edit = (f: (raw: any) => void) => {
        const raw = read();
        f(raw);
        fs.writeFileSync(projFile(), `${JSON.stringify(raw, null, 2)}\n`);
        const later = new Date(Date.now() + 5000);
        fs.utimesSync(projFile(), later, later);
    };
    beforeEach(() => {
        herdr = fakeHerdr();
        root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'projboards-')));
        proj = path.join(root, 'app');
        fs.mkdirSync(proj);
        file = path.join(root, 'userData', 'boards.json');
    });
    afterEach(() => fs.rmSync(root, { recursive: true, force: true }));

    it('writes what a team shares, sorted and indented, and reads it back on another computer', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Ship', cwd: proj, project: true, agent: 'codex', parallel: 0, follow: true, archiveDone: true, worktrees: true });
        expect(b.projectDir).toBe(proj);
        const one = (await svc.addCard(b.id, { title: 'One', body: 'Do one', model: 'gpt-5.5' })).card;
        const two = (await svc.addCard(b.id, { title: 'Two', column: 'doing' })).card;
        const text = fs.readFileSync(projFile(), 'utf8');
        expect(text.endsWith('}\n')).toBe(true);
        expect(text.split('\n')[1]).toBe('  "boards": [');
        const raw = JSON.parse(text);
        expect(Object.keys(raw)).toEqual(['boards', 'version']);
        expect(raw.version).toBe(1);
        const entry = raw.boards[0];
        expect(Object.keys(entry)).toEqual(['agent', 'archiveDone', 'cards', 'createdAt', 'id', 'name', 'updatedAt', 'worktrees']);
        expect(entry.cards.map((c: any) => c.id)).toEqual([one.id, two.id].sort());
        expect(entry.cards.find((c: any) => c.id === one.id)).toEqual({
            body: 'Do one',
            column: 'todo',
            createdAt: one.createdAt,
            id: one.id,
            model: 'gpt-5.5',
            order: 0,
            title: 'One',
            updatedAt: one.updatedAt,
        });
        expect(svc.card(two.id).chat).toBeTruthy();
        // The same state writes the same bytes.
        svc.updateBoard(b.id, {});
        const again = fs.readFileSync(projFile(), 'utf8');
        expect(again.replace(/"updatedAt": "[^"]+"/g, '')).toBe(text.replace(/"updatedAt": "[^"]+"/g, ''));

        // Another computer: its own Alma file, and a herdr workspace in the project.
        herdr.host.snapshot = () => ({ panes: [], workspaces: [{ workspace_id: 'w7', label: 'app', worktree: { repo_root: proj } }] });
        const other = service(path.join(root, 'other', 'boards.json'));
        const seen = other.get('Ship');
        expect(seen.board).toMatchObject({ id: b.id, name: 'Ship', agent: 'codex', archiveDone: true, worktrees: true, parallel: 0, follow: false, projectDir: proj, cwd: proj });
        expect(seen.cards.map(c => [c.id, c.title, c.body, c.column, c.model])).toEqual([
            [one.id, 'One', 'Do one', 'todo', 'gpt-5.5'],
            [two.id, 'Two', '', 'doing', undefined],
        ]);
        expect(seen.cards[1].chat).toBeUndefined();
    });

    it('never puts what only this computer knows in the project', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Local', cwd: proj, workspace: 'secret-ws', parallel: 0, follow: true, project: true });
        const staged = svc.stageAttachment('notes.txt', Buffer.from('hi'));
        const card = (await svc.addCard(b.id, { title: 'Run', column: 'doing', attach: [staged.id], cwd: '/private/here' })).card;
        herdr.replies.set(card.chat!.paneId, 'All done here');
        herdr.status(card.chat!.paneId, 'done');
        await svc.chatStopped(card.chat!.paneId, 'done');
        expect(svc.card(card.id).lastReply).toBe('All done here');
        const text = fs.readFileSync(projFile(), 'utf8');
        for (const local of ['secret-ws', 'parallel', 'follow', 'projectDir', 'cwd', 'workspace', 'chat', 'paneId', 'lastReply', 'All done here', 'history', 'attachments', 'notes.txt', 'boardId', root])
            expect(text).not.toContain(local);
        // Alma's own file keeps all of it.
        const own = fs.readFileSync(file, 'utf8');
        for (const local of ['secret-ws', 'All done here', 'notes.txt', 'paneId']) expect(own).toContain(local);
    });

    it('moving a board in and out of its project keeps every card and chat', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Move', cwd: proj, parallel: 0 });
        const a = (await svc.addCard(b.id, { title: 'A' })).card;
        const run = (await svc.addCard(b.id, { title: 'Run', column: 'doing' })).card;
        expect(fs.existsSync(projFile())).toBe(false);
        // A teammate's board already in the project stays in it (and shows here: its folder is the board's).
        fs.mkdirSync(path.dirname(projFile()));
        fs.writeFileSync(projFile(), JSON.stringify({ version: 1, boards: [{ id: 'b_team', name: 'Team', cards: [{ id: 'c_t', title: 'T', column: 'todo', order: 0 }] }] }));

        expect(svc.updateBoard(b.id, { project: true }).projectDir).toBe(proj);
        expect(read().boards.map((x: any) => x.id)).toEqual([b.id, 'b_team'].sort());
        expect(read().boards.find((x: any) => x.id === 'b_team').cards.map((c: any) => c.id)).toEqual(['c_t']);
        expect(svc.list().map(x => x.name).sort()).toEqual(['Move', 'Team']);
        expect(svc.get(b.id).cards.map(c => c.id)).toEqual([a.id, run.id]);
        expect(svc.card(run.id).chat?.paneId).toBe(run.chat!.paneId);
        expect(service().get(b.id).cards.map(c => c.id)).toEqual([a.id, run.id]);

        const out = svc.updateBoard(b.id, { project: false });
        expect(out.projectDir).toBeUndefined();
        expect(read().boards.map((x: any) => x.id)).toEqual(['b_team']);
        expect(svc.get(b.id).cards.map(c => c.id)).toEqual([a.id, run.id]);
        const reloaded = service();
        expect(reloaded.get(b.id).cards.map(c => [c.id, !!c.chat])).toEqual([
            [a.id, false],
            [run.id, true],
        ]);
        // The last board out takes the file (and an empty .alma) with it.
        reloaded.deleteBoard('Team');
        expect(fs.existsSync(path.join(proj, '.alma'))).toBe(false);
        expect(reloaded.get(b.id).cards).toHaveLength(2);
    });

    it('picks up the file when someone else changes it, and hides what it no longer has until it is back', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Pull', cwd: proj, project: true, parallel: 0 });
        const keep = (await svc.addCard(b.id, { title: 'Keep' })).card;
        const gone = (await svc.addCard(b.id, { title: 'Gone', column: 'doing' })).card;
        const before = fs.readFileSync(projFile(), 'utf8');

        edit(raw => {
            const entry = raw.boards[0];
            entry.name = 'Pulled';
            entry.cards = entry.cards.filter((c: any) => c.id !== gone.id);
            entry.cards.find((c: any) => c.id === keep.id).title = 'Kept';
            entry.cards.push({ id: 'c_new', title: 'From a teammate', body: 'x', column: 'review', order: 0, createdAt: 'a', updatedAt: 'b' });
            entry.cards.push({ id: 'c_odd', title: 'Odd column', column: 'later', order: -1, agent: 'nobody' });
            entry.cards.push({ id: 'c_untitled', column: 'todo' });
            raw.boards.push({ id: 'b_new', name: 'Their board', cards: [{ id: 'c_their', title: 'Theirs', column: 'todo', order: 0 }] });
        });
        const got = svc.get(b.id);
        expect(got.board.name).toBe('Pulled');
        expect(got.cards.map(c => [c.id, c.title, c.column, c.agent])).toEqual([
            [keep.id, 'Kept', 'todo', undefined],
            ['c_odd', 'Odd column', 'todo', undefined],
            ['c_new', 'From a teammate', 'review', undefined],
        ]);
        expect(() => svc.card(gone.id)).toThrow(BoardError);
        expect(svc.list().map(x => x.name).sort()).toEqual(['Pulled', 'Their board']);
        expect(svc.get('Their board').board).toMatchObject({ projectDir: proj, parallel: 0 });

        // The file goes (a branch without it): the boards hide, nothing is lost.
        fs.rmSync(projFile());
        expect(svc.list()).toEqual([]);
        fs.writeFileSync(projFile(), before);
        const later = new Date(Date.now() + 10000);
        fs.utimesSync(projFile(), later, later);
        expect(svc.list().map(x => x.name)).toEqual(['Pull']);
        expect(svc.card(gone.id).chat?.paneId).toBe(gone.chat!.paneId);
        expect(svc.get(b.id).cards.map(c => c.title)).toEqual(['Keep', 'Gone']);
    });

    it('finds a project from the board workspace, and says why it cannot', () => {
        herdr.host.snapshot = () => ({ panes: [], workspaces: [{ workspace_id: 'w9', label: 'App', worktree: { repo_root: `${proj}/` } }] });
        const svc = service();
        expect(svc.createBoard({ name: 'WS', workspace: 'app', project: true }).projectDir).toBe(proj);
        expect(fs.existsSync(projFile())).toBe(true);
        expect(() => svc.createBoard({ name: 'Nowhere', project: true })).toThrow(/needs a folder/);
        expect(() => svc.createBoard({ name: 'Missing', cwd: path.join(root, 'nope'), project: true })).toThrow(/not a folder/);
        expect(() => svc.createBoard({ name: 'Bad', cwd: proj, project: 'yes' })).toThrow(/true or false/);
        expect(svc.list().map(x => x.name)).toEqual(['WS']);
    });

    it('leaves a broken file alone', () => {
        fs.mkdirSync(path.dirname(projFile()));
        fs.writeFileSync(projFile(), '<<<<<<< HEAD\n');
        const svc = service();
        expect(() => svc.createBoard({ name: 'X', cwd: proj, project: true })).toThrow(/not a boards file/);
        expect(fs.readFileSync(projFile(), 'utf8')).toBe('<<<<<<< HEAD\n');
        expect(svc.list()).toEqual([]);
    });
});

describe('a board syncing its issues', () => {
    let herdr: ReturnType<typeof fakeHerdr>;
    let root: string;
    let proj: string;
    let file: string;
    let gh: ReturnType<typeof fakeGh>;
    let clock: number;
    const projFile = () => path.join(proj, '.alma', 'boards.json');
    const read = () => JSON.parse(fs.readFileSync(projFile(), 'utf8'));
    let bumps = 0;
    const edit = (f: (raw: any) => void) => {
        const raw = read();
        f(raw);
        fs.writeFileSync(projFile(), `${JSON.stringify(raw, null, 2)}\n`);
        const later = new Date(Date.now() + 5000 * ++bumps);
        fs.utimesSync(projFile(), later, later);
    };
    const settle = async () => {
        for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r));
    };
    const service = (global = file) => new BoardService({ file: global, herdr: () => herdr.host, changed: () => {}, runCli: gh.run, now: () => clock });

    /** gh as GitHub answers it: open and closed issues, and every call made. */
    function fakeGh() {
        const issues = new Map<number, { title: string; body: string; open: boolean }>();
        const calls: string[][] = [];
        let fail: CliResult | null = null;
        let failClose: CliResult | null = null;
        const json = (n: number) => {
            const i = issues.get(n)!;
            return { number: n, title: i.title, body: i.body, url: `https://github.com/acme/app/issues/${n}`, state: i.open ? 'OPEN' : 'CLOSED' };
        };
        const ok = (v: unknown): CliResult => ({ code: 0, stdout: typeof v === 'string' ? v : JSON.stringify(v), stderr: '' });
        const run: CliRunner = async (cmd, args) => {
            calls.push([cmd, ...args]);
            if (fail) return fail;
            const [, verb] = args;
            if (verb === 'list') {
                const label = args.includes('--label') ? args[args.indexOf('--label') + 1] : null;
                return ok([...issues.keys()].filter(n => issues.get(n)!.open && (!label || issues.get(n)!.title.includes(label))).sort((a, b) => b - a).map(json));
            }
            if (verb === 'view') {
                const n = Number(args[2]);
                return issues.has(n) ? ok(json(n)) : { code: 1, stdout: '', stderr: 'GraphQL: Could not resolve to an issue' };
            }
            if (verb === 'close') {
                if (failClose) return failClose;
                const i = issues.get(Number(args[2]))!;
                if (!i.open) return { code: 0, stdout: '', stderr: '! already closed' };
                i.open = false;
                return ok('');
            }
            if (verb === 'create') {
                const n = Math.max(0, ...issues.keys()) + 1;
                issues.set(n, { title: args[args.indexOf('--title') + 1], body: args[args.indexOf('--body') + 1], open: true });
                return ok(`https://github.com/acme/app/issues/${n}\n`);
            }
            return { code: 1, stdout: '', stderr: `unknown ${args.join(' ')}` };
        };
        return {
            run,
            issues,
            calls,
            open: (n: number, title: string, body = '') => issues.set(n, { title, body, open: true }),
            failWith: (r: CliResult | null) => (fail = r),
            failCloseWith: (r: CliResult | null) => (failClose = r),
            closes: () => calls.filter(c => c[2] === 'close'),
        };
    }

    beforeEach(() => {
        herdr = fakeHerdr();
        gh = fakeGh();
        clock = 1_000_000;
        root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'issueboards-')));
        proj = path.join(root, 'app');
        fs.mkdirSync(path.join(proj, '.git'), { recursive: true });
        fs.writeFileSync(path.join(proj, '.git', 'config'), '[remote "origin"]\n\turl = git@github.com:acme/app.git\n');
        file = path.join(root, 'userData', 'boards.json');
    });
    afterEach(() => fs.rmSync(root, { recursive: true, force: true }));

    const key = (n: number) => `github.com/acme/app#${n}`;

    it('imports open issues once, shares them through the project file, and takes their edits', async () => {
        gh.open(1, 'Fix login', 'Safari');
        gh.open(2, 'Dark mode');
        const svc = service();
        const b = svc.createBoard({ name: 'Ship', cwd: proj, project: true, parallel: 0, issues: true });
        expect(b.issues).toEqual({ provider: 'github', host: 'github.com', repo: 'acme/app' });
        expect(b.issueRemote).toEqual({ provider: 'github', host: 'github.com', repo: 'acme/app' });
        await svc.syncIssues('Ship');
        let cards = svc.get(b.id).cards;
        expect(cards.map(c => [c.id, c.title, c.body, c.column, c.issue?.number])).toEqual([
            [issueCardId(b.id, key(1)), 'Fix login', 'Safari', 'todo', 1],
            [issueCardId(b.id, key(2)), 'Dark mode', '', 'todo', 2],
        ]);
        expect(gh.calls[0]).toEqual(['gh', 'issue', 'list', '--repo', 'acme/app', '--state', 'open', '--limit', '100', '--json', 'number,title,body,url,state']);

        // The project file keeps the sync and each card's issue.
        const entry = read().boards[0];
        expect(entry.issues).toEqual({ host: 'github.com', provider: 'github', repo: 'acme/app' });
        const ref = entry.cards.find((c: any) => c.issue.number === 1).issue;
        expect(Object.keys(ref)).toEqual(['host', 'number', 'provider', 'repo', 'sig', 'url']);
        expect(ref.url).toBe('https://github.com/acme/app/issues/1');

        // A teammate's computer reads them back, and its sync makes no second card.
        herdr.host.snapshot = () => ({ panes: [], workspaces: [{ workspace_id: 'w7', label: 'app', worktree: { repo_root: proj } }] });
        const other = service(path.join(root, 'other', 'boards.json'));
        expect(other.get('Ship').cards.map(c => [c.id, c.issue?.number, c.issue?.sig])).toEqual(cards.map(c => [c.id, c.issue?.number, c.issue?.sig]));
        await other.syncIssues('Ship');
        expect(other.get('Ship').cards).toHaveLength(2);

        // An edit there comes in; a card edited here keeps its edit.
        await svc.updateCard(cards[1].id, { title: 'Dark mode, mine' });
        gh.open(1, 'Fix login on Safari', 'Safari 18');
        gh.open(2, 'Dark mode everywhere');
        gh.open(3, 'New one');
        await svc.syncIssues('Ship');
        cards = svc.get(b.id).cards;
        expect(cards.map(c => [c.title, c.body])).toEqual([
            ['Fix login on Safari', 'Safari 18'],
            ['Dark mode, mine', ''],
            ['New one', ''],
        ]);

        // Two computers linked #3 to cards of their own: one stays.
        edit(raw => raw.boards[0].cards.push({ ...raw.boards[0].cards.find((c: any) => c.issue?.number === 3), id: 'c_000000' }));
        expect(svc.get(b.id).cards.filter(c => c.issue?.number === 3)).toHaveLength(2);
        await svc.syncIssues('Ship');
        expect(svc.get(b.id).cards.filter(c => c.issue?.number === 3).map(c => c.id)).toEqual(['c_000000']);
    });

    it('moves a card to Done when its issue is closed, and back when it is reopened', async () => {
        gh.open(4, 'Close me');
        const svc = service();
        const b = svc.createBoard({ name: 'Close', cwd: proj, project: true, parallel: 0, issues: true });
        await svc.syncIssues(b.id);
        const id = issueCardId(b.id, key(4));
        gh.issues.get(4)!.open = false;
        await svc.syncIssues(b.id);
        expect(svc.card(id)).toMatchObject({ column: 'done', issue: { closed: true } });
        expect(gh.calls.some(c => c[2] === 'view' && c[3] === '4')).toBe(true);
        expect(gh.closes()).toEqual([]);
        expect(read().boards[0].cards[0].issue.closed).toBe(true);
        gh.open(4, 'Close me');
        await svc.syncIssues(b.id);
        expect(svc.card(id).column).toBe('todo');
        expect(svc.card(id).issue?.closed).toBeUndefined();
    });

    it('comments on and closes an issue when its card reaches Done (unless told not to)', async () => {
        gh.open(5, 'Ship it');
        gh.open(6, 'Keep open');
        const svc = service();
        const b = svc.createBoard({ name: 'Done', cwd: proj, parallel: 0, issues: true });
        await svc.syncIssues(b.id);
        const five = issueCardId(b.id, key(5));
        await svc.updateCard(five, { column: 'done' });
        await settle();
        expect(gh.closes()).toEqual([['gh', 'issue', 'close', '5', '--repo', 'acme/app', '--comment', 'Done in Alma (board "Done").']]);
        expect(svc.card(five).issue?.closed).toBe(true);
        expect(gh.issues.get(5)!.open).toBe(false);

        svc.updateBoard(b.id, { issues: { close: false } });
        expect(svc.get(b.id).board.issues?.close).toBe(false);
        await svc.updateCard(issueCardId(b.id, key(6)), { column: 'done' });
        await settle();
        expect(gh.closes()).toHaveLength(1);

        // A close that fails says so on the card, and the next sync tries again.
        svc.updateBoard(b.id, { issues: { close: true } });
        gh.failCloseWith({ code: 1, stdout: '', stderr: 'HTTP 403: Resource not accessible' });
        await svc.syncIssues(b.id);
        await settle();
        expect(svc.card(issueCardId(b.id, key(6))).error).toContain('`gh issue close` failed: HTTP 403');
        gh.failCloseWith(null);
        clock += 10 * 60_000;
        svc.sweep();
        await settle();
        expect(svc.card(issueCardId(b.id, key(6)))).toMatchObject({ issue: { closed: true } });
        expect(svc.card(issueCardId(b.id, key(6))).error).toBeUndefined();
    });

    it('says what to run when gh is missing or logged out, and never throws from the tick', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Err', cwd: proj, parallel: 0, issues: true });
        gh.failWith({ code: -1, stdout: '', stderr: '', missing: true });
        await svc.syncIssues(b.id);
        expect(svc.get(b.id).board.issuesError).toBe('GitHub CLI `gh` is not installed: get it from https://cli.github.com, then run `gh auth login`');
        gh.failWith({ code: 4, stdout: '', stderr: 'To get started with GitHub CLI, please run:  gh auth login' });
        clock += ISSUE_SYNC;
        expect(() => svc.sweep()).not.toThrow();
        await settle();
        expect(svc.get(b.id).board.issuesError).toBe('`gh` is not logged in to github.com: run `gh auth login --hostname github.com`');
        // The error is this computer's: not in the project's file.
        expect(fs.existsSync(projFile())).toBe(false);
        gh.failWith(null);
        await svc.syncIssues(b.id);
        expect(svc.get(b.id).board.issuesError).toBeUndefined();
    });

    it('syncs on the tick every few minutes', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Tick', cwd: proj, parallel: 0, issues: { label: 'alma' } });
        await settle();
        const lists = () => gh.calls.filter(c => c[2] === 'list').length;
        expect(lists()).toBe(1);
        expect(gh.calls[0].slice(-2)).toEqual(['--label', 'alma']);
        svc.sweep();
        await settle();
        expect(lists()).toBe(1);
        gh.open(7, 'alma: tick');
        clock += ISSUE_SYNC;
        svc.sweep();
        await settle();
        expect(lists()).toBe(2);
        expect(svc.get(b.id).cards.map(c => c.title)).toEqual(['alma: tick']);
    });

    it('does not take back an issue whose card was deleted, and opens an issue from a card', async () => {
        gh.open(8, 'Not for us');
        const svc = service();
        const b = svc.createBoard({ name: 'Skip', cwd: proj, project: true, parallel: 0, issues: true });
        await svc.syncIssues(b.id);
        svc.deleteCard(issueCardId(b.id, key(8)));
        await svc.syncIssues(b.id);
        expect(svc.get(b.id).cards).toEqual([]);
        expect(read().boards[0].issues.skip).toEqual([8]);

        const card = (await svc.addCard(b.id, { title: 'From Alma', body: 'Details' })).card;
        const { card: linked } = await svc.createIssue(card.id);
        expect(linked.issue).toMatchObject({ provider: 'github', number: 9, url: 'https://github.com/acme/app/issues/9' });
        expect(gh.issues.get(9)).toEqual({ title: 'From Alma', body: 'Details', open: true });
        await expect(svc.createIssue(card.id)).rejects.toThrow(/already issue #9/);
        await svc.syncIssues(b.id);
        expect(svc.get(b.id).cards.map(c => c.title)).toEqual(['From Alma']);
    });

    it('needs a GitHub or Gitea remote', () => {
        const bare = path.join(root, 'bare');
        fs.mkdirSync(bare);
        const svc = service();
        expect(() => svc.createBoard({ name: 'Bare', cwd: bare, issues: true })).toThrow(/no GitHub or Gitea remote/);
        const b = svc.createBoard({ name: 'Bare', cwd: bare });
        expect(b.issueRemote).toBeUndefined();
        expect(() => svc.updateBoard(b.id, { issues: 'yes' })).toThrow(/true, false/);
        expect(svc.createBoard({ name: 'Off', cwd: proj, issues: true }).issues).toBeTruthy();
        expect(svc.updateBoard('Off', { issues: false }).issues).toBeUndefined();
    });
});

const ISSUE_SYNC = 3 * 60_000;

describe('renderProjectFile', () => {
    it('is the same bytes as the Go server writes', () => {
        // server-go/internal/board/project_test.go has the same text.
        const text = renderProjectFile([
            { id: 'b_2', name: 'Zed <&> "q" ü 😀  ', cards: [], updatedAt: 't', createdAt: 't' },
            { id: 'b_1', name: 'A', pause: '14:00-18:00', archiveDone: false, cards: [{ order: 1, id: 'c_1', title: 'T', body: 'line\nnext\ttab \\ /', column: 'todo' }] },
        ]);
        expect(text).toBe(PROJECT_GOLDEN);
    });
});

const PROJECT_GOLDEN = `{
  "boards": [
    {
      "archiveDone": false,
      "cards": [
        {
          "body": "line\\nnext\\ttab \\\\ /",
          "column": "todo",
          "id": "c_1",
          "order": 1,
          "title": "T"
        }
      ],
      "id": "b_1",
      "name": "A",
      "pause": "14:00-18:00"
    },
    {
      "cards": [],
      "createdAt": "t",
      "id": "b_2",
      "name": "Zed <&> \\"q\\" ü 😀  ",
      "updatedAt": "t"
    }
  ],
  "version": 1
}
`;
