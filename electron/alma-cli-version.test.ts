import { execFile } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import { createServer } from 'node:net';
import path from 'node:path';
import { promisify } from 'node:util';
import { describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');
const pkgVersion = JSON.parse(fs.readFileSync(path.resolve(process.cwd(), 'package.json'), 'utf-8')).version;

async function closedPort(): Promise<number> {
    const server = createServer();
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    const addr = server.address();
    if (!addr || typeof addr === 'string') throw new Error('no port');
    await new Promise<void>(resolve => server.close(() => resolve()));
    return addr.port;
}

describe('alma version / --version', () => {
    it('prints the running server version when Alma is reachable', async () => {
        const server = http.createServer((req, res) => {
            res.setHeader('Content-Type', 'application/json');
            if (req.url === '/api/update/status') {
                res.end(JSON.stringify({ version: '9.9.9-live' }));
                return;
            }
            res.statusCode = 404;
            res.end();
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        const addr = server.address();
        if (!addr || typeof addr === 'string') throw new Error('no port');
        try {
            const { stdout } = await execFileAsync(process.execPath, [cliPath, '--version'], {
                env: { ...process.env, ALMA_API_URL: `http://127.0.0.1:${addr.port}` },
            });
            expect(stdout.trim()).toBe('alma 9.9.9-live');
        } finally {
            await new Promise<void>(resolve => server.close(() => resolve()));
        }
    });

    it('falls back to local package.json when Alma is not running', async () => {
        const port = await closedPort();
        for (const arg of ['version', '--version', '-V']) {
            const { stdout } = await execFileAsync(process.execPath, [cliPath, arg], {
                env: { ...process.env, ALMA_API_URL: `http://127.0.0.1:${port}` },
            });
            expect(stdout.trim()).toBe(`alma ${pkgVersion}`);
        }
    });
});
