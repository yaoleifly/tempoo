import type { ModelMessage } from 'ai';

import { dropHollowAssistantModelMessages } from './assistant-content';

/**
 * Last-line sanitizer for converted model messages.
 *
 * A tool result carrying an image is replayed on EVERY later turn of the
 * thread. So if its base64 payload is ever corrupted — by a redaction pass that
 * rewrote the middle of it (see 1c0788a3), a truncation that cut a marker into
 * it, a tool that handed back raw bytes instead of base64 — the provider
 * rejects the whole request from then on:
 *
 *     messages.208.content.0.tool_result.content.1.image.source.base64:
 *     string argument should contain only ASCII characters
 *
 * and the thread is wedged forever. Automated turns (cron / background-resume)
 * make that worse: the only trace is a one-line "Generation failed" notice, and
 * gateways that collapse the provider's message to "Invalid Anthropic Messages
 * API request" throw the coordinate away, so the report arrives undiagnosable
 * (customer report, 2026-09-09).
 *
 * Every individual producer guarding its own payload is not enough — Read does,
 * Screenshot / MCP / browser do not, and the next tool won't either. This runs
 * once on the converted messages, right before they go upstream:
 *
 *  - a tool-result image whose payload is not base64 degrades to a text note,
 *    so the turn succeeds and the thread un-wedges itself;
 *  - the drop is logged with the same coordinate the provider would have used,
 *    so the next occurrence is diagnosable from local logs alone.
 */

/**
 * Any character a base64 payload cannot contain. Whitespace is allowed on
 * purpose: encoders legitimately wrap long payloads and providers accept that.
 */
const INVALID_BASE64_CHAR = /[^A-Za-z0-9+/=\s]/;

/** Content-block types a tool result can carry an inline binary payload in. */
type BinaryBlock = { type: string; data?: unknown; mediaType?: unknown };

export interface SanitizeStats {
    /** One entry per dropped payload, in the provider's own coordinate form. */
    dropped: string[];
}

/** Extract the base64 string a content block carries, if it carries one inline. */
function inlineBase64(block: BinaryBlock): string | undefined {
    // `image-data` / `file-data`: the payload is the `data` field itself.
    if (typeof block.data === 'string') return block.data;
    // `file`: FileData is a tagged union; only `{ type: 'data', data }` is inline
    // base64 — url/reference/text payloads carry nothing to validate.
    const tagged = block.data as { type?: unknown; data?: unknown } | undefined;
    if (tagged && typeof tagged === 'object' && tagged.type === 'data' && typeof tagged.data === 'string') return tagged.data;
    return undefined;
}

function isBinaryBlock(block: unknown): block is BinaryBlock {
    if (!block || typeof block !== 'object') return false;
    const type = (block as { type?: unknown }).type;
    return type === 'image-data' || type === 'file-data' || type === 'file';
}

/**
 * An explicit `{type:'text', text:''}` block inside tool_result.content is
 * rejected by strict Anthropic-compatible endpoints (e.g. Kimi coding plan,
 * HTTP 400 "text content is empty") on EVERY later turn — the thread wedges
 * behind a tool result that replayed fine on a laxer gateway. Whitespace-only
 * text (" ", "\n") is accepted, so only exactly-empty text is matched.
 */
function isEmptyTextBlock(block: unknown): boolean {
    if (!block || typeof block !== 'object') return false;
    const b = block as { type?: unknown; text?: unknown };
    return b.type === 'text' && b.text === '';
}

/**
 * Replace corrupted inline payloads in tool results with a text note.
 *
 * Returns the same array instance when nothing was wrong — the common case, so
 * a clean thread pays only for the scan.
 */
export function sanitizeModelMessages(messages: ModelMessage[]): { messages: ModelMessage[]; stats: SanitizeStats } {
    const dropped: string[] = [];
    let changed = false;
    let emptyTextDropped = 0;

    const next = messages.map((message, messageIndex) => {
        if (message.role !== 'tool' || !Array.isArray(message.content)) return message;

        let messageChanged = false;
        const content = message.content.map((part, partIndex) => {
            const output = (part as { output?: { type?: unknown; value?: unknown } }).output;
            if (!output || output.type !== 'content' || !Array.isArray(output.value)) return part;

            let outputChanged = false;
            const mapped = output.value
                .map((block: unknown, blockIndex: number) => {
                    if (isEmptyTextBlock(block)) {
                        outputChanged = true;
                        emptyTextDropped++;
                        return null;
                    }
                    if (!isBinaryBlock(block)) return block;
                    const base64 = inlineBase64(block);
                    if (base64 === undefined || !INVALID_BASE64_CHAR.test(base64)) return block;

                    outputChanged = true;
                    // Mirror the provider's own error path so a log line and a
                    // provider rejection are searchable by the same string.
                    const kind = String(block.mediaType ?? '').startsWith('image/') ? 'image' : 'file';
                    dropped.push(`messages.${messageIndex}.content.${partIndex}.tool_result.content.${blockIndex}.${kind}.source.base64`);
                    return {
                        type: 'text' as const,
                        text: '[attachment unavailable: the stored payload is not valid base64 and was dropped so the request could be sent; re-run the tool to view it]',
                    };
                })
                .filter(block => block !== null);

            if (!outputChanged) return part;
            messageChanged = true;
            // Keep key order type, value, providerOptions to match Go's ToolResultOutput.MarshalJSON.
            const value: unknown = mapped.length > 0 ? mapped : JSON.stringify(output);
            return { ...(part as object), output: { ...output, type: mapped.length > 0 ? 'content' : 'text', value } };
        });

        if (!messageChanged) return message;
        changed = true;
        return { ...message, content } as ModelMessage;
    });

    if (emptyTextDropped > 0) {
        console.warn(`[modelMessageSanitizer] dropped ${emptyTextDropped} empty text block(s) from tool result(s)`);
    }

    if (dropped.length > 0) {
        console.warn(`[modelMessageSanitizer] dropped ${dropped.length} corrupted tool-result payload(s): ${dropped.join(', ')}`);
    }

    // A tool call stopped while its arguments were still streaming is stored
    // with no input at all (#83). Replayed, it goes out as a function call
    // with no `arguments`, and strict upstreams reject every later request
    // with HTTP 400 "missing field `arguments`" — the thread is dead for
    // good. An empty object is what the call had received so far.
    const withInputs = fillMissingToolCallInputs(changed ? next : messages);
    if (withInputs.filled > 0) {
        console.warn(`[modelMessageSanitizer] gave ${withInputs.filled} tool call(s) without an object input an object one`);
    }

    // An assistant message with neither text nor tool calls (reasoning only,
    // blank text) is rejected by strict providers on every later turn; see
    // assistant-content.ts.
    const withoutHollow = dropHollowAssistantModelMessages(withInputs.messages);

    // An ACP agent names a call by its title ("git status && git diff"),
    // which is what the stored part carries. Switched to an
    // OpenAI-compatible model, that history goes out as
    // function.name = "git status && …" and every request after is HTTP 400
    // (Discord: JohnWangggg). Providers only take [a-zA-Z0-9_-]{1,64}.
    const withNames = sanitizeToolCallNames(withoutHollow);
    if (withNames.renamed > 0) {
        console.warn(`[modelMessageSanitizer] renamed ${withNames.renamed} tool call(s) whose name a provider would reject`);
    }
    return { messages: withNames.messages, stats: { dropped } };
}

/** Convenience wrapper for call sites that only want the messages. */
export function withSanitizedModelMessages(messages: ModelMessage[]): ModelMessage[] {
    return sanitizeModelMessages(messages).messages;
}

/**
 * Kept exported so producers (and tests) share one definition of "clean base64"
 * with the sanitizer instead of each rolling a slightly different regex.
 */
export function isCleanBase64(value: string): boolean {
    return !INVALID_BASE64_CHAR.test(value);
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
    return typeof v === 'object' && v !== null && !Array.isArray(v);
}

/**
 * The input a replayed tool call can carry: an object. A call with none
 * (stopped mid-stream) gets {}. A call whose arguments were never a JSON
 * object — a model in function-calling mode now and then writes text, a
 * truncated object or an array there, and the SDK keeps the raw value —
 * goes out as `"arguments": "\"…\""`, which strict OpenAI-compatible
 * upstreams answer with HTTP 400 "Assistant tool call ….arguments must be a
 * JSON object" on every later request (Discord: zxg, agnes-2.5-flash). A
 * string holding an object is that object; anything else is {}.
 */
export function toolCallInputObject(input: unknown): Record<string, unknown> | null {
    if (isPlainObject(input)) return null;
    if (typeof input === 'string') {
        try {
            const parsed: unknown = JSON.parse(input);
            if (isPlainObject(parsed)) return parsed;
        } catch {}
    }
    return {};
}

/** Give assistant tool calls with no input, or one that isn't an object, an object. */
function fillMissingToolCallInputs(messages: ModelMessage[]): { messages: ModelMessage[]; filled: number } {
    let filled = 0;
    const out = messages.map(message => {
        if (message.role !== 'assistant' || !Array.isArray(message.content)) return message;
        let touched = false;
        const content = message.content.map(part => {
            if ((part as { type?: unknown }).type !== 'tool-call') return part;
            const input = toolCallInputObject((part as { input?: unknown }).input);
            if (input === null) return part;
            touched = true;
            filled++;
            return { ...(part as object), input };
        });
        return touched ? ({ ...message, content } as ModelMessage) : message;
    });
    return { messages: filled > 0 ? out : messages, filled };
}

const VALID_TOOL_NAME = /^[a-zA-Z0-9_-]{1,64}$/;

/** A tool name every provider accepts: invalid runs become "_", at most 64 characters. */
export function providerToolName(name: string): string {
    if (VALID_TOOL_NAME.test(name)) return name;
    const cleaned = name
        .replace(/[^a-zA-Z0-9_-]+/g, '_')
        .replace(/^_+|_+$/g, '')
        .slice(0, 64)
        .replace(/_+$/, '');
    return cleaned || 'tool';
}

/** Give tool calls and their results a name providers accept. */
function sanitizeToolCallNames(messages: ModelMessage[]): { messages: ModelMessage[]; renamed: number } {
    let renamed = 0;
    let changed = false;
    const out = messages.map(message => {
        if ((message.role !== 'assistant' && message.role !== 'tool') || !Array.isArray(message.content)) return message;
        let touched = false;
        const content = (message.content as unknown[]).map(part => {
            const p = part as { type?: unknown; toolName?: unknown };
            if ((p.type !== 'tool-call' && p.type !== 'tool-result') || typeof p.toolName !== 'string') return part;
            const name = providerToolName(p.toolName);
            if (name === p.toolName) return part;
            touched = changed = true;
            if (p.type === 'tool-call') renamed++;
            return { ...(part as object), toolName: name };
        });
        return touched ? ({ ...message, content } as ModelMessage) : message;
    });
    return { messages: changed ? out : messages, renamed };
}
