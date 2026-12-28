/**
 * What prepareTurnRequest appends right after the base prompt (the ToolSearch
 * guidance, and the ACP workspace or Artifacts-mode guidance) and, apart, today's
 * time-clue references. The clues change whenever any thread gets a date
 * expression, so they go in the dynamic context (in front of the user message,
 * saved with it), never in the system prompt: there they changed every thread's
 * prompt prefix and its whole prompt cache missed (alma-releases#444).
 *
 * go-bridge(turnguide): the Go server reads the clue index and assembles the
 * text; POST /__alma_go/turn/guide answers {"result": {"prompt", "clues"}} or
 * {"fallback": reason}, and on a fallback (or a failed request) this file's
 * own reading runs. Both sides are pinned to one golden
 * (server-go/internal/turnprompt/testdata/guide-golden.json).
 */
import { naturalDateRange as clueDateRange } from '../shared/lib/references/dateRange';
import { ACP_WORKSPACE_PREVIEW_PROMPT, ARTIFACTS_SYSTEM_PROMPT } from './artifacts-prompt';
import { databaseService } from './database-sqlite';
import { readTimeClues } from './references/timeClues';

export interface TurnGuideRequest {
    now: Date;
    /** userMessageMetadata.sentAtTimeZone, when it is a string. */
    sourceZone?: string;
    toolSearch: boolean;
    acp: boolean;
    artifacts: boolean;
    workspacePath?: string | null;
    /** Isolated blind-review context: skip cross-session TODAY'S TIME-CLUE REFERENCES. */
    isolated?: boolean;
}

let goServer: { base: string; secret: string } | null = null;

export function useGoTurnGuide(base: string, secret: string): void {
    goServer = base && secret ? { base, secret } : null;
}

/** request build R7b3: what /turn/guide takes, or null when Go does not build the guide. */
export function turnGuideGoBody(req: TurnGuideRequest): Record<string, unknown> | null {
    if (!goServer) return null;
    return {
        nowMs: req.now.getTime(),
        // naturalDateRange's default zone, which only Intl knows.
        timeZone: req.sourceZone ?? Intl.DateTimeFormat().resolvedOptions().timeZone,
        toolSearch: req.toolSearch,
        acp: req.acp,
        artifacts: req.artifacts,
        workspacePath: req.workspacePath || '',
        ...(req.isolated ? { isolated: true } : {}),
    };
}

export interface TurnGuide {
    /** For the system prompt. */
    prompt: string;
    /** Today's time clues, a once block of the dynamic context ('' when none). */
    clues: string;
}

type GuideAnswer = { result?: { prompt: string; clues?: string }; fallback?: string };

function guideOf(result: { prompt: string; clues?: string }): TurnGuide {
    return { prompt: result.prompt, clues: typeof result.clues === 'string' ? result.clues : '' };
}

/** framed: Go's answer in a turn_prompt or turn_tools frame (R7b3), in place of the route. */
export async function buildTurnGuide(req: TurnGuideRequest, framed?: GuideAnswer): Promise<TurnGuide> {
    if (req.acp) console.log('Injected ACP workspace/preview guidance into system prompt');
    else if (req.artifacts) console.log('Injected artifacts mode guidance into system prompt');
    const own = (): TurnGuide => ({ prompt: turnGuidance(req), clues: req.isolated ? '' : timeCluePrompt(req.now, req.sourceZone) });
    if (framed) {
        if (framed.result) return guideOf(framed.result);
        console.warn('[GoTurnGuide] fallback:', framed.fallback);
        return own();
    }
    const server = goServer;
    if (server) {
        try {
            const body = turnGuideGoBody(req);
            const res = await fetch(server.base + '/__alma_go/turn/guide', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body: JSON.stringify(body),
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const out = (await res.json()) as GuideAnswer;
            if (out.result) return guideOf(out.result);
            console.warn('[GoTurnGuide] fallback:', out.fallback);
        } catch (err) {
            console.warn('[GoTurnGuide] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    return own();
}

/** Temporary references only, bounded and rebuilt for the current local day. Never persist them as user statements or reminders. */
function timeCluePrompt(now: Date, sourceZone: string | undefined): string {
    try {
        const range = clueDateRange('today', now, sourceZone);
        if (range) {
            const candidates = readTimeClues(databaseService, range).clues;
            if (candidates.length) {
                return `\n\nTODAY'S TIME-CLUE REFERENCES (temporary, not this user's current message): ${JSON.stringify(candidates.slice(0, 8))}\nOriginal-human date-expression candidates only, not proof of incomplete work, overdue status, completion or reminder creation. Inspect original sources and later context before use. Unsupported expressions and unindexed history are not covered; this is not all history. Use only relevant sources within the user's requested scope. More candidates: resolve date ${range.startDate} in ${range.timeZone}.`;
            }
        }
    } catch (error) {
        console.warn('[TimeClues] Temporary reference lookup failed:', error);
    }
    return '';
}

/** The ToolSearch, ACP and Artifacts guidance: a pure function of its flags (pinned by the golden). */
export function turnGuidance(req: Pick<TurnGuideRequest, 'toolSearch' | 'acp' | 'artifacts' | 'workspacePath'>): string {
    let out = '';
    if (req.toolSearch) {
        out += `\n
TOOL DISCOVERY - You have access to a ToolSearch tool that can discover available tools (built-in, MCP, and plugin-registered tools) using semantic search. Use ToolSearch when the user asks about tools, available actions, plugin tools, tool IDs, or when you need to discover what tools exist. Use Skill when the user asks to search/install/use a skill or when a skill directly covers the task.`;
    }
    if (req.acp) {
        // ACP coding agents (Claude Code, Gemini CLI…) bring their own system
        // prompt and file tools, but don't know their cwd is an Alma workspace
        // the user can browse/run/PREVIEW in the Artifact Sidebar — without this
        // they tell the user to run dev servers manually. Injected for every ACP
        // turn (not just enableArtifacts) since every ACP session runs in a
        // sidebar-previewable workspace; replaces the verbose Alma-tool-specific
        // ARTIFACTS_SYSTEM_PROMPT for these providers.
        out += `\n\n${ACP_WORKSPACE_PREVIEW_PROMPT}`;
    } else if (req.artifacts) {
        const artifactWorkspaceInfo = req.workspacePath
            ? `\n\n**Workspace Path:** \`${req.workspacePath}\`\n(Use relative paths like \`index.html\`, \`src/App.jsx\` when using Write/Edit tools)`
            : '';
        out += `\n\n${ARTIFACTS_SYSTEM_PROMPT}${artifactWorkspaceInfo}`;
    }
    return out;
}
