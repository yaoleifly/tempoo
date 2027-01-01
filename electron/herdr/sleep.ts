/**
 * Sleeping chats: herdr tabs whose agent was quit to free the computer,
 * kept open as they were.
 *
 * Every coding agent holds hundreds of MB and some CPU, idle or not, and a
 * person may keep dozens of tabs. A chat nobody has used for a while is put
 * to sleep: its agent quits, the tab stays where it was with its title, and
 * the clients go on showing it as before — its chat is read from the
 * session file the agent left on disk, which needs no agent. What it takes
 * to open the same session again (agent, session, flags, folder) is kept
 * here, by pane. The first thing typed into the pane (a message from any
 * client, a key) wakes it: the agent starts again on its session and then
 * gets the input.
 *
 * Sleeping is what keeps the number of agents down: Alma never closes a
 * chat by itself (archiving, archive.ts, is only ever the user's doing).
 */
import fs from 'fs';
import os from 'os';
import path from 'path';

import { resumableAgentOf, type ArchivePane } from './archive';
import { HerdrRpcError } from './client';
import {
    applyPermissionMode,
    defaultPermissionModeForAgent,
    hasExplicitPermissionFlag,
    parseObservedPermissionMode,
    parsePermissionMode,
    permissionModeFromArgs,
    supportsPermissionMode,
    writePiPermissionMode,
    type HerdrObservedPermissionMode,
} from './permission-mode';
export interface SleepingPane {
    pane_id: string;
    tab_id: string;
    workspace_id: string;
    /** herdr's agent name for the pane (omp stays omp). */
    agent: string;
    /** The pane's agent_session as herdr had it, to show while the agent is gone. */
    agent_session: { agent?: string; kind?: string; value?: string };
    /** The flags the agent was started with (restart.ts keptFlags). */
    args: string[];
    cwd: string | null;
    /** The terminal title the pane had, which the clients name the chat by. */
    terminal_title: string | null;
    slept_at: number;
    /** Set once the agent has quit: until then the pane's own agent is the truth. */
    asleep: boolean;
    /** Optional per-pane permission tier set explicitly while asleep (used by pi wake). */
    permission_mode?: HerdrObservedPermissionMode;
}

/** What a sleeping pane adds to the snapshot in place of its gone agent. */
export interface SleepOverlay {
    agent: string;
    agent_status: 'idle';
    agent_session: { agent?: string; kind?: string; value?: string };
    sleeping: true;
    terminal_title_stripped?: string;
}

/** How long a woken chat may show what it showed asleep (HerdrSleep.carry). */
export const WOKEN_CARRY_MS = 60_000;

/** A terminal title that names only the agent, the shell or a path (desktop herdr genericTitle). */
const AGENT_ONLY_TITLE = /^(claude( code)?|codex|pi|omp|agy|antigravity|opencode|amp|devin|hermes|grok|codebuddy( code)?|π( - .*)?|zsh|bash|fish|sh|pwsh|powershell|cmd|~.*|\/.*|[a-z]:\\.*|.*\.exe( .*)?)$/i;

export class HerdrSleep {
    private panes = new Map<string, SleepingPane>();
    /** The file as last read or written: another process's write changes it. */
    private stamp = '';
    private checkedAt = 0;

    /**
     * `file` is shared by every Alma server on this herdr (a sandboxed or
     * second server sees the same chats): each reads it again when another
     * changed it. `legacy` files (one per data folder, before) are taken in
     * once.
     */
    constructor(
        private readonly file: string | null,
        legacy: string[] = []
    ) {
        this.reload();
        let took = false;
        for (const old of legacy) {
            if (!old || old === file) continue;
            for (const p of HerdrSleep.read(old)) {
                if (this.panes.has(p.pane_id)) continue;
                this.panes.set(p.pane_id, p);
                took = true;
            }
            try {
                if (fs.existsSync(old)) fs.renameSync(old, `${old}.migrated`);
            } catch {
                /* read again next start; adds nothing new */
            }
        }
        if (took) this.save();
    }

    get(paneId: string): SleepingPane | undefined {
        this.refresh();
        return this.panes.get(paneId);
    }

    has(paneId: string): boolean {
        this.refresh();
        return this.panes.has(paneId);
    }

    list(): SleepingPane[] {
        this.refresh();
        return [...this.panes.values()];
    }

    add(p: SleepingPane): void {
        this.refresh(true);
        this.panes.set(p.pane_id, p);
        this.save();
    }

    markAsleep(paneId: string): void {
        this.refresh(true);
        const p = this.panes.get(paneId);
        if (!p) return;
        p.asleep = true;
        this.save();
    }

    /** Stored permission_mode for a sleeping supported pane, or undefined. */
    permissionMode(paneId: string): HerdrObservedPermissionMode | undefined {
        this.refresh();
        const p = this.panes.get(paneId);
        if (!p || !p.asleep || !supportsPermissionMode(p.agent)) return undefined;
        const stored = parseObservedPermissionMode(p.permission_mode);
        if (stored) return stored;
        if (p.agent === 'pi' && !hasExplicitPermissionFlag(p.agent, p.args)) {
            return defaultPermissionModeForAgent(p.agent);
        }
        return permissionModeFromArgs(p.agent, p.args);
    }

    /** Rewrites a sleeping pane's stored CLI args for mode so it wakes with that permission tier. */
    setPermissionMode(paneId: string, rawMode: string): boolean {
        const mode = parsePermissionMode(rawMode);
        if (!mode) throw new HerdrRpcError('bad_request', 'mode must be ask or bypass');
        this.refresh(true);
        const p = this.panes.get(paneId);
        if (!p || !p.asleep) return false;
        if (!supportsPermissionMode(p.agent)) {
            throw new HerdrRpcError('unsupported_agent', `${p.agent || 'this agent'} does not support per-pane permission modes`);
        }
        p.args = applyPermissionMode(p.agent, p.args ?? [], mode);
        p.permission_mode = mode;
        if (p.agent === 'pi') writePiPermissionMode(paneId, mode);
        this.save();
        return true;
    }

    remove(paneId: string): boolean {
        this.refresh(true);
        if (!this.panes.delete(paneId)) return false;
        this.save();
        return true;
    }

    /** Chats just woken, by pane: what they showed asleep, kept a while (carry). */
    private woken = new Map<string, { agent: string; agent_session: SleepingPane['agent_session']; terminal_title: string | null; at: number }>();

    /**
     * The pane's agent runs again: it is no longer asleep, but what it showed
     * asleep is carried until the agent reports its own (carry).
     */
    wake(paneId: string, now = Date.now()): void {
        const p = this.get(paneId);
        if (p) this.woken.set(paneId, { agent: p.agent, agent_session: { ...p.agent_session }, terminal_title: p.terminal_title, at: now });
        this.remove(paneId);
    }

    /**
     * What a just-woken pane still shows of its sleep. A woken agent takes a
     * few seconds to report its session (pi's is only found by the file it
     * holds open) and its title: until then the chat read as empty and was
     * called "Tab 1", then came back ("消息全部清空，标题恢复原标题，过了几秒
     * 钟之后才会恢复"). The session it slept with stands in while the live one
     * is missing or not to be trusted yet (`trustLive`); its title while the
     * live title is missing or only names the agent or shell. Ends after
     * WOKEN_CARRY_MS, or when the pane's agent is gone or another.
     */
    carry(
        paneId: string,
        pane: { agent?: string | null; agent_session?: { value?: string } | null; terminal_title_stripped?: string | null },
        trustLive: boolean,
        now = Date.now()
    ): { agent_session?: SleepingPane['agent_session']; terminal_title_stripped?: string } | null {
        const w = this.woken.get(paneId);
        if (!w) return null;
        if (!pane.agent || pane.agent !== w.agent || now - w.at > WOKEN_CARRY_MS) {
            this.woken.delete(paneId);
            return null;
        }
        const out: { agent_session?: SleepingPane['agent_session']; terminal_title_stripped?: string } = {};
        const live = pane.agent_session?.value;
        if (w.agent_session.value && (!live || (!trustLive && live !== w.agent_session.value))) out.agent_session = { ...w.agent_session };
        const title = (pane.terminal_title_stripped ?? '').trim();
        if (w.terminal_title && (!title || AGENT_ONLY_TITLE.test(title))) out.terminal_title_stripped = w.terminal_title;
        return out.agent_session || out.terminal_title_stripped ? out : null;
    }

    /** Forgets panes the snapshot no longer has (closed tabs). */
    prune(paneIds: Set<string>): boolean {
        this.refresh(true);
        let changed = false;
        for (const id of this.panes.keys()) {
            if (!paneIds.has(id)) {
                this.panes.delete(id);
                changed = true;
            }
        }
        if (changed) this.save();
        return changed;
    }

    /**
     * The fields a sleeping pane shows in place of its gone agent. Null
     * while its agent still runs (going to sleep) or runs again: `woke` is
     * then true (woken, or started by hand in the terminal) and the entry
     * should go.
     */
    overlay(paneId: string, pane: { agent?: string | null }): { overlay: SleepOverlay | null; woke: boolean } {
        this.refresh();
        const p = this.panes.get(paneId);
        if (!p) return { overlay: null, woke: false };
        if (pane.agent) return { overlay: null, woke: p.asleep };
        return {
            overlay: {
                agent: p.agent,
                agent_status: 'idle',
                agent_session: { ...p.agent_session },
                sleeping: true,
                ...(p.terminal_title ? { terminal_title_stripped: p.terminal_title } : {}),
            },
            woke: false,
        };
    }

    /**
     * Reads the file again when another process wrote it. Reads look at
     * most once a second (overlay runs per pane per snapshot); a change
     * looks every time, so it never writes over another's entries.
     */
    private refresh(force = false): void {
        if (!this.file) return;
        const now = Date.now();
        if (!force && now - this.checkedAt < 1_000) return;
        this.checkedAt = now;
        if (HerdrSleep.stampOf(this.file) !== this.stamp) this.reload();
    }

    private reload(): void {
        if (!this.file) return;
        // This process's chats still going to sleep are only in memory.
        const going = [...this.panes.values()].filter(p => !p.asleep);
        this.stamp = HerdrSleep.stampOf(this.file);
        this.panes = new Map(HerdrSleep.read(this.file).map(p => [p.pane_id, p]));
        for (const p of going) if (!this.panes.has(p.pane_id)) this.panes.set(p.pane_id, p);
    }

    private static stampOf(file: string): string {
        try {
            const st = fs.statSync(file);
            return `${st.mtimeMs}:${st.size}:${st.ino}`;
        } catch {
            return '';
        }
    }

    private save(): void {
        if (!this.file) return;
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            // Written whole and renamed: another process never reads half a file.
            const tmp = `${this.file}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify({ panes: [...this.panes.values()] }));
            fs.renameSync(tmp, this.file);
            this.stamp = HerdrSleep.stampOf(this.file);
        } catch {
            /* lasts this run */
        }
    }

    private static read(file: string | null): SleepingPane[] {
        if (!file) return [];
        try {
            const v = JSON.parse(fs.readFileSync(file, 'utf8')) as { panes?: unknown[] };
            return (v?.panes ?? []).map(HerdrSleep.clean).filter((p): p is SleepingPane => !!p);
        } catch {
            return [];
        }
    }

    private static clean(v: unknown): SleepingPane | null {
        if (!v || typeof v !== 'object') return null;
        const o = v as Record<string, unknown>;
        const str = (x: unknown) => (typeof x === 'string' ? x : '');
        const s = (o.agent_session && typeof o.agent_session === 'object' ? o.agent_session : {}) as Record<string, unknown>;
        if (!str(o.pane_id) || !str(o.agent) || !str(s.value)) return null;
        // One that never finished going to sleep: its pane's agent is the truth.
        if (o.asleep !== true) return null;
        return {
            pane_id: str(o.pane_id),
            tab_id: str(o.tab_id),
            workspace_id: str(o.workspace_id),
            agent: str(o.agent),
            agent_session: {
                ...(str(s.agent) ? { agent: str(s.agent) } : {}),
                ...(str(s.kind) ? { kind: str(s.kind) } : {}),
                value: str(s.value),
            },
            args: Array.isArray(o.args) ? o.args.filter((a): a is string => typeof a === 'string') : [],
            cwd: typeof o.cwd === 'string' ? o.cwd : null,
            terminal_title: typeof o.terminal_title === 'string' ? o.terminal_title : null,
            slept_at: typeof o.slept_at === 'number' ? o.slept_at : 0,
            asleep: true,
            ...(parseObservedPermissionMode(o.permission_mode) ? { permission_mode: parseObservedPermissionMode(o.permission_mode) } : {}),
        };
    }
}

export interface SleepPolicy {
    idleMs: number;
    /** A pane's own idle time before it sleeps, in place of idleMs; null: it stays awake. */
    idleMsOf?: (p: ArchivePane) => number | null;
    now: number;
    perSweep: number;
    lastActive: (p: ArchivePane) => number | null;
    /** Panes that stay awake: someone has them open, a task follows them, another computer's. */
    keep: (p: ArchivePane) => boolean;
}

/**
 * The chats to put to sleep now: alone in their tab, with an agent that
 * can open its session again, not at work or waiting on the person, not
 * focused, and unused for `idleMs`. The longest idle first.
 */
export function pickSleepable(snapshot: unknown, policy: SleepPolicy): { pane: ArchivePane; lastActive: number }[] {
    const panes = ((snapshot as { panes?: (ArchivePane & { sleeping?: boolean })[] } | null)?.panes ?? []).filter(p => !p.sleeping);
    const perTab = new Map<string, number>();
    for (const p of panes) perTab.set(p.tab_id, (perTab.get(p.tab_id) ?? 0) + 1);
    const out: { pane: ArchivePane; lastActive: number }[] = [];
    for (const p of panes) {
        if (perTab.get(p.tab_id) !== 1 || p.focused) continue;
        if (!p.agent || !resumableAgentOf(p) || !p.agent_session?.value) continue;
        if (p.agent_status === 'working' || p.agent_status === 'blocked') continue;
        if (policy.keep(p)) continue;
        const idleMs = policy.idleMsOf ? policy.idleMsOf(p) : policy.idleMs;
        if (idleMs === null) continue;
        const last = policy.lastActive(p);
        if (last === null || policy.now - last < idleMs) continue;
        out.push({ pane: p, lastActive: last });
    }
    return out.sort((a, b) => a.lastActive - b.lastActive).slice(0, policy.perSweep);
}

/**
 * A chat the personal agent follows stays awake while its task moves (it
 * worked or stopped within this long): the agent's next step lands at
 * once. Past it the chat sleeps like any other; a follow that was never
 * stopped no longer keeps an agent up for days.
 */
export const FOLLOWED_AWAKE_MS = 60 * 60_000;

/** Whether a follow keeps its chat awake now (see FOLLOWED_AWAKE_MS). */
export function followKeepsAwake(w: { startedAt: number; activeAt?: number } | undefined, now: number): boolean {
    return !!w && now - (w.activeAt ?? w.startedAt) < FOLLOWED_AWAKE_MS;
}

export interface ReapRule {
    /** Any chat's idle time before it sleeps; null: sleeping is off. */
    sleepMs: number | null;
    /** The idle time of a chat Alma opened for a task, once nobody follows it; null: off. */
    reapMs: number | null;
    /** Chats `alma herdr new` opened with a task (spawned-chats.json). */
    spawned: Set<string>;
    /** Whether the personal agent still follows the chat's task. */
    followed: (paneId: string) => boolean;
}

/**
 * How long a chat sits unused before its agent quits. A chat Alma opened
 * for a task, and no longer follows (its task is over: `alma herdr follow
 * --stop`, or it was never followed), goes after `reapMs`: nobody else
 * was using that agent, and every coding agent holds hundreds of MB (a big
 * task's Claude Code, GBs). Every other chat, the user's own and one whose
 * task Alma still follows, waits the usual `sleepMs`. Either way the tab
 * stays and the first message wakes the agent on its session.
 */
export function sleepLimit(paneId: string, rule: ReapRule): number | null {
    if (rule.reapMs !== null && rule.spawned.has(paneId) && !rule.followed(paneId)) {
        return rule.sleepMs === null ? rule.reapMs : Math.min(rule.reapMs, rule.sleepMs);
    }
    return rule.sleepMs;
}

/** Methods that type into a pane: a sleeping one wakes first. */
export const WAKING_METHODS = new Set(['agent.prompt', 'pane.send_text', 'pane.send_keys', 'pane.send_input', 'agent.send_keys', 'pane.run']);

/** The pane a call types into: `pane_id`, or agent.prompt's `target`. */
export function wakeTarget(method: string, params: unknown): string | null {
    if (!WAKING_METHODS.has(method)) return null;
    const p = (params ?? {}) as { pane_id?: unknown; target?: unknown };
    if (typeof p.pane_id === 'string') return p.pane_id;
    if (typeof p.target === 'string') return p.target;
    return null;
}

/**
 * The newest write in the folder an agent keeps beside its session file
 * (`<session>.jsonl` → `<session>/`): Claude Code's and omp's subagents
 * write their own transcripts there, and one can go on in the background
 * after the main turn ended. 0 when there is none.
 */
export function sideFolderMtime(transcript: string, depth = 2): number {
    const dir = transcript.replace(/\.jsonl$/, '');
    if (dir === transcript) return 0;
    let newest = 0;
    const walk = (d: string, left: number) => {
        let entries: fs.Dirent[];
        try {
            entries = fs.readdirSync(d, { withFileTypes: true });
        } catch {
            return;
        }
        for (const e of entries) {
            const p = path.join(d, e.name);
            if (e.isDirectory()) {
                if (left > 0) walk(p, left - 1);
                continue;
            }
            try {
                newest = Math.max(newest, fs.statSync(p).mtimeMs);
            } catch {
                /* gone */
            }
        }
    };
    walk(dir, depth);
    return newest;
}

export interface Proc {
    pid: number;
    ppid: number;
    /** Seconds since it started. */
    age: number;
    command: string;
}

/** `[[dd-]hh:]mm:ss` (ps etime) in seconds. */
function etimeSeconds(s: string): number {
    const [days, rest] = s.includes('-') ? s.split('-') : ['0', s];
    const parts = rest.split(':').map(Number);
    while (parts.length < 3) parts.unshift(0);
    const [h, m, sec] = parts;
    return Number(days) * 86_400 + h * 3_600 + m * 60 + sec;
}

/** `ps -axo pid=,ppid=,etime=,command=` output. */
export function parsePs(out: string): Proc[] {
    const procs: Proc[] = [];
    for (const line of out.split('\n')) {
        const m = /^\s*(\d+)\s+(\d+)\s+([\d:-]+)\s+(.*)$/.exec(line);
        if (!m) continue;
        const age = etimeSeconds(m[3]);
        if (!Number.isFinite(age)) continue;
        procs.push({ pid: Number(m[1]), ppid: Number(m[2]), age, command: m[4] });
    }
    return procs;
}

/**
 * Helpers an agent keeps for its whole run, which say nothing about work, nor
 * does what they start. Codex starts its code-mode host and ChatGPT's
 * computer-use node the first time it needs them and keeps both, idle, until
 * it quits: a done Codex chat never slept for them (Discord: JackL). So does
 * the git file watcher Claude Code runs under itself, one per repository.
 */
const HELPER = /\bmcp\b|mcp[-_]server|[-_]mcp\b|language[-_]server|\blsp\b|caffeinate|statusline|code-mode-host|cua_node|fsmonitor--daemon run/i;
/**
 * Workers an agent starts as it needs them and keeps (omp's eval kernels,
 * its shell, its daemon): not work themselves, but what runs under them is.
 */
const WORKER = /__omp_worker_(?!subagent)|ipykernel/;
/** Always work: omp's own subagents. */
const SUBAGENT = /__omp_worker_subagent/;

/**
 * What an agent left running after its turn: processes under it that it
 * started later than its first half minute (helpers start with it) and
 * that are not known helpers — a background shell, a dev server, a
 * subagent of its own (`claude -p`, `codex exec`), a monitor. Quitting the
 * agent would take them down with it, so such a chat stays awake.
 */
export function backgroundWork(procs: Proc[], foreground: number[], graceS = 30): Proc[] {
    const byPid = new Map(procs.map(p => [p.pid, p]));
    // The agent: the oldest of the pane's foreground processes; any other
    // foreground one is work it runs right now.
    const roots = foreground.map(pid => byPid.get(pid)).filter((p): p is Proc => !!p);
    if (!roots.length) return [];
    const agent = roots.reduce((a, b) => (b.age > a.age ? b : a));
    const children = new Map<number, Proc[]>();
    for (const p of procs) {
        const list = children.get(p.ppid);
        if (list) list.push(p);
        else children.set(p.ppid, [p]);
    }
    const out: Proc[] = [];
    const seen = new Set<number>([agent.pid]);
    const visit = (pid: number, underHelper: boolean) => {
        for (const c of children.get(pid) ?? []) {
            if (seen.has(c.pid)) continue;
            seen.add(c.pid);
            if (SUBAGENT.test(c.command)) {
                out.push(c);
                visit(c.pid, true);
                continue;
            }
            const helper = underHelper || HELPER.test(c.command) || c.age > agent.age - graceS;
            if (!helper && !WORKER.test(c.command)) out.push(c);
            visit(c.pid, helper);
        }
    };
    visit(agent.pid, false);
    return out;
}

/**
 * Where what every Alma server on this computer's herdr shares lives: the
 * sleeping chats and who sweeps. Not the data folder: a sandboxed or second
 * server (ALMA_DATA_DIR) works on the same herdr panes, and a chat one put
 * to sleep must read as asleep in the other, or it shows as a bare shell.
 */
export function herdrSharedDir(home = os.homedir()): string {
    return path.join(home, '.local', 'state', 'alma', 'herdr');
}

export interface SweepHolder {
    pid: number;
    /** The server on the default data folder: the person's own Alma. */
    primary: boolean;
    at: number;
}

/** A holder that hasn't swept this long is taken over, whatever its pid says. */
export const SWEEP_HOLD_MS = 10 * 60_000;

/**
 * Whether this server may sweep (sleep, restore) now: one server per herdr
 * does. The person's own Alma takes over from any other; another (a
 * sandbox, a second data folder) sweeps only while no live one holds it,
 * since it knows nothing of the chats open in the person's Alma. Claims
 * the file when it may.
 */
export function claimSweep(file: string, self: { pid: number; primary: boolean }, now: number, alive: (pid: number) => boolean): boolean {
    let holder: SweepHolder | null = null;
    try {
        const v = JSON.parse(fs.readFileSync(file, 'utf8')) as Partial<SweepHolder>;
        if (typeof v.pid === 'number' && v.pid > 0) holder = { pid: v.pid, primary: v.primary === true, at: typeof v.at === 'number' ? v.at : 0 };
    } catch {
        /* nobody holds it */
    }
    const mine =
        !holder ||
        holder.pid === self.pid ||
        now - holder.at > SWEEP_HOLD_MS ||
        !alive(holder.pid) ||
        (self.primary && !holder.primary);
    if (!mine) return false;
    try {
        fs.mkdirSync(path.dirname(file), { recursive: true });
        const tmp = `${file}.${self.pid}.tmp`;
        fs.writeFileSync(tmp, JSON.stringify({ pid: self.pid, primary: self.primary, at: now }));
        fs.renameSync(tmp, file);
    } catch {
        /* sweeps alone, unrecorded */
    }
    return true;
}

export function pidAlive(pid: number): boolean {
    try {
        process.kill(pid, 0);
        return true;
    } catch (err) {
        return (err as NodeJS.ErrnoException)?.code === 'EPERM';
    }
}

/** What a pane's agent ran as, kept while it runs so a quit outside a sweep can still be shown asleep. */
export interface SeenAgent {
    tab_id: string;
    workspace_id: string;
    agent: string;
    agent_session: { agent?: string; kind?: string; value: string };
    /** Null until its launch (flags, folder) was read. */
    args: string[] | null;
    cwd: string | null;
    terminal_title: string | null;
}

interface SeenPane {
    pane_id: string;
    tab_id: string;
    workspace_id: string;
    agent?: string | null;
    agent_session?: { agent?: string; kind?: string; value?: string } | null;
    foreground_cwd?: string | null;
    cwd?: string | null;
    terminal_title_stripped?: string | null;
    sleeping?: boolean;
}

/** How long a pane's agent must stay gone before its chat counts as asleep: a restart starts it again sooner. */
export const EXIT_GRACE_MS = 30_000;

/**
 * Chats whose agent quit without being put to sleep: it exited by itself,
 * crashed, was told to quit in its terminal, or quit while Alma was not
 * running. Their pane holds a shell, and without this the clients would
 * show that shell where the chat was. Every resumable agent a pane runs is
 * remembered (and kept on disk, for a quit while Alma is closed); one gone
 * for EXIT_GRACE_MS is handed back as a sleeping pane, so its chat shows
 * from its session file and the next message opens it again.
 */
export class AgentExits {
    private seen = new Map<string, SeenAgent>();
    private goneSince = new Map<string, number>();
    private missingSince = new Map<string, number>();
    private stamp = '';

    constructor(private readonly file: string | null) {
        this.seen = new Map(AgentExits.read(file));
    }

    get(paneId: string): SeenAgent | undefined {
        return this.seen.get(paneId);
    }

    /** The launch of a running agent, read once per session (launchOf). */
    setLaunch(paneId: string, session: string, launch: { flags: string[]; cwd: string | null }): void {
        const s = this.seen.get(paneId);
        if (!s || s.agent_session.value !== session) return;
        s.args = launch.flags;
        if (launch.cwd) s.cwd = launch.cwd;
        this.save();
    }

    /**
     * Looks at the panes now. Returns the panes whose agent is gone for
     * good (to put asleep) and the running ones whose launch is still
     * unread. `skip`: panes another step quits and starts on purpose
     * (sleeping, waking, restarting, closing) or that already sleep.
     * `atTerminal`: panes the person is at the terminal of (typed into it a
     * moment ago, or has it open on a desktop): an agent gone from one was
     * quit by them there (`/quit`, Ctrl-D), and the shell it leaves is what
     * they want, so it is forgotten, not put asleep (Discord: doubl4door).
     */
    observe(
        panes: SeenPane[],
        now: number,
        skip: (paneId: string) => boolean,
        atTerminal: (paneId: string) => boolean = () => false
    ): { exited: SleepingPane[]; needLaunch: { pane_id: string; session: string }[] } {
        const exited: SleepingPane[] = [];
        const needLaunch: { pane_id: string; session: string }[] = [];
        let changed = false;
        // No panes at all: herdr is starting, not every tab closed.
        if (panes.length) {
            const ids = new Set(panes.map(p => p.pane_id));
            for (const id of [...this.seen.keys()]) {
                if (ids.has(id)) {
                    this.missingSince.delete(id);
                    continue;
                }
                const since = this.missingSince.get(id);
                if (since === undefined) this.missingSince.set(id, now);
                else if (now - since > 5 * 60_000) {
                    this.seen.delete(id);
                    this.missingSince.delete(id);
                    this.goneSince.delete(id);
                    changed = true;
                }
            }
        }
        for (const p of panes) {
            if (p.sleeping) {
                this.goneSince.delete(p.pane_id);
                continue;
            }
            if (p.agent) {
                this.goneSince.delete(p.pane_id);
                const agent = resumableAgentOf(p as ArchivePane);
                const value = p.agent_session?.value;
                if (!agent || !value) continue;
                const prev = this.seen.get(p.pane_id);
                const sameSession = prev?.agent_session.value === value && prev.agent === agent;
                const title = p.terminal_title_stripped || null;
                const next: SeenAgent = {
                    tab_id: p.tab_id,
                    workspace_id: p.workspace_id,
                    agent,
                    agent_session: { ...(p.agent_session ?? {}), value },
                    args: sameSession ? prev.args : null,
                    cwd: sameSession && prev.cwd ? prev.cwd : p.foreground_cwd || p.cwd || null,
                    terminal_title: title ?? (sameSession ? prev.terminal_title : null),
                };
                if (!prev || JSON.stringify(prev) !== JSON.stringify(next)) {
                    this.seen.set(p.pane_id, next);
                    changed = true;
                }
                if (next.args === null) needLaunch.push({ pane_id: p.pane_id, session: value });
                continue;
            }
            const s = this.seen.get(p.pane_id);
            if (!s) continue;
            if (skip(p.pane_id)) {
                this.goneSince.delete(p.pane_id);
                continue;
            }
            if (atTerminal(p.pane_id)) {
                this.seen.delete(p.pane_id);
                this.goneSince.delete(p.pane_id);
                changed = true;
                continue;
            }
            const since = this.goneSince.get(p.pane_id);
            if (since === undefined) {
                this.goneSince.set(p.pane_id, now);
                continue;
            }
            if (now - since < EXIT_GRACE_MS) continue;
            exited.push({
                pane_id: p.pane_id,
                tab_id: p.tab_id || s.tab_id,
                workspace_id: p.workspace_id || s.workspace_id,
                agent: s.agent,
                agent_session: { ...s.agent_session },
                args: s.args ?? [],
                cwd: s.cwd,
                terminal_title: s.terminal_title,
                slept_at: now,
                asleep: true,
            });
            this.seen.delete(p.pane_id);
            this.goneSince.delete(p.pane_id);
            changed = true;
        }
        if (changed) this.save();
        return { exited, needLaunch };
    }

    private save(): void {
        if (!this.file) return;
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            const body = JSON.stringify({ panes: Object.fromEntries(this.seen) });
            if (body === this.stamp) return;
            const tmp = `${this.file}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, body);
            fs.renameSync(tmp, this.file);
            this.stamp = body;
        } catch {
            /* lasts this run */
        }
    }

    private static read(file: string | null): [string, SeenAgent][] {
        if (!file) return [];
        try {
            const v = JSON.parse(fs.readFileSync(file, 'utf8')) as { panes?: Record<string, unknown> };
            const out: [string, SeenAgent][] = [];
            for (const [id, raw] of Object.entries(v?.panes ?? {})) {
                const o = (raw ?? {}) as Record<string, unknown>;
                const s = (o.agent_session ?? {}) as Record<string, unknown>;
                if (typeof o.agent !== 'string' || !o.agent || typeof s.value !== 'string' || !s.value) continue;
                out.push([
                    id,
                    {
                        tab_id: typeof o.tab_id === 'string' ? o.tab_id : '',
                        workspace_id: typeof o.workspace_id === 'string' ? o.workspace_id : '',
                        agent: o.agent,
                        agent_session: {
                            ...(typeof s.agent === 'string' ? { agent: s.agent } : {}),
                            ...(typeof s.kind === 'string' ? { kind: s.kind } : {}),
                            value: s.value,
                        },
                        args: Array.isArray(o.args) ? o.args.filter((a): a is string => typeof a === 'string') : null,
                        cwd: typeof o.cwd === 'string' ? o.cwd : null,
                        terminal_title: typeof o.terminal_title === 'string' ? o.terminal_title : null,
                    },
                ]);
            }
            return out;
        } catch {
            return [];
        }
    }
}
