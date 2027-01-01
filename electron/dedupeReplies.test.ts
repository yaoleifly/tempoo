import { createRequire } from 'module';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { dedupeDuplicateRepliesInDb, findRecentDuplicateNoticeInDb, type DedupeSqliteLike } from './dedupeReplies';

const run = promisify(execFile);

type NodeDb = {
    exec(sql: string): void;
    prepare(sql: string): { get(...p: unknown[]): unknown; all(...p: unknown[]): unknown[]; run(...p: unknown[]): unknown };
    close(): void;
};
const { DatabaseSync } = createRequire(import.meta.url)('node:sqlite') as { DatabaseSync: new (p: string) => NodeDb };

function makeDb(): { raw: NodeDb; sqlite: DedupeSqliteLike } {
    const raw = new DatabaseSync(':memory:');
    raw.exec(`
        PRAGMA foreign_keys = ON;
        CREATE TABLE chat_threads (
            id TEXT PRIMARY KEY,
            title TEXT NOT NULL,
            is_generating INTEGER DEFAULT 0,
            metadata TEXT DEFAULT '{}',
            created_at TEXT NOT NULL,
            updated_at TEXT NOT NULL
        );
        CREATE TABLE chat_messages (
            id TEXT PRIMARY KEY,
            thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,
            parent_id TEXT,
            slot_id TEXT,
            depth INTEGER NOT NULL DEFAULT 0,
            parent_tool_call_id TEXT,
            message TEXT NOT NULL,
            timestamp TEXT NOT NULL,
            metadata TEXT DEFAULT '{}',
            created_at TEXT NOT NULL,
            updated_at TEXT NOT NULL
        );
        CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT);
        CREATE TABLE reference_links (id TEXT PRIMARY KEY, message_id TEXT);
    `);
    const sqlite: DedupeSqliteLike = {
        prepare: sql => raw.prepare(sql),
        transaction: <T>(fn: () => T) => ({
            immediate: () => {
                raw.exec('BEGIN IMMEDIATE');
                try {
                    const out = fn();
                    raw.exec('COMMIT');
                    return out;
                } catch (err) {
                    raw.exec('ROLLBACK');
                    throw err;
                }
            },
        }),
    };
    return { raw, sqlite };
}

const textMsg = (role: string, text: string) => JSON.stringify({ id: 'ui', role, parts: [{ type: 'text', text }] });

describe('dedupeDuplicateRepliesInDb', () => {
    it('collapses 150 consecutive duplicate replies atomically and re-links surviving neighbors + off-path branches', () => {
        const { raw, sqlite } = makeDb();
        const dupText = 'PFW 双审全量完成，没有待审的论断了，守护退出';
        raw.prepare('INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?)').run(
            't1',
            'Alma',
            '{}',
            '2026-01-01T00:00:00.000Z',
            '2026-01-01T00:00:00.000Z'
        );
        const ins = raw.prepare(
            'INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)'
        );
        const pathIds: string[] = [];
        ins.run('u1', 't1', null, 'u1', textMsg('user', 'go'), '2026-01-01T02:00:00.000Z', '{}', '2026-01-01T02:00:00.000Z', '2026-01-01T02:00:00.000Z');
        pathIds.push('u1');

        let prev = 'u1';
        for (let i = 0; i < 150; i++) {
            const id = `a${String(i).padStart(3, '0')}`;
            const t = i % 4 === 0 ? `  ${dupText}\n` : dupText;
            const ts = `2026-01-01T02:20:${String(Math.floor(i / 10)).padStart(2, '0')}.${String((i % 10) * 100).padStart(3, '0')}Z`;
            ins.run(id, 't1', prev, id, textMsg('assistant', t), ts, '{}', ts, ts);
            raw.prepare('INSERT INTO gallery_images (id, message_id) VALUES (?, ?)').run(`g-${id}`, id);
            raw.prepare('INSERT INTO reference_links (id, message_id) VALUES (?, ?)').run(`r-${id}`, id);
            pathIds.push(id);
            prev = id;
        }
        ins.run('u2', 't1', prev, 'u2', textMsg('user', 'stop'), '2026-01-01T02:25:00.000Z', '{}', '2026-01-01T02:25:00.000Z', '2026-01-01T02:25:00.000Z');
        pathIds.push('u2');
        ins.run('a_after', 't1', 'u2', 'a_after', textMsg('assistant', dupText), '2026-01-01T02:25:01.000Z', '{}', '2026-01-01T02:25:01.000Z', '2026-01-01T02:25:01.000Z');
        pathIds.push('a_after');
        ins.run('branch_child', 't1', 'a055', 'branch_child', textMsg('user', 'branched'), '2026-01-01T02:21:00.000Z', '{}', '2026-01-01T02:21:00.000Z', '2026-01-01T02:21:00.000Z');

        raw.prepare('UPDATE chat_threads SET metadata = ? WHERE id = ?').run(
            JSON.stringify({ activePath: pathIds, savedTails: { u1: ['a000', 'a001', 'u2'], a010: ['u2'] } }),
            't1'
        );

        const ftsDeleted: string[] = [];
        const res = dedupeDuplicateRepliesInDb(sqlite, 't1', { deleteFts: id => ftsDeleted.push(id) });
        expect(res).toEqual({ status: 200, removed: 149, kept: 4 });
        expect(ftsDeleted).toHaveLength(149);

        const thread = raw.prepare('SELECT metadata FROM chat_threads WHERE id = ?').get('t1') as { metadata: string };
        const meta = JSON.parse(thread.metadata);
        expect(meta.activePath).toEqual(['u1', 'a000', 'u2', 'a_after']);
        expect(meta.savedTails).toEqual({ u1: ['a000', 'u2'] });

        const u2 = raw.prepare('SELECT parent_id FROM chat_messages WHERE id = ?').get('u2') as { parent_id: string };
        const branch = raw.prepare('SELECT parent_id FROM chat_messages WHERE id = ?').get('branch_child') as { parent_id: string };
        expect(u2.parent_id).toBe('a000');
        expect(branch.parent_id).toBe('a000');
        expect((raw.prepare('SELECT COUNT(*) AS n FROM gallery_images').get() as { n: number }).n).toBe(1);
        expect((raw.prepare('SELECT COUNT(*) AS n FROM reference_links').get() as { n: number }).n).toBe(1);
        raw.close();
    });

    it('supports targeted messageId cleanup while preserving other turns and protected rows', () => {
        const { raw, sqlite } = makeDb();
        raw.prepare('INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?)').run(
            't1',
            'T',
            JSON.stringify({ activePath: ['u1', 'a1', 'a2', 'a3', 'a4', 'u2', 'a5', 'a6', 'tool1', 'tool2', 'cmp1', 'cmp2'] }),
            '2026-01-01T00:00:00.000Z',
            '2026-01-01T00:00:00.000Z'
        );
        const ins = raw.prepare(
            'INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)'
        );
        const toolMsg = JSON.stringify({ id: 't', role: 'assistant', parts: [{ type: 'tool-Bash', toolCallId: 'c1' }, { type: 'text', text: 'ok' }] });
        const rows: Array<[string, string | null, string, string]> = [
            ['u1', null, textMsg('user', 'hi'), '{}'],
            ['a1', 'u1', textMsg('assistant', 'done'), '{}'],
            ['a2', 'a1', textMsg('assistant', 'other'), '{}'],
            ['a3', 'a2', textMsg('assistant', 'done'), '{}'],
            ['a4', 'a3', textMsg('assistant', 'done'), '{}'],
            ['u2', 'a4', textMsg('user', 'again'), '{}'],
            ['a5', 'u2', textMsg('assistant', 'done'), '{}'],
            ['a6', 'a5', textMsg('assistant', 'done'), '{}'],
            ['tool1', 'a6', toolMsg, '{}'],
            ['tool2', 'tool1', toolMsg, '{}'],
            ['cmp1', 'tool2', textMsg('assistant', 'summary'), JSON.stringify({ isCompactionIndicator: true })],
            ['cmp2', 'cmp1', textMsg('assistant', 'summary'), JSON.stringify({ isCompactionSummary: true })],
        ];
        rows.forEach(([id, p, msg, meta], idx) => {
            const ts = `2026-01-01T00:00:${String(idx + 1).padStart(2, '0')}.000Z`;
            ins.run(id, 't1', p, id, msg, ts, meta, ts, ts);
        });

        // Target copy a4 in block 1 -> keeps a1, removes a3 & a4, leaves block 2 & tool/compaction rows intact.
        expect(dedupeDuplicateRepliesInDb(sqlite, 't1', { messageId: 'a4' })).toEqual({ status: 200, removed: 2, kept: 10 });
        expect((raw.prepare('SELECT parent_id FROM chat_messages WHERE id = ?').get('u2') as { parent_id: string }).parent_id).toBe('a2');

        // Thread-wide cleanup now collapses a5/a6 only, never touching tool1/tool2 or cmp1/cmp2.
        expect(dedupeDuplicateRepliesInDb(sqlite, 't1')).toEqual({ status: 200, removed: 1, kept: 9 });
        // Second call is a clean no-op.
        expect(dedupeDuplicateRepliesInDb(sqlite, 't1')).toEqual({ status: 200, removed: 0, kept: 9 });

        expect(dedupeDuplicateRepliesInDb(sqlite, 'missing')).toEqual({ status: 404, error: 'Thread not found' });
        expect(dedupeDuplicateRepliesInDb(sqlite, 't1', { messageId: 'missing' })).toEqual({ status: 404, error: 'Message not found' });

        raw.prepare('UPDATE chat_threads SET is_generating = 1 WHERE id = ?').run('t1');
        expect(dedupeDuplicateRepliesInDb(sqlite, 't1')).toEqual({ status: 409, error: 'Thread is generating' });
        raw.close();
    });

    it('guards automated notices against 60s bursts and 3+ consecutive slow repeats', () => {
        const { raw, sqlite } = makeDb();
        const base = Date.parse('2026-01-01T02:20:00.000Z');
        raw.prepare('INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?)').run(
            't1',
            'Alma',
            JSON.stringify({ activePath: ['n1'] }),
            '2026-01-01T02:00:00.000Z',
            '2026-01-01T02:20:00.000Z'
        );
        const ins = raw.prepare(
            'INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?)'
        );
        ins.run('n1', 't1', null, 'n1', textMsg('assistant', 'PFW done'), '2026-01-01T02:20:00.000Z', '{}', '2026-01-01T02:20:00.000Z', '2026-01-01T02:20:00.000Z');

        // Within 60s -> coalesced.
        expect(findRecentDuplicateNoticeInDb(sqlite, 't1', '  PFW done  ', base + 15_000)).toBe('n1');
        // Different text -> allowed.
        expect(findRecentDuplicateNoticeInDb(sqlite, 't1', 'other', base + 15_000)).toBe(null);
        // Past 60s with only 1 copy -> allowed.
        expect(findRecentDuplicateNoticeInDb(sqlite, 't1', 'PFW done', base + 90_000)).toBe(null);

        // Add n2 and n3 (3 consecutive identical tail notices within 15m).
        ins.run('n2', 't1', 'n1', 'n2', textMsg('assistant', 'PFW done'), '2026-01-01T02:21:30.000Z', '{}', '2026-01-01T02:21:30.000Z', '2026-01-01T02:21:30.000Z');
        ins.run('n3', 't1', 'n2', 'n3', textMsg('assistant', 'PFW done'), '2026-01-01T02:23:00.000Z', '{}', '2026-01-01T02:23:00.000Z', '2026-01-01T02:23:00.000Z');
        raw.prepare('UPDATE chat_threads SET metadata = ? WHERE id = ?').run(JSON.stringify({ activePath: ['n1', 'n2', 'n3'] }), 't1');

        // Even past 60s (at +90s after n3), 4th consecutive repeat within 15m is suppressed!
        expect(findRecentDuplicateNoticeInDb(sqlite, 't1', 'PFW done', Date.parse('2026-01-01T02:24:30.000Z'))).toBe('n3');
        raw.close();
    });
});

describe('alma thread dedupe CLI', () => {
    let server: Server;
    let base: string;
    const requests: Array<{ url: string; method: string; body: unknown }> = [];
    let nextReply = { success: true, data: { removed: 1832, kept: 5 } };

    beforeAll(async () => {
        server = createServer(async (req, res) => {
            const chunks: Buffer[] = [];
            for await (const chunk of req) chunks.push(Buffer.from(chunk));
            const text = Buffer.concat(chunks).toString();
            requests.push({ url: req.url!, method: req.method!, body: text ? JSON.parse(text) : null });
            res.writeHead(200, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify(nextReply));
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });

    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });

    const cli = (...args: string[]) =>
        run(process.execPath, [path.resolve('bin/alma'), ...args], { env: { ...process.env, ALMA_API_URL: base } });

    it('supports alma thread dedupe <id> and alma dedupe <id> --message <msgId>', async () => {
        requests.length = 0;
        nextReply = { success: true, data: { removed: 1832, kept: 5 } };
        const { stdout } = await cli('thread', 'dedupe', 't-main');
        expect(requests).toEqual([{ url: '/api/threads/t-main/dedupe-replies', method: 'POST', body: {} }]);
        expect(stdout).toContain('Removed 1832 duplicate replies');

        requests.length = 0;
        nextReply = { success: true, data: { removed: 0, kept: 5 } };
        const r2 = await cli('dedupe', 't-main', '--message', 'm-123');
        expect(requests).toEqual([{ url: '/api/threads/t-main/dedupe-replies', method: 'POST', body: { messageId: 'm-123' } }]);
        expect(r2.stdout).toContain('No duplicate replies found');
    });
});
