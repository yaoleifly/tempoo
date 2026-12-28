import { joinReplyParts, ReplyPart } from './silent-reply';

export interface BridgeDeltaPart {
    type?: string;
    text?: string;
    toolName?: string;
    toolInvocation?: { toolName?: string };
    parentToolCallId?: string;
}

export interface BridgeMessageDelta {
    type?: string;
    partType?: string;
    text?: string;
    textDelta?: string;
    part?: BridgeDeltaPart;
}

export function isBridgeRecord(value: unknown): value is Record<string, unknown> {
    return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/** Decode delivery fields without coercing malformed text into chat output. */
export function toBridgeMessageDelta(value: unknown): BridgeMessageDelta | null {
    if (!isBridgeRecord(value)) return null;
    const part = isBridgeRecord(value.part) ? value.part : undefined;
    const toolInvocation = part && isBridgeRecord(part.toolInvocation) ? part.toolInvocation : undefined;
    return {
        type: typeof value.type === 'string' ? value.type : undefined,
        partType: typeof value.partType === 'string' ? value.partType : undefined,
        text: typeof value.text === 'string' ? value.text : undefined,
        textDelta: typeof value.textDelta === 'string' ? value.textDelta : undefined,
        part: part
            ? {
                  type: typeof part.type === 'string' ? part.type : undefined,
                  text: typeof part.text === 'string' ? part.text : undefined,
                  toolName: typeof part.toolName === 'string' ? part.toolName : undefined,
                  toolInvocation: toolInvocation ? { toolName: typeof toolInvocation.toolName === 'string' ? toolInvocation.toolName : undefined } : undefined,
                  parentToolCallId: typeof part.parentToolCallId === 'string' && part.parentToolCallId ? part.parentToolCallId : undefined,
              }
            : undefined,
    };
}

/**
 * One short line for posting a generation error into a chat. The raw error can
 * carry stacks and request dumps; a chat only needs the first line.
 */
export function summarizeBridgeError(raw: string | undefined, max = 300): string {
    const firstLine = (raw || '').split('\n').find(l => l.trim()) || '';
    const cleaned = firstLine
        .trim()
        .replace(/^(Error:\s*)+/i, '')
        .trim();
    if (!cleaned) return 'Generation failed';
    return cleaned.length > max ? `${cleaned.slice(0, max)}…` : cleaned;
}

/**
 * A bot's reply is the assistant's whole text. A turn's first row reaches the
 * bridge as a full frame (message_added) that already carries the first text
 * chunk — the server diffs every later delta against that row, so the deltas
 * never repeat it. A reply built from deltas alone lost its opening words
 * ("Short answer" → "answer"). `countedText` is, per assistant message, the
 * text already counted into `accumulatedText`, so a frame repeated for a
 * message (a retry or a continuation re-announcing it) adds only what is new.
 */
export interface BridgeReplyText {
    accumulatedText: string;
    countedText?: Map<string, string>;
    /** The part of `accumulatedText` being written. */
    part?: ReplyPart;
}

function isReplyTextPartType(type: string | undefined): boolean {
    return type === 'text' || type === 'output_text';
}

/** The reply text one delta carries ('' when it carries none). */
export function bridgeDeltaText(delta: BridgeMessageDelta): string {
    if (delta.type === 'text_append' && isReplyTextPartType(delta.partType)) return delta.text ?? '';
    if (delta.type === 'text-delta') return delta.textDelta ?? '';
    // part_add carries a new text part with its first chunk; later chunks come as text_append.
    if (delta.type === 'part_add' && !delta.part?.parentToolCallId && isReplyTextPartType(delta.part?.type)) return delta.part?.text ?? '';
    return '';
}

/** A delta's text, appended to the reply. */
export function addBridgeDeltaText(gen: BridgeReplyText, messageId: string | undefined, delta: BridgeMessageDelta): void {
    const text = bridgeDeltaText(delta);
    if (!text) return;
    gen.part ??= new ReplyPart();
    gen.accumulatedText = gen.part.add(gen.accumulatedText, messageId, text, delta.type === 'part_add');
    if (messageId) {
        gen.countedText ??= new Map();
        gen.countedText.set(messageId, (gen.countedText.get(messageId) ?? '') + text);
    }
}

/** The text parts of a full message. */
function bridgeFrameTexts(message: unknown): string[] {
    if (!isBridgeRecord(message) || !Array.isArray(message.parts)) return [];
    const texts: string[] = [];
    for (const part of message.parts) {
        if (
            isBridgeRecord(part) &&
            !part.parentToolCallId &&
            typeof part.type === 'string' &&
            isReplyTextPartType(part.type) &&
            typeof part.text === 'string'
        ) {
            texts.push(part.text);
        }
    }
    return texts;
}

/** The text parts of a full message, joined as their deltas would have been. */
export function bridgeFrameText(message: unknown): string {
    return bridgeFrameTexts(message).join('');
}

/**
 * A full-message frame (message_added's data: the stored row, `{id, message}`):
 * an assistant message's text that is not yet counted joins the reply.
 */
export function addBridgeFrameText(gen: BridgeReplyText, row: unknown): void {
    if (!isBridgeRecord(row) || row.parentToolCallId || typeof row.id !== 'string' || !isBridgeRecord(row.message) || row.message.role !== 'assistant') return;
    const texts = bridgeFrameTexts(row.message);
    const text = texts.join('');
    gen.countedText ??= new Map();
    const counted = gen.countedText.get(row.id) ?? '';
    // A frame older than what the deltas already brought adds nothing.
    if (text.length <= counted.length || !text.startsWith(counted)) return;
    gen.part ??= new ReplyPart();
    let at = 0;
    for (const piece of texts) {
        const from = Math.max(counted.length - at, 0);
        if (from < piece.length) gen.accumulatedText = gen.part.add(gen.accumulatedText, row.id, piece.slice(from), from === 0);
        at += piece.length;
    }
    gen.countedText.set(row.id, text);
}

/** True when a chat_messages row belongs to a subagent (non-empty parentToolCallId). */
export function isSubagentRow(row: unknown): boolean {
    return isBridgeRecord(row) && Boolean(row.parentToolCallId || row.parent_tool_call_id);
}

/** Parent threadId carried on a subagent_message_* WS event payload, if any. */
export function subagentEventThreadId(data: unknown): string | null {
    if (!isBridgeRecord(data) || !isBridgeRecord(data.context)) return null;
    return typeof data.context.threadId === 'string' && data.context.threadId ? data.context.threadId : null;
}

/**
 * Resolve the target top-level assistant row from getMessagesByThreadId(threadId):
 * when assistantMessageId is set, prefer that exact non-subagent assistant row;
 * otherwise fall back to the last non-subagent assistant row in the thread.
 */
export function findTopLevelAssistantRow<T extends { id?: unknown; parentToolCallId?: unknown; message?: unknown }>(
    messages: readonly T[],
    assistantMessageId?: string
): T | undefined {
    const isTopLevelAssistant = (row: T): boolean => {
        if (isSubagentRow(row)) return false;
        try {
            const msg = typeof row.message === 'string' ? JSON.parse(row.message) : row.message;
            return isBridgeRecord(msg) && msg.role === 'assistant';
        } catch {
            return false;
        }
    };
    if (assistantMessageId) {
        const byId = messages.find(m => m.id === assistantMessageId && isTopLevelAssistant(m));
        if (byId) return byId;
    }
    for (let i = messages.length - 1; i >= 0; i--) {
        if (isTopLevelAssistant(messages[i])) return messages[i];
    }
    return undefined;
}

/** Extract top-level reply text parts from a parsed UIMessage, skipping subagent-nested parts. */
export function extractTopLevelText(msg: unknown, includeOutputText = false): string {
    if (!isBridgeRecord(msg) || !Array.isArray(msg.parts)) return '';
    const texts: string[] = [];
    for (const p of msg.parts) {
        if (!isBridgeRecord(p) || p.parentToolCallId) continue;
        const type = typeof p.type === 'string' ? p.type : undefined;
        if (type === 'text' || (includeOutputText && type === 'output_text')) {
            if (typeof p.text === 'string') texts.push(p.text);
            else if (!includeOutputText) texts.push('');
        }
    }
    return joinReplyParts(texts);
}

/**
 * Bounded FIFO set of delivered (threadId, assistantMessageId) pairs so duplicate
 * generation_completed events for the same message are suppressed while distinct
 * follow-up turns (e.g. background-subagent auto-resume) on the same thread still deliver.
 */
export class DeliveredMessageTracker {
    private keys = new Set<string>();
    constructor(private readonly cap = 512) {}

    private key(threadId: string, messageId: string): string {
        return `${threadId}\0${messageId}`;
    }

    has(threadId: string, messageId: string | undefined): boolean {
        return !!messageId && this.keys.has(this.key(threadId, messageId));
    }

    mark(threadId: string, messageId: string | undefined): boolean {
        if (!messageId) return true;
        const k = this.key(threadId, messageId);
        if (this.keys.has(k)) return false;
        if (this.keys.size >= this.cap) {
            const oldest = this.keys.values().next().value;
            if (oldest !== undefined) this.keys.delete(oldest);
        }
        this.keys.add(k);
        return true;
    }
}
