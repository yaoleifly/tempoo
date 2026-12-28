/**
 * A recap of where a chat stands, for when the user comes back to it.
 *
 * Claude Code writes one of its own (`away_summary`, shown as kind `recap`)
 * when its user returns to an idle session at the terminal. From Alma the
 * user never returns to that terminal, and Codex, pi, agy, OpenCode, Grok…
 * have no recap at all. So Alma writes one for every agent: when a chat comes
 * into view and its agent has been idle for a while, the tool model sums up
 * the latest turns in a sentence or two, as the agent: what was done, and
 * what is next or waiting on the user. With it goes what the user asked for
 * in the first place (`ask`), read from how the session began: back after a
 * few hours, and with several sessions open, they may not know any more what
 * this one was for, and the latest turns don't say.
 *
 * A recap is kept beside the transcript, never in it: it hangs after the
 * chat item that was the last one when it was written (`after`), and the
 * clients place it there when they draw the chat. One recap per idle spell:
 * the same last item never gets a second, and a chat with nothing new since
 * its last recap gets none.
 */

import crypto from 'crypto';
import fs from 'fs';
import path from 'path';
import type { HerdrChatItem } from './transcript';
import { grounded, isAlmaNote, stripUploadPaths } from './turn-title';

/** Writes a recap from the conversation's text (RECAP_SYSTEM's two lines), or null when it can't. */
export type RecapWriter = (conversation: string) => Promise<string | null>;

export interface HerdrRecap {
    id: string;
    text: string;
    /** When it was written (ISO). */
    time: string;
    /** The chat item it follows. */
    after: string;
    /** What the user first asked for in the session, in a few words; '' when nothing says. Recaps written before this was kept have none. */
    ask?: string;
}

export type RecapSkip = 'busy' | 'recent' | 'nothing_new' | 'native' | 'no_model' | 'failed' | 'no_transcript' | 'off';

/** How long an agent has to have been quiet before its chat gets a recap. */
export const RECAP_AWAY_MS = 5 * 60_000;
/** Items read from the end of a transcript to write a recap from. */
export const RECAP_TAIL_ITEMS = 160;
/** Items read from the start of a transcript to say what the session is for. */
export const RECAP_HEAD_ITEMS = 40;
/** How far into a file they are looked for: a session often opens with a screenshot, which is in its first line. */
export const RECAP_HEAD_BYTES = 16 * 1024 * 1024;
const RECAP_TIMEOUT_MS = 45_000;
/** User turns a recap looks back over. */
const LOOKBACK_TURNS = 6;
/** Characters of conversation the model is given, the latest kept. */
const INPUT_CHARS = 12_000;
/** Characters of the session's opening the model is given, the first kept. */
const OPENING_CHARS = 4_000;
/** User messages and agent replies that make up the opening. */
const OPENING_ASKS = 3;
const OPENING_REPLIES = 4;
const ASK_CHARS = 200;
const EXCERPT_MARKER = '[…excerpt clipped for recap…]';
const PER_SESSION = 20;
const SESSIONS = 400;
const SAVE_DELAY_MS = 1_000;

export type RecapPlan = { due: true; after: string; conversation: string } | { due: false; reason: RecapSkip };

function timeOf(it: HerdrChatItem | undefined): number {
    const t = it?.time ? Date.parse(it.time) : NaN;
    return Number.isFinite(t) ? t : 0;
}

function said(it: HerdrChatItem): boolean {
    return !!it.text?.trim();
}

function isAsk(it: HerdrChatItem): boolean {
    return it.kind === 'user' && said(it) && !isAlmaNote(it.text);
}

/**
 * Whether `items` (the end of a chat) should get a recap now, and what it is
 * written from. `lastActivity` is when the transcript last changed (ms, 0 for
 * unknown); `status` the pane's agent status; `prev` the chat's latest recap.
 */
export function planRecap(items: HerdrChatItem[], opts: { now: number; lastActivity: number; status: string | null; prev?: HerdrRecap }): RecapPlan {
    const live = items.filter(it => it.id && !it.streaming);
    const last = live[live.length - 1];
    if (!last) return { due: false, reason: 'nothing_new' };
    if (opts.status === 'working') return { due: false, reason: 'busy' };
    const quietSince = Math.max(opts.lastActivity, timeOf(last));
    if (quietSince && opts.now - quietSince < RECAP_AWAY_MS) return { due: false, reason: 'recent' };
    // One written before recaps said what the session is for is written again.
    const askless = opts.prev?.after === last.id && opts.prev.ask === undefined;
    if (opts.prev?.after === last.id && !askless) return { due: false, reason: 'nothing_new' };

    // Claude Code's own recap already says it.
    let lastAsk = -1;
    for (let i = live.length - 1; i >= 0; i--) {
        if (isAsk(live[i])) {
            lastAsk = i;
            break;
        }
    }
    if (live.slice(lastAsk + 1).some(it => it.kind === 'recap')) return { due: false, reason: 'native' };

    // Something new since the last recap: the agent said or did something.
    const prevAt = opts.prev ? live.findIndex(it => it.id === opts.prev!.after) : -1;
    const since = live.slice(prevAt + 1);
    if (!askless && !since.some(it => (it.kind === 'assistant' && said(it)) || it.kind === 'tool')) return { due: false, reason: 'nothing_new' };
    // A one-line exchange needs no recap: it is all on screen.
    const asks = live.filter(isAsk).length;
    const tools = live.filter(it => it.kind === 'tool').length;
    if (asks < 2 && tools < 1) return { due: false, reason: 'nothing_new' };

    return { due: true, after: last.id, conversation: recapConversation(live, askless ? undefined : opts.prev) };
}

// A UTF-16 boundary points into a code point if it lands at its low surrogate.
function splitsSurrogate(s: string, at: number): boolean {
    const before = s.charCodeAt(at - 1);
    const after = s.charCodeAt(at);
    return before >= 0xd800 && before <= 0xdbff && after >= 0xdc00 && after <= 0xdfff;
}

function clip(s: string, n: number, keepEnding = true): string {
    const t = s.trim().replace(/\n{3,}/g, '\n\n');
    if (t.length <= n) return t;
    const gap = ` ${EXCERPT_MARKER} `;
    const available = n - gap.length;
    const head = keepEnding ? Math.floor(available / 2) : available + 1;
    const prefix = t.slice(0, splitsSurrogate(t, head) ? head - 1 : head);
    if (!keepEnding) return prefix + gap.trimEnd();
    const tail = t.length - (available - head);
    return prefix + gap + t.slice(splitsSurrogate(t, tail) ? tail + 1 : tail);
}

function oneLine(s: string, n: number): string {
    return clip(s.replace(/\s+/g, ' '), n);
}

/** A tool call in a few words: its summary, else what it ran or touched. */
function toolLine(tool: NonNullable<HerdrChatItem['tool']>): string {
    const input = tool.input ?? {};
    const pick = ['command', 'cmd', 'file_path', 'path', 'pattern', 'query', 'url', 'description', 'prompt']
        .map(k => input[k])
        .find(v => typeof v === 'string' && v.trim()) as string | undefined;
    const what = tool.summary?.trim() || pick || '';
    return `Tool ${tool.name}${what ? `: ${oneLine(what, 200)}` : ''}${tool.is_error ? ' (failed)' : ''}`;
}

/** The latest turns as plain text for the model, oldest first. */
export function recapConversation(items: HerdrChatItem[], prev?: HerdrRecap): string {
    let start = 0;
    let turns = 0;
    for (let i = items.length - 1; i >= 0; i--) {
        if (isAsk(items[i]) && ++turns >= LOOKBACK_TURNS) {
            start = i;
            break;
        }
    }
    const lines: string[] = [];
    let skipping = false;
    for (const it of items.slice(start)) {
        if (it.kind === 'user' && said(it)) skipping = isAlmaNote(it.text);
        if (skipping) continue;
        switch (it.kind) {
            case 'user':
                if (said(it)) lines.push(`User: ${clip(it.text!, 1_500)}`);
                break;
            case 'assistant':
                if (said(it)) lines.push(`Agent: ${clip(it.text!, 1_500)}`);
                break;
            case 'tool':
                if (it.tool) lines.push(toolLine(it.tool));
                break;
            case 'recap':
                if (said(it)) lines.push(`Earlier recap: ${oneLine(it.text!, 400)}`);
                break;
            case 'teammate':
                if (said(it)) lines.push(`Teammate ${it.from ?? ''}: ${oneLine(it.summary || it.text!, 300)}`);
                break;
            case 'notice':
                if (said(it)) lines.push(`Notice: ${oneLine(it.text!, 200)}`);
                break;
        }
    }
    const earlier = prev ? `Earlier recap: ${clip(prev.text, 600)}\n\n` : '';
    const text = lines.join('\n\n');
    const budget = INPUT_CHARS - earlier.length;
    if (text.length <= budget) return earlier + text;
    const gap = `${EXCERPT_MARKER}\n\n`;
    const tail = text.length - (budget - gap.length);
    return earlier + gap + text.slice(splitsSurrogate(text, tail) ? tail + 1 : tail);
}

/** What the user typed, without the paths of what they attached; a message of only pictures or files says so. */
function askWords(it: HerdrChatItem): string {
    return stripUploadPaths(it.text ?? '').trim() || '(only a picture or a file, no words)';
}

/** A message the session can begin with: words, a picture, or a command with its task (`/loop 30m check the deploy`). */
function opensWith(it: HerdrChatItem): boolean {
    if (it.kind === 'notice') return it.command === 'input' && /^\/\S+\s+\S/.test(it.text?.trim() ?? '');
    return it.kind === 'user' && (said(it) || !!it.images?.length) && !isAlmaNote(it.text);
}

/**
 * How the session began, from its first items: what the user asked for and
 * the agent's first words back. Those are needed too: a session often opens
 * with a screenshot alone, and only the reply says what was wanted.
 */
export function recapOpening(head: HerdrChatItem[]): string {
    const lines: string[] = [];
    let asks = 0;
    let replies = 0;
    let skipping = false;
    for (const it of head) {
        if (it.kind === 'user' && said(it)) skipping = isAlmaNote(it.text);
        if (skipping) continue;
        if (opensWith(it)) {
            if (++asks > OPENING_ASKS) break;
            lines.push(`User: ${clip(askWords(it), 1_500)}`);
        } else if (asks && it.kind === 'assistant' && said(it) && replies < OPENING_REPLIES) {
            replies++;
            lines.push(`Agent: ${clip(it.text!, 600)}`);
        }
    }
    return clip(lines.join('\n\n'), OPENING_CHARS, false);
}

export const RECAP_SYSTEM = `You write the recap a coding agent shows its user when they come back to an idle session. They may have been away for hours, with other sessions open, and no longer know what this one was for.
Answer with exactly two lines:
Ask: what the user originally asked for in this session, taken from how the session began. One short phrase, at most about 20 words (about 40 characters in Chinese or Japanese), that sums up the concrete problem or thing wanted in your own words; never copy their message out. If they opened with only a picture or a file, work out from the replies what it was about and say that, without mentioning the picture; if nothing tells, write none. If they have since moved on to different work, add that after a semicolon; the original ask stays first. No progress or results here.
Recap: one or two short sentences, at most about 40 words (about 80 characters in Chinese or Japanese), speaking as the agent in the first person: where things stand — what was done or found — then what comes next, or what you are waiting on from the user. Don't repeat the ask.
Use only what the conversation says; never invent progress, files or results. Report that the last turn failed or stopped only when the conversation gives explicit evidence, such as an interruption notice or an error that ended the turn. The marker ${EXCERPT_MARKER} means text was omitted to fit the recap input. Never infer interruption from an excerpt boundary, ellipsis, or incomplete formatting.
Plain text: no markdown, no lists, no heading, nothing before or after the two lines.
Keep the labels "Ask:" and "Recap:" as they are; write everything after them in the language the user writes in.`;

const ASK_LABEL = /^\s*(?:(?:original )?(?:ask|request)|(?:原始)?(?:需求|请求)|(?:元の)?依頼|(?:исходный )?запрос|(?:(?:원래|최초) )?요청)\s*[:：]\s*/i;
const RECAP_LABEL = /^\s*(?:recap|summary|回顾|总结|概要|振り返り|сводка|요약)\s*[:：]\s*/i;
/** What a model writes for "there is none". */
const NO_ASK = /^[\s("'（]*(?:none|n\/?a|unknown|unclear|not (?:stated|specified|clear)|无|没有|未知|不明|不明确|なし|нет|없음|-+|—+)[\s)"'）.。]*$/i;

/** A model's answer taken apart: what was asked for, and the recap. Null without a recap. */
export function readRecap(raw: string | null | undefined): { ask: string | null; text: string } | null {
    if (!raw) return null;
    const lines = raw
        .replace(/[*`#]+/g, '')
        // Both on one line.
        .replace(/([^\n])[ \t]+(Recap[ \t]*[:：])/, '$1\n$2')
        .split('\n');
    const at = lines.findIndex(l => ASK_LABEL.test(l));
    const recapAt = lines.findIndex(l => RECAP_LABEL.test(l));
    // Not the two lines asked for: all of it is the recap.
    if (at < 0 || (recapAt >= 0 && recapAt < at)) {
        const text = cleanRecap(raw);
        return text ? { ask: null, text } : null;
    }
    // Without its label, the recap is what follows the ask's own line.
    const from = recapAt < 0 ? at + 1 : recapAt;
    const text = cleanRecap(lines.slice(from).join('\n'));
    if (!text) return null;
    const ask = lines
        .slice(at, from)
        .join(' ')
        .replace(ASK_LABEL, '')
        .replace(/<\/?[a-z][^>]*>/gi, ' ')
        .replace(/\s+/g, ' ')
        .trim();
    if (!ask || NO_ASK.test(ask)) return { ask: null, text };
    const chars = [...ask];
    return { ask: chars.length > ASK_CHARS ? `${chars.slice(0, ASK_CHARS).join('').trimEnd()}…` : ask, text };
}

/** A model's answer as a recap: one paragraph, no label, or null. */
export function cleanRecap(raw: string | null | undefined): string | null {
    if (!raw) return null;
    const t = raw
        .replace(/<\/?[a-z][^>]*>/gi, ' ')
        .replace(/[*_`#]+/g, '')
        .replace(/^\s*(recap|summary|回顾|总结|概要|振り返り|요약)\s*[:：]\s*/i, '')
        .replace(/\s+/g, ' ')
        .trim();
    if (!t) return null;
    return t.length > 600 ? `${t.slice(0, splitsSurrogate(t, 600) ? 599 : 600).trimEnd()}…` : t;
}

/** The recaps of each session, kept in a file, and the writing of new ones. */
export class HerdrRecaps {
    private readonly bySession = new Map<string, HerdrRecap[]>();
    private readonly writing = new Map<string, Promise<{ made: boolean; reason?: RecapSkip }>>();
    private saveTimer: ReturnType<typeof setTimeout> | null = null;

    constructor(
        private readonly write: RecapWriter | null,
        private readonly file: string | null = null,
        private readonly timeoutMs = RECAP_TIMEOUT_MS
    ) {
        if (file) this.load(file);
    }

    of(session: string): HerdrRecap[] {
        return this.bySession.get(session) ?? [];
    }

    /**
     * Writes the session's recap when one is due (planRecap); one at a time
     * per session, so two clients opening the chat get the same one. `head`
     * reads the session's first items, asked for only when one is written.
     */
    async ensure(
        session: string,
        items: HerdrChatItem[],
        opts: { now: number; lastActivity: number; status: string | null; head?: () => HerdrChatItem[] }
    ): Promise<{ made: boolean; reason?: RecapSkip }> {
        const running = this.writing.get(session);
        if (running) return running;
        const list = this.of(session);
        const prev = list[list.length - 1];
        const plan = planRecap(items, { ...opts, prev });
        if (!plan.due) return { made: false, reason: plan.reason };
        if (!this.write) return { made: false, reason: 'no_model' };
        const opening = recapOpening(opts.head?.() ?? items);
        const job = this.run(session, plan.after, plan.conversation, opening, prev?.ask).finally(() => this.writing.delete(session));
        this.writing.set(session, job);
        return job;
    }

    private async run(session: string, after: string, latest: string, opening: string, askBefore = ''): Promise<{ made: boolean; reason?: RecapSkip }> {
        const conversation = opening ? `How the session began:\n\n${opening}\n\n----\n\nThe latest turns:\n\n${latest}` : latest;
        let timer: ReturnType<typeof setTimeout> | undefined;
        const late = new Promise<null>(resolve => (timer = setTimeout(() => resolve(null), this.timeoutMs)));
        const got = await Promise.race([this.write!(conversation).then(readRecap), late])
            .catch(err => {
                console.warn(`[herdr] writing a recap failed: ${err}`);
                return null;
            })
            .finally(() => clearTimeout(timer));
        if (!got) return { made: false, reason: 'failed' };
        const recap: HerdrRecap = {
            id: `recap-${crypto.createHash('sha1').update(`${session}\u0000${after}`).digest('hex').slice(0, 16)}`,
            text: got.text,
            time: new Date().toISOString(),
            after,
            // Always the model's summary, never the user's message itself. Left out, or nothing to do
            // with the chat: the one written before, which still holds, or none.
            ask: grounded(got.ask, conversation) ?? askBefore,
        };
        const list = [...this.of(session).filter(r => r.after !== after), recap].slice(-PER_SESSION);
        this.bySession.delete(session);
        this.bySession.set(session, list);
        while (this.bySession.size > SESSIONS) this.bySession.delete(this.bySession.keys().next().value!);
        this.scheduleSave();
        return { made: true };
    }

    private load(file: string): void {
        try {
            const saved: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
            if (!saved || typeof saved !== 'object') return;
            for (const [session, list] of Object.entries(saved as Record<string, unknown>)) {
                if (!Array.isArray(list)) continue;
                const ok = list.filter(
                    (r): r is HerdrRecap =>
                        !!r && typeof r.id === 'string' && typeof r.text === 'string' && typeof r.time === 'string' && typeof r.after === 'string'
                );
                if (ok.length) this.bySession.set(session, ok.slice(-PER_SESSION));
            }
        } catch {
            /* none written yet */
        }
    }

    private scheduleSave(): void {
        if (!this.file || this.saveTimer) return;
        this.saveTimer = setTimeout(() => {
            this.saveTimer = null;
            this.save();
        }, SAVE_DELAY_MS);
        this.saveTimer.unref?.();
    }

    /** Writes the recaps now (tests, and a quit that shouldn't lose the last one). */
    save(): void {
        if (!this.file) return;
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            const tmp = `${this.file}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(Object.fromEntries(this.bySession)));
            fs.renameSync(tmp, this.file);
        } catch (err) {
            console.warn(`[herdr] saving recaps failed: ${err}`);
        }
    }
}
