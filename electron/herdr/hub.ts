import os from 'os';
import { HerdrClient, socketPresent } from './client';
import { mergeSnapshots, type coreSnapshot } from './core-snapshot';
import type { HerdrSetupState } from './core-setup';
import type { MigrateMoved, MigrateSkipped, MigrateState } from './migrate';

/** An agent moving between lifecycle states, e.g. working → blocked. */
export interface HerdrStatusChange {
    pane_id: string;
    tab_id: string;
    workspace_id: string;
    agent: string;
    title: string;
    from: string;
    to: string;
    at: number;
}

/** What the phone receives on /ws/herdr. */
export type HerdrHubMessage =
    | { type: 'snapshot'; snapshot: unknown }
    /** `reason` says why herdr is offline: where Alma looked, or what went wrong. */
    | { type: 'herdr'; online: boolean; reason?: string; setup?: HerdrSetupState }
    | { type: 'status'; change: HerdrStatusChange }
    /** The pinned chats and workspaces, in pin order: on connect and whenever they change. */
    | { type: 'pins'; tabs: string[]; workspaces: string[] }
    /** Thread groups (tabId -> {id, name}): on connect and whenever they change. */
    | { type: 'groups'; groups: Record<string, { id: string; name: string }> }
    /** Chats put off until later (tabId -> unix ms): on connect and whenever they change. */
    | { type: 'later'; tabs: Record<string, number> }
    /** How many chats are archived (archive.ts): on connect and whenever it changes. */
    | { type: 'archived'; count: number }
    /**
     * Moving the old herdr's chats into Herdr Core (migrate.ts): how many
     * the old herdr holds, how far Herdr Core is from running (`running`,
     * or a setup phase), and the move under way or last done. `auto`: the
     * user asked, so each chat moves once it settles; `stuck`: those that
     * won't move by themselves, and why. On connect and whenever any of it
     * changes.
     */
    | { type: 'migrate'; legacy: number; core: string; state?: MigrateState; auto?: boolean; stuck?: MigrateSkipped[] }
    /** A chat moved into Herdr Core: its old ids and new ones. */
    | { type: 'moved'; moved: MigrateMoved }
    /**
     * Where making the worktree a client asked for under `id` is
     * (`worktree.progress` of tab.create / workspace.create): a step of the
     * script (WorktreeStep), then `open` as the tab is opened in it.
     */
    | { type: 'worktree_progress'; id: string; step: string; detail: string };

interface SnapPane {
    pane_id: string;
    tab_id: string;
    workspace_id: string;
    agent?: string | null;
    agent_status?: string | null;
    agent_session?: unknown;
    terminal_title_stripped?: string | null;
}

type Listener = (message: HerdrHubMessage) => void;

/** What the hub needs of a backend: its sockets, a snapshot, and events. */
interface Backend<T> {
    socket: string;
    sockets(): string[];
    subscribe(onEvent: (event: string, params?: Record<string, unknown>) => void, onClose: (err: Error) => void): () => void;
    snapshot(): Promise<T>;
}

/** herdr-core, which Herdr.app runs on: its snapshot already in herdr's shape. */
export interface HerdrCoreBackend {
    client: Pick<Backend<unknown>, 'socket' | 'sockets' | 'subscribe'>;
    snapshot(): Promise<ReturnType<typeof coreSnapshot>>;
}

/** An event stream that reopens after a backoff when it drops. */
class EventStream {
    unsubscribe: (() => void) | null = null;
    private backoff = 1_000;
    private retryAt = 0;

    ensure(backend: Pick<Backend<unknown>, 'subscribe'>, onEvent: (event: string, params?: Record<string, unknown>) => void, stopped: () => boolean): void {
        if (this.unsubscribe || stopped() || Date.now() < this.retryAt) return;
        const started = Date.now();
        this.unsubscribe = backend.subscribe(onEvent, () => {
            this.unsubscribe = null;
            if (stopped()) return;
            if (Date.now() - started > 10_000) this.backoff = 1_000;
            // The first refresh after the backoff reopens the stream.
            this.retryAt = Date.now() + this.backoff;
            this.backoff = Math.min(this.backoff * 2, 15_000);
        });
    }

    close(): void {
        this.unsubscribe?.();
        this.unsubscribe = null;
    }
}

const POLL_MS = 2_000;
const IDLE_POLL_MS = 10_000;
/**
 * How long reads may keep failing, with herdr's socket still there, before
 * an online hub says herdr stopped. One read that timed out (Node busy for
 * a moment, herdr slow to answer) put up "herdr isn't running" and a Start
 * button beside a Herdr Core that was up (alma-releases#794). A refused or
 * missing socket is a stopped herdr at once.
 */
const OFFLINE_GRACE_MS = 15_000;
const RETRY_MS = 1_000;
const DEBOUNCE_MS = 80;
/**
 * How soon a title that only moved its spinner reads herdr again. herdr-core
 * sends an event for every title an agent sets, and omp (and any agent with
 * a spinner in its title) sets one a frame while it works: each was a full
 * read, decorate and broadcast 80 ms later, back to back for as long as one
 * worked, and every client redrew for each (X: @stlomib, "多个任务agent执行时
 * … alma cpu占用持续超 100%"). Such a title waits for this, or the next read.
 */
const SPINNER_TITLE_MS = 1_000;

/**
 * A title without its spinner frames: the braille spinners and the marks
 * agents cycle through while they work (TITLE_MARKS' set), wherever they
 * stand (omp's `π ⠋ label`).
 */
export function spinnerless(title: string): string {
    return title.replace(/[\u2800-\u28ff·✢✳✶✻✽*•⏺◐◓◑◒○●✦✧]/gu, '').replace(/\s+/g, ' ').trim();
}

/**
 * Keeps the latest herdr snapshot and fans changes out to the phone. herdr
 * events trigger a debounced refresh; a slow poll catches what the topology
 * events don't cover (agent status, titles). When herdr isn't running the
 * hub only checks for its socket now and then.
 *
 * Both herdrs are read: the old one, and herdr-core with the new Herdr.app
 * on it. Their workspaces are shown side by side; either one answering is
 * online.
 */
/** Statuses by how much they need the person, most first. */
const PRESSING = ['blocked', 'working', 'done', 'idle'];

/**
 * The snapshot with the decorated panes, and the rest made to agree with
 * them: a tab's agent_status is herdr's roll-up of its panes, and the
 * `agents` list repeats each agent pane's status and session. Where Alma
 * corrected a pane (a turn its transcript shows still running, the session
 * its agent really holds), those still had herdr's word, and a client that
 * reads the tab's status (a phone's list of chats) showed the old one.
 */
export function rollUp(raw: Record<string, unknown>, panes: SnapPane[]): Record<string, unknown> {
    const before = new Map((raw.panes as SnapPane[]).map(p => [p.pane_id, p]));
    const changed = panes.filter(p => {
        const was = before.get(p.pane_id);
        return was !== p && !!was && (was.agent_status !== p.agent_status || JSON.stringify(was.agent_session) !== JSON.stringify(p.agent_session));
    });
    if (!changed.length) return { ...raw, panes };
    const out: Record<string, unknown> = { ...raw, panes };
    const tabsChanged = new Set(changed.filter(p => before.get(p.pane_id)!.agent_status !== p.agent_status).map(p => p.tab_id));
    if (tabsChanged.size && Array.isArray(raw.tabs)) {
        out.tabs = (raw.tabs as { tab_id?: string; agent_status?: string }[]).map(t => {
            if (!t.tab_id || !tabsChanged.has(t.tab_id)) return t;
            const statuses = panes.filter(p => p.tab_id === t.tab_id && p.agent).map(p => p.agent_status ?? '');
            const top = PRESSING.find(s => statuses.includes(s));
            return top && top !== t.agent_status ? { ...t, agent_status: top } : t;
        });
    }
    if (Array.isArray(raw.agents)) {
        const byPane = new Map(changed.map(p => [p.pane_id, p]));
        out.agents = (raw.agents as { pane_id?: string }[]).map(a => {
            const p = a.pane_id ? byPane.get(a.pane_id) : undefined;
            if (!p) return a;
            return { ...a, agent_status: p.agent_status, ...(p.agent_session ? { agent_session: p.agent_session } : {}) };
        });
    }
    return out;
}

export class HerdrHub {
    private snapshotJson: string | null = null;
    private snapshot: unknown = null;
    /** The last snapshot as herdr gave it, before `paneExtras` were added. */
    private raw: Record<string, unknown> | null = null;
    private paneExtras: ((paneId: string, pane: Record<string, unknown>) => Record<string, unknown> | undefined) | null = null;
    /** Each pane's agent and status as last sent, to see one leave. */
    private agents = new Map<string, { agent: string; status: string }>();
    /** Panes whose agent left mid-turn: which agent, and when. */
    private exited = new Map<string, { agent: string; at: number }>();
    private status = new Map<string, string>();
    private online = false;
    private backendsOnline = { herdr: false, core: false };
    private offlineReason: string | undefined;
    private listeners = new Set<Listener>();
    private pollTimer: NodeJS.Timeout | null = null;
    private debounceTimer: NodeJS.Timeout | null = null;
    /** A read for titles that only moved a spinner (SPINNER_TITLE_MS). */
    private titleTimer: NodeJS.Timeout | null = null;
    /** Each terminal's last title from herdr-core's events, without its spinner. */
    private titles = new Map<string, string>();
    private events = new EventStream();
    private coreEvents = new EventStream();
    private refreshing = false;
    /** When reads began failing while online with herdr's socket in place (OFFLINE_GRACE_MS). */
    private failingSince: number | null = null;
    /**
     * Each backend's last snapshot and when it was read. With the old herdr
     * and herdr-core both up, one of them missing a read dropped all its
     * panes from the merged snapshot until the next poll: an open chat
     * asked for its pane in that moment, was told the pane was gone, and
     * wiped its messages (the herdr chat emptied out at random).
     */
    private lastRead: { herdr?: { snap: Record<string, unknown>; at: number }; core?: { snap: ReturnType<typeof coreSnapshot>; at: number } } = {};
    /** A kick came while a refresh was out: its read may predate the change, so read again after it. */
    private kickedMidRefresh = false;
    private stopped = true;
    private setup: (() => HerdrSetupState | undefined) | null = null;
    private workspaceExtras: ((workspaceId: string, panes: readonly Record<string, unknown>[]) => Record<string, unknown> | undefined) | null = null;

    constructor(
        readonly client: HerdrClient,
        readonly core: HerdrCoreBackend | null = null
    ) {}

    start(): void {
        if (!this.stopped) return;
        this.stopped = false;
        void this.refresh();
    }

    stop(): void {
        this.stopped = true;
        if (this.pollTimer) clearTimeout(this.pollTimer);
        if (this.debounceTimer) clearTimeout(this.debounceTimer);
        if (this.titleTimer) clearTimeout(this.titleTimer);
        this.pollTimer = this.debounceTimer = this.titleTimer = null;
        this.events.close();
        this.coreEvents.close();
    }

    /** Asks for a refresh soon, e.g. after the phone changed something. */
    kick(): void {
        if (this.stopped || this.debounceTimer) return;
        this.debounceTimer = setTimeout(() => {
            this.debounceTimer = null;
            if (this.refreshing) this.kickedMidRefresh = true;
            else void this.refresh();
        }, DEBOUNCE_MS);
    }

    /**
     * An event from herdr: a refresh soon, but for a title that only moved
     * its spinner, which waits for the next read or SPINNER_TITLE_MS.
     */
    private onEvent(event: string, params?: Record<string, unknown>): void {
        const terminal = params?.terminal;
        const data = params?.data as { title?: unknown } | undefined;
        if (event === 'title' && typeof terminal === 'string' && typeof data?.title === 'string') {
            const title = spinnerless(data.title);
            const was = this.titles.get(terminal);
            this.titles.set(terminal, title);
            if (was === title) {
                if (!this.debounceTimer && !this.titleTimer && !this.stopped) {
                    this.titleTimer = setTimeout(() => {
                        this.titleTimer = null;
                        this.kick();
                    }, SPINNER_TITLE_MS);
                }
                return;
            }
        }
        this.kick();
    }

    /** Registers a listener and returns its first messages and a way to leave. */
    join(listener: Listener): { initial: HerdrHubMessage[]; leave: () => void } {
        this.listeners.add(listener);
        const initial: HerdrHubMessage[] = [this.herdrMessage()];
        if (this.snapshot) initial.push({ type: 'snapshot', snapshot: this.snapshot });
        return { initial, leave: () => this.listeners.delete(listener) };
    }

    /**
     * Adds fields of Alma's own to each pane of the snapshots sent out, e.g.
     * the latest turn's title, or a status the transcript corrects. Status
     * changes are read after them, so a corrected status pushes too.
     */
    setPaneExtras(extras: (paneId: string, pane: Record<string, unknown>) => Record<string, unknown> | undefined): void {
        this.paneExtras = extras;
    }

    /**
     * Adds fields of Alma's own to each workspace of the snapshots sent out:
     * the more folders it spans (workspace-dirs.ts), whether it's a git
     * repository and its worktree choice (worktree.ts). `panes` are the
     * snapshot's, in order.
     */
    setWorkspaceExtras(extras: (workspaceId: string, panes: readonly Record<string, unknown>[]) => Record<string, unknown> | undefined): void {
        this.workspaceExtras = extras;
    }

    /** Sends the snapshot again because a pane's extras changed. */
    redecorate(): void {
        if (this.raw && this.online) this.apply(this.raw);
    }

    currentSnapshot(): unknown {
        return this.snapshot;
    }

    rawSnapshot(): unknown {
        return this.raw;
    }

    isOnline(): boolean {
        return this.online;
    }

    /** Which herdrs answered last: the old one, herdr-core (Herdr.app's). */
    backends(): { herdr: boolean; core: boolean } {
        return this.online ? this.backendsOnline : { herdr: false, core: false };
    }

    /** Why herdr is offline, when it is. */
    whyOffline(): string | undefined {
        return this.offlineReason;
    }

    private schedulePoll(ms: number): void {
        if (this.stopped) return;
        if (this.pollTimer) clearTimeout(this.pollTimer);
        this.pollTimer = setTimeout(() => void this.refresh(), ms);
    }

    private async refresh(): Promise<void> {
        if (this.stopped || this.refreshing) return;
        this.refreshing = true;
        // This read has the titles a spinner moved.
        if (this.titleTimer) clearTimeout(this.titleTimer);
        this.titleTimer = null;
        try {
            const [old, core] = await Promise.all([
                read(this.client, 'herdr', () => this.client.snapshot()),
                this.core ? read(this.core.client, 'herdr-core', () => this.core!.snapshot()) : null,
            ]);
            if (this.stopped) return;
            if (!old.snap && !core?.snap) {
                const stopped = (old.missing || old.refused) && (!core || core.missing || core.refused);
                if (this.online && !stopped) {
                    this.failingSince ??= Date.now();
                    if (Date.now() - this.failingSince < OFFLINE_GRACE_MS) {
                        this.schedulePoll(RETRY_MS);
                        return;
                    }
                }
                this.failingSince = null;
                // Herdr.app not installed isn't worth a word; it failing is.
                this.setOnline(false, [old.reason, core?.missing ? '' : core?.reason].filter(Boolean).join(' · '));
                this.schedulePoll(old.missing && (!core || core.missing) ? IDLE_POLL_MS : POLL_MS);
                return;
            }
            this.failingSince = null;
            this.backendsOnline = { herdr: !!old.snap, core: !!core?.snap };
            this.setOnline(true);
            const stopped = () => this.stopped;
            if (old.snap) this.events.ensure(this.client, () => this.kick(), stopped);
            if (core?.snap && this.core) this.coreEvents.ensure(this.core.client, (event, params) => this.onEvent(event, params), stopped);
            // The other one answered: a read that failed for a moment, its
            // socket still there, keeps that backend's panes from its last
            // read instead of dropping them for a poll.
            const now = Date.now();
            const held = <T>(r: { snap: T | null; missing?: boolean; refused?: boolean }, last: { snap: T; at: number } | undefined): T | null =>
                r.snap ?? (!r.missing && !r.refused && last && now - last.at < OFFLINE_GRACE_MS ? last.snap : null);
            const oldSnap = held(old, this.lastRead.herdr);
            const coreSnap: ReturnType<typeof coreSnapshot> | null = core ? held<ReturnType<typeof coreSnapshot>>(core, this.lastRead.core) : null;
            if (old.snap) this.lastRead.herdr = { snap: old.snap, at: now };
            else if (!oldSnap) delete this.lastRead.herdr;
            if (core?.snap) this.lastRead.core = { snap: core.snap, at: now };
            else if (!coreSnap) delete this.lastRead.core;
            this.apply(mergeSnapshots(oldSnap, coreSnap));
            this.schedulePoll(POLL_MS);
        } finally {
            this.refreshing = false;
            // Without this a kick landing mid-read (tab.create's, say) was
            // lost, and what it was for waited for the next poll.
            if (this.kickedMidRefresh) {
                this.kickedMidRefresh = false;
                this.kick();
            }
        }
    }

    private apply(raw: Record<string, unknown>): void {
        this.raw = raw;
        const snap = this.decorate(raw);
        const json = JSON.stringify(snap);
        const changed = json !== this.snapshotJson;
        const first = this.snapshotJson === null;
        this.snapshotJson = json;
        this.snapshot = snap;

        const panes = Array.isArray(snap.panes) ? (snap.panes as SnapPane[]) : [];
        const next = new Map<string, string>();
        const changes: HerdrStatusChange[] = [];
        const now = Date.now();
        for (const p of panes) {
            if (!p.agent) continue;
            const to = p.agent_status ?? '';
            next.set(p.pane_id, to);
            const prev = this.status.get(p.pane_id);
            if (!first && prev !== undefined && prev !== to) {
                changes.push({
                    pane_id: p.pane_id,
                    tab_id: p.tab_id,
                    workspace_id: p.workspace_id,
                    agent: p.agent,
                    title: p.terminal_title_stripped ?? '',
                    from: prev,
                    to,
                    at: now,
                });
            }
        }
        this.status = next;
        if (this.titles.size) {
            const live = new Set(panes.map(p => (p as { terminal_id?: unknown }).terminal_id));
            for (const id of this.titles.keys()) if (!live.has(id)) this.titles.delete(id);
        }

        if (changed) this.broadcast({ type: 'snapshot', snapshot: snap });
        for (const change of changes) this.broadcast({ type: 'status', change });
    }

    /**
     * Adds Alma's own fields to the panes, and `agent_exited` to a pane whose
     * agent left while it was working or waiting on the person: it quit
     * mid-turn (crashed, killed), and someone should look. It stays until
     * an agent runs there again or the pane closes.
     */
    private decorate(raw: Record<string, unknown>): Record<string, unknown> {
        const extras = this.paneExtras;
        if (!Array.isArray(raw.panes)) return raw;
        const now = Date.now();
        const agents = new Map<string, { agent: string; status: string }>();
        const ids = new Set<string>();
        const panes = (raw.panes as SnapPane[]).map(p => {
            const more = extras?.(p.pane_id, p as unknown as Record<string, unknown>);
            const pane: SnapPane & { agent_exited?: { agent: string; at: number } } = more ? { ...p, ...more } : p;
            ids.add(pane.pane_id);
            if (pane.agent) {
                agents.set(pane.pane_id, { agent: pane.agent, status: pane.agent_status ?? '' });
                this.exited.delete(pane.pane_id);
                return pane;
            }
            const was = this.agents.get(pane.pane_id);
            if (was && (was.status === 'working' || was.status === 'blocked')) this.exited.set(pane.pane_id, { agent: was.agent, at: now });
            const exited = this.exited.get(pane.pane_id);
            return exited ? { ...pane, agent_exited: exited } : pane;
        });
        for (const id of this.exited.keys()) if (!ids.has(id)) this.exited.delete(id);
        this.agents = agents;
        const out = rollUp(raw, panes);
        const wsExtras = this.workspaceExtras;
        if (!wsExtras || !Array.isArray(out.workspaces)) return out;
        return {
            ...out,
            workspaces: (out.workspaces as { workspace_id: string }[]).map(w => {
                const more = wsExtras(w.workspace_id, panes as unknown as Record<string, unknown>[]);
                return more ? { ...w, ...more } : w;
            }),
        };
    }

    private setOnline(on: boolean, reason?: string): void {
        const changed = this.online !== on || (!on && reason !== this.offlineReason);
        this.offlineReason = on ? undefined : reason;
        if (!changed) return;
        this.online = on;
        if (!on) {
            // Forget statuses so a herdr restart doesn't look like changes.
            this.status.clear();
            this.snapshotJson = null;
        }
        this.broadcast(this.herdrMessage());
    }

    /**
     * Where setting up Herdr Core stands, sent with `herdr` while it is
     * offline: what the sidebar offers in its place (install, start).
     */
    setSetup(setup: () => HerdrSetupState | undefined): void {
        this.setup = setup;
    }

    /** Sends the `herdr` message again: the setup changed. */
    announce(): void {
        this.broadcast(this.herdrMessage());
    }

    /** Sends a message of Alma's own to every listener. */
    notify(message: HerdrHubMessage): void {
        this.broadcast(message);
    }

    /** Reads herdr now; true when it answers. */
    async check(): Promise<boolean> {
        if (this.stopped) return false;
        while (this.refreshing) await new Promise(r => setTimeout(r, 50));
        await this.refresh();
        return this.online;
    }

    private herdrMessage(): HerdrHubMessage {
        const all = this.setup?.();
        // Online, only coding agents being installed are worth sending.
        const setup = !this.online ? all : all?.agents?.length ? { phase: all.phase, agents: all.agents, installable: all.installable } : undefined;
        return { type: 'herdr', online: this.online, reason: this.offlineReason, ...(setup ? { setup } : {}) };
    }

    private broadcast(message: HerdrHubMessage): void {
        for (const listener of this.listeners) {
            try {
                listener(message);
            } catch {
                /* one bad listener doesn't stop the rest */
            }
        }
    }
}

/**
 * The snapshot from the socket in use, or else from the first other
 * candidate that answers, which becomes the one in use: herdr may live
 * under another config directory or session, and a socket file can
 * outlive its server.
 */
async function read<T>(
    backend: Pick<Backend<unknown>, 'socket' | 'sockets'>,
    name: string,
    snapshot: () => Promise<T>
): Promise<{ snap: T | null; reason?: string; missing?: boolean; refused?: boolean }> {
    const current = backend.socket;
    const sockets = [current, ...backend.sockets().filter(s => s !== current)].filter(s => socketPresent(s));
    if (!sockets.length) return { snap: null, missing: true, reason: `No ${name} socket at ${backend.sockets().map(tilde).join(', ')}` };
    let failure = '';
    // Every socket refused the connection (or went away): nothing listens.
    let refused = true;
    for (const socket of sockets) {
        backend.socket = socket;
        try {
            return { snap: await snapshot() };
        } catch (err) {
            const message = err instanceof Error ? err.message : String(err);
            failure ||= `${name} at ${tilde(socket)} didn't answer: ${message}`;
            if (!/\b(ECONNREFUSED|ENOENT)\b/.test(message)) refused = false;
        }
    }
    backend.socket = current;
    return { snap: null, reason: failure, refused };
}

const tilde = (p: string): string => (p.startsWith(os.homedir()) ? `~${p.slice(os.homedir().length)}` : p);
