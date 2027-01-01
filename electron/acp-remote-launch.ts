/**
 * An ACP agent for a project on a remote host (an SSH workspace) runs on that
 * host, over ssh. Spawned here, it ran on this computer with the host's path
 * as its working directory: on Windows with a WSL project that path does not
 * exist, the spawn failed, and the chat waited on an agent that never started
 * (Discord: tovelo).
 *
 * ACP is JSON-RPC over the agent's stdin/stdout, and those are the ssh
 * channel's, so the protocol passes straight through. A login shell finds the
 * agent on the host's PATH; whatever the profile prints goes to stderr, never
 * into the protocol stream.
 */
import type { Writable } from 'node:stream';
import { remoteCdExpr, shq } from './remote/sshConfig';

const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

/**
 * The agent's environment as one line of shell, the first thing the script
 * reads from its stdin ('' when there is nothing to set). It holds the linked
 * provider's key: on ssh's command line every process list showed it, here
 * and on the host.
 */
export function remoteAcpEnvLine(env: Record<string, string | undefined> = {}): string {
    const exports = Object.entries(env)
        .filter((e): e is [string, string] => ENV_NAME.test(e[0]) && typeof e[1] === 'string')
        .map(([key, value]) => `${key}=${shq(value).replace(/\n/g, `'"$alma_nl"'`)}`);
    if (!exports.length) return '';
    // A line break inside a value would end the line.
    const breaks = exports.some(e => e.includes('$alma_nl')) ? `alma_nl=$(printf '\\nx'); alma_nl=\${alma_nl%x}; ` : '';
    return `${breaks}export ${exports.join(' ')}\n`;
}

/** The script ssh runs on the host: `sh -c <script>`. With `env`, its first line of stdin is remoteAcpEnvLine(env). */
export function remoteAcpAgentScript(cwd: string, command: string, args: string[], env: Record<string, string | undefined> = {}): string {
    const readEnv = remoteAcpEnvLine(env) ? 'IFS= read -r alma_env && eval "$alma_env"; unset alma_env; ' : '';
    const missing = `{ echo ${shq(`alma: the project folder is not on the host: ${cwd}`)} >&2; exit 97; }`;
    // fd 3 carries the real stdout past the profile, the agent gets it back.
    const run = `exec ${[command, ...args].map(shq).join(' ')} 1>&3 3>&-`;
    return `${readEnv}${remoteCdExpr(cwd)} || ${missing}; exec sh -lc ${shq(run)} 3>&1 1>&2`;
}

/** What ssh's exit code says when the agent ended before it answered. */
export function remoteAcpExitHint(exitCode: number | null, command: string, target: string): string | undefined {
    if (exitCode === 127)
        return `"${command}" was not found on ${target}. Install it there (an SSH project's agent runs on its host), or open the project locally.`;
    if (exitCode === 97) return `The project folder is not on ${target}.`;
    if (exitCode === 255) return `ssh could not connect to ${target}.`;
    return undefined;
}

/** ssh's remote command for the script: `sh -c '<script>'`. */
export function remoteAcpSshCommand(script: string): string {
    return `sh -c ${shq(script)}`;
}

interface SpawningModel {
    config?: { session?: { cwd?: string } };
    connectClient?: () => Promise<void>;
    agentProcess?: { stdin?: Writable | null } | null;
}

/**
 * The SDK spawns the agent in `session.cwd` and sends the same cwd in
 * session/new. For an SSH project that is the host's path: the ssh process
 * starts in `spawnCwd` (a folder here) while the session keeps the host's.
 * connectClient spawns before its first await, so the swap covers exactly
 * the spawn, and every respawn after a dropped connection.
 *
 * `stdinFirst` is written to each process as the SDK takes hold of it, before
 * the protocol's first message.
 */
export function pinAgentSpawnCwd(provider: unknown, spawnCwd: string, stdinFirst?: string): void {
    const p = provider as { languageModel?: () => unknown } | null;
    let model: SpawningModel | undefined;
    try {
        model = p?.languageModel?.() as SpawningModel | undefined;
    } catch {
        return;
    }
    const connect = model?.connectClient;
    if (!model || typeof connect !== 'function' || !model.config) return;
    const m = model;
    if (stdinFirst) {
        let agent = m.agentProcess;
        Object.defineProperty(m, 'agentProcess', {
            configurable: true,
            enumerable: true,
            get: () => agent,
            set: (next: SpawningModel['agentProcess']) => {
                agent = next;
                next?.stdin?.on('error', () => {}); // gone already: the connection says so
                next?.stdin?.write(stdinFirst);
            },
        });
    }
    m.connectClient = function (this: unknown) {
        const config = m.config!;
        const session = config.session;
        config.session = { ...session, cwd: spawnCwd };
        try {
            return connect.call(m);
        } finally {
            config.session = session;
        }
    };
}
