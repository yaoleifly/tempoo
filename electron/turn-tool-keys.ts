/**
 * go-bridge(turntools) parts 2 and 3: which tools a turn wants and which
 * start active (op "keys"), and the names and order of the turn's tool
 * catalog (op "catalog"), are the Go server's (server-go/internal/turntools/turn.go).
 *
 * The Go server puts ALMA_GO_TURN_TOOLS_KEYS_URL and
 * ALMA_GO_TURN_TOOLS_CATALOG_URL in Node's env (unless
 * ALMA_NODE_TURN_TOOLS_KEYS=1 / ALMA_NODE_TURN_TOOLS_CATALOG=1). Node POSTs
 * to /__alma_go/turn/tools and gets {"result": ...} or {"fallback": reason};
 * on a fallback, or a failed request, this process's own reading runs.
 *
 * Go reads the thread's earlier picks (every message's
 * metadata.autoSelectedTools, and metadata.loadedTools: the tools earlier
 * turns ended with active), the thread's artifact mode and headless flag,
 * the PTC switch and its own MCP state; Node sends what only this turn
 * knows (the analysis result, the turn's ToolSearch parts, the skills'
 * required tools, the catalog's keys). ACP turns stay here.
 */
import { mergeAutoSelection } from './autoSelectionOrder';
import { ALL_ANALYZABLE_TOOL_KEYS, type AnalyzableToolKey } from './tool-analysis';
import { buildInitialActiveTools, earlierLoadedTools } from './tools/activeToolSet';

export type TurnToolKeysRequest = {
    threadId: string;
    /** opts.toolKeys ?? []. */
    toolKeys: string[];
    auto: boolean;
    analysisTools: string[] | null | undefined;
    analysisMcpTools: string[] | null | undefined;
    enabledMCPServerIds: string[];
    /** The MCP tools of the enabled servers (mcpToolsForAnalysis). */
    mcpToolsForAnalysis: Array<{ id: string; serverName: string }>;
    /** The MCP state mcpToolsForAnalysis was read from (-1: Node owns MCP). */
    mcpSeq: number;
    /** The thread's earlier messages' metadata (Node's own reading only). */
    threadMessages: () => Array<{ metadata?: unknown }>;
    toDnsFormat: (name: string) => string;
    messages: Array<{ parts?: unknown }>;
    acp: boolean;
    artifacts: boolean;
    noTools: boolean;
    headless: boolean;
    /** turnSkillsResult.requiredTools when the turn has skills, else []. */
    skillRequiredTools: string[];
    /** Tools in skillRequiredTools introduced solely by auto-selected skills (held back on long threads). */
    skillAutoTools?: string[];
    /** Subset of skillAutoTools from this turn's newly picked skills (named in laterTools when held back). */
    skillPickedTools?: string[];
    /** Object.keys(selectedTools), or null without tools. */
    catalog: string[] | null;
    ptc: () => boolean;
};

/**
 * An MCP server with more tools than this has only the tools picked for the
 * thread sent, not all of them; ToolSearch finds the rest (Discord: kenton:
 * one pick from a 150-tool server put 161 tool definitions, ~58k tokens, on
 * every request of the thread). A smaller server comes whole, as before.
 * Mirrored in server-go/internal/turnkeys (WholeServerMaxTools).
 */
export const WHOLE_SERVER_MAX_TOOLS = 12;

/**
 * From this context on, a tool the tool model newly picks isn't added to the
 * request. The tools come first in the prompt, so one more tool makes the
 * provider read the whole conversation again instead of taking it from its
 * cache (GitHub #670); below it that costs less than the ToolSearch step the
 * model needs to load the tool itself. The message names the picks instead
 * (laterToolsBlock). Mirrored in server-go/internal/turnkeys (LongThreadTokens).
 */
export const LONG_THREAD_TOKENS = 32_000;

/** How many held-back picks the message names. */
const LATER_TOOLS_NAMED = 12;

/** The turn context's `once` block naming the held-back picks ('' without any). Mirrored in turnprep.LaterToolsBlock. */
export function laterToolsBlock(tools: string[] | undefined): string {
    if (!tools?.length) return '';
    return `<tools_to_load>\nThese tools may fit this message and are not loaded yet: ${tools.slice(0, LATER_TOOLS_NAMED).join(', ')}.\nIf you need one, load it with ToolSearch.\n</tools_to_load>`;
}

/**
 * The context the newest reply held, when it ran on Alma's tool list
 * (loadedTools) and is still in the conversation as it was; else 0.
 */
export function heldContext(metadata: unknown[]): number {
    let held = 0;
    for (const raw of metadata) {
        const m = raw as { usage?: { inputTokens?: unknown } | null; loadedTools?: unknown; isCompacted?: unknown } | null | undefined;
        const input = m?.usage?.inputTokens;
        if (typeof input === 'number' && input > 0) held = Array.isArray(m?.loadedTools) && !m?.isCompacted ? input : 0;
    }
    return held;
}

type McpServer = { dns: string; tools: Set<string> };
type McpServers = { byTool: Map<string, McpServer> };

function mcpServers(mcpTools: Array<{ id: string; serverName: string }>, toDns: (name: string) => string): McpServers {
    const byDns = new Map<string, McpServer>();
    const byTool = new Map<string, McpServer>();
    for (const t of mcpTools) {
        const dns = toDns(t.serverName);
        let server = byDns.get(dns);
        if (!server) byDns.set(dns, (server = { dns, tools: new Set() }));
        server.tools.add(t.id);
        byTool.set(t.id, server);
    }
    return { byTool };
}

function isLargeServer(server: McpServer): boolean {
    return server.tools.size > WHOLE_SERVER_MAX_TOOLS;
}

/**
 * A row's tool list without the large servers it names (nearly) whole: rows
 * written under the whole-server rule list every tool of the server, which
 * were never picks, and carrying them on would keep the thread's list at
 * full size.
 */
export function withoutExpandedLargeServers(list: string[], servers: McpServers): string[] {
    const counts = new Map<McpServer, number>();
    for (const t of list) {
        const server = servers.byTool.get(t);
        if (server && isLargeServer(server)) counts.set(server, (counts.get(server) ?? 0) + 1);
    }
    const expanded = new Set([...counts].filter(([server, n]) => n > WHOLE_SERVER_MAX_TOOLS && n >= server.tools.size * 0.8).map(([server]) => server));
    if (expanded.size === 0) return list;
    return list.filter(t => {
        const server = servers.byTool.get(t);
        return !server || !expanded.has(server);
    });
}

function withoutExpandedLoadedTools(metadata: unknown, servers: McpServers): unknown {
    const loaded = (metadata as { loadedTools?: unknown } | null | undefined)?.loadedTools;
    if (!Array.isArray(loaded)) return metadata;
    const strings = loaded.filter((t): t is string => typeof t === 'string');
    const kept = withoutExpandedLargeServers(strings, servers);
    return kept === strings ? metadata : { loadedTools: kept };
}

/** laterTools: this turn's new picks a long thread names instead of loading (LONG_THREAD_TOKENS). */
export type TurnToolKeys = { effectiveToolKeys: string[]; initialActiveTools: string[] | undefined; laterTools?: string[] };

let keysURL = '';
let catalogURL = '';
let secret = '';

export function useGoTurnToolKeys(keys: string, catalog: string, bridgeSecret: string): void {
    secret = bridgeSecret;
    keysURL = bridgeSecret ? keys : '';
    catalogURL = bridgeSecret ? catalog : '';
}

async function post<T>(base: string, body: Record<string, unknown>): Promise<T | null> {
    try {
        const res = await fetch(base + '/__alma_go/turn/tools', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': secret },
            body: JSON.stringify(body),
        });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const out = (await res.json()) as { result?: T; fallback?: string };
        if (out.result) return out.result;
        console.warn(`[GoTurnTools] ${body.op} fallback:`, out.fallback);
    } catch (err) {
        console.warn(`[GoTurnTools] ${body.op} bridge failed:`, err instanceof Error ? err.message : err);
    }
    return null;
}

/** The turn's tool-ToolSearch parts, or null when a message's parts are not a list of objects. */
function toolSearchParts(messages: Array<{ parts?: unknown }>): unknown[] | null {
    const out: unknown[] = [];
    for (const msg of messages) {
        if (!msg.parts) continue;
        if (!Array.isArray(msg.parts)) return null;
        for (const part of msg.parts) {
            if (!part || typeof part !== 'object') return null;
            if ((part as { type?: unknown }).type === 'tool-ToolSearch') out.push(part);
        }
    }
    return out;
}

/** Op "keys"' body less op and catalog, or null when this process reads the keys itself. */
function keysBody(req: Omit<TurnToolKeysRequest, 'catalog'>): Record<string, unknown> | null {
    const parts = keysURL && !req.acp ? toolSearchParts(req.messages) : null;
    if (!parts) return null;
    return {
        threadId: req.threadId,
        toolKeys: req.toolKeys,
        auto: req.auto,
        analysisTools: req.analysisTools ?? null,
        analysisMcpTools: req.analysisMcpTools ?? null,
        enabledMCPServerIds: req.enabledMCPServerIds,
        mcpSeq: req.mcpSeq,
        toolSearchParts: parts,
        noTools: req.noTools,
        skillRequiredTools: req.skillRequiredTools,
        ...(req.skillAutoTools?.length ? { skillAutoTools: req.skillAutoTools } : {}),
        ...(req.skillPickedTools?.length ? { skillPickedTools: req.skillPickedTools } : {}),
    };
}

/** Go's keys answer as Node applies it, or null when it is not one. */
function goKeys(r: { effectiveToolKeys?: unknown; initialActiveTools?: unknown; laterTools?: unknown } | null | undefined): TurnToolKeys | null {
    if (!r || !Array.isArray(r.effectiveToolKeys)) return null;
    console.log('[GoTurnTools] effectiveToolKeys:', r.effectiveToolKeys);
    return {
        effectiveToolKeys: r.effectiveToolKeys as string[],
        initialActiveTools: Array.isArray(r.initialActiveTools) ? (r.initialActiveTools as string[]) : undefined,
        ...(Array.isArray(r.laterTools) && r.laterTools.length > 0 ? { laterTools: r.laterTools as string[] } : {}),
    };
}

export async function buildTurnToolKeys(req: TurnToolKeysRequest): Promise<TurnToolKeys> {
    const body = keysBody(req);
    if (body) {
        const r = goKeys(await post<{ effectiveToolKeys: string[]; initialActiveTools: string[] | null; laterTools?: string[] }>(keysURL, { op: 'keys', ...body, catalog: req.catalog }));
        if (r) return r;
    }
    return turnToolKeys(req);
}

/**
 * request build R7b2: whether a Go-driven turn can ask Go for its catalog
 * and keys in one turn_tools frame (both ops are Go's).
 */
export function goTurnToolsFrameOn(): boolean {
    return !!keysURL && !!catalogURL;
}

/** request build R7b2: the turn_tools frame's sections (the catalog's body, and the keys' when Go reads them). */
export function goTurnToolsFrame(
    req: Omit<TurnToolKeysRequest, 'catalog'>,
    pluginTools: string[],
    catalogMcpSeq: number,
    dropSkill: boolean
): { catalog: Record<string, unknown>; keys?: Record<string, unknown>; dropSkill?: true } {
    const keys = keysBody(req);
    return {
        catalog: { threadId: req.threadId, pluginTools, mcpSeq: catalogMcpSeq },
        ...(keys ? { keys } : {}),
        ...(dropSkill ? { dropSkill: true as const } : {}),
    };
}

/**
 * request build R7b2: the keys Go answered in turn_tools, when they were
 * worked out from this catalog (the names Go's catalog left, less a gated
 * Skill); otherwise the usual reading (op "keys", or this process's own).
 */
export async function turnToolKeysFromFrame(
    req: TurnToolKeysRequest,
    answer: { result?: unknown } | undefined,
    goNames: string[] | null
): Promise<TurnToolKeys> {
    const catalog = req.catalog ?? [];
    const same = !!goNames && !!req.catalog && goNames.length === catalog.length && goNames.every((n, i) => n === catalog[i]);
    if (same && answer) {
        const r = 'result' in answer ? goKeys(answer.result as { effectiveToolKeys?: unknown; initialActiveTools?: unknown; laterTools?: unknown }) : null;
        if (r) return r;
        // Go answered for this very catalog and could not: as after op "keys"' fallback.
        console.warn('[GoTurnTools] keys fallback:', (answer as { fallback?: unknown }).fallback);
        return turnToolKeys(req);
    }
    return buildTurnToolKeys(req);
}

/** This process's own reading (the fallback, and ACP turns). */
export function turnToolKeys(req: TurnToolKeysRequest): TurnToolKeys {
    let effectiveToolKeys: string[] = req.toolKeys;
    // The metadata of the thread's rows (auto selection only), read once.
    const earlierMetadata = req.auto ? req.threadMessages().map(msg => msg.metadata) : [];
    // This turn's new picks, held back while the thread is long (LONG_THREAD_TOKENS).
    let later: string[] = [];
    let longThread = false;
    let longThreadLoaded: Set<string> | null = null;
    if (req.auto) {
        // Earlier turns' picks are kept even when this turn's analysis failed
        // or had no text: dropping them shrank the tool list and lost the prompt cache.
        console.log('[AutoToolSelection] Enabled MCP servers:', req.enabledMCPServerIds);
        console.log(
            '[AutoToolSelection] MCP tools for analysis:',
            req.mcpToolsForAnalysis.map(t => t.id)
        );
        const enabledServerIdDnsSet = new Set(req.enabledMCPServerIds.map(req.toDnsFormat));

        // Merge with previously accumulated tools from this thread's messages
        // (earlier picks first, see mergeAutoSelection)
        const earlierBuiltInTools: AnalyzableToolKey[] = [];
        const accumulatedMcpTools = new Set<string>();
        const selectedMcpServerNames = new Set<string>();
        const pickedLargeServerTools = new Set<string>();
        const servers = mcpServers(req.mcpToolsForAnalysis, req.toDnsFormat);
        // A pick from a small server brings the whole server; from a large
        // one only the tool picked (Discord: kenton).
        const addMcpPick = (tool: string): void => {
            const server = servers.byTool.get(tool);
            if (server && isLargeServer(server)) pickedLargeServerTools.add(tool);
            else selectedMcpServerNames.add(server?.dns ?? tool.split('__')[0]);
        };

        for (const raw of earlierMetadata) {
            const metadata = raw as { autoSelectedTools?: string[] } | undefined;
            if (metadata?.autoSelectedTools) {
                for (const tool of withoutExpandedLargeServers(metadata.autoSelectedTools, servers)) {
                    if (ALL_ANALYZABLE_TOOL_KEYS.includes(tool as AnalyzableToolKey)) {
                        earlierBuiltInTools.push(tool as AnalyzableToolKey);
                    } else if (tool.includes('__')) {
                        // MCP tool format: dnsServerName__toolName
                        const dnsServerName = tool.split('__')[0];
                        if (enabledServerIdDnsSet.has(dnsServerName)) addMcpPick(tool);
                    }
                }
            }
        }

        let builtInPicks = req.analysisTools;
        let mcpPicks = req.analysisMcpTools ?? [];
        if (!req.acp && !req.noTools && req.catalog?.includes('ToolSearch') && heldContext(earlierMetadata) >= LONG_THREAD_TOKENS) {
            longThread = true;
            const loaded = new Set(earlierLoadedTools(earlierMetadata.map(m => withoutExpandedLoadedTools(m, servers)), new Set(req.catalog)));
            longThreadLoaded = loaded;
            const hadBuiltIn = (t: string): boolean => earlierBuiltInTools.includes(t as AnalyzableToolKey) || loaded.has(t);
            const hadMcp = (t: string): boolean => {
                const server = servers.byTool.get(t);
                if (!server) return selectedMcpServerNames.has(t.split('__')[0]);
                if (isLargeServer(server)) return pickedLargeServerTools.has(t) || loaded.has(t);
                return selectedMcpServerNames.has(server.dns) || [...server.tools].every(n => loaded.has(n));
            };
            later = [...(builtInPicks ?? []).filter(t => !hadBuiltIn(t)), ...mcpPicks.filter(t => !hadMcp(t))];
            builtInPicks = builtInPicks?.filter(hadBuiltIn);
            mcpPicks = mcpPicks.filter(hadMcp);
        }
        const accumulatedBuiltInTools = mergeAutoSelection(earlierBuiltInTools, builtInPicks);
        for (const toolId of mcpPicks) addMcpPick(toolId);

        // Expand accumulated MCP tools: every tool of a selected (small) server, the picked tools of a large one
        for (const mcpTool of req.mcpToolsForAnalysis) {
            if (selectedMcpServerNames.has(req.toDnsFormat(mcpTool.serverName)) || pickedLargeServerTools.has(mcpTool.id)) {
                accumulatedMcpTools.add(mcpTool.id);
            }
        }

        // Combine built-in and MCP tools
        effectiveToolKeys = [...accumulatedBuiltInTools, ...Array.from(accumulatedMcpTools)];
        console.log('Accumulated tools for thread:', effectiveToolKeys);
    }

    // Skip tool injection for ACP providers - they manage their own tools via MCP
    if (!req.acp && req.artifacts) {
        // Auto-inject artifact tools when artifact mode is enabled
        const artifactTools = ['Write', 'Edit', 'Read', 'Glob', 'Bash', 'Skill'];
        for (const tool of artifactTools) {
            if (!effectiveToolKeys.includes(tool)) {
                effectiveToolKeys.push(tool);
            }
        }
        console.log('Effective tool keys after artifact injection:', effectiveToolKeys);
    }

    // Tools discovered via ToolSearch in earlier steps stay available in this turn.
    const discoveredToolIds = new Set<string>();
    for (const msg of req.messages) {
        if (msg.parts) {
            for (const part of msg.parts as Array<{ type?: string; state?: string; output?: { tools?: Array<{ id: string }> } }>) {
                if (part.type === 'tool-ToolSearch' && part.state === 'output-available' && part.output?.tools) {
                    for (const tool of part.output.tools) {
                        discoveredToolIds.add(tool.id);
                    }
                }
            }
        }
    }
    if (discoveredToolIds.size > 0) {
        for (const toolId of discoveredToolIds) {
            if (!effectiveToolKeys.includes(toolId)) {
                effectiveToolKeys.push(toolId);
            }
        }
        console.log('[ToolSearch] Merged discovered tools into effectiveToolKeys:', Array.from(discoveredToolIds));
    }

    if (req.acp || req.noTools) return { effectiveToolKeys, initialActiveTools: undefined };

    // Skills use CLI commands via Bash (skill-first architecture): Bash + Skill,
    // plus each skill's allowedTools. On a long thread (LONG_THREAD_TOKENS), tools
    // introduced solely by auto-selected skills are held back into laterTools like
    // guessed tools so the wire tool list stays stable and keeps its prompt cache.
    const autoSkillTools = longThread && req.skillAutoTools?.length ? new Set(req.skillAutoTools) : null;
    const pickedSkillTools = longThread && req.skillPickedTools?.length ? new Set(req.skillPickedTools) : null;
    const injectedSkillTools: string[] = [];
    for (const tool of new Set(req.skillRequiredTools)) {
        if (autoSkillTools?.has(tool) && !effectiveToolKeys.includes(tool) && !longThreadLoaded?.has(tool)) {
            if (pickedSkillTools?.has(tool) && !later.includes(tool)) later.push(tool);
            continue;
        }
        injectedSkillTools.push(tool);
        if (!effectiveToolKeys.includes(tool)) {
            effectiveToolKeys.push(tool);
        }
    }
    if (injectedSkillTools.length > 0) console.log('[Skills] Auto-injected skill-required tools:', injectedSkillTools);

    // ALWAYS set a small activeTools set — even when auto-selection picked
    // nothing (effectiveToolKeys empty). If activeTools is left undefined the
    // AI SDK ships the ENTIRE catalog (ai@6 index.mjs prepareToolsAndToolChoice:
    // `activeTools != null ? filter : all`), i.e. ~145 tools, which both wastes
    // tokens and trips Anthropic's "too many tools → third-party" billing check
    // on the claude-subscription provider. ToolSearch is always present so the
    // model can dynamically activate anything not in the initial set.
    // Single source of truth (electron/tools/activeToolSet.ts) — see PM-011, PM-126.
    // ...and every tool an earlier turn ended with active (metadata.loadedTools,
    // read off the rows: a compaction drops their ToolSearch parts from
    // turn.messages) still in the catalog: the wire's tool list only grows
    // within a thread, as the prompt cache needs (activeToolSet.ts turnLoadedTools).
    let initialActiveTools: string[] | undefined;
    if (req.catalog) {
        const catalog = new Set(req.catalog);
        const servers = mcpServers(req.mcpToolsForAnalysis, req.toDnsFormat);
        const loaded = earlierLoadedTools(earlierMetadata.map(m => withoutExpandedLoadedTools(m, servers)), catalog).filter(name => !effectiveToolKeys.includes(name));
        if (loaded.length > 0) console.log('[AutoToolSelection] Tools loaded on earlier turns kept active:', loaded);
        initialActiveTools = buildInitialActiveTools([...effectiveToolKeys, ...loaded], catalog, req.ptc(), { headless: req.headless });
        const active = new Set(initialActiveTools);
        later = later.filter(name => catalog.has(name) && !active.has(name));
        if (later.length > 0) {
            console.log('[AutoToolSelection] Long thread: new picks named, not loaded:', later);
            return { effectiveToolKeys, initialActiveTools, laterTools: later };
        }
    }
    return { effectiveToolKeys, initialActiveTools };
}

export type TurnCatalogEntry = { name: string; from: 'builtin' | 'mcp' | 'plugin' | 'ptc'; builtin?: string };

/** Go's catalog for the thread: the pre-filter map's order and the final names, or null to resolve here. */
export async function goTurnCatalog(threadId: string | undefined, pluginTools: string[], mcpSeq: number): Promise<{ all: TurnCatalogEntry[]; tools: string[] } | null> {
    if (!catalogURL) return null;
    const r = await post<{ all: TurnCatalogEntry[]; tools: string[] }>(catalogURL, { op: 'catalog', threadId: threadId ?? '', pluginTools, mcpSeq });
    return r && Array.isArray(r.all) && Array.isArray(r.tools) ? r : null;
}
