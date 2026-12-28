/**
 * Sync from agents, end to end (X: @Orz_C): `alma board gather` → the REST
 * route → BoardService → herdr (faked), then the sent chat's own
 * `alma board edit`, then the same sync again: every agent chat is one card,
 * in the column of its state, and stays one card.
 */
import { execFile } from 'node:child_process';
import fs from 'node:fs';
import type { Server } from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import express from 'express';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BoardHerdrHost } from '../herdr';
import { BoardService } from './board';
import { registerBoardRoutes } from './routes';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

type Pane = { pane_id: string; workspace_id: string; agent: string | null; agent_status: string; turn_title?: string };

describe('alma board gather', () => {
    let dir: string;
    let server: Server;
    let url: string;
    let panes: Pane[];
    let started: Record<string, unknown>[];
    let svc: BoardService;

    beforeEach(async () => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-gather-'));
        panes = [
            { pane_id: 'w1:p1', workspace_id: 'w1', agent: 'claude', agent_status: 'working', turn_title: 'Port the server to Go' },
            { pane_id: 'w1:p2', workspace_id: 'w1', agent: 'codex', agent_status: 'idle', turn_title: 'Fix the login timeout' },
            { pane_id: 'w1:p3', workspace_id: 'w1', agent: 'claude', agent_status: 'blocked' },
            { pane_id: 'w1:p4', workspace_id: 'w1', agent: null, agent_status: 'unknown' }, // a shell
            { pane_id: 'w2:p1', workspace_id: 'w2', agent: 'claude', agent_status: 'working', turn_title: 'Redraw the logo' }, // another project's
        ];
        started = [];
        let n = 0;
        const host: BoardHerdrHost = {
            online: () => true,
            ensureOnline: async () => true,
            snapshot: () => ({ panes, workspaces: [{ workspace_id: 'w1', label: 'alma' }, { workspace_id: 'w2', label: 'site' }] }),
            join: () => () => {},
            start: async body => {
                started.push(body);
                if (body.pane) {
                    panes.find(p => p.pane_id === body.pane)!.agent_status = 'working';
                    return { pane_id: body.pane as string, tab_id: 't', workspace_id: 'w1', workspace: 'alma', agent: 'claude', reused: true, cwd: null };
                }
                const id = `w1:p${90 + ++n}`;
                panes.push({ pane_id: id, workspace_id: 'w1', agent: 'claude', agent_status: 'working' });
                return { pane_id: id, tab_id: `t${n}`, workspace_id: 'w1', workspace: 'alma', agent: 'claude', reused: false, cwd: null };
            },
            lastReply: async () => null,
            mainThread: () => 'main-thread',
        };
        svc = new BoardService({ file: path.join(dir, 'boards.json'), herdr: () => host, changed: () => {} });
        const app = express();
        app.use(express.json());
        registerBoardRoutes(app, svc);
        server = await new Promise<Server>(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        const a = server.address();
        if (!a || typeof a === 'string') throw new Error('no port');
        url = `http://127.0.0.1:${a.port}`;
    });
    afterEach(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
        fs.rmSync(dir, { recursive: true, force: true });
    });

    async function alma(...args: string[]) {
        const env: Record<string, string | undefined> = { ...process.env, ALMA_API_URL: url, HOME: dir };
        delete env.HERDR_PANE_ID;
        delete env.HC_TERMINAL_ID;
        try {
            const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, ...args], { env });
            return { code: 0, stdout, stderr };
        } catch (err) {
            const x = err as { code?: number; stderr?: string; stdout?: string };
            return { code: x.code ?? 1, stdout: x.stdout ?? '', stderr: x.stderr ?? '' };
        }
    }
    const cards = async () => (await (await fetch(`${url}/api/boards/Agents`)).json()).cards as any[];

    it('puts each agent chat on the board once, in the column of its state', async () => {
        svc.createBoard({ name: 'Agents', workspace: 'alma' });
        const first = await alma('board', 'gather', 'Agents');
        expect(first.code, first.stderr).toBe(0);
        expect(first.stdout).toContain('3 new cards from agent chats; 3 to fill in, by chat w1:p91');
        const got = (await cards()).map(c => `${c.chat.paneId} ${c.column} ${c.title}`).sort();
        expect(got).toEqual(['w1:p1 doing Port the server to Go', 'w1:p2 review Fix the login timeout', 'w1:p3 doing claude in alma']);
        // The chat sent to fill them in: a new one in the board's workspace, told every card and how.
        expect(started).toHaveLength(1);
        expect(started[0]).toMatchObject({ workspace: 'w1', title: 'Sync “Agents” from agents' });
        const text = started[0].text as string;
        for (const c of await cards()) expect(text).toContain(`${c.id}  chat ${c.chat.paneId}`);

        // What that chat then runs, for one card.
        const blocked = (await cards()).find(c => c.chat.paneId === 'w1:p3');
        const edit = await alma('board', 'edit', blocked.id, '--title', 'Redesign the pricing page', '--body', 'Waiting on you: which plan goes first.');
        expect(edit.code, edit.stderr).toBe(0);

        // Again while the chat still works: nothing doubled, nothing sent.
        const again = await alma('board', 'gather', 'Agents');
        expect(again.stdout).toContain('0 new cards from agent chats; 3 to fill in, by chat w1:p91');
        expect(started).toHaveLength(1);

        // Once it is done, a new agent chat comes in and the same chat is sent the board again.
        panes.find(p => p.pane_id === 'w1:p91')!.agent_status = 'idle';
        panes.push({ pane_id: 'w1:p5', workspace_id: 'w1', agent: 'gemini', agent_status: 'working', turn_title: 'Write the 0.5 notes' });
        const third = await alma('board', 'gather', 'Agents');
        expect(third.stdout).toContain('1 new card from agent chats; 4 to fill in, by chat w1:p91');
        expect(started).toHaveLength(2);
        expect(started[1].pane).toBe('w1:p91');
        const all = await cards();
        expect(all).toHaveLength(4);
        expect(new Set(all.map(c => c.chat.paneId)).size).toBe(4);
        expect(all.find(c => c.id === blocked.id)).toMatchObject({ title: 'Redesign the pricing page', column: 'doing' });

        // Kept on disk: a server started again knows the cards and its chat.
        const disk = JSON.parse(fs.readFileSync(path.join(dir, 'boards.json'), 'utf8'));
        expect(disk.boards[0].gather.paneId).toBe('w1:p91');
        expect(disk.cards.filter((c: any) => c.tracked)).toHaveLength(4);
    });

    it('says where it would run when the board has no place', async () => {
        svc.createBoard({ name: 'Agents' });
        const r = await alma('board', 'gather', 'Agents');
        expect(r.code, JSON.stringify(r)).toBe(1);
        expect(r.stdout, JSON.stringify(r)).toContain('4 new cards from agent chats'); // every project's
        expect(r.stderr).toContain('set the board’s workspace or folder');
        expect(started).toHaveLength(0);
    });
});
