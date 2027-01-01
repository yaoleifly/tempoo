/**
 * A chat turn's history conversion: normalizeMessagesForConversion →
 * rehydrateToolImagesForModel → convertToModelMessages (under
 * runWithVisionInput) → withSanitizedModelMessages, as prepareTurnRequest
 * runs it.
 *
 * go-bridge(turnhistory): the Go server converts the same history
 * (server-go/internal/turns/history.go); POST /__alma_go/turn/history answers
 * {"result": {"modelMessages": [...]}} or {"fallback": reason}, and on a
 * fallback (or a failed request) `convertInNode` runs. Go has Read's
 * toModelOutput and the default output; a history with a tool that has any
 * other toModelOutput (screenshots, browsers, MCP) stays here, as does a file
 * part whose URL `new URL()` would rewrite and a string with a lone surrogate.
 * File parts come back with their URL as text and are revived to the URL
 * object convertToModelMessages makes. Saving the user's files and the vision
 * relay run after this, in Node, whoever converted.
 * ALMA_NODE_TURN_HISTORY=1 (on the Go server) keeps it all here.
 */
import type { ModelMessage, UIMessage } from 'ai';
import { NATIVE_TOOL } from './tools/nativeTool';

export interface TurnHistoryRequest {
    messages: UIMessage[];
    tools: Record<string, any> | undefined;
    /** The turn model's vision capability (undefined = unknown). */
    visionInput: boolean | undefined;
    galleryCacheDir: string;
}

let goServer: { base: string; secret: string } | null = null;

export function useGoTurnHistory(base: string, secret: string): void {
    goServer = base && secret ? { base, secret } : null;
}

const HISTORY_SHOT_TOOL_NAMES: Record<string, true> = {
    BrowserScreenshot: true,
    ChromeRelayScreenshot: true,
    Screenshot: true,
};
const MCP_RESOURCE_TOOL_NAMES: Record<string, true> = {
    mcp_read_resource: true,
    mcp_list_resources: true,
};

function isHistoryShotTool(name: string): boolean {
    return Object.prototype.hasOwnProperty.call(HISTORY_SHOT_TOOL_NAMES, name);
}

function isMcpResourceTool(name: string): boolean {
    return Object.prototype.hasOwnProperty.call(MCP_RESOURCE_TOOL_NAMES, name);
}

/** Reports an MCP tool result whose content carries an image, audio, or resource blob. */
export function mcpOutputHasBinary(output: unknown): boolean {
    if (!output || typeof output !== 'object' || !('content' in output)) return false;
    const content = output.content;
    if (!Array.isArray(content)) return false;
    for (const item of content) {
        if (!item || typeof item !== 'object') continue;
        const type = 'type' in item ? item.type : undefined;
        if (type === 'image' || type === 'audio') return true;
        if (type === 'resource' && 'resource' in item && item.resource && typeof item.resource === 'object' && 'blob' in item.resource) {
            return true;
        }
    }
    return false;
}

/**
 * Translate MCP content parts into AI SDK tool result output.
 * Shared by live MCP tools (`getMCPToolSet`) and historical replay when an
 * earlier turn's MCP tool is no longer in `selectedTools` (e.g. Lead mode,
 * `__auto__` omission, or a disconnected server).
 */
export function mcpToolResultToModelOutput({ output }: { output: unknown }) {
    if (output && typeof output === 'object' && '__mcp_error' in output) {
        const message = 'message' in output ? output.message : undefined;
        return {
            type: 'error-text' as const,
            value: String(message || 'MCP tool error'),
        };
    }

    const contentArr =
        output && typeof output === 'object' && 'content' in output && Array.isArray(output.content) ? (output.content as any[]) : [];
    if (contentArr.length === 0) {
        return { type: 'text' as const, value: JSON.stringify(output) };
    }

    const parts: Array<
        { type: 'text'; text: string } | { type: 'file'; data: { type: 'data'; data: string }; mediaType: string; filename?: string }
    > = [];

    for (const c of contentArr) {
        if (!c || typeof c !== 'object') continue;
        switch (c.type) {
            case 'text':
                // Strict Anthropic-compatible endpoints (Kimi coding plan) reject
                // an explicit {type:'text', text:''} block inside tool_result.content
                // with HTTP 400 "text content is empty" on every later turn.
                // Whitespace-only text is accepted; only skip exactly-empty text.
                if (typeof c.text === 'string' && c.text !== '') parts.push({ type: 'text', text: c.text });
                break;
            case 'image':
                if (typeof c.data === 'string' && typeof c.mimeType === 'string') {
                    parts.push({ type: 'file', data: { type: 'data', data: c.data }, mediaType: c.mimeType });
                }
                break;
            case 'audio':
                if (typeof c.data === 'string' && typeof c.mimeType === 'string') {
                    parts.push({ type: 'file', data: { type: 'data', data: c.data }, mediaType: c.mimeType });
                }
                break;
            case 'resource': {
                // MCP embedded resource: text or blob
                const res = c.resource as any;
                if (!res) break;
                if (typeof res.text === 'string' && res.text !== '') {
                    parts.push({ type: 'text', text: res.uri ? `[${res.uri}]\n${res.text}` : res.text });
                } else if (typeof res.blob === 'string' && typeof res.mimeType === 'string') {
                    parts.push({
                        type: 'file',
                        data: { type: 'data', data: res.blob },
                        mediaType: res.mimeType,
                        filename: res.uri,
                    });
                } else if (typeof res.uri === 'string') {
                    parts.push({ type: 'text', text: `[resource: ${res.uri}]` });
                }
                break;
            }
            case 'resource_link':
                if (typeof c.uri === 'string') {
                    parts.push({ type: 'text', text: `[resource: ${c.uri}]` });
                }
                break;
            default:
                // Unknown content type — include its JSON so the model at
                // least has a handle on it, instead of silently dropping.
                parts.push({ type: 'text', text: JSON.stringify(c) });
        }
    }

    if (parts.length === 0) {
        return { type: 'text' as const, value: JSON.stringify(output) };
    }
    return { type: 'content' as const, value: parts };
}

/**
 * Augment `selectedTools` (for history conversion only, never for tool calls)
 * with `toModelOutput` converters for replayed image/binary tools omitted from
 * this turn's active selection (e.g. Lead turns strip `Read`, `__auto__` omits
 * unused tools, or an MCP server disconnected). Without these converters, AI
 * SDK falls back to JSON-stringifying raw `image_base64` / binary blobs straight
 * into the prompt.
 */
export function buildHistoryConversionTools(
    messages: UIMessage[],
    selectedTools: Record<string, any> | undefined,
    fallbackBuiltins: Record<string, any>
): Record<string, any> | undefined {
    let extras: Record<string, any> | undefined;
    for (const message of messages) {
        const parts = (message as any)?.parts;
        if (!Array.isArray(parts)) continue;
        for (const part of parts as any[]) {
            if (!part || typeof part !== 'object') continue;
            const type = part.type;
            let name: unknown;
            if (typeof type === 'string' && type.startsWith('tool-')) name = type.slice('tool-'.length);
            else if (type === 'dynamic-tool') name = part.toolName;
            else continue;
            if (typeof name !== 'string' || !name) continue;
            if (selectedTools && Object.prototype.hasOwnProperty.call(selectedTools, name)) continue;
            if (extras && Object.prototype.hasOwnProperty.call(extras, name)) continue;
            if (Object.prototype.hasOwnProperty.call(fallbackBuiltins, name)) {
                (extras ??= {})[name] = fallbackBuiltins[name];
            } else if (!isMcpResourceTool(name) && mcpOutputHasBinary(part.output)) {
                (extras ??= {})[name] = { toModelOutput: mcpToolResultToModelOutput };
            }
        }
    }
    return extras ? { ...(selectedTools ?? {}), ...extras } : selectedTools;
}

/** What Go converts (the bridge body), as an object. */
export interface TurnHistoryWire {
    messages: UIMessage[];
    readTools: string[];
    visionInput: boolean | null;
    galleryCacheDir: string;
    /** Request build R4b: the old-image offload's threshold and folder, for Go's runner to run it. */
    imageOffloadAt?: number;
    attachmentsDir?: string;
    /** G247: gallery-cache file parts Go's runner processes (historyFilePartInGo), and whether the turn has files to record first. */
    files?: true;
    recordAttachments?: boolean;
}

/**
 * The bridge body and its JSON, or null when Go would not convert this
 * history exactly. JSON.stringify of `wire` is `body`.
 */
export function turnHistoryWire(req: TurnHistoryRequest): { wire: TurnHistoryWire; body: string } | null {
    const readTools: string[] = [];
    const seen = new Set<string>();
    for (const message of req.messages) {
        if (!message || typeof message !== 'object') return null;
        if (!Array.isArray(message.parts)) continue;
        for (const part of message.parts as any[]) {
            if (!part || typeof part !== 'object') return null;
            const type = part.type;
            if ((type === 'file' || type === 'reasoning-file') && part.providerReference == null) {
                if (typeof part.url !== 'string') return null;
                let href: string;
                try {
                    href = new URL(part.url).href;
                } catch {
                    return null;
                }
                if (href !== part.url) return null;
            }
            let name: unknown;
            if (typeof type === 'string' && type.startsWith('tool-')) name = type.slice('tool-'.length);
            else if (type === 'dynamic-tool') name = part.toolName;
            else continue;
            if (typeof name !== 'string') return null;
            const tools = req.tools;
            const selected = Boolean(tools && Object.prototype.hasOwnProperty.call(tools, name));
            // An unselected historical MCP tool with binary output must convert via
            // mcpToolResultToModelOutput in Node (checked on every call, because an
            // earlier call of the same tool may have been text-only).
            if (!selected && name !== 'Read' && !isHistoryShotTool(name) && !isMcpResourceTool(name) && mcpOutputHasBinary(part.output)) {
                return null;
            }
            if (seen.has(name)) continue;
            seen.add(name);
            if (!selected) {
                // Replayed built-in image tools still convert via their own
                // toModelOutput even when omitted from this turn's selectedTools
                // (e.g. Lead mode strips Read, __auto__ omits unused tools).
                if (name === 'Read') {
                    readTools.push(name);
                    continue;
                }
                if (isHistoryShotTool(name)) return null;
                continue;
            }
            const tool = tools![name];
            if (typeof tool?.toModelOutput !== 'function') continue;
            if (tool[NATIVE_TOOL] !== 'Read') return null;
            readTools.push(name);
        }
    }
    const wire: TurnHistoryWire = {
        messages: req.messages,
        readTools,
        visionInput: req.visionInput ?? null,
        galleryCacheDir: req.galleryCacheDir,
    };
    const body = JSON.stringify(wire);
    // JSON.stringify escapes a lone surrogate; Go's decoding would replace it.
    if (/\\ud[89a-f][0-9a-f]{2}/i.test(body)) return null;
    return { wire, body };
}

/**
 * Request build R4: whether a history Go converts needs none of what
 * prepare runs after the conversion — no file part (saving the user's
 * files, processFilePartsToText, the vision relay) and no image it could
 * carry (a Read result inlines one only for a model that sees images), so
 * the strip and `sentImages` have nothing to do.
 */
export function turnHistoryHasNoFilesOrImages(req: TurnHistoryRequest, wire: TurnHistoryWire): boolean {
    for (const message of req.messages) {
        for (const part of (message?.parts ?? []) as any[]) {
            if (part?.type === 'file' || part?.type === 'reasoning-file') return false;
        }
    }
    return wire.readTools.length === 0 || req.visionInput !== true;
}

/** The old-image offload's inputs (imageOffload.ts): its threshold and where an image goes. */
export interface TurnHistoryImages {
    imageOffloadAt: number;
    attachmentsDir: string;
    /**
     * G247: Go's runner also runs the steps after the conversion of a history
     * with file parts (no remote workspace): recordTurnAttachments (when
     * `recordAttachments`), processFilePartsToText and the offload.
     */
    files?: { recordAttachments: boolean };
}

/** This server's gallery cache, a plain name: the file URL Go's runner reads from disk. */
const GALLERY_FILE_URL = /^http:\/\/(localhost|127\.0\.0\.1):[0-9]+\/api\/gallery\/cache\/([A-Za-z0-9._-]+)$/;

/**
 * G247: a file part Go's runner processes as processFilePartsToText does: a
 * user or assistant `file` part (never `reasoning-file`) with no provider
 * reference, a gallery-cache URL and a declared type other than PDF.
 */
export function historyFilePartInGo(part: any): boolean {
    if (part?.type !== 'file' || part.providerReference != null) return false;
    const m = typeof part.url === 'string' ? GALLERY_FILE_URL.exec(part.url) : null;
    if (!m || m[2] === '.' || m[2] === '..') return false;
    return typeof part.mediaType === 'string' && part.mediaType !== '' && part.mediaType !== 'application/pdf';
}

/**
 * Request build R4b: the history Go's runner converts, or undefined. One with
 * no file part and no image it could carry goes as it is. With Go's image
 * steps on (`images`), one whose replayed Read results may carry an image
 * for a model that sees images goes too: with no file part there is no user
 * image, so the vision relay has nothing to do and the strip keeps a seeing
 * model's images; the old-image offload is the one step left, and Go's
 * runner runs it with the threshold and folder the wire carries.
 */
export function turnHistoryForGo(req: TurnHistoryRequest, wire: TurnHistoryWire, images?: TurnHistoryImages): TurnHistoryWire | undefined {
    if (turnHistoryHasNoFilesOrImages(req, wire)) return wire;
    if (!images || req.visionInput !== true) return undefined;
    let files = false;
    for (const message of req.messages) {
        for (const part of (message?.parts ?? []) as any[]) {
            if (part?.type === 'file' || part?.type === 'reasoning-file') {
                if (!images.files || !historyFilePartInGo(part)) return undefined;
                files = true;
            }
        }
    }
    const out: TurnHistoryWire = { ...wire, imageOffloadAt: images.imageOffloadAt, attachmentsDir: images.attachmentsDir };
    if (files) {
        out.files = true;
        out.recordAttachments = images.files!.recordAttachments;
    }
    return out;
}

/** convertToModelMessages hands file parts a URL object. */
function reviveFileUrls(messages: ModelMessage[]): ModelMessage[] {
    for (const message of messages) {
        if ((message.role !== 'user' && message.role !== 'assistant') || !Array.isArray(message.content)) continue;
        for (const part of message.content as any[]) {
            if ((part?.type === 'file' || part?.type === 'reasoning-file') && part.data?.type === 'url' && typeof part.data.url === 'string') {
                part.data = { ...part.data, url: new URL(part.data.url) };
            }
        }
    }
    return messages;
}

export async function buildTurnHistory(req: TurnHistoryRequest, convertInNode: () => Promise<ModelMessage[]>): Promise<ModelMessage[]> {
    const server = goServer;
    const body = server ? (turnHistoryWire(req)?.body ?? null) : null;
    if (server && body) {
        try {
            const res = await fetch(server.base + '/__alma_go/turn/history', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body,
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const answer = (await res.json()) as { result?: { modelMessages?: ModelMessage[] }; fallback?: string };
            if (Array.isArray(answer.result?.modelMessages)) return reviveFileUrls(answer.result.modelMessages);
            console.warn('[GoTurnHistory] fallback:', answer.fallback);
        } catch (err) {
            console.warn('[GoTurnHistory] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    return convertInNode();
}
