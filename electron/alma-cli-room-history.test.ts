import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';

const run = promisify(execFile);
const almaBin = path.resolve('bin/alma');

// yetone: room bots could not read further back than the part of the room
// they are given. `alma room history` reads the room's whole chat, each
// message under its author, paged back from the newest or searched.
describe('alma room history', () => {
    let server: Server;
    let base = '';
    const room = 'mxroom000001';
    const rows: Array<Record<string, unknown>> = [];
    const add = (id: string, role: string, text: string, metadata: Record<string, unknown> = {}) =>
        rows.push({
            id: `${room}--${id}`,
            threadId: room,
            message: JSON.stringify({ id, role, parts: [{ type: 'text', text }] }),
            metadata,
            createdAt: '2026-12-13T02:00:00.000Z',
        });
    const des = { botAuthor: { botId: 'b_des', slug: 'designer', name: 'Designer' } };
    add('m0', 'user', '预算定 3000 美元');
    add('m1', 'assistant', '收到，按 3000 做', des);
    add('m2', 'assistant', '(no output)', { botAuthor: { botId: 'b_pm', slug: 'product-manager', name: 'Product Manager' } });
    add('m3', 'assistant', '收到，按 3000 做', { ...des, personalDuplicateOf: 'm1' });
    for (let i = 4; i < 134; i++) add(`m${i}`, i % 2 ? 'assistant' : 'user', `line ${i}`, i % 2 ? des : {});
    add('m134', 'assistant', 'Designer joined', { source: 'room-system' });
    add('m135', 'assistant', '旧版无作者', {});

    // Replies: a room of its own, so the counts above stay as they are.
    const replies = 'mxroom000002';
    const reply = (messageId: string, excerpt: string) => ({ replyTo: { messageId, threadId: replies, role: 'assistant', excerpt } });
    const replyRows = (
        [
            ['d1', 'assistant', '我收回刚才那句', des],
            ['p1', 'assistant', '(no output)', { botAuthor: { botId: 'b_pm', slug: 'product-manager', name: 'Product Manager' } }],
            ['u1', 'user', '啥', reply(`${replies}--d1`, '我收回\n刚才那句')],
            ['u2', 'user', 'by the message id', reply('d1', '我收回刚才那句')],
            ['u3', 'user', 'hidden', reply(`${replies}--p1`, '')],
            ['u4', 'user', 'gone', reply(`${replies}--deleted`, 'x'.repeat(130))],
            ['u5', 'user', 'two', { ...reply(`${replies}--d1`, '收回'), cites: [{ messageId: `${replies}--d1`, text: '收回' }, { messageId: `${replies}--u1`, role: 'user', text: '啥' }] }],
            ['u6', 'user', 'plain', {}],
        ] as Array<[string, string, string, Record<string, unknown>]>
    ).map(([id, role, text, metadata]) => ({ id: `${replies}--${id}`, message: { id, role, parts: [{ type: 'text', text }] }, metadata, createdAt: '2026-12-13T02:00:00.000Z' }));

    beforeAll(async () => {
        server = createServer((req, res) => {
            const url = new URL(req.url || '/', 'http://x');
            const json = (data: unknown) => {
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify(data));
            };
            if (url.pathname === '/api/rooms') return json({ rooms: [room, replies].map(threadId => ({ threadId, title: 'all', members: [] })) });
            if (url.pathname === `/api/threads/${replies}/messages`) return json({ messages: replyRows, hasMore: false });
            if (url.pathname === `/api/threads/${room}/messages`) {
                const limit = Number(url.searchParams.get('limit'));
                const offset = Number(url.searchParams.get('offset'));
                expect(limit).toBeLessThanOrEqual(100);
                const page = rows.slice(offset, offset + limit);
                const next = offset + page.length;
                return json({ messages: page, total: rows.length, offset, limit, hasMore: next < rows.length, nextOffset: next, scope: 'active-path' });
            }
            res.writeHead(404);
            res.end('{}');
        });
        await new Promise<void>(r => server.listen(0, '127.0.0.1', () => r()));
        const addr = server.address();
        base = `http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`;
    });
    afterAll(() => server.close());

    const alma = async (...args: string[]) =>
        (await run('node', [almaBin, ...args], { env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: room, ALMA_ROOM_ID: '', TZ: 'Asia/Shanghai' } })).stdout;

    it('shows the newest messages under their authors, with the way back', async () => {
        const out = await alma('room', 'history', room, '--limit', '3');
        expect(out).toContain('messages 132–134 of 134, oldest first. Times are local (Asia/Shanghai, UTC+08:00).');
        expect(out).toContain('2026-12-13 10:00:00 ');
        expect(out).toContain('2 replies the room hid (passes, repeats) left out; --hidden lists them.');
        expect(out).toContain('Designer (@designer): line 133');
        expect(out).toContain(`[${room}--m134] `);
        expect(out).toMatch(/System: Designer joined/);
        expect(out).toMatch(/Alma \(@alma\): 旧版无作者/);
        expect(out).toContain(`Earlier: alma room history ${room} --limit 3 --before ${room}--m133`);
    });

    it('pages back to the start of the room, across server pages, leaving hidden replies out', async () => {
        const out = await alma('room', 'history', '--limit', '3', '--before', 'm5');
        expect(out).toContain('messages 1–3 of 134');
        expect(out).toMatch(/Owner: 预算定 3000 美元\n.*Designer \(@designer\): 收到，按 3000 做\n.*Owner: line 4\n\(start of the room\)/);
        expect(out).not.toContain('no output');
        expect(out.match(/按 3000 做/g)).toHaveLength(1);
    });

    it('lists the replies the room hid only when asked, marked', async () => {
        const out = await alma('room', 'history', '--limit', '4', '--before', 'm4', '--hidden');
        expect(out).toContain('Product Manager (@product-manager) [hidden by the room: passed]: (no output)');
        expect(out).toContain('Designer (@designer) [hidden by the room: repeat]: 收到，按 3000 做');
        expect(out).not.toContain('left out');
    });

    it('searches the whole room', async () => {
        const out = await alma('room', 'messages', '--room', room, '--grep', '3000');
        expect(out).toContain('2 message(s) matching "3000"');
        expect(out).toContain('Owner: 预算定 3000 美元');
        expect(out).not.toContain('Earlier');
    });

    it('pages back through search matches, and reads at most 200 when asked for more', async () => {
        const out = await alma('room', 'history', room, '--grep', '3000', '--limit', '1');
        expect(out).toContain('2 message(s) matching "3000" in the whole room, the newest 1 shown, oldest first');
        expect(out).toContain('Designer (@designer): 收到，按 3000 做');
        expect(out).toContain(`Earlier matches (1): alma room history ${room} --grep "3000" --limit 1 --before ${room}--m1`);
        const back = await alma('room', 'history', room, '--grep', '3000', '--limit', '1', '--before', `${room}--m1`);
        expect(back).toContain('Owner: 预算定 3000 美元');
        expect(back).not.toContain('Earlier');
        const many = await alma('room', 'history', room, '--limit', '400');
        expect(many).toContain('messages 1–134 of 134');
    });

    it('says whose message each line replies to', async () => {
        const out = await alma('room', 'history', replies);
        const said = (id: string) => (out.split('\n').find(l => l.startsWith(`[${replies}--${id}]`)) ?? '').replace(/^\S+ \S+ \S+ /, '');
        expect(said('d1')).toBe('Designer (@designer): 我收回刚才那句');
        expect(said('u1')).toBe('Owner, replying to Designer (@designer) "我收回 刚才那句": 啥');
        expect(said('u2')).toBe('Owner, replying to Designer (@designer) "我收回刚才那句": by the message id');
        expect(said('u3')).toBe('Owner, replying to Product Manager (@product-manager) "(no text)": hidden');
        expect(said('u4')).toBe(`Owner, replying to an earlier message "${'x'.repeat(120)}…": gone`);
        expect(said('u5')).toBe('Owner, replying to Designer (@designer) "收回" and Owner "啥": two');
        expect(said('u6')).toBe('Owner: plain');
    });
});
