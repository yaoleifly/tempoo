/**
 * Project cards — a project (workspace) as a resumable work scene.
 *
 * The card is the stable entry a months-long project never had while its
 * threads piled up in the sidebar: what this project IS, where it stands,
 * where to pick it up — plus resident collaborators, run defaults and
 * (optionally) a capability boundary.
 *
 *   card   = brief / current focus / resume pointers (alma:// URIs)
 *   config = preferred agents & skills, default model/effort/tools/MCP,
 *            "restricted" allow-lists, saved completion templates
 *
 * Discipline (same as pins and crystallization): CONFIRMED card state and
 * project config are the USER's. An agent may PROPOSE a card update
 * (`alma project card propose`, stored as `proposal`, shown as a pending
 * diff in the UI) but can never write the confirmed fields — the CLI
 * refuses under ALMA_TOOL_CALL_ID and the generic workspace-update route
 * drops these columns.
 *
 * Boundary honesty: `restricted` is a capability ALLOW-LIST enforced where
 * tool sets are assembled (main generation, ad-hoc /api/tools/invoke) and at
 * Task delegation. It is not a filesystem sandbox — shells can still leave
 * the folder; that is a separate engineering effort and is deliberately not
 * claimed here.
 */
import type { Application, Request, Response } from 'express';
import { renderAgentsMd } from './agentsMd';
import { databaseService } from './database-sqlite';
import { parseReferenceUri } from '../shared/lib/references/core';
import { resolveReference } from './references/registry';
import { additionalPathsOf, renderProjectFolders } from './projectFolders';

export interface ProjectResumePointer {
    uri: string;
    label: string;
    note?: string;
}

export interface ProjectCardProposal {
    brief?: string;
    focus?: string;
    resume?: ProjectResumePointer[];
    reason: string;
    proposedAt: string;
    /** Who proposed: thread id, 'cli', … — for the UI's provenance line. */
    source?: string;
}

export interface ProjectCard {
    /** What this project is (stable). */
    brief: string;
    /** Where the work currently stands (changes often). */
    focus: string;
    /** Where to pick it up — clickable alma:// pointers, not prose. */
    resume: ProjectResumePointer[];
    updatedAt?: string;
    confirmedAt?: string;
    /** Agent-proposed update awaiting the user's confirmation. */
    proposal?: ProjectCardProposal;
}

export interface ProjectRestrictions {
    /** Allow-lists. Empty/absent list = no restriction on that axis. */
    tools?: string[];
    mcpServers?: string[];
    models?: string[];
    agents?: string[];
    /** Skill names (always-inject plumbing skills ride along). */
    skills?: string[];
}

export interface ProjectCompletionTemplate {
    name: string;
    condition: string;
}

export interface ProjectConfig {
    /** Resident collaborators: preferred (not mandated) delegation targets. */
    preferredAgents?: string[];
    preferredSkills?: string[];
    defaultModel?: string;
    defaultReasoningEffort?: string;
    /** New chats in the project start in Fast mode (the priority service tier) (Discord: Lifesign). */
    defaultFastMode?: boolean;
    restricted?: ProjectRestrictions;
    completionTemplates?: ProjectCompletionTemplate[];
    updatedAt?: string;
}

const MAX_TEXT = 2000;
const MAX_LIST = 32;

function cleanText(v: unknown, max = MAX_TEXT): string {
    return typeof v === 'string' ? v.trim().slice(0, max) : '';
}

function cleanStringList(v: unknown): string[] | undefined {
    if (!Array.isArray(v)) return undefined;
    const out = v
        .filter((s): s is string => typeof s === 'string' && s.trim().length > 0)
        .map(s => s.trim())
        .slice(0, MAX_LIST);
    return out;
}

function cleanResume(v: unknown): ProjectResumePointer[] {
    if (!Array.isArray(v)) return [];
    const out: ProjectResumePointer[] = [];
    for (const p of v.slice(0, MAX_LIST)) {
        const uri = typeof (p as { uri?: unknown })?.uri === 'string' ? (p as { uri: string }).uri.trim() : '';
        const ref = parseReferenceUri(uri);
        if (!ref) continue;
        out.push({
            uri: ref.uri,
            label: cleanText((p as { label?: unknown }).label, 200) || ref.uri,
            note: cleanText((p as { note?: unknown }).note, 500) || undefined,
        });
    }
    return out;
}

// A pointer's label is what the card shows. The agent CLI (and older saves)
// fall back to the raw URI — or a pasted `@thread/<id>` — when no name was
// given, so the field read as `alma://thread/…`. Name those from the object.
function isRawResumeLabel(p: ProjectResumePointer): boolean {
    const label = p.label.trim();
    return !label || label === p.uri || label.startsWith('alma://') || label === p.uri.replace(/^alma:\/\//, '@');
}

async function nameResumePointers(pointers: ProjectResumePointer[], workspaceId: string): Promise<ProjectResumePointer[]> {
    return Promise.all(
        pointers.map(async p => {
            if (!isRawResumeLabel(p)) return p;
            try {
                const resolved = await resolveReference(p.uri, {}, { workspaceId });
                const title = resolved?.exists ? cleanText(resolved.title, 200) : '';
                return title ? { ...p, label: title } : p;
            } catch {
                // Unresolvable pointer keeps its URI label; the card still links.
                return p;
            }
        })
    );
}

async function nameCardPointers(card: ProjectCard, workspaceId: string): Promise<ProjectCard> {
    const resume = await nameResumePointers(card.resume, workspaceId);
    const proposalResume = card.proposal?.resume ? await nameResumePointers(card.proposal.resume, workspaceId) : undefined;
    return { ...card, resume, ...(card.proposal ? { proposal: { ...card.proposal, resume: proposalResume } } : {}) };
}

export function parseProjectCard(raw: string | null | undefined): ProjectCard | null {
    if (!raw) return null;
    try {
        const p = JSON.parse(raw) as Record<string, unknown>;
        const card: ProjectCard = {
            brief: cleanText(p.brief),
            focus: cleanText(p.focus),
            resume: cleanResume(p.resume),
            updatedAt: cleanText(p.updatedAt, 40) || undefined,
            confirmedAt: cleanText(p.confirmedAt, 40) || undefined,
        };
        const prop = p.proposal as Record<string, unknown> | undefined;
        if (prop && typeof prop === 'object') {
            card.proposal = {
                brief: cleanText(prop.brief) || undefined,
                focus: cleanText(prop.focus) || undefined,
                resume: Array.isArray(prop.resume) ? cleanResume(prop.resume) : undefined,
                reason: cleanText(prop.reason, 500),
                proposedAt: cleanText(prop.proposedAt, 40) || new Date().toISOString(),
                source: cleanText(prop.source, 100) || undefined,
            };
        }
        return card;
    } catch {
        return null;
    }
}

export function parseProjectConfig(raw: string | null | undefined): ProjectConfig | null {
    if (!raw) return null;
    try {
        const p = JSON.parse(raw) as Record<string, unknown>;
        const restricted = (p.restricted ?? {}) as Record<string, unknown>;
        const templates = Array.isArray(p.completionTemplates)
            ? (p.completionTemplates as unknown[])
                  .map(t => ({
                      name: cleanText((t as { name?: unknown })?.name, 100),
                      condition: cleanText((t as { condition?: unknown })?.condition, 1000),
                  }))
                  .filter(t => t.name && t.condition)
                  .slice(0, MAX_LIST)
            : undefined;
        const cfg: ProjectConfig = {
            preferredAgents: cleanStringList(p.preferredAgents),
            preferredSkills: cleanStringList(p.preferredSkills),
            defaultModel: cleanText(p.defaultModel, 200) || undefined,
            defaultReasoningEffort: cleanText(p.defaultReasoningEffort, 20) || undefined,
            defaultFastMode: p.defaultFastMode === true ? true : undefined,
            restricted: {
                tools: cleanStringList(restricted.tools),
                mcpServers: cleanStringList(restricted.mcpServers),
                models: cleanStringList(restricted.models),
                agents: cleanStringList(restricted.agents),
                skills: cleanStringList(restricted.skills),
            },
            completionTemplates: templates,
            updatedAt: cleanText(p.updatedAt, 40) || undefined,
        };
        return cfg;
    } catch {
        return null;
    }
}

// ---------------------------------------------------------------------------
// Boundary resolution (used by the tool-set assembly and Task delegation)
// ---------------------------------------------------------------------------

export interface ProjectBoundary {
    workspaceId: string;
    workspaceName: string;
    restricted: ProjectRestrictions;
}

function workspaceForThread(threadId: string | undefined | null): { id: string; name: string; configRaw: string | null } | null {
    if (!threadId || threadId === 'cli' || threadId === 'ptc') return null;
    try {
        const thread = databaseService.getThreadById(threadId);
        const wsId = thread?.workspaceId;
        if (!wsId) return null;
        const ws = databaseService.getWorkspaceById(wsId);
        if (!ws || ws.isTemporary) return null;
        return { id: ws.id, name: ws.name || ws.path, configRaw: (ws as { projectConfig?: string | null }).projectConfig ?? null };
    } catch {
        return null;
    }
}

/**
 * The project's run defaults ("优先使用" in the card's 运行配置): the model and
 * thinking effort a new chat in this workspace should start with. Applied at
 * thread creation (POST /api/threads with a workspaceId) so every entry point —
 * hero composer, sidebar "+", CLI — starts from the same place; the composer
 * may still override per turn.
 */
export interface ProjectRunDefaults {
    model?: string;
    reasoningEffort?: string;
    fastMode?: boolean;
}

export function getProjectRunDefaults(workspaceId: string | null | undefined): ProjectRunDefaults | null {
    if (!workspaceId) return null;
    try {
        const ws = databaseService.getWorkspaceById(workspaceId);
        if (!ws || ws.isTemporary) return null;
        const cfg = parseProjectConfig((ws as { projectConfig?: string | null }).projectConfig ?? null);
        if (!cfg) return null;
        const out: ProjectRunDefaults = {};
        if (cfg.defaultModel) out.model = cfg.defaultModel;
        if (cfg.defaultReasoningEffort) out.reasoningEffort = cfg.defaultReasoningEffort;
        if (cfg.defaultFastMode === true) out.fastMode = true;
        return out.model || out.reasoningEffort || out.fastMode ? out : null;
    } catch {
        return null;
    }
}

/** The thread's project boundary, or null when the project restricts nothing. */
export function getProjectBoundary(threadId: string | undefined | null): ProjectBoundary | null {
    const ws = workspaceForThread(threadId);
    if (!ws) return null;
    const cfg = parseProjectConfig(ws.configRaw);
    const r = cfg?.restricted;
    if (!r) return null;
    const hasAny =
        (r.tools?.length ?? 0) > 0 ||
        (r.mcpServers?.length ?? 0) > 0 ||
        (r.models?.length ?? 0) > 0 ||
        (r.agents?.length ?? 0) > 0 ||
        (r.skills?.length ?? 0) > 0;
    if (!hasAny) return null;
    return { workspaceId: ws.id, workspaceName: ws.name, restricted: r };
}

/**
 * Filter an assembled tool map by the project boundary. Built-in tool keys are
 * matched against `restricted.tools`; MCP tools (server__tool) against
 * `restricted.mcpServers` by server name. Core plumbing the model cannot work
 * without (BashOutput/KillShell for its own shells, AttemptCompletion,
 * TaskOutput) rides along with its parent capability.
 */
const TOOL_COMPANIONS: Record<string, string[]> = {
    Bash: ['BashOutput', 'KillShell'],
    Task: ['TaskOutput'],
};

export function filterToolsByProjectBoundary<T>(tools: Record<string, T>, threadId: string | undefined | null): Record<string, T> {
    const boundary = getProjectBoundary(threadId);
    if (!boundary) return tools;
    const { tools: allowedTools, mcpServers } = boundary.restricted;
    const toolAllow = allowedTools?.length ? new Set(allowedTools) : null;
    if (toolAllow) {
        for (const [parent, companions] of Object.entries(TOOL_COMPANIONS)) {
            if (toolAllow.has(parent)) companions.forEach(c => toolAllow.add(c));
        }
        toolAllow.add('AttemptCompletion');
    }
    const mcpAllow = mcpServers?.length ? new Set(mcpServers) : null;
    const out: Record<string, T> = {};
    let dropped = 0;
    for (const [key, tool] of Object.entries(tools)) {
        const mcpServer = key.includes('__') ? key.split('__')[0] : null;
        if (mcpServer) {
            // MCP tool: allowed only when the server is allow-listed (a project
            // with only a tools list and no mcpServers list keeps MCP open).
            if (mcpAllow && !mcpAllow.has(mcpServer)) {
                dropped++;
                continue;
            }
        } else if (toolAllow && !toolAllow.has(key)) {
            dropped++;
            continue;
        }
        out[key] = tool;
    }
    if (dropped > 0) {
        console.log(`[ProjectBoundary] "${boundary.workspaceName}": dropped ${dropped} tools outside the project's allow-list`);
    }
    return out;
}

/** null = allowed; otherwise a human-readable refusal. */
export function checkModelAgainstBoundary(threadId: string | undefined | null, model: string): string | null {
    const boundary = getProjectBoundary(threadId);
    const models = boundary?.restricted.models;
    if (!models?.length) return null;
    if (models.includes(model)) return null;
    return `Project "${boundary!.workspaceName}" only allows these models: ${models.join(', ')}. Requested: ${model}. Change the project's run configuration to use another model.`;
}

/**
 * Skill allow-list. A skill outside a restricted project's list is neither
 * offered (catalog/analysis filter in server.ts) nor executable (Skill tool
 * refuses). Always-inject plumbing skills are the caller's business to keep.
 * null = allowed; otherwise a human-readable refusal.
 */
export function checkSkillAgainstBoundary(threadId: string | undefined | null, skillName: string): string | null {
    const boundary = getProjectBoundary(threadId);
    const skills = boundary?.restricted.skills;
    if (!skills?.length) return null;
    if (skills.some(sk => sk.toLowerCase() === skillName.toLowerCase())) return null;
    return `Project "${boundary!.workspaceName}" only allows these skills: ${skills.join(', ')}. "${skillName}" is outside the project boundary — ask the user to adjust the project settings if it is needed.`;
}

/** The project's skill allow-list (lowercased), or null when unrestricted. */
export function getSkillAllowList(threadId: string | undefined | null): Set<string> | null {
    const boundary = getProjectBoundary(threadId);
    const skills = boundary?.restricted.skills;
    if (!skills?.length) return null;
    return new Set(skills.map(sk => sk.toLowerCase()));
}

/** null = allowed; otherwise a human-readable refusal (Task delegation). */
export function checkAgentAgainstBoundary(threadId: string | undefined | null, agentId: string): string | null {
    const boundary = getProjectBoundary(threadId);
    const agents = boundary?.restricted.agents;
    if (!agents?.length) return null;
    if (agents.includes(agentId)) return null;
    return `Project "${boundary!.workspaceName}" only allows delegation to: ${agents.join(', ')}. "${agentId}" is outside the project boundary — ask the user to adjust the project settings if it is needed.`;
}

// ---------------------------------------------------------------------------
// Prompt rendering
// ---------------------------------------------------------------------------

/**
 * The project block injected into every thread of a project that HAS a card
 * or config. Kept compact and stable (cache-friendly): brief/focus/resume,
 * delegation preference, defaults, boundary — plus the update protocol.
 */
let goTurnProject: { base: string; secret: string } | null = null;

/** go-bridge(turnproject): the Go server renders the block (see buildProjectContext). */
export function useGoTurnProject(base: string, secret: string): void {
    goTurnProject = base && secret ? { base, secret } : null;
}

/** request build R7b3: what /turn/project takes, or null when Go does not render the block. */
export function projectContextGoBody(threadId: string, acp = false): Record<string, unknown> | null {
    return goTurnProject ? { threadId, acp } : null;
}

/**
 * renderProjectContext through the Go server: POST /__alma_go/turn/project
 * answers {"result": text} or {"fallback": reason}; on a fallback (or a
 * failed request) this process renders it.
 */
export async function buildProjectContext(threadId: string, framed?: { result?: string; fallback?: string }, acp = false): Promise<string> {
    if (framed) {
        if (typeof framed.result === 'string') return framed.result;
        console.warn('[GoTurnProject] fallback:', framed.fallback);
        return renderProjectContext(threadId, acp);
    }
    const server = goTurnProject;
    if (server) {
        try {
            const res = await fetch(server.base + '/__alma_go/turn/project', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body: JSON.stringify({ threadId, acp }),
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const out = (await res.json()) as { result?: string; fallback?: string };
            if (typeof out.result === 'string') return out.result;
            console.warn('[GoTurnProject] fallback:', out.fallback);
        } catch (err) {
            console.warn('[GoTurnProject] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    return renderProjectContext(threadId, acp);
}

/** acp: the turn goes to an ACP agent, which reads the project's AGENTS.md files by itself. */
export function renderProjectContext(threadId: string, acp = false): string {
    let ws: ReturnType<typeof databaseService.getWorkspaceById>;
    try {
        const thread = databaseService.getThreadById(threadId);
        if (!thread?.workspaceId || (thread.metadata as Record<string, unknown> | null | undefined)?.isolated === true) return '';
        ws = databaseService.getWorkspaceById(thread.workspaceId);
    } catch {
        return '';
    }
    if (!ws || ws.isTemporary) return '';
    // A remote project's folder is on its own machine: nothing to read here.
    const instructions = acp || ws.remoteHostId ? '' : renderAgentsMd(ws.path);
    const folders = [renderProjectFolders(ws.path, additionalPathsOf(ws)), instructions].filter(Boolean).join('\n');
    const card = parseProjectCard((ws as { projectCard?: string | null }).projectCard);
    const cfg = parseProjectConfig((ws as { projectConfig?: string | null }).projectConfig);
    if (!card && !cfg) return folders;

    const lines: string[] = [`<project_card project="${ws.name || ws.path}" uri="alma://project/${ws.id}">`];
    if (card?.brief) lines.push(`What this project is: ${card.brief}`);
    if (card?.focus) lines.push(`Current focus: ${card.focus}`);
    if (card?.resume?.length) {
        lines.push('Resume from:');
        for (const r of card.resume) lines.push(`- ${r.label} → ${r.uri}${r.note ? ` (${r.note})` : ''}`);
    }
    if (cfg?.preferredAgents?.length) {
        lines.push(
            `Resident collaborators (delegation PREFERENCE, not a mandate): ${cfg.preferredAgents.map(a => `"${a}"`).join(', ')}. ` +
                `When this turn needs delegation and the user has not named an agent, prefer these (Task agent_id). ` +
                `A user-named agent this turn always wins; simple questions need no delegation at all.`
        );
    }
    if (cfg?.preferredSkills?.length) {
        lines.push(`Preferred skills here: ${cfg.preferredSkills.join(', ')}.`);
    }
    const r = cfg?.restricted;
    const boundaryBits: string[] = [];
    if (r?.tools?.length) boundaryBits.push(`tools: ${r.tools.join(', ')}`);
    if (r?.mcpServers?.length) boundaryBits.push(`MCP servers: ${r.mcpServers.join(', ')}`);
    if (r?.models?.length) boundaryBits.push(`models: ${r.models.join(', ')}`);
    if (r?.agents?.length) boundaryBits.push(`delegation agents: ${r.agents.join(', ')}`);
    if (r?.skills?.length) boundaryBits.push(`skills: ${r.skills.join(', ')}`);
    if (boundaryBits.length) {
        lines.push(
            `PROJECT BOUNDARY (enforced): only the following are available in this project — ${boundaryBits.join('; ')}. ` +
                `Subagents inherit this boundary. If the work genuinely needs more, say so and ask the user to adjust the project settings; do not try to route around it.`
        );
    }
    if (cfg?.completionTemplates?.length) {
        lines.push(`Saved completion templates (enable one on request, never automatically): ${cfg.completionTemplates.map(t => `"${t.name}"`).join(', ')}.`);
    }
    lines.push(
        `Card updates: the confirmed card is the user's. To suggest changes run ` +
            `\`alma project card propose ${ws.id} --focus "..." [--brief "..."] [--resume alma://kind/id "<title>" ...] --reason "..."\` — ` +
            `it becomes a pending proposal the user confirms in the project card UI. Never present a proposal as applied.`
    );
    if (card?.proposal) {
        lines.push(`(A card update proposal is already pending the user's confirmation — do not stack another unless something material changed.)`);
    }
    lines.push('</project_card>');
    return folders ? `${lines.join('\n')}\n${folders}` : lines.join('\n');
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

export function registerProjectCardRoutes(app: Application, broadcast?: (type: string, data: unknown) => void): void {
    const notify = (workspace: unknown) => {
        try {
            broadcast?.('workspace_updated', workspace);
        } catch {
            /* best effort */
        }
    };

    app.get('/api/workspaces/:id/project-card', async (req: Request, res: Response) => {
        const ws = databaseService.getWorkspaceById(req.params.id);
        if (!ws) return res.status(404).json({ error: 'Workspace not found' });
        const card = parseProjectCard((ws as { projectCard?: string | null }).projectCard);
        res.json({
            card: card ? await nameCardPointers(card, ws.id) : null,
            config: parseProjectConfig((ws as { projectConfig?: string | null }).projectConfig),
        });
    });

    // Confirmed write — the USER's entry (project card UI / user-run CLI).
    // Applying replaces the card and clears any pending proposal.
    app.put('/api/workspaces/:id/project-card', async (req: Request, res: Response) => {
        const ws = databaseService.getWorkspaceById(req.params.id);
        if (!ws) return res.status(404).json({ error: 'Workspace not found' });
        const now = new Date().toISOString();
        const card: ProjectCard = {
            brief: cleanText(req.body?.brief),
            focus: cleanText(req.body?.focus),
            resume: await nameResumePointers(cleanResume(req.body?.resume), ws.id),
            updatedAt: now,
            confirmedAt: now,
        };
        const updated = databaseService.updateWorkspace(ws.id, { projectCard: JSON.stringify(card) } as never);
        notify(updated);
        res.json({ card });
    });

    // Agent-side proposal: never touches confirmed fields.
    app.post('/api/workspaces/:id/project-card/propose', async (req: Request, res: Response) => {
        const ws = databaseService.getWorkspaceById(req.params.id);
        if (!ws) return res.status(404).json({ error: 'Workspace not found' });
        const existing = parseProjectCard((ws as { projectCard?: string | null }).projectCard) ?? { brief: '', focus: '', resume: [] };
        const proposal: ProjectCardProposal = {
            brief: cleanText(req.body?.brief) || undefined,
            focus: cleanText(req.body?.focus) || undefined,
            resume: req.body?.resume !== undefined ? await nameResumePointers(cleanResume(req.body?.resume), ws.id) : undefined,
            reason: cleanText(req.body?.reason, 500) || 'proposed update',
            proposedAt: new Date().toISOString(),
            source: cleanText(req.body?.source, 100) || undefined,
        };
        if (!proposal.brief && !proposal.focus && proposal.resume === undefined) {
            return res.status(400).json({ error: 'A proposal needs at least one of brief/focus/resume' });
        }
        const next: ProjectCard = { ...existing, proposal };
        const updated = databaseService.updateWorkspace(ws.id, { projectCard: JSON.stringify(next) } as never);
        notify(updated);
        res.json({ card: next });
    });

    // Confirm or dismiss the pending proposal (user act, from the UI).
    app.post('/api/workspaces/:id/project-card/resolve-proposal', async (req: Request, res: Response) => {
        const ws = databaseService.getWorkspaceById(req.params.id);
        if (!ws) return res.status(404).json({ error: 'Workspace not found' });
        const existing = parseProjectCard((ws as { projectCard?: string | null }).projectCard);
        if (!existing?.proposal) return res.status(404).json({ error: 'No pending proposal' });
        const accept = req.body?.accept === true;
        const now = new Date().toISOString();
        const next: ProjectCard = accept
            ? {
                  brief: existing.proposal.brief ?? existing.brief,
                  focus: existing.proposal.focus ?? existing.focus,
                  resume: await nameResumePointers(existing.proposal.resume ?? existing.resume, ws.id),
                  updatedAt: now,
                  confirmedAt: now,
              }
            : { ...existing, proposal: undefined };
        const updated = databaseService.updateWorkspace(ws.id, { projectCard: JSON.stringify(next) } as never);
        notify(updated);
        res.json({ card: next });
    });

    // Run configuration — user-level (the CLI refuses under ALMA_TOOL_CALL_ID).
    app.put('/api/workspaces/:id/project-config', (req: Request, res: Response) => {
        const ws = databaseService.getWorkspaceById(req.params.id);
        if (!ws) return res.status(404).json({ error: 'Workspace not found' });
        const cfg = parseProjectConfig(JSON.stringify(req.body ?? {}));
        if (!cfg) return res.status(400).json({ error: 'Invalid project config' });
        cfg.updatedAt = new Date().toISOString();
        const updated = databaseService.updateWorkspace(ws.id, { projectConfig: JSON.stringify(cfg) } as never);
        notify(updated);
        res.json({ config: cfg });
    });
}
