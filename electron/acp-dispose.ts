/**
 * Ending an ACP agent's life, for real.
 *
 * The library has two objects and two teardown methods, and they are easy to
 * mix up:
 *
 *   ACPProvider.cleanup()          → model.forceCleanup()
 *   ACPLanguageModel.cleanup()     → `if (persistSession) return;` — a no-op for us
 *   ACPLanguageModel.forceCleanup() → `agentProcess.kill()` (SIGTERM, direct child only)
 *
 * The agent process lives on the MODEL (`provider.model.agentProcess`), not on
 * the provider Alma keeps in its session map. Reading `provider.agentProcess`
 * found nothing, so no pid was ever known and the tree kill below never ran.
 *
 * And the direct child is rarely the agent. `npx -y @…/codex-acp` is
 * `npm exec` → `codex-acp` → `codex app-server` → node_repl ×4 +
 * code-mode-host. SIGTERM to the npm wrapper leaves the rest running, then
 * orphaned (ppid=1) once Alma quits — ~215 MB per thread, forever
 * (Discord: jplay0647, 33 sets / 6.8 GB overnight). So the whole tree is
 * taken: `taskkill /T` on Windows; on POSIX every descendant, found by walking
 * the process table from the agent's pid BEFORE anything is signalled (once
 * the wrapper dies its children are reparented and can no longer be found).
 * Not the process group: the agent is spawned without `detached`, so it shares
 * Alma's own group.
 */
import { execFileSync } from 'node:child_process';

export interface AcpKillPlan {
    command: string;
    args: string[];
}

/**
 * The Windows tree kill, or null when the platform kills by signal. Separate
 * from the doing so the decision can be asserted on a platform this machine is not.
 */
export function planAcpKill(platform: NodeJS.Platform, pid: number | undefined | null): AcpKillPlan | null {
    if (!isUsablePid(pid)) return null;
    // /T takes the whole tree, /F does not ask. Without /T the wrapper dies and
    // the agent it started keeps running — the exact leak this exists for.
    if (platform === 'win32') return { command: 'taskkill', args: ['/pid', String(pid), '/T', '/F'] };
    return null;
}

function isUsablePid(pid: unknown): pid is number {
    return typeof pid === 'number' && Number.isInteger(pid) && pid > 0;
}

/** One row of the process table. */
export interface ProcessRow {
    pid: number;
    ppid: number;
}

/** Parse `ps -A -o pid=,ppid=` output. Garbage lines are skipped. */
export function parsePsTable(output: string): ProcessRow[] {
    const rows: ProcessRow[] = [];
    for (const line of output.split('\n')) {
        const m = line.trim().match(/^(\d+)\s+(\d+)$/);
        if (m) rows.push({ pid: Number(m[1]), ppid: Number(m[2]) });
    }
    return rows;
}

/** Every descendant of `root` (not root itself), parents before children. */
export function descendantsOf(root: number, table: ProcessRow[]): number[] {
    const children = new Map<number, number[]>();
    for (const { pid, ppid } of table) {
        if (pid === ppid) continue;
        const list = children.get(ppid);
        if (list) list.push(pid);
        else children.set(ppid, [pid]);
    }
    const out: number[] = [];
    const seen = new Set<number>([root]);
    const queue = [root];
    while (queue.length > 0) {
        const next = queue.shift()!;
        for (const child of children.get(next) ?? []) {
            if (seen.has(child)) continue;
            seen.add(child);
            out.push(child);
            queue.push(child);
        }
    }
    return out;
}

function defaultListProcesses(): ProcessRow[] {
    try {
        return parsePsTable(execFileSync('ps', ['-A', '-o', 'pid=,ppid='], { encoding: 'utf8', timeout: 3000, stdio: ['ignore', 'pipe', 'ignore'] }));
    } catch {
        return [];
    }
}

/** Minimal shape of what we touch; anything else is ignored. */
interface AgentProcessHolder {
    cleanup?: () => void;
    forceCleanup?: () => void;
    agentProcess?: { pid?: number } | null;
    /** ACPProvider keeps the language model (which owns the process) here. */
    model?: AgentProcessHolder | null;
}

export interface DisposeDeps {
    platform?: NodeJS.Platform;
    /** Injected for tests; defaults to a real taskkill, waited for. */
    run?: (plan: AcpKillPlan) => void;
    /** Injected for tests; defaults to process.kill. */
    signal?: (pid: number, sig: NodeJS.Signals) => void;
    /** Injected for tests; defaults to `ps -A -o pid=,ppid=`. POSIX only. */
    listProcesses?: () => ProcessRow[];
    /** Escalation delay before SIGKILL on POSIX. 0 disables the follow-up. */
    graceMs?: number;
    /**
     * App quit: no later tick is coming to escalate, so SIGKILL the tree now
     * instead of SIGTERM-then-SIGKILL.
     */
    immediate?: boolean;
    log?: (message: string) => void;
}

/** Waits for taskkill to finish (as the POSIX side waits for `ps`): what comes next kills the wrapper. */
function defaultRun(plan: AcpKillPlan): void {
    try {
        execFileSync(plan.command, plan.args, { windowsHide: true, stdio: 'ignore', timeout: 3000 });
    } catch {
        // Already gone (exit 128), or a kill we could not issue: not worth crashing teardown over.
    }
}

/** The pid of the agent process, wherever the object keeps it. */
export function acpAgentPid(provider: unknown): number | undefined {
    const p = provider as AgentProcessHolder | null;
    if (!p) return undefined;
    const pid = p.model?.agentProcess?.pid ?? p.agentProcess?.pid;
    return isUsablePid(pid) ? pid : undefined;
}

/**
 * Tear an ACP agent down and make sure nothing of it is left running.
 * Accepts the ACPProvider Alma keeps, or the language model itself.
 *
 * Order matters: the pid and the process tree are read BEFORE forceCleanup,
 * which nulls `agentProcess` and SIGTERMs the wrapper (after which its children
 * are reparented and can no longer be found from it). On Windows that same
 * call ends the wrapper at once, and `taskkill /T` on a pid that is gone takes
 * nothing: so taskkill runs, and is waited for, first. Everything is
 * best-effort — teardown runs on quit paths, where throwing would strand the
 * remaining sessions.
 */
export function disposeAcpProvider(provider: unknown, deps: DisposeDeps = {}): void {
    const {
        platform = process.platform,
        run = defaultRun,
        signal = (pid, sig) => process.kill(pid, sig),
        listProcesses = defaultListProcesses,
        graceMs = 2000,
        immediate = false,
        log = () => {},
    } = deps;

    const p = provider as AgentProcessHolder | null;
    if (!p) return;

    const pid = acpAgentPid(p);
    const plan = planAcpKill(platform, pid);
    let descendants: number[] = [];
    if (pid !== undefined && !plan) {
        try {
            descendants = descendantsOf(pid, listProcesses());
        } catch {
            descendants = [];
        }
    }

    if (plan) {
        log(`[ACP] killing agent tree pid=${pid}`);
        run(plan);
    }

    try {
        // The model's forceCleanup ignores persistSession — which is the point;
        // its cleanup() is the one that quietly does nothing. The provider's own
        // cleanup() forwards to model.forceCleanup().
        const model = p.model ?? null;
        if (model && typeof model.forceCleanup === 'function') model.forceCleanup();
        else if (typeof p.forceCleanup === 'function') p.forceCleanup();
        else if (typeof p.cleanup === 'function') p.cleanup();
    } catch (err) {
        log(`[ACP] forceCleanup threw: ${err instanceof Error ? err.message : String(err)}`);
    }

    if (plan || pid === undefined) return;

    // POSIX: the wrapper got SIGTERM from forceCleanup; the rest of the tree gets it from us.
    const tree = [pid, ...descendants];
    const send = (target: number, sig: NodeJS.Signals): boolean => {
        try {
            signal(target, sig);
            return true;
        } catch {
            // ESRCH: already gone, which is the outcome we wanted.
            return false;
        }
    };
    if (descendants.length > 0) log(`[ACP] killing agent tree pid=${pid} (+${descendants.length} descendants)`);
    const first: NodeJS.Signals = immediate ? 'SIGKILL' : 'SIGTERM';
    for (const target of immediate ? tree : descendants) send(target, first);
    if (immediate || graceMs <= 0) return;

    // Anything ignoring SIGTERM would linger just as invisibly. Escalate once.
    const timer = setTimeout(() => {
        let killed = 0;
        for (const target of tree) if (send(target, 'SIGKILL')) killed++;
        if (killed > 0) log(`[ACP] ${killed} agent process(es) of pid=${pid} outlived SIGTERM — SIGKILLed`);
    }, graceMs);
    // Never hold the event loop open for a kill that may not be needed.
    timer.unref?.();
}
