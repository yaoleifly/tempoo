// Persisted, tool-model-generated human-readable summaries for collapsed
// runs of agent thinking and tool calls (shared by Alma Chat and Herdr Chat).
//
// Mirrors server-go/internal/toolgroupsummary/toolgroupsummary.go:
// - Canonical SHA-256 segment keys (`alma:<16hex>` / `herdr:<16hex>`)
// - Persisted once in SQLite `tool_group_summaries`, reused forever
// - Non-blocking HTTP batch resolve + bounded async queue (concurrency 2,
//   per-key failure cooldown, consecutive-error circuit breaker) + live push.

import crypto from 'crypto';
import { generateText } from 'ai';

import { getAIModelByProviderId } from './ai-model';
import { databaseService } from './database-sqlite';
import type { ToolGroupSummaryText } from './database-schema';
import { parseModelString } from './model-utils';
import { toolModelTimeoutMs } from './network';
import { getEffectiveToolModel } from './tool-model';

export const TOOL_GROUP_SUMMARY_SYSTEM_PROMPT = `You summarize a sequence of agent thinking and tool calls into one concise, natural, human-readable line describing what this block of work accomplished.
Rules:
- Write like a clear status update for a human reader, naming the concrete topic, file, feature, or goal when visible.
- NEVER use vague filler like "Ran tools", "Other steps", "Tool calls", "Executed commands", or "工具调用".
- Concise single line: 4-10 words in English; 8-22 characters in Chinese/Japanese; 10-30 characters in Korean; 4-10 words in Russian.
- Plain text only: no markdown, no HTML, no surrounding quotes, no trailing period.
- Stay strictly grounded in the provided tool calls, thinking excerpts, and context; never invent unrelated topics.
Return ONLY a JSON object with five localized strings, no prose or code fences:
{"en": "...", "zh": "...", "ja": "...", "ru": "...", "ko": "..."}`;

export interface ToolGroupCall {
    id?: string;
    name: string;
    summary?: string;
    arg?: string;
    isError?: boolean;
}

export interface ToolGroupInput {
    scope: 'alma' | 'herdr';
    segmentKey: string;
    threadId: string;
    messageId: string;
    paneId?: string;
    sessionId?: string;
    tools: ToolGroupCall[];
    thinking?: string[];
    context?: string;
}

export interface AlmaSegmentRequest {
    segmentKey: string;
    messageId: string;
    toolCallIds: string[];
}

export interface HerdrGroupRequest {
    segmentKey: string;
    firstItemId?: string;
    tools: ToolGroupCall[];
    thinking?: string[];
    context?: string;
}

const DEFAULT_CONCURRENCY = 2;
const MAX_QUEUE_SIZE = 64;
const MAX_PER_BATCH = 12;
const MAX_TOOLS_IN_PROMPT = 24;
const MAX_THINKING_CHARS = 600;
const MAX_CONTEXT_CHARS = 300;
const MAX_SUMMARY_RUNES = 80;
const GENERATE_TIMEOUT_MS = 25_000;
const FAIL_COOLDOWN_MS = 10 * 60_000;
const BREAKER_THRESHOLD = 3;
const BREAKER_PAUSE_MS = 5 * 60_000;

const RE_TOOL_PREFIX = /^(?:default_api:|functions\.|mcp_tools_)/;
const RE_MCP_NAME = /^mcp__([^_]+(?:_[^_]+)*)__(.+)$/;
const RE_HTML_TAG = /<\/?[a-z][^>]*>/gi;
const RE_LEAD_LABEL = /^(?:summary|title|label|摘要|标题|概要)\s*[:：]\s*/i;
const RE_URL_HOST = /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\/([^/?#]+)/;
const RE_GENERIC = /^(?:\d+\s+)?(?:other\s+steps?|steps?|tool\s+calls?|tools?\s+used|ran\s+tools?|executed\s+tools?|working|thinking|n\/?a|null|undefined|工具调用|其他步骤)$/i;

const OBJECT_FIELDS = [
    'toolSummary',
    'description',
    'command',
    'CommandLine',
    'file_path',
    'filePath',
    'TargetFile',
    'AbsolutePath',
    'path',
    'notebook_path',
    'target_file',
    'pattern',
    'Pattern',
    'query',
    'Query',
    'url',
    'Url',
    'prompt',
    'skill',
    'toolName',
];

/** Canonical cross-platform cache key: `<scope>:<first 16 hex chars of SHA-256>`. */
export function toolGroupSegmentKey(scope: 'alma' | 'herdr', ids: string[]): string {
    const clean = ids.map(s => s.trim()).filter(Boolean);
    if (clean.length === 0) return '';
    const hex = crypto
        .createHash('sha256')
        .update(`${scope}:${clean.join('|')}`, 'utf8')
        .digest('hex')
        .slice(0, 16);
    return `${scope}:${hex}`;
}

export function normalizeToolName(name: string): string {
    let s = name.trim();
    if (!s) return 'Tool';
    s = s.replace(RE_TOOL_PREFIX, '');
    const mcp = s.match(RE_MCP_NAME);
    if (mcp) s = `${mcp[1]}/${mcp[2]}`;
    switch (s.toLowerCase()) {
        case 'bash':
        case 'run_command':
        case 'shell':
        case 'exec_command':
        case 'local_shell':
            return 'Bash';
        case 'read':
        case 'read_file':
        case 'view_file':
        case 'view':
            return 'Read';
        case 'edit':
        case 'edit_file':
        case 'replace_file_content':
            return 'Edit';
        case 'multiedit':
        case 'multi_replace_file_content':
            return 'MultiEdit';
        case 'write':
        case 'write_file':
        case 'write_to_file':
            return 'Write';
        case 'grep':
        case 'grep_search':
            return 'Grep';
        case 'glob':
        case 'find_by_name':
        case 'find':
            return 'Glob';
        case 'ls':
        case 'list_dir':
            return 'ListDir';
        case 'websearch':
        case 'web_search':
        case 'search_web':
            return 'WebSearch';
        case 'webfetch':
        case 'read_url_content':
            return 'WebFetch';
        case 'codemode':
            return 'Codemode';
        default:
            return s;
    }
}

function collapseWS(s: string): string {
    return s.replace(/\s+/g, ' ').trim();
}

function clipRunes(s: string, max: number): string {
    const chars = [...s];
    if (chars.length <= max) return s;
    return `${chars.slice(0, Math.max(1, max - 1)).join('').trimEnd()}…`;
}

export function keyArg(input: unknown): string {
    if (!input || typeof input !== 'object') return '';
    const rec = input as Record<string, unknown>;
    const obj = rec.args && typeof rec.args === 'object' ? (rec.args as Record<string, unknown>) : rec;
    for (const field of OBJECT_FIELDS) {
        const v = obj[field];
        if (typeof v !== 'string') continue;
        let s = v.trim();
        if (!s) continue;
        const urlMatch = s.match(RE_URL_HOST);
        if (urlMatch) {
            s = urlMatch[1];
        } else if (/[\\/]/.test(s) && !/\s/.test(s)) {
            const cleaned = s.replace(/[\\/]+$/, '');
            const parts = cleaned.split(/[\\/]/);
            s = parts[parts.length - 1] || cleaned;
        }
        return clipRunes(collapseWS(s), 90);
    }
    return '';
}

export function buildToolGroupPrompt(job: ToolGroupInput): string {
    const lines: string[] = ['Tool calls (in order):'];
    const n = Math.min(job.tools.length, MAX_TOOLS_IN_PROMPT);
    for (let i = 0; i < n; i++) {
        const t = job.tools[i];
        const name = normalizeToolName(t.name);
        let detail = (t.summary ?? '').trim();
        const arg = (t.arg ?? '').trim();
        if (!detail) {
            detail = arg;
        } else if (arg && !detail.toLowerCase().includes(arg.toLowerCase()) && [...detail].length < 45) {
            detail = `${detail} (${clipRunes(arg, 50)})`;
        }
        detail = clipRunes(collapseWS(detail), 120);
        lines.push(`${i + 1}. ${name}${detail ? ` — ${detail}` : ''}${t.isError ? ' [failed]' : ''}`);
    }
    if (job.tools.length > n) {
        lines.push(`(+${job.tools.length - n} more tool calls)`);
    }

    if (job.thinking && job.thinking.length > 0) {
        const excerpts: string[] = [];
        let budget = MAX_THINKING_CHARS;
        for (const th of job.thinking) {
            const clean = collapseWS(th.replace(/[*_`#]+/g, ''));
            if (!clean) continue;
            if (budget <= 40) break;
            const part = clipRunes(clean, Math.min(220, budget));
            excerpts.push(part);
            budget -= [...part].length;
            if (excerpts.length >= 3) break;
        }
        if (excerpts.length > 0) {
            lines.push('', 'Agent thinking excerpts (context):');
            for (const ex of excerpts) lines.push(`- ${ex}`);
        }
    }

    if (job.context) {
        const ctx = clipRunes(collapseWS(job.context), MAX_CONTEXT_CHARS);
        if (ctx) {
            lines.push('', 'Surrounding conversation context:', ctx);
        }
    }
    return lines.join('\n');
}

function unwrapQuotes(s: string): string {
    const pairs: [string, string][] = [
        ['"', '"'],
        ["'", "'"],
        ['“', '”'],
        ['「', '」'],
        ['『', '』'],
    ];
    let out = s;
    for (const [l, r] of pairs) {
        if (out.startsWith(l) && out.endsWith(r) && out.length > l.length + r.length) {
            out = out.slice(l.length, -r.length).trim();
        }
    }
    return out;
}

function cleanLine(raw: unknown): string {
    if (typeof raw !== 'string') return '';
    let s = raw.trim();
    if (!s) return '';
    const nl = s.indexOf('\n');
    if (nl >= 0) s = s.slice(0, nl);
    s = s.replace(RE_HTML_TAG, ' ').replace(/[*_`]+/g, '').replace(RE_LEAD_LABEL, '');
    s = collapseWS(s);
    s = unwrapQuotes(s).replace(/[.。!！;；]+$/, '').trim();
    if (!s || RE_GENERIC.test(s)) return '';
    return clipRunes(s, MAX_SUMMARY_RUNES);
}

export function cleanToolGroupSummary(raw: string): ToolGroupSummaryText | null {
    const trimmed = raw.trim();
    if (!trimmed) return null;
    const start = trimmed.indexOf('{');
    const end = trimmed.lastIndexOf('}');
    if (start < 0 || end <= start) return null;
    let obj: Record<string, unknown>;
    try {
        const parsed = JSON.parse(trimmed.slice(start, end + 1));
        if (!parsed || typeof parsed !== 'object') return null;
        obj = parsed as Record<string, unknown>;
    } catch {
        return null;
    }
    let en = cleanLine(obj.en);
    let zh = cleanLine(obj.zh);
    let ja = cleanLine(obj.ja);
    let ru = cleanLine(obj.ru);
    let ko = cleanLine(obj.ko);
    const fallback = en || zh || ja || ru || ko;
    if (!fallback) return null;
    if (!en) en = fallback;
    if (!zh) zh = en;
    if (!ja) ja = en;
    if (!ru) ru = en;
    if (!ko) ko = en;
    return { en, zh, ja, ru, ko };
}

function partToolName(part: Record<string, unknown>): string {
    const type = typeof part.type === 'string' ? part.type : '';
    if (type === 'dynamic-tool') {
        return typeof part.toolName === 'string' && part.toolName ? part.toolName : 'tool';
    }
    if (type.startsWith('tool-')) return type.slice('tool-'.length);
    return '';
}

function isStandaloneAlmaTool(name: string): boolean {
    if (name === 'Task') return true;
    const low = name.toLowerCase();
    if (low === 'attemptcompletion' || low.endsWith(':attemptcompletion') || low.endsWith('.attemptcompletion')) return true;
    if (low === 'ask_user_question' || low === 'askuserquestion') return true;
    if (low.startsWith('render_') || low === 'widget' || low === 'show_widget') return true;
    return false;
}

function partToToolCall(part: Record<string, unknown>): ToolGroupCall | null {
    const name = partToolName(part);
    if (!name) return null;
    const id = typeof part.toolCallId === 'string' ? part.toolCallId : '';
    if (!id) return null;
    const state = typeof part.state === 'string' ? part.state : '';
    return {
        id,
        name,
        arg: keyArg(part.input),
        isError: state === 'output-error' || state === 'output-denied',
    };
}

export interface ToolGroupSummaryStore {
    getOne(segmentKey: string): ToolGroupSummaryText | null;
    getBatch(segmentKeys: string[]): Record<string, ToolGroupSummaryText>;
    upsert(entry: {
        segmentKey: string;
        threadId: string;
        messageId: string;
        toolSignature?: string;
        summaries: ToolGroupSummaryText;
        model?: string | null;
    }): void;
    getMessage?(messageId: string): { threadId: string; message: { role?: string; parts?: Array<Record<string, unknown>> } } | null;
}

export interface ToolGroupSummaryManagerOptions {
    store?: ToolGroupSummaryStore;
    generate?: (system: string, prompt: string) => Promise<{ text: string; model: string } | null>;
    hasModel?: () => Promise<boolean>;
    onAlmaSummary?: (payload: { threadId: string; messageId: string; segmentKey: string; summaries: ToolGroupSummaryText }) => void;
    onHerdrSummary?: (payload: { paneId?: string; sessionId?: string; segmentKey: string; summaries: ToolGroupSummaryText }) => void;
    concurrency?: number;
    now?: () => number;
}

const defaultStore: ToolGroupSummaryStore = {
    getOne: key => databaseService.getToolGroupSummary(key)?.summaries ?? null,
    getBatch: keys => databaseService.getToolGroupSummariesBatch(keys),
    upsert: entry => {
        databaseService.upsertToolGroupSummary(entry);
    },
    getMessage: messageId => {
        const row = databaseService.getMessageById(messageId);
        if (!row) return null;
        return {
            threadId: row.threadId,
            message: (row.message ?? {}) as { role?: string; parts?: Array<Record<string, unknown>> },
        };
    },
};

async function defaultHasModel(): Promise<boolean> {
    const res = await getEffectiveToolModel();
    return Boolean(res.model);
}

async function defaultGenerate(system: string, prompt: string): Promise<{ text: string; model: string } | null> {
    const toolModelResult = await getEffectiveToolModel();
    if (!toolModelResult.model) return null;
    const parsed = parseModelString(toolModelResult.model);
    if (!parsed) return null;
    const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId, { minimalReasoning: true });
    if (!aiModel) return null;
    const result = await generateText({
        model: aiModel,
        system,
        prompt,
        abortSignal: AbortSignal.timeout(toolModelTimeoutMs(GENERATE_TIMEOUT_MS)),
    });
    return { text: result.text ?? '', model: toolModelResult.model };
}

export class ToolGroupSummaryManager {
    private readonly store: ToolGroupSummaryStore;
    private readonly generate: (system: string, prompt: string) => Promise<{ text: string; model: string } | null>;
    private readonly hasModel: () => Promise<boolean>;
    private readonly onAlmaSummary?: ToolGroupSummaryManagerOptions['onAlmaSummary'];
    private readonly onHerdrSummary?: ToolGroupSummaryManagerOptions['onHerdrSummary'];
    private readonly concurrency: number;
    private readonly now: () => number;

    private queue: ToolGroupInput[] = [];
    private queued = new Set<string>();
    private inFlight = new Set<string>();
    private running = 0;
    private failedUntil = new Map<string, number>();
    private consecErrors = 0;
    private pausedUntil = 0;

    constructor(opts: ToolGroupSummaryManagerOptions = {}) {
        this.store = opts.store ?? defaultStore;
        this.generate = opts.generate ?? defaultGenerate;
        this.hasModel = opts.hasModel ?? defaultHasModel;
        this.onAlmaSummary = opts.onAlmaSummary;
        this.onHerdrSummary = opts.onHerdrSummary;
        this.concurrency = opts.concurrency ?? DEFAULT_CONCURRENCY;
        this.now = opts.now ?? (() => Date.now());
    }

    async resolveAlmaBatch(
        threadId: string,
        segments: AlmaSegmentRequest[],
        generate = true
    ): Promise<{ summaries: Record<string, ToolGroupSummaryText>; pending: string[] }> {
        const keys = [...new Set(segments.map(s => s.segmentKey).filter(Boolean))];
        const summaries = this.store.getBatch(keys);
        if (!generate || !(await this.canGenerate())) {
            return { summaries, pending: [] };
        }
        const pending: string[] = [];
        let enqueued = 0;
        for (let i = segments.length - 1; i >= 0 && enqueued < MAX_PER_BATCH; i--) {
            const seg = segments[i];
            if (!seg.segmentKey || summaries[seg.segmentKey]) continue;
            if (this.isActive(seg.segmentKey)) {
                pending.push(seg.segmentKey);
                continue;
            }
            if (this.isCooledDown(seg.segmentKey)) continue;
            if (!seg.messageId || seg.toolCallIds.length === 0) continue;
            const input = this.extractAlmaGroup(threadId, seg.messageId, seg.segmentKey, seg.toolCallIds);
            if (!input) continue;
            if (this.enqueue(input)) {
                pending.push(seg.segmentKey);
                enqueued++;
            }
        }
        return { summaries, pending };
    }

    async resolveHerdrBatch(
        paneId: string,
        sessionId: string,
        groups: HerdrGroupRequest[],
        generate = true
    ): Promise<{ summaries: Record<string, ToolGroupSummaryText>; pending: string[] }> {
        const keys = [...new Set(groups.map(g => g.segmentKey).filter(Boolean))];
        const summaries = this.store.getBatch(keys);
        if (!generate || !(await this.canGenerate())) {
            return { summaries, pending: [] };
        }
        const threadId = sessionId ? `herdr:${sessionId}` : paneId ? `herdr:${paneId}` : 'herdr';
        const pending: string[] = [];
        let enqueued = 0;
        for (let i = groups.length - 1; i >= 0 && enqueued < MAX_PER_BATCH; i--) {
            const g = groups[i];
            if (!g.segmentKey || summaries[g.segmentKey]) continue;
            if (this.isActive(g.segmentKey)) {
                pending.push(g.segmentKey);
                continue;
            }
            if (this.isCooledDown(g.segmentKey)) continue;
            if (!g.tools || g.tools.length === 0) continue;
            const input: ToolGroupInput = {
                scope: 'herdr',
                segmentKey: g.segmentKey,
                threadId,
                messageId: g.firstItemId || g.tools[0].id || g.segmentKey,
                paneId,
                sessionId,
                tools: g.tools,
                thinking: g.thinking,
                context: g.context,
            };
            if (this.enqueue(input)) {
                pending.push(g.segmentKey);
                enqueued++;
            }
        }
        return { summaries, pending };
    }

    async enqueueMessage(threadId: string, messageId: string): Promise<void> {
        if (!messageId || !(await this.canGenerate())) return;
        const groups = this.extractAllAlmaGroups(threadId, messageId);
        if (groups.length === 0) return;
        const existing = this.store.getBatch(groups.map(g => g.segmentKey));
        for (const g of groups) {
            if (!existing[g.segmentKey]) this.enqueue(g);
        }
    }

    enqueue(job: ToolGroupInput): boolean {
        if (!job.segmentKey || job.tools.length === 0) return false;
        if (this.pausedUntil > this.now()) return false;
        if (this.queued.has(job.segmentKey) || this.inFlight.has(job.segmentKey)) return true;
        if (this.isCooledDown(job.segmentKey)) return false;
        this.queued.add(job.segmentKey);
        this.queue.push(job);
        while (this.queue.length > MAX_QUEUE_SIZE) {
            const dropped = this.queue.shift();
            if (dropped) this.queued.delete(dropped.segmentKey);
        }
        this.pump();
        return true;
    }

    async waitIdle(): Promise<void> {
        while (this.running > 0 || this.queue.length > 0) {
            await new Promise(resolve => setTimeout(resolve, 10));
        }
    }

    private async canGenerate(): Promise<boolean> {
        if (this.pausedUntil > this.now()) return false;
        try {
            return await this.hasModel();
        } catch {
            return false;
        }
    }

    private isActive(key: string): boolean {
        return this.queued.has(key) || this.inFlight.has(key);
    }

    private isCooledDown(key: string): boolean {
        const until = this.failedUntil.get(key);
        if (!until) return false;
        if (this.now() < until) return true;
        this.failedUntil.delete(key);
        return false;
    }

    private pump(): void {
        while (this.running < this.concurrency && this.queue.length > 0) {
            const job = this.queue.shift()!;
            this.queued.delete(job.segmentKey);
            this.inFlight.add(job.segmentKey);
            this.running++;
            void this.runJob(job).finally(() => {
                this.inFlight.delete(job.segmentKey);
                this.running--;
                this.pump();
            });
        }
    }

    private async runJob(job: ToolGroupInput): Promise<void> {
        const cached = this.store.getOne(job.segmentKey);
        if (cached) {
            this.notify(job, cached);
            return;
        }
        try {
            const res = await this.generate(TOOL_GROUP_SUMMARY_SYSTEM_PROMPT, buildToolGroupPrompt(job));
            if (!res) {
                this.recordFailure(job.segmentKey, false);
                return;
            }
            const summaries = cleanToolGroupSummary(res.text);
            if (!summaries) {
                this.recordFailure(job.segmentKey, Boolean(res.text.trim()));
                return;
            }
            this.consecErrors = 0;
            this.pausedUntil = 0;
            this.store.upsert({
                segmentKey: job.segmentKey,
                threadId: job.threadId || 'unknown',
                messageId: job.messageId || job.segmentKey,
                toolSignature: job.tools
                    .slice(0, 16)
                    .map(t => normalizeToolName(t.name))
                    .join(','),
                summaries,
                model: res.model,
            });
            this.notify(job, summaries);
        } catch (err) {
            console.warn(`[ToolGroupSummary] generation failed for ${job.segmentKey}:`, err);
            this.recordFailure(job.segmentKey, true);
        }
    }

    private recordFailure(key: string, providerError: boolean): void {
        const now = this.now();
        if (this.failedUntil.size > 1024) {
            for (const [k, until] of this.failedUntil) {
                if (now >= until) this.failedUntil.delete(k);
            }
        }
        this.failedUntil.set(key, now + FAIL_COOLDOWN_MS);
        if (providerError) {
            this.consecErrors++;
            if (this.consecErrors >= BREAKER_THRESHOLD) {
                this.pausedUntil = now + BREAKER_PAUSE_MS;
                this.consecErrors = 0;
            }
        }
    }

    private notify(job: ToolGroupInput, summaries: ToolGroupSummaryText): void {
        if (job.scope === 'herdr') {
            this.onHerdrSummary?.({
                paneId: job.paneId,
                sessionId: job.sessionId,
                segmentKey: job.segmentKey,
                summaries,
            });
            return;
        }
        this.onAlmaSummary?.({
            threadId: job.threadId,
            messageId: job.messageId,
            segmentKey: job.segmentKey,
            summaries,
        });
    }

    private extractAlmaGroup(threadIdHint: string, messageId: string, segmentKey: string, toolCallIds: string[]): ToolGroupInput | null {
        const row = this.store.getMessage?.(messageId);
        if (!row) return null;
        const parts = Array.isArray(row.message?.parts) ? row.message.parts : [];
        const byId = new Map<string, { call: ToolGroupCall; idx: number }>();
        for (let i = 0; i < parts.length; i++) {
            const call = partToToolCall(parts[i]);
            if (call?.id) byId.set(call.id, { call, idx: i });
        }
        const tools: ToolGroupCall[] = [];
        let minIdx = parts.length;
        let maxIdx = -1;
        for (const id of toolCallIds) {
            const hit = byId.get(id);
            if (!hit) continue;
            tools.push(hit.call);
            if (hit.idx < minIdx) minIdx = hit.idx;
            if (hit.idx > maxIdx) maxIdx = hit.idx;
        }
        if (tools.length === 0) return null;
        const thinking: string[] = [];
        for (let i = Math.max(0, minIdx - 2); i <= Math.min(parts.length - 1, maxIdx + 1); i++) {
            const p = parts[i];
            if (p.type === 'reasoning' && typeof p.text === 'string' && p.text.trim()) {
                thinking.push(p.text);
            }
        }
        const adjacent = parts
            .filter(p => p.type === 'text' && typeof p.text === 'string' && p.text.trim())
            .map(p => (p.text as string).trim())
            .join(' ');
        return {
            scope: 'alma',
            segmentKey,
            threadId: row.threadId || threadIdHint,
            messageId,
            tools,
            thinking,
            context: clipRunes(adjacent, MAX_CONTEXT_CHARS),
        };
    }

    private extractAllAlmaGroups(threadIdHint: string, messageId: string): ToolGroupInput[] {
        const row = this.store.getMessage?.(messageId);
        if (!row || row.message?.role !== 'assistant') return [];
        const parts = Array.isArray(row.message?.parts) ? row.message.parts : [];
        const adjacent = clipRunes(
            parts
                .filter(p => p.type === 'text' && typeof p.text === 'string' && p.text.trim())
                .map(p => (p.text as string).trim())
                .join(' '),
            MAX_CONTEXT_CHARS
        );
        const out: ToolGroupInput[] = [];
        let curTools: ToolGroupCall[] = [];
        let curThinking: string[] = [];
        const flush = () => {
            if (curTools.length === 0) {
                curThinking = [];
                return;
            }
            const key = toolGroupSegmentKey(
                'alma',
                curTools.map(t => t.id ?? '').filter(Boolean)
            );
            if (key) {
                out.push({
                    scope: 'alma',
                    segmentKey: key,
                    threadId: row.threadId || threadIdHint,
                    messageId,
                    tools: [...curTools],
                    thinking: [...curThinking],
                    context: adjacent,
                });
            }
            curTools = [];
            curThinking = [];
        };
        for (const p of parts) {
            const type = typeof p.type === 'string' ? p.type : '';
            if (type === 'step-start') continue;
            if (type === 'reasoning') {
                if (typeof p.text === 'string' && p.text.trim()) curThinking.push(p.text);
            } else if (type === 'dynamic-tool' || type.startsWith('tool-')) {
                const name = partToolName(p);
                if (isStandaloneAlmaTool(name)) {
                    flush();
                    continue;
                }
                const call = partToToolCall(p);
                if (call) curTools.push(call);
            } else if (type === 'text') {
                if (typeof p.text === 'string' && p.text.trim() === '') continue;
                flush();
            } else {
                flush();
            }
        }
        flush();
        return out;
    }
}
