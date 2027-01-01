/**
 * Thread Archiver — exports chat threads as markdown files for grep-based memory search.
 *
 * Each thread becomes a .md file with YAML frontmatter (metadata) and conversation content.
 * Files are stored in the workspace's `threads/` directory.
 * The archiver runs periodically, exporting threads that have been updated since last archive.
 *
 * The files are plain text that `alma memory grep` reads into other chats'
 * turns, so incognito chats and a bot room's hidden lanes are never written,
 * and a chat that is deleted or switched to incognito loses its file at once.
 * Go's twin: server-go/internal/archiver/forget.go.
 */

import fs from 'node:fs';
import path from 'node:path';
import { databaseService } from '../database-sqlite';
import { notBotLaneSql } from '../bot-lane';

const ARCHIVE_INTERVAL_MS = 30 * 60 * 1000; // 30 minutes (fallback; real-time archiving happens on generation_completed)
// The first pass waits until the app has been up for a while: it used to run
// synchronously inside startup and was the largest main-process block of a
// cold launch (2.9 s of a 3.4 s stall on a 6.6k-thread profile).
const ARCHIVE_STARTUP_DELAY_MS = 2 * 60 * 1000;
// A thread is archived once its turns settle, not after every turn.
const ARCHIVE_THREAD_DEBOUNCE_MS = 20 * 1000;
// Rows read per synchronous step. Only the text parts leave SQLite (extracted
// with json_each), so a step costs about the same whatever the row sizes.
const MESSAGE_CHUNK = 64;

export type ThreadRow = { id: string; title: string; model: string; created_at: string; updated_at: string };

/** WHERE condition of a chat that has no archive: incognito, or a bot room's lane. */
const PRIVATE_SQL = `(COALESCE(is_incognito, 0) <> 0 OR NOT (${notBotLaneSql()}))`;
/** WHERE condition of the chats a pass writes. */
const KEPT_SQL = `title NOT LIKE '⏰ Cron:%' AND NOT ${PRIVATE_SQL}`;
/** Tables that keep a chat's id after its row is gone: proof that this database had it. */
const REMEMBERED_IN = ['thread_trash', 'agent_op_traces', 'thread_briefs', 'turn_contexts', 'usage_records', 'aux_usage_records'];

const yieldToLoop = () => new Promise<void>(resolve => setImmediate(resolve));

export class ThreadArchiver {
    private timer: ReturnType<typeof setInterval> | null = null;
    private startupTimer: ReturnType<typeof setTimeout> | null = null;
    private archiveDir: string;
    private lastArchiveTime: number = 0;
    private stateFile: string;
    private running: Promise<void> | null = null;
    private pendingThreads = new Map<string, ReturnType<typeof setTimeout>>();
    private stopped = false;
    /** One file change at a time: a delete is seen by a write, or its removal comes after it. */
    private files: Promise<unknown> = Promise.resolve();
    private gone = new Set<string>();
    private forgetting: Promise<void> | null = null;
    /** archiveDir, and the default workspace's when another was chosen after it had some. */
    private dirs: string[];

    constructor(workspacePath: string, defaultWorkspacePath?: string) {
        this.archiveDir = path.join(workspacePath, 'threads');
        this.dirs = [...new Set([this.archiveDir, ...(defaultWorkspacePath ? [path.join(defaultWorkspacePath, 'threads')] : [])])];
        this.stateFile = path.join(this.archiveDir, '.archive-state.json');
    }

    start(): void {
        this.stopped = false;
        // Ensure archive directory exists
        fs.mkdirSync(this.archiveDir, { recursive: true });

        // Load last archive time
        this.loadState();

        // Catch up once the app has settled, then periodically. A first run
        // (no state) has lastArchiveTime 0, so the same pass archives everything.
        this.startupTimer = setTimeout(() => {
            this.startupTimer = null;
            void this.archiveUpdatedThreads().then(() => this.exclusive(() => this.sweep()));
        }, ARCHIVE_STARTUP_DELAY_MS);
        this.startupTimer.unref?.();
        this.timer = setInterval(() => void this.archiveUpdatedThreads(), ARCHIVE_INTERVAL_MS);
        this.timer.unref?.();
        console.log('[ThreadArchiver] Started, archiving to', this.archiveDir);
    }

    stop(): void {
        this.stopped = true;
        if (this.timer) {
            clearInterval(this.timer);
            this.timer = null;
        }
        if (this.startupTimer) {
            clearTimeout(this.startupTimer);
            this.startupTimer = null;
        }
        for (const t of this.pendingThreads.values()) clearTimeout(t);
        this.pendingThreads.clear();
        console.log('[ThreadArchiver] Stopped');
    }

    /** One pass at a time; a second request while one runs waits for it. */
    private exclusive(work: () => Promise<void>): Promise<void> {
        const run = (this.running ?? Promise.resolve()).then(work, work);
        const tracked = run.finally(() => {
            if (this.running === tracked) this.running = null;
        });
        this.running = tracked;
        return tracked;
    }

    private withFiles<T>(work: () => Promise<T>): Promise<T> {
        const run = this.files.then(work, work);
        this.files = run.catch(() => undefined);
        return run;
    }

    /** What the database says about a chat now. Throws when it cannot say. */
    private stateOf(threadId: string): 'kept' | 'private' | 'gone' {
        const sqlite = databaseService.getSqlite();
        if (!sqlite) throw new Error('Database not initialized');
        const row = sqlite.prepare(`SELECT ${PRIVATE_SQL} AS hidden FROM chat_threads WHERE id = ?`).get(threadId) as { hidden: number } | undefined;
        if (!row) return 'gone';
        return row.hidden ? 'private' : 'kept';
    }

    /**
     * Removes the archives of chats that are gone or private; one that is
     * neither (restored meanwhile) keeps its file. Ids given while a removal
     * runs are taken together by the next.
     */
    forget(threadIds: string[]): Promise<void> {
        if (this.stopped) return Promise.resolve();
        for (const id of threadIds) {
            if (!id) continue;
            const pending = this.pendingThreads.get(id);
            if (pending) clearTimeout(pending);
            this.pendingThreads.delete(id);
            this.gone.add(id);
        }
        this.forgetting ??= (async () => {
            await yieldToLoop(); // a batch delete calls once per chat
            while (this.gone.size > 0) {
                const ids = this.gone;
                this.gone = new Set();
                await this.withFiles(() => this.removeArchives(ids));
            }
        })()
            .catch(err => console.error('[ThreadArchiver] Could not remove archives:', err))
            .finally(() => {
                this.forgetting = null;
            });
        return this.forgetting;
    }

    private async removeArchives(ids: Set<string>): Promise<void> {
        for (const id of ids) {
            try {
                if (this.stateOf(id) === 'kept') ids.delete(id);
            } catch (err) {
                console.error(`[ThreadArchiver] Could not look up thread ${id}, its archive goes as asked:`, err);
            }
        }
        if (ids.size === 0) return;
        let removed = 0;
        for (const dir of this.dirs) {
            for await (const { file, threadId } of eachArchive(dir)) {
                if (ids.has(threadId) && (await removeArchive(file, threadId))) removed++;
            }
        }
        if (removed > 0) console.log(`[ThreadArchiver] Removed ${removed} archive(s) of deleted or private chats`);
    }

    /**
     * Clears what earlier versions left: the archives of private chats, and
     * of deleted ones this database remembers. A chat it has never heard of
     * may be another computer's (a shared folder) or an older database's, and
     * its archive all that is left of it, so that one stays.
     */
    private async sweep(): Promise<void> {
        let removed = 0;
        let left = 0;
        try {
            for (const dir of this.dirs) {
                for await (const { file, threadId } of eachArchive(dir)) {
                    if (this.stopped) return;
                    await this.withFiles(async () => {
                        const state = this.stateOf(threadId);
                        if (state === 'kept') return;
                        // Written over since: another chat of the same day and title.
                        if ((await readArchiveHead(file)) !== threadId) return;
                        if ((state === 'private' || this.remembers(threadId)) && (await removeArchive(file, threadId))) removed++;
                        else left++;
                    });
                }
            }
        } catch (err) {
            console.error('[ThreadArchiver] Sweep stopped:', err);
        }
        if (removed + left > 0) console.log(`[ThreadArchiver] Archives of deleted or private chats: ${removed} removed, ${left} left`);
    }

    private remembers(threadId: string): boolean {
        const sqlite = databaseService.getSqlite();
        return REMEMBERED_IN.some(table => {
            try {
                return !!sqlite?.prepare(`SELECT 1 FROM ${table} WHERE thread_id = ? LIMIT 1`).get(threadId);
            } catch {
                return false; // no such table in this database
            }
        });
    }

    /**
     * Archive all threads that have been updated since last archive.
     */
    archiveUpdatedThreads(): Promise<void> {
        return this.exclusive(async () => {
            try {
                const sqlite = databaseService.getSqlite();
                if (!sqlite) return;

                // The watermark is taken BEFORE the query: a thread updated
                // while this (yielding) pass runs is picked up by the next one.
                const passStartedAt = Date.now();
                const lastArchiveISO = new Date(this.lastArchiveTime).toISOString();

                // Made private since by a write nothing was broadcast about.
                const hidden = sqlite.prepare(`SELECT id FROM chat_threads WHERE updated_at > ? AND ${PRIVATE_SQL}`).all(lastArchiveISO) as Array<{
                    id: string;
                }>;
                if (hidden.length > 0) void this.forget(hidden.map(t => t.id));

                // Get threads updated since last archive
                const threads = sqlite
                    .prepare(
                        `SELECT id, title, model, created_at, updated_at
                         FROM chat_threads
                         WHERE updated_at > ? AND ${KEPT_SQL}
                         ORDER BY updated_at ASC`
                    )
                    .all(lastArchiveISO) as ThreadRow[];

                const archived = await this.archiveList(threads);
                if (this.stopped) return;

                this.lastArchiveTime = passStartedAt;
                await this.saveState();

                if (archived > 0) {
                    console.log(`[ThreadArchiver] Archived ${archived} thread(s) in ${Date.now() - passStartedAt}ms`);
                }
            } catch (err) {
                console.error('[ThreadArchiver] Archive cycle failed:', err);
            }
        });
    }

    /**
     * Force archive all threads (for initial setup or rebuild).
     */
    archiveAllThreads(): Promise<void> {
        return this.exclusive(async () => {
            try {
                const sqlite = databaseService.getSqlite();
                if (!sqlite) return;

                const passStartedAt = Date.now();
                const threads = sqlite
                    .prepare(
                        `SELECT id, title, model, created_at, updated_at
                         FROM chat_threads
                         WHERE ${KEPT_SQL}
                         ORDER BY created_at ASC`
                    )
                    .all() as ThreadRow[];

                const archived = await this.archiveList(threads);
                if (this.stopped) return;

                this.lastArchiveTime = passStartedAt;
                await this.saveState();
                console.log(`[ThreadArchiver] Full archive complete: ${archived} thread(s) in ${Date.now() - passStartedAt}ms`);
                await this.sweep();
            } catch (err) {
                console.error('[ThreadArchiver] Full archive failed:', err);
            }
        });
    }

    private async archiveList(threads: ThreadRow[]): Promise<number> {
        let archived = 0;
        for (const thread of threads) {
            if (this.stopped) break;
            try {
                if (await this.archiveThreadInternal(thread)) archived++;
            } catch (err) {
                console.error(`[ThreadArchiver] Failed to archive thread ${thread.id}:`, err);
            }
            await yieldToLoop();
        }
        return archived;
    }

    /**
     * Archive a single thread by ID (called after generation completes).
     * Debounced per thread, so a busy chat is written once its turns settle.
     */
    archiveThread(threadId: string): void {
        if (this.stopped) return;
        const existing = this.pendingThreads.get(threadId);
        if (existing) clearTimeout(existing);
        const timer = setTimeout(() => {
            this.pendingThreads.delete(threadId);
            void this.exclusive(async () => {
                try {
                    const sqlite = databaseService.getSqlite();
                    if (!sqlite) return;
                    const thread = sqlite.prepare('SELECT id, title, model, created_at, updated_at FROM chat_threads WHERE id = ?').get(threadId) as
                        | ThreadRow
                        | undefined;
                    if (!thread || this.stateOf(threadId) !== 'kept') {
                        void this.forget([threadId]); // private or deleted: nothing, or what it was before
                        return;
                    }
                    if (thread.title?.startsWith('⏰ Cron:')) return;
                    await this.archiveThreadInternal(thread);
                } catch (err) {
                    console.error(`[ThreadArchiver] Failed to archive thread ${threadId}:`, err);
                }
            });
        }, ARCHIVE_THREAD_DEBOUNCE_MS);
        timer.unref?.();
        this.pendingThreads.set(threadId, timer);
    }

    /**
     * Writes one thread's markdown. Never loads whole message rows into JS:
     * the order is read first (row ids only), then the text parts are pulled
     * out by SQLite in chunks, with a yield to the event loop between chunks
     * — a 19 MB Discord thread used to be one multi-second synchronous step.
     */
    private async archiveThreadInternal(thread: ThreadRow): Promise<boolean> {
        const sqlite = databaseService.getSqlite();
        if (!sqlite) return false;

        const order = sqlite.prepare(`SELECT rowid AS rid FROM chat_messages WHERE thread_id = ? ORDER BY created_at ASC, rowid ASC`).all(thread.id) as Array<{
            rid: number;
        }>;
        if (order.length === 0) return false;

        const textOf = new Map<number, { role: string | null; created_at: string; text: string | null }>();
        for (let i = 0; i < order.length; i += MESSAGE_CHUNK) {
            if (this.stopped) return false;
            const ids = order.slice(i, i + MESSAGE_CHUNK).map(r => r.rid);
            const rows = sqlite
                .prepare(
                    `SELECT rowid AS rid, created_at,
                            CASE WHEN json_valid(message) THEN json_extract(message, '$.role') END AS role,
                            CASE WHEN json_valid(message) THEN (
                                SELECT group_concat(json_extract(p.value, '$.text'), char(10))
                                FROM json_each(message, '$.parts') p
                                WHERE json_extract(p.value, '$.type') = 'text'
                                  AND trim(coalesce(json_extract(p.value, '$.text'), '')) <> ''
                            ) END AS text
                     FROM chat_messages WHERE rowid IN (${ids.map(() => '?').join(',')})`
                )
                .all(...ids) as Array<{ rid: number; created_at: string; role: string | null; text: string | null }>;
            for (const row of rows) textOf.set(row.rid, row);
            await yieldToLoop();
        }

        const lines = buildThreadMarkdown(
            thread,
            order.length,
            order.map(({ rid }) => textOf.get(rid)).filter((r): r is NonNullable<typeof r> => !!r),
            iso => this.formatTime(iso)
        );

        // Generate filename: date_title.md
        const safeTitle = safeThreadTitle(thread.title);
        const date = thread.created_at.substring(0, 10); // YYYY-MM-DD
        const slug = safeTitle.substring(0, 60).trim().replace(/\s+/g, '_');
        const filename = `${date}_${slug}.md`;
        const filepath = path.join(this.archiveDir, filename);

        return this.withFiles(async () => {
            if (this.stateOf(thread.id) !== 'kept') return false; // deleted or made private since it was read
            await fs.promises.writeFile(filepath, lines.join('\n'), 'utf-8');
            await dropStaleArchives(this.archiveDir, filename, thread.id, date);
            return true;
        });
    }

    private formatTime(isoString: string): string {
        try {
            const d = new Date(isoString);
            return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
        } catch {
            return isoString;
        }
    }

    private loadState(): void {
        try {
            if (fs.existsSync(this.stateFile)) {
                const data = JSON.parse(fs.readFileSync(this.stateFile, 'utf-8'));
                this.lastArchiveTime = data.lastArchiveTime || 0;
            }
        } catch {
            this.lastArchiveTime = 0;
        }
    }

    private async saveState(): Promise<void> {
        try {
            await fs.promises.writeFile(this.stateFile, JSON.stringify({ lastArchiveTime: this.lastArchiveTime }), 'utf-8');
        } catch {
            // ignore
        }
    }
}

function safeThreadTitle(title: string | null | undefined): string {
    return (title || 'Untitled').replace(/[/\\:*?"<>|]/g, '_');
}

/** The markdown of one thread: YAML frontmatter, then one section per message with text. */
export function buildThreadMarkdown(
    thread: ThreadRow,
    messageCount: number,
    messages: Array<{ role: string | null; created_at: string; text: string | null }>,
    formatTime: (iso: string) => string
): string[] {
    const lines: string[] = [];

    // YAML frontmatter
    const safeTitle = safeThreadTitle(thread.title);
    lines.push('---');
    lines.push(`threadId: ${thread.id}`);
    lines.push(`title: "${safeTitle.replace(/"/g, '\\"')}"`);
    lines.push(`createdAt: ${thread.created_at}`);
    lines.push(`updatedAt: ${thread.updated_at}`);
    lines.push(`model: ${thread.model || 'unknown'}`);
    lines.push(`messageCount: ${messageCount}`);
    lines.push('---');
    lines.push('');

    for (const row of messages) {
        if (!row.text) continue;
        const role = row.role === 'user' ? 'User' : row.role === 'assistant' ? 'Assistant' : row.role;
        // Strip system prefixes from user messages (Telegram metadata etc.)
        const cleanText = row.text.replace(/^\[System:.*?\]\s*/s, '').trim();
        if (!cleanText) continue;

        lines.push(`## ${role} (${formatTime(row.created_at)})`);
        lines.push('');
        lines.push(cleanText);
        lines.push('');
    }
    return lines;
}

/** Front matter is read up to here: a title is a line of it, whole. */
const HEAD_LIMIT = 256 * 1024;

/**
 * The thread id of an archive, or null for a file buildThreadMarkdown did not
 * write: the folder can be the user's own, with Markdown of theirs in it. All
 * of the front matter has to be there, in its order, and the name has to start
 * with the created day. A title can have line breaks of its own.
 */
export async function readArchiveHead(file: string): Promise<string | null> {
    let text: string;
    try {
        const fh = await fs.promises.open(file, 'r');
        try {
            const first = Buffer.alloc(4096);
            let { bytesRead } = await fh.read(first, 0, first.length, 0);
            text = first.toString('utf-8', 0, bytesRead);
            if (!text.startsWith('---\nthreadId: ')) return null;
            if (!text.includes('\n---\n') && bytesRead === first.length) {
                const all = Buffer.alloc(HEAD_LIMIT);
                ({ bytesRead } = await fh.read(all, 0, all.length, 0));
                text = all.toString('utf-8', 0, bytesRead);
            }
        } finally {
            await fh.close();
        }
    } catch {
        return null;
    }
    const m = /^---\nthreadId: (.+)\ntitle: "[^]*?\ncreatedAt: (.+)\nupdatedAt: .*\nmodel: .*\nmessageCount: .*\n---\n/.exec(text);
    if (!m || !path.basename(file).startsWith(`${m[2].substring(0, 10)}_`)) return null;
    return m[1];
}

async function* eachArchive(dir: string): AsyncGenerator<{ file: string; threadId: string }> {
    let entries: fs.Dirent[];
    try {
        entries = await fs.promises.readdir(dir, { withFileTypes: true });
    } catch {
        return;
    }
    for (const entry of entries) {
        if (!entry.isFile() || !entry.name.endsWith('.md')) continue;
        const file = path.join(dir, entry.name);
        const threadId = await readArchiveHead(file);
        if (threadId) yield { file, threadId };
    }
}

async function removeArchive(file: string, threadId: string): Promise<boolean> {
    try {
        await fs.promises.unlink(file);
        return true;
    } catch (err) {
        console.error(`[ThreadArchiver] Could not remove the archive of thread ${threadId}:`, err);
        return false;
    }
}

/**
 * Removes a thread's archives under an earlier title: the file is named by
 * the title, so a renamed thread left its old file beside the new one, a
 * second archive of the same thread (Discord: Freedom). Only the same
 * created day's files can be the thread's; each is the thread's when its
 * front matter names its id.
 */
export async function dropStaleArchives(dir: string, keep: string, threadId: string, date: string): Promise<void> {
    let names: string[];
    try {
        names = await fs.promises.readdir(dir);
    } catch {
        return;
    }
    const want = Buffer.from(`---\nthreadId: ${threadId}\n`, 'utf-8');
    for (const name of names) {
        if (name === keep || !name.startsWith(`${date}_`) || !name.endsWith('.md')) continue;
        const file = path.join(dir, name);
        try {
            const fh = await fs.promises.open(file, 'r');
            const head = Buffer.alloc(want.length);
            let n = 0;
            try {
                n = (await fh.read(head, 0, want.length, 0)).bytesRead;
            } finally {
                await fh.close();
            }
            if (n === want.length && head.equals(want)) await fs.promises.unlink(file);
        } catch {
            // gone already, or not ours to read
        }
    }
}
