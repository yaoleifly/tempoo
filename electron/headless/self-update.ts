/**
 * A standalone alma-server keeps itself up to date (Discord: tangcuyu: "can
 * the server not update itself, nor be checked from the phone?").
 *
 * The Linux package's launcher (bin/alma-server, alma-server-launcher.sh)
 * runs the newest valid copy of the server on the machine — its own, or one
 * this updater put in <data dir>/server/versions/<version>/ — and starts it
 * again when the server exits with RELAUNCH_EXIT_CODE. It tells the server
 * where the versions go (ALMA_SERVER_VERSIONS) and which copy runs
 * (ALMA_SERVER_HOME); without them (the desktop app's sidecar, a dev run)
 * there is no updater and /api/update/* answer as before.
 *
 *   - Every 30 minutes (the first a minute after start) it asks GitHub for the
 *     latest yetone/alma-releases release (not a draft or a prerelease, a
 *     vX.Y.Z tag) and takes alma-server-X.Y.Z-linux-<arch>.tar.gz.
 *   - It downloads it next to the versions, checks its size and the sha256
 *     GitHub publishes for it, unpacks it, runs its `--version`, and moves it
 *     into versions/<X.Y.Z> in one rename: a half-unpacked copy is never
 *     there for the launcher to pick.
 *   - Then, with nobody to click Restart, it restarts into it once nothing
 *     would be cut off: no reply running (a scheduled task runs as one), no
 *     scheduled task due within two minutes, no herdr agent at work — the
 *     conditions of the desktop's automatic restart (99a701513).
 *   - A version that ran for HEALTHY_AFTER_MS is marked good (.ok). One that
 *     exits with an error before that is marked bad by the launcher
 *     (<version>.bad), which starts the previous one; the updater never takes
 *     a bad version again.
 *
 * ALMA_AUTO_UPDATE: unset or 1 = all of the above; `download` = check and
 * download, install when asked (the phone, `alma update install`) or at the
 * next start; 0 = no background checks (asking still works). Unset, the
 * settings' general.updateSchedule 'manual' is 0 and
 * general.autoRestartUpdates false is `download`.
 *
 * GET /api/update/status answers the native app's AppInfo shape
 * ({name, version, autoUpdateSupported, autoUpdateStatus}), so the phone's
 * "Alma on the Computer" rows and `alma update` work unchanged.
 */

import { execFile } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';

export const RELAUNCH_EXIT_CODE = 75;
export const CHECK_EVERY_MS = 30 * 60_000;
export const FIRST_CHECK_MS = 60_000;
export const INSTALL_TICK_MS = 15_000;
export const CRON_MARGIN_MS = 2 * 60_000;
export const HEALTHY_AFTER_MS = 30_000;
export const DEFAULT_RELEASES_URL = 'https://api.github.com/repos/yetone/alma-releases/releases/latest';
/**
 * The same object from where the packages themselves are. GitHub answers 60
 * requests an hour from one address, and servers behind a shared one were
 * told HTTP 403 (Discord: Zhu_Low_Key).
 */
export const RELEASE_FEED_URL = 'https://updates.alma.now/latest-server.json';
const FEED_WAIT_MS = 10_000;

export type AutoMode = 'install' | 'download' | 'off';

/** What ALMA_AUTO_UPDATE (env) and the settings' general section ask for. */
export function autoModeOf(env: string | undefined, general?: Record<string, unknown> | null): AutoMode {
    const e = (env ?? '').trim().toLowerCase();
    if (['0', 'off', 'false', 'no', 'manual'].includes(e)) return 'off';
    if (e === 'download') return 'download';
    if (['1', 'on', 'true', 'yes', 'install'].includes(e)) return 'install';
    if (general?.updateSchedule === 'manual') return 'off';
    if (general?.autoRestartUpdates === false) return 'download';
    return 'install';
}

/** X.Y.Z (a leading v allowed) as numbers; null for anything else. */
export function parseVersion(v: unknown): [number, number, number] | null {
    if (typeof v !== 'string') return null;
    const m = /^v?(\d+)\.(\d+)\.(\d+)$/.exec(v.trim());
    return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : null;
}

/** <0, 0, >0 as a is older, the same, newer than b; null when either isn't X.Y.Z. */
export function compareVersions(a: unknown, b: unknown): number | null {
    const x = parseVersion(a);
    const y = parseVersion(b);
    if (!x || !y) return null;
    for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] - y[i];
    return 0;
}

export interface ServerAsset {
    version: string;
    name: string;
    url: string;
    size: number;
    /** Hex, when the release says (GitHub's asset digest). */
    sha256?: string;
}

/**
 * The server tarball for arch in a GitHub release object; null when the
 * release is a draft, a prerelease, not a vX.Y.Z tag, or has no such asset
 * (yet: a release is published before every asset is up).
 */
export function pickServerAsset(release: unknown, arch: string): ServerAsset | null {
    if (!release || typeof release !== 'object') return null;
    const r = release as { tag_name?: unknown; draft?: unknown; prerelease?: unknown; assets?: unknown };
    if (r.draft === true || r.prerelease === true) return null;
    if (typeof r.tag_name !== 'string' || !r.tag_name.startsWith('v')) return null;
    const v = parseVersion(r.tag_name);
    if (!v) return null;
    const version = v.join('.');
    const name = `alma-server-${version}-linux-${arch}.tar.gz`;
    const asset = (Array.isArray(r.assets) ? r.assets : []).find(a => a && typeof a === 'object' && (a as { name?: unknown }).name === name) as
        | { browser_download_url?: unknown; size?: unknown; digest?: unknown; state?: unknown }
        | undefined;
    if (!asset || typeof asset.browser_download_url !== 'string') return null;
    if (asset.state !== undefined && asset.state !== 'uploaded') return null;
    if (typeof asset.size !== 'number' || !(asset.size > 0)) return null;
    const out: ServerAsset = { version, name, url: asset.browser_download_url, size: asset.size };
    if (typeof asset.digest === 'string') {
        const m = /^sha256:([0-9a-f]{64})$/i.exec(asset.digest);
        if (m) out.sha256 = m[1].toLowerCase();
    }
    return out;
}

// ---- what an automatic restart would cut off ----

export interface Busy {
    /** Replies running, scheduled tasks' included. */
    generating: number;
    /** A scheduled task due within CRON_MARGIN_MS. */
    cronSoon: boolean;
    /** herdr agents at work on this machine. */
    herdrWorking: number;
}

/** Whether an automatic restart may go now; why not otherwise. */
export function canInstall(b: Busy): { ok: boolean; why?: string } {
    if (b.generating > 0) return { ok: false, why: 'a reply is running' };
    if (b.cronSoon) return { ok: false, why: 'a scheduled task is due' };
    if (b.herdrWorking > 0) return { ok: false, why: 'an agent is working' };
    return { ok: true };
}

/** Whether an enabled job runs within margin of now (either side: one just due may be starting). */
export function cronDueSoon(jobs: { enabled?: boolean; nextRunAt?: string | null }[], now: number, margin = CRON_MARGIN_MS): boolean {
    return jobs.some(j => {
        if (j.enabled === false || !j.nextRunAt) return false;
        const t = Date.parse(j.nextRunAt);
        return Number.isFinite(t) && t - now > -margin && t - now < margin;
    });
}

/** herdr panes whose agent is at work in a snapshot. */
export function workingPanes(snapshot: unknown): number {
    const panes = (snapshot as { panes?: unknown } | null)?.panes;
    if (!Array.isArray(panes)) return 0;
    return panes.filter(p => (p as { agent_status?: unknown })?.agent_status === 'working').length;
}

// ---- the updater ----

export type UpdateStatus = 'idle' | 'checking' | 'update-available' | 'update-not-available' | 'downloading' | 'update-downloaded' | 'error';

interface State {
    status: UpdateStatus;
    version?: string;
    detail?: string;
    transferred?: number;
    total?: number;
    bytesPerSecond?: number;
    checkedAt?: number;
}

export interface SelfUpdaterOptions {
    /** The version running. */
    current: string;
    /** x64 or arm64. */
    arch: string;
    /** Where versions go (<data dir>/server/versions). */
    versionsDir: string;
    /** The root of the copy running (the launcher's ALMA_SERVER_HOME). */
    home?: string;
    /** The launcher script supervising this process (default: parentLauncher); cleanup keeps its copy. */
    launcher?: () => string | null;
    mode: () => AutoMode;
    /** The latest release object (GitHub's shape); injected in tests. */
    latestRelease: (signal: AbortSignal) => Promise<unknown>;
    fetchImpl?: typeof fetch;
    busy: () => Busy | Promise<Busy>;
    /** Ends the process with RELAUNCH_EXIT_CODE. */
    relaunch: () => void;
    /** Paused while another updater (the native app's) answers. */
    paused?: () => boolean;
    /** Unpacks tarball into dir (default: tar -xzf). */
    extract?: (tarball: string, dir: string) => Promise<void>;
    /** Proves an unpacked copy runs; rejects otherwise (default: its --version). */
    probe?: (root: string, version: string) => Promise<void>;
    /** Bytes free where versions go (default: statfs). */
    freeBytes?: (dir: string) => number | null;
    log?: (message: string) => void;
    now?: () => number;
}

export interface ManualUpdateResult {
    status: string;
    version?: string;
    message?: string;
}

const run = (file: string, args: string[], timeout: number) =>
    new Promise<string>((resolve, reject) => {
        execFile(file, args, { timeout, maxBuffer: 1024 * 1024, env: probeEnv() }, (error, stdout, stderr) => {
            if (error) reject(new Error(`${path.basename(file)} ${args[0] ?? ''}: ${String(stderr || error.message).trim().slice(0, 500)}`));
            else resolve(stdout);
        });
    });

/**
 * The script this process's parent, the launcher, was started as, links
 * followed: "/bin/sh <script> <args>" is its process. null when the parent
 * runs no script.
 */
export function parentLauncher(proc = '/proc', pid = process.ppid): string | null {
    const dir = path.join(proc, String(pid));
    try {
        const arg = fs.readFileSync(path.join(dir, 'cmdline'), 'utf8').split('\0')[1];
        if (!arg || arg.startsWith('-')) return null;
        let p = path.isAbsolute(arg) ? arg : path.join(fs.readlinkSync(path.join(dir, 'cwd')), arg);
        for (let i = 0; i < 16; i++) {
            // not realpath: the file may be gone
            let to: string;
            try {
                to = fs.readlinkSync(p);
            } catch {
                break;
            }
            p = path.resolve(path.dirname(p), to);
        }
        return p;
    } catch {
        return null;
    }
}

/** p is launcherCopy's link, to a copy that is there. */
function linked(p: string): boolean {
    try {
        return fs.lstatSync(p).isSymbolicLink() && fs.existsSync(path.join(p, 'bin', 'alma-server'));
    } catch {
        return false;
    }
}

/** The environment a probe runs in: none of this server's own wiring. */
function probeEnv(): NodeJS.ProcessEnv {
    const env = { ...process.env };
    for (const k of ['ALMA_STDIN_WATCHDOG', 'ALMA_LISTEN_PORT', 'ALMA_SERVER_HOME', 'ALMA_SERVER_VERSIONS', 'ALMA_SERVER_SUPERVISED']) delete env[k];
    return env;
}

async function defaultExtract(tarball: string, dir: string): Promise<void> {
    await run('tar', ['-xzf', tarball, '-C', dir], 10 * 60_000);
}

async function defaultProbe(root: string, version: string): Promise<void> {
    const out = await run(path.join(root, 'runtime', 'node'), [path.join(root, 'lib', 'server.mjs'), '--version'], 60_000);
    if (out.trim() !== version) throw new Error(`the new server says it is ${JSON.stringify(out.trim().slice(0, 40))}, not ${version}`);
}

function defaultFreeBytes(dir: string): number | null {
    try {
        const s = fs.statfsSync(dir);
        return Number(s.bavail) * Number(s.bsize);
    } catch {
        return null;
    }
}

/** The files a copy of the server needs, relative to its root. */
const REQUIRED = ['VERSION', 'bin/alma-server', 'runtime/node', 'lib/server.mjs'];

/** Whether dir holds a complete copy of version. */
export function isInstalledCopy(dir: string, version: string): boolean {
    try {
        if (REQUIRED.some(f => !fs.statSync(path.join(dir, f)).isFile())) return false;
        return fs.readFileSync(path.join(dir, 'VERSION'), 'utf8').trim() === version;
    } catch {
        return false;
    }
}

export class SelfUpdater {
    private state: State = { status: 'idle' };
    private pending: ServerAsset | null = null;
    private checking: Promise<ManualUpdateResult> | null = null;
    private downloading: Promise<{ success: boolean; error?: string }> | null = null;
    private relaunching = false;
    private waitWhy: string | undefined;
    private timers: ReturnType<typeof setTimeout>[] = [];
    private ticking = false;
    private readonly o: Required<Pick<SelfUpdaterOptions, 'extract' | 'probe' | 'freeBytes' | 'log' | 'now' | 'launcher'>> & SelfUpdaterOptions;

    constructor(options: SelfUpdaterOptions) {
        this.o = {
            extract: defaultExtract,
            probe: defaultProbe,
            freeBytes: defaultFreeBytes,
            log: m => console.log(`[self-update] ${m}`),
            now: Date.now,
            launcher: () => parentLauncher(),
            ...options,
        };
    }

    /** The AppInfo /api/update/status answers. */
    appInfo(): Record<string, unknown> {
        const s = this.state;
        const status: Record<string, unknown> = { status: s.status };
        if (s.version) status.version = s.version;
        if (s.detail && s.status !== 'idle') status.detail = s.detail;
        if (s.status === 'downloading') {
            status.transferred = s.transferred ?? 0;
            status.total = s.total ?? 0;
            status.bytesPerSecond = s.bytesPerSecond ?? 0;
            if (s.total) status.percent = ((s.transferred ?? 0) * 100) / s.total;
        }
        if (s.checkedAt) status.checkedAt = s.checkedAt;
        const mode = this.o.mode();
        return {
            name: 'Alma',
            version: this.o.current,
            platform: process.platform,
            arch: process.arch,
            autoUpdateSupported: true,
            autoUpdateStatus: status,
            autoDownload: mode !== 'off',
            autoInstall: mode === 'install',
        };
    }

    /** The background checks, the automatic install and the good mark. */
    start(): void {
        const every = (ms: number, fn: () => void) => {
            const t = setInterval(fn, ms);
            t.unref?.();
            this.timers.push(t);
        };
        const once = (ms: number, fn: () => void) => {
            const t = setTimeout(fn, ms);
            t.unref?.();
            this.timers.push(t);
        };
        once(HEALTHY_AFTER_MS, () => {
            this.markHealthy();
            this.cleanup();
        });
        once(FIRST_CHECK_MS, () => void this.backgroundCheck());
        every(CHECK_EVERY_MS, () => void this.backgroundCheck());
        every(INSTALL_TICK_MS, () => void this.tick());
    }

    stop(): void {
        for (const t of this.timers) clearTimeout(t);
        this.timers = [];
    }

    async backgroundCheck(): Promise<void> {
        if (this.o.mode() === 'off' || this.o.paused?.()) return;
        const r = await this.check();
        if (r.status === 'error') this.o.log(`check failed: ${r.message}`);
    }

    /** checkForUpdatesManually: what the latest release is, and its download started when the mode allows. */
    check(): Promise<ManualUpdateResult> {
        if (this.downloading) return Promise.resolve({ status: 'update-available', version: this.state.version });
        if (this.state.status === 'update-downloaded') return Promise.resolve({ status: 'update-downloaded', version: this.state.version });
        this.checking ??= this.checkNow().finally(() => {
            this.checking = null;
        });
        return this.checking;
    }

    private async checkNow(): Promise<ManualUpdateResult> {
        const before = this.state;
        this.state = { status: 'checking', checkedAt: before.checkedAt };
        let release: unknown;
        try {
            release = await this.o.latestRelease(AbortSignal.timeout(60_000));
        } catch (error) {
            const message = error instanceof Error ? error.message : String(error);
            this.state = { status: 'error', detail: message, checkedAt: this.o.now() };
            return { status: 'error', message };
        }
        const checkedAt = this.o.now();
        const asset = pickServerAsset(release, this.o.arch);
        const cmp = asset ? compareVersions(asset.version, this.o.current) : null;
        if (!asset || cmp === null || cmp <= 0) {
            this.pending = null;
            this.state = { status: 'update-not-available', checkedAt };
            return { status: 'update-not-available' };
        }
        if (fs.existsSync(this.badMarker(asset.version))) {
            this.pending = null;
            const detail = `Alma ${asset.version} did not start on this machine; staying on ${this.o.current}.`;
            this.state = { status: 'update-not-available', detail, checkedAt };
            return { status: 'update-not-available', message: detail };
        }
        if (isInstalledCopy(this.versionDir(asset.version), asset.version)) {
            this.pending = null;
            this.state = { status: 'update-downloaded', version: asset.version, checkedAt };
            return { status: 'update-downloaded', version: asset.version };
        }
        this.pending = asset;
        this.state = { status: 'update-available', version: asset.version, checkedAt };
        if (this.o.mode() !== 'off') void this.download();
        return { status: 'update-available', version: asset.version };
    }

    /** downloadUpdate: answers once the new version is in place (or failed). */
    download(): Promise<{ success: boolean; error?: string }> {
        if (this.state.status === 'update-downloaded') return Promise.resolve({ success: true });
        if (this.downloading) return this.downloading;
        const asset = this.pending;
        if (!asset) return Promise.resolve({ success: false, error: 'No update available. Check for updates first.' });
        this.downloading = this.downloadNow(asset).finally(() => {
            this.downloading = null;
        });
        return this.downloading;
    }

    private async downloadNow(asset: ServerAsset): Promise<{ success: boolean; error?: string }> {
        const checkedAt = this.state.checkedAt;
        this.state = { status: 'downloading', version: asset.version, transferred: 0, total: asset.size, bytesPerSecond: 0, checkedAt };
        const stamp = `${asset.version}-${process.pid}-${this.o.now()}`;
        const tarball = path.join(this.o.versionsDir, `.download-${stamp}.tar.gz`);
        const unpack = path.join(this.o.versionsDir, `.tmp-${stamp}`);
        try {
            fs.mkdirSync(this.o.versionsDir, { recursive: true });
            const free = this.o.freeBytes(this.o.versionsDir);
            // The tarball, and the copy it unpacks to (about three times its size).
            if (free !== null && free < asset.size * 5) {
                throw new Error(`Not enough disk space in ${this.o.versionsDir} (${Math.round(free / 1e6)} MB free, about ${Math.round((asset.size * 5) / 1e6)} MB needed).`);
            }
            await this.fetchTo(asset, tarball);
            fs.mkdirSync(unpack);
            await this.o.extract(tarball, unpack);
            fs.rmSync(tarball, { force: true });
            const top = path.join(unpack, `alma-server-${asset.version}-linux-${this.o.arch}`);
            if (!isInstalledCopy(top, asset.version)) throw new Error(`${asset.name} does not hold a complete alma-server ${asset.version}.`);
            await this.o.probe(top, asset.version);
            const dest = this.versionDir(asset.version);
            fs.rmSync(dest, { recursive: true, force: true });
            fs.renameSync(top, dest);
            this.pending = null;
            this.state = { status: 'update-downloaded', version: asset.version, checkedAt };
            this.o.log(`Alma ${asset.version} is ready in ${dest}`);
            return { success: true };
        } catch (error) {
            const message = error instanceof Error ? error.message : String(error);
            this.o.log(`download of ${asset.version} failed: ${message}`);
            this.state = { status: 'error', version: asset.version, detail: message, checkedAt };
            return { success: false, error: message };
        } finally {
            fs.rmSync(tarball, { force: true });
            fs.rmSync(unpack, { recursive: true, force: true });
        }
    }

    private async fetchTo(asset: ServerAsset, file: string): Promise<void> {
        const fetchImpl = this.o.fetchImpl ?? fetch;
        const res = await fetchImpl(asset.url, { redirect: 'follow', signal: AbortSignal.timeout(60 * 60_000) });
        if (!res.ok || !res.body) throw new Error(`Download failed: HTTP ${res.status}`);
        const hash = createHash('sha256');
        const out = fs.createWriteStream(file);
        const started = this.o.now();
        let got = 0;
        try {
            const reader = res.body.getReader();
            for (;;) {
                const { done, value } = await reader.read();
                if (done) break;
                got += value.byteLength;
                if (got > asset.size) throw new Error(`Download is larger than the ${asset.size} bytes the release lists.`);
                hash.update(value);
                if (!out.write(value)) await new Promise<void>(resolve => out.once('drain', resolve));
                const secs = Math.max((this.o.now() - started) / 1000, 0.001);
                this.state = { ...this.state, transferred: got, bytesPerSecond: Math.round(got / secs) };
            }
        } finally {
            await new Promise<void>((resolve, reject) => out.end((err?: Error | null) => (err ? reject(err) : resolve())));
        }
        if (got !== asset.size) throw new Error(`Download is ${got} bytes, the release lists ${asset.size}.`);
        const sum = hash.digest('hex');
        if (asset.sha256 && sum !== asset.sha256) throw new Error(`Download's sha256 is ${sum}, the release lists ${asset.sha256}.`);
    }

    /** quitAndInstall: restarts into the downloaded version now (the phone or `alma update install` asked). */
    install(): { status: 'installing' | 'not-ready' } {
        if (this.state.status !== 'update-downloaded') return { status: 'not-ready' };
        this.relaunchInto(this.state.version, 'asked');
        return { status: 'installing' };
    }

    /** The automatic install: once a version is downloaded and nothing would be cut off. */
    async tick(): Promise<void> {
        if (this.ticking || this.relaunching || this.state.status !== 'update-downloaded') return;
        if (this.o.mode() !== 'install' || this.o.paused?.()) return;
        this.ticking = true;
        try {
            const verdict = canInstall(await this.o.busy());
            if (!verdict.ok) {
                if (verdict.why !== this.waitWhy) this.o.log(`restart into ${this.state.version} waits: ${verdict.why}`);
                this.waitWhy = verdict.why;
                return;
            }
            if (this.state.status === 'update-downloaded') this.relaunchInto(this.state.version, 'automatic, nothing running');
        } catch (error) {
            this.o.log(`could not tell whether anything is running: ${error instanceof Error ? error.message : String(error)}`);
        } finally {
            this.ticking = false;
        }
    }

    private relaunchInto(version: string | undefined, why: string): void {
        if (this.relaunching) return;
        this.relaunching = true;
        this.o.log(`restarting into ${version} (${why})`);
        // The answer to the request that asked goes out first.
        const t = setTimeout(() => this.o.relaunch(), 500);
        t.unref?.();
    }

    private versionDir(version: string): string {
        return path.join(this.o.versionsDir, version);
    }

    private badMarker(version: string): string {
        return path.join(this.o.versionsDir, `${version}.bad`);
    }

    /** The running copy, when it is one of the downloaded versions. */
    private runningCopy(): string | null {
        const home = this.o.home;
        if (!home) return null;
        const rel = path.relative(path.resolve(this.o.versionsDir), path.resolve(home));
        return rel && !rel.startsWith('..') && !path.isAbsolute(rel) && !rel.includes(path.sep) ? path.resolve(home) : null;
    }

    /** This version started and stayed up: the launcher won't take it for a bad one. */
    markHealthy(): void {
        const copy = this.runningCopy();
        if (!copy) return;
        try {
            fs.writeFileSync(path.join(copy, '.ok'), `${new Date(this.o.now()).toISOString()}\n`);
        } catch (error) {
            this.o.log(`could not mark ${copy} good: ${error instanceof Error ? error.message : String(error)}`);
        }
    }

    /**
     * The downloaded copy the launcher runs from; null when it runs from
     * elsewhere (the package). A service may start one of those: the server
     * then runs a newer version, but the service's next start needs that file
     * (systemd fails with 203/EXEC without it). An older cleanup removed it;
     * its place then gets a link to the copy running.
     */
    private launcherCopy(): string | null {
        const script = this.o.launcher();
        if (!script) return null;
        const versions = path.resolve(this.o.versionsDir);
        try {
            const root = path.dirname(path.dirname(fs.realpathSync(script)));
            return path.dirname(root) === fs.realpathSync(versions) ? path.join(versions, path.basename(root)) : null;
        } catch {
            // gone
        }
        const root = path.dirname(path.dirname(script));
        const name = path.basename(root);
        const running = this.runningCopy();
        if (!running || running === root || !parseVersion(name) || script !== path.join(versions, name, 'bin', 'alma-server')) return null;
        try {
            if (fs.lstatSync(root, { throwIfNoEntry: false })?.isSymbolicLink()) fs.unlinkSync(root);
            fs.symlinkSync(path.basename(running), root);
            this.o.log(`the service starts ${script}, which was gone; linked it to ${path.basename(running)}`);
        } catch (error) {
            this.o.log(`could not link ${root}: ${error instanceof Error ? error.message : String(error)}`);
        }
        return null;
    }

    /**
     * Drops what no launch would take: versions older than the one running
     * (the launcher falls back to the running one, or to the package's own),
     * bad ones, and the leftovers of an interrupted download. The launcher's
     * own copy stays.
     */
    cleanup(): void {
        let names: string[];
        try {
            names = fs.readdirSync(this.o.versionsDir);
        } catch {
            return;
        }
        const running = this.runningCopy();
        const launcher = this.launcherCopy();
        for (const name of names) {
            const full = path.join(this.o.versionsDir, name);
            if (full === running || full === launcher || linked(full)) continue;
            const leftover = (name.startsWith('.download-') || name.startsWith('.tmp-')) && !this.downloading;
            const cmp = compareVersions(name, this.o.current);
            const stale = cmp !== null && (cmp < 0 || fs.existsSync(this.badMarker(name)));
            if (!leftover && !stale) continue;
            try {
                fs.rmSync(full, { recursive: true, force: true });
            } catch (error) {
                this.o.log(`could not remove ${full}: ${error instanceof Error ? error.message : String(error)}`);
            }
        }
    }
}

/** url's release when the server was given one, else the feed's, and GitHub's while the feed has none to say. */
export function latestRelease(url = process.env.ALMA_SERVER_UPDATE_URL, fetchImpl: typeof fetch = fetch) {
    if (url) return releaseFetcher(url, fetchImpl);
    const feed = releaseFetcher(RELEASE_FEED_URL, fetchImpl);
    const github = releaseFetcher(DEFAULT_RELEASES_URL, fetchImpl);
    return async (signal: AbortSignal): Promise<unknown> => {
        const release = await feed(AbortSignal.any([signal, AbortSignal.timeout(FEED_WAIT_MS)])).catch(() => null);
        return release ?? github(signal);
    };
}

/** GitHub's latest release (or url's object of the same shape). */
export function releaseFetcher(url = DEFAULT_RELEASES_URL, fetchImpl: typeof fetch = fetch) {
    return async (signal: AbortSignal): Promise<unknown> => {
        const res = await fetchImpl(url, {
            headers: { Accept: 'application/vnd.github+json', 'User-Agent': 'alma-server' },
            signal,
        });
        if (res.status === 404) return null; // no release yet
        if (!res.ok && res.headers?.get('x-ratelimit-remaining') === '0') {
            throw new Error(`Update check failed: too many requests to GitHub from this network, try again in an hour (HTTP ${res.status})`);
        }
        if (!res.ok) throw new Error(`Update check failed: HTTP ${res.status}`);
        return res.json();
    };
}

// ---- the process's updater ----

let relaunchHandler: (() => void) | null = null;

/** How the process ends for a relaunch (server-entry.ts: its shutdown, with RELAUNCH_EXIT_CODE). */
export function setRelaunchHandler(fn: (() => void) | null): void {
    relaunchHandler = fn;
}

function relaunchProcess(): void {
    if (relaunchHandler) relaunchHandler();
    else process.exit(RELAUNCH_EXIT_CODE);
}

/**
 * The launcher's wiring, read once and taken out of the environment so the
 * shells and agents this server starts don't inherit it.
 */
const launch = (() => {
    const versionsDir = process.env.ALMA_SERVER_VERSIONS;
    const home = process.env.ALMA_SERVER_HOME;
    delete process.env.ALMA_SERVER_VERSIONS;
    delete process.env.ALMA_SERVER_HOME;
    return { versionsDir, home };
})();

let instance: SelfUpdater | null = null;

/** The updater, when this process was started by the package's launcher on Linux. */
export function selfUpdater(): SelfUpdater | null {
    return instance;
}

export function startSelfUpdater(options: {
    current: string;
    general: () => Record<string, unknown> | null;
    busy: () => Busy | Promise<Busy>;
    paused: () => boolean;
}): SelfUpdater | null {
    if (instance) return instance;
    const arch = process.arch === 'x64' || process.arch === 'arm64' ? process.arch : null;
    if (!launch.versionsDir || process.platform !== 'linux' || !arch || !parseVersion(options.current)) return null;
    instance = new SelfUpdater({
        current: options.current,
        arch,
        versionsDir: launch.versionsDir,
        home: launch.home,
        mode: () => autoModeOf(process.env.ALMA_AUTO_UPDATE, options.general()),
        latestRelease: latestRelease(),
        busy: options.busy,
        paused: options.paused,
        relaunch: relaunchProcess,
    });
    instance.start();
    console.log(`[self-update] on (${autoModeOf(process.env.ALMA_AUTO_UPDATE, options.general())}); versions in ${launch.versionsDir}`);
    return instance;
}
