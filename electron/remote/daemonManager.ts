import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { createHash } from 'node:crypto';
import readline from 'node:readline';
import { gunzipSync } from 'node:zlib';
import daemonSource from './alma-remote-daemon.mjs?raw';
import { buildSshArgs, sshBin, getRemoteHost, classifySshError, execOnHost, reportHostStatus, resetControlMaster, type SshShare } from './remoteHostService';
import { shq } from './sshConfig';
import { FIND_RUNTIME, PROVISION_RUNTIME } from './findRuntime';

/**
 * Per-host lifecycle of the alma-remote daemon: a dependency-free Node script
 * bootstrapped over the SSH channel itself (no ports, nothing installed
 * system-wide) that serves filesystem RPC over ssh stdio. One persistent
 * process per host, started lazily on first file operation and restarted on
 * demand after a drop.
 */

const DAEMON_VERSION = createHash('sha256').update(daemonSource).digest('hex').slice(0, 12);
const REMOTE_DAEMON_PATH = `"$HOME"/.cache/alma/alma-remote-daemon-${DAEMON_VERSION}.mjs`;
const CALL_TIMEOUT_MS = 60_000;

export interface DaemonError extends Error {
    code?: string;
}

interface PendingCall {
    child: ChildProcessWithoutNullStreams;
    method: string;
    resolve: (value: unknown) => void;
    reject: (error: Error) => void;
    timer: NodeJS.Timeout;
}

class RemoteDaemon {
    private child: ChildProcessWithoutNullStreams | null = null;
    private pending = new Map<number, PendingCall>();
    private nextId = 1;
    private starting: Promise<void> | null = null;
    private stderrTail = '';
    home = '';
    platform = '';

    constructor(private hostId: string) {}

    async call<T = unknown>(method: string, params?: Record<string, unknown>, timeoutMs = CALL_TIMEOUT_MS): Promise<T> {
        await this.ensureStarted();
        const child = this.child;
        if (!child) throw new Error('Remote daemon is not running');
        const id = this.nextId++;
        return new Promise<T>((resolve, reject) => {
            const timer = setTimeout(() => {
                if (this.pending.get(id)?.child !== child) return;
                // A slow tree is not evidence that the host's shared SSH
                // connection is dead. Retire only this helper, including every
                // pending timer, before a replacement can start.
                this.retire(
                    child,
                    new Error(
                        `Remote file operation timed out (${method}). The file helper will restart on the next file operation; chat connections were left open.`
                    )
                );
            }, timeoutMs);
            this.pending.set(id, { child, method, resolve: resolve as (v: unknown) => void, reject, timer });
            if (method === 'tree') params = { ...params, compression: 'gzip' };
            child.stdin.write(`${JSON.stringify({ id, method, params })}\n`, err => {
                if (err) {
                    const pending = this.pending.get(id);
                    if (pending) {
                        this.pending.delete(id);
                        clearTimeout(pending.timer);
                        reject(err);
                    }
                }
            });
        });
    }

    private retire(child: ChildProcessWithoutNullStreams, error: Error): void {
        if (this.child === child) this.child = null;
        for (const [id, pending] of this.pending) {
            if (pending.child !== child) continue;
            this.pending.delete(id);
            clearTimeout(pending.timer);
            pending.reject(error);
        }
        child.kill('SIGKILL');
    }

    private async ensureStarted(): Promise<void> {
        if (this.child && this.child.exitCode === null && !this.child.killed) return;
        if (!this.starting) {
            this.starting = this.start().finally(() => {
                this.starting = null;
            });
        }
        return this.starting;
    }

    private async start(): Promise<void> {
        try {
            await this.startOnce();
        } catch (error) {
            // One retry on a connection of its own: the shared one may be dead,
            // but it may also carry live chats, so it is left alone.
            // A host with no runtime gets a private Node in ~/.cache/alma
            // (PROVISION_RUNTIME) and one more start; when that cannot be done
            // the no-runtime message stands.
            if (error instanceof Error && error.message.includes('no Node.js or Bun runtime')) {
                if (!(await this.provisionRuntime())) throw error;
                if (this.child) this.retire(this.child, error);
                await this.startOnce();
                return;
            }
            if (this.child) this.retire(this.child, error instanceof Error ? error : new Error(String(error)));
            console.log(`[Remote] Daemon start failed (${error instanceof Error ? error.message : error}) — retrying with a fresh SSH connection`);
            await this.startOnce(true);
        }
    }

    private async startOnce(alone = false): Promise<void> {
        const share: SshShare = { independent: true, alone };
        await this.ensureUploaded(share);
        const host = getRemoteHost(this.hostId);
        const runScript = `${FIND_RUNTIME}; [ -n "$RUNTIME" ] || { echo __ALMA_NO_RUNTIME__ >&2; exit 95; }; exec "$RUNTIME" ${REMOTE_DAEMON_PATH} --stdio`;
        const child = spawn(sshBin(), [...buildSshArgs(host, share), host.sshTarget, `sh -lc ${shq(runScript)}`], {
            stdio: ['pipe', 'pipe', 'pipe'],
            windowsHide: true,
        });
        this.child = child;
        this.stderrTail = '';

        child.stderr.on('data', chunk => {
            if (this.child === child) this.stderrTail = (this.stderrTail + chunk.toString()).slice(-2000);
        });

        const rl = readline.createInterface({ input: child.stdout, terminal: false });
        rl.on('line', line => {
            if (this.child === child) this.handleLine(line);
        });

        child.on('close', () => {
            // A superseded child (killed before a retry installed its
            // replacement) must not touch shared state: the pending map and the
            // child slot belong to the NEW connection by the time this fires.
            if (this.child !== child) return;
            const reason = this.stderrTail.includes('__ALMA_NO_RUNTIME__')
                ? `Remote host "${host.name}" has no Node.js or Bun runtime — file tools need one (Bash commands still work). Install node on the host to enable file editing.`
                : `SSH connection to "${host.name}" dropped${this.stderrTail.trim() ? `: ${classifySshError(this.stderrTail.trim())}` : ''}`;
            // A drop with calls in flight is a real disconnect — surface it live.
            if (this.pending.size > 0) {
                reportHostStatus(this.hostId, 'error', reason);
            }
            this.retire(child, new Error(reason));
        });

        // Wait for the ready event (or early exit) before declaring the daemon up.
        await new Promise<void>((resolve, reject) => {
            const onReady = () => {
                cleanup();
                resolve();
            };
            const onClose = (code: number | null) => {
                cleanup();
                const noRuntime = this.stderrTail.includes('__ALMA_NO_RUNTIME__') || code === 95;
                reject(
                    new Error(
                        noRuntime
                            ? `Remote host "${host.name}" has no Node.js or Bun runtime — file tools need one (Bash commands still work). Install node on the host to enable file editing.`
                            : `Failed to start remote helper on "${host.name}": ${classifySshError(this.stderrTail.trim() || `ssh exited with code ${code}`)}`
                    )
                );
            };
            const timer = setTimeout(() => {
                cleanup();
                const error = new Error(`Timed out starting the remote helper on "${host.name}".`);
                this.retire(child, error);
                reject(error);
            }, 30_000);
            const cleanup = () => {
                clearTimeout(timer);
                this.readyResolve = null;
                child.off('close', onClose);
            };
            this.readyResolve = onReady;
            child.on('close', onClose);
        });

        const hello = await this.call<{ home: string; platform: string }>('hello', {}, 15_000);
        this.home = hello.home;
        this.platform = hello.platform;
        reportHostStatus(this.hostId, 'connected');
    }

    private readyResolve: (() => void) | null = null;

    private handleLine(line: string): void {
        if (!line.trim()) return;
        let msg: { id?: number | null; event?: string; result?: unknown; error?: { code?: string; message?: string } };
        try {
            msg = JSON.parse(line);
        } catch {
            return;
        }
        if (msg.event === 'ready') {
            this.readyResolve?.();
            return;
        }
        if (typeof msg.id !== 'number') return;
        const pending = this.pending.get(msg.id);
        if (!pending) return;
        this.pending.delete(msg.id);
        clearTimeout(pending.timer);
        if (msg.error) {
            const error = new Error(msg.error.message || 'Remote file operation failed') as DaemonError;
            error.code = msg.error.code;
            pending.reject(error);
        } else {
            try {
                let result = msg.result;
                if (pending.method === 'tree' && result && typeof result === 'object' && 'encoding' in result && result.encoding === 'gzip') {
                    if (!('b64' in result) || typeof result.b64 !== 'string') throw new Error('Invalid compressed remote file tree');
                    result = JSON.parse(gunzipSync(Buffer.from(result.b64, 'base64'), { maxOutputLength: 32 * 1024 * 1024 }).toString('utf8'));
                    if (!Array.isArray(result)) throw new Error('Invalid remote file tree');
                }
                pending.resolve(result);
            } catch (error) {
                pending.reject(error instanceof Error ? error : new Error(String(error)));
            }
        }
    }

    private async provisionRuntime(): Promise<boolean> {
        const host = getRemoteHost(this.hostId);
        console.log(`[Remote] "${host.name}" has no Node.js or Bun — installing a private Node into ~/.cache/alma/node`);
        try {
            const result = await execOnHost(this.hostId, PROVISION_RUNTIME, { timeoutMs: 600_000, independent: true });
            if (result.exitCode === 0) return true;
            console.log(`[Remote] Could not install Node on "${host.name}" (exit ${result.exitCode})`);
        } catch (error) {
            console.log(`[Remote] Could not install Node on "${host.name}": ${error instanceof Error ? error.message : error}`);
        }
        return false;
    }

    private async ensureUploaded(share: SshShare): Promise<void> {
        const check = await execOnHost(this.hostId, `[ -f ${REMOTE_DAEMON_PATH} ] && echo __ALMA_PRESENT__ || echo __ALMA_MISSING__`, {
            timeoutMs: 20_000,
            ...share,
        });
        if (check.stdout.includes('__ALMA_PRESENT__')) return;
        const upload = await execOnHost(
            this.hostId,
            `mkdir -p "$HOME"/.cache/alma && cat > ${REMOTE_DAEMON_PATH}.tmp && mv ${REMOTE_DAEMON_PATH}.tmp ${REMOTE_DAEMON_PATH}`,
            {
                stdin: daemonSource,
                timeoutMs: 30_000,
                ...share,
            }
        );
        if (upload.exitCode !== 0) {
            throw new Error(`Failed to upload the remote helper: ${upload.stderr.trim() || `exit ${upload.exitCode}`}`);
        }
    }

    dispose(): void {
        if (this.child) this.retire(this.child, new Error('Remote file helper disconnected.'));
        // Disconnect in settings is the user's "unplug and replug" — make it
        // actually drop the multiplexed connection, not just our daemon.
        void resetControlMaster(this.hostId);
    }
}

const daemons = new Map<string, RemoteDaemon>();

export function getRemoteDaemon(hostId: string): RemoteDaemon {
    let daemon = daemons.get(hostId);
    if (!daemon) {
        daemon = new RemoteDaemon(hostId);
        daemons.set(hostId, daemon);
    }
    return daemon;
}

export function disposeRemoteDaemon(hostId: string): void {
    daemons.get(hostId)?.dispose();
    daemons.delete(hostId);
}
