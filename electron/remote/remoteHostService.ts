import { AsyncLocalStorage } from 'node:async_hooks';
import { execFile, execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { databaseService } from '../database-sqlite';
import type { RemoteHost } from '../database-schema';
import { BAD_SSH_TARGET, isSshFlag, shq, remoteCdExpr, splitSshTarget } from './sshConfig';

export type { RemoteHost };

/**
 * Remote hosts — the transport layer for SSH-backed workspaces.
 *
 * Alma never re-implements SSH: it drives the system `ssh` binary, so the
 * user's ~/.ssh/config (aliases, ProxyJump, agent, keychain, hardware keys)
 * works exactly as it does in their terminal. On POSIX we add ControlMaster
 * auto-multiplexing so that after the first connection every subsequent
 * command reuses the live channel and costs milliseconds, not a handshake.
 */

export interface RemoteHostInfo {
    home: string;
    platform: string;
    hostname?: string;
}

export interface RemoteHostStatus {
    state: 'unknown' | 'connected' | 'error';
    checkedAt: string | null;
    latencyMs?: number;
    error?: string;
}

const hostInfoCache = new Map<string, RemoteHostInfo>();
const hostStatus = new Map<string, RemoteHostStatus>();

const CONTROL_PERSIST_SECONDS = 600;

function controlSocketDir(): string {
    const base = process.env.ALMA_USER_DATA_DIR || path.join(os.homedir(), '.config', 'alma');
    const dir = path.join(base, 'ssh-cm');
    try {
        fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
    } catch {
        /* fall through — ssh will error clearly if the dir is unusable */
    }
    return dir;
}

export function getRemoteHost(hostId: string): RemoteHost {
    const host = databaseService.getRemoteHostById(hostId);
    if (!host) {
        throw new Error(`Remote host not found: ${hostId}. It may have been deleted — reselect the project's host in settings.`);
    }
    // A blank name (a row written by another client, or an edit that cleared
    // it) still names the host by its target in every message: an error read
    // 'Remote host ""' (Discord: soulz).
    const named = host.name?.trim() ? host : { ...host, name: host.sshTarget };
    return withTargetPort(named);
}

function withTargetPort(host: RemoteHost): RemoteHost {
    const { target, port } = splitSshTarget(host.sshTarget);
    if (target === host.sshTarget) return host;
    return { ...host, sshTarget: target, port: port ?? host.port };
}

/**
 * Common ssh flags for non-interactive use. BatchMode keeps a passworded or
 * mis-keyed host from silently hanging a tool on a hidden prompt — it fails
 * fast with a classified error instead. accept-new keeps first contact from
 * hanging on the host-key question while still pinning known hosts.
 */
/**
 * The ssh binary to spawn. ALMA_SSH_BIN overrides it (also used by the
 * Runta-Eval harness to point ssh at a docker-exec shim; survives the startup
 * PATH-fix, which a bare 'ssh' does not). On Windows see windowsSsh.
 */
export function sshBin(): string {
    if (process.env.ALMA_SSH_BIN) return process.env.ALMA_SSH_BIN;
    if (process.platform === 'win32') {
        windowsSshPick ??= windowsSsh(windowsSshProbe());
        return windowsSshPick;
    }
    return 'ssh';
}

let windowsSshPick: string | undefined;

export interface WindowsSshProbe {
    /** What `ssh -V` printed, '' when there is no ssh. */
    version: string;
    /** Whether Windows' own ssh-agent holds a key (`ssh-add -l` exits 0). */
    agentHasKeys: boolean;
    /** Git for Windows' ssh.exe, when installed. */
    gitSsh?: string;
}

/**
 * Windows 10's own OpenSSH 7.7p1 spends about 10s on every connection,
 * whatever the server; Git for Windows' ssh, when it is there, takes well
 * under a second (Discord: signalhill measured 10.4s against 0.4s). So with
 * the old one, Git's is used instead, unless Windows' ssh-agent holds the
 * keys: Git's ssh can't reach that agent, and with BatchMode it would fail to
 * sign in where the slow one succeeds.
 */
export function windowsSsh(probe: WindowsSshProbe): string {
    if (!probe.gitSsh || probe.agentHasKeys) return 'ssh';
    return /OpenSSH_for_Windows_7\./i.test(probe.version) ? probe.gitSsh : 'ssh';
}

function windowsSshProbe(): WindowsSshProbe {
    const run = (file: string, args: string[]) => {
        try {
            return { code: 0, out: execFileSync(file, args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], timeout: 3_000, windowsHide: true }) };
        } catch (e) {
            const err = e as { status?: number; stdout?: string; stderr?: string };
            return { code: err.status ?? -1, out: `${err.stdout ?? ''}${err.stderr ?? ''}` };
        }
    };
    // ssh -V prints to stderr and exits 0, which execFileSync drops: read it from a 2>&1 shell.
    let version = '';
    try {
        version = execFileSync('cmd.exe', ['/d', '/s', '/c', 'ssh -V 2>&1'], { encoding: 'utf8', timeout: 3_000, windowsHide: true });
    } catch (e) {
        version = String((e as { stdout?: string }).stdout ?? '');
    }
    const roots = [
        process.env.ProgramW6432,
        process.env.ProgramFiles,
        process.env['ProgramFiles(x86)'],
        process.env.LOCALAPPDATA && path.join(process.env.LOCALAPPDATA, 'Programs'),
    ];
    const gitSsh = roots
        .filter((r): r is string => !!r)
        .map(r => path.join(r, 'Git', 'usr', 'bin', 'ssh.exe'))
        .find(f => fs.existsSync(f));
    const probe: WindowsSshProbe = { version: version.trim(), agentHasKeys: gitSsh ? run('ssh-add', ['-l']).code === 0 : false, gitSsh };
    console.log(
        `[Remote] ssh on Windows: ${probe.version || 'none'}${gitSsh ? `, Git's at ${gitSsh}` : ''}${probe.agentHasKeys ? ', keys in ssh-agent' : ''} → ${windowsSsh(probe)}`
    );
    return probe;
}

/** Whether runs share a ControlMaster connection: not on Windows, whose OpenSSH has none. */
function sshMux(): boolean {
    return process.platform !== 'win32';
}

/**
 * A file helper's runs. They share the signed-in connection like any other run
 * (a security key is touched once per host, not once per run), and on a
 * timeout leave it open: it may carry live chats.
 */
export interface SshShare {
    /** Never reset the shared connection. */
    independent?: boolean;
    /** Sign in on a connection of its own (the retry of a start). */
    alone?: boolean;
}

export function buildSshArgs(host: RemoteHost, opts?: { forTty?: boolean } & SshShare): string[] {
    if (isSshFlag(host.sshTarget)) throw new Error(BAD_SSH_TARGET);
    const args: string[] = ['-o', 'ConnectTimeout=10', '-o', 'ServerAliveInterval=15', '-o', 'ServerAliveCountMax=4', '-o', 'StrictHostKeyChecking=accept-new'];
    if (!opts?.forTty) {
        args.push('-o', 'BatchMode=yes');
    }
    // ControlMaster multiplexing: unsupported by Windows OpenSSH — skip there.
    if (sshMux()) {
        if (opts?.alone) {
            // Said out loud, so ~/.ssh/config cannot share it either.
            args.push('-o', 'ControlMaster=no', '-o', 'ControlPath=none');
        } else {
            args.push(
                '-o',
                'ControlMaster=auto',
                '-o',
                `ControlPath=${path.join(controlSocketDir(), '%C')}`,
                '-o',
                `ControlPersist=${CONTROL_PERSIST_SECONDS}`
            );
        }
    }
    if (host.port) args.push('-p', String(host.port));
    if (host.identityFile) args.push('-i', host.identityFile);
    return args;
}

export interface HostExecResult {
    stdout: string;
    stderr: string;
    exitCode: number;
}

/**
 * Tear down the ControlMaster socket for a host so the next ssh performs a
 * fresh handshake instead of re-attaching to a wedged master.
 *
 * This is the missing self-heal for the "tunnel is dead until the user kills
 * ssh by hand and restarts Alma" failure: with ControlPersist the master (and
 * its socket) outlives a half-open connection — laptop sleep, network switch,
 * server reboot — and every later command (exec, daemon start, git, Bash)
 * silently rides the corpse: hangs, then "Timed out starting the remote
 * helper", with no way to recover from inside a session.
 */
export function resetControlMaster(hostId: string): Promise<void> {
    if (process.platform === 'win32') return Promise.resolve(); // no ControlMaster on Windows OpenSSH
    return new Promise(resolve => {
        let host: RemoteHost;
        try {
            host = getRemoteHost(hostId);
        } catch {
            resolve();
            return;
        }
        const args: string[] = ['-o', `ControlPath=${path.join(controlSocketDir(), '%C')}`, '-O', 'exit'];
        if (host.port) args.push('-p', String(host.port));
        const child = spawn(sshBin(), [...args, host.sshTarget], { stdio: 'ignore', windowsHide: true });
        const timer = setTimeout(() => {
            child.kill('SIGKILL');
            resolve();
        }, 5_000);
        child.on('close', () => {
            clearTimeout(timer);
            console.log(`[Remote] Reset ControlMaster for host ${host.name}`);
            resolve();
        });
        child.on('error', () => {
            clearTimeout(timer);
            resolve();
        });
    });
}

/**
 * Whether the host has a signed-in ControlMaster (`ssh -O check`, given 3s).
 * The master opens its socket only once sign-in is done, so a run that
 * started without one is still signing in while there is none.
 */
function masterUp(host: RemoteHost): Promise<boolean> {
    if (!sshMux()) return Promise.resolve(false);
    return new Promise(resolve => {
        const args: string[] = ['-o', `ControlPath=${path.join(controlSocketDir(), '%C')}`, '-O', 'check'];
        if (host.port) args.push('-p', String(host.port));
        const child = spawn(sshBin(), [...args, host.sshTarget], { stdio: 'ignore', windowsHide: true });
        const timer = setTimeout(() => {
            child.kill('SIGKILL');
            resolve(false);
        }, 3_000);
        child.on('close', code => {
            clearTimeout(timer);
            resolve(code === 0);
        });
        child.on('error', () => {
            clearTimeout(timer);
            resolve(false);
        });
    });
}

/**
 * The time a run that has to sign in first gets on top of its own. Signing
 * in can take a while, and once: approving the key in an SSH agent
 * (1Password, Secretive), touching a security key, a server that looks the
 * client's address up (UseDNS) before it answers. A run killed in the middle
 * takes the master-to-be with it, so a budget meant for the command alone
 * failed every time on such a host, never getting to the connection the next
 * runs would share (Discord: signalhill).
 */
export const sshTimeouts = { signInGraceMs: 25_000 };

function sshCommandLine(host: RemoteHost): string {
    return host.port ? `ssh -p ${host.port} ${host.sshTarget}` : `ssh ${host.sshTarget}`;
}

/**
 * What a timed-out run says, by where it got to: signing in (no master yet),
 * connected (a master), or either (no ControlMaster on Windows).
 */
export function sshTimeout(host: RemoteHost, secs: number, phase: 'sign-in' | 'command' | ''): { mark: string; message: string } {
    const tryIt = sshCommandLine(host);
    if (phase === 'sign-in') {
        return {
            mark: `SSH sign-in timed out after ${secs}s`,
            message: `Connecting to ${host.name} over SSH timed out after ${secs}s: sign-in didn't finish. Run \`${tryIt}\` in a terminal to see what it waits for: approve the key in your SSH agent (1Password, Secretive), touch your security key, or set up key sign-in if it asks for a password. If it is only slow, the server is probably looking up your address; \`UseDNS no\` in its sshd_config fixes that.`,
        };
    }
    if (phase === 'command') {
        return {
            mark: `SSH command timed out after ${secs}s`,
            message: `SSH command on ${host.name} timed out after ${secs}s: connected, but the command didn't finish. Alma has reset the connection, so try again. If it keeps happening, look for slow commands in the remote shell's startup files (~/.bashrc, ~/.zshenv, config.fish) or a slow network folder.`,
        };
    }
    return {
        mark: `SSH command timed out after ${secs}s`,
        message: `SSH command on ${host.name} timed out after ${secs}s. Run \`${tryIt}\` in a terminal: if it waits to sign in (a password, a key approval, a security key), set up key sign-in that needs no prompt; if it is only slow, try \`UseDNS no\` in the server's sshd_config and look for slow commands in the remote shell's startup files.`,
    };
}

/**
 * Run a POSIX shell script on the host and wait for it. The script is wrapped
 * in `sh -c '...'` so the user's login shell (fish, csh, …) never parses it.
 */
export function execOnHost(
    hostId: string,
    script: string,
    opts?: { stdin?: Buffer | string; timeoutMs?: number } & SshShare
): Promise<HostExecResult> {
    return runOnHost(hostId, `sh -c ${shq(script)}`, opts);
}

/**
 * Run `remote` as the host's own shell reads it. A run with no signed-in
 * connection to share gets sshTimeouts.signInGraceMs more.
 */
async function runOnHost(
    hostId: string,
    remote: string,
    opts?: { stdin?: Buffer | string; timeoutMs?: number; quiet?: boolean } & SshShare
): Promise<HostExecResult> {
    const host = getRemoteHost(hostId);
    const args = [...buildSshArgs(host, opts), host.sshTarget, remote];
    const signingIn = opts?.alone || !(await masterUp(host));
    const timeoutMs = (opts?.timeoutMs ?? 30_000) + (signingIn ? sshTimeouts.signInGraceMs : 0);
    // A probe's failure is not the host's status.
    const mark = (partial: Omit<RemoteHostStatus, 'checkedAt'>) => {
        if (!opts?.quiet) markStatus(hostId, partial);
    };

    return new Promise((resolve, reject) => {
        const child = spawn(sshBin(), args, { stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
        const stdout: Buffer[] = [];
        const stderr: Buffer[] = [];
        let settled = false;
        const timer = setTimeout(async () => {
            if (settled) return;
            settled = true;
            let phase: 'sign-in' | 'command' | '' = '';
            if (sshMux() && !opts?.alone) {
                if (signingIn && !(await masterUp(host))) phase = 'sign-in';
                else if (!opts?.independent) phase = 'command'; // says the connection was reset
            }
            child.kill('SIGKILL');
            const { mark: short, message } = sshTimeout(host, Math.round(timeoutMs / 1000), phase);
            mark({ state: 'error', error: short });
            // A master that is up and still didn't run the command may ride a
            // dead connection: nuke the socket so the next attempt handshakes fresh.
            if (!opts?.independent) void resetControlMaster(hostId);
            reject(new Error(message));
        }, timeoutMs);

        child.stdout.on('data', c => stdout.push(c));
        child.stderr.on('data', c => stderr.push(c));
        child.on('error', error => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            reject(
                error.message.includes('ENOENT')
                    ? new Error('The `ssh` binary was not found on this machine. Install OpenSSH client to use remote projects.')
                    : error
            );
        });
        child.on('close', code => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            const exitCode = code ?? -1;
            // 255 is ssh's own "connection failed" — everything else came from the remote command.
            if (exitCode === 255) {
                const message = Buffer.concat(stderr).toString('utf8').trim() || 'SSH connection failed';
                mark({ state: 'error', error: message });
                reject(new Error(`SSH connection to ${host.name} failed: ${classifySshError(message)}`));
                return;
            }
            resolve({ stdout: Buffer.concat(stdout).toString('utf8'), stderr: Buffer.concat(stderr).toString('utf8'), exitCode });
        });

        if (opts?.stdin !== undefined) {
            child.stdin.write(opts.stdin);
        }
        child.stdin.end();
    });
}

/** Turn raw ssh stderr into something a user can act on. */
export function classifySshError(message: string): string {
    const m = message.toLowerCase();
    if (m.includes('permission denied')) {
        return `${message} — authentication failed. Remote projects require key-based auth (password prompts are disabled); check ssh-agent / IdentityFile for this host.`;
    }
    if (m.includes('host key verification failed')) {
        return `${message} — the host key changed. Verify the server and update ~/.ssh/known_hosts.`;
    }
    if (m.includes('could not resolve hostname')) {
        return `${message} — check the host name / your network.`;
    }
    if (m.includes('connection refused') || m.includes('connection timed out') || m.includes('timed out')) {
        return `${message} — the host is unreachable (network down, VPN off, or sshd not running).`;
    }
    return message;
}

/**
 * Registered by the server: fires when a host's connection state CHANGES
 * (connected↔error), so the renderer can surface disconnects live without
 * polling. Every exec/browse/test updates status as a side effect.
 */
let statusChangeListener: ((hostId: string, status: RemoteHostStatus) => void) | null = null;

export function onHostStatusChange(listener: (hostId: string, status: RemoteHostStatus) => void): void {
    statusChangeListener = listener;
}

function markStatus(hostId: string, partial: Omit<RemoteHostStatus, 'checkedAt'>): void {
    const previous = hostStatus.get(hostId);
    const next: RemoteHostStatus = { ...partial, checkedAt: new Date().toISOString() };
    hostStatus.set(hostId, next);
    if (previous?.state !== next.state) {
        try {
            statusChangeListener?.(hostId, next);
        } catch {
            /* a broken listener must not break the exec path */
        }
    }
}

export function getHostStatus(hostId: string): RemoteHostStatus {
    return hostStatus.get(hostId) ?? { state: 'unknown', checkedAt: null };
}

/** For other transport layers (daemon) to report connection transitions. */
export function reportHostStatus(hostId: string, state: 'connected' | 'error', error?: string): void {
    markStatus(hostId, state === 'error' ? { state, error } : { state });
}

/**
 * B57: the Go server runs POST /api/remote-hosts/:id/test and GET .../browse
 * over the same ssh/ControlMaster flags, then replays here, in order, the
 * markStatus calls its run made (and the info a test caches), so status
 * transitions and their broadcasts stay in this one map.
 */
export function applyGoHostReport(hostId: string, marks: Array<Omit<RemoteHostStatus, 'checkedAt'>>, info?: RemoteHostInfo): void {
    if (info) hostInfoCache.set(hostId, info);
    for (const mark of marks) markStatus(hostId, mark);
}

/** A command a Windows OpenSSH runs whether its shell is cmd or PowerShell, printing __ALMA_WIN__. */
export const windowsProbe = `powershell -NoProfile -NonInteractive -EncodedCommand ${Buffer.from('Write-Output __ALMA_WIN__', 'utf16le').toString('base64')}`;

/**
 * For a host whose OpenSSH runs commands in cmd or PowerShell: the sh
 * scripts every remote-project feature runs don't run there.
 */
function windowsHostError(host: RemoteHost): Error {
    return new Error(
        `${host.name} is a Windows computer: SSH remote projects run sh scripts there, and its OpenSSH runs commands in cmd or PowerShell. To work on that PC, install Alma on it and pair it under Remote Access, or set OpenSSH's DefaultShell on it to Git Bash's bash.exe.`
    );
}

/** Asked after an sh script came back without its markers (cmd and PowerShell don't run it). */
async function isWindowsHost(hostId: string): Promise<boolean> {
    try {
        const result = await runOnHost(hostId, windowsProbe, { timeoutMs: 15_000, quiet: true });
        return result.stdout.includes('__ALMA_WIN__');
    } catch {
        return false;
    }
}

export function getHostInfo(hostId: string): RemoteHostInfo | undefined {
    return hostInfoCache.get(hostId);
}

/** Test the connection and cache basic host facts (home dir, platform). */
export async function testConnection(hostId: string): Promise<{ ok: boolean; latencyMs: number; info?: RemoteHostInfo; error?: string }> {
    const start = Date.now();
    try {
        const result = await execOnHost(hostId, 'printf %s\\\\n "__alma_ok__" "$HOME" "$(uname -s 2>/dev/null)" "$(hostname 2>/dev/null)"', {
            timeoutMs: 15_000,
        });
        const latencyMs = Date.now() - start;
        const lines = result.stdout.split('\n');
        const okIndex = lines.indexOf('__alma_ok__');
        if (okIndex === -1) {
            const error = (await isWindowsHost(hostId))
                ? windowsHostError(getRemoteHost(hostId)).message
                : result.stderr.trim() || 'Unexpected response from remote shell';
            markStatus(hostId, { state: 'error', error });
            return { ok: false, latencyMs, error };
        }
        const info: RemoteHostInfo = {
            home: lines[okIndex + 1] || '',
            platform: (lines[okIndex + 2] || '').trim(),
            hostname: (lines[okIndex + 3] || '').trim() || undefined,
        };
        hostInfoCache.set(hostId, info);
        markStatus(hostId, { state: 'connected', latencyMs });
        return { ok: true, latencyMs, info };
    } catch (error) {
        const message = error instanceof Error ? error.message : String(error);
        markStatus(hostId, { state: 'error', error: message });
        return { ok: false, latencyMs: Date.now() - start, error: message };
    }
}

export interface RemoteDirEntry {
    name: string;
    isDirectory: boolean;
}

export interface RemoteBrowseResult {
    path: string;
    parent: string | null;
    entries: RemoteDirEntry[];
}

/** The folder's path, then its entries; a marker, not only the exit status, says the folder isn't there. */
export function browseScript(targetPath: string): string {
    return `if ${remoteCdExpr(targetPath)} 2>/dev/null; then pwd; echo __ALMA_LS__; ls -1Ap 2>/dev/null; else echo __ALMA_NODIR__; exit 90; fi`;
}

/**
 * List a directory on the host for the remote folder picker. Deliberately
 * daemon-free (plain POSIX `ls`) so browsing works even before any runtime
 * check — picking a folder must never depend on node being installed.
 */
export async function browseDirectory(hostId: string, targetPath?: string): Promise<RemoteBrowseResult> {
    const result = await execOnHost(hostId, browseScript(targetPath || '~'), { timeoutMs: 20_000 });
    if (result.stdout.includes('__ALMA_NODIR__')) {
        throw new Error(`Directory not found on remote host: ${targetPath || '~'}`);
    }
    if (!result.stdout.includes('__ALMA_LS__') && (await isWindowsHost(hostId))) {
        // cmd read the old `cd … || exit 90` as two commands and exited 90:
        // "Directory not found on remote host: ~" (Discord: tangcuyu).
        throw windowsHostError(getRemoteHost(hostId));
    }
    if (result.exitCode !== 0 && !result.stdout.includes('__ALMA_LS__')) {
        throw new Error(result.stderr.trim() || `Failed to list remote directory (exit ${result.exitCode})`);
    }
    const [head, ...rest] = result.stdout.split('__ALMA_LS__\n');
    const resolvedPath = head.trim().split('\n').pop() || targetPath || '/';
    const entries: RemoteDirEntry[] = (rest.join('') || '')
        .split('\n')
        .map(line => line.trimEnd())
        .filter(Boolean)
        .map(line => ({
            name: line.endsWith('/') ? line.slice(0, -1) : line,
            isDirectory: line.endsWith('/'),
        }));
    markStatus(hostId, { state: 'connected' });
    return {
        path: resolvedPath,
        parent: resolvedPath === '/' ? null : path.posix.dirname(resolvedPath),
        entries,
    };
}

// The workspace a request is about, set by the route that resolved it by id.
const workspaceHostScope = new AsyncLocalStorage<{ path: string; hostId: string | null }>();

/**
 * Run fn for a workspace resolved by id: inside it, resolveHostIdForPath(path)
 * answers with that workspace's host. A path alone does not name a host —
 * /root/projects on hosts A, B and C are three workspaces with one path, and
 * the path lookup took A's row for all three, so B's and C's file tree and git
 * showed A's (Discord: Notalk).
 */
export function runWithWorkspaceHost<T>(workspacePath: string, hostId: string | null | undefined, fn: () => T): T {
    return workspaceHostScope.run({ path: workspacePath, hostId: hostId ?? null }, fn);
}

/**
 * Map a workspace root path to its remote host id (null = local). Used by the
 * exec layers (git, shells) that receive a bare cwd string. Exact-match on the
 * registered workspace path — remote workspaces are always registered rows.
 * Inside runWithWorkspaceHost the workspace resolved by id wins over the path
 * lookup, which takes the first of several workspaces sharing a path.
 */
export function resolveHostIdForPath(workspacePath: string): string | null {
    if (!workspacePath) return null;
    const scope = workspaceHostScope.getStore();
    if (scope && scope.path === workspacePath) return scope.hostId;
    try {
        return databaseService.getWorkspaceByPath(workspacePath)?.remoteHostId ?? null;
    } catch {
        return null;
    }
}

/**
 * What tells a folder on a machine from every other one: the machine's boot id
 * and the folder's device and inode. A container shares its host's boot id, so
 * only a folder mounted into it is the same there.
 */
export function folderIdentityScript(folder: string): string {
    return `cd ${shq(folder)} || exit 1; cat /proc/sys/kernel/random/boot_id 2>/dev/null || sysctl -n kern.bootsessionuuid; stat -c %d:%i . 2>/dev/null || stat -f %d:%i .`;
}

/** Whether both answers of folderIdentityScript are whole, and the same. */
export function sameFolderIdentity(here: string, there: string): boolean {
    const [boot, inode, ...rest] = here.trim().split('\n');
    return rest.length === 0 && /^[0-9a-f-]{36}$/i.test(boot) && /^\d+:\d+$/.test(inode ?? '') && here.trim() === there.trim();
}

const foldersHere = new Set<string>();

/**
 * Whether a remote workspace's folder is the one at the same path on this
 * machine: its SSH host is the machine Alma runs on (Discord: ajian). False
 * when that can't be told.
 */
export async function remoteFolderIsHere(hostId: string, folder: string): Promise<boolean> {
    if (process.platform === 'win32' || !path.isAbsolute(folder)) return false;
    try {
        if (!fs.statSync(folder).isDirectory()) return false; // most remote folders end here, without a word to the host
    } catch {
        return false;
    }
    const key = `${hostId}\n${folder}`;
    if (foldersHere.has(key)) return true;
    const script = folderIdentityScript(folder);
    try {
        const [here, there] = await Promise.all([
            promisify(execFile)('sh', ['-c', script], { timeout: 10_000 }),
            execOnHost(hostId, script, { timeoutMs: 15_000 }),
        ]);
        if (!sameFolderIdentity(here.stdout, there.stdout)) return false;
    } catch {
        return false;
    }
    foldersHere.add(key);
    return true;
}

/** Build the argv for running `git <args>` on the host inside cwd. */
export function buildRemoteGitArgs(hostId: string, cwd: string, gitArgs: string[]): { file: string; args: string[] } {
    const host = getRemoteHost(hostId);
    const script = `export GIT_TERMINAL_PROMPT=0; ${remoteCdExpr(cwd)} || exit 96; exec git ${gitArgs.map(shq).join(' ')}`;
    return { file: sshBin(), args: [...buildSshArgs(host), host.sshTarget, `sh -c ${shq(script)}`] };
}

/**
 * Build the argv for running a user/tool shell command on the host inside cwd.
 * `sh -lc` gives the command the user's login PATH (nvm, cargo, …) while the
 * outer `sh -c` wrapper keeps non-POSIX login shells out of the parse path.
 */
export function buildRemoteShellArgs(hostId: string, cwd: string, command: string, env?: Record<string, string>): { file: string; args: string[] } {
    const host = getRemoteHost(hostId);
    const exports = ['CI=1', 'DEBIAN_FRONTEND=noninteractive', 'GIT_TERMINAL_PROMPT=0'];
    for (const [key, value] of Object.entries(env ?? {})) {
        if (/^[A-Za-z_][A-Za-z0-9_]*$/.test(key)) exports.push(`${key}=${shq(value)}`);
    }
    const script = `export ${exports.join(' ')}; ${remoteCdExpr(cwd)} || { echo ${shq(`alma: remote working directory is missing: ${cwd}`)} >&2; exit 97; }; sh -lc ${shq(command)}`;
    return { file: sshBin(), args: [...buildSshArgs(host), host.sshTarget, `sh -c ${shq(script)}`] };
}

/** Build the argv for an interactive remote terminal (node-pty provides the local tty). */
export function buildRemoteTerminalArgs(hostId: string, cwd: string): { file: string; args: string[] } {
    const host = getRemoteHost(hostId);
    const script = `${remoteCdExpr(cwd)} 2>/dev/null; exec "$SHELL" -l`;
    return { file: sshBin(), args: [...buildSshArgs(host, { forTty: true }), '-t', host.sshTarget, `sh -c ${shq(script)}`] };
}
