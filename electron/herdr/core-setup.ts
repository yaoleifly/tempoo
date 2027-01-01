import { execFile } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import type { AgentInstallState } from './agent-setup';
import { contentLength, fetchJson, InstallError, runInstaller, type InstallErrorCode, type Installer, type InstallStep } from './installer';

/**
 * Herdr Core on this computer: whether it is installed, and installing and
 * starting it, so the agents work without the user setting herdr up by hand.
 *
 * Herdr Core (`hc`) is the small daemon Herdr.app runs on; Alma reads it
 * directly, so the app isn't needed. It installs with its own script into
 * `~/.local/bin/herdr-core` (Windows: `%LOCALAPPDATA%\Programs\herdr-core`),
 * which checks the download's sha256 and, on macOS, its signature.
 *
 * Installing only happens when the user asks (a button). Starting happens
 * on its own: once when Alma starts, and whenever coding work needs herdr.
 */

export const INSTALL_SH = 'https://releases.herdr.dev/core/install.sh';
export const INSTALL_PS1 = 'https://releases.herdr.dev/core/install.ps1';

/**
 * What the agents' sidebar shows when herdr isn't running: `missing` offers
 * to install Herdr Core, `stopped` to start it; `installing` and `starting`
 * are under way. `unsupported`: no Herdr Core build for this computer.
 */
export type HerdrSetupPhase = 'missing' | 'stopped' | 'installing' | 'starting' | 'unsupported';

export interface HerdrSetupState {
    phase: HerdrSetupPhase;
    /** What went wrong with the last install or start. */
    error?: string;
    /** What kind of failure `error` is (installer.ts), for the apps to word. */
    code?: InstallErrorCode;
    /** The failed run's output, for "Copy details" and a bug report. */
    log?: string;
    /** Where an install stands: downloading (with progress), installing, starting. */
    step?: InstallStep;
    /** 0..1 while the download's size is known. */
    progress?: number;
    /** The coding agents being installed or just installed (agent-setup.ts). */
    agents?: AgentInstallState[];
    /** The agents Alma can install on this computer. */
    installable?: string[];
}

/** How long a started core counts as starting while its socket comes up. */
const START_GRACE_MS = 15_000;

/**
 * `noTerminal`: run in a session of its own, with no controlling terminal. An
 * interactive login shell (`-ilc`) from an Alma started in a terminal would
 * otherwise try to take that terminal over, be stopped (SIGTTOU), and never
 * exit, leaving the sidebar on "Starting herdr…".
 */
export type Run = (
    file: string,
    args: string[],
    opts: { timeout: number; env?: NodeJS.ProcessEnv; noTerminal?: boolean }
) => Promise<{ stdout: string; stderr: string }>;

export interface CoreSetupOptions {
    platform?: NodeJS.Platform;
    arch?: string;
    home?: string;
    env?: NodeJS.ProcessEnv;
    exists?: (file: string) => boolean;
    run?: Run;
    /** Runs the official install script (installer.ts). */
    installer?: Installer;
    /** Asks for the state to be sent again. */
    onChange?: () => void;
}

/** Herdr Core's release target for this computer (its install scripts' names). */
export function coreTarget(platform: NodeJS.Platform, arch: string): string | null {
    if (!coreSupported(platform, arch)) return null;
    const os = platform === 'darwin' ? 'macos' : platform === 'win32' ? 'windows' : 'linux';
    return `${os}-${arch === 'arm64' ? 'aarch64' : 'x86_64'}`;
}

/** The size of the Herdr Core download for this computer, or null. */
async function coreDownloadSize(platform: NodeJS.Platform, arch: string): Promise<number | null> {
    const target = coreTarget(platform, arch);
    if (!target) return null;
    const m = (await fetchJson(`${CORE_RELEASES}/core/latest.json`)) as { targets?: Record<string, { url?: string }> } | null;
    const url = m?.targets?.[target]?.url;
    return typeof url === 'string' && /^https:\/\//.test(url) ? contentLength(url) : null;
}

const CORE_RELEASES = 'https://releases.herdr.dev';

const defaultRun: Run = (file, args, opts) =>
    new Promise((resolve, reject) => {
        execFile(
            file,
            args,
            {
                timeout: opts.timeout,
                env: opts.env,
                maxBuffer: 4 * 1024 * 1024,
                windowsHide: true,
                // A stopped process ignores SIGTERM until it is continued; SIGKILL ends it.
                killSignal: 'SIGKILL',
                ...(opts.noTerminal && process.platform !== 'win32' ? { detached: true } : {}),
            },
            (err, stdout, stderr) => {
                if (err) {
                    const why =
                        String(stderr || '')
                            .trim()
                            .split('\n')
                            .filter(Boolean)
                            .pop() || err.message;
                    reject(new Error(readableError(why)));
                } else resolve({ stdout: String(stdout), stderr: String(stderr) });
            }
        );
    });

/** hc reports a failure as JSON (`{"error":{"message":…}}`); the message is what the user reads. */
export function readableError(line: string): string {
    try {
        const e = (JSON.parse(line) as { error?: { message?: unknown } }).error;
        if (e && typeof e.message === 'string' && e.message) return e.message;
    } catch {
        /* not JSON */
    }
    return line;
}

/** Whether Herdr Core has a build for this computer (its install scripts' targets). */
export function coreSupported(platform: NodeJS.Platform, arch: string): boolean {
    if (platform === 'win32') return arch === 'x64';
    if (platform === 'darwin' || platform === 'linux') return arch === 'x64' || arch === 'arm64';
    return false;
}

/**
 * Where Herdr Core's binary may be, most likely first: where its install
 * script puts it, then `herdr-core` on PATH. A bare `hc` is not looked
 * for on PATH: other tools are called that too.
 */
export function coreBinaryCandidates(platform: NodeJS.Platform, home: string, env: NodeJS.ProcessEnv): string[] {
    const out: string[] = [];
    const win = platform === 'win32';
    const exe = win ? 'herdr-core.exe' : 'herdr-core';
    if (env.HC_INSTALL_DIR) out.push(path.join(env.HC_INSTALL_DIR, exe));
    if (win) {
        const local = env.LOCALAPPDATA || path.join(home, 'AppData', 'Local');
        out.push(path.win32.join(local, 'Programs', 'herdr-core', exe));
    } else {
        out.push(path.join(home, '.local', 'bin', exe));
    }
    const sep = win ? ';' : ':';
    for (const dir of (env.PATH || env.Path || '').split(sep)) {
        if (dir && (win ? path.win32 : path.posix).isAbsolute(dir)) out.push((win ? path.win32 : path.posix).join(dir, exe));
    }
    if (!win) out.push('/opt/homebrew/bin/herdr-core', '/usr/local/bin/herdr-core');
    return [...new Set(out)];
}

/**
 * Alma's environment for Herdr Core, without the folders of Alma's own
 * install on PATH. The core hands its environment to every terminal it
 * opens, and the native app puts its runtime (node.exe beside the server)
 * first on the server's PATH: an agent run through npm (Codex, pi, Gemini)
 * then ran on Alma's node, and on Windows an update stops every program
 * running from Alma's folder, so each Alma update killed those agents in
 * every Herdr terminal (Discord: sukkk).
 *
 * Nor has it the AppImage's own variables: they are about Alma's file, a
 * program started in a terminal took them for its own, and zsh runs every
 * command under the name in ARGV0.
 */
export function coreEnv(
    env: NodeJS.ProcessEnv,
    platform: NodeJS.Platform = process.platform,
    execPath: string = process.execPath
): NodeJS.ProcessEnv {
    const p = platform === 'win32' ? path.win32 : path.posix;
    if (platform === 'linux' && env.APPIMAGE) {
        env = { ...env };
        for (const key of ['APPIMAGE', 'APPDIR', 'ARGV0', 'OWD']) delete env[key];
    }
    const own: string[] = [];
    if (env.ALMA_APP_PATH && p.isAbsolute(env.ALMA_APP_PATH)) own.push(env.ALMA_APP_PATH);
    if (env.ALMA_NATIVE_BUNDLE === '1' && p.isAbsolute(execPath)) own.push(p.dirname(execPath));
    if (!own.length) return env;
    const norm = (dir: string) => {
        const n = p.normalize(dir).replace(/[\\/]+$/, '');
        return platform === 'win32' ? n.toLowerCase() : n;
    };
    const roots = own.map(norm);
    const sep = platform === 'win32' ? ';' : ':';
    const inside = (dir: string) => {
        if (!p.isAbsolute(dir)) return false;
        const d = norm(dir);
        return roots.some(r => d === r || d.startsWith(r + p.sep));
    };
    const out: NodeJS.ProcessEnv = { ...env };
    for (const key of Object.keys(out)) {
        if (key.toUpperCase() !== 'PATH' || typeof out[key] !== 'string') continue;
        out[key] = out[key]!.split(sep).filter(dir => !inside(dir)).join(sep);
    }
    return out;
}

export class HerdrCoreSetup {
    private readonly platform: NodeJS.Platform;
    private readonly arch: string;
    private readonly home: string;
    private readonly env: NodeJS.ProcessEnv;
    private readonly exists: (file: string) => boolean;
    private readonly run: Run;
    private readonly installer: Installer;
    private readonly onChange: () => void;
    private busy: 'installing' | 'starting' | null = null;
    private error: string | undefined;
    private errorCode: InstallErrorCode | undefined;
    private errorLog: string | undefined;
    private step: InstallStep | undefined;
    private progress: number | undefined;
    private pending: Promise<boolean> | null = null;
    private repairing: Promise<boolean> | null = null;
    private binaryCache: { at: number; file: string | null } | null = null;
    /** When the core last started: until herdr answers, it is still starting. */
    private startedAt = 0;
    private graceTimer: NodeJS.Timeout | null = null;

    constructor(opts: CoreSetupOptions = {}) {
        this.platform = opts.platform ?? process.platform;
        this.arch = opts.arch ?? process.arch;
        this.home = opts.home ?? os.homedir();
        this.env = opts.env ?? coreEnv(process.env, this.platform);
        this.exists = opts.exists ?? (f => fs.existsSync(f));
        this.run = opts.run ?? defaultRun;
        this.installer = opts.installer ?? runInstaller;
        this.onChange = opts.onChange ?? (() => {});
    }

    /** Herdr Core's binary, or null when it isn't installed. Looked up again after a while. */
    binary(): string | null {
        const now = Date.now();
        if (this.binaryCache && now - this.binaryCache.at < 5_000) return this.binaryCache.file;
        const file = coreBinaryCandidates(this.platform, this.home, this.env).find(f => this.exists(f)) ?? null;
        this.binaryCache = { at: now, file };
        return file;
    }

    state(): HerdrSetupState {
        const starting = !this.busy && !this.error && Date.now() - this.startedAt < START_GRACE_MS;
        const phase: HerdrSetupPhase =
            this.busy ?? (starting ? 'starting' : this.binary() ? 'stopped' : coreSupported(this.platform, this.arch) ? 'missing' : 'unsupported');
        if (this.error && !this.busy) {
            const out: HerdrSetupState = { phase, error: this.error };
            if (this.errorCode) out.code = this.errorCode;
            if (this.errorLog) out.log = this.errorLog;
            return out;
        }
        if (this.busy && this.step) {
            const out: HerdrSetupState = { phase, step: this.step };
            if (this.progress !== undefined) out.progress = Math.round(this.progress * 1000) / 1000;
            return out;
        }
        return { phase };
    }

    /** Installs Herdr Core with its own script, then starts it. */
    install(): Promise<boolean> {
        if (this.pending) return this.pending;
        if (!coreSupported(this.platform, this.arch)) {
            this.error = `Herdr Core has no build for ${this.platform} ${this.arch}`;
            this.onChange();
            return Promise.resolve(false);
        }
        return this.track('installing', async () => {
            this.step = 'download';
            this.progress = undefined;
            await this.installer(
                {
                    name: 'Herdr Core',
                    script: this.platform === 'win32' ? INSTALL_PS1 : INSTALL_SH,
                    shell: this.platform === 'win32' ? 'ps1' : 'sh',
                    env: this.env,
                    timeoutMs: 5 * 60_000,
                    size: () => coreDownloadSize(this.platform, this.arch),
                },
                p => {
                    const progress = p.progress === undefined ? undefined : Math.round(p.progress * 100) / 100;
                    if (this.step === p.step && this.progress === progress) return;
                    this.step = p.step;
                    this.progress = progress;
                    this.onChange();
                }
            );
            this.binaryCache = null;
            const bin = this.binary();
            if (!bin) throw new InstallError('the installer finished, but herdr-core is not where it said', 'failed', '');
            // The install scripts don't start the core.
            this.busy = 'starting';
            this.step = 'start';
            this.progress = undefined;
            this.onChange();
            await this.startWith(bin);
        });
    }

    /** Starts Herdr Core when it is installed; false when it isn't or didn't start. */
    start(): Promise<boolean> {
        if (this.pending) return this.pending;
        const bin = this.binary();
        if (!bin) return Promise.resolve(false);
        return this.track('starting', () => this.startWith(bin));
    }

    /** Waits for any in-flight install, start or session repair to finish. */
    async waitPending(): Promise<void> {
        while (this.repairing || this.pending) {
            await (this.repairing ?? this.pending);
        }
    }

    /**
     * macOS: restarts a running core whose launchd session is broken or
     * non-GUI; true when it did. Two cases:
     *  1. The core outlived its login session after logout/login, keeping a
     *     dead bootstrap port: `id -un` prints the bare uid, and ssh stops
     *     with "No user exists for uid 501".
     *  2. The core was started in a non-GUI session such as Background (e.g.
     *     by an incoming SSH `herdr-core connect` after boot before Alma
     *     opened): `id -un` still works, but macOS Keychain rejects secret
     *     reads with errSecInteractionNotAllowed, so Claude Code reports
     *     "Not logged in" while Terminal (Aqua) works.
     *
     * Alma's own session has to be healthy (and Aqua for the GUI check)
     * first: a restart from a dead or headless session would only land back
     * in it.
     */
    repairLostSession(): Promise<boolean> {
        if (this.platform !== 'darwin') return Promise.resolve(false);
        if (this.repairing) return this.repairing;
        if (this.pending) return Promise.resolve(false);
        const bin = this.binary();
        if (!bin) return Promise.resolve(false);
        const run = this.runRepairLostSession(bin).finally(() => {
            if (this.repairing === run) this.repairing = null;
        });
        this.repairing = run;
        return run;
    }

    private async runRepairLostSession(bin: string): Promise<boolean> {
        const bareUid = (out: string) => /^\d+$/.test(out.trim());
        let reason = '';
        try {
            const own = await this.run('/usr/bin/id', ['-un'], { timeout: 5_000, env: this.env });
            if (!own.stdout.trim() || bareUid(own.stdout)) return false;
            const core = await this.run(bin, ['exec', '/usr/bin/id -un'], { timeout: 10_000, env: this.env });
            if (bareUid(core.stdout)) {
                reason = 'Herdr Core outlived its login session (its programs cannot look the user up)';
            } else {
                const ownMgr = await this.run('/bin/launchctl', ['managername'], { timeout: 5_000, env: this.env });
                if (ownMgr.stdout.trim() !== 'Aqua') return false;
                const coreMgr = await this.run(bin, ['exec', '/bin/launchctl managername'], { timeout: 10_000, env: this.env });
                const mgr = coreMgr.stdout.trim();
                if (!mgr || mgr === 'Aqua') return false;
                reason = `Herdr Core is in a non-GUI launchd session (${mgr}, not Aqua — macOS Keychain and Claude Code auth fail there)`;
            }
        } catch {
            return false;
        }
        console.warn(`[herdr] ${reason}; restarting it`);
        if (this.pending) return this.pending;
        return this.track('starting', () => this.startWith(bin, 'restart'));
    }

    private track(phase: 'installing' | 'starting', work: () => Promise<void>): Promise<boolean> {
        this.busy = phase;
        this.error = undefined;
        this.errorCode = undefined;
        this.errorLog = undefined;
        this.step = phase === 'starting' ? 'start' : 'download';
        this.progress = undefined;
        this.onChange();
        this.pending = work().then(
            () => {
                // Started: the socket takes a moment to answer.
                this.startedAt = Date.now();
                if (this.graceTimer) clearTimeout(this.graceTimer);
                this.graceTimer = setTimeout(() => this.onChange(), START_GRACE_MS);
                this.graceTimer.unref?.();
                return true;
            },
            (err: unknown) => {
                this.error = err instanceof Error ? err.message : String(err);
                this.errorCode = err instanceof InstallError ? err.code : phase === 'starting' ? 'failed' : undefined;
                this.errorLog = err instanceof InstallError && err.log ? err.log : undefined;
                console.warn(`[herdr] Herdr Core ${phase === 'installing' ? 'install' : 'start'} failed:`, this.error);
                return false;
            }
        );
        return this.pending.finally(() => {
            this.busy = null;
            this.pending = null;
            this.step = undefined;
            this.progress = undefined;
            this.onChange();
        });
    }

    /**
     * `herdr-core server start`, from the login shell on macOS and Linux: the
     * core hands its environment to every terminal it opens, and Alma's own
     * (opened from the Dock) has no PATH to the user's claude or codex.
     */
    private async startWith(bin: string, verb: 'start' | 'restart' = 'start'): Promise<void> {
        if (this.platform === 'win32') {
            await this.run(bin, ['server', verb], { timeout: 30_000, env: this.env });
            return;
        }
        const shell = this.env.SHELL && path.isAbsolute(this.env.SHELL) ? this.env.SHELL : '/bin/zsh';
        const quoted = `'${bin.replace(/'/g, `'\\''`)}'`;
        try {
            await this.run(shell, ['-ilc', `exec ${quoted} server ${verb}`], { timeout: 30_000, env: this.env, noTerminal: true });
        } catch (err) {
            // A login shell that fails (a broken rc file, no such shell) shouldn't keep herdr down.
            await this.run(bin, ['server', verb], { timeout: 30_000, env: this.env }).catch(() => {
                throw err;
            });
        }
    }
}
