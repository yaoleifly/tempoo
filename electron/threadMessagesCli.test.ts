import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { resolve } from 'node:path';

const run = promisify(execFile);
const tail = '\n实际完成：修复上传；明天只是计划。\n含引号 "和反斜杠\\的完整正文';
const text = 'TIME-CROSS-02：测试标识，不是正文。'.repeat(12) + tail;
describe('real alma CLI original message retrieval', () => {
    let server: Server;
    let base: string;
    const paths: string[] = [];
    beforeAll(async () => {
        server = createServer((req, res) => {
            paths.push(req.url!);
            const url = new URL(req.url!, 'http://localhost');
            const offset = Number(url.searchParams.get('offset'));
            res.setHeader('Content-Type', 'application/json');
            res.end(
                JSON.stringify({
                    messages: [{ id: `m${offset}`, createdAt: '2026-09-12T16:00:00Z', message: { role: 'user', parts: [{ type: 'text', text }] } }],
                    scope: 'active-path',
                    total: 3,
                    offset,
                    limit: 1,
                    nextOffset: offset < 2 ? offset + 1 : null,
                    hasMore: offset < 2,
                    missingMessageIds: [],
                })
            );
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });
    const cli = (...args: string[]) =>
        run(process.execPath, [resolve('bin/alma'), 'thread', 'messages', 'test-thread', ...args], { env: { ...process.env, ALMA_API_URL: base } });
    it('clearly marks previews, truncation and unread pages', async () => {
        const { stdout } = await cli('1');
        expect(stdout).toContain('PREVIEW ONLY');
        expect(stdout).toContain('TRUNCATED');
        expect(stdout).not.toContain(tail);
        expect(stdout).toContain('--full --offset 1');
        expect(paths[paths.length - 1]).toBe('/api/threads/test-thread/messages?page=1&limit=1&offset=0');
    });
    it('full text preserves the actual tail, newlines, quotes and timestamps', async () => {
        const { stdout } = await cli('1', '--full', '--offset', '2');
        expect(stdout).toContain(text);
        expect(stdout).toContain('sent-at: 2026-09-12T16:00:00Z');
        expect(stdout).toContain('[m2]');
        expect(stdout).toContain('END OF MESSAGE PAGES');
        expect(stdout).toContain('NOT full model-visible read coverage');
        expect(stdout).toContain('grep/filter results cover excerpts only');
        expect(stdout).not.toContain('MORE MESSAGES');
    });
    it('JSON returns lossless original structured messages and coverage', async () => {
        const { stdout } = await cli('--json');
        const page = JSON.parse(stdout);
        expect(page.messages[0].message.parts[0].text).toBe(text);
        expect(page).toMatchObject({ contentMode: 'original', sourceTextTruncated: false, hasMore: true, total: 3 });
        expect(page).not.toHaveProperty('truncated');
        expect(page.coverageNote).toContain('outer tool compaction may omit content');
    });
    it.each([['200'], ['3junk'], ['--offset'], ['--offset', '-1']])('rejects invalid pagination %j before a request', async (...args) => {
        const count = paths.length;
        await expect(cli(...args)).rejects.toMatchObject({ code: 1 });
        expect(paths).toHaveLength(count);
    });

    it('renders AttemptCompletion results when assistant replies have no text parts or only narration', async () => {
        const acServer = createServer((_req, res) => {
            res.setHeader('Content-Type', 'application/json');
            res.end(
                JSON.stringify({
                    messages: [
                        {
                            id: 'a1',
                            createdAt: '2026-09-12T16:01:00Z',
                            message: {
                                role: 'assistant',
                                parts: [
                                    { type: 'reasoning', text: 'internal thought' },
                                    { type: 'tool-AttemptCompletion', input: { result: 'Completion-only final answer.' } },
                                ],
                            },
                        },
                        {
                            id: 'a2',
                            createdAt: '2026-09-12T16:02:00Z',
                            message: {
                                role: 'assistant',
                                parts: [
                                    { type: 'text', text: 'Checking files now.' },
                                    { type: 'tool-AttemptCompletion', output: { success: true, result: 'Done with full report.' } },
                                ],
                            },
                        },
                    ],
                    scope: 'active-path',
                    total: 2,
                    offset: 0,
                    limit: 20,
                    nextOffset: null,
                    hasMore: false,
                    missingMessageIds: [],
                })
            );
        });
        await new Promise<void>(resolve => acServer.listen(0, '127.0.0.1', resolve));
        const acBase = `http://127.0.0.1:${(acServer.address() as { port: number }).port}`;
        try {
            const { stdout } = await run(process.execPath, [resolve('bin/alma'), 'thread', 'messages', 'test-thread', '20', '--full'], {
                env: { ...process.env, ALMA_API_URL: acBase },
            });
            expect(stdout).toContain('Completion-only final answer.');
            expect(stdout).not.toContain('(empty)');
            expect(stdout).toContain('Checking files now.\n\nDone with full report.');
        } finally {
            await new Promise<void>(resolve => acServer.close(() => resolve()));
        }
    });
});
