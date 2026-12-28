/**
 * WebSearch and WebFetch through a connected MCP server's own search and
 * fetch tools (Discord: xinmm), for Settings → Web Search → MCP server: a
 * server such as Magpie's that offers web_search / web_fetch answers the
 * built-in tools, so the model keeps calling WebSearch and the search runs
 * where the user chose. Whatever the server cannot answer (no such tool, an
 * error, not connected) is searched or fetched here as before.
 */
import { databaseService } from '../database-sqlite';
import { mcpClientManager } from '../mcp-client';
import { parseSearchList } from './searchList';

type ToolLike = { name: string; inputSchema?: { properties?: Record<string, unknown> } };

export interface McpWebResult {
    title: string;
    url: string;
    snippet?: string;
    markdown?: string;
}

function webSettings(): { engine?: string; mcpServer?: string } {
    try {
        const settings = databaseService.getSettings();
        if (settings?.settingsData) return JSON.parse(settings.settingsData)?.webSearch ?? {};
    } catch {}
    return {};
}

/** The server Settings → Web Search names, when MCP is the engine. */
export function mcpWebServer(): string | null {
    const ws = webSettings();
    const name = typeof ws.mcpServer === 'string' ? ws.mcpServer.trim() : '';
    return ws.engine === 'mcp' && name ? name : null;
}

/** The server's search tool: web_search first, then a plain search; never a memory search. */
export function pickSearchTool(tools: ToolLike[]): ToolLike | undefined {
    const ok = tools.filter(t => !/memor/i.test(t.name));
    return ok.find(t => /web[_-]?search/i.test(t.name)) ?? ok.find(t => /^(search|google_search|bing_search|search_web)$/i.test(t.name));
}

/** The server's fetch tool: web_fetch first, then fetch / fetch_url / read_url. */
export function pickFetchTool(tools: ToolLike[]): ToolLike | undefined {
    return tools.find(t => /web[_-]?fetch/i.test(t.name)) ?? tools.find(t => /^(fetch|fetch_url|read_url|url_fetch)$/i.test(t.name));
}

function argKey(tool: ToolLike, names: string[], fallback?: string): string | undefined {
    const props = tool.inputSchema?.properties ?? {};
    return names.find(n => n in props) ?? fallback;
}

/** The text parts of an MCP result; an error result throws with its text. */
export function mcpText(result: unknown): string {
    const r = (result ?? {}) as { content?: Array<{ type?: string; text?: string }>; isError?: boolean };
    const text = (Array.isArray(r.content) ? r.content : [])
        .filter(p => p?.type === 'text' && typeof p.text === 'string')
        .map(p => p.text as string)
        .join('\n\n')
        .trim();
    if (r.isError) throw new Error(text || 'The MCP tool returned an error.');
    return text;
}

function rowsOf(v: unknown): unknown[] | null {
    if (Array.isArray(v)) return v;
    if (v && typeof v === 'object') {
        for (const k of ['results', 'items', 'organic', 'data', 'web']) {
            const r = (v as Record<string, unknown>)[k];
            if (Array.isArray(r)) return r;
            if (r && typeof r === 'object' && Array.isArray((r as Record<string, unknown>).results)) {
                return (r as Record<string, unknown>).results as unknown[];
            }
        }
    }
    return null;
}

function str(o: Record<string, unknown>, keys: string[]): string {
    for (const k of keys) if (typeof o[k] === 'string' && (o[k] as string).trim()) return (o[k] as string).trim();
    return '';
}

/**
 * A search tool's answer as results: its structured rows when it gives them
 * (structuredContent, or JSON text), else the pages its text lists, and last,
 * without an address, the words that are no page's (all of a text with no
 * list): what the search says, for the model, and no source to open.
 */
export function parseSearchResult(result: unknown, query: string): McpWebResult[] {
    const structured = (result as { structuredContent?: unknown } | null)?.structuredContent;
    const text = mcpText(result);
    let rows = rowsOf(structured);
    if (!rows && /^[[{]/.test(text)) {
        try {
            rows = rowsOf(JSON.parse(text));
        } catch {}
    }
    const out: McpWebResult[] = [];
    for (const row of rows ?? []) {
        if (!row || typeof row !== 'object') continue;
        const o = row as Record<string, unknown>;
        const url = str(o, ['url', 'link', 'href', 'source']);
        if (!url) continue;
        const md = str(o, ['markdown', 'content', 'text', 'raw_content']);
        out.push({
            title: str(o, ['title', 'name']) || url,
            url,
            snippet: str(o, ['snippet', 'description', 'summary']) || undefined,
            markdown: md || undefined,
        });
    }
    if (out.length > 0 || !text) return out;
    const { pages, words } = parseSearchList(text);
    for (const p of pages) out.push({ title: p.title, url: p.url, snippet: p.text || undefined, markdown: undefined });
    if (words) out.push({ title: query, url: '', snippet: words });
    return out;
}

/** At most max pages, and the words beside them. */
export function capSearchResults(results: McpWebResult[], max: number): McpWebResult[] {
    return [...results.filter(r => r.url).slice(0, max), ...results.filter(r => !r.url)];
}

async function call(server: string, tool: string, args: Record<string, unknown>, signal?: AbortSignal): Promise<unknown> {
    if (signal?.aborted) throw new Error('This operation was aborted');
    const run = mcpClientManager.callTool(server, tool, args);
    if (!signal) return run;
    return Promise.race([
        run,
        new Promise((_, reject) => signal.addEventListener('abort', () => reject(new Error('This operation was aborted')), { once: true })),
    ]);
}

/** Search through the chosen server; null when it has no search tool. */
export async function mcpWebSearch(server: string, query: string, maxResults: number, signal?: AbortSignal): Promise<McpWebResult[] | null> {
    const tool = pickSearchTool(mcpClientManager.getServerTools(server) as ToolLike[]);
    if (!tool) return null;
    const args: Record<string, unknown> = { [argKey(tool, ['query', 'q', 'search', 'keywords'], 'query')!]: query };
    const countKey = argKey(tool, ['max_results', 'maxResults', 'count', 'limit', 'num_results', 'numResults']);
    if (countKey) args[countKey] = maxResults;
    console.log(`[WebSearch] Using MCP server ${server}: ${tool.name}`);
    return capSearchResults(parseSearchResult(await call(server, tool.name, args, signal), query), Math.max(maxResults, 1));
}

/** Fetch through the chosen server; null when it has no fetch tool. */
export async function mcpWebFetch(server: string, url: string, signal?: AbortSignal): Promise<string | null> {
    const tool = pickFetchTool(mcpClientManager.getServerTools(server) as ToolLike[]);
    if (!tool) return null;
    console.log(`[WebFetch] Using MCP server ${server}: ${tool.name}`);
    const key = argKey(tool, ['url', 'uri', 'link', 'urls'], 'url')!;
    const text = mcpText(await call(server, tool.name, { [key]: key === 'urls' ? [url] : url }, signal));
    if (!text) throw new Error(`${server} returned nothing for ${url}.`);
    return text;
}
