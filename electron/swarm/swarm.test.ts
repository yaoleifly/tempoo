import { execFileSync } from 'node:child_process';
import { generatedBranch } from '../gitService';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BoardHerdrHost } from '../herdr';
import { isDonePost, parseMentions, parseRefs, recipients, STALL_MAX, STALL_MS, STALL_REPEAT_MS, stallTick, validName, type SwarmState } from './core';
import { memberArgs, SwarmError, SwarmService } from './swarm';

interface Pane {
    pane_id: string;
    tab_id: string;
    workspace_id: string;
    agent: string | null;
    agent_status: string;
    cwd: string;
}

class FakeHerdr {
    panes: Pane[] = [];
    starts: { text: string; cwd?: string; pane?: string; workspace?: string; agent?: string; title?: string; args?: string[] }[] = [];
    calls: { method: string; params: unknown }[] = [];
    private next = 2;
    fail: string | null = null;

    host(): BoardHerdrHost {
        return {
            online: () => true,
            ensureOnline: async () => true,
            snapshot: () => ({ panes: this.panes }),
            join: () => () => {},
            start: async body => {
                this.starts.push(body);
                if (this.fail) throw new Error(this.fail);
                if (body.pane) {
                    const p = this.panes.find(x => x.pane_id === body.pane)!;
                    p.agent_status = 'working';
                    return {
                        pane_id: p.pane_id,
                        tab_id: p.tab_id,
                        workspace_id: p.workspace_id,
                        workspace: 'proj',
                        agent: p.agent ?? 'claude',
                        reused: true,
                        cwd: p.cwd,
                    };
                }
                const id = `w1:p${this.next++}`;
                this.panes.push({
                    pane_id: id,
                    tab_id: `w1:t${this.next}`,
                    workspace_id: 'w1',
                    agent: body.agent ?? 'claude',
                    agent_status: 'working',
                    cwd: '/repo',
                });
                return { pane_id: id, tab_id: null, workspace_id: 'w1', workspace: 'proj', agent: body.agent ?? 'claude', reused: false, cwd: '/repo' };
            },
            call: async (method, params) => {
                this.calls.push({ method, params });
                if (method === 'pane.close') this.panes = this.panes.filter(p => p.pane_id !== (params as { pane_id: string }).pane_id);
                if (method === 'tab.close') this.panes = this.panes.filter(p => p.tab_id !== (params as { tab_id: string }).tab_id);
                return {};
            },
            lastReply: async () => null,
            mainThread: () => null,
        };
    }

    set(pane: string, status: string): void {
        this.panes.find(p => p.pane_id === pane)!.agent_status = status;
    }
}

let dir: string;
let herdr: FakeHerdr;
let now: number;
let svc: SwarmService;

const make = () => new SwarmService({ dir, herdr: () => herdr.host(), now: () => now });
/** Moves the clock past the settle time and sweeps. */
const settle = () => {
    svc.sweep();
    now += 5_000;
    svc.sweep();
};
const flush = () => new Promise(r => setTimeout(r, 0));

beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), 'swarm-'));
    herdr = new FakeHerdr();
    herdr.panes.push({ pane_id: 'w1:p1', tab_id: 'w1:t1', workspace_id: 'w1', agent: 'claude', agent_status: 'working', cwd: '/repo' });
    now = Date.parse('2026-11-25T10:00:00Z');
    svc = make();
});

afterEach(() => {
    svc.stop();
    fs.rmSync(dir, { recursive: true, force: true });
});

describe('core', () => {
    it('parses mentions, refs and done posts', () => {
        expect(parseMentions('@parser see #4, @all and @#ui; mail a@b.com')).toEqual({ names: ['parser'], channels: ['ui'], all: true });
        expect(parseRefs('check #4 and #6, not &#38;')).toEqual([4, 6]);
        expect(isDonePost('@coordinator [done] tests pass')).toBe(true);
        expect(isDonePost('@coordinator still going [done] later')).toBe(false);
        expect(validName('coordinator')).toMatch(/reserved/);
        expect(validName('parser-2')).toMatch(/numbered/);
        expect(validName('parser')).toBeNull();
    });

    it('rings groups and channels, never the writer', () => {
        const s = {
            members: {
                coordinator: { name: 'coordinator', channels: ['main'] },
                'w-1': { name: 'w-1', group: 'w', channels: ['main', 'ui'] },
                'w-2': { name: 'w-2', group: 'w', channels: ['main'] },
                gone: { name: 'gone', channels: ['main', 'ui'], killed: true },
            },
        } as unknown as SwarmState;
        expect(recipients(s, 'coordinator', parseMentions('@w go'))).toEqual(['w-1', 'w-2']);
        expect(recipients(s, 'w-2', parseMentions('@#ui and @you'))).toEqual(['you', 'w-1']);
        expect(recipients(s, 'w-1', parseMentions('@all'))).toEqual(['coordinator', 'w-2']);
    });

    it('alerts a quiet swarm at most STALL_MAX times, STALL_REPEAT_MS apart, even while its alerts wait to be delivered', () => {
        let m = { alerts: 0 } as SwarmState['monitor'];
        let t = 0;
        let alerts = 0;
        let pending = 0;
        for (let i = 0; i < 400; i++) {
            t += 30_000;
            // Each alert leaves a post for the coordinator until the next tick hands it over.
            const r = stallTick({ states: { coordinator: 'waiting', a: 'waiting' }, pending: { coordinator: pending }, now: t, monitor: m, done: false });
            m = r.monitor;
            pending = r.alert ? 1 : 0;
            if (r.alert) alerts++;
        }
        expect(alerts).toBe(STALL_MAX);
        expect(STALL_REPEAT_MS).toBeGreaterThan(STALL_MS);
        // Work starts the count again.
        m = stallTick({ states: { coordinator: 'working' }, pending: {}, now: t, monitor: m, done: false }).monitor;
        expect(m.alerts).toBe(0);
    });
});

describe('SwarmService', () => {
    it.each(['share', 'branch'])('tells the %s worker the actual branch even when its prefix starts with swarm/', async workspace => {
        const cwd = path.join(fs.realpathSync(dir), 'repo');
        execFileSync('git', ['init', '-q', '-b', 'main', cwd]);
        execFileSync('git', ['-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', 'commit', '-qm', 'first', '--allow-empty'], { cwd });
        svc = new SwarmService({ dir, herdr: () => herdr.host(), branch: (root, name) => generatedBranch(root, name, 'swarm/team/') });
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'Read the code.', cwd, workspace });
        const worker = herdr.starts[0];
        expect(worker.cwd).toBeTruthy();
        const branch = execFileSync('git', ['branch', '--show-current'], { cwd: worker.cwd, encoding: 'utf8' }).trim();
        expect(branch).toMatch(/^swarm\/team\/swarm\/parser-/);
        expect(worker.text).toContain(`(branch ${branch})`);
    });
    it('makes the first adder coordinator and posts the brief publicly', async () => {
        const r = await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'You own src/parser.rs.', title: 'Parser rewrite' });
        expect(r.added).toEqual([{ name: 'parser', pane: 'w1:p2' }]);
        expect(herdr.starts[0]).toMatchObject({ workspace: 'w1', agent: 'claude', title: 'parser' });
        expect(herdr.starts[0].text).toContain('You own src/parser.rs.');
        const snap = svc.snapshot({ pane: 'w1:p1' }) as {
            me: string;
            swarm: { title: string };
            posts: { agent: string; text: string; kind: string }[];
            members: { name: string; role: string }[];
        };
        expect(snap.me).toBe('coordinator');
        expect(snap.swarm.title).toBe('Parser rewrite');
        expect(snap.posts).toMatchObject([{ agent: 'coordinator', text: '@parser You own src/parser.rs.', kind: 'brief' }]);
        expect(snap.members.map(m => [m.name, m.role])).toEqual([
            ['coordinator', 'coordinator'],
            ['parser', 'worker'],
        ]);
        // Kept on disk, read back by a new service.
        svc.stop();
        svc = make();
        expect((svc.snapshot({ pane: 'w1:p2' }) as { me: string }).me).toBe('parser');
    });

    it('adds a CodeBuddy member; the helper it adds is one too, on its model', async () => {
        await svc.add({ pane: 'w1:p1', name: 'seed', brief: 'b' });
        const args = ['--model', 'tencent:hy-1'];
        const r = await svc.add({ pane: 'w1:p1', name: 'scout', brief: 'Look around.', agent: 'codebuddy', model: 'tencent:hy-1' });
        expect(herdr.starts.at(-1)).toMatchObject({ agent: 'codebuddy', title: 'scout', args });
        await svc.add({ pane: r.added[0].pane, name: 'helper', brief: 'Help scout.' });
        expect(herdr.starts.at(-1)).toMatchObject({ agent: 'codebuddy', title: 'helper', args });
    });

    it('wakes a waiting member with posts that name it, once', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        herdr.set('w1:p1', 'idle');
        svc.post({ pane: 'w1:p2', text: '@coordinator found the bug in #1' });
        herdr.starts.length = 0;
        settle();
        expect(herdr.starts).toHaveLength(1);
        expect(herdr.starts[0]).toMatchObject({ pane: 'w1:p1' });
        expect(herdr.starts[0].text).toContain('#2 parser → @coordinator: @coordinator found the bug in #1');
        herdr.set('w1:p1', 'idle');
        await flush();
        now += 10_000;
        settle();
        expect(herdr.starts).toHaveLength(1);
    });

    it('holds a post for a working member until its turn ends', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        svc.post({ pane: 'w1:p1', text: '@parser also the lexer' });
        herdr.starts.length = 0;
        settle();
        expect(herdr.starts).toHaveLength(0);
        herdr.set('w1:p2', 'done');
        settle();
        expect(herdr.starts.map(s => s.pane)).toEqual(['w1:p2']);
    });

    it('nudges a worker whose turn ended silent, once', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        settle(); // seen working
        herdr.set('w1:p2', 'idle');
        herdr.starts.length = 0;
        settle();
        expect(herdr.starts).toHaveLength(1);
        expect(herdr.starts[0].text).toContain('your turn ended with nothing on the board');
        await flush();
        herdr.set('w1:p2', 'idle');
        now += 10_000;
        settle();
        expect(herdr.starts).toHaveLength(1);
    });

    it('marks [done] posts and the swarm done; the monitor stays quiet after', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        svc.post({ pane: 'w1:p2', text: '@coordinator [done] fixed' });
        let snap = svc.snapshot({ pane: 'w1:p1' }) as {
            members: { name: string; done: boolean }[];
            swarm: { counts: { done: number; workers: number }; done: unknown };
        };
        expect(snap.members.find(m => m.name === 'parser')!.done).toBe(true);
        expect(snap.swarm.counts).toMatchObject({ done: 1, workers: 1 });
        svc.post({ pane: 'w1:p1', text: '[done] parser rewritten' });
        snap = svc.snapshot({ pane: 'w1:p1' }) as typeof snap;
        expect(snap.swarm.done).toMatchObject({ summary: 'parser rewritten' });
        herdr.set('w1:p1', 'idle');
        herdr.set('w1:p2', 'idle');
        for (let i = 0; i < 20; i++) {
            now += 60_000;
            svc.sweep();
        }
        expect((svc.snapshot({ pane: 'w1:p1' }) as { posts: { agent: string }[] }).posts.some(p => p.agent === 'monitor')).toBe(false);
    });

    it('tells the coordinator when the swarm stalls', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        svc.post({ pane: 'w1:p2', text: '@coordinator [done] x' });
        herdr.set('w1:p1', 'idle');
        herdr.set('w1:p2', 'idle');
        for (let i = 0; i < 10; i++) {
            now += 30_000;
            svc.sweep();
            await flush();
            herdr.set('w1:p1', 'idle');
        }
        const posts = (svc.snapshot({ pane: 'w1:p1' }) as { posts: { agent: string; text: string; kind?: string }[] }).posts;
        const stalls = posts.filter(p => p.agent === 'monitor');
        expect(stalls).toHaveLength(1);
        expect(stalls[0]).toMatchObject({ kind: 'stall' });
        expect(stalls[0].text).toMatch(/^@coordinator \[stall\]/);
    });

    it('makes numbered groups and addresses them by the group name', async () => {
        const r = await svc.add({ pane: 'w1:p1', name: 'shard', brief: 'do your slice', tasks: ['a-m', 'n-z'] });
        expect(r.added.map(a => a.name)).toEqual(['shard-1', 'shard-2']);
        expect(herdr.starts[1].text).toContain('Your own part (you are shard-2 of 2): n-z');
        const { post } = svc.post({ pane: 'w1:p1', text: '@shard stop' });
        expect(post.to).toEqual(['shard-1', 'shard-2']);
        await expect(svc.add({ pane: 'w1:p1', name: 'shard', brief: 'again' })).rejects.toThrow(SwarmError);
        const k = await svc.kill({ pane: 'w1:p1', name: 'shard' });
        expect(k.killed).toEqual(['shard-1', 'shard-2']);
        // Each worker is alone in its tab: the tab goes (Herdr.app has no pane.close).
        expect(herdr.calls.filter(c => c.method === 'tab.close')).toHaveLength(2);
        expect(herdr.calls.filter(c => c.method === 'pane.close')).toHaveLength(0);
        expect(herdr.panes.map(p => p.pane_id)).toEqual(['w1:p1']);
    });

    it('closes only the pane of a member that shares its tab', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        herdr.panes.find(p => p.pane_id === 'w1:p2')!.tab_id = 'w1:t1';
        await svc.kill({ pane: 'w1:p1', name: 'parser' });
        expect(herdr.calls.map(c => c.method)).toEqual(['pane.close']);
        expect(herdr.panes.map(p => p.pane_id)).toEqual(['w1:p1']);
    });

    it('drops an archived channel from the members who were in it', async () => {
        await svc.add({ pane: 'w1:p1', name: 'seed', brief: 'b' });
        svc.channel({ pane: 'w1:p1', op: 'create', name: 'ui' });
        await svc.add({ pane: 'w1:p1', name: 'ui', brief: 'own the UI', channels: ['ui'] });
        expect(svc.status({ pane: 'w1:p1' }).text).toContain('in #ui');
        svc.channel({ pane: 'w1:p1', op: 'archive', name: 'ui' });
        const st = svc.status({ pane: 'w1:p1' }).text;
        expect(st).not.toContain('#ui');
        const snap = svc.snapshot({ pane: 'w1:p1' }) as { members: { name: string; channels: string[] }[] };
        expect(snap.members.find(m => m.name === 'ui')!.channels).toEqual(['main']);
        expect(svc.channel({ pane: 'w1:p1', op: 'list' }).yours).toEqual(['main']);
    });

    it('starts a Codex member with --no-daemon only when its codex has the flag', () => {
        expect(memberArgs('codex', undefined, true)).toEqual(['--no-daemon']);
        expect(memberArgs('codex', 'gpt-5.5', true)).toEqual(['--no-daemon', '--model', 'gpt-5.5']);
        expect(memberArgs('codex', undefined, false)).toBeUndefined();
        expect(memberArgs('claude', 'opus', true)).toEqual(['--model', 'opus']);
    });

    it('lets workers add helpers and manage only their own', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        await svc.add({ pane: 'w1:p1', name: 'docs', brief: 'b' });
        await svc.add({ pane: 'w1:p2', name: 'helper', brief: 'help parser' });
        const snap = svc.snapshot({ pane: 'w1:p1' }) as { members: { name: string; parent: string | null }[] };
        expect(snap.members.find(m => m.name === 'helper')!.parent).toBe('parser');
        await expect(svc.kill({ pane: 'w1:p3', name: 'helper' })).rejects.toThrow(/not your helper/);
        expect(() => svc.title({ pane: 'w1:p2', title: 'mine' })).toThrow(/coordinator/);
        expect((await svc.kill({ pane: 'w1:p2', name: 'helper' })).killed).toEqual(['helper']);
    });

    it('keeps area talk in its channel', async () => {
        await svc.add({ pane: 'w1:p1', name: 'seed', brief: 'b' });
        svc.channel({ pane: 'w1:p1', op: 'create', name: 'ui' });
        await svc.add({ pane: 'w1:p1', name: 'ui', brief: 'own the UI', channels: ['ui'] });
        const uiPane = (svc.snapshot({ pane: 'w1:p1' }) as { members: { name: string; pane: string }[] }).members.find(m => m.name === 'ui')!.pane;
        svc.post({ pane: 'w1:p1', channel: 'ui', text: 'ui-only note' });
        svc.post({ pane: 'w1:p1', text: 'for everyone' });
        const seedRead = svc.read({ pane: 'w1:p2', since: 0 }).text;
        expect(seedRead).not.toContain('ui-only note');
        expect(seedRead).toContain('for everyone');
        expect(svc.read({ pane: uiPane, since: 0 }).text).toContain('ui-only note');
        // The coordinator made #ui, so it is in it too.
        expect(svc.post({ pane: 'w1:p2', text: '@#ui ping' }).post.to).toEqual(['coordinator', 'ui']);
    });

    it('lets the person post and end from the panel', async () => {
        const r = await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        const { post } = svc.post({ as: 'you', id: r.swarm, text: '@parser use the new API' });
        expect(post).toMatchObject({ agent: 'you', to: ['parser'] });
        svc.post({ pane: 'w1:p2', text: '@you which API?' });
        svc.end({ as: 'you', id: r.swarm });
        expect((svc.snapshot({ id: r.swarm }) as { swarm: { done: unknown } }).swarm.done).toBeTruthy();
        expect(svc.list().swarms[0]).toMatchObject({ id: r.swarm, done: true, coordinatorPane: 'w1:p1' });
    });

    it('answers unchanged for the same etag', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        const a = svc.snapshot({ pane: 'w1:p1' }) as { etag: string };
        expect(svc.snapshot({ pane: 'w1:p1', etag: a.etag })).toEqual({ unchanged: true, etag: a.etag });
        svc.post({ pane: 'w1:p1', text: 'hi' });
        expect((svc.snapshot({ pane: 'w1:p1', etag: a.etag }) as { unchanged?: boolean }).unchanged).toBeUndefined();
    });

    it('wait returns at the next post naming the caller', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'b' });
        const w = svc.wait({ pane: 'w1:p1', timeout: 30 });
        svc.post({ pane: 'w1:p1', text: 'note to self' });
        svc.post({ pane: 'w1:p2', text: '@coordinator ready' });
        const r = await w;
        expect(r.timedOut).toBe(false);
        expect(r.text).toContain('@coordinator ready');
    });

    it('opens a new chat for a stopped worker that is named', async () => {
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'own parser' });
        herdr.panes = herdr.panes.filter(p => p.pane_id !== 'w1:p2');
        now += 120_000;
        svc.post({ pane: 'w1:p1', text: '@parser one more case' });
        herdr.starts.length = 0;
        svc.sweep();
        await flush();
        expect(herdr.starts).toHaveLength(1);
        expect(herdr.starts[0].pane).toBeUndefined();
        expect(herdr.starts[0].text).toContain('one more case');
        expect((svc.snapshot({ pane: 'w1:p1' }) as { members: { name: string; pane: string }[] }).members.find(m => m.name === 'parser')!.pane).toBe('w1:p3');
    });

    it('refuses calls from a chat in no swarm, and adds without a brief', async () => {
        expect(() => svc.post({ pane: 'w1:p9', text: 'hi' })).toThrow(/no swarm/);
        await expect(svc.add({ pane: 'w1:p1', name: 'x' })).rejects.toThrow(/brief/);
        await expect(svc.add({ name: 'x', brief: 'b' })).rejects.toThrow(/HERDR_PANE_ID/);
    });

    it.each([
        ['bad_agent', { agent: 'nobody' }],
        ['bad_workspace', { workspace: 'elsewhere' }],
        ['no_channel', { channels: ['ui'] }],
    ])('leaves no board behind when the first add is refused with %s', async (code, extra) => {
        const body = { pane: 'w1:p1', name: 'parser', brief: 'Read the code.' };
        await expect(svc.add({ ...body, ...extra })).rejects.toMatchObject({ code });
        expect(svc.snapshot({ pane: 'w1:p1' })).toEqual({ swarm: null });
        expect(fs.readdirSync(dir)).toEqual([]);
        await svc.add(body);
        expect(herdr.starts).toHaveLength(1);
    });

    it('reads the pane of a member at its trust screen without the closing backtick', async () => {
        herdr.fail = 'not_started: the agent did not take the message. Look at that chat (`alma herdr read --pane hc:t42`): it may wait at a question.';
        await svc.add({ pane: 'w1:p1', name: 'parser', brief: 'Read the code.' });
        const snap = svc.snapshot({ pane: 'w1:p1' }) as { members: { name: string; pane?: string }[] };
        expect(snap.members.find(m => m.name === 'parser')?.pane).toBe('hc:t42');
    });
});
