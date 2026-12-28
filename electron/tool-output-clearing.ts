/**
 * Old tool outputs cleared at compaction (Discord: kenton).
 *
 * In a tool-heavy turn the context fills with tool outputs: hundreds of small
 * ones, none big enough for the overflow file, add up. A compaction kept its
 * recent tail verbatim, outputs and all, so the context was back near the
 * threshold a few steps later. Now a compaction also clears the outputs in
 * the kept tail that are older than the newest few (KEEP_LAST_RESULTS, and up
 * to `protectTokens` of them): each becomes a one-line note, and the full
 * output goes into this compaction's archive, which the summary lists.
 *
 * What is cleared is one boundary, the tool call id of the newest cleared
 * output: every clearable output up to it, in thread order, reads as the
 * note. The boundary is kept on the turn's user row (metadata
 * `toolOutputsClearedThrough`), so every later request (buildEffectiveMessages,
 * and its Go port) sends the same notes and the prompt cache holds until the
 * next compaction moves it.
 *
 * Mirrored in server-go/internal/compaction/toolclear.go.
 */
import type { ModelMessage, UIMessage } from 'ai';
import { estimateTokensFromText, sanitizeStringForTokenEstimate, stringifyWithBinaryPlaceholders } from './token-counter';

export const TOOL_OUTPUTS_CLEARED_KEY = 'toolOutputsClearedThrough';

/** An output shorter than this stays: its note would save next to nothing. */
export const CLEAR_MIN_CHARS = 600;
/** The newest outputs always stay whole, however big. */
export const KEEP_LAST_RESULTS = 3;
/** Clearing that saves less than this is not worth moving the boundary (and the prompt cache) for. */
export const MIN_SAVED_TOKENS = 8_000;
/** At most this much of the newest tool output stays whole. */
export const MAX_PROTECT_TOKENS = 40_000;

const NOTE_PREFIX = '[Output cleared to save context:';

export function clearedToolOutputNote(chars: number, toolCallId: string): string {
    return `${NOTE_PREFIX} ${chars} chars. The compaction archives listed in the summary keep it in full; grep them for ${toolCallId}. Run the tool again for a current result.]`;
}

/** How much of the context window the newest tool outputs may keep whole. */
export function toolOutputProtectTokens(targetTokenLimit: number | undefined): number {
    // No budget: nothing to make room for, nothing is cleared.
    if (!targetTokenLimit || !(targetTokenLimit > 0)) return Infinity;
    return Math.max(1, Math.min(MAX_PROTECT_TOKENS, Math.floor(targetTokenLimit * 0.25)));
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function hasMedia(output: any): boolean {
    if (!output || typeof output !== 'object' || Array.isArray(output)) return false;
    if (typeof output.image_base64 === 'string') return true;
    if (typeof output.image_cache_file === 'string' && output.image_cache_file.length > 0) return true;
    const items = output.type === 'content' && Array.isArray(output.value) ? output.value : Array.isArray(output.content) ? output.content : null;
    if (!items) return false;
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    return items.some((item: any) => !item || typeof item !== 'object' || item.type !== 'text');
}

/** The size of a stored output, in UTF-16 units: a string's length, else its JSON's. */
function outputChars(output: unknown): number {
    if (typeof output === 'string') return output.length;
    if (output === undefined) return 0;
    const json = JSON.stringify(output);
    return typeof json === 'string' ? json.length : 0;
}

/** The size of a UI tool part's output when the part may be cleared, else null. */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function clearableUIToolOutput(part: any): { toolCallId: string; chars: number } | null {
    if (!part || typeof part !== 'object') return null;
    const type = part.type;
    if (typeof type !== 'string' || !(type.startsWith('tool-') || type === 'dynamic-tool')) return null;
    if (part.state !== 'output-available' || typeof part.toolCallId !== 'string' || !part.toolCallId) return null;
    if (hasMedia(part.output)) return null;
    const chars = outputChars(part.output);
    return chars >= CLEAR_MIN_CHARS ? { toolCallId: part.toolCallId, chars } : null;
}

/** The same for a model message's tool-result part. */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
function clearableModelToolResult(part: any): { toolCallId: string; chars: number } | null {
    if (!part || typeof part !== 'object' || part.type !== 'tool-result' || typeof part.toolCallId !== 'string' || !part.toolCallId) return null;
    const output = part.output ?? part.result;
    if (hasMedia(output)) return null;
    const value = output && typeof output === 'object' && !Array.isArray(output) && 'value' in output && Object.keys(output).length <= 3 ? output.value : output;
    const chars = outputChars(value);
    return chars >= CLEAR_MIN_CHARS ? { toolCallId: part.toolCallId, chars } : null;
}

interface Entry {
    toolCallId: string;
    tokens: number;
    /** Set when the output may be cleared. */
    chars: number | null;
}

/**
 * The boundary for these tool outputs (oldest first): the newest clearable one
 * older than the protected newest ones, or null when clearing would not save
 * MIN_SAVED_TOKENS.
 */
export function planToolOutputClearing(entries: Entry[], protectTokens: number): { through: string; cleared: Set<string>; savedTokens: number } | null {
    let kept = 0;
    let keptTokens = 0;
    let boundary = -1;
    for (let i = entries.length - 1; i >= 0; i--) {
        const e = entries[i];
        if (kept < KEEP_LAST_RESULTS || keptTokens + e.tokens <= protectTokens) {
            kept++;
            keptTokens += e.tokens;
            continue;
        }
        boundary = i;
        break;
    }
    if (boundary < 0) return null;
    let through: string | null = null;
    const cleared = new Set<string>();
    let savedTokens = 0;
    for (let i = boundary; i >= 0; i--) {
        const e = entries[i];
        if (e.chars === null) continue;
        through ??= e.toolCallId;
        cleared.add(e.toolCallId);
        savedTokens += Math.max(0, e.tokens - 60);
    }
    if (!through || savedTokens < MIN_SAVED_TOKENS) return null;
    return { through, cleared, savedTokens };
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function uiOutputTokens(part: any): number {
    const o = part.output;
    return estimateTokensFromText(typeof o === 'string' ? sanitizeStringForTokenEstimate(o) : (stringifyWithBinaryPlaceholders(o ?? '') ?? ''));
}

export interface ToolOutputClearing<M> {
    messages: M[];
    /** The boundary to persist, or null when nothing was cleared. */
    through: string | null;
    /** The cleared outputs in full, for the compaction archive. */
    originals: M[];
    savedTokens: number;
}

/** Plan and apply the clearing on a kept tail of UI messages. */
export function clearOldUIToolOutputs(messages: UIMessage[], protectTokens: number): ToolOutputClearing<UIMessage> {
    const entries: Entry[] = [];
    for (const m of messages) {
        for (const part of m.parts || []) {
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const p = part as any;
            if (typeof p?.type !== 'string' || !(p.type.startsWith('tool-') || p.type === 'dynamic-tool')) continue;
            if (p.state !== 'output-available' || typeof p.toolCallId !== 'string') continue;
            entries.push({ toolCallId: p.toolCallId, tokens: uiOutputTokens(p), chars: clearableUIToolOutput(p)?.chars ?? null });
        }
    }
    const plan = planToolOutputClearing(entries, protectTokens);
    if (!plan) return { messages, through: null, originals: [], savedTokens: 0 };
    const originals: UIMessage[] = [];
    const out = messages.map(m => {
        const kept: UIMessage['parts'] = [];
        let changed = false;
        const parts = (m.parts || []).map(part => {
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const p = part as any;
            const c = plan.cleared.has(p?.toolCallId) ? clearableUIToolOutput(p) : null;
            if (!c) return part;
            changed = true;
            kept.push(part);
            return { ...p, output: clearedToolOutputNote(c.chars, c.toolCallId) };
        });
        if (!changed) return m;
        originals.push({ ...m, parts: kept });
        return { ...m, parts } as UIMessage;
    });
    return { messages: out, through: plan.through, originals, savedTokens: plan.savedTokens };
}

/** Plan and apply the clearing on a kept tail of model messages (a compaction inside a running turn). */
export function clearOldModelToolOutputs(messages: ModelMessage[], protectTokens: number): ToolOutputClearing<ModelMessage> {
    const entries: Entry[] = [];
    for (const m of messages) {
        if (m.role !== 'tool' || !Array.isArray(m.content)) continue;
        for (const part of m.content) {
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const p = part as any;
            if (p?.type !== 'tool-result' || typeof p.toolCallId !== 'string') continue;
            const output = p.output ?? p.result;
            const text = typeof output === 'string' ? sanitizeStringForTokenEstimate(output) : (stringifyWithBinaryPlaceholders(output ?? '') ?? '');
            entries.push({ toolCallId: p.toolCallId, tokens: estimateTokensFromText(text), chars: clearableModelToolResult(p)?.chars ?? null });
        }
    }
    const plan = planToolOutputClearing(entries, protectTokens);
    if (!plan) return { messages, through: null, originals: [], savedTokens: 0 };
    const originals: ModelMessage[] = [];
    const out = messages.map(m => {
        if (m.role !== 'tool' || !Array.isArray(m.content)) return m;
        const kept: typeof m.content = [];
        let changed = false;
        const content = m.content.map(part => {
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const p = part as any;
            const c = plan.cleared.has(p?.toolCallId) ? clearableModelToolResult(p) : null;
            if (!c) return part;
            changed = true;
            kept.push(part);
            const note = { type: 'text', value: clearedToolOutputNote(c.chars, c.toolCallId) };
            // eslint-disable-next-line @typescript-eslint/no-unused-vars
            const { result: _result, ...rest } = p;
            return { ...rest, output: note };
        });
        if (!changed) return m;
        originals.push({ ...m, content: kept } as ModelMessage);
        return { ...m, content } as ModelMessage;
    });
    return { messages: out, through: plan.through, originals, savedTokens: plan.savedTokens };
}

/** The marks already logged as missing. */
const lostMarks = new Set<string>();

/**
 * The boundary in force: the newest mark the rows carry whose call is still in
 * the messages (null without one). The newest one alone isn't enough: an edited
 * thread, or a provider that names two calls alike, can leave it without its
 * call, and then every output it cleared was sent whole again (GitHub #670).
 * Mirrored in server-go/internal/compaction (ClearingMarks).
 */
export function clearingMark(messages: UIMessage[], metadata: Array<Record<string, unknown> | null | undefined>): string | null {
    const marks: string[] = [];
    let folded = false; // a compaction followed the newest mark, so it may have folded the call into its summary
    for (const m of metadata) {
        if (m?.isCompactionIndicator === true) folded = true;
        const mark = m?.[TOOL_OUTPUTS_CLEARED_KEY];
        if (typeof mark !== 'string' || !mark) continue;
        marks.push(mark);
        folded = false;
    }
    if (marks.length === 0) return null;
    const here = new Set(messages.flatMap(m => (m.parts || []).map(p => (p as { toolCallId?: unknown } | null)?.toolCallId)));
    const newest = marks[marks.length - 1];
    const through = marks.reverse().find(m => here.has(m)) ?? null;
    if (through !== newest && !folded && !lostMarks.has(newest)) {
        lostMarks.add(newest);
        console.warn(`[ToolOutputClearing] The boundary "${newest}" names no tool call of its thread; using "${through ?? ''}"`);
    }
    return through;
}

/**
 * Apply a persisted boundary to an effective message list: every clearable
 * output up to and including the part of `through`, in order, reads as the
 * note. Nothing
 * changes when `through` is not in the list (a branch without it, or folded
 * into a summary since).
 */
export function applyToolOutputsCleared(messages: UIMessage[], through: string | null | undefined): UIMessage[] {
    if (!through) return messages;
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    if (!messages.some(m => (m.parts || []).some((p: any) => p?.toolCallId === through))) return messages;
    let done = false;
    return messages.map(m => {
        if (done) return m;
        let changed = false;
        const parts = (m.parts || []).map(part => {
            if (done) return part;
            // eslint-disable-next-line @typescript-eslint/no-explicit-any
            const p = part as any;
            if (p?.toolCallId === through) done = true;
            const c = clearableUIToolOutput(p);
            if (!c) return part;
            changed = true;
            return { ...p, output: clearedToolOutputNote(c.chars, c.toolCallId) };
        });
        return changed ? ({ ...m, parts } as UIMessage) : m;
    });
}
