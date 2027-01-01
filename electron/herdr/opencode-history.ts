import Database from 'better-sqlite3';
import fs from 'fs';
import os from 'os';
import path from 'path';

/**
 * OpenCode's sessions as a chat (Discord: royce).
 *
 * OpenCode keeps no transcript file: every session is rows in its SQLite
 * database, `~/.local/share/opencode/opencode.db`. OpenCode 2 writes
 * `session_v2` and `session_message` (one row per user message, per
 * assistant step with its reasoning, text and tool calls in `content`, and
 * per idle); OpenCode 1 wrote `session`, `message` and `part`. The rows are
 * read here into Claude Code's transcript lines, written to a copy the chat
 * follows as it follows Claude Code's file:
 *
 *   user message      → a user line with the text
 *   reasoning / text  → an assistant line with a thinking / text block
 *   tool call         → an assistant line with a tool_use block, under the
 *                       name and input of Claude Code's matching tool
 *   tool result       → a user line with a tool_result block
 *   step error        → an informational error line (a notice)
 *
 * The copy only grows: a line is added once what it says is final (a text
 * when the step goes on past it or ends, a result when the call finished),
 * so the byte offsets the chat holds stay good.
 */

export interface OpencodeLine {
    /** What the line stands for, the same however often the session is read. */
    key: string;
    line: Record<string, unknown>;
}

interface Row {
    id: string;
    type: string;
    data: string;
}

/** OpenCode's data folder: `$XDG_DATA_HOME/opencode`, else `~/.local/share/opencode` (on every system). */
export function opencodeDataDir(env: NodeJS.ProcessEnv = process.env, home = os.homedir()): string {
    const xdg = env.XDG_DATA_HOME?.trim();
    return path.join(xdg && path.isAbsolute(xdg) ? xdg : path.join(home, '.local', 'share'), 'opencode');
}

export function opencodeDb(dir = opencodeDataDir()): string {
    return path.join(dir, 'opencode.db');
}

const SESSION_ID = /^ses_[A-Za-z0-9]+$/;

function open(db: string): Database.Database | null {
    try {
        const conn = new Database(db, { readonly: true, fileMustExist: true });
        conn.pragma('busy_timeout = 200');
        return conn;
    } catch {
        return null;
    }
}

function hasTable(conn: Database.Database, name: string): boolean {
    return !!conn.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name=?").get(name);
}

function hasColumn(conn: Database.Database, table: string, col: string): boolean {
    try {
        const rows = conn.prepare(`PRAGMA table_info(${table})`).all() as { name?: string }[];
        return rows.some(r => r.name === col);
    } catch {
        return false;
    }
}

function iso(ms: unknown): string | undefined {
    return typeof ms === 'number' && Number.isFinite(ms) ? new Date(ms).toISOString() : undefined;
}

function obj(v: unknown): Record<string, unknown> {
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
}

function str(v: unknown): string {
    return typeof v === 'string' ? v : '';
}

/** An OpenCode tool call under the name and input of Claude Code's matching tool, which the clients know how to draw. */
export function opencodeTool(name: string, input: Record<string, unknown>): { name: string; input: Record<string, unknown> } {
    const a = input;
    const file = a.path ?? a.filePath ?? a.file_path;
    switch (name) {
        case 'bash':
        case 'shell':
            return { name: 'Bash', input: { command: a.command, description: a.description, timeout: a.timeout } };
        case 'read':
            return { name: 'Read', input: { file_path: file, offset: a.offset, limit: a.limit } };
        case 'write':
            return { name: 'Write', input: { file_path: file, content: a.content } };
        case 'edit':
            return {
                name: 'Edit',
                input: { file_path: file, old_string: a.oldString ?? a.old_string ?? '', new_string: a.newString ?? a.new_string ?? '', replace_all: a.replaceAll },
            };
        case 'multiedit': {
            const edits = Array.isArray(a.edits)
                ? a.edits.map(e => {
                      const o = obj(e);
                      return { old_string: o.oldString ?? o.old_string ?? '', new_string: o.newString ?? o.new_string ?? '' };
                  })
                : [];
            return { name: 'MultiEdit', input: { file_path: file, edits } };
        }
        case 'glob':
            return { name: 'Glob', input: { pattern: a.pattern, path: a.path } };
        case 'grep':
            return { name: 'Grep', input: { pattern: a.pattern, path: a.path, glob: a.include ?? a.glob } };
        case 'list':
        case 'ls':
            return { name: 'Bash', input: { command: `ls ${str(a.path)}`.trim() } };
        case 'webfetch':
            return { name: 'WebFetch', input: { url: a.url, prompt: a.prompt } };
        case 'websearch':
            return { name: 'WebSearch', input: { query: a.query } };
        case 'todowrite':
            return { name: 'TodoWrite', input: { todos: Array.isArray(a.todos) ? a.todos : [] } };
        case 'task':
            return { name: 'Task', input: { description: a.description, prompt: a.prompt, subagent_type: a.subagent_type ?? a.subagentType } };
        case 'skill':
            return { name: 'Skill', input: { skill: a.name ?? a.skill } };
        default:
            return { name, input: a };
    }
}

/** A tool's output: OpenCode 2's `content` blocks, or OpenCode 1's `output`. */
function toolOutput(state: Record<string, unknown>): string {
    if (Array.isArray(state.content)) {
        return state.content
            .map(c => obj(c))
            .filter(c => c.type === 'text')
            .map(c => str(c.text))
            .join('\n');
    }
    return str(state.output) || str(state.error);
}

class Emitter {
    readonly out: OpencodeLine[] = [];
    constructor(
        private readonly session: string,
        private readonly cwd: string
    ) {}

    private base(uuid: string, time: string | undefined): Record<string, unknown> {
        return { uuid, timestamp: time, sessionId: this.session, cwd: this.cwd || undefined };
    }

    user(key: string, time: string | undefined, text: string): void {
        if (!text.trim()) return;
        this.out.push({ key, line: { type: 'user', ...this.base(key, time), message: { role: 'user', content: text } } });
    }

    assistant(key: string, time: string | undefined, model: Model, block: Record<string, unknown>): void {
        this.out.push({
            key,
            line: {
                type: 'assistant',
                ...this.base(key, time),
                message: { role: 'assistant', model: model.id, content: [block] },
                ...(model.provider ? { provider: model.provider } : {}),
                ...(model.variant ? { effort: model.variant } : {}),
            },
        });
    }

    /** The session put on a model: a line for the settings (readAgentSettings), not shown in the chat. */
    switched(key: string, time: string | undefined, model: Model): void {
        if (!model.id || !model.provider) return;
        this.out.push({
            key,
            line: { type: 'system', subtype: 'model_switched', ...this.base(key, time), model: model.id, provider: model.provider, effort: model.variant },
        });
    }

    result(key: string, time: string | undefined, id: string, text: string, error: boolean): void {
        const block: Record<string, unknown> = { type: 'tool_result', tool_use_id: id, content: text };
        if (error) block.is_error = true;
        this.out.push({ key, line: { type: 'user', ...this.base(key, time), message: { role: 'user', content: [block] } } });
    }

    error(key: string, time: string | undefined, text: string): void {
        if (!text.trim()) return;
        this.out.push({ key, line: { type: 'system', subtype: 'informational', level: 'error', ...this.base(key, time), content: text } });
    }

    /** One tool call: its use as soon as its input is whole, its result once it finished. */
    tool(key: string, time: string | undefined, model: Model, id: string, name: string, state: Record<string, unknown>, doneAt?: string): void {
        const status = str(state.status);
        if (!id || status === 'pending' || status === 'streaming' || !status) return;
        const t = opencodeTool(name, obj(state.input));
        this.assistant(`${key}:use`, time, model, { type: 'tool_use', id, name: t.name, input: t.input });
        // A command that exited non-zero is a failed call, as Claude Code's Bash reads.
        const exit = obj(state.metadata).exit;
        const failed = status === 'error' || (typeof exit === 'number' && exit !== 0);
        if (status === 'completed' || status === 'error') this.result(`${key}:result`, doneAt ?? time, id, toolOutput(state), failed);
    }
}

/** The model a message ran on: `variant` is "" when none was chosen. */
type Model = { id: string | undefined; provider: string; variant: string };

/** OpenCode 2's `{id, providerID, variant}`. */
function modelOf(v: unknown): Model {
    const o = obj(v);
    const variant = str(o.variant);
    return { id: str(o.id) || undefined, provider: str(o.providerID), variant: variant === 'default' ? '' : variant };
}

/** The model a session began on: what its first switch left, else the one it is on (none in databases without the column). */
function startModel(conn: Database.Database, id: string, rows: Row[]): { model: Model; at: string | undefined } {
    const parse = (v: unknown): Record<string, unknown> => {
        try {
            return obj(JSON.parse(String(v)));
        } catch {
            return {};
        }
    };
    const first = rows.find(r => r.type === 'model-switched');
    if (first) {
        const d = parse(first.data);
        return { model: modelOf(d.previous), at: iso(obj(d.time).created) };
    }
    const cols = conn.prepare("SELECT name FROM pragma_table_info('session_v2') WHERE name IN ('model', 'time_created')").all();
    if (cols.length < 2) return { model: modelOf(null), at: undefined };
    const s = conn.prepare('SELECT model, time_created FROM session_v2 WHERE id = ?').get(id) as { model?: unknown; time_created?: unknown } | undefined;
    return { model: modelOf(parse(s?.model)), at: iso(s?.time_created) };
}

function errorText(e: unknown): string {
    const o = obj(e);
    return str(obj(o.data).message) || str(o.message) || str(o.name);
}

function fileNames(files: unknown): string[] {
    if (!Array.isArray(files)) return [];
    return files.map(f => obj(f)).map(f => str(f.filename) || str(f.name) || str(f.path) || str(f.url)).filter(Boolean);
}

/** OpenCode 2's rows of a session: `session_message` and (OpenCode 2.4+ part_rows) `session_part`. */
function v2Lines(conn: Database.Database, id: string, emit: Emitter): void {
    const rows = conn.prepare('SELECT id, type, data FROM session_message WHERE session_id = ? ORDER BY seq').all(id) as Row[];
    const partsByMsg = new Map<string, Record<string, unknown>[]>();
    if (hasTable(conn, 'session_part')) {
        const partRows = conn
            .prepare('SELECT message_id, type, call_id, data FROM session_part WHERE session_id = ? ORDER BY message_id, ordinal')
            .all(id) as { message_id: string; type?: string | null; call_id?: string | null; data: string }[];
        for (const pr of partRows) {
            let parsed: Record<string, unknown>;
            try {
                parsed = obj(JSON.parse(pr.data));
            } catch {
                continue;
            }
            if (!str(parsed.type) && typeof pr.type === 'string' && pr.type) parsed = { ...parsed, type: pr.type };
            if (parsed.type === 'tool' && !str(parsed.id) && typeof pr.call_id === 'string' && pr.call_id) {
                parsed = { ...parsed, id: pr.call_id };
            }
            const list = partsByMsg.get(pr.message_id) ?? [];
            list.push(parsed);
            partsByMsg.set(pr.message_id, list);
        }
    }
    // What the session began on: a chat started on a model says so before its first message.
    const begun = startModel(conn, id, rows);
    emit.switched(`${id}:model`, begun.at, begun.model);
    for (const r of rows) {
        let d: Record<string, unknown>;
        try {
            d = obj(JSON.parse(r.data));
        } catch {
            continue;
        }
        const time = obj(d.time);
        const at = iso(time.created);
        if (r.type === 'user') {
            const files = fileNames(d.files);
            emit.user(r.id, at, [str(d.text), ...files.map(f => `[${f}]`)].filter(Boolean).join('\n'));
            continue;
        }
        if (r.type === 'model-switched') {
            emit.switched(r.id, at, modelOf(d.model));
            continue;
        }
        if (r.type !== 'assistant') continue;
        const model = modelOf(d.model);
        const inline = Array.isArray(d.content) ? d.content.map(c => obj(c)) : [];
        const partList = partsByMsg.get(r.id);
        const content = partList ? [...partList, ...inline] : inline;
        const ended = typeof time.completed === 'number' || !!d.error;
        content.forEach((c, i) => {
            const key = `${r.id}:${i}`;
            const final = ended || i < content.length - 1;
            const ct = obj(c.time);
            const when = iso(ct.created) ?? at;
            if (c.type === 'text' || c.type === 'reasoning') {
                const text = str(c.text);
                if (!final || !text.trim()) return;
                emit.assistant(key, when, model, c.type === 'text' ? { type: 'text', text } : { type: 'thinking', thinking: text });
            } else if (c.type === 'tool') {
                emit.tool(key, when, model, str(c.id), str(c.name), obj(c.state), iso(ct.completed));
            }
        });
        if (d.error) emit.error(`${r.id}:error`, iso(time.completed) ?? at, errorText(d.error));
    }
}

/** OpenCode 1's rows of a session: `message` and its `part`s. */
function v1Lines(conn: Database.Database, id: string, emit: Emitter): void {
    const messages = conn.prepare('SELECT id, data FROM message WHERE session_id = ? ORDER BY time_created, id').all(id) as { id: string; data: string }[];
    const parts = conn.prepare('SELECT id, message_id, data FROM part WHERE session_id = ? ORDER BY id').all(id) as { id: string; message_id: string; data: string }[];
    const byMessage = new Map<string, Record<string, unknown>[]>();
    for (const p of parts) {
        try {
            const d = obj(JSON.parse(p.data));
            d.__id = p.id;
            const list = byMessage.get(p.message_id) ?? [];
            list.push(d);
            byMessage.set(p.message_id, list);
        } catch {
            /* skip */
        }
    }
    for (const m of messages) {
        let d: Record<string, unknown>;
        try {
            d = obj(JSON.parse(m.data));
        } catch {
            continue;
        }
        const time = obj(d.time);
        const at = iso(time.created);
        const list = byMessage.get(m.id) ?? [];
        if (d.role === 'user') {
            const text = list
                .filter(p => p.type === 'text' && !p.synthetic)
                .map(p => str(p.text))
                .concat(fileNames(list.filter(p => p.type === 'file')).map(f => `[${f}]`))
                .join('\n');
            emit.user(m.id, at, text);
            continue;
        }
        if (d.role !== 'assistant') continue;
        const model: Model = { id: str(d.modelID) || undefined, provider: str(d.providerID), variant: '' };
        const ended = typeof time.completed === 'number' || !!d.error;
        list.forEach((p, i) => {
            const key = String(p.__id);
            const final = ended || i < list.length - 1;
            const pt = obj(p.time);
            const when = iso(pt.start) ?? at;
            if (p.type === 'text' || p.type === 'reasoning') {
                const text = str(p.text);
                if (!final || !text.trim() || p.synthetic) return;
                emit.assistant(key, when, model, p.type === 'text' ? { type: 'text', text } : { type: 'thinking', thinking: text });
            } else if (p.type === 'tool') {
                const state = obj(p.state);
                emit.tool(key, when, model, str(p.callID), str(p.tool), state, iso(obj(state.time).end));
            }
        });
        if (d.error) emit.error(`${m.id}:error`, iso(time.completed) ?? at, errorText(d.error));
    }
}

/** A session's chat as transcript lines, oldest first; null when the database has no such session. */
export function opencodeLines(db: string, id: string): OpencodeLine[] | null {
    if (!SESSION_ID.test(id)) return null;
    const conn = open(db);
    if (!conn) return null;
    try {
        if (hasTable(conn, 'session_v2')) {
            const s = conn.prepare('SELECT directory FROM session_v2 WHERE id = ?').get(id) as { directory?: string } | undefined;
            if (s) {
                const emit = new Emitter(id, s.directory ?? '');
                v2Lines(conn, id, emit);
                return emit.out;
            }
        }
        if (hasTable(conn, 'session') && hasTable(conn, 'message') && hasTable(conn, 'part')) {
            const s = conn.prepare('SELECT directory FROM session WHERE id = ?').get(id) as { directory?: string } | undefined;
            if (s) {
                const emit = new Emitter(id, s.directory ?? '');
                v1Lines(conn, id, emit);
                return emit.out;
            }
        }
        return null;
    } catch {
        return null;
    } finally {
        conn.close();
    }
}

export interface OpencodeSessionCandidate {
    id: string;
    title: string;
    timeUpdated: number;
}

/** Whether an OpenCode terminal title (`OC | <title>`, truncated at 40 chars with `…`) matches a session title. */
export function opencodeTitleMatches(paneTitle: string | null | undefined, sessionTitle: string | null | undefined): boolean {
    const { title: want, cut } = opencodeTitle(paneTitle);
    const have = (sessionTitle ?? '').trim();
    if (!want || !have) return false;
    return cut ? have.startsWith(want) : have === want;
}

/** The session title in a terminal's title ('' when it has none), and whether it is cut: only the title's beginning. */
function opencodeTitle(paneTitle: string | null | undefined): { title: string; cut: boolean } {
    const trimmed = (paneTitle ?? '').trim();
    if (!trimmed.startsWith('OC | ')) return { title: '', cut: false };
    const want = trimmed.slice(5).trim();
    for (const end of ['…', '...']) {
        if (want.endsWith(end)) return { title: want.slice(0, -end.length), cut: true };
    }
    return { title: want, cut: false };
}

function resolvePosixDirs(cwd: string): string[] {
    const dir = path.resolve(cwd);
    try {
        const real = fs.realpathSync(dir);
        if (real && real !== dir) return [dir, real];
    } catch {
        /* directory may not exist (e.g. unit tests) */
    }
    return [dir];
}

/** All top-level non-archived OpenCode sessions in `cwd` updated at or after `since` (ms), newest first. */
export function opencodeSessionsIn(db: string, cwd: string, platform: NodeJS.Platform = process.platform, since = 0): OpencodeSessionCandidate[] {
    if (!cwd) return [];
    const win = platform === 'win32';
    const dirs = win ? [opencodeWinDir(cwd)] : resolvePosixDirs(cwd);
    const where = win
        ? "rtrim(lower(replace(directory, '/', '\\')), '\\') = ?"
        : dirs.length > 1
          ? 'directory IN (?, ?)'
          : 'directory = ?';
    return sessionsWhere(db, where, dirs, since);
}

/** The sessions of every folder that a terminal's title names (`opencodeTitleMatches`), newest first. */
export function opencodeSessionsTitled(db: string, paneTitle: string): OpencodeSessionCandidate[] {
    const { title, cut } = opencodeTitle(paneTitle);
    if (!title) return [];
    const found = cut
        ? sessionsWhere(db, 'substr(ltrim(title), 1, ?) = ?', [[...title].length, title], 0)
        : sessionsWhere(db, 'trim(title) = ?', [title], 0);
    return found.filter(c => opencodeTitleMatches(paneTitle, c.title));
}

/** The top-level non-archived sessions of a condition updated at or after `since` (ms), newest first. */
function sessionsWhere(db: string, where: string, args: (string | number)[], since: number): OpencodeSessionCandidate[] {
    const conn = open(db);
    if (!conn) return [];
    try {
        const byId = new Map<string, OpencodeSessionCandidate>();
        const query = (table: string) => {
            if (!hasTable(conn, table)) return;
            const titleExpr = hasColumn(conn, table, 'title') ? 'title' : "'' AS title";
            const rows = conn
                .prepare(
                    `SELECT id, ${titleExpr}, time_updated AS t FROM ${table} WHERE ${where} AND parent_id IS NULL AND time_archived IS NULL AND time_updated >= ? ORDER BY time_updated DESC`
                )
                .all(...args, since) as { id?: unknown; title?: unknown; t?: unknown }[];
            for (const row of rows) {
                const id = str(row.id);
                const t = typeof row.t === 'number' && Number.isFinite(row.t) ? row.t : 0;
                if (!id) continue;
                const title = str(row.title);
                const prev = byId.get(id);
                if (!prev || t > prev.timeUpdated) {
                    byId.set(id, { id, title: title || prev?.title || '', timeUpdated: t });
                } else if (!prev.title && title) {
                    prev.title = title;
                }
            }
        };
        query('session_v2');
        query('session');
        return [...byId.values()].sort((a, b) => b.timeUpdated - a.timeUpdated);
    } catch {
        return [];
    } finally {
        conn.close();
    }
}

/**
 * The session OpenCode most recently worked on in `cwd`: for a pane whose
 * OpenCode doesn't report its session to herdr (no herdr plugin). Sessions
 * of subagents and archived ones are left out, and so are those last
 * worked on before `since` (ms): a tab just opened is not the session its
 * folder had before it, so a new OpenCode shows no chat of its own until
 * its first message, not the last one's (Discord: treeMan).
 */
export function opencodeSessionIn(db: string, cwd: string, platform: NodeJS.Platform = process.platform, since = 0): string | null {
    return opencodeSessionsIn(db, cwd, platform, since)[0]?.id ?? null;
}

/** Where the copies are written. */
export function opencodeCopiesDir(): string {
    return path.join(os.tmpdir(), 'alma-opencode-history');
}

/** The database's state each copy was last brought up to, by file. */
const stamps = new Map<string, string>();

/** A connection held open on each database, asked only whether another has written to it since. */
const watchers = new Map<string, Database.Database>();

/**
 * SQLite's own count of the writes other connections made, as one held
 * connection sees it (`PRAGMA data_version`). The files' times and sizes
 * alone may not move with a write: the WAL OpenCode reuses from its start
 * after a checkpoint keeps its size, and a time can lag the write.
 */
function dataVersion(db: string): string {
    let c = watchers.get(db);
    if (!c) {
        const opened = open(db);
        if (!opened) return '-';
        c = opened;
        watchers.set(db, c);
        if (watchers.size > 8) {
            const [first, old] = watchers.entries().next().value as [string, Database.Database];
            watchers.delete(first);
            try {
                old.close();
            } catch {
                /* closed */
            }
        }
    }
    try {
        return String(c.pragma('data_version', { simple: true }));
    } catch {
        watchers.delete(db);
        try {
            c.close();
        } catch {
            /* closed */
        }
        return '-';
    }
}

function dbStamp(db: string): string | null {
    const st = (f: string) => {
        try {
            const s = fs.statSync(f);
            return `${s.ino}:${s.mtimeMs}:${s.size}`;
        } catch {
            return '-';
        }
    };
    const main = st(db);
    if (main === '-') {
        const c = watchers.get(db);
        if (c) {
            watchers.delete(db);
            try {
                c.close();
            } catch {
                /* closed */
            }
        }
        return null;
    }
    return `${main}/${st(`${db}-wal`)}/${dataVersion(db)}`;
}

/** What each copy has, by file: its size when last seen and the keys of its lines. */
const written = new Map<string, { size: number; keys: Set<string> }>();

function keysOf(file: string): { size: number; keys: Set<string> } | null {
    let buf: Buffer;
    try {
        buf = fs.readFileSync(file);
    } catch {
        return null;
    }
    const known = written.get(file);
    if (known && known.size === buf.length) return known;
    const keys = new Set<string>();
    for (const line of buf.toString('utf8').split('\n')) {
        if (!line) continue;
        try {
            const k = (JSON.parse(line) as { uuid?: unknown }).uuid;
            if (typeof k === 'string') keys.add(k);
        } catch {
            /* skip */
        }
    }
    const out = { size: buf.length, keys };
    written.set(file, out);
    if (written.size > 64) written.delete(written.keys().next().value as string);
    return out;
}

/**
 * A transcript-shaped copy of an OpenCode session (see above), brought up to
 * date: the lines it lacks are added at its end. Null when no database has
 * the session.
 */
export function opencodeHistoryCopy(id: string, db = opencodeDb(), dir = opencodeCopiesDir()): string | null {
    if (!SESSION_ID.test(id)) return null;
    const file = path.join(dir, `${id}.jsonl`);
    // The database, as of its last write: unchanged since the last copy, nothing to read.
    const stamp = dbStamp(db);
    if (stamp === null) return null;
    if (stamps.get(file) === stamp && fs.existsSync(file)) return file;
    const lines = opencodeLines(db, id);
    if (!lines) return null;
    stamps.set(file, stamp);
    if (stamps.size > 64) stamps.delete(stamps.keys().next().value as string);
    try {
        const have = keysOf(file);
        const add = lines.filter(l => !have?.keys.has(l.key));
        if (!have) {
            fs.mkdirSync(dir, { recursive: true });
            const text = lines.map(l => JSON.stringify(l.line)).join('\n');
            const tmp = `${file}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, text ? `${text}\n` : '');
            fs.renameSync(tmp, file);
        } else if (add.length) {
            const text = `${add.map(l => JSON.stringify(l.line)).join('\n')}\n`;
            fs.appendFileSync(file, text);
            for (const l of add) have.keys.add(l.key);
            have.size += Buffer.byteLength(text);
        }
        return file;
    } catch {
        return null;
    }
}

/** Whether `transcript` is such a copy. */
export function isOpencodeCopy(transcript: string): boolean {
    return path.resolve(transcript).startsWith(path.resolve(opencodeCopiesDir()) + path.sep);
}

/** A Windows folder as `opencodeSessionIn` compares it: no `\\?\` prefix, backslashes, lower case, no trailing backslash. */
export function opencodeWinDir(cwd: string): string {
    let d = cwd.trim().replace(/\//g, '\\');
    if (d.startsWith('\\\\?\\UNC\\')) d = `\\\\${d.slice(8)}`;
    else if (d.startsWith('\\\\?\\')) d = d.slice(4);
    d = path.win32.normalize(d);
    return d.replace(/[A-Z]/g, c => c.toLowerCase()).replace(/\\+$/, '');
}

const inDir = new Map<string, { stamp: string; id: string | null }>();
const listInDir = new Map<string, { stamp: string; list: OpencodeSessionCandidate[] }>();

/** `opencodeSessionIn`, read again only when the database has changed. */
export function opencodeSessionFor(cwd: string, since = 0, db = opencodeDb()): string | null {
    if (!cwd) return null;
    const stamp = dbStamp(db);
    if (stamp === null) return null;
    const key = `${db}\0${cwd}\0${since}`;
    const known = inDir.get(key);
    if (known?.stamp === stamp) return known.id;
    const id = opencodeSessionIn(db, cwd, process.platform, since);
    inDir.set(key, { stamp, id });
    if (inDir.size > 64) inDir.delete(inDir.keys().next().value as string);
    return id;
}

/** `opencodeSessionsIn`, read again only when the database has changed. */
export function opencodeSessionsFor(cwd: string, since = 0, db = opencodeDb()): OpencodeSessionCandidate[] {
    if (!cwd) return [];
    const stamp = dbStamp(db);
    if (stamp === null) return [];
    const key = `${db}\0${cwd}\0${since}`;
    const known = listInDir.get(key);
    if (known?.stamp === stamp) return known.list;
    const list = opencodeSessionsIn(db, cwd, process.platform, since);
    listInDir.set(key, { stamp, list });
    if (listInDir.size > 64) listInDir.delete(listInDir.keys().next().value as string);
    return list;
}

/** `opencodeSessionsTitled`, read again only when the database has changed. */
export function opencodeSessionsNamed(paneTitle: string, db = opencodeDb()): OpencodeSessionCandidate[] {
    if (!opencodeTitle(paneTitle).title) return [];
    const stamp = dbStamp(db);
    if (stamp === null) return [];
    const key = `${db}\0\0${paneTitle}`;
    const known = listInDir.get(key);
    if (known?.stamp === stamp) return known.list;
    const list = opencodeSessionsTitled(db, paneTitle);
    listInDir.set(key, { stamp, list });
    if (listInDir.size > 64) listInDir.delete(listInDir.keys().next().value as string);
    return list;
}

/**
 * When each pane's OpenCode was first seen: the fence `opencodeSessionFor`
 * reads a pane's session after. A pane already running OpenCode when Alma
 * started (seen within `settle` of it) has no fence: its session may be
 * one it resumed and has not written to since.
 */
/**
 * How long a pane may show no agent at all and keep its fence: herdr misses
 * a running agent for a look now and then (a sleeping or redrawn pane, a
 * Windows console's process list), and a fence moved to that moment hid the
 * chat the agent was in until it wrote again (Discord: lingran). Another
 * agent, or none for longer, starts afresh.
 */
const TAB_STARTS_LAPSE = 20_000;

export class OpencodeTabStarts {
    private readonly seen = new Map<string, number>();
    private readonly gone = new Map<string, number>();
    constructor(
        private readonly born = Date.now(),
        private readonly settle = 15_000,
        private readonly slack = 2_000,
        /** The agent whose panes are fenced: OpenCode, or Grok Build (grok-history.ts). */
        private readonly kind = 'opencode'
    ) {}

    /** The fence for a pane, in ms; 0 when it isn't this agent's (its next one starts afresh). */
    since(paneId: string, agent: string | null | undefined, now = Date.now()): number {
        if (agent !== this.kind) {
            if (!agent && this.seen.has(paneId)) {
                if (!this.gone.has(paneId)) {
                    if (this.gone.size >= 256) this.gone.clear();
                    this.gone.set(paneId, now);
                }
                return 0;
            }
            this.seen.delete(paneId);
            this.gone.delete(paneId);
            return 0;
        }
        const goneAt = this.gone.get(paneId);
        if (goneAt !== undefined) {
            this.gone.delete(paneId);
            if (now - goneAt > TAB_STARTS_LAPSE) this.seen.delete(paneId);
        }
        let t = this.seen.get(paneId);
        if (t === undefined) {
            t = now - this.born < this.settle ? 0 : now - this.slack;
            this.seen.set(paneId, t);
            if (this.seen.size > 256) this.seen.delete(this.seen.keys().next().value as string);
        }
        return t;
    }
}
