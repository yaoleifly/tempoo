// The numbered choices of a prompt waiting on an agent's screen, read from
// the text the pane shows. A port of the iOS client's PendingPrompt.

import { cellWidth, graphemes, textWidth } from './terminal';

export interface PromptOption {
    number: string;
    label: string;
    selected: boolean;
    /** Ticked or not in a multiple-choice question (`[✔]` / `[ ]`); null for a plain choice. */
    checked: boolean | null;
    /** Keys that answer this option in place of its number or cursor movement (strict/drafting omp approval). */
    keys?: string[][];
}

/** What the question is about, from the panel above it. */
export interface PromptContext {
    /** "Bash command · from the fork agent". */
    title: string;
    detail: string[];
    command: string | null;
    /** "Dangerous rm operation not ruled out …". */
    notes: string[];
    /** The panel runs past the top of the screen: no title, and the command on screen is the end of it. */
    clipped?: boolean;
    /** The screen's rows above the question, as it shows them, when they read as no panel. */
    raw?: string | null;
}

export interface PendingPrompt {
    question: string | null;
    options: PromptOption[];
    context: PromptContext | null;
    /** A multiple-choice question's closing row (`Submit`, or `Next`): its label, and its row, after the options it follows. */
    submit: { label: string; row: number } | null;
    /** The row the cursor is on. Rows run the options, with `submit` among them. */
    cursor: number | null;
    /** The keys line under the choices ("Esc to cancel · Tab to amend"). */
    hints?: string | null;
}

export function rowOfOption(p: PendingPrompt, i: number): number {
    return p.submit && i >= p.submit.row ? i + 1 : i;
}

/** Rows from the cursor down to `row`, negative when above. */
export function stepsTo(p: PendingPrompt, row: number): number | null {
    return p.cursor === null ? null : row - p.cursor;
}

/** What agy's write-in field says while it is empty: the row is "Write-in..." until Enter, or its number, opens the field. */
export const WRITE_IN_OPEN = 'Write-in reply';

/**
 * agy's own row for the user's words. Claude Code's "Type something" takes
 * them as soon as the cursor is on it; here Enter opens a field first, and
 * until then letters are dropped and a digit picks a row.
 */
export const isWriteIn = (label: string): boolean => label === 'Write-in...' || label === 'Write-in…' || label.startsWith(WRITE_IN_OPEN);

/** Whether the option takes the user's own words: Claude Code's "Type something" row, agy's "Write-in...". */
export function isFreeText(p: PendingPrompt, i: number): boolean {
    const option = p.options[i];
    if (option.label.startsWith('Type something') || isWriteIn(option.label)) return true;
    if (!p.submit || option.checked === null) return false;
    let last = -1;
    p.options.forEach((o, k) => o.checked !== null && (last = k));
    return i === last;
}

const optionKey = (p: PendingPrompt) => JSON.stringify(p.options.map(o => [o.number, o.label, o.checked === null ? '-' : String(o.checked)]));

/** The same question with the same options, each ticked as before; only the cursor may differ. */
export function isSameQuestion(a: PendingPrompt, b: PendingPrompt): boolean {
    return a.question === b.question && a.submit?.label === b.submit?.label && a.submit?.row === b.submit?.row && optionKey(a) === optionKey(b);
}

export function samePrompt(a: PendingPrompt | null, b: PendingPrompt | null): boolean {
    if (!a || !b) return a === b;
    return (
        isSameQuestion(a, b) &&
        a.cursor === b.cursor &&
        (a.hints ?? null) === (b.hints ?? null) &&
        JSON.stringify(a.context) === JSON.stringify(b.context) &&
        JSON.stringify(a.options) === JSON.stringify(b.options)
    );
}

/** The keys that move the cursor `n` rows. */
export function moveKeys(n: number): string[] {
    return Array.from({ length: Math.abs(n) }, () => (n < 0 ? 'up' : 'down'));
}

const FRAME = /^[│┃║\s]+|[│┃║\s]+$/g;
// A choice's text may start on the row under its number (agy wraps a long one there): the number alone is a row of it too.
const OPTION = /^([❯›>]\s*)?(\d{1,2})[.)](?:\s+(.+))?$/u;
const CLOSING = /^([❯›>]\s*)?(Submit|Next)(\s{3,}.*)?$/u;
const BOX = /^\[([ xX✓✔☒])\]\s+/u;

/** The last numbered list (1, 2, …) on screen, and the line above it. `screen` has no escapes. */
const HC_OPEN = /<hc(\s[^>]*)?>/;

/**
 * A HERDR Core note typed into a lead agent (`<hc>t7 build exited. Last lines: …</hc>`,
 * `<hc from="t6k">…</hc>`) quotes another agent's screen: its numbered choices and "Esc to cancel" are not a
 * dialog here, so its rows are blanked before reading (X: @Orz_C). A note cut off by the input box ends at
 * the box's rule. As desktop-native's herdr.blankHcNotes.
 */
export function blankHcNotes(lines: string[]): string[] {
    let out: string[] | null = null;
    let inside = false;
    lines.forEach((l, i) => {
        let blank = false;
        if (inside) {
            if (/^[─━═]{3,}$/.test(l.replace(FRAME, ''))) inside = false;
            else {
                blank = true;
                inside = !l.includes('</hc>');
            }
        } else {
            const m = HC_OPEN.exec(l);
            if (m) {
                blank = true;
                inside = !l.slice(m.index + m[0].length).includes('</hc>');
            }
        }
        if (blank) {
            out ??= lines.slice();
            out[i] = '';
        }
    });
    return out ?? lines;
}

export function parsePrompt(screen: string): PendingPrompt | null {
    // The choices are among the last 40 rows; what they are about may reach the top of the screen (a long
    // command), so the whole screen is kept.
    let whole = blankHcNotes(screen.split('\n'));
    const omp = ompApproval(whole);
    if (omp) return omp;
    const off = Math.max(0, whole.length - 40);
    let raw = whole.slice(off);
    // A panel beside the prompt (Claude Code's diff view) shares its rows: keep only what is left of the divider.
    const divider = dividerColumn(raw);
    if (divider !== null) {
        whole = whole.map(l => prefixColumns(l, divider));
        raw = whole.slice(off);
    }
    const lines = raw.map(l => l.replace(FRAME, ''));
    type Submit = { label: string; after: number; selected: boolean };
    let best: { start: number; end: number; options: PromptOption[]; submit: Submit | null } | null = null;
    let current: PromptOption[] = [];
    let submit: Submit | null = null;
    let start = 0;
    let wrapAt = -1; // the row a choice ends on, while the next may go on with it
    lines.forEach((line, i) => {
        if (i === wrapAt + 1 && current.length && promptWraps(raw[i], line)) {
            const last = current[current.length - 1];
            current = [...current.slice(0, -1), { ...last, label: promptJoin(last.label, line) }];
            wrapAt = i;
            if (current.length >= 2) best = { start, end: i, options: current, submit };
            return;
        }
        const close = CLOSING.exec(line);
        if (close && current.length && current.some(o => o.checked !== null)) {
            submit = { label: close[2], after: current.length, selected: close[1] !== undefined };
            if (current.length >= 2) best = { start, end: i, options: current, submit };
            return;
        }
        const m = OPTION.exec(line);
        if (!m) return;
        const n = m[2];
        if (n === '1') {
            current = [];
            submit = null;
            start = i;
        } else if (n !== String(current.length + 1)) {
            current = [];
            submit = null;
            return;
        }
        let label = m[3] ?? '';
        let checked: boolean | null = null;
        const box = BOX.exec(label);
        if (box) {
            checked = box[1] !== ' ';
            label = label.slice(box[0].length);
        }
        current = [...current, { number: n, label, selected: m[1] !== undefined, checked }];
        wrapAt = i;
        if (current.length >= 2) best = { start, end: i, options: current, submit };
    });
    const found = best as { start: number; end: number; options: PromptOption[]; submit: Submit | null } | null;
    const above = found ? lines.slice(0, found.start) : [];
    const question = [...above].reverse().find(l => l !== '' && ![...l].every(c => '─━═╭╮╰╯'.includes(c))) ?? null;
    if (!found || !isMenu(raw, lines, found, question)) return trustChoice(lines);
    const prompt: PendingPrompt = { question, options: found.options, context: null, submit: null, cursor: null };
    const q = question === null ? -1 : above.lastIndexOf(question);
    if (q >= 0) prompt.context = promptContext(whole, off + q);
    const h = hintRow(raw);
    if (h > found.start) prompt.hints = raw[h].replace(FRAME, '');
    if (found.submit) prompt.submit = { label: found.submit.label, row: found.submit.after };
    if (found.submit?.selected) prompt.cursor = found.submit.after;
    else {
        const i = found.options.findIndex(o => o.selected);
        if (i >= 0) prompt.cursor = rowOfOption(prompt, i);
    }
    return prompt;
}

/**
 * Whether a numbered list is a menu waiting on a key, not a list the agent wrote. A list above the agent's
 * own input box is the transcript's, whatever else it shows: a dialog takes the input box's place, and
 * agy's answer that ended in "1. … 2. …" over its idle input box read as a question (X: @Orz_C). Else it
 * needs what only a menu has: a cursor on a row, boxes to tick or a Submit row, the keys it takes under
 * it, a question header ("Question 1/1: …"), or nothing under it at all (it holds the bottom of the screen,
 * where the input box was). As desktop-native's herdr.isMenu.
 */
function isMenu(raw: string[], lines: string[], list: { start: number; end: number; options: PromptOption[]; submit: unknown }, question: string | null): boolean {
    if (inputBoxBelow(lines, list.end)) return false;
    if (list.submit || list.options.some(o => o.selected || o.checked !== null)) return true;
    const h = hintRow(raw);
    if (h > list.start && !underInputBox(raw, h)) return true;
    if (question !== null && QUESTION_HEADER.test(question)) return true;
    return lines.slice(list.end + 1).every(l => !l || isRule(l));
}

/** agy's header over its question's choices: "Question 1/2: Which color?". */
const QUESTION_HEADER = /^Question \d+\/\d+\b/;

const isRule = (t: string) => [...t].length >= 3 && /^[─━═]+$/.test(t);
const isBoxEdge = (t: string) => isRule(t) || /^[╭╰][─━]+[╮╯]$/.test(t);
const PROMPT_ROW = /^[>❯›](\s|$)/u;

/**
 * Whether the agent's input box shows below row `end`: a prompt row (`>`, `❯`, `›`, empty or holding a
 * placeholder or a draft) between two edges, the bottom one within ten rows.
 * A message sent earlier sits under a rule too ("────\n> 帮我…"), but its own text runs on with no rule
 * to close it before the next turn's rule further down, so only a prompt row with no numbered option on
 * it counts.
 */
export function inputBoxBelow(lines: string[], end: number): boolean {
    lines = lines.map(l => l.replace(FRAME, ''));
    for (let i = end + 1; i < lines.length; i++) {
        if (!isBoxEdge(lines[i])) continue;
        let j = i + 1;
        while (j < lines.length && !lines[j]) j++;
        if (j >= lines.length || !PROMPT_ROW.test(lines[j]) || OPTION.test(lines[j])) continue;
        for (let k = j + 1; k < lines.length && k - i <= 10; k++) if (isBoxEdge(lines[k])) return true;
    }
    return false;
}

/** A row of agy's panel under its input box: background tasks, subagents, swarm status, or overflow ("↓ 1 more"). */
const AGY_TASK = /^(?:[●○◉◌•](?:\s|\[\d{1,2}:\d{2}(:\d{2})?\]\s)|[↑↓]\s+\d+\s+more\b)/;

/**
 * Whether the hint row h is the footer of the agent's input box: a prompt (> or ❯) between two rules right
 * above it, or the box's bottom edge itself ("──── esc to cancel"). Antigravity (agy) says "esc to cancel"
 * there all through a turn, and the message sent last ("> 测试…") sits above it like a cursor on a list:
 * the pane read as blocked on a question while it worked (X: @Orz_C). A dialog takes the input box's
 * place. desktop-native's herdr underInputBox.
 */
export function underInputBox(lines: string[], h: number): boolean {
    const trim = (s: string) => s.replace(FRAME, '');
    let bottom = -1;
    if (trim(lines[h]).startsWith('───')) bottom = h;
    else {
        for (let i = h - 1, seen = 0; i >= 0 && seen < 3; i--) {
            const t = trim(lines[i]);
            if (!t) continue;
            seen++;
            if (isRule(t)) {
                bottom = i;
                break;
            }
        }
    }
    // agy draws its background tasks, subagents, and swarm status in a panel of their own between the
    // input box and the footer ("● [22:47:17] sleep 40 running", "● Agent(...)", "● Swarm(...)", "↓ 1 more"):
    // the box is the next one up.
    for (let panels = 0; bottom >= 0 && panels < 3; panels++) {
        let top = -1;
        for (let i = bottom - 1; i >= 0 && bottom - i <= 16; i--) {
            if (isRule(trim(lines[i]))) {
                top = i;
                break;
            }
        }
        if (top < 0) return false;
        let tasks = false;
        for (let j = top + 1; j < bottom; j++) {
            const t = trim(lines[j]);
            if (!t) continue;
            if (AGY_TASK.test(t)) {
                tasks = true;
                continue;
            }
            if (tasks) return false;
            return t.startsWith('>') || t.startsWith('❯') || t.startsWith('›');
        }
        if (!tasks) return false;
        bottom = top;
    }
    return false;
}

/** The keys row of agy's approval panel for a subagent's call. */
const AGY_APPROVAL_KEYS = /^ctrl\+k approve\b.*\balt\+j manage\b/;

/**
 * The keys row of agy's approval panel when one stands right over its input box, -1 otherwise: a
 * subagent's call waits in a "┃" bar ("┃ self needs approval for Bash … ┃ ctrl+k approve · alt+j
 * manage") with the input box still up under it, so the box says nothing of a question then (X:
 * @_Orion0o). As desktop-native's herdr.agyApprovalRow.
 */
export function agyApprovalRow(lines: string[]): number {
    for (let i = lines.length - 1; i >= 0 && i >= lines.length - 40; i--) {
        if (!lines[i].trimStart().startsWith('┃') || !AGY_APPROVAL_KEYS.test(lines[i].replace(FRAME, ''))) continue;
        for (let j = i + 1; j < lines.length; j++) {
            const t = lines[j].replace(FRAME, '');
            if (!t) continue;
            return isRule(t) ? i : -1;
        }
        return -1;
    }
    return -1;
}

const OMP_APPROVAL_TOP_UNI = /^[╭┌]─\s*(.*?)\s*─+[╮┐]$/;
const OMP_APPROVAL_TOP_ASCII = /^\+-\s*(.*?)\s*-+\+$/;
const OMP_APPROVAL_HINTS = /(?:\bchoose\b.*\bselect\b|\bdeny and send\b|\bapprove\b.*\bdeny\b|\bapprove\s*·)/i;
const OMP_APPROVAL_SELECT = /\b(?:choose|select|deny and send)\b/i;
const OMP_APPROVAL_DRAFTING = /\bdeny and send\b/i;
const OMP_APPROVAL_CURSOR = /^([❯›→▶➤>]|\uf054)\s+(\S.*)$/;
const OMP_APPROVAL_REMEMBER = /^(?:(☐|\[ \]|\uf096)|(☑|▣|\[[xX]\]|\uf14a))\s+(Rem\S*.*)$/;
const OMP_APPROVAL_APPROVE = /^(?:Always\s+)?Approve(?:\b|…|\.\.\.|$)/;
const OMP_APPROVAL_DENY = /^Deny(?:\b|…|\.\.\.|$)/;

type OmpChoiceKind = 'approve' | 'remember' | 'deny';
type OmpChoiceRow = { kind: OmpChoiceKind; label: string; selected: boolean; checked: boolean | null };

function isOmpApprovalBottom(t: string): { ascii: boolean; ok: boolean } {
    if ([...t].length < 6) return { ascii: false, ok: false };
    if (t.startsWith('╰') && t.endsWith('╯')) return { ascii: false, ok: allIn(t.slice(1, -1), '─') };
    if (t.startsWith('└') && t.endsWith('┘')) return { ascii: false, ok: allIn(t.slice(1, -1), '─') };
    if (t.startsWith('+') && t.endsWith('+')) return { ascii: true, ok: allIn(t.slice(1, -1), '-') };
    return { ascii: false, ok: false };
}

function isOmpApprovalRule(t: string, ascii: boolean): boolean {
    if ([...t].length < 6) return false;
    if (ascii) return t.startsWith('+') && t.endsWith('+') && allIn(t.slice(1, -1), '-');
    return t.startsWith('├') && t.endsWith('┤') && allIn(t.slice(1, -1), '─');
}

function ompApprovalInner(line: string, ascii: boolean): string | null {
    const t = line.trim();
    const v = ascii ? '|' : '│';
    if (t.length < 2 || !t.startsWith(v) || !t.endsWith(v)) return null;
    let s = t.slice(1, -1);
    if (s.startsWith(' ')) s = s.slice(1);
    if (s.endsWith(' ')) s = s.slice(0, -1);
    return s;
}

function ompApprovalTopTitle(line: string, ascii: boolean): string | null {
    const t = line.trim();
    if ([...t].length < 6) return null;
    if (ascii) {
        const m = OMP_APPROVAL_TOP_ASCII.exec(t);
        return m ? m[1].trim() : null;
    }
    if (!((t.startsWith('╭') && t.endsWith('╮')) || (t.startsWith('┌') && t.endsWith('┐')))) return null;
    const m = OMP_APPROVAL_TOP_UNI.exec(t);
    return m ? m[1].trim() : null;
}

function parseOmpApprovalChoice(inner: string): OmpChoiceRow | null {
    const s = inner.replace(/[ \t]+$/, '');
    let selected = false;
    let rest: string;
    const cm = OMP_APPROVAL_CURSOR.exec(s);
    if (cm) {
        selected = true;
        rest = cm[2].trim();
    } else if (s.startsWith('  ') && s.length > 2 && s[2] !== ' ' && s[2] !== '\t') {
        rest = s.slice(2).trim();
    } else {
        return null;
    }
    if (OMP_APPROVAL_DENY.test(rest)) return { kind: 'deny', label: rest, selected, checked: null };
    if (OMP_APPROVAL_APPROVE.test(rest)) return { kind: 'approve', label: rest, selected, checked: null };
    const rm = OMP_APPROVAL_REMEMBER.exec(rest);
    if (rm) return { kind: 'remember', label: rm[3].trim(), selected, checked: rm[2] !== undefined };
    return null;
}

function extractOmpApprovalChoices(rawInner: string[]): OmpChoiceRow[] | null {
    let k = rawInner.length - 1;
    if (k < 1) return null;
    const deny = parseOmpApprovalChoice(rawInner[k]);
    if (!deny || deny.kind !== 'deny') return null;
    const rev: OmpChoiceRow[] = [deny];
    k--;
    const c = parseOmpApprovalChoice(rawInner[k]);
    if (!c || c.kind !== 'approve') return null;
    let once = c;
    if (c.label !== 'Approve' && c.label !== 'Approve Once') {
        rev.push(c);
        k--;
        if (k < 0) return null;
        const prev = parseOmpApprovalChoice(rawInner[k]);
        if (!prev || prev.kind !== 'approve' || (prev.label !== 'Approve' && prev.label !== 'Approve Once')) return null;
        once = prev;
    }
    rev.push(once);
    k--;
    if (once.label === 'Approve Once') {
        while (k >= 0) {
            const g = parseOmpApprovalChoice(rawInner[k]);
            if (!g) break;
            if (g.kind === 'remember') {
                rev.push(g);
                break;
            }
            if (g.kind === 'approve') {
                rev.push(g);
                k--;
                continue;
            }
            break;
        }
    }
    const choices = rev.reverse();
    return choices.length >= 2 ? choices : null;
}

function ompApprovalContext(details: string[]): PromptContext {
    let cmd: string | null = null;
    let cmdCount = 0;
    const detail: string[] = [];
    const notes: string[] = [];
    let canExtract = true;
    for (const d of details) {
        if (d.startsWith('Command: ') && d.slice('Command: '.length).trim()) {
            cmd = d.slice('Command: '.length).trim();
            cmdCount++;
        } else if (d.startsWith('Reason: ') && d.slice('Reason: '.length).trim()) {
            notes.push(d.slice('Reason: '.length).trim());
        } else if (d.startsWith('Origin: ')) {
            detail.push(d);
        } else {
            canExtract = false;
            break;
        }
    }
    if (canExtract && cmdCount === 1 && cmd !== null) {
        return { title: '', detail, command: cmd, notes };
    }
    return { title: '', detail: [], command: null, notes: [], raw: details.join('\n') };
}

function parseOmpApproval(lines: string[]): { prompt: PendingPrompt; row: number } | null {
    let nonBlank = 0;
    for (let bottom = lines.length - 1; bottom >= 0 && nonBlank < 16; bottom--) {
        const t = lines[bottom].trim();
        if (!t) continue;
        nonBlank++;
        const { ascii, ok } = isOmpApprovalBottom(t);
        if (!ok || bottom < 5) continue;
        const hintIdx = bottom - 1;
        const hintInner = ompApprovalInner(lines[hintIdx], ascii);
        if (hintInner === null) continue;
        const hints = hintInner.trim();
        if (!OMP_APPROVAL_HINTS.test(hints)) continue;
        const ruleIdx = bottom - 2;
        if (!isOmpApprovalRule(lines[ruleIdx].trim(), ascii)) continue;
        let top = -1;
        let title = '';
        for (let i = ruleIdx - 1; i >= 0 && ruleIdx - i <= 32; i--) {
            const tt = ompApprovalTopTitle(lines[i], ascii);
            if (tt !== null) {
                top = i;
                title = tt;
                break;
            }
            if (ompApprovalInner(lines[i], ascii) === null) break;
        }
        if (top < 0 || ruleIdx - top - 1 < 2) continue;
        const rawInner: string[] = [];
        let valid = true;
        for (let r = top + 1; r < ruleIdx; r++) {
            const inner = ompApprovalInner(lines[r], ascii);
            if (inner === null) {
                valid = false;
                break;
            }
            rawInner.push(inner);
        }
        if (!valid) continue;
        const choices = extractOmpApprovalChoices(rawInner);
        if (!choices) continue;
        let cursor = -1;
        let cursorCount = 0;
        choices.forEach((c, idx) => {
            if (c.selected) {
                cursor = idx;
                cursorCount++;
            }
        });
        if (cursorCount !== 1) continue;

        const choiceStart = rawInner.length - choices.length;
        let detailRaw = rawInner.slice(0, choiceStart);
        if (detailRaw.length === 8 && detailRaw.every(d => d.endsWith('█') || d.endsWith('│')) && detailRaw.some(d => d.endsWith('█'))) {
            detailRaw = detailRaw.map(d => d.slice(0, -1));
        }
        const details = detailRaw.map(d => d.replace(/[ \t]+$/, ''));
        while (details.length > 0 && !details[0].trim()) details.shift();
        while (details.length > 0 && !details[details.length - 1].trim()) details.pop();

        const strict = !OMP_APPROVAL_SELECT.test(hints);
        const draftingDeny = !strict && OMP_APPROVAL_DRAFTING.test(hints) && choices[cursor].kind === 'deny';
        let options: PromptOption[];
        let finalCursor: number | null;
        if (strict || draftingDeny) {
            const onceLabel = choices.find(c => c.label === 'Approve' || c.label === 'Approve Once')?.label ?? 'Approve';
            const denyLabel = choices[choices.length - 1].label;
            const denyKey = draftingDeny ? 'enter' : 'esc';
            options = [
                { number: '1', label: onceLabel, selected: false, checked: null, keys: [['ctrl+q']] },
                { number: '2', label: denyLabel, selected: false, checked: null, keys: [[denyKey]] },
            ];
            finalCursor = null;
        } else {
            options = choices.map((c, idx) => ({
                number: String(idx + 1),
                label: c.label,
                selected: c.selected,
                checked: c.checked,
            }));
            finalCursor = cursor;
        }
        const prompt: PendingPrompt = {
            question: title || 'Approve this action?',
            options,
            context: details.length > 0 ? ompApprovalContext(details) : null,
            submit: null,
            cursor: finalCursor,
            hints,
        };
        return { prompt, row: hintIdx };
    }
    return null;
}

/**
 * The hints row of omp's framed tool-approval box when one stands over its
 * composer, -1 otherwise. Mirrors desktop-native's `ompApprovalRow`.
 */
export function ompApprovalRow(lines: string[]): number {
    return parseOmpApproval(lines)?.row ?? -1;
}

/** omp's framed tool-approval box as a PendingPrompt, null without one. */
export function ompApproval(lines: string[]): PendingPrompt | null {
    return parseOmpApproval(lines)?.prompt ?? null;
}

/** agy's footer when it gives no keys: "? for shortcuts", or "Press up to edit queued messages" while a message waits. */
const AGY_FOOTER = /^(\? for shortcuts|Press up to edit queued messages)\b/;

/**
 * Whether the screen ends in the agent's input box, its footer under it ("esc to cancel" while agy works,
 * "? for shortcuts" when it is idle): no dialog is up then, since one takes the input box's place. herdr
 * calls idle agy blocked when its last answer ends in a numbered list (X: @Orz_C). As desktop-native's
 * herdr.InputBoxShows.
 */
export function inputBoxShows(screen: string): boolean {
    const lines = blankHcNotes(screen.split(/\r?\n/));
    if (agyApprovalRow(lines) >= 0 || ompApprovalRow(lines) >= 0) return false;
    let h = hintRow(lines);
    if (h < 0) {
        for (let i = lines.length - 1; i >= 0; i--) {
            const t = lines[i].replace(FRAME, '');
            if (!t) continue;
            if (AGY_FOOTER.test(t)) h = i;
            break;
        }
    }
    return h >= 0 && underInputBox(lines, h);
}

/**
 * A dialog's keys stand where the agent's input box would be ("↑/↓ Navigate · enter Confirm" under agy's
 * trust question), with no input box under or around them. As server-go's herdr.DialogShows.
 */
export function dialogShows(screen: string): boolean {
    const lines = blankHcNotes(screen.split(/\r?\n/));
    if (agyApprovalRow(lines) >= 0 || ompApprovalRow(lines) >= 0) return true;
    const h = hintRow(lines);
    return h >= 0 && !underInputBox(lines, h) && !inputBoxBelow(lines, h);
}

const TRUST_OPTION = /^([❯›>]\s*)?((?:Yes|No)\b.*)$/u;

/**
 * Claude Code's "Do you trust this folder?" screen, whose two choices have
 * no numbers ("❯ No, exit" above "Yes, I trust this folder"): numbered here
 * in screen order, so `alma herdr answer --option` can pick one. Only with a
 * question about trusting a folder above, a Yes and a No, and the cursor on one.
 */
function trustChoice(lines: string[]): PendingPrompt | null {
    let end = lines.length - 1;
    while (end >= 0 && !TRUST_OPTION.test(lines[end])) end--;
    let start = end;
    while (start > 0 && TRUST_OPTION.test(lines[start - 1])) start--;
    if (end < 0 || end - start < 1) return null;
    const options: PromptOption[] = lines.slice(start, end + 1).map((l, i) => {
        const m = TRUST_OPTION.exec(l)!;
        return { number: String(i + 1), label: m[2], selected: m[1] !== undefined, checked: null };
    });
    if (!options.some(o => o.label.startsWith('Yes')) || !options.some(o => o.label.startsWith('No'))) return null;
    const cursor = options.findIndex(o => o.selected);
    if (cursor < 0) return null;
    const asks = lines.slice(0, start).filter(l => /\btrust\b/i.test(l) && /\b(folder|files|directory|contents|project|workspace)\b/i.test(l));
    if (!asks.length) return null;
    const question = [...asks].reverse().find(l => l.includes('?')) ?? asks[asks.length - 1];
    return { question, options, context: null, submit: null, cursor };
}

/**
 * Whether a row (raw, and `line` frame-trimmed) goes on with the choice above it. agy draws its choices two
 * columns in and wraps a long one back to the first column, or puts it all under the number when it doesn't
 * fit beside it (Chinese, X: @blankrezzz). A row level with the choices, an indented description (Claude
 * Code's), a framed row, the keys under them or a rule is not the choice's.
 */
function promptWraps(raw: string, line: string): boolean {
    if (!line || !raw || /^[\s│┃║]/.test(raw) || /[│┃║]\s*$/.test(raw)) return false;
    if (OPTION.test(line) || CLOSING.test(line) || allIn(line, '─━═╭╮╰╯')) return false;
    return !HINT.test(line.replace(/\([^()]*\)/g, ''));
}

/** A choice's label with the row it wraps onto: a space between words, none between Chinese or Japanese characters. */
function promptJoin(label: string, more: string): string {
    if (!label) return more;
    const l = graphemes(label);
    return cellWidth(l[l.length - 1]) === 2 && cellWidth(graphemes(more)[0] ?? '') === 2 ? label + more : `${label} ${more}`;
}

const HINT =
    /(\b(enter|return)\b|⏎|↵)\s*(to\s+)?(select|confirm|continue|submit|choose|toggle)\b|\besc(ape)?\b\s*(to\s+)?(cancel|go back|back|close|dismiss|exit|skip)\b/i;

/** The last line that gives the dialog's keys, among the last six with text; -1 for none. */
function hintRow(lines: string[]): number {
    let seen = 0;
    for (let i = lines.length - 1; i >= 0 && seen < 6; i--) {
        const t = lines[i].replace(FRAME, '');
        if (!t) continue;
        seen++;
        // A hint in brackets belongs to a status line: "⠋ Thinking... (Esc to cancel)".
        if (HINT.test(t.replace(/\([^()]*\)/g, ''))) return i;
    }
    return -1;
}

const allIn = (s: string, set: string) => [...s].every(c => set.includes(c));
const isBlank = (g: string) => g.trim() === '';

/** How wide s's first word is, up to a space: the unit the terminal's word wrap moves (a run of CJK is one too). */
function firstWordCells(s: string): number {
    let n = 0;
    for (const g of graphemes(s)) {
        if (isBlank(g)) break;
        n += cellWidth(g);
    }
    return n;
}

function lastWordCells(s: string): number {
    const gs = graphemes(s);
    let n = 0;
    for (let k = gs.length - 1; k >= 0 && !isBlank(gs[k]); k--) n += cellWidth(gs[k]);
    return n;
}

/** Rows as the screen shows them, less the indent they share and the blank rows around them. */
function screenText(rows: string[]): string {
    let lo = 0;
    let hi = rows.length;
    while (lo < hi && !rows[lo].trim()) lo++;
    while (hi > lo && !rows[hi - 1].trim()) hi--;
    if (lo === hi) return '';
    let indent = -1;
    for (const l of rows.slice(lo, hi)) {
        if (!l.trim()) continue;
        const n = l.length - l.replace(/^ +/, '').length;
        if (indent < 0 || n < indent) indent = n;
    }
    return rows
        .slice(lo, hi)
        .map(l => l.replace(/ +$/, '').slice(indent))
        .join('\n');
}

/**
 * What the question at row q is about, from the rows above it, by their shape rather than their count: up to the
 * rule that opens the panel (─ or ╭), or to the top of the screen when the panel is taller than it (clipped). In it,
 * blocks part at blank and dashed (╌) rows, and a block's rows are quoted (│) or not: the title and detail, then the
 * command (the first quoted block), then notes. An older panel boxes it (╭) with the command indented. When none of
 * this fits, `raw` keeps the rows as the screen shows them. A port of desktop-native's promptContext.
 */
function promptContext(raw: string[], q: number): PromptContext | null {
    let i = q - 1;
    while (i >= 0) {
        const t = raw[i].trim();
        if (t && allIn(t, '─━═╭╮')) break;
        i--;
    }
    const clipped = i < 0;
    const region = raw.slice(i + 1, q);
    let boxed = !clipped && raw[i].trim().startsWith('╭');
    if (clipped) {
        // A box whose top is off the screen: its rows end in │ too.
        const rows = region.map(l => l.trim()).filter(Boolean);
        boxed = rows.length > 0 && rows.every(t => t.startsWith('│') && t.endsWith('│') && [...t].length >= 2);
    }
    // Where the panel's rows wrap: a column short of its rules' width (or, with none, the screen's).
    let width = 0;
    for (const l of raw.slice(Math.max(i, 0), q)) {
        const t = l.trim();
        if (t && allIn(t, '─━═╭╮╌┄┈╍')) width = Math.max(width, textWidth(l.replace(/ +$/, '')));
    }
    if (width === 0) for (const l of raw) width = Math.max(width, textWidth(l.replace(/ +$/, '')));
    width--;

    type Row = { text: string; cells: number };
    type Block = { quoted: boolean; indented: boolean; rows: Row[] };
    const blocks: Block[] = [];
    let open = false;
    for (let line of region) {
        line = line.replace(/ +$/, '');
        let edge = width;
        let indented = /^ {3}/.test(line);
        if (boxed) {
            const lead = line.length - line.replace(/^ +/, '').length;
            line = line.slice(lead);
            if (line.startsWith('│')) line = line.slice(1);
            if (line.endsWith('│')) {
                line = line.slice(0, -1);
                edge = width - 2;
            }
            indented = /^ {3}/.test(line);
            line = ' '.repeat(lead + 1) + line.replace(/ +$/, '');
        }
        const t = line.trim();
        if (!t || allIn(t, '╌┄┈╍')) {
            open = false;
            continue;
        }
        const quoted = t.startsWith('│');
        // The bar and the one space after it; the rest is the text's own indent (a heredoc's, a script's).
        const text = quoted ? t.slice(1).replace(/^ /, '') : t;
        const r: Row = { text, cells: textWidth(line) + (width - edge) };
        const last = blocks[blocks.length - 1];
        if (open && last && last.quoted === quoted) last.rows.push(r);
        else {
            blocks.push({ quoted, indented, rows: [r] });
            open = true;
        }
    }
    // Rows the terminal wrapped go back together, the line breaks the text has stay: a row ended where the text did
    // when the next row's first word would have fit after it. A word too long for a row (a path, a run of CJK) was
    // cut at the edge: it goes back together without a space.
    const unwrap = (rows: Row[]) => {
        const out: string[] = [];
        rows.forEach((r, k) => {
            const prev = rows[k - 1];
            if (prev && prev.cells + 1 + firstWordCells(r.text) > width) {
                const full = prev.cells + cellWidth(graphemes(r.text)[0] ?? '') > width;
                const sep = full && lastWordCells(prev.text) + firstWordCells(r.text) > width - 4 ? '' : ' ';
                out[out.length - 1] += sep + r.text;
            } else out.push(r.text);
        });
        return out;
    };
    const lines = (b: Block) => unwrap(b.rows).join('\n');
    const prose = (b: Block) => b.rows.map(r => r.text.trim()).join(' ');
    const rawText = (): PromptContext | null => {
        const text = screenText(region);
        return text ? { title: '', detail: [], command: null, notes: [], ...(clipped && { clipped }), raw: text } : null;
    };
    if (!blocks.length) return null;
    const context: PromptContext = { title: '', detail: [], command: null, notes: [], ...(clipped && { clipped }) };
    let rest = blocks;
    if (!clipped || (!blocks[0].quoted && !(boxed && blocks[0].indented))) {
        if (blocks[0].quoted) return rawText();
        const head = unwrap(blocks[0].rows);
        // The top of the screen is part of something taller: no title.
        if (clipped) context.detail.push(...head);
        else {
            context.title = head[0];
            context.detail.push(...head.slice(1));
        }
        rest = blocks.slice(1);
    }
    const c = rest.findIndex(b => b.quoted);
    if (c >= 0) {
        context.command = lines(rest[c]);
        for (const b of rest.slice(0, c)) context.detail.push(prose(b));
        for (const b of rest.slice(c + 1)) context.notes.push(prose(b));
    } else if (boxed && rest[0]?.indented) {
        // With the box's top gone, so is where the command began: all of it is the command.
        context.command = clipped ? lines(rest[0]) : rest[0].rows[0].text;
        if (!clipped) context.detail.push(...rest[0].rows.slice(1).map(r => r.text));
        for (const b of rest.slice(1)) context.notes.push(prose(b));
    } else {
        return rawText();
    }
    return context;
}

const BARS = new Set('│┃║');

/**
 * The display column of a vertical divider that most rows cross, such as a side panel's edge (Claude Code's /diff
 * panel). The panel draws its edge down rows left blank too, so a mostly empty screen still counts them; at least two
 * rows need text on both its left and right, so a box's edges and internal scroll bar never count.
 */
export function dividerColumn(lines: string[]): number | null {
    const hits = new Map<number, number>();
    const texted = new Map<number, number>();
    const righted = new Map<number, number>();
    let rows = 0;
    for (const line of lines) {
        if (!/\S/.test(line)) continue;
        rows++;
        let col = 0;
        let text = false;
        const pending: number[] = [];
        for (const ch of graphemes(line)) {
            if (BARS.has(ch)) {
                if (col > 0) {
                    hits.set(col, (hits.get(col) ?? 0) + 1);
                    pending.push(col);
                }
                if (text) texted.set(col, (texted.get(col) ?? 0) + 1);
            } else if (/\S/.test(ch)) {
                text = true;
                for (const pc of pending) righted.set(pc, (righted.get(pc) ?? 0) + 1);
                pending.length = 0;
            }
            col += cellWidth(ch);
        }
    }
    let top: [number, number] | null = null;
    for (const e of hits) {
        if ((texted.get(e[0]) ?? 0) < 2 || (righted.get(e[0]) ?? 0) < 2) continue;
        if (!top || e[1] > top[1] || (e[1] === top[1] && e[0] < top[0])) top = e;
    }
    if (rows < 4 || !top || top[1] * 2 < rows) return null;
    return top[0];
}

/** The part of `line` drawn left of display column `columns`. */
function prefixColumns(line: string, columns: number): string {
    let col = 0;
    let out = '';
    for (const ch of graphemes(line)) {
        col += cellWidth(ch);
        if (col > columns) break;
        out += ch;
    }
    return out;
}
