import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import fs from 'fs';
import os from 'os';
import path from 'path';
import type { UIMessage } from 'ai';
import { DatabaseService } from '../database-sqlite';
/**
 * What must not stay in the thread archive: incognito
 * chats, a bot room's lanes, deleted chats. Go's twin is
 * server-go/internal/archiver/forget_test.go.
 *
 * Runs against the REAL DatabaseService (see vitest.native.config.ts).
 */

const current = vi.hoisted(() => ({ db: null as unknown }));
vi.mock('../database-sqlite', async original => {
    const mod = await original<typeof import('../database-sqlite')>();
    return { ...mod, databaseService: { getSqlite: () => (current.db as DatabaseService | null)?.getSqlite() ?? null } };
});
import { ThreadArchiver, buildThreadMarkdown, readArchiveHead } from './threadArchiver';

const uiMsg = (id: string, text: string): UIMessage => ({ id, role: 'user', parts: [{ type: 'text', text }] }) as UIMessage;

let db: DatabaseService;
let root: string;
let archiver: ThreadArchiver;
const dir = () => path.join(root, 'work', 'threads');
const names = (d = dir()) => (fs.existsSync(d) ? fs.readdirSync(d) : []).filter(n => n.endsWith('.md')).sort();
/** The titles that have an archive: a name is `<day>_<title>.md`. */
const titles = (d = dir()) => names(d).map(n => n.slice(11, -3));

beforeEach(async () => {
    root = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-archive-etest-'));
    db = new DatabaseService();
    (db as unknown as { dbPath: string }).dbPath = path.join(root, 'test.db');
    await db.initialize();
    current.db = db;
    archiver = new ThreadArchiver(path.join(root, 'work'), path.join(root, 'default'));
    archiver.start();
});

afterEach(() => {
    archiver.stop();
    vi.useRealTimers();
    current.db = null;
    fs.rmSync(root, { recursive: true, force: true });
});

let n = 0;
function chat(title: string, options?: { isIncognito?: boolean; metadata?: Record<string, unknown> }) {
    const thread = db.createThread(title);
    db.addMessage(thread.id, uiMsg(`m${++n}`, `secret of ${title}`), { appendToActivePath: true });
    if (options) db.updateThread(thread.id, options);
    return thread.id;
}
const lane = { botLane: { botId: 'b', roomThreadId: 'r' } };

/** An archive an earlier version wrote. */
function leftover(id: string, title: string, d = dir(), created = '2026-11-08T00:00:00.000Z') {
    fs.mkdirSync(d, { recursive: true });
    const row = { id, title, model: 'm', created_at: created, updated_at: created };
    fs.writeFileSync(
        path.join(d, `${created.slice(0, 10)}_${title.replace(/\s+/g, '_')}.md`),
        buildThreadMarkdown(row, 1, [{ role: 'user', created_at: created, text: 'old' }], s => s).join('\n')
    );
}

describe('thread archive', () => {
    it('leaves incognito chats and bot room lanes out of every pass', async () => {
        chat('open');
        chat('incognito', { isIncognito: true });
        chat('lane', { metadata: lane });
        await archiver.archiveUpdatedThreads();
        expect(titles()).toEqual(['open']);
        await archiver.archiveAllThreads();
        expect(titles()).toEqual(['open']);
    });

    it('writes neither at the end of a turn, and removes what was there', async () => {
        const hidden = chat('incognito', { isIncognito: true });
        const open = chat('open');
        leftover(hidden, 'before');
        vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
        archiver.archiveThread(hidden);
        archiver.archiveThread(open);
        vi.advanceTimersByTime(20_000);
        vi.useRealTimers();
        await vi.waitFor(() => expect(titles()).toEqual(['open']));
    });

    it('drops a chat that became incognito after it was archived', async () => {
        const id = chat('was open');
        await archiver.archiveUpdatedThreads();
        expect(titles()).toEqual(['was_open']);
        db.updateThread(id, { isIncognito: true });
        db.getSqlite()!
            .prepare('UPDATE chat_threads SET updated_at = ? WHERE id = ?')
            .run(new Date(Date.now() + 1000).toISOString(), id);
        await archiver.archiveUpdatedThreads();
        await vi.waitFor(() => expect(titles()).toEqual([]));
    });

    it('drops a deleted chat in both folders, and keeps a restored one and the user’s own files', async () => {
        const id = chat('gone');
        const back = chat('back');
        await archiver.archiveUpdatedThreads();
        leftover(id, 'older name');
        leftover(id, 'default', path.join(root, 'default', 'threads'));
        fs.writeFileSync(path.join(dir(), '2026-11-08_mine.md'), `---\nthreadId: ${id}\ntitle: "mine"\n---\nnotes\n`);
        db.deleteThread(id);
        db.deleteThread(back);
        db.restoreTrashedThread(back);
        await archiver.forget([id, back]);
        expect(titles()).toEqual(['mine', 'back']);
        expect(names(path.join(root, 'default', 'threads'))).toEqual([]);
    });

    it('does not write a chat deleted while its archive was being made', async () => {
        const id = chat('racing');
        const pass = archiver.archiveUpdatedThreads();
        db.deleteThread(id, { permanent: true });
        void archiver.forget([id]);
        await pass;
        await archiver.forget([id]);
        expect(titles()).toEqual([]);
    });

    it('clears what earlier versions left, but not a chat this database never had', async () => {
        const deleted = chat('deleted');
        const hidden = chat('hidden', { isIncognito: true });
        chat('kept');
        db.deleteThread(deleted);
        leftover(deleted, 'deleted');
        leftover(hidden, 'hidden');
        leftover('someone-elses', 'unknown');
        await archiver.archiveAllThreads();
        expect(titles()).toEqual(['unknown', 'kept']);
    });

    it('removes nothing when the database cannot be read', async () => {
        leftover('x', 'x');
        current.db = null;
        await (archiver as unknown as { sweep(): Promise<void> }).sweep();
        await archiver.archiveUpdatedThreads();
        expect(titles()).toEqual(['x']);
    });

    it('reads the front matter it writes, a title with line breaks included', async () => {
        const file = path.join(root, '2026-11-08_x.md');
        const row = { id: 'id1', title: 'a\n---\ncreatedAt b', model: '', created_at: '2026-11-08T00:00:00.000Z', updated_at: 'u' };
        fs.writeFileSync(file, buildThreadMarkdown(row, 0, [], s => s).join('\n'));
        expect(await readArchiveHead(file)).toBe('id1');
        fs.writeFileSync(file, buildThreadMarkdown({ ...row, title: 'é'.repeat(9000) }, 0, [], s => s).join('\n'));
        expect(await readArchiveHead(file)).toBe('id1');
        fs.renameSync(file, path.join(root, '2026-11-09_x.md'));
        expect(await readArchiveHead(path.join(root, '2026-11-09_x.md'))).toBeNull();
    });
});
