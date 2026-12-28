/**
 * `alma run` shipped without node_modules next to it (resources/cli/alma is a
 * lone file), so `import('ws')` fails in the packaged CLI and it falls back
 * to Node's built-in WebSocket. That fallback used the `ws` package's `.on()`
 * API, which the built-in client does not have: the throw was swallowed by a
 * bare `catch {}` and `alma run` exited 0 with no output at all.
 *
 * These tests run a copy of the CLI from a bare temp dir (no node_modules,
 * like the packaged layout) against a fake alma-server, so the fallback path
 * is the one under test.
 */
import { execFile } from 'node:child_process';
import { copyFileSync, mkdirSync, mkdtempSync, symlinkSync } from 'node:fs';
import { createRequire } from 'node:module';
import { createServer, type Server } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';
import { WebSocketServer } from 'ws';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

let server: Server | undefined;

afterEach(async () => {
    if (server) await new Promise<void>(resolve => server!.close(() => resolve()));
    server = undefined;
});

/** Copy the CLI somewhere with no node_modules, like resources/cli/. */
function packagedCliPath(): string {
    const dir = mkdtempSync(path.join(tmpdir(), 'alma-cli-'));
    const dest = path.join(dir, 'alma');
    copyFileSync(cliPath, dest);
    return dest;
}

/**
 * Copy the CLI into the real bundle layout: resources/cli/alma, with the ws
 * package present at lib/node_modules/ws but not resolvable by bare specifier
 * from the CLI. The CLI should find it relative to itself.
 */
function bundleCliPath(): string {
    const dir = mkdtempSync(path.join(tmpdir(), 'alma-bundle-'));
    const cliDir = path.join(dir, 'resources', 'cli');
    mkdirSync(cliDir, { recursive: true });
    const dest = path.join(cliDir, 'alma');
    copyFileSync(cliPath, dest);
    const wsPkg = path.dirname(createRequire(import.meta.url).resolve('ws/package.json'));
    const libModules = path.join(dir, 'lib', 'node_modules');
    mkdirSync(libModules, { recursive: true });
    symlinkSync(wsPkg, path.join(libModules, 'ws'), 'junction');
    return dest;
}

async function fakeAlmaServer(onUpgrade: 'serve' | 'destroy'): Promise<string> {
    server = createServer((req, res) => {
        res.setHeader('content-type', 'application/json');
        if (req.method === 'GET' && req.url === '/api/providers') {
            res.end(JSON.stringify([{ id: 'test', name: 'Test', type: 'custom', enabled: true }]));
        } else if (req.method === 'POST' && req.url === '/api/threads') {
            res.end(JSON.stringify({ id: 'thread-1' }));
        } else {
            res.end(JSON.stringify({}));
        }
    });

    if (onUpgrade === 'serve') {
        const wss = new WebSocketServer({ server, path: '/ws/threads' });
        wss.on('connection', socket => {
            socket.on('message', raw => {
                const msg = JSON.parse(raw.toString());
                if (msg.type !== 'generate_response') return;
                const threadId = msg.data.threadId;
                socket.send(
                    JSON.stringify({
                        type: 'message_delta',
                        data: {
                            threadId,
                            deltas: [{ type: 'text_append', partType: 'text', text: 'OK' }],
                        },
                    })
                );
                socket.send(
                    JSON.stringify({
                        type: 'thread_generating',
                        data: { id: threadId, isGenerating: false },
                    })
                );
            });
        });
    } else {
        server.on('upgrade', (_req, socket) => socket.destroy());
    }

    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const address = server.address();
    if (!address || typeof address === 'string') throw new Error('no port');
    return `http://127.0.0.1:${address.port}`;
}

async function runCli(baseUrl: string, cli: string = packagedCliPath()) {
    try {
        const run = execFileAsync(process.execPath, [cli, 'run', '-m', 'test:model', 'hi'], {
            env: { ...process.env, ALMA_API_URL: baseUrl },
            timeout: 30_000,
        });
        // `alma run` reads a piped stdin first, for up to 10 seconds.
        run.child.stdin?.end();
        const { stdout, stderr } = await run;
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number; stderr?: string; stdout?: string };
        return { code: e.code, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

describe('alma run WebSocket fallback (packaged CLI, no ws package)', () => {
    it('streams the reply to stdout instead of exiting 0 with no output', async () => {
        const baseUrl = await fakeAlmaServer('serve');
        const { code, stdout } = await runCli(baseUrl);
        expect(code).toBe(0);
        expect(stdout).toContain('OK');
    });

    it('resolves ws from the bundle lib/ in the packaged layout', async () => {
        const baseUrl = await fakeAlmaServer('serve');
        const { code, stdout } = await runCli(baseUrl, bundleCliPath());
        expect(code).toBe(0);
        expect(stdout).toContain('OK');
    });

    it('a failed WebSocket connection is an error exit, not silent success', async () => {
        const baseUrl = await fakeAlmaServer('destroy');
        const { code, stderr } = await runCli(baseUrl);
        expect(code).toBe(1);
        expect(stderr).toContain('WebSocket');
    });
});
