import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { grokHistoryCopy, grokLines, grokSameDir, grokSessionDir, grokSessionIn, grokTool, grokUserText } from './grok-history';
import { HerdrTranscript } from './transcript';

const ID = '01a19751-b6a2-7172-b233-ebb9aaac02ba';
const CWD = '/work/app';

let root: string;
let sessions: string;
let dir: string;

function line(o: Record<string, unknown>): string {
    return `${JSON.stringify(o)}\n`;
}

const CHAT = [
    line({ type: 'system', content: 'You are Grok.' }),
    line({ type: 'user', content: [{ type: 'text', text: '<user_info>\nOS Version: macos\n</user_info>' }] }),
    line({ type: 'user', content: [{ type: 'text', text: '<system-reminder>\nskills\n</system-reminder>' }], synthetic_reason: 'skills' }),
    line({ type: 'user', content: [{ type: 'text', text: '<user_query>\nSum a.txt\n</user_query>' }], prompt_index: 0 }),
    line({ type: 'reasoning', id: 'rs_1', summary: [], encrypted_content: 'x', status: 'completed' }),
    line({
        type: 'assistant',
        content: 'Reading it.',
        tool_calls: [{ id: 'call-1', name: 'read_file', arguments: JSON.stringify({ target_file: '/work/app/a.txt' }) }],
        model_id: 'grok-4.7-build',
    }),
    line({ type: 'tool_result', tool_call_id: 'call-1', content: '1→alpha=1\n' }),
    line({ type: 'reasoning', id: 'rs_2', summary: [{ type: 'summary_text', text: 'a.txt holds 1.' }], encrypted_content: 'x' }),
    line({ type: 'assistant', content: 'The sum is **1**.', model_id: 'grok-4.7-build' }),
].join('');

beforeEach(() => {
    root = fs.mkdtempSync(path.join(os.tmpdir(), 'grok-history-'));
    sessions = path.join(root, 'sessions');
    dir = path.join(sessions, encodeURIComponent(CWD), ID);
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'chat_history.jsonl'), CHAT);
    fs.writeFileSync(path.join(dir, 'summary.json'), JSON.stringify({ info: { id: ID, cwd: CWD }, created_at: '2026-11-01T13:34:37Z' }));
    fs.writeFileSync(path.join(dir, 'rewind_points.jsonl'), line({ prompt_index: 0, created_at: '2026-11-01T13:34:40Z' }));
});

afterEach(() => {
    fs.rmSync(root, { recursive: true, force: true });
});

describe('grokUserText', () => {
    it('keeps what was typed and leaves out what Grok adds', () => {
        expect(grokUserText({ content: [{ type: 'text', text: '<user_query>\n你好\n</user_query>' }], prompt_index: 1 })).toBe('你好');
        expect(grokUserText({ content: [{ type: 'text', text: '<user_info>\nOS\n</user_info>' }] })).toBeNull();
        expect(grokUserText({ content: 'x', synthetic_reason: 'skills' })).toBeNull();
        expect(grokUserText({ content: 'plain words' })).toBe('plain words');
    });
});

describe('grokTool', () => {
    it("draws Grok's tools as Claude Code's", () => {
        expect(grokTool('run_terminal_command', { command: 'ls' })).toEqual({ name: 'Bash', input: { command: 'ls', description: undefined } });
        expect(grokTool('search_replace', { file_path: 'f', old_string: 'a', new_string: 'b' }).name).toBe('Edit');
        expect(grokTool('read_file', { target_file: 'f' }).input.file_path).toBe('f');
        expect(grokTool('scheduler_list', { a: 1 })).toEqual({ name: 'scheduler_list', input: { a: 1 } });
    });
});

describe('grokLines', () => {
    it("reads a session into Claude Code's lines", () => {
        const lines = grokLines(dir)!;
        const kinds = lines.map(l => {
            const m = l.line.message as { content: unknown };
            return `${l.line.type}:${typeof m.content === 'string' ? m.content : (m.content as { type: string }[])[0].type}`;
        });
        expect(kinds).toEqual(['user:Sum a.txt', 'assistant:text', 'assistant:tool_use', 'user:tool_result', 'assistant:thinking', 'assistant:text']);
        expect(lines[0].line.timestamp).toBe('2026-11-01T13:34:40Z');
        expect(lines[0].line.cwd).toBe(CWD);
        expect(new Set(lines.map(l => l.key)).size).toBe(lines.length);
    });

    it('waits for a line still being written', () => {
        fs.appendFileSync(path.join(dir, 'chat_history.jsonl'), '{"type":"assistant","content":"hal');
        expect(grokLines(dir)!.length).toBe(6);
    });
});

describe('finding a session', () => {
    it('by its id, and by the folder it ran in', () => {
        expect(grokSessionDir(ID, sessions)).toBe(dir);
        expect(grokSessionDir('not-an-id', sessions)).toBeNull();
        expect(grokSessionIn(CWD, 0, sessions, 'darwin')).toBe(ID);
        expect(grokSessionIn('/work/other', 0, sessions, 'darwin')).toBeNull();
        expect(grokSessionIn(CWD, Date.now() + 60_000, sessions, 'darwin')).toBeNull();
    });

    it('compares Windows folders however herdr writes them', () => {
        expect(grokSameDir('\\\\?\\C:\\Users\\me\\app', 'c:/users/me/app/', 'win32')).toBe(true);
        expect(grokSameDir('/a/b/', '/a/b', 'darwin')).toBe(true);
    });
});

describe('grokHistoryCopy', () => {
    it('makes a copy the chat reads, and only adds to it', async () => {
        const out = path.join(root, 'copies');
        const file = grokHistoryCopy(ID, sessions, out)!;
        expect(file).toBeTruthy();
        const t = new HerdrTranscript(file, null, false, 'grok');
        const first = t.readBefore(-1, 50);
        const texts = first.items.map(i => i.kind);
        expect(texts[0]).toBe('user');
        expect(texts).toContain('tool');
        const size = fs.statSync(file).size;

        // Grok writes the next turn; the copy grows from where it was.
        await new Promise(r => setTimeout(r, 5));
        fs.appendFileSync(
            path.join(dir, 'chat_history.jsonl'),
            line({ type: 'user', content: [{ type: 'text', text: '<user_query>\nagain\n</user_query>' }], prompt_index: 1 }) +
                line({ type: 'assistant', content: 'Done.' })
        );
        fs.appendFileSync(path.join(dir, 'rewind_points.jsonl'), line({ prompt_index: 1, created_at: '2026-11-01T13:40:00Z' }));
        grokHistoryCopy(ID, sessions, out);
        const all = fs.readFileSync(file, 'utf8');
        expect(fs.statSync(file).size).toBeGreaterThan(size);
        expect(all.slice(0, size)).toBe(fs.readFileSync(file, 'utf8').slice(0, size));
        expect(all.trim().split('\n').length).toBe(8);
        expect(all).toContain('"again"');
    });
});

describe("a session its agent host runs", () => {
    const NEW = '01a19751-b6a2-7172-b233-ebb9aaac02bb';
    const said = (role: string, ...content: unknown[]) => line({ role, message: { content } });

    it('is found, read and followed', () => {
        const at = path.join(root, 'agent-host', 'projects', 'work-app', 'agent-transcripts', NEW);
        fs.mkdirSync(path.join(at, 'subagents'), { recursive: true });
        fs.writeFileSync(path.join(at, 'subagents', `${ID}.jsonl`), said('user', { type: 'text', text: 'a helper' }));
        const file = path.join(at, `${NEW}.jsonl`);
        fs.writeFileSync(
            file,
            said('user', { type: 'text', text: '<user_query>\nSum a.txt\n</user_query>' }) +
                said('assistant', { type: 'text', text: 'Reading it.\n\n[REDACTED]' }, { type: 'tool_use', name: 'Read', input: { path: 'a.txt' } }),
        );
        const later = Date.now() / 1000 + 60;
        fs.utimesSync(file, later, later);
        expect(grokSessionIn(CWD, 0, sessions)).toBe(NEW);
        expect(grokSessionDir(NEW, sessions)).toBe(at);
        const read = () => {
            const t = new HerdrTranscript(grokHistoryCopy(NEW, sessions, path.join(root, 'copies'))!, null, false, 'grok');
            return t.readBefore(Number.MAX_SAFE_INTEGER, 50).items.map(i => (i.kind === 'tool' ? `${i.tool!.name}:${!!i.tool!.done}` : `${i.kind}:${i.text}`));
        };
        expect(read()).toEqual(['user:Sum a.txt', 'assistant:Reading it.', 'Read:false']);
        fs.appendFileSync(file, line({ type: 'turn_ended', status: 'success' }));
        expect(read()).toEqual(['user:Sum a.txt', 'assistant:Reading it.', 'Read:true']);
        expect(fs.readdirSync(path.join(root, 'copies'))).toEqual(['agent-host']);
    });
});
