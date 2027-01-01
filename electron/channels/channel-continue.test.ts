import { createRequire } from 'module';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// node:sqlite (Node 22+) stands in for better-sqlite3, which is built for Electron.
type Db = { exec(sql: string): void; prepare(sql: string): { run(...p: unknown[]): unknown; get(...p: unknown[]): unknown; all(...p: unknown[]): unknown[] } };
const { DatabaseSync } = createRequire(import.meta.url)('node:sqlite') as { DatabaseSync: new (path: string) => Db };

const state = vi.hoisted(() => ({ db: null as unknown, n: 0 }));
vi.mock('../database-sqlite', () => ({
    databaseService: {
        getSqlite: () => state.db,
        generateId: () => `id${++state.n}`,
    },
}));

import { isAttachedThread, lastExchangeGist, recentDesktopThreads, runContinueCommand, sourceIsPlatform } from './channel-continue';

function fresh(): Db {
    const db = new DatabaseSync(':memory:');
    db.exec(`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL, metadata TEXT DEFAULT '{}', prompt_app_id TEXT,
                 is_incognito INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
             CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, message TEXT NOT NULL, parent_tool_call_id TEXT, created_at TEXT NOT NULL);
             CREATE TABLE channel_mappings (id TEXT PRIMARY KEY, platform TEXT NOT NULL, external_chat_id TEXT NOT NULL, external_user_id TEXT NOT NULL,
                 thread_id TEXT NOT NULL, is_active INTEGER DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
                 attached INTEGER NOT NULL DEFAULT 0);`);
    state.db = db;
    return db;
}

function thread(db: Db, id: string, title: string, updated: string, meta = '{}', incognito = 0) {
    db.prepare("INSERT INTO chat_threads (id, title, metadata, is_incognito, created_at, updated_at) VALUES (?, ?, ?, ?, 'c', ?)").run(id, title, meta, incognito, updated);
}
function message(db: Db, threadId: string, id: string, created: string, role: string, text: string) {
    db.prepare('INSERT INTO chat_messages (id, thread_id, message, created_at) VALUES (?, ?, ?, ?)').run(
        id,
        threadId,
        JSON.stringify({ role, parts: [{ type: 'text', text }] }),
        created
    );
}

// Two desktop threads (d1 newer), a Telegram chat's own thread, a cron run, an archived, an empty and an incognito one.
function seed(): Db {
    const db = fresh();
    thread(db, 'd1', 'Trip plan', '2026-12-19T10:00:00.000Z');
    message(db, 'd1', 'd1-u', '2026-12-19T09:00:00.000Z', 'user', 'Plan a trip to Kyoto');
    message(db, 'd1', 'd1-a', '2026-12-19T09:01:00.000Z', 'assistant', '## Day one\n**Fushimi Inari** at dawn');
    thread(db, 'd2', '', '2026-12-18T10:00:00.000Z');
    message(db, 'd2', 'd2-u', '2026-12-18T09:00:00.000Z', 'user', 'hello there');
    thread(db, 'lane', 'Room lane', '2026-12-19T14:30:00.000Z', '{"botLane":{"botId":"alma","roomThreadId":"d1"}}');
    message(db, 'lane', 'lane-u', '2026-12-19T14:30:00.000Z', 'user', 'x');
    thread(db, 'tg', 'Telegram: me', '2026-12-19T12:00:00.000Z');
    message(db, 'tg', 'tg-u', '2026-12-19T12:00:00.000Z', 'user', 'hi');
    db.prepare("INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, created_at, updated_at) VALUES ('m', 'telegram', '42', '42', 'tg', 1, 'c', 'u')").run();
    thread(db, 'cron', '⏰ Cron: daily', '2026-12-19T13:00:00.000Z');
    message(db, 'cron', 'cron-u', '2026-12-19T13:00:00.000Z', 'user', 'x');
    thread(db, 'arch', 'Old', '2026-12-19T14:00:00.000Z', '{"gtdStatus":"archived"}');
    message(db, 'arch', 'arch-u', '2026-12-19T14:00:00.000Z', 'user', 'x');
    thread(db, 'empty', 'Empty', '2026-12-19T15:00:00.000Z');
    thread(db, 'incog', 'Secret', '2026-12-19T16:00:00.000Z', '{}', 1);
    message(db, 'incog', 'incog-u', '2026-12-19T16:00:00.000Z', 'user', 'x');
    return db;
}

const active = (db: Db, platform: string, chat: string, user: string) =>
    db
        .prepare('SELECT thread_id AS threadId, attached FROM channel_mappings WHERE platform = ? AND external_chat_id = ? AND external_user_id = ? AND is_active = 1')
        .all(platform, chat, user);

beforeEach(() => {
    state.n = 0;
});

describe('/continue', () => {
    it('attaches the chat to the most recently active desktop thread, which stays a desktop thread', () => {
        const db = seed();
        expect(runContinueCommand('zh', 'telegram', '42', '42', '', false)).toBe('✅ 已接上桌面对话: "Trip plan"\n上次：Day one\n换一个：/continue list');
        expect(active(db, 'telegram', '42', '42')).toEqual([{ threadId: 'd1', attached: 1 }]);
        expect(recentDesktopThreads('telegram', '42', '42')).toEqual([
            { id: 'd1', title: 'Trip plan', current: true },
            { id: 'd2', title: '', current: false },
        ]);
        expect(isAttachedThread('d1')).toBe(true);
        expect(isAttachedThread('tg')).toBe(false);
    });

    it('picks by number, lists on anything else, and reuses a row when re-attaching', () => {
        const db = seed();
        expect(runContinueCommand('en', 'discord', 'dm', 'u1', '2', false)).toBe('✅ Continuing "Untitled" from the Alma app.\nLast: hello there');
        expect(active(db, 'discord', 'dm', 'u1')).toEqual([{ threadId: 'd2', attached: 1 }]);
        for (const arg of ['list', '9', '0', '1.5', '-1']) {
            expect(runContinueCommand('en', 'discord', 'dm', 'u1', arg, false)).toBe(
                'Recent conversations in the Alma app:\n\n1. Trip plan\n2. Untitled ✅\n\nSend /continue <number> to pick one.'
            );
        }
        runContinueCommand('en', 'discord', 'dm', 'u1', '1', false);
        runContinueCommand('en', 'discord', 'dm', 'u1', '2', false);
        expect(db.prepare("SELECT COUNT(*) AS n FROM channel_mappings WHERE platform = 'discord'").get()).toEqual({ n: 2 });
        expect(runContinueCommand('zh', 'weixin', 'o1', 'o1', 'x', false)).toBe('Alma 桌面上最近的对话：\n\n1. Trip plan\n2. Untitled\n\n发送 /continue <序号> 接着聊。');
    });

    it('refuses groups and says so when there is nothing to continue', () => {
        const db = fresh();
        expect(runContinueCommand('zh', 'feishu', 'oc_1', 'group', '', true)).toContain('私聊');
        expect(runContinueCommand('en', 'discord', 'c', 'group', '', true)).toContain('direct message');
        expect(runContinueCommand('zh', 'weixin', 'o1', 'o1', '', false)).toBe('Alma 桌面上还没有可以接着聊的对话。');
        expect(runContinueCommand('en', 'discord', 'dm', 'u', '', false)).toBe('No conversations in the Alma app to continue yet.');
        expect(db.prepare('SELECT COUNT(*) AS n FROM channel_mappings').get()).toEqual({ n: 0 });
    });

    it('opens the desktop conversations only for the owner', () => {
        const db = seed(); // 42 wrote to the bot first
        const ask = (user: string, who?: Parameters<typeof runContinueCommand>[6]) => runContinueCommand('zh', 'telegram', user, user, 'list', false, who);
        expect(ask('7', { owner: '7' })).toContain('Trip plan');
        expect(ask('42', { owner: '7' })).toBe('/continue 会打开主人在 Alma 桌面上的对话，只有主人能用。');
        expect(ask('42', { owner: '7', listed: true })).not.toContain('Trip plan');
        // The owner was never named: a listed person, else whoever wrote first.
        expect(ask('9', { listed: true })).toContain('Trip plan');
        expect(ask('42')).toContain('Trip plan');
        expect(ask('9', { key: 'telegram_id' })).toContain('telegram_id: "9"');
        expect(ask('9')).not.toContain('Trip plan');
        db.prepare("UPDATE channel_mappings SET external_user_id = 'group'").run();
        expect(ask('9')).toContain('Trip plan');
    });

    it('takes the gist from the last assistant text, else the last user message, clamped', () => {
        const db = fresh();
        thread(db, 't', 'T', 'u');
        message(db, 't', 'u1', '1', 'user', '> quoted question');
        expect(lastExchangeGist('t')).toBe('quoted question');
        message(db, 't', 'a1', '2', 'assistant', '长'.repeat(150));
        expect(lastExchangeGist('t')).toBe('长'.repeat(100) + '…');
    });

    it('matches a turn source to its bot', () => {
        expect(sourceIsPlatform('telegram-group', 'telegram')).toBe(true);
        expect(sourceIsPlatform('lark', 'feishu')).toBe(true);
        expect(sourceIsPlatform('discord', 'discord')).toBe(true);
        expect(sourceIsPlatform(undefined, 'weixin')).toBe(false);
        expect(sourceIsPlatform('desktop', 'telegram')).toBe(false);
    });
});
