import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { resolve } from 'node:path';

const run = promisify(execFile);
describe('real thread list CLI bounded metadata contract', () => {
    let server: Server;
    let base: string;
    let requests = 0;
    let lastUrl = '';
    const rows = Array.from({ length: 12 }, (_, index) => ({
        id: `t${index}`,
        title: `Title ${index}`,
        workspaceId: index < 10 ? 'other' : 'project /一',
        messages: [{ text: 'DO-NOT-EXPOSE-BODY' }],
        metadata: { private: 'DO-NOT-EXPOSE-METADATA' },
    }));
    beforeAll(async () => {
        server = createServer((req, res) => {
            requests++;
            lastUrl = req.url ?? '';
            res.setHeader('Content-Type', 'application/json');
            res.end(JSON.stringify(rows));
        });
        await new Promise<void>(done => server.listen(0, '127.0.0.1', done));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(done => server.close(() => done()));
    });
    const cli = (...args: string[]) => run(process.execPath, [resolve('bin/alma'), ...args], { env: { ...process.env, ALMA_API_URL: base } });
    it('JSON is valid metadata, not plaintext or message bodies', async () => {
        const { stdout } = await cli('threads', '--json');
        expect(JSON.parse(stdout)).toHaveLength(10);
        expect(stdout).not.toContain('DO-NOT-EXPOSE');
    });
    it('limits after actual project filtering, including the workspace alias', async () => {
        for (const flag of ['--project', '--workspace']) {
            const { stdout } = await cli('threads', '1', flag, 'project /一', '--json');
            expect(JSON.parse(stdout)).toEqual([{ id: 't10', title: 'Title 10', workspaceId: 'project /一', archived: false }]);
        }
    });
    it('all returns the visible set, while a bounded list explicitly discloses omitted metadata', async () => {
        expect(JSON.parse((await cli('threads', '--all', '--json')).stdout)).toHaveLength(12);
        expect((await cli('threads', '1')).stdout).toContain('1/12 visible thread metadata rows');
        expect((await cli('threads', '1')).stdout).toContain('this list is not exhaustive');
    });
    it('--cron asks for the cron-run threads and marks them (Discord: Lutra.x)', async () => {
        rows.push({ id: 'cron1', title: '⏰ Cron: daily', workspaceId: 'other', messages: [], metadata: { isCron: true, cronFor: 't0' } as never });
        try {
            const out = JSON.parse((await cli('threads', '--all', '--cron', '--json')).stdout);
            expect(out.find((t: { id: string }) => t.id === 'cron1')).toMatchObject({ cron: true, cronFor: 't0' });
            expect(out.find((t: { id: string }) => t.id === 't0')).toMatchObject({ cron: false });
            expect(lastUrl).toBe('/api/threads?includeCron=true');
        } finally {
            rows.pop();
        }
    });
    it.each([
        ['threads', '--help'],
        ['threads', '-h'],
        ['thread', 'search', '--help'],
    ])('help never makes a source request %j', async (...args) => {
        const count = requests;
        expect((await cli(...args)).stdout).toContain('Usage:');
        expect(requests).toBe(count);
    });
    it.each([['3junk'], ['0'], ['--unknown'], ['--workspace'], ['--all', '2'], ['--json', '--json'], ['--project', 'p', '--workspace', 'q']])(
        'rejects invalid or ambiguous list args before retrieval %j',
        async (...args) => {
            const count = requests;
            await expect(cli('threads', ...args)).rejects.toMatchObject({ code: 1 });
            expect(requests).toBe(count);
        }
    );
});
