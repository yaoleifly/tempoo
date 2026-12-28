/**
 * Active work — the part of a compaction summary that must never get lost.
 *
 * Incident (2026-11-29): after one compaction the assistant forgot the task it
 * was in the middle of and simply stopped. The summary had no stable place for
 * "what am I doing right now": the request, the open items and the next step
 * sat in sections 7–9 at the END of a long summary, were optional in practice
 * (nothing checked them), the TodoWrite list lived only in process memory, and
 * the first generation after the compaction was told the summary was
 * "background DATA, not new instructions".
 *
 * The mechanism here, shared byte for byte with server-go/internal/compaction
 * (activework.go; the vectors in testdata/active_work_vectors.json pin both):
 *
 * 1. ensureActiveWork() runs on every summary a compaction produces. It moves
 *    the "## Active work" block to the top and makes every field present,
 *    filling a field the summarizer dropped from, in order: the persisted
 *    active-work.md, the previous summary's block, the todo list, the latest
 *    user message. Open todos the block does not mention are appended to
 *    "Not done"; the previous blocks' hard facts missing from the summary are
 *    appended verbatim, and, when the summarizer wrote no hard facts at all,
 *    those found in the transcript (branches, worktree paths, pane ids, build
 *    numbers, CI run ids, versions, commits).
 * 2. The result is written to ~/.config/alma/threads/<id>/active-work.md, and
 *    the todo list to todos.json beside it on every TodoWrite, so a crash or a
 *    restart loses neither; the next compaction reads both first.
 * 3. The first generation after a compaction gets resumeHint(): the block
 *    again with "继续未完成项，不要重新开始", as an extra text part of the summary
 *    message — a model-only message, never a stored row, so no client can
 *    render it as a bubble.
 */
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';

import { sanitizeThreadId } from './compaction-archive';
import {
    boundFactLines,
    factAtoms,
    factCoveredByAny,
    fitCandidatesToBudget,
    isFinishedFactLine,
    isOpenFactLine,
    isPinnedFact,
    isRetiredInDoneOrTranscript,
    labelOf,
    lineBudgetLen,
    MAX_HARD_FACTS_CHARS,
    MAX_HARD_FACTS_LINES,
    singleLabels,
    stripActiveWorkDone,
    updatesValues,
} from './compaction-checkpoint';

export const ACTIVE_WORK_HEADING = '## Active work';

export type ActiveWorkKey = 'request' | 'done' | 'inProgress' | 'notDone' | 'promises' | 'waiting' | 'next' | 'facts';

/** The fields, in the order they are rendered, with their labels. */
export const ACTIVE_WORK_FIELDS: ReadonlyArray<readonly [ActiveWorkKey, string]> = [
    ['request', 'Original request'],
    ['done', 'Done'],
    ['inProgress', 'In progress'],
    ['notDone', 'Not done (priority order)'],
    ['promises', 'Promised, not yet delivered'],
    ['waiting', 'Waiting on'],
    ['next', 'First next action'],
    ['facts', 'Hard facts (verbatim)'],
];

/** What a field says when no source had anything for it. */
const FALLBACK: Record<ActiveWorkKey, string> = {
    request: 'Not recorded by the summarizer: the latest user message (kept verbatim after this summary) is the current request.',
    done: 'None recorded.',
    inProgress: 'None recorded.',
    notDone: 'Not recorded by the summarizer: re-read the original request and the archive, and check what is still missing before acting.',
    promises: 'None recorded.',
    waiting: 'None recorded.',
    next: 'Re-read the original request, check what is already done, then continue with the first unfinished item. Do not start over.',
    facts: 'None recorded.',
};

export interface ActiveWorkTodo {
    content: string;
    status: string;
}

export interface ActiveWorkSources {
    /** The previous summary (archive block stripped), or null. */
    previous: string | null;
    /** The persisted active-work.md, or null. */
    persisted: string | null;
    /** The transcript the summarizer was given (without the persisted block). */
    formatted: string;
    /** The thread's todo list. */
    todos: ActiveWorkTodo[];
}

type Fields = Partial<Record<ActiveWorkKey, string>>;

interface ParsedBlock {
    fields: Fields;
    /** The text before and after the block. */
    before: string;
    after: string;
}

/** String.prototype.trim (Go: jsonx.TrimJS). */
function trimJS(s: string): string {
    return s.trim();
}

function keyOfLabel(label: string): ActiveWorkKey | null {
    // ASCII-only lowercasing: Go's strings.ToLower folds more than JS would match.
    const l = label.replace(/[A-Z]/g, c => c.toLowerCase());
    if (/not done|unfinished|未完成|pending|todo/.test(l)) return 'notDone';
    if (/in progress|进行中|正在/.test(l)) return 'inProgress';
    if (/promis|承诺/.test(l)) return 'promises';
    if (/waiting|等待|在等/.test(l)) return 'waiting';
    if (/next|下一步/.test(l)) return 'next';
    if (/fact|事实/.test(l)) return 'facts';
    if (/request|诉求|intent/.test(l)) return 'request';
    if (/^done|completed|已完成/.test(l)) return 'done';
    return null;
}

const HEADING_RE = /^#{1,3}[ \t]*[Aa][Cc][Tt][Ii][Vv][Ee][ \t]+[Ww][Oo][Rr][Kk]/;
const END_RE = /^#{1,2}[ \t]/;
const NONE_RE = /^[Nn][Oo][Nn][Ee]\b/;
const FIELD_RE = /^ ?[-*][ \t]+\*\*(.+?)\*\*[ \t]*:?[ \t]*(.*)$/;

function indentOf(line: string): number {
    let n = 0;
    while (n < line.length && (line[n] === ' ' || line[n] === '\t')) n++;
    return n;
}

/** First line as is, the rest dedented by their common indentation, trimmed. */
function fieldValue(first: string, rest: string[]): string {
    let min = -1;
    for (const line of rest) {
        if (trimJS(line) === '') continue;
        const n = indentOf(line);
        if (min < 0 || n < min) min = n;
    }
    const lines = [trimJS(first), ...rest.map(line => (trimJS(line) === '' ? '' : line.slice(Math.max(min, 0)).replace(/[ \t]+$/, '')))];
    return trimJS(lines.join('\n'));
}

/** The Active work block of `text`, or null when it has none. */
export function parseActiveWork(text: string | null | undefined): ParsedBlock | null {
    if (!text) return null;
    const lines = text.split('\n');
    const start = lines.findIndex(line => HEADING_RE.test(line));
    if (start < 0) return null;
    let end = lines.length;
    for (let i = start + 1; i < lines.length; i++) {
        if (END_RE.test(lines[i])) {
            end = i;
            break;
        }
    }
    const fields: Fields = {};
    let key: ActiveWorkKey | null = null;
    let first = '';
    let rest: string[] = [];
    const flush = () => {
        if (key && fields[key] === undefined) {
            const value = fieldValue(first, rest);
            if (value) fields[key] = value;
        }
    };
    for (let i = start + 1; i < end; i++) {
        const m = FIELD_RE.exec(lines[i]);
        const k = m ? keyOfLabel(trimJS(m[1].replace(/:$/, ''))) : null;
        if (m && k) {
            flush();
            key = k;
            first = m[2];
            rest = [];
        } else if (key) {
            rest.push(lines[i]);
        }
    }
    flush();
    return { fields, before: trimJS(lines.slice(0, start).join('\n')), after: trimJS(lines.slice(end).join('\n')) };
}

function renderField(label: string, value: string): string {
    if (!value.includes('\n') && !/^([-*]|[0-9]+\.)[ \t]/.test(value)) return `- **${label}:** ${value}`;
    return `- **${label}:**\n${value
        .split('\n')
        .map(line => (line ? `  ${line}` : line))
        .join('\n')}`;
}

export function renderActiveWork(fields: Fields): string {
    return [ACTIVE_WORK_HEADING, ...ACTIVE_WORK_FIELDS.map(([key, label]) => renderField(label, fields[key] ?? FALLBACK[key]))].join('\n');
}

// ---------------------------------------------------------------------------
// Hard facts
// ---------------------------------------------------------------------------

/**
 * A fact's pattern: group 1 is the value, `label` its kind. ASCII-only classes
 * and no \s, so RE2 (Go) and JS match the same spans.
 */
const FACT_PATTERNS: ReadonlyArray<readonly [RegExp, string]> = [
    [/(?:checkout|switch|worktree add[ -~]{0,200}?) -[bcBC] ([A-Za-z0-9][A-Za-z0-9._/-]{1,80})/g, 'branch'],
    [/(?:Current branch|On branch|[Bb]ranch:)[ \t]+([A-Za-z0-9][A-Za-z0-9._/-]{1,80})/g, 'branch'],
    [
        /((?:~|\/Users\/[A-Za-z0-9._-]+|\/home\/[A-Za-z0-9._-]+|\/Volumes\/[A-Za-z0-9._-]+)(?:\/[A-Za-z0-9._+@-]+)*\/(?:wt|worktrees|\.worktrees)\/[A-Za-z0-9._+@-]+)/g,
        'worktree',
    ],
    [/\b(w[0-9]+:p[0-9A-Za-z]+)\b/g, 'pane'],
    [/\b[Pp]ane(?:[ _-]?[Ii][Dd])?[ \t]*[:=]?[ \t]*(%[0-9]+)/g, 'pane'],
    [/\b(20[0-9]{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])(?:[01][0-9]|2[0-3])[0-5][0-9])\b/g, 'build'],
    [/actions\/runs\/([0-9]{6,})/g, 'CI run'],
    [/\b(?:[Rr]un[ _-]?[Ii][Dd]|CI run)[ \t]*[:=#]?[ \t]*([0-9]{6,})\b/g, 'CI run'],
    [/(?:\b[Tt]ag|\b[Rr]elease[sd]?|\b[Vv]ersion|发版|版本)[ \t:=]*(v?[0-9]+\.[0-9]+\.[0-9]+)\b/g, 'version'],
    [/\b(?:[Cc]ommit(?:ted)?|[Pp]ushed|[Mm]erged|[Cc]herry-picked)[ \t:]+([0-9a-f]{7,40})\b/g, 'commit'],
    [/(?:^|\n)\[[A-Za-z0-9._/-]+ ([0-9a-f]{7,12})\] /g, 'commit'],
];

/** At most this many facts are taken from a transcript (the latest ones). */
const MAX_EXTRACTED_FACTS = 30;

export interface HardFact {
    label: string;
    value: string;
}

/** The hard facts in `text`, oldest first, each once (at its last mention), the latest MAX_EXTRACTED_FACTS. */
export function extractHardFacts(text: string): HardFact[] {
    const seen = new Map<string, { fact: HardFact; at: number; pattern: number }>();
    FACT_PATTERNS.forEach(([re, label], pattern) => {
        re.lastIndex = 0;
        for (let m = re.exec(text); m; m = re.exec(text)) {
            const key = `${label} ${m[1]}`;
            seen.delete(key);
            seen.set(key, { fact: { label, value: m[1] }, at: m.index, pattern });
            if (m[0].length === 0) re.lastIndex++;
        }
    });
    return [...seen.values()]
        .sort((a, b) => a.at - b.at || a.pattern - b.pattern)
        .slice(-MAX_EXTRACTED_FACTS)
        .map(e => e.fact);
}

/** A fact line of a block's "Hard facts" field without its bullet. */
function factLine(line: string): string {
    return trimJS(trimJS(line).replace(/^([-*]|[0-9]+\.)[ \t]+/, ''));
}

/** A fact line reduced to the text to look for. */
function factNeedle(line: string): string {
    let s = factLine(line);
    if (s.length >= 2 && s.startsWith('`') && s.endsWith('`')) s = s.slice(1, -1);
    return trimJS(s);
}

// ---------------------------------------------------------------------------
// ensureActiveWork
// ---------------------------------------------------------------------------

const MAX_REQUEST_CHARS = 600;

function clipChars(s: string, max: number): string {
    const chars = Array.from(s);
    return chars.length > max ? `${chars.slice(0, max).join('')}…` : s;
}

const SENT_AT = '[Message sent-at:';

/**
 * What the user wrote in a message the model was sent: the turn's context (date,
 * mood, memories, rules) stands in front of it and ends at the sent-at line.
 */
export function userWords(text: string): string {
    const at = `\n${text}`.indexOf(`\n${SENT_AT}`);
    if (at < 0) return text;
    const end = text.indexOf('\n', at);
    return end < 0 ? '' : text.slice(end + 1);
}

/** What the user wrote in the transcript's last USER entry. */
function latestUserText(formatted: string): string {
    const entries = formatted.split('\n\n---\n\n');
    for (let i = entries.length - 1; i >= 0; i--) {
        const entry = entries[i];
        if (!entry.startsWith('USER:\n')) continue;
        const body = trimJS(
            userWords(entry.slice('USER:\n'.length))
                .split('\n')
                .filter(line => !line.startsWith(SENT_AT))
                .join('\n')
        );
        // A resume hint or another injected reminder is not what the user said.
        if (body && !body.startsWith('<system-reminder>')) return clipChars(body, MAX_REQUEST_CHARS);
    }
    return '';
}

/** A todo's content as a block field keeps it: trailing blanks of each line and outer whitespace dropped. */
function todoContent(content: string): string {
    return trimJS(
        content
            .split('\n')
            .map(line => (trimJS(line) === '' ? '' : line.replace(/[ \t]+$/, '')))
            .join('\n')
    );
}

/**
 * The text after the block, behind a heading the parser stops at: without
 * one, the next parse would read it as part of the last field.
 */
function restAfterBlock(rest: string): string {
    if (!rest || END_RE.test(rest.split('\n')[0])) return rest;
    const heading = /(?:^|\n)## Conversation Summary/.test(rest) ? '## Notes' : '## Conversation Summary';
    return `${heading}\n\n${rest}`;
}

function todoLine(todo: ActiveWorkTodo): string {
    return `- [todo: ${todo.status}] ${todo.content}`;
}

/**
 * `summary` with a complete Active work block as its first section. Pure:
 * the same summary and sources give the same text in Node and Go, and the
 * result is a fixed point (ensuring it again changes nothing).
 */
export function ensureActiveWork(summary: string, src: ActiveWorkSources): string {
    const own = parseActiveWork(summary);
    const persisted = parseActiveWork(src.persisted);
    const previous = parseActiveWork(src.previous);
    const rest = own ? trimJS([own.before, own.after].filter(Boolean).join('\n\n')) : trimJS(summary);

    const fields: Fields = {};
    for (const [key] of ACTIVE_WORK_FIELDS) {
        const value = own?.fields[key] ?? persisted?.fields[key] ?? previous?.fields[key];
        if (value !== undefined) fields[key] = value;
    }

    const todos = src.todos.map(t => ({ content: todoContent(t.content), status: t.status })).filter(t => t.content !== '');
    const open = todos.filter(t => t.status !== 'completed');
    if (fields.request === undefined) {
        const latest = latestUserText(src.formatted);
        if (latest) fields.request = `(auto-filled: the summarizer left this out) The latest user message:\n> ${latest.split('\n').join('\n> ')}`;
    }
    if (fields.next === undefined) {
        const current = open.find(t => t.status === 'in_progress') ?? open[0];
        if (current) fields.next = `Continue the open todo: ${current.content}`;
    }

    // A field still saying "none" (or its fallback) is replaced, not appended to.
    const blank = (key: ActiveWorkKey) => fields[key] === undefined || fields[key] === FALLBACK[key] || NONE_RE.test(fields[key]!);

    // Every open todo is carried in "Not done", every finished one in "Done".
    const blockText = () => ACTIVE_WORK_FIELDS.map(([key]) => fields[key] ?? '').join('\n');
    const missingOpen = open.filter(t => !blockText().includes(t.content));
    if (missingOpen.length > 0) {
        const lines = missingOpen.map(todoLine).join('\n');
        fields.notDone = blank('notDone') ? lines : `${fields.notDone}\n${lines}`;
    }
    const missingDone = todos.filter(t => t.status === 'completed' && !blockText().includes(t.content));
    if (missingDone.length > 0) {
        const lines = missingDone.map(todoLine).join('\n');
        fields.done = blank('done') ? lines : `${fields.done}\n${lines}`;
    }

    // Hard facts: the previous blocks' fact lines, then the transcript's. The
    // transcript's only when the summarizer wrote none: a summary with its own
    // hard facts has had the left-out identifiers audited (compaction-gaps.ts),
    // and appending every one the pattern finds brings back retired builds,
    // versions and panes by the dozen (postmortem/358). Finished/retired lines
    // are never resurrected, near-duplicates are skipped, and the field stays
    // bounded by MAX_HARD_FACTS_LINES / MAX_HARD_FACTS_CHARS (Discord: iamguantik).
    const openWorkText = ACTIVE_WORK_FIELDS.filter(([key]) => key !== 'done' && key !== 'facts')
        .map(([key]) => fields[key] ?? '')
        .join('\n');
    const doneLines =
        fields.done && fields.done !== FALLBACK.done && !NONE_RE.test(fields.done)
            ? fields.done
                  .split('\n')
                  .map(trimJS)
                  .filter(l => l !== '' && !NONE_RE.test(l))
            : [];
    // When the summarizer omitted Hard facts and we inherited them from
    // persisted/previous, drop lines that are already finished or newly retired
    // (unless still referenced by open work).
    if (own?.fields.facts === undefined && fields.facts && !blank('facts')) {
        const filtered = fields.facts
            .split('\n')
            .filter(l => trimJS(l) !== '')
            .filter(l => !isFinishedFactLine(l) && !isRetiredInDoneOrTranscript(l, doneLines, openWorkText, src.formatted));
        fields.facts = filtered.length > 0 ? filtered.join('\n') : undefined;
    }

    const existingFacts: string[] = [];
    if (!blank('facts') && fields.facts) {
        const rawLines = fields.facts.split('\n').filter(l => trimJS(l) !== '');
        const bounded = boundFactLines(rawLines, openWorkText, MAX_HARD_FACTS_LINES, MAX_HARD_FACTS_CHARS);
        existingFacts.push(...bounded);
        if (bounded.length !== rawLines.length || bounded.some((l, i) => l !== rawLines[i])) {
            fields.facts = bounded.join('\n');
        }
    }

    const candidates: { needle: string; line: string }[] = [];
    const priorFacts = [persisted?.fields.facts, previous?.fields.facts].filter((v): v is string => typeof v === 'string');
    for (const value of priorFacts) {
        for (const line of value.split('\n')) {
            const needle = factNeedle(line);
            if (needle && !NONE_RE.test(needle)) candidates.push({ needle, line: factLine(line) });
        }
    }
    const ownFacts = own?.fields.facts;
    // A prior line was updated when a line of the summary's own facts under the
    // same label has an identifier it lacks (a new value: finalizeSummary's
    // rule); a rewrite that only lost identifiers does not replace it. Multi-line
    // consolidation (2+ prior lines -> 1 new line with a brand-new matching-shape
    // identifier) supersedes non-open stale lines instead of locking the label.
    const ownLines = (ownFacts ?? '').split('\n');
    const single = singleLabels(ownLines);
    const priorSingle = singleLabels(candidates.map(c => c.line));
    const ownByLabel = new Map<string, string[]>();
    const ownLinesByLabel = new Map<string, string[]>();
    for (const line of ownLines) {
        const label = labelOf(line);
        if (!label) continue;
        if (single.has(label)) ownByLabel.set(label, factAtoms(factNeedle(line)));
        let list = ownLinesByLabel.get(label);
        if (!list) {
            list = [];
            ownLinesByLabel.set(label, list);
        }
        list.push(line);
    }
    const priorAtomsByLabel = new Map<string, Set<string>>();
    for (const c of candidates) {
        const label = labelOf(c.line);
        if (!label) continue;
        let set = priorAtomsByLabel.get(label);
        if (!set) {
            set = new Set();
            priorAtomsByLabel.set(label, set);
        }
        for (const a of factAtoms(c.needle)) set.add(a);
    }
    const consolidatedByLabel = new Map<string, string[]>();
    for (const [label, lines] of ownLinesByLabel) {
        if (priorSingle.has(label)) continue;
        const priorSet = priorAtomsByLabel.get(label);
        if (!priorSet) continue;
        let brandNew: string[] | null = null;
        let valid = true;
        for (const curLine of lines) {
            const curAtoms = factAtoms(factNeedle(curLine));
            if (curAtoms.some(a => !priorSet.has(a))) {
                if (brandNew) {
                    valid = false;
                    break;
                }
                brandNew = curAtoms;
            } else if (!isOpenFactLine(curLine)) {
                valid = false;
                break;
            }
        }
        if (valid && brandNew) consolidatedByLabel.set(label, brandNew);
    }
    // ...and only with a newer value of the shape of each one it lost
    // (updatesValues): another worktree under "Worktrees:" is not an update.
    const updated = (line: string, needle: string) => {
        const label = labelOf(line);
        if (!label) return false;
        const oldAtoms = factAtoms(needle);
        if (!oldAtoms.length) return false;
        if (priorSingle.has(label)) {
            const ownAtoms = ownByLabel.get(label);
            if (!ownAtoms) return false;
            return ownAtoms.some(a => !needle.includes(a)) && updatesValues(oldAtoms, ownAtoms);
        }
        if (isOpenFactLine(line)) return false;
        const consolidated = consolidatedByLabel.get(label);
        return Boolean(consolidated && updatesValues(oldAtoms, consolidated));
    };
    const summarizerLeftFactsOut = ownFacts === undefined || ownFacts === FALLBACK.facts || NONE_RE.test(ownFacts);
    const extracted = summarizerLeftFactsOut ? [...extractHardFacts(stripActiveWorkDone(src.previous ?? '')), ...extractHardFacts(src.formatted)] : [];
    const liveSummary = `${openWorkText}\n${existingFacts.join('\n')}`;
    const candidateLines: string[] = [];
    const seen = new Set<string>();
    const present = (needle: string) => blockText().includes(needle) || rest.includes(needle) || candidateLines.some(line => line.includes(needle));
    for (const { needle, line } of candidates) {
        if (seen.has(needle)) continue;
        seen.add(needle);
        if (present(needle)) continue;
        if (isFinishedFactLine(line)) continue;
        if (isRetiredInDoneOrTranscript(line, doneLines, liveSummary, src.formatted)) continue;
        if (updated(line, needle)) continue;
        const atoms = factAtoms(needle);
        if (atoms.length > 0 && atoms.every(present)) continue;
        const asBullet = `- ${line}`;
        if (factCoveredByAny(asBullet, existingFacts) || factCoveredByAny(asBullet, candidateLines)) continue;
        candidateLines.push(asBullet);
    }
    for (const fact of extracted) {
        if (seen.has(fact.value)) continue;
        seen.add(fact.value);
        if (!present(fact.value)) candidateLines.push(`- \`${fact.label} ${fact.value}\``);
    }
    let existingChars = 0;
    for (const l of existingFacts) existingChars += lineBudgetLen(l);
    const tiers = candidateLines.map(l => (isPinnedFact(l, openWorkText) ? 2 : 1));
    const appended = fitCandidatesToBudget(existingFacts.length, existingChars, candidateLines, tiers, MAX_HARD_FACTS_LINES, MAX_HARD_FACTS_CHARS);
    if (appended.length > 0) {
        const lines = appended.join('\n');
        fields.facts = blank('facts') ? lines : `${fields.facts}\n${lines}`;
    }

    const block = renderActiveWork(fields);
    const after = restAfterBlock(rest);
    return after ? `${block}\n\n${after}` : block;
}

/** The rendered Active work block of a summary, or '' when it has none. */
export function activeWorkBlockOf(summary: string | null | undefined): string {
    const parsed = parseActiveWork(summary);
    return parsed ? renderActiveWork(parsed.fields) : '';
}

/**
 * The internal hint the first generation after a compaction reads: the block
 * again, and the order to go on with it. Model-only text (an extra part of the
 * summary message, or the mid-turn continuation reminder); never a stored row.
 */
export function resumeHint(block: string, latestObjective?: string | null): string {
    const objective = latestObjective ? `\n\nLatest user message:\n${latestObjective}` : '';
    const state = block
        ? `Context was just compacted. This is the state of YOUR OWN work in progress, carried over from before the compaction:\n\n${block}\n\n`
        : `Context was just compacted. The summary above is the state of YOUR OWN work in progress.\n\n`;
    return (
        `<system-reminder>\n` +
        state +
        `继续未完成项，不要重新开始。Continue the unfinished items from "First next action" on; do not start over, do not redo what is Done, do not stop early, and keep every promise listed. Only the latest user message can change course — if it asks for something else, follow it.` +
        `${objective}\n` +
        `</system-reminder>`
    );
}

// ---------------------------------------------------------------------------
// Persistence: ~/.config/alma/threads/<id>/{active-work.md,todos.json}
// ---------------------------------------------------------------------------

/** ~/.config/alma/threads/<id>: beside compaction-archive/, named the same way (Go: compaction.ThreadStateDir). */
export function threadStateDir(threadId: string): string {
    return path.join(os.homedir(), '.config', 'alma', 'threads', sanitizeThreadId(threadId));
}

export const ACTIVE_WORK_FILE = 'active-work.md';
export const TODOS_FILE = 'todos.json';

function writeAtomic(file: string, data: string): void {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    const tmp = `${file}.${process.pid}.tmp`;
    fs.writeFileSync(tmp, data);
    fs.renameSync(tmp, file);
}

/** The persisted active-work.md of a thread, or null. */
export function readActiveWorkFile(threadId: string | undefined): string | null {
    if (!threadId) return null;
    try {
        return fs.readFileSync(path.join(threadStateDir(threadId), ACTIVE_WORK_FILE), 'utf8');
    } catch {
        return null;
    }
}

export function activeWorkFileText(threadId: string, block: string): string {
    return `<!-- Alma: the active work of thread ${threadId}, rewritten at every compaction and read first by the next one. -->\n${block}\n`;
}

/** Writes a summary's block to active-work.md (best-effort). */
export function writeActiveWorkFile(threadId: string | undefined, summary: string): void {
    if (!threadId) return;
    const block = activeWorkBlockOf(summary);
    if (!block) return;
    try {
        writeAtomic(path.join(threadStateDir(threadId), ACTIVE_WORK_FILE), activeWorkFileText(threadId, block));
    } catch (error) {
        console.warn('[ActiveWork] Could not write active-work.md:', error instanceof Error ? error.message : error);
    }
}

/** The persisted todo list of a thread (content and status only), or []. */
export function readTodosFile(threadId: string | undefined): ActiveWorkTodo[] {
    if (!threadId) return [];
    try {
        const list = JSON.parse(fs.readFileSync(path.join(threadStateDir(threadId), TODOS_FILE), 'utf8'));
        if (!Array.isArray(list)) return [];
        return list
            .filter(t => t && typeof t === 'object' && typeof t.content === 'string')
            .map(t => ({ content: t.content as string, status: typeof t.status === 'string' ? (t.status as string) : 'pending' }));
    } catch {
        return [];
    }
}

/** Persists a thread's todo list (best-effort). */
export function writeTodosFile(threadId: string | null | undefined, todos: unknown[]): void {
    if (!threadId) return;
    try {
        writeAtomic(path.join(threadStateDir(threadId), TODOS_FILE), `${JSON.stringify(todos, null, 2)}\n`);
    } catch (error) {
        console.warn('[ActiveWork] Could not write todos.json:', error instanceof Error ? error.message : error);
    }
}

/**
 * The persisted active work, as the summarizer reads it ahead of the
 * transcript: the block saved at the last compaction and the todo list.
 * '' when there is neither.
 */
export function persistedActiveWorkPrompt(persisted: string | null, todos: ActiveWorkTodo[]): string {
    const block = activeWorkBlockOf(persisted);
    const list = todos.filter(t => trimJS(t.content) !== '');
    if (!block && list.length === 0) return '';
    const parts: string[] = [];
    if (block) parts.push(block);
    if (list.length > 0) parts.push(`Todo list (TodoWrite):\n${list.map(todoLine).join('\n')}`);
    return (
        `<persisted-active-work>\n` +
        `Saved on disk before this transcript (the last compaction's Active work and the thread's todo list). Carry every open item, promise and hard fact forward unless the transcript shows it was finished or cancelled.\n\n` +
        `${parts.join('\n\n')}\n` +
        `</persisted-active-work>`
    );
}

/** Everything a compaction of `threadId` reads from disk. */
export function loadActiveWorkState(threadId: string | undefined): { persisted: string | null; todos: ActiveWorkTodo[] } {
    return { persisted: readActiveWorkFile(threadId), todos: readTodosFile(threadId) };
}
