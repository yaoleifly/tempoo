/**
 * What an ACP agent said when it failed to start.
 *
 * The ACP SDK spawns the agent with stderr inherited, so its own error never
 * reaches Alma. An agent that exits on start (codex-acp 0.16 rejecting
 * `model_reasoning_effort = "max"` in ~/.codex/config.toml: "error loading
 * config: … unknown variant `max`") leaves initialize unanswered, and the
 * model fetch waited out its timeout and said only that the agent "did not
 * respond". Here: notice the exit at once, and on a failed start run the
 * agent once more with stderr piped to read what it says.
 */
import { spawn, type ChildProcess } from 'node:child_process';

/** The agent exited before it answered. */
export class AcpAgentExitedError extends Error {
    constructor(
        readonly command: string,
        readonly exitCode: number | null,
        readonly signal: NodeJS.Signals | null
    ) {
        super(`"${command}" exited before it was ready (${exitCode !== null ? `exit code ${exitCode}` : `signal ${signal ?? 'unknown'}`})`);
        this.name = 'AcpAgentExitedError';
    }
}

/**
 * The agent could not be spawned at all (spawn's 'error' event: ENOENT,
 * EACCES). Node emits no 'exit' for it, so without this the start waited out
 * its timeout and read as "did not respond". Its message is the answer:
 * nothing to probe and nothing a retry would change.
 */
export class AcpAgentSpawnError extends Error {
    readonly acpAgentSaid = true;
    readonly code: string | undefined;
    constructor(
        readonly command: string,
        cause: NodeJS.ErrnoException
    ) {
        const file = cause.path ?? '';
        const why = cause.code === 'ENOENT' ? `${file ? `"${file}"` : 'the program'} was not found` : cause.message;
        super(`"${command}" could not be started: ${why} (${cause.message})`);
        this.name = 'AcpAgentSpawnError';
        this.code = cause.code;
    }
}

/** The agent process the SDK spawned (it lives on the provider's model). */
function agentProcessOf(provider: unknown): ChildProcess | undefined {
    const p = provider as { model?: { agentProcess?: ChildProcess | null } | null } | null;
    return p?.model?.agentProcess ?? undefined;
}

/**
 * Rejects with AcpAgentExitedError when the agent spawned by the provider
 * exits. Call right after `provider.initSession()`: the SDK spawns the agent
 * synchronously in that call. Race it against the init, and dispose after.
 */
export function watchAcpAgentExit(provider: unknown, command: string): { promise: Promise<never>; dispose(): void } {
    const child = agentProcessOf(provider);
    let onExit: ((code: number | null, signal: NodeJS.Signals | null) => void) | undefined;
    let onError: ((error: NodeJS.ErrnoException) => void) | undefined;
    const promise = new Promise<never>((_, reject) => {
        if (!child) return;
        if (child.exitCode !== null || child.signalCode !== null) {
            reject(new AcpAgentExitedError(command, child.exitCode, child.signalCode));
            return;
        }
        onExit = (code, signal) => reject(new AcpAgentExitedError(command, code, signal));
        // A failed spawn emits 'error' (on the next tick, after initSession returned), never 'exit'.
        onError = error => reject(new AcpAgentSpawnError(command, error));
        child.once('exit', onExit);
        child.once('error', onError);
    });
    // Raced, then possibly dropped: never an unhandled rejection.
    promise.catch(() => {});
    return {
        promise,
        dispose: () => {
            if (child && onExit) child.off('exit', onExit);
            if (child && onError) child.off('error', onError);
        },
    };
}

/** An error from the ACP SDK as text: an Error, or a JSON-RPC error object (`{code, message, data}`), which is not an Error. */
export function acpErrorMessage(error: unknown): string {
    if (error instanceof Error) return error.message;
    if (typeof error === 'string') return error;
    if (error && typeof error === 'object') {
        const e = error as { message?: unknown; data?: unknown };
        if (typeof e.message === 'string' && e.message) {
            const data = e.data as { details?: unknown; message?: unknown } | string | undefined;
            const detail =
                typeof data === 'string' ? data : typeof data?.details === 'string' ? data.details : typeof data?.message === 'string' ? data.message : '';
            return detail && detail !== e.message ? `${e.message}: ${detail}` : e.message;
        }
    }
    return 'Unknown error';
}

/**
 * What to do about an agy-acp turn that failed with node-pty's "File not
 * found: <path>": the adapter runs agy in a PTY, and on Windows ConPTY looks a
 * bare `agy` up on Path without trying `.exe`, so with no full path to agy.exe
 * (AGY_BIN) every turn fails with "Internal error: File not found: " and no
 * file named (X: @involvements). Alma pins AGY_BIN to any agy it can find, so
 * this is left for an agy that is not installed where Alma looks.
 */
export function agyAcpMissingCliHint(acpCommand: string | null | undefined, message: string): string | undefined {
    const base = (acpCommand ?? '').split(/[\\/]/).pop()?.replace(/\.(cmd|exe|ps1)$/i, '') ?? '';
    if (base !== 'agy-acp') return undefined;
    const m = /\bFile not found:[ \t]*(.*)$/m.exec(message);
    if (!m) return undefined;
    const file = m[1].trim();
    return `The agy-acp adapter could not find the Antigravity CLI${file ? ` at "${file}"` : ' (agy.exe)'}. Install it from https://antigravity.google/cli and run \`agy\` once to sign in, or set AGY_BIN to the full path of agy.exe.`;
}

/**
 * An ACP stream error as an Error. The SDK hands a failed session/prompt over
 * as the JSON-RPC error object itself, which is not an Error: the turn read it
 * as "Internal error" (or "[object Object]") and lost `data.details`, where
 * the agent says what actually broke (issue #885: a missing node-pty build).
 * With the provider's `acpCommand`, a cause Alma knows the fix for gets it
 * appended (agyAcpMissingCliHint). Errors and anything else pass through
 * unchanged.
 */
export function acpStreamError(error: unknown, acpCommand?: string | null): unknown {
    if (error instanceof Error) {
        const hint = agyAcpMissingCliHint(acpCommand, error.message);
        if (hint) error.message = `${error.message.trimEnd()}\n${hint}`;
        return error;
    }
    if (!error || typeof error !== 'object') return error;
    const e = error as { message?: unknown; code?: unknown; data?: unknown };
    if (typeof e.message !== 'string' || !e.message) return error;
    const message = acpErrorMessage(error);
    const hint = agyAcpMissingCliHint(acpCommand, message);
    return Object.assign(new Error(hint ? `${message.trimEnd()}\n${hint}` : message), { code: e.code, data: e.data });
}

// eslint-disable-next-line no-control-regex -- ANSI escapes are control characters
const ANSI = /\x1b\[[0-9;?]*[ -/]*[@-~]/g;
const NPM_NOISE = /^npm (warn|notice|WARN|NOTICE)\b/;

/**
 * The part of an agent's stderr worth showing: its error lines (or, when it
 * has none, its last lines), npm's notices only when nothing else was said.
 */
export function acpStartupErrorText(stderr: string, maxChars = 600): string | undefined {
    const lines = stderr
        .replace(ANSI, '')
        .split(/\r?\n/)
        .map(l => l.trim())
        .filter(Boolean);
    if (lines.length === 0) return undefined;
    const own = lines.filter(l => !NPM_NOISE.test(l));
    const pool = own.length > 0 ? own : lines;
    const errors = pool.filter(l => /\b(error|fatal|panic|exception|failed|unknown variant)\b/i.test(l));
    const picked = (errors.length > 0 ? errors : pool).slice(-3).join('\n');
    return picked.length > maxChars ? `…${picked.slice(picked.length - maxChars)}` : picked;
}

export interface AcpProbeLaunch {
    command: string;
    args: string[];
    env?: Record<string, string | undefined>;
    cwd?: string;
    /** What the process reads before the protocol (an SSH project's agent's environment). */
    stdinFirst?: string;
}

/**
 * Start the agent once more, stderr piped, send `initialize`, and collect what
 * it writes to stderr until it exits or `timeoutMs` passes (then it's killed,
 * with its process group where there is one). Only run after a failed start.
 */
export function probeAcpAgentStderr(launch: AcpProbeLaunch, timeoutMs = 15_000, spawnFn: typeof spawn = spawn): Promise<string> {
    return new Promise(resolve => {
        let stderr = '';
        let done = false;
        let child: ChildProcess;
        const unix = process.platform !== 'win32';
        try {
            child = spawnFn(launch.command, launch.args, {
                cwd: launch.cwd,
                // The failed start already fetched an npx package: don't wait
                // on the registry again to revalidate it.
                env: { ...process.env, ...launch.env, npm_config_prefer_offline: 'true' } as NodeJS.ProcessEnv,
                stdio: ['pipe', 'ignore', 'pipe'],
                detached: unix,
                windowsHide: true,
            });
        } catch (e) {
            resolve(e instanceof Error ? e.message : String(e));
            return;
        }
        const finish = () => {
            if (done) return;
            done = true;
            clearTimeout(timer);
            try {
                if (child.exitCode === null && child.signalCode === null) {
                    if (unix && child.pid) process.kill(-child.pid, 'SIGKILL');
                    else child.kill();
                }
            } catch {
                /* already gone */
            }
            resolve(stderr);
        };
        const timer = setTimeout(finish, timeoutMs);
        child.stderr?.on('data', (d: Buffer) => {
            if (stderr.length < 64_000) stderr += d.toString('utf8');
        });
        child.on('error', e => {
            stderr += `\n${e.message}`;
            finish();
        });
        child.on('exit', () => setTimeout(finish, 50));
        child.stdin?.on('error', () => {});
        child.stdin?.write(
            `${launch.stdinFirst ?? ''}${JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: 1, clientCapabilities: { fs: { readTextFile: false, writeTextFile: false }, terminal: false } } })}\n`
        );
    });
}

/**
 * The agent's own words for a failed start, or undefined. Probes only for the
 * failures that hide them: the agent exited, timed out, or answered with an
 * error the SDK couldn't word.
 */
export async function acpStartupFailureText(
    error: unknown,
    launch: AcpProbeLaunch,
    probe: (l: AcpProbeLaunch) => Promise<string> = probeAcpAgentStderr
): Promise<string | undefined> {
    const message = acpErrorMessage(error);
    const hidden = error instanceof AcpAgentExitedError || /Timeout:|did not respond|Unknown error/.test(message);
    if (!hidden) return undefined;
    try {
        return acpStartupErrorText(await probe(launch));
    } catch {
        return undefined;
    }
}
