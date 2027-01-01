/**
 * Lead (docs/lead.md): a conversation that directs threads — Alma chats and
 * coding agents in herdr, here or on another computer — instead of doing
 * the work. This service keeps who leads what, watches the threads, tells a
 * lead when its threads stop, and hands conversations off.
 */
import { createHash } from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';
import type { BoardHerdrHost } from '../herdr';
import {
    AGENT_LABELS,
    CODING_AGENTS,
    almaRef,
    almaState,
    childBrief,
    clip,
    clipEnds,
    excerptSummary,
    handoffBrief,
    remoteCwd,
    herdrRef,
    herdrState,
    isAgent,
    isStopped,
    leadContext,
    openOf,
    parseRef,
    reportText,
    transcriptText,
    type ChildOrigin,
    type ChildState,
    type LeadAgent,
    type LeadComputer,
    type LeadOpen,
    type ParsedRef,
} from './core';
import { installLeadHooks, leadHookRefusal, leadModeNote, repairLeadHooks, syncPaneMarkers, type HookEnv } from './hook';
import { isChildRefIn } from './notifyMute';

export class LeadError extends Error {
    constructor(
        readonly status: number,
        message: string
    ) {
        super(message);
    }
}

/** The reasoning efforts `alma lead spawn --effort` takes for Alma chats. */
export const LEAD_EFFORTS: readonly string[] = ['off', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'];

/** Per-agent effort support and CLI launch flags for coding agents spawned via herdr (mirrors herdr/agent-models.ts LAUNCH). */
const HERDR_AGENT_EFFORTS: Readonly<Record<string, { efforts: readonly string[]; args: (effort: string) => string[] }>> = {
    claude: { efforts: ['low', 'medium', 'high', 'xhigh', 'max'], args: e => ['--effort', e] },
    codex: { efforts: ['low', 'medium', 'high', 'xhigh'], args: e => ['-c', `model_reasoning_effort=${e}`] },
    pi: { efforts: ['off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'], args: e => ['--thinking', e] },
    omp: { efforts: ['off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'], args: e => ['--thinking', e] },
    agy: { efforts: ['low', 'medium', 'high', 'xhigh', 'max'], args: e => ['--effort', e] },
    grok: { efforts: ['low', 'medium', 'high', 'xhigh'], args: e => ['--reasoning-effort', e] },
    codebuddy: { efforts: ['minimal', 'low', 'medium', 'high', 'xhigh', 'max'], args: e => ['--effort', e] },
};

function resolveLeadEffort(agent: LeadAgent, effort: string | undefined): { effort?: string; herdrArgs: string[] } {
    if (!effort) return { herdrArgs: [] };
    if (agent === 'alma') {
        if (!LEAD_EFFORTS.includes(effort)) throw new LeadError(400, `effort is ${LEAD_EFFORTS.join(', ')}`);
        return { effort, herdrArgs: [] };
    }
    const spec = HERDR_AGENT_EFFORTS[agent];
    if (!spec) {
        throw new LeadError(400, `--effort is not supported for --agent ${agent} (supported: alma, ${Object.keys(HERDR_AGENT_EFFORTS).join(', ')})`);
    }
    if (!spec.efforts.includes(effort)) {
        throw new LeadError(400, `effort for ${agent} is ${spec.efforts.join(', ')}`);
    }
    return { effort, herdrArgs: spec.args(effort) };
}

export interface LeadMessage {
    role: string;
    text: string;
}

export interface LeadHost {
    /** An Alma chat's title and project, or null when it is gone. */
    thread(threadId: string): { id: string; title: string; projectId: string | null; cwd: string | null; effort?: string | null } | null;
    createThread(
        title: string,
        opts: { projectId?: string | null; model?: string; effort?: string; leadParentId?: string; preserveNoProject?: boolean; isolated?: boolean }
    ): string;
    /** Persists metadata.leadParentId on an existing Alma child thread (attach, handoff). */
    linkLeadChild?(childThreadId: string, leadThreadId: string): void;
    /** An Alma child's own archive state follows `alma lead archive`; `by` is the lead's ref. */
    archiveLeadChild?(childThreadId: string, by: string, archived: boolean): void;
    /** `alma thread send`'s path: a turn in the chat with `text` as its user message. */
    sendAlma(
        threadId: string,
        text: string,
        opts: { fromThreadId?: string; model?: string; reasoningEffort?: string }
    ): Promise<{ status: number; body: unknown }>;
    /** run-status (threadFanout.ts): its state, last reply, and whether anything answered yet. */
    almaStatus(threadId: string): { state: string; reply: string | null; answered: boolean } | null;
    /** Optional fast path allowing Lead to skip reply extraction when not needed. */
    almaStatusOpt?(threadId: string, includeReply: boolean): { state: string; reply: string | null; answered: boolean } | null;
    waitsOnUser(threadId: string): Promise<boolean>;
    almaMessages(threadId: string, limit: number): LeadMessage[] | null;
    /** A turn of an Alma lead with the report as its message; 'busy' while it is mid-turn. */
    leadTurn(threadId: string, text: string): Promise<'started' | 'busy' | 'failed'>;
    /** A notice line in an Alma chat (no model call); best effort. */
    notice(threadId: string, text: string): void;
    herdr(): BoardHerdrHost | null;
    herdrMessages(pane: string, limit: number): Promise<LeadMessage[] | null>;
    /** The session file (session.jsonl) a herdr chat here is read from, or null. */
    herdrSessionFile(pane: string): Promise<string | null>;
    computers(): Promise<(LeadComputer & { state: string })[]>;
    /** /api/herdr/<path> on another computer's Alma (computers.ts). */
    remote(computerId: string, method: 'GET' | 'POST', p: string, body?: unknown): Promise<{ status: number; body: unknown }>;
    installedAgents(): Promise<string[]>;
    defaultAgent(): string;
    /** The tool model's handoff summary of a transcript, or null. */
    summarize(transcript: string): Promise<string | null>;
    changed?(refs: string[]): void;
}

interface ChildRec {
    ref: string;
    n: number;
    agent: LeadAgent;
    computer: LeadComputer | null;
    title: string;
    origin: ChildOrigin;
    brief: string;
    createdAt: number;
    archived: boolean;
    isolated?: boolean;
    lastState: ChildState | '';
    /** The state last handed to the lead ('' = armed: the next stop is told). */
    reportedState: string;
}

interface LeadRec {
    ref: string;
    title: string;
    goal: string;
    active: boolean;
    createdAt: number;
    updatedAt: number;
    children: ChildRec[];
}

interface HandoffRec {
    from: string;
    to: string;
    agent: LeadAgent;
    fromAgent: LeadAgent;
    computer: LeadComputer | null;
    title: string;
    fromTitle: string;
    note: string;
    at: number;
}

interface Store {
    version: 2;
    leads: Record<string, LeadRec>;
    handoffs: HandoffRec[];
}

export interface ChildView {
    ref: string;
    n: number;
    agent: LeadAgent;
    kind: 'alma' | 'herdr';
    computer: LeadComputer | null;
    title: string;
    origin: ChildOrigin;
    state: ChildState;
    lastReply: string | null;
    updatedAt: number;
    archived: boolean;
    isolated?: boolean;
    open: LeadOpen;
}

export interface LeadInfo {
    ref: string;
    title: string;
    goal: string;
    active: boolean;
    createdAt: number;
    open: LeadOpen;
}

export interface LinkRef {
    ref: string;
    agent: LeadAgent;
    kind: 'alma' | 'herdr';
    computer: LeadComputer | null;
    title: string;
    at: number;
    open: LeadOpen;
}

interface Live {
    state: ChildState;
    /** What the cards show (REPLY_MAX). */
    lastReply: string | null;
    /** The same reply for the lead (REPORT_MAX), which has to see how it ends. */
    report?: string | null;
    updatedAt: number;
    title?: string;
}

const TICK_MS = 5_000;
const COALESCE_MS = 8_000;
const FRESH_MS = 90_000;
const SETTLED_POLL_MS = 5 * 60_000;
const SETTLED_LEAD_WINDOW_MS = 24 * 60 * 60_000;
const SETTLED_POLL_BATCH = 2;
const WAIT_MAX_MS = 280_000;
const HANDOFFS_MAX = 2_000;
const CHILDREN_MAX = 60;
const REPLY_MAX = 600;
const REPORT_MAX = 6_000;
const REMOTE_AGENTS_TTL_MS = 60_000;
const REMOTE_AGENTS_TIMEOUT_MS = 7_000;
const REMOTE_AGENTS_OTHER_TIMEOUT_MS = 2_500;

const finishedClass = (s: string) => (s === 'done' || s === 'idle' ? 'finished' : s);

export interface LeadServiceOptions {
    file: string;
    host: LeadHost;
    now?: () => number;
    tickMs?: number;
    /** This Alma's API URL, which a herdr lead's tool-call hook asks (hook.ts). Without it herdr chats have no lead mode gate. */
    apiUrl?: () => string;
    /** Where the hook and the lead-mode markers live (default: beside `file`). */
    hookDir?: string;
    /** The home whose Claude Code and Codex get the hook (default: the user's); null = do not install. */
    hookHome?: string | null;
    /** Optional runtime environment override for hook resolution (used by tests). */
    hookEnv?: HookEnv;
}

export class LeadService {
    private stored: Store = { version: 2, leads: {}, handoffs: [] };
    /** leads.json as last read or written here (syncFile). */
    private fileAt = '';
    /** Lead mode notes waiting for a herdr chat to be idle (ref → text). */
    private pendingNotes = new Map<string, string>();
    private hooksInstalled = false;
    private hooksRepaired = false;
    private markersSynced = false;
    private syncedMarkerUrl = '';
    private syncedMarkers = new Map<string, string>();
    private live = new Map<string, Live>();
    /** When a herdr thread was last asked to start or given a message. */
    private freshAt = new Map<string, number>();
    private startedAt = 0;
    private lastPolled = new Map<string, number>();
    private woken = new Set<string>();
    private pendingReports = new Map<string, { refs: Set<string>; since: number }>();
    private tick: NodeJS.Timeout | null = null;
    private ticking = false;
    private computersCache: { at: number; list: (LeadComputer & { state: string })[] } | null = null;
    private remoteAgentsCache = new Map<string, { at: number; all: boolean; agents: LeadAgent[] }>();

    constructor(private readonly options: LeadServiceOptions) {
        this.startedAt = this.now();
        this.load();
    }

    private get host() {
        return this.options.host;
    }
    private now() {
        return this.options.now?.() ?? Date.now();
    }

    // ── Store ────────────────────────────────────────────────────────

    // Leads.json is read once and written whole on each change; a second
    // server on the same data folder (bot@telestargate: 23001 and 23002
    // after an update) wrote leads this one never saw, and its next save
    // dropped them. So a leads.json changed since it was last read or
    // written here is read again first, and what it has that this one has
    // not — leads, their threads, handoffs — is added (never taken back:
    // service.go syncFile).
    private get store(): Store {
        this.syncFile();
        return this.stored;
    }

    private fileStamp(): string {
        try {
            const st = fs.statSync(this.options.file);
            return `${st.mtimeMs}:${st.size}`;
        } catch {
            return '';
        }
    }

    private readStore(): Store | null {
        const raw = JSON.parse(fs.readFileSync(this.options.file, 'utf8')) as Partial<Store>;
        if (!raw || typeof raw !== 'object' || !raw.leads || typeof raw.leads !== 'object') return null;
        const store: Store = { version: 2, leads: raw.leads, handoffs: Array.isArray(raw.handoffs) ? raw.handoffs : [] };
        // Version 1 marked every lead active, herdr chats included, before a herdr chat had lead mode.
        if ((raw.version as number) !== 2) for (const l of Object.values(store.leads)) if (l.ref.startsWith('herdr:')) l.active = false;
        return store;
    }

    private load(): void {
        this.fileAt = this.fileStamp();
        try {
            const store = this.readStore();
            if (store) this.stored = store;
        } catch (err) {
            if ((err as NodeJS.ErrnoException)?.code !== 'ENOENT') console.warn('[lead] load:', err instanceof Error ? err.message : err);
        }
    }

    private syncFile(): void {
        if (!this.options.file) return;
        const at = this.fileStamp();
        if (!at || at === this.fileAt) return;
        this.fileAt = at;
        let file: Store | null = null;
        try {
            file = this.readStore();
        } catch {
            return;
        }
        if (!file) return;
        const mine = this.stored;
        let added = 0;
        for (const [k, l] of Object.entries(file.leads)) {
            const have = mine.leads[k];
            if (!have) {
                mine.leads[k] = l;
                added++;
                continue;
            }
            const known = new Set(have.children.map((c) => c.ref));
            for (const c of l.children ?? []) {
                if (!known.has(c.ref)) {
                    have.children.push(c);
                    added++;
                }
            }
        }
        const seen = new Set(mine.handoffs.map((h) => `${h.from}\u0000${h.to}\u0000${h.at}`));
        for (const h of file.handoffs) {
            if (!seen.has(`${h.from}\u0000${h.to}\u0000${h.at}`)) {
                mine.handoffs.push(h);
                added++;
            }
        }
        if (added > 0) console.log(`[lead] leads.json was changed by another process: ${added} new entries read`);
    }

    private save(): void {
        try {
            fs.mkdirSync(path.dirname(this.options.file), { recursive: true });
            const tmp = `${this.options.file}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(this.store, null, 1));
            fs.renameSync(tmp, this.options.file);
            this.fileAt = this.fileStamp(); // its own write is not a change from elsewhere
        } catch (err) {
            console.warn('[lead] save:', err instanceof Error ? err.message : err);
        }
    }

    private changed(...refs: string[]): void {
        try {
            this.host.changed?.(refs);
        } catch {
            /* a broadcast is best effort */
        }
    }

    start(): void {
        if (this.tick) return;
        this.syncHerdrLeadMode();
        this.tick = setInterval(() => void this.sweep(), this.options.tickMs ?? TICK_MS);
        this.tick.unref?.();
    }

    stop(): void {
        if (this.tick) clearInterval(this.tick);
        this.tick = null;
    }

    // ── References ───────────────────────────────────────────────────

    private ref(v: unknown, what = 'ref'): { ref: string; p: ParsedRef } {
        const p = parseRef(v);
        if (!p) throw new LeadError(400, `${what} must be alma:<threadId>, herdr:<pane> or herdr:<computerId>/<pane>`);
        return { ref: (v as string).trim(), p };
    }

    private async computers(): Promise<(LeadComputer & { state: string })[]> {
        if (this.computersCache && this.now() - this.computersCache.at < 60_000) return this.computersCache.list;
        try {
            const list = await this.host.computers();
            this.computersCache = { at: this.now(), list };
            return list;
        } catch {
            return this.computersCache?.list ?? [];
        }
    }

    private async findComputer(q: unknown): Promise<LeadComputer | null> {
        if (typeof q !== 'string') return null;
        const trimmed = q.trim();
        const low = trimmed.toLowerCase();
        if (!trimmed || low === 'local' || low === 'this' || low === 'here') return null;
        const all = await this.computers();
        const s = q.trim();
        const lower = s.toLowerCase();
        const partial = all.filter(c => c.label.toLowerCase().includes(lower));
        const c = all.find(x => x.id === s) ?? all.find(x => x.label.toLowerCase() === lower) ?? (partial.length === 1 ? partial[0] : undefined);
        if (!c) throw new LeadError(404, `no computer matches "${s}" (alma herdr computers lists them)`);
        return { id: c.id, label: c.label };
    }

    private computerLabel(id: string): LeadComputer {
        const c = this.computersCache?.list.find(x => x.id === id);
        return { id, label: c?.label ?? id };
    }

    private snapPanes(): Map<
        string,
        { workspace_id?: string; agent?: string | null; agent_status?: string | null; turn_title?: string | null; cwd?: string | null }
    > | null {
        const h = this.host.herdr();
        if (!h || !h.online()) return null;
        const snap = h.snapshot() as {
            workspaces?: { workspace_id: string; folder?: string | null; worktree?: { checkout_path?: string; repo_root?: string } | null }[];
            panes?: {
                pane_id: string;
                workspace_id?: string;
                agent?: string | null;
                agent_status?: string | null;
                turn_title?: string | null;
                cwd?: string | null;
            }[];
        } | null;
        if (!snap?.panes) return null;
        const wsFolder = new Map<string, string>();
        for (const ws of snap.workspaces ?? []) {
            const root = ws.folder || ws.worktree?.checkout_path || ws.worktree?.repo_root;
            if (ws.workspace_id && root) wsFolder.set(ws.workspace_id, root);
        }
        for (const p of snap.panes) {
            if (p.workspace_id && p.cwd && !wsFolder.has(p.workspace_id)) wsFolder.set(p.workspace_id, p.cwd);
        }
        return new Map(snap.panes.map(p => [p.pane_id, p.cwd || !p.workspace_id ? p : { ...p, cwd: wsFolder.get(p.workspace_id) ?? p.cwd }]));
    }

    /** A conversation's title, agent and folder, as well as can be told synchronously (using cached remote info when available). */
    private describe(p: ParsedRef): { title: string; agent: LeadAgent; cwd: string | null; workspaceId: string | null; projectId: string | null } {
        if (p.kind === 'alma') {
            const t = this.host.thread(p.threadId);
            return { title: t?.title || 'Chat', agent: 'alma', cwd: t?.cwd ?? null, workspaceId: null, projectId: t?.projectId ?? null };
        }
        if (p.computerId) {
            const chat = this.remoteChats.get(p.computerId)?.chats?.get(p.pane);
            if (chat) {
                const agent = isAgent(chat.agent) ? chat.agent : 'claude';
                return { title: chat.title || AGENT_LABELS[agent], agent, cwd: chat.cwd ?? null, workspaceId: chat.workspace_id ?? null, projectId: null };
            }
            return { title: 'Chat', agent: 'claude', cwd: null, workspaceId: null, projectId: null };
        }
        const pane = this.snapPanes()?.get(p.pane);
        const agent = isAgent(pane?.agent) ? pane.agent : 'claude';
        return { title: pane?.turn_title || AGENT_LABELS[agent], agent, cwd: pane?.cwd ?? null, workspaceId: pane?.workspace_id ?? null, projectId: null };
    }

    /** Like describe, warming the remote computer's chat list first when p is on another computer. */
    private async describeRef(
        p: ParsedRef
    ): Promise<{ title: string; agent: LeadAgent; cwd: string | null; workspaceId: string | null; projectId: string | null }> {
        if (p.kind === 'herdr' && p.computerId) await this.remotePanes(p.computerId);
        return this.describe(p);
    }

    // ── Leads ────────────────────────────────────────────────────────

    private leadOf(ref: string): LeadRec | undefined {
        return this.store.leads[ref];
    }

    private ensureLead(ref: string, p: ParsedRef, title?: string): LeadRec {
        let l = this.store.leads[ref];
        if (!l) {
            const d = this.describe(p);
            // Lead mode is switched on only by start; a chat that just starts threads keeps its tools.
            l = { ref, title: title || d.title, goal: '', active: false, createdAt: this.now(), updatedAt: this.now(), children: [] };
            this.store.leads[ref] = l;
        }
        return l;
    }

    private info(l: LeadRec): LeadInfo {
        const p = parseRef(l.ref);
        // An Alma chat's title follows the chat.
        const title = p?.kind === 'alma' ? this.host.thread(p.threadId)?.title || l.title : l.title;
        return {
            ref: l.ref,
            title,
            goal: l.goal,
            active: l.active,
            createdAt: l.createdAt,
            open: openOf(l.ref, p?.kind === 'herdr' && p.computerId ? this.computerLabel(p.computerId) : null),
        };
    }

    /** Whether an Alma chat is in lead mode (its turns get the lead's tools and instructions). */
    isLeadThread(threadId: string): boolean {
        return this.store.leads[almaRef(threadId)]?.active === true;
    }

    /** Direct Alma child thread IDs belonging to an Alma lead (active or lead-panel-archived). */
    almaChildren(leadThreadId: string): string[] {
        const l = this.store.leads[almaRef(leadThreadId)];
        if (!l) return [];
        const out: string[] = [];
        for (const c of l.children) {
            const p = parseRef(c.ref);
            if (p?.kind === 'alma') out.push(p.threadId);
        }
        return out;
    }

    /** Every [leadThreadId, childThreadId] Alma pair recorded in leads.json (for metadata backfill). */
    allAlmaPairs(): [string, string][] {
        const out: [string, string][] = [];
        for (const l of Object.values(this.store.leads)) {
            const lp = parseRef(l.ref);
            if (lp?.kind !== 'alma') continue;
            for (const c of l.children) {
                const cp = parseRef(c.ref);
                if (cp?.kind === 'alma' && cp.threadId !== lp.threadId) {
                    out.push([lp.threadId, cp.threadId]);
                }
            }
        }
        return out;
    }

    /** Whether ref (alma:… or herdr:…) is any lead's child, archived or not (notifyMute.ts). */
    isChildRef(ref: string): boolean {
        return isChildRefIn(this.store.leads, ref);
    }

    /** The lead's standing instructions for its next turn, or null for a chat that does not lead. */
    contextFor(threadId: string): string | null {
        const l = this.store.leads[almaRef(threadId)];
        if (!l?.active) return null;
        return leadContext({
            ref: l.ref,
            title: l.title,
            goal: l.goal,
            children: l.children.map(c => ({
                n: c.n,
                title: c.title,
                agent: c.agent,
                computer: c.computer?.label ?? null,
                state: this.live.get(c.ref)?.state ?? (c.lastState || 'idle'),
                archived: c.archived,
                ...(c.isolated ? { isolated: true } : {}),
            })),
        });
    }

    startLead(b: Record<string, unknown>): LeadInfo {
        const { ref, p } = this.ref(b.ref);
        if (p.kind === 'alma' && !this.host.thread(p.threadId)) throw new LeadError(404, 'Thread not found');
        if (p.kind === 'herdr' && p.computerId) throw new LeadError(400, "a chat on another computer is put in lead mode by that computer's Alma");
        const l = this.ensureLead(ref, p, typeof b.title === 'string' ? b.title.trim() : undefined);
        const was = l.active;
        l.active = true;
        if (typeof b.goal === 'string' && b.goal.trim()) l.goal = b.goal.trim().slice(0, 4000);
        l.updatedAt = this.now();
        this.save();
        if (p.kind === 'herdr' && !was) this.herdrLeadModeChanged(ref, true, b.self === true);
        this.changed(ref);
        return this.info(l);
    }

    /** Lead mode off: the chat has all its tools again; its threads stay listed and keep reporting. */
    stopLead(b: Record<string, unknown>): LeadInfo {
        const { ref, p } = this.ref(b.ref);
        const l = this.leadOf(ref);
        if (!l) throw new LeadError(404, 'not a lead');
        const was = l.active;
        l.active = false;
        l.updatedAt = this.now();
        this.save();
        if (p.kind === 'herdr' && was) this.herdrLeadModeChanged(ref, false, b.self === true);
        this.changed(ref);
        return this.info(l);
    }

    // ── Lead mode in herdr chats (hook.ts) ───────────────────────────

    private get hookDir(): string {
        return this.options.hookDir ?? path.dirname(this.options.file);
    }

    /** The local herdr chats in lead mode get markers; the hook is installed once one does. */
    private syncHerdrLeadMode(): void {
        const url = this.options.apiUrl?.();
        if (!url) return;
        const want = new Map<string, string>();
        for (const l of Object.values(this.store.leads)) {
            const p = l.active ? parseRef(l.ref) : null;
            if (p?.kind === 'herdr' && !p.computerId) want.set(p.pane, url);
        }
        if (this.markersSynced && this.syncedMarkerUrl === url && this.syncedMarkers.size === want.size) {
            let same = true;
            for (const [k, v] of want) {
                if (this.syncedMarkers.get(k) !== v) {
                    same = false;
                    break;
                }
            }
            if (same) return;
        }
        try {
            if (this.options.hookHome !== null) {
                if (want.size && !this.hooksInstalled) {
                    installLeadHooks(this.hookDir, this.options.hookHome ?? undefined, this.options.hookEnv);
                    this.hooksInstalled = true;
                    this.hooksRepaired = true;
                } else if (!want.size && !this.hooksRepaired) {
                    repairLeadHooks(this.hookDir, this.options.hookHome ?? undefined, this.options.hookEnv);
                    this.hooksRepaired = true;
                }
            }
            syncPaneMarkers(this.hookDir, want);
            this.markersSynced = true;
            this.syncedMarkerUrl = url;
            this.syncedMarkers = want;
        } catch (err) {
            console.warn('[lead] lead mode markers:', err instanceof Error ? err.message : err);
        }
    }

    private herdrLeadModeChanged(ref: string, on: boolean, self: boolean): void {
        this.syncHerdrLeadMode();
        if (self) return;
        // On then off before the chat heard either: it needs neither.
        if (this.pendingNotes.has(ref)) this.pendingNotes.delete(ref);
        else this.pendingNotes.set(ref, leadModeNote(on));
        void this.deliverNotes();
    }

    private notesInFlight: Promise<void> | null = null;

    /** One delivery at a time: a sweep during startLead's send must not type the note twice. */
    private deliverNotes(): Promise<void> {
        if (!this.notesInFlight)
            this.notesInFlight = this.deliverNotesOnce().finally(() => {
                this.notesInFlight = null;
            });
        return this.notesInFlight;
    }

    private async deliverNotesOnce(): Promise<void> {
        for (const [ref, text] of [...this.pendingNotes]) {
            const l = this.leadOf(ref);
            if (!l) {
                this.pendingNotes.delete(ref);
                continue;
            }
            if (await this.tellLead(l, text)) {
                if (this.pendingNotes.get(ref) === text) this.pendingNotes.delete(ref);
            }
        }
    }

    /**
     * The PreToolUse hook's question for a herdr chat (`pane` on this
     * computer): null when the call may run, else why not. Only a chat in
     * lead mode is limited.
     */
    gate(pane: string, payload: unknown): string | null {
        if (!pane || this.store.leads[herdrRef(pane)]?.active !== true) return null;
        return leadHookRefusal(payload);
    }

    setGoal(b: Record<string, unknown>): LeadInfo {
        const { ref, p } = this.ref(b.ref);
        const l = this.ensureLead(ref, p);
        l.goal = typeof b.goal === 'string' ? b.goal.trim().slice(0, 4000) : '';
        l.updatedAt = this.now();
        this.save();
        this.changed(ref);
        return this.info(l);
    }

    all(): {
        leads: (LeadInfo & {
            counts: { total: number; working: number; needs_you: number; done: number };
            children: string[];
            childItems: { ref: string; n: number; agent: LeadAgent; kind: 'alma' | 'herdr'; title: string; state: ChildState; open: LeadOpen }[];
        })[];
        childThreads: string[];
    } {
        const leads = Object.values(this.store.leads)
            .filter(l => l.active || l.children.some(c => !c.archived))
            .sort((a, b) => b.updatedAt - a.updatedAt)
            .map(l => {
                const ordered = l.children.filter(c => !c.archived).sort((a, b) => a.n - b.n);
                const states = ordered.map(c => this.live.get(c.ref)?.state ?? (c.lastState || 'idle'));
                return {
                    ...this.info(l),
                    counts: {
                        total: states.length,
                        working: states.filter(s => s === 'working' || s === 'starting').length,
                        needs_you: states.filter(s => s === 'needs_you').length,
                        done: states.filter(s => s === 'done' || s === 'idle').length,
                    },
                    // The threads' refs, oldest first: a sidebar files them under the lead.
                    children: ordered.map(c => c.ref),
                    childItems: ordered.map((c, i) => {
                        const p = parseRef(c.ref);
                        const kind = p?.kind ?? 'alma';
                        const title = p?.kind === 'alma' ? this.host.thread(p.threadId)?.title || c.title : c.title;
                        return {
                            ref: c.ref,
                            n: c.n,
                            agent: c.agent,
                            kind,
                            title,
                            state: states[i],
                            open: openOf(c.ref, c.computer),
                        };
                    }),
                };
            });
        // Every Alma chat some lead has as a thread, archived ones and those of
        // a lead not listed above included: a client keeps them out of its
        // unread list (postmortem 627).
        const childThreads = new Set<string>();
        for (const l of Object.values(this.store.leads)) {
            for (const c of l.children) {
                const p = parseRef(c.ref);
                if (p?.kind === 'alma' && p.threadId && c.ref !== l.ref) childThreads.add(p.threadId);
            }
        }
        return { leads, childThreads: [...childThreads] };
    }

    // ── Children ─────────────────────────────────────────────────────

    private view(c: ChildRec): ChildView {
        const live = this.live.get(c.ref);
        const p = parseRef(c.ref)!;
        const title = p.kind === 'alma' ? this.host.thread(p.threadId)?.title || c.title : c.title;
        return {
            ref: c.ref,
            n: c.n,
            agent: c.agent,
            kind: p.kind,
            computer: c.computer,
            title,
            origin: c.origin,
            state: live?.state ?? (c.lastState || 'starting'),
            lastReply: live?.lastReply ?? null,
            updatedAt: live?.updatedAt ?? c.createdAt,
            archived: c.archived,
            ...(c.isolated ? { isolated: true } : {}),
            open: openOf(c.ref, c.computer),
        };
    }

    /** A lead's thread by ref or `#n`. */
    private childOf(l: LeadRec, v: unknown): ChildRec {
        const s = typeof v === 'string' ? v.trim() : typeof v === 'number' ? `#${v}` : '';
        const m = /^#?(\d+)$/.exec(s);
        const c = m ? l.children.find(x => x.n === Number(m[1])) : l.children.find(x => x.ref === s);
        if (!c) throw new LeadError(404, `no thread ${s || '(none)'} in this lead`);
        return c;
    }

    /** The lead a request is about: `lead`, else the lead that has `child` among its threads. */
    private leadFor(b: Record<string, unknown>, childKey = 'child'): LeadRec {
        if (b.lead !== undefined) {
            const { ref } = this.ref(b.lead, 'lead');
            const l = this.leadOf(ref);
            if (!l) throw new LeadError(404, 'not a lead (alma lead start)');
            return l;
        }
        const child = b[childKey];
        const refs = Array.isArray(child) ? child : [child];
        for (const r of refs) {
            if (typeof r !== 'string') continue;
            const l = Object.values(this.store.leads).find(x => x.children.some(c => c.ref === r.trim()));
            if (l) return l;
        }
        throw new LeadError(400, 'lead required');
    }

    private addChild(l: LeadRec, c: Omit<ChildRec, 'n' | 'createdAt' | 'archived' | 'lastState' | 'reportedState'>, reported = ''): ChildRec {
        const existing = l.children.find(x => x.ref === c.ref);
        if (existing) {
            existing.archived = false;
            return existing;
        }
        if (l.children.filter(x => !x.archived).length >= CHILDREN_MAX)
            throw new LeadError(409, `a lead holds at most ${CHILDREN_MAX} threads; archive finished ones`);
        // A thread joins one lead at a time.
        for (const other of Object.values(this.store.leads)) if (other !== l) other.children = other.children.filter(x => x.ref !== c.ref);
        const rec: ChildRec = {
            ...c,
            n: l.children.reduce((m, x) => Math.max(m, x.n), 0) + 1,
            createdAt: this.now(),
            archived: false,
            lastState: '',
            reportedState: reported,
        };
        l.children.push(rec);
        l.updatedAt = this.now();
        return rec;
    }

    async spawn(b: Record<string, unknown>): Promise<ChildView> {
        const { ref: leadRef, p: leadP } = this.ref(b.lead, 'lead');
        const title = typeof b.title === 'string' ? b.title.trim().slice(0, 200) : '';
        const brief = typeof b.brief === 'string' ? b.brief.trim() : '';
        if (!title) throw new LeadError(400, 'title required');
        if (!brief) throw new LeadError(400, 'brief required');
        const l = this.ensureLead(leadRef, leadP);
        const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
        const computer = await this.findComputer(b.computer);
        const leadDesc = await this.describeRef(leadP);
        const cwd = str(b.cwd);
        const workspace = str(b.workspace);
        const isolated = b.isolated === true;
        let agent: LeadAgent;
        if (b.agent !== undefined) {
            if (!isAgent(b.agent)) throw new LeadError(400, 'agent is alma, claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy');
            agent = b.agent;
        } else if (isolated && !cwd && !workspace && !computer) {
            agent = 'alma';
        } else agent = cwd || workspace || computer || leadP.kind === 'herdr' ? (this.host.defaultAgent() as LeadAgent) : 'alma';
        if (agent === 'alma' && computer) throw new LeadError(400, 'an Alma chat runs on this computer; --computer is for coding agents');
        if (isolated && agent !== 'alma') throw new LeadError(400, '--isolated is only supported for Alma chats (--agent alma)');
        const n = l.children.reduce((m, x) => Math.max(m, x.n), 0) + 1;
        const text = childBrief({ leadTitle: this.info(l).title, leadRef, title, brief, n, isolated });
        const model = str(b.model);
        const { effort, herdrArgs: herdrEffortArgs } = resolveLeadEffort(agent, str(b.effort) ?? str(b.reasoningEffort));
        let ref: string;
        if (agent === 'alma') {
            const explicitProject = str(b.projectId);
            const projectId = isolated ? (explicitProject ?? null) : (explicitProject ?? leadDesc.projectId);
            // The lead chat's reasoning effort, unless --effort says otherwise
            // (children ran at the default medium under a high lead; Discord: theearlywinter).
            const childEffort = effort ?? (leadP.kind === 'alma' ? (this.host.thread(leadP.threadId)?.effort ?? undefined) : undefined);
            const preserveNoProject = isolated ? !projectId : leadP.kind === 'alma' && !explicitProject && leadDesc.projectId === null;
            const threadId = this.host.createThread(title, {
                projectId,
                ...(model ? { model } : {}),
                ...(childEffort ? { effort: childEffort } : {}),
                ...(leadP.kind === 'alma' ? { leadParentId: leadP.threadId } : {}),
                ...(preserveNoProject ? { preserveNoProject: true } : {}),
                ...(isolated ? { isolated: true } : {}),
            });
            ref = almaRef(threadId);
            const child = this.addChild(l, { ref, agent, computer: null, title, origin: 'spawn', brief, ...(isolated ? { isolated: true } : {}) });
            this.save();
            const r = await this.host.sendAlma(threadId, text, {
                ...(leadP.kind === 'alma' && !isolated ? { fromThreadId: leadP.threadId } : {}),
                ...(model ? { model } : {}),
                ...(childEffort ? { reasoningEffort: childEffort } : {}),
            });
            if (r.status >= 400) {
                const msg = (r.body as { error?: string })?.error ?? `HTTP ${r.status}`;
                this.live.set(ref, { state: 'error', lastReply: msg, updatedAt: this.now() });
                this.changed(leadRef);
                throw new LeadError(r.status, `the thread was made (${ref}) but its first turn did not start: ${msg}`);
            }
            this.live.set(ref, { state: 'starting', lastReply: null, updatedAt: this.now() });
            this.changed(leadRef, ref);
            return this.view(child);
        }
        const fromCompId = leadP.kind === 'herdr' ? (leadP.computerId ?? null) : null;
        const sameComputer = fromCompId === (computer?.id ?? null);
        const where = cwd ?? (workspace ? undefined : sameComputer || !fromCompId ? (leadDesc.cwd ?? undefined) : undefined);
        const newWorkspace = b.newWorkspace === true || b.new_workspace === true;
        const mergedArgs = [...(model ? ['--model', model] : []), ...herdrEffortArgs];
        const args = mergedArgs.length > 0 ? mergedArgs : undefined;
        const pane = await this.startHerdr(
            computer,
            {
                text,
                agent,
                title,
                ...(where ? { cwd: where } : {}),
                ...(workspace ? { workspace } : {}),
                ...(sameComputer && leadDesc.workspaceId ? { caller_workspace: leadDesc.workspaceId } : {}),
                // Its lead's child in Herdr Core: the snapshot says whose it is, so a Mac viewing
                // this computer nests it too, without this computer's leads.json (bot@telestargate).
                ...(sameComputer && leadP.kind === 'herdr' ? { parent_pane: leadP.pane } : {}),
                ...(newWorkspace ? { new_workspace: true } : {}),
                ...(args ? { args } : {}),
            },
            !sameComputer
        );
        ref = herdrRef(pane, computer?.id);
        const child = this.addChild(l, { ref, agent, computer, title, origin: 'spawn', brief });
        this.freshAt.set(ref, this.now());
        this.live.set(ref, { state: 'starting', lastReply: null, updatedAt: this.now() });
        this.save();
        this.changed(leadRef, ref);
        return this.view(child);
    }

    /** Opens a herdr chat with `text` here or on `computer`; its pane id. */
    private async startHerdr(
        computer: LeadComputer | null,
        body: {
            text: string;
            agent: string;
            title: string;
            cwd?: string;
            workspace?: string;
            caller_workspace?: string;
            new_workspace?: boolean;
            args?: string[];
        },
        translateLocalCwd = true
    ): Promise<string> {
        if (computer) {
            if (body.cwd && translateLocalCwd) body = { ...body, cwd: remoteCwd(body.cwd, os.homedir()) };
            const r = await this.host.remote(computer.id, 'POST', 'task', body);
            const o = r.body as { result?: { pane_id?: string }; error?: { message?: string } } | null;
            if (o?.result?.pane_id) return o.result.pane_id;
            const msg = o?.error?.message ?? `HTTP ${r.status}`;
            const m = /--pane ([^\s`]+)/.exec(msg);
            if (m) return m[1];
            throw new LeadError(r.status >= 400 ? r.status : 502, `${computer.label}: ${msg}`);
        }
        const h = this.host.herdr();
        if (!h) throw new LeadError(503, 'herdr is not available on this computer');
        if (!(await h.ensureOnline())) throw new LeadError(503, 'herdr is not running');
        const before = new Set(this.snapPanes()?.keys() ?? []);
        try {
            const r = await h.start(body);
            return r.pane_id;
        } catch (err) {
            const msg = err instanceof Error ? err.message : String(err);
            // A chat that opened but stopped at its trust or sign-in screen is
            // still the thread: it needs the user.
            const m = /--pane ([^\s`]+)/.exec(msg);
            if (m) return m[1];
            const opened = [...(this.snapPanes()?.entries() ?? [])].filter(([id, p]) => !before.has(id) && (!p.agent || p.agent === body.agent));
            if (opened.length === 1) return opened[0][0];
            throw new LeadError(502, msg);
        }
    }

    async send(b: Record<string, unknown>): Promise<{ ok: true; steered?: boolean; ignored?: string[]; warning?: string }> {
        const text = typeof b.text === 'string' ? b.text.trim() : '';
        if (!text) throw new LeadError(400, 'text required');
        const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
        const explicitEffort = str(b.effort) ?? str(b.reasoningEffort);
        const l = this.leadFor(b);
        const c = this.childOf(l, b.child);
        const p = parseRef(c.ref)!;
        const leadP = parseRef(l.ref);
        if (p.kind === 'alma') {
            if (explicitEffort && !LEAD_EFFORTS.includes(explicitEffort)) {
                throw new LeadError(400, `effort is ${LEAD_EFFORTS.join(', ')}`);
            }
            c.reportedState = '';
            // Explicit --effort overrides for this turn; otherwise preserve the child's own effort.
            const effort = explicitEffort ?? this.host.thread(p.threadId)?.effort ?? undefined;
            const r = await this.host.sendAlma(p.threadId, text, {
                ...(leadP?.kind === 'alma' && !c.isolated ? { fromThreadId: leadP.threadId } : {}),
                ...(effort ? { reasoningEffort: effort } : {}),
            });
            if (r.status >= 400) throw new LeadError(r.status, (r.body as { error?: string })?.error ?? `HTTP ${r.status}`);
            this.live.set(c.ref, { ...(this.live.get(c.ref) ?? { lastReply: null }), state: 'working', updatedAt: this.now() });
            l.updatedAt = this.now();
            this.save();
            this.changed(l.ref, c.ref);
            const rb = (r.body ?? null) as { steered?: boolean; ignored?: unknown; warning?: unknown } | null;
            if (rb?.steered) {
                if (explicitEffort) {
                    const ignored = Array.isArray(rb.ignored) && rb.ignored.length ? (rb.ignored as string[]) : ['reasoningEffort'];
                    const warning =
                        typeof rb.warning === 'string' && rb.warning
                            ? rb.warning
                            : 'Thread is mid-turn (steered); reasoningEffort ignored for the active turn';
                    return { ok: true, steered: true, ignored, warning };
                }
                return { ok: true, steered: true };
            }
            return { ok: true };
        }
        if (explicitEffort) {
            throw new LeadError(
                400,
                `--effort cannot be changed on an existing ${c.agent} chat; pass --effort on alma lead spawn / alma lead handoff or use the agent's own command`
            );
        }
        c.reportedState = '';
        if (p.computerId) {
            const r = await this.host.remote(p.computerId, 'POST', 'task', { text, pane: p.pane });
            const o = r.body as { error?: { message?: string } } | null;
            if (r.status >= 400 || o?.error) throw new LeadError(r.status >= 400 ? r.status : 409, o?.error?.message ?? `HTTP ${r.status}`);
        } else {
            const h = this.host.herdr();
            if (!h || !(await h.ensureOnline())) throw new LeadError(503, 'herdr is not running');
            const panes = this.snapPanes();
            if (panes && !panes.get(p.pane)) throw new LeadError(404, 'that chat is closed');
            if (panes?.get(p.pane)?.agent_status === 'working') throw new LeadError(409, 'that chat is mid-turn; wait for it (alma lead wait) and send again');
            try {
                await h.start({ text, pane: p.pane });
            } catch (err) {
                throw new LeadError(502, err instanceof Error ? err.message : String(err));
            }
        }
        this.freshAt.set(c.ref, this.now());
        this.live.set(c.ref, { ...(this.live.get(c.ref) ?? { lastReply: null }), state: 'working', updatedAt: this.now() });
        l.updatedAt = this.now();
        this.save();
        this.changed(l.ref, c.ref);
        return { ok: true };
    }

    async attach(b: Record<string, unknown>): Promise<ChildView> {
        const { ref: leadRef, p: leadP } = this.ref(b.lead, 'lead');
        const { ref, p } = this.ref(b.child, 'child');
        if (ref === leadRef) throw new LeadError(400, 'a lead cannot lead itself');
        const l = this.ensureLead(leadRef, leadP);
        const d = await this.describeRef(p);
        const computer = p.kind === 'herdr' && p.computerId ? this.computerLabel(p.computerId) : null;
        await this.refreshOne(ref, p, computer);
        const state = this.live.get(ref)?.state ?? 'idle';
        // What it is doing now is not news to the lead: only the next stop is.
        const child = this.addChild(l, { ref, agent: d.agent, computer, title: d.title, origin: 'attach', brief: '' }, isStopped(state) ? state : '');
        child.lastState = state;
        this.lastPolled.set(ref, this.now());
        this.save();
        if (leadP.kind === 'alma' && p.kind === 'alma') this.host.linkLeadChild?.(p.threadId, leadP.threadId);
        this.changed(leadRef, ref);
        return this.view(child);
    }

    archive(b: Record<string, unknown>): ChildView {
        const l = this.leadFor(b);
        const c = this.childOf(l, b.child);
        c.archived = b.archived === undefined ? true : b.archived === true;
        if (!c.archived) this.woken.add(c.ref);
        l.updatedAt = this.now();
        this.save();
        const p = parseRef(c.ref);
        if (p?.kind === 'alma') {
            try {
                this.host.archiveLeadChild?.(p.threadId, l.ref, c.archived);
            } catch (err) {
                console.warn('[Lead] archive chat:', err);
            }
        }
        this.changed(l.ref, c.ref);
        return this.view(c);
    }

    // ── Watching ─────────────────────────────────────────────────────

    private setLive(ref: string, state: ChildState, lastReply: string | null | undefined, title?: string): void {
        const prev = this.live.get(ref);
        const reply = lastReply === undefined ? (prev?.lastReply ?? null) : lastReply ? clip(lastReply, REPLY_MAX) : (prev?.lastReply ?? null);
        const report = lastReply ? clipEnds(lastReply, REPORT_MAX) : (prev?.report ?? null);
        if (prev && prev.state === state && prev.lastReply === reply && (prev.report ?? null) === report && (title === undefined || prev.title === title)) return;
        this.live.set(ref, { state, lastReply: reply, report, updatedAt: prev?.state === state ? prev.updatedAt : this.now(), ...(title ? { title } : {}) });
    }

    private remoteChats = new Map<
        string,
        { at: number; chats: Map<string, { workspace_id?: string; agent?: string | null; status?: string | null; title?: string; cwd?: string | null }> | null }
    >();

    private async remotePanes(
        computerId: string
    ): Promise<Map<string, { workspace_id?: string; agent?: string | null; status?: string | null; title?: string; cwd?: string | null }> | null> {
        const cached = this.remoteChats.get(computerId);
        if (cached && this.now() - cached.at < 3_000) return cached.chats;
        let chats: Map<string, { workspace_id?: string; agent?: string | null; status?: string | null; title?: string; cwd?: string | null }> | null = null;
        try {
            const r = await this.host.remote(computerId, 'GET', 'workspaces');
            const ws = (
                r.body as {
                    workspaces?: {
                        workspace_id?: string;
                        folder?: string | null;
                        chats?: { pane_id: string; agent?: string | null; status?: string; title?: string; cwd?: string | null }[];
                    }[];
                }
            )?.workspaces;
            if (Array.isArray(ws)) {
                chats = new Map(
                    ws.flatMap(w => (w.chats ?? []).map(c => [c.pane_id, { ...c, workspace_id: w.workspace_id, cwd: c.cwd || w.folder || null }] as const))
                );
            }
        } catch {
            chats = null;
        }
        this.remoteChats.set(computerId, { at: this.now(), chats });
        return chats;
    }

    private knownState(c: ChildRec): ChildState | '' {
        const lv = this.live.get(c.ref);
        if (lv) return lv.state;
        if (c.lastState) return c.lastState;
        return (c.reportedState as ChildState | '') || '';
    }

    /** Whether c is in a terminal stopped state already reported, outside fresh window and not woken. */
    private isChildSettled(c: ChildRec, nowMs: number): boolean {
        if (!c.reportedState) return false;
        if (this.woken.has(c.ref)) return false;
        const fresh = this.freshAt.get(c.ref);
        if (fresh && nowMs - fresh < FRESH_MS) return false;
        const st = this.knownState(c);
        if (!st || !isStopped(st) || st === 'needs_you') return false;
        return true;
    }

    /** Marks a tracked Alma child thread for immediate polling on the next sweep. */
    wakeThread(threadId: string, running = false): void {
        if (!threadId) return;
        const ref = almaRef(threadId);
        let found = false;
        for (const l of Object.values(this.store.leads)) {
            for (const c of l.children) {
                if (c.archived || c.ref !== ref) continue;
                found = true;
                if (running && c.reportedState) c.reportedState = '';
            }
        }
        if (found) this.woken.add(ref);
    }

    /** Wakes tracked Alma child threads from thread-sync broadcast events. */
    observeThreadEvent(type: string, data: Record<string, unknown> | null | undefined): void {
        if (!data) return;
        if (type === 'thread_generating') {
            if (typeof data.id === 'string' && data.id && data.isGenerating === true) this.wakeThread(data.id, true);
        } else if (type === 'generation_completed' || type === 'generation_error' || type === 'generation_stopped') {
            if (typeof data.threadId === 'string' && data.threadId) this.wakeThread(data.threadId, false);
        } else if (type === 'thread_deleted') {
            if (typeof data.id === 'string' && data.id) this.wakeThread(data.id, false);
        }
    }

    private async refreshOne(
        ref: string,
        p: ParsedRef,
        _computer: LeadComputer | null,
        panes = this.snapPanes(),
        settledState: ChildState | '' = ''
    ): Promise<void> {
        const settled = settledState !== '';
        const prev = this.live.get(ref);
        if (p.kind === 'alma') {
            let st: { state: string; reply: string | null; answered: boolean } | null;
            if (this.host.almaStatusOpt) {
                const wantReply = !settled && (!prev || prev.state === 'starting');
                st = this.host.almaStatusOpt(p.threadId, wantReply);
                if (st && !wantReply && st.state !== 'running') {
                    const needFull =
                        (!settled && (!prev || !isStopped(prev.state) || prev.lastReply === null)) ||
                        (settled && finishedClass(st.state) !== finishedClass(settledState));
                    if (needFull) {
                        const full = this.host.almaStatusOpt(p.threadId, true);
                        if (full) st = full;
                    }
                }
                if (st && !wantReply && st.state === 'running' && prev && (prev.state === 'working' || prev.state === 'needs_you')) {
                    st = { ...st, answered: true };
                }
            } else {
                st = this.host.almaStatus(p.threadId);
            }
            if (!st) return this.setLive(ref, 'missing', undefined);
            const waits = st.state === 'running' ? await this.host.waitsOnUser(p.threadId).catch(() => false) : false;
            return this.setLive(ref, almaState(st.state, { waitsOnUser: waits, answered: st.answered }), st.reply);
        }
        const fresh = this.now() - (this.freshAt.get(ref) ?? 0) < FRESH_MS;
        const needsReply = (state: ChildState) => {
            if (settled && finishedClass(state) === finishedClass(settledState)) return false;
            return isStopped(state) && (!prev || !isStopped(prev.state) || prev.lastReply === null);
        };
        if (p.computerId) {
            const chats = await this.remotePanes(p.computerId);
            if (!chats) return this.setLive(ref, prev?.state ?? 'starting', undefined);
            const chat = chats.get(p.pane);
            if (fresh && (chat?.status === 'working' || chat?.status === 'blocked')) this.freshAt.delete(ref);
            const state = herdrState(chat ? { agent: chat.agent, status: chat.status } : null, { online: true, fresh: fresh && chat?.status !== 'blocked' });
            let reply: string | null | undefined;
            if (needsReply(state)) {
                try {
                    const r = await this.host.remote(p.computerId, 'GET', `chat?pane=${encodeURIComponent(p.pane)}&limit=40`);
                    const items = (r.body as { page?: { items?: { kind: string; text?: string }[] } })?.page?.items ?? [];
                    reply = [...items].reverse().find(i => i.kind === 'assistant' && i.text?.trim())?.text ?? null;
                } catch {
                    reply = undefined;
                }
            }
            return this.setLive(ref, state, reply, chat?.title || undefined);
        }
        const h = this.host.herdr();
        const pane = panes?.get(p.pane);
        // Seen at work: the ask has landed, so its next stop is real.
        if (fresh && (pane?.agent_status === 'working' || pane?.agent_status === 'blocked')) this.freshAt.delete(ref);
        const state = herdrState(pane ? { agent: pane.agent, status: pane.agent_status } : null, {
            online: !!panes,
            fresh: fresh && pane?.agent_status !== 'blocked',
        });
        let reply: string | null | undefined;
        if (h && panes && state !== 'missing' && needsReply(state)) reply = await h.lastReply(p.pane).catch(() => undefined);
        this.setLive(ref, state, reply, pane?.turn_title || undefined);
    }

    /** Refreshes active/unsettled threads and reports stops to their leads; settled historical threads are skipped on the fast tick. */
    async sweep(): Promise<void> {
        if (this.ticking) return;
        this.ticking = true;
        try {
            const nowMs = this.now();
            type Item = { l: LeadRec; c: ChildRec; p: ParsedRef; settledState: ChildState | ''; lastAt: number };
            const pollItems: Item[] = [];
            const localSettled: Item[] = [];
            const remoteSettled: Item[] = [];
            const activeRefs = new Set<string>();
            let needLocalPanes = false;
            for (const l of Object.values(this.store.leads)) {
                const recentActive = l.active && nowMs - l.updatedAt < SETTLED_LEAD_WINDOW_MS;
                for (const c of l.children) {
                    if (c.archived) continue;
                    const p = parseRef(c.ref);
                    if (!p) continue;
                    const isLocalHerdr = p.kind === 'herdr' && !p.computerId;
                    if (isLocalHerdr) needLocalPanes = true;
                    if (!this.isChildSettled(c, nowMs)) {
                        pollItems.push({ l, c, p, settledState: '', lastAt: 0 });
                        activeRefs.add(c.ref);
                        continue;
                    }
                    const ks = this.knownState(c);
                    if (isLocalHerdr) {
                        localSettled.push({ l, c, p, settledState: ks, lastAt: 0 });
                        continue;
                    }
                    if (!recentActive) continue;
                    let last = this.lastPolled.get(c.ref) ?? 0;
                    if (!last) {
                        last = this.startedAt;
                        this.lastPolled.set(c.ref, last);
                    }
                    if (nowMs - last >= SETTLED_POLL_MS) {
                        remoteSettled.push({ l, c, p, settledState: ks, lastAt: last });
                    }
                }
            }
            const panes = needLocalPanes ? this.snapPanes() : null;
            const touched = new Set<string>();

            // Settled local herdr panes are checked purely in memory against the snapshot.
            if (localSettled.length && panes) {
                for (const it of localSettled) {
                    if (it.p.kind !== 'herdr') continue;
                    const pane = panes.get(it.p.pane);
                    if (pane && (pane.agent_status === 'working' || pane.agent_status === 'blocked')) {
                        pollItems.push({ ...it, settledState: '' });
                        activeRefs.add(it.c.ref);
                        continue;
                    }
                    const state = herdrState(pane ? { agent: pane.agent, status: pane.agent_status } : null, { online: true, fresh: false });
                    const title = pane?.turn_title || undefined;
                    const before = this.live.get(it.c.ref);
                    const prevState = this.knownState(it.c);
                    if (!before && state === prevState && (!title || title === it.c.title || it.c.origin === 'spawn')) continue;
                    this.setLive(it.c.ref, state, undefined, title);
                    const now = this.live.get(it.c.ref);
                    if (now) {
                        if (now.title && now.title !== it.c.title && it.c.origin !== 'spawn') it.c.title = now.title;
                        if (!before || before.state !== now.state || before.lastReply !== now.lastReply) touched.add(it.l.ref);
                        if (it.c.lastState !== now.state) it.c.lastState = now.state;
                        this.judge(it.l, it.c, now.state);
                    }
                }
            }

            // Pick at most SETTLED_POLL_BATCH oldest due settled alma/remote refs per sweep.
            if (remoteSettled.length) {
                remoteSettled.sort((a, b) => a.lastAt - b.lastAt);
                const chosen = new Set<string>();
                for (const it of remoteSettled) {
                    if (activeRefs.has(it.c.ref)) {
                        pollItems.push(it);
                        continue;
                    }
                    if (!chosen.has(it.c.ref)) {
                        if (chosen.size >= SETTLED_POLL_BATCH) continue;
                        chosen.add(it.c.ref);
                    }
                    pollItems.push(it);
                }
            }

            // Deduplicate refreshOne by c.ref so a thread referenced by multiple leads is polled at most once per sweep.
            const refreshed = new Map<string, { before: Live | undefined; failed?: boolean }>();
            for (const it of pollItems) {
                let rs = refreshed.get(it.c.ref);
                if (!rs) {
                    const before = this.live.get(it.c.ref);
                    this.woken.delete(it.c.ref);
                    try {
                        await this.refreshOne(it.c.ref, it.p, it.c.computer, panes, it.settledState);
                        this.lastPolled.set(it.c.ref, this.now());
                        rs = { before };
                    } catch (err) {
                        console.warn('[lead] refresh', it.c.ref, err instanceof Error ? err.message : err);
                        rs = { before, failed: true };
                    }
                    refreshed.set(it.c.ref, rs);
                }
                if (rs.failed) continue;
                const now = this.live.get(it.c.ref);
                if (!now) continue;
                if (now.title && now.title !== it.c.title && it.c.origin !== 'spawn') it.c.title = now.title;
                const unchangedSettled = it.settledState !== '' && !rs.before && now.state === it.settledState && now.lastReply === null;
                if (!unchangedSettled && (!rs.before || rs.before.state !== now.state || rs.before.lastReply !== now.lastReply)) touched.add(it.l.ref);
                if (it.c.lastState !== now.state) it.c.lastState = now.state;
                this.judge(it.l, it.c, now.state);
            }
            for (const ref of touched) this.changed(ref);
            await this.deliverReports();
            this.syncHerdrLeadMode();
            if (this.pendingNotes.size) await this.deliverNotes();
        } finally {
            this.ticking = false;
        }
    }

    /** Arms a working thread; queues a stop the lead has not been told. */
    private judge(l: LeadRec, c: ChildRec, state: ChildState): void {
        if (!isStopped(state)) {
            if (c.reportedState) c.reportedState = '';
            return;
        }
        if (finishedClass(state) === finishedClass(c.reportedState)) return;
        // A told stop that the user looked at, or whose agent is gone since:
        // put to sleep, or not back yet after a restart. Not working in
        // between, nothing happened the lead must hear of.
        if (c.reportedState && (state === 'idle' || state === 'stopped' || state === 'missing')) return;
        c.reportedState = state;
        const pend = this.pendingReports.get(l.ref) ?? { refs: new Set<string>(), since: this.now() };
        pend.refs.add(c.ref);
        this.pendingReports.set(l.ref, pend);
    }

    private async deliverReports(): Promise<void> {
        let dirty = false;
        for (const [leadRef, pend] of this.pendingReports) {
            const l = this.leadOf(leadRef);
            if (!l) {
                this.pendingReports.delete(leadRef);
                continue;
            }
            // Several stops close together go in one message.
            if (this.now() - pend.since < COALESCE_MS && this.anyWorking(l)) continue;
            const items = [...pend.refs]
                .map(r => l.children.find(c => c.ref === r))
                .filter((c): c is ChildRec => !!c && !c.archived)
                .map(c => {
                    const v = this.view(c);
                    return { n: c.n, title: v.title, agent: c.agent, computer: c.computer?.label ?? null, state: v.state, lastReply: this.live.get(c.ref)?.report ?? v.lastReply };
                })
                .filter(it => isStopped(it.state));
            if (!items.length) {
                this.pendingReports.delete(leadRef);
                continue;
            }
            const remaining = l.children.filter(c => !c.archived && !pend.refs.has(c.ref) && !isStopped(this.live.get(c.ref)?.state ?? 'idle')).length;
            const text = reportText(items, remaining);
            const ok = await this.tellLead(l, text);
            if (ok) {
                l.updatedAt = this.now();
                this.pendingReports.delete(leadRef);
                dirty = true;
            }
        }
        if (dirty) this.save();
    }

    private anyWorking(l: LeadRec): boolean {
        return l.children.some(c => !c.archived && !isStopped(this.live.get(c.ref)?.state ?? 'idle'));
    }

    /** A message for any conversation as the lead would get one; false while it is busy (try again). */
    tellRef(ref: string, text: string): Promise<boolean> {
        return this.tellLead({ ref } as LeadRec, text);
    }

    private async tellLead(l: LeadRec, text: string): Promise<boolean> {
        const p = parseRef(l.ref);
        if (!p) return true;
        if (p.kind === 'alma') {
            if (!this.host.thread(p.threadId)) return true;
            const r = await this.host.leadTurn(p.threadId, text).catch(() => 'failed' as const);
            return r !== 'busy';
        }
        if (p.computerId) return true;
        const h = this.host.herdr();
        const pane = this.snapPanes()?.get(p.pane);
        if (!h || !pane) return !pane && !!this.snapPanes();
        if (pane.agent_status === 'working' || pane.agent_status === 'blocked') return false;
        try {
            await h.start({ text, pane: p.pane });
            return true;
        } catch (err) {
            console.warn('[lead] tell', l.ref, err instanceof Error ? err.message : err);
            return false;
        }
    }

    /** A thread for the lead itself: a stopped one's reply that the cards cut short comes whole, as `report`. */
    private waitView(c: ChildRec): ChildView & { report?: string } {
        const v = this.view(c);
        const report = this.live.get(c.ref)?.report;
        return isStopped(v.state) && report && report !== v.lastReply ? { ...v, report } : v;
    }

    async wait(b: Record<string, unknown>): Promise<{ children: (ChildView & { report?: string })[]; timedOut: boolean }> {
        const l = this.leadFor(b, 'children');
        const asked = Array.isArray(b.children) ? b.children : [];
        const kids = asked.length
            ? asked.map(x => this.childOf(l, x))
            : l.children.filter(c => !c.archived && !isStopped(this.live.get(c.ref)?.state ?? 'starting'));
        if (!kids.length) return { children: [], timedOut: false };
        const timeout = Math.min(Math.max(Number(b.timeoutMs) || WAIT_MAX_MS, 1_000), WAIT_MAX_MS);
        const any = b.any === true;
        const deadline = this.now() + timeout;
        const stoppedNow = () => kids.filter(c => isStopped(this.live.get(c.ref)?.state ?? 'starting'));
        let first = true;
        for (;;) {
            for (const c of kids) {
                // Right after a spawn or a send, the first look can still see the turn before.
                await this.refreshOne(c.ref, parseRef(c.ref)!, c.computer).catch(() => undefined);
            }
            const done = stoppedNow();
            const fresh = kids.some(c => this.now() - (this.freshAt.get(c.ref) ?? 0) < 4_000);
            if (!first || !fresh) {
                if (any ? done.length > 0 : done.length === kids.length) break;
            }
            first = false;
            if (this.now() >= deadline) {
                return { children: kids.map(c => this.waitView(c)), timedOut: true };
            }
            await new Promise(r => setTimeout(r, 2_000));
        }
        // What wait returned is told: no report of it follows.
        const pend = this.pendingReports.get(l.ref);
        let dirty = false;
        const nowMs = this.now();
        for (const c of kids) {
            const st = this.live.get(c.ref)?.state;
            if (st && isStopped(st)) {
                if (c.reportedState !== st) {
                    c.reportedState = st;
                    dirty = true;
                }
                if (c.lastState !== st) {
                    c.lastState = st;
                    dirty = true;
                }
                this.lastPolled.set(c.ref, nowMs);
                if (pend?.refs.delete(c.ref)) dirty = true;
            }
        }
        if (pend && !pend.refs.size) this.pendingReports.delete(l.ref);
        if (dirty) this.save();
        return { children: kids.map(c => this.waitView(c)), timedOut: false };
    }

    async read(q: Record<string, unknown>): Promise<{ ref: string; title: string; state: ChildState; text: string }> {
        const limit = Math.min(Math.max(Number(q.limit) || 20, 1), 200);
        let ref: string;
        const raw = typeof q.child === 'string' ? q.child.trim() : '';
        if (/^#?\d+$/.test(raw)) ref = this.childOf(this.leadFor(q, 'child'), raw).ref;
        else ref = this.ref(raw, 'child').ref;
        const p = parseRef(ref)!;
        const messages = await this.messagesOf(p, limit);
        if (!messages) throw new LeadError(404, 'no conversation for that reference');
        const computer = p.kind === 'herdr' && p.computerId ? this.computerLabel(p.computerId) : null;
        await this.refreshOne(ref, p, computer).catch(() => undefined);
        const d = this.describe(p);
        const owner = Object.values(this.store.leads)
            .flatMap(l => l.children)
            .find(c => c.ref === ref);
        return { ref, title: owner?.title ?? d.title, state: this.live.get(ref)?.state ?? 'idle', text: transcriptText(messages) };
    }

    private async messagesOf(p: ParsedRef, limit: number): Promise<LeadMessage[] | null> {
        return (await this.conversationOf(p, limit))?.messages ?? null;
    }

    /** A conversation's latest lines, and the session file they are read from (an Alma chat has none). */
    private async conversationOf(p: ParsedRef, limit: number): Promise<{ messages: LeadMessage[]; file: string | null } | null> {
        if (p.kind === 'alma') {
            const messages = this.host.almaMessages(p.threadId, limit);
            return messages ? { messages, file: null } : null;
        }
        if (p.computerId) {
            const r = await this.host.remote(p.computerId, 'GET', `chat?pane=${encodeURIComponent(p.pane)}&limit=${Math.min(limit * 3, 400)}`);
            const body = r.body as { page?: { items?: { kind: string; text?: string }[] }; file?: unknown } | null;
            const items = body?.page?.items;
            if (!Array.isArray(items)) return null;
            const messages = items
                .filter(i => (i.kind === 'user' || i.kind === 'assistant') && i.text?.trim())
                .map(i => ({ role: i.kind, text: i.text! }))
                .slice(-limit);
            return { messages, file: typeof body?.file === 'string' && body.file ? body.file : null };
        }
        const [messages, file] = await Promise.all([this.host.herdrMessages(p.pane, limit), this.host.herdrSessionFile(p.pane).catch(() => null)]);
        return messages ? { messages, file } : null;
    }

    // ── Links (what a chat view shows) ───────────────────────────────

    private linkOf(ref: string, agent: LeadAgent, computer: LeadComputer | null, title: string, at: number): LinkRef {
        const p = parseRef(ref);
        const t = p?.kind === 'alma' ? this.host.thread(p.threadId)?.title || title : title;
        return { ref, agent, kind: p?.kind ?? 'alma', computer, title: t, at, open: openOf(ref, computer) };
    }

    links(q: Record<string, unknown>): Record<string, unknown> {
        const { ref } = this.ref(q.ref);
        const l = this.leadOf(ref);
        const ledBy = Object.values(this.store.leads).find(x => x.children.some(c => c.ref === ref && !c.archived));
        const from = [...this.store.handoffs].reverse().find(h => h.to === ref);
        const to = this.store.handoffs.filter(h => h.from === ref);
        const body = {
            ref,
            lead: l ? this.info(l) : null,
            children: l ? l.children.map(c => this.view(c)) : [],
            ledBy: ledBy ? this.info(ledBy) : null,
            handoffFrom: from
                ? this.linkOf(
                      from.from,
                      from.fromAgent,
                      parseRef(from.from)?.kind === 'herdr' ? this.remoteComputerOf(from.from) : null,
                      from.fromTitle,
                      from.at
                  )
                : null,
            handoffTo: to.map(h => this.linkOf(h.to, h.agent, h.computer, h.title, h.at)),
        };
        // Times move every few seconds in nothing the client draws; the etag covers what it does.
        const etag = createHash('sha1').update(JSON.stringify(body)).digest('hex').slice(0, 16);
        if (typeof q.etag === 'string' && q.etag === etag) return { unchanged: true };
        if (l && l.children.some(c => !c.archived)) this.start();
        return { etag, ...body };
    }

    private remoteComputerOf(ref: string): LeadComputer | null {
        const p = parseRef(ref);
        return p?.kind === 'herdr' && p.computerId ? this.computerLabel(p.computerId) : null;
    }

    // ── Handoff ──────────────────────────────────────────────────────

    private async fetchRemoteAgents(computerId: string, timeoutMs: number): Promise<{ all: boolean; agents: LeadAgent[] } | null> {
        const cached = this.remoteAgentsCache.get(computerId);
        if (cached && this.now() - cached.at < REMOTE_AGENTS_TTL_MS) return cached;
        let timer: NodeJS.Timeout | undefined;
        const timeout = new Promise<null>(resolve => {
            timer = setTimeout(() => resolve(null), timeoutMs);
            timer.unref?.();
        });
        try {
            const r = await Promise.race([this.host.remote(computerId, 'GET', 'agents'), timeout]);
            if (!r || r.status !== 200 || !r.body || typeof r.body !== 'object' || !('installed' in r.body)) return null;
            const raw = r.body.installed;
            let rec: { at: number; all: boolean; agents: LeadAgent[] };
            if (raw === null) {
                rec = { at: this.now(), all: true, agents: [] };
            } else if (Array.isArray(raw)) {
                const found = new Set(raw.filter((x): x is string => typeof x === 'string'));
                rec = { at: this.now(), all: false, agents: CODING_AGENTS.filter(a => found.has(a)) };
            } else {
                return null;
            }
            this.remoteAgentsCache.set(computerId, rec);
            return rec;
        } catch {
            return null;
        } finally {
            if (timer !== undefined) clearTimeout(timer);
        }
    }

    async targets(q: Record<string, unknown>): Promise<Record<string, unknown>> {
        const installed = new Set(await this.host.installedAgents().catch(() => [] as string[]));
        const computers = await this.computers();
        let computer: string | null = null;
        let cwd: string | null = null;
        let projectId: string | null = null;
        if (typeof q.ref === 'string') {
            const p = parseRef(q.ref);
            if (p) {
                const d = await this.describeRef(p);
                if (p.kind === 'herdr' && p.computerId) computer = p.computerId;
                cwd = d.cwd;
                projectId = d.projectId;
            }
        }
        const reqComp = typeof q.computer === 'string' ? q.computer.trim() : '';
        const perComp = await Promise.all(
            computers.map(async c => {
                if (c.id !== computer && c.id !== reqComp && c.state !== 'ready' && c.state !== 'online' && c.state !== '') return null;
                const timeoutMs = c.id === computer || c.id === reqComp ? REMOTE_AGENTS_TIMEOUT_MS : REMOTE_AGENTS_OTHER_TIMEOUT_MS;
                return this.fetchRemoteAgents(c.id, timeoutMs);
            })
        );
        let defaultAgent: LeadAgent = 'alma';
        try {
            const d = this.host.defaultAgent();
            if (isAgent(d) && installed.has(d)) defaultAgent = d;
        } catch {
            /* Alma */
        }
        return {
            agents: [
                { id: 'alma', label: AGENT_LABELS.alma, installed: true },
                ...CODING_AGENTS.map(a => ({ id: a, label: AGENT_LABELS[a], installed: installed.has(a) })),
            ],
            computers: computers.map((c, i) => {
                const ra = perComp[i];
                if (!ra) return { id: c.id, label: c.label, state: c.state };
                const set = new Set<string>(ra.agents);
                return {
                    id: c.id,
                    label: c.label,
                    state: c.state,
                    agents: CODING_AGENTS.map(a => ({ id: a, label: AGENT_LABELS[a], installed: ra.all || set.has(a) })),
                };
            }),
            computer,
            cwd,
            projectId,
            defaultAgent,
        };
    }

    async handoff(b: Record<string, unknown>): Promise<{ target: LinkRef; child: ChildView | null }> {
        const { ref: fromRef, p: fromP } = this.ref(b.from, 'from');
        const to = (b.to && typeof b.to === 'object' ? b.to : {}) as Record<string, unknown>;
        if (!isAgent(to.agent)) throw new LeadError(400, 'to.agent is alma, claude, codex, pi, omp, amp, opencode, devin, hermes, agy, grok or codebuddy');
        const agent = to.agent;
        const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
        const computer = await this.findComputer(to.computer);
        if (agent === 'alma' && computer) throw new LeadError(400, 'an Alma chat runs on this computer');
        const { effort, herdrArgs: herdrEffortArgs } = resolveLeadEffort(
            agent,
            str(to.effort) ?? str(to.reasoningEffort) ?? str(b.effort) ?? str(b.reasoningEffort)
        );
        const note = typeof b.note === 'string' ? b.note.trim().slice(0, 8000) : '';
        const d = await this.describeRef(fromP);
        const fromComputer = fromP.kind === 'herdr' && fromP.computerId ? this.computerLabel(fromP.computerId) : null;
        const fromAgent: LeadAgent = d.agent;
        const fromTitle = d.title;
        const conversation = await this.conversationOf(fromP, 60).catch(() => null);
        const messages = conversation?.messages ?? [];
        if (!messages.length && !note) throw new LeadError(400, 'nothing to hand off: the conversation is empty and there is no note');
        let summary: string | null = null;
        if (messages.length) {
            const transcript = clip(transcriptText(messages.map(m => ({ role: m.role, text: clip(m.text, 4000) }))), 60_000);
            summary = await this.host.summarize(transcript).catch(() => null);
        }
        // The session file is read where it lies: named with its computer when the next agent runs on another.
        const sameComputer = (fromP.kind === 'herdr' ? (fromP.computerId ?? null) : null) === (computer?.id ?? null);
        const brief = handoffBrief({
            fromRef,
            fromTitle,
            fromAgent,
            summary: summary ?? excerptSummary(messages),
            note,
            readCommand: `alma lead read ${fromRef} --limit 40`,
            sessionFile: conversation?.file ?? null,
            sessionFileOn: sameComputer ? null : (fromComputer?.label ?? 'the computer it was handed off from'),
        });
        const title = clip(fromTitle, 120);
        const model = str(to.model);
        let toRef: string;
        if (agent === 'alma') {
            const projectId = str(to.projectId) ?? d.projectId;
            const threadId = this.host.createThread(title, {
                projectId,
                ...(model ? { model } : {}),
                ...(effort ? { effort } : {}),
            });
            toRef = almaRef(threadId);
            const r = await this.host.sendAlma(threadId, brief, {
                ...(model ? { model } : {}),
                ...(effort ? { reasoningEffort: effort } : {}),
            });
            if (r.status >= 400) throw new LeadError(r.status, (r.body as { error?: string })?.error ?? `HTTP ${r.status}`);
            this.live.set(toRef, { state: 'starting', lastReply: null, updatedAt: this.now() });
        } else {
            const cwd = str(to.cwd) ?? (sameComputer ? (d.cwd ?? undefined) : undefined);
            const workspace = str(to.workspace);
            const newWorkspace = to.newWorkspace === true || to.new_workspace === true || b.newWorkspace === true || b.new_workspace === true;
            if (computer && !cwd && !workspace) throw new LeadError(400, `a folder on ${computer.label} is needed (cwd)`);
            const mergedArgs = [...(model ? ['--model', model] : []), ...herdrEffortArgs];
            const pane = await this.startHerdr(
                computer,
                {
                    text: brief,
                    agent,
                    title,
                    ...(cwd ? { cwd } : {}),
                    ...(workspace ? { workspace } : {}),
                    ...(sameComputer && d.workspaceId ? { caller_workspace: d.workspaceId } : {}),
                    ...(newWorkspace ? { new_workspace: true } : {}),
                    ...(mergedArgs.length ? { args: mergedArgs } : {}),
                },
                !sameComputer
            );
            toRef = herdrRef(pane, computer?.id);
            this.freshAt.set(toRef, this.now());
            this.live.set(toRef, { state: 'starting', lastReply: null, updatedAt: this.now() });
        }
        const at = this.now();
        this.store.handoffs.push({ from: fromRef, to: toRef, agent, fromAgent, computer, title, fromTitle, note: clip(note, 500), at });
        if (this.store.handoffs.length > HANDOFFS_MAX) this.store.handoffs.splice(0, this.store.handoffs.length - HANDOFFS_MAX);
        // A thread of a lead hands its work on inside that lead.
        let child: ChildView | null = null;
        const lead = Object.values(this.store.leads).find(x => x.children.some(c => c.ref === fromRef));
        if (lead) {
            const rec = this.addChild(lead, { ref: toRef, agent, computer, title, origin: 'handoff', brief: note });
            const old = lead.children.find(c => c.ref === fromRef);
            if (old) old.archived = true;
            const leadP = parseRef(lead.ref);
            const toP = parseRef(toRef);
            if (leadP?.kind === 'alma' && toP?.kind === 'alma') this.host.linkLeadChild?.(toP.threadId, leadP.threadId);
            child = this.view(rec);
        }
        this.save();
        if (fromP.kind === 'alma') {
            const where = agent === 'alma' ? 'another Alma chat' : `${AGENT_LABELS[agent]}${computer ? ` on ${computer.label}` : ''}`;
            this.host.notice(fromP.threadId, `Handed off to ${where} (${toRef}).`);
        }
        this.changed(fromRef, toRef, ...(lead ? [lead.ref] : []));
        return { target: this.linkOf(toRef, agent, computer, title, at), child };
    }

    /** One line per thread, for `alma lead status`. */
    status(q: Record<string, unknown>): { lead: LeadInfo; children: ChildView[] } {
        const { ref } = this.ref(q.ref ?? q.lead, 'lead');
        const l = this.leadOf(ref);
        if (!l) throw new LeadError(404, 'not a lead (alma lead start)');
        return { lead: this.info(l), children: l.children.map(c => this.view(c)) };
    }
}
