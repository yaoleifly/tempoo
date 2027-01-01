import fs from 'fs';
import { blankHcNotes, inputBoxBelow, ompApprovalRow, underInputBox } from '../../shared/lib/herdr/prompt';

/**
 * An agent's turn as its own transcript tells it, for terminals hc reports
 * no status for. hc on Windows never learns which program runs in a shell
 * (herdrdev/herdr-core#70), and an agent without herdr's hooks reports
 * nothing anywhere; the old herdr knew from its hooks either way. Claude
 * Code, Codex and pi write every step of a turn as it happens, and say when
 * the turn ends, which is enough for working and done. Waiting on a person
 * is not written down: that is read off the screen (see `waitsOnPerson`).
 */
export type TurnState = 'working' | 'done' | 'idle';

export interface Turn {
    state: TurnState;
    /** A tool call has been made and its result hasn't come: it runs, or waits to be allowed. */
    toolPending: boolean;
    /**
     * The pending call is a question for the person (Claude Code's
     * AskUserQuestion): the agent waits on them whatever else reports it done.
     */
    asks?: boolean;
    /** When the line that settled it was written (ms), where the transcript says. */
    at?: number;
}

const parse = (line: string): Record<string, unknown> | null => {
    try {
        const j = JSON.parse(line);
        return j && typeof j === 'object' ? (j as Record<string, unknown>) : null;
    } catch {
        return null;
    }
};

type Block = { type?: string; text?: string; name?: string };
const blocks = (content: unknown): Block[] => (Array.isArray(content) ? (content as Block[]) : []);

/**
 * What a person runs in Claude Code without asking Claude (`/model`,
 * `/cost`, `/compact`, a `!` shell command…) is written in the user role as
 * the command and then its output, and no turn follows it.
 */
const LOCAL_OUTPUT = /^<(?:local-command-stdout|local-command-stderr|bash-stdout|bash-stderr)>/;
const LOCAL_COMMAND = /^<(?:command-name|bash-input)>/;

/**
 * Claude Code: a turn ends with `system/turn_duration` (after the stop
 * hooks), or with an answer that ended the turn in versions without it; a
 * person's interruption ends it too. A prompt or a tool's result means
 * Claude is at it. A command the person ran themselves leaves the turn as
 * it was: read as a prompt, `/model` after a turn had it working until the
 * next turn ended (Windows, where this is all Alma has to go on).
 */
export function claudeTurn(lines: string[]): Turn | null {
    // Output of a local command was passed, so its command line is skipped too.
    let local = false;
    // A manual /compact was passed: the conversation before it is not where things stand.
    let ranLocal = false;
    for (let i = lines.length - 1; i >= 0; i--) {
        const j = parse(lines[i]);
        if (!j) continue;
        if (j.isSidechain === true) continue;
        const stamp = typeof j.timestamp === 'string' ? Date.parse(j.timestamp) : NaN;
        const at = Number.isFinite(stamp) ? { at: stamp } : {};
        if (j.type === 'system') {
            if (j.subtype === 'turn_duration' || j.subtype === 'stop_hook_summary') return { state: 'done', toolPending: false, ...at };
            if (j.subtype === 'compact_boundary' && ranLocal) return { state: 'done', toolPending: false, ...at };
            continue;
        }
        const message = (j.message ?? {}) as { role?: string; stop_reason?: string | null; content?: unknown };
        if (j.type === 'user') {
            const content = message.content;
            const text = (
                typeof content === 'string'
                    ? content
                    : blocks(content)
                          .map(b => b.text ?? '')
                          .join('')
            ).trim();
            if (/^\[Request interrupted by user/.test(text)) return { state: 'done', toolPending: false, ...at };
            // Claude's own notes in the user role (command output, caveats,
            // the summary a compaction leaves) aren't a turn starting.
            if (j.isMeta === true || j.isCompactSummary === true) continue;
            if (LOCAL_OUTPUT.test(text)) {
                local = ranLocal = true;
                continue;
            }
            if (local && LOCAL_COMMAND.test(text)) {
                local = false;
                continue;
            }
            return { state: 'working', toolPending: false, ...at };
        }
        if (j.type === 'assistant') {
            const kinds = blocks(message.content).map(b => b.type);
            if (kinds.includes('tool_use')) {
                const asks = blocks(message.content).some(b => b.type === 'tool_use' && b.name === 'AskUserQuestion');
                return { state: 'working', toolPending: true, ...(asks ? { asks } : {}), ...at };
            }
            // Thinking comes before the answer, with the same stop reason.
            if (message.stop_reason === 'end_turn' && kinds.includes('text')) return { state: 'done', toolPending: false, ...at };
            return { state: 'working', toolPending: false, ...at };
        }
    }
    return null;
}

/**
 * Codex: `task_started` and `task_complete` / `turn_aborted` events bracket
 * each turn; a call with no output after it is a tool at work.
 */
export function codexTurn(lines: string[]): Turn | null {
    let newest: string | null = null;
    for (let i = lines.length - 1; i >= 0; i--) {
        const j = parse(lines[i]);
        const type = ((j?.payload ?? {}) as { type?: string }).type ?? '';
        if (j?.type === 'event_msg') {
            if (type === 'task_complete' || type === 'turn_aborted') return { state: 'done', toolPending: false };
            if (type === 'task_started') return { state: 'working', toolPending: /_call$/.test(newest ?? '') };
        } else if (j?.type === 'response_item') newest ??= type;
    }
    return null;
}

const PI_ASK_TOOLS: Record<string, true> = { ask: true, ask_user_question: true, AskUserQuestion: true };

/** pi: an assistant message that stopped (not for a tool) ends the turn. */
export function piTurn(lines: string[]): Turn | null {
    for (let i = lines.length - 1; i >= 0; i--) {
        const j = parse(lines[i]);
        if (j?.type !== 'message') continue;
        const m = (j.message ?? {}) as { role?: string; stopReason?: string; content?: unknown };
        if (m.role === 'assistant') {
            if (m.stopReason === 'toolUse') {
                const asks = blocks(m.content).some(b => b.type === 'toolCall' && typeof b.name === 'string' && PI_ASK_TOOLS[b.name]);
                return { state: 'working', toolPending: true, ...(asks ? { asks } : {}) };
            }
            if (m.stopReason === 'stop' || m.stopReason === 'aborted' || m.stopReason === 'error' || m.stopReason === 'length')
                return { state: 'done', toolPending: false };
            return { state: 'working', toolPending: false };
        }
        if (m.role === 'user' || m.role === 'toolResult') return { state: 'working', toolPending: false };
    }
    return null;
}

/**
 * Whether a pi or omp turn the transcript leaves open still runs, for a
 * pane herdr calls idle: herdr can drop the agent's own reports (omp after
 * a resume or a /new kept showing idle through a whole turn). A turn the
 * transcript leaves open is taken as running while it is written to, or
 * for longer while a tool it called hasn't answered; an agent that died
 * mid-turn leaves the pane without one, and that is not asked here.
 */
export function piTurnRuns(turn: Turn | null, writtenAt: number, now: number): boolean {
    if (!turn || turn.state !== 'working') return false;
    return now - writtenAt < (turn.toolPending ? 30 * 60_000 : 3 * 60_000);
}

/**
 * Whether agy (Antigravity CLI) waits on an answer to its own question: the
 * latest response in its transcript called `ask_question`, and the step
 * with that call's result hasn't been written. agy writes each call's
 * result as a GENERIC step after the response, in the order of the calls.
 * herdr knows agy's permission prompt only, so the question went
 * unnoticed until someone looked at the terminal.
 */
export function agyAsks(lines: string[]): boolean {
    return agyTurn(lines)?.asks === true;
}

/**
 * agy's turn as its transcript tells it. agy writes a step only when it is
 * done: the person's message, then each response with the calls it makes,
 * then one GENERIC step per call's result, in the order of the calls. So
 * a call still waits (it runs, or its approval or question is on screen)
 * while the latest response has more calls than results after it; with
 * every call answered, or the person's message last, agy is thinking up
 * its next step and asks nothing. A response with no calls ends the turn.
 * Checked live with agy 1.5.25: "Run this command? 1. Yes…" stood with
 * the run_command response last, and the transcript ended in the person's
 * message all through "Generating…".
 */
export function agyTurn(lines: string[]): Turn | null {
    let results = 0;
    // A rewind starts the steps again from an earlier index: the lines it went back over are abandoned.
    let floor = Infinity;
    for (let i = lines.length - 1; i >= 0; i--) {
        const e = parse(lines[i]);
        const step = typeof e?.step_index === 'number' ? e.step_index : -1;
        if (!e || step < 0 || step >= floor) continue;
        floor = step;
        switch (e.type) {
            case 'GENERIC':
                results++;
                break;
            case 'USER_INPUT':
            case 'CHECKPOINT':
                return { state: 'working', toolPending: false };
            case 'ERROR_MESSAGE':
                return { state: 'done', toolPending: false };
            case 'PLANNER_RESPONSE': {
                const calls = Array.isArray(e.tool_calls) ? (e.tool_calls as { name?: unknown }[]) : [];
                if (!calls.length) return { state: 'done', toolPending: false };
                if (results >= calls.length) return { state: 'working', toolPending: false };
                const at = calls.findIndex(c => c?.name === 'ask_question');
                return { state: 'working', toolPending: true, ...(at >= 0 && results <= at ? { asks: true } : {}) };
            }
        }
    }
    return null;
}

/**
 * Whether a transcript says its agent is at work on its next step, with no
 * call of its waiting: then nothing on its screen is a question for the
 * person, whatever a reading of the screen says (agy shows the message sent
 * last above its input box, with "esc to cancel" under it, X: @Orz_C).
 * Only a transcript written to lately counts: an old one may not be the
 * conversation on screen any more.
 */
export function transcriptBusy(turn: Turn | null, writtenAt: number, now: number): boolean {
    return !!turn && turn.state === 'working' && !turn.toolPending && now - writtenAt < 10 * 60_000;
}

export const TURN_READERS: Record<string, (lines: string[]) => Turn | null> = { claude: claudeTurn, codex: codexTurn, pi: piTurn, omp: piTurn };

/** The last whole lines of a file, from its final `bytes`. */
export function tailLines(file: string, bytes = 256 * 1024): string[] {
    let fd: number;
    try {
        fd = fs.openSync(file, 'r');
    } catch {
        return [];
    }
    try {
        const size = fs.fstatSync(fd).size;
        const start = Math.max(0, size - bytes);
        const buf = Buffer.alloc(size - start);
        fs.readSync(fd, buf, 0, buf.length, start);
        const lines = buf.toString('utf8').split('\n');
        // The first is cut short unless the read began at the file's start.
        if (start > 0) lines.shift();
        return lines.filter(l => l.trim());
    } catch {
        return [];
    } finally {
        fs.closeSync(fd);
    }
}

/**
 * Whether oh-my-pi has one of its pickers open over the composer (the
 * /model selector, /settings…), which ends in "⎋ close" ("Esc close"
 * where the key is spelled out). It takes what is typed as its search,
 * so a message sent then is lost in it (Discord: SayaGoodBye). Only
 * "close": "⎋ cancel" and "⎋ back" also end a question, whose Escape
 * would turn the agent down.
 */
export function pickerOpen(screen: string): boolean {
    const rows = screen.split(/\r?\n/).filter(l => l.trim());
    if (rows.slice(-3).some(r => /(?:⎋|\besc)\s+close\b/i.test(r))) return true;
    // pi's ModelSelectorComponent / ThinkingSelectorComponent sit above its
    // 3-line footer and advertise "to set as default" with "to select"/"to cancel"
    // (Discord: Taichi94).
    if (rows.slice(-6).some(r => /\bto\s+set\s+as\s+default\b/i.test(r) && /\bto\s+(?:select|cancel)\b/i.test(r))) return true;
    // A narrow pane (the phone's) cuts the keys short of "⎋ close": the
    // /switch sheet is still known by its keys over its bottom edge,
    // "↑/↓ models · ⏎ use for this session · ←/→ …" (X: @Orz_C).
    const n = rows.length;
    return n >= 2 && /^╰─.*╯$/.test(rows[n - 1].trim()) && /^[│\s]*↑\/↓ models\b/.test(rows[n - 2]);
}

const OPTION = /^\s*(?:[│|]\s*)?(?:[❯›>]\s*)?(\d+)\.\s+(.*?)\s*(?:│.*)?$/;

/**
 * Whether the bottom of a screen asks the person to allow something:
 * Claude's "Do you want to proceed? ❯ 1. Yes … No", Codex's "Would you like
 * to run the following command? › 1. Yes, proceed … No, and tell Codex…".
 */
export function waitsOnPerson(screen: string): boolean {
    // A HERDR Core note quotes another agent's screen, its choices too (X: @Orz_C).
    const own = blankHcNotes(screen.split(/\r?\n/)).join('\n');
    return numberedApproval(own) || showsChoice(own);
}

/**
 * Claude Code's menu after a usage limit ("What do you want to do? 1. Stop and
 * wait for limit to reset 2. Wait here, then continue automatically… 3. Switch
 * to usage credits") is open. It stays open once the turn has ended, and hc
 * refuses every message while it does.
 */
export function limitMenuOpen(screen: string): boolean {
    const own = blankHcNotes(screen.split(/\r?\n/)).join('\n');
    return waitsOnPerson(screen) && /^[ \t]*(?:[❯›>][ \t]*)?[0-9]{1,2}[.)][ \t]+stop and wait\b.*\blimit\b/im.test(own);
}

// The rows of Codex's popup over a session resumed with its goal paused.
// The title may share its line with what the popup is drawn over.
const GOAL_PROMPT_TITLE = /\bResume paused goal\?[ \t]*$/;
const GOAL_PROMPT_RESUME = /^[ \t]*(?:([❯›>])[ \t]*)?1[.)][ \t]+Resume goal\b/;
const GOAL_PROMPT_LEAVE = /^[ \t]*(?:([❯›>])[ \t]*)?2[.)][ \t]+Leave paused\b/;

/**
 * Codex's "Resume paused goal? 1. Resume goal 2. Leave paused" is open. Codex
 * asks it whenever a session whose goal is paused, blocked or out of usage is
 * resumed, "Resume goal" picked: a message sent then is lost and its Enter
 * starts the goal again (X: @Tomyu_2034). It has the input box under it, so
 * showsChoice doesn't see it. Never while a turn runs: Esc would stop that one.
 */
export function goalPromptOpen(screen: string): boolean {
    const rows = blankHcNotes(screen.split(/\r?\n/));
    for (let i = rows.length - 1; i >= 0; i--) {
        const leave = GOAL_PROMPT_LEAVE.exec(rows[i]);
        if (!leave) continue;
        // A narrow pane wraps each choice's words, and the goal's.
        for (let j = i - 1; j >= Math.max(0, i - 4); j--) {
            const resume = GOAL_PROMPT_RESUME.exec(rows[j]);
            if (!resume) continue;
            if (!resume[1] === !leave[1]) return false;
            for (let k = j - 1; k >= Math.max(0, j - 16); k--)
                if (GOAL_PROMPT_TITLE.test(rows[k])) return !/\besc to interrupt\b/i.test(rows.slice(i).join('\n'));
            return false;
        }
        return false;
    }
    return false;
}

/**
 * Whether agy's screen is a dialog of its own after its turn: the quota
 * limit's "Add AI credits / Switch model / Not now" over "Keyboard: ↑/↓
 * Navigate  enter Select  esc Close". hc calls the pane done, and the
 * transcript ends in the person's message, so nothing else tells (yetone,
 * 2026-12-18). agy's /model list, which the person opened ("esc Go Back"),
 * asks nothing of them.
 */
export function agyDialogAsks(screen: string): boolean {
    return waitsOnPerson(screen) && !/^Keyboard:.*\besc\s+Go Back\b/im.test(screen);
}

/** The line Hermes draws over its message box, and under it from 64 columns on. */
const HERMES_RULE = /^─{20,}$/;
/** The width from which Hermes closes its box with a line (`_use_minimal_tui_chrome`). */
const HERMES_BOX_MIN = 64;

/** What Hermes does, by its screen: `blocked` at a command to allow, `ask` at a question or a password. */
export type HermesState = 'working' | 'blocked' | 'ask' | 'idle';

/**
 * What Hermes does, from the mark its message box begins with; null when no
 * box is seen. Hermes tells hc nothing (no OSC 7501), and what it writes
 * beside the marks is in the person's language, so only the marks are read
 * (`_get_tui_prompt_fragments`).
 */
export function hermesScreen(screen: string): HermesState | null {
    const rows = screen
        .split(/\r?\n/)
        .map(l => l.trim())
        .filter(Boolean)
        .slice(-20);
    const lineAbove = (from: number, same?: string): number => {
        for (let i = from; i >= 0; i--) if (HERMES_RULE.test(rows[i]) && (same === undefined || rows[i] === same)) return i;
        return -1;
    };
    let top = lineAbove(rows.length - 1);
    if (top < 0) return null;
    if (rows[top].length >= HERMES_BOX_MIN) top = lineAbove(top - 1, rows[top]);
    // A narrow box has one line, as the conversation's own have; the status
    // bar over it tells them apart.
    else if (!rows[top - 1]?.startsWith('☤ ')) return null;
    const box = top < 0 ? undefined : rows[top + 1];
    if (box === undefined) return null;
    if (box.startsWith('⚠')) return 'blocked';
    if (/^(?:🔐|🔑|⚙|✎|\?(?: |$))/u.test(box)) return 'ask';
    if (/^(?:☤|[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏](?: |$))/u.test(box)) return 'working';
    // Listening to the person, over whatever it does.
    if (/^[●◉]/u.test(box)) return null;
    return 'idle';
}

function numberedApproval(screen: string): boolean {
    const rows = screen
        .split(/\r?\n/)
        .map(l => l.replace(/\s+$/, ''))
        .filter(l => l.trim());
    const bottom = rows.slice(-30);
    const yes = bottom.findIndex(r => {
        const m = OPTION.exec(r);
        return m?.[1] === '1' && /^(Yes|Allow|Approve|Proceed)\b/i.test(m[2]);
    });
    if (yes < 0) return false;
    const no = bottom.findIndex((r, i) => {
        const m = i > yes && OPTION.exec(r);
        return !!m && /^(No|Deny|Reject|Cancel)\b/i.test(m[2]);
    });
    // Choices above the agent's input box are the transcript's, a dialog takes the box's place (X: @Orz_C).
    return no > yes && !inputBoxBelow(bottom, no);
}

// The keys under a list drawn without numbers, in Claude Code's words and
// pi's: "Enter to continue · Esc to cancel", "↑↓ navigate  enter select
// escape/ctrl+c cancel". As desktop-native's herdr.ScreenDialog reads them.
const CHOICE_HINT =
    /(\b(enter|return)\b|⏎|↵)\s*(to\s+)?(select|confirm|continue|submit|choose|toggle)\b|\besc(ape)?\b\s*(to\s+)?(cancel|go back|back|close|dismiss|exit|skip)\b/i;
const CHOICE_CURSOR = /^(\s*)(?:[❯›→▶]|>)\s+\S/;
const CHOICE_MARK = /^[✓✔]\s+/;
const FRAME = /^[\s│┃║]+|[\s│┃║]+$/g;

function stripFrameLeft(s: string): string {
    const t = s.replace(/^ +/, '');
    for (const e of ['│', '┃', '║']) if (t.startsWith(e)) return t.slice(e.length);
    return s;
}

/**
 * Whether the bottom of a screen is a choice drawn without numbers, waiting
 * for a key: pi's select lists (its tool approvals, "→ Yes / No", and the
 * questions of its extensions) and Claude Code's own dialogs. The keys it
 * takes are said under it, and the row under the cursor has another level
 * with it, so an idle composer's "❯" is no choice.
 */
export function showsChoice(screen: string): boolean {
    const raw = screen.split(/\r?\n/);
    if (ompApprovalRow(raw) >= 0) return true;
    let hint = -1;
    for (let i = raw.length - 1, seen = 0; i >= 0 && seen < 6; i--) {
        const t = raw[i].replace(FRAME, '');
        if (!t) continue;
        seen++;
        if (CHOICE_HINT.test(t)) {
            hint = i;
            break;
        }
    }
    // Keys above the agent's input box are no dialog's: a dialog takes the box's place.
    if (hint < 0 || underInputBox(raw, hint) || inputBoxBelow(raw, hint)) return false;
    for (let i = hint - 1; i >= 0 && hint - i <= 24; i--) {
        const line = stripFrameLeft(raw[i]);
        const m = CHOICE_CURSOR.exec(line);
        if (!m) continue;
        if (inputBoxBelow(raw, i)) return false;
        // Where the label begins: the rows level with it are the others.
        // pi's /model puts a ✓ between the cursor and the model in use; the
        // names line up past it, and a marked row is level with the rest.
        const marked = CHOICE_MARK.exec(line.slice(m[0].length - 1));
        const col = m[0].length - 1 + (marked?.[0].length ?? 0);
        const lead = (j: number) => stripFrameLeft(raw[j]).match(/^\s*/)?.[0].length ?? 0;
        const levelWith = (j: number) => {
            const l = stripFrameLeft(raw[j]).replace(/[\s│┃║]+$/, '');
            if (l.trim() === '') return false;
            const n = lead(j);
            if (n === col) return true;
            const k = CHOICE_MARK.exec(l.slice(n));
            return !!k && n + k[0].length === col;
        };
        // A row too long for the pane wraps to its left edge: the rest of
        // the row above, not the end of the list.
        const wrapped = (j: number) => col >= 2 && lead(j) === 0 && !levelWith(j);
        for (let j = i + 1; j < hint; j++) {
            if (!raw[j].replace(FRAME, '')) continue;
            if (levelWith(j)) return true;
            if (wrapped(j) && raw[j - 1].replace(FRAME, '')) continue;
            break;
        }
        for (let j = i - 1; j >= 0; j--) {
            if (!raw[j].replace(FRAME, '')) continue;
            if (levelWith(j)) return true;
            break;
        }
        return false;
    }
    return false;
}

const RULE = /^\s*─{3,}/;

/**
 * What waits in Claude's composer, the `❯` box between the last two rules
 * at the bottom of its screen; null when the screen shows no such box. The
 * talk above repeats sent messages after a `❯` too, but without the rules.
 */
export function claudeComposer(screen: string): string | null {
    const rows = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    for (let end = rows.length - 1; end > 0; end--) {
        if (!RULE.test(rows[end])) continue;
        let start = end - 1;
        while (start >= 0 && !RULE.test(rows[start])) start--;
        if (start < 0) return null;
        const box = rows.slice(start + 1, end);
        const first = box[0]?.match(/^\s*❯\s?(.*)$/);
        if (!first) {
            end = start + 1; // the rule above may close an earlier box
            continue;
        }
        return [first[1], ...box.slice(1).map(l => l.trim())].join('\n').trim();
    }
    return null;
}

/**
 * What waits in Grok Build's composer: the rounded box nearest the bottom
 * of its screen (`╭─…╮`, `│ ❯ text │`, `╰─… Grok 4.7 (max) ─╯`), its
 * first row starting at `❯`; null when the screen shows none. The talk
 * above repeats sent messages after a `❯` too, but outside a box.
 */
export function grokComposer(screen: string): string | null {
    const rows = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    for (let end = rows.length - 1; end > 0; end--) {
        if (!/^\s*╰─/.test(rows[end])) continue;
        let start = end - 1;
        while (start >= 0 && /^\s*│/.test(rows[start])) start--;
        if (start < 0 || !/^\s*╭─/.test(rows[start])) return null;
        const box = rows.slice(start + 1, end).map(l => l.replace(/^\s*│ ?/, '').replace(/\s*│$/, ''));
        const first = box[0]?.match(/^❯\s?(.*)$/);
        if (!first) return null;
        return [first[1], ...box.slice(1).map(l => l.trim())].join('\n').trim();
    }
    return null;
}

/**
 * What waits in Codex's composer: the `›` row nearest the bottom of its
 * screen with the rows wrapped under it, down to the blank row over its
 * footer; null when the screen shows none. A `›` in the talk above, a sent
 * message, has Codex's answer (`•`) under it, which the footer never has.
 */
export function codexComposer(screen: string): string | null {
    const rows = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    for (let i = rows.length - 1; i >= 0; i--) {
        const first = rows[i].match(/^›\s?(.*)$/);
        if (!first) continue;
        let end = i + 1;
        while (end < rows.length && rows[end] !== '') end++;
        if (rows.slice(end).some(l => l !== '' && !/^\s/.test(l))) return null;
        return [first[1], ...rows.slice(i + 1, end).map(l => l.trim())].join('\n').trim();
    }
    return null;
}

/**
 * What waits in pi/omp's input box, between the last two horizontal rules at
 * the bottom of its screen (without Claude's `❯` prefix); null when the screen
 * shows no such box or a selector/approval prompt.
 */
export function piComposer(screen: string): string | null {
    if (pickerOpen(screen) || waitsOnPerson(screen)) return null;
    const rows = screen.split(/\r?\n/).map(l => l.trimEnd());
    for (let end = rows.length - 1; end > 0; end--) {
        if (!RULE.test(rows[end])) continue;
        let start = end - 1;
        while (start >= 0 && !RULE.test(rows[start])) start--;
        if (start < 0 || end - start > 16) return null;
        return rows
            .slice(start + 1, end)
            .map(l => l.trim())
            .join('\n')
            .trim();
    }
    return null;
}

/**
 * Claude turns a paste of nothing but image paths into `[Image #1]` (and a
 * long one into `[Pasted text #1 …]`) while it reads them, which can take
 * longer than herdr waits before Enter: that Enter is lost, and the paste
 * sits in the composer until someone presses it on the Mac.
 */
export function composerHoldsPaste(screen: string): boolean {
    return /\[(?:Image|Pasted text) #\d+/.test(claudeComposer(screen) ?? '');
}
