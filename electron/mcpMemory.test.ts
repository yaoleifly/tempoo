import { beforeEach, describe, expect, it, vi } from 'vitest';

let settings: unknown = null;
const tools = new Map<string, Array<{ name: string; inputSchema?: { properties?: Record<string, unknown> } }>>();
const callTool = vi.fn();
const workspaces: Record<string, Record<string, unknown>> = {
    wa: { path: '/code/a' },
    wt: { path: '/code/a-fix', isWorktree: true, parentWorkspaceId: 'wa' },
    ws: { path: '/chats/1', isSession: true },
    wr: { path: '/srv/r', remoteHostId: 'h1' },
};

vi.mock('./database-sqlite', () => ({
    databaseService: {
        getSettings: () => (settings ? { settingsData: JSON.stringify(settings) } : null),
        getThreadById: (id: string) => ({ workspaceId: id.replace(/^t/, 'w') }),
        getWorkspaceById: (id: string) => workspaces[id],
    },
}));
vi.mock('./mcp-client', () => ({
    mcpClientManager: { getServerTools: (s: string) => tools.get(s) ?? [], callTool: (...a: unknown[]) => callTool(...a) },
}));

const { mcpMemoryServer, pickMemorySearchTool, parseMemoryResult, formatMcpMemories, mcpMemorySearch, projectFolderKey, threadProjectFolder } = await import('./mcpMemory');

const text = (t: string, isError = false) => ({ content: [{ type: 'text', text: t }], isError });

beforeEach(() => {
    settings = null;
    tools.clear();
    callTool.mockReset();
});

describe('mcpMemoryServer', () => {
    it('names the server only when MCP is the memory source', () => {
        expect(mcpMemoryServer()).toBeNull();
        settings = { memory: { source: 'builtin', mcpServer: 'magpie' } };
        expect(mcpMemoryServer()).toBeNull();
        settings = { memory: { source: 'mcp', mcpServer: ' magpie ' } };
        expect(mcpMemoryServer()).toBe('magpie');
        settings = { memory: { source: 'mcp' } };
        expect(mcpMemoryServer()).toBeNull();
    });
});

describe('pickMemorySearchTool', () => {
    it('takes a memory search, never a web search', () => {
        expect(pickMemorySearchTool([{ name: 'web_search' }, { name: 'magpie-memory__memory_search' }])?.name).toBe('magpie-memory__memory_search');
        expect(pickMemorySearchTool([{ name: 'search_memories' }])?.name).toBe('search_memories');
        expect(pickMemorySearchTool([{ name: 'recall' }])?.name).toBe('recall');
        expect(pickMemorySearchTool([{ name: 'web_search' }, { name: 'memory_save' }])).toBeUndefined();
    });
});

describe('parseMemoryResult', () => {
    it('reads rows from JSON text and structuredContent', () => {
        expect(parseMemoryResult(text(JSON.stringify({ memories: [{ id: 'm1', content: 'likes tea' }, { id: 2, text: 'lives in Hangzhou' }, { id: 3 }] })))).toEqual([
            { id: 'm1', content: 'likes tea' },
            { id: '2', content: 'lives in Hangzhou' },
        ]);
        expect(parseMemoryResult({ ...text('ignored'), structuredContent: { results: ['a', 'b'] } })).toEqual([
            { id: 'mcp-0', content: 'a' },
            { id: 'mcp-1', content: 'b' },
        ]);
    });

    it('keeps plain text as one memory, and nothing as none', () => {
        expect(parseMemoryResult(text('- likes tea\n- lives in Hangzhou'))).toEqual([{ id: 'mcp-0', content: '- likes tea\n- lives in Hangzhou' }]);
        expect(parseMemoryResult(text(''))).toEqual([]);
        expect(() => parseMemoryResult(text('not connected', true))).toThrow('not connected');
    });

    it('frames them as the turn context', () => {
        expect(formatMcpMemories('magpie', [])).toBe('');
        const ctx = formatMcpMemories('magpie', [
            { id: '1', content: 'likes tea' },
            { id: '2', content: 'lives in Hangzhou' },
        ]);
        expect(ctx).toContain('## Relevant Memories');
        expect(ctx).toContain('1. likes tea\n2. lives in Hangzhou');
    });
});

describe('mcpMemorySearch', () => {
    it('searches with the argument names the tool declares', async () => {
        tools.set('magpie', [{ name: 'memory_search', inputSchema: { properties: { query: {}, limit: {}, kind: {} } } }]);
        callTool.mockResolvedValue(text(JSON.stringify([{ id: 'a', content: 'A' }, { id: 'b', content: 'B' }, { id: 'c', content: 'C' }])));
        expect(await mcpMemorySearch('magpie', 'tea?', 2)).toEqual([
            { id: 'a', content: 'A' },
            { id: 'b', content: 'B' },
        ]);
        expect(callTool).toHaveBeenCalledWith('magpie', 'memory_search', { query: 'tea?', limit: 2 });
    });

    it("names the project's folder when the tool takes one, and asks without it when refused", async () => {
        const project = { type: 'string', description: 'Another project: its folder on this computer' };
        tools.set('magpie', [{ name: 'memory_search', inputSchema: { properties: { query: {}, project } } }]);
        callTool.mockResolvedValue(text('kept'));
        expect(await mcpMemorySearch('magpie', 'x', 5, undefined, '/code/a')).toEqual([{ id: 'mcp-0', content: 'kept' }]);
        expect(callTool.mock.calls.map(c => c[2])).toEqual([{ query: 'x', project: '/code/a' }]);

        callTool.mockReset();
        callTool.mockResolvedValueOnce(text("isn't a folder on this computer", true)).mockResolvedValueOnce(text('global'));
        expect(await mcpMemorySearch('magpie', 'x', 5, undefined, '/code/a')).toEqual([{ id: 'mcp-0', content: 'global' }]);
        expect(callTool.mock.calls.map(c => c[2])).toEqual([{ query: 'x', project: '/code/a' }, { query: 'x' }]);
    });

    it('takes a bare project for a folder only when it says so', () => {
        expect(projectFolderKey({ project: { description: 'Project name' } })).toBeUndefined();
        expect(projectFolderKey({ project: { description: 'its folder' } })).toBe('project');
        expect(projectFolderKey({ query: {}, projectPath: {} })).toBe('projectPath');
        expect(projectFolderKey({ project: null })).toBeUndefined();
    });

    it("finds a chat's project folder", () => {
        expect(threadProjectFolder('ta')).toBe('/code/a');
        expect(threadProjectFolder('tt')).toBe('/code/a');
        for (const t of ['ts', 'tr', 'tnone', 'default']) expect(threadProjectFolder(t)).toBeUndefined();
    });

    it('answers null without a memory search tool', async () => {
        tools.set('magpie', [{ name: 'web_search' }]);
        expect(await mcpMemorySearch('magpie', 'x', 5)).toBeNull();
        expect(callTool).not.toHaveBeenCalled();
    });

    it('stops waiting for a slow server', async () => {
        tools.set('magpie', [{ name: 'memory_search' }]);
        callTool.mockReturnValue(new Promise(() => {}));
        await expect(mcpMemorySearch('magpie', 'x', 5, 20)).rejects.toThrow('did not answer');
    });
});
