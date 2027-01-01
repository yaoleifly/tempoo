/**
 * `alma board show b_0s7wqr --json` looked up a board named "b_0s7wqr --json",
 * and `alma board show c_fa1gcb` (a card id) only said "no board"
 * (Discord: pseudoyu). --json now prints the server's answer, any other option
 * is an error, and a card id given to show shows that card.
 */
import { execFile } from 'node:child_process';
import { createServer, type Server } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

let server: Server | null = null;
afterEach(async () => {
    await new Promise<void>(resolve => (server ? server.close(() => resolve()) : resolve()));
    server = null;
});

const board = { id: 'b_0s7wqr', name: 'Alma', counts: { todo: 1, doing: 0, review: 0, done: 0, needsYou: 0 }, workspace: 'alma', parallel: 0 };
const card = { id: 'c_fa1gcb', boardId: board.id, title: 'Fix it', column: 'todo', history: [] };

const synced = { ...board, issues: { provider: 'github', host: 'github.com', repo: 'acme/app', label: 'alma' } };
const project = { id: 'b_proj01', name: 'Ship', counts: board.counts, cwd: '/src/app', parallel: 0, projectSync: { provider: 'github', host: 'github.com', owner: 'acme', number: 5, title: 'Roadmap' } };
const unscoped = { ...project, projectSyncError: '`gh` may not use GitHub Projects yet: run `gh auth refresh -s project`' };
const linked = { ...card, issue: { provider: 'github', host: 'github.com', repo: 'acme/app', number: 9, url: 'https://github.com/acme/app/issues/9', sig: 's' } };

/** A server with one board and one card; records the paths asked for, and the bodies sent. */
async function fakeAlma(): Promise<{ url: string; paths: string[]; bodies: Record<string, unknown>[] }> {
    const paths: string[] = [];
    const bodies: Record<string, unknown>[] = [];
    server = createServer(async (req, res) => {
        const p = decodeURIComponent(new URL(req.url ?? '/', 'http://x').pathname);
        paths.push(p);
        let raw = '';
        for await (const chunk of req) raw += chunk;
        if (raw) bodies.push(JSON.parse(raw));
        res.setHeader('Content-Type', 'application/json');
        if (p === `/api/boards/${project.id}`) return res.end(JSON.stringify(req.method === 'PATCH' ? { board: project } : { board: project, cards: [] }));
        if (p === `/api/boards/${project.id}/project/sync`) return res.end(JSON.stringify({ board: unscoped }));
        if (p === `/api/boards/${project.id}/projects`) return res.end(JSON.stringify({ projects: [{ owner: 'acme', number: 5, title: 'Roadmap', url: 'https://github.com/orgs/acme/projects/5' }] }));
        if (p === `/api/boards/cards/${card.id}/item`) return res.end(JSON.stringify({ card: { ...card, item: { id: 'PVTI_1', status: 'Todo' } } }));
        if (p === `/api/boards/${board.id}/issues/sync`) return res.end(JSON.stringify({ board: synced }));
        if (p === `/api/boards/cards/${card.id}/issue`) return res.end(JSON.stringify({ card: linked }));
        if (req.method === 'PATCH' && p === `/api/boards/${board.id}`) return res.end(JSON.stringify({ board: synced }));
        if (p === '/api/boards') return res.end(JSON.stringify({ boards: [board] }));
        if (p === `/api/boards/${board.id}` || p === '/api/boards/Alma') return res.end(JSON.stringify({ board, cards: [card] }));
        if (p === `/api/boards/cards/${card.id}`) return res.end(JSON.stringify({ card, board }));
        if (p === '/api/boards/overview') return res.end(JSON.stringify({ boards: [board], activeCards: [], needsYouCards: [], runs: [], counts: { doing: 0, needsYou: 0, review: 0, activeRuns: 1 } }));
        if (p === `/api/boards/${board.id}/runs`) return res.end(JSON.stringify({ boardId: board.id, activeRuns: 1, totalAttempts: 3, totalKept: 1, runs: [{ runId: 'run_1', cardId: card.id, cardTitle: card.title, status: 'running', keptCount: 1, totalAttempts: 3, undoneCount: 2 }] }));
        if (p === `/api/boards/cards/${card.id}/run/check`) return res.end(JSON.stringify({ attempt: { id: 'att_0001', seq: 1, status: 'kept', reason: 'All tests passed' } }));
        if (p === `/api/boards/cards/${card.id}/run/queue`) return res.end(JSON.stringify({ run: { id: 'run_1', nextQueue: [{ id: 'q_1', text: 'Try caching' }] } }));
        if (p === `/api/boards/cards/${card.id}/run/land`) return res.end(JSON.stringify({ ok: true, branch: 'alma/c_fa1gcb-t1', strategy: 'merge', result: 'abc1234' }));
        res.statusCode = 404;
        res.end(JSON.stringify({ error: { code: 'not_found', message: `no board "${p.split('/').pop()}"` } }));
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const a = server.address();
    if (!a || typeof a === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${a.port}`, paths, bodies };
}

async function run(url: string, ...args: string[]) {
    const env = { ...process.env, ALMA_API_URL: url };
    delete env.HERDR_PANE_ID;
    delete env.HC_TERMINAL_ID;
    try {
        const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, 'board', ...args], { env });
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number; stderr?: string; stdout?: string };
        return { code: e.code ?? 1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

describe('alma board options', () => {
    it('show --json prints the board and its cards as JSON', async () => {
        const alma = await fakeAlma();
        const r = await run(alma.url, 'show', board.id, '--json');
        expect(r.code).toBe(0);
        expect(JSON.parse(r.stdout)).toEqual({ board, cards: [card] });
        expect(alma.paths).not.toContain(`/api/boards/${board.id} --json`);
    });

    it('list and card take --json too', async () => {
        const alma = await fakeAlma();
        expect(JSON.parse((await run(alma.url, '--json')).stdout)).toEqual({ boards: [board] });
        expect(JSON.parse((await run(alma.url, 'ls', '--json')).stdout)).toEqual({ boards: [board] });
        expect(JSON.parse((await run(alma.url, 'card', card.id, '--json')).stdout)).toEqual({ card, board });
    });

    it('an unknown option is an error, not part of the board name', async () => {
        const alma = await fakeAlma();
        const r = await run(alma.url, 'show', board.id, '--jsno');
        expect(r.code).not.toBe(0);
        expect(r.stderr).toContain('unknown option --jsno');
        expect(alma.paths).toEqual([]);
    });

    it('show with a card id shows that card', async () => {
        const alma = await fakeAlma();
        const r = await run(alma.url, 'show', card.id);
        expect(r.code).toBe(0);
        expect(r.stdout).toContain(`Card:  ${card.id} "Fix it"`);
        expect(alma.paths).toContain(`/api/boards/cards/${card.id}`);
    });

    it('a board name still works', async () => {
        const alma = await fakeAlma();
        const r = await run(alma.url, 'show', 'Alma');
        expect(r.code).toBe(0);
        expect(r.stdout).toContain('b_0s7wqr  "Alma"');
    });
});

describe('alma board and issues', () => {
    it('set --issues sends the sync, its label and whether Done closes', async () => {
        const alma = await fakeAlma();
        let r = await run(alma.url, 'set', board.id, '--issues', 'on', '--issue-label', 'alma');
        expect(r.code).toBe(0);
        expect(r.stdout).toContain('syncs issues of acme/app labelled alma');
        r = await run(alma.url, 'set', board.id, '--close-issues', 'off');
        r = await run(alma.url, 'set', board.id, '--issues', 'off');
        expect(alma.bodies.map(b => b.issues)).toEqual([{ label: 'alma' }, { close: false }, false]);
    });

    it('sync and issue call the board and the card', async () => {
        const alma = await fakeAlma();
        const s = await run(alma.url, 'sync', board.id);
        expect(s.code).toBe(0);
        expect(alma.paths).toContain(`/api/boards/${board.id}/issues/sync`);
        const i = await run(alma.url, 'issue', card.id);
        expect(i.code).toBe(0);
        expect(i.stdout).toContain('is issue #9: https://github.com/acme/app/issues/9');
    });
});

describe('alma board and projects', () => {
    it('set --sync-project links, then sends the field and map on the link', async () => {
        const alma = await fakeAlma();
        const r = await run(alma.url, 'set', project.id, '--sync-project', 'acme/5', '--project-map', 'todo=Backlog,done=Shipped,review=');
        expect(r.code).toBe(0);
        expect(r.stdout).toContain('syncs with project acme/5 "Roadmap"');
        await run(alma.url, 'set', project.id, '--project-field', 'Stage');
        await run(alma.url, 'set', project.id, '--sync-project', 'off');
        expect(alma.bodies.map(b => b.projectSync)).toEqual(['acme/5', { map: { todo: 'Backlog', done: 'Shipped', review: null } }, { field: 'Stage' }, false]);
        // Only the project changed: no other PATCH went out.
        expect(alma.bodies).toHaveLength(4);
    });

    it('sync syncs the project of a linked board and shows what went wrong', async () => {
        const alma = await fakeAlma();
        const r = await run(alma.url, 'sync', project.id);
        expect(r.code).not.toBe(0);
        expect(alma.paths).toContain(`/api/boards/${project.id}/project/sync`);
        expect(alma.paths).not.toContain(`/api/boards/${project.id}/issues/sync`);
        expect(r.stdout).toContain('project: `gh` may not use GitHub Projects yet: run `gh auth refresh -s project`');
    });

    it('projects lists, item adds a card', async () => {
        const alma = await fakeAlma();
        const l = await run(alma.url, 'projects', project.id);
        expect(l.stdout).toContain('acme/5  Roadmap  https://github.com/orgs/acme/projects/5');
        const i = await run(alma.url, 'item', card.id);
        expect(i.code).toBe(0);
        expect(i.stdout).toContain('is in the project as Todo (a draft)');
    });
});

describe('alma board autopilot commands', () => {
    it('supports overview, runs, check, queue, and land subcommands', async () => {
        const alma = await fakeAlma();
        const ov = await run(alma.url, 'overview');
        expect(ov.code).toBe(0);
        expect(ov.stdout).toContain('1 active autopilot runs');

        const rs = await run(alma.url, 'runs', board.id);
        expect(rs.code).toBe(0);
        expect(rs.stdout).toContain('1/3 kept');

        const ck = await run(alma.url, 'check', card.id, '--hypothesis', 'Cache query results', '--tag', 'perf');
        expect(ck.code).toBe(0);
        expect(ck.stdout).toContain('Attempt #1 [kept]');
        expect(alma.bodies.at(-1)).toMatchObject({ hypothesis: 'Cache query results', tag: 'perf' });

        const q = await run(alma.url, 'queue', card.id, 'Try caching');
        expect(q.code).toBe(0);
        expect(q.stdout).toContain('1 in queue');

        const l = await run(alma.url, 'land', card.id, '--strategy', 'merge', '--done');
        expect(l.code).toBe(0);
        expect(l.stdout).toContain('Landed alma/c_fa1gcb-t1 via merge');
        expect(alma.bodies.at(-1)).toMatchObject({ strategy: 'merge', markDone: true });
    });
});
