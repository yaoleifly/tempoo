import Database from 'better-sqlite3';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { agyPastSessions, claudePastSessions, claudeProjectDir, codexPastSessions, isPastId, parseClaudeSessionHead, pastChats, pastId } from './past-sessions';

let tmp: string;
beforeEach(() => {
    tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'past-'));
});
afterEach(() => {
    fs.rmSync(tmp, { recursive: true, force: true });
});

const line = (o: unknown) => JSON.stringify(o);

describe('claudeProjectDir', () => {
    it('turns every character but letters and digits into -', () => {
        expect(claudeProjectDir('/Users/me/.herdr/my_app')).toBe('-Users-me--herdr-my-app');
    });
});

describe('parseClaudeSessionHead', () => {
    it('takes the first real ask, past commands and notes for the model', () => {
        const text = [
            line({ type: 'mode', mode: 'normal' }),
            line({ type: 'user', isMeta: true, message: { content: 'Caveat: …' } }),
            line({ type: 'user', message: { content: '<command-name>/clear</command-name>' } }),
            line({ type: 'user', message: { content: [{ type: 'text', text: '[Image #1] fix the  login\nbug' }] } }),
            line({ type: 'user', message: { content: [{ type: 'tool_result', content: 'x' }] } }),
        ].join('\n');
        expect(parseClaudeSessionHead(text)).toEqual({ title: 'fix the login bug', ask: 'fix the login bug' });
    });

    it('leaves out sessions a program ran: the Agent SDK (Alma\'s own ACP chats) and claude -p', () => {
        const ask = { type: 'user', message: { content: 'System: You are writing a context checkpoint' } };
        expect(parseClaudeSessionHead(line({ ...ask, entrypoint: 'sdk-ts' }))).toBeNull();
        expect(parseClaudeSessionHead([line({ type: 'mode' }), line({ ...ask, entrypoint: 'sdk-cli' })].join('\n'))).toBeNull();
        expect(parseClaudeSessionHead(line({ ...ask, entrypoint: 'cli' }))?.ask).toBe('System: You are writing a context checkpoint');
    });

    it('prefers the title the session was given', () => {
        const text = [line({ type: 'user', message: { content: 'hello' } }), line({ type: 'custom-title', customTitle: 'Billing refactor' })].join('\n');
        expect(parseClaudeSessionHead(text)?.title).toBe('Billing refactor');
    });

    it('reads the ask from a line the read cut off', () => {
        const full = line({ type: 'user', message: { content: [{ type: 'text', text: 'why is "this" ugly' }, { type: 'image', source: { data: 'A'.repeat(500) } }] } });
        expect(parseClaudeSessionHead(full.slice(0, 200))?.ask).toBe('why is "this" ugly');
    });

    it('is null for a session with no ask', () => {
        expect(parseClaudeSessionHead(line({ type: 'mode' }))).toBeNull();
    });
});

describe('claudePastSessions', () => {
    it("lists a folder's sessions newest first, leaving out empty and old ones", () => {
        const dir = path.join(tmp, '.claude', 'projects', claudeProjectDir('/work/app'));
        fs.mkdirSync(dir, { recursive: true });
        const now = Date.now();
        const write = (id: string, body: string, ageMs: number) => {
            const f = path.join(dir, `${id}.jsonl`);
            fs.writeFileSync(f, body);
            fs.utimesSync(f, new Date(now - ageMs), new Date(now - ageMs));
        };
        write('old', line({ type: 'user', message: { content: 'ancient' } }), 90 * 86_400_000);
        write('a', line({ type: 'user', message: { content: 'first' } }), 60_000);
        write('b', line({ type: 'user', message: { content: 'second' } }), 1_000);
        write('empty', line({ type: 'mode' }), 2_000);
        const got = claudePastSessions([path.join(tmp, '.claude')], '/work/app', now);
        expect(got.map(s => [s.session, s.title])).toEqual([
            ['b', 'second'],
            ['a', 'first'],
        ]);
    });
});

describe('codexPastSessions', () => {
    it('groups extended Windows drive and UNC paths under the workspace folder before applying the limit', () => {
        const drive = 'C:\\work\\app';
        const extended = '\\\\?\\C:\\work\\app';
        const share = '\\\\server\\share\\app';
        const db = new Database(path.join(tmp, 'state_5.sqlite'));
        db.exec('CREATE TABLE threads (id TEXT, cwd TEXT, title TEXT, updated_at INTEGER, archived INTEGER)');
        const add = db.prepare('INSERT INTO threads VALUES (?, ?, ?, ?, 0)');
        add.run('older', drive, 'Older', 100);
        add.run('plain', drive, 'Plain', 101);
        add.run('extended', extended, 'Extended', 102);
        add.run('network', '\\\\?\\UNC\\server\\share\\app', 'Network', 103);
        add.run('other', '\\\\?\\C:\\work\\app2', 'Other', 104);
        db.close();

        const got = codexPastSessions([tmp], [drive, share], 105_000, 2);
        expect(got.get(drive)?.map(s => s.session)).toEqual(['extended', 'plain']);
        expect(got.get(share)?.map(s => s.session)).toEqual(['network']);
        expect(got.size).toBe(2);

        const exact = codexPastSessions([tmp], [extended, drive], 105_000, 1);
        expect(exact.get(extended)?.map(s => s.session)).toEqual(['extended']);
        expect(exact.get(drive)?.map(s => s.session)).toEqual(['plain']);
    });

    it("lists a folder's own threads, not side threads, exec runs, archived or empty ones", () => {
        const db = new Database(path.join(tmp, 'state_5.sqlite'));
        db.exec(
            'CREATE TABLE threads (id TEXT, cwd TEXT, title TEXT, first_user_message TEXT, name TEXT, archived INTEGER, source TEXT, thread_source TEXT, has_user_event INTEGER, created_at INTEGER, updated_at INTEGER, updated_at_ms INTEGER)'
        );
        const now = Date.now();
        const add = (id: string, cwd: string, o: Partial<{ title: string; ask: string; archived: number; source: string; thread_source: string | null; ago: number }>) =>
            db
                .prepare('INSERT INTO threads VALUES (?,?,?,?,?,?,?,?,?,?,?,?)')
                .run(id, cwd, o.title ?? '', o.ask ?? `ask ${id}`, null, o.archived ?? 0, o.source ?? 'cli', o.thread_source ?? null, 0, 0, 0, now - (o.ago ?? 0));
        add('t1', '/work/app', { title: 'Port the parser', ago: 5_000 });
        add('t2', '/work/app', { ago: 1_000 });
        add('sub', '/work/app', { thread_source: 'subagent' });
        add('ex', '/work/app', { source: 'exec' });
        add('arch', '/work/app', { archived: 1 });
        add('none', '/work/app', { title: '', ask: '' });
        add('other', '/work/other', {});
        db.close();
        const got = codexPastSessions([tmp], ['/work/app'], now);
        expect(got.get('/work/app')?.map(s => [s.session, s.title])).toEqual([
            ['t2', 'ask t2'],
            ['t1', 'Port the parser'],
        ]);
        expect(got.has('/work/other')).toBe(false);
    });
});

describe('pastChats', () => {
    it('makes rows in their workspace, leaving out sessions open or already listed', () => {
        const rows = pastChats(
            [
                { workspace_id: 'w1', workspace: 'app', folder: '/work/app' },
                { workspace_id: 'w2', workspace: 'app 2', folder: '/work/app' },
            ],
            {
                claude: () => [
                    { agent: 'claude', session: 'c1', title: 'one', updated: 10 },
                    { agent: 'claude', session: 'open', title: 'open', updated: 30 },
                ],
                codex: () => new Map([['/work/app', [{ agent: 'codex' as const, session: 'x1', title: 'two', updated: 20 }]]]),
            },
            new Set(['claude\nopen'])
        );
        expect(rows.map(r => [r.id, r.workspace_id, r.reason, r.cwd])).toEqual([
            [pastId('codex', 'x1'), 'w1', 'past', '/work/app'],
            [pastId('claude', 'c1'), 'w1', 'past', '/work/app'],
        ]);
        expect(isPastId(rows[0].id)).toBe(true);
        expect(isPastId('abc-123')).toBe(false);
    });
});

describe('agyPastSessions', () => {
    it("lists agy's conversations of a folder by their workspace URIs, leaving out sub-agents, empty and old ones (Discord: Cerk)", () => {
        const now = 1797772400000; // 2026-12-20 13:13:20 UTC
        const db = new Database(path.join(tmp, 'conversation_summaries.db'));
        db.exec(
            "CREATE TABLE `conversation_summaries` (`conversation_id` text,`title` text NOT NULL DEFAULT \"\",`preview` text NOT NULL DEFAULT \"\",`step_count` integer NOT NULL DEFAULT 0,`last_modified_time` datetime NOT NULL,`workspace_uris` text NOT NULL,`parent_conversation_id` text NOT NULL DEFAULT \"\",`nesting_depth` integer NOT NULL DEFAULT 0,PRIMARY KEY (`conversation_id`))"
        );
        const put = db.prepare('INSERT INTO conversation_summaries VALUES (?,?,?,?,?,?,?,?)');
        put.run('a1', 'Analyze Probe', 'Analyze Probe', 6, '2026-12-20 13:13:03.621627+00:00', '["file:///w"]', '', 0);
        put.run('a2', '', '  Reply   with ok ', 4, '2026-12-20 13:12:48.55062+00:00', '["file:///x","file:///w/"]', '', 0);
        put.run('a3', 'Sub', '', 3, '2026-12-20 13:12:00+00:00', '["file:///w"]', 'a1', 1);
        put.run('a4', 'Empty', '', 0, '2026-12-20 13:12:00+00:00', '["file:///w"]', '', 0);
        put.run('a6', 'Old', '', 2, '2026-01-01 00:00:00+00:00', '["file:///w"]', '', 0);
        put.run('a8', 'Space', '', 2, '2026-12-20 13:11:00+00:00', '["file:///my%20dir"]', '', 0);
        put.run('a9', 'Bad', '', 2, '2026-12-20 13:11:00+00:00', 'not json', '', 0);
        db.close();
        const got = agyPastSessions([path.join(tmp, 'missing'), tmp], ['/w', '/my dir'], now);
        expect(got.get('/w')).toEqual([
            { agent: 'agy', session: 'a1', title: 'Analyze Probe', updated: 1797772383622 },
            { agent: 'agy', session: 'a2', title: 'Reply with ok', updated: 1797772368550 },
        ]);
        expect(got.get('/my dir')?.map(s => s.session)).toEqual(['a8']);
        const rows = pastChats(
            [{ workspace_id: 'w1', workspace: 'W', folder: '/w' }],
            { claude: () => [], codex: () => new Map(), agy: fs_ => agyPastSessions([tmp], fs_, now) },
            new Set(['agy\na2'])
        );
        expect(rows.map(r => r.id)).toEqual(['past:agy:a1']);
    });
});
