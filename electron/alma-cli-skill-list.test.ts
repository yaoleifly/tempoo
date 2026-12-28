import { execFile } from 'node:child_process';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import path from 'node:path';
import { promisify } from 'node:util';
import { describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

async function listed(skills: unknown[]): Promise<string> {
    const server = createServer((req, res) => {
        const found = req.method === 'GET' && req.url === '/api/skills';
        res.writeHead(found ? 200 : 404, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(found ? skills : { error: 'unexpected' }));
    });
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    try {
        const { port } = server.address() as AddressInfo;
        const { stdout } = await execFileAsync(process.execPath, [cliPath, 'skill', 'list'], {
            env: { ...process.env, ALMA_API_URL: `http://127.0.0.1:${port}` },
        });
        return stdout;
    } finally {
        await new Promise<void>(resolve => server.close(() => resolve()));
    }
}

const skill = (name: string, enabled?: boolean) => ({ name, source: 'user', description: `What ${name} does.`, enabled });

describe('alma skill list', () => {
    it('keeps a skill the user turned off out of the list and says it is off', async () => {
        const out = await listed([skill('weather', true), skill('stock-news', false), skill('notes'), skill('movie-finder', false)]);
        expect(out).toBe(
            [
                'weather  [user]  What weather does.',
                'notes  [user]  What notes does.',
                '',
                'Turned off by the user, not available: stock-news, movie-finder',
                '',
            ].join('\n')
        );
    });

    it('says nothing more when every skill is on', async () => {
        expect(await listed([skill('weather', true)])).toBe('weather  [user]  What weather does.\n');
    });
});
