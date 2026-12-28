import fs from 'fs';
import net from 'net';
import os from 'os';
import path from 'path';
import { pathToFileURL } from 'url';
import { afterEach, describe, expect, it } from 'vitest';
import {
    PI_LIVE_EXTENSION,
    PI_LIVE_EXTENSION_NAME,
    PiLiveFollow,
    piExtLabel,
    piExtPidOf,
    piLiveDir,
    piSessionIdOf,
    piSessionsDir,
    pruneDeadPiSessions,
    readPiPidSession,
    syncPiLiveExtension,
    syncPiLiveExtensions,
} from './pi-live';

const dirs: string[] = [];
function home(): string {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'pi-live-'));
    dirs.push(dir);
    return dir;
}
afterEach(() => {
    for (const dir of dirs.splice(0)) fs.rmSync(dir, { recursive: true, force: true });
});

function writeLive(h: string, id: string, message: Record<string, unknown>, mtime: number): void {
    const dir = piLiveDir(h);
    fs.mkdirSync(dir, { recursive: true });
    const file = path.join(dir, `${id}.json`);
    fs.writeFileSync(file, JSON.stringify({ v: 1, at: mtime, message }));
    fs.utimesSync(file, mtime / 1000, mtime / 1000);
}

describe('pi live extension', () => {
    it('is installed only where pi is, kept current, and removed with the setting', () => {
        const h = home();
        expect(syncPiLiveExtension(true, h)).toBeNull();
        fs.mkdirSync(path.join(h, '.pi', 'agent'), { recursive: true });
        const file = path.join(h, '.pi', 'agent', 'extensions', PI_LIVE_EXTENSION_NAME);
        expect(syncPiLiveExtension(true, h)).toBe(file);
        expect(fs.readFileSync(file, 'utf8')).toBe(PI_LIVE_EXTENSION);
        expect(syncPiLiveExtension(true, h)).toBeNull();
        fs.writeFileSync(file, PI_LIVE_EXTENSION.replace('EVERY_MS = 120', 'EVERY_MS = 50'));
        expect(syncPiLiveExtension(true, h)).toBe(file);
        expect(fs.readFileSync(file, 'utf8')).toBe(PI_LIVE_EXTENSION);
        expect(syncPiLiveExtension(false, h)).toBe(file);
        expect(fs.existsSync(file)).toBe(false);
    });

    it('syncPiLiveExtensions installs and removes in both ~/.pi and ~/.omp', () => {
        const h = home();
        expect(syncPiLiveExtensions(true, h)).toEqual([]);
        fs.mkdirSync(path.join(h, '.pi', 'agent'), { recursive: true });
        fs.mkdirSync(path.join(h, '.omp', 'agent'), { recursive: true });
        const piFile = path.join(h, '.pi', 'agent', 'extensions', PI_LIVE_EXTENSION_NAME);
        const ompFile = path.join(h, '.omp', 'agent', 'extensions', PI_LIVE_EXTENSION_NAME);
        expect(syncPiLiveExtensions(true, h)).toEqual([piFile, ompFile]);
        expect(fs.readFileSync(ompFile, 'utf8')).toBe(PI_LIVE_EXTENSION);
        expect(syncPiLiveExtensions(true, h)).toEqual([]);
        expect(syncPiLiveExtensions(false, h)).toEqual([piFile, ompFile]);
        expect(fs.existsSync(piFile)).toBe(false);
        expect(fs.existsSync(ompFile)).toBe(false);
    });

    it('labels omp terminals as omp:id:<id>, calls ensureOnDisk on turn start, handles session_switch, and leaves omp tool approvals alone', async () => {
        const h = home();
        const sockPath = path.join(h, 'hc-omp.sock');
        const rpcCalls: { method?: string; params?: Record<string, unknown> }[] = [];
        const srv = net.createServer(conn => {
            let buf = '';
            conn.on('data', chunk => {
                buf += chunk.toString('utf8');
                const nl = buf.indexOf('\n');
                if (nl >= 0) {
                    const req = JSON.parse(buf.slice(0, nl)) as { id: string; method?: string; params?: Record<string, unknown> };
                    rpcCalls.push(req);
                    conn.end(JSON.stringify({ jsonrpc: '2.0', id: req.id, result: { ok: true } }) + '\n');
                }
            });
        });
        await new Promise<void>(resolve => srv.listen(sockPath, resolve));
        const saved = {
            HOME: process.env.HOME,
            HERDR_ENV: process.env.HERDR_ENV,
            HC_TERMINAL_ID: process.env.HC_TERMINAL_ID,
            HC_TERMINAL_SOCKET: process.env.HC_TERMINAL_SOCKET,
        };
        process.env.HOME = h;
        delete process.env.HERDR_ENV;
        process.env.HC_TERMINAL_ID = 't19c';
        process.env.HC_TERMINAL_SOCKET = sockPath;
        try {
            const file = path.join(h, 'alma-live-omp.mjs');
            fs.writeFileSync(file, PI_LIVE_EXTENSION);
            const mod = await import(/* @vite-ignore */ `${pathToFileURL(file).href}?t=${Date.now()}`);
            const on = new Map<string, (event: unknown, ctx: unknown) => unknown>();
            mod.default({ on: (name: string, fn: (event: unknown, ctx: unknown) => unknown) => on.set(name, fn) });

            let sid = '01a27e98-c193-7620-8fc2-98d93b970aea';
            let ensured = 0;
            let selectCalled = 0;
            const ctx = {
                mode: 'tui',
                hasUI: true,
                isIdle: () => true,
                ui: {
                    select: async () => {
                        selectCalled += 1;
                        return 'Deny';
                    },
                },
                sessionManager: {
                    getSessionId: () => sid,
                    getSessionFile: () => `/u/.omp/agent/sessions/-work-magpie/2026_${sid}.jsonl`,
                    getCwd: () => '/u/work/magpie',
                    ensureOnDisk: () => {
                        ensured += 1;
                        return Promise.resolve();
                    },
                },
            };
            // Idle session_start binds session and labels omp:id:<id> without creating an empty jsonl.
            on.get('session_start')?.({}, ctx);
            expect(ensured).toBe(0);
            expect(readPiPidSession(process.pid, { home: h, terminalId: 't19c' })?.sessionId).toBe(sid);
            await new Promise(r => setTimeout(r, 80));
            expect(rpcCalls[0]).toMatchObject({
                method: 'terminal.label',
                params: {
                    terminal: 't19c',
                    labels: {
                        'alma.session': `omp:id:${sid}`,
                        'alma.session.by': piExtLabel(process.pid),
                    },
                },
            });

            // Turn start persists session immediately so Alma sees user message & live stream during long thinking.
            on.get('agent_start')?.({}, ctx);
            expect(ensured).toBe(1);
            on.get('message_start')?.({ message: { role: 'user', timestamp: 100, content: 'hello' } }, ctx);
            expect(ensured).toBe(2);

            // omp tool_call bypasses pi's custom approval prompt.
            expect(await on.get('tool_call')?.({ toolName: 'bash', input: { command: 'ls' } }, ctx)).toBeUndefined();
            expect(selectCalled).toBe(0);

            // session_switch updates binding and terminal label without eagerly writing an empty jsonl.
            sid = '01a27e99-0000-7000-8000-000000000001';
            on.get('session_switch')?.({ reason: 'new' }, ctx);
            expect(ensured).toBe(2);
            expect(readPiPidSession(process.pid, { home: h, terminalId: 't19c' })?.sessionId).toBe(sid);
            await new Promise(r => setTimeout(r, 80));
            expect(rpcCalls[rpcCalls.length - 1]).toMatchObject({
                method: 'terminal.label',
                params: {
                    terminal: 't19c',
                    labels: {
                        'alma.session': `omp:id:${sid}`,
                        'alma.session.by': piExtLabel(process.pid),
                    },
                },
            });

            on.get('session_shutdown')?.({}, ctx);
            expect(readPiPidSession(process.pid, { home: h })).toBeNull();
        } finally {
            await new Promise<void>(resolve => srv.close(() => resolve()));
            for (const [k, v] of Object.entries(saved)) {
                if (v === undefined) delete process.env[k];
                else process.env[k] = v;
            }
        }
    });

    it("leaves a copy that is the user's own", () => {
        const h = home();
        const file = path.join(h, '.pi', 'agent', 'extensions', PI_LIVE_EXTENSION_NAME);
        fs.mkdirSync(path.dirname(file), { recursive: true });
        fs.writeFileSync(file, 'export default function () {}\n');
        expect(syncPiLiveExtension(true, h)).toBeNull();
        expect(syncPiLiveExtension(false, h)).toBeNull();
        expect(fs.readFileSync(file, 'utf8')).toBe('export default function () {}\n');
    });

    // herdr's command line sets HERDR_ENV=1 in its panes; herdr-core
    // (Herdr.app) sets only HC_TERMINAL_ID, and its pi replies never streamed.
    it.each([
        ['herdr', { HERDR_ENV: '1' }, true],
        ['herdr-core', { HC_TERMINAL_ID: 't7' }, true],
        ['no herdr', {}, false],
    ] as const)('runs in a %s pane', async (_name, env, writes) => {
        const h = home();
        const saved = { HOME: process.env.HOME, HERDR_ENV: process.env.HERDR_ENV, HC_TERMINAL_ID: process.env.HC_TERMINAL_ID };
        process.env.HOME = h;
        delete process.env.HERDR_ENV;
        delete process.env.HC_TERMINAL_ID;
        Object.assign(process.env, env);
        try {
            const file = path.join(h, 'alma-live.mjs');
            fs.writeFileSync(file, PI_LIVE_EXTENSION);
            const mod = await import(/* @vite-ignore */ `${pathToFileURL(file).href}?t=${Date.now()}`);
            const on = new Map<string, (event: unknown, ctx: unknown) => void>();
            mod.default({ on: (name: string, fn: (event: unknown, ctx: unknown) => void) => on.set(name, fn) });
            const ctx = { mode: 'tui', sessionManager: { getSessionId: () => 'sess-1' } };
            on.get('session_start')?.({}, ctx);
            on.get('message_update')?.({ message: { role: 'assistant', timestamp: 1, content: [{ type: 'thinking', thinking: 'hm' }] } }, ctx);
            await new Promise(r => setTimeout(r, 200));
            const live = path.join(piLiveDir(h), 'sess-1.json');
            expect(fs.existsSync(live)).toBe(writes);
            if (writes) expect(JSON.parse(fs.readFileSync(live, 'utf8')).message.content[0].thinking).toBe('hm');
        } finally {
            for (const [k, v] of Object.entries(saved)) {
                if (v === undefined) delete process.env[k];
                else process.env[k] = v;
            }
        }
    });

    it("reads the session id from pi's file name", () => {
        expect(piSessionIdOf('/h/.pi/agent/sessions/--x--/2026-11-29T19-07-44-338Z_019acb4d-1c2e-7000-8000-0123456789ab.jsonl')).toBe(
            '019acb4d-1c2e-7000-8000-0123456789ab'
        );
        expect(piSessionIdOf('/h/s.jsonl')).toBeNull();
    });

    it('writes pi-sessions/<pid>.json, labels herdr-core over HC_TERMINAL_SOCKET, and cleans up on shutdown', async () => {
        const h = home();
        const sockPath = path.join(h, 'hc.sock');
        const rpcCalls: unknown[] = [];
        const srv = net.createServer(conn => {
            let buf = '';
            conn.on('data', chunk => {
                buf += chunk.toString('utf8');
                const nl = buf.indexOf('\n');
                if (nl >= 0) {
                    rpcCalls.push(JSON.parse(buf.slice(0, nl)));
                    conn.end('{"jsonrpc":"2.0","id":"1","result":{"ok":true}}\n');
                }
            });
        });
        await new Promise<void>(resolve => srv.listen(sockPath, resolve));
        const saved = {
            HOME: process.env.HOME,
            HERDR_ENV: process.env.HERDR_ENV,
            HC_TERMINAL_ID: process.env.HC_TERMINAL_ID,
            HC_TERMINAL_SOCKET: process.env.HC_TERMINAL_SOCKET,
        };
        process.env.HOME = h;
        delete process.env.HERDR_ENV;
        process.env.HC_TERMINAL_ID = 't8y';
        process.env.HC_TERMINAL_SOCKET = sockPath;
        try {
            const file = path.join(h, 'alma-live-bind.mjs');
            fs.writeFileSync(file, PI_LIVE_EXTENSION);
            const mod = await import(/* @vite-ignore */ `${pathToFileURL(file).href}?t=${Date.now()}`);
            const on = new Map<string, (event: unknown, ctx: unknown) => void>();
            mod.default({ on: (name: string, fn: (event: unknown, ctx: unknown) => void) => on.set(name, fn) });
            // Non-TUI (headless/rpc) must not write a session binding or label the pane.
            on.get('session_start')?.({}, { mode: 'rpc', sessionManager: { getSessionId: () => 'headless-1' } });
            expect(readPiPidSession(process.pid, { home: h })).toBeNull();

            let sid = '01a24b25-15e8-7607-952d-7150c2dead53';
            let sessionFile: string | undefined;
            const ctx = {
                mode: 'tui',
                sessionManager: {
                    getSessionId: () => sid,
                    getSessionFile: () => sessionFile ?? `/u/.pi/agent/sessions/--a--/2026_${sid}.jsonl`,
                    getCwd: () => '/u/a',
                },
            };
            on.get('session_start')?.({}, ctx);
            const bound = readPiPidSession(process.pid, { home: h, terminalId: 't8y' });
            expect(bound).toMatchObject({ pid: process.pid, sessionId: sid, terminalId: 't8y', cwd: '/u/a' });
            expect(readPiPidSession(process.pid, { home: h, terminalId: 't99' })).toBeNull();
            expect(readPiPidSession(process.pid, { home: h, startedAt: Date.now() + 120_000 })).toBeNull();

            await new Promise(r => setTimeout(r, 80));
            expect(rpcCalls).toEqual([
                expect.objectContaining({
                    method: 'terminal.label',
                    params: {
                        terminal: 't8y',
                        labels: {
                            'alma.session': `pi:id:${sid}`,
                            'alma.session.by': piExtLabel(process.pid),
                        },
                    },
                }),
            ]);

            // Session switch noticed on agent_start updates both file and label.
            sid = '01a250c0-90e7-72c6-9bad-9a7c788c088e';
            on.get('agent_start')?.({}, ctx);
            expect(readPiPidSession(process.pid, { home: h, terminalId: 't8y' })?.sessionId).toBe(sid);

            // Non-assistant message_end must NOT clear the in-flight assistant live snapshot;
            // assistant message_end flushes the final snapshot; turn_end/tool_execution_start clears it.
            on.get('message_update')?.({ message: { role: 'assistant', timestamp: 42, content: [{ type: 'text', text: 'part' }] } }, ctx);
            await new Promise(r => setTimeout(r, 180));
            const liveFile = path.join(piLiveDir(h), `${sid}.json`);
            expect(JSON.parse(fs.readFileSync(liveFile, 'utf8')).message.content[0].text).toBe('part');
            on.get('message_end')?.({ message: { role: 'user', timestamp: 41, content: 'hi' } }, ctx);
            expect(fs.existsSync(liveFile)).toBe(true);
            on.get('message_end')?.({ message: { role: 'assistant', timestamp: 42, content: [{ type: 'text', text: 'final answer' }] } }, ctx);
            expect(JSON.parse(fs.readFileSync(liveFile, 'utf8')).message.content[0].text).toBe('final answer');
            on.get('tool_execution_start')?.({}, ctx);
            expect(fs.existsSync(liveFile)).toBe(false);

            // `--session-dir ./x` gives a relative file; "" is only for a pi that keeps none (--no-session).
            sessionFile = path.join('x', `2026_${sid}.jsonl`);
            on.get('agent_start')?.({}, ctx);
            expect(readPiPidSession(process.pid, { home: h })?.sessionFile).toBe(path.resolve(sessionFile));
            sessionFile = '';
            on.get('agent_start')?.({}, ctx);
            expect(readPiPidSession(process.pid, { home: h })?.sessionFile).toBeNull();

            on.get('session_shutdown')?.({}, ctx);
            expect(readPiPidSession(process.pid, { home: h })).toBeNull();
        } finally {
            await new Promise<void>(resolve => srv.close(() => resolve()));
            for (const [k, v] of Object.entries(saved)) {
                if (v === undefined) delete process.env[k];
                else process.env[k] = v;
            }
        }
    });

    it('parses pi-ext pid labels and prunes only stale dead-pid session files', () => {
        expect(piExtPidOf('pi-ext:12345')).toBe(12345);
        expect(piExtPidOf('pi-ext:0')).toBeNull();
        expect(piExtPidOf('codex-3')).toBeNull();
        const h = home();
        const dir = piSessionsDir(h);
        fs.mkdirSync(dir, { recursive: true });
        const now = 1_800_000_000_000;
        const oldDead = path.join(dir, '111.json');
        const oldAlive = path.join(dir, '222.json');
        const freshDead = path.join(dir, '333.json');
        for (const [f, age] of [
            [oldDead, 48 * 3600_000],
            [oldAlive, 48 * 3600_000],
            [freshDead, 60_000],
        ] as const) {
            fs.writeFileSync(f, '{}');
            fs.utimesSync(f, (now - age) / 1000, (now - age) / 1000);
        }
        pruneDeadPiSessions(h, now, pid => pid === 222);
        expect(fs.existsSync(oldDead)).toBe(false);
        expect(fs.existsSync(oldAlive)).toBe(true);
        expect(fs.existsSync(freshDead)).toBe(true);
    });

    it('gates mutating tool_call events when pane permission mode is ask and honors Allow / Deny / Allow all', async () => {
        const h = home();
        const sockPath = path.join(h, 'hc-perm.sock');
        const rpcCalls: { method?: string; params?: Record<string, unknown> }[] = [];
        let remoteLabel: string | undefined = 'ask';
        const srv = net.createServer(conn => {
            let buf = '';
            conn.on('data', chunk => {
                buf += chunk.toString('utf8');
                const nl = buf.indexOf('\n');
                if (nl >= 0) {
                    const req = JSON.parse(buf.slice(0, nl)) as { id: string; method?: string; params?: Record<string, unknown> };
                    rpcCalls.push(req);
                    if (req.method === 'terminal.get') {
                        conn.end(
                            JSON.stringify({
                                jsonrpc: '2.0',
                                id: req.id,
                                result: { labels: remoteLabel ? { 'alma.permission_mode': remoteLabel } : {} },
                            }) + '\n'
                        );
                    } else {
                        conn.end(JSON.stringify({ jsonrpc: '2.0', id: req.id, result: { ok: true } }) + '\n');
                    }
                }
            });
        });
        await new Promise<void>(resolve => srv.listen(sockPath, resolve));
        const saved = {
            HOME: process.env.HOME,
            HERDR_ENV: process.env.HERDR_ENV,
            HC_TERMINAL_ID: process.env.HC_TERMINAL_ID,
            HC_TERMINAL_SOCKET: process.env.HC_TERMINAL_SOCKET,
        };
        process.env.HOME = h;
        delete process.env.HERDR_ENV;
        process.env.HC_TERMINAL_ID = 'tperm1';
        process.env.HC_TERMINAL_SOCKET = sockPath;
        try {
            const file = path.join(h, 'alma-live-perm.mjs');
            fs.writeFileSync(file, PI_LIVE_EXTENSION);
            const mod = await import(/* @vite-ignore */ `${pathToFileURL(file).href}?t=${Date.now()}`);
            const on = new Map<string, (event: unknown, ctx: unknown) => Promise<unknown> | unknown>();
            mod.default({ on: (name: string, fn: (event: unknown, ctx: unknown) => Promise<unknown> | unknown) => on.set(name, fn) });
            const answers: (string | undefined)[] = ['Deny', 'Allow', 'Allow all for this session'];
            const prompts: string[] = [];
            const ctx = {
                mode: 'tui',
                hasUI: true,
                ui: {
                    select: async (title: string) => {
                        prompts.push(title);
                        return answers.shift();
                    },
                },
                sessionManager: { getSessionId: () => 'sess-perm' },
            };
            on.get('session_start')?.({}, ctx);
            const toolCall = on.get('tool_call')!;

            // Read-only tools never prompt even in ask mode.
            expect(await toolCall({ toolName: 'read', input: { path: 'a.txt' } }, ctx)).toBeUndefined();
            expect(prompts).toHaveLength(0);

            // Mutating tool reads remote terminal.get label "ask" and blocks on Deny.
            expect(await toolCall({ toolName: 'bash', input: { command: 'rm -rf /tmp/x' } }, ctx)).toEqual({
                block: true,
                reason: 'Denied by user',
            });
            expect(prompts[0]).toContain('Allow bash?');
            expect(prompts[0]).toContain('rm -rf /tmp/x');

            // Allow approves one call.
            expect(await toolCall({ toolName: 'write', input: { path: 'out.txt' } }, ctx)).toBeUndefined();
            expect(prompts[1]).toContain('Allow write?');

            // Allow all switches this session to bypass, writes local file, and labels terminal.
            expect(await toolCall({ toolName: 'edit', input: { path: 'b.ts' } }, ctx)).toBeUndefined();
            remoteLabel = 'bypass';
            expect(await toolCall({ toolName: 'bash', input: { command: 'echo ok' } }, ctx)).toBeUndefined();
            expect(prompts).toHaveLength(3);

            const permFile = path.join(h, '.cache', 'alma', 'pi-permissions', 'tperm1.json');
            expect(JSON.parse(fs.readFileSync(permFile, 'utf8')).mode).toBe('bypass');
            await new Promise(r => setTimeout(r, 80));
            expect(rpcCalls).toContainEqual(
                expect.objectContaining({
                    method: 'terminal.label',
                    params: { terminal: 'tperm1', labels: { 'alma.permission_mode': 'bypass' } },
                })
            );
        } finally {
            await new Promise<void>(resolve => srv.close(() => resolve()));
            for (const [k, v] of Object.entries(saved)) {
                if (v === undefined) delete process.env[k];
                else process.env[k] = v;
            }
        }
    });
});

describe('PiLiveFollow', () => {
    const parse = (m: { content?: unknown }) => [JSON.stringify(m.content)];

    it('gives the message being written each time it moves', () => {
        const h = home();
        const session = path.join(h, 'x_s1.jsonl');
        fs.writeFileSync(session, '');
        const f = new PiLiveFollow(session, 's1', h);
        expect(f.next(parse)).toBeNull();
        writeLive(h, 's1', { role: 'assistant', timestamp: 5, content: 'a' }, 1_000_000);
        expect(f.next(parse)).toEqual(['"a"']);
        expect(f.next(parse)).toBeNull(); // unchanged
        writeLive(h, 's1', { role: 'assistant', timestamp: 5, content: 'ab' }, 1_001_000);
        expect(f.next(parse)).toEqual(['"ab"']);
    });

    it('stops once the session file has the message finished', () => {
        const h = home();
        const session = path.join(h, 'x_s1.jsonl');
        fs.writeFileSync(session, '');
        const f = new PiLiveFollow(session, 's1', h);
        writeLive(h, 's1', { role: 'assistant', timestamp: 5, content: 'a' }, 1_000_000);
        expect(f.next(parse)).toEqual(['"a"']);
        f.finished([{ id: 'pi:5:1' }]);
        writeLive(h, 's1', { role: 'assistant', timestamp: 5, content: 'ab' }, 1_001_000);
        expect(f.next(parse)).toBeNull();
        writeLive(h, 's1', { role: 'assistant', timestamp: 9, content: 'next' }, 1_002_000);
        expect(f.next(parse)).toEqual(['"next"']);
    });

    it('skips a file left behind for a message the session already has', () => {
        const h = home();
        const session = path.join(h, 'x_s1.jsonl');
        fs.writeFileSync(session, JSON.stringify({ type: 'message', id: 'a', message: { role: 'assistant', timestamp: 7, content: [] } }) + '\n');
        writeLive(h, 's1', { role: 'assistant', timestamp: 7, content: 'stale' }, 1_000_000);
        expect(new PiLiveFollow(session, 's1', h).next(parse)).toBeNull();
    });

    it('detects same-millisecond updates whose size changed and skips finished messages behind a >1 MB toolResult', () => {
        const h = home();
        const session = path.join(h, 'x_s1.jsonl');
        const assistantLine = JSON.stringify({ type: 'message', id: 'a', message: { role: 'assistant', timestamp: 77, content: [] } });
        const bigToolLine = JSON.stringify({ type: 'message', id: 'r', message: { role: 'toolResult', content: [{ type: 'text', text: 'x'.repeat(2 * 1024 * 1024) }] } });
        fs.writeFileSync(session, `${assistantLine}\n${bigToolLine}\n`);
        writeLive(h, 's1', { role: 'assistant', timestamp: 77, content: 'stale' }, 1_000_000);
        const f = new PiLiveFollow(session, 's1', h);
        expect(f.next(parse)).toBeNull();
        // Same mtime, larger payload -> must still deliver.
        writeLive(h, 's1', { role: 'assistant', timestamp: 88, content: 'a' }, 2_000_000);
        expect(f.next(parse)).toEqual(['"a"']);
        writeLive(h, 's1', { role: 'assistant', timestamp: 88, content: 'abcd' }, 2_000_000);
        expect(f.next(parse)).toEqual(['"abcd"']);
    });
});
