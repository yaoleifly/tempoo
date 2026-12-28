import Database from 'better-sqlite3';
import { execFile, execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';

/**
 * Names the session of a Codex pane when herdr can't.
 *
 * herdr learns a Codex pane's session from its SessionStart hook, which
 * gives up when the hook input has no transcript_path, and Codex only
 * writes its rollout file with the first message. So a Codex tab opened
 * from the phone never names its session, and the phone can't show its
 * chat. This finds the rollout instead: a Codex TUI thread in the pane's
 * folder, started around when the pane first showed Codex, that no other
 * pane has. Only an answer that fits one pane alone is given.
 *
 * Several Codex tabs in one folder all fit the same thread that way, so the
 * pane's own Codex process comes first: its environment names the pane
 * (HERDR_PANE_ID in the old herdr, HC_TERMINAL_ID in herdr-core), and its
 * thread is the rollout it has open, else the one it resumed or the first one
 * started after it. The open rollout is the only way to name a thread resumed
 * from the picker: it began days ago, in a day folder nothing else reads
 * (Discord: Fu Hsi).
 *
 * Codex's own thread registry (the threads table in ~/.codex/state_N.sqlite)
 * settles what the files can't: a rollout it never registered is not a
 * thread a pane resumed, and a thread resumed from the picker is the one
 * registered thread in the folder written since the process started.
 */

interface Pane {
    pane_id: string;
    cwd?: string | null;
    agent?: string | null;
    agent_session?: { agent?: string; value?: string } | null;
    /** What herdr says the agent is doing ('working', 'idle', …), when it says. */
    agent_status?: string | null;
}

/** A running Codex inside a herdr pane. */
export interface CodexProcess {
    paneId: string;
    started: number;
    /** The thread `codex resume <id>` opened. */
    resume?: string;
    /** The rollout file the process is writing. */
    rollout?: string;
    /** Started as `codex resume` without an ID (the picker or `--last`): its thread began before it. */
    resumed?: boolean;
    /** The CODEX_HOME its environment points at, when it sets one. */
    home?: string;
    /**
     * Codex 0.165+'s app-server daemon, which runs every TUI's threads and
     * their hooks with the environment of the pane whose TUI started it. It
     * is no pane's Codex; paneId is the pane its hooks speak for.
     */
    daemon?: boolean;
    /**
     * A Codex outside herdr (Codex Desktop's app-server) with `rollout` open,
     * one of these for each it has open. paneId is ''.
     */
    external?: boolean;
}

/** How long after a pane was noted leaving its thread a write to that thread's rollout still counts as the leaving's own. */
const CODEX_LEFT_WRITTEN_MS = 5_000;

export interface Rollout {
    id: string;
    cwd: string;
    started: number;
    /** When the file was last written. */
    written?: number;
    /** Begun by the Codex TUI itself, not by an ACP client or Codex Desktop. */
    tui?: boolean;
    /** Begun by `codex exec`, which never runs in a pane. */
    exec?: boolean;
    /** A thread Codex runs beside the chat: its approval reviewer (guardian), a spawned subagent, memory consolidation. */
    side?: boolean;
    /** Its rollout file. */
    file?: string;
}

/** A thread in Codex's own registry. */
export interface CodexThread {
    id: string;
    cwd: string;
    created: number;
    updated: number;
    archived: boolean;
    /** See Rollout.side. */
    side?: boolean;
}

/**
 * Why a Codex pane's chat can't be shown yet: the folder and session folders
 * looked in, and the thread it may be on that other Codex tabs there could
 * have begun as well.
 */
export interface CodexSessionMiss {
    cwd: string;
    /** When its Codex started (or the pane was first seen running Codex). */
    since: number;
    searched: string[];
    thread?: string;
    thread_started?: number;
    rivals?: string[];
}

/** How long after a Codex started a thread it began is the one it was opened with. */
const OPENED_MS = 20_000;
/** How recently a thread must have been written for the one pane at work to be its writer. */
const FRESH_MS = 30_000;
/** How long before the pane showed Codex its thread may have started. */
const LEAD_MS = 60_000;
/** How long before its process started a thread may say it started (ps drops the fraction of a second). */
const PROCESS_SLACK_MS = 1_000;
/**
 * How soon after `codex resume <id>` starts its first screen may look like a
 * fresh chat: Codex draws its banner over an empty composer before the
 * thread's turns come back.
 */
const RESUME_SETTLE_MS = 30_000;
/** How long one look at the running processes is reused. */
const PROCESS_TTL_MS = 5_000;
/** How long one walk of every day folder is reused. */
const WRITTEN_TTL_MS = 30_000;
/** How much later than a folder-mate's thread another must have been written for that pane to be its writer. */
const FOLLOW_MS = 2_000;
/**
 * How much later than the pane's thread another must have been written for
 * the pane to have moved to it. A pane that moved leaves its old thread
 * quiet; two threads both being written are two Codexes at work. With 2s,
 * a Codex outside herdr (or a thread no pane claimed) in the folder, written
 * alongside the pane's own, renamed the pane to it and back on every walk
 * of the day folders, and the phone's chat jumped between the two
 * conversations while Codex worked (Discord: tangcuyu).
 */
const MOVE_MS = 30_000;

/**
 * Where the finder reads Codex's rollouts: this computer's disk, or what a
 * look at another machine's (see core-machine.ts) brought back.
 */
export interface RolloutFiles {
    join(...parts: string[]): string;
    /** The names in a folder; none when it can't be read. */
    list(dir: string): string[];
    stat(file: string): { mtimeMs: number; size: number } | null;
    /** The thread its first line describes; null when it can't be read, undefined while that is still being asked for. */
    meta(file: string): Rollout | null | undefined;
    /** What the person first asked in it; null while it has no message yet. Only this computer's are read. */
    firstAsk?(file: string): string | null;
}

export const localRolloutFiles: RolloutFiles = {
    join: (...parts) => path.join(...parts),
    list: dir => {
        try {
            return fs.readdirSync(dir);
        } catch {
            return [];
        }
    },
    stat: file => {
        try {
            const st = fs.statSync(file);
            return { mtimeMs: st.mtimeMs, size: st.size };
        } catch {
            return null;
        }
    },
    meta: file => readMeta(file),
    firstAsk: file => readFirstAsk(file),
};

/**
 * What Alma typed into each new Codex pane as its first message, and when
 * (task.ts: board cards, `alma herdr new`). Several Codex panes started in
 * one folder at once all fit the threads they begin; the one whose first
 * message is what Alma typed into a pane is that pane's.
 */
const told = new Map<string, { ask: string; at: number }>();
/** How long what Alma typed into a pane is kept for. */
const TOLD_TTL_MS = 60 * 60_000;
/** How long before Alma typed into the pane its thread may have begun (Codex 0.165+ begins it when the TUI starts). */
const TOLD_LEAD_MS = 10 * 60_000;
/** How much of a message is compared. */
const ASK_CHARS = 160;

export function noteCodexPrompt(paneId: string, text: string, at = Date.now()): void {
    for (const [id, t] of told) if (at - t.at > TOLD_TTL_MS) told.delete(id);
    const ask = askKey(text);
    if (ask && !told.has(paneId)) told.set(paneId, { ask, at });
}

/** For tests. */
export function forgetCodexPrompts(): void {
    told.clear();
}

function askKey(text: string): string {
    return text.replace(/\s+/g, ' ').trim().slice(0, ASK_CHARS);
}

/** Whether a thread's first message is what Alma typed: the same start, either cut short. */
function sameAsk(first: string | null, ask: string): boolean {
    if (!first) return false;
    const a = askKey(first);
    const n = Math.min(a.length, ask.length);
    return n >= Math.min(12, ask.length) && a.slice(0, n) === ask.slice(0, n);
}

export class CodexSessionFinder {
    /** When each Codex pane without a session was first seen. */
    private firstSeen = new Map<string, number>();
    /** Each rollout's first line, or for one not yet readable, the size it had then. */
    private metas = new Map<string, Rollout | number>();
    private reported = new Set<string>();
    /** The thread last reported as each named pane's new one. */
    private renamed = new Map<string, string>();
    /** When each named Codex pane was first seen: a thread written since may be one it moved to. */
    private watching = new Map<string, number>();
    private procs: { at: number; list: CodexProcess[] } | null = null;
    private writtenCache: { at: number; since: number; list: Rollout[] } | null = null;
    private registry: { at: number; list: CodexThread[] | null } | null = null;
    /** The thread each hook-named pane was last named for by Alma, or judged its own. */
    private named = new Map<string, string>();
    /** Why each waiting pane has no thread yet (see explain). */
    private why = new Map<string, CodexSessionMiss>();
    /** Each rollout's first message, or for one with none yet, the size it had then. */
    private asks = new Map<string, string | number>();
    /** Panes that explicitly left a session (e.g. via /new or /clear). */
    private left = new Map<string, { sessionId: string; at: number }>();
    /** Open rollout IDs left behind after /new or /clear (kept until the process opens another rollout or exits). */
    private staleRollouts = new Map<string, Set<string>>();

    constructor(
        home = os.homedir(),
        private readonly now = () => Date.now(),
        private readonly processes: () => CodexProcess[] = codexProcessesNow,
        private readonly threads: () => CodexThread[] | null = () => codexThreads(home),
        private readonly files: RolloutFiles = localRolloutFiles,
        /** The Codex home folders (each with its sessions/): this computer's, or ~/.codex on another machine. */
        private readonly homes: () => string[] = files === localRolloutFiles ? () => codexHomes(home) : () => [files.join(home, '.codex')]
    ) {}

    /**
     * The sessions to report for this snapshot's panes, as pane → thread ID.
     * `hooked` says which panes' names may have come from herdr's own hook
     * (the old herdr's), which Codex 0.165+ runs from its daemon. `held`
     * are threads other terminals show, whatever runs in them now: never
     * handed to a pane unless its Codex was started on one.
     */
    find(
        panes: Pane[],
        mayRename: (paneId: string) => boolean = () => true,
        hooked: (paneId: string) => boolean = () => false,
        held: ReadonlySet<string> = new Set()
    ): { paneId: string; sessionId: string }[] {
        const t = this.now();
        const fixed = this.unhook(panes, hooked, t);
        const back = this.stillWritten(fixed.panes, t);
        const restored: { paneId: string; sessionId: string }[] = [];
        if (back.size) {
            fixed.panes = fixed.panes.map(p => {
                const id = back.get(p.pane_id);
                if (!id) return p;
                restored.push({ paneId: p.pane_id, sessionId: id });
                return { ...p, agent_session: { agent: 'codex', value: id } };
            });
        }
        const found = this.match(fixed.panes, mayRename, t, held);
        for (const f of found) if (hooked(f.paneId)) this.named.set(f.paneId, f.sessionId);
        return [...fixed.out, ...restored, ...found];
    }

    /**
     * The thread a pane was noted leaving (noteLeft), given back when that
     * thread's rollout is written well after: its Codex never left it. The
     * screen read as a fresh /new was an answer scrolled past its turn's
     * first row, or a Windows console cleared on a resize, and the pane's
     * chat was gone for good (Discord: lingran).
     */
    private stillWritten(panes: Pane[], t: number): Map<string, string> {
        const out = new Map<string, string>();
        const shown = new Set<string>();
        const cands: { pane: string; session: string; at: number }[] = [];
        for (const p of panes) {
            const v = p.agent_session?.value;
            if (v) {
                shown.add(v);
                continue;
            }
            if (p.agent !== 'codex') continue;
            const l = this.left.get(p.pane_id);
            if (l?.sessionId) cands.push({ pane: p.pane_id, session: l.sessionId, at: l.at });
        }
        if (!cands.length) return out;
        const since = Math.min(...cands.map(c => c.at)) + CODEX_LEFT_WRITTEN_MS;
        const written = new Map<string, number>();
        for (const r of this.written(since, t)) written.set(r.id, Math.max(written.get(r.id) ?? 0, r.written ?? 0));
        for (const c of cands) {
            if (shown.has(c.session) || (written.get(c.session) ?? 0) < c.at + CODEX_LEFT_WRITTEN_MS) continue;
            if (this.left.get(c.pane)?.sessionId === c.session) this.left.delete(c.pane);
            this.staleRollouts.get(c.pane)?.delete(c.session);
            out.set(c.pane, c.session);
            shown.add(c.session);
        }
        return out;
    }

    private match(panes: Pane[], mayRename: (paneId: string) => boolean, t: number, held: ReadonlySet<string>): { paneId: string; sessionId: string }[] {
        const liveCodex = new Map<string, string>();
        for (const p of panes) {
            if (p.agent === 'codex') liveCodex.set(p.pane_id, p.agent_session?.value ?? '');
        }
        for (const [id, l] of this.left) {
            const cur = liveCodex.get(id);
            if (cur === undefined || (cur && cur !== l.sessionId)) this.left.delete(id);
        }
        for (const id of this.staleRollouts.keys()) {
            if (!liveCodex.has(id)) this.staleRollouts.delete(id);
        }
        const leftClaimed: string[] = [];
        for (const l of this.left.values()) if (l.sessionId) leftClaimed.push(l.sessionId);
        const switched = this.switched(panes, mayRename, t, held, leftClaimed);
        const waiting = panes.filter(p => p.agent === 'codex' && !p.agent_session?.value && p.cwd);
        const ids = new Set(waiting.map(p => p.pane_id));
        for (const id of this.firstSeen.keys()) if (!ids.has(id)) this.firstSeen.delete(id);
        for (const id of this.why.keys()) if (!ids.has(id)) this.why.delete(id);
        if (waiting.length === 0) return switched;
        for (const p of waiting) {
            const l = this.left.get(p.pane_id);
            const minSeen = l && l.at > t ? l.at : t;
            const cur = this.firstSeen.get(p.pane_id);
            if (cur === undefined) this.firstSeen.set(p.pane_id, minSeen);
            else if (l && cur < l.at) this.firstSeen.set(p.pane_id, l.at);
        }

        const shown = new Set(panes.map(p => p.agent_session?.value).filter((v): v is string => !!v));
        const claimed = new Set([...shown, ...held]);
        for (const l of this.left.values()) if (l.sessionId) claimed.add(l.sessionId);
        const own = this.processesOf(ids, t);
        // A Codex started on the very thread the pane was just said to have
        // left, the leaving noted within moments of its start: the banner a
        // resumed Codex draws before its turns come back, taken for /new. A
        // woken tab (Alma's sleep runs `codex resume <id>`) was held off its
        // own thread for good, and its chat said no_agent_session while the
        // terminal showed the conversation (Discord: wawaa).
        for (const p of own.values()) {
            const l = this.left.get(p.paneId);
            if (!p.resume || !l || l.sessionId !== p.resume) continue;
            if (l.at < p.started - PROCESS_SLACK_MS || l.at > p.started + RESUME_SETTLE_MS) continue;
            this.left.delete(p.paneId);
            this.staleRollouts.get(p.paneId)?.delete(p.resume);
            if (!shown.has(p.resume) && !held.has(p.resume) && ![...this.left.values()].some(o => o.sessionId === p.resume)) claimed.delete(p.resume);
        }
        const registry = this.threadsAt(t);
        const registered = registry && new Set(registry.map(r => r.id));
        // A rollout Codex never registered that began before the process is a
        // leftover, not the thread the process is on (Discord: Fu Hsi).
        const stale = new Set(
            [...own.values()]
                .filter(p => {
                    const open = p.rollout ? this.meta(p.rollout) : null;
                    return !!registered && !!open && !registered.has(open.id) && open.started < p.started - PROCESS_SLACK_MS;
                })
                .map(p => p.paneId)
        );
        const since = Math.min(...this.firstSeen.values(), ...[...own.values()].map(p => p.started)) - LEAD_MS;
        const rollouts = this.recent(since).filter(r => !claimed.has(r.id) && !this.reported.has(r.id));
        const out: { paneId: string; sessionId: string }[] = [];
        const given = new Set<string>();
        const cwdOf = (paneId: string) => waiting.find(w => w.pane_id === paneId)?.cwd;
        // Whether this waiting pane's Codex could be the one that began the
        // thread: one in its folder with no thread yet, running when the
        // thread began. A Codex with a rollout open, or resumed by command
        // line, has its thread already.
        const couldBegin = (q: Pane, r: Rollout) => {
            if (given.has(q.pane_id) || q.cwd !== r.cwd) return false;
            const l = this.left.get(q.pane_id);
            if (l && r.started < l.at - PROCESS_SLACK_MS) return false;
            const proc = own.get(q.pane_id);
            if (!proc) return r.started >= (this.firstSeen.get(q.pane_id) ?? t) - LEAD_MS;
            if (!l && (proc.resume || proc.resumed)) return false;
            if (proc.rollout && !stale.has(q.pane_id)) {
                const m = this.meta(proc.rollout);
                if (m && !m.side && (!l || m.id !== l.sessionId) && !this.staleRollouts.get(q.pane_id)?.has(m.id)) return false;
            }
            return r.started >= proc.started - PROCESS_SLACK_MS;
        };
        // No other pane's Codex could have begun the thread. Codex 0.165+
        // writes every TUI's rollout from its app-server daemon, so a pane's
        // process has none open, and two Codex panes in one folder both fit
        // a thread either of them began. Handing the newest process the first
        // thread after it gave that pane the other's chat whenever the older
        // Codex wrote first, and left the other pane empty or on the first
        // one's thread (Discord: antigenus).
        //
        // Unless the others are not at work: then the thread is this pane's
        // when herdr says it is at work while the thread is being written
        // and they sit idle, or when the thread began within seconds of its
        // Codex starting, long after theirs (the task `alma herdr new`
        // opened it with, or the first prompt typed into it). Without
        // this, a Codex tab left idle in a folder kept every later Codex tab
        // there from ever being named, and their chats stayed empty while
        // their screens showed the whole conversation (yetone, 2026-11-26).
        const startOf = (q: Pane) => {
            const s = own.get(q.pane_id)?.started ?? this.firstSeen.get(q.pane_id) ?? t;
            const l = this.left.get(q.pane_id);
            return l && l.at > s ? l.at : s;
        };
        const rivalsOf = (paneId: string, r: Rollout) => waiting.filter(q => q.pane_id !== paneId && couldBegin(q, r));
        const alone = (paneId: string, r: Rollout) => {
            const rivals = rivalsOf(paneId, r);
            if (rivals.length === 0) return true;
            const me = waiting.find(w => w.pane_id === paneId);
            const busy = (q: Pane) => q.agent_status === 'working' || q.agent_status === 'blocked';
            if (!me || rivals.some(busy)) return false;
            if (busy(me) && rivals.every(q => q.agent_status === 'idle') && (r.written ?? r.started) >= t - FRESH_MS) return true;
            const s = startOf(me);
            return r.started >= s - PROCESS_SLACK_MS && r.started <= s + OPENED_MS && rivals.every(q => startOf(q) < r.started - OPENED_MS);
        };
        const give = (paneId: string, sessionId: string) => {
            this.reported.add(sessionId);
            claimed.add(sessionId);
            given.add(paneId);
            const l = this.left.get(paneId);
            if (l && sessionId !== l.sessionId) this.left.delete(paneId);
            out.push({ paneId, sessionId });
        };

        // The thread that begins with what Alma typed into the pane. A board
        // on auto-run starts a Codex for each card in one folder at once:
        // every one of them could have begun each thread, so none was named
        // and their chats said Alma can't tell which session (Discord: lwaay).
        for (const p of waiting) {
            const t0 = told.get(p.pane_id);
            if (!t0 || given.has(p.pane_id)) continue;
            const hits = rollouts.filter(r => r.cwd === p.cwd && !claimed.has(r.id) && r.started >= t0.at - TOLD_LEAD_MS && sameAsk(this.firstAsk(r), t0.ask));
            if (hits.length === 1) give(p.pane_id, hits[0].id);
        }

        // A pane that gets its thread no longer competes for the others, so
        // its folder-mates are looked at again until nothing changes.
        for (let more = true; more; ) {
            const before = out.length;
            this.matchProcesses(
                own,
                stale,
                rollouts,
                registry,
                claimed,
                id => shown.has(id) || out.some(o => o.sessionId === id),
                given,
                cwdOf,
                alone,
                give,
                t
            );
            more = out.length > before;
        }

        const fits = new Map(
            waiting
                .filter(p => !own.has(p.pane_id))
                .map(p => {
                    const seen = this.firstSeen.get(p.pane_id) ?? t;
                    return [p.pane_id, rollouts.filter(r => r.cwd === p.cwd && r.started >= seen - LEAD_MS && !claimed.has(r.id))] as const;
                })
        );
        for (const [paneId, list] of fits) {
            if (list.length !== 1) continue;
            // Another pane that could have it too: neither is sure.
            if (!alone(paneId, list[0])) continue;
            give(paneId, list[0].id);
        }

        // A working Codex no process speaks for (Windows, where none is read)
        // gets the one thread of its folder that began before the pane was
        // first seen and is being written now. A Codex already running when
        // this server first looked (Alma restarted or updated under it), or
        // one whose fence a misread screen moved, began its thread before
        // that fence, so the fits above never see it, and its chat said "no
        // new Codex session in this folder" while it worked on (X:
        // @lingran7031). Another pane waiting in the folder, or the thread
        // wanted by two, keeps it unsaid.
        const working: { paneId: string; list: Rollout[] }[] = [];
        for (const p of waiting) {
            if (given.has(p.pane_id) || own.has(p.pane_id) || !(p.agent_status === 'working' || p.agent_status === 'blocked')) continue;
            if (waiting.some(q => q.pane_id !== p.pane_id && !given.has(q.pane_id) && q.cwd === p.cwd)) continue;
            const s = startOf(p);
            const t0 = told.get(p.pane_id);
            if (t0 && t0.at >= s - LEAD_MS) continue; // Alma started this Codex: its thread is a new one
            const list: Rollout[] = [];
            let fresh = false;
            for (const r of this.written(s, t)) {
                if (!r.tui || r.cwd !== p.cwd || claimed.has(r.id)) continue;
                if (r.started >= s - LEAD_MS) fresh = true; // one begun since: the fits' to give, not this
                else if ((r.written ?? 0) >= s && (r.written ?? 0) >= t - FRESH_MS) list.push(r);
            }
            if (!fresh) working.push({ paneId: p.pane_id, list });
        }
        for (const o of working) {
            if (o.list.length !== 1) continue;
            const r = o.list[0];
            if (working.some(x => x.paneId !== o.paneId && x.list.some(y => y.id === r.id)) || claimed.has(r.id)) continue;
            give(o.paneId, r.id);
        }

        // Why each pane still has no thread, for its empty chat to say.
        for (const p of waiting) {
            if (given.has(p.pane_id) || !p.cwd) {
                this.why.delete(p.pane_id);
                continue;
            }
            const mine = rollouts.filter(r => r.cwd === p.cwd && r.started >= startOf(p) - LEAD_MS).sort((a, b) => a.started - b.started);
            const shared = mine.find(r => rivalsOf(p.pane_id, r).length > 0);
            this.why.set(p.pane_id, {
                cwd: p.cwd,
                since: startOf(p),
                searched: this.homes().map(h => this.files.join(h, 'sessions')),
                ...(shared ? { thread: shared.id, thread_started: shared.started, rivals: rivalsOf(p.pane_id, shared).map(q => q.pane_id) } : {}),
            });
        }
        return [...switched, ...out];
    }

    /** Why a Codex pane has no thread named yet, from the last look; null when it has one or was never looked at. */
    explain(paneId: string): CodexSessionMiss | null {
        return this.why.get(paneId) ?? null;
    }

    /**
     * Records that `paneId` explicitly left `sessionId` (e.g. via `/new` or
     * `/clear`) at `at` ms. While waiting for the new rollout, `sessionId` is
     * kept claimed so the pane will not re-attach to it, and only rollouts
     * begun at or after `at` are considered for `paneId` (Discord: xy).
     */
    noteLeft(paneId: string, sessionId: string, at = this.now()): void {
        if (!paneId) return;
        this.left.set(paneId, { sessionId, at: at > 0 ? at : this.now() });
        if (sessionId) {
            let s = this.staleRollouts.get(paneId);
            if (!s) {
                s = new Set();
                this.staleRollouts.set(paneId, s);
            }
            s.add(sessionId);
        }
        this.renamed.delete(paneId);
        this.writtenCache = null;
    }

    /** Whether `paneId` explicitly left `sessionId` (e.g. via `/new` or `/clear`) and has not started a new rollout yet. */
    leftSession(paneId: string, sessionId = ''): boolean {
        if (!paneId) return false;
        const l = this.left.get(paneId);
        return !!l && (!sessionId || l.sessionId === sessionId);
    }

    /** One pass over the panes whose Codex process is known and that have no thread yet. */
    private matchProcesses(
        own: Map<string, CodexProcess>,
        stale: Set<string>,
        rollouts: Rollout[],
        registry: CodexThread[] | null,
        claimed: Set<string>,
        /** Shown by another Codex pane or given this look: a thread only `held` is still a Codex's started on it. */
        resumeTaken: (id: string) => boolean,
        given: Set<string>,
        cwdOf: (paneId: string) => string | null | undefined,
        alone: (paneId: string, r: Rollout) => boolean,
        give: (paneId: string, sessionId: string) => void,
        t: number
    ): void {
        const pending = [...own.values()].filter(p => !given.has(p.paneId)).sort((a, b) => b.started - a.started);
        for (const p of pending) {
            const l = this.left.get(p.paneId);
            let open = p.rollout && !stale.has(p.paneId) ? this.meta(p.rollout) : null;
            if (open && ((l && open.id === l.sessionId) || this.staleRollouts.get(p.paneId)?.has(open.id))) open = null;
            if (open && !open.side) {
                this.staleRollouts.delete(p.paneId);
                if (!claimed.has(open.id)) give(p.paneId, open.id);
                else given.add(p.paneId);
                continue;
            }
            if (p.resume && (!l || p.resume !== l.sessionId)) {
                if (!resumeTaken(p.resume)) give(p.paneId, p.resume);
                else given.add(p.paneId);
                continue;
            }
            if (p.resumed && !l) continue;
            const cwd = cwdOf(p.paneId);
            const minStart = Math.max(p.started - PROCESS_SLACK_MS, l ? l.at - PROCESS_SLACK_MS : -Infinity);
            const first = rollouts.filter(r => r.tui && r.cwd === cwd && r.started >= minStart && !claimed.has(r.id)).sort((a, b) => a.started - b.started)[0];
            if (first && alone(p.paneId, first)) give(p.paneId, first.id);
        }

        // Resumed from the picker or `--last`: the thread began before the
        // process, in a day folder of its own, and has been written since it
        // started. Any thread that began after belongs to another Codex in
        // the folder, so it is never the answer. A plain `codex` that started
        // no thread of its own may have resumed one from the TUI's /resume
        // picker, which leaves no trace in its command line; and a resumed
        // thread may have begun in an ACP client, so its originator is not
        // codex-tui (Discord: Fu Hsi).
        const resumed = [...own.values()].filter(p => !given.has(p.paneId) && (p.resumed || (!p.resume && (!p.rollout || stale.has(p.paneId)))));
        if (resumed.length === 0) return;
        const written = registry
            ? registry.filter(r => !r.archived && !r.side).map(r => ({ id: r.id, cwd: r.cwd, started: r.created, written: r.updated }))
            : this.written(Math.min(...resumed.map(p => p.started)) - PROCESS_SLACK_MS, t);
        const options = new Map(
            resumed.map(p => {
                const cwd = cwdOf(p.paneId);
                const list = written.filter(
                    r => r.cwd === cwd && r.started < p.started && (r.written ?? 0) >= p.started - PROCESS_SLACK_MS && !claimed.has(r.id)
                );
                return [p.paneId, list] as const;
            })
        );
        for (const [paneId, list] of options) {
            if (list.length !== 1) continue;
            const r = list[0];
            if ([...options].some(([other, l]) => other !== paneId && l.some(o => o.id === r.id))) continue;
            // Begun by another pane's Codex that is still waiting for its thread: that one's.
            if (!alone(paneId, r)) continue;
            give(paneId, r.id);
        }
    }

    /**
     * Codex 0.165+ runs every TUI's threads in one app-server daemon, which
     * the first TUI starts and which keeps that pane's environment for life,
     * and it runs the SessionStart hook from there. So herdr's hook names
     * the daemon's pane for every thread any Codex begins: a second Codex
     * tab's chat showed on the first one, and since that thread was taken
     * the second tab's chat stayed empty. A hook name on the daemon's pane
     * that another pane's Codex could have begun (one waiting for its thread
     * in the thread's folder, running when it began), or that another pane
     * has, is not that pane's: the pane goes back to the thread it had, or
     * waits for one, and the thread is left to the pane that began it. One
     * the pane may have begun itself, with `/new`, stays when it is the one
     * at work and the others are not.
     */
    private unhook(panes: Pane[], hooked: (paneId: string) => boolean, t: number): { panes: Pane[]; out: { paneId: string; sessionId: string }[] } {
        const out: { paneId: string; sessionId: string }[] = [];
        const ids = new Set(panes.map(p => p.pane_id));
        for (const id of this.named.keys()) if (!ids.has(id)) this.named.delete(id);
        const daemons = new Set(
            this.processList(t)
                .filter(p => p.daemon)
                .map(p => p.paneId)
        );
        if (daemons.size === 0) return { panes, out };
        const fixed = panes.map(p => {
            const v = p.agent_session?.value;
            if (!v || !daemons.has(p.pane_id) || !hooked(p.pane_id)) return p;
            // The daemon outlives its pane's Codex: the hook goes on naming a shell.
            if (p.agent !== 'codex') return p.agent_session?.agent === 'codex' ? { ...p, agent_session: null } : p;
            const mine = this.named.get(p.pane_id);
            if (v === mine) return p;
            const r = this.thread(v, t);
            // Not readable yet: looked at again next time.
            if (!r) return p;
            if (!this.foreign(p, r, panes, t)) {
                this.named.set(p.pane_id, v);
                return p;
            }
            if (!mine) return { ...p, agent_session: null };
            out.push({ paneId: p.pane_id, sessionId: mine });
            return { ...p, agent_session: { ...p.agent_session, value: mine } };
        });
        return { panes: fixed, out };
    }

    /** Whether a thread the hook named this pane for is another pane's (see unhook). */
    private foreign(p: Pane, r: Rollout, panes: Pane[], t: number): boolean {
        const others = panes.filter(q => q.pane_id !== p.pane_id && q.agent === 'codex');
        if (others.some(q => q.agent_session?.value === r.id)) return true;
        const own = this.processesOf(new Set(others.map(q => q.pane_id)), t);
        return others.some(q => {
            if (q.cwd !== r.cwd || q.agent_session?.value) return false;
            const proc = own.get(q.pane_id);
            if (proc) {
                // Started on this very thread (`codex resume <id>`, as Alma's
                // Restart does): it is that pane's (Discord: KzofWs).
                if (proc.resume) return proc.resume === r.id;
                if (proc.resumed) return false;
                const open = proc.rollout ? this.meta(proc.rollout) : null;
                if (open && !open.side) return open.id === r.id;
                if (r.started < proc.started - PROCESS_SLACK_MS) return false;
            } else if (r.started < (this.firstSeen.get(q.pane_id) ?? t) - LEAD_MS) return false;
            // The daemon's own pane at work while this one is not: its `/new`.
            return !(p.cwd === r.cwd && p.agent_status === 'working' && q.agent_status !== 'working');
        });
    }

    /** A thread by its ID, from Codex's registry or the rollouts of the last two days. */
    private thread(id: string, t: number): Rollout | null {
        const known = this.threadsAt(t)?.find(r => r.id === id);
        if (known) return { id, cwd: known.cwd, started: known.created, tui: true, ...(known.side ? { side: true } : {}) };
        return this.recentAll(t - 2 * 86_400_000).find(r => r.id === id) ?? null;
    }

    /**
     * Named panes whose Codex moved to another thread: `/new` (or `/resume`)
     * starts one in the same process, and herdr's hook keeps the old name,
     * so the phone went on showing the old chat (Discord: kano458). The
     * rollout the process has open says which thread it is on now.
     */
    private switched(
        panes: Pane[],
        mayRename: (paneId: string) => boolean,
        t: number,
        held: ReadonlySet<string>,
        leftClaimed: string[] = []
    ): { paneId: string; sessionId: string }[] {
        const named = panes.filter(p => p.agent === 'codex' && !!p.agent_session?.value && mayRename(p.pane_id));
        const ids = new Set(named.map(p => p.pane_id));
        for (const id of this.watching.keys()) if (!ids.has(id)) this.watching.delete(id);
        for (const id of this.renamed.keys()) if (!ids.has(id)) this.renamed.delete(id);
        if (named.length === 0) return [];
        for (const p of named) if (!this.watching.has(p.pane_id)) this.watching.set(p.pane_id, t);
        const own = this.processesOf(ids, t);
        // A thread another terminal shows is that one's, even while its Codex
        // is not seen: on Windows a Codex is known only from the last process
        // list, and a working pane whose folder-mate dropped out of it for a
        // look was moved onto the folder-mate's thread, so two tabs showed
        // one conversation (Discord: lwaay).
        const claimed = new Set([...panes.map(p => p.agent_session?.value).filter((v): v is string => !!v), ...leftClaimed, ...held]);
        const registry = this.threadsAt(t);
        const registered = registry && new Set(registry.map(r => r.id));
        // A thread a Codex outside herdr has open is that one's: Codex Desktop
        // at work in the folder took the pane's chat over until the pane's own
        // rollout was next written (#170).
        const external = this.processList(t)
            .map(p => (p.external && p.rollout ? this.meta(p.rollout)?.id : undefined))
            .filter((v): v is string => !!v);
        const out: { paneId: string; sessionId: string }[] = [];
        for (const p of named) {
            const proc = own.get(p.pane_id);
            let open = proc?.rollout ? this.meta(proc.rollout) : null;
            if (open && !open.side) {
                if (this.staleRollouts.get(p.pane_id)?.has(open.id)) {
                    open = null;
                } else {
                    this.staleRollouts.delete(p.pane_id);
                }
            }
            // Only fall back to newestAfter/lastWritten when the process has no
            // live non-stale rollout fd open. Falling back when open.id equals
            // p.agent_session.value caused an 80ms ping-pong loop between the
            // open rollout and a newer unclaimed rollout in the same folder
            // (Discord: 阿肥).
            if (!open || open.side) {
                const taken = new Set([...claimed, ...external]);
                open = this.newestAfter(p, proc, panes, taken, registry, t) ?? this.lastWritten(p, proc, panes, taken, registry, t);
            }
            if (!open || open.side || open.id === p.agent_session?.value || claimed.has(open.id)) continue;
            // A leftover the registry never knew, older than the process, is not where it is now.
            if (proc && registered && !registered.has(open.id) && open.started < proc.started - PROCESS_SLACK_MS) continue;
            if (this.renamed.get(p.pane_id) === open.id) continue;
            this.renamed.set(p.pane_id, open.id);
            claimed.add(open.id);
            out.push({ paneId: p.pane_id, sessionId: open.id });
        }
        return out;
    }

    /**
     * The thread a named pane is writing now, when it is not the one it is
     * named for. With Codex 0.165+ the pane's process has no rollout open,
     * and on Windows no process is known at all, so a pane that moved to an
     * older thread with /resume, or was named wrong to begin with, kept the
     * old name for good: its chat showed another conversation than its screen
     * (alma-releases#286). A TUI thread in the pane's folder written since the
     * pane's process started (or since it was first seen), well after the
     * thread it is named for was last written, while the pane is working, is
     * where it went. A folder-mate that may have gone there instead (its own
     * thread quiet as well) leaves it to the one of them that is working.
     */
    private lastWritten(
        p: Pane,
        proc: CodexProcess | undefined,
        panes: Pane[],
        claimed: Set<string>,
        registry: CodexThread[] | null,
        t: number
    ): Rollout | null {
        if (!p.cwd) return null;
        // Only a pane at work writes; one known to be idle stays where it is.
        if (p.agent_status != null && p.agent_status !== 'working') return null;
        const since = (proc?.started ?? this.watching.get(p.pane_id) ?? t) - PROCESS_SLACK_MS;
        const list = [...this.written(since, t)];
        const recent = this.recent(since);
        if (recent.length > 0) {
            const seen = new Map(list.map((r, i) => [r.id, i]));
            for (const r of recent) {
                const idx = seen.get(r.id);
                if (idx !== undefined) {
                    if ((r.written ?? 0) > (list[idx].written ?? 0)) list[idx] = r;
                } else {
                    seen.set(r.id, list.length);
                    list.push(r);
                }
            }
        }
        const known = registry && new Map(registry.map(r => [r.id, r] as const));
        // The walk of every day folder is reused for a while, so a thread
        // begun since then is missing from it: it was written when it began.
        let begun: Rollout[] | undefined;
        const writtenAt = (id: string | undefined) =>
            id
                ? (list.find(r => r.id === id)?.written ?? known?.get(id)?.updated ?? (begun ??= this.recentAll(since)).find(r => r.id === id)?.started ?? 0)
                : 0;
        const current = p.agent_session?.value;
        const last = writtenAt(current);
        const r = list
            .filter(
                r =>
                    r.tui &&
                    r.cwd === p.cwd &&
                    r.id !== current &&
                    !claimed.has(r.id) &&
                    !known?.get(r.id)?.archived &&
                    !known?.get(r.id)?.side &&
                    (r.written ?? 0) > last + MOVE_MS &&
                    !(r.started >= since && last > 0 && last > r.started + FOLLOW_MS)
            )
            .sort((a, b) => (b.written ?? 0) - (a.written ?? 0))[0];
        if (!r) return null;
        const at = r.written ?? 0;
        // Folder-mates whose own thread went quiet while this one was written: any of them may be its writer.
        const could = panes.filter(
            o => o.pane_id !== p.pane_id && o.agent === 'codex' && o.cwd === p.cwd && writtenAt(o.agent_session?.value ?? undefined) + FOLLOW_MS < at
        );
        if (could.length === 0) return r;
        if (p.agent_status !== 'working') return null;
        return could.some(o => !o.agent_session?.value || o.agent_status == null || o.agent_status === 'working' || o.agent_status === 'blocked') ? null : r;
    }

    /**
     * Codex 0.165+ writes every TUI's rollout from its app-server daemon, so
     * the pane's own process has none open and `/new` or `/clear` left the
     * phone on the old chat (Discord: jamesqvq). Then the thread it is on is
     * the newest TUI thread in its folder begun after both the process and
     * the thread it was on, as long as no other Codex pane shares the folder.
     */
    private newestAfter(
        p: Pane,
        proc: CodexProcess | undefined,
        panes: Pane[],
        claimed: Set<string>,
        registry: CodexThread[] | null,
        t: number
    ): Rollout | null {
        if (!p.cwd || panes.some(o => o.pane_id !== p.pane_id && o.agent === 'codex' && o.cwd === p.cwd)) return null;
        const current = p.agent_session?.value;
        const since = (proc?.started ?? this.watching.get(p.pane_id) ?? t) - PROCESS_SLACK_MS;
        const all = this.recentAll(since).filter(r => r.cwd === p.cwd);
        const list = all.filter(r => !r.side);
        const known = registry?.find(r => r.id === current);
        // A pane left on Codex's approval reviewer (Alma before this fix
        // followed it there) goes back to the newest chat since the process
        // started, whenever that chat began.
        const onSide = known?.side ?? all.find(r => r.id === current)?.side ?? false;
        const began = onSide ? since - 1 : (known?.created ?? list.find(r => r.id === current)?.started ?? since);
        // `/new` leaves the thread it was on quiet. One written after another
        // thread began is still the pane's: that thread is a Codex outside
        // herdr in the same folder, and taking it flipped the pane's chat
        // between the two conversations while both worked (Discord: tangcuyu).
        const lastWrite = onSide
            ? 0
            : (all.find(r => r.id === current)?.written ?? (current ? this.written(since, this.now()).find(r => r.id === current)?.written : 0) ?? 0);
        return (
            list
                .filter(r => r.id !== current && r.started > began && r.started + FOLLOW_MS >= lastWrite && !claimed.has(r.id))
                .sort((a, b) => b.started - a.started)[0] ?? null
        );
    }

    /** The Codex processes running now, looked at no more often than PROCESS_TTL_MS. */
    private processList(t: number): CodexProcess[] {
        if (!this.procs || t - this.procs.at > PROCESS_TTL_MS) {
            let list: CodexProcess[] = [];
            try {
                list = this.processes();
            } catch {
                /* fall back to timing alone */
            }
            this.procs = { at: t, list };
        }
        return this.procs.list;
    }

    /** The Codex process of each of these panes, the newest when there are several. */
    private processesOf(ids: Set<string>, t: number): Map<string, CodexProcess> {
        const out = new Map<string, CodexProcess>();
        for (const p of this.processList(t)) {
            if (p.daemon || p.external || !ids.has(p.paneId)) continue;
            // npm's codex is a node wrapper around the binary: the one with the rollout open wins.
            const had = out.get(p.paneId);
            if (!had || (!!p.rollout === !!had.rollout ? p.started > had.started : !!p.rollout)) out.set(p.paneId, p);
        }
        return out;
    }

    /** Codex's thread registry, or null when it can't be read. */
    private threadsAt(t: number): CodexThread[] | null {
        if (!this.registry || t - this.registry.at > PROCESS_TTL_MS) {
            let list: CodexThread[] | null = null;
            try {
                list = this.threads();
            } catch {
                /* fall back to the rollout files */
            }
            this.registry = { at: t, list };
        }
        return this.registry.list;
    }

    /** Codex TUI chat rollouts written since `since`, from the day folders since then. */
    private recent(since: number): Rollout[] {
        return this.recentAll(since).filter(r => !r.side);
    }

    /** The same, with the threads Codex runs beside the chat. */
    private recentAll(since: number): Rollout[] {
        const f = this.files;
        const days = new Set<string>();
        // A day of slack: the folders go by local date, the threads by UTC.
        for (let d = this.now(); d >= since - 86_400_000; d -= 86_400_000) days.add(dayDir(new Date(d)).join('/'));
        const out: Rollout[] = [];
        for (const dir of this.dayDirs(days)) {
            const names = f.list(dir).filter(n => n.startsWith('rollout-') && n.endsWith('.jsonl'));
            for (const name of names) {
                const file = f.join(dir, name);
                const st = f.stat(file);
                if (!st || st.mtimeMs < since) continue;
                const meta = this.meta(file);
                if (meta?.tui && meta.started >= since) out.push({ ...meta, written: st.mtimeMs, file });
            }
        }
        return out;
    }

    /** These day folders (`YYYY/MM/DD`), or every one when none are named, in each Codex home's sessions. */
    private dayDirs(days?: Set<string>): string[] {
        const f = this.files;
        const out: string[] = [];
        const dirs = (dir: string) => f.list(dir).filter(n => /^\d+$/.test(n));
        for (const home of this.homes()) {
            const root = f.join(home, 'sessions');
            if (days) {
                for (const day of days) out.push(f.join(root, ...day.split('/')));
                continue;
            }
            for (const y of dirs(root)) for (const m of dirs(f.join(root, y))) for (const d of dirs(f.join(root, y, m))) out.push(f.join(root, y, m, d));
        }
        return out;
    }

    /** Codex TUI rollouts in every day folder that were written since `since`, whenever they began. */
    private written(since: number, t: number): Rollout[] {
        const c = this.writtenCache;
        if (c && t - c.at <= WRITTEN_TTL_MS && c.since <= since) return c.list.filter(r => (r.written ?? 0) >= since);
        const f = this.files;
        const list: Rollout[] = [];
        for (const dir of this.dayDirs()) {
            const names = f.list(dir).filter(n => n.startsWith('rollout-') && n.endsWith('.jsonl'));
            for (const name of names) {
                const file = f.join(dir, name);
                const mtime = f.stat(file)?.mtimeMs;
                if (mtime === undefined || mtime < since) continue;
                const meta = this.meta(file);
                if (meta && !meta.exec && !meta.side) list.push({ ...meta, written: mtime });
            }
        }
        this.writtenCache = { at: t, since, list };
        return list;
    }

    private meta(file: string): Rollout | null {
        const known = this.metas.get(file);
        if (known !== undefined && typeof known !== 'number') return known;
        // Codex writes the ~20KB first line in pieces: one read mid-write must
        // not hide the thread for good, so an unreadable rollout is read again
        // once it grows.
        const size = this.files.stat(file)?.size;
        if (size === undefined || known === size) return null;
        const meta = this.files.meta(file);
        // Still being fetched from another machine: asked for again next time.
        if (meta === undefined) return null;
        this.metas.set(file, meta ?? size);
        return meta;
    }

    /** A rollout's first message from the person, read again while it has none and grows. */
    private firstAsk(r: Rollout): string | null {
        const f = this.files;
        if (!r.file || !f.firstAsk) return null;
        const known = this.asks.get(r.file);
        if (typeof known === 'string') return known;
        const size = f.stat(r.file)?.size;
        if (size === undefined || known === size) return null;
        const ask = f.firstAsk(r.file);
        this.asks.set(r.file, ask ?? size);
        return ask;
    }
}

function dayDir(d: Date): string[] {
    const pad = (n: number) => String(n).padStart(2, '0');
    return [String(d.getFullYear()), pad(d.getMonth() + 1), pad(d.getDate())];
}

/** Codex homes the environment of a Codex in a pane named (CODEX_HOME=…), or its open rollout lies in. */
const seenHomes = new Set<string>();

/**
 * The folders Codex keeps its sessions and registry in: CODEX_HOME, ~/.codex,
 * and any other a Codex running in a pane was seen using. A Codex started
 * from a shell that sets CODEX_HOME writes its rollouts there, which Alma,
 * started from the Dock without that variable, never looked in: the pane's
 * chat stayed empty while its terminal showed the conversation (Discord:
 * leslie_luo). Another computer's home (a test's, a remote's) is only its own.
 */
export function codexHomes(home = os.homedir(), env: Record<string, string | undefined> = process.env): string[] {
    const own = path.join(home, '.codex');
    if (home !== os.homedir()) return [own];
    return [...new Set([env.CODEX_HOME, own, ...seenHomes].filter((d): d is string => !!d).map(d => path.resolve(d)))];
}

/** Notes the Codex homes these processes use, so their sessions are looked for there. */
export function noteCodexHomes(procs: CodexProcess[]): void {
    for (const p of procs) {
        if (p.home && path.isAbsolute(p.home)) seenHomes.add(path.resolve(p.home));
        const m = p.rollout ? /^(.*)[\\/]sessions[\\/]/.exec(p.rollout) : null;
        if (m?.[1]) seenHomes.add(path.resolve(m[1]));
    }
    if (seenHomes.size > 32) seenHomes.clear();
}

/** The threads of the registries in every Codex home (see codexThreads), or null when there are none. */
export function codexThreadsIn(homes: string[]): CodexThread[] | null {
    let out: CodexThread[] | null = null;
    for (const dir of homes) {
        let list: CodexThread[] | null = null;
        try {
            list = registryThreads(dir);
        } catch {
            /* this one can't be read */
        }
        if (list) out = [...(out ?? []), ...list];
    }
    return out;
}

/** The threads table of the newest state_N.sqlite in each Codex home, or null when there is none. */
export function codexThreads(home: string): CodexThread[] | null {
    return codexThreadsIn(codexHomes(home));
}

/** The threads table of the newest state_N.sqlite in one Codex home folder. */
function registryThreads(dir: string): CodexThread[] | null {
    let file: string | undefined;
    try {
        file = fs
            .readdirSync(dir)
            .filter(n => /^state_\d+\.sqlite$/.test(n))
            .sort((a, b) => Number(b.slice(6, -7)) - Number(a.slice(6, -7)))[0];
    } catch {
        return null;
    }
    if (!file) return null;
    const db = new Database(path.join(dir, file), { readonly: true, fileMustExist: true });
    try {
        const columns = new Set((db.prepare('PRAGMA table_info(threads)').all() as { name: string }[]).map(c => c.name));
        const rows = db
            .prepare(
                `SELECT id, cwd, COALESCE(created_at_ms, created_at * 1000) AS created, COALESCE(updated_at_ms, updated_at * 1000) AS updated, archived, ${
                    columns.has('source') ? 'source' : 'NULL'
                } AS source, ${columns.has('thread_source') ? 'thread_source' : 'NULL'} AS thread_source FROM threads`
            )
            .all() as { id: string; cwd: string; created: number; updated: number; archived: number; source: string | null; thread_source: string | null }[];
        // An empty table registers nothing, so it can't vouch against a rollout either.
        return rows.length ? rows.map(registryThread) : null;
    } finally {
        db.close();
    }
}

/** A row of Codex's threads table as a thread. */
export function registryThread(r: {
    id: string;
    cwd: string;
    created: number;
    updated: number;
    archived: number;
    source: string | null;
    thread_source: string | null;
}): CodexThread {
    let source: unknown = r.source;
    // The registry keeps a subagent's source as its JSON.
    if (typeof r.source === 'string' && r.source.startsWith('{')) {
        try {
            source = JSON.parse(r.source);
        } catch {
            /* a plain name */
        }
    }
    const side = isSideThread(source, r.thread_source);
    return { id: r.id, cwd: r.cwd, created: r.created, updated: r.updated, archived: !!r.archived, ...(side ? { side } : {}) };
}

/**
 * A thread Codex runs beside the person's chat, from its session_meta (or
 * registry row): `source` `{"subagent": …}` (its approval reviewer is
 * `{"subagent":{"other":"guardian"}}`) or `{"internal": …}`, or a
 * `thread_source` of `subagent`, `guardian_review` or
 * `memory_consolidation`. A user chat's source is a plain name ("cli",
 * "vscode") and its thread_source "user", none, or a feature's own name.
 */
export function isSideThread(source: unknown, threadSource: unknown): boolean {
    if (source && typeof source === 'object' && ('subagent' in source || 'internal' in source)) return true;
    return threadSource === 'subagent' || threadSource === 'guardian_review' || threadSource === 'memory_consolidation';
}

/** Whether each rollout file is a side thread, once its first line could be read. */
const sideRollouts = new Map<string, boolean>();

/** A rollout Codex writes for a side thread (see isSideThread): never the one a pane is on. */
function isSideRollout(file: string): boolean {
    const known = sideRollouts.get(file);
    if (known !== undefined) return known;
    const meta = readMeta(file);
    if (!meta) return false;
    if (sideRollouts.size > 2_000) sideRollouts.clear();
    sideRollouts.set(file, !!meta.side);
    return !!meta.side;
}

/** The thread a rollout's first line describes, and which Codex began it. */
export function readMeta(file: string): Rollout | null {
    let fd: number | undefined;
    try {
        fd = fs.openSync(file, 'r');
        // The first line carries Codex's whole system prompt.
        const buf = Buffer.alloc(512 * 1024);
        const n = fs.readSync(fd, buf, 0, buf.length, 0);
        const text = buf.subarray(0, n).toString('utf8');
        const end = text.indexOf('\n');
        if (end < 0) return null;
        return parseRolloutMeta(text.slice(0, end));
    } catch {
        return null;
    } finally {
        if (fd !== undefined) fs.closeSync(fd);
    }
}

/**
 * The person's first message in a rollout: a user_message event, or the
 * first user message item that is not the AGENTS.md or environment context
 * Codex puts ahead of it. null when there is none yet.
 */
export function readFirstAsk(file: string): string | null {
    let fd: number | undefined;
    try {
        fd = fs.openSync(file, 'r');
        // The instructions before it run to tens of KB; a pasted image after it can be MBs.
        const buf = Buffer.alloc(2 * 1024 * 1024);
        const n = fs.readSync(fd, buf, 0, buf.length, 0);
        return parseFirstAsk(buf.subarray(0, n).toString('utf8'));
    } catch {
        return null;
    } finally {
        if (fd !== undefined) fs.closeSync(fd);
    }
}

export function parseFirstAsk(text: string): string | null {
    const lines = text.split('\n');
    // The last line may be cut short.
    if (!text.endsWith('\n')) lines.pop();
    for (const raw of lines) {
        if (!raw.includes('"user')) continue;
        let line: { type?: string; payload?: Record<string, unknown> };
        try {
            line = JSON.parse(raw);
        } catch {
            continue;
        }
        const p = line.payload;
        if (!p) continue;
        if (line.type === 'event_msg' && p.type === 'user_message' && typeof p.message === 'string' && p.message.trim()) return p.message;
        if (line.type === 'response_item' && p.type === 'message' && p.role === 'user' && Array.isArray(p.content)) {
            const said = p.content
                .map(c => (c && typeof c === 'object' && (c as { type?: string }).type === 'input_text' ? String((c as { text?: unknown }).text ?? '') : ''))
                .join('')
                .trim();
            if (!said || said.startsWith('<') || said.startsWith('# AGENTS.md instructions')) continue;
            return said;
        }
    }
    return null;
}

/** A rollout's first line (its session_meta) as the thread it begins. */
export function parseRolloutMeta(text: string): Rollout | null {
    try {
        const line = JSON.parse(text) as { type?: string; payload?: Record<string, unknown> };
        const p = line.payload;
        if (line.type !== 'session_meta' || !p) return null;
        const originator = typeof p.originator === 'string' ? p.originator : null;
        const id = typeof p.id === 'string' ? p.id : null;
        const cwd = typeof p.cwd === 'string' ? p.cwd : null;
        const started = typeof p.timestamp === 'string' ? Date.parse(p.timestamp) : NaN;
        if (!id || !cwd || !Number.isFinite(started)) return null;
        const side = isSideThread(p.source, p.thread_source);
        return {
            id,
            cwd,
            started,
            // Before Codex named its TUI codex-tui, the TUI wrote codex_cli_rs.
            tui: p.source !== 'exec' && (originator === null || originator.startsWith('codex-tui') || originator === 'codex_cli_rs'),
            exec: (originator?.startsWith('codex_exec') ?? false) || p.source === 'exec',
            ...(side ? { side } : {}),
        };
    } catch {
        return null;
    }
}

/**
 * The Codex processes running in herdr panes, from their environment:
 * `ps -E` on macOS, /proc on Linux. Elsewhere none are known.
 */
export function codexProcesses(): CodexProcess[] {
    if (process.platform !== 'darwin' && process.platform !== 'linux') return [];
    let pids: string[];
    try {
        pids = execFileSync('pgrep', ['codex'], { encoding: 'utf8', timeout: 2_000 }).split('\n').filter(Boolean);
    } catch {
        return [];
    }
    if (pids.length === 0) return [];
    const out: CodexProcess[] = [];
    const rollouts = openRollouts(pids);
    if (process.platform === 'darwin') {
        let text: string;
        try {
            text = execFileSync('ps', ['-ww', '-E', '-o', 'pid=,lstart=,command=', '-p', pids.join(',')], { encoding: 'utf8', timeout: 2_000 });
        } catch (err) {
            // ps fails when one of the PIDs is gone, yet prints the rest.
            text = String((err as { stdout?: unknown }).stdout ?? '');
        }
        const procs = parseCodexPs(text, rollouts);
        noteCodexHomes(procs);
        return procs;
    }
    const boot = linuxBootTime();
    const tick = 100; // USER_HZ on every Linux that matters
    for (const pid of pids) {
        try {
            const env = fs.readFileSync(`/proc/${pid}/environ`, 'utf8').split('\0');
            const argv = fs.readFileSync(`/proc/${pid}/cmdline`, 'utf8').split('\0').filter(Boolean);
            const stat = fs.readFileSync(`/proc/${pid}/stat`, 'utf8');
            const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
            const started = boot + (Number(fields[19]) / tick) * 1000;
            const command = [...argv, ...env].join(' ');
            const parsed = parseCodexCommand(command) ?? parseCodexDaemon(command);
            if (Number.isFinite(started) && parsed) out.push(withRollout({ ...parsed, started }, rollouts.get(pid)));
        } catch {
            /* gone, or not ours */
        }
    }
    noteCodexHomes(out);
    return out;
}

/** codexProcesses without blocking: pgrep, lsof, ps (macOS) and /proc (Linux). Those outside herdr with a rollout open come last. */
export async function codexProcessesAsync(): Promise<CodexProcess[]> {
    if (process.platform !== 'darwin' && process.platform !== 'linux') return [];
    // ps and lsof exit non-zero when one PID is gone or has nothing to list, yet print the rest.
    const run = (cmd: string, args: string[]) =>
        new Promise<string>(resolve =>
            execFile(cmd, args, { encoding: 'utf8', timeout: 10_000, maxBuffer: 16 * 1024 * 1024 }, (_err, out) => resolve(String(out ?? '')))
        );
    const pids = (await run('pgrep', ['codex'])).split('\n').filter(Boolean);
    if (pids.length === 0) return [];
    if (process.platform === 'darwin') {
        const [lsof, ps] = await Promise.all([
            run('lsof', ['-a', '-p', pids.join(','), '-d', '0-999', '-Fpn']),
            run('ps', ['-ww', '-E', '-o', 'pid=,lstart=,command=', '-p', pids.join(',')]),
        ]);
        const procs = parseCodexPs(ps, parseLsofRollouts(lsof));
        noteCodexHomes(procs);
        return [...procs, ...parseExternalCodexPs(ps, parseLsofOpenRollouts(lsof))];
    }
    const fsp = fs.promises;
    let boot = NaN;
    try {
        const statText = await fsp.readFile('/proc/stat', 'utf8');
        const line = statText.split('\n').find(l => l.startsWith('btime '));
        boot = Number(line?.split(' ')[1]) * 1000;
    } catch {
        return [];
    }
    const tick = 100; // USER_HZ on every Linux that matters
    const rollouts = new Map<string, string>();
    const out: CodexProcess[] = [];
    const external: CodexProcess[] = [];
    await Promise.all(
        pids.map(async pid => {
            try {
                const open: string[] = [];
                const fds = await fsp.readdir(`/proc/${pid}/fd`).catch(() => [] as string[]);
                for (const fd of fds) {
                    const target = await fsp.readlink(`/proc/${pid}/fd/${fd}`).catch(() => '');
                    if (!target || !isRollout(target)) continue;
                    setNewer(rollouts, pid, target);
                    open.push(target);
                }
                const [envRaw, cmdRaw, stat] = await Promise.all([
                    fsp.readFile(`/proc/${pid}/environ`, 'utf8'),
                    fsp.readFile(`/proc/${pid}/cmdline`, 'utf8'),
                    fsp.readFile(`/proc/${pid}/stat`, 'utf8'),
                ]);
                const env = envRaw.split('\0');
                const argv = cmdRaw.split('\0').filter(Boolean);
                const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
                const started = boot + (Number(fields[19]) / tick) * 1000;
                const command = [...argv, ...env].join(' ');
                const parsed = parseCodexCommand(command) ?? parseCodexDaemon(command);
                if (!Number.isFinite(started)) return;
                if (parsed) out.push(withRollout({ ...parsed, started }, rollouts.get(pid)));
                else external.push(...externalCodex(command, started, open));
            } catch {
                /* gone, or not ours */
            }
        })
    );
    noteCodexHomes(out);
    return [...out, ...external];
}

let sharedProcs: { at: number; list: CodexProcess[]; refreshing: boolean } | null = null;

/**
 * The Codex processes for the finders' synchronous lookups. Refreshed in the
 * background once stale on macOS and Linux so pgrep/lsof/ps or /proc scans
 * never stall the Node event loop.
 */
export function codexProcessesNow(): CodexProcess[] {
    if (process.platform !== 'darwin' && process.platform !== 'linux') return [];
    if (!sharedProcs) {
        // Avoid blocking the Node event loop with sync pgrep/lsof/ps on cold miss.
        const initial = { at: Date.now(), list: [] as CodexProcess[], refreshing: true };
        sharedProcs = initial;
        codexProcessesAsync().then(
            list => (sharedProcs = { at: Date.now(), list, refreshing: false }),
            () => {
                initial.at = Date.now();
                initial.refreshing = false;
            }
        );
    } else if (Date.now() - sharedProcs.at > PROCESS_TTL_MS && !sharedProcs.refreshing) {
        const s = sharedProcs;
        s.refreshing = true;
        codexProcessesAsync().then(
            list => (sharedProcs = { at: Date.now(), list, refreshing: false }),
            () => {
                s.at = Date.now();
                s.refreshing = false;
            }
        );
    }
    return sharedProcs.list;
}

/** macOS's `ps -ww -E -o pid=,lstart=,command=` → the Codex TUIs in panes, with the rollout each has open (by PID). */
export function parseCodexPs(text: string, rollouts: Map<string, string>): CodexProcess[] {
    const out: CodexProcess[] = [];
    for (const line of text.split('\n')) {
        // lstart is a fixed 24 characters: "Sat Oct 31 01:08:22 2026". macOS's
        // ps pads its column to 28, so the command follows several spaces.
        const m = /^\s*(\d+) (.{24})\s+(.*)$/.exec(line);
        if (!m) continue;
        const started = Date.parse(m[2]);
        const parsed = parseCodexCommand(m[3]) ?? parseCodexDaemon(m[3]);
        if (Number.isFinite(started) && parsed) out.push(withRollout({ ...parsed, started }, rollouts.get(m[1])));
    }
    return out;
}

/** The same `ps` lines → the Codexes outside herdr, by every rollout each has open (by PID). */
export function parseExternalCodexPs(text: string, open: Map<string, string[]>): CodexProcess[] {
    const out: CodexProcess[] = [];
    for (const line of text.split('\n')) {
        const m = /^\s*(\d+) (.{24})\s+(.*)$/.exec(line);
        const files = m && open.get(m[1]);
        if (!m || !files) continue;
        const started = Date.parse(m[2]);
        if (Number.isFinite(started)) out.push(...externalCodex(m[3], started, files));
    }
    return out;
}

/**
 * A Codex outside herdr, once for each rollout it has open; none for a pane's
 * Codex. Nor for a managed daemon, whatever its environment: it runs the
 * threads of panes' TUIs too.
 */
function externalCodex(command: string, started: number, open: string[]): CodexProcess[] {
    if (parseCodexCommand(command) || reDaemon.test(command)) return [];
    return open.map(rollout => ({ paneId: '', started, rollout, external: true }));
}

function withRollout(p: CodexProcess, rollout: string | undefined): CodexProcess {
    return rollout ? { ...p, rollout } : p;
}

/** The Codex rollout each of these processes has open, by PID: lsof on macOS, /proc on Linux. */
export function openRollouts(pids: string[]): Map<string, string> {
    const out = new Map<string, string>();
    if (process.platform === 'linux') {
        for (const pid of pids) {
            try {
                for (const fd of fs.readdirSync(`/proc/${pid}/fd`)) {
                    const target = fs.readlinkSync(`/proc/${pid}/fd/${fd}`);
                    if (isRollout(target)) setNewer(out, pid, target);
                }
            } catch {
                /* gone, or not ours */
            }
        }
        return out;
    }
    let text: string;
    try {
        text = execFileSync('lsof', ['-a', '-p', pids.join(','), '-d', '0-999', '-Fpn'], { encoding: 'utf8', timeout: 2_000 });
    } catch (err) {
        // lsof exits 1 when one of the PIDs has nothing to list, yet prints the rest.
        text = String((err as { stdout?: unknown }).stdout ?? '');
    }
    return parseLsofRollouts(text);
}

/** `lsof -Fpn` output → PID → every rollout it has open. */
export function parseLsofOpenRollouts(text: string): Map<string, string[]> {
    const out = new Map<string, string[]>();
    let pid = '';
    for (const line of text.split('\n')) {
        if (line.startsWith('p')) pid = line.slice(1);
        else if (line.startsWith('n') && pid && isRollout(line.slice(1))) out.set(pid, [...(out.get(pid) ?? []), line.slice(1)]);
    }
    return out;
}

/** `lsof -Fpn` output → PID → the rollout it has open. */
export function parseLsofRollouts(text: string, isSide: (file: string) => boolean = isSideRollout): Map<string, string> {
    const out = new Map<string, string>();
    let pid = '';
    for (const line of text.split('\n')) {
        if (line.startsWith('p')) pid = line.slice(1);
        else if (line.startsWith('n') && pid && isRollout(line.slice(1))) setNewer(out, pid, line.slice(1), isSide);
    }
    return out;
}

/**
 * Keeps the newest of a process's open rollouts: their names start with when
 * they began. Codex's approval reviewer and subagents write rollouts of their
 * own from the same process, begun after the chat, so they never count: the
 * pane followed the reviewer and its chat showed nothing but its verdicts.
 */
function setNewer(out: Map<string, string>, pid: string, file: string, isSide: (file: string) => boolean = isSideRollout): void {
    if (isSide(file)) return;
    const had = out.get(pid);
    if (!had || path.basename(file) > path.basename(had)) out.set(pid, file);
}

function isRollout(file: string): boolean {
    return /\/sessions\/.*\/rollout-[^/]*\.jsonl$/.test(file);
}

/** The pane and resumed thread in a Codex command line followed by its environment. */
export function parseCodexCommand(command: string): Omit<CodexProcess, 'started'> | null {
    // Codex 0.165+ runs every TUI's threads in one app-server daemon, which
    // the first TUI starts (`codex app-server --managed-daemon`, and its
    // `app-server daemon pid-update-loop`) and which keeps that pane's
    // environment for life. Taken for that pane's Codex, it handed the pane
    // whichever thread it had open last, often another pane's, and since that
    // one was claimed the pane was named nothing: its chat stayed on "nothing
    // written yet" while the agent worked. It is no pane's Codex.
    // Only the subcommand: a TUI's prompt may say "app-server" too. The
    // command may come with ps's padding in front of it (Discord: become_48345).
    if (/^\s*\S*codex\s+app-server(?:\s|$)/.test(command)) return null;
    // HERDR_PANE_ID from the old herdr, HC_TERMINAL_ID from herdr-core.
    const pane = /(?:^|\s)(?:HERDR_PANE_ID|HC_TERMINAL_ID)=(\S+)/.exec(command)?.[1];
    if (!pane) return null;
    const home = /(?:^|\s)CODEX_HOME=(\S+)/.exec(command)?.[1];
    const withHome = (p: Omit<CodexProcess, 'started'>) => (home ? { ...p, home } : p);
    const resume = /(?:^|\s)resume\s+([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})(?:\s|$)/i.exec(command)?.[1];
    if (resume) return withHome({ paneId: pane, resume });
    return withHome(/(?:^|\s)resume(?:\s|$)/.test(command) ? { paneId: pane, resumed: true } : { paneId: pane });
}

const reDaemon = /^\s*\S*codex\s+app-server\s(?:.*\s)?--managed-daemon(?:\s|$)/;

/**
 * Codex 0.165+'s app-server daemon (`codex app-server --managed-daemon`),
 * with the pane whose environment it kept: the pane herdr's hook names for
 * every thread it runs. Its `pid-update-loop` helper is left out.
 */
export function parseCodexDaemon(command: string): { paneId: string; daemon: true } | null {
    if (!reDaemon.test(command)) return null;
    const pane = /(?:^|\s)(?:HERDR_PANE_ID|HC_TERMINAL_ID)=(\S+)/.exec(command)?.[1];
    return pane ? { paneId: pane, daemon: true } : null;
}

function linuxBootTime(): number {
    const line = fs
        .readFileSync('/proc/stat', 'utf8')
        .split('\n')
        .find(l => l.startsWith('btime '));
    return Number(line?.split(' ')[1]) * 1000;
}
