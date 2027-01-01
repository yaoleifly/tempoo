// Which agents a new herdr tab can start on this computer: the kinds whose
// command a terminal here would find. The New Tab menus (desktop, iOS,
// Android) list only these, so pi, omp, Amp or Devin don't show for
// someone who never installed them (Discord: flyingcrp).
//
// herdr types the agent's command into the user's shell, so the shell's
// own PATH is the one that counts: a login + interactive shell answers
// `command -v` for each (nvm, asdf, mise and the like set PATH in the
// rc files). The usual install folders are looked in directly as well, in
// case that shell is slow or prints its way past the timeout. Nothing found
// at all is "unknown" (null), and the menus then list every kind as before.

import { execFile } from 'child_process';
import { accessSync, constants, existsSync } from 'fs';
import os from 'os';
import path from 'path';
import { augmentedAcpPath, defaultAgyBinaryPath } from '../acp-launch';
import { wslGuestFolder } from './files';
import { listWorkspaces } from './task';

/** Every kind a herdr tab can start, in menu order (desktop-native herdr.AgentKinds). */
export const HERDR_AGENT_KINDS = ['claude', 'codex', 'pi', 'omp', 'amp', 'opencode', 'devin', 'hermes', 'agy', 'grok', 'codebuddy'] as const;

const TTL_MS = 60_000;
const SHELL_TIMEOUT_MS = 6_000;
const MARK = '@@alma-agent:';

function executable(file: string): boolean {
    try {
        accessSync(file, process.platform === 'win32' ? constants.F_OK : constants.X_OK);
        return true;
    } catch {
        return false;
    }
}

/** The kinds found in PATH (with the usual install folders) without a shell. */
export function agentsOnPath(pathValue: string = augmentedAcpPath().value, platform: NodeJS.Platform = process.platform): Set<string> {
    const dirs = pathValue.split(path.delimiter).filter(Boolean);
    const exts = platform === 'win32' ? ['.exe', '.cmd', '.bat', '.ps1', ''] : [''];
    const found = new Set<string>();
    for (const kind of HERDR_AGENT_KINDS) {
        if (dirs.some(d => exts.some(e => executable(path.join(d, kind + e))))) found.add(kind);
    }
    if (!found.has('agy') && existsSync(defaultAgyBinaryPath())) found.add('agy');
    return found;
}

/** The kinds in the `command -v` answer of the script {@link shellProbeScript} ran. */
export function parseShellProbe(stdout: string): Set<string> {
    const found = new Set<string>();
    for (const line of stdout.split(/\r?\n/)) {
        const i = line.indexOf(MARK);
        if (i < 0) continue;
        const kind = line.slice(i + MARK.length).trim();
        if ((HERDR_AGENT_KINDS as readonly string[]).includes(kind)) found.add(kind);
    }
    return found;
}

export function shellProbeScript(): string {
    return `for a in ${HERDR_AGENT_KINDS.join(' ')}; do command -v "$a" >/dev/null 2>&1 && printf '${MARK}%s\\n' "$a"; done; exit 0`;
}

function agentsInShell(): Promise<Set<string>> {
    if (process.platform === 'win32') return Promise.resolve(new Set());
    const shell = process.env.SHELL || (process.platform === 'darwin' ? '/bin/zsh' : '/bin/bash');
    // detached: no controlling terminal. An interactive shell with one that is
    // not in front stops its whole process group, and that was this server.
    const opts = { timeout: SHELL_TIMEOUT_MS, cwd: os.homedir(), env: { ...process.env, TERM: 'dumb' }, maxBuffer: 1 << 20, detached: true };
    return new Promise(resolve => {
        execFile(
            shell,
            ['-ilc', shellProbeScript()],
            opts,
            (_err, stdout) => resolve(parseShellProbe(String(stdout ?? ''))),
        );
    });
}

/**
 * The probe for a WSL distro: its user's login shell, and only commands
 * the distro has itself. WSL puts Windows' PATH after its own, so npm's
 * extensionless shims under /mnt/c would pass for Linux agents.
 */
export function wslProbeScript(): string {
    return `for a in ${HERDR_AGENT_KINDS.join(' ')}; do p=$(command -v "$a" 2>/dev/null) && case "$p" in /mnt/*) ;; *) printf '${MARK}%s\\n' "$a" ;; esac; done; exit 0`;
}

/** wsl.exe's arguments: the probe in the distro user's own login shell. */
export function wslProbeArgs(distro: string): string[] {
    const login = 's=$(getent passwd "$(id -un)" 2>/dev/null | cut -d: -f7); exec "${s:-${SHELL:-/bin/sh}}" -ilc "$0"';
    return ['-d', distro, '-e', 'sh', '-c', login, wslProbeScript()];
}

/**
 * The WSL distro a workspace's folder is in, or null. Its panes report the
 * Linux folder (/home/u/app), which `toHost` names the Windows way
 * (files.ts wslFolderHere); a folder opened from Windows is already
 * \\wsl.localhost\<distro>\….
 */
export function wslDistroOfWorkspace(snapshot: unknown, workspaceId: string, toHost: (posix: string) => string | null): string | null {
    const folder = listWorkspaces(snapshot).find(w => w.workspace_id === workspaceId)?.folder;
    if (!folder) return null;
    const host = /^\/(?![\\/])/.test(folder) ? toHost(folder) : folder;
    return (host && wslGuestFolder(host)?.distro) || null;
}

const wslSeen = new Map<string, { at: number; kinds: Promise<string[] | null> }>();

/**
 * Windows: the kinds a tab in WSL distro `distro` can start. A tab in a
 * folder inside WSL is a Linux shell there (core-source.ts wslMachine), so
 * its agents are the distro's, not Windows' (Discord: jym). null when the
 * distro won't answer.
 */
export function installedAgentKindsInWsl(distro: string, now: number = Date.now()): Promise<string[] | null> {
    if (!/^[\w.-]+$/.test(distro)) return Promise.resolve(null);
    const seen = wslSeen.get(distro);
    if (seen && now - seen.at < TTL_MS) return seen.kinds;
    const kinds = new Promise<string[] | null>(resolve => {
        execFile('wsl.exe', wslProbeArgs(distro), { timeout: 10_000, windowsHide: true, maxBuffer: 1 << 20 }, (_err, stdout) => {
            const found = parseShellProbe(String(stdout ?? ''));
            const list = HERDR_AGENT_KINDS.filter(k => found.has(k));
            resolve(list.length > 0 ? list : null);
        });
    });
    wslSeen.set(distro, { at: now, kinds });
    return kinds;
}

let cached: { at: number; kinds: string[] | null } | null = null;
let pending: Promise<string[] | null> | null = null;

/** The kinds installed here, in menu order; null when none could be found. */
export function installedAgentKinds(now: number = Date.now()): Promise<string[] | null> {
    if (cached && now - cached.at < TTL_MS) return Promise.resolve(cached.kinds);
    if (pending) return pending;
    pending = agentsInShell()
        .then(inShell => {
            const found = new Set([...agentsOnPath(), ...inShell]);
            const kinds = HERDR_AGENT_KINDS.filter(k => found.has(k));
            cached = { at: Date.now(), kinds: kinds.length > 0 ? kinds : null };
            return cached.kinds;
        })
        .finally(() => {
            pending = null;
        });
    return pending;
}

/** Forgets what was found, so the next look sees an agent installed just now. */
export function forgetInstalledAgents(): void {
    cached = null;
    pending = null;
}
