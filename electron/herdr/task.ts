/**
 * Coding work handed to herdr from Alma's own conversations (`alma herdr`).
 *
 * Alma is a herdr client: a coding task the user gives Alma belongs in a
 * herdr chat, in the workspace of the code it is about. Alma lists the
 * workspaces and their chats, then either continues a chat that is free or
 * opens a new one (a tab with an agent in it) and sends it the task. What
 * it prints names the pane, so the conversation can show a card that opens
 * that chat.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import { HerdrRpcError } from './client';
import { parsePrompt } from '../../shared/lib/herdr/prompt';
import { trustPrompt } from './prompt';
import { isCoreId, fromCoreId } from './core-snapshot';
import { machineOf } from './core-machine';
import { wslGuestFolder } from './files';
import { noteCodexPrompt } from './codex-session';
import { managedWorktreesDirs } from '../worktrees-dir';
import { hasExplicitPermissionFlag } from './permission-mode';

// Every kind a herdr tab can start (installed-agents.ts HERDR_AGENT_KINDS), so
// `alma herdr new --agent omp` opens what the New Tab menu does (Discord: morosoph).
export type TaskAgent = 'claude' | 'codex' | 'pi' | 'omp' | 'amp' | 'opencode' | 'devin' | 'hermes' | 'agy' | 'grok' | 'codebuddy';

export interface TaskDeps {
    call(method: string, params: Record<string, unknown>, timeoutMs?: number): Promise<unknown>;
    snapshot(): unknown;
    sleep(ms: number): Promise<void>;
    /** A workspace this task opened itself (none was open for the folder), for `alma herdr close`. */
    opened?(workspaceId: string): void;
    /** Whether this Mac's codex takes --no-daemon (swarm.ts probeCodexNoDaemon); left out, it isn't passed. */
    codexNoDaemon?(): Promise<boolean>;
    /** Settings → General: start Claude Code and Codex without permission prompts (withSkipPermissions); left out, off. */
    skipPermissions?(): boolean;
    /** Whether a folder is there; left out, any is taken. */
    isDir?(path: string): boolean;
    /**
     * Where herdr opens a folder named another way on this computer: on
     * Windows a WSL pane's /home/u/app is \\wsl.localhost\<distro>\home\u\app
     * (files.ts wslFolderHere); null, or left out, for a folder taken as it is.
     */
    hostDir?(path: string): string | null;
}

interface SnapWorkspace {
    workspace_id: string;
    label?: string;
    folder?: string | null;
    agent_status?: string;
    worktree?: { repo_root?: string; checkout_path?: string } | null;
}
interface SnapTab {
    tab_id: string;
    workspace_id: string;
    number?: number;
    label?: string;
}
interface SnapPane {
    pane_id: string;
    workspace_id: string;
    tab_id: string;
    cwd?: string | null;
    agent?: string | null;
    agent_status?: string | null;
    terminal_title_stripped?: string | null;
    turn_title?: string | null;
    sleeping?: boolean;
    usage_limit?: { message: string; reset_text?: string; reset_at?: number } | null;
    disconnected?: { agent: string; session_id?: string; command?: string; reason?: string } | null;
}
interface Snapshot {
    workspaces?: SnapWorkspace[];
    tabs?: SnapTab[];
    panes?: SnapPane[];
}

export interface ChatSummary {
    pane_id: string;
    tab_id: string;
    tab: string;
    agent: string | null;
    status: string;
    title: string;
    cwd: string | null;
    sleeping?: boolean;
    usage_limit?: { message: string; reset_text?: string; reset_at?: number };
    disconnected?: { agent: string; session_id?: string; command?: string; reason?: string };
}

export interface WorkspaceSummary {
    workspace_id: string;
    label: string;
    folder: string | null;
    chats: ChatSummary[];
}

export interface TaskResult {
    pane_id: string;
    tab_id: string | null;
    workspace_id: string;
    workspace: string;
    agent: string;
    /** An existing chat continued, rather than a new one opened. */
    reused: boolean;
    cwd: string | null;
    /** The branch of the git worktree made for it (TaskRequest.worktree). */
    branch?: string;
}

export interface TaskRequest {
    text: string;
    /** Continue this chat (a pane id). */
    pane?: string;
    /** A workspace by id, label or folder; a new chat is opened in it. */
    workspace?: string;
    /** No workspace for it yet: open one in this folder. */
    cwd?: string;
    agent?: TaskAgent;
    /** Names the new chat's tab. */
    title?: string;
    /** The agent's own command-line arguments for a new chat (a swarm worker's --model). */
    args?: string[];
    /** Explicitly allow creating a new Herdr workspace when no existing open workspace matches (default false). */
    newWorkspace?: boolean;
    /** Open the new chat in a git worktree and branch of its own, made from its folder (a board that gives each card one). */
    worktree?: boolean;
    /** Calling Herdr pane's workspace id/label, used to fold temp/worktree dirs into the caller's workspace. */
    callerWorkspace?: string;
    /** Calling Herdr pane id, used to resolve caller's workspace from snapshot when callerWorkspace is omitted. */
    callerPane?: string;
    /**
     * The Herdr Core pane the chat is started for (a lead's thread: its lead's pane): the new
     * terminal's parent, so every client's agents list nests it from parent_pane_id alone.
     */
    parentPane?: string;
    /** Open the tab with only a shell: a chat brought back asleep starts its agent when woken (index.ts openAsleep). */
    noAgent?: boolean;
}

const snap = (deps: TaskDeps): Snapshot => (deps.snapshot() as Snapshot | null) ?? {};

const trimSlash = (p: string) => (p.length > 1 ? p.replace(/\/+$/, '') : p);

function normalizeSlash(p: string): string {
    if (!p) return '';
    return trimSlash(path.posix.normalize(p.replace(/\\/g, '/')));
}

function isWithinDir(p: string, base: string): boolean {
    let np = normalizeSlash(p);
    let nb = normalizeSlash(base);
    if (!np || !nb) return false;
    if (process.platform === 'win32') {
        np = np.toLowerCase();
        nb = nb.toLowerCase();
    }
    if (np === nb) return true;
    if (nb === '/') return np.startsWith('/');
    return np.startsWith(`${nb}/`);
}

function canonicalDir(p: string): string | null {
    if (!p || !path.isAbsolute(p)) return null;
    try {
        return trimSlash(fs.realpathSync(p));
    } catch {
        return null;
    }
}

/**
 * Walks upward from `cwd` looking for a linked git worktree's `.git` file.
 * When `cwd` is inside a linked worktree, `isWorktree` is true and `mainRoot`
 * is the main repository checkout path (null if bare or unmapped). Stops
 * walking if it hits a `.git` directory.
 */
export function worktreeMainRoot(cwd: string): { mainRoot: string | null; isWorktree: boolean } {
    if (!cwd) return { mainRoot: null, isWorktree: false };
    let d = trimSlash(cwd);
    for (let i = 0; i < 64; i++) {
        const dot = path.join(d, '.git');
        let st: fs.Stats | null = null;
        try {
            st = fs.statSync(dot);
        } catch {
            st = null;
        }
        if (st) {
            if (st.isDirectory()) return { mainRoot: null, isWorktree: false };
            if (st.isFile()) {
                try {
                    const m = /^gitdir:[ \t]*(.+?)[ \t\r]*$/m.exec(fs.readFileSync(dot, 'utf8'));
                    if (!m) return { mainRoot: null, isWorktree: false };
                    const base = !path.isAbsolute(m[1]) ? (canonicalDir(d) ?? d) : d;
                    const gitDir = path.resolve(base, m[1]);
                    let commonGitDir: string | null = null;
                    try {
                        const t = fs.readFileSync(path.join(gitDir, 'commondir'), 'utf8').trim();
                        if (t) commonGitDir = path.resolve(gitDir, t);
                    } catch {
                        // Fall back to worktrees/<name> path shape below.
                    }
                    if (!commonGitDir) {
                        const parent = path.dirname(gitDir);
                        const grand = path.dirname(parent);
                        if (path.basename(parent) === 'worktrees' && path.basename(grand) === '.git') {
                            commonGitDir = grand;
                        }
                    }
                    if (!commonGitDir || commonGitDir === gitDir) return { mainRoot: null, isWorktree: false };
                    if (path.basename(commonGitDir) === '.git') {
                        return { mainRoot: trimSlash(path.dirname(commonGitDir)), isWorktree: true };
                    }
                    return { mainRoot: null, isWorktree: true };
                } catch {
                    return { mainRoot: null, isWorktree: false };
                }
            }
            return { mainRoot: null, isWorktree: false };
        }
        const up = path.dirname(d);
        if (up === d) break;
        d = up;
    }
    return { mainRoot: null, isWorktree: false };
}

/** Whether `cwd` is a git worktree or lives inside a temporary or Alma worktree directory. */
export function isTempOrWorktreeDir(cwd: string, isWorktree = false): boolean {
    if (isWorktree) return true;
    if (!cwd) return false;
    const raw = trimSlash(cwd);
    const candidates = [raw];
    const real = canonicalDir(raw);
    if (real && real !== raw) candidates.push(real);

    const bases: string[] = [];
    const addBase = (b: string | null | undefined) => {
        if (!b) return;
        const t = trimSlash(b);
        if (!t) return;
        bases.push(t);
        const r = canonicalDir(t);
        if (r && r !== t) bases.push(r);
    };
    addBase(os.tmpdir());
    for (const fixed of ['/tmp', '/private/tmp', '/var/folders', '/private/var/folders']) addBase(fixed);
    const home = process.env.HOME || process.env.USERPROFILE || '';
    if (home && home !== '~') {
        const h = trimSlash(home);
        addBase(`${h}/alma/worktrees`);
        addBase(`${h}/.alma/worktrees`);
    }
    const envDir = process.env.ALMA_WORKTREES_DIR?.trim();
    if (envDir) {
        addBase(home && home !== '~' ? envDir.replace(/^~(?=\/|$)/, home) : envDir);
    }
    // Settings → Projects → Worktree folder (worktrees-dir.ts).
    for (const d of managedWorktreesDirs()) addBase(d);
    for (const c of candidates) {
        for (const b of bases) {
            if (isWithinDir(c, b)) return true;
        }
    }
    return false;
}

/** Where a workspace's code is: its configured folder or repo, else the folder most of its panes are in. */
function folderOf(ws: SnapWorkspace, panes: SnapPane[]): string | null {
    const root = ws.folder || ws.worktree?.checkout_path || ws.worktree?.repo_root;
    if (root) return trimSlash(root);
    const counts = new Map<string, number>();
    for (const p of panes) if (p.workspace_id === ws.workspace_id && p.cwd) counts.set(trimSlash(p.cwd), (counts.get(trimSlash(p.cwd)) ?? 0) + 1);
    let best: string | null = null;
    for (const [dir, n] of counts) if (best === null || n > (counts.get(best) ?? 0)) best = dir;
    return best;
}

export function listWorkspaces(snapshot: unknown): WorkspaceSummary[] {
    const s = (snapshot as Snapshot | null) ?? {};
    const panes = s.panes ?? [];
    const tabs = new Map((s.tabs ?? []).map(t => [t.tab_id, t]));
    return (s.workspaces ?? []).map(ws => ({
        workspace_id: ws.workspace_id,
        label: ws.label || ws.workspace_id,
        folder: folderOf(ws, panes),
        chats: panes
            .filter(p => p.workspace_id === ws.workspace_id)
            .map(p => {
                const tab = tabs.get(p.tab_id);
                const status = p.disconnected ? 'disconnected' : p.usage_limit && p.agent_status !== 'working' ? 'usage_limited' : p.agent_status || 'unknown';
                return {
                    pane_id: p.pane_id,
                    tab_id: p.tab_id,
                    tab: tab?.label || (tab?.number ? `Tab ${tab.number}` : p.tab_id),
                    agent: p.agent || null,
                    status,
                    title: p.turn_title || p.terminal_title_stripped || '',
                    cwd: p.cwd ? trimSlash(p.cwd) : null,
                    ...(p.sleeping && !p.disconnected ? { sleeping: true } : {}),
                    ...(p.usage_limit ? { usage_limit: p.usage_limit } : {}),
                    ...(p.disconnected ? { disconnected: p.disconnected } : {}),
                };
            }),
    }));
}

/**
 * A workspace by id, then label, then the folder its code is in (or the
 * deepest one holding it). A workspace opened at home or at `/` holds every
 * folder, so it only matches itself: `--cwd ~/code/app` opens a workspace
 * there rather than a chat in `~`.
 */
interface NormWorkspacePath {
    slash: string;
    distro: string;
    posix: string;
}

function parseNormWorkspacePath(p: string): NormWorkspacePath {
    if (!p) return { slash: '', distro: '', posix: '' };
    const slash = trimSlash(p.replace(/\\/g, '/'));
    const guest = wslGuestFolder(p);
    if (guest) return { slash, distro: guest.distro.toLowerCase(), posix: trimSlash(guest.posix) };
    return { slash, distro: '', posix: '' };
}

function sameWorkspaceFolder(q: NormWorkspacePath, w: NormWorkspacePath): boolean {
    if (!q.slash || !w.slash) return false;
    if (q.slash === w.slash) return true;
    if (q.distro && w.distro) return q.distro === w.distro && q.posix === w.posix;
    if (q.distro) return q.posix === w.slash;
    if (w.distro) return q.slash === w.posix;
    return false;
}

function holdingWorkspaceFolderLen(q: NormWorkspacePath, w: NormWorkspacePath, homeTrim: string): number {
    if (!q.slash || !w.slash) return -1;
    const holds = (child: string, parent: string) => {
        if (!parent || parent === '/' || parent === homeTrim) return -1;
        return child.startsWith(`${parent}/`) ? parent.length : -1;
    };
    if (q.distro && w.distro) return q.distro === w.distro ? holds(q.posix, w.posix) : -1;
    if (q.distro) return holds(q.posix, w.slash);
    if (w.distro) return holds(q.slash, w.posix);
    return holds(q.slash, w.slash);
}

function baseLabel(p: string): string {
    const trimmed = p.replace(/[\\/]+$/, '');
    if (!trimmed) return p;
    return trimmed.split(/[\\/]/).pop() || trimmed;
}

export function findWorkspace(all: WorkspaceSummary[], query: string): WorkspaceSummary | undefined {
    const q = query.trim();
    if (!q) return undefined;
    const lower = q.toLowerCase();
    const home = process.env.HOME ?? '~';
    const homeTrim = trimSlash(home.replace(/\\/g, '/'));
    const expanded = q.replace(/^~(?=\/|$)/, home);
    const dir = trimSlash(expanded);
    const qNorm = parseNormWorkspacePath(expanded);
    let holding: { w: WorkspaceSummary; len: number } | undefined;
    for (const w of all) {
        if (!w.folder) continue;
        const n = holdingWorkspaceFolderLen(qNorm, parseNormWorkspacePath(w.folder), homeTrim);
        if (n >= 0 && (!holding || n > holding.len)) holding = { w, len: n };
    }
    const canonicalMatch = (): WorkspaceSummary | undefined => {
        const realDir = canonicalDir(dir);
        if (!realDir) return undefined;
        const realHome = canonicalDir(home);
        const broadReal = (f: string) => f === '/' || f === homeTrim || (realHome !== null && f === realHome);
        let bestHolding: { w: WorkspaceSummary; len: number } | undefined;
        for (const w of all) {
            if (!w.folder) continue;
            const wf = canonicalDir(w.folder);
            if (!wf) continue;
            if (wf === realDir) return w;
            if (!broadReal(wf) && realDir.startsWith(`${wf}/`) && (!bestHolding || wf.length > bestHolding.len)) {
                bestHolding = { w, len: wf.length };
            }
        }
        return bestHolding?.w;
    };
    return (
        all.find(w => w.workspace_id === q) ??
        all.find(w => w.label.toLowerCase() === lower) ??
        all.find(w => w.folder && sameWorkspaceFolder(qNorm, parseNormWorkspacePath(w.folder))) ??
        holding?.w ??
        canonicalMatch() ??
        (() => {
            const partial = all.filter(w => w.label.toLowerCase().includes(lower));
            return partial.length === 1 ? partial[0] : undefined;
        })()
    );
}

/** A chat that can take a task now: an agent there, not mid-turn or waiting on the user. */
export function isFree(chat: ChatSummary): boolean {
    return !!chat.agent && (chat.status === 'idle' || chat.status === 'done');
}

/** The first pane id anywhere in an answer (herdr and herdr-core shape them differently). */
export function firstPaneId(value: unknown): string | undefined {
    if (!value || typeof value !== 'object') return undefined;
    const o = value as Record<string, unknown>;
    if (typeof o.pane_id === 'string') return o.pane_id;
    for (const v of Object.values(o)) {
        const found = firstPaneId(v);
        if (found) return found;
    }
    return undefined;
}

const errText = (err: unknown) => (err instanceof Error ? err.message : String(err));

/** Types the task into an agent that herdr doesn't know by name, then presses Enter. */
async function paste(deps: TaskDeps, pane: string, text: string): Promise<void> {
    await deps.call('pane.send_text', { pane_id: pane, text: `\u001b[200~${text}\u001b[201~` });
    await deps.sleep(150);
    await deps.call('pane.send_keys', { pane_id: pane, keys: ['enter'] });
}

const PROMPT_SETTLE_MS = 60_000;

/** The number of a trust screen's Yes: 1, except where it comes after No (Claude Code 2.1's "❯ No, exit / Yes, I trust this folder"). */
export function trustYes(screen: string): number {
    const i = parsePrompt(screen)?.options.findIndex(o => /^Yes\b/.test(o.label)) ?? -1;
    return i >= 0 ? i + 1 : 1;
}

async function screenText(deps: TaskDeps, pane: string): Promise<string> {
    try {
        const r = (await deps.call('pane.read', { pane_id: pane, source: 'visible', format: 'text' }, 3_000)) as { read?: { text?: string } } | null;
        return r?.read?.text ?? '';
    } catch {
        return '';
    }
}

/**
 * A new agent stuck on its "trust this folder?" screen takes no task, and
 * typing the task into that screen answers it (Esc says No, and the agent
 * exits). Say so, naming the pane, instead of reporting a started chat.
 */
async function failIfTrustPrompt(deps: TaskDeps, pane: string): Promise<void> {
    const screen = await screenText(deps, pane);
    const question = trustPrompt(screen);
    if (!question) return;
    throw new HerdrRpcError(
        'agent_blocked',
        `the new chat ${pane} is waiting on the user at "${question}", so the task was not sent. ` +
            `Ask the user whether to trust that folder; then \`alma herdr answer --pane ${pane} --option ${trustYes(screen)}\` and \`alma herdr send --pane ${pane} "<task>"\``
    );
}

const paneStatus = (deps: TaskDeps, pane: string): string | null => (snap(deps).panes ?? []).find(p => p.pane_id === pane)?.agent_status ?? null;

/** Enters pressed after a paste the agent didn't act on, and how long each waits to see it start. */
export const SUBMIT_RETRIES = 3;
const SUBMIT_WATCH_MS = 8_000;

/**
 * Herdr Core pastes the task and presses Enter, then says whether the agent
 * started (`started`, for an agent that reports its status). On Windows an
 * Enter that lands while a long paste is still coming in becomes a newline
 * in the agent's box (Codex reads a burst of keys as a paste), so the task
 * sits there unsent and the chat never starts. Press Enter again until it
 * starts; if it never does, say so instead of reporting a started chat.
 */
async function confirmStarted(deps: TaskDeps, pane: string, sent: unknown): Promise<void> {
    if ((sent as { started?: unknown } | null)?.started !== false) return;
    for (let attempt = 0; attempt < SUBMIT_RETRIES; attempt++) {
        const status = paneStatus(deps, pane);
        // Working, or asking the person something (an Enter would answer it).
        if (status === 'working' || status === 'blocked') return;
        await deps.call('pane.send_keys', { pane_id: pane, keys: ['enter'] });
        for (let waited = 0; waited < SUBMIT_WATCH_MS; waited += 250) {
            const now = paneStatus(deps, pane);
            if (now === 'working' || now === 'blocked') return;
            await deps.sleep(250);
        }
    }
    throw new HerdrRpcError(
        'not_started',
        `the task was typed into ${pane} but the agent didn't start on it, even after pressing Enter ${SUBMIT_RETRIES} more times. ` +
            `Look at that chat (\`alma herdr read --pane ${pane}\`): the task may still be sitting in its input box`
    );
}

/**
 * Whether the shell is in front in a pane again, as when the agent just
 * started there quit (an install that exits at once). Unknown, as with an
 * older herdr, is no.
 */
async function shellInFront(deps: TaskDeps, pane: string): Promise<boolean> {
    try {
        const r = (await deps.call('pane.process_info', { pane_id: pane }, 3_000)) as {
            process_info?: { shell_pid?: number; foreground_process_group_id?: number };
        } | null;
        const p = r?.process_info;
        return !!p?.shell_pid && p.foreground_process_group_id === p.shell_pid;
    } catch {
        return false;
    }
}

/**
 * A new chat whose agent quit as soon as it started has only its shell
 * left: pasting the task there types it in as commands, and the chat looks
 * opened though nothing works on the task (X: @shenggxhz — Claude Code,
 * half installed, exited at once and the task went into zsh). Say so, with
 * what the agent printed, instead.
 */
async function failIfAgentQuit(deps: TaskDeps, pane: string): Promise<void> {
    if (!(await shellInFront(deps, pane))) return;
    const last = (await screenText(deps, pane))
        .split('\n')
        .map(l => l.trimEnd())
        .filter(Boolean)
        .slice(-8)
        .join('\n');
    throw new HerdrRpcError(
        'start_failed',
        `the agent in ${pane} quit as soon as it started, so the task was not sent (it would have gone into the shell). ` +
            (last ? `Its terminal shows:\n${last}\n` : '') +
            `Tell the user, and check that the agent runs in a terminal; or open the chat with another agent (--agent codex, pi or agy)`
    );
}

async function prompt(deps: TaskDeps, target: string, pane: string, text: string, waitReady: boolean): Promise<void> {
    for (let waited = 0; ; waited += 500) {
        // A new agent: never type into its trust screen (checked before each try,
        // and before falling back to pasting).
        if (waitReady) await failIfTrustPrompt(deps, pane);
        try {
            const sent = await deps.call('agent.prompt', { target, text }, 30_000);
            await confirmStarted(deps, pane, sent);
            return;
        } catch (err) {
            if (err instanceof HerdrRpcError && err.code === 'not_started') throw err;
            const message = errText(err);
            // Herdr Core holds a paste while a new terminal's output keeps
            // coming ("is still starting: its output has not settled"): Codex
            // 0.173 redraws its title spinner from the first moment, so the
            // first try can fail. Herdr Core only waits that out in a
            // terminal's first seconds; asking again a moment later goes
            // through (Discord: lzyleo.).
            const notReady = err instanceof HerdrRpcError && (err.code === 'agent_not_ready' || (err.code === 'unavailable' && /still starting/.test(message)));
            if (waitReady && (notReady || (err instanceof HerdrRpcError && err.code === 'agent_blocked'))) await failIfTrustPrompt(deps, pane);
            if (notReady && waitReady && waited < PROMPT_SETTLE_MS) {
                // An agent that quit is never ready: say so now, not in a minute.
                if (waited > 0 && waited % 2_000 === 0) await failIfAgentQuit(deps, pane);
                await deps.sleep(500);
                continue;
            }
            // An agent herdr didn't start itself, one it never saw become ready,
            // or a herdr before 0.7.5, which has no agent.prompt ("invalid
            // request: unknown variant `agent.prompt`").
            if (notReady || /not an active named agent|unknown variant/.test(message)) {
                if (waitReady) await failIfAgentQuit(deps, pane);
                return paste(deps, pane, text);
            }
            if (err instanceof HerdrRpcError && err.code === 'agent_blocked') {
                throw new HerdrRpcError('agent_blocked', 'that chat is waiting on the user; answer it first, or open a new chat');
            }
            throw err;
        }
    }
}

/**
 * args with the bypass flag Settings → General's "Start coding agents without
 * permission prompts" (general.herdrSkipPermissions) adds. Args that already
 * set an explicit permission/approval/sandbox flag are left as they are (e.g.
 * codex refuses its bypass flag beside --full-auto, -a or -s).
 */
export function withSkipPermissions(agent: string, args: string[] | undefined): string[] | undefined {
    let flags: string[] | null = null;
    switch (agent) {
        case 'claude':
        case 'codebuddy':
            flags = ['--dangerously-skip-permissions'];
            break;
        case 'codex':
            flags = ['--dangerously-bypass-approvals-and-sandbox'];
            break;
        case 'agy':
            flags = ['--dangerously-skip-permissions'];
            break;
        case 'omp':
            flags = ['--auto-approve'];
            break;
        case 'pi':
            flags = ['--approve'];
            break;
        case 'opencode':
            flags = ['--auto'];
            break;
        case 'grok':
            flags = ['--always-approve'];
            break;
        case 'devin':
            flags = ['--permission-mode', 'dangerous'];
            break;
        case 'amp':
            flags = ['--dangerously-allow-all'];
            break;
        case 'gemini':
        case 'hermes':
            flags = ['--yolo'];
            break;
    }
    if (!flags || hasExplicitPermissionFlag(agent, args)) return args;
    return [...flags, ...(args ?? [])];
}

/** Settings → General's general.herdrSkipPermissions: on only when set to true. */
export function skipPermissionsOn(settings: unknown): boolean {
    return (settings as { general?: { herdrSkipPermissions?: unknown } } | null | undefined)?.general?.herdrSkipPermissions === true;
}

/** Opens an agent in a fresh pane; returns the name herdr knows it by, if it started it. */
async function startAgent(deps: TaskDeps, pane: string, agent: TaskAgent, args?: string[]): Promise<string | null> {
    const name = `${agent}-${Math.random().toString(16).slice(2, 10)}`;
    if (deps.skipPermissions?.()) args = withSkipPermissions(agent, args);
    // Codex 0.172+ runs in a shared app-server daemon unless told not to:
    // its commands then run outside the pane, and herdr misses its turns
    // (herdr's own docs say Codex must run with --no-daemon; Discord: lzyleo.).
    // Only probe this host's codex binary for local panes: a WSL or remote
    // machine pane runs that machine's own codex, which may be a different
    // version (Discord: jym).
    if (agent === 'codex' && !machineOf(fromCoreId(pane)) && !args?.includes('--no-daemon') && (await deps.codexNoDaemon?.().catch(() => false))) {
        args = ['--no-daemon', ...(args ?? [])];
    }
    let lastErr: unknown = null;
    for (let attempt = 0; attempt < 60; attempt++) {
        try {
            await deps.call('agent.start', { name, kind: agent, pane_id: pane, ...(args?.length ? { args } : {}) }, 40_000);
            return name;
        } catch (err) {
            lastErr = err;
            const message = errText(err);
            if (/not an available shell/.test(message) && attempt < 59) {
                await deps.sleep(500);
                continue;
            }
            break;
        }
    }
    // On a Herdr Core pane, agent.start is always supported: a real failure
    // (agent_not_found, timeout, invalid_state, invalid_params, etc.) must be
    // surfaced instead of falling back to typing the raw command and pasting
    // the task into a bare shell (Discord: jym).
    if (isCoreId(pane) && lastErr !== null && !/unknown variant/.test(errText(lastErr))) {
        throw lastErr;
    }
    // A herdr without agent.start: type the command.
    await deps.call('pane.send_text', {
        pane_id: pane,
        text: [agent, ...(args ?? []).map(a => (/^[\w./:=@-]+$/.test(a) ? a : `'${a.replace(/'/g, `'\\''`)}'`))].join(' '),
    });
    await deps.call('pane.send_keys', { pane_id: pane, keys: ['enter'] });
    await deps.sleep(4_000);
    return null;
}

// A chat that can't take work now can still be shown to the user: the card
// command prints its card line (bin/alma `herdr card`). server-go task.go says the same.
export function busyText(pane: string): string {
    return `${pane} is in the middle of a turn, so it can't take a task now. To only show the user where it is, run \`alma herdr card --pane ${pane}\` (its card, nothing sent); to hand work over, wait until it is free, pick a free chat or open a new one`;
}

export function blockedText(pane: string): string {
    return `${pane} is waiting on the user (\`alma herdr answer --pane ${pane}\` answers its screen). To only show the user where it is, run \`alma herdr card --pane ${pane}\`; to hand work over, pick a free chat or open a new one`;
}

/**
 * Herdr Core's workspaces ahead of the old herdr's: a project in both (being
 * moved) gets its new chats in Herdr Core when found by name or folder.
 */
export function coreFirst(all: WorkspaceSummary[]): WorkspaceSummary[] {
    return [...all.filter(w => isCoreId(w.workspace_id)), ...all.filter(w => !isCoreId(w.workspace_id))];
}

/**
 * Where a chat goes back to: its own workspace, but the Herdr Core one of the
 * same name when its own is the old herdr's; else the one holding its folder.
 */
export function homeWorkspace(snapshot: unknown, workspaceId: string | undefined, folder: string | undefined): WorkspaceSummary | undefined {
    const all = coreFirst(listWorkspaces(snapshot));
    const own = workspaceId ? all.find(w => w.workspace_id === workspaceId) : undefined;
    const found = own && !isCoreId(own.workspace_id) ? findWorkspace(all, own.label) : own;
    if (found) return found;
    if (!folder) return undefined;
    const direct = findWorkspace(all, folder);
    if (direct) return direct;
    const { mainRoot } = worktreeMainRoot(folder);
    return mainRoot ? findWorkspace(all, mainRoot) : undefined;
}

export async function sendTask(deps: TaskDeps, req: TaskRequest): Promise<TaskResult> {
    const text = req.text.trim();
    // A new chat may open with no task: the user asked only to open a workspace or chat.
    if (!text && req.pane) throw new HerdrRpcError('bad_request', 'the task is empty');
    const agent: TaskAgent = req.agent ?? 'claude';
    const currentSnap = snap(deps);
    const all = coreFirst(listWorkspaces(currentSnap));

    // Continue a chat.
    if (req.pane) {
        const ws = all.find(w => w.chats.some(c => c.pane_id === req.pane));
        const chat = ws?.chats.find(c => c.pane_id === req.pane);
        if (!ws || !chat) throw new HerdrRpcError('not_found', `no herdr chat ${req.pane}; run \`alma herdr chats\``);
        if (!chat.agent)
            throw new HerdrRpcError(
                'no_agent',
                `${req.pane} is a shell with no agent in it; type a command into it with \`alma herdr run --pane ${req.pane} "<command>"\`, or open a new chat in ${ws.label}`
            );
        if (chat.status === 'working') throw new HerdrRpcError('busy', busyText(req.pane));
        if (chat.status === 'blocked') throw new HerdrRpcError('agent_blocked', blockedText(req.pane));
        await prompt(deps, chat.pane_id, chat.pane_id, text, false);
        return {
            pane_id: chat.pane_id,
            tab_id: chat.tab_id,
            workspace_id: ws.workspace_id,
            workspace: ws.label,
            agent: chat.agent,
            reused: true,
            cwd: chat.cwd,
        };
    }

    // A new chat in a workspace, opening the workspace first when there is none for the folder.
    // `~/code` from a caller on another computer (alma herdr --computer) is this computer's home.
    if (req.cwd) req = { ...req, cwd: req.cwd.replace(/^~(?=\/|$)/, process.env.HOME || process.env.USERPROFILE || '~') };
    // herdr's shell cannot start in a folder that is not there, and says only
    // `cannot start "/bin/zsh": No such file or directory` (a handoff from
    // another computer, with that computer's folder).
    // A pane in WSL on Windows names its folder the Linux way (Discord: -。-).
    const here = (p: string) => deps.hostDir?.(p) ?? p;
    if (req.cwd && deps.isDir && !deps.isDir(here(req.cwd))) throw new HerdrRpcError('not_found', `there is no folder ${trimSlash(req.cwd)} here`);
    let ws: WorkspaceSummary | undefined;
    if (req.workspace) {
        ws = findWorkspace(all, req.workspace);
        if (!ws) {
            if (!req.cwd) {
                throw new HerdrRpcError(
                    'not_found',
                    `no herdr workspace matches "${req.workspace}"; run \`alma herdr workspaces\`, or pass --cwd <folder> --new-workspace to create one`
                );
            }
            if (!req.newWorkspace) {
                throw new HerdrRpcError(
                    'not_found',
                    `no open herdr workspace matches "${req.workspace}"; run \`alma herdr workspaces\` to see open workspaces, or pass --new-workspace to create a new workspace`
                );
            }
        }
    } else if (req.cwd) {
        // Step A: direct match (including symlink-canonical fallback in findWorkspace).
        ws = findWorkspace(all, req.cwd);
        // Step B: git worktree -> main repository checkout workspace.
        let isWorktree = false;
        if (!ws) {
            const wt = worktreeMainRoot(req.cwd);
            isWorktree = wt.isWorktree;
            if (wt.mainRoot) ws = findWorkspace(all, wt.mainRoot);
        }
        // Step C: temp or worktree dir -> caller's workspace (if open).
        if (!ws && isTempOrWorktreeDir(req.cwd, isWorktree)) {
            const callerWs =
                req.callerWorkspace || (req.callerPane ? (currentSnap.panes ?? []).find(p => p.pane_id === req.callerPane)?.workspace_id : undefined);
            if (callerWs) ws = findWorkspace(all, callerWs);
        }
        // Step D: refuse implicit workspace creation unless explicitly requested.
        if (!ws && !req.newWorkspace) {
            throw new HerdrRpcError(
                'not_found',
                `no open herdr workspace matches "${trimSlash(req.cwd)}"; run \`alma herdr workspaces\` and pass --workspace <name|id> to open a tab in an existing workspace, or pass --new-workspace to create a new workspace`
            );
        }
    } else {
        throw new HerdrRpcError('bad_request', 'say where: --pane, --workspace or --cwd');
    }

    let pane: string | undefined;
    let workspaceId: string;
    let label: string;
    let cwd: string | null;
    let branch: string | undefined;
    // A new tab in the workspace, in the chat's own worktree when asked for: only for this chat (`once`), the workspace's choice for the chats
    // made by hand stays as it is.
    const openTab = async (workspace: string, folder: string | null) => {
        const params: Record<string, unknown> = { workspace_id: workspace, focus: false };
        if (folder) params.cwd = here(folder);
        if (isCoreId(workspace) && isCoreId(req.parentPane)) params.parent_pane = req.parentPane;
        if (req.worktree) params.worktree = { once: true };
        const made = await deps.call('tab.create', params);
        const wt = (made as { worktree?: { path?: string; branch?: string } } | null)?.worktree;
        if (wt?.path) {
            cwd = wt.path;
            branch = wt.branch;
        }
        return firstPaneId(made);
    };
    if (ws) {
        workspaceId = ws.workspace_id;
        label = ws.label;
        cwd = req.cwd ? trimSlash(req.cwd) : ws.folder;
        pane = await openTab(ws.workspace_id, cwd);
    } else {
        cwd = trimSlash(req.cwd!);
        label = req.workspace || baseLabel(cwd);
        const made = await deps.call('workspace.create', {
            label,
            cwd: here(cwd),
            focus: false,
            // The old herdr never sees it (toBackend).
            ...(isCoreId(req.parentPane) ? { parent_pane: req.parentPane } : {}),
        });
        pane = firstPaneId(made);
        workspaceId = ((made as { workspace?: { workspace_id?: string } })?.workspace?.workspace_id as string) ?? '';
        // The workspace is the repository's own folder, so the next chat for it finds it, and the chat's worktree is a tab in it: a workspace
        // made in the worktree would be one more for each chat.
        if (req.worktree && pane && workspaceId) {
            const blank = pane;
            try {
                pane = await openTab(workspaceId, cwd);
            } finally {
                await dropBlank(deps, blank);
            }
        }
    }
    if (!pane) throw new HerdrRpcError('open_failed', 'herdr opened no pane for the new chat');
    // Remembered before the agent starts: a trust screen ends the task with an error, and the workspace is still ours.
    let remembered = false;
    const remember = (id: string | undefined) => {
        if (ws || remembered || !id) return;
        remembered = true;
        try {
            deps.opened?.(id);
        } catch (err) {
            console.warn('[herdr] remember opened workspace:', err instanceof Error ? err.message : err);
        }
    };
    remember(workspaceId || (snap(deps).panes ?? []).find(p => p.pane_id === pane)?.workspace_id);

    try {
        const name = req.noAgent ? null : await startAgent(deps, pane, agent, req.args);
        if (text && !req.noAgent) {
            // So the thread it begins is named for this pane, with other Codex panes in the folder.
            if (agent === 'codex') noteCodexPrompt(fromCoreId(pane), text); // Herdr Core's finder knows its terminals by address
            await prompt(deps, name ?? pane, pane, text, true);
        }
    } catch (err) {
        // A trust screen keeps its tab: the person answers it there.
        if (!(err instanceof HerdrRpcError && err.code === 'agent_blocked')) await dropBlank(deps, pane);
        throw err;
    }

    // The tab it landed in, once the snapshot has it.
    let tabId: string | null = null;
    for (let i = 0; i < 20 && !tabId; i++) {
        const found = (snap(deps).panes ?? []).find(p => p.pane_id === pane);
        if (found) {
            tabId = found.tab_id;
            if (!workspaceId) workspaceId = found.workspace_id;
        } else await deps.sleep(100);
    }
    remember(workspaceId);
    if (tabId && req.title?.trim()) {
        await deps.call('tab.rename', { tab_id: tabId, label: req.title.trim().slice(0, 60) }).catch(() => {});
    }
    return { pane_id: pane, tab_id: tabId, workspace_id: workspaceId, workspace: label, agent, reused: false, cwd, ...(branch ? { branch } : {}) };
}

/**
 * Closes the tab a new chat was opened in when its start failed and left
 * only a shell there: otherwise each failed start is one more "Tab N" in the
 * agents list that opens to an empty terminal (Discord: xiaoyumuxi). A pane
 * whose agent is still there (a trust screen, a task it didn't take) stays,
 * for the person to answer.
 */
async function dropBlank(deps: TaskDeps, pane: string): Promise<void> {
    const panes = snap(deps).panes ?? [];
    const p = panes.find(x => x.pane_id === pane);
    if (!p || p.agent || !p.tab_id) return;
    if (panes.some(x => x.tab_id === p.tab_id && x.pane_id !== pane)) return; // not the tab this start opened by itself
    await deps.call('tab.close', { tab_id: p.tab_id }).catch(err => {
        console.warn(`[herdr] task ${pane}: close its blank tab:`, err instanceof Error ? err.message : err);
    });
}

/**
 * The line `alma herdr` prints for a chat it handed work to. The apps find
 * it in the turn's tool output and show a card that opens the chat, so its
 * shape is fixed: `Herdr chat <started|continued>: <pane> [<agent>] in "<workspace>"`.
 */
export function taskLine(r: TaskResult): string {
    return `Herdr chat ${r.reused ? 'continued' : 'started'}: ${r.pane_id} [${r.agent}] in "${r.workspace.replace(/"/g, "'")}"`;
}
