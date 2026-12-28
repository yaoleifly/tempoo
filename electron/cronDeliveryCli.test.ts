import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { resolve } from 'node:path';
import type { CronJobPayload } from './services/cronService';

const run = promisify(execFile);

describe('real cron CLI external target routing', () => {
    let server: Server;
    let base: string;
    const writes: Array<{ method: string; payload: CronJobPayload }> = [];
    const sends: Array<{ url: string; body: Record<string, string> }> = [];
    let existingPayload: CronJobPayload;
    beforeAll(async () => {
        server = createServer(async (request, response) => {
            response.setHeader('Content-Type', 'application/json');
            if (request.url?.startsWith('/api/threads/')) {
                response.statusCode = request.url.endsWith('/alma-thread') ? 200 : 404;
                response.end('{}');
                return;
            }
            if (request.url === '/api/plugin-channels') {
                response.end(JSON.stringify({ channels: [{ key: 'plugin:onebot:qq', name: 'QQ', accepts: ['image'], chats: [{ chat: '10001/42', address: 'plugin:onebot:qq/10001/42', name: 'Team', kind: 'group' }] }] }));
                return;
            }
            if (request.url?.startsWith('/api/chat/')) {
                let body = '';
                for await (const chunk of request) body += chunk;
                sends.push({ url: request.url, body: JSON.parse(body) });
                response.end('{"ok":true}');
                return;
            }
            if (request.method === 'GET') {
                response.end(JSON.stringify([{ id: 'fixture-job', name: 'fixture', payload: existingPayload }]));
                return;
            }
            let body = '';
            for await (const chunk of request) body += chunk;
            const record = JSON.parse(body);
            writes.push({ method: request.method!, payload: record.payload });
            response.end(JSON.stringify({ id: 'fixture-job', ...record }));
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        const address = server.address();
        if (!address || typeof address === 'string') throw new Error('Missing test server port');
        base = `http://127.0.0.1:${address.port}`;
    });
    beforeEach(() => {
        writes.length = 0;
        existingPayload = { deliverTo: '-123' };
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });
    const cli = (...args: string[]) => run(process.execPath, [resolve('bin/alma'), 'cron', ...args], { env: { ...process.env, ALMA_API_URL: base } });
    const add = (...args: string[]) => cli('add', 'fixture', 'at', '2099-01-01T00:00:00Z', ...args);

    it('retains legacy Telegram targets without inventing a platform', async () => {
        await add('--deliver-to', '-123');
        expect(writes).toEqual([{ method: 'POST', payload: { deliverTo: '-123' } }]);
    });
    it('persists the exact explicit Discord platform and target', async () => {
        await add('--delivery-platform', 'discord', '--deliver-to', '123456789012345678');
        expect(writes).toEqual([{ method: 'POST', payload: { deliveryPlatform: 'discord', deliverTo: '123456789012345678' } }]);
    });
    it.each([
        ['--delivery-platform', 'invented'],
        ['--delivery-platform'],
        ['--deliver-to', 'alma-thread'],
        ['--delivery-platform', 'discord', '--deliver-to', '-123'],
        ['--delivery-platform', 'discord', '--deliver-to', '@channel'],
    ])('refuses invalid targets/platforms before creation: %j', async (...args) => {
        await expect(add(...args)).rejects.toMatchObject({ code: 1 });
        expect(writes).toHaveLength(0);
    });
    it('revalidates an existing target when only its platform is changed', async () => {
        await expect(cli('update', 'fixture-job', '--delivery-platform', 'discord')).rejects.toMatchObject({ code: 1 });
        expect(writes).toHaveLength(0);
    });
    it('uses the existing Discord platform when updating only its target', async () => {
        existingPayload = { deliverTo: '123', deliveryPlatform: 'discord' };
        await expect(cli('update', 'fixture-job', '--deliver-to', '-123')).rejects.toMatchObject({ code: 1 });
        expect(writes).toHaveLength(0);
        await cli('update', 'fixture-job', '--deliver-to', '456');
        expect(writes).toEqual([{ method: 'PUT', payload: { deliverTo: '456' } }]);
    });
    it('allows an explicit platform and target update together without guessing', async () => {
        await cli('update', 'fixture-job', '--delivery-platform', 'discord', '--deliver-to', '456');
        expect(writes).toEqual([{ method: 'PUT', payload: { deliveryPlatform: 'discord', deliverTo: '456' } }]);
    });

    // yetone/alma#512
    const qq = 'plugin:onebot:qq/10001/42';
    it("takes the one address of a plugin's chat apart", async () => {
        await add('--deliver-to', qq);
        await add('--delivery-platform', 'plugin:onebot:qq', '--deliver-to', '10001/42');
        existingPayload = { deliverTo: '123', deliveryPlatform: 'discord' };
        await cli('update', 'fixture-job', '--deliver-to', qq);
        const payload = { deliveryPlatform: 'plugin:onebot:qq', deliverTo: '10001/42' };
        expect(writes).toEqual([{ method: 'POST', payload }, { method: 'POST', payload }, { method: 'PUT', payload }]);
    });
    it("refuses a plugin's chat that is not allowed", async () => {
        await expect(add('--deliver-to', 'plugin:onebot:qq/10001/43')).rejects.toMatchObject({ code: 1, stderr: expect.stringContaining('not an allowed chat of QQ') });
        expect(writes).toHaveLength(0);
    });
    it("lists and reaches the chats of plugins' channels", async () => {
        const alma = (...args: string[]) => run(process.execPath, [resolve('bin/alma'), 'send', ...args], { env: { ...process.env, ALMA_API_URL: base } });
        expect((await alma('chats')).stdout).toBe(`QQ (text, image)\n  ${qq}  Team  (group)\n`);
        await alma('text', '--chat', qq, 'hello');
        await alma('photo', '--chat', qq, 'package.json', 'today');
        const url = `/api/chat/${encodeURIComponent(qq)}`;
        expect(sends).toEqual([
            { url: `${url}/send-text`, body: { text: 'hello' } },
            { url: `${url}/send-photo`, body: { filePath: resolve('package.json'), caption: 'today' } },
        ]);
    });
});
