import { execFileSync } from 'child_process';
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, describe, expect, it } from 'vitest';
import { agentsOnPath, parseShellProbe, shellProbeScript, wslDistroOfWorkspace, wslProbeArgs } from './installed-agents';

const dirs: string[] = [];
afterEach(() => {
    for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true });
});

function binDir(names: string[], mode = 0o755): string {
    const d = mkdtempSync(path.join(os.tmpdir(), 'alma-agents-'));
    dirs.push(d);
    for (const n of names) {
        writeFileSync(path.join(d, n), '#!/bin/sh\n');
        chmodSync(path.join(d, n), mode);
    }
    return d;
}

describe('installed herdr agents', () => {
    it.skipIf(process.platform === 'win32')('finds only the commands present in PATH', () => {
        const a = binDir(['claude', 'codex']);
        const b = binDir(['amp', 'devin', 'hermes', 'grok']);
        const found = agentsOnPath([a, b].join(path.delimiter));
        // Grok Build (Discord: KazeM).
        expect(found.has('grok')).toBe(true);
        expect(found.has('claude')).toBe(true);
        expect(found.has('codex')).toBe(true);
        expect(found.has('amp')).toBe(true);
        expect(found.has('devin')).toBe(true);
        expect(found.has('hermes')).toBe(true);
        expect(found.has('pi')).toBe(false);
        expect(found.has('omp')).toBe(false);
    });

    it('finds OpenCode, also as the opencode.cmd npm leaves on Windows (Discord: treeMan)', () => {
        expect(agentsOnPath(binDir(['opencode'])).has('opencode')).toBe(true);
        expect(agentsOnPath(binDir(['opencode.cmd']), 'win32').has('opencode')).toBe(true);
    });

    it.skipIf(process.platform === 'win32')('a file that is not executable is not an install', () => {
        expect(agentsOnPath(binDir(['pi'], 0o644)).has('pi')).toBe(false);
    });

    it('reads the marked lines of the shell probe and ignores the rc files chatter', () => {
        const out = 'Welcome to zsh\n@@alma-agent:claude\nnvm: using node 22\n@@alma-agent:omp\r\n@@alma-agent:rm -rf\n';
        expect([...parseShellProbe(out)]).toEqual(['claude', 'omp']);
    });

    it.skipIf(process.platform === 'win32')('the probe script runs in sh and reports what PATH has', () => {
        const d = binDir(['codex', 'agy']);
        const out = execFileSync('/bin/sh', ['-c', shellProbeScript()], { env: { ...process.env, PATH: `${d}:/usr/bin:/bin` } }).toString();
        expect([...parseShellProbe(out)]).toEqual(['codex', 'agy']);
    });

    it.skipIf(process.platform === 'win32')("the WSL probe runs in the user's login shell and leaves out Windows' shims under /mnt (Discord: jym)", () => {
        const d = binDir(['claude', 'pi']);
        const args = wslProbeArgs('Ubuntu');
        expect(args.slice(0, 4)).toEqual(['-d', 'Ubuntu', '-e', 'sh']);
        const probe = args[6].replace('case "$p" in /mnt/*)', `case "$p" in ${d}/pi)`);
        const out = execFileSync('/bin/sh', ['-c', probe], { env: { ...process.env, PATH: `${d}:/usr/bin:/bin` } }).toString();
        expect([...parseShellProbe(out)]).toEqual(['claude']);
    });

    it('a workspace in WSL names its distro, from a Linux folder or a \\\\wsl.localhost one (Discord: jym)', () => {
        const snap = {
            workspaces: [{ workspace_id: 'w1' }, { workspace_id: 'w2' }, { workspace_id: 'w3' }],
            panes: [
                { pane_id: 'p1', workspace_id: 'w1', tab_id: 't1', cwd: '/home/joe/app' },
                { pane_id: 'p2', workspace_id: 'w2', tab_id: 't2', cwd: '\\\\wsl.localhost\\Debian\\home\\joe\\x' },
                { pane_id: 'p3', workspace_id: 'w3', tab_id: 't3', cwd: 'C:\\code\\app' },
            ],
        };
        const toHost = (p: string) => `\\\\wsl.localhost\\Ubuntu${p.replace(/\//g, '\\')}`;
        expect(wslDistroOfWorkspace(snap, 'w1', toHost)).toBe('Ubuntu');
        expect(wslDistroOfWorkspace(snap, 'w2', toHost)).toBe('Debian');
        expect(wslDistroOfWorkspace(snap, 'w3', toHost)).toBeNull();
        expect(wslDistroOfWorkspace(snap, 'w1', () => null)).toBeNull();
        expect(wslDistroOfWorkspace(snap, 'nope', toHost)).toBeNull();
    });
});
