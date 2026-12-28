/**
 * Memory from a connected MCP server (Discord: xinmm), for Settings → Memory
 * → Memory source → MCP server: each turn's memory retrieval asks that
 * server's own memory search (e.g. Magpie's memory_search) with the user's
 * message, in place of Alma's built-in memories, and Alma's own extraction
 * stays off, so one memory system answers instead of two.
 */
import { databaseService } from './database-sqlite';
import { mcpClientManager } from './mcp-client';
import { mcpText } from './tools/mcpWeb';

type ToolLike = { name: string; inputSchema?: { properties?: Record<string, unknown> } };

export interface McpMemory {
    id: string;
    content: string;
}

/** The server Settings → Memory names, when an MCP server is the memory source. */
export function mcpMemoryServer(): string | null {
    try {
        const settings = databaseService.getSettings();
        const memory = settings?.settingsData ? JSON.parse(settings.settingsData)?.memory : null;
        const name = typeof memory?.mcpServer === 'string' ? memory.mcpServer.trim() : '';
        return memory?.source === 'mcp' && name ? name : null;
    } catch {
        return null;
    }
}

/** The server's memory search tool: memory_search, search_memories, recall. */
export function pickMemorySearchTool(tools: ToolLike[]): ToolLike | undefined {
    return (
        tools.find(t => /memor(y|ies)[_-]?search|search[_-]?memor/i.test(t.name)) ??
        tools.find(t => /^(recall|recall_memories|retrieve_memories)$/i.test(t.name))
    );
}

function rowsOf(v: unknown): unknown[] | null {
    if (Array.isArray(v)) return v;
    if (v && typeof v === 'object') {
        for (const k of ['memories', 'results', 'items', 'data']) {
            const r = (v as Record<string, unknown>)[k];
            if (Array.isArray(r)) return r;
        }
    }
    return null;
}

/**
 * A memory search tool's answer as memories: its rows when it gives them
 * (structuredContent, or JSON text), else its text as one memory.
 */
export function parseMemoryResult(result: unknown): McpMemory[] {
    const structured = (result as { structuredContent?: unknown } | null)?.structuredContent;
    const text = mcpText(result);
    let rows = rowsOf(structured);
    if (!rows && /^[[{]/.test(text)) {
        try {
            rows = rowsOf(JSON.parse(text));
        } catch {}
    }
    if (rows) {
        const out: McpMemory[] = [];
        rows.forEach((row, i) => {
            if (typeof row === 'string' && row.trim()) {
                out.push({ id: `mcp-${i}`, content: row.trim() });
                return;
            }
            if (!row || typeof row !== 'object') return;
            const o = row as Record<string, unknown>;
            const content = ['content', 'text', 'memory', 'body', 'value'].map(k => o[k]).find(v => typeof v === 'string' && v.trim()) as string | undefined;
            if (!content) return;
            const id = typeof o.id === 'string' || typeof o.id === 'number' ? String(o.id) : `mcp-${i}`;
            out.push({ id, content: content.trim() });
        });
        return out;
    }
    return text ? [{ id: 'mcp-0', content: text }] : [];
}

/** The memories as the turn's context, the way formatMemoriesForContext frames Alma's own. */
export function formatMcpMemories(server: string, memories: McpMemory[]): string {
    if (memories.length === 0) return '';
    const lines = memories.length === 1 ? memories[0].content : memories.map((m, i) => `${i + 1}. ${m.content}`).join('\n');
    return `## Relevant Memories\nThe following are memories from ${server}, the memory the user chose, relevant to their message:\n\n${lines}\n\nUse these memories to give more personal and contextual answers. They are only what was found for this message, not everything ${server} remembers: when you need more, or something should be remembered, use ${server}'s own memory tools.`;
}

/**
 * The argument that names the project searched for as a folder. A bare
 * "project" counts only when its description speaks of a folder: elsewhere it
 * is a project's name, and a path there finds nothing.
 */
export function projectFolderKey(props: Record<string, unknown>): string | undefined {
    const description = (props.project as { description?: unknown } | null | undefined)?.description;
    if (typeof description === 'string' && /folder|director|path/i.test(description)) return 'project';
    return ['project_path', 'projectPath', 'project_dir', 'projectDir', 'workspace_path', 'workspacePath', 'cwd'].find(n => n in props);
}

/**
 * The folder of the project a chat belongs to, for a memory server that keeps
 * memories by folder: a worktree stands for its project; none for a chat with
 * no project, and for a folder on another computer.
 */
export function threadProjectFolder(threadId: string): string | undefined {
    try {
        let ws = databaseService.getThreadById(threadId)?.workspaceId ?? '';
        for (let i = 0; ws && ws !== 'default' && i < 8; i++) {
            const w = databaseService.getWorkspaceById(ws);
            if (!w || w.isTemporary || w.isSession) return undefined;
            if (!w.isWorktree || !w.parentWorkspaceId || w.parentWorkspaceId === ws) return w.remoteHostId ? undefined : w.path || undefined;
            ws = w.parentWorkspaceId;
        }
    } catch {}
    return undefined;
}

/**
 * Search the chosen server's memory; null when it has no memory search tool.
 * The reply waits for this, so a server slower than timeoutMs answers nothing.
 * projectFolder is passed on when the tool takes a project's folder, so that
 * project's own memories are found too (Discord: jym).
 */
export async function mcpMemorySearch(server: string, query: string, limit: number, timeoutMs = 8000, projectFolder?: string): Promise<McpMemory[] | null> {
    const tool = pickMemorySearchTool(mcpClientManager.getServerTools(server) as ToolLike[]);
    if (!tool) return null;
    const props = tool.inputSchema?.properties ?? {};
    const args: Record<string, unknown> = { [['query', 'q', 'text', 'search'].find(n => n in props) ?? 'query']: query };
    const limitKey = ['limit', 'max_results', 'maxResults', 'top_k', 'topK', 'count'].find(n => n in props);
    if (limitKey) args[limitKey] = limit;
    const projectKey = projectFolder ? projectFolderKey(props) : undefined;
    if (projectKey) args[projectKey] = projectFolder;
    console.log(`[Memory] Using MCP server ${server}: ${tool.name}`);
    let isLate = false;
    const ask = async () => {
        let timer: ReturnType<typeof setTimeout> | undefined;
        const late = new Promise<never>((_, reject) => {
            timer = setTimeout(() => {
                isLate = true;
                reject(new Error(`${server} did not answer within ${Math.round(timeoutMs / 1000)}s`));
            }, timeoutMs);
        });
        try {
            const result = await Promise.race([mcpClientManager.callTool(server, tool.name, { ...args }), late]);
            return parseMemoryResult(result).slice(0, Math.max(limit, 1));
        } finally {
            clearTimeout(timer);
        }
    };
    try {
        return await ask();
    } catch (error) {
        // A server that can't take the folder (one on another computer)
        // still has the memories that belong to no project.
        if (!projectKey || isLate) throw error;
        console.warn(`[Memory] ${server} didn't take the project folder, asking without it:`, error);
        delete args[projectKey];
        return await ask();
    }
}
