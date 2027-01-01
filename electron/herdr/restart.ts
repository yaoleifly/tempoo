/**
 * Restarting the agent in a pane: quit it and open the same session again,
 * with the flags it was started with. The phone asks for it in one request
 * and the whole thing runs here, so a phone that drops off halfway can't
 * leave the agent quit and never reopened.
 */
import { HerdrRpcError } from './client';
import {
    applyPermissionMode,
    hasExplicitPermissionFlag,
    parsePermissionMode,
    supportsPermissionMode,
    writePiPermissionMode,
    type HerdrObservedPermissionMode,
    type HerdrPermissionMode,
    type PermissionModeAgent,
} from './permission-mode';
export type ResumableAgent = 'claude' | 'codex' | 'pi' | 'omp' | 'agy';

/** agy opens a conversation again with `--resume <id>`, so its chats sleep and archive too (#901). */
export function isResumable(agent: string | null | undefined): agent is ResumableAgent {
    return agent === 'claude' || agent === 'codex' || agent === 'pi' || agent === 'omp' || agent === 'agy';
}

/** An agent started again in its pane on the session it has: a CodeBuddy too, whose chats can't be slept or archived yet. */
function canRestart(agent: string | null | undefined): agent is ResumableAgent | 'codebuddy' {
    return isResumable(agent) || agent === 'codebuddy';
}

interface FlagTable {
    /** Flags that take one value. */
    value: string[];
    /** Flags that take every value up to the next flag. */
    variadic: string[];
    /** Flags that take no value, so a word after one is the prompt. */
    bool: string[];
    /** Session flags, dropped: the restart picks the session itself. */
    dropBool: string[];
    dropValue: string[];
    /** A subcommand that opens a session, dropped with its words (codex resume <id>). */
    dropSub?: string[];
}

const FLAGS: Record<ResumableAgent, FlagTable> = {
    claude: {
        value: [
            '--model',
            '--permission-mode',
            '--settings',
            '--agent',
            '--agents',
            '--append-system-prompt',
            '--system-prompt',
            '--fallback-model',
            '--setting-sources',
            '--plugin-dir',
            '--output-format',
            '--input-format',
            '--max-turns',
            '--name',
        ],
        variadic: ['--add-dir', '--mcp-config', '--allowedTools', '--allowed-tools', '--disallowedTools', '--disallowed-tools', '--betas', '--tools'],
        bool: [
            '--dangerously-skip-permissions',
            '--allow-dangerously-skip-permissions',
            '--verbose',
            '--ide',
            '--chrome',
            '--no-chrome',
            '--strict-mcp-config',
            '--debug',
        ],
        dropBool: ['-c', '--continue', '--fork-session', '-p', '--print'],
        dropValue: ['--session-id'],
    },
    codex: {
        value: ['-m', '--model', '-c', '--config', '-p', '--profile', '-s', '--sandbox', '-a', '--ask-for-approval', '-C', '--cd', '--local-provider', '--add-dir', '--enable', '--disable', '--env', '--remote', '--remote-auth-token-env'],
        variadic: ['-i', '--image'],
        bool: ['--yolo', '--dangerously-bypass-approvals-and-sandbox', '--full-auto', '--search', '--oss', '--no-alt-screen', '--no-daemon', '--approve-for-me', '--dangerously-bypass-hook-trust', '--strict-config', '--cloud'],
        // --worktree makes another worktree, and `codex resume` refuses it.
        dropBool: ['--last', '--all', '--include-non-interactive', '--worktree'],
        dropValue: [],
        dropSub: ['resume', 'fork'],
    },
    pi: {
        value: [
            '--provider',
            '--model',
            '--api-key',
            '--system-prompt',
            '--append-system-prompt',
            '--thinking',
            '--session-dir',
            '--mode',
            '-n',
            '--name',
            '--tools',
            '--extension',
            '-e',
        ],
        variadic: ['--models'],
        bool: ['--no-tools', '--no-extensions', '--offline', '--verbose', '--approve', '-a', '--no-approve', '-na'],
        dropBool: ['-c', '--continue', '--no-session'],
        dropValue: ['--session', '--session-id', '--fork'],
    },
    omp: {
        value: [
            '--model',
            '--smol',
            '--slow',
            '--plan',
            '--prewalk-into',
            '--plan-yolo-into',
            '--provider',
            '--api-key',
            '--system-prompt',
            '--system-prompt-template',
            '--append-system-prompt',
            '--profile',
            '--cwd',
            '--mode',
            '--config',
            '--add-dir',
            '--session-dir',
            '--models',
            '--tools',
            '--thinking',
            '--service-tier',
            '--hook',
            '-e',
            '--extension',
            '--skills',
            '--spinner-interval',
            '--max-fps',
            '--motion',
            '--max-time',
            '--warn-cost',
            '--max-cost',
            '--approval-mode',
        ],
        variadic: [],
        bool: [
            '--prewalk',
            '--no-prewalk',
            '--plan-yolo',
            '--allow-home',
            '--no-tools',
            '--no-judge',
            '--no-spotlight',
            '--offline',
            '--no-lsp',
            '--no-pty',
            '--hide-thinking',
            '--advisor',
            '--external-thinking',
            '--no-extensions',
            '--no-skills',
            '--no-rules',
            '--no-context-files',
            '--no-title',
            '--no-ui',
            '--auto-approve',
            '--yolo',
        ],
        // --goal starts a fresh session and refuses an explicit resume.
        dropBool: ['-c', '--continue', '--no-session', '-p', '--print', '--from-claude', '--from-codex'],
        dropValue: ['--restore', '--goal', '--export', '--alias'],
    },
    agy: {
        value: [
            '--agent',
            '--effort',
            '--mode',
            '--model',
            '--project',
            '--settings',
            '--log-file',
            '--input-format',
            '--output-format',
            '--json-schema',
            '--print-timeout',
        ],
        variadic: ['--add-dir'],
        bool: ['--dangerously-skip-permissions', '--sandbox', '--remote-agent', '--remote-control', '--disable-slash-commands'],
        // --new-project would make another project; -i's prompt is in the conversation already.
        dropBool: ['-c', '--continue', '-p', '--print', '--prompt', '--new-project'],
        dropValue: ['--conversation', '-i', '--prompt-interactive'],
    },
};

/** Flag tables for non-archive-resumable agents that still support live permission-mode restarts. */
const EXTRA_FLAGS: Partial<Record<PermissionModeAgent, FlagTable>> = {
    codebuddy: {
        value: [
            '--model',
            '--effort',
            '--permission-mode',
            '--permission-mode-before-plan',
            '--subagent-permission-mode',
            '--context-window',
            '--autocompact',
            '--append-system-prompt',
            '--system-prompt',
            '--system-prompt-file',
            '--prompt-vars-file',
            '--settings',
            '--setting-sources',
            '--agent',
            '--agents',
            '--tools',
            '--tool-mode',
            '--text-to-image-model',
            '--image-to-image-model',
            '--channels',
            '--max-turns',
            '--port',
            '--host',
        ],
        variadic: ['--add-dir', '--mcp-config', '--allowedTools', '--disallowedTools', '--plugin-dir', '-H', '--header'],
        bool: ['-y', '--dangerously-skip-permissions', '--verbose', '--ide', '--strict-mcp-config', '--brief', '--multitask', '--swarm'],
        dropBool: ['-c', '--continue', '-p', '--print', '--fork-session', '--resume-create-missing', '--worktree', '-w'],
        dropValue: ['--session-id', '--worktree-branch'],
    },
    opencode: {
        value: ['--server', '--log-level'],
        variadic: [],
        bool: ['--auto', '--standalone', '--print-logs'],
        dropBool: ['-c', '--continue'],
        dropValue: ['-s', '--session', '-p', '--prompt'],
    },
    grok: {
        value: [
            '-m',
            '--model',
            '--reasoning-effort',
            '--effort',
            '--permission-mode',
            '--sandbox',
            '--agent',
            '--agents',
            '--cwd',
            '--leader-socket',
            '--max-turns',
            '--output-format',
            '--system-prompt',
            '--system-prompt-file',
            '--system-prompt-override',
            '--rules',
            '--debug-file',
            '--json-schema',
        ],
        variadic: ['--add-dir', '--allow', '--allowedTools', '--allowed-tools', '--deny', '--disallowedTools', '--disallowed-tools', '--tools'],
        bool: [
            '--always-approve',
            '--debug',
            '--disable-web-search',
            '--fullscreen',
            '--minimal',
            '--no-alt-screen',
            '--no-memory',
            '--no-plan',
            '--no-subagents',
            '--oauth',
            '--verbatim',
            '--restore-code',
        ],
        dropBool: ['-c', '--continue', '--fork-session'],
        dropValue: ['-s', '--session-id', '-p', '--single', '--prompt-file', '--prompt-json'],
    },
    devin: {
        value: ['--model', '--permission-mode', '--config', '--process-model', '--verbosity', '--respect-workspace-trust'],
        variadic: [],
        bool: ['--sandbox', '--cloud'],
        dropBool: ['-c', '--continue'],
        dropValue: ['-p', '--print', '--prompt-file', '--export'],
    },
    amp: {
        value: [
            '--visibility',
            '--settings-file',
            '--log-level',
            '--log-file',
            '--mcp-config',
            '-m',
            '--mode',
            '--features',
            '--executor',
            '--runner-dir',
            '--project',
            '--orb-size',
            '-l',
            '--label',
        ],
        variadic: [],
        bool: [
            '--dangerously-allow-all',
            '--notifications',
            '--no-notifications',
            '--color',
            '--no-color',
            '--ide',
            '--no-ide',
            '--fast',
            '--remote-control-terminal',
            '--no-remote-control-terminal',
        ],
        dropBool: ['--last', '--pick'],
        dropValue: ['-x', '--execute', '--title'],
        dropSub: ['threads', 'thread', 't', 'last', 'l'],
    },
    gemini: {
        value: ['-m', '--model', '--approval-mode', '-o', '--output-format'],
        variadic: ['--policy', '--admin-policy', '--allowed-mcp-server-names', '--allowed-tools', '-e', '--extensions', '--include-directories'],
        bool: ['-y', '--yolo', '-s', '--sandbox', '--skip-trust', '-d', '--debug', '--screen-reader', '--raw-output', '--accept-raw-output-risk'],
        dropBool: [],
        dropValue: ['-p', '--prompt', '-i', '--prompt-interactive', '--session-file', '--session-id'],
    },
};

/** The names an agent's program goes by (agy's: agy, antigravity, antigravity-cli). */
const PROGRAM_NAMES: Partial<Record<PermissionModeAgent, string[]>> = { agy: ['agy', 'antigravity', 'antigravity-cli'] };

/**
 * The flags to start the agent with again, from the command line it was
 * started with: everything but the session it opened and a first prompt,
 * which the session already holds and must not be sent twice.
 */
export function keptFlags(agent: PermissionModeAgent, argv: string[]): string[] {
    const t = (FLAGS as Partial<Record<PermissionModeAgent, FlagTable>>)[agent] ?? EXTRA_FLAGS[agent];
    if (!t) return [];
    // `node /path/to/pi …` as well as `claude …`: start after the agent itself.
    const names = PROGRAM_NAMES[agent] ?? [agent];
    const self = argv.findIndex(a => names.includes(a.split('/').pop() ?? ''));
    const words = self >= 0 ? argv.slice(self + 1) : [];
    const out: string[] = [];
    const isFlag = (w: string) => w.startsWith('-') && w !== '-';
    // A word that can be a flag's value though the flag isn't known to take
    // one (or how many): never the subcommand that opens a session. `codex
    // --no-daemon resume <id>` kept "resume" as --no-daemon's value, and the
    // next start ran `codex --no-daemon resume resume <id>` (X: @Xiao_mig).
    const value = (i: number) => i < words.length && !isFlag(words[i]) && !t.dropSub?.includes(words[i]);
    for (let i = 0; i < words.length; i++) {
        const w = words[i];
        if (w === '--') break; // what follows is the prompt
        if (!isFlag(w)) {
            if (t.dropSub?.includes(w)) {
                while (i + 1 < words.length && !isFlag(words[i + 1])) i++;
            }
            continue; // a prompt, or what's left of a dropped subcommand
        }
        const [name, inline] = w.includes('=') ? [w.slice(0, w.indexOf('=')), true] : [w, false];
        if (name === '-r' || name === '--resume') {
            // An optional session id after it.
            if (!inline && i + 1 < words.length && !isFlag(words[i + 1])) i++;
            continue;
        }
        if (t.dropBool.includes(name)) continue;
        if (t.dropValue.includes(name)) {
            if (!inline) i++;
            continue;
        }
        out.push(w);
        if (inline || t.bool.includes(name)) continue;
        if (t.variadic.includes(name)) {
            while (value(i + 1)) out.push(words[++i]);
        } else if (t.value.includes(name) || value(i + 1)) {
            // A flag we don't know is taken to have a value when a word follows.
            if (i + 1 < words.length) out.push(words[++i]);
        }
    }
    return out;
}

/**
 * The arguments that open `session` again (an id, or pi's session file). The
 * flags may have been kept by an earlier Alma, with a "resume" in them
 * (keptFlags), in the record of an agent put to sleep or archived: they are
 * read once more.
 */
export function resumeArgs(agent: PermissionModeAgent, flags: string[], session: string): string[] {
    if (agent === 'codex') {
        // Codex brings back the chat's own folders, and refuses --add-dir on
        // resume, so the chat would not open (openai/codex#69148).
        const kept = keptFlags(agent, [agent, ...flags]);
        return [...kept.filter((arg, i) => arg !== '--add-dir' && !arg.startsWith('--add-dir=') && kept[i - 1] !== '--add-dir'), 'resume', session];
    }
    if (agent === 'pi' || agent === 'opencode') return [...flags, '--session', session];
    if (agent === 'amp') return [...flags, 'threads', 'continue', session];
    // omp's --resume takes the session file as well as an id.
    if (agent === 'omp') return [...flags, '--resume', session];
    return [...flags, '--resume', session];
}

interface PaneInfo {
    pane_id: string;
    agent?: string | null;
    agent_session?: { agent?: string; kind?: string; value?: string } | null;
    foreground_cwd?: string | null;
}

interface ProcessInfo {
    shell_pid?: number;
    foreground_process_group_id?: number;
    foreground_processes?: { pid: number; argv?: string[]; cwd?: string }[];
}

export interface RestartDeps {
    call(method: string, params: unknown, timeoutMs?: number): Promise<unknown>;
    kill(pid: number, signal: NodeJS.Signals): void;
    sleep(ms: number): Promise<void>;
    log?(message: string): void;
    /** The session a pane's agent holds when herdr's own is missing or stale (agy's, from its lock). */
    sessionOf?(paneId: string, agent: string | undefined): string | undefined;
    /** Reads Claude Code's settings.json permissions.defaultMode for cwd. */
    claudeSettingsPerm?(cwd: string): HerdrObservedPermissionMode | undefined;
}

/** The session to open again: what the server knows of agy's, else herdr's. */
function sessionIn(deps: RestartDeps, pane: PaneInfo, agent: string | undefined): string | undefined {
    return (agent === 'agy' ? deps.sessionOf?.(pane.pane_id, agent) : undefined) ?? pane.agent_session?.value;
}

export interface RestartResult {
    session_id: string | null;
}

/** How long the agent gets to quit on its own before it is killed. */
export const QUIT_GRACE_MS = 5_000;
const KILL_GRACE_MS = 3_000;
const POLL_MS = 250;
const START_TIMEOUT_MS = 60_000;
const SETTLE_MS = 5_000;

/**
 * Quits the agent in `paneId` and opens its session again; sends
 * `thenPrompt` once it's back. Throws HerdrRpcError with a code the phone
 * shows: no_agent_session, unsupported_agent, quit_timeout, start_failed.
 */
export async function restartAgent(
    deps: RestartDeps,
    paneId: string,
    thenPrompt?: string,
    fallback?: { agent?: string; sessionId?: string; permissionMode?: HerdrPermissionMode }
): Promise<RestartResult> {
    const log = deps.log ?? (() => {});
    const pane = ((await deps.call('pane.get', { pane_id: paneId })) as { pane?: PaneInfo })?.pane;
    if (!pane) throw new HerdrRpcError('pane_not_found', 'no such pane');
    // omp's session file goes out as pi's (ompSessionAsPi); omp opens it.
    const agent = pane.agent === 'omp' ? 'omp' : (pane.agent_session?.agent ?? pane.agent ?? fallback?.agent ?? undefined);
    const session = sessionIn(deps, pane, agent) || fallback?.sessionId || null;
    const permissionMode = fallback?.permissionMode;
    if (permissionMode) {
        if (!supportsPermissionMode(agent)) {
            throw new HerdrRpcError('unsupported_agent', `${agent ?? 'this agent'} does not support per-pane permission modes`);
        }
    } else if (!canRestart(agent)) {
        throw new HerdrRpcError('unsupported_agent', `${agent ?? 'this agent'} can't be restarted from here`);
    }
    if (!session && (!permissionMode || !pane.agent)) throw new HerdrRpcError('no_agent_session', 'the agent has no session to open again');
    const proc = pane.agent ? await processInfo(deps, paneId) : await processInfo(deps, paneId).catch(() => undefined);
    const group = proc?.foreground_process_group_id;
    const leader = proc?.foreground_processes?.find(p => p.pid === group);
    let flags = keptFlags(agent, leader?.argv ?? []);
    const cwd = leader?.cwd;
    if (permissionMode) {
        flags = applyPermissionMode(agent, flags, permissionMode);
        if (agent === 'claude' && permissionMode === 'ask' && !hasExplicitPermissionFlag('claude', flags)) {
            const settingsPerm = deps.claudeSettingsPerm?.(cwd || pane.foreground_cwd || '');
            if (settingsPerm === 'auto' || settingsPerm === 'bypass') {
                flags = ['--permission-mode', 'default', ...flags];
            }
        }
        if (agent === 'pi') writePiPermissionMode(paneId, permissionMode);
    }
    log(`restart ${paneId}: ${agent} ${session ?? '(fresh)'} pid=${leader?.pid ?? '?'} flags=${JSON.stringify(flags)}`);

    if (group && group !== proc?.shell_pid) await quit(deps, paneId, group, proc?.shell_pid);

    const start = await startSession(deps, paneId, { agent, session: session ?? '', flags, cwd: cwd ?? null, ...(permissionMode ? { permissionMode } : {}) });

    // A started agent answers to its name, and only once herdr has seen it ready.
    if (thenPrompt) {
        for (let waited = 0; ; waited += 500) {
            try {
                await deps.call('agent.prompt', { target: start.name, text: thenPrompt });
                break;
            } catch (err) {
                // A herdr before 0.7.5 has no agent.prompt: type it in and press Enter.
                if (/unknown variant/.test(err instanceof Error ? err.message : String(err))) {
                    await deps.call('pane.send_text', { pane_id: paneId, text: `\u001b[200~${thenPrompt}\u001b[201~` });
                    await deps.sleep(150);
                    await deps.call('pane.send_keys', { pane_id: paneId, keys: ['enter'] });
                    break;
                }
                if (!(err instanceof HerdrRpcError && err.code === 'agent_not_ready') || waited >= SETTLE_MS) throw err;
                await deps.sleep(500);
            }
        }
    }
    const after = ((await deps.call('pane.get', { pane_id: paneId })) as { pane?: PaneInfo })?.pane;
    return { session_id: after?.agent_session?.value ?? session };
}

/**
 * The flags and folder the agent in a pane was started with, to open its
 * session again somewhere else (an archived chat, archive.ts).
 */
export async function launchOf(call: RestartDeps['call'], paneId: string, agent: ResumableAgent): Promise<{ flags: string[]; cwd: string | null }> {
    const proc = await processInfo({ call } as RestartDeps, paneId).catch(() => undefined);
    const group = proc?.foreground_process_group_id;
    const leader = proc?.foreground_processes?.find(p => p.pid === group);
    return { flags: keptFlags(agent, leader?.argv ?? []), cwd: leader?.cwd || null };
}

/** What it takes to open an agent's session again in the same pane. */
export interface PaneLaunch {
    agent: PermissionModeAgent;
    session: string;
    flags: string[];
    cwd: string | null;
    permissionMode?: HerdrObservedPermissionMode;
}

/**
 * Quits the agent in `paneId` and leaves the shell, returning what opens
 * its session again (a sleeping chat, sleep.ts). `before` gets it before
 * the agent is told to quit.
 */
export async function sleepAgent(
    deps: RestartDeps,
    paneId: string,
    before?: (launch: PaneLaunch & { agent_session: { agent?: string; kind?: string; value: string } }) => void
): Promise<PaneLaunch> {
    const pane = ((await deps.call('pane.get', { pane_id: paneId })) as { pane?: PaneInfo })?.pane;
    if (!pane) throw new HerdrRpcError('pane_not_found', 'no such pane');
    const agent = pane.agent === 'omp' ? 'omp' : (pane.agent_session?.agent ?? pane.agent ?? undefined);
    const session = sessionIn(deps, pane, agent);
    if (!pane.agent || !isResumable(agent)) throw new HerdrRpcError('unsupported_agent', `${agent ?? 'this agent'} can't be opened again later`);
    if (!session) throw new HerdrRpcError('no_agent_session', 'the agent has no session to open again');
    const proc = await processInfo(deps, paneId);
    const group = proc?.foreground_process_group_id;
    const leader = proc?.foreground_processes?.find(p => p.pid === group);
    const launch: PaneLaunch = { agent, session, flags: keptFlags(agent, leader?.argv ?? []), cwd: leader?.cwd || pane.foreground_cwd || null };
    before?.({ ...launch, agent_session: { ...(agent === 'agy' ? { agent: 'agy', kind: 'id' } : pane.agent_session), value: session } });
    if (group && group !== proc?.shell_pid) await quit(deps, paneId, group, proc?.shell_pid);
    return launch;
}

/**
 * Opens `launch`'s session in `paneId` once its shell is back, from the
 * folder it ran in; resolves with the started agent's name when herdr has
 * it running. Throws HerdrRpcError('start_failed').
 */
export async function startSession(deps: RestartDeps, paneId: string, launch: PaneLaunch): Promise<{ name: string }> {
    // herdr notices the shell prompt a moment after the agent exits, and
    // agent.start refuses the pane until it has.
    let now: PaneInfo | undefined;
    for (let waited = 0; ; waited += POLL_MS) {
        now = ((await deps.call('pane.get', { pane_id: paneId })) as { pane?: PaneInfo })?.pane;
        if (!now?.agent || waited >= SETTLE_MS) break;
        await deps.sleep(POLL_MS);
    }
    // Claude keeps sessions per folder: open it where it was.
    const cwd = launch.cwd;
    if (cwd && now?.foreground_cwd && now.foreground_cwd !== cwd) {
        await deps.call('pane.send_text', { pane_id: paneId, text: `cd -- '${cwd.replace(/'/g, `'\\''`)}'` });
        await deps.call('pane.send_keys', { pane_id: paneId, keys: ['enter'] });
    }

    const startArgs = launch.session ? resumeArgs(launch.agent, launch.flags, launch.session) : launch.flags;
    const startPerm = parsePermissionMode(launch.permissionMode);
    const start = {
        name: `${launch.agent}-${Math.random().toString(16).slice(2, 10)}`,
        kind: launch.agent,
        pane_id: paneId,
        ...(startArgs.length ? { args: startArgs } : {}),
        ...(startPerm ? { permission_mode: startPerm } : {}),
        timeout_ms: START_TIMEOUT_MS,
    };
    for (let attempt = 1; ; attempt++) {
        try {
            await deps.call('agent.start', start, START_TIMEOUT_MS + 10_000);
            return { name: start.name };
        } catch (err) {
            const message = err instanceof Error ? err.message : String(err);
            if (attempt < 4 && /not an available shell/.test(message)) {
                await deps.sleep(1_000);
                continue;
            }
            throw new HerdrRpcError('start_failed', message);
        }
    }
}

async function processInfo(deps: RestartDeps, paneId: string): Promise<ProcessInfo | undefined> {
    return ((await deps.call('pane.process_info', { pane_id: paneId })) as { process_info?: ProcessInfo })?.process_info;
}

/** Esc, then Ctrl-C twice (how Claude, Codex, pi and omp all quit); killed if it won't. */
async function quit(deps: RestartDeps, paneId: string, group: number, shell: number | undefined): Promise<void> {
    const gone = async () => {
        const p = await processInfo(deps, paneId).catch(() => undefined);
        return !!p && (p.foreground_process_group_id === (p.shell_pid ?? shell) || p.foreground_process_group_id !== group);
    };
    const waitGone = async (ms: number) => {
        for (let waited = 0; waited < ms; waited += POLL_MS) {
            if (await gone()) return true;
            await deps.sleep(POLL_MS);
        }
        return gone();
    };
    const keys = (k: string[]) => deps.call('pane.send_keys', { pane_id: paneId, keys: k }).catch(() => {});

    await keys(['esc']);
    await deps.sleep(300);
    await keys(['ctrl+c']);
    await deps.sleep(200);
    await keys(['ctrl+c']);
    if (await waitGone(QUIT_GRACE_MS / 2)) return;
    // Something in the input box ate the first press.
    await keys(['ctrl+c']);
    await deps.sleep(200);
    await keys(['ctrl+c']);
    if (await waitGone(QUIT_GRACE_MS / 2)) return;

    // The whole job: the agent and the MCP servers it started.
    const signal = (s: NodeJS.Signals) => {
        if (!Number.isInteger(group) || group <= 1) return;
        try {
            deps.kill(-group, s);
        } catch {
            /* already gone */
        }
    };
    signal('SIGTERM');
    if (await waitGone(KILL_GRACE_MS)) return;
    signal('SIGKILL');
    if (await waitGone(KILL_GRACE_MS)) return;
    throw new HerdrRpcError('quit_timeout', "the agent didn't quit");
}
