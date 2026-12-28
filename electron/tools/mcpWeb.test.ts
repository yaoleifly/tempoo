import { beforeEach, describe, expect, it, vi } from 'vitest';

let settings: unknown = null;
const tools = new Map<string, Array<{ name: string; inputSchema?: { properties?: Record<string, unknown> } }>>();
const callTool = vi.fn();

vi.mock('../database-sqlite', () => ({
    databaseService: { getSettings: () => (settings ? { settingsData: JSON.stringify(settings) } : null) },
}));
vi.mock('../mcp-client', () => ({
    mcpClientManager: { getServerTools: (s: string) => tools.get(s) ?? [], callTool: (...a: unknown[]) => callTool(...a) },
}));

const { mcpWebServer, pickSearchTool, pickFetchTool, parseSearchResult, capSearchResults, mcpWebSearch, mcpWebFetch } = await import('./mcpWeb');

const text = (t: string, isError = false) => ({ content: [{ type: 'text', text: t }], isError });

beforeEach(() => {
    settings = null;
    tools.clear();
    callTool.mockReset();
});

describe('mcpWebServer', () => {
    it('names the server only when MCP is the engine', () => {
        expect(mcpWebServer()).toBeNull();
        settings = { webSearch: { engine: 'google', mcpServer: 'magpie' } };
        expect(mcpWebServer()).toBeNull();
        settings = { webSearch: { engine: 'mcp', mcpServer: ' magpie ' } };
        expect(mcpWebServer()).toBe('magpie');
        settings = { webSearch: { engine: 'mcp' } };
        expect(mcpWebServer()).toBeNull();
    });
});

describe('tool choice', () => {
    it('takes web_search over a plain search and never a memory search', () => {
        expect(pickSearchTool([{ name: 'memory_search' }, { name: 'search' }, { name: 'magpie-web__web_search' }])?.name).toBe('magpie-web__web_search');
        expect(pickSearchTool([{ name: 'memory_search' }, { name: 'search' }])?.name).toBe('search');
        expect(pickSearchTool([{ name: 'memory_search' }, { name: 'search_memories' }])).toBeUndefined();
        expect(pickFetchTool([{ name: 'fetch' }, { name: 'web_fetch' }])?.name).toBe('web_fetch');
        expect(pickFetchTool([{ name: 'read_file' }])).toBeUndefined();
    });
});

describe('parseSearchResult', () => {
    it('reads JSON rows from the text', () => {
        const r = parseSearchResult(
            text(JSON.stringify({ results: [{ title: 'A', url: 'https://a.test', snippet: 'sa', content: '# A' }, { title: 'no url' }] })),
            'q'
        );
        expect(r).toEqual([{ title: 'A', url: 'https://a.test', snippet: 'sa', markdown: '# A' }]);
    });

    it('prefers structuredContent rows', () => {
        const r = parseSearchResult({ ...text('ignored'), structuredContent: { web: { results: [{ name: 'B', link: 'https://b.test' }] } } }, 'q');
        expect(r).toEqual([{ title: 'B', url: 'https://b.test', snippet: undefined, markdown: undefined }]);
    });

    it('keeps plain text as one result', () => {
        expect(parseSearchResult(text('It rains.'), 'q')).toEqual([{ title: 'q', url: '', snippet: 'It rains.' }]);
    });

    it('reads the pages a text lists', () => {
        expect(parseSearchResult(text('1. A — https://a.test\nabout a\n\n2. B — https://b.test'), 'q')).toEqual([
            { title: 'A', url: 'https://a.test', snippet: 'about a', markdown: undefined },
            { title: 'B', url: 'https://b.test', snippet: undefined, markdown: undefined },
        ]);
    });

    it('keeps an answer beside its sources, past the limit too', () => {
        const r = parseSearchResult(text('It rains.\n\nSources:\n- A — https://a.test\n- B — https://b.test'), 'q');
        expect(r.map(p => p.url)).toEqual(['https://a.test', 'https://b.test', '']);
        expect(capSearchResults(r, 1)).toEqual([
            { title: 'A', url: 'https://a.test', snippet: undefined, markdown: undefined },
            { title: 'q', url: '', snippet: 'It rains.' },
        ]);
    });

    it('throws an error result', () => {
        expect(() => parseSearchResult(text('quota exceeded', true), 'q')).toThrow('quota exceeded');
    });
});

describe('calls', () => {
    it('searches with the argument names the tool declares', async () => {
        tools.set('magpie', [{ name: 'web_search', inputSchema: { properties: { q: {}, count: {} } } }]);
        callTool.mockResolvedValue(text(JSON.stringify([{ title: 'A', url: 'https://a.test' }])));
        const r = await mcpWebSearch('magpie', 'hello', 5);
        expect(callTool).toHaveBeenCalledWith('magpie', 'web_search', { q: 'hello', count: 5 });
        expect(r).toEqual([{ title: 'A', url: 'https://a.test', snippet: undefined, markdown: undefined }]);
    });

    it('answers null without a search or fetch tool', async () => {
        tools.set('other', [{ name: 'read_file' }]);
        expect(await mcpWebSearch('other', 'x', 5)).toBeNull();
        expect(await mcpWebFetch('other', 'https://a.test')).toBeNull();
        expect(callTool).not.toHaveBeenCalled();
    });

    it('fetches the page text', async () => {
        tools.set('magpie', [{ name: 'web_fetch', inputSchema: { properties: { url: {} } } }]);
        callTool.mockResolvedValue(text('# Page'));
        expect(await mcpWebFetch('magpie', 'https://a.test')).toBe('# Page');
        expect(callTool).toHaveBeenCalledWith('magpie', 'web_fetch', { url: 'https://a.test' });
    });

    it('wraps a single URL for fetch tools that declare urls, such as Exa', async () => {
        const inputSchema = { properties: { urls: { type: 'array', items: { type: 'string' } } }, required: ['urls'] };
        tools.set('exa', [{ name: 'web_fetch_exa', inputSchema }]);
        callTool.mockResolvedValue(text('# Page'));
        expect(await mcpWebFetch('exa', 'https://a.test')).toBe('# Page');
        expect(callTool).toHaveBeenCalledTimes(1);
        expect(callTool).toHaveBeenCalledWith('exa', 'web_fetch_exa', { urls: ['https://a.test'] });
    });

    it('stops waiting when the turn is aborted', async () => {
        tools.set('magpie', [{ name: 'web_search' }]);
        callTool.mockReturnValue(new Promise(() => {}));
        const ac = new AbortController();
        const p = mcpWebSearch('magpie', 'x', 5, ac.signal);
        ac.abort();
        await expect(p).rejects.toThrow('aborted');
    });
});
