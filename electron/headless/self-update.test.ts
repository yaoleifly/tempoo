import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
    autoModeOf,
    canInstall,
    compareVersions,
    cronDueSoon,
    isInstalledCopy,
    latestRelease,
    parentLauncher,
    parseVersion,
    pickServerAsset,
    SelfUpdater,
    workingPanes,
    type AutoMode,
    type Busy,
    type SelfUpdaterOptions,
} from './self-update';

const idle: Busy = { generating: 0, cronSoon: false, herdrWorking: 0 };

function release(version: string, extra: Record<string, unknown> = {}, assetExtra: Record<string, unknown> = {}) {
    return {
        tag_name: `v${version}`,
        draft: false,
        prerelease: false,
        assets: ['x64', 'arm64'].map(arch => ({
            name: `alma-server-${version}-linux-${arch}.tar.gz`,
            browser_download_url: `https://example.invalid/alma-server-${version}-linux-${arch}.tar.gz`,
            size: 1234,
            state: 'uploaded',
            digest: `sha256:${'ab'.repeat(32)}`,
            ...assetExtra,
        })),
        ...extra,
    };
}

describe('versions', () => {
    it('parses X.Y.Z with or without a v', () => {
        expect(parseVersion('0.4.1212')).toEqual([0, 4, 1212]);
        expect(parseVersion('v1.2.3')).toEqual([1, 2, 3]);
        for (const bad of ['1.2', '1.2.3-beta', 'android-v5.01', '', undefined, 7]) expect(parseVersion(bad)).toBeNull();
    });

    it('compares numerically, not as text', () => {
        expect(compareVersions('0.4.1212', '0.4.999')).toBeGreaterThan(0);
        expect(compareVersions('0.4.10', '0.5.0')).toBeLessThan(0);
        expect(compareVersions('v1.0.0', '1.0.0')).toBe(0);
        expect(compareVersions('1.0.0', '0.0.0-dev')).toBeNull();
    });
});

describe('pickServerAsset', () => {
    it("takes this arch's tarball and GitHub's sha256", () => {
        expect(pickServerAsset(release('0.4.1300'), 'arm64')).toEqual({
            version: '0.4.1300',
            name: 'alma-server-0.4.1300-linux-arm64.tar.gz',
            url: 'https://example.invalid/alma-server-0.4.1300-linux-arm64.tar.gz',
            size: 1234,
            sha256: 'ab'.repeat(32),
        });
    });

    it('goes without a sha256 when the release has none', () => {
        expect(pickServerAsset(release('0.4.1300', {}, { digest: null }), 'x64')?.sha256).toBeUndefined();
    });

    it('skips drafts, prereleases, other tags, and assets not up yet', () => {
        expect(pickServerAsset(release('0.4.1300', { draft: true }), 'x64')).toBeNull();
        expect(pickServerAsset(release('0.4.1300', { prerelease: true }), 'x64')).toBeNull();
        expect(pickServerAsset({ ...release('0.4.1300'), tag_name: 'android-v5.01' }, 'x64')).toBeNull();
        expect(pickServerAsset(release('0.4.1300', {}, { state: 'starter' }), 'x64')).toBeNull();
        expect(pickServerAsset(release('0.4.1300', {}, { size: 0 }), 'x64')).toBeNull();
        expect(pickServerAsset({ ...release('0.4.1300'), assets: [] }, 'x64')).toBeNull();
        expect(pickServerAsset(release('0.4.1300'), 'ia32')).toBeNull();
        expect(pickServerAsset(null, 'x64')).toBeNull();
    });
});

describe('auto mode', () => {
    it('reads ALMA_AUTO_UPDATE first', () => {
        expect(autoModeOf('0', null)).toBe('off');
        expect(autoModeOf('off', null)).toBe('off');
        expect(autoModeOf('download', null)).toBe('download');
        expect(autoModeOf('1', { updateSchedule: 'manual' })).toBe('install');
    });

    it('falls back to the settings, and installs by default', () => {
        expect(autoModeOf(undefined, null)).toBe('install');
        expect(autoModeOf('', {})).toBe('install');
        expect(autoModeOf(undefined, { updateSchedule: 'manual' })).toBe('off');
        expect(autoModeOf(undefined, { autoRestartUpdates: false })).toBe('download');
        // The desktop's own default leaves autoRestartUpdates unset.
        expect(autoModeOf(undefined, { updateSchedule: 'daily' })).toBe('install');
    });
});

describe('idle gating', () => {
    it('waits for replies, a due scheduled task and herdr agents', () => {
        expect(canInstall(idle)).toEqual({ ok: true });
        expect(canInstall({ ...idle, generating: 1 }).ok).toBe(false);
        expect(canInstall({ ...idle, cronSoon: true }).ok).toBe(false);
        expect(canInstall({ ...idle, herdrWorking: 2 }).ok).toBe(false);
    });

    it('takes a task due within two minutes for one due soon', () => {
        const now = Date.parse('2026-11-27T10:00:00Z');
        const at = (s: number) => new Date(now + s * 1000).toISOString();
        expect(cronDueSoon([{ enabled: true, nextRunAt: at(90) }], now)).toBe(true);
        expect(cronDueSoon([{ enabled: true, nextRunAt: at(-30) }], now)).toBe(true);
        expect(cronDueSoon([{ enabled: true, nextRunAt: at(300) }], now)).toBe(false);
        expect(cronDueSoon([{ enabled: false, nextRunAt: at(10) }], now)).toBe(false);
        expect(cronDueSoon([{ enabled: true, nextRunAt: null }], now)).toBe(false);
    });

    it('counts working herdr panes', () => {
        expect(workingPanes({ panes: [{ agent_status: 'working' }, { agent_status: 'idle' }, { agent_status: 'working' }] })).toBe(2);
        expect(workingPanes(null)).toBe(0);
    });
});

// ---- the updater, against a fake release and a real tarball ----

let tmp: string;
beforeEach(() => {
    tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-self-update-'));
});
afterEach(() => {
    fs.rmSync(tmp, { recursive: true, force: true });
});

/** A package tree for version (what build-server-package.ts stages). */
function stagePackage(root: string, version: string): void {
    for (const f of ['bin/alma-server', 'runtime/node', 'lib/server.mjs']) {
        fs.mkdirSync(path.dirname(path.join(root, f)), { recursive: true });
        fs.writeFileSync(path.join(root, f), '#!/bin/sh\n', { mode: 0o755 });
    }
    fs.writeFileSync(path.join(root, 'VERSION'), `${version}\n`);
}

function tarball(version: string, arch = 'x64'): Buffer {
    const stage = path.join(tmp, 'stage');
    const top = `alma-server-${version}-linux-${arch}`;
    stagePackage(path.join(stage, top), version);
    const file = path.join(tmp, `${top}.tar.gz`);
    execFileSync('tar', ['-czf', file, '-C', stage, top]);
    fs.rmSync(stage, { recursive: true });
    return fs.readFileSync(file);
}

function serve(body: Buffer): typeof fetch {
    return (async () => new Response(new Uint8Array(body))) as unknown as typeof fetch;
}

function updater({ latest, mode, ...over }: Omit<Partial<SelfUpdaterOptions>, 'mode'> & { latest?: unknown; mode?: AutoMode } = {}) {
    const logs: string[] = [];
    let relaunched = 0;
    const versionsDir = path.join(tmp, 'data', 'server', 'versions');
    const u = new SelfUpdater({
        current: '0.4.1200',
        arch: 'x64',
        versionsDir,
        mode: () => mode ?? 'install',
        latestRelease: async () => latest ?? null,
        busy: () => idle,
        relaunch: () => {
            relaunched++;
        },
        probe: async () => {},
        freeBytes: () => null,
        log: m => logs.push(m),
        ...over,
    });
    return { u, logs, versionsDir, relaunched: () => relaunched };
}

const wait = (ms: number) => new Promise(resolve => setTimeout(resolve, ms));

describe('SelfUpdater', () => {
    it('answers the AppInfo shape the phone and `alma update` read', () => {
        const { u } = updater({ mode: 'download' });
        expect(u.appInfo()).toMatchObject({
            name: 'Alma',
            version: '0.4.1200',
            autoUpdateSupported: true,
            autoUpdateStatus: { status: 'idle' },
            autoDownload: true,
            autoInstall: false,
        });
    });

    it('says up to date when the latest is not newer', async () => {
        const { u } = updater({ latest: release('0.4.1200') });
        expect(await u.check()).toEqual({ status: 'update-not-available' });
        expect(u.appInfo().autoUpdateStatus).toMatchObject({ status: 'update-not-available', checkedAt: expect.any(Number) });
    });

    it('reports a failed check as an error with its message', async () => {
        const { u } = updater({
            latestRelease: async () => {
                throw new Error('HTTP 403');
            },
        });
        expect(await u.check()).toEqual({ status: 'error', message: 'HTTP 403' });
        expect(u.appInfo().autoUpdateStatus).toMatchObject({ status: 'error', detail: 'HTTP 403' });
    });

    it('downloads, verifies and unpacks a newer version into versions/<v>', async () => {
        const body = tarball('0.4.1300');
        const sha = createHash('sha256').update(body).digest('hex');
        const latest = release('0.4.1300', {}, { size: body.length, digest: `sha256:${sha}` });
        const { u, versionsDir } = updater({ latest, fetchImpl: serve(body), mode: 'off' });
        expect(await u.check()).toEqual({ status: 'update-available', version: '0.4.1300' });
        // Mode off: nothing downloads on its own.
        expect(u.appInfo().autoUpdateStatus).toMatchObject({ status: 'update-available', version: '0.4.1300' });
        expect(await u.download()).toEqual({ success: true });
        expect(isInstalledCopy(path.join(versionsDir, '0.4.1300'), '0.4.1300')).toBe(true);
        expect(fs.readdirSync(versionsDir)).toEqual(['0.4.1300']);
        expect(u.appInfo().autoUpdateStatus).toMatchObject({ status: 'update-downloaded', version: '0.4.1300' });
        // Asking again doesn't download it again.
        expect(await u.check()).toEqual({ status: 'update-downloaded', version: '0.4.1300' });
    });

    it('a check starts the download unless auto-update is off', async () => {
        const body = tarball('0.4.1300');
        const latest = release('0.4.1300', {}, { size: body.length, digest: null });
        const { u, versionsDir } = updater({ latest, fetchImpl: serve(body), mode: 'download' });
        await u.check();
        await u.download(); // joins the one the check started
        expect(isInstalledCopy(path.join(versionsDir, '0.4.1300'), '0.4.1300')).toBe(true);
    });

    it('refuses a download whose sha256 or size is not the release', async () => {
        const body = tarball('0.4.1300');
        for (const assetExtra of [{ size: body.length }, { size: body.length + 1, digest: null }]) {
            const { u, versionsDir } = updater({ latest: release('0.4.1300', {}, assetExtra), fetchImpl: serve(body), mode: 'off' });
            await u.check();
            const r = await u.download();
            expect(r.success).toBe(false);
            expect(u.appInfo().autoUpdateStatus).toMatchObject({ status: 'error' });
            expect(fs.existsSync(path.join(versionsDir, '0.4.1300'))).toBe(false);
            expect(fs.readdirSync(versionsDir)).toEqual([]);
        }
    });

    it('refuses a tarball that is not a whole server, or one that does not run', async () => {
        const body = tarball('0.4.1301'); // a different version inside
        const { u, versionsDir } = updater({ latest: release('0.4.1300', {}, { size: body.length, digest: null }), fetchImpl: serve(body), mode: 'off' });
        await u.check();
        expect((await u.download()).success).toBe(false);
        expect(fs.readdirSync(versionsDir)).toEqual([]);

        const good = tarball('0.4.1300');
        const broken = updater({
            latest: release('0.4.1300', {}, { size: good.length, digest: null }),
            fetchImpl: serve(good),
            mode: 'off',
            probe: async () => {
                throw new Error('exec format error');
            },
        });
        await broken.u.check();
        expect(await broken.u.download()).toEqual({ success: false, error: 'exec format error' });
        expect(fs.readdirSync(broken.versionsDir)).toEqual([]);
    });

    it('never takes a version the launcher marked bad', async () => {
        const { u, versionsDir } = updater({ latest: release('0.4.1300') });
        fs.mkdirSync(versionsDir, { recursive: true });
        fs.writeFileSync(path.join(versionsDir, '0.4.1300.bad'), 'exit 1\n');
        const r = await u.check();
        expect(r.status).toBe('update-not-available');
        expect(r.message).toContain('0.4.1300');
    });

    it('installs when asked, and not before a version is downloaded', async () => {
        const { u, versionsDir, relaunched } = updater({ latest: release('0.4.1300'), mode: 'off' });
        expect(u.install()).toEqual({ status: 'not-ready' });
        stagePackage(path.join(versionsDir, '0.4.1300'), '0.4.1300');
        expect(await u.check()).toEqual({ status: 'update-downloaded', version: '0.4.1300' });
        expect(u.install()).toEqual({ status: 'installing' });
        await wait(700);
        expect(relaunched()).toBe(1);
    });

    it('installs on its own only when idle, and only in install mode', async () => {
        let busy: Busy = { ...idle, generating: 1 };
        const { u, versionsDir, relaunched, logs } = updater({ latest: release('0.4.1300'), busy: () => busy });
        stagePackage(path.join(versionsDir, '0.4.1300'), '0.4.1300');
        await u.check();
        await u.tick();
        await u.tick();
        expect(logs.filter(l => l.includes('waits: a reply is running'))).toHaveLength(1);
        busy = { ...idle, herdrWorking: 1 };
        await u.tick();
        expect(logs.some(l => l.includes('waits: an agent is working'))).toBe(true);
        await wait(700);
        expect(relaunched()).toBe(0);
        busy = idle;
        await u.tick();
        await wait(700);
        expect(relaunched()).toBe(1);

        const dl = updater({ latest: release('0.4.1300'), mode: 'download' });
        stagePackage(path.join(dl.versionsDir, '0.4.1300'), '0.4.1300');
        await dl.u.check();
        await dl.u.tick();
        await wait(700);
        expect(dl.relaunched()).toBe(0);
    });

    it('does not check in the background when off or while the native app answers', async () => {
        let calls = 0;
        const latestRelease = async () => {
            calls++;
            return release('0.4.1300');
        };
        await updater({ latestRelease, mode: 'off' }).u.backgroundCheck();
        await updater({ latestRelease, paused: () => true }).u.backgroundCheck();
        expect(calls).toBe(0);
    });

    it('marks the running version good, and drops older, bad and half-done copies', () => {
        const versionsDir = path.join(tmp, 'data', 'server', 'versions');
        const home = path.join(versionsDir, '0.4.1200');
        const { u } = updater({ home });
        for (const v of ['0.4.1100', '0.4.1200', '0.4.1300', '0.4.1400']) stagePackage(path.join(versionsDir, v), v);
        fs.writeFileSync(path.join(versionsDir, '0.4.1400.bad'), '');
        fs.mkdirSync(path.join(versionsDir, '.tmp-0.4.1300-1-2'));
        fs.writeFileSync(path.join(versionsDir, '.download-0.4.1300-1-2.tar.gz'), '');
        u.markHealthy();
        u.cleanup();
        expect(fs.existsSync(path.join(home, '.ok'))).toBe(true);
        // The bad mark stays: the updater must not fetch that version again.
        expect(fs.readdirSync(versionsDir).sort()).toEqual(['0.4.1200', '0.4.1300', '0.4.1400.bad']);
    });

    it("keeps the copy the launcher runs from: a service's next start needs that file", () => {
        const versionsDir = path.join(tmp, 'data', 'server', 'versions');
        const started = path.join(versionsDir, '0.4.1100', 'bin', 'alma-server');
        const bin = path.join(tmp, 'alma-server');
        fs.symlinkSync(started, bin);
        for (const launcher of [started, bin]) {
            for (const v of ['0.4.1000', '0.4.1100', '0.4.1200']) stagePackage(path.join(versionsDir, v), v);
            updater({ home: path.join(versionsDir, '0.4.1200'), launcher: () => launcher }).u.cleanup();
            expect(fs.readdirSync(versionsDir).sort()).toEqual(['0.4.1100', '0.4.1200']);
        }
    });

    it('links a launcher copy an older version removed to the one running', () => {
        const versionsDir = path.join(tmp, 'data', 'server', 'versions');
        const started = path.join(versionsDir, '0.4.1100', 'bin', 'alma-server');
        stagePackage(path.join(versionsDir, '0.4.1200'), '0.4.1200');
        const first = updater({ home: path.join(versionsDir, '0.4.1200'), launcher: () => started });
        first.u.cleanup();
        expect(first.logs.join()).toContain('linked it to 0.4.1200');
        expect(fs.readlinkSync(path.join(versionsDir, '0.4.1100'))).toBe('0.4.1200');
        expect(fs.existsSync(started)).toBe(true);
        // The next version leaves the link and the copy it leads to.
        stagePackage(path.join(versionsDir, '0.4.1300'), '0.4.1300');
        const next = updater({ current: '0.4.1300', home: path.join(versionsDir, '0.4.1300'), launcher: () => started });
        next.u.cleanup();
        expect(next.logs).toEqual([]);
        expect(fs.readdirSync(versionsDir).sort()).toEqual(['0.4.1100', '0.4.1200', '0.4.1300']);
        // A link that leads nowhere is made again.
        fs.rmSync(path.join(versionsDir, '0.4.1200'), { recursive: true });
        next.u.cleanup();
        expect(fs.readlinkSync(path.join(versionsDir, '0.4.1100'))).toBe('0.4.1300');
        // A package that is gone is not ours to put back.
        updater({ home: path.join(versionsDir, '0.4.1200'), launcher: () => path.join(tmp, 'opt', 'bin', 'alma-server') }).u.cleanup();
        expect(fs.existsSync(path.join(tmp, 'opt'))).toBe(false);
    });

    it('reads which script started the launcher', () => {
        const proc = path.join(tmp, 'proc');
        const pid = (n: number, args: string[]) => {
            fs.mkdirSync(path.join(proc, String(n)), { recursive: true });
            fs.writeFileSync(path.join(proc, String(n), 'cmdline'), args.map(a => `${a}\0`).join(''));
            fs.symlinkSync(tmp, path.join(proc, String(n), 'cwd'));
        };
        fs.mkdirSync(path.join(tmp, 'bin'));
        fs.symlinkSync('../gone/bin/alma-server', path.join(tmp, 'bin', 'alma-server'));
        pid(1, ['/bin/sh', path.join(tmp, 'x', 'bin', 'alma-server'), 'serve']);
        pid(2, ['/bin/sh', 'bin/alma-server']);
        pid(3, ['/usr/lib/systemd/systemd', '--user']);
        pid(4, ['/sbin/init']);
        expect([1, 2, 3, 4, 5].map(n => parentLauncher(proc, n))).toEqual([path.join(tmp, 'x', 'bin', 'alma-server'), path.join(tmp, 'gone', 'bin', 'alma-server'), null, null, null]);
    });

    it("leaves the package's own copy unmarked", () => {
        const pkg = path.join(tmp, 'opt', 'alma-server');
        stagePackage(pkg, '0.4.1200');
        updater({ home: pkg }).u.markHealthy();
        expect(fs.existsSync(path.join(pkg, '.ok'))).toBe(false);
    });
});

describe('latestRelease', () => {
    const feed = 'updates.alma.now';
    const github = 'api.github.com';
    const none = new AbortController().signal;
    const via = (answers: Record<string, () => Response>) => {
        const asked: string[] = [];
        const fetchImpl = (async (url: string) => {
            const host = new URL(url).host;
            asked.push(host);
            if (!answers[host]) throw new TypeError('fetch failed');
            return answers[host]();
        }) as unknown as typeof fetch;
        return { asked, fetchImpl };
    };
    const says = (tag: string) => () => Response.json({ tag_name: tag });

    it('asks the feed first, and GitHub only while the feed can not say', async () => {
        const a = via({ [feed]: says('v2.0.0'), [github]: says('v1.0.0') });
        expect(await latestRelease('', a.fetchImpl)(none)).toEqual({ tag_name: 'v2.0.0' });
        expect(a.asked).toEqual([feed]);
        for (const answer of [() => new Response('not found', { status: 404 }), () => new Response('<html>')]) {
            const b = via({ [feed]: answer, [github]: says('v1.0.0') });
            expect(await latestRelease('', b.fetchImpl)(none)).toEqual({ tag_name: 'v1.0.0' });
            expect(b.asked).toEqual([feed, github]);
        }
    });

    it("names GitHub's hourly limit", async () => {
        const limit = () => new Response('{}', { status: 403, headers: { 'X-RateLimit-Remaining': '0' } });
        await expect(latestRelease('', via({ [github]: limit }).fetchImpl)(none)).rejects.toThrow('too many requests to GitHub from this network');
        const plain = () => new Response('{}', { status: 403 });
        await expect(latestRelease('', via({ [github]: plain }).fetchImpl)(none)).rejects.toThrow('Update check failed: HTTP 403');
    });

    it('asks only the address it was given', async () => {
        const a = via({ 'mirror.invalid': says('v3.0.0') });
        expect(await latestRelease('https://mirror.invalid/x', a.fetchImpl)(none)).toEqual({ tag_name: 'v3.0.0' });
        expect(a.asked).toEqual(['mirror.invalid']);
    });
});
