/**
 * Builds the short single-line preview for background/mobile reply
 * notifications.
 *
 * Kept strictly in sync with `server-go/internal/server/push.go` and
 * `desktop-native/internal/app/qw_nt_triggers.go`:
 *  - Model-authored `<alma_notification>` overview wins when non-empty.
 *  - Fallback takes only text from the final reply phase (after the last tool
 *    call, or the `tool-AttemptCompletion` result) so pre-tool narration is
 *    never pushed, and tool-calls-only turns produce no fallback preview.
 *  - Inline line-leading `<think>` / `<thinking>` / `<thought>` blocks (outside
 *    fenced code blocks) and Christmas markers are stripped before taking the
 *    first paragraph.
 *  - Clamped to 110 UTF-16 code units without splitting surrogate pairs.
 */

export const REPLY_PREVIEW_MAX_UTF16 = 110;

const XMAS_MARKER_RE = /<span\s+christmas\s*\/?>(?:\s*<\/span>)?|<!?--\s*christmas\s*-->/gi;

const THINK_TAGS: ReadonlyArray<readonly [open: string, close: string]> = [
    ['<thinking>', '</thinking>'],
    ['<think>', '</think>'],
    ['<thought>', '</thought>'],
];

function stripChristmasMarker(text: string): string {
    if (!text.includes('hristmas') && !text.includes('HRISTMAS')) return text;
    return text.replace(XMAS_MARKER_RE, '');
}

function matchFenceOpen(line: string): { ch: string; len: number } | null {
    let i = 0;
    while (i < line.length && i < 3 && line[i] === ' ') i++;
    const ch = line[i];
    if (ch !== '`' && ch !== '~') return null;
    let j = i;
    while (j < line.length && line[j] === ch) j++;
    const len = j - i;
    if (len < 3) return null;
    // CommonMark: backtick fence info strings cannot contain backticks.
    if (ch === '`' && line.slice(j).includes('`')) return null;
    return { ch, len };
}

function matchFenceClose(line: string, fenceChar: string, fenceLen: number): boolean {
    let i = 0;
    while (i < line.length && i < 3 && line[i] === ' ') i++;
    if (line[i] !== fenceChar) return false;
    let j = i;
    while (j < line.length && line[j] === fenceChar) j++;
    if (j - i < fenceLen) return false;
    for (let k = j; k < line.length; k++) {
        if (line[k] !== ' ' && line[k] !== '\t') return false;
    }
    return true;
}

function hasASCIIFoldPrefixAt(text: string, idx: number, lowerPrefix: string): boolean {
    if (idx + lowerPrefix.length > text.length) return false;
    for (let k = 0; k < lowerPrefix.length; k++) {
        let c = text.charCodeAt(idx + k);
        if (c >= 65 && c <= 90) c += 32;
        if (c !== lowerPrefix.charCodeAt(k)) return false;
    }
    return true;
}

function indexOfASCIIFold(text: string, lowerNeedle: string, from: number): number {
    const limit = text.length - lowerNeedle.length;
    const first = lowerNeedle.charCodeAt(0);
    for (let i = from; i <= limit; i++) {
        let c = text.charCodeAt(i);
        if (c >= 65 && c <= 90) c += 32;
        if (c === first && hasASCIIFoldPrefixAt(text, i, lowerNeedle)) return i;
    }
    return -1;
}

function matchThinkOpenAt(text: string, idx: number): readonly [open: string, close: string] | null {
    for (const pair of THINK_TAGS) {
        if (hasASCIIFoldPrefixAt(text, idx, pair[0])) return pair;
    }
    return null;
}

/**
 * Strip line-leading `<think>…</think>`, `<thinking>…</thinking>`, and
 * `<thought>…</thought>` blocks (case-insensitive) outside Markdown fenced code
 * blocks. Inline mentions inside prose (e.g. ``Use `<think>` tags``) and code
 * examples inside fences stay untouched. An unclosed block at line start runs
 * to the end of the text part.
 */
export function stripInlineThinkTags(text: string): string {
    if (!text) return '';
    if (indexOfASCIIFold(text, '<think', 0) === -1 && indexOfASCIIFold(text, '<thought', 0) === -1) return text;

    let out = '';
    let i = 0;
    const n = text.length;
    let fenceChar = '';
    let fenceLen = 0;

    while (i < n) {
        const nl = text.indexOf('\n', i);
        const lineEnd = nl === -1 ? n : nl + 1;
        let lineNoNlEnd = nl === -1 ? n : nl;
        if (lineNoNlEnd > i && text[lineNoNlEnd - 1] === '\r') lineNoNlEnd--;
        const lineNoNl = text.slice(i, lineNoNlEnd);

        if (!fenceChar) {
            const open = matchFenceOpen(lineNoNl);
            if (open) {
                fenceChar = open.ch;
                fenceLen = open.len;
                out += text.slice(i, lineEnd);
                i = lineEnd;
                continue;
            }
        } else {
            if (matchFenceClose(lineNoNl, fenceChar, fenceLen)) {
                fenceChar = '';
                fenceLen = 0;
            }
            out += text.slice(i, lineEnd);
            i = lineEnd;
            continue;
        }

        let p = i;
        while (p < lineNoNlEnd && (text[p] === ' ' || text[p] === '\t')) p++;
        const tag = matchThinkOpenAt(text, p);
        if (tag) {
            const closeIdx = indexOfASCIIFold(text, tag[1], p + tag[0].length);
            if (closeIdx === -1) break;
            let after = closeIdx + tag[1].length;
            let ws = after;
            while (ws < n && (text[ws] === ' ' || text[ws] === '\t')) ws++;
            if (ws < n && (text[ws] === '\r' || text[ws] === '\n')) {
                after = ws;
                while (after < n && (text[after] === '\r' || text[after] === '\n')) after++;
            }
            i = after;
            continue;
        }

        out += text.slice(i, lineEnd);
        i = lineEnd;
    }

    return out;
}

function attemptCompletionResult(part: Record<string, unknown>): string {
    const output = part.output as Record<string, unknown> | undefined;
    if (typeof output?.result === 'string' && output.result.trim()) return output.result;
    const input = part.input as Record<string, unknown> | undefined;
    if (typeof input?.result === 'string' && input.result.trim()) return input.result;
    return '';
}

function cleanReplySegment(raw: string): string {
    return stripInlineThinkTags(stripChristmasMarker(raw));
}

/**
 * Extract the text from the final reply phase of an assistant message's parts:
 * drops any text emitted before the last tool call, uses `tool-AttemptCompletion`
 * result when present and ignores native `reasoning` parts. A turn that ends on
 * a tool call (a card drawn, a file sent) gives the last text before it; one
 * without text gives `""`.
 */
export function extractFinalReplyNotificationText(parts: unknown): string {
    if (!Array.isArray(parts)) return '';
    let texts: string[] = [];
    let last: string[] = [];
    const next = (t: string[]) => {
        if (texts.length) last = texts;
        texts = t;
    };

    for (const part of parts) {
        if (!part || typeof part !== 'object') continue;
        const candidate = part as Record<string, unknown>;
        const type = candidate.type;
        if (typeof type !== 'string') continue;

        if (type === 'text') {
            if (typeof candidate.text === 'string') {
                const cleaned = cleanReplySegment(candidate.text);
                if (cleaned.trim()) texts.push(cleaned);
            }
        } else if (type === 'tool-AttemptCompletion') {
            const result = attemptCompletionResult(candidate);
            const cleaned = result ? cleanReplySegment(result) : '';
            next(cleaned.trim() ? [cleaned] : []);
        } else if (type === 'dynamic-tool' || type.startsWith('tool-')) {
            next([]);
        }
    }

    return (texts.length ? texts : last).join('\n').trim();
}

/** Clamp to 110 UTF-16 code units, dropping a trailing lone high surrogate. */
export function clampReplyPreview(s: string): string {
    if (s.length <= REPLY_PREVIEW_MAX_UTF16) return s;
    let end = REPLY_PREVIEW_MAX_UTF16;
    const last = s.charCodeAt(end - 1);
    if (last >= 0xd800 && last < 0xdc00) end -= 1;
    return s.slice(0, end).trimEnd() + '…';
}

/**
 * Build the notification preview body: prefer `overview` (`<alma_notification>`),
 * else take the first paragraph of the final reply phase text, collapse
 * whitespace, and clamp to 110 UTF-16 code units.
 */
export function buildReplyNotificationPreview(parts: unknown, overview?: string): string {
    const overviewText = overview?.replace(/\s+/g, ' ').trim();
    if (overviewText) return clampReplyPreview(overviewText);

    const finalText = extractFinalReplyNotificationText(parts);
    if (!finalText) return '';

    const firstParagraph = (finalText.split(/\n\s*\n/, 1)[0] ?? '').replace(/\s+/g, ' ').trim();
    if (!firstParagraph) return '';
    return clampReplyPreview(firstParagraph);
}
