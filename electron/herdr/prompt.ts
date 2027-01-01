/**
 * A yes/no permission question on an agent's screen (Claude Code's "Do you
 * want to proceed? ❯ 1. Yes … 3. No"), for a push the phone can answer
 * from the lock screen. The phone does the real parsing; this only decides
 * whether the push gets Allow/Deny buttons and what screen it was made on,
 * so the phone can check the question is still there before it answers.
 */
import { agyApprovalRow, isFreeText, ompApprovalRow, parsePrompt, type PendingPrompt } from '../../shared/lib/herdr/prompt';

export interface HerdrPermissionPrompt {
    question: string;
    /** The bottom of the screen the question was read from. */
    screen: string;
}

/** Bytes: the whole push must stay under APNs' 4 KiB. */
const SCREEN_MAX = 1_500;
const OPTION = /^(?:❯\s*)?(\d+)\.\s+(.*)$/;

/** Text between a box's side borders, without a side panel past a `│`. */
function inner(line: string): string {
    return line.replace(/^\s*│/, '').split('│')[0].trim();
}

export function permissionPrompt(screen: string): HerdrPermissionPrompt | null {
    const lines = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    while (lines.length && !lines[lines.length - 1].trim()) lines.pop();
    const rows = lines.map(inner);
    const yes = rows.findIndex(r => OPTION.exec(r)?.[1] === '1' && /^Yes\b/.test(OPTION.exec(r)?.[2] ?? ''));
    let no = -1;
    if (yes > 0) {
        for (let i = yes + 1; i < rows.length; i++) {
            const m = OPTION.exec(rows[i]);
            if (!m) break;
            if (/^No\b/.test(m[2])) no = i;
        }
    }
    if (yes > 0 && no >= 0) {
        const question = rows[yes - 1];
        if (!question) return null;
        // As much above the question as fits; the question itself must.
        const fits = (from: number) => Buffer.byteLength(lines.slice(from).join('\n'), 'utf8') <= SCREEN_MAX;
        let from = Math.max(0, yes - 20);
        while (from < yes - 1 && !fits(from)) from++;
        return fits(from) ? { question, screen: lines.slice(from).join('\n') } : null;
    }
    const h = ompApprovalRow(lines);
    const p = parsePrompt(lines.join('\n'));
    if (!p?.question) return null;
    if (h < 0) return numberedPrompt(lines, p);
    const end = Math.min(lines.length, h + 2);
    const fits = (k: number) => Buffer.byteLength(lines.slice(k, end).join('\n'), 'utf8') <= SCREEN_MAX;
    let from = Math.max(0, h - 20);
    while (from < h && !fits(from)) from++;
    if (!fits(from)) return null;
    const slice = lines.slice(from, end).join('\n');
    return parsePrompt(slice)?.question === p.question ? { question: p.question, screen: slice } : null;
}

/**
 * The same question where the rows above don't read it: Codex's `›` list,
 * with blank rows between the command and the choices and a choice that
 * takes two rows ("2. Yes, and don't ask again for commands that start
 * with `…`"), and Claude Code's in a narrow pane. agy's `>` list has none:
 * nobody has tried moving its cursor and pressing Enter in one go, and a
 * lost key there would turn Deny into Allow.
 */
function numberedPrompt(lines: string[], p: PendingPrompt): HerdrPermissionPrompt | null {
    const [first] = p.options;
    if (!first || first.number !== '1' || !/^Yes\b/.test(first.label) || !p.options.some(o => /^No\b/.test(o.label))) return null;
    if (!lines.some(l => CURSOR.test(l))) return null;
    const one = lines.findLastIndex(l => FIRST_YES.test(l));
    if (one < 1) return null;
    const fits = (k: number) => Buffer.byteLength(lines.slice(k).join('\n'), 'utf8') <= SCREEN_MAX;
    let from = Math.max(0, one - 20);
    while (from < one - 1 && !fits(from)) from++;
    if (!fits(from)) return null;
    const screen = lines.slice(from).join('\n');
    const again = parsePrompt(screen);
    if (again?.question !== p.question || again.options.length !== p.options.length) return null;
    if (again.options.some((o, i) => o.number !== p.options[i].number || o.label !== p.options[i].label)) return null;
    return { question: p.question!, screen };
}

const CURSOR = /^\s*│?\s*[❯›]\s*\d+\.\s/;
const FIRST_YES = /^\s*│?\s*(?:[❯›]\s*)?1\.\s+Yes\b/;

/** Characters of the command, of what it is for, and of the whole line. */
const ASK_WHAT = 90;
const ASK_WHY = 60;
const ASK_ALL = 160;

function flat(s: string): string {
    return s.replace(/\s+/g, ' ').trim();
}

function cut(s: string, n: number): string {
    const cs = Array.from(s);
    return cs.length <= n ? s : cs.slice(0, n - 1).join('').trimEnd() + '…';
}

/** The keys and passwords in it, not for a lock screen. */
function hideSecrets(s: string): string {
    return s
        .replace(/:\/\/[^/\s:@]+:[^/\s@]+@/g, '://•••@')
        .replace(/\b(?:[spr]k[-_]|gh[opsu]_|github_pat_|glpat-|xox[abprs]-|AKIA|AIza)[-_A-Za-z0-9]{12,}/g, '•••')
        .replace(/(\bbearer\s+|(?:token|api[_-]?key|secret|password|passwd)["']?[=:]\s*|\s--?[\w-]*(?:token|key|secret|password|passwd)\s+)(["']?)[^\s"'$][^\s"']{7,}/gi, '$1$2•••');
}

/** "Run: rm -rf build (Dangerous rm operation …)". Of a command whose
 *  start is off the screen, the end. */
function askOf(verb: string, what: string, why: string, clipped = false): string {
    let w = hideSecrets(flat(what));
    const cs = Array.from(w);
    if (clipped) w = '…' + cs.slice(Math.max(0, cs.length - ASK_WHAT + 1)).join('').trimStart();
    else w = cut(w, ASK_WHAT);
    const y = cut(hideSecrets(flat(why)), ASK_WHY);
    return `${verb}: ${w}${y ? ` (${y})` : ''}`;
}

/** Rows of one command: a row the terminal ended at a `/` goes on in the
 *  next without a space. */
function joinRows(rows: string[]): string {
    return rows.reduce((s, r) => (!s || s.endsWith('/') ? s + r : `${s} ${r}`), '');
}

/** Codex's "Would you like to run the following command?": what it runs or
 *  which files it changes, and the reason it gives. Null for another
 *  agent's screen. */
function codexAsk(lines: string[]): string | null {
    const one = lines.findLastIndex(l => FIRST_YES.test(l));
    if (one < 1 || !/\bNo, and tell Codex\b/.test(flat(lines.slice(one).join(' ')))) return null;
    let head = -1;
    for (let i = one - 1; i >= Math.max(0, one - 60) && head < 0; i--) if (/^\s*Would you like to\b/.test(lines[i])) head = i;
    if (head < 0) {
        // Taller than the pane: the end of what it asks about.
        let end = one;
        while (end > 0 && !lines[end - 1].trim()) end--;
        let from = end;
        while (from > 0 && lines[from - 1].trim()) from--;
        const rows = lines.slice(from, end).map(l => l.trim());
        return rows.length && !rows.some(r => r.startsWith('Destination:')) ? askOf('Run', joinRows(rows), '', true) : null;
    }
    let i = head;
    const question: string[] = [];
    while (i < one && lines[i].trim()) question.push(lines[i++]);
    const why: string[] = [];
    const command: string[] = [];
    const files: string[] = [];
    let part = '';
    for (; i < one; i++) {
        const t = lines[i].trim();
        const to = /^Destination:\s*(.*)$/.exec(t);
        if (part === 'command') {
            if (t) command.push(t);
        } else if (t.startsWith('$ ')) {
            part = 'command';
            command.push(t.slice(2).trim());
        } else if (t.startsWith('Reason: ')) {
            part = 'why';
            why.push(t.slice('Reason: '.length));
        } else if (to) {
            part = 'file';
            files.push(to[1]);
        } else if (!t || /^(?:Environment|Description): /.test(t)) {
            part = '';
        } else if (part === 'why') {
            why.push(t);
        } else if (part === 'file') {
            files[files.length - 1] += t;
        }
    }
    if (command.length) return askOf('Run', joinRows(command), why.join(' '));
    if (files.length) {
        const names = files.map(f => f.split(/[/\\]/).pop() ?? '').filter(Boolean);
        const more = names.length > 3 ? ` and ${names.length - 3} more` : '';
        return askOf('Edit', names.slice(0, 3).join(', ') + more, why.join(' '));
    }
    return withWhat(flat(question.join(' ')), why.join(' '));
}

function withWhat(question: string, what: string): string {
    const w = cut(hideSecrets(flat(what)), ASK_WHAT);
    return w ? `${question} (${w})` : question;
}

/** A question that doesn't say what it is about. */
const BLIND = /\bproceed\?|\bthis (?:command|content|file|tool|action|operation|request|connection)\b|^Allow tool\b/i;

/**
 * What a blocked agent waits for, in the one line a notification has: the
 * command and what it is for ("Run: git push --force (Publish the fix)"),
 * the files, or the question with its choices. "Do you want to proceed?"
 * alone could only be answered by opening the terminal (X: @keyse_as).
 * Null when the screen asks nothing this can read.
 */
export function alertAsk(screen: string): string | null {
    const lines = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    while (lines.length && !lines[lines.length - 1].trim()) lines.pop();
    const agy = agyApprovalRow(lines);
    if (agy >= 0) {
        // A subagent's: "┃ self needs approval for Bash", "┃ ● Bash(touch a)".
        for (let i = agy - 1; i >= Math.max(0, agy - 12); i--) {
            const call = /^\s*┃\s*●\s+(\S.*)$/.exec(lines[i]);
            if (call) return askOf('Allow', call[1], '');
        }
        return null;
    }
    const codex = codexAsk(lines);
    if (codex) return codex;
    const p = parsePrompt(lines.join('\n'));
    const question = flat(p?.question ?? '');
    if (!p || !question) return null;
    const asksLeave = p.options.some(o => /^(?:Yes|Approve)\b/.test(o.label)) && p.options.some(o => /^(?:No|Deny)\b/.test(o.label));
    if (!asksLeave) {
        const choices = p.options
            .filter((o, i) => !isFreeText(p, i) && !/^(?:Chat about this|Skip|Write-in)\b/.test(o.label))
            .map(o => cut(flat(o.label.replace(/^\(Recommended\)\s*/, '')), 30));
        return cut(`${cut(question.replace(/^Question 1\/1: /, ''), ASK_ALL - 40)} ${choices.join(' / ')}`.trim(), ASK_ALL);
    }
    const c = p.context;
    if (!c || !BLIND.test(question)) return cut(question, ASK_ALL);
    const why = c.notes.find(n => /^(?:Dangerous|Critical)\b/.test(n)) ?? c.detail.find(d => !/^Tip:/.test(d)) ?? '';
    const shell = !c.title || /\b(?:command|bash|shell|powershell)\b/i.test(c.title);
    if (c.command?.trim()) return askOf(shell ? 'Run' : c.title, c.command, why, c.clipped);
    const rows = (c.raw ?? '').split('\n').map(flat).filter(r => !/^Tip:/.test(r));
    const from = rows.findIndex(r => /^Requesting permission for:?$/.test(r));
    if (from >= 0 && /\bcommand\b/.test(question)) {
        const rest = rows.slice(from + 1);
        const end = rest.findIndex(r => !r || r.startsWith('Reason:'));
        const reason = rest.find(r => r.startsWith('Reason:')) ?? '';
        const what = (end < 0 ? rest : rest.slice(0, end)).join(' ');
        if (what) return askOf('Run', what, reason.slice('Reason:'.length));
    }
    const shown = rows.filter(r => r && !/^Command:$/.test(r));
    if (/^(?:Bash|PowerShell|Shell)\b.*\bcommand\b/i.test(shown[0] ?? '') && shown.length > 1) {
        // The panel without its rules (Windows): the command, then what it is for.
        const said = shown.length > 2 ? shown[shown.length - 1] : '';
        return askOf('Run', shown.slice(1, said ? -1 : undefined).join(' '), said);
    }
    return withWhat(cut(question, ASK_ALL), c.clipped ? '' : (c.detail.find(d => !/^Tip:/.test(d)) ?? (c.title || shown[0] || '')));
}

/**
 * A "do you trust this folder?" screen, which an agent shows the first time
 * it opens in a folder (Claude Code: "Is this a project you created or one
 * you trust? ❯ 1. Yes, I trust this folder  2. No, exit"; Codex: "Do you
 * trust the contents of this directory? › 1. Yes, continue  2. No, quit";
 * Claude Code 2.1: "… one you trust? ❯ No, exit  Yes, I trust this folder",
 * with no numbers and No first; CodeBuddy: "Do you trust the files in this
 * folder? > 1. Trust folder only (blog) … 4. No, exit (escape)").
 * Until someone answers it the agent takes no task, and typing a task into
 * it (Esc, Enter) answers it: "No" exits the agent. Returns its question.
 */
export function trustPrompt(screen: string): string | null {
    const rows = screen.split(/\r?\n/).map(l => inner(l.replace(/\s+$/, '')));
    const numbered = rows.some(r => /^(?:[❯›>]\s*)?1\.\s+(?:Yes|Trust folder)\b/.test(r));
    // Unnumbered rows count only as a choice with a cursor on it: a reply's
    // "Yes, …" lines are not one.
    if (!numbered && !parsePrompt(screen)?.options.some(o => /^Yes\b/.test(o.label))) return null;
    const asks = rows.filter(r => /\btrust\b/i.test(r) && /\b(folder|files|directory|contents|project|workspace)\b/i.test(r));
    if (!asks.length) return null;
    return asks.find(r => r.includes('?')) ?? asks[0];
}

/** The bottom line a screen shows: where a shell's cursor is when it waits. */
function lastLine(screen: string): string {
    const rows = screen.split(/\r?\n/).map(l => l.replace(/\s+$/, ''));
    while (rows.length && !rows[rows.length - 1].trim()) rows.pop();
    return rows[rows.length - 1] ?? '';
}

/**
 * A yes/no question a shell's startup waits on ("[oh-my-zsh] Would you
 * like to update? [Y/n]"). It reads one key, so a command typed at it loses
 * its first letter ("laude: command not found"). Returns the question.
 */
export function shellQuestion(screen: string): string | null {
    const line = lastLine(screen).trim();
    return /(\[(y\/n|yes\/no)\]|\((y\/n|yes\/no)\))\s*[:?]?$/i.test(line) ? line : null;
}

/**
 * The lines where the shell says it has no `command` ("zsh: command not
 * found: pi", "pi: command not found", fish's "Unknown command",
 * PowerShell's and cmd's "is not recognized"). A new tab on another machine
 * offers the agents this one has, and one missing there sat 30 s before
 * the phone gave up in silence.
 */
export function commandNotFound(screen: string, command: string): string[] {
    const esc = command.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const said = [
        new RegExp(`command not found:\\s*${esc}\\b`, 'i'),
        new RegExp(`\\b${esc}:\\s*(command )?not found\\b`, 'i'),
        new RegExp(`unknown command:?\\s*['"]?${esc}\\b`, 'i'),
        new RegExp(`['"]${esc}['"] is not recognized`, 'i'),
        new RegExp(`\\b${esc}\\b.*\\bis not recognized as (the name|an internal)`, 'i'),
    ];
    return screen
        .split(/\r?\n/)
        .map(l => l.trim())
        .filter(r => r && said.some(re => re.test(r)));
}

const ARG_CONFLICT_RE = /^error:\s+the argument\s+.+\bcannot be used with\b/i;

/**
 * Lines where a CLI (such as codex via clap) rejected mutually exclusive launch
 * flags, joining the immediately following non-empty line when an 80-column PTY
 * wraps right after "with".
 */
export function argConflict(screen: string): string[] {
    const lines = screen.split(/\r?\n/);
    const out: string[] = [];
    for (let i = 0; i < lines.length; i++) {
        let r = lines[i].trim();
        if (!r || !ARG_CONFLICT_RE.test(r)) continue;
        if (r.toLowerCase().endsWith('with')) {
            for (let j = i + 1; j < lines.length; j++) {
                const next = lines[j].trim();
                if (next) {
                    r += ' ' + next;
                    break;
                }
            }
        }
        out.push(r);
    }
    return out;
}

const MULTILINE_PROMPT_RE = /^[╰└┕┗][─━-]{1,4}$/u;

/** Whether the bottom line ends like a shell's prompt (`%`, `$`, `❯`, `➜ dir`, `╰─`…). */
export function looksLikeShellPrompt(screen: string): boolean {
    const line = lastLine(screen).trim();
    return /[%$#>❯➜λ»→✗)\]]$/u.test(line) || /^[➜❯→λ]\s/u.test(line) || MULTILINE_PROMPT_RE.test(line);
}

const TRAILING_PROMPT_END_RE = /[%$#>❯➜λ»→✗]$/u;
const TRAILING_PROMPT_HEAD_RE = /^[➜❯→λ]\s/u;
const WIN_SHELL_PROMPT_RE = /^(?:PS )?[A-Za-z]:\\.*>$/;
const BOX_PROMPT_BOTTOM_RE = /^[╰└┕┗]/u;
const BOX_PROMPT_MID_RE = /^[│┃├┝┠┣]/u;
const BOX_PROMPT_TOP_RE = /^[╭┌┍┏]/u;
const BARE_PROMPT_SYMBOL_RE = /^[❯➜λ»→$%#>]$/u;
const START_ERROR_LINE_RE = /^(?:(?:fatal\s+)?error|fatal|panic|uncaught(?:\s+\w+)?|[a-z_][a-z0-9_]*(?:error|exception)|dyld\[\d+\])(?:\s*\[[^\]]+\])?:\s+\S/;
const RUNTIME_FOOTER_RE = /^(?:bun|node\.js)\s+v\d+\.\d+/;
const STACK_FRAME_RE = /^at\s+\S.*:\d+(?::\d+)?\)?$/;
const CARET_LINE_RE = /^[\^~]+$/;
const BOX_RULE_RE = /^[─━═┄┅┈┉╭╮╰╯┌┐└┘├┤┬┴┼│┃\s]+$/u;

const asciiLower = (s: string) => s.replace(/[A-Z]/g, ch => ch.toLowerCase());

function nonEmptyLines(screen: string): string[] {
    return screen
        .split(/\r?\n/)
        .map(l => l.trim())
        .filter(Boolean);
}

function isTrailingPrompt(line: string, beforeLast: string): boolean {
    if (!line) return false;
    if (beforeLast && line === beforeLast) return true;
    if (WIN_SHELL_PROMPT_RE.test(line)) return true;
    if (MULTILINE_PROMPT_RE.test(line) || TRAILING_PROMPT_HEAD_RE.test(line)) return true;
    if (TRAILING_PROMPT_END_RE.test(line)) return !(line.endsWith('>') && line.includes('<'));
    return false;
}

function containsCommandWord(tail: string, kind: string): boolean {
    if (!kind) return false;
    for (const tok of tail.split(/\s+/)) if (tok === kind) return true;
    return false;
}

function isEchoedCommand(line: string, beforeLast: string, kind: string, requireKind: boolean): boolean {
    if (!beforeLast || !line.startsWith(beforeLast)) return false;
    const rawTail = line.slice(beforeLast.length);
    const tail = rawTail.trim();
    if (!tail) return false;
    const hasSep = rawTail !== tail;
    if (requireKind) return containsCommandWord(tail, kind);
    return hasSep || containsCommandWord(tail, kind);
}

function isStartErrorLine(line: string): boolean {
    return START_ERROR_LINE_RE.test(asciiLower(line));
}

function isStartNoiseLine(line: string): boolean {
    const low = asciiLower(line);
    return RUNTIME_FOOTER_RE.test(low) || STACK_FRAME_RE.test(line) || CARET_LINE_RE.test(line) || BOX_RULE_RE.test(line);
}

interface StartOutput {
    lines: string[];
    returnedToPrompt: boolean;
    unchanged: boolean;
    lastRaw: string;
}

function extractStartOutput(before: string, after: string, kind: string): StartOutput {
    const all = nonEmptyLines(after);
    if (!all.length) return { lines: [], returnedToPrompt: false, unchanged: false, lastRaw: '' };
    const lastRaw = all[all.length - 1];
    const beforeLines = nonEmptyLines(before);
    const beforeLast = beforeLines.length ? beforeLines[beforeLines.length - 1] : '';

    let k = 0;
    while (k < beforeLines.length && k < all.length && beforeLines[k] === all[k]) k++;
    if (k === all.length) return { lines: [], returnedToPrompt: false, unchanged: true, lastRaw };

    let start = k;
    if (k > 0) {
        if (isEchoedCommand(all[start], beforeLast, kind, false)) start++;
    } else if (beforeLast) {
        for (let i = all.length - 1; i >= 0; i--) {
            if (isEchoedCommand(all[i], beforeLast, kind, true)) {
                start = i + 1;
                break;
            }
        }
    }

    const output = all.slice(start);
    let returnedToPrompt = false;
    if (output.length > 0 && isTrailingPrompt(output[output.length - 1], beforeLast)) {
        const popped = output.pop()!;
        returnedToPrompt = true;
        if (BOX_PROMPT_BOTTOM_RE.test(popped)) {
            while (output.length > 0 && BOX_PROMPT_MID_RE.test(output[output.length - 1])) output.pop();
            if (output.length > 0 && BOX_PROMPT_TOP_RE.test(output[output.length - 1])) output.pop();
        } else if (beforeLines.length >= 2 && BARE_PROMPT_SYMBOL_RE.test(popped)) {
            const prevBefore = beforeLines[beforeLines.length - 2];
            const top = output[output.length - 1];
            if (top && !isStartErrorLine(top) && (top === prevBefore || top.startsWith(prevBefore + ' '))) {
                output.pop();
            }
        }
    }
    return { lines: output, returnedToPrompt, unchanged: false, lastRaw };
}

/**
 * Whether a typed agent command has already printed output and returned to a
 * shell prompt (so `agent.start` need not sit out the full 30 s timeout).
 */
export function startReturnedToShell(before: string, after: string, kind: string): boolean {
    const out = extractStartOutput(before, after, kind);
    return !out.unchanged && out.returnedToPrompt && out.lines.length > 0;
}

/**
 * Best single-line summary of why `kind` failed to start, skipping the
 * trailing shell prompt (including multiline prompts like Powerlevel10k's
 * `╭─…\n╰─`), stack frames, and runtime version footers, and preferring an
 * explicit error headline (`error: …`, `Error: …`, `ModuleNotFoundError: …`).
 */
export function startFailureDetail(before: string, after: string, kind: string): string {
    const out = extractStartOutput(before, after, kind);
    if (out.unchanged) return out.lastRaw;
    if (!out.lines.length) return '';
    for (let i = out.lines.length - 1; i >= 0; i--) {
        if (isStartErrorLine(out.lines[i])) return out.lines[i];
    }
    for (let i = out.lines.length - 1; i >= 0; i--) {
        if (!isStartNoiseLine(out.lines[i])) return out.lines[i];
    }
    return out.lines[out.lines.length - 1];
}
