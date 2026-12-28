/**
 * Past sessions: Claude Code and Codex sessions on disk for a herdr
 * workspace's folder that no tab holds now. They show on the archived list,
 * so a session begun in a terminal, or closed without Archive, opens again
 * in its own workspace instead of a new project and a new chat (Discord:
 * YaCo).
 *
 * Claude keeps a session as `<config>/projects/<folder, every character but
 * letters and digits as '-'>/<id>.jsonl` (only those a person began in a
 * terminal: parseClaudeSessionHead); Codex keeps its threads, with
 * their folder, in the newest `state_N.sqlite` of its home.
 */
import Database from 'better-sqlite3';
import fs from 'fs';
import path from 'path';
import type { ArchivedChat } from './archive';

export interface PastFolder {
    workspace_id: string;
    workspace: string;
    folder: string;
}

/** How many past sessions a folder lists, newest first, and how old they may be. */
export const PAST_PER_FOLDER = 20;
export const PAST_MAX_AGE_MS = 60 * 24 * 60 * 60 * 1000;

const PREFIX = 'past:';

export function pastId(agent: string, session: string): string {
    return `${PREFIX}${agent}:${session}`;
}

export function isPastId(id: string): boolean {
    return id.startsWith(PREFIX);
}

/** Claude's folder name for a project: every character but letters and digits becomes '-'. */
export function claudeProjectDir(folder: string): string {
    return folder.replace(/[^a-zA-Z0-9]/g, '-');
}

function oneLine(s: string, max = 120): string {
    const t = s.replace(/\s+/g, ' ').trim();
    return t.length > max ? `${t.slice(0, max - 1)}…` : t;
}

/** The text of a user line of a Claude session, or null for a tool result, a command or a note meant for the model. */
function claudeUserText(o: Record<string, unknown>): string | null {
    if (o.type !== 'user' || o.isMeta || o.isSidechain) return null;
    const content = (o.message as { content?: unknown } | undefined)?.content;
    let text = '';
    if (typeof content === 'string') text = content;
    else if (Array.isArray(content)) {
        for (const part of content) {
            const p = part as { type?: string; text?: unknown };
            if (p?.type === 'tool_result') return null;
            if (p?.type === 'text' && typeof p.text === 'string') text += `${p.text} `;
        }
    }
    text = text.replace(/\[Image #\d+\]/g, '').trim();
    if (!text || text.startsWith('<')) return null;
    return text;
}

/**
 * What a Claude session was about: the title it was given (/rename, or the
 * one Claude made), else its first ask. Null when it has no ask at all, or
 * when a program ran it rather than a person in a terminal: `claude -p`
 * (entrypoint sdk-cli) or the Agent SDK (sdk-ts, sdk-py), which is how
 * Alma's own Claude Code (ACP) chats, their compaction and recaps, run.
 * Those are nobody's herdr chat, and they open again as a blank terminal
 * at best (Discord: xiaoyumuxi).
 */
export function parseClaudeSessionHead(text: string): { title: string; ask: string } | null {
    if (/^sdk-/.test(/"entrypoint":"([^"]*)"/.exec(text)?.[1] ?? '')) return null;
    let ask = '';
    let title = '';
    for (const line of text.split('\n')) {
        if (!line.startsWith('{')) continue;
        let o: Record<string, unknown>;
        try {
            o = JSON.parse(line) as Record<string, unknown>;
        } catch {
            // Cut off by the read (an ask with a pasted image runs to megabytes): its text comes before the image.
            if (!ask && /"type":"user"/.test(line) && !/"isMeta":true|"tool_result"/.test(line)) {
                const m = /"text":("(?:[^"\\]|\\.)*")/.exec(line);
                try {
                    const t = m ? (JSON.parse(m[1]) as string).replace(/\[Image #\d+\]/g, '').trim() : '';
                    if (t && !t.startsWith('<')) ask = t;
                } catch {
                    /* not even that */
                }
            }
            continue;
        }
        if (o.type === 'custom-title' && typeof o.customTitle === 'string') title = o.customTitle;
        else if (o.type === 'summary' && typeof o.summary === 'string' && !title) title = o.summary;
        else if (!ask) ask = claudeUserText(o) ?? '';
    }
    if (!ask) return null;
    return { title: oneLine(title || ask), ask: oneLine(ask) };
}

function readHead(file: string, bytes: number): string {
    const fd = fs.openSync(file, 'r');
    try {
        const buf = Buffer.alloc(bytes);
        const n = fs.readSync(fd, buf, 0, bytes, 0);
        return buf.subarray(0, n).toString('utf8');
    } finally {
        fs.closeSync(fd);
    }
}

export interface PastSession {
    agent: 'claude' | 'codex' | 'agy';
    session: string;
    title: string;
    updated: number;
}

/** What each session file's head said, by its path, while its mtime holds. */
const heads = new Map<string, { mtime: number; head: ReturnType<typeof parseClaudeSessionHead> }>();

/** A folder's Claude sessions, newest first. */
export function claudePastSessions(configDirs: string[], folder: string, now = Date.now(), limit = PAST_PER_FOLDER): PastSession[] {
    const files: { file: string; id: string; mtime: number }[] = [];
    for (const dir of configDirs) {
        const proj = path.join(dir, 'projects', claudeProjectDir(folder));
        let names: string[];
        try {
            names = fs.readdirSync(proj);
        } catch {
            continue;
        }
        for (const n of names) {
            if (!n.endsWith('.jsonl')) continue;
            const file = path.join(proj, n);
            try {
                const st = fs.statSync(file);
                if (!st.isFile() || now - st.mtimeMs > PAST_MAX_AGE_MS) continue;
                files.push({ file, id: n.slice(0, -6), mtime: st.mtimeMs });
            } catch {
                /* gone */
            }
        }
    }
    files.sort((a, b) => b.mtime - a.mtime);
    const out: PastSession[] = [];
    const seen = new Set<string>();
    for (const f of files) {
        if (out.length >= limit) break;
        if (seen.has(f.id)) continue;
        seen.add(f.id);
        let head = heads.get(f.file)?.mtime === f.mtime ? heads.get(f.file)!.head : undefined;
        if (head === undefined) {
            try {
                head = parseClaudeSessionHead(readHead(f.file, 64 * 1024));
            } catch {
                continue;
            }
            if (heads.size > 5_000) heads.clear();
            heads.set(f.file, { mtime: f.mtime, head });
        }
        if (!head) continue;
        out.push({ agent: 'claude', session: f.id, title: head.title, updated: Math.round(f.mtime) });
    }
    return out;
}

/** The newest state_N.sqlite in a Codex home. */
function codexStateDb(home: string): string | null {
    try {
        const n = fs
            .readdirSync(home)
            .filter(x => /^state_\d+\.sqlite$/.test(x))
            .sort((a, b) => Number(b.slice(6, -7)) - Number(a.slice(6, -7)))[0];
        return n ? path.join(home, n) : null;
    } catch {
        return null;
    }
}

/** Codex can store a Windows cwd with an extended path prefix. Query both spellings and group them under the workspace's own path. */
function codexFoldersByCwd(folders: string[]): Map<string, string> {
    const byCwd = new Map<string, string>();
    for (const folder of folders) {
        if (/^[A-Za-z]:\\/.test(folder)) byCwd.set('\\\\?\\' + folder, folder);
        else if (folder.startsWith('\\\\') && !folder.startsWith('\\\\?\\') && !folder.startsWith('\\\\.\\')) {
            byCwd.set('\\\\?\\UNC\\' + folder.slice(2), folder);
        }
    }
    // An exact match wins if both spellings are workspaces.
    for (const folder of folders) byCwd.set(folder, folder);
    return byCwd;
}

/** The Codex threads of these folders, newest first, by folder. */
export function codexPastSessions(homes: string[], folders: string[], now = Date.now(), limit = PAST_PER_FOLDER): Map<string, PastSession[]> {
    const out = new Map<string, PastSession[]>();
    if (!folders.length) return out;
    const byCwd = codexFoldersByCwd(folders);
    const cwds = [...byCwd.keys()];
    const seen = new Set<string>();
    for (const home of homes) {
        const file = codexStateDb(home);
        if (!file) continue;
        let db: Database.Database | null = null;
        try {
            db = new Database(file, { readonly: true, fileMustExist: true });
            const cols = new Set((db.prepare('PRAGMA table_info(threads)').all() as { name: string }[]).map(c => c.name));
            const col = (name: string) => (cols.has(name) ? name : 'NULL');
            const updated = cols.has('updated_at_ms') ? 'COALESCE(updated_at_ms, updated_at * 1000)' : 'updated_at * 1000';
            // A side thread (a sub-agent's, a review's: codex-session.ts isSideThread)
            // is part of another chat; `codex exec` runs are nobody's chat.
            const side = cols.has('thread_source') ? "AND (thread_source IS NULL OR thread_source NOT IN ('subagent', 'guardian_review', 'memory_consolidation'))" : '';
            const own = cols.has('source') ? `${side} AND (source IS NULL OR (source NOT LIKE '{%' AND source <> 'exec'))` : side;
            const rows = db
                .prepare(
                    `SELECT id, cwd, ${col('name')} AS name, ${col('title')} AS title, ${col('first_user_message')} AS ask, ${updated} AS updated
                     FROM threads WHERE archived = 0 ${own} AND cwd IN (${cwds.map(() => '?').join(',')}) AND ${updated} >= ?
                     ORDER BY ${updated} DESC`
                )
                .all(...cwds, now - PAST_MAX_AGE_MS) as {
                id: string;
                cwd: string;
                name: string | null;
                title: string | null;
                ask: string | null;
                updated: number;
            }[];
            for (const r of rows) {
                if (seen.has(r.id)) continue;
                seen.add(r.id);
                const folder = byCwd.get(r.cwd) ?? r.cwd;
                const list = out.get(folder) ?? [];
                if (list.length >= limit) continue;
                const title = oneLine(r.name || r.title || r.ask || '');
                if (!title) continue;
                list.push({ agent: 'codex', session: r.id, title, updated: Math.round(r.updated) });
                out.set(folder, list);
            }
        } catch {
            /* this home can't be read */
        } finally {
            db?.close();
        }
    }
    return out;
}

/** The first of a conversation's workspace URIs that is one of these folders (null when none is). */
function agyFolderOf(uris: string, folders: Set<string>): string | null {
    let list: unknown;
    try {
        list = JSON.parse(uris);
    } catch {
        return null;
    }
    if (!Array.isArray(list)) return null;
    for (const u of list) {
        if (typeof u !== 'string') continue;
        try {
            const url = new URL(u);
            if (url.protocol !== 'file:') continue;
            // file:///C:/x is C:\x on Windows.
            const f = path.resolve(decodeURIComponent(url.pathname).replace(/^\/([A-Za-z]:)/, '$1'));
            if (folders.has(f)) return f;
        } catch {
            /* not a URL */
        }
    }
    return null;
}

/**
 * agy's conversations of these folders, newest first, by folder: Antigravity
 * keeps a summary of each, with the folders it ran in, in
 * conversation_summaries.db under its data folder (Discord: Cerk). A
 * sub-agent's conversation is part of another one and is left out.
 */
export function agyPastSessions(dirs: string[], folders: string[], now = Date.now(), limit = PAST_PER_FOLDER): Map<string, PastSession[]> {
    const out = new Map<string, PastSession[]>();
    if (!folders.length) return out;
    const want = new Set(folders.map(f => path.resolve(f)));
    const seen = new Set<string>();
    const updated = 'CAST((julianday(last_modified_time) - 2440587.5) * 86400000 AS INTEGER)';
    for (const dir of dirs) {
        const file = path.join(dir, 'conversation_summaries.db');
        if (!fs.existsSync(file)) continue;
        let db: Database.Database | null = null;
        try {
            db = new Database(file, { readonly: true, fileMustExist: true });
            const rows = db
                .prepare(
                    `SELECT conversation_id AS id, title, preview, workspace_uris AS uris, ${updated} AS updated
                     FROM conversation_summaries WHERE parent_conversation_id = '' AND nesting_depth = 0 AND step_count > 0 AND ${updated} >= ?
                     ORDER BY updated DESC`
                )
                .all(now - PAST_MAX_AGE_MS) as { id: string; title: string | null; preview: string | null; uris: string; updated: number }[];
            for (const r of rows) {
                if (!r.id || seen.has(r.id)) continue;
                seen.add(r.id);
                const folder = agyFolderOf(r.uris, want);
                if (!folder) continue;
                const list = out.get(folder) ?? [];
                if (list.length >= limit) continue;
                const title = oneLine(r.title || r.preview || '');
                if (!title) continue;
                list.push({ agent: 'agy', session: r.id, title, updated: Math.round(r.updated) });
                out.set(folder, list);
            }
        } catch {
            /* this folder's database can't be read */
        } finally {
            db?.close();
        }
    }
    return out;
}

/**
 * The past sessions of these workspaces as archived-list rows (reason
 * 'past'), newest first, leaving out the sessions a tab holds now and those
 * already on the list or hidden from it.
 */
export function pastChats(
    workspaces: PastFolder[],
    find: {
        claude: (folder: string) => PastSession[];
        codex: (folders: string[]) => Map<string, PastSession[]>;
        agy?: (folders: string[]) => Map<string, PastSession[]>;
    },
    skip: Set<string>
): ArchivedChat[] {
    const out: ArchivedChat[] = [];
    const byFolder = new Map<string, PastFolder>();
    for (const w of workspaces) if (w.folder && !byFolder.has(w.folder)) byFolder.set(w.folder, w);
    const codex = find.codex([...byFolder.keys()]);
    const agy = find.agy?.([...byFolder.keys()]) ?? new Map<string, PastSession[]>();
    for (const [folder, w] of byFolder) {
        const sessions = [...find.claude(folder), ...(codex.get(folder) ?? []), ...(agy.get(folder) ?? [])];
        for (const s of sessions) {
            if (skip.has(`${s.agent}\n${s.session}`)) continue;
            out.push({
                id: pastId(s.agent, s.session),
                archived_at: s.updated,
                reason: 'past',
                workspace_id: w.workspace_id,
                workspace: w.workspace,
                folder,
                tab: '',
                title: s.title,
                agent: s.agent,
                session: s.session,
                cwd: folder,
                args: [],
                last_active_at: s.updated,
            });
        }
    }
    return out.sort((a, b) => b.archived_at - a.archived_at);
}
