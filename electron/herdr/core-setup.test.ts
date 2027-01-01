import path from 'path';
import { describe, expect, it, vi } from 'vitest';
import { coreBinaryCandidates, coreEnv, coreSupported, coreTarget, HerdrCoreSetup, INSTALL_PS1, INSTALL_SH, readableError, type Run } from './core-setup';
import { InstallError, type Installer } from './installer';

const HOME = '/Users/u';
const BIN = path.join(HOME, '.local', 'bin', 'herdr-core');

function setup(opts: { files?: string[]; run?: Run; platform?: NodeJS.Platform; arch?: string; env?: NodeJS.ProcessEnv } = {}) {
    const files = new Set(opts.files ?? []);
    const onChange = vi.fn();
    const run = vi.fn(opts.run ?? (async () => ({ stdout: '', stderr: '' })));
    const s = new HerdrCoreSetup({
        platform: opts.platform ?? 'darwin',
        arch: opts.arch ?? 'arm64',
        home: HOME,
        env: opts.env ?? { SHELL: '/bin/zsh', PATH: '/usr/bin:/bin' },
        exists: f => files.has(f),
        run,
        onChange,
    });
    return { s, run, onChange, files };
}

describe('Herdr Core setup', () => {
    it('knows which computers Herdr Core has builds for', () => {
        expect(coreSupported('darwin', 'arm64')).toBe(true);
        expect(coreSupported('linux', 'x64')).toBe(true);
        expect(coreSupported('win32', 'x64')).toBe(true);
        expect(coreSupported('win32', 'arm64')).toBe(false);
        expect(coreSupported('freebsd', 'x64')).toBe(false);
    });

    it('looks where the install scripts put it, then for herdr-core on PATH, never for a bare hc', () => {
        const unix = coreBinaryCandidates('darwin', HOME, { PATH: '/usr/bin:relative' });
        expect(unix[0]).toBe(BIN);
        expect(unix).toContain('/usr/bin/herdr-core');
        expect(unix.some(f => f.endsWith('/hc') || f.includes('relative'))).toBe(false);
        const win = coreBinaryCandidates('win32', 'C:\\Users\\u', { LOCALAPPDATA: 'C:\\Users\\u\\AppData\\Local', Path: 'C:\\bin' });
        expect(win[0]).toBe('C:\\Users\\u\\AppData\\Local\\Programs\\herdr-core\\herdr-core.exe');
        expect(win).toContain('C:\\bin\\herdr-core.exe');
    });

    it("reads hc's JSON failure as its message", () => {
        expect(readableError('{"error":{"kind":"usage","message":"the socket path is too long"}}')).toBe('the socket path is too long');
        expect(readableError('curl: (6) Could not resolve host')).toBe('curl: (6) Could not resolve host');
    });

    it('says missing, stopped or unsupported', () => {
        expect(setup().s.state()).toEqual({ phase: 'missing' });
        expect(setup({ files: [BIN] }).s.state()).toEqual({ phase: 'stopped' });
        expect(setup({ platform: 'win32', arch: 'arm64' }).s.state()).toEqual({ phase: 'unsupported' });
    });

    it('starts the core from the login shell, so its terminals get the PATH to claude and codex', async () => {
        const { s, run } = setup({ files: [BIN] });
        expect(await s.start()).toBe(true);
        expect(run).toHaveBeenCalledTimes(1);
        expect(run.mock.calls[0][0]).toBe('/bin/zsh');
        expect(run.mock.calls[0][1]).toEqual(['-ilc', `exec '${BIN}' server start`]);
        expect(run.mock.calls[0][2]).toMatchObject({ noTerminal: true });
    });

    it('starts the core directly when the login shell fails', async () => {
        const { s, run } = setup({
            files: [BIN],
            run: async file => {
                if (file === '/bin/zsh') throw new Error('zshrc: bad');
                return { stdout: '', stderr: '' };
            },
        });
        expect(await s.start()).toBe(true);
        expect(run.mock.calls[1][0]).toBe(BIN);
        expect(run.mock.calls[1][1]).toEqual(['server', 'start']);
    });

    it("doesn't start what isn't installed", async () => {
        const { s, run } = setup();
        expect(await s.start()).toBe(false);
        expect(run).not.toHaveBeenCalled();
    });

    it('keeps a failed start for the sidebar, and forgets it on the next try', async () => {
        let fail = true;
        const { s } = setup({
            files: [BIN],
            run: async () => {
                if (fail) throw new Error('no core for you');
                return { stdout: '', stderr: '' };
            },
        });
        expect(await s.start()).toBe(false);
        expect(s.state()).toEqual({ phase: 'stopped', error: 'no core for you', code: 'failed' });
        fail = false;
        expect(await s.start()).toBe(true);
        expect(s.state()).toEqual({ phase: 'starting' });
    });

    it('counts a started core as starting while its socket comes up, then says it again', async () => {
        vi.useFakeTimers();
        try {
            const { s, onChange } = setup({ files: [BIN] });
            expect(await s.start()).toBe(true);
            expect(s.state().phase).toBe('starting');
            onChange.mockClear();
            await vi.advanceTimersByTimeAsync(15_000);
            expect(onChange).toHaveBeenCalled();
            expect(s.state().phase).toBe('stopped');
        } finally {
            vi.useRealTimers();
        }
    });

    it('installs with the official script, then starts the core, saying where it is at each step', async () => {
        const steps: string[] = [];
        const holder: { s?: HerdrCoreSetup } = {};
        const files = new Set<string>();
        const run = vi.fn<Run>(async () => ({ stdout: '', stderr: '' }));
        const installer = vi.fn<Installer>(async (_spec, onProgress) => {
            onProgress({ step: 'download', progress: 0.5 });
            onProgress({ step: 'install', progress: 1 });
            files.add(BIN);
            return { log: '' };
        });
        holder.s = new HerdrCoreSetup({
            platform: 'linux',
            arch: 'x64',
            home: HOME,
            env: { SHELL: '/bin/bash' },
            exists: f => files.has(f),
            run,
            installer,
            onChange: () => {
                const st = holder.s!.state();
                steps.push(`${st.phase}${st.step ? ':' + st.step : ''}${st.progress !== undefined ? ':' + st.progress : ''}`);
            },
        });
        expect(await holder.s.install()).toBe(true);
        expect(installer.mock.calls[0][0]).toMatchObject({ script: INSTALL_SH, shell: 'sh' });
        expect(run.mock.calls[0][0]).toBe('/bin/bash');
        expect(steps).toEqual(['installing:download', 'installing:download:0.5', 'installing:install:1', 'starting:start', 'starting']);
    });

    it('installs on Windows with the PowerShell script', async () => {
        const local = 'C:\\Users\\u\\AppData\\Local';
        const exe = `${local}\\Programs\\herdr-core\\herdr-core.exe`;
        const files = new Set<string>();
        const run = vi.fn<Run>(async () => ({ stdout: '', stderr: '' }));
        const installer = vi.fn<Installer>(async () => {
            files.add(exe);
            return { log: '' };
        });
        const s = new HerdrCoreSetup({ platform: 'win32', arch: 'x64', home: 'C:\\Users\\u', env: { LOCALAPPDATA: local }, exists: f => files.has(f), run, installer });
        expect(await s.install()).toBe(true);
        expect(installer.mock.calls[0][0]).toMatchObject({ script: INSTALL_PS1, shell: 'ps1' });
        expect(run.mock.calls[0]).toEqual([exe, ['server', 'start'], expect.anything()]);
    });

    it('runs one install at a time', async () => {
        let finish: () => void = () => {};
        const files = new Set<string>();
        const installer = vi.fn<Installer>(
            () =>
                new Promise(resolve => {
                    finish = () => {
                        files.add(BIN);
                        resolve({ log: '' });
                    };
                })
        );
        const s = new HerdrCoreSetup({ platform: 'darwin', arch: 'arm64', home: HOME, env: { SHELL: '/bin/zsh' }, exists: f => files.has(f), run: async () => ({ stdout: '', stderr: '' }), installer });
        const a = s.install();
        const b = s.install();
        expect(s.state()).toEqual({ phase: 'installing', step: 'download' });
        finish();
        expect(await a).toBe(true);
        expect(await b).toBe(true);
        expect(installer).toHaveBeenCalledTimes(1);
    });

    it('reports a failed install with what kind of failure it was and the whole output', async () => {
        const installer = vi.fn<Installer>(async () => {
            throw new InstallError('cannot reach releases.herdr.dev: ENOTFOUND', 'network', '$ curl -fsSL …\ncannot reach releases.herdr.dev: ENOTFOUND');
        });
        const s = new HerdrCoreSetup({ platform: 'darwin', arch: 'arm64', home: HOME, env: {}, exists: () => false, run: async () => ({ stdout: '', stderr: '' }), installer });
        expect(await s.install()).toBe(false);
        expect(s.state()).toEqual({
            phase: 'missing',
            error: 'cannot reach releases.herdr.dev: ENOTFOUND',
            code: 'network',
            log: '$ curl -fsSL …\ncannot reach releases.herdr.dev: ENOTFOUND',
        });
    });

    it('names its release target the way the install scripts do', () => {
        expect(coreTarget('darwin', 'arm64')).toBe('macos-aarch64');
        expect(coreTarget('linux', 'x64')).toBe('linux-x86_64');
        expect(coreTarget('win32', 'x64')).toBe('windows-x86_64');
        expect(coreTarget('win32', 'arm64')).toBeNull();
    });

    describe('a core that outlived its login session or runs in a non-GUI launchd session', () => {
        // `id -un` and `launchctl managername` from Alma and inside the core (hc exec), then the restart.
        const lookups =
            (ownUser: string, coreUser: string, ownMgr = 'Aqua\n', coreMgr = 'Aqua\n'): Run =>
            async (file, args) => {
                if (file === '/usr/bin/id') return { stdout: ownUser, stderr: '' };
                if (file === '/bin/launchctl') return { stdout: ownMgr, stderr: '' };
                if (args[0] === 'exec') {
                    return { stdout: args[1]?.includes('launchctl') ? coreMgr : coreUser, stderr: '' };
                }
                return { stdout: '', stderr: '' };
            };

        it('restarts it from the login shell when its programs see a bare uid (ssh: No user exists for uid 501)', async () => {
            const { s, run } = setup({ files: [BIN], run: lookups('u\n', '501\n') });
            expect(await s.repairLostSession()).toBe(true);
            expect(run.mock.calls[1]).toEqual([BIN, ['exec', '/usr/bin/id -un'], expect.anything()]);
            expect(run.mock.calls[2][0]).toBe('/bin/zsh');
            expect(run.mock.calls[2][1]).toEqual(['-ilc', `exec '${BIN}' server restart`]);
        });

        it('restarts a Background (SSH-started) core when Alma runs in Aqua so Keychain / Claude Code auth works', async () => {
            const { s, run } = setup({ files: [BIN], run: lookups('u\n', 'u\n', 'Aqua\n', 'Background\n') });
            expect(await s.repairLostSession()).toBe(true);
            expect(run.mock.calls[2]).toEqual(['/bin/launchctl', ['managername'], expect.anything()]);
            expect(run.mock.calls[3]).toEqual([BIN, ['exec', '/bin/launchctl managername'], expect.anything()]);
            expect(run.mock.calls[4][0]).toBe('/bin/zsh');
            expect(run.mock.calls[4][1]).toEqual(['-ilc', `exec '${BIN}' server restart`]);
        });

        it('leaves a healthy Aqua core alone', async () => {
            const { s, run } = setup({ files: [BIN], run: lookups('u\n', 'u\n', 'Aqua\n', 'Aqua\n') });
            expect(await s.repairLostSession()).toBe(false);
            expect(run).toHaveBeenCalledTimes(4);
        });

        it('leaves a Background core alone when Alma itself is not in Aqua (headless / SSH)', async () => {
            const { s, run } = setup({ files: [BIN], run: lookups('u\n', 'u\n', 'Background\n', 'Background\n') });
            expect(await s.repairLostSession()).toBe(false);
            expect(run).toHaveBeenCalledTimes(3);
        });

        it("doesn't restart from an Alma that lost its session too: the new core would land in the same one", async () => {
            const { s, run } = setup({ files: [BIN], run: lookups('501\n', '501\n') });
            expect(await s.repairLostSession()).toBe(false);
            expect(run).toHaveBeenCalledTimes(1);
        });

        it('only checks on macOS, and not when probes fail', async () => {
            expect(await setup({ files: [BIN], platform: 'linux', run: lookups('u', '501') }).s.repairLostSession()).toBe(false);
            const failingId = setup({
                files: [BIN],
                run: async file => {
                    if (file === '/usr/bin/id') return { stdout: 'u', stderr: '' };
                    throw new Error('no core');
                },
            });
            expect(await failingId.s.repairLostSession()).toBe(false);
            expect(failingId.run).toHaveBeenCalledTimes(2);

            const failingMgr = setup({
                files: [BIN],
                run: async (file, args) => {
                    if (file === '/usr/bin/id') return { stdout: 'u', stderr: '' };
                    if (file === '/bin/launchctl') return { stdout: 'Aqua', stderr: '' };
                    if (args[0] === 'exec' && args[1]?.includes('id -un')) return { stdout: 'u', stderr: '' };
                    throw new Error('exec failed');
                },
            });
            expect(await failingMgr.s.repairLostSession()).toBe(false);
            expect(failingMgr.run).toHaveBeenCalledTimes(4);
        });

        it('deduplicates concurrent repairs and waitPending blocks until the restart finishes', async () => {
            const started = Promise.withResolvers<void>();
            const release = Promise.withResolvers<void>();
            let restarts = 0;
            const { s } = setup({
                files: [BIN],
                run: async (file, args) => {
                    if (file === '/usr/bin/id') return { stdout: 'u\n', stderr: '' };
                    if (file === '/bin/launchctl') return { stdout: 'Aqua\n', stderr: '' };
                    if (args[0] === 'exec') return { stdout: args[1]?.includes('launchctl') ? 'Background\n' : 'u\n', stderr: '' };
                    restarts++;
                    started.resolve();
                    await release.promise;
                    return { stdout: '', stderr: '' };
                },
            });
            const p1 = s.repairLostSession();
            await started.promise;
            const p2 = s.repairLostSession();
            let waited = false;
            const wp = s.waitPending().then(() => {
                waited = true;
            });
            await Promise.resolve();
            expect(waited).toBe(false);
            release.resolve();
            expect(await p1).toBe(true);
            expect(await p2).toBe(true);
            await wp;
            expect(waited).toBe(true);
            expect(restarts).toBe(1);
        });
    });
});

describe('coreEnv', () => {
    it("keeps Alma's own install off the PATH Herdr Core gives its terminals (Windows, an update would stop their agents)", () => {
        const app = 'C:\\Users\\u\\AppData\\Local\\Programs\\Alma';
        const env = {
            ALMA_APP_PATH: app,
            ALMA_NATIVE_BUNDLE: '1',
            Path: `${app}\\runtime;C:\\Program Files\\nodejs\\;c:\\users\\u\\appdata\\local\\programs\\alma\\RESOURCES\\bin;C:\\Users\\u\\AppData\\Roaming\\npm;C:\\Users\\u\\AppData\\Local\\Programs\\Alma2`,
            HOME: 'x',
        };
        const out = coreEnv(env, 'win32', `${app}\\runtime\\alma-server.exe`);
        expect(out.Path).toBe('C:\\Program Files\\nodejs\\;C:\\Users\\u\\AppData\\Roaming\\npm;C:\\Users\\u\\AppData\\Local\\Programs\\Alma2');
        expect(out.HOME).toBe('x');
        expect(env.Path.startsWith(app)).toBe(true);
    });

    it('drops the bundled runtime on macOS too, and leaves a dev server alone', () => {
        const env = { ALMA_NATIVE_BUNDLE: '1', PATH: '/Applications/Alma.app/Contents/Resources/runtime:/opt/homebrew/bin:/usr/bin' };
        expect(coreEnv(env, 'darwin', '/Applications/Alma.app/Contents/Resources/runtime/alma-server').PATH).toBe('/opt/homebrew/bin:/usr/bin');
        const dev = { PATH: '/usr/local/bin:/usr/bin' };
        expect(coreEnv(dev, 'darwin', '/usr/local/bin/node')).toBe(dev);
    });

    it("keeps an AppImage's own variables out of Herdr Core's terminals", () => {
        const env = { APPIMAGE: '/a/Alma.AppImage', APPDIR: '/tmp/.mount_Alma', ARGV0: './Alma.AppImage', OWD: '/a', PATH: '/usr/bin' } as unknown as NodeJS.ProcessEnv;
        expect(coreEnv(env, 'linux', '/x/alma-server')).toEqual({ PATH: '/usr/bin' });
        expect(env.APPIMAGE).toBe('/a/Alma.AppImage');
        expect(coreEnv({ ARGV0: 'mine' } as unknown as NodeJS.ProcessEnv, 'linux', '/x/alma-server')).toEqual({ ARGV0: 'mine' });
    });

    it('starts the core on Windows without the runtime on its PATH', async () => {
        const exe = 'C:\\Users\\u\\AppData\\Local\\Programs\\herdr-core\\herdr-core.exe';
        const app = 'C:\\Alma';
        const run = vi.fn<Run>(async () => ({ stdout: '', stderr: '' }));
        const s = new HerdrCoreSetup({
            platform: 'win32',
            arch: 'x64',
            home: 'C:\\Users\\u',
            env: coreEnv({ ALMA_APP_PATH: app, PATH: `${app}\\runtime;C:\\Windows`, LOCALAPPDATA: 'C:\\Users\\u\\AppData\\Local' }, 'win32', 'C:\\elsewhere\\node.exe'),
            exists: f => f === exe,
            run,
            onChange: () => {},
        });
        expect(await s.start()).toBe(true);
        const started = run.mock.calls.find(c => (c as unknown[])[0] === exe && ((c as unknown[])[1] as string[]).join(' ') === 'server start') as unknown[] | undefined;
        expect(started).toBeTruthy();
        expect((started![2] as { env: NodeJS.ProcessEnv }).env.PATH).toBe('C:\\Windows');
    });
});
