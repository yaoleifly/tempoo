import fs from 'fs';
import net from 'net';
import os from 'os';
import path from 'path';
import { spawn } from 'child_process';
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import { ipcPath } from './client';
import { findPiTranscript } from './transcript';
import { HerdrCoreClient, decodeFrames, encodeFrame, herdrCoreSocketCandidates } from './core-client';
import { coreAgentOf, coreSnapshot, mergeSnapshots, type CoreTerminal, type HerdrAppLayout } from './core-snapshot';
import {
    HerdrCoreSource,
    claudeArg,
    isClaudeCommand,
    isCoreCall,
    parseEtime,
    parsePs,
    parseWindowsProcesses,
    rawKeys,
    appCursorKeys,
    seenTerminals,
    windowsArgv,
    type ProcessInfo,
} from './core-source';

const home = os.homedir();

describe('herdr-core sockets', () => {
    it('looks where hc does, then in the default session', () => {
        const none = () => undefined;
        const pipes = () => [];
        expect(herdrCoreSocketCandidates([{} as NodeJS.ProcessEnv], 'linux', pipes, none)).toEqual([
            path.join(home, '.local', 'state', 'herdr-core', 'default', 'default.sock'),
        ]);
        // Started without XDG_RUNTIME_DIR, Core still listens in systemd's folder.
        const run = () => '/run/user/7';
        expect(herdrCoreSocketCandidates([{} as NodeJS.ProcessEnv], 'linux', pipes, run)[1]).toBe('/run/user/7/herdr-core/default.sock');
        expect(herdrCoreSocketCandidates([{ XDG_RUNTIME_DIR: '/r' } as unknown as NodeJS.ProcessEnv], 'linux', pipes, run)[1]).toBe('/r/herdr-core/default.sock');
        expect(herdrCoreSocketCandidates([{} as NodeJS.ProcessEnv], 'darwin', pipes, run)).toHaveLength(1);
        expect(
            herdrCoreSocketCandidates([{ HC_SOCKET: '/s.sock' }, { XDG_STATE_HOME: '/st', HC_SESSION: 'work' }] as unknown as NodeJS.ProcessEnv[], 'linux', pipes, none)
        ).toEqual([
            '/s.sock',
            path.join('/st', 'herdr-core', 'work', 'work.sock'),
            path.join('/st', 'herdr-core', 'work.sock'),
            path.join(home, '.local', 'state', 'herdr-core', 'default', 'default.sock'),
        ]);
    });

    it("finds hc's socket right in the runtime dir, as hc lays it out on Linux", () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-hc-'));
        try {
            fs.mkdirSync(path.join(dir, 'herdr-core'), { recursive: true });
            fs.writeFileSync(path.join(dir, 'herdr-core', 'default.sock'), '');
            fs.writeFileSync(path.join(dir, 'herdr-core', 'mine.sock'), '');
            fs.writeFileSync(path.join(dir, 'herdr-core', 'mine.holder.ab12.sock'), '');
            const found = herdrCoreSocketCandidates([{ XDG_RUNTIME_DIR: dir } as unknown as NodeJS.ProcessEnv], 'linux');
            expect(found[1]).toBe(path.join(dir, 'herdr-core', 'default.sock'));
            expect(found).toContain(path.join(dir, 'herdr-core', 'mine.sock'));
            expect(found.some(f => f.includes('.holder.'))).toBe(false);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('finds a session it has no name for, and a socket set in config.toml', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-hc-'));
        try {
            fs.mkdirSync(path.join(dir, 'state', 'herdr-core', 'herdr-app'), { recursive: true });
            fs.writeFileSync(path.join(dir, 'state', 'herdr-core', 'herdr-app', 'herdr-app.sock'), '');
            fs.mkdirSync(path.join(dir, 'config', 'herdr-core'), { recursive: true });
            fs.writeFileSync(path.join(dir, 'config', 'herdr-core', 'config.toml'), 'history_mb = 64\nsocket = "/tmp/hc.sock"\n');
            const env = { XDG_STATE_HOME: path.join(dir, 'state'), XDG_CONFIG_HOME: path.join(dir, 'config') } as unknown as NodeJS.ProcessEnv;
            const found = herdrCoreSocketCandidates([env], 'linux');
            expect(found[0]).toBe('/tmp/hc.sock');
            expect(found).toContain(path.join(dir, 'state', 'herdr-core', 'herdr-app', 'herdr-app.sock'));
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('looks for named pipes on Windows, the holder pipes aside', () => {
        const pipes = ['herdr-core-yeton-default.sock', 'herdr-core-yeton-herdr-app.sock', 'herdr-core-yeton-herdr-app.holder.14470ba1.sock', 'other.sock'];
        const env = { USERNAME: 'yeton', HC_SESSION: 'almatest' } as unknown as NodeJS.ProcessEnv;
        expect(herdrCoreSocketCandidates([env], 'win32', () => pipes)).toEqual([
            '\\\\.\\pipe\\herdr-core-yeton-almatest.sock',
            '\\\\.\\pipe\\herdr-core-yeton-default.sock',
            '\\\\.\\pipe\\herdr-core-yeton-herdr-app.sock',
        ]);
        expect(herdrCoreSocketCandidates([{ HC_SOCKET: '\\\\.\\pipe\\mine' } as unknown as NodeJS.ProcessEnv], 'win32', () => [])[0]).toBe('\\\\.\\pipe\\mine');
    });

    it("names hc's pipe after the user name's letters and digits only (Discord: Ray)", () => {
        const env = { USERNAME: 'first.last' } as unknown as NodeJS.ProcessEnv;
        expect(herdrCoreSocketCandidates([env], 'win32', () => [])).toEqual(['\\\\.\\pipe\\herdr-core-firstlast-default.sock']);
    });

    it('splits frames, keeping a partial one for later', () => {
        const a = encodeFrame(0, 0, Buffer.from('{"id":1}'));
        const b = encodeFrame(3, 2, Buffer.alloc(0));
        const { frames, rest } = decodeFrames(Buffer.concat([a, b, a.subarray(0, 5)]));
        expect(frames.map(f => [f.channel, f.type, f.payload.toString()])).toEqual([
            [0, 0, '{"id":1}'],
            [3, 2, ''],
        ]);
        expect(rest.length).toBe(5);
    });
});

const term = (address: string, extra: Partial<CoreTerminal> = {}): CoreTerminal => ({
    address,
    state: 'live',
    cols: 100,
    rows: 30,
    cwd: '/work/app',
    foreground: { pid: 10, name: 'zsh', argv: ['-zsh'], cwd: '/work/app' },
    ...extra,
});

const claude = (address: string, extra: Partial<CoreTerminal> = {}) =>
    term(address, {
        foreground: { pid: 42, name: '2.1.312', argv: ['claude'], cwd: '/work/app' },
        status: { app: 'claude-code', state: 'blocked' },
        title: '✳ Fix the bug',
        ...extra,
    });

const layout: HerdrAppLayout = {
    spaces: [
        {
            id: 'sp1',
            folder: '/work/app',
            name: '',
            tabs: [
                {
                    id: 'tb1',
                    name: 'Main',
                    root: {
                        type: 'row',
                        children: [
                            { type: 'block', content: { terminal: 't1' } },
                            { type: 'block', content: { terminal: 't2' } },
                        ],
                    },
                },
                { id: 'tb2', name: '', root: { type: 'row', children: [{ type: 'block', content: { terminal: 't9' } }] } },
            ],
        },
    ],
};

describe('coreSnapshot', () => {
    it("knows Claude Code by what it reports, not its binary's name", () => {
        expect(coreAgentOf(claude('t1'))).toBe('claude');
        expect(coreAgentOf(term('t1', { foreground: { argv: ['node', '/usr/lib/codex/bin/codex.js'] } }))).toBe('codex');
        expect(coreAgentOf(term('t1'))).toBeNull();
    });

    it('knows an agent a package runner or a native install started', () => {
        const fg = (argv: string[]) => term('t1', { foreground: { pid: 1, name: path.basename(argv[0]), argv } });
        expect(coreAgentOf(fg(['npx', '-y', '@anthropic-ai/claude-code@latest']))).toBe('claude');
        // Amp from npm: node runs its package's script; its own installer leaves an `amp` binary.
        expect(coreAgentOf(fg(['node', '/opt/homebrew/lib/node_modules/@sourcegraph/amp/dist/main.js']))).toBe('amp');
        expect(coreAgentOf(fg(['/Users/u/.amp/bin/amp']))).toBe('amp');
        // Devin's CLI: its installer links ~/.local/bin/devin to a versioned binary (X: @deyun_ma).
        expect(coreAgentOf(fg(['/Users/u/.local/share/devin/cli/_versions/2026.12.1/bin/devin']))).toBe('devin');
        expect(coreAgentOf(fg(['devin', '--continue']))).toBe('devin');
        expect(coreAgentOf(fg(['C:\\Users\\u\\AppData\\Local\\devin\\bin\\devin.exe']))).toBe('devin');
        // Hermes: its launcher is Python run with the code that imports its CLI (X: @0x0000001b).
        const hermes = 'import sys\nimport hermes_bootstrap\nfrom hermes_cli.main import main\nsys.exit(main())';
        expect(coreAgentOf(fg(['/Users/u/.hermes/hermes-agent/venv/bin/python3', '-I', '-c', hermes, '--yolo']))).toBe('hermes');
        expect(coreAgentOf(fg(['python3', '-m', 'hermes_cli.main']))).toBe('hermes');
        expect(coreAgentOf(fg(['C:\\Users\\u\\.hermes\\bin\\hermes.exe']))).toBe('hermes');
        expect(coreAgentOf(fg(['python3', '-c', 'print(1)', 'hermes_cli']))).toBeNull();
        expect(coreAgentOf(fg(['python3', '-m', 'http.server']))).toBeNull();
        // Grok Build: its installer links ~/.local/bin/grok to ~/.grok/bin/grok (Discord: KazeM).
        expect(coreAgentOf(fg(['/Users/u/.grok/bin/grok']))).toBe('grok');
        expect(coreAgentOf(fg(['grok', '--continue']))).toBe('grok');
        expect(coreAgentOf(fg(['pnpm', 'dlx', '@openai/codex']))).toBe('codex');
        expect(coreAgentOf(fg(['bunx', '@mariozechner/pi-coding-agent']))).toBe('pi');
        expect(coreAgentOf(fg(['npx', '@earendil-works/pi-coding-agent@latest']))).toBe('pi');
        expect(coreAgentOf(fg(['bunx', '@oh-my-pi/pi-coding-agent']))).toBe('omp');
        expect(coreAgentOf(fg(['bun', '/Users/u/.bun/install/global/node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js']))).toBe('omp');
        // pi's own script, as a command line shows it where its process title doesn't (Windows).
        expect(coreAgentOf(fg(['/usr/bin/node', '/usr/lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js']))).toBe('pi');
        const windowsPi = ['C:\\Program Files\\nodejs\\node.exe', 'C:\\npm\\node_modules\\@mariozechner\\pi-coding-agent\\dist\\cli.js', '-c'];
        expect(coreAgentOf(fg(windowsPi))).toBe('pi');
        expect(coreAgentOf(fg(['node', '/app/node_modules/some-tool/dist/cli.js']))).toBeNull();
        expect(coreAgentOf(fg(['/Users/me/.local/share/claude/versions/2.1.312', '--resume']))).toBe('claude');
        expect(coreAgentOf(fg(['npx', 'prettier', 'claude']))).toBeNull();
        expect(coreAgentOf(fg(['vim', 'claude.md']))).toBeNull();
    });

    it("names Herdr.app's agents as the old herdr does", () => {
        const app = (name: string) => coreAgentOf(term('t1', { status: { app: name, state: 'idle' } }));
        expect(app('github-copilot')).toBe('copilot');
        expect(app('kiro-cli')).toBe('kiro');
        expect(app('agy')).toBe('agy');
        expect(app('qodercli')).toBe('qodercli');
        expect(app('qoderclicn')).toBe('qodercli');
        expect(app('cursor-agent')).toBe('cursor');
        for (const name of ['grok', 'hermes', 'amp', 'kimi', 'mastracode', 'droid', 'opencode']) expect(app(name)).toBe(name);
        expect(app('zsh')).toBeNull();
        const fg = (argv: string[]) => coreAgentOf(term('t1', { foreground: { argv } }));
        expect(fg(['cursor-agent'])).toBe('cursor');
        expect(fg(['kiro-cli', 'chat'])).toBe('kiro');
        expect(fg(['copilot'])).toBe('copilot');
        expect(fg(['happy', 'gemini'])).toBe('gemini');
    });

    it('knows the agent happy or Claude Code Router runs, and not their other commands', () => {
        const fg = (argv: string[]) => term('t1', { foreground: { pid: 1, name: path.basename(argv[0]), argv } });
        expect(coreAgentOf(fg(['happy']))).toBe('claude');
        expect(coreAgentOf(fg(['happy', '--yolo']))).toBe('claude');
        expect(coreAgentOf(fg(['happy', 'codex']))).toBe('codex');
        expect(coreAgentOf(fg(['happy', 'daemon', 'start']))).toBeNull();
        expect(coreAgentOf(fg(['node', '/opt/lib/node_modules/happy-coder/bin/happy.mjs']))).toBe('claude');
        expect(coreAgentOf(fg(['npx', 'happy-coder']))).toBe('claude');
        expect(coreAgentOf(fg(['node', '/opt/happy-coder/scripts/claude_local_launcher.cjs', '--session-id', 'abc']))).toBe('claude');
        expect(coreAgentOf(fg(['ccr', 'code']))).toBe('claude');
        expect(coreAgentOf(fg(['ccr', 'status']))).toBeNull();
        expect(coreAgentOf(fg(['node', '/opt/lib/node_modules/@musistudio/claude-code-router/dist/main/cli.js', 'code']))).toBe('claude');
        expect(coreAgentOf(fg(['node', '/opt/lib/node_modules/@musistudio/claude-code-router/dist/main/cli.js', 'ui']))).toBeNull();
    });

    it("draws Herdr.app's window as herdr's workspaces, tabs and panes", () => {
        const snap = coreSnapshot(
            [claude('t1'), term('t2'), term('t3', { labels: { 'herdr.space': 'sp1' } }), term('t9', { state: 'finished' })],
            layout,
            (_t, agent) => (agent === 'claude' ? { agent, kind: 'id', value: 'sess-1' } : null),
            home
        );
        expect(snap.workspaces).toEqual([
            expect.objectContaining({ workspace_id: 'hc:sp1', label: 'app', tab_count: 2, pane_count: 3, agent_status: 'blocked' }),
        ]);
        // The finished terminal's tab is gone; the one Herdr.app hasn't placed yet gets its own.
        expect(snap.tabs).toEqual([
            expect.objectContaining({ tab_id: 'hc:tb1', label: 'Main', pane_count: 2, agent_status: 'blocked' }),
            expect.objectContaining({ tab_id: 'hc:new-t3', label: '', pane_count: 1 }),
        ]);
        expect(snap.panes[0]).toMatchObject({
            pane_id: 'hc:t1',
            agent: 'claude',
            agent_status: 'blocked',
            terminal_title_stripped: 'Fix the bug',
            agent_session: { agent: 'claude', kind: 'id', value: 'sess-1' },
        });
        expect(snap.layouts[0]).toMatchObject({ tab_id: 'hc:tb1', panes: [{ pane_id: 'hc:t1', rect: { width: 100, height: 30 } }, { pane_id: 'hc:t2' }] });
    });

    it("names the other machine a workspace is on, and not this computer's (Discord: yuan2514)", () => {
        const snap = coreSnapshot(
            [term('t1'), term('mac2/t4', { labels: { 'herdr.space': 'sp2' } })],
            { spaces: [...layout.spaces, { id: 'sp2', folder: '/home/me/app', name: 'app', tabs: [] }] },
            () => null,
            home
        );
        expect(snap.workspaces).toEqual([
            expect.not.objectContaining({ machine: expect.anything() }),
            expect.objectContaining({ workspace_id: 'hc:sp2', machine: 'mac2' }),
        ]);
    });

    it("keeps a WSL distro's workspace this computer's, though hc runs it as a machine (Discord: Ray)", () => {
        const snap = coreSnapshot(
            [term('t1'), term('wsl-ubuntu/t4', { labels: { 'herdr.space': 'sp2' } }), term('mac2/t5', { labels: { 'herdr.space': 'sp3' } })],
            {
                spaces: [
                    ...layout.spaces,
                    { id: 'sp2', folder: '/home/me/app', name: 'app', tabs: [] },
                    { id: 'sp3', folder: '/home/me/web', name: 'web', tabs: [] },
                ],
            },
            () => null,
            home,
            new Set(),
            undefined,
            new Set(['wsl-ubuntu'])
        );
        expect(snap.workspaces).toEqual([
            expect.not.objectContaining({ machine: expect.anything() }),
            expect.not.objectContaining({ machine: expect.anything() }),
            expect.objectContaining({ workspace_id: 'hc:sp3', machine: 'mac2' }),
        ]);
    });

    it('lists the helpers an agent started under it, in its tab (Discord: deepdream)', () => {
        const snap = coreSnapshot(
            [
                claude('t1'),
                term('t2'),
                // `hc run --bg` from t1, and a helper of that helper: no space, no tab.
                term('t5', { parent: 't1', foreground: { pid: 5, name: 'codex', argv: ['codex'] } }),
                term('t6', { parent: 't5' }),
                // One with a tab of its own stays there; one whose parent is gone isn't shown.
                term('t3', { parent: 't1', labels: { 'herdr.space': 'sp1' } }),
                term('t7', { parent: 't40' }),
            ],
            layout,
            () => null,
            home
        );
        expect(snap.tabs).toEqual([
            expect.objectContaining({ tab_id: 'hc:tb1', pane_count: 4 }),
            expect.objectContaining({ tab_id: 'hc:new-t3', pane_count: 1 }),
        ]);
        expect(snap.panes.map(p => (p as { pane_id: string }).pane_id)).toEqual(['hc:t1', 'hc:t2', 'hc:t5', 'hc:t6', 'hc:t3']);
        expect(snap.panes[2]).toMatchObject({ tab_id: 'hc:tb1', agent: 'codex', parent_pane_id: 'hc:t1' });
        expect(snap.panes[3]).toMatchObject({ parent_pane_id: 'hc:t5' });
    });

    it('anchors workspace folder and unnamed label to space.folder when a child process changes cwd (Discord: humorce)', () => {
        const snap = coreSnapshot(
            [
                term('t1', {
                    cwd: '/Users/me/project',
                    foreground: { pid: 50, name: 'node', argv: ['node', './output/serve.js'], cwd: '/Users/me/project/output' },
                }),
                term('t2', {
                    cwd: null,
                    foreground: { pid: 51, name: 'zsh', argv: ['-zsh'], cwd: '/Users/me/fallback' },
                }),
            ],
            {
                spaces: [
                    { id: 'sp1', folder: '/Users/me/project', name: '', tabs: [{ id: 'tb1', name: '', root: { content: { terminal: 't1' } } }] },
                    { id: 'sp2', folder: null, name: '', tabs: [{ id: 'tb2', name: '', root: { content: { terminal: 't2' } } }] },
                ],
            },
            () => null,
            '/Users/me'
        );
        expect(snap.workspaces).toEqual([
            expect.objectContaining({ workspace_id: 'hc:sp1', label: 'project', folder: '/Users/me/project' }),
            expect.objectContaining({ workspace_id: 'hc:sp2', label: 'fallback' }),
        ]);
        expect(snap.workspaces[1]).not.toHaveProperty('folder');
        expect(snap.panes[0]).toMatchObject({ pane_id: 'hc:t1', cwd: '/Users/me/project/output' });

        // Explicitly editing space.folder updates both folder and unnamed label even while the pane's child cwd stays drifted.
        const edited = coreSnapshot(
            [
                term('t1', {
                    cwd: '/Users/me/project',
                    foreground: { pid: 50, name: 'node', argv: ['node', './output/serve.js'], cwd: '/Users/me/project/output' },
                }),
                term('t2', {
                    cwd: '/Users/me/base',
                    foreground: { pid: 51, name: 'node', argv: ['node', './sub/run.js'], cwd: '/Users/me/base/sub' },
                }),
            ],
            {
                spaces: [
                    { id: 'sp1', folder: '/Users/me/project-v2', name: '', tabs: [{ id: 'tb1', name: '', root: { content: { terminal: 't1' } } }] },
                    { id: 'sp2', folder: null, name: '', tabs: [{ id: 'tb2', name: '', root: { content: { terminal: 't2' } } }] },
                ],
            },
            () => null,
            '/Users/me'
        );
        expect(edited.workspaces).toEqual([
            expect.objectContaining({ workspace_id: 'hc:sp1', label: 'project-v2', folder: '/Users/me/project-v2' }),
            expect.objectContaining({ workspace_id: 'hc:sp2', label: 'base' }),
        ]);
    });

    it('follows live cwd when spaces created via + inherit the previous space folder and cd to another project (Discord: rocdeng)', () => {
        const snap = coreSnapshot(
            [
                // Space A stays in AndPhone.
                term('t1', {
                    cwd: '/Users/me/AndPhone',
                    foreground: { pid: 10, name: 'zsh', argv: ['-zsh'], cwd: '/Users/me/AndPhone' },
                }),
                // Space B was created via + from AndPhone (inheriting space.folder = AndPhone), then cd'd to ~/Downloads/zelda.
                term('t2', {
                    cwd: '/Users/me/AndPhone',
                    foreground: { pid: 11, name: 'zsh', argv: ['-zsh'], cwd: '/Users/me/Downloads/zelda' },
                }),
                // Space C was created via + from zelda (inheriting space.folder = zelda), then cd'd to ~/Downloads/projC.
                term('t3', {
                    cwd: '/Users/me/Downloads/zelda',
                    foreground: { pid: 12, name: 'claude', argv: ['claude'], cwd: '/Users/me/Downloads/projC' },
                }),
                // Space D was created at home ~ and cd'd into ~/Downloads/notes.
                term('t4', {
                    cwd: '/Users/me',
                    foreground: { pid: 13, name: 'zsh', argv: ['-zsh'], cwd: '/Users/me/Downloads/notes' },
                }),
                // Space E had Tab 1 closed after opening Tab 2 in ~/Downloads/game while space.folder remained stale.
                term('t5', {
                    cwd: '/Users/me/AndPhone',
                    foreground: { pid: 14, name: 'zsh', argv: ['-zsh'], cwd: '/Users/me/Downloads/game' },
                }),
                term('t6', {
                    cwd: '/Users/me/Downloads/game',
                    foreground: { pid: 15, name: 'zsh', argv: ['-zsh'], cwd: '/Users/me/Downloads/game' },
                }),
                // Named space F keeps its configured folder when another live tab stays in it even if tab 1 temporarily cd'd to /tmp.
                term('t7', {
                    cwd: '/Users/me/alma',
                    foreground: { pid: 16, name: 'zsh', argv: ['-zsh'], cwd: '/tmp' },
                }),
                term('t8', {
                    cwd: '/Users/me/alma',
                    foreground: { pid: 17, name: 'claude', argv: ['claude'], cwd: '/Users/me/alma' },
                }),
                // Space G whose only pane is an Alma worktree keeps its configured root folder.
                term('t9', {
                    cwd: '/Users/me/alma/worktrees/alma/feat-x',
                    foreground: { pid: 18, name: 'claude', argv: ['claude'], cwd: '/Users/me/alma/worktrees/alma/feat-x' },
                }),
            ],
            {
                spaces: [
                    { id: 'spA', folder: '/Users/me/AndPhone', name: '', tabs: [{ id: 'tbA', name: '', root: { content: { terminal: 't1' } } }] },
                    {
                        id: 'spB',
                        folder: '/Users/me/AndPhone',
                        name: '',
                        tabs: [{ id: 'tbB', name: 'TOTK 与 OOT 移植更新维护', root: { content: { terminal: 't2' } } }],
                    },
                    { id: 'spC', folder: '/Users/me/Downloads/zelda', name: '', tabs: [{ id: 'tbC', name: '', root: { content: { terminal: 't3' } } }] },
                    { id: 'spD', folder: '/Users/me', name: '', tabs: [{ id: 'tbD', name: '', root: { content: { terminal: 't4' } } }] },
                    { id: 'spE', folder: '/Users/me/AndPhone', name: '', tabs: [{ id: 'tbE', name: '', root: { content: { terminal: 't6' } } }] },
                    {
                        id: 'spF',
                        folder: '/Users/me/alma',
                        name: 'alma',
                        tabs: [
                            { id: 'tbF1', name: '', root: { content: { terminal: 't7' } } },
                            { id: 'tbF2', name: '', root: { content: { terminal: 't8' } } },
                        ],
                    },
                    { id: 'spG', folder: '/Users/me/alma', name: 'alma-wt', tabs: [{ id: 'tbG', name: '', root: { content: { terminal: 't9' } } }] },
                ],
            },
            () => null,
            '/Users/me'
        );
        expect(snap.workspaces).toEqual([
            expect.objectContaining({ workspace_id: 'hc:spA', label: 'AndPhone', folder: '/Users/me/AndPhone' }),
            expect.objectContaining({ workspace_id: 'hc:spB', label: 'zelda', folder: '/Users/me/Downloads/zelda' }),
            expect.objectContaining({ workspace_id: 'hc:spC', label: 'projC', folder: '/Users/me/Downloads/projC' }),
            expect.objectContaining({ workspace_id: 'hc:spD', label: 'notes', folder: '/Users/me/Downloads/notes' }),
            expect.objectContaining({ workspace_id: 'hc:spE', label: 'game', folder: '/Users/me/Downloads/game' }),
            expect.objectContaining({ workspace_id: 'hc:spF', label: 'alma', folder: '/Users/me/alma' }),
            expect.objectContaining({ workspace_id: 'hc:spG', label: 'alma-wt', folder: '/Users/me/alma' }),
        ]);
    });

    it('puts the old herdr first and stands alone without it', () => {
        const core = { workspaces: [{ workspace_id: 'hc:sp1' }], tabs: [], panes: [], layouts: [] };
        expect(mergeSnapshots({ version: 1, workspaces: [{ workspace_id: 'w1' }] }, core).workspaces).toEqual([
            { workspace_id: 'w1' },
            { workspace_id: 'hc:sp1' },
        ]);
        expect(mergeSnapshots(null, core)).toMatchObject({ version: 'herdr-core', workspaces: [{ workspace_id: 'hc:sp1' }] });
    });
});

describe('isCoreCall', () => {
    it('goes by the hc: prefix, or an agent started on herdr-core', () => {
        expect(isCoreCall({ pane_id: 'hc:t1' })).toBe(true);
        expect(isCoreCall({ workspace_id: 'w1' })).toBe(false);
        expect(isCoreCall({ target: 'claude-1' }, n => n === 'claude-1')).toBe(true);
        expect(isCoreCall({ target: 'w1:p1' })).toBe(false);
    });
});

/** Just enough of herdr-core: terminals, the layout doc, and typing over frames. */
class FakeCore {
    terminals = new Map<string, CoreTerminal>();
    doc: { value: HerdrAppLayout | null; version: number } = { value: null, version: 0 };
    calls: { method: string; params: Record<string, unknown> }[] = [];
    typed: string[] = [];
    /** RESIZE frames a viewer sent, CREDIT it gave back, and the channels it closed. */
    resizes: { cols: number; rows: number }[] = [];
    credits: number[] = [];
    closed: number[] = [];
    /** What a viewer that is not watch-only is sent first (its paint). */
    paint = '';
    /** How long an attach waits for its reply. */
    attachDelayMs = 0;
    screen = '';
    /** What the program keeps drawing after the redraw, a frame every few ms, as an animating TUI does. */
    drawing = '';
    readText = 'hello\n';
    /** What terminal.send answers, e.g. `{ started: false }` when the agent never began. */
    sendResult: Record<string, unknown> = {};
    /** Called with what is typed on an attach, as the program would take it in. */
    onTyped: ((data: string) => void) | null = null;
    features: string[] = [];
    ansi = { text: '', complete: true };
    /** The machines added, and what adding one answers (an error kind, or null to add it). */
    machines: { name: string; target: string }[] = [];
    machineAddFails: string | null = null;
    private server: net.Server;
    private next = 1;

    constructor(readonly socket: string) {
        this.server = net.createServer(conn => this.serve(conn));
    }

    // On Windows, the pipe named after the path, as herdr-core does there.
    listen = () => new Promise<void>(r => this.server.listen(ipcPath(this.socket), r));
    close = () => new Promise<void>(r => this.server.close(() => r()));

    private serve(conn: net.Socket): void {
        let buf: Buffer = Buffer.alloc(0);
        let framed = false;
        // A watcher hangs up as soon as it has the screen.
        conn.on('error', () => {});
        conn.on('data', (chunk: Buffer) => {
            buf = Buffer.concat([buf, chunk]);
            if (!framed) {
                const nl = buf.indexOf(10);
                if (nl < 0) return;
                const req = JSON.parse(buf.subarray(0, nl).toString());
                buf = buf.subarray(nl + 1);
                if (req.method === 'hello' && req.params?.framed) {
                    framed = true;
                    conn.write(JSON.stringify({ jsonrpc: '2.0', id: req.id, result: { framed: true } }) + '\n');
                } else {
                    conn.write(JSON.stringify(this.answer(req)) + '\n');
                    return;
                }
            }
            const { frames, rest } = decodeFrames(buf);
            buf = rest;
            for (const f of frames) {
                if (f.channel === 0) {
                    const req = JSON.parse(f.payload.toString());
                    this.calls.push({ method: req.method, params: req.params });
                    const t = this.terminals.get(String(req.params.terminal));
                    if (!t) {
                        conn.write(
                            encodeFrame(
                                0,
                                0,
                                Buffer.from(
                                    JSON.stringify({ jsonrpc: '2.0', id: req.id, error: { code: -32000, message: 'no terminal', data: { kind: 'not_found' } } })
                                )
                            )
                        );
                        continue;
                    }
                    const reply = () => {
                        if (conn.destroyed) return;
                        conn.write(encodeFrame(0, 0, Buffer.from(JSON.stringify({ jsonrpc: '2.0', id: req.id, result: { channel: 7, terminal: t } }))));
                        // A watcher is sent the screen redrawn first.
                        if (req.params.observe) conn.write(encodeFrame(7, 0, Buffer.from(this.screen)));
                        else if (this.paint) conn.write(encodeFrame(7, 0, Buffer.from(this.paint)));
                    };
                    if (this.attachDelayMs) setTimeout(reply, this.attachDelayMs);
                    else reply();
                    if (req.params.observe && this.drawing) {
                        const drawing = this.drawing;
                        const tick = setInterval(() => (conn.destroyed ? clearInterval(tick) : conn.write(encodeFrame(7, 0, Buffer.from(drawing)))), 5);
                        conn.on('close', () => clearInterval(tick));
                    }
                } else if (f.type === 0) {
                    this.typed.push(f.payload.toString());
                    this.onTyped?.(f.payload.toString());
                } else if (f.type === 1) {
                    this.credits.push(f.payload.readUInt32LE(0));
                } else if (f.type === 3) {
                    this.resizes.push({ cols: f.payload.readUInt16LE(0), rows: f.payload.readUInt16LE(2) });
                } else if (f.type === 2) {
                    this.closed.push(f.channel);
                    conn.write(encodeFrame(f.channel, 2, Buffer.alloc(0)));
                }
            }
        });
    }

    private answer(req: { id: number; method: string; params: Record<string, unknown> }): unknown {
        this.calls.push({ method: req.method, params: req.params });
        const ok = (result: unknown) => ({ jsonrpc: '2.0', id: req.id, result });
        const fail = (kind: string) => ({ jsonrpc: '2.0', id: req.id, error: { code: -32000, message: kind, data: { kind } } });
        const t = this.terminals.get(String(req.params.terminal));
        switch (req.method) {
            case 'terminal.list':
                return ok({ terminals: [...this.terminals.values()] });
            case 'terminal.get':
                return t ? ok(t) : fail('not_found');
            case 'hello':
                return ok({ features: this.features });
            case 'terminal.read':
                if (t && req.params.format === 'ansi' && this.features.includes('ansi')) return ok(this.ansi);
                return t ? ok({ text: this.readText, complete: true }) : fail('not_found');
            case 'terminal.send':
                // hc turns a prompt away from a program waiting on its own question.
                if (t?.status?.state === 'blocked' && req.params.force !== true) return fail('blocked');
                return t ? ok(this.sendResult) : fail('not_found');
            case 'terminal.label':
                // Kept, as hc does; an empty value takes the label off.
                if (t) {
                    t.labels = { ...t.labels, ...(req.params.labels as Record<string, string>) };
                    for (const [k, v] of Object.entries(t.labels)) if (v === '') delete t.labels[k];
                }
                return t ? ok({}) : fail('not_found');
            case 'terminal.keys':
            case 'terminal.kill':
                return t ? ok({}) : fail('not_found');
            case 'machine.list':
                return ok({ machines: this.machines });
            case 'machine.add': {
                if (this.machineAddFails) return fail(this.machineAddFails);
                const m = { name: String(req.params.name), target: String(req.params.via) };
                this.machines.push(m);
                return ok(m);
            }
            case 'terminal.run': {
                const on = req.params.on ? String(req.params.on) : null;
                if (on && !this.machines.some(m => m.name === on)) return fail('machine_unknown');
                const address = `${on ? `${on}/` : ''}t${this.next++}`;
                this.terminals.set(address, term(address, { cwd: String(req.params.cwd), labels: req.params.labels as Record<string, string> }));
                return ok(this.terminals.get(address));
            }
            case 'doc.get':
                return ok(this.doc);
            case 'doc.set':
                if (req.params.version !== this.doc.version) return fail('version_conflict');
                this.doc = { value: req.params.value as HerdrAppLayout, version: this.doc.version + 1 };
                return ok({ version: this.doc.version });
        }
        return fail('method_not_found');
    }
}

describe('HerdrCoreSource', () => {
    let dir: string;
    let core: FakeCore;
    let source: HerdrCoreSource;

    beforeEach(async () => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'hc-'));
        core = new FakeCore(path.join(dir, 'core.sock'));
        await core.listen();
        // No Herdr.app socket: the source keeps the window doc itself.
        source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            claudeConfigDirs: () => [],
        });
    });

    afterEach(async () => {
        await core.close();
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it("reads Claude Code's session from its pid file", async () => {
        fs.mkdirSync(path.join(dir, '.claude', 'sessions'), { recursive: true });
        fs.writeFileSync(path.join(dir, '.claude', 'sessions', '42.json'), JSON.stringify({ pid: 42, sessionId: 'abc12345-0000' }));
        core.terminals.set('t1', claude('t1', { labels: { 'herdr.space': 'sp1' } }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value: 'abc12345-0000' } })]);
        expect(snap.workspaces).toEqual([expect.objectContaining({ label: 'App' })]);
    });

    it('follows the job on screen once Claude has parked its talk after /fork (Discord: oreoft)', async () => {
        const config = path.join(dir, '.claude');
        fs.mkdirSync(path.join(config, 'sessions'), { recursive: true });
        fs.writeFileSync(
            path.join(config, 'sessions', '42.json'),
            JSON.stringify({ pid: 42, sessionId: '0a1c1234-0000', cwd: '/work/app', parkedJobId: 'fa2c1234' })
        );
        const job = (short: string, sessionId: string, name: string) => {
            fs.mkdirSync(path.join(config, 'jobs', short), { recursive: true });
            fs.writeFileSync(
                path.join(config, 'jobs', short, 'state.json'),
                JSON.stringify({ sessionId, name, cwd: '/work/app', updatedAt: '2026-11-06T18:29:00.000Z' })
            );
        };
        job('fa2c1234', 'fa2c1234-0000', 'Greeting');
        job('f0ed1234', 'f0ed1234-0000', 'Greeting ⑂');
        fs.mkdirSync(path.join(config, 'projects', '-work-app'), { recursive: true });
        fs.writeFileSync(path.join(config, 'projects', '-work-app', 'fa2c1234-0000.jsonl'), '{}\n');
        core.terminals.set('t1', claude('t1', { labels: { 'herdr.space': 'sp1' } }));
        const session = async () => (await source.snapshot()).panes[0]?.agent_session?.value;
        // Before the screen is read: the parked job, where the talk goes on.
        core.readText = 'Hi\n';
        expect(await session()).toBe('fa2c1234-0000');
        // The fork opened in the pane.
        core.readText = '⏺ banana\n──────────────── Greeting ⑂ ─\n❯ \n────────────────\n';
        (source as unknown as { claudeTitles: Map<string, unknown> }).claudeTitles.clear();
        await source.snapshot();
        await vi.waitFor(async () => expect(await session()).toBe('f0ed1234-0000'));
        // Back to its own talk.
        core.readText = '──────────────── Greeting ─\n❯ \n';
        (source as unknown as { claudeTitles: Map<string, unknown> }).claudeTitles.clear();
        await source.snapshot();
        await vi.waitFor(async () => expect(await session()).toBe('fa2c1234-0000'));
    });

    it("finds Claude's session by folder when hc reports the shell's pid (Discord: Laute)", async () => {
        const sessions = path.join(dir, '.claude', 'sessions');
        fs.mkdirSync(sessions, { recursive: true });
        // The live claude.exe in the shell: this test's own pid stands in for it.
        fs.writeFileSync(path.join(sessions, `${process.pid}.json`), JSON.stringify({ pid: process.pid, sessionId: 'live1234-0000', cwd: '/work/app' }));
        fs.writeFileSync(path.join(sessions, '999999999.json'), JSON.stringify({ pid: 999999999, sessionId: 'dead1234-0000', cwd: '/work/app' }));
        const labels = { 'herdr.space': 'sp1' };
        core.terminals.set('t1', claude('t1', { labels, foreground: { pid: 7, name: 'claude', argv: ['claude'], cwd: '/work/app' } }));
        core.terminals.set('t2', claude('t2', { labels, foreground: { pid: 8, name: 'claude', argv: ['claude'], cwd: '/work/other' } }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect(snap.panes).toEqual(
            expect.arrayContaining([
                expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value: 'live1234-0000' } }),
                expect.objectContaining({ pane_id: 'hc:t2', agent_session: null }),
            ])
        );
    });

    it('reads the session of a Claude that keeps its files in another config folder', async () => {
        const other = path.join(dir, 'claude-work');
        fs.mkdirSync(path.join(other, 'sessions'), { recursive: true });
        fs.writeFileSync(path.join(other, 'sessions', '42.json'), JSON.stringify({ pid: 42, sessionId: 'conf1234-0000' }));
        source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            claudeConfigDirs: () => [other],
        });
        core.terminals.set('t1', claude('t1', { labels: { 'herdr.space': 'sp1' } }));
        const snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value: 'conf1234-0000' } })]);
    });

    // Who started whom comes from ps, which Windows hasn't got.
    it.skipIf(process.platform === 'win32')(
        'finds the session of a Claude a wrapper started, by who started whom, even beside another Claude in the folder',
        async () => {
            const sessions = path.join(dir, '.claude', 'sessions');
            fs.mkdirSync(sessions, { recursive: true });
            // This test is the wrapper hc reports; the Claude it started is a child of it.
            const child = spawn('sleep', ['30'], { stdio: 'ignore' });
            try {
                fs.writeFileSync(path.join(sessions, `${child.pid}.json`), JSON.stringify({ pid: child.pid, sessionId: 'kid12345-0000', cwd: '/work/app' }));
                // A Claude in the same folder under no terminal's processes.
                fs.writeFileSync(
                    path.join(sessions, `${process.ppid}.json`),
                    JSON.stringify({ pid: process.ppid, sessionId: 'far12345-0000', cwd: '/work/app' })
                );
                const labels = { 'herdr.space': 'sp1' };
                const fg = (pid: number) => ({ pid, name: 'claude-wrapper', argv: ['claude'], cwd: '/work/app' });
                core.terminals.set('t1', claude('t1', { labels, foreground: fg(process.pid) }));
                core.terminals.set('t2', claude('t2', { labels, foreground: fg(8) }));
                await vi.waitFor(
                    async () => {
                        const snap = await source.snapshot();
                        expect(snap.panes).toEqual(
                            expect.arrayContaining([
                                expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value: 'kid12345-0000' } }),
                                expect.objectContaining({ pane_id: 'hc:t2', agent_session: { agent: 'claude', kind: 'id', value: 'far12345-0000' } }),
                            ])
                        );
                    },
                    { timeout: 4_000, interval: 300 }
                );
            } finally {
                child.kill();
            }
        }
    );

    describe.skipIf(process.platform === 'win32')('a Claude under a wrapper', () => {
        let procs: Map<number, ProcessInfo>;
        const now = Date.now();
        const proc = (pid: number, ppid: number, command: string, age = 10_000) => procs.set(pid, { ppid, start: now - age, command });
        const wrapper = (address: string, pid: number, argv: string[]) =>
            term(address, { labels: { 'herdr.space': 'sp1' }, foreground: { pid, name: path.basename(argv[0]), argv, cwd: '/work/app' } });
        const snapshotSoon = async (check: (snap: Awaited<ReturnType<HerdrCoreSource['snapshot']>>) => void) =>
            vi.waitFor(async () => check(await source.snapshot()), { timeout: 2_000, interval: 50 });

        beforeEach(() => {
            procs = new Map();
            source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                home: dir,
                appSocket: path.join(dir, 'app.sock'),
                claudeConfigDirs: () => [],
                processes: async () => new Map(procs),
            });
        });

        it("is Claude, in the session it was started in, under a wrapper hc doesn't know", async () => {
            proc(100, 1, 'my-claude-wrapper');
            proc(101, 100, '/usr/local/bin/claude --session-id 1234abcd-0000-4000-8000-000000000001');
            core.terminals.set('t1', wrapper('t1', 100, ['my-claude-wrapper']));
            core.terminals.set('t2', wrapper('t2', 200, ['my-other-tool']));
            proc(200, 1, 'my-other-tool');
            proc(201, 200, 'grep claude');
            await snapshotSoon(snap =>
                expect(snap.panes).toEqual(
                    expect.arrayContaining([
                        expect.objectContaining({
                            pane_id: 'hc:t1',
                            agent: 'claude',
                            agent_session: { agent: 'claude', kind: 'id', value: '1234abcd-0000-4000-8000-000000000001' },
                        }),
                        expect.objectContaining({ pane_id: 'hc:t2', agent: null, agent_session: null }),
                    ])
                )
            );
        });

        it("follows happy's phone-driven Claude, which writes no session file, by its newest transcript, and keeps it between turns", async () => {
            const project = path.join(dir, '.claude', 'projects', '-work-app');
            fs.mkdirSync(project, { recursive: true });
            const old = path.join(project, 'old12345-0000.jsonl');
            fs.writeFileSync(old, '{}\n');
            fs.utimesSync(old, new Date(now - 3_600_000), new Date(now - 3_600_000));
            fs.writeFileSync(path.join(project, 'new12345-0000.jsonl'), '{}\n');
            proc(300, 1, 'node /opt/lib/node_modules/happy-coder/bin/happy.mjs');
            proc(301, 300, 'node /opt/lib/node_modules/@anthropic-ai/claude-code/cli.js -p --output-format stream-json --verbose');
            core.terminals.set('t1', wrapper('t1', 300, ['node', '/opt/lib/node_modules/happy-coder/bin/happy.mjs']));
            const expected = expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value: 'new12345-0000' } });
            await snapshotSoon(snap => expect(snap.panes).toEqual([expected]));
            // Between turns happy runs no Claude.
            procs.delete(301);
            (source as unknown as { processesAsked: number }).processesAsked = 0;
            await source.snapshot();
            await snapshotSoon(snap => expect(snap.panes).toEqual([expected]));
        });

        it('keeps the session it found on the terminal, so a restarted Alma knows it while the same Claude runs', async () => {
            const project = path.join(dir, '.claude', 'projects', '-work-app');
            fs.mkdirSync(project, { recursive: true });
            fs.writeFileSync(path.join(project, 'kept1234-0000.jsonl'), '{}\n');
            proc(500, 1, 'my-claude-wrapper');
            proc(501, 500, 'claude');
            core.terminals.set('t1', wrapper('t1', 500, ['my-claude-wrapper']));
            const expected = expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value: 'kept1234-0000' } });
            await snapshotSoon(snap => expect(snap.panes).toEqual([expected]));
            await expect
                .poll(() => core.calls.filter(c => c.method === 'terminal.label').map(c => c.params))
                .toContainEqual({ terminal: 't1', labels: { 'alma.session': 'claude:id:kept1234-0000', 'alma.session.fg': '500' } });
            const labelled = { 'herdr.space': 'sp1', 'alma.session': 'claude:id:kept1234-0000', 'alma.session.fg': '500' };
            // Restarted: the transcript was written before this Alma's look, so only the label names it.
            fs.utimesSync(path.join(project, 'kept1234-0000.jsonl'), new Date(now - 3_600_000), new Date(now - 3_600_000));
            const fresh = () =>
                new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                    home: dir,
                    appSocket: path.join(dir, 'app.sock'),
                    claudeConfigDirs: () => [],
                    processes: async () => new Map(procs),
                });
            source = fresh();
            core.terminals.set('t1', { ...wrapper('t1', 500, ['my-claude-wrapper']), labels: labelled });
            await snapshotSoon(snap => expect(snap.panes).toEqual([expected]));
            // Another process in the terminal: the label is someone else's.
            source = fresh();
            proc(600, 1, 'my-claude-wrapper');
            proc(601, 600, 'claude');
            core.terminals.set('t1', { ...wrapper('t1', 600, ['my-claude-wrapper']), labels: labelled });
            await source.snapshot();
            await new Promise(r => setTimeout(r, 200));
            expect((await source.snapshot()).panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent: 'claude', agent_session: null })]);
        });

        it('follows a Claude run by hand into the session picked in it, where its session file still names the new, empty one', async () => {
            const project = path.join(dir, '.claude', 'projects', '-work-app');
            fs.mkdirSync(project, { recursive: true });
            fs.mkdirSync(path.join(dir, '.claude', 'sessions'), { recursive: true });
            const claude = process.pid;
            const sessionFile = path.join(dir, '.claude', 'sessions', `${claude}.json`);
            const writeSession = (at: number) => {
                fs.writeFileSync(sessionFile, JSON.stringify({ pid: claude, sessionId: 'fresh123-0000', cwd: '/work/app' }));
                fs.utimesSync(sessionFile, new Date(at), new Date(at));
            };
            const old = path.join(project, 'older123-0000.jsonl');
            fs.writeFileSync(old, '{}\n');
            fs.utimesSync(old, new Date(now - 3_600_000), new Date(now - 3_600_000));
            const picked = path.join(project, 'picked12-0000.jsonl');
            fs.writeFileSync(picked, '{}\n');
            fs.utimesSync(picked, new Date(now + 1_000), new Date(now + 1_000));
            writeSession(now - 5_000);
            proc(claude, 1, 'claude --resume');
            const make = () =>
                new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                    home: dir,
                    appSocket: path.join(dir, 'app.sock'),
                    claudeConfigDirs: () => [path.join(dir, '.claude')],
                    processes: async () => new Map(procs),
                });
            const session = (value: string) => expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'claude', kind: 'id', value } });
            source = make();
            core.terminals.set('t1', wrapper('t1', claude, ['claude', '--resume']));
            await snapshotSoon(snap => expect(snap.panes).toEqual([session('picked12-0000')]));
            // The new session writes its own: that one, again.
            fs.writeFileSync(path.join(project, 'fresh123-0000.jsonl'), '{}\n');
            source = make();
            await snapshotSoon(snap => expect(snap.panes).toEqual([session('fresh123-0000')]));
            // A /clear moved it on after the talk before: not back to that talk.
            fs.rmSync(path.join(project, 'fresh123-0000.jsonl'));
            writeSession(now + 10_000);
            source = make();
            await source.snapshot();
            await new Promise(r => setTimeout(r, 200));
            expect((await source.snapshot()).panes).toEqual([session('fresh123-0000')]);
        });

        it('reads ccr code’s Claude from the config folder ccr gives it', async () => {
            const ccrDir = path.join(dir, 'ccr-profile', '.claude');
            fs.mkdirSync(path.join(ccrDir, 'sessions'), { recursive: true });
            const child = spawn('sleep', ['30'], { stdio: 'ignore' });
            try {
                fs.writeFileSync(
                    path.join(ccrDir, 'sessions', `${child.pid}.json`),
                    JSON.stringify({ pid: child.pid, sessionId: 'ccr12345-0000', cwd: '/work/app' })
                );
                source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                    home: dir,
                    appSocket: path.join(dir, 'app.sock'),
                    claudeConfigDirs: () => [ccrDir],
                    processes: async () => new Map(procs),
                });
                proc(400, 1, 'ccr code');
                proc(child.pid!, 400, 'claude');
                core.terminals.set('t1', wrapper('t1', 400, ['ccr', 'code']));
                await snapshotSoon(snap =>
                    expect(snap.panes).toEqual([
                        expect.objectContaining({ pane_id: 'hc:t1', agent: 'claude', agent_session: { agent: 'claude', kind: 'id', value: 'ccr12345-0000' } }),
                    ])
                );
            } finally {
                child.kill();
            }
        });
    });

    describe('on Windows, where hc names the shell whatever runs in it', () => {
        let procs: Map<number, ProcessInfo>;
        const now = Date.now();
        const PS = 'C:\\windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe';
        const proc = (pid: number, ppid: number, command: string) => procs.set(pid, { ppid, start: now - 10_000, command, argv: windowsArgv(command) });
        const shell = (address: string, pid: number) =>
            term(address, {
                labels: { 'herdr.space': 'sp1' },
                argv: ['powershell.exe', '-NoExit'],
                pid,
                foreground: { pid, name: 'powershell.exe', argv: [PS, '-NoExit'], cwd: 'C:\\work\\app' },
            });
        const make = (platform: NodeJS.Platform) =>
            new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                home: dir,
                appSocket: path.join(dir, 'app.sock'),
                claudeConfigDirs: () => [],
                processes: async () => new Map(procs),
                platform,
            });

        beforeEach(() => {
            procs = new Map();
            // A live pid, so its session file counts.
            const claude = process.pid;
            fs.mkdirSync(path.join(dir, '.claude', 'sessions'), { recursive: true });
            fs.writeFileSync(
                path.join(dir, '.claude', 'sessions', `${claude}.json`),
                JSON.stringify({ pid: claude, sessionId: 'win12345-0000', cwd: 'C:\\work\\app' })
            );
            proc(500, 1, PS);
            proc(501, 500, 'C:\\windows\\system32\\conhost.exe 0x4');
            proc(claude, 500, '"C:\\Users\\me\\.local\\bin\\claude.exe" --model opus');
            proc(600, 1, PS);
            proc(601, 600, '"C:\\Program Files\\nodejs\\node.exe" "C:\\Users\\me\\AppData\\Roaming\\npm\\node_modules\\@openai\\codex\\bin\\codex.js"');
            proc(700, 1, PS);
            proc(701, 700, 'C:\\windows\\system32\\conhost.exe 0x4');
            core.terminals.set('t1', shell('t1', 500));
            core.terminals.set('t2', shell('t2', 600));
            core.terminals.set('t3', shell('t3', 700));
        });

        it('finds the agent under the shell, and its Claude session', async () => {
            source = make('win32');
            await vi.waitFor(
                async () =>
                    expect((await source.snapshot()).panes).toEqual(
                        expect.arrayContaining([
                            expect.objectContaining({
                                pane_id: 'hc:t1',
                                agent: 'claude',
                                agent_session: { agent: 'claude', kind: 'id', value: 'win12345-0000' },
                            }),
                            expect.objectContaining({ pane_id: 'hc:t2', agent: 'codex' }),
                            expect.objectContaining({ pane_id: 'hc:t3', agent: null, agent_session: null }),
                        ])
                    ),
                { timeout: 2_000, interval: 50 }
            );
            const info = (await source.call('pane.process_info', { pane_id: 'hc:t1' }, 2_000)) as {
                process_info: { shell_pid: number; foreground_process_group_id: number };
            };
            expect(info.process_info).toMatchObject({ shell_pid: 500, foreground_process_group_id: process.pid });
            const idle = (await source.call('pane.process_info', { pane_id: 'hc:t3' }, 2_000)) as {
                process_info: { shell_pid: number; foreground_process_group_id: number };
            };
            expect(idle.process_info).toMatchObject({ shell_pid: 700, foreground_process_group_id: 700 });
            const got = (await source.call('pane.get', { pane_id: 'hc:t1' }, 2_000)) as { pane: { agent: string } };
            expect(got.pane.agent).toBe('claude');
            await expect(source.call('agent.start', { pane_id: 'hc:t1', kind: 'claude' }, 2_000)).rejects.toThrow(/not an available shell/);
        });

        it('names the thread a Codex under the shell was resumed on, from the process list (Discord: lwaay)', async () => {
            const id = '01a2f3b4-c5d6-7e8f-9a0b-1c2d3e4f5a6b';
            proc(900, 1, PS);
            proc(
                901,
                900,
                `"C:\\Program Files\\nodejs\\node.exe" "C:\\Users\\me\\AppData\\Roaming\\npm\\node_modules\\@openai\\codex\\bin\\codex.js" resume ${id}`
            );
            core.terminals.set('t5', shell('t5', 900));
            source = make('win32');
            await vi.waitFor(
                async () =>
                    expect((await source.snapshot()).panes).toEqual(
                        expect.arrayContaining([
                            expect.objectContaining({ pane_id: 'hc:t5', agent: 'codex', agent_session: expect.objectContaining({ value: id }) }),
                        ])
                    ),
                // The finder looks at processes at most every 5s, the first time before the list is in.
                { timeout: 8_000, interval: 100 }
            );
        }, 10_000);

        it('names the processes of an agy under the shell, whose log says its conversation (Discord: sukkk)', async () => {
            proc(800, 1, PS);
            proc(801, 800, 'C:\\windows\\system32\\conhost.exe 0x4');
            proc(802, 800, '"C:\\Users\\me\\AppData\\Local\\Programs\\agy\\agy.exe"');
            proc(803, 802, '"C:\\Users\\me\\AppData\\Local\\Programs\\agy\\rg.exe" --files');
            core.terminals.set('t4', shell('t4', 800));
            source = make('win32');
            await vi.waitFor(
                async () =>
                    expect((await source.snapshot()).panes).toEqual(expect.arrayContaining([expect.objectContaining({ pane_id: 'hc:t4', agent: 'agy' })])),
                { timeout: 2_000, interval: 50 }
            );
            const found = source.agentProcesses('agy');
            expect([...found.keys()]).toEqual(['hc:t4']);
            expect(
                found
                    .get('hc:t4')!
                    .map(p => p.pid)
                    .sort()
            ).toEqual([800, 801, 802, 803]);
            expect(found.get('hc:t4')!.find(p => p.pid === 802)!.start).toBe(now - 10_000);
            expect(source.agentProcesses('codex').has('hc:t4')).toBe(false);
        });

        it("doesn't give a new pi under the shell its folder's older session, and takes the one --session names (GitHub: alma-releases#568)", async () => {
            const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--C--work-app--');
            fs.mkdirSync(sessions, { recursive: true });
            const old = path.join(sessions, '2026-11-18T08-00-00-000Z_01a1ee47-old.jsonl');
            fs.writeFileSync(old, '{"type":"session"}\n');
            fs.utimesSync(old, (now - 600_000) / 1000, (now - 600_000) / 1000);
            const cli =
                '"C:\\Program Files\\nodejs\\node.exe" "C:\\Users\\me\\AppData\\Roaming\\npm\\node_modules\\@earendil-works\\pi-coding-agent\\dist\\bundle\\cli.js"';
            proc(800, 1, PS);
            proc(801, 800, cli);
            proc(900, 1, PS);
            proc(901, 900, `${cli} --session "C:\\Users\\me\\.pi\\agent\\sessions\\--C--work-app--\\2026-11-19T10-00-00-000Z_01a1f2b5-new.jsonl"`);
            // Each alone in its folder, where a pi Alma found running is given the last-written session.
            for (const [t, pid, want] of [
                ['t4', 800, null],
                ['t5', 900, { agent: 'pi', kind: 'id', value: '01a1f2b5-new' }],
            ] as const) {
                core.terminals.clear();
                core.terminals.set(t, shell(t, pid));
                source = make('win32');
                const pane = async () =>
                    (await source.snapshot()).panes.find(p => (p as { pane_id: string }).pane_id === `hc:${t}`) as
                        | { agent?: string; agent_session?: unknown }
                        | undefined;
                await vi.waitFor(async () => expect((await pane())?.agent).toBe('pi'), { timeout: 2_000, interval: 50 });
                await new Promise(r => setTimeout(r, 100));
                expect((await pane())?.agent_session ?? null).toEqual(want);
            }
        });

        it('finds a pi under the shell, which only its process title names, and its session (Discord: dahu_tutu)', async () => {
            const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--C--work-app--');
            fs.mkdirSync(sessions, { recursive: true });
            const stamp = new Date().toISOString().replace(/[:.]/g, '-');
            fs.writeFileSync(path.join(sessions, `${stamp}_01a1969c-4dec-777c-9335-e9db1ee5b554.jsonl`), '{"type":"session"}\n');
            proc(800, 1, PS);
            proc(
                801,
                800,
                '"C:\\Program Files\\nodejs\\node.exe" "C:\\Users\\me\\AppData\\Roaming\\npm\\node_modules\\@earendil-works\\pi-coding-agent\\dist\\bundle\\cli.js"'
            );
            core.terminals.set('t4', shell('t4', 800));
            source = make('win32');
            await vi.waitFor(
                async () =>
                    expect((await source.snapshot()).panes).toEqual(
                        expect.arrayContaining([
                            expect.objectContaining({
                                pane_id: 'hc:t4',
                                agent: 'pi',
                                agent_session: { agent: 'pi', kind: 'id', value: '01a1969c-4dec-777c-9335-e9db1ee5b554' },
                            }),
                        ])
                    ),
                { timeout: 2_000, interval: 50 }
            );
        });

        describe("a Claude turn, read from its transcript (hc reports no status for what's under the shell)", () => {
            // A real session id, which the transcript is found by.
            const sid = 'c1a0de00-0000-4000-8000-00000000c1a0';
            const T = Date.parse('2026-11-09T10:00:00.000Z');
            const at = (ms: number) => new Date(T + ms).toISOString();
            let transcript: string;
            const sessionFile = () => path.join(dir, '.claude', 'sessions', `${process.pid}.json`);
            const writeTranscript = (...lines: object[]) => {
                fs.writeFileSync(transcript, lines.map(l => JSON.stringify(l)).join('\n') + '\n');
                // Written now, while Alma watches: a turn that ends is done, not idle.
                fs.utimesSync(transcript, new Date(), new Date(Date.now() + 1_000));
            };
            const prompt = { type: 'user', timestamp: at(0), message: { role: 'user', content: 'fix the build' } };
            const answer = {
                type: 'assistant',
                timestamp: at(30_000),
                message: { role: 'assistant', stop_reason: 'end_turn', content: [{ type: 'text', text: 'Fixed.' }] },
            };
            const ended = { type: 'system', subtype: 'turn_duration', timestamp: at(30_100) };
            const statusOf = async (address: string) =>
                ((await source.snapshot()).panes as { pane_id: string; agent_status: string }[]).find(p => p.pane_id === `hc:${address}`)?.agent_status;
            const settle = async (address: string, want: string) =>
                vi.waitFor(async () => expect(await statusOf(address)).toBe(want), { timeout: 2_000, interval: 50 });

            beforeEach(() => {
                const project = path.join(dir, '.claude', 'projects', 'C--work-app');
                fs.mkdirSync(project, { recursive: true });
                transcript = path.join(project, `${sid}.jsonl`);
                writeTranscript(prompt);
                fs.writeFileSync(sessionFile(), JSON.stringify({ pid: process.pid, sessionId: sid, cwd: 'C:\\work\\app' }));
                source = make('win32');
            });

            it('is done after the turn even when the person then runs /model or a ! command', async () => {
                await settle('t1', 'working');
                writeTranscript(
                    prompt,
                    answer,
                    ended,
                    {
                        type: 'user',
                        isMeta: true,
                        timestamp: at(40_000),
                        message: { role: 'user', content: '<local-command-caveat>Caveat: run directly in Claude Code</local-command-caveat>' },
                    },
                    {
                        type: 'user',
                        timestamp: at(40_000),
                        message: { role: 'user', content: '<command-name>/model</command-name>\n<command-message>model</command-message>' },
                    },
                    {
                        type: 'user',
                        timestamp: at(40_100),
                        message: { role: 'user', content: '<local-command-stdout>Set model to opus</local-command-stdout>' },
                    },
                    { type: 'user', timestamp: at(50_000), message: { role: 'user', content: '<bash-input>dir</bash-input>' } },
                    {
                        type: 'user',
                        timestamp: at(50_200),
                        message: { role: 'user', content: '<bash-stdout>build  src</bash-stdout><bash-stderr></bash-stderr>' },
                    }
                );
                await settle('t1', 'done');
            });

            it("is done when Claude's session file says it is idle since the line read as working", async () => {
                // A turn that ended in a way the transcript doesn't say (an API error, a version that writes it otherwise).
                writeTranscript(prompt, { ...answer, message: { ...answer.message, stop_reason: 'stop_sequence', model: '<synthetic>' } });
                const say = (status: string, since: number) =>
                    fs.writeFileSync(
                        sessionFile(),
                        JSON.stringify({ pid: process.pid, sessionId: sid, cwd: 'C:\\work\\app', status, statusUpdatedAt: T + since })
                    );
                say('busy', 1);
                await settle('t1', 'working');
                // Idle since before the line: that was the turn before this one.
                say('idle', -5_000);
                await new Promise(r => setTimeout(r, 100));
                expect(await statusOf('t1')).toBe('working');
                say('idle', 31_000);
                await settle('t1', 'done');
            });

            it('reads a session file Claude left torn (`…}}`)', async () => {
                fs.writeFileSync(
                    sessionFile(),
                    JSON.stringify({ pid: process.pid, sessionId: sid, cwd: 'C:\\work\\app', status: 'idle', statusUpdatedAt: T + 31_000 }) + '}'
                );
                writeTranscript(prompt, { ...answer, message: { ...answer.message, stop_reason: 'stop_sequence', model: '<synthetic>' } });
                await vi.waitFor(
                    async () =>
                        expect((await source.snapshot()).panes).toEqual(
                            expect.arrayContaining([
                                expect.objectContaining({ pane_id: 'hc:t1', agent_status: 'done', agent_session: { agent: 'claude', kind: 'id', value: sid } }),
                            ])
                        ),
                    { timeout: 2_000, interval: 50 }
                );
            });
        });

        it('leaves a shell in front alone elsewhere, where hc follows the foreground', async () => {
            source = make('darwin');
            await source.snapshot();
            await new Promise(r => setTimeout(r, 100));
            for (const p of (await source.snapshot()).panes as { agent: string | null }[]) expect(p.agent).toBeNull();
        });
    });

    describe('status from the transcript, where hc reports none', () => {
        const sid = 'a7a71234-0000-4000-8000-000000000001';
        let file: string;
        const write = (...lines: object[]) => fs.writeFileSync(file, lines.map(l => JSON.stringify(l)).join('\n') + '\n');
        const statusOf = async () => ((await source.snapshot()).panes as { pane_id: string; agent_status: string }[])[0]?.agent_status;
        const ago = (ms: number) => new Date(Date.now() - ms);
        const labels = { 'herdr.space': 'sp1' };

        beforeEach(() => {
            fs.mkdirSync(path.join(dir, '.claude', 'sessions'), { recursive: true });
            fs.writeFileSync(path.join(dir, '.claude', 'sessions', '42.json'), JSON.stringify({ pid: 42, sessionId: sid }));
            const project = path.join(dir, '.claude', 'projects', '-work-app');
            fs.mkdirSync(project, { recursive: true });
            file = path.join(project, `${sid}.jsonl`);
            core.terminals.set('t1', claude('t1', { labels, status: null }));
        });

        it('is working while Claude answers, and done when the turn ends', async () => {
            write({ type: 'user', message: { role: 'user', content: 'fix it' } });
            expect(await statusOf()).toBe('working');
            write(
                { type: 'user', message: { role: 'user', content: 'fix it' } },
                { type: 'assistant', message: { role: 'assistant', stop_reason: 'end_turn', content: [{ type: 'text', text: 'Fixed.' }] } },
                { type: 'system', subtype: 'turn_duration' }
            );
            // A different mtime is what tells the source to read again.
            fs.utimesSync(file, new Date(), new Date(Date.now() + 1_000));
            expect(await statusOf()).toBe('done');
        });

        it('reads the turn again when the transcript grows with its mtime where it was, as Windows leaves a file a program holds open (X: Suxinnai_)', async () => {
            // Codex holds its rollout open on Windows: lines are added while
            // the mtime keeps the file's creation time, and the status stayed
            // "working" with an approval on screen, so Chat never asked.
            const at = ago(10_000);
            write({ type: 'user', message: { role: 'user', content: 'fix it' } });
            fs.utimesSync(file, at, at);
            expect(await statusOf()).toBe('working');
            write(
                { type: 'user', message: { role: 'user', content: 'fix it' } },
                {
                    type: 'assistant',
                    message: { role: 'assistant', stop_reason: 'tool_use', content: [{ type: 'tool_use', id: 'q1', name: 'AskUserQuestion', input: {} }] },
                }
            );
            fs.utimesSync(file, at, at);
            expect(await statusOf()).toBe('blocked');
            write(
                { type: 'user', message: { role: 'user', content: 'fix it' } },
                { type: 'assistant', message: { role: 'assistant', stop_reason: 'end_turn', content: [{ type: 'text', text: 'Fixed.' }] } },
                { type: 'system', subtype: 'turn_duration' }
            );
            fs.utimesSync(file, at, at);
            // Seen to change while Alma watched: done, not a turn from before.
            expect(await statusOf()).toBe('done');
        });

        it('is idle for a turn that ended before Alma was watching', async () => {
            write({ type: 'system', subtype: 'turn_duration' });
            fs.utimesSync(file, ago(3_600_000), ago(3_600_000));
            expect(await statusOf()).toBe('idle');
        });

        it('is blocked when a tool waits and the screen asks to allow it', async () => {
            write({ type: 'assistant', message: { role: 'assistant', stop_reason: 'tool_use', content: [{ type: 'tool_use', name: 'Bash' }] } });
            fs.utimesSync(file, ago(5_000), ago(5_000));
            core.readText =
                ' Bash command\n   rm -rf build\n Do you want to proceed?\n ❯ 1. Yes\n   2. Yes, and don’t ask again\n   3. No, and tell Claude what to do differently (esc)\n';
            expect(await statusOf()).toBe('working');
            await vi.waitFor(async () => expect(await statusOf()).toBe('blocked'), { timeout: 2_000, interval: 50 });
            expect(((await source.snapshot()).panes as { blocked_kind?: string }[])[0]?.blocked_kind).toBe('approve');
        });

        it('is blocked on a question Claude asks, and says it asks', async () => {
            write({
                type: 'assistant',
                message: { role: 'assistant', stop_reason: 'tool_use', content: [{ type: 'tool_use', id: 'q1', name: 'AskUserQuestion', input: {} }] },
            });
            const p = ((await source.snapshot()).panes as { agent_status: string; blocked_kind?: string }[])[0];
            expect(p).toMatchObject({ agent_status: 'blocked', blocked_kind: 'ask' });
        });

        it("keeps hc's own status when it has one", async () => {
            write({ type: 'user', message: { role: 'user', content: 'fix it' } });
            core.terminals.set('t1', claude('t1', { labels, status: { app: 'claude-code', state: 'blocked' } }));
            expect(await statusOf()).toBe('blocked');
        });

        it('is blocked when pi says it is working but its screen asks to allow a tool (→ Yes / No)', async () => {
            const piTerm = () =>
                term('t1', { labels, status: { app: 'pi', state: 'working' }, foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/work/app' } });
            core.terminals.set('t1', piTerm());
            core.readText = [
                ' Allow bash?',
                ' rm -rf build/',
                '',
                ' → Yes',
                '   No',
                '',
                ' ↑↓ navigate  enter select  escape/ctrl+c cancel',
                '',
                '─'.repeat(40),
                '~/work/app',
            ].join('\n');
            await vi.waitFor(
                async () => {
                    core.terminals.set('t1', piTerm());
                    expect(await statusOf()).toBe('blocked');
                },
                { timeout: 2_000, interval: 50 }
            );
            expect(((await source.snapshot()).panes as { blocked_kind?: string }[])[0]?.blocked_kind).toBe('approve');
        });

        it("reads what Hermes does off its screen: it tells hc nothing (X: @0x0000001b)", async () => {
            const shot = (name: string) =>
                fs.readFileSync(path.join(__dirname, '..', '..', 'server-go', 'internal', 'herdr', 'testdata', 'hermes-screens', `${name}.txt`), 'utf8');
            const look = async (name: string, status: string) => {
                core.readText = shot(name);
                await vi.waitFor(
                    async () => {
                        core.terminals.set(
                            't1',
                            term('t1', { labels, status: null, foreground: { pid: 0, name: 'hermes', argv: ['hermes'], cwd: '/work/app' } })
                        );
                        expect(await statusOf()).toBe(status);
                    },
                    { timeout: 4_000, interval: 50 }
                );
            };
            await look('working', 'working');
            await look('approval', 'blocked');
            expect(((await source.snapshot()).panes as { blocked_kind?: string }[])[0]?.blocked_kind).toBe('approve');
            await look('idle', 'done');
        }, 15_000);

        it('leaves a working pi working when its screen asks nothing', async () => {
            core.terminals.set(
                't1',
                term('t1', { labels, status: { app: 'pi', state: 'working' }, foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/work/app' } })
            );
            core.readText = ' Working... (escape to interrupt)\n────\n> \n────\n~/work/app\n';
            expect(await statusOf()).toBe('working');
            await expect.poll(() => core.calls.filter(c => c.method === 'terminal.read').length).toBeGreaterThan(0);
            await new Promise(r => setTimeout(r, 20));
            expect(await statusOf()).toBe('working');
        });
    });

    describe('the status hc keeps after the agent left for its shell (herdrdev/herdr-core#57)', () => {
        const left = () => term('t1', { labels: { 'herdr.space': 'sp1' }, pid: 10, status: { app: 'claude-code', state: 'done' } });
        const agentOf = async () => ((await source.snapshot()).panes as { agent: string | null }[])[0]?.agent;
        const make = (platform: NodeJS.Platform, procs: Map<number, ProcessInfo>) =>
            new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                home: dir,
                appSocket: path.join(dir, 'app.sock'),
                claudeConfigDirs: () => [],
                processes: async () => new Map(procs),
                platform,
            });

        it('is dropped when the shell is in front again', async () => {
            source = make('darwin', new Map());
            core.terminals.set('t1', left());
            expect(await agentOf()).toBeNull();
        });

        it('is dropped on Windows once the process list shows nothing under the shell', async () => {
            const procs = new Map<number, ProcessInfo>([[10, { ppid: 1, start: Date.now() - 10_000, command: 'powershell.exe' }]]);
            source = make('win32', procs);
            core.terminals.set('t1', left());
            await vi.waitFor(async () => expect(await agentOf()).toBeNull(), { timeout: 2_000, interval: 50 });
        });

        it('is kept on Windows while the agent still runs under the shell', async () => {
            const procs = new Map<number, ProcessInfo>([
                [10, { ppid: 1, start: Date.now() - 10_000, command: 'powershell.exe' }],
                [
                    11,
                    {
                        ppid: 10,
                        start: Date.now() - 5_000,
                        command: '"C:\\Users\\me\\.local\\bin\\claude.exe"',
                        argv: ['C:\\Users\\me\\.local\\bin\\claude.exe'],
                    },
                ],
            ]);
            source = make('win32', procs);
            core.terminals.set('t1', left());
            await source.snapshot();
            await new Promise(r => setTimeout(r, 200));
            expect(await agentOf()).toBe('claude');
        });

        it('skips process polling on Windows when no live local terminals exist and backs off unchanged bare idle shells (Discord: minori)', async () => {
            let now = 1_000_000_000_000;
            const nowSpy = vi.spyOn(Date, 'now').mockImplementation(() => now);
            let procAsks = 0;
            const procs = new Map<number, ProcessInfo>([[500, { ppid: 1, start: now - 10_000, command: 'pwsh.exe', argv: ['pwsh.exe'] }]]);
            try {
                source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
                    home: dir,
                    appSocket: path.join(dir, 'app.sock'),
                    claudeConfigDirs: () => [],
                    processes: async () => {
                        procAsks++;
                        return new Map(procs);
                    },
                    platform: 'win32',
                });

                // Remote/WSL and exited terminals never trigger local Windows process enumeration.
                core.terminals.set(
                    'wsl-ubuntu/t1',
                    term('wsl-ubuntu/t1', {
                        labels: { 'herdr.space': 'sp1' },
                        pid: 10,
                        title: 'bash',
                        foreground: { pid: 10, name: 'bash', argv: ['bash'], cwd: '/home/u' },
                        status: { app: 'claude', state: 'done' },
                    })
                );
                core.terminals.set(
                    't0',
                    term('t0', {
                        state: 'exited',
                        pid: 20,
                        title: 'pwsh',
                        foreground: { pid: 20, name: 'pwsh.exe', argv: ['pwsh.exe'], cwd: 'C:\\w' },
                        status: { app: 'codex', state: 'done' },
                    })
                );
                await source.snapshot();
                expect(procAsks).toBe(0);

                // Changing a remote terminal's title does not poll local Windows processes.
                core.terminals.get('wsl-ubuntu/t1')!.title = 'vim';
                now += 6_000;
                await source.snapshot();
                expect(procAsks).toBe(0);

                // A bare idle local Windows shell polls once, then backs off to 30s (no 6s polling).
                core.terminals.clear();
                core.terminals.set(
                    't1',
                    term('t1', {
                        pid: 500,
                        title: 'pwsh',
                        foreground: { pid: 500, name: 'pwsh.exe', argv: ['pwsh.exe'], cwd: 'C:\\w' },
                    })
                );
                now = 1_000_000_010_000;
                await source.snapshot();
                expect(procAsks).toBe(1);
                // Flush the async process list resolution so processes.size > 0.
                await new Promise(r => setImmediate(r));

                for (let dt = 2_000; dt <= 28_000; dt += 2_000) {
                    now = 1_000_000_010_000 + dt;
                    await source.snapshot();
                    expect(procAsks).toBe(1);
                }

                now = 1_000_000_040_000;
                await source.snapshot();
                expect(procAsks).toBe(2);

                // A title change wakes immediately (750ms force throttle).
                now = 1_000_000_042_000;
                core.terminals.get('t1')!.title = 'Claude Code';
                await source.snapshot();
                expect(procAsks).toBe(3);
            } finally {
                nowSpy.mockRestore();
            }
        });
    });

    it('reads Windows command lines and process lists', () => {
        expect(windowsArgv('"C:\\Program Files\\nodejs\\node.exe" "C:\\a b\\cli.js" -p x')).toEqual([
            'C:\\Program Files\\nodejs\\node.exe',
            'C:\\a b\\cli.js',
            '-p',
            'x',
        ]);
        expect(windowsArgv('a\\\\"b c" d\\e "q\\"t"')).toEqual(['a\\b c', 'd\\e', 'q"t']);
        const procs = parseWindowsProcesses('4\t0\t0\t\r\n812\t4\t1793565094285\t"C:\\x\\claude.exe" --resume\r\nnoise\n');
        expect(procs.get(812)).toEqual({ ppid: 4, start: 1793565094285, command: '"C:\\x\\claude.exe" --resume', argv: ['C:\\x\\claude.exe', '--resume'] });
        expect(procs.get(4)?.command).toBe('');
        expect(isClaudeCommand('', ['C:\\Users\\me\\.local\\bin\\claude.exe'])).toBe(true);
        expect(isClaudeCommand('', ['C:\\Program Files\\nodejs\\node.exe', 'C:\\npm\\node_modules\\@anthropic-ai\\claude-code\\cli.js'])).toBe(true);
    });

    it('checks a Codex session label an older Alma wrote once more, and replaces it when wrong (Discord: mars_chat)', async () => {
        const asked: (string | null | undefined)[][] = [];
        const codex = {
            find: (panes: { pane_id: string; agent_session?: { value?: string } | null }[]) => {
                asked.push(panes.map(p => p.agent_session?.value));
                return panes.some(p => p.pane_id === 't1' && !p.agent_session) ? [{ paneId: 't1', sessionId: 'right' }] : [];
            },
        };
        source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), { home: dir, appSocket: path.join(dir, 'app.sock'), codex });
        const fg = { pid: 7, name: 'codex', argv: ['codex'], cwd: '/work/app' };
        core.terminals.set('t1', term('t1', { labels: { 'herdr.space': 'sp1', 'alma.session': 'codex:id:wrong' }, foreground: fg }));
        core.terminals.set(
            't2',
            term('t2', { labels: { 'herdr.space': 'sp1', 'alma.session': 'codex:id:kept', 'alma.session.by': 'codex-3' }, foreground: fg })
        );
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        // The old label is not trusted; the current one is.
        expect(asked[0]).toEqual(expect.arrayContaining([undefined, 'kept']));
        expect(snap.panes).toEqual(
            expect.arrayContaining([
                expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'codex', kind: 'id', value: 'right' } }),
                expect.objectContaining({ pane_id: 'hc:t2', agent_session: { agent: 'codex', kind: 'id', value: 'kept' } }),
            ])
        );
        // The label goes to hc without waiting for the answer.
        await expect
            .poll(() => core.calls.filter(c => c.method === 'terminal.label').map(c => c.params))
            .toEqual([{ terminal: 't1', labels: { 'alma.session': 'codex:id:right', 'alma.session.by': 'codex-3' } }]);
    });

    it("finds a remote machine's Codex thread on that machine and copies its transcript here", async () => {
        const sid = '019a5e2c-1111-7222-8333-944455556666';
        const now = new Date();
        const pad = (n: number) => String(n).padStart(2, '0');
        const rollout = `/home/u/.codex/sessions/${now.getFullYear()}/${pad(now.getMonth() + 1)}/${pad(now.getDate())}/rollout-x-${sid}.jsonl`;
        const meta = {
            type: 'session_meta',
            payload: { id: sid, cwd: '/home/u/proj', timestamp: new Date(Date.now() - 20_000).toISOString(), originator: 'codex-tui' },
        };
        const body = `${JSON.stringify(meta)}\n`;
        const asked: string[][] = [];
        const lines: string[] = [];
        source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            mirrorDir: path.join(dir, 'machines'),
            // This machine's finder never sees the other machine's terminal.
            codex: { find: panes => (asked.push(panes.map(p => p.pane_id)), []) },
            machineExec: async (machine, line) => {
                lines.push(`${machine}: ${line.split('\n')[0]}`);
                const ok = (s: string) => ({ code: 0, stdout: Buffer.from(s) });
                if (line.includes('pgrep codex'))
                    return ok(
                        [
                            `now ${Math.floor(Date.now() / 1000)}`,
                            'home /home/u',
                            'P 501 00:30 codex HC_TERMINAL_ID=t7',
                            'L p501',
                            `L n${rollout}`,
                            `F ${Math.floor(Date.now() / 1000)} ${body.length} ${rollout}`,
                        ].join('\n')
                    );
                if (line.startsWith('head -n 1')) return ok(body);
                if (line.includes('ls -t')) return ok(`N ${rollout}\n`);
                if (line.includes('tail -c +1 ')) return ok(`${body.length}\n${body}`);
                return { code: 127, stdout: Buffer.alloc(0) };
            },
        });
        const fg = { pid: 501, name: 'codex', argv: ['codex'], cwd: '/home/u/proj' };
        core.terminals.set('box/t7', term('box/t7', { labels: { 'herdr.space': 'sp1' }, cwd: '/home/u/proj', foreground: fg }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        await vi.waitFor(
            async () =>
                expect((await source.snapshot()).panes).toEqual([
                    expect.objectContaining({ pane_id: 'hc:box/t7', agent: 'codex', agent_session: { agent: 'codex', kind: 'id', value: sid } }),
                ]),
            { timeout: 4_000, interval: 50 }
        );
        expect(asked.flat()).not.toContain('box/t7');
        await expect
            .poll(() => core.calls.filter(c => c.method === 'terminal.label').map(c => c.params))
            .toEqual([{ terminal: 'box/t7', labels: { 'alma.session': `codex:id:${sid}`, 'alma.session.by': 'codex-3' } }]);

        const copy = await source.remoteTranscript('box/t7', 'codex', sid);
        expect(copy).toEqual({ file: expect.stringContaining(path.join(dir, 'machines', 'box')), home: '/home/u' });
        expect(fs.readFileSync((copy as { file: string }).file, 'utf8')).toBe(body);
        expect(lines.every(l => l.startsWith('box: '))).toBe(true);
        expect(source.machineUnreadable('t1')).toBeNull();
        expect(source.machineUnreadable('box/t7')).toBe(false);
    });

    it("finds a remote machine's omp session in that machine's ~/.omp and gives it as a pi session, its transcript copied here", async () => {
        const sid = '01a1dd56-b194-77fb-b7bb-a033d7a19258';
        const begun = new Date(Date.now() - 5_000).toISOString().replace(/[:.]/g, '-');
        const file = `/home/u/.omp/agent/sessions/-proj/${begun}_${sid}.jsonl`;
        const body = `${JSON.stringify({ type: 'session', id: sid, cwd: '/home/u/proj' })}\n`;
        source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            mirrorDir: path.join(dir, 'machines'),
            machineExec: async (_machine, line) => {
                const ok = (s: string) => ({ code: 0, stdout: Buffer.from(s) });
                if (line.includes('pgrep codex'))
                    return ok(
                        [
                            `now ${Math.floor(Date.now() / 1000)}`,
                            'home /home/u',
                            'real /home/u',
                            'tmp /tmp',
                            'E 601 00:06',
                            `S ${Math.floor(Date.now() / 1000)} ${body.length} ${file}`,
                        ].join('\n')
                    );
                if (line.includes('.omp/agent/sessions') && line.includes('ls -t')) return ok(`N ${file}\n`);
                if (line.includes('tail -c +1 ')) return ok(`${body.length}\n${body}`);
                return { code: 127, stdout: Buffer.alloc(0) };
            },
        });
        const fg = { pid: 601, name: 'omp', argv: ['omp'], cwd: '/home/u/proj' };
        core.terminals.set('box/t9', term('box/t9', { labels: { 'herdr.space': 'sp1' }, cwd: '/home/u/proj', foreground: fg }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        await vi.waitFor(
            async () =>
                expect((await source.snapshot()).panes).toEqual([
                    expect.objectContaining({ pane_id: 'hc:box/t9', agent: 'omp', agent_session: { agent: 'pi', kind: 'id', value: sid } }),
                ]),
            { timeout: 4_000, interval: 50 }
        );
        await expect
            .poll(() => core.calls.filter(c => c.method === 'terminal.label').map(c => c.params))
            .toEqual([{ terminal: 'box/t9', labels: { 'alma.session': `omp:id:${sid}` } }]);
        const copy = await source.remoteTranscript('box/t9', 'pi', sid);
        expect(fs.readFileSync((copy as { file: string }).file, 'utf8')).toBe(body);
    });

    it('says when it cannot read the machine a terminal is on', async () => {
        source = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            mirrorDir: path.join(dir, 'machines'),
            machineExec: async () => {
                throw new Error('needs_update');
            },
        });
        const fg = { pid: 501, name: 'codex', argv: ['codex'], cwd: 'C:\\proj' };
        core.terminals.set('win/t1', term('win/t1', { labels: { 'herdr.space': 'sp1' }, foreground: fg }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        await source.snapshot();
        expect(source.machineUnreadable('win/t1')).toBe(true);
        expect(await source.remoteTranscript('win/t1', 'codex', '019a5e2c-1111-7222-8333-944455556666')).toEqual({ error: 'remote_unavailable' });
    });

    it('finds the session a resumed pi is in: the one written to last in its folder', async () => {
        const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        const old = path.join(sessions, '2026-10-01T08-00-00-000Z_old-one.jsonl');
        const resumed = path.join(sessions, '2026-10-02T08-00-00-000Z_resumed.jsonl');
        fs.writeFileSync(old, '');
        fs.writeFileSync(resumed, '');
        fs.utimesSync(old, new Date('2026-10-01T09:00:00Z'), new Date('2026-10-01T09:00:00Z'));
        core.terminals.set('t1', term('t1', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 0, name: 'pi', argv: ['pi', '-c'], cwd: '/work/app' } }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'resumed' } })]);
    });

    it("finds an omp's (oh-my-pi's) session under ~/.omp and gives it as a pi session, which the chat reads (X: OrangeTimon)", async () => {
        // A folder outside home and the temp folder: omp names it as pi does.
        const sessions = path.join(dir, '.omp', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        const id = '01a1dd56-b194-77fb-b7bb-a033d7a19258';
        const file = path.join(sessions, `2026-11-15T03-53-28-724Z_${id}.jsonl`);
        fs.writeFileSync(file, '{"type":"session","version":3}\n');
        // A pi session in the same folder is not the omp's.
        const pi = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(pi, { recursive: true });
        fs.writeFileSync(path.join(pi, '2026-11-15T04-00-00-000Z_pi-one.jsonl'), '');
        core.terminals.set('t1', term('t1', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 0, name: 'omp', argv: ['omp', '-c'], cwd: '/work/app' } }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent: 'omp', agent_session: { agent: 'pi', kind: 'id', value: id } })]);
        await vi.waitFor(() => expect(core.terminals.get('t1')?.labels?.['alma.session']).toBe(`omp:id:${id}`));
        expect(findPiTranscript('id', id, dir)).toBe(file);
    });

    it('moves a pi seen before it wrote its session to the one it then begins, off the older one it was guessed into', async () => {
        const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        fs.writeFileSync(path.join(sessions, '2026-10-01T08-00-00-000Z_old-one.jsonl'), '');
        core.terminals.set('t1', term('t1', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/work/app' } }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        // pi writes no file until the first message: alone in the folder, it is guessed into the old one.
        let snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'old-one' } })]);
        const stamp = new Date().toISOString().replace(/:/g, '-').replace('.', '-');
        fs.writeFileSync(path.join(sessions, `${stamp}_its-own.jsonl`), '');
        snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'its-own' } })]);
        await expect
            .poll(() => core.calls.filter(c => c.method === 'terminal.label').map(c => c.params))
            .toEqual([
                { terminal: 't1', labels: { 'alma.session': 'pi:id:old-one' } },
                { terminal: 't1', labels: { 'alma.session': 'pi:id:its-own' } },
            ]);
        // Found, it stays: no label again.
        await source.snapshot();
        expect(core.calls.filter(c => c.method === 'terminal.label')).toHaveLength(2);
    });

    it("keeps a pi in its session when another pi in its folder closes, not taking the closed one's talk as its /new", async () => {
        const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        const stamp = (at: number) => new Date(at).toISOString().replace(/:/g, '-').replace('.', '-');
        fs.writeFileSync(path.join(sessions, `${stamp(Date.now() - 3_600_000)}_first.jsonl`), '');
        const pi = (address: string, session: string) =>
            term(address, {
                labels: { 'herdr.space': 'sp1', 'alma.session': `pi:id:${session}` },
                foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/work/app' },
            });
        core.terminals.set('t1', pi('t1', 'first'));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        await source.snapshot();
        // A second pi comes up in the folder, in another pane, and talks.
        fs.writeFileSync(path.join(sessions, `${stamp(Date.now())}_second.jsonl`), '');
        core.terminals.set('t2', pi('t2', 'second'));
        let snap = await source.snapshot();
        expect(snap.panes).toEqual(
            expect.arrayContaining([
                expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'first' } }),
                expect.objectContaining({ pane_id: 'hc:t2', agent_session: { agent: 'pi', kind: 'id', value: 'second' } }),
            ])
        );
        // Its pane closes: the pi left alone in the folder stays in its own session.
        core.terminals.delete('t2');
        snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'first' } })]);
        expect(core.calls.filter(c => c.method === 'terminal.label')).toEqual([]);
    });

    it('keeps a pi in its session when Alma starts, not moving it to a later one nobody has written to since', async () => {
        const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        const stamp = (at: number) => new Date(at).toISOString().replace(/:/g, '-').replace('.', '-');
        fs.writeFileSync(path.join(sessions, `${stamp(Date.now() - 3_600_000)}_first.jsonl`), '');
        // An earlier pi's, begun and last written to before Alma started.
        const orphan = path.join(sessions, `${stamp(Date.now() - 30_000)}_orphan.jsonl`);
        fs.writeFileSync(orphan, '');
        fs.utimesSync(orphan, (Date.now() - 20_000) / 1000, (Date.now() - 20_000) / 1000);
        core.terminals.set(
            't1',
            term('t1', { labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:first' }, foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/work/app' } })
        );
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'first' } })]);
        expect(core.calls.filter(c => c.method === 'terminal.label')).toEqual([]);
    });

    it("doesn't guess a pi that came up while Alma watched, its start unknown, into an older session (GitHub: alma-releases#568)", async () => {
        const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        const old = path.join(sessions, '2026-10-01T08-00-00-000Z_old-one.jsonl');
        fs.writeFileSync(old, '');
        fs.utimesSync(old, (Date.now() - 600_000) / 1000, (Date.now() - 600_000) / 1000);
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        core.terminals.set('t0', term('t0', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/elsewhere' } }));
        await source.snapshot();
        await new Promise(r => setTimeout(r, 5));
        // Windows: no ps, so the new pi's start is unknown.
        core.terminals.set('t1', term('t1', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 0, name: 'pi', argv: ['pi'], cwd: '/work/app' } }));
        let snap = await source.snapshot();
        expect((snap.panes as { pane_id: string; agent_session?: unknown }[]).find(p => p.pane_id === 'hc:t1')?.agent_session ?? null).toBeNull();
        const stamp = new Date().toISOString().replace(/:/g, '-').replace('.', '-');
        fs.writeFileSync(path.join(sessions, `${stamp}_its-own.jsonl`), '');
        snap = await source.snapshot();
        expect((snap.panes as { pane_id: string; agent_session?: unknown }[]).find(p => p.pane_id === 'hc:t1')?.agent_session).toEqual({
            agent: 'pi',
            kind: 'id',
            value: 'its-own',
        });
    });

    it("puts a pi run with --session <file> in that session before it writes it, not the folder's last (GitHub: alma-releases#568)", async () => {
        const sessions = path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        fs.mkdirSync(sessions, { recursive: true });
        fs.writeFileSync(path.join(sessions, '2026-10-01T08-00-00-000Z_old-one.jsonl'), '');
        const file = path.join(sessions, '2026-11-19T10-00-00-000Z_launched.jsonl');
        core.terminals.set(
            't1',
            term('t1', {
                labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:old-one' },
                foreground: { pid: 0, name: 'pi', argv: ['pi', '--session', file], cwd: '/work/app' },
            })
        );
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect(snap.panes).toEqual([expect.objectContaining({ pane_id: 'hc:t1', agent_session: { agent: 'pi', kind: 'id', value: 'launched' } })]);
        await vi.waitFor(() => expect(core.terminals.get('t1')?.labels?.['alma.session']).toBe('pi:id:launched'));
    });

    describe('a pi run again in a pane an earlier pi left its label on', () => {
        const sessions = () => path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        const stamp = (at: number) => new Date(at).toISOString().replace(/:/g, '-').replace('.', '-');
        const write = (at: number, id: string, mtime = at) => {
            fs.mkdirSync(sessions(), { recursive: true });
            const file = path.join(sessions(), `${stamp(at)}_${id}.jsonl`);
            fs.writeFileSync(file, '{}\n');
            fs.utimesSync(file, mtime / 1000, mtime / 1000);
        };
        // The pi now in the pane began a moment ago, by ps.
        const pi = (argv: string[], started = Date.now() - 1_000) => {
            (source as unknown as { piStarts: Map<number, number | null> }).piStarts.set(4242, started);
            core.terminals.set(
                't1',
                term('t1', { labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:old-one' }, foreground: { pid: 4242, name: 'pi', argv, cwd: '/work/app' } })
            );
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        };
        const labels = () => core.calls.filter(c => c.method === 'terminal.label').map(c => c.params);
        const session = async () => (await source.snapshot()).panes[0]?.agent_session ?? null;

        it('drops the earlier session, so the chat shows the new pi empty, then follows the one it writes', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() - 30_000);
            pi(['node', '/opt/homebrew/bin/pi']);
            expect(await session()).toBeNull();
            await expect.poll(labels).toEqual([{ terminal: 't1', labels: { 'alma.session': '' } }]);
            // Still none while it has written nothing: not guessed back into the old one.
            expect(await session()).toBeNull();
            expect(labels()).toHaveLength(1);
            write(Date.now(), 'its-own');
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'its-own' });
        });

        it('keeps it for a pi run to resume it (pi -c)', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() - 30_000);
            pi(['pi', '-c']);
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'old-one' });
            expect(labels()).toEqual([]);
        });

        // pi's screen just after `/new`: the talk cleared, and nothing below the line but the composer and footer.
        const afterNew = [
            ' v1.5.0',
            ' escape interrupt · ctrl+c/ctrl+d clear/exit',
            '',
            ' ✓ New session started',
            '',
            ' Deepseek-V4.1-Flash · routing group > ~/work/app > main',
            '────────────────────────────────────────',
            '> ',
            '────────────────────────────────────────',
            '',
        ].join('\n');

        it('drops the session a pi left with /new before it writes the new one, then follows that (Discord: heliar0352)', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() - 30_000);
            pi(['pi'], Date.now() - 700_000);
            core.readText = afterNew;
            await expect.poll(session).toBeNull();
            await expect.poll(labels).toEqual([{ terminal: 't1', labels: { 'alma.session': '' } }]);
            // Not guessed back into the session it left while the new one has no file.
            expect(await session()).toBeNull();
            write(Date.now(), 'after-new');
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'after-new' });
            // Talked to, its screen moves on; it stays in the new one, not back
            // in the one it left, which this pi began too.
            core.readText = afterNew.replace('\n\n Deepseek', '\n\n hi\n\n ⠋ Working...\n\n Sure, here is the plan:\n 1. look\n\n Deepseek');
            for (let i = 0; i < 3; i++) expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'after-new' });
        });

        // A sleeping chat woken: Alma types `pi --session <id>` at the shell,
        // and the pi that comes up renames its process to plain `pi`.
        const wake = async () => {
            core.terminals.set(
                't1',
                term('t1', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:old-one' },
                    foreground: { pid: 10, name: 'zsh', argv: ['-zsh'], cwd: '/work/app' },
                })
            );
            core.readText = 'me@mac app % ';
            await expect(source.call('agent.start', { kind: 'pi', pane_id: 'hc:t1', args: ['--session', 'old-one'], timeout_ms: 300 }, 5_000)).rejects.toThrow(
                /didn't start/
            );
            pi(['pi']);
            core.readText = 'hello\n';
        };

        it('keeps a woken chat in the session it was started on, though nothing was written to it since (its talk vanished every other look)', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() - 30_000);
            await wake();
            for (let i = 0; i < 4; i++) expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'old-one' });
            expect(labels()).toEqual([]);
            // With another pi in the folder too.
            core.terminals.set('t2', term('t2', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 5151, name: 'pi', argv: ['pi'], cwd: '/work/app' } }));
            for (let i = 0; i < 3; i++) {
                const snap = await source.snapshot();
                expect((snap.panes as { pane_id: string; agent_session?: unknown }[]).find(p => p.pane_id === 'hc:t1')?.agent_session).toEqual({
                    agent: 'pi',
                    kind: 'id',
                    value: 'old-one',
                });
            }
            expect(labels().filter(l => (l as { terminal: string }).terminal === 't1')).toEqual([]);
        });

        it('lets a woken pi move on with /new, and not back', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() - 30_000);
            await wake();
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'old-one' });
            core.readText = afterNew;
            await expect.poll(session).toBeNull();
            expect(await session()).toBeNull();
            write(Date.now(), 'after-new');
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'after-new' });
        });

        it('forgets the session once another program runs in the pane', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() - 30_000);
            await wake();
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'old-one' });
            // That pi quit and a new one (not Alma's) came up.
            (source as unknown as { piStarts: Map<number, number | null> }).piStarts.set(4343, Date.now() - 500);
            core.terminals.set(
                't1',
                term('t1', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:old-one' },
                    foreground: { pid: 4343, name: 'pi', argv: ['pi'], cwd: '/work/app' },
                })
            );
            await expect.poll(session).toBeNull();
        });

        it('keeps a session written to since the screen showed /new: talk already under way in it', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now() + 60_000);
            pi(['pi'], Date.now() - 700_000);
            core.readText = afterNew;
            await session();
            await expect.poll(() => core.calls.filter(c => c.method === 'terminal.read').length).toBeGreaterThan(0);
            await new Promise(r => setTimeout(r, 10));
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'old-one' });
            expect(labels()).toEqual([]);
        });

        it('keeps a session the pi took up (/resume) and wrote to', async () => {
            write(Date.now() - 600_000, 'old-one', Date.now());
            pi(['pi'], Date.now() - 60_000);
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'old-one' });
            expect(labels()).toEqual([]);
        });

        it('trusts alma-live.ts pi-sessions/<pid>.json for multiple pis in one folder, even woken on old sessions with plain argv', async () => {
            const sessDir = path.join(dir, '.cache', 'alma', 'pi-sessions');
            fs.mkdirSync(sessDir, { recursive: true });
            const now = Date.now();
            write(now - 86_400_000, 'ui-ux-old', now - 3_600_000);
            write(now - 72_000_000, 'x100-old', now - 3_600_000);
            write(now - 60_000, 'tab-136', now - 10_000);
            fs.writeFileSync(path.join(sessDir, '7101.json'), JSON.stringify({ v: 1, pid: 7101, sessionId: 'ui-ux-old', terminalId: 't8y', at: now }));
            fs.writeFileSync(path.join(sessDir, '7102.json'), JSON.stringify({ v: 1, pid: 7102, sessionId: 'x100-old', terminalId: 't98', at: now }));
            fs.writeFileSync(path.join(sessDir, '7103.json'), JSON.stringify({ v: 1, pid: 7103, sessionId: 'tab-136', terminalId: 't9p', at: now }));
            const starts = (source as unknown as { piStarts: Map<number, number | null> }).piStarts;
            starts.set(7101, now - 1_000);
            starts.set(7102, now - 2_000);
            starts.set(7103, now - 60_000);
            core.terminals.set(
                't8y',
                term('t8y', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 7101, name: 'node', argv: ['pi', '', '', ''], cwd: '/work/app' } })
            );
            // Even when t98 previously had a wrong guessed label, pi-sessions/<pid>.json overrides it.
            core.terminals.set(
                't98',
                term('t98', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:tab-136' },
                    foreground: { pid: 7102, name: 'node', argv: ['pi', '', '', ''], cwd: '/work/app' },
                })
            );
            core.terminals.set(
                't9p',
                term('t9p', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 7103, name: 'node', argv: ['pi', ''], cwd: '/work/app' } })
            );
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
            // Even if screen text looks like `/new`, the extension's authoritative binding wins.
            core.readText = afterNew;
            const snap = await source.snapshot();
            const byId = Object.fromEntries(
                (snap.panes as { pane_id: string; agent_session?: { value?: string } }[]).map(p => [p.pane_id, p.agent_session?.value])
            );
            expect(byId).toEqual({ 'hc:t8y': 'ui-ux-old', 'hc:t98': 'x100-old', 'hc:t9p': 'tab-136' });
            await expect.poll(() => core.terminals.get('t8y')?.labels).toMatchObject({ 'alma.session': 'pi:id:ui-ux-old', 'alma.session.by': 'pi-ext:7101' });
            // A nested pi with a different pid writing to t8y's terminal label cannot hijack foreground pid 7101.
            core.terminals.get('t8y')!.labels = { 'herdr.space': 'sp1', 'alma.session': 'pi:id:nested-child', 'alma.session.by': 'pi-ext:9999' };
            const snap2 = await source.snapshot();
            expect((snap2.panes as { pane_id: string; agent_session?: { value?: string } }[]).find(p => p.pane_id === 'hc:t8y')?.agent_session?.value).toBe(
                'ui-ux-old'
            );
        });

        it('self-heals when an older pi stole a session begun right as another pi booted (no extension)', async () => {
            const now = Date.now();
            const t98Start = now - 4_200_000;
            const t9pStart = now - 600_000;
            write(now - 86_400_000, 'x100-real', now - 10_000);
            write(t9pStart + 1_000, 'tab136-real', now - 5_000);
            const starts = (source as unknown as { piStarts: Map<number, number | null> }).piStarts;
            starts.set(68838, t98Start);
            starts.set(16037, t9pStart);
            core.terminals.set(
                't98',
                term('t98', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:tab136-real' },
                    foreground: { pid: 68838, name: 'node', argv: ['pi'], cwd: '/work/app' },
                })
            );
            core.terminals.set(
                't9p',
                term('t9p', {
                    labels: { 'herdr.space': 'sp1' },
                    foreground: { pid: 16037, name: 'node', argv: ['pi'], cwd: '/work/app' },
                })
            );
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
            const snap = await source.snapshot();
            const byId = Object.fromEntries(
                (snap.panes as { pane_id: string; agent_session?: { value?: string } | null }[]).map(p => [p.pane_id, p.agent_session?.value ?? null])
            );
            expect(byId['hc:t9p']).toBe('tab136-real');
            expect(byId['hc:t98']).toBeNull();
        });

        it('does not move a labelled pi to another session begun before its own session was last written', async () => {
            const now = Date.now();
            write(now - 3_600_000, 'mine', now - 5_000);
            write(now - 120_000, 'other-pis', now - 2_000);
            const starts = (source as unknown as { piStarts: Map<number, number | null> }).piStarts;
            starts.set(4242, now - 600_000);
            core.terminals.set(
                't1',
                term('t1', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:mine' },
                    foreground: { pid: 4242, name: 'pi', argv: ['pi'], cwd: '/work/app' },
                })
            );
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'mine' });
            expect(labels()).toEqual([]);
        });

        it('persists label and normalizes --session file path on wake without spamming terminal.label', async () => {
            const file = path.join(sessions(), '2026-11-19T10-00-00-000Z_unwritten.jsonl');
            core.terminals.set('t1', term('t1', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 10, name: 'zsh', argv: ['-zsh'], cwd: '/work/app' } }));
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
            core.readText = 'me@mac app % ';
            await expect(source.call('agent.start', { kind: 'pi', pane_id: 'hc:t1', args: ['--session', file], timeout_ms: 250 }, 5_000)).rejects.toThrow(
                /didn't start/
            );
            await expect.poll(() => core.terminals.get('t1')?.labels?.['alma.session']).toBe('pi:id:unwritten');
            const callsAfterStart = labels().length;
            (source as unknown as { piStarts: Map<number, number | null> }).piStarts.set(4444, Date.now() - 500);
            core.terminals.set(
                't1',
                term('t1', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': 'pi:id:unwritten' },
                    foreground: { pid: 4444, name: 'pi', argv: ['pi'], cwd: '/work/app' },
                })
            );
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'unwritten' });
            expect(await session()).toEqual({ agent: 'pi', kind: 'id', value: 'unwritten' });
            expect(labels().length).toBe(callsAfterStart);
        });
    });

    describe('an omp that takes up another session (Discord: SayaGoodBye)', () => {
        const sessions = () => path.join(dir, '.omp', 'agent', 'sessions', '--work-app--');
        const stamp = (at: number) => new Date(at).toISOString().replace(/:/g, '-').replace('.', '-');
        const fileOf = (at: number, id: string) => path.join(sessions(), `${stamp(at)}_${id}.jsonl`);
        const write = (at: number, id: string, mtime = at) => {
            fs.mkdirSync(sessions(), { recursive: true });
            fs.writeFileSync(fileOf(at, id), '{"type":"session","version":3}\n');
            fs.utimesSync(fileOf(at, id), mtime / 1000, mtime / 1000);
        };
        // What omp appends to a session as it opens it.
        const activate = (began: number, id: string, at: number) => {
            fs.appendFileSync(
                fileOf(began, id),
                JSON.stringify({ type: 'custom', customType: 'session_activation', id: `a${at}`, timestamp: new Date(at).toISOString() }) + '\n'
            );
            fs.utimesSync(fileOf(began, id), at / 1000, at / 1000);
        };
        const omp = (label: string, started: number, argv = ['omp']) => {
            (source as unknown as { piStarts: Map<number, number | null> }).piStarts.set(4242, started);
            core.terminals.set(
                't1',
                term('t1', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': `omp:id:${label}` },
                    foreground: { pid: 4242, name: 'omp', argv, cwd: '/work/app' },
                })
            );
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        };
        const session = async () => (await source.snapshot()).panes[0]?.agent_session?.value ?? null;

        it('follows /resume into an older session, and back', async () => {
            const now = Date.now();
            write(now - 86_400_000, 'older', now - 80_000_000);
            write(now - 50_000, 'newer', now - 10_000);
            omp('newer', now - 60_000);
            expect(await session()).toBe('newer');
            activate(now - 86_400_000, 'older', now - 5_000);
            expect(await session()).toBe('older');
            await vi.waitFor(() => expect(core.terminals.get('t1')?.labels?.['alma.session']).toBe('omp:id:older'));
            // Not taken back to the one begun since it started.
            core.terminals.get('t1')!.labels!['alma.session'] = 'omp:id:older';
            expect(await session()).toBe('older');
            activate(now - 50_000, 'newer', now - 1_000);
            expect(await session()).toBe('newer');
        });

        it('follows `omp --resume` run again in the pane', async () => {
            const now = Date.now();
            write(now - 86_400_000, 'older', now - 80_000_000);
            write(now - 600_000, 'last', now - 300_000);
            omp('last', now - 3_000, ['omp', '--resume']);
            expect(await session()).toBe('last');
            activate(now - 86_400_000, 'older', now - 1_000);
            expect(await session()).toBe('older');
        });

        it('is not moved by a session taken up before it started', async () => {
            const now = Date.now();
            write(now - 86_400_000, 'older', now - 80_000_000);
            activate(now - 86_400_000, 'older', now - 120_000);
            write(now - 50_000, 'newer', now - 10_000);
            omp('newer', now - 60_000);
            expect(await session()).toBe('newer');
        });

        it('trusts alma-live.ts pi-sessions/<pid>.json for multiple omp panes in one folder and labels omp:id:<id>', async () => {
            const sessDir = path.join(dir, '.cache', 'alma', 'pi-sessions');
            fs.mkdirSync(sessDir, { recursive: true });
            const now = Date.now();
            const s1 = '01a27e98-6d87-749b-9a58-9504e59cdd91';
            const s2 = '01a27e98-c193-7620-8fc2-98d93b970aea';
            fs.writeFileSync(path.join(sessDir, '53784.json'), JSON.stringify({ v: 1, pid: 53784, sessionId: s1, terminalId: 't19b', at: now }));
            fs.writeFileSync(path.join(sessDir, '55323.json'), JSON.stringify({ v: 1, pid: 55323, sessionId: s2, terminalId: 't19c', at: now }));
            const starts = (source as unknown as { piStarts: Map<number, number | null> }).piStarts;
            starts.set(53784, now - 10_000);
            starts.set(55323, now - 5_000);
            core.terminals.set(
                't19b',
                term('t19b', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 53784, name: 'bun', argv: ['bun', '/u/.bun/bin/omp'], cwd: '/work/app' } })
            );
            core.terminals.set(
                't19c',
                term('t19c', { labels: { 'herdr.space': 'sp1' }, foreground: { pid: 55323, name: 'bun', argv: ['bun', '/u/.bun/bin/omp'], cwd: '/work/app' } })
            );
            const snap = await source.snapshot();
            const byId = Object.fromEntries(
                (snap.panes as { pane_id: string; agent_session?: { value?: string } }[]).map(p => [p.pane_id, p.agent_session?.value])
            );
            expect(byId).toEqual({ 'hc:t19b': s1, 'hc:t19c': s2 });
            await expect.poll(() => core.terminals.get('t19c')?.labels).toMatchObject({
                'alma.session': `omp:id:${s2}`,
                'alma.session.by': 'pi-ext:55323',
            });
        });

        it('resolves omp --resume <uuid> deterministically alongside sibling omp panes in the same folder', async () => {
            const now = Date.now();
            const resumed = '01a27da7-8bd8-7048-883c-89e0fe3bbeb0';
            const sibling = '01a27da8-3613-75ac-a940-e5fbf4c1a2dc';
            write(now - 7_200_000, resumed, now - 1_000);
            write(now - 60_000, sibling, now - 2_000);
            const starts = (source as unknown as { piStarts: Map<number, number | null> }).piStarts;
            starts.set(86692, now - 300_000);
            starts.set(35418, now - 60_000);
            core.terminals.set(
                't18w',
                term('t18w', {
                    labels: { 'herdr.space': 'sp1' },
                    foreground: { pid: 86692, name: 'bun', argv: ['bun', '/u/.bun/bin/omp', '--auto-approve', '--resume', resumed], cwd: '/work/app' },
                })
            );
            core.terminals.set(
                't18x',
                term('t18x', {
                    labels: { 'herdr.space': 'sp1', 'alma.session': `omp:id:${sibling}` },
                    foreground: { pid: 35418, name: 'bun', argv: ['bun', '/u/.bun/bin/omp', '--auto-approve'], cwd: '/work/app' },
                })
            );
            const snap = await source.snapshot();
            const byId = Object.fromEntries(
                (snap.panes as { pane_id: string; agent_session?: { value?: string } }[]).map(p => [p.pane_id, p.agent_session?.value])
            );
            expect(byId).toEqual({ 'hc:t18w': resumed, 'hc:t18x': sibling });
        });
    });

    describe('two pis in one folder (X: Anthony25794594)', () => {
        const sessions = () => path.join(dir, '.pi', 'agent', 'sessions', '--work-app--');
        const stamp = (at: number) => new Date(at).toISOString().replace(/:/g, '-').replace('.', '-');
        const write = (at: number, id: string, mtime = at) => {
            fs.mkdirSync(sessions(), { recursive: true });
            const file = path.join(sessions(), `${stamp(at)}_${id}.jsonl`);
            fs.writeFileSync(file, '{}\n');
            fs.utimesSync(file, mtime / 1000, mtime / 1000);
        };
        const pi = (t: string, pid: number, started: number, label?: string) => {
            (source as unknown as { piStarts: Map<number, number | null> }).piStarts.set(pid, started);
            const labels: Record<string, string> = { 'herdr.space': 'sp1' };
            if (label) labels['alma.session'] = `pi:id:${label}`;
            core.terminals.set(t, term(t, { labels, foreground: { pid, name: 'pi', argv: ['pi'], cwd: '/work/app' } }));
        };
        const sessionsOf = async () =>
            Object.fromEntries(
                ((await source.snapshot()).panes as { pane_id: string; agent_session?: { value?: string } | null }[]).map(p => [
                    p.pane_id,
                    p.agent_session?.value ?? null,
                ])
            );
        beforeEach(() => {
            core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        });

        it("doesn't give the first pi the session the second one began", async () => {
            const now = Date.now();
            pi('t1', 4242, now - 10_000);
            pi('t2', 4343, now - 5_000);
            write(now - 4_500, 'second');
            expect(await sessionsOf()).toEqual({ 'hc:t1': null, 'hc:t2': 'second' });
            write(now - 9_500, 'first');
            expect(await sessionsOf()).toEqual({ 'hc:t1': 'first', 'hc:t2': 'second' });
        });

        it("keeps a pi in its session when another pi in the folder starts one, not moving it to that one's", async () => {
            const now = Date.now();
            write(now - 600_000, 'one', now - 1_000);
            pi('t1', 4242, now - 600_500, 'one');
            pi('t2', 4343, now - 5_000);
            write(now - 4_500, 'two');
            for (let i = 0; i < 2; i++) expect(await sessionsOf()).toEqual({ 'hc:t1': 'one', 'hc:t2': 'two' });
        });

        it('keeps a pi in its session when the other pi in the folder began a new one (/new)', async () => {
            const now = Date.now();
            write(now - 600_000, 'one', now - 1_000);
            write(now - 300_000, 'two', now - 1_000);
            pi('t1', 4242, now - 600_500, 'one');
            pi('t2', 4343, now - 300_500, 'two');
            write(now - 2_000, 'two-new');
            for (let i = 0; i < 2; i++) expect((await sessionsOf())['hc:t1']).toBe('one');
        });

        it("doesn't give an idle pi the session the other pi in its folder began later and keeps writing (X: @Orz_C)", async () => {
            const now = Date.now();
            write(now - 600_000, 'one', now - 200_000);
            pi('t1', 4242, now - 600_500, 'one');
            // t2 came up two minutes ago and has said nothing since.
            pi('t2', 4343, now - 120_000);
            expect((await sessionsOf())['hc:t2']).toBeNull();
            // t1 begins another (/new) and goes on writing it.
            for (let i = 0; i < 3; i++) {
                write(now - 20_000, 'one-new', now - 10_000 + i * 3_000);
                expect((await sessionsOf())['hc:t2']).toBeNull();
            }
        });
    });

    it("answers herdr's pane calls with hc's", async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'idle' } }));
        expect(await source.call('pane.read', { pane_id: 'hc:t1' }, 1_000)).toEqual({ read: { pane_id: 'hc:t1', text: 'hello\n' } });
        await source.call('pane.read', { pane_id: 'hc:t1', lines: 500 }, 1_000);
        expect(core.calls.filter(c => c.method === 'terminal.read').map(c => c.params)).toEqual([
            { terminal: 't1', lines: 0 },
            { terminal: 't1', lines: 500 },
        ]);
        expect(await source.call('pane.layout', { pane_id: 'hc:t1' }, 1_000)).toEqual({
            layout: { panes: [{ pane_id: 'hc:t1', rect: { x: 0, y: 0, width: 100, height: 30 } }] },
        });
        await source.call('pane.send_keys', { pane_id: 'hc:t1', keys: ['enter'] }, 1_000);
        await source.call('agent.prompt', { target: 'hc:t1', text: 'go on' }, 1_000);
        expect(core.calls.filter(c => c.method === 'terminal.keys' || c.method === 'terminal.send').map(c => c.params)).toEqual([
            { terminal: 't1', keys: ['enter'] },
            { terminal: 't1', text: 'go on' },
        ]);
        expect(await source.call('pane.get', { pane_id: 'hc:t1' }, 1_000)).toMatchObject({ pane: { agent: 'claude', foreground_cwd: '/work/app' } });
    });

    it("reads a screen's colors from what an attach draws, since hc reads text only", async () => {
        core.terminals.set('t1', claude('t1', { cols: 20, rows: 2 }));
        core.screen = '\x18\x1b[!p\x1b[?1049h\x1b[H\x1b[2Jold\r\n\x1b[1;31m⏺\x1b[0m hi\x1b(B\r\n\x1b[38;5;0m❯\x1b[0m\x1b[3;3H\x1b[>4;2m\x1b]2;title\x07';
        expect(await source.call('pane.read', { pane_id: 'hc:t1', source: 'visible', format: 'ansi' }, 1_000)).toEqual({
            read: { pane_id: 'hc:t1', text: '\x1b[0;1;31m⏺\x1b[0m hi\n\x1b[0;38;5;0m❯\x1b[0m' },
        });
        expect(core.calls.find(c => c.method === 'terminal.attach')?.params).toMatchObject({ terminal: 't1', history: 0, observe: true });
        // Scrolled back: the history stays.
        expect(await source.call('pane.read', { pane_id: 'hc:t1', format: 'ansi', lines: 50 }, 1_000)).toMatchObject({
            read: { text: expect.stringMatching(/^old\n/) },
        });
    });

    it('reads colors with hc itself once it can (herdrdev/herdr-core#68), and scrolls back the old way where it cannot', async () => {
        core.terminals.set('t1', claude('t1', { cols: 20, rows: 2 }));
        core.features = ['framed', 'ansi'];
        core.ansi = { text: '\x1b[0m\x1b[1m\x1b[38;5;1mred\x1b[0m plain\n', complete: true };
        expect(await source.call('pane.read', { pane_id: 'hc:t1', format: 'ansi' }, 1_000)).toEqual({
            read: { pane_id: 'hc:t1', text: '\x1b[0m\x1b[1m\x1b[38;5;1mred\x1b[0m plain' },
        });
        expect(core.calls.find(c => c.method === 'terminal.read')?.params).toEqual({ terminal: 't1', lines: 0, format: 'ansi' });
        expect(core.calls.some(c => c.method === 'terminal.attach')).toBe(false);
        // A full-screen app's history: hc gives only its screen.
        core.ansi = { text: 'screen only', complete: false };
        core.screen = '\x1b[H\x1b[2Jold\r\nnew';
        expect(await source.call('pane.read', { pane_id: 'hc:t1', format: 'ansi', lines: 50 }, 1_000)).toMatchObject({
            read: { text: expect.stringMatching(/^old\n/) },
        });
    });

    it("takes the cursor with the text from one redraw, since hc's own read joins wrapped rows and drops blank ones", async () => {
        core.terminals.set('t1', claude('t1', { cols: 10, rows: 4 }));
        core.features = ['framed', 'ansi'];
        // hc's read: the wrapped row joined, the blank bottom row gone.
        core.ansi = { text: 'aaaaaaaaaabbb\n> \n', complete: true };
        core.screen = '\x18\x1b[!p\x1b[H\x1b[2Jaaaaaaaaaabbb\r\n> \x1b[3;3H\x1b[?9001l';
        expect(await source.call('pane.read', { pane_id: 'hc:t1', format: 'ansi', cursor: true }, 1_000)).toEqual({
            read: { pane_id: 'hc:t1', text: 'aaaaaaaaaa\nbbb\n>', cursor: { row: 2, col: 2, visible: true } },
        });
        expect(core.calls.some(c => c.method === 'terminal.read')).toBe(false);
    });

    it('stops reading at the end of the redraw even while the program keeps drawing', async () => {
        core.terminals.set('t1', claude('t1', { cols: 10, rows: 2 }));
        // A spinner that never stops: no 15ms of quiet ever comes.
        core.screen = '\x18\x1b[!p\x1b[H\x1b[2Jhi\x1b[?25l\x1b[1;3H\x1b[?25h\x1b[?9001l';
        core.drawing = '\x1b[?25l\x1b[2;1Hspin\x1b[2;9H';
        const started = Date.now();
        expect(await source.call('pane.read', { pane_id: 'hc:t1', format: 'ansi', cursor: true }, 3_000)).toEqual({
            read: { pane_id: 'hc:t1', text: 'hi', cursor: { row: 0, col: 2, visible: true } },
        });
        expect(Date.now() - started).toBeLessThan(1_000);
    });

    it('reads a redraw without the end marker for a moment, not until the timeout', async () => {
        core.terminals.set('t1', claude('t1', { cols: 10, rows: 2 }));
        core.screen = '\x1b[H\x1b[2Jhi';
        core.drawing = 'x';
        const started = Date.now();
        await source.call('pane.read', { pane_id: 'hc:t1', format: 'ansi', cursor: true }, 3_000);
        expect(Date.now() - started).toBeLessThan(1_000);
    });

    it("calls a gone terminal a pane that's no longer open, as the old herdr does", async () => {
        for (const [method, params] of [
            ['pane.read', { pane_id: 'hc:t9' }],
            ['pane.read', { pane_id: 'hc:t9', format: 'ansi' }],
            ['pane.layout', { pane_id: 'hc:t9' }],
            ['agent.prompt', { target: 'hc:t9', text: 'hi' }],
        ] as const)
            await expect(source.call(method, params, 1_000)).rejects.toMatchObject({ code: 'pane_not_found' });
    });

    it('types raw text over an attach at the terminal size', async () => {
        core.terminals.set('t1', term('t1'));
        await source.call('pane.send_text', { pane_id: 'hc:t1', text: '~/项目' }, 1_000);
        expect(core.typed).toEqual(['~/项目']);
        expect(core.calls.find(c => c.method === 'terminal.attach')?.params).toMatchObject({ terminal: 't1', cols: 100, rows: 30, observe: false });
    });

    it("holds a terminal at a view's size: an attach that may resize, RESIZE frames, credit, and a close", async () => {
        core.terminals.set('t1', term('t1'));
        core.paint = 'x'.repeat(300);
        const hold = source.client.hold('t1', { cols: 90, rows: 33 });
        onTestFinished(() => hold.close());
        await vi.waitFor(() => expect(core.credits).toEqual([300]));
        expect(core.calls.find(c => c.method === 'terminal.attach')?.params).toMatchObject({ terminal: 't1', cols: 90, rows: 33, observe: false });
        hold.resize(120, 40);
        // The same size again still goes: it claims the size back from another viewer.
        hold.resize(120, 40);
        await vi.waitFor(() =>
            expect(core.resizes).toEqual([
                { cols: 120, rows: 40 },
                { cols: 120, rows: 40 },
            ])
        );
        hold.close();
        await vi.waitFor(() => expect(core.closed).toEqual([7]));
        expect(hold.ended).toBe(true);
        expect(core.typed).toEqual([]);
    });

    it('attaches at the size asked for before the attach went, and sends one asked for while it was on its way', async () => {
        core.terminals.set('t1', term('t1'));
        core.attachDelayMs = 150;
        const hold = source.client.hold('t1', { cols: 90, rows: 33 });
        try {
            hold.resize(100, 28);
            await vi.waitFor(() => expect(core.calls.find(c => c.method === 'terminal.attach')?.params).toMatchObject({ cols: 100, rows: 28 }));
            expect(core.resizes).toEqual([]);
            hold.resize(110, 30);
            await vi.waitFor(() => expect(core.resizes).toEqual([{ cols: 110, rows: 30 }]));
        } finally {
            hold.close();
        }
    });

    it('ends a hold on a terminal that is gone, and says so', async () => {
        const ended = vi.fn();
        const hold = source.client.hold('t404', { cols: 90, rows: 33 }, ended);
        await vi.waitFor(() => expect(ended).toHaveBeenCalledTimes(1));
        expect(ended.mock.calls[0][0]).toMatchObject({ code: 'not_found' });
        expect(hold.ended).toBe(true);
        hold.resize(10, 10);
        hold.close();
        expect(core.resizes).toEqual([]);
    });

    it('presses Enter right after typing as a byte, not after hc waits out the typing', async () => {
        core.terminals.set('t1', claude('t1'));
        await source.call('pane.send_text', { pane_id: 'hc:t1', text: 'hello' }, 1_000);
        await source.call('pane.send_keys', { pane_id: 'hc:t1', keys: ['enter'] }, 1_000);
        // A key with no fixed bytes still goes through hc.
        await source.call('pane.send_keys', { pane_id: 'hc:t1', keys: ['f5'] }, 1_000);
        expect(core.typed).toEqual(['hello', '\r']);
        expect(core.calls.filter(c => c.method === 'terminal.keys').map(c => c.params.keys)).toEqual([['f5']]);
    });

    it("presses an arrow right after typing in the program's cursor-key mode, read from the redraw", async () => {
        core.terminals.set('t1', term('t1'));
        // zsh's line editor turns application cursor keys on (smkx).
        core.screen = '\x1b[?1l\x1b[?2004l\x1b[H\x1b[2J% git push\x1b[?1h\x1b[?2004h\x1b[?9001l';
        await source.call('pane.send_text', { pane_id: 'hc:t1', text: 'git' }, 1_000);
        await source.call('pane.send_keys', { pane_id: 'hc:t1', keys: ['right'] }, 1_000);
        await source.call('pane.send_keys', { pane_id: 'hc:t1', keys: ['ctrl+left', 'up', 'enter'] }, 1_000);
        core.screen = '\x1b[?1l\x1b[H\x1b[2J$ \x1b[?9001l';
        await source.call('pane.send_keys', { pane_id: 'hc:t1', keys: ['left'] }, 1_000);
        expect(core.typed).toEqual(['git', '\x1bOC', '\x1b[1;5D\x1bOA\r', '\x1b[D']);
        expect(core.calls.some(c => c.method === 'terminal.keys')).toBe(false);
    });

    it("closes omp's model picker before a message, which it would take as its search (Discord: SayaGoodBye)", async () => {
        core.terminals.set('t1', term('t1', { foreground: { pid: 601, name: 'omp', argv: ['omp'], cwd: '/work/app' } }));
        const picker = ['│   ○ anthropic   │   magpie/kimi/k3-256k   262k │', '│ ⏎/→ models · ↑/↓ providers · type to search · ⎋ close │', '╰──────╯'].join(
            '\n'
        );
        core.readText = picker;
        core.onTyped = data => {
            if (data === '\x1b') core.readText = ' π > ◒ Gemini 4 Neon > ▶─1%──1M─\n╰─   ⇧⇥ to change thinking effort';
        };
        core.sendResult = { started: true };
        await source.call('agent.prompt', { target: 'hc:t1', text: 'hello' }, 1_000);
        expect(core.typed).toEqual(['\x1b']);
        expect(core.calls.filter(c => c.method === 'terminal.send').map(c => c.params.text)).toEqual(['hello']);
        core.onTyped = null;

        // With the composer showing, nothing is pressed first.
        core.typed = [];
        await source.call('agent.prompt', { target: 'hc:t1', text: 'again' }, 1_000);
        expect(core.typed).toEqual([]);
    });

    it('types a one-line slash command instead of pasting it, which Claude Code would wrap in <pasted_content> (Discord: humorce)', async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'idle' } }));
        core.readText = ['────────────', '❯ ', '────────────'].join('\n');
        expect(await source.call('agent.prompt', { target: 'hc:t1', text: '/skill write the tests' }, 1_000)).toEqual({ typed: true });
        expect(core.typed).toEqual(['/skill write the tests', '\r']);
        expect(core.calls.some(c => c.method === 'terminal.send')).toBe(false);

        // Not a command: a path, or more than one line, is still pasted.
        core.typed = [];
        core.sendResult = { started: true };
        await source.call('agent.prompt', { target: 'hc:t1', text: '/u/a.png' }, 1_000);
        await source.call('agent.prompt', { target: 'hc:t1', text: '/skill one\ntwo' }, 1_000);
        expect(core.typed).toEqual([]);
        expect(core.calls.filter(c => c.method === 'terminal.send').map(c => c.params.text)).toEqual(['/u/a.png', '/skill one\ntwo']);

        // A question on screen would take it as its answer.
        core.readText = ['⏺ Bash(rm -rf build)', ' Do you want to proceed?', ' ❯ 1. Yes', '   2. No', ' Esc to cancel'].join('\n');
        await expect(source.call('agent.prompt', { target: 'hc:t1', text: '/compact' }, 1_000)).rejects.toMatchObject({ code: 'agent_blocked' });
        expect(core.typed).toEqual([]);
    });

    it("closes pi's model picker and sends one-line slash commands via bracketed paste so argument autocomplete never swallows Enter (Discord: Taichi94)", async () => {
        core.terminals.set('t1', term('t1', { foreground: { pid: 101, name: 'pi', argv: ['pi'] } }));
        core.readText = [
            'Only showing models from configured providers.',
            '→ ✓ auto/gemini-4-neon [magpie]',
            '    workbuddy-ai/deepseek-v4.1-flash [magpie]',
            '  Enter to select · Ctrl+S to set as default · Escape/Ctrl+C to cancel',
            '────────────────────────────────────────',
            '~/workspace/projects/alma (main)',
            '0.0%/1.0M (auto)  (magpie) auto/gemini-4-neon • xhigh',
        ].join('\n');
        core.onTyped = data => {
            if (data === '\x1b') core.readText = ['────────', '> ', '────────', '~/work/app'].join('\n');
        };
        expect(await source.call('agent.prompt', { target: 'hc:t1', text: '/thinking high' }, 1_000)).toEqual({ typed: true });
        core.onTyped = null;
        expect(core.typed).toEqual(['\x1b', '\x1b[200~/thinking high\x1b[201~', '\r']);

        // Stuck slash command already in pi's input box is cleared first and Enter retried until submitted.
        core.typed = [];
        const stuck = ['────────', '/thinking high', '────────', '~/work/app'].join('\n');
        const clean = ['────────', '', '────────', '~/work/app'].join('\n');
        core.readText = stuck;
        let enters = 0;
        core.onTyped = data => {
            if (data === '\x1b\x15\x0b') core.readText = clean;
            if (data === '\x1b[200~/thinking high\x1b[201~') core.readText = stuck;
            if (data === '\r') {
                enters++;
                if (enters >= 2) core.readText = clean;
            }
        };
        expect(await source.call('agent.prompt', { target: 'hc:t1', text: '/thinking high' }, 1_000)).toEqual({ typed: true });
        core.onTyped = null;
        expect(core.typed).toEqual(['\x1b\x15\x0b', '\x1b[200~/thinking high\x1b[201~', '\r', '\r']);
    });

    it('presses Enter again when images alone sat in the composer and the agent never started', async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'idle' } }));
        const stuck = ['❯ earlier', '  ⎿  Interrupted', '────────────', '❯ [Image #1] [Image #2]', '────────────', '  Opus 5.5 │ ◑ thinking'].join('\n');
        core.readText = stuck;
        core.sendResult = { started: false, status: 'idle', turn: 3 };
        // Enter now sends it: the box empties.
        core.onTyped = data => {
            if (data === '\r') core.readText = stuck.replace('❯ [Image #1] [Image #2]', '❯ ');
        };
        expect(await source.call('agent.prompt', { target: 'hc:t1', text: '/u/a.png /u/b.jpg' }, 1_000)).toMatchObject({ started: true });
        expect(core.typed).toEqual(['\r']);
        core.onTyped = null;

        // Taken: nothing more is pressed, and the screen is not read after send.
        core.typed = [];
        core.calls = [];
        core.sendResult = { started: true };
        await source.call('agent.prompt', { target: 'hc:t1', text: '/u/a.png' }, 1_000);
        expect(core.typed).toEqual([]);
        const sendIdx = core.calls.findIndex(c => c.method === 'terminal.send');
        expect(sendIdx).toBeGreaterThanOrEqual(0);
        expect(core.calls.slice(sendIdx + 1).some(c => c.method === 'terminal.read')).toBe(false);

        // Not started, but the composer holds no paste: left alone.
        core.sendResult = { started: false };
        core.readText = ['────────────', '❯ Try "refactor <filepath>"', '────────────'].join('\n');
        await source.call('agent.prompt', { target: 'hc:t1', text: 'hi' }, 1_000);
        expect(core.typed).toEqual([]);
    });

    // X: @Lemo369 — "a message sent in the Herdr window sometimes fails with
    // no reaction, as if it was never sent". The Enter after the paste was
    // lost (or turned into a newline) and the words sat in Claude's input
    // box, while agent.prompt said it was sent: the chat showed the message
    // for 20 s, then dropped it.
    it('presses Enter again when the words themselves sat in the composer', async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'idle' } }));
        const box = (held: string) => ['❯ earlier', '⏺ Done.', '────────────', `❯ ${held}`, '────────────', '  Opus 5.5 │ ◑ thinking'].join('\n');
        const text = '帮我看一下这个函数为什么在 Windows 上会失败，然后修好它，并且补一个测试';
        // The box wraps the message, and holds the newline Enter became.
        core.readText = box('帮我看一下这个函数为什么在 Windows 上会失败，然后修好\n  它，并且补一个测试\n  ');
        core.sendResult = { started: false, status: 'idle', turn: 3 };
        core.onTyped = data => {
            if (data === '\r') core.readText = box('');
        };
        expect(await source.call('agent.prompt', { target: 'hc:t1', text }, 1_000)).toMatchObject({ started: true });
        expect(core.typed).toEqual(['\r']);
    });

    it('fails a prompt whose words never leave the composer, so the chat keeps them', async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'idle' } }));
        core.readText = ['────────────', '❯ fix the build', '────────────'].join('\n');
        core.sendResult = { started: false, status: 'idle', turn: 3 };
        await expect(source.call('agent.prompt', { target: 'hc:t1', text: 'fix the build' }, 1_000)).rejects.toMatchObject({ code: 'not_submitted' });
        expect(core.typed).toEqual(['\r', '\r', '\r']);
    }, 15_000);

    it('clears an unrelated CLI draft before sending and records Codex /new session departure', async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'idle' } }));
        core.readText = ['● Done.', '────────────', '❯ unrelated cli draft', '────────────', '  ? for shortcuts'].join('\n');
        core.sendResult = { started: true };
        await source.call('agent.prompt', { target: 'hc:t1', text: 'fix the build' }, 1_000);
        expect(core.typed).toEqual(['\x15\x0b']);

        // Codex /new clears the session label and marks leftSession immediately.
        core.typed = [];
        core.calls = [];
        core.terminals.set(
            't2',
            term('t2', {
                foreground: { pid: 22, name: 'codex', argv: ['codex'], cwd: '/w' },
                labels: { 'alma.session': 'codex:id:old-sess', 'alma.session_by': 'alma' },
            })
        );
        core.readText = '› \n  gpt-5.4 · 90% left · /w';
        await source.call('agent.prompt', { target: 'hc:t2', text: '/new' }, 1_000);
        expect(source.codexLeftSession('t2', 'old-sess')).toBe(true);
        expect(source.codexLeftSession('t2', 'other')).toBe(false);
        await vi.waitFor(() => {
            expect(core.calls.some(c => c.method === 'terminal.label' && (c.params.labels as Record<string, string>)['alma.session'] === '')).toBe(true);
        });
    });

    it("says a blocked agent's prompt was turned away the way the old herdr does", async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'blocked' } }));
        core.readText = ['⏺ Bash(rm -rf build)', ' Do you want to proceed?', ' ❯ 1. Yes', '   2. No', ' Esc to cancel'].join('\n');
        await expect(source.call('agent.prompt', { target: 'hc:t1', text: 'blue' }, 1_000)).rejects.toMatchObject({ code: 'agent_blocked' });
        expect(core.calls.filter(c => c.method === 'terminal.send')).toHaveLength(1);
    });

    it('sends to an agent hc still calls blocked once its question is answered and gone (Discord: Ray)', async () => {
        core.terminals.set('t1', claude('t1', { status: { app: 'claude-code', state: 'blocked' } }));
        core.readText = ['⏺ Bash(rm -rf build)', '  ⎿  User rejected', '────────────', '❯ ', '────────────'].join('\n');
        core.sendResult = { started: true, status: 'working', turn: 4 };
        expect(await source.call('agent.prompt', { target: 'hc:t1', text: 'try another way' }, 1_000)).toMatchObject({ started: true });
        expect(core.calls.filter(c => c.method === 'terminal.send').map(c => c.params)).toEqual([
            { terminal: 't1', text: 'try another way' },
            { terminal: 't1', text: 'try another way', force: true },
        ]);
    });

    it('shows a finished agent as idle once Herdr.app has shown it, as focusing does in the old herdr', async () => {
        const labels = { 'herdr.space': 'sp1' };
        const done = { app: 'pi', state: 'done' };
        const view = path.join(dir, 'view.json');
        fs.writeFileSync(
            view,
            JSON.stringify({ attention: { t1: { word: 'done', seen: true }, t2: { word: 'done', seen: true }, t3: { word: 'done', seen: false } } })
        );
        const written = fs.statSync(view).mtimeMs;
        core.terminals.set('t1', claude('t1', { labels, status: done, status_ms: written - 1_000 }));
        // Finished again after the app last wrote: the note is about the turn before.
        core.terminals.set('t2', claude('t2', { labels, status: done, status_ms: written + 60_000 }));
        core.terminals.set('t3', claude('t3', { labels, status: done, status_ms: written - 1_000 }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        const snap = await source.snapshot();
        expect((snap.panes as { pane_id: string; agent_status: string }[]).map(p => [p.pane_id, p.agent_status])).toEqual([
            ['hc:t1', 'idle'],
            ['hc:t2', 'done'],
            ['hc:t3', 'done'],
        ]);
    });

    it("won't start an agent over another program", async () => {
        core.terminals.set('t1', claude('t1'));
        await expect(source.call('agent.start', { kind: 'codex', pane_id: 'hc:t1' }, 1_000)).rejects.toThrow(/not an available shell/);
    });

    it("doesn't type an agent's command into a question the shell's startup asks (oh-my-zsh's update took the c of claude)", async () => {
        core.terminals.set('t1', term('t1'));
        core.readText = 'Last login: Mon Nov  9 10:38:01\n[oh-my-zsh] Would you like to update? [Y/n] ';
        await expect(source.call('agent.start', { kind: 'claude', pane_id: 'hc:t1' }, 5_000)).rejects.toThrow(
            /not an available shell: the shell asks "\[oh-my-zsh\] Would you like to update\? \[Y\/n\]"/
        );
        expect(core.typed).toEqual([]);
    });

    it('types the command once the shell is at its prompt', async () => {
        core.terminals.set('t1', term('t1'));
        core.readText = 'Last login: Mon Nov  9 10:38:01\nme@mac app % ';
        await expect(source.call('agent.start', { kind: 'claude', pane_id: 'hc:t1', timeout_ms: 300 }, 5_000)).rejects.toThrow(/didn't start/);
        expect(core.typed).toEqual(['claude\r']);
    });

    it("shows a new agent's trust question as waiting on the person, and keeps a message from answering it", async () => {
        core.terminals.set('t1', claude('t1', { status: undefined, labels: { 'herdr.space': 'sp1' } }));
        core.doc = { value: { spaces: [{ id: 'sp1', folder: '/work/app', name: 'App', tabs: [] }] }, version: 3 };
        core.readText = [
            '────────────────────────────────────────',
            ' Accessing workspace:',
            ' /work/app',
            ' Quick safety check: Is this a project you created or one you trust?',
            ' ❯ 1. Yes, I trust this folder',
            '   2. No, exit',
            ' Enter to confirm · Esc to cancel',
        ].join('\n');
        await vi.waitFor(
            async () => {
                const snap = await source.snapshot();
                expect((snap.panes as { pane_id: string; agent_status: string }[]).find(p => p.pane_id === 'hc:t1')?.agent_status).toBe('blocked');
            },
            { timeout: 2_000, interval: 50 }
        );
        await expect(source.call('agent.prompt', { target: 'hc:t1', text: 'fix the bug' }, 1_000)).rejects.toMatchObject({ code: 'agent_blocked' });
        expect(core.calls.some(c => c.method === 'terminal.send')).toBe(false);
    });

    it('opens a tab in a WSL folder on Windows as a shell in that distro, through its own hc (Discord: jym)', async () => {
        const win = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            claudeConfigDirs: () => [],
            platform: 'win32',
        });
        const ws = (await win.call('workspace.create', { label: 'App', cwd: '\\\\wsl.localhost\\Ubuntu-24.04\\home\\u\\app' }, 5_000)) as {
            workspace: { workspace_id: string };
        };
        await win.call('tab.create', { workspace_id: ws.workspace.workspace_id }, 5_000);
        expect(core.calls.filter(c => c.method === 'machine.add').map(c => c.params)).toEqual([
            { name: 'wsl-ubuntu-24-04', via: 'wsl.exe -d Ubuntu-24.04 -e sh -c' },
        ]);
        const runs = core.calls.filter(c => c.method === 'terminal.run').map(c => [c.params.on, c.params.cwd]);
        expect(runs).toEqual([
            ['wsl-ubuntu-24-04', '/home/u/app'],
            ['wsl-ubuntu-24-04', '/home/u/app'],
        ]);
        expect([...core.terminals.keys()]).toEqual(['wsl-ubuntu-24-04/t1', 'wsl-ubuntu-24-04/t2']);

        // A distro with no hc in it fails clearly instead of silently falling back to a Windows shell.
        core.machineAddFails = 'hc_missing';
        const runsBefore = core.calls.filter(c => c.method === 'terminal.run').length;
        await expect(win.call('workspace.create', { cwd: '\\\\wsl$\\Debian\\srv' }, 5_000)).rejects.toMatchObject({
            code: 'wsl_unavailable',
        });
        expect(core.calls.filter(c => c.method === 'terminal.run')).toHaveLength(runsBefore);

        // Not on Windows, a path is never taken for a WSL one.
        await source.call('workspace.create', { cwd: '/home/u/app' }, 5_000);
        expect(core.calls.filter(c => c.method === 'terminal.run').at(-1)?.params).toMatchObject({ cwd: '/home/u/app' });
    });

    it('hands a chat over in a WSL space the window never kept: one only its terminals name (Discord: -。-)', async () => {
        const win = new HerdrCoreSource(new HerdrCoreClient(() => [core.socket]), {
            home: dir,
            appSocket: path.join(dir, 'app.sock'),
            claudeConfigDirs: () => [],
            platform: 'win32',
        });
        core.machines.push({ name: 'wsl-ubuntu', target: 'wsl.exe -d Ubuntu -e sh -c' });
        core.terminals.set(
            'wsl-ubuntu/t9',
            term('wsl-ubuntu/t9', {
                cwd: '/home/u/app',
                foreground: { pid: 10, name: 'pi', argv: ['pi'], cwd: '/home/u/app' },
                labels: { 'herdr.space': 'q1' },
            })
        );
        core.doc = { value: { spaces: [] }, version: 1 };
        const snap = await win.snapshot();
        expect((snap.workspaces as { workspace_id: string }[]).map(w => w.workspace_id)).toEqual(['hc:q1']);

        const tab = (await win.call('tab.create', { workspace_id: 'hc:q1' }, 5_000)) as { tab: { workspace_id: string } };
        expect(tab.tab.workspace_id).toBe('hc:q1');
        expect(core.calls.filter(c => c.method === 'terminal.run').at(-1)?.params).toMatchObject({
            on: 'wsl-ubuntu',
            cwd: '/home/u/app',
            labels: { 'herdr.space': 'q1' },
        });

        await win.call('workspace.close', { workspace_id: 'hc:q1' }, 5_000);
        expect(core.calls.filter(c => c.method === 'terminal.kill').map(c => c.params.terminal)).toContain('wsl-ubuntu/t9');
        await expect(win.call('tab.create', { workspace_id: 'hc:nope' }, 5_000)).rejects.toThrow(/no workspace hc:nope/);
    });

    it('opens a new tab of a space on another machine there, in its folder there (Discord: GavinSun0921)', async () => {
        core.machines.push({ name: 'labpc', target: 'gavin@labpc' });
        core.terminals.set(
            'labpc/t4',
            term('labpc/t4', {
                cwd: '/home/grace/via-next',
                foreground: { pid: 7, name: 'fish', argv: ['fish'], cwd: '/home/grace/via-next' },
                labels: { 'herdr.space': 'r1' },
            })
        );
        core.doc = { value: { spaces: [] }, version: 1 };

        const tab = (await source.call('tab.create', { workspace_id: 'hc:r1', cwd: '/home/grace/via-next' }, 5_000)) as { root_pane: { pane_id: string } };
        expect(tab.root_pane.pane_id).toBe('hc:labpc/t1');
        expect(core.calls.filter(c => c.method === 'terminal.run').at(-1)?.params).toMatchObject({
            on: 'labpc',
            argv: [],
            cwd: '/home/grace/via-next',
            labels: { 'herdr.space': 'r1' },
        });

        // No folder asked: the one its terminals work in there, never this computer's home.
        await source.call('tab.create', { workspace_id: 'hc:r1' }, 5_000);
        expect(core.calls.filter(c => c.method === 'terminal.run').at(-1)?.params).toMatchObject({ on: 'labpc', cwd: '/home/grace/via-next' });
    });

    it('closes a tab the window doc never kept: one only its terminals name (Discord: -。-)', async () => {
        core.terminals.set('wsl-ubuntu/t7', term('wsl-ubuntu/t7', { cwd: '/home/u/app', labels: { 'herdr.space': 'q1', 'herdr.tab': 'tb5d81' } }));
        core.terminals.set('wsl-ubuntu/t8', term('wsl-ubuntu/t8', { cwd: '/home/u/app', labels: { 'herdr.space': 'q1', 'herdr.tab': 'tb5d81' } }));
        core.terminals.set('wsl-ubuntu/t9', term('wsl-ubuntu/t9', { cwd: '/home/u/app', labels: { 'herdr.space': 'q1' } }));
        core.doc = { value: { spaces: [] }, version: 1 };
        const snap = await source.snapshot();
        const tabIds = (snap.tabs as { tab_id: string }[]).map(t => t.tab_id);
        expect(tabIds).toEqual(['hc:tb5d81', 'hc:new-wsl-ubuntu/t9']);

        await source.call('tab.close', { tab_id: 'hc:tb5d81' }, 5_000);
        expect(
            core.calls
                .filter(c => c.method === 'terminal.kill')
                .map(c => c.params.terminal)
                .sort()
        ).toEqual(['wsl-ubuntu/t7', 'wsl-ubuntu/t8']);
        await source.call('tab.close', { tab_id: 'hc:new-wsl-ubuntu/t9' }, 5_000);
        expect(core.calls.filter(c => c.method === 'terminal.kill').map(c => c.params.terminal)).toContain('wsl-ubuntu/t9');
        await expect(source.call('tab.close', { tab_id: 'hc:tbnope' }, 5_000)).rejects.toThrow(/no tab hc:tbnope/);
    });

    it('opens workspaces and tabs in the window doc, and edits it', async () => {
        const ws = (await source.call('workspace.create', { label: 'Docs', cwd: '/work/docs' }, 5_000)) as {
            workspace: { workspace_id: string };
            root_pane: { pane_id: string };
        };
        expect(ws.root_pane.pane_id).toBe('hc:t1');
        const tab = (await source.call('tab.create', { workspace_id: ws.workspace.workspace_id }, 5_000)) as { root_pane: { pane_id: string } };
        expect(tab.root_pane.pane_id).toBe('hc:t2');
        expect(core.terminals.get('t2')).toMatchObject({ cwd: '/work/docs', labels: { 'herdr.space': ws.workspace.workspace_id.slice(3) } });

        const snap = await source.snapshot();
        const tabIds = (snap.tabs as { tab_id: string }[]).map(t => t.tab_id);
        expect(snap.workspaces).toEqual([expect.objectContaining({ label: 'Docs', tab_count: 2 })]);

        await source.call('tab.rename', { tab_id: tabIds[1], label: 'Second' }, 1_000);
        await source.call('tab.move', { tab_id: tabIds[1], insert_index: 0 }, 1_000);
        const moved = await source.snapshot();
        expect((moved.tabs as { tab_id: string; label: string }[]).map(t => [t.tab_id, t.label])).toEqual([
            [tabIds[1], 'Second'],
            [tabIds[0], ''],
        ]);

        await source.call('tab.close', { tab_id: tabIds[1] }, 1_000);
        expect(core.calls.filter(c => c.method === 'terminal.kill').map(c => c.params.terminal)).toEqual(['t2']);
        expect(core.doc.value?.spaces?.[0].tabs?.map(t => t.id)).toEqual([tabIds[0].slice(3)]);
        await source.call('workspace.close', { workspace_id: ws.workspace.workspace_id }, 1_000);
        expect(core.doc.value?.spaces).toEqual([]);
    });

    it('runs beforeLocalShell right before local terminal.run, and skips it for remote machines', async () => {
        const order: string[] = [];
        const origCall = source.client.call.bind(source.client);
        const spyClient = Object.create(source.client) as typeof source.client;
        spyClient.call = async (method, params, timeoutMs) => {
            if (method === 'terminal.run') {
                const target = params && typeof params === 'object' && 'on' in params && typeof params.on === 'string' ? params.on : 'local';
                order.push(`run:${target}`);
            }
            return origCall(method, params, timeoutMs);
        };
        const guarded = new HerdrCoreSource(spyClient, {
            beforeLocalShell: async () => {
                order.push('beforeLocalShell');
            },
        });
        await guarded.call('workspace.create', { label: 'Local', cwd: '/work/local' }, 5_000);
        core.machines.push({ name: 'labpc', target: 'gavin@labpc' });
        core.terminals.set('labpc/t4', term('labpc/t4', { cwd: '/home/grace/app', labels: { 'herdr.space': 'r2' } }));
        await guarded.call('tab.create', { workspace_id: 'hc:r2', cwd: '/home/grace/app' }, 5_000);
        expect(order).toEqual(['beforeLocalShell', 'run:local', 'run:labpc']);
    });
});

describe('rawKeys', () => {
    it('gives bytes only for keys that read the same in every keyboard mode', () => {
        expect(rawKeys(['enter'])).toBe('\r');
        expect(rawKeys(['backspace', 'backspace', 'tab', 'shift+tab', 'esc', 'ctrl+c'])).toBe('\x7f\x7f\t\x1b[Z\x1b\x03');
        expect(rawKeys(['down', 'enter'])).toBeNull();
        expect(rawKeys(['down', 'enter'], true)).toBe('\x1bOB\r');
        expect(rawKeys(['shift+right', 'left'], false)).toBe('\x1b[1;2C\x1b[D');
        expect(rawKeys(['ctrl+alt+up'])).toBe('\x1b[1;7A');
        expect(rawKeys(['f5'], true)).toBeNull();
    });

    it('reads the cursor-key mode as the last word on mode 1 in a redraw', () => {
        expect(appCursorKeys('\x1b[?1l\x1b[?66l\x1b[?1h\x1b[?9001l')).toBe(true);
        expect(appCursorKeys('\x1b[?1h\x1b[?1l')).toBe(false);
        expect(appCursorKeys('\x1b[?12;1h')).toBe(true);
        expect(appCursorKeys('\x1b[?1049h\x1b[?1000h')).toBe(false);
        expect(rawKeys([])).toBeNull();
        expect(rawKeys('enter')).toBeNull();
    });
});

describe('seenTerminals', () => {
    it("reads Herdr.app's attention notes", () => {
        expect([...seenTerminals({ attention: { t1: { seen: true }, t2: { seen: false }, t3: null } })]).toEqual(['t1']);
        expect(seenTerminals(null).size).toBe(0);
    });
});

describe('Claude processes', () => {
    it('knows Claude Code by its program, not by what a program is given', () => {
        expect(isClaudeCommand('/usr/local/bin/claude --resume')).toBe(true);
        expect(isClaudeCommand('claude')).toBe(true);
        expect(isClaudeCommand('/Users/me/.local/share/claude/versions/2.1.312')).toBe(true);
        expect(isClaudeCommand('node /opt/@anthropic-ai/claude-code/cli.js -p')).toBe(true);
        expect(isClaudeCommand('node /opt/happy-coder/scripts/claude_remote_launcher.cjs')).toBe(true);
        expect(isClaudeCommand('grep claude')).toBe(false);
        expect(isClaudeCommand('vim /Users/me/.claude/settings.json')).toBe(false);
        expect(isClaudeCommand('node /opt/claude-code-router/dist/main/cli.js code')).toBe(false);
    });

    it('reads the session a Claude was started in', () => {
        expect(claudeArg('claude --session-id 1234abcd-0000 --verbose', '--session-id')).toBe('1234abcd-0000');
        expect(claudeArg('claude --resume=1234abcd-0000', '--resume')).toBe('1234abcd-0000');
        expect(claudeArg('claude --resume', '--resume')).toBeNull();
    });

    it("reads ps's process table", () => {
        const procs = parsePs('    1     0 10-01:00:00 /sbin/launchd\n  420     1    00:05 /usr/local/bin/claude --resume x\nbad line\n', 1_000_000);
        expect(procs.get(420)).toEqual({ ppid: 1, start: 995_000, command: '/usr/local/bin/claude --resume x' });
        expect(procs.size).toBe(2);
    });
});

describe('parseEtime', () => {
    it("reads ps's elapsed time in each of its shapes", () => {
        expect(parseEtime('  00:07\n')).toBe(7_000);
        expect(parseEtime('12:34')).toBe((12 * 60 + 34) * 1000);
        expect(parseEtime('01:02:03')).toBe((3600 + 120 + 3) * 1000);
        expect(parseEtime('2-01:00:00')).toBe(49 * 3600 * 1000);
        expect(parseEtime('')).toBeNull();
        expect(parseEtime('ELAPSED')).toBeNull();
    });
});
