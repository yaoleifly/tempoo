/**
 * Token Counter Service
 *
 * Estimates token counts for messages to determine when context compaction is needed.
 * Uses character-based estimation for speed, with adjustments for different languages.
 */

import type { UIMessage } from 'ai';

// Average characters per token for different content types
const CHARS_PER_TOKEN_ENGLISH = 4;
const CHARS_PER_TOKEN_CJK = 2;

// Regex to detect CJK characters (Chinese, Japanese, Korean)
const CJK_REGEX = /[\u4e00-\u9fff\u3400-\u4dbf\u3040-\u309f\u30a0-\u30ff\uac00-\ud7af]/g;

/** How many characters of `text` estimateTokensFromText counts as CJK. */
export function countCjkChars(text: string): number {
    return text.match(CJK_REGEX)?.length ?? 0;
}

/**
 * Estimate token count from text using character-based heuristics.
 * This is a fast approximation - actual token counts may vary by model.
 * Inline base64 image/binary data URLs are normalized to fixed-cost image
 * placeholders so a pasted or serialized screenshot is never billed as chars/4.
 */
export function estimateTokensFromText(text: string): number {
    if (!text) return 0;
    const normalized = sanitizeInlineDataUrls(text);

    // Count CJK characters
    const cjkMatches = normalized.match(CJK_REGEX);
    const cjkCharCount = cjkMatches ? cjkMatches.length : 0;

    // Non-CJK character count
    const nonCjkCharCount = normalized.length - cjkCharCount;

    // Estimate tokens
    const cjkTokens = Math.ceil(cjkCharCount / CHARS_PER_TOKEN_CJK);
    const nonCjkTokens = Math.ceil(nonCjkCharCount / CHARS_PER_TOKEN_ENGLISH);

    return cjkTokens + nonCjkTokens;
}

// Keys whose values are binary payloads (base64), and array-content block types
// that carry them. Kept in sync with toolResultCleaner's BINARY_STRING_KEYS and
// server-go/internal/compaction/tokens.go.
const BINARY_VALUE_KEYS = new Set([
    'image_base64',
    'audio_base64',
    'file_base64',
    'blob',
    'binary',
    'data',
    'b64_json',
    'thumbBase64',
    'image',
    'screenshot',
]);

/**
 * Upper-bound token cost of one natively sent image. Anthropic caps an image at
 * ~1.6k tokens (1568px long edge), OpenAI high-detail tops out around 1.1k and
 * Gemini charges a few hundred per tile.
 */
export const NATIVE_IMAGE_TOKEN_ESTIMATE = 1_600;

// What a provider actually charges for an image — order 1-2k tokens, NOT
// base64-length/4. A single Read of a screenshot serialized to 5M chars and the
// old estimate priced it at ~1.25M tokens; the provider's real count for the
// whole thread was 288k. That phantom mass pushed the estimated usage to 400%+
// of the window and re-triggered auto-compaction on EVERY send (user's thread:
// "Compacting context…" flashing per message with zero completed compactions).
const IMAGE_TOKEN_PLACEHOLDER = 'I'.repeat(NATIVE_IMAGE_TOKEN_ESTIMATE * CHARS_PER_TOKEN_ENGLISH);

const DATA_URL_BASE64_REGEX = /data:([a-zA-Z0-9.+_-]+\/[a-zA-Z0-9.+_-]+)(?:;[a-zA-Z0-9.+=_-]+)*;base64,([A-Za-z0-9+/=\-_]+)/gi;
const JSON_BINARY_FIELD_REGEX =
    /"(image_base64|audio_base64|file_base64|blob|binary|data|b64_json|thumbBase64|image|screenshot)"[ \t\r\n]*:[ \t\r\n]*"([A-Za-z0-9+/=\-_]+)"/g;
const JSON_IMAGE_CACHE_FIELD_REGEX = /"image_cache_file"[ \t\r\n]*:[ \t\r\n]*"([^"]+)"/g;

function looksBase64(v: string): boolean {
    return v.length > 0 && /^[A-Za-z0-9+/=\-_]+$/.test(v.slice(0, 256));
}

/**
 * Replace embedded data:image/...;base64,<16+ chars> (and oversized non-image
 * base64 data URLs) with the fixed-cost image placeholder.
 */
export function sanitizeInlineDataUrls(text: string): string {
    if (!text || !/;base64,/i.test(text)) return text;
    return text.replace(DATA_URL_BASE64_REGEX, (match, mime: string, payload: string) => {
        const isImage = mime.toLowerCase().startsWith('image/');
        if (isImage ? payload.length >= 16 : payload.length > 4_000) {
            return IMAGE_TOKEN_PLACEHOLDER;
        }
        return match;
    });
}

/**
 * Sanitize a raw string tool input/output (which may be serialized JSON
 * containing base64 fields or embedded data:image URLs) before token counting.
 */
export function sanitizeStringForTokenEstimate(text: string): string {
    if (!text) return text;
    let out = sanitizeInlineDataUrls(text);
    if (out.includes('"')) {
        if (out.includes('"image_cache_file"')) {
            out = out.replace(JSON_IMAGE_CACHE_FIELD_REGEX, `"image_cache_file":"${IMAGE_TOKEN_PLACEHOLDER}"`);
        }
        if (out.length > 32) {
            out = out.replace(JSON_BINARY_FIELD_REGEX, (match, key: string, payload: string) => {
                if (key === 'image_base64' ? payload.length >= 16 : payload.length > 4_000) {
                    return `"${key}":"${IMAGE_TOKEN_PLACEHOLDER}"`;
                }
                return match;
            });
        }
    }
    return out;
}

/**
 * JSON.stringify a tool result with binary payloads, externalized tool images,
 * and embedded data:image URLs replaced by fixed-cost placeholders so the token
 * estimate matches what providers actually charge.
 */
export function stringifyWithBinaryPlaceholders(value: unknown): string {
    return JSON.stringify(value, (key, v) => {
        if (typeof v === 'string') {
            if (key === 'image_cache_file' && v.length > 0) {
                return IMAGE_TOKEN_PLACEHOLDER;
            }
            if (key === 'image_base64' && v.length >= 16 && looksBase64(v)) {
                return IMAGE_TOKEN_PLACEHOLDER;
            }
            if (v.length > 4_000 && BINARY_VALUE_KEYS.has(key) && looksBase64(v)) {
                return IMAGE_TOKEN_PLACEHOLDER;
            }
            return sanitizeInlineDataUrls(v);
        }
        return v;
    });
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
function isImageFilePartForEstimate(partAny: any): boolean {
    const mt = typeof partAny.mediaType === 'string' ? partAny.mediaType : typeof partAny.mimeType === 'string' ? partAny.mimeType : '';
    if (mt === 'image' || mt.startsWith('image/')) return true;
    for (const k of ['url', 'file', 'data']) {
        if (typeof partAny[k] === 'string' && /^data:image\//i.test(partAny[k])) {
            return true;
        }
    }
    return false;
}

/**
 * Extract text content from a UIMessage part
 * Uses type-safe access with fallbacks for different part types
 */
function extractTextFromPart(part: UIMessage['parts'][number]): string {
    if (!part) return '';

    // Use type-safe access with any casting for complex union types
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const partAny = part as any;

    if (part.type === 'text') {
        return partAny.text || '';
    }

    if (part.type === 'reasoning') {
        // Reasoning parts have different structures in different SDK versions
        return partAny.reasoning || partAny.text || '';
    }

    // Handle tool parts. AI SDK v5 typed parts ('tool-<Name>', 'dynamic-tool') carry BOTH
    // input and output on the same part; legacy parts ('tool-invocation'/'tool-result')
    // carry one side each. Count both sides in full — they are all sent to the LLM, so
    // truncating or skipping them here makes the estimate diverge wildly from real usage
    // in tool-heavy threads (outputs went completely uncounted for v5 parts).
    if (part.type.startsWith('tool-') || part.type === 'dynamic-tool') {
        const toolCallId = partAny.toolCallId || partAny.toolInvocationId || '';
        const toolName = partAny.toolName || '';
        // A call whose input failed validation only has rawInput, and a failed
        // call carries errorText instead of output — both still go on the wire
        // as the tool call / tool result, so both must be counted.
        const args = partAny.args ?? partAny.input ?? partAny.rawInput;
        const result = partAny.result ?? partAny.output ?? partAny.errorText;

        const argsText =
            args === undefined || args === null
                ? ''
                : typeof args === 'string'
                  ? sanitizeStringForTokenEstimate(args)
                  : stringifyWithBinaryPlaceholders(args);
        const resultText =
            result === undefined || result === null
                ? ''
                : typeof result === 'string'
                  ? sanitizeStringForTokenEstimate(result)
                  : stringifyWithBinaryPlaceholders(result);
        return `${toolCallId} ${toolName} ${argsText} ${resultText}`;
    }

    if (partAny.type === 'image' || partAny.type === 'image_url' || partAny.type === 'input_image') {
        return IMAGE_TOKEN_PLACEHOLDER;
    }

    if (part.type === 'file') {
        if (isImageFilePartForEstimate(partAny)) {
            return IMAGE_TOKEN_PLACEHOLDER;
        }
        // Non-image files contribute to token count via their data
        const fileData = partAny.file || partAny.data || '';
        const dataLength = typeof fileData === 'string' ? fileData.length : 0;
        // Return a marker string of approximate length for estimation
        return 'F'.repeat(Math.ceil(dataLength / 4));
    }

    // Handle source parts
    if (part.type.startsWith('source')) {
        const source = partAny.source || {};
        return source.title || source.url || '';
    }

    return '';
}

/**
 * Estimate token count for a single UIMessage
 */
export function estimateMessageTokens(message: UIMessage): number {
    if (!message.parts || !Array.isArray(message.parts)) {
        return 0;
    }

    let totalText = '';
    for (const part of message.parts) {
        totalText += extractTextFromPart(part) + ' ';
    }

    // Add some overhead for message structure (role, id, etc.)
    const structureOverhead = 10;

    return estimateTokensFromText(totalText) + structureOverhead;
}

/**
 * Estimate total token count for an array of UIMessages
 */
export function estimateMessagesTokens(messages: UIMessage[]): number {
    if (!messages || messages.length === 0) {
        return 0;
    }

    let total = 0;
    for (const message of messages) {
        total += estimateMessageTokens(message);
    }

    return total;
}

/**
 * Estimate token count for system prompt and messages combined
 */
export function estimateTotalContextTokens(systemPrompt: string, messages: UIMessage[]): number {
    const systemTokens = estimateTokensFromText(systemPrompt);
    const messagesTokens = estimateMessagesTokens(messages);

    // Add overhead for conversation structure
    const conversationOverhead = 50;

    return systemTokens + messagesTokens + conversationOverhead;
}

/**
 * Calculate what percentage of context window is used
 */
export function calculateContextUsagePercent(systemPrompt: string, messages: UIMessage[], contextWindow: number): number {
    if (contextWindow <= 0) return 0;

    const totalTokens = estimateTotalContextTokens(systemPrompt, messages);
    return Math.min(100, (totalTokens / contextWindow) * 100);
}

/**
 * Determine if context compaction is needed based on threshold
 */
export function shouldCompact(systemPrompt: string, messages: UIMessage[], contextWindow: number, thresholdPercent: number): boolean {
    if (contextWindow <= 0 || messages.length === 0) {
        return false;
    }

    const usagePercent = calculateContextUsagePercent(systemPrompt, messages, contextWindow);
    return usagePercent >= thresholdPercent;
}

/**
 * Get token count breakdown for debugging/display
 */
export interface TokenCountBreakdown {
    systemPromptTokens: number;
    messagesTokens: number;
    totalTokens: number;
    contextWindow: number;
    usagePercent: number;
    messageBreakdown: Array<{
        id: string;
        role: string;
        tokens: number;
    }>;
}

export function getTokenCountBreakdown(systemPrompt: string, messages: UIMessage[], contextWindow: number): TokenCountBreakdown {
    const systemPromptTokens = estimateTokensFromText(systemPrompt);

    const messageBreakdown = messages.map(msg => ({
        id: msg.id,
        role: msg.role,
        tokens: estimateMessageTokens(msg),
    }));

    const messagesTokens = messageBreakdown.reduce((sum, m) => sum + m.tokens, 0);
    const totalTokens = systemPromptTokens + messagesTokens + 50; // +50 for overhead

    return {
        systemPromptTokens,
        messagesTokens,
        totalTokens,
        contextWindow,
        usagePercent: contextWindow > 0 ? (totalTokens / contextWindow) * 100 : 0,
        messageBreakdown,
    };
}

/**
 * Token usage data from API response
 * Based on opencode's implementation
 */
export interface TokenUsage {
    inputTokens: number;
    outputTokens: number;
    cacheReadTokens?: number;
    cacheWriteTokens?: number;
}

/**
 * Magpie's agy-tui hands off additional tool calls from an already billed
 * generation with one cached token (tool_handoff). The normalized SDK usage
 * can lose that label. Require the entire signature and a tool response.
 * Keep the original usage for accounting, never for context verification.
 */
export function isToolHandoffUsage(
    usage: { inputTokens?: number; outputTokens?: number; inputTokenDetails?: { cacheReadTokens?: number } } | undefined,
    toolMessages: readonly unknown[]
): boolean {
    return toolMessages.length > 0 && usage?.inputTokens === 1 && usage.outputTokens === 0 && usage.inputTokenDetails?.cacheReadTokens === 1;
}

/**
 * Maximum tokens to reserve for output generation
 * Same as opencode's SessionPrompt.OUTPUT_TOKEN_MAX
 */
export const OUTPUT_TOKEN_MAX = 32_000;

/**
 * Compute the total context token count from API usage data.
 *
 * Different providers report inputTokens differently:
 * - Anthropic: inputTokens = non-cached input only, cachedInputTokens is separate
 * - OpenAI: inputTokens = total input (includes cached), cachedInputTokens is a subset
 *
 * Heuristic: if cacheReadTokens > inputTokens, they must be disjoint counts
 * (Anthropic convention), so we add them. Otherwise, inputTokens already
 * includes cached tokens (OpenAI convention).
 */
export function computeTotalContextTokens(inputTokens: number, outputTokens: number, cacheReadTokens?: number): number {
    const cached = cacheReadTokens ?? 0;
    if (cached > 0 && cached > inputTokens) {
        // Anthropic convention: inputTokens is non-cached only, add cache reads
        return inputTokens + cached + outputTokens;
    }
    // OpenAI convention (or no caching): inputTokens already includes cached
    return inputTokens + outputTokens;
}

/**
 * The output reserve prepareStep keeps free: auto-compaction mid-turn fires
 * at min(threshold% of the window, window − this). The context gauge reports
 * it so its "auto-compacts at" line is the line that actually fires — at a
 * 116k window the reserve, not 80%, is the trigger (72%).
 */
export function gaugeOutputReserve(outputLimit?: number): number {
    return Math.min(outputLimit ?? OUTPUT_TOKEN_MAX, OUTPUT_TOKEN_MAX);
}

/**
 * Check if context has overflowed and needs compaction
 * This is a direct port of opencode's SessionCompaction.isOverflow
 *
 * Key differences from the old shouldCompact:
 * 1. Uses actual API token counts instead of character estimation
 * 2. Reserves space for output generation (context - output_reserve)
 * 3. Returns boolean based on absolute overflow, not percentage threshold
 *
 * @param usage - Token usage from the last API response
 * @param contextWindow - Model's context window size
 * @param outputLimit - Model's output token limit (optional)
 * @param autoCompactEnabled - Whether auto compaction is enabled (default: true)
 * @returns true if context has overflowed and compaction is needed
 */
export function isOverflow(usage: TokenUsage, contextWindow: number, outputLimit?: number, autoCompactEnabled: boolean = true): boolean {
    // If auto compaction is disabled, never report overflow
    if (!autoCompactEnabled) return false;

    // If context window is 0 or undefined, can't determine overflow
    if (!contextWindow || contextWindow === 0) return false;

    // Calculate total tokens used, handling different provider conventions
    const count = computeTotalContextTokens(usage.inputTokens, usage.outputTokens, usage.cacheReadTokens);

    // Calculate output reserve (matching opencode's formula)
    // output = Math.min(model.limit.output, OUTPUT_TOKEN_MAX) || OUTPUT_TOKEN_MAX
    const outputReserve = Math.min(outputLimit ?? OUTPUT_TOKEN_MAX, OUTPUT_TOKEN_MAX) || OUTPUT_TOKEN_MAX;

    // Calculate usable context (context minus output reserve)
    const usable = contextWindow - outputReserve;

    // Return true if we've exceeded usable context
    return count > usable;
}
