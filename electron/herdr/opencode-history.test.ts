import Database from 'better-sqlite3';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, describe, expect, it } from 'vitest';
import { OpencodeTabStarts, isOpencodeCopy, opencodeHistoryCopy, opencodeLines, opencodeSessionFor, opencodeSessionIn, opencodeSessionsIn, opencodeTitleMatches, opencodeTool, opencodeWinDir } from './opencode-history';
import { HerdrTranscript } from './transcript';

const dirs: string[] = [];

function tmp(): string {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-oc-'));
    dirs.push(dir);
    return dir;
}

afterEach(() => {
    for (const dir of dirs.splice(0)) fs.rmSync(dir, { recursive: true, force: true });
});

const SES = 'ses_dbe1eb235ffe8NEJIRA9CSzKKy';

/** OpenCode 2's tables, as far as the reader reads them. */
function v2Db(dir: string): { db: string; add: (id: string, type: string, seq: number, data: unknown) => void; update: (id: string, data: unknown) => void } {
    const db = path.join(dir, 'opencode.db');
    const c = new Database(db);
    c.exec(`CREATE TABLE session_v2 (id text PRIMARY KEY, parent_id text, directory text NOT NULL, time_updated integer NOT NULL, time_archived integer);
            CREATE TABLE session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL);`);
    c.prepare('INSERT INTO session_v2 VALUES (?, NULL, ?, 1, NULL)').run(SES, '/work/probe');
    c.prepare('INSERT INTO session_v2 VALUES (?, NULL, ?, 5, NULL)').run('ses_newer', '/work/probe');
    c.prepare('INSERT INTO session_v2 VALUES (?, ?, ?, 9, NULL)').run('ses_child', 'ses_newer', '/work/probe');
    c.prepare('INSERT INTO session_v2 VALUES (?, NULL, ?, 9, 10)').run('ses_archived', '/work/probe');
    c.close();
    return {
        db,
        add(id, type, seq, data) {
            const w = new Database(db);
            w.prepare('INSERT INTO session_message VALUES (?, ?, ?, ?, 0, 0, ?)').run(id, SES, type, seq, JSON.stringify(data));
            w.close();
        },
        update(id, data) {
            const w = new Database(db);
            w.prepare('UPDATE session_message SET data = ? WHERE id = ?').run(JSON.stringify(data), id);
            w.close();
        },
    };
}

const user = { time: { created: 1796401614945 }, text: 'Read a.txt, run ls -la, then write b.txt.', files: [] };
const step1 = {
    time: { created: 1796401614962, completed: 1796401629403 },
    model: { id: 'auto/deepseek-v4.1-flash', providerID: 'magpie' },
    content: [
        { type: 'reasoning', text: 'Read first, then the shell.', time: { created: 1796401626520 } },
        {
            type: 'tool',
            id: 'call_read',
            name: 'read',
            state: { status: 'completed', input: { path: 'a.txt' }, content: [{ type: 'text', text: '1: hello' }], metadata: { truncated: false } },
            time: { created: 1796401626735, completed: 1796401628335 },
        },
        {
            type: 'tool',
            id: 'call_shell',
            name: 'shell',
            state: { status: 'completed', input: { command: 'ls -la' }, content: [{ type: 'text', text: 'a.txt' }], metadata: { exit: 0 } },
            time: { created: 1796401626739, completed: 1796401629397 },
        },
    ],
    finish: 'tool-calls',
};

function items(file: string) {
    return new HerdrTranscript(file, null, false, 'opencode').readBefore(-1, 100).items;
}

describe('opencode history', () => {
    it("reads OpenCode 2's session into Claude Code's lines, with its tools under Claude Code's names", () => {
        const dir = tmp();
        const d = v2Db(dir);
        d.add('msg_u', 'user', 4, user);
        d.add('msg_a', 'assistant', 7, step1);
        d.add('msg_i', 'idle', 9, { outcome: 'succeeded' });
        const file = opencodeHistoryCopy(SES, d.db, path.join(dir, 'copies'))!;
        expect(file).toBeTruthy();
        const got = items(file);
        expect(got.map(i => [i.kind, i.text ?? i.tool?.name])).toEqual([
            ['user', user.text],
            ['thinking', 'Read first, then the shell.'],
            ['tool', 'Read'],
            ['tool', 'Bash'],
        ]);
        expect(got[2].tool).toMatchObject({ summary: 'a.txt', result: '1: hello', done: true });
        expect(got[3].tool).toMatchObject({ summary: 'ls -la', result: 'a.txt', done: true });
        expect(got[0].time).toBe(new Date(1796401614945).toISOString());
        const t = new HerdrTranscript(file, null, false, 'opencode');
        expect(t.agentSettings()).toMatchObject({ model: 'auto/deepseek-v4.1-flash', cwd: '/work/probe' });
    });

    it('only adds to the copy: a step still being written shows what is final, then the rest', () => {
        const dir = tmp();
        const d = v2Db(dir);
        const copies = path.join(dir, 'copies');
        d.add('msg_u', 'user', 4, user);
        // Streaming: the text may still grow, the write has not run yet.
        const running = {
            time: { created: 1796401629419 },
            content: [
                { type: 'tool', id: 'call_write', name: 'write', state: { status: 'running', input: { path: 'b.txt', content: 'world\n' } }, time: {} },
                { type: 'text', text: 'Writ' },
            ],
        };
        d.add('msg_a', 'assistant', 7, running);
        const file = opencodeHistoryCopy(SES, d.db, copies)!;
        const first = fs.readFileSync(file);
        let got = items(file);
        expect(got.map(i => i.kind)).toEqual(['user', 'tool']);
        expect(got[1].tool).toMatchObject({ name: 'Write', done: false });

        const done = {
            ...running,
            time: { created: 1796401629419, completed: 1796401632852 },
            content: [
                { ...running.content[0], state: { status: 'completed', input: { path: 'b.txt', content: 'world\n' }, content: [{ type: 'text', text: 'Created b.txt' }] } },
                { type: 'text', text: 'Wrote it.' },
            ],
        };
        d.update('msg_a', done);
        d.add('msg_x', 'assistant', 9, {
            time: { created: 1796401632862 },
            content: [{ type: 'tool', id: 'call_bad', name: 'bash', state: { status: 'completed', input: { command: 'false' }, content: [], metadata: { exit: 1 } } }],
            error: { name: 'APIError', data: { message: 'rate limited' } },
        });
        expect(opencodeHistoryCopy(SES, d.db, copies)).toBe(file);
        const second = fs.readFileSync(file);
        expect(second.subarray(0, first.length).equals(first)).toBe(true);
        got = items(file);
        expect(got.map(i => i.kind)).toEqual(['user', 'tool', 'assistant', 'tool', 'notice']);
        expect(got[1].tool).toMatchObject({ result: 'Created b.txt', done: true });
        expect(got[2].text).toBe('Wrote it.');
        expect(got[3].tool).toMatchObject({ name: 'Bash', is_error: true, done: true });
        expect(got[4].text).toBe('rate limited');
        // Read again with nothing new: the copy stays as it is.
        expect(opencodeHistoryCopy(SES, d.db, copies)).toBe(file);
        expect(fs.readFileSync(file).equals(second)).toBe(true);
        expect(opencodeLines(d.db, SES)!.length).toBe(7);
    });

    it("reads OpenCode 1's message and part tables", () => {
        const dir = tmp();
        const db = path.join(dir, 'opencode.db');
        const c = new Database(db);
        c.exec(`CREATE TABLE session (id text PRIMARY KEY, parent_id text, directory text NOT NULL, time_updated integer NOT NULL, time_archived integer);
                CREATE TABLE message (id text PRIMARY KEY, session_id text NOT NULL, time_created integer NOT NULL, data text NOT NULL);
                CREATE TABLE part (id text PRIMARY KEY, message_id text NOT NULL, session_id text NOT NULL, data text NOT NULL);`);
        c.prepare('INSERT INTO session VALUES (?, NULL, ?, 1, NULL)').run('ses_old', '/work/old');
        const msg = c.prepare('INSERT INTO message VALUES (?, ?, ?, ?)');
        const part = c.prepare('INSERT INTO part VALUES (?, ?, ?, ?)');
        msg.run('msg_1', 'ses_old', 1, JSON.stringify({ role: 'user', time: { created: 1791055513632 } }));
        part.run('prt_1', 'msg_1', 'ses_old', JSON.stringify({ type: 'text', text: 'hi' }));
        msg.run('msg_2', 'ses_old', 2, JSON.stringify({ role: 'assistant', modelID: 'deepseek-flash', time: { created: 1791055513851, completed: 1791055515358 } }));
        part.run('prt_2', 'msg_2', 'ses_old', JSON.stringify({ type: 'step-start' }));
        part.run(
            'prt_3',
            'msg_2',
            'ses_old',
            JSON.stringify({ type: 'tool', callID: 'c1', tool: 'edit', state: { status: 'completed', input: { filePath: '/w/a.ts', oldString: 'a', newString: 'b' }, output: 'ok' } })
        );
        part.run('prt_4', 'msg_2', 'ses_old', JSON.stringify({ type: 'text', text: 'Hi! What can I help you with?' }));
        part.run('prt_5', 'msg_2', 'ses_old', JSON.stringify({ type: 'step-finish' }));
        c.close();
        const file = opencodeHistoryCopy('ses_old', db, path.join(dir, 'copies'))!;
        const got = items(file);
        expect(got.map(i => [i.kind, i.text ?? i.tool?.name])).toEqual([
            ['user', 'hi'],
            ['tool', 'Edit'],
            ['assistant', 'Hi! What can I help you with?'],
        ]);
        expect(got[1].tool).toMatchObject({ summary: '/w/a.ts', result: 'ok', done: true, input: { old_string: 'a', new_string: 'b' } });
    });

    it("finds the session last worked on in a folder, leaving out subagents' and archived ones", () => {
        const dir = tmp();
        const d = v2Db(dir);
        expect(opencodeSessionIn(d.db, '/work/probe')).toBe('ses_newer');
        expect(opencodeSessionIn(d.db, '/work/elsewhere')).toBeNull();
        expect(opencodeHistoryCopy('ses_missing', d.db, path.join(dir, 'copies'))).toBeNull();
        expect(opencodeHistoryCopy('../x', d.db, path.join(dir, 'copies'))).toBeNull();
    });

    it("a tab just opened is not its folder's last session (Discord: treeMan)", () => {
        const dir = tmp();
        const d = v2Db(dir);
        // ses_newer was last worked on at 5: a tab started at 3 may be on it, one started at 6 is not.
        expect(opencodeSessionIn(d.db, '/work/probe', process.platform, 3)).toBe('ses_newer');
        expect(opencodeSessionIn(d.db, '/work/probe', process.platform, 6)).toBeNull();
        expect(opencodeSessionFor('/work/probe', 6, d.db)).toBeNull();
        // Its first message makes its session, which it then reads.
        const w = new Database(d.db);
        w.prepare('INSERT INTO session_v2 VALUES (?, NULL, ?, 8, NULL)').run('ses_fresh', '/work/probe');
        w.close();
        expect(opencodeSessionFor('/work/probe', 6, d.db)).toBe('ses_fresh');
        expect(opencodeSessionFor('/work/probe', 0, d.db)).toBe('ses_fresh');

        const starts = new OpencodeTabStarts(1_000, 15_000, 2_000);
        // Already running when Alma started: no fence.
        expect(starts.since('p1', 'opencode', 5_000)).toBe(0);
        // Started later: its first sighting, less a little, and the same after.
        expect(starts.since('p2', 'opencode', 60_000)).toBe(58_000);
        expect(starts.since('p2', 'opencode', 90_000)).toBe(58_000);
        // A look that missed the agent keeps the fence it had.
        expect(starts.since('p2', null, 91_000)).toBe(0);
        expect(starts.since('p2', 'opencode', 95_000)).toBe(58_000);
        // OpenCode quit for longer and started again in the pane: a new fence.
        expect(starts.since('p2', null, 96_000)).toBe(0);
        expect(starts.since('p2', 'opencode', 117_000)).toBe(115_000);
        // So does another agent in between, however short.
        expect(starts.since('p2', 'claude', 118_000)).toBe(0);
        expect(starts.since('p2', 'opencode', 119_000)).toBe(117_000);
    });

    it("sees a write that left the database's time and size as they were", () => {
        const dir = tmp();
        const d = v2Db(dir);
        const copies = path.join(dir, 'copies');
        d.add('msg_u', 'user', 4, user);
        const running = { time: { created: 1796401629419 }, content: [{ type: 'text', text: 'Wrot' }] };
        d.add('msg_a', 'assistant', 7, running);
        const size = fs.statSync(d.db).size;
        fs.utimesSync(d.db, 1_000, 1_000);
        const file = opencodeHistoryCopy(SES, d.db, copies)!;
        expect(items(file).map(i => i.kind)).toEqual(['user']);
        d.update('msg_a', { ...running, time: { created: 1796401629419, completed: 1796401632852 } });
        fs.utimesSync(d.db, 1_000, 1_000);
        expect(fs.statSync(d.db).size).toBe(size);
        expect(opencodeHistoryCopy(SES, d.db, copies)).toBe(file);
        expect(items(file).map(i => [i.kind, i.text])).toEqual([
            ['user', user.text],
            ['assistant', 'Wrot'],
        ]);
    });

    it('finds a Windows folder however herdr writes it (Discord: treeMan)', () => {
        const db = path.join(tmp(), 'opencode.db');
        const c = new Database(db);
        c.exec('CREATE TABLE session (id text PRIMARY KEY, parent_id text, directory text NOT NULL, time_updated integer NOT NULL, time_archived integer);');
        c.prepare('INSERT INTO session VALUES (?, NULL, ?, 3, NULL)').run('ses_win', 'C:\\Users\\Me\\proj');
        c.close();
        for (const cwd of ['C:\\Users\\Me\\proj', 'c:\\users\\me\\proj\\', 'C:/Users/Me/proj', '\\\\?\\C:\\Users\\Me\\proj']) {
            expect(opencodeSessionIn(db, cwd, 'win32')).toBe('ses_win');
        }
        expect(opencodeSessionIn(db, 'C:\\Users\\Me\\other', 'win32')).toBeNull();
        expect(opencodeWinDir('\\\\?\\UNC\\srv\\share\\x')).toBe('\\\\srv\\share\\x');
    });

    it("maps OpenCode's tools", () => {
        expect(opencodeTool('grep', { pattern: 'x', path: 'src', include: '*.ts' })).toEqual({ name: 'Grep', input: { pattern: 'x', path: 'src', glob: '*.ts' } });
        expect(opencodeTool('webfetch', { url: 'https://a.b' }).name).toBe('WebFetch');
        expect(opencodeTool('todowrite', { todos: [{ content: 'a', status: 'pending' }] })).toEqual({ name: 'TodoWrite', input: { todos: [{ content: 'a', status: 'pending' }] } });
        expect(opencodeTool('mystery', { a: 1 })).toEqual({ name: 'mystery', input: { a: 1 } });
        expect(isOpencodeCopy(path.join(os.tmpdir(), 'alma-opencode-history', 'ses_x.jsonl'))).toBe(true);
    });

    it('reads OpenCode 2.4+ assistant parts from session_part and skips streaming tool calls (Discord: talefu)', () => {
        const dir = tmp();
        const db = path.join(dir, 'opencode.db');
        const c = new Database(db);
        c.exec(`
            CREATE TABLE session_v2 (id text PRIMARY KEY, parent_id text, directory text NOT NULL, title text, time_updated integer NOT NULL, time_archived integer);
            CREATE TABLE session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL);
            CREATE TABLE session_part (message_id text NOT NULL, session_id text NOT NULL, ordinal integer NOT NULL, type text NOT NULL, call_id text, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL, PRIMARY KEY (message_id, ordinal));
        `);
        c.prepare('INSERT INTO session_v2 VALUES (?, NULL, ?, ?, 100, NULL)').run(SES, '/work/probe', 'Fix Inertia flash data in Admin Order');
        c.prepare('INSERT INTO session_message VALUES (?, ?, ?, ?, 0, 0, ?)').run('msg_u', SES, 'user', 1, JSON.stringify(user));
        c.prepare('INSERT INTO session_message VALUES (?, ?, ?, ?, 0, 0, ?)').run(
            'msg_a',
            SES,
            'assistant',
            2,
            JSON.stringify({ time: { created: 1796401614962, completed: 1796401629403 }, model: { id: 'deepseek-v4.1-flash' }, content: [] })
        );
        const insPart = c.prepare('INSERT INTO session_part VALUES (?, ?, ?, ?, ?, 0, 0, ?)');
        insPart.run('msg_a', SES, 0, 'reasoning', null, JSON.stringify({ type: 'reasoning', text: 'Check Admin/Order first.', time: { created: 1796401620000 } }));
        insPart.run('msg_a', SES, 1, 'tool', 'call_stream', JSON.stringify({ type: 'tool', id: 'call_stream', name: 'bash', state: { status: 'streaming', input: '{"com' } }));
        insPart.run(
            'msg_a',
            SES,
            2,
            'tool',
            'call_bash',
            JSON.stringify({
                type: 'tool',
                id: 'call_bash',
                name: 'bash',
                state: { status: 'completed', input: { command: 'npm run check' }, content: [{ type: 'text', text: 'pass' }], metadata: { exit: 0 } },
                time: { created: 1796401621000, completed: 1796401622000 },
            })
        );
        insPart.run('msg_a', SES, 3, 'text', null, JSON.stringify({ text: 'Inertia v3 flash data is stored in props.' }));
        c.close();

        const file = opencodeHistoryCopy(SES, db, path.join(dir, 'copies'))!;
        expect(file).toBeTruthy();
        const got = items(file);
        expect(got.map(i => [i.kind, i.text ?? i.tool?.name])).toEqual([
            ['user', user.text],
            ['thinking', 'Check Admin/Order first.'],
            ['tool', 'Bash'],
            ['assistant', 'Inertia v3 flash data is stored in props.'],
        ]);
        expect(got[2].tool).toMatchObject({ summary: 'npm run check', result: 'pass', done: true });

        expect(opencodeTitleMatches('OC | Fix Inertia flash data in Admin Order', 'Fix Inertia flash data in Admin Order')).toBe(true);
        expect(opencodeTitleMatches('OC | Fix Inertia flash data…', 'Fix Inertia flash data in Admin Order')).toBe(true);
        expect(opencodeTitleMatches('OC | Different title', 'Fix Inertia flash data in Admin Order')).toBe(false);
        expect(opencodeTitleMatches('OpenCode', 'OpenCode')).toBe(false);

        // Symlinked folder matches session stored under realpath.
        const realProj = path.join(dir, 'real-proj');
        const linkProj = path.join(dir, 'link-proj');
        fs.mkdirSync(realProj);
        fs.symlinkSync(realProj, linkProj);
        const w = new Database(db);
        w.prepare('INSERT INTO session_v2 VALUES (?, NULL, ?, ?, 200, NULL)').run('ses_sym', fs.realpathSync(realProj), 'Symlink session');
        w.close();
        expect(opencodeSessionsIn(db, linkProj).map(s => s.id)).toEqual(['ses_sym']);
    });
});
