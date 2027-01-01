import path from 'path';
import { managedWorktreesDirs } from '../worktrees-dir';

/**
 * The new Herdr.app keeps no panes of its own: herdr-core runs terminals,
 * and the app's window (spaces, tabs, splits) is a JSON doc, `herdr-app`,
 * stored in the core. This turns both into the snapshot the old herdr
 * gives (workspaces, tabs, panes, layouts), so the phone and the desktop
 * show Herdr.app's agents beside the old herdr's without knowing which is
 * which. Every ID gets the `hc:` prefix, which is also how a call finds
 * its way back to herdr-core.
 */

export const CORE_PREFIX = 'hc:';

export const isCoreId = (id: unknown): id is string => typeof id === 'string' && id.startsWith(CORE_PREFIX);
export const coreId = (id: string): string => CORE_PREFIX + id;
export const fromCoreId = (id: string): string => (isCoreId(id) ? id.slice(CORE_PREFIX.length) : id);

export interface CoreTerminal {
    address: string;
    keep?: boolean;
    argv?: string[];
    cwd?: string | null;
    cols?: number;
    rows?: number;
    created_ms?: number;
    labels?: Record<string, string>;
    name?: string | null;
    pid?: number | null;
    state?: string;
    title?: string | null;
    foreground?: { pid?: number; name?: string; argv?: string[]; cwd?: string } | null;
    /** `screen`: Alma read it off the screen, hc reports otherwise (an agy dialog after its turn). */
    status?: { app?: string; state?: string; kind?: string; msg?: string; screen?: boolean } | null;
    /** When the status last changed. */
    status_ms?: number | null;
    /** The terminal that started it (`t3`): a helper `hc run --bg` made from an agent. */
    parent?: string | null;
}

interface LayoutNode {
    type?: string;
    /** The name a person gave the pane (Herdr.app's pane.rename); none when unnamed. */
    title?: string | null;
    children?: LayoutNode[];
    content?: { terminal?: string } | null;
}

export interface HerdrAppLayout {
    spaces?: { id: string; folder?: string | null; name?: string | null; tabs?: { id: string; name?: string | null; root?: LayoutNode | null }[] }[];
}

export interface AgentSession {
    agent: string;
    kind: string;
    value: string;
}

/** The labels Herdr.app puts on the terminals it shows. */
export const SPACE_LABEL = 'herdr.space';
export const TAB_LABEL = 'herdr.tab';

/** Agents by the names the old herdr gives them. */
const AGENTS = new Set([
    'claude',
    'codex',
    'pi',
    'opencode',
    'gemini',
    'amp',
    'droid',
    'cursor',
    'copilot',
    'kiro',
    'agy',
    'qodercli',
    'qwen',
    'kimi',
    'grok',
    'hermes',
    'mastracode',
    'devin',
    'cline',
    'kilo',
    'omp',
    'letta',
    'goose',
    'crush',
]);
/**
 * Herdr.app's names for them (its status `app`) and their programs' names,
 * where those differ from the old herdr's.
 */
const ALIASES: Record<string, string> = {
    'claude-code': 'claude',
    'github-copilot': 'copilot',
    'cursor-agent': 'cursor',
    'kiro-cli': 'kiro',
    antigravity: 'agy',
    'antigravity-cli': 'agy',
    qoder: 'qodercli',
    qoderclicn: 'qodercli',
    'kilo-code': 'kilo',
    kilocode: 'kilo',
    'open-code': 'opencode',
    open_code: 'opencode',
    'qwen-code': 'qwen',
    'gemini-cli': 'gemini',
    'kimi-cli': 'kimi',
    'grok-cli': 'grok',
    'grok-build': 'grok',
};
const agentNamed = (name: string): string | null => {
    const n = ALIASES[name] ?? name;
    return AGENTS.has(n) ? n : null;
};
const RUNTIMES = new Set(['node', 'bun', 'deno', 'python', 'python3']);
/** What runs a package by name, and their subcommands that do. */
const LAUNCHERS = new Set(['npx', 'bunx', 'pnpx', 'pnpm', 'yarn', 'dlx', 'exec', 'x']);
const PACKAGES: Record<string, string> = {
    '@anthropic-ai/claude-code': 'claude',
    '@openai/codex': 'codex',
    '@mariozechner/pi-coding-agent': 'pi',
    '@earendil-works/pi-coding-agent': 'pi',
    '@oh-my-pi/pi-coding-agent': 'omp',
    '@google/gemini-cli': 'gemini',
    'opencode-ai': 'opencode',
    '@sourcegraph/amp': 'amp',
    'happy-coder': 'happy',
    '@musistudio/claude-code-router': 'ccr',
};
/**
 * Programs that run an agent as a child, by what their first word asks
 * for: happy (Claude, or `happy codex`…; `happy daemon` and the like run
 * none) and Claude Code Router (`ccr code`).
 */
function wrappedAgent(wrapper: string, next: string | undefined): string | null | undefined {
    if (wrapper === 'ccr') return next === 'code' ? 'claude' : null;
    if (wrapper !== 'happy') return undefined;
    if (!next) return 'claude';
    const named = agentNamed(next);
    if (named) return named;
    return /^(daemon|auth|doctor|notify|logout|connect|install|uninstall|help|version)$/.test(next) ? null : 'claude';
}

/**
 * Whether a runtime's `-c` code or `-m` module is Hermes. Its launcher is
 * Python run with the code that imports its CLI (`python3 -I -c '… from
 * hermes_cli.main import main …' <args>`), so no word of the command is
 * called hermes.
 */
const hermesCode = (flag: string | undefined, arg: string) => (flag === '-c' && arg.includes('hermes_cli')) || (flag === '-m' && /^hermes_cli(\.|$)/.test(arg));

/**
 * The coding agent a terminal is running, from what it reports (hc's
 * status record names its app) or else from its foreground command. The
 * process name alone won't do: Claude Code's binary is named after its
 * version. A runtime or a package runner may come first (`node codex.js`,
 * `npx -y @anthropic-ai/claude-code`).
 */
export function coreAgentOf(t: CoreTerminal): string | null {
    const app = t.status?.app?.toLowerCase();
    if (app) {
        if (app.startsWith('claude')) return 'claude';
        const named = agentNamed(app) ?? agentNamed(app.split(/[-_ ]/)[0]);
        if (named) return named;
    }
    const argv = t.foreground?.argv?.length ? t.foreground.argv : (t.argv ?? []);
    for (const [i, arg] of argv.slice(0, 6).entries()) {
        if (arg.startsWith('-')) continue;
        if (hermesCode(argv[i - 1], arg)) return 'hermes';
        // Claude Code's native install: ~/.local/share/claude/versions/<version>.
        if (/[\\/]claude[\\/]versions[\\/][^\\/]+$/.test(arg)) return 'claude';
        // happy's own launchers for Claude.
        if (/claude_(local|remote)_launcher\.cjs$/.test(arg)) return 'claude';
        // Grok Build's downloaded binary: ~/.grok/downloads/grok-<version>-<os>-<arch>.
        if (/^grok-\d+\.\d+/i.test((arg.split(/[\\/]/).pop() ?? '').replace(/\.(js|mjs|cjs|exe)$/i, ''))) return 'grok';
        // A package by name, or a script inside an installed one (pi's
        // `dist/bundle/cli.js`, which only its process title calls pi, and
        // Windows command lines don't show that), or ccr's script run by node.
        const pkg = arg.replace(/(?<=.)@[^/@]*$/, '');
        const installed = /[\\/]node_modules[\\/]((?:@[^\\/]+[\\/])?[^\\/]+)[\\/]/.exec(arg)?.[1].replace(/\\/g, '/');
        const base =
            PACKAGES[pkg] ??
            (installed ? PACKAGES[installed] : undefined) ??
            (/[\\/]claude-code-router[\\/]/.test(arg) ? 'ccr' : (arg.split(/[\\/]/).pop() ?? '').replace(/\.(js|mjs|cjs|exe)$/i, '').toLowerCase());
        const named = agentNamed(base);
        if (named) return named;
        const wrapped = wrappedAgent(
            base,
            argv.slice(argv.indexOf(arg) + 1).find(a => !a.startsWith('-'))
        );
        if (wrapped !== undefined) return wrapped;
        if (!RUNTIMES.has(base) && !LAUNCHERS.has(base)) break;
    }
    return null;
}

/** hc's status words, in the old herdr's: blocked, working, done, idle; unknown for a plain program. */
export function coreStatusOf(t: CoreTerminal, agent: string | null, seen = false): string {
    switch (t.status?.state) {
        case 'blocked':
            return 'blocked';
        case 'working':
            return 'working';
        case 'done':
        case 'error':
            // Looked at in Herdr.app: what focusing it does in the old herdr.
            return seen ? 'idle' : 'done';
        case 'idle':
            return 'idle';
    }
    return agent ? 'idle' : 'unknown';
}

/** Spinners and status marks agents put before their titles. */
const TITLE_MARKS = /^[\s\u2800-\u28ff·✢✳✶✻✽*•⏺◐◓◑◒○●✦✧]+/u;

const rank = (s: string) => ['blocked', 'done', 'working', 'idle', 'unknown'].indexOf(s);
const mostUrgent = (list: string[]) => list.reduce((a, b) => (rank(b) >= 0 && (rank(a) < 0 || rank(b) < rank(a)) ? b : a), 'unknown');

function terminalsIn(node: LayoutNode | null | undefined, out: string[] = []): string[] {
    if (!node) return out;
    if (node.content?.terminal) out.push(node.content.terminal);
    for (const child of node.children ?? []) terminalsIn(child, out);
    return out;
}

const WSL_UNC_RE = /^([\\/]{2}(?:wsl\.localhost|wsl\$)[\\/][^\\/]+)([\\/].*)?$/i;

function splitWslUnc(dir: string): { prefix: string; posix: string } | null {
    const m = WSL_UNC_RE.exec(dir);
    if (!m) return null;
    return { prefix: m[1], posix: (m[2] || '/').replace(/\\/g, '/') };
}

function normPath(dir: string): string {
    let s = dir.replace(/\\/g, '/');
    if (s === '/private/tmp' || s.startsWith('/private/tmp/') || s === '/private/var' || s.startsWith('/private/var/')) {
        s = s.slice('/private'.length);
    }
    if (s === '/') return '/';
    if (/^[A-Za-z]:\/?$/.test(s)) return s[0].toLowerCase() + ':/';
    const trimmed = s.replace(/\/+$/, '');
    return /^[A-Za-z]:\//.test(trimmed) ? trimmed[0].toLowerCase() + trimmed.slice(1) : trimmed;
}

function samePath(a: string, b: string): boolean {
    return normPath(a) === normPath(b);
}

/** True when `child` is strictly inside `parent` (not equal to `parent`). */
function isStrictSubdir(child: string, parent: string): boolean {
    const c = normPath(child);
    const p = normPath(parent);
    if (c === p) return false;
    return p.endsWith('/') ? c.startsWith(p) : c.startsWith(p + '/');
}

/** True when `dir` is a home directory or filesystem root rather than a project root. */
function isHomeOrRoot(dir: string, home: string): boolean {
    const d = normPath(dir);
    if (d === '~' || d === '/' || /^[a-z]:\/$/.test(d)) return true;
    if (home && d === normPath(home)) return true;
    if (d === '/root' || /^\/(?:Users|home)\/[^/]+$/.test(d)) return true;
    if (/^[a-z]:\/users\/[^/]+$/i.test(d)) return true;
    return false;
}

/**
 * True when `dir` is an Alma-managed linked worktree path rather than a
 * space's project root: under ~/alma/worktrees, or the Worktree folder
 * setting's folder or $ALMA_WORKTREES_DIR (worktrees-dir.ts).
 */
export function isManagedWorktreeDir(dir: string): boolean {
    const d = normPath(dir).toLowerCase();
    if (d.includes('/alma/worktrees/') || d.includes('/.alma/worktrees/')) return true;
    return managedWorktreesDirs().some(b => {
        const nb = normPath(b).toLowerCase();
        return !nb.endsWith('/') && d.startsWith(nb + '/');
    });
}

function isAtOrInsideRoot(dir: string, root: string, home: string): boolean {
    return samePath(dir, root) || (!isHomeOrRoot(root, home) && isStrictSubdir(dir, root));
}

/**
 * A terminal's effective project folder: live foreground cwd unless the
 * foreground process is only inside a subdirectory of the terminal's own
 * non-home/non-root spawn folder (e.g. `node ./output/serve.js` in
 * `project/output`, Discord: humorce). When the user `cd`s to another
 * project — or out of home `~` into a project — follow the live cwd as
 * Herdr.app does (Discord: rocdeng).
 */
export function coreTerminalFolder(t: CoreTerminal, home: string): string | null {
    const spawn = t.cwd || null;
    const live = t.foreground?.cwd || null;
    if (!live) return spawn;
    if (!spawn) return live;
    if (samePath(live, spawn)) return spawn;
    if (!isHomeOrRoot(spawn, home) && isStrictSubdir(live, spawn)) return spawn;
    return live;
}

/**
 * Resolve a Herdr.app space's effective workspace folder from its layout
 * metadata and ordered live terminals.
 *
 * Herdr.app's `space.new` (+ button) inherits the previously focused
 * terminal's cwd into `space.folder` and never updates it when the user `cd`s
 * to another project. Anchoring blindly to `space.folder` mislabeled space B
 * with space A's name and folded B's sessions into A while shifting C into B
 * (Discord: rocdeng). Keeping `space.folder` when the first terminal stays at
 * or inside it preserves child-process subdir anchoring (Discord: humorce).
 */
export function resolveSpaceFolder(
    space: { folder?: string | null; name?: string | null },
    terms: readonly CoreTerminal[],
    home: string
): { folder: string | null; firstCwd: string | null } {
    const spaceFolder = typeof space.folder === 'string' && space.folder ? space.folder : null;
    const firstTerm = terms[0];
    const firstTermDir = firstTerm ? coreTerminalFolder(firstTerm, home) : null;
    if (!spaceFolder) return { folder: null, firstCwd: firstTermDir };
    if (!firstTerm || !firstTermDir) return { folder: spaceFolder, firstCwd: firstTermDir };

    const wsl = splitWslUnc(spaceFolder);
    const compareSpaceFolder = wsl && firstTermDir.startsWith('/') ? wsl.posix : spaceFolder;
    const firstInSpaceFolder = isAtOrInsideRoot(firstTermDir, compareSpaceFolder, home);
    const firstSpawn = firstTerm.cwd || null;
    const firstLive = firstTerm.foreground?.cwd || null;
    const firstSubdirDrifted = !!firstSpawn && !!firstLive && !isHomeOrRoot(firstSpawn, home) && isStrictSubdir(firstLive, firstSpawn);
    const keepSpaceFolder =
        firstInSpaceFolder ||
        isManagedWorktreeDir(firstTermDir) ||
        (Boolean(space.name) && !isHomeOrRoot(compareSpaceFolder, home)) ||
        (!!firstSpawn && !samePath(firstSpawn, compareSpaceFolder) && firstSubdirDrifted);
    if (keepSpaceFolder) return { folder: spaceFolder, firstCwd: firstTermDir };

    const moved =
        wsl && firstTermDir.startsWith('/')
            ? `${wsl.prefix}${wsl.prefix.includes('\\') ? firstTermDir.replace(/\//g, '\\') : firstTermDir}`
            : firstTermDir;
    return { folder: moved, firstCwd: firstTermDir };
}

/** The names people gave the panes of a layout (pane.rename), by terminal. */
function paneNamesIn(node: LayoutNode | null | undefined, out: Map<string, string>): Map<string, string> {
    if (!node) return out;
    const name = typeof node.title === 'string' ? node.title.trim() : '';
    if (name && node.content?.terminal) out.set(node.content.terminal, name);
    for (const child of node.children ?? []) paneNamesIn(child, out);
    return out;
}

/** A folder of a Windows computer: a drive's or a share's. */
const WIN_PLACE = /^(?:[A-Za-z]:[\\/]|\\\\)/;

/**
 * What Herdr.app calls a space without a name: where its first terminal is.
 * By the folder's own kind of path: a Windows computer's workspace went by
 * its whole path on a Mac (Discord: kars).
 */
function placeName(dir: string | null | undefined, home: string): string {
    if (!dir) return '';
    if (dir === home) return '~';
    if (WIN_PLACE.test(dir)) return path.win32.basename(dir) || dir.replace(/[\\/]+$/, '');
    return path.basename(dir);
}

/**
 * Where a helper's live parent is: `parent` is the core's own address, so a
 * helper on another machine (`m/t7`) has its parent beside it (`m/t3`). If an
 * intermediate parent finished, walk up `all` to the nearest live ancestor so
 * grandchildren stay attached to the tree instead of splitting out (X: @Orz_C).
 */
function parentIn(t: CoreTerminal, live: ReadonlyMap<string, CoreTerminal>, all: ReadonlyMap<string, CoreTerminal> = live): string | null {
    const visited = new Set<string>([t.address]);
    let cur: CoreTerminal | undefined = t;
    for (let hops = 0; hops < 16 && cur; hops++) {
        const p = cur.parent;
        if (!p || p === cur.address) return null;
        const slash = cur.address.lastIndexOf('/');
        const sameMachine = slash > 0 && !p.includes('/') ? cur.address.slice(0, slash + 1) + p : null;
        const resolved = sameMachine && (live.has(sameMachine) || all.has(sameMachine)) ? sameMachine : p;
        if (visited.has(resolved)) return null;
        visited.add(resolved);
        if (live.has(resolved)) return resolved;
        cur = all.get(resolved);
    }
    return null;
}

export function coreSnapshot(
    terminals: CoreTerminal[],
    layout: HerdrAppLayout | null,
    sessionOf: (t: CoreTerminal, agent: string | null) => AgentSession | null,
    home: string,
    seen: ReadonlySet<string> = new Set(),
    agentOf: (t: CoreTerminal) => string | null = coreAgentOf,
    /** hc machines that are this computer's own: a WSL distro on Windows. */
    wslMachines: ReadonlySet<string> = new Set()
): { workspaces: unknown[]; tabs: unknown[]; panes: unknown[]; layouts: unknown[] } {
    const allByAddr = new Map(terminals.map(t => [t.address, t]));
    const live = new Map(terminals.filter(t => t.state === undefined || t.state === 'live').map(t => [t.address, t]));
    const placed = new Set<string>();
    const pendingParents: { pane: Record<string, unknown>; parent: string }[] = [];
    const workspaces: unknown[] = [];
    const tabs: unknown[] = [];
    const panes: unknown[] = [];
    const layouts: unknown[] = [];

    const spaces = [...(layout?.spaces ?? [])];
    // A terminal started with hc that asks for a space the doc doesn't have
    // yet: Herdr.app will add it; show it meanwhile.
    for (const t of live.values()) {
        const space = t.labels?.[SPACE_LABEL];
        if (space && !spaces.some(s => s.id === space)) spaces.push({ id: space, folder: t.cwd, name: null, tabs: [] });
    }

    // Helpers an agent started (`hc run --bg`) have no space or tab: Herdr.app
    // lists them under the agent that started them, so they go in its tab
    // (Discord: deepdream). One in a tab of its own stays there.
    const laidOut = new Set<string>();
    for (const space of spaces) for (const tab of space.tabs ?? []) for (const a of terminalsIn(tab.root)) laidOut.add(a);
    // A pane someone named in Herdr.app goes by that name, as in Herdr.app
    // and its notifications: `label`, as the old herdr's `pane rename` gives it (X: @Orz_C).
    const paneNames = new Map<string, string>();
    for (const space of spaces) for (const tab of space.tabs ?? []) paneNamesIn(tab.root, paneNames);
    const helpers = new Map<string, string[]>();
    for (const t of live.values()) {
        if (laidOut.has(t.address) || t.labels?.[SPACE_LABEL]) continue;
        const parent = parentIn(t, live, allByAddr);
        if (parent) helpers.set(parent, [...(helpers.get(parent) ?? []), t.address]);
    }
    const withHelpers = (addresses: string[]): string[] => {
        const out = [...addresses];
        for (let i = 0; i < out.length; i++) for (const h of helpers.get(out[i]) ?? []) if (!out.includes(h)) out.push(h);
        return out;
    };

    for (const space of spaces) {
        const wsId = coreId(space.id);
        const spaceTabs = [...(space.tabs ?? [])].map(tab => ({ id: tab.id, name: tab.name, addresses: terminalsIn(tab.root) }));
        for (const t of live.values()) {
            if (t.labels?.[SPACE_LABEL] !== space.id || spaceTabs.some(tab => tab.addresses.includes(t.address))) continue;
            const tabId = t.labels?.[TAB_LABEL];
            const tab = tabId ? spaceTabs.find(x => x.id === tabId) : undefined;
            if (tab) tab.addresses.push(t.address);
            // Without herdr.tab, Herdr.app gives the terminal a tab of its own.
            else spaceTabs.push({ id: tabId ?? `new-${t.address}`, name: null, addresses: [t.address] });
        }

        const wsStatuses: string[] = [];
        let wsPanes = 0;
        const wsTerms: CoreTerminal[] = [];
        // The machines its terminals run on ('' for this one).
        const machines = new Set<string>();
        spaceTabs.forEach((tab, i) => {
            const tabId = coreId(tab.id);
            const statuses: string[] = [];
            const tabPanes: string[] = [];
            for (const address of withHelpers(tab.addresses)) {
                const t = live.get(address);
                if (!t || placed.has(address)) continue;
                placed.add(address);
                wsTerms.push(t);
                const machine = /^([^/]+)\//.exec(address)?.[1] ?? '';
                // A WSL distro is a machine to hc, but its folders are this
                // computer's (\\wsl.localhost): the dock, browser, Changes and
                // commits work on it as here (Discord: Ray).
                machines.add(wslMachines.has(machine) ? '' : machine);
                const agent = agentOf(t);
                const status = coreStatusOf(t, agent, seen.has(address));
                const cwd = t.foreground?.cwd || t.cwd || null;
                const title = (t.title ?? '').replace(TITLE_MARKS, '').trim();
                const paneId = coreId(address);
                const parent = parentIn(t, live, allByAddr);
                const paneObj: Record<string, unknown> = {
                    pane_id: paneId,
                    terminal_id: address,
                    workspace_id: wsId,
                    tab_id: tabId,
                    focused: false,
                    cwd,
                    foreground_cwd: cwd,
                    agent,
                    terminal_title: t.title ?? '',
                    terminal_title_stripped: title,
                    ...(paneNames.has(address) ? { label: paneNames.get(address) } : {}),
                    agent_status: status,
                    // What it waits for: an answer to its question, or leave to go on.
                    ...(status === 'blocked' ? { blocked_kind: t.status?.kind === 'ask' ? 'ask' : 'approve' } : {}),
                    ...(status === 'blocked' && t.status?.screen ? { screen_ask: true } : {}),
                    agent_session: sessionOf(t, agent),
                    ...(parent && placed.has(parent) ? { parent_pane_id: coreId(parent) } : {}),
                };
                if (parent && !placed.has(parent)) pendingParents.push({ pane: paneObj, parent });
                panes.push(paneObj);
                statuses.push(status);
                tabPanes.push(paneId);
            }
            if (!tabPanes.length) return;
            wsStatuses.push(...statuses);
            wsPanes += tabPanes.length;
            tabs.push({
                tab_id: tabId,
                workspace_id: wsId,
                number: i + 1,
                label: tab.name ?? '',
                focused: false,
                pane_count: tabPanes.length,
                agent_status: mostUrgent(statuses),
            });
            layouts.push({
                workspace_id: wsId,
                tab_id: tabId,
                zoomed: false,
                focused_pane_id: tabPanes[0],
                panes: tabPanes.map((pane_id, k) => {
                    const t = live.get(fromCoreId(pane_id));
                    return { pane_id, focused: k === 0, rect: { x: 0, y: 0, width: t?.cols ?? 80, height: t?.rows ?? 24 } };
                }),
                splits: [],
            });
        });
        if (!wsPanes) continue;
        const { folder, firstCwd } = resolveSpaceFolder(space, wsTerms, home);
        workspaces.push({
            workspace_id: wsId,
            number: workspaces.length + 1,
            label: space.name || placeName(folder || firstCwd, home),
            focused: false,
            pane_count: wsPanes,
            tab_count: tabs.filter(t => (t as { workspace_id: string }).workspace_id === wsId).length,
            agent_status: mostUrgent(wsStatuses),
            ...(folder ? { folder } : {}),
            // The other machine (`hc machine`) the workspace is on, all of
            // it, for the lists to tell it from this computer's
            // (Discord: yuan2514); absent for this computer's.
            ...(machines.size === 1 && [...machines][0] ? { machine: [...machines][0] } : {}),
        });
    }
    // Emit parent_pane_id for children placed before their parent tab/space (X: @Orz_C).
    for (const { pane, parent } of pendingParents) {
        if (placed.has(parent)) pane.parent_pane_id = coreId(parent);
    }
    return { workspaces, tabs, panes, layouts };
}

/** The old herdr's snapshot and herdr-core's side by side, either of which may be missing. */
export function mergeSnapshots(old: Record<string, unknown> | null, core: ReturnType<typeof coreSnapshot> | null): Record<string, unknown> {
    if (!core) return old ?? {};
    if (!old) return { version: 'herdr-core', ...core };
    const list = (k: string) => [...((old?.[k] as unknown[] | undefined) ?? []), ...((core as Record<string, unknown[]>)[k] ?? [])];
    return { ...(old ?? {}), workspaces: list('workspaces'), tabs: list('tabs'), panes: list('panes'), layouts: list('layouts') };
}
