import { execFile } from 'node:child_process';
import { createServer } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest';

const models = [
    { providerId: 'custom', providerName: 'Kimi', providerType: 'acp', id: 'kimi/k3' },
    { providerId: 'custom', providerName: 'Kimi', providerType: 'acp', id: 'kimi/K3-Pro' },
    { providerId: 'cursor', providerName: 'Cursor CLI', providerType: 'acp', id: 'other' },
    { providerId: 'cloud', providerType: 'openai', id: 'k3' },
];
const echo = { callsign: 'echo', agent: 'alma', model: 'custom:kimi/k3', stats: { wins: 0, ops: 0 }, role: 'eng' };
const writes: unknown[] = [];
const server = createServer(async (req, res) => {
    res.setHeader('Content-Type', 'application/json');
    if (req.url === '/api/models') return res.end(JSON.stringify({ data: models }));
    if (req.url === '/api/legion/roster') return res.end(JSON.stringify({ units: [echo] }));
    let raw = '';
    for await (const chunk of req) raw += chunk;
    if (req.method === 'POST') writes.push([req.url, JSON.parse(raw)]);
    res.end(JSON.stringify(echo));
});

async function legion(...args: string[]) {
    const { port } = server.address() as { port: number };
    return promisify(execFile)(process.execPath, [path.resolve('bin/alma'), 'legion', ...args], {
        env: { ...process.env, ALMA_API_URL: `http://127.0.0.1:${port}`, ALMA_THREAD_ID: '' },
    });
}

describe('alma legion ACP agents', () => {
    beforeAll(() => new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve)));
    afterAll(() => new Promise<void>(resolve => server.close(() => resolve())));
    beforeEach(() => {
        writes.length = 0;
    });

    it('lists built-ins and enabled ACP choices with their exact model IDs', async () => {
        const { stdout } = await legion('agents');
        expect(stdout).toContain('Claude Code');
        expect(stdout).toContain('acp:custom  Kimi (ACP)  --model kimi/K3-Pro');
        expect(stdout).toContain('Cursor CLI');
        expect(stdout).not.toContain('cloud');
        expect((await legion('roster')).stdout).toContain('Kimi (ACP)');
    });

    it('uses an Alma chat on the selected model and scopes model-only edits to the unit', async () => {
        await legion('recruit', '--agent', 'acp:custom', '--model', 'kimi/K3-Pro');
        await legion('unit', 'Echo', '--agent', 'acp:custom');
        await legion('unit', 'Echo', '--model', 'kimi/K3-Pro');
        expect(writes).toEqual([
            ['/api/legion/unit/recruit', { agent: 'alma', model: 'custom:kimi/K3-Pro' }],
            ['/api/legion/unit/update', { unit: 'Echo', agent: 'alma', model: 'custom:kimi/k3' }],
            ['/api/legion/unit/update', { unit: 'Echo', model: 'custom:kimi/K3-Pro' }],
        ]);
    });

    it('rejects disabled providers, unknown models and models of another provider before writing', async () => {
        await expect(legion('recruit', '--agent', 'acp:disabled')).rejects.toMatchObject({ code: 1, stderr: expect.stringContaining('Unknown agent') });
        await expect(legion('recruit', '--agent', 'alma', '--model', 'custom:K3')).rejects.toMatchObject({
            code: 1,
            stderr: expect.stringContaining('Unknown model'),
        });
        await expect(legion('unit', 'Echo', '--agent', 'acp:custom', '--model', 'other')).rejects.toMatchObject({ code: 1 });
        await expect(legion('unit', 'Echo', '--model', 'kimi/K3')).rejects.toMatchObject({ code: 1 });
        expect(writes).toEqual([]);
    });

    it('keeps qualified Alma models and native CLI flags', async () => {
        await legion('recruit', '--agent', 'alma', '--model', 'custom:kimi/k3');
        await legion('recruit', '--agent', 'claude', '--model', 'sonnet');
        expect(writes).toEqual([
            ['/api/legion/unit/recruit', { agent: 'alma', model: 'custom:kimi/k3' }],
            ['/api/legion/unit/recruit', { agent: 'claude', model: 'sonnet' }],
        ]);
    });
});
