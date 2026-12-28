import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BoardHerdrHost } from '../herdr';
import { BoardService } from './board';
import { placeOf } from './place';

/** server-go/internal/board/place_test.go has the same cases. */
interface Space {
    workspace_id: string;
    label: string;
    folder?: string;
    worktree?: { repo_root: string };
}

describe('where a board’s chats run', () => {
    let root: string;
    let spaces: Space[];
    let panes: { pane_id: string; workspace_id: string; agent: string; agent_status: string; turn_title: string }[];
    let started: Record<string, any>[];
    let svc: BoardService;
    const dir = (name: string) => {
        const d = path.join(root, name);
        fs.mkdirSync(d, { recursive: true });
        return d;
    };
    const ws = (workspace_id: string, label: string, folder?: string, repo?: string): Space => ({ workspace_id, label, folder, ...(repo ? { worktree: { repo_root: repo } } : {}) });
    const board = (extra: Record<string, unknown> = {}) => svc.createBoard({ name: 'Alma', workspace: 'app', parallel: 0, ...extra });
    const run = (id: string, extra: Record<string, unknown> = {}) => svc.addCard(id, { title: 'a', column: 'doing', ...extra });
    const space = (id: string) => ({ pane_id: `${id}:p9`, workspace_id: id, agent: 'claude', agent_status: 'working', turn_title: `in ${id}` });
    /** Where herdr opens the last chat, by its own rule: an id, a name, the only name with it in, then the folder. */
    const lands = () => {
        const { workspace, cwd, new_workspace } = started.at(-1)!;
        const q = (workspace as string | undefined)?.toLowerCase();
        const part = q ? spaces.filter(w => w.label.toLowerCase().includes(q)) : [];
        const at =
            q !== undefined
                ? (spaces.find(w => w.workspace_id === workspace) ?? spaces.find(w => w.label.toLowerCase() === q) ?? (part.length === 1 ? part[0] : undefined))
                : spaces.find(w => w.folder && (cwd === w.folder || cwd?.startsWith(w.folder + path.sep)));
        if (at) return `${at.workspace_id} ${path.basename(cwd ?? at.folder ?? '')}`;
        return new_workspace && cwd ? `new ${path.basename(cwd)}` : 'nowhere';
    };

    beforeEach(() => {
        root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'alma-place-')));
        spaces = [];
        panes = [];
        started = [];
        const host = {
            online: () => true,
            ensureOnline: async () => true,
            snapshot: () => ({ panes, workspaces: spaces }),
            join: () => () => {},
            start: async (body: Record<string, unknown>) => {
                started.push(body);
                return { pane_id: `w1:p${started.length}`, tab_id: 't', workspace_id: 'w1', workspace: 'app', agent: 'claude', reused: false, cwd: null };
            },
            lastReply: async () => null,
            mainThread: () => 'main-thread',
            archive: async () => {},
        } as unknown as BoardHerdrHost;
        svc = new BoardService({ file: null, herdr: () => host, changed: () => {} });
    });
    afterEach(() => {
        svc.stop();
        fs.rmSync(root, { recursive: true, force: true });
    });

    it.each<[string, (app: string, site: string) => Space[], string]>([
        ['still open', (app, site) => [ws('w2', 'site', site), ws('w1', 'app', app)], 'w1 app'],
        ['closed, a longer name open', (_, site) => [ws('w2', 'app-site', site)], 'new app'],
        ['closed, its id given to another', (_, site) => [ws('w1', 'site', site)], 'new app'],
        ['closed, another of its name open', (_, site) => [ws('w2', 'app', site)], 'new app'],
        ['another of its name before it', (app, site) => [ws('w2', 'App', site), ws('w1', 'app', app)], 'w1 app'],
        ['renamed', (app, site) => [ws('w2', 'app-site', site), ws('w1', 'core', app)], 'w1 app'],
        ['a terminal of it went into a folder of the project', (app, site) => [ws('w2', 'site', site), ws('w1', 'app', path.join(app, 'src'))], 'w1 src'],
    ])('keeps its project: %s', async (_name, after, want) => {
        const [app, site] = [dir('app'), dir('site')];
        dir('app/src');
        spaces = [ws('w1', 'app', app)];
        const b = board();
        spaces = after(app, site);
        expect((await run(b.id)).error).toBeUndefined();
        expect(lands()).toBe(want);
    });

    it.each<[string, string[], string[], string]>([
        ['a card’s workspace, a board’s folder', ['', 'app'], ['site', ''], 'w2 site'],
        ['a card’s folder, a board’s workspace', ['app', ''], ['', 'site'], 'w2 site'],
        ['a card’s folder no workspace has', ['app', ''], ['', 'lab'], 'new lab'],
        ['a card’s folder in the board’s workspace', ['app', ''], ['', 'app/web'], 'w1 web'],
        ['nothing of the card’s own', ['app', ''], ['', ''], 'w1 app'],
    ])('is not half the board’s: %s', async (_name, [bw, bc], [cw, cc], want) => {
        spaces = [ws('w1', 'app', dir('app')), ws('w2', 'site', dir('site'))];
        const b = board({ workspace: bw, cwd: bc && dir(bc) });
        expect((await run(b.id, { workspace: cw, cwd: cc && dir(cc) })).error).toBeUndefined();
        expect(lands()).toBe(want);
    });

    it('asks which of two workspaces of one name, and keeps the one picked', async () => {
        const [a, b2] = [dir('a/app'), dir('b/app')];
        spaces = [ws('w1', 'app', a), ws('w2', 'app', b2)];
        const b = board();
        const { card, error } = await run(b.id);
        expect(error).toContain('There are 2 open workspaces called "app"');
        expect(started).toHaveLength(0);
        expect(svc.updateBoard(b.id, { workspace: 'app', workspaceFolder: b2 }).workspaceFolder).toBe(b2);
        expect((await svc.updateCard(card.id, { column: 'doing' })).error).toBeUndefined();
        expect(started.at(-1)!.workspace).toBe('w2');
        // Saved again by a client that knows only names: still the same one.
        expect(svc.updateBoard(b.id, { workspace: 'app' }).workspaceFolder).toBe(b2);
    });

    it('learns the folder when the workspace is set, or when an old board first runs', async () => {
        const [app, site] = [dir('app'), dir('site')];
        const b = board();
        await run(b.id);
        expect(started.at(-1)!.workspace).toBe('app'); // herdr's workspaces unknown: its name, as before
        spaces = [ws('w1', 'app', app), ws('w2', 'my-site', site)];
        await run(b.id);
        expect(svc.get(b.id).board).toMatchObject({ workspace: 'app', workspaceFolder: app });
        expect(started.at(-1)!.text).toContain('It runs in: workspace app');
        expect(svc.updateBoard(b.id, { workspace: 'site' }).workspaceFolder).toBe(site);
        expect(svc.updateBoard(b.id, { workspace: null, cwd: app })).not.toHaveProperty('workspaceFolder');
    });

    it('says what is missing instead of going elsewhere', async () => {
        const [site, gone] = [dir('site'), dir('gone')];
        const b = board();
        spaces = [ws('w2', 'app-site', site)];
        expect((await run(b.id)).error).toContain('The workspace "app" is not open any more');
        svc.updateBoard(b.id, { workspace: 'old', workspaceFolder: gone });
        fs.rmSync(gone, { recursive: true });
        expect((await run(b.id)).error).toContain('is not there');
        expect(started).toHaveLength(0);
    });

    it('gathers the chats of its own project', async () => {
        const [app, site, wt] = [dir('app'), dir('site'), dir('app-wt')];
        const open = [ws('w1', 'app', app, app), ws('w2', 'site', site, site), ws('w3', 'fix', wt, app), ws('w4', 'empty')];
        const gathered = async (place: Record<string, unknown>) => {
            for (const b of svc.list()) svc.deleteBoard(b.id);
            spaces = open;
            panes = open.map(w => space(w.workspace_id));
            const b = board(place);
            await svc.gather(b.id);
            return svc
                .get(b.id)
                .cards.map(c => c.title)
                .sort();
        };
        expect(await gathered({ workspace: 'app' })).toEqual(['in w1', 'in w3']);
        expect(await gathered({ workspace: 'fix' })).toEqual(['in w1', 'in w3']);
        expect(await gathered({ workspace: '', cwd: site })).toEqual(['in w2']);
        expect(await gathered({ workspace: '' })).toEqual(['in w1', 'in w2', 'in w3', 'in w4']);
        spaces = [];
        const b = board({ name: 'Old', workspace: 'gone' });
        spaces = open;
        panes = [{ ...space('w1'), pane_id: 'w1:p77' }];
        expect(await svc.gather(b.id)).toMatchObject({ added: 0, cards: [], error: expect.stringContaining('The workspace "gone" is not open any more') });
    });

    it('sends the gathering chat to its own project too', async () => {
        const [app, site] = [dir('app'), dir('site')];
        spaces = [ws('w1', 'app', app)];
        const b = board();
        panes = [space('w1')];
        await svc.gather(b.id);
        expect(lands()).toBe('w1 app');
        spaces = [ws('w2', 'app-site', site)];
        await svc.gather(b.id);
        expect(lands()).toBe('new app');
    });

    it('takes a card’s place whole, else its board’s', () => {
        expect(placeOf({ workspace: 'x' }, { cwd: '/a' })).toMatchObject({ workspace: 'x', cwd: undefined });
        expect(placeOf({}, { workspace: 'app', projectDir: '/a' })).toMatchObject({ workspace: 'app', folder: '/a' });
        expect(placeOf({}, undefined)).toEqual({});
    });
});
