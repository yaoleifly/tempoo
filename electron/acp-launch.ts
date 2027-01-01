/**
 * ACP Launch Resolution & Environment
 *
 * Centralised, Lody-style resolution of how an ACP (Agent Client Protocol)
 * agent process is launched. This is the single source of truth for:
 *   - which npm package / binary backs each built-in ACP agent
 *   - how a command resolves to something spawnable (installed binary → npx auto-fetch)
 *   - the environment the agent process runs under (PATH augmentation, isolated
 *     npm cache for `npx`, auth-env scrubbing)
 *
 * Why this exists (the bug it fixes): Alma previously resolved an ACP command
 * (e.g. `claude-code-acp`) purely via `which -a`. When the binary was not
 * globally installed, resolution failed and the whole provider was unusable
 * (`[ACP] Could not resolve 'claude-code-acp' via which`). We
 * now fall back to `npx -y <package>` so the agent is fetched on demand, and we
 * augment PATH / login-shell dirs so `npx`, `node` and the agent bin resolve
 * even under the stripped environment a GUI Electron app inherits.
 *
 * How it resolves:
 *   - Alma's "installed" agents are GLOBAL npm installs whose bin lands on PATH,
 *     so the on-PATH check (`which`/`where`) is the local-install detection.
 *   - The npx fallback uses an isolated cache dir (`~/.alma/npm-cache`) so a
 *     corrupt user npm cache can't wedge ACP, and can be purged and retried.
 */

import { closeSync, existsSync, openSync, readdirSync, readFileSync, readSync, realpathSync, rmSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { resolveSpawnableCommand, type SpawnableCommand } from './windows-spawn-utils';

function commandCandidatesOnPath(command: string, pathValue: string = process.env.PATH || ''): string[] {
    const hasExtension = /\.[a-z0-9]+$/i.test(command);
    const extensions = process.platform === 'win32' && !hasExtension ? (process.env.PATHEXT || '.EXE;.CMD;.BAT;.COM').split(';') : [''];
    const candidates: string[] = [];
    for (const directory of pathValue.split(path.delimiter).filter(Boolean)) {
        for (const extension of extensions) {
            const candidate = path.join(directory, `${command}${extension}`);
            if (existsSync(candidate)) candidates.push(candidate);
        }
    }
    return candidates;
}

/**
 * Resolve the actual executable path for an ACP command using `which` (Unix) or
 * `where` (Windows).
 *
 * On Unix, uses `which -a` to find ALL matches and prefers an npm/node-managed
 * path over a standalone binary (Electron's PATH may differ from the user's shell,
 * and an older binary in `~/.local/bin` may shadow a newer npm-installed one).
 *
 * On Windows, npm creates `.cmd` wrappers; some packages (e.g. @zed-industries/codex-acp)
 * also ship a native binary that can be spawned directly, avoiding the timeouts
 * seen when spawning through the batch wrapper.
 *
 * @returns the resolved executable path, or the original command if resolution fails.
 */
/**
 * Results of the PATH/npm probes below, cached for the app's lifetime.
 *
 * Every probe is a SYNCHRONOUS child process on the main thread — `which -a`,
 * `where`, and on Windows `npm root -g`, which routes through npm.cmd → node
 * and is slow. Each carries a 5s timeout, so an unlucky run froze the whole UI
 * for five seconds, and running several tasks at once stacked those freezes:
 * this is the "Windows goes unresponsive while tasks run" report. None of these
 * answers change while the app is running, so probe once and remember.
 */
const acpCommandCache = new Map<string, string>();
const commandOnPathCache = new Map<string, boolean>();

/** Test seam: forget probe results (installs can appear between runs). */
export function clearAcpProbeCaches(): void {
    acpCommandCache.clear();
    commandOnPathCache.clear();
}

export function resolveAcpCommand(command: string): string {
    const cached = acpCommandCache.get(command);
    if (cached !== undefined) return cached;
    const resolved = resolveAcpCommandUncached(command);
    acpCommandCache.set(command, resolved);
    return resolved;
}

function resolveAcpCommandUncached(command: string): string {
    // If command is already an absolute path, return as-is
    if (path.isAbsolute(command)) {
        return command;
    }

    // Unix (macOS/Linux): inspect PATH directly, preferring npm-managed paths.
    if (process.platform !== 'win32') {
        const allPaths = commandCandidatesOnPath(command);
        if (allPaths.length > 0) {
            const npmPath = allPaths.find(
                p => p.includes('/node_modules/') || p.includes('/npm/') || p.includes('/node/') || p.includes('/pnpm/') || p.includes('/mise/')
            );
            const resolvedPath = npmPath || allPaths[0];
            console.log(`[ACP] Resolved '${command}' to: ${resolvedPath}` + (allPaths.length > 1 ? ` (from ${allPaths.length} candidates)` : ''));
            return resolvedPath;
        }
        return command;
    }

    // Windows: map known commands to their native binary (avoids .cmd wrapper timeouts).
    const nativeBinaryPaths: Record<string, string> = {
        'codex-acp': 'node_modules/@zed-industries/codex-acp/node_modules/@zed-industries/codex-acp-win32-x64/bin/codex-acp.exe',
    };

    const relativePath = nativeBinaryPaths[command];
    if (!relativePath) {
        return command;
    }

    try {
        const cmdPath = commandCandidatesOnPath(command)[0];
        if (cmdPath && cmdPath.toLowerCase().endsWith('.cmd')) {
            const npmDir = path.dirname(cmdPath);
            const nativeExePath = path.join(npmDir, relativePath);
            if (existsSync(nativeExePath)) {
                console.log(`[ACP] Resolved ${command} to native binary: ${nativeExePath}`);
                return nativeExePath;
            }
        }
    } catch (error) {
        console.log(`[ACP] Could not resolve native binary for ${command}, using original:`, error instanceof Error ? error.message : error);
    }

    return command;
}

/**
 * How the agent is being launched. Purely informational for logging + choosing
 * cold-start timeouts / retry behaviour.
 */
export type AcpLauncher = 'local' | 'npx';

/**
 * Definition of a built-in ACP agent: which npm package provides it, the bin it
 * installs on PATH, default CLI args to enter ACP mode, and how to install it.
 *
 * Keyed in {@link BUILTIN_ACP_AGENTS} by the `acpCommand` stored on the provider
 * (the historical command name), so this is drop-in with existing provider rows.
 */
export interface AcpAgentSetting {
    /** npm package that provides the ACP agent (used for the `npx -y` fallback). */
    packageName: string;
    /**
     * Version or dist-tag the `npx -y` fallback asks for. `latest` makes npx
     * check the registry on each launch; without one, npx keeps running
     * whatever version its cache got first, however old.
     */
    npxVersion?: string;
    /** Executable name placed on PATH by a global install. */
    binName: string;
    /** Args appended after the package spec to run the agent in ACP mode. */
    defaultArgs: string[];
    /** Human-facing install command shown when the agent can't be launched. */
    installHint: string;
}

/** The maintained Codex ACP adapter. */
export const CODEX_ACP_PACKAGE = '@agentclientprotocol/codex-acp';
/** Zed's deprecated one, still what older global installs and npx caches run. */
export const LEGACY_CODEX_ACP_PACKAGE = '@zed-industries/codex-acp';

/**
 * Built-in ACP agents Alma ships UI for. `acpCommand` (the map key) is the value
 * persisted on the provider row; e.g. `claude-code-acp`, `codex-acp`, `gemini`.
 */
export const BUILTIN_ACP_AGENTS: Record<string, AcpAgentSetting> = {
    // The provider row still stores acpCommand='claude-code-acp' for compatibility, but we
    // launch `acp-extension-claude` — a fork of Zed's claude-code-acp (same ACP interface)
    // that forwards `parent_tool_use_id` on subagent tool calls as
    // `_meta.claudeCode.parentToolUseId`. Zed's upstream drops that field, which makes
    // subagent (Task) inner tool calls impossible to nest reliably. The fork also ships
    // "improved timeout handling and logging". This is the same agent Lody uses.
    'claude-code-acp': {
        packageName: 'acp-extension-claude',
        binName: 'acp-extension-claude',
        defaultArgs: [],
        installHint: 'npm install -g acp-extension-claude',
    },
    // Zed's @zed-industries/codex-acp is deprecated, its last release (0.16.0)
    // too old for current Codex config: `model_reasoning_effort = "max"` made it
    // exit on start. The adapter moved to @agentclientprotocol/codex-acp, which
    // installs the same `codex-acp` bin. Its auth method ids differ
    // (codexAcpAuthMethodId).
    'codex-acp': {
        packageName: CODEX_ACP_PACKAGE,
        npxVersion: 'latest',
        binName: 'codex-acp',
        defaultArgs: [],
        installHint: `npm install -g ${CODEX_ACP_PACKAGE}`,
    },
    gemini: {
        packageName: '@google/gemini-cli',
        binName: 'gemini',
        defaultArgs: ['--experimental-acp'],
        installHint: 'npm install -g @google/gemini-cli',
    },
    // Command Code (Langbase) serves ACP itself: `cmd acp`. Its other bin names
    // are taken here, since `cmd` on Windows is cmd.exe. Sign-in is `cmd login`
    // in a terminal; the ACP session reuses it (Discord: ndemonctur).
    commandcode: {
        packageName: 'command-code',
        binName: 'commandcode',
        defaultArgs: ['acp'],
        installHint: 'npm install -g command-code',
    },
    // DeepSeek Harness serves ACP itself: `dsh --profile acp` (stdio, ACP v1).
    // It reads DEEPSEEK_API_KEY, else its own sign-in (`dsh web` → Settings →
    // Models). A developer preview, so npx takes the newest (Discord: ivan_lu).
    dsh: {
        packageName: '@deepseek-ai/dsh',
        npxVersion: 'latest',
        binName: 'dsh',
        defaultArgs: ['--profile', 'acp'],
        installHint: 'npm install -g @deepseek-ai/dsh',
    },
    // Tencent's CodeBuddy Code serves ACP itself: `codebuddy --acp` (stdio, ACP
    // v1). It reads CODEBUDDY_API_KEY, else the sign-in of its own terminal
    // screen. It moves fast, so npx takes the newest (X: @wsyfree).
    codebuddy: {
        packageName: '@tencent-ai/codebuddy-code',
        npxVersion: 'latest',
        binName: 'codebuddy',
        defaultArgs: ['--acp'],
        installHint: 'npm install -g @tencent-ai/codebuddy-code',
    },
    // Antigravity CLI (`agy`) — Google's successor to Gemini CLI for personal Google
    // accounts (Gemini CLI's "Sign in with Google" was retired for them in June 2026).
    // Before agy 1.5.1 had its own ACP server (`agy acp`, the preset since 0.4.1462)
    // this was the only way: the community `agy-acp` adapter, which
    // drives one interactive agy process per session over a PTY. The adapter resolves
    // the agy binary itself (AGY_BIN → ~/.local/bin/agy → PATH → auto-download from the
    // official GitHub releases), see agyLaunchOverrides(). Google sign-in has to be done
    // once by the user in their own terminal (`agy`); the adapter only offers a
    // terminal-type auth method, which Alma cannot drive headlessly.
    'agy-acp': {
        packageName: 'agy-acp',
        binName: 'agy-acp',
        defaultArgs: [],
        installHint: 'npm install -g agy-acp',
    },
};

/** True when this resolved launch (local bin or `npx -y agy-acp`) is the Antigravity adapter. */
export function isAgyAcpLaunch(resolvedCommand: string, args: string[] = []): boolean {
    const base = (resolvedCommand.split(/[\\/]/).pop() ?? '').replace(/\.(cmd|exe|ps1)$/i, '');
    if (base === 'agy-acp') return true;
    return isNpxCommand(resolvedCommand) && args.some(arg => arg === 'agy-acp' || arg.startsWith('agy-acp@'));
}

/** Where the official Antigravity CLI installer puts the `agy` binary. */
export function defaultAgyBinaryPath(): string {
    if (process.platform === 'win32') {
        const localAppData = process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local');
        return path.join(localAppData, 'agy', 'bin', 'agy.exe');
    }
    return path.join(os.homedir(), '.local', 'bin', 'agy');
}

function readHead(file: string, size: number): Buffer | null {
    let fd: number | undefined;
    try {
        fd = openSync(file, 'r');
        const head = Buffer.alloc(size);
        const n = readSync(fd, head, 0, size, 0);
        return head.subarray(0, n);
    } catch {
        return null;
    } finally {
        if (fd !== undefined) closeSync(fd);
    }
}

/** A Mach-O (thin or fat), ELF or PE executable — what the real agy CLI is. */
function isNativeExecutable(file: string): boolean {
    const head = readHead(file, 4);
    if (!head || head.length < 2) return false;
    if (head[0] === 0x4d && head[1] === 0x5a) return true; // MZ (PE)
    if (head.length < 4) return false;
    const magic = head.readUInt32BE(0);
    return [0xcffaedfe, 0xcefaedfe, 0xfeedfacf, 0xfeedface, 0xcafebabe, 0x7f454c46].includes(magic);
}

/**
 * The CLI a `#!` wrapper named agy hands off to, when it is one: Homebrew's
 * `antigravity-cli` cask installs /opt/homebrew/bin/agy as a bash script that
 * exports AGY_CLI_DISABLE_AUTO_UPDATE and `exec`s the native binary in the
 * Caskroom. The IDE's shim is a VS Code launcher (ELECTRON_RUN_AS_NODE, cli.js)
 * and never execs a native agy, so it yields null.
 */
export function agyWrapperTarget(file: string): string | null {
    const head = readHead(file, 64 * 1024);
    if (!head || head.length < 2 || head.toString('latin1', 0, 2) !== '#!') return null;
    const text = head.toString('utf8');
    if (/ELECTRON_RUN_AS_NODE|\bcli\.js\b/.test(text)) return null;
    for (const m of text.matchAll(/^\s*exec\s+(?:"([^"]+)"|'([^']+)'|([^\s"';&|]+))/gm)) {
        const target = m[1] ?? m[2] ?? m[3];
        if (target && path.isAbsolute(target) && isNativeExecutable(target)) return target;
    }
    return null;
}

/** An agy that is the CLI: the native binary itself, or a wrapper that execs it. */
function isAgyCli(file: string): boolean {
    return isNativeExecutable(file) || agyWrapperTarget(file) !== null;
}

/** A PATH dir that holds nothing but agy / Antigravity launchers (safe to drop). */
function isAgyOnlyDir(dir: string): boolean {
    try {
        return readdirSync(dir).every(name => name.startsWith('.') || /^(agy|antigravity)/i.test(name));
    } catch {
        return false;
    }
}

/**
 * Extra env for the agy-acp adapter so it finds the *CLI* `agy`, not the IDE's shim.
 *
 * The Antigravity IDE (a VS Code fork) also installs a bash launcher named `agy`
 * (~/.antigravity/antigravity/bin/agy) that opens the IDE window. agy-acp resolves its
 * agy in the order AGY_BIN → ~/.local/bin/agy → first `agy` on PATH → auto-download, so
 * on a machine with the IDE but without the CLI the PATH step would launch the IDE and
 * hang the session. Precedence here:
 *  1. a user-set AGY_BIN that exists is left alone;
 *  2. else the official install location, when present, is pinned via AGY_BIN;
 *  3. else the first CLI agy on PATH — a native binary or a wrapper script that execs
 *     one, like Homebrew's cask — is pinned via AGY_BIN, always by its full path:
 *     the adapter runs each turn in node-pty, whose Windows ConPTY spawn looks a bare
 *     `agy` up on Path without PATHEXT, so it never finds agy.exe and every turn failed
 *     with "Internal error: File not found: " (X: @involvements);
 *  4. else PATH dirs whose agy is the IDE shim are dropped, but only when they hold
 *     nothing else: /opt/homebrew/bin also holds node and npx, and dropping it left
 *     `npx` unspawnable (ENOENT) for the adapter itself.
 */
export function agyLaunchOverrides(pathValue: string, env: Record<string, string | undefined> = process.env): Record<string, string> {
    const overrides: Record<string, string> = {};
    if (env.AGY_BIN && existsSync(env.AGY_BIN)) {
        return overrides;
    }
    const official = defaultAgyBinaryPath();
    if (existsSync(official)) {
        overrides.AGY_BIN = official;
        return overrides;
    }
    const candidates = process.platform === 'win32' ? ['agy.exe', 'agy'] : ['agy'];
    const parts = pathValue.split(path.delimiter);
    const shimDirs = new Set<string>();
    for (const dir of parts) {
        if (!dir) continue;
        const found = candidates.map(name => path.join(dir, name)).find(file => existsSync(file));
        if (!found) continue;
        if (isAgyCli(found) || !readHead(found, 2)?.equals(Buffer.from('#!'))) {
            overrides.AGY_BIN = found;
            return overrides;
        }
        shimDirs.add(dir);
    }
    const kept = parts.filter(dir => !shimDirs.has(dir) || !isAgyOnlyDir(dir));
    if (kept.length !== parts.length) {
        overrides[pathEnvKey()] = kept.join(path.delimiter);
    }
    return overrides;
}

/**
 * The Antigravity CLI to run `agy acp` with: AGY_BIN when it exists, else the
 * official install location, else the first CLI agy on PATH — never the IDE's
 * `agy` shim, which opens an IDE window instead of serving ACP. null when
 * none is installed.
 */
export function resolveAgyCliPath(pathValue: string, env: Record<string, string | undefined> = process.env): string | null {
    if (env.AGY_BIN && existsSync(env.AGY_BIN)) return env.AGY_BIN;
    const official = defaultAgyBinaryPath();
    if (existsSync(official)) return official;
    const candidates = process.platform === 'win32' ? ['agy.exe', 'agy'] : ['agy'];
    for (const dir of pathValue.split(path.delimiter)) {
        if (!dir) continue;
        const found = candidates.map(name => path.join(dir, name)).find(file => existsSync(file));
        if (found && (isAgyCli(found) || !readHead(found, 2)?.equals(Buffer.from('#!')))) return found;
    }
    return null;
}

/**
 * An `agy` provider: the official CLI's own ACP server (`agy acp`, agy 1.5.1+),
 * or the older community `agy-acp` adapter.
 */
export function isAgyCommand(command: string | null | undefined): boolean {
    const base = (command ?? '').split(/[\\/]/).pop()?.replace(/\.(cmd|exe|ps1)$/i, '') ?? '';
    return base === 'agy' || base === 'agy-acp';
}

/**
 * Whether `command` invokes DeepSeek Harness (`dsh`), whose ACP model option
 * values are opaque JSON tuples `["provider","model"]` that must never be
 * normalized as display names (X: @CNSA0422).
 */
export function isDshCommand(command: string | null | undefined): boolean {
    const base = (command ?? '').split(/[\\/]/).pop()?.replace(/\.(cmd|exe|ps1)$/i, '') ?? '';
    return base === 'dsh';
}

/**
 * Whether `command` invokes `pi-acp`, whose model ids are `provider/model` with
 * case-sensitive provider ids (GitHub: alma#162).
 */
export function isPiCommand(command: string | null | undefined): boolean {
    const base = (command ?? '').split(/[\\/]/).pop()?.replace(/\.(cmd|exe|ps1)$/i, '') ?? '';
    return base === 'pi-acp';
}

/**
 * The model id an agent run by `command` is asked for: a display name used as an id
 * ("Opus (latest)") is cut to its first word, lowercased. The agents whose option values
 * look like that themselves keep theirs: agy lists display names (Discord: 思维怪怪),
 * `dsh` JSON tuples `["provider","model"]` (X: @CNSA0422), `pi-acp` case-sensitive ids.
 */
export function acpAgentModelId(command: string | null | undefined, modelId: string): string {
    if (isAgyCommand(command) || isDshCommand(command) || isPiCommand(command) || modelId.startsWith('[')) return modelId;
    return modelId.includes('(') || /^[A-Z]/.test(modelId) ? modelId.split(/[\s(]/)[0].toLowerCase() : modelId;
}

/** Isolated npm cache for `npx`-launched ACP agents (separate from the user's global cache). */
export const ACP_NPM_CACHE_DIR = path.join(os.homedir(), '.alma', 'npm-cache');

/** A resolved, directly-spawnable launch for an ACP agent. */
export interface ResolvedAcpLaunch extends SpawnableCommand {
    /** Whether we're launching a local binary or fetching via `npx`. */
    launcher: AcpLauncher;
    /** Short description of how the command was resolved (for logs). */
    source: string;
}

/**
 * Extra directories prepended to PATH so `npx`, `node` and agent binaries resolve
 * under the minimal environment a packaged GUI Electron app inherits. Mirrors
 * Alma's existing `claude-cli-model.buildEnv` plus Lody's `~/.claude/local` / `~/bin`.
 */
function acpExtraPathDirs(): string[] {
    const home = os.homedir();
    return [
        path.join(home, '.local', 'bin'),
        path.join(home, 'bin'),
        path.join(home, '.claude', 'local'),
        '/usr/local/bin',
        '/opt/homebrew/bin',
        '/opt/homebrew/sbin',
        path.join(home, '.bun', 'bin'),
        path.join(home, '.cargo', 'bin'),
        path.join(home, '.npm-global', 'bin'),
    ];
}

/** Case-correct PATH key (Windows uses `Path`; env access is case-insensitive but object keys are not). */
function pathEnvKey(): string {
    if (process.platform !== 'win32') {
        return 'PATH';
    }
    return Object.keys(process.env).find(k => k.toLowerCase() === 'path') ?? 'Path';
}

/** True if `command`'s basename is `npx` (with or without a `.cmd`/path prefix). */
export function isNpxCommand(command: string): boolean {
    const base = path.basename(command.trim().replace(/\\/g, '/')).toLowerCase();
    return base === 'npx' || base === 'npx.cmd';
}

/**
 * Whether `binName` is discoverable on the current PATH via `which`/`where`.
 * Used to decide between launching an installed binary vs. the `npx` fallback.
 */
function isCommandOnPath(binName: string): boolean {
    const cached = commandOnPathCache.get(binName);
    if (cached !== undefined) return cached;
    const found = isCommandOnPathUncached(binName);
    commandOnPathCache.set(binName, found);
    return found;
}

function isCommandOnPathUncached(binName: string): boolean {
    return commandCandidatesOnPath(binName).length > 0;
}

/**
 * The auth method an agent is run with: the provider's own, else the one an
 * agent can't start a session without. The Cursor CLI answers session/new
 * with "Authentication required" until it is told to use its `cursor-agent
 * login` (Discord: AAA).
 */
export function acpAuthMethodFor(acpCommand: string | undefined, configured: string | undefined): string | undefined {
    if (configured) return configured;
    if (acpCommand === 'cursor-agent' || acpCommand === 'agent') return 'cursor_login';
    return undefined;
}

/**
 * The env an agent reads its own API key from, for a key pasted on the ACP
 * provider itself: Command Code takes COMMAND_CODE_API_KEY over its
 * `cmd login` (Discord: ndemonctur). undefined for an agent without one, or
 * no key.
 */
export function acpAgentKeyEnv(acpCommand: string | undefined, apiKey: string | undefined): Record<string, string> | undefined {
    const key = apiKey?.trim();
    if (!key) return undefined;
    if (acpCommand === 'commandcode') return { COMMAND_CODE_API_KEY: key };
    if (acpCommand === 'dsh') return { DEEPSEEK_API_KEY: key };
    if (acpCommand === 'codebuddy') return { CODEBUDDY_API_KEY: key };
    if (acpCommand === 'cursor-agent' || acpCommand === 'agent') return { CURSOR_API_KEY: key };
    return undefined;
}

/**
 * Resolve an ACP `command` + `args` into a directly-spawnable launch, mirroring
 * Lody's precedence:
 *   1. absolute path            → run as-is
 *   2. installed on PATH        → resolve to the full binary path (local install)
 *   3. known built-in agent     → `npx -y <package> <args>` auto-fetch fallback
 *   4. unknown & not found      → best-effort passthrough (surfaces a clear ENOENT)
 *
 * `args` from the provider row already carry the ACP-mode flags (e.g. gemini's
 * `--experimental-acp`); when empty we fall back to the agent's `defaultArgs`.
 * The result is always run through {@link resolveSpawnableCommand} so a Windows
 * `.cmd` (including `npx.cmd`) is routed via `cmd.exe /c` without a shell.
 */
export function resolveAcpLaunch(command: string, args: string[] = []): ResolvedAcpLaunch {
    const agent = BUILTIN_ACP_AGENTS[command];
    const finalArgs = args.length > 0 ? args : (agent?.defaultArgs ?? []);

    // The Antigravity CLI's own ACP server: `agy acp`. Resolved like the
    // adapter resolves it, so the IDE's `agy` shim on PATH is never launched.
    if (command === 'agy') {
        const agyArgs = args.length > 0 ? args : ['acp'];
        const bin = resolveAgyCliPath(augmentedAcpPath().value);
        if (bin) return { ...resolveSpawnableCommand(bin, agyArgs), launcher: 'local', source: 'agy-cli' };
        return { ...resolveSpawnableCommand(command, agyArgs), launcher: 'local', source: 'unresolved' };
    }

    // 1. Absolute path — trust the caller.
    if (path.isAbsolute(command)) {
        return { ...resolveSpawnableCommand(command, finalArgs), launcher: 'local', source: 'absolute-path' };
    }

    // 2. Installed on PATH (global npm install / version manager) — this is Alma's
    //    "local install detection". For a known agent we probe the agent's real binName
    //    (e.g. acp-extension-claude), NOT the historical acpCommand (claude-code-acp) —
    //    otherwise a different package sharing that command name (Zed's claude-code-acp)
    //    could shadow the package we actually want to launch. resolveAcpCommand also
    //    applies the npm-managed preference and the Windows native-binary mapping.
    const binName = agent?.binName ?? command;
    if (isCommandOnPath(binName)) {
        const resolved = resolveAcpCommand(binName);
        // A global `codex-acp` that is still Zed's deprecated 0.16.0 has no
        // Fast mode (or anything newer) and never updates: run the maintained
        // adapter instead (Discord: Sloan — /fast said the model had none).
        if (!(command === 'codex-acp' && codexAcpFlavor(resolved) === 'legacy')) {
            return { ...resolveSpawnableCommand(resolved, finalArgs), launcher: 'local', source: 'path' };
        }
        console.log(`[ACP] Skipping ${resolved}: it is the deprecated ${LEGACY_CODEX_ACP_PACKAGE}`);
    }

    // 3. Known agent, not installed — fetch on demand via npx.
    if (agent) {
        const spec = agent.npxVersion ? `${agent.packageName}@${agent.npxVersion}` : agent.packageName;
        const npxArgs = ['-y', spec, ...finalArgs];
        return { ...resolveSpawnableCommand(npxExecutable(), npxArgs), launcher: 'npx', source: `npx:${agent.packageName}` };
    }

    // 4. Unknown command that isn't installed — pass through; the spawn will
    //    fail with a clear ENOENT the caller can surface.
    return { ...resolveSpawnableCommand(command, finalArgs), launcher: 'local', source: 'unresolved' };
}

/**
 * npx as an absolute path off Windows, looked up on the PATH the agent will run
 * under: a bare `npx` is resolved by spawn against the *child's* env PATH, so any
 * PATH override (agy's shim filtering) could make it ENOENT. Windows keeps the
 * bare name for resolveSpawnableCommand's `.cmd` routing.
 */
function npxExecutable(): string {
    if (process.platform === 'win32') return 'npx';
    return commandCandidatesOnPath('npx', augmentedAcpPath().value)[0] ?? 'npx';
}

/** The PATH an ACP agent runs under: the inherited PATH with the extra login-shell dirs that exist prepended. */
export function augmentedAcpPath(): { key: string; value: string } {
    const key = pathEnvKey();
    const currentPath = process.env[key] || '';
    const parts = currentPath.split(path.delimiter);
    const toAdd = acpExtraPathDirs().filter(dir => existsSync(dir) && !parts.includes(dir));
    return { key, value: toAdd.length > 0 ? `${toAdd.join(path.delimiter)}${path.delimiter}${currentPath}` : currentPath };
}

/**
 * Build the environment override object handed to the ACP provider for a spawn.
 *
 * The provider merges this over `process.env`, so we only return overrides:
 *   - augmented PATH (extra login-shell / package-manager dirs that exist)
 *   - an isolated npm cache dir when launching via `npx`
 *   - the external API-provider env (ANTHROPIC_* / OPENAI_* ...) merged last
 *   - a scrub of inherited `ANTHROPIC_API_KEY` when we supply `ANTHROPIC_AUTH_TOKEN`,
 *     which otherwise conflict and make Claude Code reject auth
 *
 * @param resolvedCommand the resolved launch command (used to detect `npx`)
 * @param apiProviderEnv  external API-provider env vars (may contain undefined values)
 */
/**
 * The environment variables set on the provider itself (Settings → Providers →
 * the agent → Environment variables): CLAUDE_CONFIG_DIR, CLAUDE_CODE_EXECUTABLE,
 * a wrapper's own switches and the like, without a wrapper script (Discord:
 * Kotori0629). They go on top of what Alma sets, so the user's value wins.
 * Anything that is not a NAME → string pair is left out.
 */
export function acpUserEnv(env: unknown): Record<string, string> | undefined {
    if (!env || typeof env !== 'object' || Array.isArray(env)) return undefined;
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(env as Record<string, unknown>)) {
        if (/^[A-Za-z_][A-Za-z0-9_]*$/.test(k) && typeof v === 'string') out[k] = v;
    }
    return Object.keys(out).length ? out : undefined;
}

/** {@link acpUserEnv} laid over an env Alma built (auth, linked provider). */
export function withAcpUserEnv<T extends Record<string, string | undefined>>(env: T | undefined, userEnv: unknown): T | undefined {
    const user = acpUserEnv(userEnv);
    return user ? ({ ...(env ?? {}), ...user } as T) : env;
}

export function buildAcpEnv(resolvedCommand: string, apiProviderEnv?: Record<string, string | undefined>, resolvedArgs: string[] = []): Record<string, string> {
    const overrides: Record<string, string> = {};

    // PATH augmentation — prepend existing extra dirs not already present.
    const { key, value } = augmentedAcpPath();
    overrides[key] = value;

    // Antigravity adapter: make sure it resolves the CLI `agy`, never the IDE's shim.
    if (isAgyAcpLaunch(resolvedCommand, resolvedArgs)) {
        Object.assign(overrides, agyLaunchOverrides(overrides[key]));
    }

    // Isolated npm cache so a corrupt global cache can't wedge npx cold starts.
    if (isNpxCommand(resolvedCommand)) {
        overrides.npm_config_cache = ACP_NPM_CACHE_DIR;
        overrides.NPM_CONFIG_CACHE = ACP_NPM_CACHE_DIR;
    }

    const api = apiProviderEnv ?? {};

    // Scrub Claude Code's nested-session guard vars: if Alma itself was launched from
    // inside a Claude Code session (dev from a CC terminal, `claude` spawning the app),
    // the inherited CLAUDECODE/* vars make the claude CLI inside the ACP agent refuse
    // to boot ("cannot be launched inside another Claude Code session"). Alma's ACP
    // agent is not a nested interactive session, so neutralize the guard. Empty string
    // reads as unset by the CLI's truthiness check.
    for (const guardVar of ['CLAUDECODE', 'CLAUDE_CODE_ENTRYPOINT', 'CLAUDE_CODE_SSE_PORT']) {
        if (process.env[guardVar]) {
            overrides[guardVar] = '';
        }
    }

    // Scrub a conflicting inherited API key: when we authenticate via
    // ANTHROPIC_AUTH_TOKEN, a stray ANTHROPIC_API_KEY (from the user's shell)
    // makes Claude Code error on "both set". Empty string reads as unset.
    if (api.ANTHROPIC_AUTH_TOKEN && !api.ANTHROPIC_API_KEY && process.env.ANTHROPIC_API_KEY) {
        overrides.ANTHROPIC_API_KEY = '';
    }

    for (const [k, v] of Object.entries(api)) {
        if (typeof v === 'string') {
            overrides[k] = v;
        }
    }

    return overrides;
}

/**
 * Backward-compatible `{command, args}` resolver used by existing call sites.
 * Delegates to {@link resolveAcpLaunch} so every caller transparently gains the
 * npx auto-fetch fallback + Windows spawn normalisation.
 */
export function resolveAcpSpawn(command: string, args: string[] = []): SpawnableCommand {
    const launch = resolveAcpLaunch(command, args);
    return { command: launch.command, args: launch.args };
}

/** Install instruction for a given ACP command (falls back to a generic hint). */
export function getAcpInstallHint(command: string): string {
    if (command === 'agy') return 'Install the Antigravity CLI (https://antigravity.google/cli), then run `agy` once to sign in';
    return BUILTIN_ACP_AGENTS[command]?.installHint ?? `Install the "${command}" CLI and ensure it is on your PATH`;
}

/**
 * A generous cold-start timeout for `npx`-launched agents (first run downloads
 * the package), vs. a snappy timeout for an already-installed local binary.
 */
export function acpInitTimeoutMs(launcher: AcpLauncher): number {
    return launcher === 'npx' ? 90_000 : 15_000;
}

/**
 * Purge Alma's isolated npx cache so a broken/partial install can be re-fetched
 * cleanly on the next attempt. Best-effort; mirrors Lody's cache-recovery step.
 */
export function purgeAcpNpxCache(): void {
    try {
        rmSync(path.join(ACP_NPM_CACHE_DIR, '_npx'), { recursive: true, force: true });
    } catch {
        // best-effort
    }
}

/**
 * Which Codex ACP adapter a resolved launch runs: `current` for
 * @agentclientprotocol/codex-acp, `legacy` for Zed's, null when it can't be
 * told (a binary that names neither package). npx launches name the package
 * in their args; an installed `codex-acp` is a symlink or a shim (`.cmd`, a
 * pnpm shell script) into its package's directory.
 */
export function codexAcpFlavor(command: string, args: string[] = [], inspect: (file: string) => string = inspectLaunchFile): 'current' | 'legacy' | null {
    const fromText = (text: string) => {
        const t = text.replace(/\\/g, '/');
        if (t.includes(CODEX_ACP_PACKAGE)) return 'current' as const;
        if (t.includes(LEGACY_CODEX_ACP_PACKAGE)) return 'legacy' as const;
        return null;
    };
    if (isNpxCommand(command) || /(^|[\\/])cmd(\.exe)?$/i.test(command)) {
        const found = fromText(args.join(' '));
        if (found || isNpxCommand(command)) return found;
    }
    const target = [command, ...args].find(a => /codex-acp/i.test(a));
    if (!target) return null;
    return fromText(target) ?? fromText(inspect(target));
}

/** A launch file's real path and the head of its text: enough to see which package a bin or shim points into. */
function inspectLaunchFile(file: string): string {
    let real = file;
    try {
        real = realpathSync(file);
    } catch {
        return '';
    }
    let head = '';
    let fd: number | undefined;
    try {
        fd = openSync(real, 'r');
        const buf = Buffer.alloc(4096);
        const n = readSync(fd, buf, 0, buf.length, 0);
        head = buf.subarray(0, n).toString('latin1');
    } catch {
        /* unreadable: the path alone decides */
    } finally {
        if (fd !== undefined) closeSync(fd);
    }
    return `${real}\n${head}`;
}

/** The model provider Alma hands Codex. */
const CODEX_KEY_PROVIDER = 'alma_linked';

export interface CodexKeyLaunch<T> {
    authMethodId?: string;
    args: string[];
    env: T | undefined;
}

/**
 * How codex-acp runs on an API key — a linked provider's, or the one its auth
 * method reads from the environment.
 *
 * Not through the adapter's API-key sign-in: that writes the key over the
 * login in the user's own ~/.codex/auth.json, so their Codex lost its ChatGPT
 * login with every message (X: @fuer9981). The key goes along as a model
 * provider of this launch alone, in the adapter's MODEL_PROVIDER and
 * CODEX_CONFIG (Zed's old adapter takes -c), and ~/.codex stays as it is.
 * Codex reads the address there too: it no longer looks at OPENAI_BASE_URL.
 *
 * A key the user set without a linked provider still signs in when there is no
 * ChatGPT login to lose: their config.toml may name a provider of its own that
 * uses that login. Any other agent or auth method: the method in the adapter's
 * own words, the rest as it was. Asking twice changes nothing.
 */
export function codexKeyLaunch<T extends Record<string, string | undefined>>(
    linked: boolean,
    authMethodId: string | undefined,
    command: string,
    args: string[],
    env: T | undefined,
    inspect?: (file: string) => string
): CodexKeyLaunch<T> {
    const envOr = (name: string) => env?.[name] ?? process.env[name] ?? '';
    if (
        (authMethodId !== 'openai-api-key' && authMethodId !== 'codex-api-key') ||
        ![command, ...args].join(' ').toLowerCase().includes('codex-acp') ||
        (!linked && !codexChatGptLogin(envOr('CODEX_HOME')))
    ) {
        return { authMethodId: codexAcpAuthMethodId(authMethodId, command, args, inspect), args, env };
    }
    const names = authMethodId === 'codex-api-key' ? ['CODEX_API_KEY', 'OPENAI_API_KEY'] : ['OPENAI_API_KEY', 'CODEX_API_KEY'];
    let keyName = names.find(name => envOr(name));
    // No key to use: Codex runs on its own login.
    if (!keyName && !linked) return { args, env };
    const key = keyName ? envOr(keyName) : 'none'; // a provider without one; Codex refuses an empty key
    keyName ??= 'OPENAI_API_KEY';
    const provider = {
        name: 'Alma',
        base_url: envOr('OPENAI_BASE_URL') || 'https://api.openai.com/v1',
        env_key: keyName,
        wire_api: 'responses',
    };

    let nextArgs = args;
    if (codexAcpFlavor(command, args, inspect) === 'legacy') {
        nextArgs = [...args, '-c', `model_provider=${CODEX_KEY_PROVIDER}`];
        for (const [field, value] of Object.entries(provider)) {
            nextArgs.push('-c', `model_providers.${CODEX_KEY_PROVIDER}.${field}=${value}`);
        }
    }

    // A CODEX_CONFIG of the user's own stays, with this provider added; one
    // that isn't an object is the adapter's to complain about.
    const isObject = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
    let config: Record<string, unknown> = {};
    const own = envOr('CODEX_CONFIG');
    if (own) {
        let parsed: unknown;
        try {
            parsed = JSON.parse(own);
        } catch {
            /* not JSON: below */
        }
        if (!isObject(parsed)) return { args: nextArgs, env: { ...env, [keyName]: key } as unknown as T };
        config = parsed;
    }
    const providers = isObject(config.model_providers) ? config.model_providers : {};
    config.model_provider = CODEX_KEY_PROVIDER;
    config.model_providers = { ...providers, [CODEX_KEY_PROVIDER]: provider };
    return {
        args: nextArgs,
        env: { ...env, [keyName]: key, MODEL_PROVIDER: CODEX_KEY_PROVIDER, CODEX_CONFIG: JSON.stringify(config) } as unknown as T,
    };
}

/** Codex on this computer is signed in with ChatGPT. */
function codexChatGptLogin(codexHome: string): boolean {
    try {
        const auth = JSON.parse(readFileSync(path.join(codexHome || path.join(os.homedir(), '.codex'), 'auth.json'), 'utf-8'));
        return !!auth?.tokens;
    } catch {
        return false;
    }
}

/** Zed adapter auth method ids → @agentclientprotocol/codex-acp's. */
const CODEX_ACP_AUTH_IDS: Record<string, string> = {
    'openai-api-key': 'api-key',
    'codex-api-key': 'api-key',
    chatgpt: 'chat-gpt',
};

/**
 * The auth method id to hand the agent. Providers store Zed's ids
 * (`openai-api-key`…); @agentclientprotocol/codex-acp offers `api-key` and
 * `chat-gpt`, and the ACP SDK skips authenticating with an id the agent
 * doesn't offer, so session/new then fails "Authentication required".
 */
export function codexAcpAuthMethodId(
    authMethodId: string | undefined,
    command: string,
    args: string[] = [],
    inspect?: (file: string) => string
): string | undefined {
    if (!authMethodId || !CODEX_ACP_AUTH_IDS[authMethodId]) return authMethodId;
    return codexAcpFlavor(command, args, inspect) === 'current' ? CODEX_ACP_AUTH_IDS[authMethodId] : authMethodId;
}
