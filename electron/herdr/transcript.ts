import { execFile, execFileSync } from 'child_process';
import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { agyDbOf, agyHistoryLines } from './agy-history';
import { agyLiveSettings, agyTime } from './agy-session';
import { codexCellOutput, parseCodexCell } from './codex-cell';
import { codexHomes } from './codex-session';
import { type LineScan, scanLines, scanSettled } from './line-scan';
import { piCustomItems } from './pi-custom';

/** One row of the chat the phone draws for an agent pane. */
export interface HerdrChatItem {
    id: string;
    kind: 'user' | 'assistant' | 'thinking' | 'tool' | 'notice' | 'recap' | 'teammate';
    time?: string;
    text?: string;
    /** `teammate`: the agent-teams teammate that sent the message. */
    from?: string;
    /**
     * `teammate`: the sender's one-line summary of the message, if it gave one.
     * `notice` of a compaction: the summary the conversation goes on from.
     */
    summary?: string;
    images?: HerdrChatImage[];
    tool?: HerdrChatTool;
    /** A user message Claude Code took in while it was working (a queued message absorbed mid-turn). */
    queued?: boolean;
    /**
     * `notice`: a slash command Claude Code ran itself (`/status`, `/skills`),
     * `input` for the command as typed, `output` for what it printed.
     */
    command?: 'input' | 'output';
    /** A pi reply still being written (pi-live.ts); the finished one comes later with the same id. */
    streaming?: boolean;
}

export interface HerdrChatTool {
    id: string;
    name: string;
    summary?: string;
    input?: Record<string, unknown>;
    result?: string;
    result_images?: HerdrChatImage[];
    is_error?: boolean;
    done: boolean;
    /** A subagent launched in the background: its call returned at once, and it runs until its meta file says it finished. */
    background?: boolean;
    /** When a background job's call was made: with the notice's time, how long it ran. */
    started_at?: string;
}

export interface HerdrChatImage {
    url: string;
    media_type: string;
}

/** A window of items ending at `end`; `start` is the cursor for the page before it (0 at the file's beginning). */
export interface HerdrChatPage {
    items: HerdrChatItem[];
    start: number;
    end: number;
}

/** A message the user sent while Claude was busy that Claude Code has not taken in yet. */
export interface HerdrQueuedMessage {
    id: string;
    text: string;
}

/** One task in the session's current todo list. */
export interface HerdrTodoItem {
    content: string;
    status: 'pending' | 'in_progress' | 'completed';
    activeForm?: string;
}

interface ContentBlock {
    type?: string;
    text?: string;
    thinking?: string;
    id?: string;
    name?: string;
    input?: Record<string, unknown>;
    tool_use_id?: string;
    content?: unknown;
    is_error?: boolean;
    source?: { type?: string; media_type?: string; data?: string };
}

export const HERDR_IMAGE_PREFIX = '/api/herdr/image/';

const MB = 1 << 20;
const NEWLINE = 0x0a;
/** How much of the file's end `pendingQueue` replays; queued messages are taken in within seconds or minutes. */
const QUEUE_TAIL = 512 * 1024;
/** How much of the file's end `agentSettings` reads: a few turns hold the latest reply. */
const SETTINGS_TAIL = 2 * MB;
/** How much of the file's end `latestTodos` scans backwards. */
const TODOS_TAIL = 8 * MB;
/** The most of a pi or Codex file's first line `agentSettings` reads for the folder. */
const HEAD_LINE_MAX = 256 * 1024;

/**
 * What a command printed whose tool_result is empty: Claude Code leaves it so
 * for a Bash call made from a script (Code Mode), and has the output only in
 * the line's toolUseResult. A line has one of those, so with several results
 * it is nobody's.
 */
function scriptedOutput(blocks: ContentBlock[], result: { stdout?: unknown; stderr?: unknown; isImage?: boolean } | undefined): string {
    if (blocks.filter(b => b?.type === 'tool_result').length !== 1 || result?.isImage === true) return '';
    return [result?.stdout, result?.stderr].filter(s => typeof s === 'string' && s).join('\n');
}

/**
 * Reads one Claude Code session file. Files grow to hundreds of megabytes, so
 * it reads pages from the end and follows appends; it never parses the whole
 * file.
 */
export class HerdrTranscript {
    constructor(
        readonly path: string,
        private readonly images: HerdrImageStore | null,
        /** A subagent's own file, where every line is a sidechain line. */
        private readonly sidechain = false,
        /**
         * Whose session file this is: Claude Code's, pi's, Codex's or
         * Antigravity's (agy). An OpenCode session is a copy in Claude
         * Code's lines (opencode-history.ts), read as Claude Code's; so is
         * a Grok Build session (grok-history.ts).
         */
        readonly format: 'claude' | 'pi' | 'codex' | 'agy' | 'opencode' | 'grok' = 'claude'
    ) {}

    /** At least `want` items (when the file has them) from the lines ending at or before `end`; `end < 0` means the end of the file. */
    readBefore(end: number, want: number): HerdrChatPage {
        const fd = fs.openSync(this.path, 'r');
        try {
            const size = fs.fstatSync(fd).size;
            if (end < 0 || end > size) end = size;
            end = completeLinesEnd(fd, end);
            // Sized to what was asked for, then grown: every item in the chunk
            // goes back, and a fixed 2 MB made a one-item read (the activity
            // times, for every pane of a computer watched through the relay)
            // send up to 2 MB of history each.
            let chunk = Math.min(2 * MB, Math.max(64 * 1024, want * 8 * 1024));
            let whole = false;
            for (;;) {
                let start = Math.max(0, end - chunk);
                let buf = readAt(fd, start, end - start);
                if (start > 0) {
                    // Drop the partial first line; it belongs to the page before.
                    const i = buf.indexOf(NEWLINE);
                    if (i < 0) {
                        buf = Buffer.alloc(0);
                        start = end;
                    } else {
                        buf = buf.subarray(i + 1);
                        start += i + 1;
                    }
                }
                const items = this.parse(buf, null, start);
                if (this.format === 'agy' && items.length > 2 * want) {
                    const page = this.agyTrim(buf, start, end, want, items.length);
                    if (page) return page;
                }
                if (start === 0 && this.format === 'agy') items.unshift(...this.agyHead());
                // Once: a record that names no summary here won't further back either.
                const cut: boolean = !whole && start > 0 && this.codexCutSummary(items);
                whole ||= cut;
                if ((items.length >= want && !cut) || start === 0 || chunk >= 256 * MB) return { items, start, end };
                chunk *= 4;
            }
        } finally {
            fs.closeSync(fd);
        }
    }

    /**
     * Whether a window may start between a compaction's summary and its
     * record: the page before would show the summary as a reply.
     */
    private codexCutSummary(items: HerdrChatItem[]): boolean {
        const first = items[0];
        return this.format === 'codex' && first?.kind === 'notice' && !!first.summary && first.id.startsWith('codex-');
    }

    /**
     * Seeds a live read with the last thing said in the items before it: a
     * summary written there may be told from a reply only by a line to come.
     */
    keepSaid(tools: Map<string, HerdrChatItem>, items: HerdrChatItem[]): void {
        const said = this.format === 'codex' ? items.findLast(item => item.kind === 'assistant') : undefined;
        if (said) tools.set(CODEX_SAID, said);
    }

    /**
     * Opening items from the start of the file (at least `want`, within
     * `maxBytes`), for finding the original user ask of a long session whose
     * tail holds only tool output or short follow-up nudges.
     */
    readHead(want: number, maxBytes = 4 * MB): HerdrChatItem[] {
        const fd = fs.openSync(this.path, 'r');
        try {
            const size = fs.fstatSync(fd).size;
            let chunk = Math.min(maxBytes, Math.max(64 * 1024, want * 8 * 1024));
            for (;;) {
                const end = Math.min(size, chunk);
                let buf = readAt(fd, 0, end);
                if (end < size) {
                    // Drop the partial last line; it continues past `end`.
                    const i = buf.lastIndexOf(NEWLINE);
                    buf = i < 0 ? Buffer.alloc(0) : buf.subarray(0, i + 1);
                }
                const items = this.parse(buf, null, 0);
                if (this.format === 'agy') items.unshift(...this.agyHead());
                if (items.length >= want || end >= size || chunk >= maxBytes) return items;
                chunk = Math.min(maxBytes, chunk * 4);
            }
        } finally {
            fs.closeSync(fd);
        }
    }

    /**
     * The last lines of `buf` (read from `start`) that hold at least `want`
     * items, as a page; null when only the whole of it does. The chunk is
     * sized for Claude Code's lines, several KB an item, and agy's run under
     * 1 KB: a 60-item page of a weeks-long agy session came back with ~550,
     * and the phone laid every one of them out at once (X: @Orz_C).
     */
    private agyTrim(buf: Buffer, start: number, end: number, want: number, have: number): HerdrChatPage | null {
        const starts: number[] = [];
        for (let pos = 0; pos < buf.length;) {
            starts.push(pos);
            const nl = buf.indexOf(NEWLINE, pos);
            if (nl < 0) break;
            pos = nl + 1;
        }
        // Lines for a little more than `want` items at the chunk's rate,
        // then twice as many until they hold enough.
        for (let n = Math.ceil(((want * starts.length) / have) * 1.25) + 1; n < starts.length; n *= 2) {
            const at = starts[starts.length - n];
            const items = this.parse(buf.subarray(at), null, start + at);
            if (items.length >= want) return { items, start: start + at, end };
        }
        return null;
    }

    /**
     * The items in complete lines after `offset`, and the offset to continue
     * from. `tools` carries tool calls seen earlier so their results attach.
     */
    readFrom(offset: number, tools: Map<string, HerdrChatItem>): { items: HerdrChatItem[]; offset: number } {
        const fd = fs.openSync(this.path, 'r');
        try {
            const size = fs.fstatSync(fd).size;
            if (size < offset) offset = 0; // the file was replaced
            if (size === offset) return { items: [], offset };
            const buf = readAt(fd, offset, size - offset);
            const i = buf.lastIndexOf(NEWLINE);
            if (i < 0) return { items: [], offset };
            let complete = buf.subarray(0, i + 1);
            if (this.format === 'agy') complete = complete.subarray(0, this.agyWaitFull(complete, offset));
            return { items: this.parse(complete, tools, offset), offset: offset + complete.length };
        } finally {
            fs.closeSync(fd);
        }
    }

    /**
     * Everything after `since` up to the end of the file's complete lines,
     * for a client that already has what came before: the latest page alone
     * left out whatever arrived beyond one page while it was away. Null when
     * `since` is not a line start in this file (another session's offset) or
     * more than `maxItems`/`maxBytes` came meanwhile; the client then takes
     * the latest page and starts over from it.
     */
    readSince(since: number, maxItems: number, maxBytes = 32 * MB): HerdrChatPage | null {
        if (!Number.isFinite(since) || since < 0) return null;
        const fd = fs.openSync(this.path, 'r');
        let buf: Buffer;
        let end: number;
        try {
            const size = fs.fstatSync(fd).size;
            if (since > size) return null;
            if (since > 0 && readAt(fd, since - 1, 1)[0] !== NEWLINE) return null;
            end = completeLinesEnd(fd, size);
            if (end < since || end - since > maxBytes) return null;
            buf = readAt(fd, since, end - since);
        } finally {
            fs.closeSync(fd);
        }
        // Results that arrive here for calls the client already has re-send
        // those calls, as the live stream does.
        const tools = new Map<string, HerdrChatItem>();
        if (since > 0) {
            const before = this.readBefore(since, 40).items;
            for (const item of before) if (item.tool && !item.tool.done) tools.set(item.tool.id, item);
            this.keepSaid(tools, before);
        }
        // A rewind among the lines since, or an index-only rewind ceiling active
        // on this file: what the client holds is the abandoned branch, which
        // merging can't take away.
        if (this.format === 'agy' && (this.agyRewindAfter(since) || this.agyHasCeiling())) return null;
        const items = this.parse(buf, tools, since);
        if (since === 0 && this.format === 'agy') items.unshift(...this.agyHead());
        if (items.length > maxItems) return null;
        return { items, start: since, end };
    }

    /**
     * The messages still waiting in Claude Code's queue, oldest first, from
     * replaying the queue-operation lines near the end of the file. Only the
     * user's own messages are returned, not task notifications.
     */
    pendingQueue(tail = QUEUE_TAIL): HerdrQueuedMessage[] {
        if (this.format !== 'claude') return [];
        const fd = fs.openSync(this.path, 'r');
        let buf: Buffer;
        try {
            const size = fs.fstatSync(fd).size;
            const start = Math.max(0, size - tail);
            buf = readAt(fd, start, size - start);
            if (start > 0) {
                const i = buf.indexOf(NEWLINE);
                buf = i < 0 ? Buffer.alloc(0) : buf.subarray(i + 1);
            }
        } finally {
            fs.closeSync(fd);
        }
        return replayQueue(buf);
    }

    /** The model and effort the session runs on now, read from the end of the file (see `readAgentSettings`). */
    agentSettings(tail = SETTINGS_TAIL): HerdrAgentSettings {
        const fd = fs.openSync(this.path, 'r');
        let buf: Buffer;
        let head = Buffer.alloc(0);
        try {
            if (this.format === 'pi' || this.format === 'codex') {
                // pi and Codex name the folder in the file's first line, which the tail may not reach.
                head = readAt(fd, 0, Math.min(HEAD_LINE_MAX, fs.fstatSync(fd).size));
                // pi keeps its opening lines too: the thinking level it
                // started on is written once, there, and a long session's
                // tail no longer reaches it (Discord: SayaGoodBye).
                const i = this.format === 'pi' ? head.lastIndexOf(NEWLINE) : head.indexOf(NEWLINE);
                head = i < 0 ? Buffer.alloc(0) : head.subarray(0, i);
            }
            const size = fs.fstatSync(fd).size;
            const start = Math.max(0, size - tail);
            buf = readAt(fd, start, size - start);
            if (start > 0) {
                const i = buf.indexOf(NEWLINE);
                buf = i < 0 ? Buffer.alloc(0) : buf.subarray(i + 1);
            }
        } finally {
            fs.closeSync(fd);
        }
        if (this.format === 'claude') return readAgentSettings(buf);
        // What agy runs on now is in its process's log; the transcript says what the latest turn ran on.
        if (this.format === 'agy') return withAgyLive(readAgySettings(buf), agyLiveSettings(this.path));
        if (this.format === 'opencode' || this.format === 'grok') {
            const out = readAgentSettings(buf);
            if (out.cwd) out.gitBranch = gitBranchOf(out.cwd) ?? out.gitBranch;
            return out;
        }
        const out = this.format === 'pi' ? readPiSettings(buf, head) : readCodexSettings(buf, head);
        // Neither records the branch as it is now: the folder's checkout says.
        if (out.cwd) out.gitBranch = gitBranchOf(out.cwd) ?? out.gitBranch;
        return out;
    }

    /**
     * Most recent todo list written by the agent across Claude Code, Codex,
     * pi/omp, OpenCode, Grok, and Agy, scanning backwards from the file's end.
     */
    latestTodos(tail = TODOS_TAIL): HerdrTodoItem[] {
        const fd = fs.openSync(this.path, 'r');
        let buf: Buffer;
        let base = 0;
        try {
            const size = fs.fstatSync(fd).size;
            let start = Math.max(0, size - tail);
            buf = readAt(fd, start, size - start);
            if (start > 0) {
                const i = buf.indexOf(NEWLINE);
                if (i < 0) {
                    buf = Buffer.alloc(0);
                    start = size;
                } else {
                    buf = buf.subarray(i + 1);
                    start += i + 1;
                }
            }
            base = start;
        } finally {
            fs.closeSync(fd);
        }
        switch (this.format) {
            case 'codex':
                return latestCodexTodos(buf);
            case 'pi':
                return latestPiTodos(buf);
            case 'agy':
                return this.latestAgyTodos(buf, base);
            default:
                return latestClaudeTodos(buf, this.sidechain);
        }
    }

    private latestAgyTodos(buf: Buffer, base: number): HerdrTodoItem[] {
        const steps: { at: number; end: number; step: number }[] = [];
        for (let pos = 0; pos < buf.length;) {
            let end = buf.indexOf(NEWLINE, pos);
            if (end < 0) end = buf.length;
            steps.push({ at: pos, end, step: agyStepOf(buf.subarray(pos, end)) });
            pos = end + 1;
        }
        const cut = base >= 0 ? this.agyCut(base) : undefined;
        let floor = Infinity;
        for (let i = steps.length - 1; i >= 0; i--) {
            const s = steps[i];
            const kept = s.step >= 0 && s.step < floor && (!cut || !cut(s.at, s.step));
            if (s.step >= 0) floor = Math.min(floor, s.step);
            if (!kept) continue;
            const raw = buf.subarray(s.at, s.end);
            if (!hasTodoHint(raw)) continue;
            let e: AgyStep;
            try {
                e = JSON.parse(raw.toString('utf8')) as AgyStep;
            } catch {
                continue;
            }
            if (!e || typeof e !== 'object') continue;
            if (agyTruncated(e)) e = agyFullStep(this.path, e) ?? e;
            if (e.type !== 'PLANNER_RESPONSE') continue;
            const calls = Array.isArray(e.tool_calls) ? e.tool_calls : [];
            for (let j = calls.length - 1; j >= 0; j--) {
                const c = calls[j];
                if (!c || typeof c !== 'object') continue;
                const mapped = agyTool(c.name ?? '', c.args ?? {});
                const todos = extractTodosFromToolInput(mapped.name, mapped.input, true);
                if (todos !== null) return todos;
            }
        }
        return [];
    }

    /**
     * Which branch of an agy conversation the file is on: '' until it was
     * rewound, then a tag that changes with each rewind, so a client holding
     * the abandoned branch starts over (see `parseAgy`).
     */
    agyBranch(): string {
        if (this.format !== 'agy') return '';
        const b = this.agyScan();
        const ceiling = agyCeilings.get(this.path);
        const last = b.rewinds[b.rewinds.length - 1];
        const parts: string[] = [];
        if (last) parts.push(`r${last.at}`);
        if (ceiling && ceiling.size === b.size) parts.push(`c${ceiling.step}`);
        return parts.join('.');
    }

    /** Whether an index-only rewind ceiling is currently active for this file. */
    agyHasCeiling(): boolean {
        if (this.format !== 'agy') return false;
        const b = this.agyScan();
        const ceiling = agyCeilings.get(this.path);
        return Boolean(ceiling && ceiling.size === b.size);
    }

    /** Whether the agy transcript turned back (a rewind) in a line at or after `offset`. */
    agyRewindAfter(offset: number): boolean {
        const b = this.agyScan();
        return b.rewinds.some(r => r.at >= offset);
    }

    /**
     * Takes what agy's conversation index says about this conversation: its
     * step count, and when the row last changed. agy's /rewind writes only
     * the index; the transcript keeps the abandoned steps until the next one
     * is appended (Discord: OLIVERRRR). A count below the transcript's last
     * step is a rewind when it fell from `prev` (seen while following), or
     * the row changed after the transcript did (the index lags the
     * transcript while agy works, never the other way round). Returns true
     * when this moved the branch.
     */
    agyIndexed(index: { count: number; at: number } | null, prev?: number): boolean {
        if (this.format !== 'agy' || !index) return false;
        const b = this.agyScan();
        let mtime = 0;
        try {
            mtime = fs.statSync(this.path).mtimeMs;
        } catch {
            return false;
        }
        const had = agyCeilings.get(this.path);
        if (had && had.size !== b.size) agyCeilings.delete(this.path);
        // A count of 0 is also what agy leaves on a conversation it never indexed.
        if (b.last < 0 || index.count < 1 || index.count > b.last) return false;
        const fell = prev !== undefined && index.count < prev;
        if (!fell && !(index.at > mtime + 500)) return false;
        const now = agyCeilings.get(this.path);
        if (now && now.step === index.count) return false;
        agyCeilings.set(this.path, { size: b.size, step: index.count });
        return true;
    }

    /** Whether a line of this agy file was left behind by a later rewind: a line after it that starts again at or before its step, or an index rewind. */
    private agyCut(base: number): ((at: number, step: number) => boolean) | undefined {
        const b = this.agyScan();
        const ceiling = agyCeilings.get(this.path);
        const top = ceiling && ceiling.size === b.size ? ceiling.step : Infinity;
        if (b.rewinds.length === 0 && top === Infinity) return undefined;
        return (rel, step) => {
            if (step >= top) return true;
            const at = base + rel;
            for (const r of b.rewinds) if (r.at > at && r.step <= step) return true;
            return false;
        };
    }

    /**
     * How much of `buf` (new lines from `offset`) to read now: up to a step
     * cut short whose whole copy agy hasn't written to transcript_full.jsonl
     * yet, for a few seconds, so the stream doesn't send the cut reply for good.
     */
    private agyWaitFull(buf: Buffer, offset: number): number {
        if (!fs.existsSync(agyFullPath(this.path))) return buf.length;
        for (let pos = 0; pos < buf.length;) {
            let nl = buf.indexOf(NEWLINE, pos);
            if (nl < 0) nl = buf.length;
            const e = agyLineTruncated(buf.subarray(pos, nl));
            if (e && !agyFullStep(this.path, e)) {
                const key = `${this.path}\0${offset + pos}`;
                const since = agyFullWaits.get(key) ?? Date.now();
                if (Date.now() - since >= AGY_FULL_WAIT_MS) {
                    agyFullWaits.delete(key);
                } else {
                    agyFullWaits.set(key, since);
                    if (agyFullWaits.size > 64) agyFullWaits.delete(agyFullWaits.keys().next().value as string);
                    return pos;
                }
            }
            pos = nl + 1;
        }
        return buf.length;
    }

    /**
     * The steps of the agy conversation from before the file's first line,
     * from agy's own database: a conversation begun in the Antigravity app
     * and resumed in a pane has a transcript only from the resume on
     * (Discord: sukkk). Empty when the file starts at the first step.
     */
    private agyHead(): HerdrChatItem[] {
        const first = agyFirstStep(this.path);
        if (first === 0 || first === -2) return [];
        const lines = agyHistoryLines(agyDbOf(this.path), first < 0 ? Infinity : first);
        return lines.length ? parseAgy(lines, null) : [];
    }

    /** The agy file's step indexes, read once and then as it grows. */
    private agyScan(): AgyBranches {
        let b = agyIndexes.get(this.path);
        const fd = fs.openSync(this.path, 'r');
        try {
            const size = fs.fstatSync(fd).size;
            if (!b || size < b.scanned) b = { scanned: 0, size: 0, last: -1, rewinds: [] };
            const end = completeLinesEnd(fd, size);
            let pos = b.scanned;
            while (pos < end) {
                const len = Math.min(8 * MB, end - pos);
                const buf = readAt(fd, pos, len);
                let lineEnd = buf.lastIndexOf(NEWLINE);
                if (lineEnd < 0) {
                    // One line longer than the chunk: read it whole.
                    const whole = readAt(fd, pos, end - pos);
                    lineEnd = whole.indexOf(NEWLINE);
                    if (lineEnd < 0) break;
                    agyScanLines(b, whole.subarray(0, lineEnd + 1), pos);
                    pos += lineEnd + 1;
                    continue;
                }
                agyScanLines(b, buf.subarray(0, lineEnd + 1), pos);
                pos += lineEnd + 1;
            }
            b.scanned = pos;
            b.size = size;
            agyIndexes.set(this.path, b);
            return b;
        } finally {
            fs.closeSync(fd);
        }
    }

    /** Recorded truncated agy steps whose file offset lies in `[fromOffset, toOffset)`. */
    agyPendingIn(fromOffset: number, toOffset: number): AgyPendingFull[] {
        if (this.format !== 'agy') return [];
        const list = agyUnresolved.get(this.path);
        if (!list?.length) return [];
        const now = Date.now();
        return list
            .filter(p => now - p.at <= AGY_PENDING_MAX_AGE_MS && p.offset >= fromOffset && p.offset < toOffset)
            .map(p => ({ ...p, toolItem: p.toolItem ? { ...p.toolItem, tool: p.toolItem.tool ? { ...p.toolItem.tool } : undefined } : undefined }));
    }

    /** Re-checks pending truncated agy steps against transcript_full.jsonl and returns upgraded items + remaining pending steps. */
    agyUpgradePending(
        pending: AgyPendingFull[],
        tools: Map<string, HerdrChatItem> | null
    ): { upgraded: HerdrChatItem[]; remaining: AgyPendingFull[] } {
        if (this.format !== 'agy' || pending.length === 0) return { upgraded: [], remaining: [] };
        const now = Date.now();
        if (!fs.existsSync(agyFullPath(this.path))) {
            const remaining: AgyPendingFull[] = [];
            for (const p of pending) {
                if (now - p.at <= AGY_PENDING_MAX_AGE_MS) remaining.push(p);
                else agyForgetPending(this.path, p.offset);
            }
            return { upgraded: [], remaining };
        }
        let b: AgyBranches;
        try {
            b = this.agyScan();
        } catch {
            return { upgraded: [], remaining: pending };
        }
        const ceiling = agyCeilings.get(this.path);
        const top = ceiling && ceiling.size === b.size ? ceiling.step : Infinity;
        const isCut = (at: number, step: number) => {
            if (step >= top) return true;
            for (const r of b.rewinds) if (r.at > at && r.step <= step) return true;
            return false;
        };
        const upgraded: HerdrChatItem[] = [];
        const remaining: AgyPendingFull[] = [];
        for (const p of pending) {
            if (now - p.at > AGY_PENDING_MAX_AGE_MS || p.offset >= b.size || isCut(p.offset, p.step)) {
                agyForgetPending(this.path, p.offset);
                continue;
            }
            let e: AgyStep;
            try {
                e = JSON.parse(p.raw.toString('utf8')) as AgyStep;
            } catch {
                agyForgetPending(this.path, p.offset);
                continue;
            }
            const full = agyFullStep(this.path, e);
            if (!full) {
                remaining.push(p);
                continue;
            }
            agyForgetPending(this.path, p.offset);
            if (p.type === 'GENERIC') {
                if (p.toolItem?.tool) {
                    const item = (tools && tools.get(p.toolItem.tool.id)) || { ...p.toolItem, tool: { ...p.toolItem.tool } };
                    if (item.tool) {
                        agyApplyGenericResult(item, full);
                        upgraded.push({ ...item, tool: { ...item.tool } });
                    }
                }
                continue;
            }
            const items = parseAgy(Buffer.from(JSON.stringify(full) + '\n', 'utf8'), null);
            for (const it of items) {
                if (it.tool && tools) {
                    const prev = tools.get(it.tool.id);
                    if (prev?.tool?.done) {
                        it.tool.result = prev.tool.result;
                        it.tool.result_images = prev.tool.result_images;
                        it.tool.is_error = prev.tool.is_error;
                        it.tool.done = true;
                    }
                    tools.set(it.tool.id, { ...it, tool: { ...it.tool } });
                }
                upgraded.push(it);
            }
        }
        return { upgraded, remaining };
    }

    private agyNotePending(offset: number, raw: Buffer, e: AgyStep, toolItem?: HerdrChatItem): void {
        if (typeof e.step_index !== 'number' || raw.length === 0) return;
        const entry: AgyPendingFull = {
            offset,
            step: e.step_index,
            type: e.type ?? '',
            raw: Buffer.from(raw),
            toolItem: toolItem ? { ...toolItem, tool: toolItem.tool ? { ...toolItem.tool } : undefined } : undefined,
            at: Date.now(),
        };
        const list = agyUnresolved.get(this.path) ?? [];
        const idx = list.findIndex(p => p.offset === offset);
        if (idx >= 0) {
            list[idx] = entry;
        } else {
            list.push(entry);
            if (list.length > 32) list.splice(0, list.length - 32);
        }
        agyUnresolved.set(this.path, list);
        if (agyUnresolved.size > 64) agyUnresolved.delete(agyUnresolved.keys().next().value as string);
    }

    /**
     * Turns transcript lines into items. A tool result updates its call's item
     * in place; when the call is in `tools` (from an earlier read) the updated
     * call is emitted again with the same ID.
     */
    parse(buf: Buffer, tools: Map<string, HerdrChatItem> | null, base = -1): HerdrChatItem[] {
        if (this.format === 'pi') return this.parsePi(buf, tools);
        if (this.format === 'codex') return this.parseCodex(buf, tools);
        if (this.format === 'agy')
            return parseAgy(
                buf,
                tools,
                base >= 0 ? this.agyCut(base) : undefined,
                e => agyFullStep(this.path, e),
                base >= 0 ? (rel, raw, e, toolItem) => this.agyNotePending(base + rel, raw, e, toolItem) : undefined
            );
        const out: HerdrChatItem[] = [];
        const local = new Map<string, HerdrChatItem>();
        const emitted = new Set<string>();
        let pos = 0;
        while (pos < buf.length) {
            let nl = buf.indexOf(NEWLINE, pos);
            if (nl < 0) nl = buf.length;
            const line = buf.subarray(pos, nl);
            // Where this line starts in the file, when known.
            const lineOffset = base >= 0 ? base + pos : -1;
            pos = nl + 1;
            const queued = line.indexOf('"queued_command"') >= 0;
            const recap = line.indexOf('"away_summary"') >= 0;
            const command = line.indexOf('"local_command"') >= 0;
            const info = line.indexOf('"informational"') >= 0;
            if (!queued && !recap && !command && !info && line.indexOf('"message"') < 0) continue;
            let e: {
                type?: string;
                subtype?: string;
                content?: unknown;
                uuid?: string;
                timestamp?: string;
                isSidechain?: boolean;
                isMeta?: boolean;
                level?: string;
                isCompactSummary?: boolean;
                isVisibleInTranscriptOnly?: boolean;
                message?: { content?: unknown };
                attachment?: QueuedCommand;
                toolUseResult?: { isAsync?: boolean; status?: string; stdout?: unknown; stderr?: unknown; isImage?: boolean };
            };
            try {
                e = JSON.parse(line.toString('utf8'));
            } catch {
                continue;
            }
            if (queued && e?.type === 'attachment' && !e.isSidechain) {
                const item = this.queuedItem(e.uuid ?? '', e.timestamp || undefined, e.attachment);
                if (item) out.push(item);
                continue;
            }
            // The recap Claude Code writes when the user comes back to an idle
            // session: where things stand and what's next.
            if (recap && e?.type === 'system' && e.subtype === 'away_summary' && !e.isSidechain) {
                // Claude Code ends each recap with a hint for its own UI.
                const text = typeof e.content === 'string' ? e.content.replace(/\s*\(disable recaps in \/config\)\s*$/, '').trim() : '';
                if (text) out.push({ id: e.uuid ?? '', kind: 'recap', time: e.timestamp || undefined, text: truncate(text, 4000) });
                continue;
            }
            // Claude Code 2.1 writes the slash commands it runs itself (`/skills`,
            // `/context`) and what they print as `local_command` system records,
            // where earlier versions wrote user records; both read the same.
            if (command && e?.type === 'system' && e.subtype === 'local_command' && !e.isSidechain && !e.isMeta) {
                if (typeof e.content === 'string') out.push(...userItems(e.uuid ?? '', e.timestamp || undefined, e.content, []));
                continue;
            }
            // What Claude Code says about the input itself, such as "Unknown
            // command: /chat-sse" for a message that starts with a slash. The
            // input is not recorded at all then; without this the message just
            // vanished from the chat (Discord: oreoft).
            if (info && e?.type === 'system' && e.subtype === 'informational' && !e.isSidechain && !e.isMeta) {
                const text = typeof e.content === 'string' ? e.content.replace(RE_ANSI, '').trim() : '';
                if (text && (e.level === 'warning' || e.level === 'error')) {
                    out.push({ id: e.uuid ?? '', kind: 'notice', time: e.timestamp || undefined, text: truncate(text, 2000) });
                }
                continue;
            }
            if (!e || (e.isSidechain && !this.sidechain) || e.isMeta || (e.type !== 'user' && e.type !== 'assistant')) continue;
            // The summary Claude Code writes when it compacts the context is a
            // user message to the model, not something the user said.
            if (e.isCompactSummary) {
                out.push({ id: e.uuid ?? '', kind: 'notice', time: e.timestamp || undefined, text: 'Context compacted' });
                continue;
            }
            if (e.isVisibleInTranscriptOnly) continue;
            const content = e.message?.content;
            const blocks: ContentBlock[] =
                typeof content === 'string' ? [{ type: 'text', text: content }] : Array.isArray(content) ? (content as ContentBlock[]) : [];
            if (blocks.length === 0) continue;
            const uuid = e.uuid ?? '';
            const time = e.timestamp || undefined;
            const userText: string[] = [];
            const userImages: HerdrChatImage[] = [];
            blocks.forEach((b, i) => {
                if (!b || typeof b !== 'object') return;
                const id = i > 0 ? `${uuid}:${i}` : uuid;
                if (e.type === 'assistant' && b.type === 'text') {
                    const text = (b.text ?? '').trim();
                    if (text) out.push({ id, kind: 'assistant', time, text });
                } else if (e.type === 'assistant' && b.type === 'thinking') {
                    const text = (b.thinking ?? '').trim();
                    if (text) out.push({ id, kind: 'thinking', time, text: truncate(text, 8000) });
                } else if (e.type === 'assistant' && b.type === 'tool_use') {
                    const name = b.name ?? '';
                    const item: HerdrChatItem = {
                        id,
                        kind: 'tool',
                        time,
                        tool: { id: b.id ?? '', name, summary: toolSummary(name, b.input ?? {}) || undefined, input: trimInput(b.input), done: false },
                    };
                    local.set(b.id ?? '', item);
                    out.push(item);
                } else if (b.type === 'tool_result') {
                    const key = b.tool_use_id ?? '';
                    let item = local.get(key);
                    if (!item && tools) {
                        item = tools.get(key);
                        if (item && !emitted.has(item.id)) {
                            emitted.add(item.id);
                            out.push(item);
                        }
                    }
                    if (!item?.tool) return;
                    // A background subagent: this result only says it started.
                    if (
                        (item.tool.name === 'Agent' || item.tool.name === 'Task') &&
                        (e.toolUseResult?.isAsync === true || e.toolUseResult?.status === 'async_launched')
                    ) {
                        item.tool.background = true;
                        item.tool.done = false;
                        return;
                    }
                    const content = this.resultContent(b.content);
                    const images = content.images;
                    const text = content.text || images.length || item.tool.name !== 'Bash' ? content.text : scriptedOutput(blocks, e.toolUseResult);
                    item.tool.result = truncateResult(text, 6000) || undefined;
                    item.tool.result_images = images.length ? images : undefined;
                    item.tool.is_error = b.is_error || undefined;
                    item.tool.done = true;
                } else if (e.type === 'user' && b.type === 'text') {
                    userText.push(b.text ?? '');
                } else if (e.type === 'user' && b.type === 'image') {
                    const img = this.storeImage(b);
                    if (img) userImages.push(img);
                }
            });
            if (userText.length || userImages.length) {
                const raw = userText.join('\n');
                const items = userItems(uuid, time, raw, userImages);
                // A background job's end: what it ran and what it printed, for the card to open to.
                if (items.length === 1 && items[0].kind === 'notice' && raw.includes('<task-notification>')) {
                    const job = this.backgroundJob(raw, lineOffset);
                    if (job) items[0].tool = job;
                }
                out.push(...items);
            }
        }
        if (tools) for (const [k, v] of local) tools.set(k, v);
        // Copies, so later results don't change items already sent.
        return out.map(item => (item.tool ? { ...item, tool: { ...item.tool } } : { ...item }));
    }

    /**
     * The same for a pi session file: a `message` line per user, assistant
     * and tool-result message, tool calls inside the assistant's content.
     * pi's tools are given the names and inputs of Claude Code's matching
     * tools, so the phone draws them the same way.
     */
    /**
     * The items of pi's message being written (pi-live.ts), marked
     * `streaming`, with the ids the finished message will have.
     */
    parsePiLive(message: { timestamp?: number }): HerdrChatItem[] {
        if (!Number.isSafeInteger(message.timestamp)) return [];
        const line = JSON.stringify({ type: 'message', id: '', timestamp: new Date(message.timestamp!).toISOString(), message });
        return this.parsePi(Buffer.from(line), null).map(item => ({ ...item, streaming: true }));
    }

    private parsePi(buf: Buffer, tools: Map<string, HerdrChatItem> | null): HerdrChatItem[] {
        const out: HerdrChatItem[] = [];
        const local = new Map<string, HerdrChatItem>();
        const emitted = new Set<string>();
        let pos = 0;
        while (pos < buf.length) {
            let nl = buf.indexOf(NEWLINE, pos);
            if (nl < 0) nl = buf.length;
            const line = buf.subarray(pos, nl);
            pos = nl + 1;
            let e: {
                type?: string;
                id?: string;
                timestamp?: string;
                customType?: string;
                display?: boolean;
                content?: string | PiContent[];
                details?: unknown;
                message?: PiMessage;
            };
            try {
                e = JSON.parse(line.toString('utf8'));
            } catch {
                continue;
            }
            const uuid = e?.id ?? '';
            const time = e?.timestamp || undefined;
            if (e?.type === 'compaction') {
                out.push({ id: uuid, kind: 'notice', time, text: 'Context compacted' });
                continue;
            }
            if (e?.type === 'custom_message') {
                if (e.display) {
                    const blocks: PiContent[] = typeof e.content === 'string' ? [{ type: 'text', text: e.content }] : Array.isArray(e.content) ? e.content : [];
                    const texts: string[] = [];
                    const images: HerdrChatImage[] = [];
                    for (const b of blocks) {
                        if (b?.type === 'text') texts.push(b.text ?? '');
                        else if (b?.type === 'image') {
                            const img = this.storePiImage(b);
                            if (img) images.push(img);
                        }
                    }
                    out.push(...piCustomItems(uuid, time, e.customType ?? '', texts.join('\n'), images, e.details));
                }
                continue;
            }
            const m = e?.type === 'message' ? e.message : undefined;
            if (!m || typeof m !== 'object') continue;
            const blocks: PiContent[] = typeof m.content === 'string' ? [{ type: 'text', text: m.content }] : Array.isArray(m.content) ? m.content : [];
            switch (m.role) {
                case 'user': {
                    const texts: string[] = [];
                    const images: HerdrChatImage[] = [];
                    for (const b of blocks) {
                        if (b?.type === 'text') texts.push(b.text ?? '');
                        else if (b?.type === 'image') {
                            const img = this.storePiImage(b);
                            if (img) images.push(img);
                        }
                    }
                    out.push(...userItems(uuid, time, texts.join('\n'), images));
                    break;
                }
                case 'assistant': {
                    // Named for the message, not its line: the message being written has the same ids (pi-live.ts).
                    const base = piMessageId(uuid, m);
                    blocks.forEach((b, i) => {
                        if (!b || typeof b !== 'object') return;
                        const id = i > 0 ? `${base}:${i}` : base;
                        if (b.type === 'text') {
                            const text = (b.text ?? '').trim();
                            if (text) out.push({ id, kind: 'assistant', time, text });
                        } else if (b.type === 'thinking' && !b.redacted) {
                            const text = (b.thinking ?? '').trim();
                            if (text) out.push({ id, kind: 'thinking', time, text: truncate(text, 8000) });
                        } else if (b.type === 'toolCall') {
                            const { name, input } = piTool(b.name ?? '', b.arguments ?? {});
                            const item: HerdrChatItem = {
                                id,
                                kind: 'tool',
                                time,
                                tool: { id: b.id ?? '', name, summary: toolSummary(name, input) || undefined, input: trimInput(input), done: false },
                            };
                            local.set(b.id ?? '', item);
                            out.push(item);
                        }
                    });
                    if (m.stopReason === 'error' && m.errorMessage) {
                        out.push({ id: `${base}:error`, kind: 'notice', time, text: truncate(m.errorMessage, 2000) });
                    } else if (m.stopReason === 'aborted') {
                        out.push({ id: `${base}:aborted`, kind: 'notice', time, text: 'Interrupted' });
                    }
                    break;
                }
                case 'toolResult': {
                    const key = m.toolCallId ?? '';
                    let item = local.get(key);
                    if (!item && tools) {
                        item = tools.get(key);
                        if (item && !emitted.has(item.id)) {
                            emitted.add(item.id);
                            out.push(item);
                        }
                    }
                    if (!item?.tool) break;
                    const texts: string[] = [];
                    const images: HerdrChatImage[] = [];
                    for (const b of blocks) {
                        if (b?.type === 'text') texts.push(b.text ?? '');
                        else if (b?.type === 'image') {
                            const img = this.storePiImage(b);
                            if (img) images.push(img);
                        }
                    }
                    const input = piResultInput(item.tool.name, item.tool.input, m.details);
                    if (input) {
                        if (item.tool.name === 'Edit' && Array.isArray(input.edits)) item.tool.name = 'MultiEdit';
                        item.tool.input = trimInput(input);
                        if (!item.tool.summary) item.tool.summary = toolSummary(item.tool.name, item.tool.input ?? {}) || undefined;
                    }
                    item.tool.result = truncateResult(piResultText(item.tool.name, texts.join('\n'), m.details, item.tool.input, Boolean(m.isError)), 6000) || undefined;
                    item.tool.result_images = images.length ? images : undefined;
                    item.tool.is_error = m.isError || undefined;
                    item.tool.done = true;
                    break;
                }
                case 'bashExecution':
                    // A command the user ran with `!`.
                    out.push({
                        id: uuid,
                        kind: 'tool',
                        time,
                        tool: {
                            id: uuid,
                            name: 'Bash',
                            summary: toolSummary('Bash', { command: m.command ?? '' }) || undefined,
                            input: { command: m.command ?? '' },
                            result: truncateResult((m.output ?? '').replace(RE_ANSI, ''), 6000) || undefined,
                            is_error: (m.exitCode !== undefined && m.exitCode !== 0) || m.cancelled || undefined,
                            done: true,
                        },
                    });
                    break;
                case 'custom':
                    if (m.display) {
                        const texts: string[] = [];
                        const images: HerdrChatImage[] = [];
                        for (const b of blocks) {
                            if (b?.type === 'text') texts.push(b.text ?? '');
                            else if (b?.type === 'image') {
                                const img = this.storePiImage(b);
                                if (img) images.push(img);
                            }
                        }
                        out.push(...piCustomItems(uuid, time, m.customType ?? '', texts.join('\n'), images, m.details));
                    }
                    break;
                case 'compactionSummary':
                    out.push({ id: uuid, kind: 'notice', time, text: 'Context compacted' });
                    break;
            }
        }
        if (tools) for (const [k, v] of local) tools.set(k, v);
        return out.map(item => (item.tool ? { ...item, tool: { ...item.tool } } : { ...item }));
    }

    /**
     * The same for a Codex rollout file: Responses API items, one per line
     * (`response_item`), with tool calls and their outputs as items of
     * their own. Shell calls are drawn as Claude Code's Bash.
     */
    private parseCodex(buf: Buffer, tools: Map<string, HerdrChatItem> | null): HerdrChatItem[] {
        const out: HerdrChatItem[] = [];
        const local = new Map<string, HerdrChatItem>();
        const emitted = new Set<string>();
        // An item from an earlier read that this one changed goes out again.
        const touch = (item: HerdrChatItem) => {
            if ((item.tool && local.get(item.tool.id) === item) || emitted.has(item.id)) return;
            emitted.add(item.id);
            out.push(item);
        };
        let pos = 0;
        while (pos < buf.length) {
            let nl = buf.indexOf(NEWLINE, pos);
            if (nl < 0) nl = buf.length;
            const line = buf.subarray(pos, nl);
            pos = nl + 1;
            if (
                line.indexOf('"response_item"') < 0 &&
                line.indexOf('"turn_aborted"') < 0 &&
                line.indexOf('"compacted"') < 0 &&
                line.indexOf('"CommandExecution"') < 0
            )
                continue;
            let e: { type?: string; timestamp?: string; payload?: CodexItem };
            try {
                e = JSON.parse(line.toString('utf8'));
            } catch {
                continue;
            }
            const p = e?.payload;
            if (!p || typeof p !== 'object') continue;
            const time = e.timestamp || undefined;
            // Not every item carries an ID; the line itself is stable.
            const id = p.id || 'codex-' + crypto.createHash('sha1').update(line).digest('hex').slice(0, 16);
            if (e.type === 'compacted') {
                codexCompacted(id, time, typeof p.message === 'string' ? p.message : '', out, local, tools);
                continue;
            }
            if (e.type === 'event_msg') {
                if (p.type === 'turn_aborted') out.push({ id, kind: 'notice', time, text: 'Interrupted' });
                // Not at a turn's end: a command can finish after it (an
                // interrupt doesn't stop one in the background), and reports
                // so then.
                if (p.type === 'item_completed' && p.item?.type === 'CommandExecution') this.codexCommandRan(p.item, time, out, local, tools, touch);
                continue;
            }
            if (e.type !== 'response_item') continue;
            // Code mode: a JavaScript cell that runs the model's tools.
            if (p.type === 'custom_tool_call' && p.name === 'exec') {
                const callId = p.call_id ?? id;
                const cell = parseCodexCell(typeof p.input === 'string' ? p.input : '');
                if (cell.commands.length > 0) {
                    // Each command it starts is a Bash call of its own; what
                    // it ran and printed comes with its CommandExecution.
                    cell.commands.forEach((c, i) => {
                        if (c.justification !== undefined)
                            out.push({
                                id: `${callId}#${i}:ask`,
                                kind: 'notice',
                                time,
                                text: c.justification ? `Codex asks to run outside the sandbox: ${c.justification}` : 'Codex asks to run outside the sandbox',
                            });
                        const input = { command: c.command, ...(c.justification !== undefined ? { justification: c.justification } : {}) };
                        const item: HerdrChatItem = {
                            id: `${id}#${i}`,
                            kind: 'tool',
                            time,
                            tool: { id: `${callId}#${i}`, name: 'Bash', summary: toolSummary('Bash', input) || undefined, input: trimInput(input), done: false },
                        };
                        local.set(item.tool!.id, item);
                        out.push(item);
                    });
                    continue;
                }
                // Checking on commands still running: the TUI shows nothing for it.
                if (cell.polls) continue;
                const name = cell.tools[0] ?? 'exec';
                const input = { input: p.input ?? '' };
                const item: HerdrChatItem = { id, kind: 'tool', time, tool: { id: callId, name, summary: toolSummary(name, input) || undefined, input: trimInput(input), done: false } };
                local.set(callId, item);
                out.push(item);
                continue;
            }
            // A cell that handed back early names itself; what it does after
            // comes back to the `wait` on it, pictures and all (Discord: tangcuyu).
            if (p.type === 'custom_tool_call_output' && p.call_id) {
                const cellId = codexRunningCell(p.output);
                if (cellId) local.set(`cell:${cellId}`, { id: `cell:${cellId}`, kind: 'tool', tool: { id: p.call_id, name: 'codex-cell', done: true } });
            }
            if (p.type === 'function_call' && p.name === 'wait') {
                const cellId = codexWaitCell(p.arguments);
                const mark = cellId ? (local.get(`cell:${cellId}`) ?? tools?.get(`cell:${cellId}`)) : undefined;
                if (mark && p.call_id) local.set(`wait:${p.call_id}`, mark);
                continue;
            }
            if (p.type === 'function_call_output' && p.call_id) {
                const mark = local.get(`wait:${p.call_id}`) ?? tools?.get(`wait:${p.call_id}`);
                if (mark?.tool) {
                    this.codexCellWaited(mark.tool.id, p, out, local, tools, touch, emitted);
                    continue;
                }
            }
            if (p.type === 'custom_tool_call_output' && this.codexCellEnded(p, out, local, tools, touch)) continue;
            switch (p.type) {
                case 'message': {
                    const blocks = Array.isArray(p.content) ? p.content : [];
                    const text = blocks
                        .filter(b => b?.type === 'input_text' || b?.type === 'output_text')
                        .map(b => b.text ?? '')
                        .join('\n');
                    if (p.role === 'user') {
                        // Codex's own context, sent as user messages.
                        if (text.trimStart().startsWith('# AGENTS.md instructions') || isCodexContext(text)) break;
                        const images = blocks.flatMap(b => (b?.type === 'input_image' ? (this.storeDataUrl(b.image_url) ?? []) : []));
                        const item = userItem(id, time, text, images);
                        if (item) out.push(item);
                    } else if (p.role === 'assistant') {
                        // Codex hides `<oai-mem-citation>…</oai-mem-citation>` in its TUI/event
                        // stream, but writes the raw markup into rollout `response_item` text.
                        const cleaned = stripCodexCitations(text).trim();
                        // The approval reviewer's verdict, wherever Codex wrote it.
                        if (cleaned && !isGuardianAssessment(cleaned)) {
                            const item: HerdrChatItem = { id, kind: 'assistant', time, text: cleaned };
                            local.set(CODEX_SAID, item);
                            out.push(item);
                        }
                    }
                    break;
                }
                case 'reasoning': {
                    const text = (p.summary ?? [])
                        .map(b => b?.text ?? '')
                        .join('\n\n')
                        .trim();
                    if (text) out.push({ id, kind: 'thinking', time, text: truncate(text, 8000) });
                    break;
                }
                case 'function_call':
                case 'custom_tool_call':
                case 'local_shell_call': {
                    const { name, input } = codexTool(p);
                    const callId = p.call_id ?? id;
                    const item: HerdrChatItem = {
                        id,
                        kind: 'tool',
                        time,
                        tool: {
                            id: callId,
                            name,
                            summary: toolSummary(name, input) || undefined,
                            input: trimInput(input),
                            done: p.type === 'local_shell_call' && p.status === 'completed',
                        },
                    };
                    local.set(callId, item);
                    out.push(item);
                    break;
                }
                case 'function_call_output':
                case 'custom_tool_call_output': {
                    const key = p.call_id ?? '';
                    let item = local.get(key);
                    if (!item && tools) {
                        item = tools.get(key);
                        if (item && !emitted.has(item.id)) {
                            emitted.add(item.id);
                            out.push(item);
                        }
                    }
                    if (!item?.tool) break;
                    const { text, images, failed } = this.codexOutput(p.output);
                    // A code-mode cell's output, under Codex's header.
                    const cell = codexCellOutput(text);
                    item.tool.result = truncateResult(cell.text.replace(RE_ANSI, ''), 6000) || undefined;
                    item.tool.result_images = images.length ? images : undefined;
                    item.tool.is_error = failed || cell.state === 'failed' || undefined;
                    item.tool.done = true;
                    break;
                }
            }
        }
        if (tools) for (const [k, v] of local) tools.set(k, v);
        return out.map(item => (item.tool ? { ...item, tool: { ...item.tool } } : { ...item }));
    }

    /**
     * A command a code-mode cell started has finished (an `item_completed`
     * CommandExecution): the Bash call the cell showed for it gets what it
     * printed, matched by its command (or, when the cell built it in a way
     * not read, the first such call still running). One that asked to leave
     * the sandbox ran, so the user approved it.
     */
    private codexCommandRan(
        x: CodexCommandExecution,
        time: string | undefined,
        out: HerdrChatItem[],
        local: Map<string, HerdrChatItem>,
        tools: Map<string, HerdrChatItem> | null,
        touch: (item: HerdrChatItem) => void
    ): void {
        const { input } = codexTool({ type: 'local_shell_call', action: { command: Array.isArray(x.command) ? x.command : [] } });
        const command = String(input.command ?? '');
        const cwd = codexFileUrlPath(x.cwd);
        // In the order the cells asked for them (by time, then place in the cell).
        const place = (i: HerdrChatItem) => {
            const id = i.tool!.id;
            const k = id.lastIndexOf('#');
            return { time: i.time ?? '', call: id.slice(0, k), n: Number(id.slice(k + 1)) };
        };
        const open = [...(tools?.values() ?? []), ...local.values()]
            .filter(i => i.tool?.name === 'Bash' && !i.tool.done && /#\d+$/.test(i.tool.id) && typeof i.tool.input?.command === 'string')
            .sort((a, b) => {
                const x = place(a);
                const y = place(b);
                return x.time < y.time ? -1 : x.time > y.time ? 1 : x.call < y.call ? -1 : x.call > y.call ? 1 : x.n - y.n;
            });
        // A command longer than a call's input keeps is matched cut as it was.
        const asked = truncate(command, 4000);
        let item = open.find(i => i.tool!.input!.command === asked) ?? open.find(i => i.tool!.input!.command === '');
        if (!item) {
            const key = x.id || 'codex-exec-' + crypto.createHash('sha1').update(command).digest('hex').slice(0, 16);
            if (local.has(key) || tools?.has(key)) return;
            item = { id: key, kind: 'tool', time, tool: { id: key, name: 'Bash', input: {}, done: false } };
            local.set(key, item);
            out.push(item);
        } else touch(item);
        const tool = item.tool!;
        const justification = tool.input?.justification;
        tool.input = trimInput({ ...tool.input, command, ...(cwd ? { cwd } : {}) });
        tool.summary = toolSummary('Bash', tool.input ?? {}) || undefined;
        const output = typeof x.aggregated_output === 'string' ? x.aggregated_output : '';
        const exit = typeof x.exit_code === 'number' ? x.exit_code : null;
        const failed = x.status === 'failed' || x.status === 'declined' || (exit !== null && exit !== 0);
        tool.result = truncateResult(output.replace(RE_ANSI, ''), 6000) || (failed && exit !== null ? `Exited (status ${exit})` : undefined);
        tool.is_error = failed || undefined;
        tool.done = true;
        if (justification !== undefined)
            out.push({
                id: `${tool.id}:${x.status === 'declined' ? 'declined' : 'approved'}`,
                kind: 'notice',
                time,
                text: x.status === 'declined' ? `You declined Codex's request to run ${command}` : `You approved Codex to run ${command}`,
            });
    }

    /**
     * A code-mode cell that ran commands has handed back. Its commands report
     * for themselves (one may run on in the background long after), so only
     * a request to leave the sandbox the user refused ends here: it never ran.
     * False when the output is not such a cell's.
     */
    /** What a cell that handed back early did after: its `wait` came back. */
    private codexCellWaited(
        callId: string,
        p: CodexItem,
        out: HerdrChatItem[],
        local: Map<string, HerdrChatItem>,
        tools: Map<string, HerdrChatItem> | null,
        touch: (item: HerdrChatItem) => void,
        emitted: Set<string>
    ): void {
        if (this.codexCellEnded({ ...p, call_id: callId }, out, local, tools, touch)) return;
        let item = local.get(callId);
        if (!item && tools) {
            item = tools.get(callId);
            if (item && !emitted.has(item.id)) {
                emitted.add(item.id);
                out.push(item);
            }
        }
        if (!item?.tool) return;
        const { text, images, failed } = this.codexOutput(p.output);
        const cell = codexCellOutput(text);
        const result = truncateResult(cell.text.replace(RE_ANSI, '').trim(), 6000);
        if (result) item.tool.result = item.tool.result ? truncateResult(`${item.tool.result}\n${result}`, 6000) : result;
        if (images.length) item.tool.result_images = [...(item.tool.result_images ?? []), ...images];
        item.tool.is_error = failed || cell.state === 'failed' || item.tool.is_error || undefined;
        item.tool.done = true;
    }

    private codexCellEnded(
        p: CodexItem,
        out: HerdrChatItem[],
        local: Map<string, HerdrChatItem>,
        tools: Map<string, HerdrChatItem> | null,
        touch: (item: HerdrChatItem) => void
    ): boolean {
        const callId = p.call_id ?? '';
        const mine: HerdrChatItem[] = [];
        for (let i = 0; ; i++) {
            const item = local.get(`${callId}#${i}`) ?? tools?.get(`${callId}#${i}`);
            if (!item) break;
            mine.push(item);
        }
        if (mine.length === 0) return false;
        const output = this.codexOutput(p.output);
        const cell = codexCellOutput(output.text);
        // The pictures it looked at (view_image) come back in the cell's
        // output, not with any one command: a tool of their own shows them
        // (Discord: tangcuyu).
        if (output.images.length > 0) {
            const key = `${callId}#img`;
            const seen = local.get(key) ?? tools?.get(key);
            const last = mine[mine.length - 1];
            const img: HerdrChatItem = seen ?? {
                id: `${last.id.replace(/#\d+$/, '')}#img`,
                kind: 'tool',
                time: last.time,
                tool: { id: key, name: 'view_image', done: true },
            };
            img.tool!.result_images = output.images;
            img.tool!.done = true;
            if (seen) touch(img);
            else {
                local.set(key, img);
                out.push(img);
            }
        }
        // A cell that ran its commands itself reports each of them here, by
        // its place in the cell: that is the only word a command started in
        // `Promise.allSettled` gets when Codex never writes an
        // `item_completed` for it (it did not, when the turn was cut short).
        for (const r of cell.results) {
            if (r.running) continue;
            const item = local.get(`${callId}#${r.index}`) ?? tools?.get(`${callId}#${r.index}`);
            if (!item?.tool || item.tool.done) continue;
            const exit = r.exit_code;
            // Only a reason: it never ran. One that asked to leave the
            // sandbox was refused, and says so below.
            const unrun = exit === undefined && r.output === undefined;
            if (unrun && item.tool.input?.justification !== undefined) continue;
            item.tool.result = truncateResult((r.output ?? r.reason ?? '').replace(RE_ANSI, ''), 6000) || (exit ? `Exited (status ${exit})` : undefined);
            item.tool.is_error = (exit !== undefined && exit !== 0) || unrun || undefined;
            item.tool.done = true;
            touch(item);
        }
        if (cell.state === 'running' || !/\b(rejected|declined|denied) by (the )?user\b|\buser (rejected|declined|denied)\b/i.test(cell.text)) return true;
        for (const item of mine) {
            const tool = item.tool!;
            if (tool.done || tool.input?.justification === undefined) continue;
            tool.done = true;
            tool.is_error = true;
            tool.result = truncateResult(cell.text.replace(RE_ANSI, ''), 6000) || undefined;
            touch(item);
            out.push({ id: `${tool.id}:declined`, kind: 'notice', time: item.time, text: `You declined Codex's request to run ${String(tool.input.command ?? '')}`.trim() });
        }
        return true;
    }

    /** A tool's output: plain text, `{output, metadata}` JSON, or content blocks. */
    private codexOutput(raw: unknown): { text: string; images: HerdrChatImage[]; failed: boolean } {
        if (Array.isArray(raw)) {
            const blocks = raw as CodexContent[];
            return {
                text: blocks
                    .filter(b => b?.type === 'input_text' || b?.type === 'output_text')
                    .map(b => b.text ?? '')
                    .join('\n'),
                images: blocks.flatMap(b => (b?.type === 'input_image' ? (this.storeDataUrl(b.image_url) ?? []) : [])),
                failed: false,
            };
        }
        if (typeof raw !== 'string') return { text: '', images: [], failed: false };
        if (raw.startsWith('{')) {
            try {
                const o = JSON.parse(raw) as { output?: unknown; metadata?: { exit_code?: number } };
                if (typeof o.output === 'string') return { text: o.output, images: [], failed: (o.metadata?.exit_code ?? 0) !== 0 };
            } catch {
                /* plain text that starts with a brace */
            }
        }
        const exit = /^Exit code: (\d+)/m.exec(raw);
        return { text: raw, images: [], failed: !!exit && exit[1] !== '0' };
    }

    private storeDataUrl(url: string | undefined): HerdrChatImage | null {
        const m = url ? /^data:(image\/[a-z+.-]+);base64,(.*)$/s.exec(url) : null;
        if (!m || !this.images) return null;
        const name = this.images.put(m[2], m[1]);
        return name ? { url: HERDR_IMAGE_PREFIX + name, media_type: m[1] } : null;
    }

    private storePiImage(b: PiContent): HerdrChatImage | null {
        if (!b.data || !b.mimeType || !this.images) return null;
        if (b.data.startsWith(BLOB_REF_PREFIX)) {
            const m = RE_BLOB_REF.exec(b.data);
            if (!m) return null;
            const raw = readPiBlob(this.path, m[1], b.mimeType);
            if (!raw) return null;
            const name = this.images.putRaw(raw, b.mimeType);
            return name ? { url: HERDR_IMAGE_PREFIX + name, media_type: b.mimeType } : null;
        }
        const name = this.images.put(b.data, b.mimeType);
        return name ? { url: HERDR_IMAGE_PREFIX + name, media_type: b.mimeType } : null;
    }

    /**
     * A message the user sent while Claude was working, which Claude Code
     * absorbed mid-turn. It is recorded only as this attachment, never as a
     * user line. Task notifications and agent hand-backs arrive the same way
     * and are skipped.
     */
    /**
     * What a finished background job ran and printed: the call that started
     * it (found in this file by the ID its result named) and the tail of its
     * output file, as a Bash call the phone can show.
     */
    private backgroundJob(raw: string, at = -1): HerdrChatTool | null {
        const taskId = /<task-id>\s*([A-Za-z0-9_-]{1,64})\s*<\/task-id>/.exec(raw)?.[1];
        const outputFile = /<output-file>\s*([^<\n]+?)\s*<\/output-file>/.exec(raw)?.[1];
        const inline = /<result>([\s\S]*?)<\/result>/.exec(raw)?.[1];
        const knownUse = /<tool-use-id>\s*([A-Za-z0-9_-]{1,128})\s*<\/tool-use-id>/.exec(raw)?.[1];
        const call = taskId ? this.backgroundCall(taskId, knownUse, at) : null;
        // A subagent's notification carries its final report inline, and
        // its output file is its own JSONL transcript, never shown raw.
        let result = inline ? unescapeXml(inline).trim() : '';
        if (!result && outputFile) result = readOutputTail(unescapeXml(outputFile));
        if (!call && !result) return null;
        const input: Record<string, unknown> = {};
        const command = call?.input.command;
        if (typeof command === 'string') input.command = truncate(command, 4000);
        for (const k of ['description', 'prompt'] as const) {
            const v = call?.input[k];
            if (typeof command !== 'string' && typeof v === 'string') input[k] = truncate(v, 4000);
        }
        return {
            id: taskId ?? '',
            name: typeof command === 'string' ? 'Bash' : (call?.name ?? 'Bash'),
            input: Object.keys(input).length ? input : undefined,
            result: truncateResult(result, 6000) || undefined,
            done: true,
            started_at: call?.time,
        };
    }

    /**
     * The tool call whose result said it started background job `taskId`,
     * looked for back from `at`, where its notification is (the file's end
     * when not known).
     */
    private backgroundCall(taskId: string, knownUse?: string, at = -1): { name: string; input: Record<string, unknown>; time?: string } | null {
        const index = scanLines(jobIndexes, this.path, freshJobIndex, indexJobLine);
        if (jobIndexes.size > 32) jobIndexes.delete(jobIndexes.keys().next().value as string);
        // Still being read: the call shows once it is (a 7 GB session takes seconds).
        if (!index) return null;
        const entries = index.state.jobs.get(taskId) ?? [];
        let job: JobEntry | undefined;
        for (let i = entries.length - 1; i >= 0 && !job; i--) {
            const e = entries[i];
            if ((at < 0 || e.at < at) && (!knownUse || e.use === knownUse)) job = e;
        }
        const useId = job?.use ?? knownUse;
        if (!useId) return null;
        const key = `${this.path}\0${useId}`;
        if (backgroundCalls.has(key)) return backgroundCalls.get(key) ?? null;
        let found: { name: string; input: Record<string, unknown>; time?: string } | null = null;
        let fd: number | undefined;
        try {
            fd = fs.openSync(this.path, 'r');
            const size = fs.fstatSync(fd).size;
            let callAt = job?.callAt ?? -1;
            if (callAt < 0) {
                // Not seen by the index (its start was cut off): look back
                // for it a little, a chunk at a time.
                const from = job ? job.at : at >= 0 && at <= size ? at : size;
                const needle = Buffer.from(`"id":"${useId}"`);
                callAt = lastIndexBefore(fd, [needle], Math.min(size, from + needle.length), Math.max(0, from - JOB_LOOKBACK));
            }
            if (callAt >= 0) {
                const callLine = JSON.parse(lineAt(fd, callAt, size).line.toString('utf8'));
                const use = (Array.isArray(callLine?.message?.content) ? (callLine.message.content as ContentBlock[]) : []).find(
                    b => b?.type === 'tool_use' && b.id === useId
                );
                if (use)
                    found = {
                        name: use.name ?? '',
                        input: use.input ?? {},
                        time: typeof callLine?.timestamp === 'string' ? callLine.timestamp : undefined,
                    };
            }
        } catch {
            found = null;
        } finally {
            if (fd !== undefined) fs.closeSync(fd);
        }
        backgroundCalls.set(key, found);
        if (backgroundCalls.size > 5000) backgroundCalls.delete(backgroundCalls.keys().next().value as string);
        return found;
    }

    private queuedItem(id: string, time: string | undefined, a: QueuedCommand | undefined): HerdrChatItem | null {
        if (!a || a.type !== 'queued_command') return null;
        if (a.origin && a.origin.kind !== 'human') return null;
        if (a.commandMode && a.commandMode !== 'prompt') return null;
        const blocks: ContentBlock[] = typeof a.prompt === 'string' ? [{ type: 'text', text: a.prompt }] : Array.isArray(a.prompt) ? a.prompt : [];
        const texts: string[] = [];
        const images: HerdrChatImage[] = [];
        for (const b of blocks) {
            if (b?.type === 'text') texts.push(b.text ?? '');
            else if (b?.type === 'image') {
                const img = this.storeImage(b);
                if (img) images.push(img);
            }
        }
        const text = texts.join('\n');
        if (isMachineMessage(text)) return null;
        const item = userItem(id, time, text, images);
        if (item?.kind === 'user') item.queued = true;
        return item;
    }

    private resultContent(raw: unknown): { text: string; images: HerdrChatImage[] } {
        if (typeof raw === 'string') return { text: raw, images: [] };
        if (!Array.isArray(raw)) return { text: '', images: [] };
        const texts: string[] = [];
        const images: HerdrChatImage[] = [];
        for (const b of raw as ContentBlock[]) {
            if (b?.type === 'text') texts.push(b.text ?? '');
            else if (b?.type === 'image') {
                const img = this.storeImage(b);
                if (img) images.push(img);
            }
        }
        return { text: texts.join('\n'), images };
    }

    private storeImage(b: ContentBlock): HerdrChatImage | null {
        const src = b.source;
        if (!src || src.type !== 'base64' || !src.data || !src.media_type || !this.images) return null;
        const name = this.images.put(src.data, src.media_type);
        return name ? { url: HERDR_IMAGE_PREFIX + name, media_type: src.media_type } : null;
    }
}

function readAt(fd: number, position: number, length: number): Buffer {
    const buf = Buffer.alloc(length);
    let read = 0;
    while (read < length) {
        const n = fs.readSync(fd, buf, read, length - read, position + read);
        if (n === 0) break;
        read += n;
    }
    return buf.subarray(0, read);
}

/** Moves `end` back to just after the last newline, so a line still being written is read on the next poll. */
function completeLinesEnd(fd: number, end: number): number {
    const step = 64 * 1024;
    let hi = end;
    while (hi > 0 && end - hi < 64 * MB) {
        const lo = Math.max(0, hi - step);
        const buf = readAt(fd, lo, hi - lo);
        const i = buf.lastIndexOf(NEWLINE);
        if (i >= 0) return lo + i + 1;
        hi = lo;
    }
    return end;
}

interface QueuedCommand {
    type?: string;
    prompt?: string | ContentBlock[];
    commandMode?: string;
    origin?: { kind?: string };
}

/**
 * Replays queue-operation lines: `enqueue` adds a message, `remove` takes out
 * the oldest one with the same content, and `dequeue` takes the next one.
 * Claude Code runs the user's messages before task notifications, so
 * `dequeue` takes the oldest of the user's messages when there is one. Other
 * operations are ignored. When the window starts after an enqueue its
 * dequeue can take a later message, so a mistake hides a message rather than
 * leaving a stale one.
 */
export function replayQueue(buf: Buffer): HerdrQueuedMessage[] {
    const queue: { time: string; content: string; human: boolean }[] = [];
    let pos = 0;
    for (;;) {
        const at = buf.indexOf('"queue-operation"', pos);
        if (at < 0) break;
        const lineStart = buf.lastIndexOf(NEWLINE, at) + 1;
        const nl = buf.indexOf(NEWLINE, at);
        if (nl < 0) break; // still being written
        pos = nl + 1;
        let e: { type?: string; operation?: string; timestamp?: string; content?: unknown };
        try {
            e = JSON.parse(buf.subarray(lineStart, nl).toString('utf8'));
        } catch {
            continue;
        }
        if (e?.type !== 'queue-operation') continue;
        const content = typeof e.content === 'string' ? e.content : '';
        if (e.operation === 'enqueue') {
            queue.push({ time: e.timestamp ?? '', content, human: !isMachineMessage(content) && userItem('', undefined, content, [])?.kind === 'user' });
        } else if (e.operation === 'dequeue') {
            const i = queue.findIndex(q => q.human);
            queue.splice(i < 0 ? 0 : i, 1);
        } else if (e.operation === 'remove') {
            const i = queue.findIndex(q => q.content === content);
            if (i >= 0) queue.splice(i, 1);
        }
    }
    return queue
        .filter(q => q.human)
        .map(q => ({
            id: crypto.createHash('sha1').update(q.time).update('\0').update(q.content).digest('hex').slice(0, 16),
            text: q.content.replace(RE_SYSTEM_REMINDER, '').trim(),
        }));
}

/** What a Claude Code session runs on, for the phone's model and effort picker and the desktop chat's info row; null when the file doesn't say. */
export interface HerdrAgentSettings {
    /** A model ID from the latest reply ("claude-opus-5-5"), or the name `/model` set since ("Opus 5.5"). */
    model: string | null;
    /** The level `/effort` set last ("high"). */
    effort: string | null;
    /** The folder the session works in, as the latest record says. */
    cwd: string | null;
    /** The git branch Claude Code recorded with that folder. */
    gitBranch: string | null;
    /** The permission mode it was last switched to ("default", "plan", "acceptEdits", "bypassPermissions", "auto"). */
    permissionMode: string | null;
    /** The tokens the latest reply's request held (input plus cache), null after a compaction it hasn't answered since. */
    contextTokens: number | null;
    /** Whose `model` is (OpenCode, which has one name from several); left out when the transcript doesn't say. */
    modelProvider?: string;
}

export const NO_AGENT_SETTINGS: HerdrAgentSettings = {
    model: null,
    effort: null,
    cwd: null,
    gitBranch: null,
    permissionMode: null,
    contextTokens: null,
};

// Older Claude Code printed "Set model to opus (claude-opus-4-6)", without backticks.
const RE_SET_MODEL = /<local-command-stdout>(?:Set model to|Kept model as) (?:`([^`]+)`|([^\s<]+))/;
const RE_SET_EFFORT = /<local-command-stdout>Set effort level to ([A-Za-z]+)/;

const tokenCount = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : 0);

/**
 * Walks the lines from the newest: the latest main-chain reply names the
 * model and effort it ran on, unless a `/model` or `/effort` came after it;
 * its usage is how full the context is. The newest record with a `cwd` names
 * the folder and branch, and the newest `permission-mode` record (or user
 * record carrying one) the permission mode. Only lines that can hold a field
 * still unknown are parsed.
 */
export function readAgentSettings(buf: Buffer): HerdrAgentSettings {
    const out: HerdrAgentSettings = { ...NO_AGENT_SETTINGS };
    // Whether the context's size is settled: by a reply's usage, or by a compaction after the last one.
    let contextKnown = false;
    let permissionKnown = false;
    // A switch to a model with no level says so: an older one isn't looked for.
    let noEffort = false;
    let end = buf.length;
    const done = () => out.model !== null && (out.effort !== null || noEffort) && out.cwd !== null && permissionKnown && contextKnown;
    while (end > 0 && !done()) {
        const start = buf.lastIndexOf(NEWLINE, end - 1) + 1;
        const line = buf.subarray(start, end).toString('utf8');
        end = start > 0 ? start - 1 : 0;
        const wanted =
            ((out.model === null || (out.effort === null && !noEffort)) &&
                (line.includes('<local-command-stdout>') || line.includes('"model_switched"'))) ||
            ((out.model === null || out.effort === null || !contextKnown) && line.includes('"type":"assistant"')) ||
            (!contextKnown && line.includes('"compact_boundary"')) ||
            (out.cwd === null && line.includes('"cwd"')) ||
            (!permissionKnown && line.includes('"permissionMode"'));
        if (!wanted) continue;
        let e: {
            type?: string;
            subtype?: string;
            content?: unknown;
            isSidechain?: boolean;
            effort?: unknown;
            cwd?: unknown;
            gitBranch?: unknown;
            permissionMode?: unknown;
            message?: { model?: unknown; content?: unknown; usage?: Record<string, unknown> };
            model?: unknown;
            provider?: unknown;
        };
        try {
            e = JSON.parse(line);
        } catch {
            continue; // still being written
        }
        if (!e || typeof e !== 'object' || e.isSidechain) continue;
        if (out.cwd === null && typeof e.cwd === 'string' && e.cwd) {
            out.cwd = e.cwd;
            out.gitBranch = typeof e.gitBranch === 'string' && e.gitBranch ? e.gitBranch : null;
        }
        if (!permissionKnown && (e.type === 'permission-mode' || e.type === 'user') && typeof e.permissionMode === 'string' && e.permissionMode) {
            out.permissionMode = e.permissionMode;
            permissionKnown = true;
        }
        if (e.type === 'system' && e.subtype === 'compact_boundary') contextKnown = true;
        const provider = typeof e.provider === 'string' ? e.provider : '';
        if (e.type === 'system' && e.subtype === 'model_switched') {
            // OpenCode's (Emitter.switched)
            if (out.model === null && typeof e.model === 'string' && e.model) {
                out.model = e.model;
                out.modelProvider = provider;
            }
            if (out.effort === null && !noEffort) {
                if (typeof e.effort === 'string' && e.effort) out.effort = e.effort.toLowerCase();
                else noEffort = true;
            }
            continue;
        }
        if (e.type === 'assistant') {
            const m = e.message?.model;
            const real = typeof m === 'string' && !!m && !m.startsWith('<');
            if (out.model === null && real) {
                out.model = m as string;
                if (provider) out.modelProvider = provider;
            }
            if (out.effort === null && !noEffort && typeof e.effort === 'string' && e.effort) out.effort = e.effort.toLowerCase();
            const u = e.message?.usage;
            if (!contextKnown && real && u && typeof u === 'object') {
                const tokens = tokenCount(u.input_tokens) + tokenCount(u.cache_read_input_tokens) + tokenCount(u.cache_creation_input_tokens);
                if (tokens > 0) {
                    out.contextTokens = tokens;
                    contextKnown = true;
                }
            }
        } else {
            // Claude Code 2.1 writes a command's output as a `local_command` system record; earlier ones as a user record.
            const text =
                e.type === 'user' && typeof e.message?.content === 'string'
                    ? e.message.content
                    : e.type === 'system' && typeof e.content === 'string'
                      ? e.content
                      : null;
            if (text === null) continue;
            if (out.model === null) {
                const m = RE_SET_MODEL.exec(text);
                out.model = m ? (m[1] ?? m[2]) : null;
            }
            if (out.effort === null && !noEffort) out.effort = RE_SET_EFFORT.exec(text)?.[1]?.toLowerCase() ?? null;
        }
    }
    return out;
}

const parseLine = (line: string): Record<string, any> | null => {
    try {
        const e = JSON.parse(line);
        return e && typeof e === 'object' && !Array.isArray(e) ? e : null;
    } catch {
        return null; // still being written
    }
};

const str = (v: unknown): string | null => (typeof v === 'string' && v ? v : null);

/**
 * What pi's footer shows, from a pi session file: the model (the newest
 * `model_change` or reply), the thinking level ("off" shows none), the
 * folder from the session header, and the tokens the latest reply's request
 * held, null after a compaction it hasn't answered since. `head` is the
 * file's first line, for the folder when `buf` (its end) starts later.
 */
export function readPiSettings(buf: Buffer, head: Buffer = Buffer.alloc(0)): HerdrAgentSettings {
    const out: HerdrAgentSettings = { ...NO_AGENT_SETTINGS };
    let effortKnown = false;
    let contextKnown = false;
    let end = buf.length;
    while (end > 0 && !(out.model !== null && effortKnown && contextKnown && out.cwd !== null)) {
        const start = buf.lastIndexOf(NEWLINE, end - 1) + 1;
        const line = buf.subarray(start, end).toString('utf8');
        end = start > 0 ? start - 1 : 0;
        const e = parseLine(line);
        if (!e) continue;
        if (e.type === 'session') {
            if (out.cwd === null) out.cwd = str(e.cwd);
        } else if (e.type === 'model_change') {
            if (out.model === null) out.model = str(e.modelId) ?? str(e.model);
        } else if (e.type === 'thinking_level_change') {
            if (!effortKnown && str(e.thinkingLevel)) {
                out.effort = e.thinkingLevel === 'off' ? null : String(e.thinkingLevel).toLowerCase();
                effortKnown = true;
            }
        } else if (e.type === 'compaction') {
            contextKnown = true;
        } else if (e.type === 'message' && e.message && typeof e.message === 'object' && e.message.role === 'assistant') {
            const m = e.message;
            if (out.model === null) out.model = str(m.model);
            if (!effortKnown && str(m.thinkingLevel)) {
                out.effort = m.thinkingLevel === 'off' ? null : String(m.thinkingLevel).toLowerCase();
                effortKnown = true;
            }
            const u = m.usage;
            if (!contextKnown && m.stopReason !== 'error' && m.stopReason !== 'aborted' && u && typeof u === 'object') {
                const explicit = tokenCount(u.contextTokens);
                if (explicit > 0) {
                    out.contextTokens = explicit;
                    contextKnown = true;
                } else {
                    const inp = tokenCount(u.input);
                    const cr = tokenCount(u.cacheRead);
                    const cw = tokenCount(u.cacheWrite);
                    const outTok = tokenCount(u.output);
                    const tokens = inp + cr + cw;
                    // Skip synthetic 1-token cacheRead placeholders emitted on split tool-call records.
                    if (tokens > 0 && !(inp === 0 && outTok === 0 && cw === 0 && cr <= 1)) {
                        out.contextTokens = tokens;
                        contextKnown = true;
                    }
                }
            }
        }
    }
    if (out.cwd !== null && effortKnown && out.model !== null) return out;
    // The file's opening lines: the session header, initial model, and the
    // thinking level the session started on, which pi/omp write once and only
    // again on a change, so a long session's tail may hold none of them.
    let headEffort: string | null | undefined;
    let headModel: string | null | undefined;
    for (const line of head.toString('utf8').split('\n')) {
        const e = parseLine(line);
        if (e?.type === 'session' && out.cwd === null) out.cwd = str(e.cwd);
        else if (e?.type === 'model_change') {
            const m = str(e.modelId) ?? str(e.model);
            if (m !== null) headModel = m;
        } else if (e?.type === 'thinking_level_change' && str(e.thinkingLevel)) {
            headEffort = e.thinkingLevel === 'off' ? null : String(e.thinkingLevel).toLowerCase();
        }
    }
    if (!effortKnown && headEffort !== undefined) out.effort = headEffort;
    if (out.model === null && headModel !== undefined) out.model = headModel;
    return out;
}

/**
 * What Codex's status line shows, from a Codex rollout: the model, effort
 * and folder of the newest `turn_context`, or of the newest
 * `thread_settings_applied` where that came later (`/model` writes one at
 * once, the next turn's context only follows), the branch the session started
 * on, and the input the latest `token_count` reported (Codex counts cached
 * input in it), null after a compaction it hasn't counted since. `head` is
 * the file's first line, the `session_meta`.
 */
export function readCodexSettings(buf: Buffer, head: Buffer = Buffer.alloc(0)): HerdrAgentSettings {
    const out: HerdrAgentSettings = { ...NO_AGENT_SETTINGS };
    let turnKnown = false;
    let contextKnown = false;
    let end = buf.length;
    while (end > 0 && !(turnKnown && contextKnown)) {
        const start = buf.lastIndexOf(NEWLINE, end - 1) + 1;
        const line = buf.subarray(start, end).toString('utf8');
        end = start > 0 ? start - 1 : 0;
        const turn = !turnKnown && (line.includes('"turn_context"') || line.includes('"thread_settings_applied"'));
        const wanted = turn || (!contextKnown && (line.includes('"token_count"') || line.includes('"compacted"')));
        if (!wanted) continue;
        const e = parseLine(line);
        const p = e?.payload;
        if (!p || typeof p !== 'object') continue;
        if (e!.type === 'turn_context' && !turnKnown) {
            out.model = str(p.model);
            out.effort = str(p.effort)?.toLowerCase() ?? null;
            out.cwd = str(p.cwd);
            turnKnown = true;
        } else if (e!.type === 'event_msg' && p.type === 'thread_settings_applied' && !turnKnown && str(p.thread_settings?.model)) {
            out.model = str(p.thread_settings.model);
            out.effort = str(p.thread_settings.reasoning_effort)?.toLowerCase() ?? null;
            out.cwd = str(p.thread_settings.cwd);
            turnKnown = true;
        } else if (e!.type === 'compacted') {
            contextKnown = true;
        } else if (e!.type === 'event_msg' && p.type === 'token_count' && !contextKnown) {
            const tokens = tokenCount(p.info?.last_token_usage?.input_tokens);
            if (tokens > 0) {
                out.contextTokens = tokens;
                contextKnown = true;
            }
        }
    }
    const meta = parseLine(head.toString('utf8'));
    if (meta?.type === 'session_meta' && meta.payload && typeof meta.payload === 'object') {
        if (out.cwd === null) out.cwd = str(meta.payload.cwd);
        if (out.cwd === str(meta.payload.cwd)) out.gitBranch = str(meta.payload.git?.branch);
    }
    return out;
}

/** The levels agy's model names end with, as `/effort` takes them: "Gemini 4 Neon (High)" runs Gemini 4 Neon at high. */
const AGY_LEVELS = ['low', 'medium', 'high', 'xhigh', 'max'];

/** A model's name in agy ("Gemini 4 Neon (High)") as the model and the level it holds; a name without one is the model whole. */
export function agyModelOf(label: string): { model: string; effort: string | null } {
    const name = label.trim();
    const m = /^(.*\S)\s*\(([A-Za-z]+)\)$/.exec(name);
    if (m && AGY_LEVELS.includes(m[2].toLowerCase())) return { model: m[1], effort: m[2].toLowerCase() };
    return { model: name, effort: null };
}

/** A model ID in agy's transcript ("gemini-4-neon-high"), split the same way. */
export function agyModelIdOf(id: string): { model: string; effort: string | null } {
    const m = /^(.+)-([a-z]+)$/.exec(id.trim());
    if (m && AGY_LEVELS.includes(m[2])) return { model: m[1], effort: m[2] };
    return { model: id.trim(), effort: null };
}

/** A name as its model ID would spell it: "Claude Opus 5.5 (Low)" as "claude-opus-5-5-low". */
const agySlug = (label: string) =>
    label
        .toLowerCase()
        .replace(/[^a-z0-9]+/g, '-')
        .replace(/^-+|-+$/g, '');

/** agy's mode as Claude Code's permission modes name them: '' is the default, "accept-edits" acceptEdits. */
export function agyPermissionMode(mode: string): string {
    const m = mode.trim().toLowerCase();
    if (!m || m === 'default') return 'default';
    if (m === 'accept-edits' || m === 'acceptedits') return 'acceptEdits';
    return m;
}

const RE_AGY_SELECTION = /The user changed setting `Model Selection` from [\s\S]*? to ([^\n]+?)\.(?: |\n|$)/;

/**
 * What an agy conversation's latest turn ran on, from its transcript: the
 * newest reply's model ID ("gemini-4-neon-high", the level in it) and its
 * request's tokens (input plus cache read); the name a model change last
 * gave it ("Gemini 4 Neon (High)", in the next message the user sent)
 * stands for the same model where it spells that ID. No mode: agy writes
 * none there.
 */
export function readAgySettings(buf: Buffer): HerdrAgentSettings {
    const out: HerdrAgentSettings = { ...NO_AGENT_SETTINGS };
    let id: string | null = null;
    let label: string | null = null;
    let contextKnown = false;
    let end = buf.length;
    while (end > 0 && !(label !== null && contextKnown)) {
        const start = buf.lastIndexOf(NEWLINE, end - 1) + 1;
        const line = buf.subarray(start, end).toString('utf8');
        end = start > 0 ? start - 1 : 0;
        const reply = !contextKnown && line.includes('PLANNER_RESPONSE');
        const change = label === null && line.includes('Model Selection');
        if (!reply && !change) continue;
        const e = parseLine(line);
        if (!e) continue;
        if (reply && e.type === 'PLANNER_RESPONSE') {
            if (id === null) id = str(e.model);
            const tokens = tokenCount(e.input_tokens) + tokenCount(e.cache_read_tokens);
            if (tokens > 0) {
                out.contextTokens = tokens;
                contextKnown = true;
            }
        } else if (change && e.type === 'USER_INPUT' && typeof e.content === 'string') {
            const m = RE_AGY_SELECTION.exec(e.content);
            if (m && m[1] !== 'None') label = m[1].trim();
        }
    }
    // A reply after the change ran on the model it names, unless its ID is another's.
    const name = label !== null && (id === null || agySlug(label) === id || id.endsWith('-' + agySlug(label))) ? label : null;
    const picked = name !== null ? agyModelOf(name) : id !== null ? agyModelIdOf(id) : null;
    if (picked) {
        out.model = picked.model;
        out.effort = picked.effort;
    }
    return out;
}

/** The transcript's settings with what agy's log says it runs on now laid over them. */
export function withAgyLive(out: HerdrAgentSettings, live: { label: string | null; mode: string | null } | null): HerdrAgentSettings {
    if (live?.label) {
        const { model, effort } = agyModelOf(live.label);
        out.model = model;
        out.effort = effort;
    }
    if (live && live.mode !== null) out.permissionMode = agyPermissionMode(live.mode);
    return out;
}

/** The branch checked out in `dir`'s repository, from its HEAD; null when detached or not a repository. */
export function gitBranchOf(dir: string): string | null {
    for (let d = dir, i = 0; i < 64; i++) {
        const dotGit = path.join(d, '.git');
        let gitDir: string | null = null;
        try {
            const st = fs.statSync(dotGit);
            if (st.isDirectory()) gitDir = dotGit;
            else {
                // A worktree or submodule: ".git" is a file naming the real one.
                const m = /^gitdir:\s*(.+?)\s*$/m.exec(fs.readFileSync(dotGit, 'utf8'));
                if (m) gitDir = path.resolve(d, m[1]);
            }
        } catch {
            /* not here */
        }
        if (gitDir) {
            try {
                const m = /^ref:\s*refs\/heads\/(.+?)\s*$/.exec(fs.readFileSync(path.join(gitDir, 'HEAD'), 'utf8'));
                return m ? m[1] : null;
            } catch {
                return null;
            }
        }
        const up = path.dirname(d);
        if (up === d) return null;
        d = up;
    }
    return null;
}

const RE_LEADING_TAG = /^\s*<([a-z][a-z0-9_-]*)[\s>]/;

/** Harness records that open with a tag, such as `<task-notification>` or `<agent-message from="…">`; a paste the user made is theirs. */
function isMachineMessage(text: string): boolean {
    const m = RE_LEADING_TAG.exec(text);
    return !!m && m[1] !== 'pasted_content' && text.includes(`</${m[1]}>`);
}

const RE_SYSTEM_REMINDER = /<system-reminder>[\s\S]*?<\/system-reminder>/g;
const RE_CODEX_MEM_CITATION = /<oai-mem-citation>[\s\S]*?<\/oai-mem-citation>/g;

/** Marks the last thing Codex said, by the key it has in the map of calls. */
const CODEX_SAID = 'codex:said';

/**
 * A context's compaction. Done on the computer (any provider but OpenAI's own),
 * it writes the summary the conversation goes on from as a reply like any
 * other, then this record with the same text after a preface of Codex's. That
 * reply becomes the marker, with the text inside, so pages of notes to itself
 * aren't read as an answer (X: elespitter).
 */
function codexCompacted(
    id: string,
    time: string | undefined,
    message: string,
    out: HerdrChatItem[],
    local: Map<string, HerdrChatItem>,
    tools: Map<string, HerdrChatItem> | null
): void {
    const text = 'Context compacted';
    let summary = stripCodexCitations(message).trim();
    if (!summary) {
        // Done by OpenAI's servers, which hand back no text.
        out.push({ id, kind: 'notice', time, text });
        return;
    }
    const said = local.get(CODEX_SAID) ?? tools?.get(CODEX_SAID);
    if (said?.text && `\n${summary}`.endsWith(`\n${said.text}`)) {
        const marker: HerdrChatItem = { id: said.id, kind: 'notice', time: said.time, summary: said.text, text };
        const at = local.get(CODEX_SAID) === said ? out.lastIndexOf(said) : -1;
        // Sent in an earlier read (-1): it goes out again under its id.
        if (at >= 0) out[at] = marker;
        else out.push(marker);
        local.delete(CODEX_SAID);
        tools?.delete(CODEX_SAID);
        return;
    }
    if (summary.startsWith('Another language model started') && summary.includes('\n')) summary = summary.slice(summary.indexOf('\n') + 1).trim();
    out.push({ id, kind: 'notice', time, summary, text });
}

/** Strip Codex's hidden memory-citation XML blocks from assistant rollout text. */
export function stripCodexCitations(text: string): string {
    return text.replace(RE_CODEX_MEM_CITATION, '');
}
const RE_COMMAND_NAME = /<command-name>([\s\S]*?)<\/command-name>/;
const RE_COMMAND_ARGS = /<command-args>([\s\S]*?)<\/command-args>/;
const RE_COMMAND_OUT = /<local-command-(?:stdout|stderr)>([\s\S]*?)<\/local-command-(?:stdout|stderr)>/;
/** A notification's summary is XML-escaped: `2&gt;&amp;1` is `2>&1`. */
function unescapeXml(text: string): string {
    return text
        .replace(/&lt;/g, '<')
        .replace(/&gt;/g, '>')
        .replace(/&quot;/g, '"')
        .replace(/&apos;/g, "'")
        .replace(/&amp;/g, '&');
}

/** How much of a transcript a backward search reads at a time. */
const SCAN_CHUNK = 4 << 20;
/**
 * How far back a call the job index did not see is looked for, from the
 * result that named its job: the launch call is answered at once, so it is
 * just before.
 */
const JOB_LOOKBACK = 16 << 20;

function readRange(fd: number, pos: number, n: number): Buffer {
    const buf = Buffer.alloc(n);
    let read = 0;
    while (read < n) {
        const k = fs.readSync(fd, buf, read, n - read, pos + read);
        if (k === 0) break;
        read += k;
    }
    return buf.subarray(0, read);
}

/**
 * The offset of the last of `needles` lying wholly in [floor, limit), or -1:
 * one pass back however many needles there are.
 */
function lastIndexBefore(fd: number, needles: Buffer[], limit: number, floor = 0): number {
    const n = Math.max(...needles.map(b => b.length));
    let hi = limit;
    while (hi - floor >= Math.min(...needles.map(b => b.length))) {
        const lo = Math.max(floor, hi - SCAN_CHUNK);
        const buf = readRange(fd, lo, hi - lo);
        let i = -1;
        for (const needle of needles) i = Math.max(i, buf.lastIndexOf(needle));
        if (i >= 0) return lo + i;
        if (lo === floor) break;
        hi = lo + n - 1; // a needle across lo is found by the next chunk
    }
    return -1;
}

/** The line around offset `at`, without its newline, and where it starts; it ends at `limit` at the latest. */
function lineAt(fd: number, at: number, limit: number): { start: number; line: Buffer } {
    const start = lastIndexBefore(fd, [Buffer.from([NEWLINE])], at) + 1;
    let end = limit;
    for (let pos = at; pos < limit; pos += SCAN_CHUNK) {
        const buf = readRange(fd, pos, Math.min(SCAN_CHUNK, limit - pos));
        const i = buf.indexOf(NEWLINE);
        if (i >= 0) {
            end = pos + i;
            break;
        }
        if (buf.length === 0) break;
    }
    return { start, line: readRange(fd, start, end - start) };
}

/**
 * From `end` back to `floor`, the line holding one of `needles` whose
 * tool_result names a call: that call's id and the line's start; null when
 * no line does. Throws when a line holding a needle is not JSON.
 */
/** A result that named background job(s): where it is, the call it answered, and where that call is (-1 if unseen). */
interface JobEntry {
    at: number;
    use: string;
    callAt: number;
}

interface JobIndex {
    /** Calls whose result has not come yet: where each is. */
    calls: Map<string, number>;
    /** Every result naming a background job, by the job's id, in file order. */
    jobs: Map<string, JobEntry[]>;
}

const freshJobIndex = (): JobIndex => ({ calls: new Map(), jobs: new Map() });
/**
 * Each transcript's background jobs, read once, forward, as the file grows.
 * A notification is matched to the call that started its job with no search
 * at all: looking back through the file for each one, a 7 GB session with
 * more notices than a cache holds kept the server busy for good.
 */
const jobIndexes = new Map<string, LineScan<JobIndex>>();
/** Resolves once a transcript's job index has read what it was reading. */
export const jobIndexSettled = (file: string) => scanSettled(jobIndexes, file);

const TOOL_USE_ID = Buffer.from('"type":"tool_use","id":"');
const RESULT_FOR = Buffer.from('"tool_use_id":"');
const JOB_NAMED = ['with ID: ', '(ID: ', '(task ', 'agentId: '].map(n => Buffer.from(n));
const RE_JOB_NAMED = /(?:with ID: |\(ID: |\(task |agentId: )([A-Za-z0-9_-]{1,64})/g;
/** A result naming a job is the short reply its launch got. */
const JOB_RESULT_MAX = 1 << 20;

function idAfter(line: Buffer, i: number): string {
    const end = line.indexOf(0x22, i);
    return end > i && end - i <= 256 ? line.toString('latin1', i, end) : '';
}

function indexJobLine(s: JobIndex, line: Buffer, at: number): void {
    for (let i = line.indexOf(TOOL_USE_ID); i >= 0; i = line.indexOf(TOOL_USE_ID, i + 1)) {
        const id = idAfter(line, i + TOOL_USE_ID.length);
        if (id) s.calls.set(id, at);
    }
    let first = line.indexOf(RESULT_FOR);
    if (first < 0) return;
    if (line.length <= JOB_RESULT_MAX && JOB_NAMED.some(n => line.includes(n))) {
        try {
            const j = JSON.parse(line.toString('utf8'));
            const blocks: ContentBlock[] = Array.isArray(j?.message?.content) ? j.message.content : [];
            const use = blocks.find(b => b?.type === 'tool_result')?.tool_use_id;
            if (use) {
                const callAt = s.calls.get(`${use}`) ?? -1;
                const text = line.toString('utf8');
                const seen = new Set<string>();
                for (const m of text.matchAll(RE_JOB_NAMED)) {
                    if (seen.has(m[1])) continue;
                    seen.add(m[1]);
                    const list = s.jobs.get(m[1]) ?? [];
                    list.push({ at, use: `${use}`, callAt });
                    s.jobs.set(m[1], list);
                }
            }
        } catch {
            /* not a line we can read */
        }
    }
    for (; first >= 0; first = line.indexOf(RESULT_FOR, first + 1)) s.calls.delete(idAfter(line, first + RESULT_FOR.length));
}

const backgroundCalls = new Map<string, { name: string; input: Record<string, unknown>; time?: string } | null>();

/** The last part of a background job's output file, if it is still there. */
function readOutputTail(file: string): string {
    if (!path.isAbsolute(file) || !file.endsWith('.output')) return '';
    let fd: number | null = null;
    try {
        fd = fs.openSync(file, 'r');
        const size = fs.fstatSync(fd).size;
        const head = Buffer.alloc(Math.min(size, 2));
        fs.readSync(fd, head, 0, head.length, 0);
        if (head.toString() === '{"') return lastAssistantText(fd, size);
        const len = Math.min(size, 8000);
        const buf = Buffer.alloc(len);
        fs.readSync(fd, buf, 0, len, size - len);
        let text = buf.toString('utf8').replace(RE_ANSI, '');
        // Started mid-file: drop the partial first line.
        if (len < size) text = '…' + text.slice(text.indexOf('\n') + 1);
        return text.trim();
    } catch {
        return '';
    } finally {
        if (fd !== null) fs.closeSync(fd);
    }
}

/** A subagent's output file is its JSONL transcript: its last words. */
function lastAssistantText(fd: number, size: number): string {
    const len = Math.min(size, 512 * 1024);
    const buf = Buffer.alloc(len);
    fs.readSync(fd, buf, 0, len, size - len);
    const lines = buf.toString('utf8').split('\n');
    for (let i = lines.length - 1; i >= 0; i--) {
        const line = lines[i].trim();
        if (!line.startsWith('{') || !line.includes('"assistant"')) continue;
        try {
            const rec = JSON.parse(line) as { type?: string; message?: { content?: unknown } };
            if (rec.type !== 'assistant' || !Array.isArray(rec.message?.content)) continue;
            const text = (rec.message.content as { type?: string; text?: string }[])
                .filter(b => b.type === 'text' && typeof b.text === 'string')
                .map(b => b.text)
                .join('\n')
                .trim();
            if (text) return text;
        } catch {
            // A line cut by the read window, or not JSON.
        }
    }
    return '';
}

const RE_TASK_SUMMARY = /<task-notification>[\s\S]*?<summary>([\s\S]*?)<\/summary>/;
// eslint-disable-next-line no-control-regex
const RE_ANSI = /\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[()][0-9A-Za-z]|\x1b[=>78]/g;
const RE_ANY_TAG = /^\s*<([a-z][a-z0-9-]*)>/;
// pi's `/skill:<name> [args]`: the whole SKILL.md in front of what the user typed.
const RE_PI_SKILL = /^<skill name="([^"]+)" location="[^"]*">\r?\n[\s\S]*?\r?\n<\/skill>(?:\r?\n\r?\n([\s\S]+))?$/;

// Agent teams: a teammate's message to the lead, injected as a user record.
const RE_TEAMMATE_START = /^(?:Another Claude session sent a message:\s*)?<teammate-message[\s>]/;
const RE_TEAMMATE = /<teammate-message\b([^>]*)>([\s\S]*?)<\/teammate-message>/g;
const RE_ATTR = /([a-zA-Z_][\w-]*)="([^"]*)"/g;

/**
 * The messages in an agent-teams record (`<teammate-message teammate_id="…">`),
 * one item each. A body is plain text or a JSON message such as an
 * `idle_notification`, whose `result` carries what the teammate reports.
 */
function teammateItems(id: string, time: string | undefined, text: string): HerdrChatItem[] {
    if (!RE_TEAMMATE_START.test(text)) return [];
    const out: HerdrChatItem[] = [];
    for (const m of text.matchAll(RE_TEAMMATE)) {
        const attrs: Record<string, string> = {};
        for (const a of m[1].matchAll(RE_ATTR)) attrs[a[1]] = a[2];
        let body = m[2].trim();
        let summary = attrs.summary?.trim() || undefined;
        let from = attrs.teammate_id?.trim() || undefined;
        if (body.startsWith('{')) {
            try {
                const j = JSON.parse(body) as Record<string, unknown>;
                const s = (k: string) => (typeof j[k] === 'string' ? (j[k] as string).trim() : '');
                body = s('result') || s('message') || s('content') || s('text') || s('summary') || s('reason') || s('type').replace(/_/g, ' ');
                summary ||= s('summary') || undefined;
                from ||= s('from') || undefined;
            } catch {
                // Not JSON after all: show it as written.
            }
        }
        if (summary === body) summary = undefined;
        out.push({ id: out.length ? `${id}:${out.length}` : id, kind: 'teammate', time, from, summary, text: truncate(body, 8000) });
    }
    return out;
}

/** What the user typed; Claude Code's wrapped slash-command and notification records become short notices. */
export function userItem(id: string, time: string | undefined, raw: string, images: HerdrChatImage[]): HerdrChatItem | null {
    return userItems(id, time, raw, images)[0] ?? null;
}

/** The items a user record shows as: one, or one per message in a record of teammate messages. */
export function userItems(id: string, time: string | undefined, raw: string, images: HerdrChatImage[]): HerdrChatItem[] {
    const text = raw.replace(RE_SYSTEM_REMINDER, '').trim();
    const teammates = teammateItems(id, time, text);
    if (teammates.length) return teammates;
    const commands = commandItems(id, time, text);
    if (commands) return commands;
    const skill = RE_PI_SKILL.exec(text);
    if (skill) {
        // The skill's text is pi's, not the user's: one line names it, what they typed follows.
        const out: HerdrChatItem[] = [{ id: `${id}:skill`, kind: 'notice', time, text: `/skill:${skill[1]}`, command: 'input' }];
        const typed = singleUserItem(id, time, (skill[2] ?? '').trim(), images);
        if (typed) out.push(typed);
        return out;
    }
    const item = singleUserItem(id, time, text, images);
    return item ? [item] : [];
}

/**
 * A slash command Claude Code ran itself, and what it printed: `/status` as
 * typed, and the output with its colours taken out. A command that only
 * opens a panel on the terminal prints nothing here.
 */
function commandItems(id: string, time: string | undefined, text: string): HerdrChatItem[] | null {
    const name = RE_COMMAND_NAME.exec(text);
    const printed = RE_COMMAND_OUT.exec(text);
    if (!name && !printed) return null;
    const out: HerdrChatItem[] = [];
    if (name) {
        let cmd = name[1].trim();
        if (cmd && !cmd.startsWith('/')) cmd = '/' + cmd;
        const args = RE_COMMAND_ARGS.exec(text);
        if (args && args[1].trim()) cmd += ' ' + args[1].trim();
        if (cmd) out.push({ id, kind: 'notice', time, text: cmd, command: 'input' });
    }
    if (printed) {
        const body = printed[1]
            .replace(RE_ANSI, '')
            .replace(/\r\n?/g, '\n')
            .replace(/[ \t]+$/gm, '')
            .replace(/^\n+|\s+$/g, '');
        if (body.trim()) out.push({ id: out.length ? `${id}:out` : id, kind: 'notice', time, text: truncate(body, 8000), command: 'output' });
    }
    return out;
}

function singleUserItem(id: string, time: string | undefined, text: string, images: HerdrChatImage[]): HerdrChatItem | null {
    let m = RE_TASK_SUMMARY.exec(text);
    if (m) return { id, kind: 'notice', time, text: unescapeXml(m[1]).trim() };
    m = RE_ANY_TAG.exec(text);
    // Other harness records (caveats, hook output) are not the user's words.
    if (m && text.includes(`</${m[1]}>`)) return null;
    if (text.startsWith('[Request interrupted')) return { id, kind: 'notice', time, text: 'Interrupted' };
    if (!text && images.length === 0) return null;
    return { id, kind: 'user', time, text, images: images.length ? images : undefined };
}

export function toolSummary(name: string, input: Record<string, unknown>): string {
    const str = (k: string) => (typeof input[k] === 'string' ? (input[k] as string) : '');
    let s = '';
    switch (name) {
        case 'Bash':
            s = str('description') || str('command');
            break;
        case 'Read':
        case 'Edit':
        case 'Write':
        case 'MultiEdit':
        case 'NotebookEdit':
            s = str('file_path') || str('notebook_path');
            break;
        case 'Grep':
        case 'Glob':
            s = str('pattern');
            break;
        case 'WebFetch':
            s = str('url');
            break;
        case 'WebSearch':
            s = str('query');
            break;
        case 'Agent':
        case 'Task':
            s = str('description');
            break;
        case 'Skill':
            s = str('skill');
            break;
        case 'TodoWrite':
        case 'todo_write':
        case 'todowrite':
        case 'update_plan':
        case 'update_steps':
            s = planSummary(input.todos ?? input.plan ?? input.steps);
            break;
        case 'AskUserQuestion':
        case 'ask_user_question': {
            const q = Array.isArray(input.questions) ? (input.questions[0] as { question?: unknown } | undefined)?.question : undefined;
            s = typeof q === 'string' ? q : '';
            break;
        }
        case 'TaskStop':
        case 'TaskOutput':
        case 'KillShell':
        case 'BashOutput':
            // agy's ids carry the conversation first: `<conversation>/task-64`.
            s = (str('task_id') || str('shell_id') || str('bash_id')).split('/').pop() ?? '';
            break;
        case 'SendMessage':
            s = str('summary') || str('message');
            break;
        case 'invoke_subagent':
            s = str('Role') || str('Prompt');
            break;
        case 'schedule':
            s = str('Prompt');
            break;
        default:
            // `title`: omp's eval names its cell; `i`: the intent omp gives
            // every call, last, as a line about it when nothing else says.
            for (const k of ['description', 'title', 'command', 'query', 'url', 'path', 'file_path', 'pattern', 'name', 'prompt', 'message', 'question', 'action', 'i']) {
                s = str(k);
                if (s) break;
            }
            // Codex's code-mode calls are a script: the prompt or query in it.
            if (!s) s = scriptArg(str('input'));
    }
    return truncate(s.split(/\s+/).filter(Boolean).join(' '), 160);
}

/** A plan's line: the step under way, else how many are done (`2/5`). */
function planSummary(list: unknown): string {
    if (!Array.isArray(list) || !list.length) return '';
    let done = 0;
    for (const raw of list) {
        const t = (raw ?? {}) as Record<string, unknown>;
        const text = [t.content, t.step, t.title].find(v => typeof v === 'string' && v.trim()) as string | undefined;
        if (t.status === 'in_progress' && text) return text;
        if (t.status === 'completed') done++;
    }
    return `${done}/${list.length}`;
}

const SCRIPT_ARG = /\b(?:prompt|query|description|url|path)[ \t]*:[ \t]*(?:"((?:[^"\\\n\r]|\\[^\n\r])*)"|'([^'\\\n\r]*)'|`([^`\\$]*)`)/;

/** The first `prompt: "…"` (or query, url, path; '…' and `…` too) a script passes. */
function scriptArg(code: string): string {
    const m = code ? SCRIPT_ARG.exec(code) : null;
    if (!m) return '';
    if (m[1] === undefined) return m[2] ?? m[3] ?? '';
    try {
        return JSON.parse(`"${m[1]}"`) as string;
    } catch {
        return m[1];
    }
}

function trimInput(input: Record<string, unknown> | undefined): Record<string, unknown> | undefined {
    if (!input || typeof input !== 'object') return undefined;
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(input)) out[k] = trimValue(v, 0);
    return out;
}

function trimValue(v: unknown, depth: number): unknown {
    if (typeof v === 'string') return truncate(v, 4000);
    if (Array.isArray(v)) return depth > 3 ? '…' : v.slice(0, 50).map(x => trimValue(x, depth + 1));
    if (v && typeof v === 'object') {
        if (depth > 3) return '…';
        const out: Record<string, unknown> = {};
        for (const [k, x] of Object.entries(v)) out[k] = trimValue(x, depth + 1);
        return out;
    }
    return v;
}

export function truncate(s: string, n: number): string {
    if (s.length <= n) return s;
    let cut = n;
    // Don't split a surrogate pair.
    const code = s.charCodeAt(cut - 1);
    if (code >= 0xd800 && code <= 0xdbff) cut--;
    return s.slice(0, cut) + '\n…';
}

/** A line `alma send file|photo|widget …` prints in a herdr pane (bin/alma). */
const RE_SENT_LINE = /^✅ Sent .+ to the user: (?:it shows in their Alma chat as a file they can open|their Alma chat draws it as a live widget)\.$/;
/** The line right after it that says what the file is (a widget's title), when `alma send` was given one. */
const RE_CAPTION_LINE = /^Caption: [ \t\r]*[^ \t\r\n]/;

/**
 * truncate for what a call answered, keeping the lines `alma send` printed
 * past the cut: the chats show a sent file from its line (and the caption's
 * under it), and one sent at the end of a long build log was never shown.
 */
export function truncateResult(s: string, n: number): string {
    let out = truncate(s, n);
    if (out === s) return s;
    const cut = out.length - 2;
    const lineStart = (end: number) => (end > 0 ? s.lastIndexOf('\n', end - 1) + 1 : 0);
    const trimEnd = (line: string) => line.replace(/[ \t\r]+$/, '');
    // Half a line says nothing: from its start.
    let from = s[cut] === '\n' ? cut + 1 : lineStart(cut);
    // A caption cut away from the line of its file: both again, past the cut.
    if (from > 0 && RE_CAPTION_LINE.test(s.slice(from))) {
        const prev = lineStart(from - 1);
        if (RE_SENT_LINE.test(trimEnd(s.slice(prev, from - 1)))) {
            from = prev;
            out = s.slice(0, Math.max(0, prev - 1)) + '\n…';
        }
    }
    const rest = s.slice(from);
    if (!rest.includes('✅ Sent ')) return out;
    const lines = rest.split('\n').map(trimEnd);
    const sent = lines.filter((line, i) => RE_SENT_LINE.test(line) || (i > 0 && RE_CAPTION_LINE.test(line) && RE_SENT_LINE.test(lines[i - 1])));
    return [out, ...sent].join('\n');
}

interface PiContent {
    type?: string;
    text?: string;
    thinking?: string;
    redacted?: boolean;
    id?: string;
    name?: string;
    arguments?: Record<string, unknown>;
    data?: string;
    mimeType?: string;
}

/**
 * The id of a pi assistant message's items: from the message's own start
 * time, which the message being written already has (pi-live.ts), so the
 * finished message replaces it in every client; else the line's id.
 */
export function piMessageId(lineId: string, m: { timestamp?: unknown }): string {
    const ts = m.timestamp;
    return typeof ts === 'number' && Number.isSafeInteger(ts) && ts > 0 ? `pi:${ts}` : lineId;
}

interface PiMessage {
    role?: string;
    /** When the message began, in ms; an assistant message being written has it too. */
    timestamp?: number;
    content?: string | PiContent[];
    stopReason?: string;
    errorMessage?: string;
    toolCallId?: string;
    isError?: boolean;
    command?: string;
    output?: string;
    exitCode?: number;
    cancelled?: boolean;
    display?: boolean;
    customType?: string;
    /** omp: what the tool did, past its text (an edit's old and new text, the todo list). */
    details?: Record<string, unknown>;
}

interface AgyStep {
    step_index?: number;
    source?: string;
    type?: string;
    status?: string;
    created_at?: string;
    content?: string;
    thinking?: string;
    error?: string;
    tool_calls?: { name?: string; args?: Record<string, unknown> }[];
    /** The fields this compact line cut short; transcript_full.jsonl has the step whole. */
    truncated_fields?: unknown;
}

/** The name agy's question goes by: the one pi's has, which every client draws as a question. */
const AGY_ASK = 'ask_user_question';

/**
 * Antigravity's (agy's) transcript: one step per line,
 * `brain/<id>/.system_generated/logs/transcript.jsonl`. The user's turns
 * are USER_INPUT steps, the model's PLANNER_RESPONSE steps (thinking,
 * text, tool calls), and each call's result is the GENERIC step that
 * follows, in order: calls carry no ID, so a result goes to the oldest
 * call of the latest response still waiting for one (a response's results
 * come right after it, so a call left waiting when the next response came
 * gets none). SYSTEM_MESSAGE steps (background-task
 * notices meant for the model) and CHECKPOINT steps (the compaction
 * summary) are not shown as talk.
 *
 * transcript.jsonl is agy's compact copy: a step with a long field (a long
 * reply, a big tool result) is cut short there and names the field in
 * `truncated_fields`, and the same step is whole in transcript_full.jsonl
 * next to it. `full` finds it there; a long reply showed only its first part
 * without it (Discord: xiaochoupi).
 */
export function parseAgy(
    buf: Buffer,
    tools: Map<string, HerdrChatItem> | null,
    cut?: (at: number, step: number) => boolean,
    full?: (e: AgyStep) => AgyStep | null,
    onMiss?: (at: number, raw: Buffer, e: AgyStep, toolItem?: HerdrChatItem) => void
): HerdrChatItem[] {
    const out: HerdrChatItem[] = [];
    const local = new Map<string, HerdrChatItem>();
    // The calls of the last response an earlier read saw, still waiting.
    let waiting: HerdrChatItem[] = [];
    if (tools) {
        const step = (t: HerdrChatItem) => Number(/^agy:(\d+):/.exec(t.tool?.id ?? '')?.[1] ?? -1);
        const open = [...tools.values()].filter(t => t.tool && !t.tool.done && step(t) >= 0);
        const last = Math.max(-1, ...open.map(step));
        waiting = open.filter(t => step(t) === last);
    }
    // A rewind starts the steps again from an earlier index in the same
    // file: the steps it went back over belong to the abandoned branch. Lines
    // a rewind later in this buffer left behind are dropped here; `cut`
    // knows those the rest of the file did.
    const steps: { at: number; end: number; step: number }[] = [];
    for (let pos = 0; pos < buf.length;) {
        let nl = buf.indexOf(NEWLINE, pos);
        if (nl < 0) nl = buf.length;
        const end = nl > pos && buf[nl - 1] === 0x0d ? nl - 1 : nl;
        steps.push({ at: pos, end, step: agyStepOf(buf.subarray(pos, end)) });
        pos = nl + 1;
    }
    let floor = Infinity;
    const keep: boolean[] = new Array(steps.length);
    for (let i = steps.length - 1; i >= 0; i--) {
        const { at, step } = steps[i];
        keep[i] = step >= 0 && step < floor && !cut?.(at, step);
        if (step >= 0) floor = Math.min(floor, step);
    }
    for (let i = 0; i < steps.length; i++) {
        if (!keep[i]) continue;
        const line = buf.subarray(steps[i].at, steps[i].end);
        let e: AgyStep;
        try {
            e = JSON.parse(line.toString('utf8'));
        } catch {
            continue;
        }
        if (!e || typeof e !== 'object' || typeof e.step_index !== 'number') continue;
        let unresolved = false;
        if (full && agyTruncated(e)) {
            const w = full(e);
            if (w) e = w;
            else unresolved = true;
        }
        const id = `agy:${e.step_index}`;
        const time = e.created_at || undefined;
        switch (e.type) {
            case 'USER_INPUT': {
                if (unresolved && onMiss) onMiss(steps[i].at, line, e);
                const text = agyUserText(e.content ?? '');
                if (text) out.push({ id, kind: 'user', time, text });
                break;
            }
            case 'PLANNER_RESPONSE': {
                if (unresolved && onMiss) onMiss(steps[i].at, line, e);
                waiting = [];
                const thinking = (e.thinking ?? '').trim();
                if (thinking) out.push({ id: `${id}:thinking`, kind: 'thinking', time, text: truncate(thinking, 8000) });
                const text = (e.content ?? '').trim();
                if (text) out.push({ id, kind: 'assistant', time, text });
                (Array.isArray(e.tool_calls) ? e.tool_calls : []).forEach((c, i) => {
                    if (!c || typeof c !== 'object') return;
                    const { name, input } = agyTool(c.name ?? '', c.args ?? {});
                    const callId = `${id}:${i}`;
                    const item: HerdrChatItem = {
                        id: callId,
                        kind: 'tool',
                        time,
                        tool: { id: callId, name, summary: agySummary(c.args) || toolSummary(name, input) || undefined, input: trimInput(input), done: false },
                    };
                    waiting.push(item);
                    local.set(callId, item);
                    out.push(item);
                });
                break;
            }
            case 'GENERIC': {
                const item = waiting.shift();
                if (!item?.tool) break;
                // A call from an earlier read goes out again with its result.
                if (!local.has(item.id)) out.push(item);
                agyApplyGenericResult(item, e);
                if (unresolved && onMiss) onMiss(steps[i].at, line, e, item);
                break;
            }
            case 'ERROR_MESSAGE':
                if (unresolved && onMiss) onMiss(steps[i].at, line, e);
                if (e.error) out.push({ id, kind: 'notice', time, text: truncate(e.error, 2000) });
                break;
            case 'CHECKPOINT':
                out.push({ id, kind: 'notice', time, text: 'Context compacted' });
                break;
        }
    }
    if (tools) for (const [k, v] of local) tools.set(k, v);
    return out;
}

function agyApplyGenericResult(item: HerdrChatItem, e: AgyStep): void {
    if (!item.tool) return;
    const result = agyResult(e.content ?? e.error ?? '');
    item.tool.result = truncateResult(item.tool.name === AGY_ASK && e.status !== 'ERROR' ? agyAnswers(result, item.tool.input) : result, 6000) || undefined;
    item.tool.is_error = e.status === 'ERROR' || undefined;
    item.tool.done = true;
}

/** Where an agy transcript turned back: the line at `at` started again from `step`. */
interface AgyBranches {
    /** How far complete lines were read, and the file's size then. */
    scanned: number;
    size: number;
    /** The step of the last line read. */
    last: number;
    rewinds: { at: number; step: number }[];
}

const agyIndexes = new Map<string, AgyBranches>();
/** Rewinds agy's index told of that the transcript doesn't show yet: steps from `step` on are gone, while the file is still `size` long. */
const agyCeilings = new Map<string, { size: number; step: number }>();

const RE_AGY_TRUNC_MARKER = /<truncated \d+ bytes>/;

function agyHasTruncMarker(s: unknown): boolean {
    return typeof s === 'string' && s.includes('<truncated ') && RE_AGY_TRUNC_MARKER.test(s);
}

/** Whether agy cut a field of this compact step short. */
function agyTruncated(e: AgyStep): boolean {
    const f = e.truncated_fields;
    if (Array.isArray(f) && f.length > 0) return true;
    if (f && typeof f === 'object' && !Array.isArray(f) && Object.keys(f).length > 0) return true;
    if (f && typeof f !== 'object') return true;
    if (agyHasTruncMarker(e.content) || agyHasTruncMarker(e.thinking) || agyHasTruncMarker(e.error)) return true;
    if (Array.isArray(e.tool_calls)) {
        for (const c of e.tool_calls) {
            if (c?.args && typeof c.args === 'object') {
                for (const v of Object.values(c.args)) if (agyHasTruncMarker(v)) return true;
            }
        }
    }
    return false;
}

function agyTrimCR(line: Buffer): Buffer {
    return line.length > 0 && line[line.length - 1] === 0x0d ? line.subarray(0, line.length - 1) : line;
}

/** A compact line that names truncated fields or embeds `<truncated N bytes>`, as a cheap test before parsing it. */
function agyLineTruncated(line: Buffer): AgyStep | null {
    line = agyTrimCR(line);
    if (line.indexOf('"truncated_fields"') < 0 && line.indexOf('<truncated ') < 0) return null;
    try {
        const e = JSON.parse(line.toString('utf8')) as AgyStep;
        return e && typeof e === 'object' && typeof e.step_index === 'number' && agyTruncated(e) ? e : null;
    } catch {
        return null;
    }
}

/** agy's untruncated copy of the compact transcript at `transcript`. */
export function agyFullPath(transcript: string): string {
    return path.join(path.dirname(transcript), 'transcript_full.jsonl');
}

/** Where each step's line is in a transcript_full.jsonl, read once and then as it grows. */
interface AgyFullIndex {
    scanned: number;
    ino: number;
    lines: Map<string, { at: number; end: number }>;
    byStep: Map<string, { at: number; end: number }>;
}
export interface AgyPendingFull {
    offset: number;
    step: number;
    type: string;
    raw: Buffer;
    toolItem?: HerdrChatItem;
    at: number;
}
const agyFullIndexes = new Map<string, AgyFullIndex>();
/** How long a stream holds back a cut-short step for its whole copy. */
const AGY_FULL_WAIT_MS = 5_000;
const AGY_PENDING_MAX_AGE_MS = 10 * 60 * 1000;
/** Since when a stream has held back the step at file + offset. */
const agyFullWaits = new Map<string, number>();
/** Compact steps emitted truncated while transcript_full.jsonl hadn't caught up yet. */
const agyUnresolved = new Map<string, AgyPendingFull[]>();

function agyForgetPending(file: string, offset: number): void {
    const list = agyUnresolved.get(file);
    if (!list) return;
    const idx = list.findIndex(p => p.offset === offset);
    if (idx >= 0) list.splice(idx, 1);
    if (list.length === 0) agyUnresolved.delete(file);
}

/** A step as both files name it: its index, type and when it was made (a step redone after a rewind is made again). */
function agyStepKey(step: number, type: string | undefined, at: string | undefined): string {
    return `${step}|${type ?? ''}|${at ?? ''}`;
}

function agyStepTypeKey(step: number, type: string | undefined): string {
    return `${step}|${type ?? ''}`;
}

function agyMetaHead(head: string): string {
    let cut = head.length;
    for (const field of ['"content"', '"thinking"', '"tool_calls"', '"error"']) {
        const i = head.indexOf(field);
        if (i >= 0 && i < cut) cut = i;
    }
    return head.slice(0, cut);
}

/** The top-level exact (step|type|created_at) and fallback (step|type) keys of a transcript_full.jsonl line. */
function agyLineKeys(line: Buffer): { exact: string; byStep: string } | null {
    line = agyTrimCR(line);
    const head = agyMetaHead(line.subarray(0, 512).toString('latin1'));
    const step = /"step_index"\s*:\s*(\d+)/.exec(head);
    if (step) {
        const type = /"type"\s*:\s*"([A-Z_]*)"/.exec(head)?.[1];
        if (type) {
            const at = /"created_at"\s*:\s*"([^"\\]*)"/.exec(head)?.[1];
            if (at !== undefined) {
                return { exact: agyStepKey(Number(step[1]), type, at), byStep: agyStepTypeKey(Number(step[1]), type) };
            }
            if (line.indexOf('"created_at"') < 0) {
                return { exact: agyStepKey(Number(step[1]), type, undefined), byStep: agyStepTypeKey(Number(step[1]), type) };
            }
        }
    }
    try {
        const e = JSON.parse(line.toString('utf8')) as AgyStep;
        if (typeof e?.step_index !== 'number') return null;
        return { exact: agyStepKey(e.step_index, e.type, e.created_at), byStep: agyStepTypeKey(e.step_index, e.type) };
    } catch {
        return null;
    }
}

function agyFullIndex(file: string, fd: number): AgyFullIndex {
    let x = agyFullIndexes.get(file);
    const st = fs.fstatSync(fd);
    const size = st.size;
    const ino = st.ino;
    if (!x || size < x.scanned || (x.ino > 0 && ino > 0 && x.ino !== ino)) {
        x = { scanned: 0, ino, lines: new Map(), byStep: new Map() };
    }
    const end = completeLinesEnd(fd, size);
    let pos = x.scanned;
    while (pos < end) {
        let buf = readAt(fd, pos, Math.min(8 * MB, end - pos));
        if (buf.lastIndexOf(NEWLINE) < 0) buf = readAt(fd, pos, end - pos); // one line longer than the chunk
        let p = 0;
        for (;;) {
            const nl = buf.indexOf(NEWLINE, p);
            if (nl < 0) break;
            const lineEnd = nl > p && buf[nl - 1] === 0x0d ? nl - 1 : nl;
            const keys = agyLineKeys(buf.subarray(p, lineEnd));
            // A later line for the same step (agy wrote it again) wins.
            if (keys) {
                const span = { at: pos + p, end: pos + lineEnd };
                x.lines.set(keys.exact, span);
                x.byStep.set(keys.byStep, span);
            }
            p = nl + 1;
        }
        if (p === 0) break;
        pos += p;
    }
    x.scanned = pos;
    agyFullIndexes.set(file, x);
    return x;
}

function agyPrefixMatches(compact: string, full: string): { matched: boolean; hadPrefix: boolean } {
    if (!compact) return { matched: true, hadPrefix: false };
    const idx = compact.indexOf('<truncated ');
    const prefix = (idx >= 0 ? compact.slice(0, idx) : compact).replace(/[\r\n\uFFFD]+$/, '');
    if (!prefix) return { matched: true, hadPrefix: false };
    return { matched: full.startsWith(prefix), hadPrefix: true };
}

function agyFallbackMatches(compact: AgyStep, full: AgyStep): boolean {
    if ((compact.type ?? '') !== (full.type ?? '')) return false;
    let hasTextMatch = false;
    for (const field of ['content', 'thinking', 'error'] as const) {
        const cs = compact[field];
        if (typeof cs !== 'string' || !cs) continue;
        const fsVal = typeof full[field] === 'string' ? full[field]! : '';
        const { matched, hadPrefix } = agyPrefixMatches(cs, fsVal);
        if (!matched) return false;
        if (hadPrefix) hasTextMatch = true;
    }
    if (!hasTextMatch && Array.isArray(compact.tool_calls) && compact.tool_calls.length > 0) {
        if (!Array.isArray(full.tool_calls) || full.tool_calls.length === 0) return false;
        if ((compact.tool_calls[0]?.name ?? '') !== (full.tool_calls[0]?.name ?? '')) return false;
    }
    if (compact.created_at && full.created_at) {
        const ct = agyTime(compact.created_at);
        const ft = agyTime(full.created_at);
        if (Number.isFinite(ct) && Number.isFinite(ft) && Math.abs(ct - ft) > 60_000) {
            return hasTextMatch;
        }
    }
    return true;
}

/** The step whole, from the transcript_full.jsonl beside the compact `transcript`, or null when it isn't there (yet). */
export function agyFullStep(transcript: string, e: AgyStep): AgyStep | null {
    if (typeof e.step_index !== 'number') return null;
    const file = agyFullPath(transcript);
    let fd: number;
    try {
        fd = fs.openSync(file, 'r');
    } catch {
        return null;
    }
    try {
        const idx = agyFullIndex(file, fd);
        let hit = idx.lines.get(agyStepKey(e.step_index, e.type, e.created_at));
        let fallback = false;
        if (!hit) {
            hit = idx.byStep.get(agyStepTypeKey(e.step_index, e.type));
            fallback = !!hit;
        }
        if (!hit) return null;
        const f = JSON.parse(agyTrimCR(readAt(fd, hit.at, hit.end - hit.at)).toString('utf8')) as AgyStep;
        if (!f || typeof f !== 'object' || f.step_index !== e.step_index) return null;
        if (fallback && !agyFallbackMatches(e, f)) return null;
        return f;
    } catch {
        return null;
    } finally {
        fs.closeSync(fd);
    }
}

/** A step line's `step_index` (agy writes it first), or -1. */
/** The step of an agy transcript's first line; -1 when the file is empty, -2 when the line names none. */
function agyFirstStep(file: string): number {
    let fd: number;
    try {
        fd = fs.openSync(file, 'r');
    } catch {
        return -1;
    }
    try {
        const head = readAt(fd, 0, Math.min(4096, fs.fstatSync(fd).size));
        if (head.length === 0) return -1;
        const nl = head.indexOf(NEWLINE);
        const step = agyStepOf(agyTrimCR(nl < 0 ? head : head.subarray(0, nl)));
        return step < 0 ? -2 : step;
    } finally {
        fs.closeSync(fd);
    }
}

function agyStepOf(line: Buffer): number {
    line = agyTrimCR(line);
    const head = line.subarray(0, 64).toString('latin1');
    const m = /^\s*\{\s*"step_index"\s*:\s*(\d+)/.exec(head);
    if (m) return Number(m[1]);
    if (line.indexOf('"step_index"') < 0) return -1;
    try {
        const e = JSON.parse(line.toString('utf8')) as { step_index?: unknown };
        return typeof e?.step_index === 'number' ? e.step_index : -1;
    } catch {
        return -1;
    }
}

function agyScanLines(b: AgyBranches, buf: Buffer, base: number): void {
    for (let pos = 0; pos < buf.length;) {
        let nl = buf.indexOf(NEWLINE, pos);
        if (nl < 0) nl = buf.length;
        const step = agyStepOf(buf.subarray(pos, nl));
        if (step >= 0) {
            if (b.last >= 0 && step <= b.last) b.rewinds.push({ at: base + pos, step });
            b.last = step;
        }
        pos = nl + 1;
    }
}

/** What the user typed, out of the `<USER_REQUEST>` agy wraps it in, without the metadata it adds after. */
export function agyUserText(raw: string): string {
    const m = /<USER_REQUEST>\r?\n?([\s\S]*?)\r?\n?<\/USER_REQUEST>/.exec(raw);
    if (m) return m[1].trim();
    let t = raw.replace(/^\s*<USER_REQUEST>\r?\n?/, '');
    t = t.replace(/<(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>[\s\S]*?(<\/\1>|$)/g, '');
    t = t.replace(/<\/USER_REQUEST>/g, '');
    return t.trim();
}

/** A tool result without the "Created At: … / Completed At: …" lines agy puts first. */
function agyResult(raw: string): string {
    return raw.replace(/^(?:(?:Created|Completed) At: [^\n]*\n)+\n?/, '').trim();
}

/** agy writes each argument as JSON text: `"\"ls\""`, `"false"`, `"100"`. */
export function agyArg(v: unknown): unknown {
    if (typeof v !== 'string') return v;
    try {
        return JSON.parse(v);
    } catch {
        // Cut short (`truncated_fields`): a string still, without its quotes.
        return v.startsWith('"') ? v.slice(1).replace(/"$/, '') : v;
    }
}

/** The one line agy says the call is for (`toolAction`), the name the chat shows. */
function agySummary(args: Record<string, unknown> | undefined): string {
    const a = args ? agyArg(args.toolAction) : '';
    return typeof a === 'string' ? truncate(a.trim(), 160) : '';
}

/** An agy tool call as the Claude Code tool it matches, so the phone draws it the same way. */
export function agyTool(name: string, rawArgs: Record<string, unknown>): { name: string; input: Record<string, unknown> } {
    const a: Record<string, unknown> = {};
    if (rawArgs && typeof rawArgs === 'object') {
        for (const [k, v] of Object.entries(rawArgs)) if (k !== 'toolAction' && k !== 'toolSummary') a[k] = agyArg(v);
    }
    const summary = rawArgs && typeof rawArgs === 'object' ? agyArg(rawArgs.toolSummary) : undefined;
    switch (name) {
        case 'run_command':
            return { name: 'Bash', input: { command: a.CommandLine ?? a.command, description: summary, cwd: a.Cwd } };
        case 'view_file':
        case 'read_file':
            return {
                name: 'Read',
                input: {
                    file_path: a.Path ?? a.AbsolutePath ?? a.TargetFile ?? a.path,
                    offset: a.StartLine,
                    limit: typeof a.StartLine === 'number' && typeof a.EndLine === 'number' ? a.EndLine - a.StartLine + 1 : undefined,
                },
            };
        case 'write_to_file':
        case 'write_file':
            return { name: 'Write', input: { file_path: a.Path ?? a.TargetFile, content: a.Content ?? a.CodeContent } };
        case 'replace_file_content':
        case 'edit_file': {
            // agy 2: one change as Path/Target/Replacement, several as Edits.
            const file = a.Path ?? a.TargetFile;
            if (Array.isArray(a.Edits)) {
                const edits = (a.Edits as Record<string, unknown>[]).map(c => ({ old_string: c?.Target ?? '', new_string: c?.Replacement ?? '' }));
                return { name: 'MultiEdit', input: { file_path: file, edits } };
            }
            return { name: 'Edit', input: { file_path: file, old_string: a.Target ?? a.TargetContent ?? '', new_string: a.Replacement ?? a.ReplacementContent ?? '' } };
        }
        case 'multi_replace_file_content': {
            const chunks = Array.isArray(a.ReplacementChunks) ? (a.ReplacementChunks as Record<string, unknown>[]) : [];
            const edits = chunks.map(c => ({ old_string: c?.TargetContent ?? '', new_string: c?.ReplacementContent ?? '' }));
            return { name: 'MultiEdit', input: { file_path: a.TargetFile, edits } };
        }
        case 'manage_task':
            // A background task stopped or looked at, as Claude Code's own.
            if (a.Action === 'kill' || a.Action === 'kill_all') return { name: 'TaskStop', input: { task_id: a.TaskId } };
            if (a.Action === 'status') return { name: 'TaskOutput', input: { task_id: a.TaskId } };
            return { name: 'manage_task', input: { action: a.Action, task_id: a.TaskId } };
        case 'send_message':
            return { name: 'SendMessage', input: { to: a.Recipient, message: a.Message } };
        case 'call_mcp_tool': {
            const args = a.Arguments && typeof a.Arguments === 'object' && !Array.isArray(a.Arguments) ? (a.Arguments as Record<string, unknown>) : {};
            if (typeof a.ServerName === 'string' && a.ServerName && typeof a.ToolName === 'string' && a.ToolName) {
                return { name: `mcp__${a.ServerName}__${a.ToolName}`, input: args };
            }
            return { name, input: a };
        }
        case 'search_web':
            return { name: 'WebSearch', input: { query: a.query ?? a.Query } };
        case 'read_url_content':
            return { name: 'WebFetch', input: { url: a.Url ?? a.url } };
        case 'grep_search':
            return { name: 'Grep', input: { pattern: a.Query ?? a.query, path: a.SearchPath ?? a.SearchDirectory } };
        case 'find_by_name':
            return { name: 'Glob', input: { pattern: a.Pattern, path: a.SearchDirectory } };
        case 'ask_question': {
            // A question for the person, as the clients know pi's: the chat
            // draws it as one, and a pane with it unanswered waits on them.
            const list = Array.isArray(a.questions) ? (a.questions as Record<string, unknown>[]) : [];
            const questions = list
                .filter(q => q && typeof q === 'object' && typeof q.question === 'string')
                .map(q => ({
                    question: q.question,
                    options: (Array.isArray(q.options) ? q.options : []).map(o => ({ label: typeof o === 'string' ? o : String((o as { label?: unknown })?.label ?? '') })),
                    multiSelect: q.is_multi_select === true,
                }));
            return { name: AGY_ASK, input: { questions } };
        }
        default: {
            // An MCP tool agy calls directly: `mcp_<server>_<tool>`.
            const m = /^mcp_([^_]+)_([\s\S]+)$/.exec(name);
            if (m && !name.startsWith('mcp__')) return { name: `mcp__${m[1]}__${m[2]}`, input: a };
            return { name: name || 'tool', input: a };
        }
    }
}


/**
 * agy's answers ("A1: …", "A2: User Skipped") in the words Claude Code
 * answers with, which the clients read the choices out of. A question
 * skipped has no answer; none answered reads as Claude's own.
 */
export function agyAnswers(result: string, input: Record<string, unknown> | undefined): string {
    const questions = Array.isArray(input?.questions) ? (input.questions as { question?: unknown }[]) : [];
    const lines = result.split(/\r?\n/);
    const pairs: string[] = [];
    let seen = false;
    for (const line of lines) {
        const m = /^A(\d+):\s?(.*)$/.exec(line);
        if (!m) continue;
        seen = true;
        const q = questions[Number(m[1]) - 1]?.question;
        const answer = m[2].trim();
        if (typeof q !== 'string' || !answer || answer === 'User Skipped') continue;
        pairs.push(`"${q}"="${answer}"`);
    }
    if (!seen) return result;
    if (!pairs.length) return 'The user did not answer the questions.';
    return `Your questions have been answered: ${pairs.join(', ')}. You can now continue with these answers in mind.`;
}

/** A pi tool call as the Claude Code tool it matches, so the phone draws it the same way. */
export function piTool(name: string, args: Record<string, unknown>): { name: string; input: Record<string, unknown> } {
    const a = args && typeof args === 'object' ? args : {};
    const edit = (e: unknown) => {
        const o = (e ?? {}) as Record<string, unknown>;
        return { old_string: o.oldText ?? o.old_string ?? '', new_string: o.newText ?? o.new_string ?? '' };
    };
    switch (name) {
        case 'bash': {
            const input: Record<string, unknown> = { command: a.command, timeout: a.timeout };
            if (typeof a.i === 'string' && a.i) input.description = a.i;
            return { name: 'Bash', input };
        }
        case 'read':
            // omp's read also takes a URL.
            if (typeof a.path === 'string' && /^https?:\/\//i.test(a.path)) return { name: 'WebFetch', input: { url: a.path } };
            return { name: 'Read', input: { file_path: a.path, offset: a.offset, limit: a.limit } };
        case 'write':
            return { name: 'Write', input: { file_path: a.path, content: a.content } };
        case 'edit': {
            // omp's hashline (`[path#HASH]`) or patch (`@@:open path`) edit:
            // the text it changed arrives with the result (piResultInput).
            if (typeof a.input === 'string' && !a.path && !a.edits) {
                const file = HASHLINE_HEAD.exec(a.input)?.[1] ?? OMP_PATCH_OPEN.exec(a.input)?.[1]?.trim();
                return { name: 'Edit', input: { file_path: file, old_string: '', new_string: '' } };
            }
            const edits = Array.isArray(a.edits) ? a.edits.map(edit) : [edit(a)];
            return edits.length === 1
                ? { name: 'Edit', input: { file_path: a.path, ...edits[0] } }
                : { name: 'MultiEdit', input: { file_path: a.path, edits } };
        }
        case 'grep':
            return { name: 'Grep', input: { pattern: a.pattern, path: a.path, glob: a.glob } };
        case 'find':
            // omp's find puts semantic query in `query`; pi's find puts glob in `pattern`.
            return { name: 'Glob', input: { pattern: a.pattern ?? a.query, path: a.path } };
        case 'glob':
            // omp's glob puts the pattern in `path`.
            return { name: 'Glob', input: { pattern: a.pattern ?? a.path, path: a.pattern ? a.path : undefined } };
        case 'todo': {
            // omp's todo sends changes (`init` with flat `items` or phased `list`, `done` with a task);
            // the list as it stands arrives with the result (piResultInput).
            const items: string[] = [];
            if (Array.isArray(a.items)) {
                for (const x of a.items) if (typeof x === 'string') items.push(x);
            }
            if (Array.isArray(a.list)) {
                for (const ph of a.list as { items?: unknown }[]) {
                    if (!Array.isArray(ph?.items)) continue;
                    for (const x of ph.items) if (typeof x === 'string') items.push(x);
                }
            }
            return { name: 'TodoWrite', input: { todos: items.map(content => ({ content, status: 'pending' })) } };
        }
        case 'web_search':
            return { name: 'WebSearch', input: { query: a.query } };
        case 'ask': {
            if (typeof args === 'string') return { name: AGY_ASK, input: { questions: parsePiAskHtml(args) } };
            return { name: AGY_ASK, input: { questions: piAskQuestions(a) } };
        }
        default:
            return { name, input: a };
    }
}

const HASHLINE_HEAD = /^\[([^\]\n]+?)#[0-9A-Za-z]+\]/;
const OMP_PATCH_OPEN = /(?:^|\n)@@:open[ \t]+([^\r\n]+)/;
const OMP_DIFF_LINE = /^([ +-])\s*(\d+)\|(.*)$/;
const BLOB_REF_PREFIX = 'blob:sha256:';
const RE_BLOB_REF = /^blob:sha256:([a-f0-9]{64})$/;
const MAX_BLOB_IMAGE_BYTES = 50 * MB;
const RE_HTML_COMMENT = /<!--[\s\S]*?-->/g;
const RE_HTML_SCRIPT_STYLE = /<(script|style)\b[^>]*>[\s\S]*?<\/(?:script|style)>/gi;
const RE_HTML_FORM = /<form\b[^>]*>([\s\S]*?)(?:<\/form>|$)/i;
const RE_HTML_BOOLDECK = /<booldeck\b([^>]*)>([\s\S]*?)<\/booldeck>/gi;
const RE_HTML_CARD = /<card\b([^>]*)>([\s\S]*?)<\/card>/gi;
const RE_HTML_PRE_SVG = /<(?:pre|svg)\b[^>]*>[\s\S]*?<\/(?:pre|svg)>/gi;
const RE_HTML_PARAGRAPH = /<(?:p|h[1-6])\b[^>]*>([\s\S]*?)<\/(?:p|h[1-6])>/i;
const RE_HTML_IMG = /<img\b([^>]*)>/gi;
const RE_HTML_BR = /<br\s*\/?>/gi;
const RE_HTML_CONTROL_TAG = /<(?:input|select|textarea)\b/i;
const RE_HTML_CONTROL_DROP = /<(?:select|textarea|svg)\b[^>]*>[\s\S]*?<\/(?:select|textarea|svg)>|<input\b[^>]*>/gi;
const RE_HTML_ANY_TAG = /<[^>]+>/g;
const RE_HTML_ATTR = /([a-zA-Z_:][a-zA-Z0-9_.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
const RE_HTML_LABEL = /<label\b([^>]*)>([\s\S]*?)<\/label>/gi;
const RE_HTML_OPTION = /<option\b([^>]*)>([\s\S]*?)<\/option>/gi;
const RE_HTML_ENTITY = /&(?:#(\d+)|#x([0-9a-fA-F]+)|(amp|lt|gt|quot|apos|nbsp));/g;
const RE_PI_ASK_JSON_HEAD =
    /^(?:User answers:|No answer before the timeout; submitted the form's current values:|Ask interrupted by message\. Answers the user gave before it:)\s*/;

const collapsePiText = (s: string): string => s.split(/\s+/).filter(Boolean).join(' ');

function decodePiHtml(s: string): string {
    return s.replace(RE_HTML_ENTITY, (m, dec, hex, named) => {
        if (dec) {
            const n = Number.parseInt(dec, 10);
            if (n > 0 && n <= 0x10ffff) return String.fromCodePoint(n);
        } else if (hex) {
            const n = Number.parseInt(hex, 16);
            if (n > 0 && n <= 0x10ffff) return String.fromCodePoint(n);
        } else {
            switch (named) {
                case 'amp':
                    return '&';
                case 'lt':
                    return '<';
                case 'gt':
                    return '>';
                case 'quot':
                    return '"';
                case 'apos':
                    return "'";
                case 'nbsp':
                    return ' ';
            }
        }
        return m;
    });
}

function parsePiAttrs(raw: string): Record<string, string> {
    const attrs: Record<string, string> = {};
    for (const m of raw.matchAll(RE_HTML_ATTR)) {
        const k = m[1].toLowerCase();
        const v = m[2] ?? m[3] ?? m[4] ?? '';
        attrs[k] = decodePiHtml(v);
    }
    return attrs;
}

function stripPiHtmlText(raw: string): string {
    let s = raw.replace(RE_HTML_CONTROL_DROP, ' ');
    s = s.replace(RE_HTML_IMG, (_, attrs) => {
        const alt = parsePiAttrs(attrs).alt;
        return alt ? ` ${alt} ` : ' ';
    });
    s = s.replace(RE_HTML_BR, ' ');
    s = s.replace(RE_HTML_ANY_TAG, '');
    return collapsePiText(decodePiHtml(s));
}

function piAskQuestions(a: Record<string, unknown>): Record<string, unknown>[] {
    if (typeof a.html === 'string') return parsePiAskHtml(a.html);
    let list = Array.isArray(a.questions) ? (a.questions as Record<string, unknown>[]) : [];
    if (!list.length && typeof a.question === 'string' && a.question.trim()) list = [a];
    const questions: Record<string, unknown>[] = [];
    for (const q of list) {
        if (!q || typeof q !== 'object' || typeof q.question !== 'string' || !q.question.trim()) continue;
        const rawOpts = Array.isArray(q.options) ? q.options : [];
        const options: Record<string, unknown>[] = [];
        for (const o of rawOpts) {
            if (typeof o === 'string') options.push({ label: o });
            else if (o && typeof o === 'object') {
                const labelVal = 'label' in o ? o.label : undefined;
                const descVal = 'description' in o ? o.description : undefined;
                const item: Record<string, unknown> = { label: String(labelVal ?? '') };
                if (typeof descVal === 'string' && descVal) item.description = descVal;
                options.push(item);
            }
        }
        const entry: Record<string, unknown> = { question: q.question };
        if (typeof q.header === 'string' && q.header.trim()) entry.header = q.header.trim();
        entry.options = options;
        entry.multiSelect = q.multiSelect === true || q.multi === true || q.is_multi_select === true;
        questions.push(entry);
    }
    return questions;
}

/**
 * Extracts Claude-shaped AskUserQuestion entries from omp's HTML `<form>` ask
 * payload (`<fieldset>`, `<input>`, `<select>`, `<textarea>`, and `<booldeck>`/`<card>`).
 */
export function parsePiAskHtml(raw: string): Record<string, unknown>[] {
    let src = raw.replace(RE_HTML_COMMENT, '').replace(RE_HTML_SCRIPT_STYLE, '');
    const formMatch = RE_HTML_FORM.exec(src);
    if (formMatch) src = formMatch[1];

    const deckQuestions: Record<string, unknown>[] = [];
    const srcNoDeck = src.replace(RE_HTML_BOOLDECK, (_, deckAttrsRaw: string, deckBody: string) => {
        const dAttrs = parsePiAttrs(deckAttrsRaw);
        const deckYes = collapsePiText(dAttrs.yes ?? '') || 'Yes';
        const deckNo = collapsePiText(dAttrs.no ?? '') || 'No';
        for (const cm of deckBody.matchAll(RE_HTML_CARD)) {
            const cAttrs = parsePiAttrs(cm[1]);
            const yes = collapsePiText(cAttrs.yes ?? '') || deckYes;
            const no = collapsePiText(cAttrs.no ?? '') || deckNo;
            const body = cm[2].replace(RE_HTML_PRE_SVG, '');
            let q = '';
            const pm = RE_HTML_PARAGRAPH.exec(body);
            if (pm) q = stripPiHtmlText(pm[1]);
            if (!q) {
                const im = /<img\b([^>]*)>/i.exec(cm[2]);
                if (im) q = collapsePiText(parsePiAttrs(im[1]).alt ?? '');
            }
            if (!q) q = stripPiHtmlText(body);
            if (!q) q = collapsePiText(cAttrs.name ?? '');
            if (q) deckQuestions.push({ question: q, options: [{ label: yes }, { label: no }], multiSelect: false });
        }
        return '';
    });

    const labelFor = new Map<string, string>();
    for (const lm of srcNoDeck.matchAll(RE_HTML_LABEL)) {
        if (RE_HTML_CONTROL_TAG.test(lm[2])) continue;
        const target = parsePiAttrs(lm[1]).for;
        if (target && !labelFor.has(target)) labelFor.set(target, stripPiHtmlText(lm[2]));
    }

    type PiHtmlField = { question: string; options: { label: string }[]; multiSelect: boolean };
    const fields: PiHtmlField[] = [];
    const groups = new Map<string, PiHtmlField>();
    let fieldsetDepth = 0;
    let sectionTitle = '';
    let caption = '';

    const addControl = (tag: string, attrRaw: string, inner: string, wrapLabel: string) => {
        const attrs = parsePiAttrs(attrRaw);
        const name = attrs.name ?? '';
        let own = wrapLabel;
        if (!own && attrs.id) own = labelFor.get(attrs.id) ?? '';
        if (tag === 'input') {
            const typ = (attrs.type ?? 'text').toLowerCase() || 'text';
            if (typ === 'hidden' || typ === 'button' || typ === 'submit' || typ === 'reset' || typ === 'file' || typ === 'image') return;
            if (typ === 'radio' || typ === 'checkbox') {
                const optLabel = own || collapsePiText(attrs.value ?? '');
                const key = `${typ}\0${name}`;
                if (name) {
                    const existing = groups.get(key);
                    if (existing) {
                        if (optLabel) existing.options.push({ label: optLabel });
                        return;
                    }
                }
                const q = caption || sectionTitle || optLabel || name;
                caption = '';
                const f: PiHtmlField = { question: q, options: optLabel ? [{ label: optLabel }] : [], multiSelect: typ === 'checkbox' };
                fields.push(f);
                if (name) groups.set(key, f);
                return;
            }
            const q = own || caption || sectionTitle || name;
            caption = '';
            fields.push({ question: q, options: [], multiSelect: false });
            return;
        }
        if (tag === 'textarea') {
            const q = own || caption || sectionTitle || name;
            caption = '';
            fields.push({ question: q, options: [], multiSelect: false });
            return;
        }
        if (tag === 'select') {
            const q = own || caption || sectionTitle || name;
            caption = '';
            const multi = 'multiple' in attrs;
            const opts: { label: string }[] = [];
            for (const om of inner.matchAll(RE_HTML_OPTION)) {
                const lbl = stripPiHtmlText(om[2]) || collapsePiText(parsePiAttrs(om[1]).value ?? '');
                if (lbl) opts.push({ label: lbl });
            }
            fields.push({ question: q, options: opts, multiSelect: multi });
        }
    };

    const findClose = (s: string, from: number, tag: string): [number, number] => {
        const openPat = '<' + tag;
        const closePat = '</' + tag;
        const lower = s.toLowerCase();
        let depth = 1;
        let pos = from;
        while (pos < lower.length) {
            const nextOpen = lower.indexOf(openPat, pos);
            const nextClose = lower.indexOf(closePat, pos);
            if (nextClose < 0) return [s.length, s.length];
            if (nextOpen >= 0 && nextOpen < nextClose) {
                const abs = nextOpen + openPat.length;
                const ch = lower[abs];
                if (ch === '>' || ch === '/' || ch === ' ' || ch === '\t' || ch === '\n' || ch === '\r') depth++;
                pos = abs;
                continue;
            }
            const gt = lower.indexOf('>', nextClose);
            if (gt < 0) return [nextClose, s.length];
            depth--;
            if (depth === 0) return [nextClose, gt + 1];
            pos = gt + 1;
        }
        return [s.length, s.length];
    };

    const scanControls = (s: string, wrapLabel: string) => {
        let pos = 0;
        while (pos < s.length) {
            const lt = s.indexOf('<', pos);
            if (lt < 0) break;
            const gt = s.indexOf('>', lt);
            if (gt < 0) break;
            const trimmed = s.slice(lt + 1, gt).trim();
            const next = gt + 1;
            if (!trimmed || trimmed[0] === '/' || trimmed[0] === '!') {
                pos = next;
                continue;
            }
            const sp = trimmed.search(/[\s/]/);
            const tName = (sp >= 0 ? trimmed.slice(0, sp) : trimmed).toLowerCase();
            const attrRaw = sp >= 0 ? trimmed.slice(sp).replace(/[/\s]+$/, '') : '';
            if (tName === 'input') {
                addControl('input', attrRaw, '', wrapLabel);
                pos = next;
            } else if (tName === 'select' || tName === 'textarea') {
                const [iEnd, after] = findClose(s, next, tName);
                addControl(tName, attrRaw, s.slice(next, iEnd), wrapLabel);
                pos = after;
            } else pos = next;
        }
    };

    let pos = 0;
    while (pos < srcNoDeck.length) {
        const lt = srcNoDeck.indexOf('<', pos);
        if (lt < 0) break;
        const gt = srcNoDeck.indexOf('>', lt);
        if (gt < 0) break;
        let trimmed = srcNoDeck.slice(lt + 1, gt).trim();
        const next = gt + 1;
        if (!trimmed || trimmed[0] === '!') {
            pos = next;
            continue;
        }
        const closing = trimmed[0] === '/';
        if (closing) trimmed = trimmed.slice(1).trim();
        const sp = trimmed.search(/[\s/]/);
        const tName = (sp >= 0 ? trimmed.slice(0, sp) : trimmed).toLowerCase();
        const attrRaw = sp >= 0 ? trimmed.slice(sp).replace(/[/\s]+$/, '') : '';
        if (closing) {
            if (tName === 'fieldset' && fieldsetDepth > 0) {
                fieldsetDepth--;
                if (fieldsetDepth === 0) {
                    sectionTitle = '';
                    caption = '';
                }
            }
            pos = next;
            continue;
        }
        switch (tName) {
            case 'fieldset':
                fieldsetDepth++;
                if (fieldsetDepth === 1) {
                    sectionTitle = '';
                    caption = '';
                }
                pos = next;
                break;
            case 'legend': {
                const [iEnd, after] = findClose(srcNoDeck, next, 'legend');
                const txt = stripPiHtmlText(srcNoDeck.slice(next, iEnd));
                if (fieldsetDepth <= 1) sectionTitle = txt;
                else if (txt) caption = txt;
                pos = after;
                break;
            }
            case 'p':
            case 'h1':
            case 'h2':
            case 'h3':
            case 'h4':
            case 'h5':
            case 'h6': {
                const [iEnd, after] = findClose(srcNoDeck, next, tName);
                const inner = srcNoDeck.slice(next, iEnd);
                if (RE_HTML_CONTROL_TAG.test(inner)) pos = next;
                else {
                    const txt = stripPiHtmlText(inner);
                    if (txt) caption = txt;
                    pos = after;
                }
                break;
            }
            case 'ul':
            case 'ol':
            case 'table':
            case 'pre': {
                const [iEnd, after] = findClose(srcNoDeck, next, tName);
                const inner = srcNoDeck.slice(next, iEnd);
                if (RE_HTML_CONTROL_TAG.test(inner)) pos = next;
                else {
                    caption = '';
                    pos = after;
                }
                break;
            }
            case 'label': {
                const [iEnd, after] = findClose(srcNoDeck, next, 'label');
                const inner = srcNoDeck.slice(next, iEnd);
                if (RE_HTML_CONTROL_TAG.test(inner)) scanControls(inner, stripPiHtmlText(inner));
                pos = after;
                break;
            }
            case 'input':
                addControl('input', attrRaw, '', '');
                pos = next;
                break;
            case 'select':
            case 'textarea': {
                const [iEnd, after] = findClose(srcNoDeck, next, tName);
                addControl(tName, attrRaw, srcNoDeck.slice(next, iEnd), '');
                pos = after;
                break;
            }
            default:
                pos = next;
        }
    }

    const out: Record<string, unknown>[] = [];
    for (const f of fields) {
        if (f.question) out.push({ question: f.question, options: f.options, multiSelect: f.multiSelect });
    }
    out.push(...deckQuestions);
    return out;
}

function piAskValStr(v: unknown, opts?: string[]): string {
    if (typeof v === 'string') return v.trim();
    if (typeof v === 'boolean') {
        if (opts && opts.length === 2) return v ? opts[0] : opts[1];
        return v ? 'Yes' : 'No';
    }
    if (typeof v === 'number' && Number.isFinite(v)) return String(v);
    if (Array.isArray(v)) {
        return v
            .map(el => piAskValStr(el))
            .filter(Boolean)
            .join(', ');
    }
    return '';
}

export function piAskAnswers(text: string, details: unknown, input: Record<string, unknown> | undefined): string {
    const trimmed = text.trim();
    if (
        trimmed.startsWith('Your questions have been answered:') ||
        trimmed.startsWith('The user answered:') ||
        trimmed.startsWith('The user did not answer')
    ) {
        return text;
    }
    const rawQs = Array.isArray(input?.questions) ? (input.questions as Record<string, unknown>[]) : [];
    const qs: string[] = [];
    const qOpts: string[][] = [];
    for (const r of rawQs) {
        qs.push(typeof r?.question === 'string' ? r.question : '');
        const opts: string[] = [];
        if (Array.isArray(r?.options)) {
            for (const o of r.options) {
                if (typeof o === 'string') opts.push(o);
                else if (o && typeof o === 'object' && 'label' in o && typeof o.label === 'string') opts.push(o.label);
            }
        }
        qOpts.push(opts);
    }
    const matchQ = (cand: string, idx: number): [string, number] => {
        for (let i = 0; i < qs.length; i++) if (qs[i] === cand && qs[i]) return [qs[i], i];
        const cNorm = collapsePiText(cand);
        if (cNorm) {
            for (let i = 0; i < qs.length; i++) if (collapsePiText(qs[i]) === cNorm) return [qs[i], i];
        }
        if (cand) return [cand, -1];
        if (idx >= 0 && idx < qs.length) return [qs[idx], idx];
        return ['', -1];
    };
    const formatPairs = (pairs: string[]) =>
        pairs.length ? `Your questions have been answered: ${pairs.join(', ')}. You can now continue with these answers in mind.` : 'The user did not answer the questions.';

    const d = details && typeof details === 'object' ? (details as Record<string, unknown>) : null;
    if (d) {
        if (Array.isArray(d.answers)) {
            const pairs: string[] = [];
            d.answers.forEach((a, i) => {
                if (!a || typeof a !== 'object') return;
                const rec = a as { question?: unknown; answer?: unknown };
                const ans = typeof rec.answer === 'string' ? rec.answer.trim() : '';
                if (!ans) return;
                const [q] = matchQ(typeof rec.question === 'string' ? rec.question : '', i);
                if (q) pairs.push(`"${q}"="${ans}"`);
            });
            if (pairs.length) return formatPairs(pairs);
            if (d.timedOut === true || d.answers.length > 0) return 'The user did not answer the questions.';
        } else if (d.answers && typeof d.answers === 'object') {
            const ansMap = d.answers as Record<string, unknown>;
            const keys = Object.keys(ansMap);
            const pairs: string[] = [];
            keys.forEach((k, i) => {
                const v = piAskValStr(ansMap[k]);
                if (!v) return;
                let [q] = matchQ(k, -1);
                if (q === k && qs.length === keys.length) q = qs[i];
                else if (q === k && qs.length === 1 && keys.length === 1) q = qs[0];
                if (q) pairs.push(`"${q}"="${v}"`);
            });
            if (pairs.length) return formatPairs(pairs);
            if (d.timedOut === true) return 'The user did not answer the questions.';
        }
    }

    if (trimmed.startsWith('The ask timed out before the user answered')) return 'The user did not answer the questions.';
    const head = RE_PI_ASK_JSON_HEAD.exec(trimmed);
    if (head) {
        let body = trimmed.slice(head[0].length);
        const noteAt = body.indexOf('\nOption notes:');
        if (noteAt >= 0) body = body.slice(0, noteAt);
        try {
            const parsed = JSON.parse(body.trim());
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                const data = parsed as Record<string, unknown>;
                const keys = Object.keys(data);
                const pairs: string[] = [];
                keys.forEach((k, i) => {
                    let [q, qi] = matchQ(k, -1);
                    if (qi < 0 && qs.length === keys.length) {
                        q = qs[i];
                        qi = i;
                    } else if (qi < 0 && qs.length === 1 && keys.length === 1) {
                        q = qs[0];
                        qi = 0;
                    }
                    const v = piAskValStr(data[k], qi >= 0 ? qOpts[qi] : undefined);
                    if (q && v) pairs.push(`"${q}"="${v}"`);
                });
                return formatPairs(pairs);
            }
        } catch {
            // Fall through to raw text.
        }
    }
    return text;
}

/** Reconstructs `{old, new}` hunks from omp's numbered diff (` 12|ctx`, `-13|old`, `+13|new`). */
function parseOmpDiff(diff: string): { old: string; new: string }[] {
    const hunks: { old: string; new: string }[] = [];
    let oldLines: string[] = [];
    let newLines: string[] = [];
    let changed = false;
    let lastOldLine = 0;
    const flush = () => {
        if (changed) hunks.push({ old: oldLines.join('\n'), new: newLines.join('\n') });
        oldLines = [];
        newLines = [];
        changed = false;
        lastOldLine = 0;
    };
    for (const raw of diff.split('\n')) {
        const line = raw.endsWith('\r') ? raw.slice(0, -1) : raw;
        const m = OMP_DIFF_LINE.exec(line);
        if (!m) {
            flush();
            continue;
        }
        const op = m[1];
        const num = Number(m[2]);
        const body = m[3];
        if (op === ' ' && lastOldLine > 0 && num > lastOldLine + 1) flush();
        if (op === ' ') {
            oldLines.push(body);
            newLines.push(body);
            lastOldLine = num;
        } else if (op === '-') {
            oldLines.push(body);
            changed = true;
            lastOldLine = num;
        } else {
            newLines.push(body);
            changed = true;
        }
    }
    flush();
    return hunks;
}

/** Resolves an omp `blob:sha256:<hash>` file from the `blobs/` directory beside `sessions/` (or beside the transcript). */
function readPiBlob(transcriptPath: string, hash: string, mediaType: string): Buffer | null {
    if (!transcriptPath) return null;
    const ext = IMAGE_EXT[mediaType];
    if (!ext) return null;
    const dirs: string[] = [];
    let cur = path.dirname(transcriptPath);
    for (let i = 0; i < 5; i++) {
        if (path.basename(cur) === 'sessions') {
            dirs.push(path.join(path.dirname(cur), 'blobs'));
            break;
        }
        const parent = path.dirname(cur);
        if (parent === cur) break;
        cur = parent;
    }
    dirs.push(path.join(path.dirname(transcriptPath), 'blobs'));
    for (const dir of dirs) {
        for (const name of [hash, `${hash}.${ext}`]) {
            const p = path.join(dir, name);
            try {
                const st = fs.statSync(p);
                if (st.isFile() && st.size > 0 && st.size <= MAX_BLOB_IMAGE_BYTES) return fs.readFileSync(p);
            } catch {
                // try next candidate
            }
        }
    }
    return null;
}

/**
 * A tool's input completed from its result's details, which omp gives:
 * a hashline/patch edit's old and new text (or reconstructed diff hunks when
 * snapshots were pruned or multiple files were edited), and the todo list
 * after the change. Null when there is nothing to add.
 */
export function piResultInput(name: string, input: Record<string, unknown> | undefined, details: unknown): Record<string, unknown> | null {
    if (!details || typeof details !== 'object') return null;
    const d = details as Record<string, unknown>;
    if (name === 'Edit' && !input?.old_string && !input?.new_string) {
        if (typeof d.oldText === 'string' && typeof d.newText === 'string') {
            return { ...input, file_path: (typeof d.path === 'string' && d.path) || input?.file_path, old_string: d.oldText, new_string: d.newText };
        }
        if (Array.isArray(d.perFileResults) && d.perFileResults.length > 0) {
            const entries: { file_path: string; old_string: string; new_string: string }[] = [];
            const fallbackPath = typeof input?.file_path === 'string' ? input.file_path : '';
            for (const rawPf of d.perFileResults) {
                if (!rawPf || typeof rawPf !== 'object') continue;
                const pf = rawPf as Record<string, unknown>;
                const fp = (typeof pf.path === 'string' && pf.path) || fallbackPath;
                if (typeof pf.oldText === 'string' && typeof pf.newText === 'string') {
                    entries.push({ file_path: fp, old_string: pf.oldText, new_string: pf.newText });
                } else if (typeof pf.diff === 'string' && pf.diff) {
                    for (const h of parseOmpDiff(pf.diff)) entries.push({ file_path: fp, old_string: h.old, new_string: h.new });
                }
            }
            if (entries.length === 1) {
                return { ...input, file_path: entries[0].file_path || input?.file_path, old_string: entries[0].old_string, new_string: entries[0].new_string };
            }
            if (entries.length > 1) {
                const distinct = new Set(entries.map(e => e.file_path).filter(Boolean));
                const firstPath = entries.find(e => e.file_path)?.file_path || input?.file_path;
                const edits =
                    distinct.size > 1
                        ? entries.map(e => ({ file_path: e.file_path, old_string: e.old_string, new_string: e.new_string }))
                        : entries.map(e => ({ old_string: e.old_string, new_string: e.new_string }));
                return { file_path: firstPath, edits };
            }
        }
        if (typeof d.diff === 'string' && d.diff) {
            const hunks = parseOmpDiff(d.diff);
            const fp = (typeof d.path === 'string' && d.path) || input?.file_path;
            if (hunks.length === 1) {
                return { ...input, file_path: fp, old_string: hunks[0].old, new_string: hunks[0].new };
            }
            if (hunks.length > 1) {
                return { file_path: fp, edits: hunks.map(h => ({ old_string: h.old, new_string: h.new })) };
            }
            if (typeof d.path === 'string' && d.path && !input?.file_path) {
                return { ...input, file_path: d.path };
            }
        }
    }
    if (name === 'TodoWrite' && Array.isArray(d.phases)) {
        const todos: { content: string; status: string }[] = [];
        for (const ph of d.phases as { tasks?: unknown }[]) {
            if (!Array.isArray(ph?.tasks)) continue;
            for (const t of ph.tasks as { content?: unknown; status?: unknown }[]) {
                if (typeof t?.content !== 'string') continue;
                const status = t.status === 'completed' || t.status === 'in_progress' ? t.status : 'pending';
                todos.push({ content: t.content, status });
            }
        }
        return { ...input, todos };
    }
    if (name === AGY_ASK && Array.isArray(d.answers)) {
        const existing = Array.isArray(input?.questions) ? input.questions : [];
        if (existing.length === 0 && d.answers.length > 0) {
            const qs = (d.answers as { question?: unknown }[])
                .filter(a => typeof a?.question === 'string' && a.question.trim())
                .map(a => ({ question: a.question, options: [], multiSelect: false }));
            if (qs.length > 0) return { ...input, questions: qs };
        }
    }
    return null;
}

/**
 * A tool's result text as the phone shows it: omp's file read heads the
 * text with `[path#HASH]` and numbers each line `N:`, for the model's
 * edits; its details carry the text as the user sees it. For ask_user_question,
 * answers from omp's ask result are formatted as Claude Code's answer text.
 */
export function piResultText(name: string, text: string, details: unknown, input?: Record<string, unknown>, isError?: boolean): string {
    const d = details && typeof details === 'object' ? (details as Record<string, unknown>) : null;
    const shown = d?.displayContent as { text?: unknown } | undefined;
    if (name === 'Read' && d?.rowPrefixes && typeof shown?.text === 'string') return shown.text;
    if (name === AGY_ASK && !isError) return piAskAnswers(text, details, input);
    return text;
}

interface CodexContent {
    type?: string;
    text?: string;
    image_url?: string;
}

/** An `item_completed` CommandExecution: a command Codex ran for a code-mode cell. */
interface CodexCommandExecution {
    type?: string;
    id?: string;
    command?: string[];
    cwd?: string;
    status?: string;
    aggregated_output?: string;
    exit_code?: number | null;
}

/** `file:///Users/me/repo` as a path; a plain path stays as it is. */
export function codexFileUrlPath(url: unknown): string | undefined {
    if (typeof url !== 'string' || !url) return undefined;
    if (!url.startsWith('file://')) return url;
    try {
        return decodeURIComponent(url.slice('file://'.length)) || undefined;
    } catch {
        return undefined;
    }
}

/** The cell an `exec` output says still runs ("Script running with cell ID g17:1"). */
function codexRunningCell(output: unknown): string | undefined {
    const first = Array.isArray(output) ? (output as CodexContent[]).find(b => b?.type === 'input_text' || b?.type === 'output_text')?.text : output;
    if (typeof first !== 'string' || !first.startsWith('Script running')) return undefined;
    return codexCellOutput(first).cell;
}

/** The cell a `wait` call waits on. */
function codexWaitCell(args: string | undefined): string | undefined {
    try {
        const v: unknown = JSON.parse(args ?? '{}');
        const cell = v && typeof v === 'object' ? (v as { cell_id?: unknown }).cell_id : undefined;
        return typeof cell === 'string' && cell ? cell : undefined;
    } catch {
        return undefined;
    }
}

interface CodexItem {
    type?: string;
    /** Of a `compacted` record: the preface and the summary. */
    message?: string;
    item?: CodexCommandExecution;
    id?: string;
    role?: string;
    status?: string;
    content?: CodexContent[];
    summary?: { text?: string }[];
    name?: string;
    arguments?: string;
    input?: string;
    call_id?: string;
    action?: { command?: string[]; workdir?: string };
    output?: unknown;
}

/** `<environment_context>…</environment_context>` and its kin: what Codex tells the model, not what the user typed. */
function isCodexContext(text: string): boolean {
    const m = /^\s*<([a-z][a-z0-9_]*)>/.exec(text);
    if (m && text.includes(`</${m[1]}>`)) return true;
    // The history Codex rebuilds for its approval reviewer, written as plain
    // prose: no XML wrapper, but never something the user typed.
    const head = text.trimStart();
    return head.startsWith('The following is the Codex agent history') || text.includes('>>> RETAINED USER INSTRUCTIONS START');
}

/**
 * The verdict Codex's approval reviewer (guardian) answers with:
 * `{"risk_level":"low","user_authorization":"medium","outcome":"allow","rationale":"…"}`,
 * maybe in a json fence. It is Codex talking to itself, never a reply to the person.
 */
export function isGuardianAssessment(text: string): boolean {
    let t = text.trim();
    const fence = /^```(?:json)?\s*\n([\s\S]*?)\n?```$/.exec(t);
    if (fence) t = fence[1].trim();
    if (!t.startsWith('{') || !t.endsWith('}') || !t.includes('"risk_level"')) return false;
    try {
        const o = JSON.parse(t) as Record<string, unknown>;
        return !!o && typeof o === 'object' && 'risk_level' in o && ('outcome' in o || 'user_authorization' in o || 'rationale' in o);
    } catch {
        return false;
    }
}

/** A Codex tool call as the Claude Code tool it matches, so the phone draws it the same way. */
export function codexTool(p: CodexItem): { name: string; input: Record<string, unknown> } {
    const shell = (cmd: unknown, cwd?: unknown) => {
        // ["bash", "-lc", "the command"] reads as the command itself.
        const argv = Array.isArray(cmd) ? cmd.map(String) : typeof cmd === 'string' ? [cmd] : [];
        const command = argv.length >= 3 && /(^|\/)(ba|z)?sh$/.test(argv[0]) && argv[1].startsWith('-') ? argv.slice(2).join(' ') : argv.join(' ');
        return { name: 'Bash', input: { command, cwd } };
    };
    if (p.type === 'local_shell_call') return shell(p.action?.command, p.action?.workdir);
    if (p.type === 'custom_tool_call') {
        const name = p.name ?? 'tool';
        return name === 'apply_patch' ? { name: 'apply_patch', input: { patch: p.input ?? '' } } : { name, input: { input: p.input ?? '' } };
    }
    let args: Record<string, unknown> = {};
    try {
        const v: unknown = JSON.parse(p.arguments ?? '{}');
        if (v && typeof v === 'object') args = v as Record<string, unknown>;
    } catch {
        args = { arguments: p.arguments };
    }
    switch (p.name) {
        case 'shell':
        case 'container.exec':
            return shell(args.command, args.workdir);
        case 'exec_command':
            return shell(args.cmd ?? args.command, args.workdir);
        default:
            return { name: p.name ?? 'tool', input: args };
    }
}

/**
 * The rollout file Codex writes for a session, from the thread ID its
 * herdr integration reports: `rollout-<time>-<id>.jsonl` in a folder per
 * day under ~/.codex/sessions. A session Codex resumes after an interrupt
 * goes on in `rollout-<time>-<id>_<new id>.jsonl` (Discord: wyang1991), so
 * those count too, and of all the files the one written last wins: the
 * original stops at the interrupt.
 */
export function findCodexTranscript(id: string, home = os.homedir()): string | null {
    if (!validSessionId(id)) return null;
    const list = (dir: string) => {
        try {
            return fs.readdirSync(dir);
        } catch {
            return [];
        }
    };
    const mine = (f: string) =>
        f.startsWith('rollout-') && f.endsWith('.jsonl') && (f.endsWith(`-${id}.jsonl`) || f.includes(`-${id}_`) || f.endsWith(`_${id}.jsonl`));
    let best: string | null = null;
    let bestAt = -Infinity;
    // Under CODEX_HOME too, and any other home a pane's Codex was seen using (Discord: leslie_luo).
    for (const root of codexHomes(home).map(h => path.join(h, 'sessions')))
        for (const y of list(root)) {
            for (const m of list(path.join(root, y))) {
                for (const d of list(path.join(root, y, m))) {
                    const dir = path.join(root, y, m, d);
                    for (const f of list(dir)) {
                        if (!mine(f)) continue;
                        const file = path.join(dir, f);
                        let at: number;
                        try {
                            at = fs.statSync(file).mtimeMs;
                        } catch {
                            continue;
                        }
                        if (at > bestAt || (at === bestAt && best !== null && file > best)) {
                            best = file;
                            bestAt = at;
                        }
                    }
                }
            }
        }
    return best;
}

/**
 * The session file pi writes, from what pi's herdr integration reports:
 * the file's path, or the session ID, which ends the file's name
 * (`<time>_<id>.jsonl` in a folder per cwd under ~/.pi/agent/sessions).
 */
export function findPiTranscript(kind: string, value: string, home = os.homedir()): string | null {
    // pi's and oh-my-pi's (omp's): the same files, each under its own root.
    const roots = [path.join(home, '.pi', 'agent', 'sessions'), path.join(home, '.omp', 'agent', 'sessions')];
    if (kind === 'path' || path.isAbsolute(value)) {
        // Only pi's own session files, whatever the pane reports.
        try {
            const p = fs.realpathSync(value);
            if (!p.endsWith('.jsonl')) return null;
            return roots.some(root => {
                try {
                    return p.startsWith(fs.realpathSync(root) + path.sep);
                } catch {
                    return false;
                }
            })
                ? p
                : null;
        } catch {
            return null;
        }
    }
    if (!validSessionId(value)) return null;
    for (const root of roots) {
        let dirs: string[];
        try {
            dirs = fs.readdirSync(root);
        } catch {
            continue;
        }
        for (const dir of dirs) {
            let files: string[];
            try {
                files = fs.readdirSync(path.join(root, dir));
            } catch {
                continue;
            }
            const f = files.find(f => f.endsWith(`_${value}.jsonl`));
            if (f) return path.join(root, dir, f);
        }
    }
    return null;
}

const IMAGE_EXT: Record<string, string> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/gif': 'gif', 'image/webp': 'webp' };

/** Transcript images on disk, named by content hash, so the phone loads them by URL instead of inside chat JSON. */
export class HerdrImageStore {
    private seen = new Set<string>();

    constructor(readonly dir: string) {}

    put(b64: string, mediaType: string): string | null {
        const ext = IMAGE_EXT[mediaType];
        if (!ext) return null;
        const name = crypto.createHash('sha256').update(b64).digest('hex').slice(0, 32) + '.' + ext;
        if (this.seen.has(name)) return name;
        const file = path.join(this.dir, name);
        try {
            if (!fs.existsSync(file)) {
                fs.mkdirSync(this.dir, { recursive: true, mode: 0o700 });
                const tmp = `${file}.${process.pid}.${crypto.randomBytes(4).toString('hex')}.tmp`;
                try {
                    fs.writeFileSync(tmp, Buffer.from(b64, 'base64'), { mode: 0o600 });
                    fs.renameSync(tmp, file);
                } catch (err) {
                    try {
                        fs.unlinkSync(tmp);
                    } catch {
                        // best-effort cleanup
                    }
                    throw err;
                }
            }
        } catch {
            return null;
        }
        this.seen.add(name);
        return name;
    }

    putRaw(raw: Buffer, mediaType: string): string | null {
        const ext = IMAGE_EXT[mediaType];
        if (!ext || raw.length === 0 || raw.length > MAX_BLOB_IMAGE_BYTES) return null;
        const name = crypto.createHash('sha256').update(raw).digest('hex').slice(0, 32) + '.' + ext;
        if (this.seen.has(name)) return name;
        const file = path.join(this.dir, name);
        try {
            if (!fs.existsSync(file)) {
                fs.mkdirSync(this.dir, { recursive: true, mode: 0o700 });
                const tmp = `${file}.${process.pid}.${crypto.randomBytes(4).toString('hex')}.tmp`;
                try {
                    fs.writeFileSync(tmp, raw, { mode: 0o600 });
                    fs.renameSync(tmp, file);
                } catch (err) {
                    try {
                        fs.unlinkSync(tmp);
                    } catch {
                        // best-effort cleanup
                    }
                    throw err;
                }
            }
        } catch {
            return null;
        }
        this.seen.add(name);
        return name;
    }

    /** The file for a name this store hands out, or null for anything else. */
    file(name: string): string | null {
        return /^[0-9a-f]{32}\.(png|jpg|gif|webp)$/.test(name) ? path.join(this.dir, name) : null;
    }
}

export function validSessionId(id: string): boolean {
    return id.length > 0 && id.length <= 80 && /^[0-9a-fA-F-]+$/.test(id);
}

/**
 * The session file Claude Code writes for `id`. Claude names the project
 * folder after the cwd with every non-alphanumeric character replaced by
 * '-', so that is tried first, then every project folder. Claude keeps its
 * projects in CLAUDE_CONFIG_DIR when that is set, else in ~/.claude; `extra`
 * adds the folders running Claude processes use, for a Claude whose HOME or
 * CLAUDE_CONFIG_DIR differs from Alma's (Discord: Margma).
 */
export function findClaudeTranscript(id: string, cwd: string | undefined, home = os.homedir(), extra: string[] = []): string | null {
    if (!validSessionId(id)) return null;
    const configDirs = [process.env.CLAUDE_CONFIG_DIR, path.join(home, '.claude'), ...extra].filter((d): d is string => !!d);
    const roots = [...new Set(configDirs.map(d => path.join(d, 'projects')))];
    if (cwd) {
        for (const root of roots) {
            const p = path.join(root, cwd.replace(/[^A-Za-z0-9]/g, '-'), id + '.jsonl');
            if (fs.existsSync(p)) return p;
        }
    }
    for (const root of roots) {
        let dirs: string[];
        try {
            dirs = fs.readdirSync(root);
        } catch {
            continue;
        }
        for (const dir of dirs) {
            const p = path.join(root, dir, id + '.jsonl');
            if (fs.existsSync(p)) return p;
        }
    }
    return null;
}

/**
 * The config folders of the Claude Code processes running now, from their
 * environment: CLAUDE_CONFIG_DIR, else HOME/.claude. `ps -E` on macOS, /proc
 * on Linux; elsewhere none are known.
 */
export function claudeProcessConfigDirs(): string[] {
    if (process.platform !== 'darwin' && process.platform !== 'linux') return [];
    let pids: string[];
    try {
        pids = execFileSync('pgrep', ['-f', 'claude'], { encoding: 'utf8', timeout: 2_000 }).split('\n').filter(Boolean);
    } catch {
        return [];
    }
    const envs: string[] = [];
    if (process.platform === 'darwin') {
        if (pids.length === 0) return [];
        try {
            envs.push(...execFileSync('ps', ['-ww', '-E', '-o', 'command=', '-p', pids.join(',')], { encoding: 'utf8', timeout: 2_000 }).split('\n'));
        } catch (err) {
            // ps fails when one of the PIDs is gone, yet prints the rest.
            envs.push(...String((err as { stdout?: unknown }).stdout ?? '').split('\n'));
        }
    } else {
        for (const pid of pids) {
            try {
                envs.push(fs.readFileSync(`/proc/${pid}/environ`, 'utf8').split('\0').join(' '));
            } catch {
                /* gone, or not ours */
            }
        }
    }
    return [...new Set(envs.map(claudeConfigDirOf).filter((d): d is string => !!d))];
}

/** claudeProcessConfigDirs without blocking: for callers on a poll. */
export async function claudeProcessConfigDirsAsync(): Promise<string[]> {
    if (process.platform !== 'darwin' && process.platform !== 'linux') return [];
    const run = (cmd: string, args: string[]) =>
        new Promise<string>(resolve =>
            execFile(cmd, args, { encoding: 'utf8', timeout: 2_000, maxBuffer: 16 * 1024 * 1024 }, (_err, out) => resolve(String(out ?? '')))
        );
    const pids = (await run('pgrep', ['-f', 'claude'])).split('\n').filter(Boolean);
    if (pids.length === 0) return [];
    const envs: string[] = [];
    if (process.platform === 'darwin') {
        // ps fails when one of the PIDs is gone, yet prints the rest.
        envs.push(...(await run('ps', ['-ww', '-E', '-o', 'command=', '-p', pids.join(',')])).split('\n'));
    } else {
        for (const pid of pids) {
            try {
                envs.push((await fs.promises.readFile(`/proc/${pid}/environ`, 'utf8')).split('\0').join(' '));
            } catch {
                /* gone, or not ours */
            }
        }
    }
    return [...new Set(envs.map(claudeConfigDirOf).filter((d): d is string => !!d))];
}

/** The folder Claude keeps its projects in, from a space-joined environment. */
export function claudeConfigDirOf(env: string): string | null {
    const config = /(?:^|\s)CLAUDE_CONFIG_DIR=(\/\S*)/.exec(env)?.[1];
    if (config) return config;
    const home = /(?:^|\s)HOME=(\/\S*)/.exec(env)?.[1];
    return home ? path.join(home, '.claude') : null;
}

/** A subagent Claude Code ran for one Agent/Task tool call, from the meta file it writes beside the transcript. */
export interface ClaudeSubagent {
    file: string;
    agentType?: string;
    description?: string;
    finished: boolean;
}

/**
 * The transcript of the subagent started by tool call `toolUseId` in the
 * session `sessionFile`. Claude Code writes `<session>/subagents/agent-<id>.jsonl`
 * with a `.meta.json` naming the tool call.
 */
export function findClaudeSubagent(sessionFile: string, toolUseId: string): ClaudeSubagent | null {
    if (!/^[A-Za-z0-9_-]{1,100}$/.test(toolUseId)) return null;
    const dir = path.join(sessionFile.replace(/\.jsonl$/, ''), 'subagents');
    let names: string[];
    try {
        names = fs.readdirSync(dir);
    } catch {
        return null;
    }
    for (const name of names) {
        if (!name.endsWith('.meta.json')) continue;
        let meta: { toolUseId?: string; agentType?: string; description?: string; finished?: boolean };
        try {
            meta = JSON.parse(fs.readFileSync(path.join(dir, name), 'utf8'));
        } catch {
            continue;
        }
        if (meta?.toolUseId !== toolUseId) continue;
        const file = path.join(dir, name.replace(/\.meta\.json$/, '.jsonl'));
        if (!fs.existsSync(file)) return null;
        return { file, agentType: meta.agentType || undefined, description: meta.description || undefined, finished: meta.finished === true };
    }
    return null;
}

interface PiAgentRecord {
    id: string;
    type?: unknown;
    description?: unknown;
    status?: unknown;
    sessionFile?: unknown;
}

const piStr = (v: unknown): string | undefined => (typeof v === 'string' && v ? v : undefined);

/**
 * The transcript of the subagent pi-subagents ran for tool call `toolCallId`
 * in the pi session `sessionFile`. Each subagent is a pi session of its own,
 * whose header names the parent session; the parent records it as a
 * `subagents:record` entry (id, status, sessionFile), and the Agent call's
 * result carries the agent's id in its details. A run with no record yet (a
 * foreground one still at work) is found by its header and its prompt.
 */
export function findPiSubagent(sessionFile: string, toolCallId: string): ClaudeSubagent | null {
    if (!toolCallId || toolCallId.length > 200) return null;
    let text: string;
    try {
        text = fs.readFileSync(sessionFile, 'utf8');
    } catch {
        return null;
    }
    const quoted = JSON.stringify(toolCallId);
    let sessionId: string | undefined;
    let args: Record<string, unknown> | undefined;
    let agentId: string | undefined;
    let answered = false;
    let background = false;
    const records = new Map<string, PiAgentRecord>();
    let first = true;
    for (const line of text.split('\n')) {
        const head = first;
        first = false;
        if (!head && !line.includes(quoted) && !line.includes('"subagents:record"')) continue;
        let e: any;
        try {
            e = JSON.parse(line);
        } catch {
            continue;
        }
        if (head) {
            if (e?.type === 'session') sessionId = piStr(e.id);
            continue;
        }
        if (e?.type === 'custom' && e.customType === 'subagents:record') {
            if (typeof e.data?.id === 'string') records.set(e.data.id, e.data);
            continue;
        }
        const m = e?.message;
        if (m?.role === 'assistant' && Array.isArray(m.content)) {
            for (const c of m.content) {
                if (c?.type === 'toolCall' && c.id === toolCallId && c.arguments && typeof c.arguments === 'object') args = c.arguments;
            }
        } else if (m?.role === 'toolResult' && m.toolCallId === toolCallId) {
            answered = true;
            agentId = piStr(m.details?.agentId) ?? agentId;
            background = m.details?.status === 'background';
        }
    }
    if (!args && !answered) return null;
    const id = agentId ?? piStr(args?.resume);
    const record = id ? records.get(id) : undefined;
    let file = piStr(record?.sessionFile);
    if (file && !fs.existsSync(file)) file = undefined;
    file ??= piChildSession(sessionFile, sessionId, piStr(args?.prompt)) ?? undefined;
    if (!file) return null;
    const running = record?.status === 'queued' || record?.status === 'running';
    return {
        file,
        agentType: piStr(record?.type) ?? piStr(args?.subagent_type),
        description: piStr(record?.description) ?? piStr(args?.description),
        finished: record ? !running : answered && !background,
    };
}

/** The newest pi session, beside `sessionFile` or in its per-parent folder, that `sessionFile` started with `prompt`. */
function piChildSession(sessionFile: string, sessionId: string | undefined, prompt: string | undefined): string | null {
    const want = prompt ? JSON.stringify(Array.from(prompt.trim()).slice(0, 200).join('')).slice(1, -1) : '';
    if (!want) return null;
    const parent = path.resolve(sessionFile);
    const dirs = sessionId ? [path.join(path.dirname(sessionFile), sessionId), path.dirname(sessionFile)] : [path.dirname(sessionFile)];
    let best: { file: string; at: number } | null = null;
    for (const dir of dirs) {
        let names: string[];
        try {
            names = fs.readdirSync(dir);
        } catch {
            continue;
        }
        for (const name of names) {
            if (!name.endsWith('.jsonl')) continue;
            const file = path.join(dir, name);
            if (path.resolve(file) === parent) continue;
            const head = readFileHead(file, 4096);
            const nl = head.indexOf('\n');
            let header: any;
            try {
                header = JSON.parse(nl < 0 ? head : head.slice(0, nl));
            } catch {
                continue;
            }
            if (header?.type !== 'session' || typeof header.parentSession !== 'string' || path.resolve(header.parentSession) !== parent) continue;
            if (!readFileHead(file, 256 * 1024).includes(want)) continue;
            let at = 0;
            try {
                at = fs.statSync(file).mtimeMs;
            } catch {
                continue;
            }
            if (!best || at > best.at) best = { file, at };
        }
    }
    return best?.file ?? null;
}

/** Up to `max` bytes from the start of `file`, as text; '' when it can't be read. */
function readFileHead(file: string, max: number): string {
    let fd: number | undefined;
    try {
        fd = fs.openSync(file, 'r');
        const buf = Buffer.alloc(max);
        const n = fs.readSync(fd, buf, 0, max, 0);
        return buf.subarray(0, n).toString('utf8');
    } catch {
        return '';
    } finally {
        if (fd !== undefined) fs.closeSync(fd);
    }
}

/** How long a background subagent's file may sit unchanged before it counts as gone (a killed session never marks it finished). */
const SUBAGENT_STALE_MS = 30 * 60 * 1000;

/** How long a newly launched background subagent waits for Claude Code to create its .meta.json / .jsonl before missing files settle it (Discord: tangcuyu). */
const SUBAGENT_LAUNCH_GRACE_MS = 30 * 1000;

function subagentWithinLaunchGrace(itemTime: string | undefined, now: number): boolean {
    if (!itemTime) return false;
    const launched = Date.parse(itemTime);
    if (!Number.isFinite(launched)) return false;
    const delta = now - launched;
    return delta >= -5 * 60 * 1000 && delta < SUBAGENT_LAUNCH_GRACE_MS;
}

/**
 * Marks done the background subagents among `items` that have finished, by
 * the meta files Claude Code writes beside `sessionFile`. Returns the items
 * it changed.
 */
export function settleBackgroundSubagents(sessionFile: string, items: Iterable<HerdrChatItem>, now = Date.now()): HerdrChatItem[] {
    const pending = [...items].filter(item => item.tool?.background && !item.tool.done);
    if (pending.length === 0) return [];
    const dir = path.join(sessionFile.replace(/\.jsonl$/, ''), 'subagents');
    const metas = new Map<string, { finished: boolean; file: string }>();
    try {
        for (const name of fs.readdirSync(dir)) {
            if (!name.endsWith('.meta.json')) continue;
            try {
                const meta = JSON.parse(fs.readFileSync(path.join(dir, name), 'utf8')) as { toolUseId?: string; finished?: boolean };
                if (meta?.toolUseId) {
                    metas.set(meta.toolUseId, { finished: meta.finished === true, file: path.join(dir, name.replace(/\.meta\.json$/, '.jsonl')) });
                }
            } catch {
                /* half written; the next look reads it */
            }
        }
    } catch {
        /* no subagents folder: nothing to tell them apart by */
    }
    const settled: HerdrChatItem[] = [];
    for (const item of pending) {
        const meta = metas.get(item.tool!.id);
        let done: boolean;
        if (!meta) {
            done = !subagentWithinLaunchGrace(item.time, now);
        } else if (meta.finished) {
            done = true;
        } else {
            try {
                done = now - fs.statSync(meta.file).mtimeMs > SUBAGENT_STALE_MS;
            } catch {
                done = !subagentWithinLaunchGrace(item.time, now);
            }
        }
        if (done) {
            item.tool!.done = true;
            settled.push(item);
        }
    }
    return settled;
}

function normalizeTodoStatus(raw: unknown): HerdrTodoItem['status'] {
    const s = typeof raw === 'string' ? raw.trim().toLowerCase() : '';
    if (s === 'completed' || s === 'done') return 'completed';
    if (s === 'in_progress' || s === 'in-progress') return 'in_progress';
    return 'pending';
}

function todoText(v: unknown): string {
    return typeof v === 'string' ? v.trim() : '';
}

function parseTodoArray(arr: unknown[], primaryKey: 'content' | 'step' | 'title'): HerdrTodoItem[] {
    const out: HerdrTodoItem[] = [];
    for (const raw of arr) {
        if (!raw || typeof raw !== 'object') continue;
        const o = raw as Record<string, unknown>;
        const content =
            todoText(o[primaryKey]) ||
            (primaryKey !== 'content' ? todoText(o.content) : '') ||
            (primaryKey !== 'step' ? todoText(o.step) : '') ||
            (primaryKey !== 'title' ? todoText(o.title) : '');
        if (!content) continue;
        const item: HerdrTodoItem = { content, status: normalizeTodoStatus(o.status) };
        const activeForm = todoText(o.activeForm);
        if (activeForm) item.activeForm = activeForm;
        out.push(item);
    }
    return out;
}

function parsePiPhases(phases: unknown[]): HerdrTodoItem[] {
    const out: HerdrTodoItem[] = [];
    for (const ph of phases) {
        const tasks = (ph as { tasks?: unknown } | null)?.tasks;
        if (!Array.isArray(tasks)) continue;
        out.push(...parseTodoArray(tasks, 'content'));
    }
    return out;
}

function extractTodosFromToolInput(name: string, input: Record<string, unknown> | undefined, done: boolean): HerdrTodoItem[] | null {
    if (!input || typeof input !== 'object') return null;
    switch (name) {
        case 'TodoWrite':
        case 'todo_write':
        case 'todowrite': {
            if (!Array.isArray(input.todos)) return null;
            const out = parseTodoArray(input.todos, 'content');
            if (out.length === 0 && !done) return null;
            return out;
        }
        case 'update_plan': {
            if (!Array.isArray(input.plan)) return null;
            const out = parseTodoArray(input.plan, 'step');
            if (out.length === 0 && !done) return null;
            return out;
        }
        case 'update_steps': {
            if (!Array.isArray(input.steps)) return null;
            const out = parseTodoArray(input.steps, 'title');
            if (out.length === 0 && !done) return null;
            return out;
        }
        default:
            return null;
    }
}

/** Latest todo list in parsed chat items, or null if none carry a todo update. */
export function extractTodosFromItems(items: HerdrChatItem[]): HerdrTodoItem[] | null {
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (!it || it.kind !== 'tool' || !it.tool || it.tool.is_error) continue;
        const todos = extractTodosFromToolInput(it.tool.name, it.tool.input, it.tool.done);
        if (todos !== null) return todos;
    }
    return null;
}

function forEachReverseLine(buf: Buffer, fn: (line: Buffer) => boolean): void {
    let end = buf.length;
    while (end > 0) {
        const nl = buf.lastIndexOf(NEWLINE, end - 1);
        const line = nl < 0 ? buf.subarray(0, end) : buf.subarray(nl + 1, end);
        end = nl < 0 ? 0 : nl;
        if (line.length === 0) continue;
        if (fn(line)) return;
    }
}

function hasTodoHint(line: Buffer): boolean {
    return (
        line.includes('TodoWrite') ||
        line.includes('todo_write') ||
        line.includes('todowrite') ||
        line.includes('update_plan') ||
        line.includes('update_steps')
    );
}

function latestClaudeTodos(buf: Buffer, sidechain: boolean): HerdrTodoItem[] {
    let found: HerdrTodoItem[] | null = null;
    forEachReverseLine(buf, line => {
        if (!hasTodoHint(line)) return false;
        let e: Record<string, unknown>;
        try {
            e = JSON.parse(line.toString('utf8')) as Record<string, unknown>;
        } catch {
            return false;
        }
        if (!e || typeof e !== 'object') return false;
        if (!sidechain && e.isSidechain === true) return false;
        if (e.type !== 'assistant') return false;
        const content = (e.message as { content?: unknown } | undefined)?.content;
        if (!Array.isArray(content)) return false;
        for (let i = content.length - 1; i >= 0; i--) {
            const b = content[i] as ContentBlock | null;
            if (!b || b.type !== 'tool_use' || typeof b.name !== 'string') continue;
            const todos = extractTodosFromToolInput(b.name, b.input, true);
            if (todos !== null) {
                found = todos;
                return true;
            }
        }
        return false;
    });
    return found ?? [];
}

function latestCodexTodos(buf: Buffer): HerdrTodoItem[] {
    let found: HerdrTodoItem[] | null = null;
    forEachReverseLine(buf, line => {
        if (!hasTodoHint(line)) return false;
        let e: Record<string, unknown>;
        try {
            e = JSON.parse(line.toString('utf8')) as Record<string, unknown>;
        } catch {
            return false;
        }
        if (!e || typeof e !== 'object' || e.type !== 'response_item') return false;
        const p = e.payload as { type?: unknown; name?: unknown; arguments?: unknown } | undefined;
        if (!p || p.type !== 'function_call' || typeof p.name !== 'string') return false;
        let args: Record<string, unknown> | undefined;
        if (typeof p.arguments === 'string') {
            try {
                const parsed = JSON.parse(p.arguments);
                if (parsed && typeof parsed === 'object') args = parsed as Record<string, unknown>;
            } catch {
                return false;
            }
        } else if (p.arguments && typeof p.arguments === 'object') {
            args = p.arguments as Record<string, unknown>;
        }
        const todos = extractTodosFromToolInput(p.name, args, true);
        if (todos !== null) {
            found = todos;
            return true;
        }
        return false;
    });
    return found ?? [];
}

function latestPiTodos(buf: Buffer): HerdrTodoItem[] {
    let found: HerdrTodoItem[] | null = null;
    forEachReverseLine(buf, line => {
        if (!hasTodoHint(line) && !line.includes('"phases"') && !line.includes('"todo"')) return false;
        let e: Record<string, unknown>;
        try {
            e = JSON.parse(line.toString('utf8')) as Record<string, unknown>;
        } catch {
            return false;
        }
        if (!e || typeof e !== 'object' || e.type !== 'message') return false;
        const msg = e.message as Record<string, unknown> | undefined;
        if (!msg || typeof msg !== 'object') return false;
        if (msg.role === 'toolResult') {
            if (msg.isError === true) return false;
            if (msg.toolName === 'todo' || msg.toolName === 'TodoWrite') {
                const phases = (msg.details as { phases?: unknown } | undefined)?.phases;
                if (Array.isArray(phases)) {
                    found = parsePiPhases(phases);
                    return true;
                }
            }
            return false;
        }
        if (msg.role !== 'assistant') return false;
        const content = msg.content;
        if (!Array.isArray(content)) return false;
        for (let i = content.length - 1; i >= 0; i--) {
            const b = content[i] as { type?: unknown; name?: unknown; arguments?: unknown } | null;
            if (!b || b.type !== 'toolCall' || typeof b.name !== 'string') continue;
            const args = b.arguments && typeof b.arguments === 'object' ? (b.arguments as Record<string, unknown>) : undefined;
            const todos = extractTodosFromToolInput(b.name, args, true);
            if (todos !== null) {
                found = todos;
                return true;
            }
            if (b.name === 'todo' && args) {
                const out: HerdrTodoItem[] = [];
                let hasList = false;
                if (Array.isArray(args.items)) {
                    hasList = true;
                    for (const x of args.items) {
                        const s = todoText(x);
                        if (s) out.push({ content: s, status: 'pending' });
                    }
                }
                if (Array.isArray(args.list)) {
                    hasList = true;
                    for (const ph of args.list as { items?: unknown }[]) {
                        if (!Array.isArray(ph?.items)) continue;
                        for (const x of ph.items) {
                            const s = todoText(x);
                            if (s) out.push({ content: s, status: 'pending' });
                        }
                    }
                }
                if (hasList) {
                    found = out;
                    return true;
                }
            }
        }
        return false;
    });
    return found ?? [];
}
