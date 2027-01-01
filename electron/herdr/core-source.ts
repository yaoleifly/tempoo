import { execFile } from 'child_process';
import crypto from 'crypto';
import fs from 'fs';
import net from 'net';
import os from 'os';
import path from 'path';
import { HerdrRpcError, ipcPath, socketPresent } from './client';
import { CodexSessionFinder, codexHomes, type CodexProcess, type CodexSessionMiss } from './codex-session';
import { RemoteMachine, machineOf, type MachineExec } from './core-machine';
import { wslGuestFolder } from './files';
import type { HerdrCoreClient } from './core-client';
import { handoffShell } from './core-handoff';
import {
    SPACE_LABEL,
    TAB_LABEL,
    coreAgentOf,
    coreId,
    coreSnapshot,
    coreTerminalFolder,
    fromCoreId,
    isCoreId,
    resolveSpaceFolder,
    type AgentSession,
    type CoreTerminal,
    type HerdrAppLayout,
} from './core-snapshot';
import { renderRepaintScreen } from './core-screen';
import { argConflict, commandNotFound, looksLikeShellPrompt, shellQuestion, startFailureDetail, startReturnedToShell } from './prompt';
import {
    isPiAgent,
    ompActivatedIn,
    piArgvPrompt,
    piArgvResumeId,
    piArgvSession,
    piFirstAsk,
    piResumes,
    piScreenShowsNewSession,
    piSessionBeganAt,
    piSessionFileName,
    piSessionIn,
    piSessionsIn,
    piSessionTouchedSince,
    piSessionWrittenAt,
    samePiAsk,
    type PiAgent,
} from './pi-session';
import { codexGoalStatus } from './keep-going';
import { piExtLabel, pruneDeadPiSessions, readPiPidSession, type PiPidSession } from './pi-live';
import { TURN_READERS, agyDialogAsks, goalPromptOpen, hermesScreen, limitMenuOpen, pickerOpen, tailLines, waitsOnPerson, type HermesState, type Turn } from './core-status';
import {
    SUBMIT_SETTLE_MS,
    TYPED_SLASH_GAP_MS,
    breaksLine,
    clearDraftBytes,
    composerDraft,
    composerHolds,
    consoleLines,
    consolePastes,
    ensureSubmitted,
    hasSlashArg,
    piComposerHolds,
    typedSlashCommand,
} from './submit';
import { claudeBorderTitle, claudeJobs, claudeShownSession, parseClaudeSessionFile, samePath, type ClaudeJob } from './claude-session';
import {
    PI_PERMISSION_LABEL,
    claudeSettingsPermissionMode,
    hasExplicitPermissionFlag,
    parseObservedPermissionMode,
    parsePermissionMode,
    permissionModeFromArgs,
    permissionModeFromArgv,
    readPiPermissionMode,
    supportsPermissionMode,
    writePiPermissionMode,
    type HerdrObservedPermissionMode,
} from './permission-mode';
/** What `<config>/sessions/<pid>.json` says, and the config folder it is in. */
interface ClaudeFileSession {
    id: string;
    cwd: string | null;
    parkedJobId: string | null;
    dir: string;
    /** What Claude says it is doing (`busy`, `idle`, `waiting`, `shell`), and since when (ms). */
    status?: string | null;
    statusAt?: number | null;
}
import { claudeProcessConfigDirsAsync, findClaudeTranscript, findCodexTranscript, findPiTranscript } from './transcript';

/** The doc Herdr.app keeps its window in. */
const LAYOUT_DOC = 'herdr-app';
/** Where Alma notes a session it found for a terminal, so the next run knows it too. */
const SESSION_LABEL = 'alma.session';
/** How far a pi's start from `ps` (whole seconds) may be off. */
const PI_START_SLACK_MS = 2_000;
// How long after its process starts a pi begins its first session.
const PI_BOOT_MS = 30_000;
/** How long a pi started on a session has to come up before that is forgotten. */
const PI_LAUNCH_MS = 60_000;
/**
 * Set beside a Codex session label found by the current rules. A label
 * without it came from an older Alma, whose finder could take a leftover
 * rollout or the wrong resumed thread; it was never looked at again, so the
 * update did not help that terminal (Discord: mars_chat). Such a label is
 * checked once more, and replaced when the finder now names a thread.
 * codex-2's finder could hand one of two Codex panes in a folder the
 * other's thread (Discord: antigenus).
 */
const FOUND_BY_LABEL = 'alma.session.by';
const FOUND_BY = 'codex-3';
/** The foreground process a Claude session label was found under: the label holds only while that process runs. */
const CLAUDE_FG_LABEL = 'alma.session.fg';
const SHELLS = new Set(['zsh', 'bash', 'fish', 'sh', 'dash', 'ksh', 'tcsh', 'csh', 'nu', 'pwsh', 'powershell', 'cmd']);
const WIN_SHELLS = new Set(['pwsh', 'powershell', 'cmd']);

type Layout = Required<HerdrAppLayout>['spaces'];
type Space = Layout[number];
type Tab = Required<Space>['tabs'][number];

/**
 * hc's `terminal.keys` presses keys only once nobody has typed for ~3 s, and
 * the text the phone just typed counts. So Enter after a message, or after
 * an answer typed into a question, would hang for 3 s. Keys that read the
 * same in every keyboard mode go straight in as bytes instead while the
 * typing is recent. Arrows follow the cursor-key mode, so they go as bytes
 * once an attach's redraw has said which mode the program is in (zsh's →
 * accepting a suggestion right after typing hung for 3 s); anything else
 * still goes through hc.
 */
const RAW_KEYS: Record<string, string> = {
    enter: '\r',
    tab: '\t',
    backspace: '\x7f',
    esc: '\x1b',
    escape: '\x1b',
    space: ' ',
    'shift+tab': '\x1b[Z',
};
const TYPED_RECENTLY_MS = 4_000;
/**
 * How long a message to a Codex just resumed waits for "Resume paused goal?",
 * its goal known to be paused; and to one on another machine, whose goal can't
 * be read. Codex opens it 0.4 s after it starts, 1.1 s with its daemon.
 */
const GOAL_ASK_MS = 5_000;
const GOAL_ASK_FAR_MS = 1_500;
/** Agents that open on a question (Claude's and Codex's "do you trust this folder?") before any turn. */
const FIRST_SCREEN_AGENTS = new Set(['claude', 'codex']);

function statFile(file: string): { mtime: number; size: number } | null {
    try {
        const st = fs.statSync(file);
        return { mtime: st.mtimeMs, size: st.size };
    } catch {
        return null;
    }
}
/** How long a found Codex rollout is trusted before looking for a newer one. */
const TRANSCRIPT_RECHECK_MS = 60_000;

const ARROW_FINALS: Record<string, string> = { up: 'A', down: 'B', right: 'C', left: 'D' };

/**
 * An arrow's bytes, as xterm sends them: with ⇧/⌥/⌃ as CSI 1;m, plain
 * ones by the cursor-key mode (SS3 in application mode). null when it is
 * no arrow, or a plain one while the mode is not known.
 */
function arrowBytes(name: string, appCursor: boolean | undefined): string | null {
    const m = /^((?:(?:ctrl|alt|shift)\+)*)(up|down|left|right)$/.exec(name);
    if (!m) return null;
    const final = ARROW_FINALS[m[2]];
    const n = 1 + (m[1].includes('shift+') ? 1 : 0) + (m[1].includes('alt+') ? 2 : 0) + (m[1].includes('ctrl+') ? 4 : 0);
    if (n > 1) return `\x1b[1;${n}${final}`;
    if (appCursor === undefined) return null;
    return (appCursor ? '\x1bO' : '\x1b[') + final;
}

/**
 * The bytes for `keys`, or null when one of them has no fixed bytes.
 * `appCursor`, when known, is the program's cursor-key mode, which plain
 * arrows follow.
 */
export function rawKeys(keys: unknown, appCursor?: boolean): string | null {
    if (!Array.isArray(keys) || !keys.length) return null;
    let out = '';
    for (const k of keys) {
        const name = String(k).toLowerCase();
        const ctrl = /^ctrl\+([a-z])$/.exec(name);
        if (ctrl) out += String.fromCharCode(ctrl[1].charCodeAt(0) - 96);
        else if (name in RAW_KEYS) out += RAW_KEYS[name];
        else {
            const arrow = arrowBytes(name, appCursor);
            if (arrow === null) return null;
            out += arrow;
        }
    }
    return out;
}

/**
 * Whether a terminal's redraw leaves its cursor keys in application mode
 * (DECCKM): the last `?1h` or `?1l` in it. herdr-core's redraw resets the
 * modes, then sets the ones the program has on.
 */
export function appCursorKeys(redraw: string): boolean {
    let on = false;
    for (const m of redraw.matchAll(/\x1b\[\?([0-9;]+)([hl])/g)) if (m[1].split(';').includes('1')) on = m[2] === 'h';
    return on;
}

/**
 * Herdr.app's view of who has seen what (`view.json`, beside its socket):
 * an agent that finished and was looked at in the app is idle there, as
 * focusing a pane makes it idle in the old herdr.
 */
export function seenTerminals(view: unknown): Set<string> {
    const attention = (view as { attention?: Record<string, { seen?: boolean } | null> } | null)?.attention;
    const out = new Set<string>();
    for (const [address, a] of Object.entries(attention ?? {})) if (a?.seen === true) out.add(address);
    return out;
}

const hex = () => crypto.randomBytes(16).toString('hex');
const shellQuote = (s: string) => (/^[\w@%+=:,./-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`);
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

function terminalsIn(node: { content?: { terminal?: string } | null; children?: unknown[] } | null | undefined, out: string[] = []): string[] {
    if (!node) return out;
    if (node.content?.terminal) out.push(node.content.terminal);
    for (const child of (node.children ?? []) as (typeof node)[]) terminalsIn(child, out);
    return out;
}

/** A program's name as SHELLS has it: no folder, login dash or Windows `.exe`. */
const programName = (p: string) =>
    (p.split(/[\\/]/).pop() ?? '')
        .replace(/^-/, '')
        .replace(/\.exe$/i, '')
        .toLowerCase();

export function isShell(t: CoreTerminal | undefined): boolean {
    const argv = t?.foreground?.argv ?? [];
    return SHELLS.has(programName(t?.foreground?.name || argv[0] || ''));
}

function isWindowsShell(t: CoreTerminal | undefined): boolean {
    const argv = t?.foreground?.argv ?? [];
    return WIN_SHELLS.has(programName(t?.foreground?.name || argv[0] || ''));
}

/** What a refused pane is running, so the refusal says why (Discord: tangcuyu); '' when the core reports nothing. */
export function runningWhy(t: CoreTerminal | undefined, agent: string | null | undefined): string {
    const name = agent || programName(t?.foreground?.name || t?.foreground?.argv?.[0] || '');
    return name ? `: ${name} is running` : '';
}

/** `ps -o etime=`'s `[[dd-]hh:]mm:ss`, in ms; null when it isn't that. */
export function parseEtime(raw: string): number | null {
    const m = raw.trim().match(/^(?:(\d+)-)?(?:(\d+):)?(\d+):(\d+)$/);
    if (!m) return null;
    const [, d, h, min, sec] = m.map(x => Number(x ?? 0));
    return (((d * 24 + h) * 60 + min) * 60 + sec) * 1000;
}

/** Moves `list[from]` to `offset`, counted as a list's onMove counts it: before the item is taken out. */
/**
 * The workspaces with the tabs of those sharing a name put into the one of
 * them holding the most (the first, on a tie), the others gone; null when no
 * name is taken twice. Unnamed ones stay apart.
 */
export function foldSameNamed(spaces: Layout): Layout | null {
    const lead = new Map<string, Space>();
    for (const s of spaces) {
        if (!s.name) continue;
        const l = lead.get(s.name);
        if (!l || (s.tabs?.length ?? 0) > (l.tabs?.length ?? 0)) lead.set(s.name, s);
    }
    if ([...lead.values()].length === spaces.filter(s => s.name).length) return null;
    const out: Layout = [];
    const folded = new Map<Space, Space>();
    for (const s of spaces) {
        const l = s.name ? lead.get(s.name)! : s;
        if (l !== s) continue;
        const copy = { ...s, tabs: [...(s.tabs ?? [])] };
        folded.set(s, copy);
        out.push(copy);
    }
    for (const s of spaces) {
        const l = s.name ? lead.get(s.name)! : s;
        if (l !== s) folded.get(l)!.tabs!.push(...(s.tabs ?? []));
    }
    return out;
}

function moveTo<T>(list: T[], from: number, offset: number): T[] {
    const out = [...list];
    const [item] = out.splice(from, 1);
    const to = Math.max(0, Math.min(out.length, offset > from ? offset - 1 : offset));
    out.splice(to, 0, item);
    return out;
}

export interface CoreSourceOptions {
    home?: string;
    /** Herdr.app's own socket: while it answers, the app tidies its window itself. */
    appSocket?: string;
    /** Finds the thread each Codex is in; tests give their own. */
    codex?: Pick<CodexSessionFinder, 'find'> & Partial<Pick<CodexSessionFinder, 'explain' | 'noteLeft' | 'leftSession'>>;
    /** Claude config folders besides CLAUDE_CONFIG_DIR and ~/.claude; by default those of the Claude processes running. */
    claudeConfigDirs?: () => string[];
    /** The processes running; by default from `ps`, or from Windows' process list there. */
    processes?: () => Promise<Map<number, ProcessInfo>>;
    /** The OS hc runs on; tests give their own. */
    platform?: NodeJS.Platform;
    /** Where transcripts of agents on other machines are copied to (see core-machine.ts). */
    mirrorDir?: string;
    /** Runs a shell line on another machine; by default hc's `machine.exec`. */
    machineExec?: MachineExec;
    /** Runs before openShell spawns a new local terminal (macOS GUI session check). */
    beforeLocalShell?: () => Promise<void>;
}

export interface ProcessInfo {
    ppid: number;
    /** When it started, in ms. */
    start: number;
    command: string;
    /** Its words, where the command line quotes them (Windows). */
    argv?: string[];
}

/**
 * Whether a command line is Claude Code's: claude itself, its npm package
 * or native install, or happy's launchers, run directly or by a runtime.
 * Only the program and its script count, not what they are given.
 */
export function isClaudeCommand(command: string, argv?: string[]): boolean {
    const [first = '', second = ''] = argv?.length ? argv : command.trim().split(/\s+/);
    const looks = (word: string) =>
        /^claude(?:\.exe)?$/i.test(baseName(word)) ||
        /@anthropic-ai[\\/]claude-code[\\/]|[\\/]claude[\\/]versions[\\/][^\\/]+$|claude_(?:local|remote)_launcher\.cjs$/.test(word);
    return looks(first) || (/^(node|bun|deno)(?:\.exe)?$/i.test(baseName(first)) && looks(second));
}

/** The last part of a path, Windows' or not, wherever this runs. */
const baseName = (p: string) => p.split(/[\\/]/).pop() ?? '';

/** The value after `flag` in a Claude command line, when it is a session id. */
export function claudeArg(command: string, flag: string): string | null {
    const m = new RegExp(`(?:^|\\s)${flag}(?:=|\\s+)([0-9a-fA-F-]{8,80})(?:\\s|$)`).exec(command);
    return m ? m[1] : null;
}

/** `ps -A`: every process's parent, start and command line. */
export function parsePs(out: string, now = Date.now()): Map<number, ProcessInfo> {
    const procs = new Map<number, ProcessInfo>();
    for (const line of out.split('\n')) {
        const m = /^\s*(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/.exec(line);
        if (!m) continue;
        const age = parseEtime(m[3]);
        procs.set(Number(m[1]), { ppid: Number(m[2]), start: age === null ? 0 : now - age, command: m[4] });
    }
    return procs;
}

/**
 * A Windows command line as its words, the way programs read theirs:
 * quotes group, a backslash escapes a quote only before one.
 */
export function windowsArgv(line: string): string[] {
    const out: string[] = [];
    let cur = '';
    let has = false;
    let quoted = false;
    for (let i = 0; i < line.length; i++) {
        const ch = line[i];
        if (ch === '\\') {
            let n = 0;
            while (line[i + n] === '\\') n++;
            if (line[i + n] === '"') {
                cur += '\\'.repeat(Math.floor(n / 2));
                if (n % 2) cur += '"';
                else quoted = !quoted;
                i += n;
            } else {
                cur += '\\'.repeat(n);
                i += n - 1;
            }
            has = true;
        } else if (ch === '"') {
            quoted = !quoted;
            has = true;
        } else if ((ch === ' ' || ch === '\t') && !quoted) {
            if (has) out.push(cur);
            cur = '';
            has = false;
        } else {
            cur += ch;
            has = true;
        }
    }
    if (has) out.push(cur);
    return out;
}

/** What WINDOWS_PS prints: pid, parent, start (ms) and command line, tab-separated. */
export function parseWindowsProcesses(out: string): Map<number, ProcessInfo> {
    const procs = new Map<number, ProcessInfo>();
    for (const line of out.split(/\r?\n/)) {
        const [pid, ppid, start, ...rest] = line.split('\t');
        if (!/^\d+$/.test(pid ?? '') || !/^\d+$/.test(ppid ?? '')) continue;
        const command = rest.join('\t').trim();
        procs.set(Number(pid), { ppid: Number(ppid), start: Number(start) || 0, command, argv: windowsArgv(command) });
    }
    return procs;
}

// The format string is in double quotes: PowerShell reads `t as a tab only there.
const WINDOWS_PS =
    '[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-CimInstance Win32_Process | ForEach-Object { "{0}`t{1}`t{2}`t{3}" -f $_.ProcessId, $_.ParentProcessId, $(if ($_.CreationDate) { [DateTimeOffset]::new($_.CreationDate).ToUnixTimeMilliseconds() } else { 0 }), $_.CommandLine }';

function listProcesses(): Promise<Map<number, ProcessInfo>> {
    if (process.platform === 'win32')
        return new Promise((resolve, reject) =>
            execFile(
                'powershell.exe',
                ['-NoProfile', '-NonInteractive', '-Command', WINDOWS_PS],
                { timeout: 10_000, maxBuffer: 32 * 1024 * 1024, windowsHide: true },
                (err, out) => (err && !out ? reject(err) : resolve(parseWindowsProcesses(String(out))))
            )
        );
    return new Promise((resolve, reject) =>
        execFile('ps', ['-A', '-ww', '-o', 'pid=,ppid=,etime=,command='], { timeout: 3_000, maxBuffer: 32 * 1024 * 1024 }, (err, out) =>
            err && !out ? reject(err) : resolve(parsePs(String(out)))
        )
    );
}

/**
 * herdr-core and Herdr.app as the old herdr's API: a snapshot in its shape
 * and its methods (`pane.read`, `tab.create`, `agent.prompt`…) carried out
 * with hc's terminals and the app's layout doc.
 */
export class HerdrCoreSource {
    private readonly home: string;
    private readonly appSocket: string;
    /** Agents started through `agent.start`, by the name they were given. */
    private started = new Map<string, string>();
    /** Until when a Codex just resumed may still open "Resume paused goal?", by terminal (closeGoalPrompt). */
    private goalAsk = new Map<string, number>();
    private codex: Pick<CodexSessionFinder, 'find'> & Partial<Pick<CodexSessionFinder, 'explain' | 'noteLeft' | 'leftSession'>>;
    private pi = new Map<string, number>();
    /**
     * Whether each pi's screen shows a `/new` it has said nothing in yet, and
     * since when it has, read at most every 2 s (see piScreenShowsNewSession).
     */
    private piScreens = new Map<string, { at: number; fresh: boolean; since: number | null }>();
    /** The session a pi left with `/new`, and when it was last written to: the new one began after. */
    private piLeft = new Map<string, { pid: number | null; id: string; from: number }>();
    /** When pi processes began, by pid; null while asking or when ps can't say. */
    private piStarts = new Map<number, number | null>();
    /** pi pids whose initial `askStart` shell call has not returned yet. */
    private piStartsPending = new Set<number>();
    /** Previous guessed session of a pi pane that moved on, restored if the new session turns out to belong to another pi. */
    private piPrev = new Map<string, { pid: number | null; id: string }>();
    private piPruned = false;
    /**
     * The session a pi or omp was started on here (`agent.start` with
     * `--session <id>`: a sleeping chat woken, a restart), by pane: the pid it
     * came up as, once seen, and the shell's before it. pi renames its process
     * to plain `pi`, so its command line no longer says.
     */
    private piLaunched = new Map<string, { id: string; at: number; shell: number | null; pid: number | null; held: boolean }>();
    /** When Alma first looked at the pi panes: one seen after that came up since. */
    private piWatchFrom: number | null = null;
    /**
     * The pane each pi or omp session was last seen in, by
     * `machine|kind:id` (no machine: this one's), kept
     * after that pane closes or its pi exits: a session another pane had is
     * never a labelled pi's `/new`.
     */
    private piHolders = new Map<string, string>();
    /** Claude session files read, by path. */
    private claudeFiles = new Map<string, { mtime: number; session: ClaudeFileSession | null }>();
    /** The job name on each Claude's composer border, read off its screen while the Claude has parked its talk (see claudeShownSession). */
    private claudeTitles = new Map<string, { at: number; title: string | null }>();
    /** Each config folder's jobs, read at most every 2 s. */
    private claudeJobLists = new Map<string, { at: number; jobs: ClaudeJob[] }>();
    /** Claude sessions found for terminals whose pid has no session file, by address. */
    private claudeFound = new Map<string, string>();
    /** The session a Claude went on in, by address, where the one it names has no transcript (see followWritten). */
    private claudeWritten = new Map<string, { from: string; id: string }>();
    /** Whether a Claude session has a transcript: yes for good, no for a few seconds. */
    private claudeHasTranscript = new Map<string, { at: number; has: boolean }>();
    /** The processes running, from the last `ps`, and each one's children. */
    private processes = new Map<number, ProcessInfo>();
    private children = new Map<number, number[]>();
    /** The Claude session last found for a terminal, and the foreground process it was found under. */
    private lastFound = new Map<string, { fg: number; id: string }>();
    private processesAsked = 0;
    private processesLoading: Promise<void> | null = null;
    private processesInFlight = false;
    private lastIdleShells = '';
    /** The config folders of the Claude processes running, from the last look. */
    private processClaudeDirs: string[] = [];
    private processDirsAsked = 0;
    /** When text was last typed into each terminal, by address. */
    private typedAt = new Map<string, number>();
    /**
     * Each terminal's turn as its agent's transcript tells it, where hc
     * reports no status, read again when the file changes. `written` is
     * when it was last seen to: Windows leaves the mtime of a file a program
     * holds open where it was (Codex's rollout kept its creation time while
     * it grew), so a growing size counts too.
     */
    private turns = new Map<string, { file: string; mtime: number; size: number; written: number; turn: Turn | null; state: string | null; since: number }>();
    /** Transcript files found, by agent and session. */
    private transcripts = new Map<string, { file: string; at: number }>();
    /** Terminals whose screen asks the person to allow something, and when each screen was last read. */
    private asking = new Map<string, boolean>();
    private screenReadAt = new Map<string, number>();
    /** What each terminal's Hermes did when its screen last told (`hermesScreen`). */
    private hermes = new Map<string, HermesState>();
    /** A new shell's screen, and since when it has looked so, for `startAgent`. */
    private shellScreens = new Map<string, { text: string; since: number }>();
    /** Since when an agent with no transcript yet has shown a question (a trust screen). */
    private screenAskedAt = new Map<string, number>();
    /** Each terminal's last title: on Windows a new one is a program starting or ending in the shell. */
    private titles = new Map<string, string>();
    private readonly startedAt = Date.now();
    private features: { at: number; list: Promise<string[]> } | null = null;
    /** The other machines hc is connected to, as read through it (see core-machine.ts). */
    private machines = new Map<string, RemoteMachine>();
    /** Each terminal's agent pid, from the last snapshot. */
    private lastTerminals = new Map<string, number>();
    /** This machine's terminals in the last snapshot. */
    private localTerminals: CoreTerminal[] = [];
    /** Live agent permission_mode inferred from terminal argv / settings. */
    private panePerms = new Map<string, HerdrObservedPermissionMode>();
    private startedPerms = new Map<string, { mode: HerdrObservedPermissionMode; at: number }>();
    private claudeSetPerms = new Map<string, { mode: HerdrObservedPermissionMode | undefined; at: number }>();
    /** Whether the core says it can do `name`; asked again each minute, as hc may be updated meanwhile. */
    private async hasFeature(name: string, timeoutMs: number): Promise<boolean> {
        if (!this.features || Date.now() - this.features.at > 60_000) {
            const list = (this.client.call('hello', {}, timeoutMs) as Promise<{ features?: unknown }>).then(
                r => (Array.isArray(r?.features) ? r.features.filter((f): f is string => typeof f === 'string') : []),
                () => []
            );
            this.features = { at: Date.now(), list };
        }
        return (await this.features.list).includes(name);
    }

    constructor(
        readonly client: HerdrCoreClient,
        private readonly options: CoreSourceOptions = {}
    ) {
        this.home = options.home ?? os.homedir();
        this.appSocket = options.appSocket ?? path.join(process.env.HERDR_APP_HOME || path.join(this.home, '.config', 'herdr-app'), 'herdr-app.sock');
        // On Windows no pgrep or ps sees a Codex: it is the process under a
        // terminal's shell in the last process list (Discord: lwaay).
        this.codex = options.codex ?? new CodexSessionFinder(this.home, undefined, this.shellHidesChildren ? () => this.codexUnderShells() : undefined);
    }

    /** Whether `agent.start` here gave an agent this name. */
    hasAgent(name: string): boolean {
        return this.started.has(name);
    }

    async snapshot(): Promise<ReturnType<typeof coreSnapshot> & { version: string }> {
        const [list, doc, seen] = await Promise.all([
            this.client.call('terminal.list', {}, 5_000) as Promise<{ terminals?: CoreTerminal[] }>,
            this.layout().catch(() => null),
            this.seen(),
        ]);
        const terminals = list?.terminals ?? [];
        this.lastTerminals = new Map(terminals.map(t => [t.address, t.foreground?.pid ?? t.pid ?? 0]));
        this.localTerminals = terminals.filter(t => (t.state === 'live' || t.state === undefined) && !machineOf(t.address));
        this.notePermissionModes(terminals);
        await this.lookAtMachines(terminals);
        await this.noteWslMachines(terminals);
        this.noticeTitles(terminals);
        this.dropLeftStatus(terminals);
        this.findSessions(terminals);
        this.inferStatus(terminals);
        const addresses = new Set(terminals.map(t => t.address));
        for (const a of this.claudeTitles.keys()) if (!addresses.has(a)) this.claudeTitles.delete(a);
        return {
            version: 'herdr-core',
            ...coreSnapshot(
                terminals,
                doc?.value ?? null,
                (t, agent) => this.sessionOf(t, agent),
                this.home,
                new Set(terminals.filter(t => seen.terminals.has(t.address) && (t.status_ms ?? 0) <= seen.at).map(t => t.address)),
                t => this.agentOf(t),
                this.wslNames
            ),
        };
    }

    /** Records the permission mode of a freshly started agent before terminal.list catches up. */
    setStartedPermissionMode(address: string, mode: string | undefined): void {
        const parsed = parseObservedPermissionMode(mode);
        if (!address || !parsed) return;
        this.startedPerms.set(address, { mode: parsed, at: Date.now() });
    }

    /** Returns Claude Code's settings.json permissions.defaultMode for cwd (5s cache). */
    claudeSettingsPerm(cwd: string, now = Date.now()): HerdrObservedPermissionMode | undefined {
        const key = cwd || '';
        const cached = this.claudeSetPerms.get(key);
        if (cached && now - cached.at < 5_000) return cached.mode;
        const configDir = !this.options.home && process.env.CLAUDE_CONFIG_DIR ? process.env.CLAUDE_CONFIG_DIR : path.join(this.home, '.claude');
        const managed = this.options.home ? null : undefined;
        const mode = claudeSettingsPermissionMode(configDir, key || null, managed);
        this.claudeSetPerms.set(key, { mode, at: now });
        return mode;
    }

    /** Observed permission_mode ('ask' | 'auto' | 'bypass') for a core pane id or terminal address. */
    permissionMode(paneId: string): HerdrObservedPermissionMode | undefined {
        const addr = fromCoreId(paneId);
        if (!addr) return undefined;
        const observed = this.panePerms.get(addr);
        if (observed) return observed;
        const started = this.startedPerms.get(addr);
        if (started && Date.now() - started.at < 30_000) return started.mode;
        return undefined;
    }

    private notePermissionModes(terminals: CoreTerminal[]): void {
        const perms = new Map<string, HerdrObservedPermissionMode>();
        const now = Date.now();
        for (const t of terminals) {
            if (!(t.state === 'live' || t.state === undefined)) continue;
            const agent = this.agentOf(t);
            if (!supportsPermissionMode(agent)) continue;
            const labelPerm = parsePermissionMode(t.labels?.[PI_PERMISSION_LABEL]);
            if (labelPerm) {
                perms.set(t.address, labelPerm);
                continue;
            }
            let argv: string[] | undefined;
            if (this.shellHidesChildren && isShell(t)) {
                const under = this.agentUnderShell(t);
                if (under?.argv?.length) argv = under.argv;
            }
            if (!argv?.length && t.foreground?.argv?.length) argv = t.foreground.argv;
            if (!argv?.length && t.argv?.length) argv = t.argv;
            if (agent === 'pi') {
                if (!machineOf(t.address)) {
                    const localPerm = readPiPermissionMode(t.address, this.home);
                    if (localPerm) {
                        perms.set(t.address, localPerm);
                        continue;
                    }
                }
                const args = argv?.length && !argv[0].startsWith('-') ? argv.slice(1) : (argv ?? []);
                if (hasExplicitPermissionFlag('pi', args)) {
                    const mode = permissionModeFromArgs('pi', args);
                    if (mode) perms.set(t.address, mode);
                }
                continue;
            }
            if (argv?.length) {
                let mode = permissionModeFromArgv(agent, argv);
                if (agent === 'claude' && !machineOf(t.address)) {
                    const args = !argv[0].startsWith('-') ? argv.slice(1) : argv;
                    if (!hasExplicitPermissionFlag('claude', args)) {
                        const sm = this.claudeSettingsPerm(t.foreground?.cwd || t.cwd || '', now);
                        if (sm) mode = sm;
                    }
                }
                if (mode) perms.set(t.address, mode);
            }
        }
        this.panePerms = perms;
        for (const [addr, sp] of this.startedPerms) {
            if (perms.has(addr) || now - sp.at >= 30_000) this.startedPerms.delete(addr);
        }
    }

    private wslNames = new Set<string>();

    /** Whether hc's machine `name` is a WSL distro: this computer's own. */
    isWslMachine(name: string): boolean {
        return this.wslNames.has(name);
    }
    private machinesListed = { at: 0, names: new Set<string>() };

    /**
     * Learns which of the terminals' machines are WSL distros, from
     * machine.list: again when one it hasn't listed shows up, at most once
     * every 30 seconds.
     */
    private async noteWslMachines(terminals: CoreTerminal[]): Promise<void> {
        const names = new Set(terminals.map(t => machineOf(t.address)).filter((n): n is string => !!n));
        const listed = this.machinesListed;
        if (![...names].some(n => !listed.names.has(n)) || Date.now() - listed.at < 30_000) return;
        listed.at = Date.now();
        const got = (await this.client.call('machine.list', {}, 5_000).catch(() => null)) as { machines?: { name: string; target?: string }[] } | null;
        if (!got?.machines) return;
        this.machinesListed = { at: listed.at, names: new Set(got.machines.map(m => m.name)) };
        this.wslNames = new Set(got.machines.filter(m => /^wsl\.exe -d /.test(m.target ?? '')).map(m => m.name));
    }

    /**
     * The terminals Herdr.app's window has shown since their status last
     * changed. A note older than the change is the app's from before it (say
     * the app was closed meanwhile) and doesn't count.
     */
    private async seen(): Promise<{ at: number; terminals: Set<string> }> {
        try {
            const file = path.join(path.dirname(this.appSocket), 'view.json');
            const [stat, text] = await Promise.all([fs.promises.stat(file), fs.promises.readFile(file, 'utf8')]);
            return { at: stat.mtimeMs, terminals: seenTerminals(JSON.parse(text)) };
        } catch {
            return { at: 0, terminals: new Set() };
        }
    }

    // MARK: Other machines

    /** Runs a shell line on another machine through hc. */
    private readonly execOn: MachineExec = async (machine, line, timeoutS) => {
        if (this.options.machineExec) return this.options.machineExec(machine, line, timeoutS);
        const r = (await this.client.call('machine.exec', { on: machine, line, timeout: timeoutS }, (timeoutS + 5) * 1000)) as {
            code?: number | null;
            stdout?: string;
        };
        return { code: r?.code ?? null, stdout: Buffer.from(r?.stdout ?? '', 'base64') };
    };

    /** Runs a shell line on another machine through hc (a project's logo is read there this way). */
    get machineExec(): MachineExec {
        return this.execOn;
    }

    private machine(name: string): RemoteMachine {
        let m = this.machines.get(name);
        if (!m) {
            m = new RemoteMachine(name, this.execOn, this.options.mirrorDir ?? path.join(os.tmpdir(), 'alma-herdr-machines'));
            this.machines.set(name, m);
        }
        return m;
    }

    /**
     * Looks again at each machine with a Codex, Claude, pi, omp or agy terminal (see
     * core-machine.ts). A slow machine doesn't hold the snapshot: its look
     * lands in a later one.
     */
    private async lookAtMachines(terminals: CoreTerminal[]): Promise<void> {
        const wanted = new Map<string, { claude: number[]; pi: number[]; agy: boolean; grok: boolean }>();
        for (const t of terminals) {
            const name = machineOf(t.address);
            if (!name || !(t.state === 'live' || t.state === undefined)) continue;
            const agent = coreAgentOf(t);
            if (agent !== 'codex' && agent !== 'claude' && agent !== 'agy' && agent !== 'grok' && !isPiAgent(agent)) continue;
            const pids = wanted.get(name) ?? { claude: [], pi: [], agy: false, grok: false };
            if (agent === 'agy') pids.agy = true;
            if (agent === 'grok') pids.grok = true;
            if (agent === 'claude') pids.claude.push(...[t.foreground?.pid, t.pid].filter((p): p is number => !!p));
            else if (isPiAgent(agent)) pids.pi.push(...[t.foreground?.pid ?? t.pid].filter((p): p is number => !!p));
            wanted.set(name, pids);
        }
        for (const name of this.machines.keys()) if (!wanted.has(name) && !terminals.some(t => machineOf(t.address) === name)) this.machines.delete(name);
        if (!wanted.size) return;
        const looks = [...wanted].map(([name, pids]) => this.machine(name).refresh(pids.claude, pids.pi, pids.agy, pids.grok));
        await Promise.race([Promise.all(looks), sleep(1_500)]);
    }

    /**
     * Where Alma can read the transcript of an agent on another machine: its
     * copy here, brought up to date. `unavailable` when hc can't read that
     * machine (one on Windows, or an hc without `machine.exec`).
     */
    async remoteTranscript(
        address: string,
        agent: string,
        sessionId: string
    ): Promise<{ file: string; home: string | null } | { error: 'transcript_not_found' | 'remote_unavailable' }> {
        const name = machineOf(address);
        if (!name) return { error: 'transcript_not_found' };
        const m = this.machine(name);
        if (m.unreadable) return { error: 'remote_unavailable' };
        const pid = this.lastTerminals.get(address);
        const claudeDir = agent === 'claude' && pid ? m.claudeSession(pid)?.dir : null;
        try {
            const file = await m.mirror(agent, sessionId, claudeDir);
            return file ? { file, home: m.home } : { error: 'transcript_not_found' };
        } catch {
            return { error: 'remote_unavailable' };
        }
    }

    /** Why a Codex terminal has no thread named yet, from the last look (see CodexSessionFinder.explain). */
    explainCodex(address: string): CodexSessionMiss | null {
        const name = machineOf(address);
        const miss = name ? (this.machines.get(name)?.codex.explain(address) ?? null) : (this.codex.explain?.(address) ?? null);
        // The other terminals by the ids the apps know them by.
        return miss?.rivals ? { ...miss, rivals: miss.rivals.map(coreId) } : miss;
    }

    /**
     * Clears a Codex terminal's session label and records that it left `sessionId`
     * (e.g. after `/new` or `/clear`) so the next rollout is bound immediately
     * without re-attaching to the old session (Discord: xy).
     */
    clearCodexSession(address: string, sessionId: string): void {
        if (!address) return;
        const name = machineOf(address);
        if (name) {
            this.machines.get(name)?.codex.noteLeft(address, sessionId);
        } else {
            this.codex.noteLeft?.(address, sessionId);
        }
        this.client.call('terminal.label', { terminal: address, labels: { [SESSION_LABEL]: '', [FOUND_BY_LABEL]: '' } }, 2_000).catch(() => {});
    }

    /** Whether a Codex terminal explicitly left `sessionId` (e.g. via `/new` or `/clear`). */
    codexLeftSession(address: string, sessionId: string): boolean {
        if (!address) return false;
        const name = machineOf(address);
        return name ? (this.machines.get(name)?.codex.leftSession(address, sessionId) ?? false) : (this.codex.leftSession?.(address, sessionId) ?? false);
    }

    /** Whether hc could not read the machine a terminal is on, at the last look; null for this machine's own. */
    machineUnreadable(address: string): boolean | null {
        const name = machineOf(address);
        return name ? (this.machines.get(name)?.unreadable ?? false) : null;
    }

    /** The Grok Build session matching a remote terminal's cwd from the last look on its machine. */
    remoteGrokSession(address: string, cwd: string, since: number): string | null {
        const name = machineOf(address);
        if (!name || !cwd) return null;
        return this.machines.get(name)?.grokSession(cwd, since) ?? null;
    }

    // MARK: Sessions

    /** The agent session in a terminal: Claude Code says so by pid; others were found and labelled. */
    sessionOf(t: CoreTerminal, agent: string | null): AgentSession | null {
        const machine = machineOf(t.address);
        if (agent === 'claude' && machine) {
            // Its session file is on its own machine, and its pid that machine's.
            const s = this.machines.get(machine)?.claudeSession(t.foreground?.pid ?? t.pid ?? 0);
            return s ? { agent: 'claude', kind: 'id', value: s.id } : null;
        }
        if (agent === 'agy' && machine) {
            // The lock its process holds on its own machine; else what herdr's hook said.
            const id = this.machines.get(machine)?.agySession(t.address);
            if (id) return { agent: 'agy', kind: 'id', value: id };
        }
        if (isPiAgent(agent) && machine) {
            // The session the remote pi/omp TUI extension wrote for its pid.
            const pid = t.foreground?.pid ?? t.pid ?? 0;
            const localId = t.address.slice(machine.length + 1);
            const id = this.machines.get(machine)?.piSession(pid, localId);
            if (id) return { agent: 'pi', kind: 'id', value: id };
        }
        if (isPiAgent(agent) && !machine) {
            // The session alma-live.ts wrote for this foreground pi/omp pid.
            const ext = this.piPidSession(t, this.piPidOf(t, agent));
            if (ext) return { agent: 'pi', kind: 'id', value: ext.sessionId };
        }
        if (agent === 'claude') {
            const file = this.claudeSession(t.foreground?.pid ?? t.pid ?? 0);
            const named = file ? this.claudeShown(t.address, file) : this.claudeFound.get(t.address);
            const went = this.claudeWritten.get(t.address);
            const id = went && went.from === named ? went.id : named;
            return id ? { agent: 'claude', kind: 'id', value: id } : null;
        }
        const label = t.labels?.[SESSION_LABEL];
        const m = label?.match(/^([a-z-]+):(id|path):(.+)$/);
        if (!m || m[1] !== agent) return null;
        // An omp (oh-my-pi) session is a pi session file: the chat reads it
        // as pi's, and phones that open pi's chats open it without an update.
        return { agent: m[1] === 'omp' ? 'pi' : m[1], kind: m[2], value: m[3] };
    }

    private piPidOf(t: CoreTerminal, agent: string | null): number | null {
        const under = isPiAgent(agent) && this.shellHidesChildren && isShell(t) ? this.agentUnderShell(t) : null;
        return under?.pid ?? t.foreground?.pid ?? null;
    }

    private piPidSession(t: CoreTerminal, pid: number | null): PiPidSession | null {
        if (!pid || machineOf(t.address)) return null;
        if (!this.piPruned) {
            this.piPruned = true;
            pruneDeadPiSessions(this.home);
        }
        return readPiPidSession(pid, {
            home: this.home,
            terminalId: t.address,
            startedAt: this.piStarts.get(pid) ?? this.processes.get(pid)?.start ?? null,
        });
    }

    /** Authoritative session id for a pi/omp terminal when alma-live.ts reported it for the current foreground pid. */
    private piExtSession(t: CoreTerminal, agent: string | null, pid: number | null): string | null {
        if (!isPiAgent(agent) || !pid) return null;
        const machine = machineOf(t.address);
        if (machine) {
            const fromFile = this.machines.get(machine)?.piSession(pid, t.address.slice(machine.length + 1));
            if (fromFile) return fromFile;
        } else {
            const fromFile = this.piPidSession(t, pid);
            if (fromFile) return fromFile.sessionId;
        }
        if (t.labels?.[FOUND_BY_LABEL] === piExtLabel(pid)) {
            const m = /^(pi|omp):id:(.+)$/.exec(t.labels?.[SESSION_LABEL] ?? '');
            if (m && m[1] === agent) return m[2];
        }
        return null;
    }

    /**
     * The folders Claude Code keeps its state in: CLAUDE_CONFIG_DIR, ~/.claude,
     * and those of the Claude processes running now, for a Claude started with
     * its own CLAUDE_CONFIG_DIR or HOME (Discord: Margma).
     */
    private claudeDirs(): string[] {
        const extra = this.options.claudeConfigDirs ? this.options.claudeConfigDirs() : this.processClaudeDirs;
        return [...new Set([process.env.CLAUDE_CONFIG_DIR, path.join(this.home, '.claude'), ...extra].filter((d): d is string => !!d))];
    }

    /**
     * The session on a Claude's screen. Once it has parked its talk (after
     * /fork or its agents view; Discord: oreoft) that is a job's, named on the
     * composer border, which is read off the screen in the background.
     */
    private claudeShown(address: string, file: ClaudeFileSession): string {
        if (!file.parkedJobId) {
            this.claudeTitles.delete(address);
            return file.id;
        }
        const now = Date.now();
        const seen = this.claudeTitles.get(address);
        if (!seen || seen.at < now - 2_000) {
            this.claudeTitles.set(address, { at: now, title: seen?.title ?? null });
            (this.client.call('terminal.read', { terminal: address, lines: 0 }, 3_000) as Promise<{ text?: string }>).then(
                r => this.claudeTitles.set(address, { at: Date.now(), title: claudeBorderTitle(r?.text ?? '') }),
                () => {}
            );
        }
        let list = this.claudeJobLists.get(file.dir);
        if (!list || list.at < now - 2_000) {
            list = { at: now, jobs: claudeJobs(file.dir) };
            this.claudeJobLists.set(file.dir, list);
        }
        return claudeShownSession(
            { sessionId: file.id, cwd: file.cwd, parkedJobId: file.parkedJobId },
            list.jobs,
            this.claudeTitles.get(address)?.title ?? null,
            id => !!findClaudeTranscript(id, file.cwd ?? undefined, this.home, [file.dir])
        );
    }

    /** Claude Code writes `<config>/sessions/<pid>.json` with the session it is in now. */
    private claudeSession(pid: number): ClaudeFileSession | null {
        if (!pid) return null;
        for (const dir of this.claudeDirs()) {
            const file = path.join(dir, 'sessions', `${pid}.json`);
            try {
                const mtime = fs.statSync(file).mtimeMs;
                const cached = this.claudeFiles.get(file);
                if (cached?.mtime === mtime) {
                    if (cached.session) return cached.session;
                    continue;
                }
                const j = (parseClaudeSessionFile(fs.readFileSync(file, 'utf8')) ?? {}) as {
                    sessionId?: unknown;
                    cwd?: unknown;
                    parkedJobId?: unknown;
                    status?: unknown;
                    statusUpdatedAt?: unknown;
                };
                const id = typeof j.sessionId === 'string' && /^[\w-]{8,}$/.test(j.sessionId) ? j.sessionId : null;
                const parked = typeof j.parkedJobId === 'string' && /^[\w-]{4,}$/.test(j.parkedJobId) ? j.parkedJobId : null;
                const session = id
                    ? {
                          id,
                          cwd: typeof j.cwd === 'string' ? j.cwd : null,
                          parkedJobId: parked,
                          dir,
                          status: typeof j.status === 'string' ? j.status : null,
                          statusAt: typeof j.statusUpdatedAt === 'number' ? j.statusUpdatedAt : null,
                      }
                    : null;
                this.claudeFiles.set(file, { mtime, session });
                if (session) return session;
            } catch {
                /* none here, or being rewritten */
            }
        }
        return null;
    }

    /** The live Claude processes that wrote a session file, by pid. */
    private liveClaudes(): Map<number, { id: string; cwd: string | null }> {
        const out = new Map<number, { id: string; cwd: string | null }>();
        for (const dir of this.claudeDirs()) {
            let names: string[];
            try {
                names = fs.readdirSync(path.join(dir, 'sessions')).filter(n => /^\d+\.json$/.test(n));
            } catch {
                continue;
            }
            for (const name of names) {
                const pid = Number(name.slice(0, -5));
                if (out.has(pid) || !pidAlive(pid)) continue;
                const s = this.claudeSession(pid);
                if (s) out.set(pid, s);
            }
        }
        return out;
    }

    /**
     * The agent in a terminal: what it reports or runs, else Claude when a
     * Claude runs under a program hc doesn't know (a wrapper of one's own).
     */
    /**
     * Whether `t` runs Grok Build on this Windows machine's console, which
     * reads keys rather than bytes: a paste's line breaks reach it as Enter
     * (submit.ts consoleLines). WSL's and other machines' are terminals.
     */
    private readsKeys(t: CoreTerminal): boolean {
        return this.shellHidesChildren && !machineOf(t.address) && this.agentOf(t) === 'grok';
    }

    agentOf(t: CoreTerminal): string | null {
        const known = coreAgentOf(t);
        // Another machine's pids are not in this one's process list.
        if (known || !t.foreground?.pid || machineOf(t.address)) return known;
        if (isShell(t)) return this.shellHidesChildren ? (this.agentUnderShell(t)?.agent ?? null) : null;
        return this.claudesUnder(t).length ? 'claude' : null;
    }

    /**
     * The processes in each of this machine's terminals running `agent`, by
     * pane (`hc:<address>`): the terminal's foreground program and all under
     * it, from the last process list, with when each started (0 if unknown).
     */
    agentProcesses(agent: string): Map<string, { pid: number; start: number }[]> {
        const out = new Map<string, { pid: number; start: number }[]>();
        for (const t of this.localTerminals) {
            const root = t.foreground?.pid ?? t.pid;
            if (!root || this.agentOf(t) !== agent) continue;
            const procs = [{ pid: root, start: this.processes.get(root)?.start ?? 0 }];
            let level = this.children.get(root) ?? [];
            for (let depth = 0; level.length && depth < 32; depth++) {
                const next: number[] = [];
                for (const pid of level) {
                    procs.push({ pid, start: this.processes.get(pid)?.start ?? 0 });
                    next.push(...(this.children.get(pid) ?? []));
                }
                level = next;
            }
            out.set(coreId(t.address), procs);
        }
        return out;
    }

    /**
     * hc on Windows names the shell as a terminal's foreground program
     * whatever runs in it (no process groups there), so an agent is a
     * process under the shell. Elsewhere a shell in the foreground is idle.
     */
    private get shellHidesChildren(): boolean {
        return (this.options.platform ?? process.platform) === 'win32';
    }

    /** The agent nearest below a terminal's shell, from the last process list. */
    private agentUnderShell(t: CoreTerminal): { agent: string; pid: number; command: string; argv: string[] } | null {
        const root = t.foreground?.pid ?? t.pid;
        if (!root) return null;
        let level = this.children.get(root) ?? [];
        for (let depth = 0; level.length && depth < 32; depth++) {
            const next: number[] = [];
            for (const pid of level) {
                const proc = this.processes.get(pid);
                if (!proc) continue;
                const argv = proc.argv ?? proc.command.trim().split(/\s+/);
                const agent = isClaudeCommand(proc.command, proc.argv) ? 'claude' : coreAgentOf({ address: '', foreground: { pid, argv } } as CoreTerminal);
                if (agent) return { agent, pid, command: proc.command, argv };
                next.push(...(this.children.get(pid) ?? []));
            }
            level = next;
        }
        return null;
    }

    /**
     * Each local terminal's Codex under its shell, for the Codex finder where
     * the shell hides it (Windows): the pane it runs in, when it started, and
     * the thread `codex resume <id>` opened.
     */
    private codexUnderShells(): CodexProcess[] {
        const out: CodexProcess[] = [];
        for (const t of this.localTerminals) {
            if (!isShell(t)) continue;
            const under = this.agentUnderShell(t);
            if (under?.agent !== 'codex') continue;
            const words = under.argv.map(a => a.toLowerCase());
            if (words.includes('app-server')) continue;
            const started = this.processes.get(under.pid)?.start ?? 0;
            const at = words.indexOf('resume');
            const next = at >= 0 ? under.argv[at + 1] : undefined;
            if (next && /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(next)) out.push({ paneId: t.address, started, resume: next });
            else out.push(at >= 0 ? { paneId: t.address, started, resumed: true } : { paneId: t.address, started });
        }
        return out;
    }

    /** The Claude processes under a terminal's foreground program, nearest first, from the last `ps`. */
    private claudesUnder(t: CoreTerminal): { pid: number; depth: number; start: number; command: string }[] {
        const root = t.foreground?.pid ?? t.pid;
        if (!root) return [];
        const out: { pid: number; depth: number; start: number; command: string }[] = [];
        let level = [root];
        for (let depth = 0; level.length && depth < 32; depth++) {
            const next: number[] = [];
            for (const pid of level) {
                const proc = this.processes.get(pid);
                if (proc && isClaudeCommand(proc.command, proc.argv)) out.push({ pid, depth, start: proc.start, command: proc.command });
                next.push(...(this.children.get(pid) ?? []));
            }
            level = next;
        }
        return out;
    }

    /**
     * Claude terminals whose foreground pid has no session file. hc can name
     * a process other than claude: a wrapper or launcher that runs it as a
     * child (happy, ccr, npx, a script…), or on Windows the shell around
     * claude.exe (Discord: Laute); or Claude keeps its files somewhere else.
     * In order, their session is:
     *  - the live Claude's with a session file that runs under the
     *    terminal's processes, the one nearest the top;
     *  - the one a Claude under them was started in (`--session-id`, or
     *    `--resume` while that transcript is still being written);
     *  - for a Claude under them that writes no session file (happy runs
     *    Claude with `-p` when driven from the phone), the newest transcript
     *    in its folder written since it started that no one else has;
     *  - the live Claude's in the same folder that no other terminal has,
     *    when exactly one fits (where ps can't say who started whom);
     *  - the last one found, while the same wrapper still runs (happy may
     *    have no Claude running between turns).
     */
    private findClaudeSessions(terminals: CoreTerminal[]): void {
        this.claudeFound.clear();
        const liveTerminals = terminals.filter(t => (t.state === 'live' || t.state === undefined) && !machineOf(t.address));
        const unknown = liveTerminals.some(t => !coreAgentOf(t) && t.foreground?.pid && (!isShell(t) || this.shellHidesChildren));
        const claudes = liveTerminals.filter(t => this.agentOf(t) === 'claude');
        const missing = claudes.filter(t => !this.claudeSession(t.foreground?.pid ?? t.pid ?? 0));
        for (const address of this.lastFound.keys()) if (!missing.some(t => t.address === address)) this.lastFound.delete(address);
        if (missing.length || unknown) {
            let idle = false;
            if (this.shellHidesChildren && missing.length === 0 && this.processes.size > 0) {
                const key = this.bareIdleShellKey(liveTerminals);
                if (key !== null) {
                    idle = key === this.lastIdleShells;
                    this.lastIdleShells = key;
                } else {
                    this.lastIdleShells = '';
                }
            } else {
                this.lastIdleShells = '';
            }
            this.refreshProcesses(false, idle);
        } else {
            this.lastIdleShells = '';
        }
        if (missing.length === 0) return;
        const direct = new Set(claudes.map(t => this.claudeSession(t.foreground?.pid ?? t.pid ?? 0)?.id).filter(Boolean));
        const liveFiles = this.liveClaudes();
        const live = [...liveFiles].filter(([, s]) => !direct.has(s.id));
        const taken = new Set<string>();
        const found = (t: CoreTerminal, id: string) => {
            this.claudeFound.set(t.address, id);
            taken.add(id);
        };

        // Under the terminal's processes: certain, where ps can say.
        for (const t of missing) {
            const roots = [t.foreground?.pid, t.pid].filter((p): p is number => !!p);
            let best: { id: string; depth: number } | null = null;
            for (const [pid, s] of live) {
                const depth = this.depthUnder(pid, roots);
                if (depth !== null && (!best || depth < best.depth)) best = { id: s.id, depth };
            }
            if (best && !taken.has(best.id)) found(t, best.id);
        }

        // A Claude under the terminal that wrote no session file.
        const owned = new Set([...direct, ...[...liveFiles.values()].map(s => s.id)]);
        for (const t of missing) {
            if (this.claudeFound.has(t.address)) continue;
            const cwd = t.foreground?.cwd || t.cwd;
            for (const c of this.claudesUnder(t)) {
                const named = claudeArg(c.command, '--session-id');
                if (named && !taken.has(named)) {
                    found(t, named);
                    break;
                }
                if (!cwd || !c.start) continue;
                const recent = this.claudeTranscriptsSince(cwd, c.start - 2_000).filter(f => !taken.has(f.id) && !owned.has(f.id));
                const resumed = claudeArg(c.command, '--resume');
                const peerInCwd = liveTerminals.some(
                    o =>
                        o.address !== t.address &&
                        samePath(o.foreground?.cwd || o.cwd || '') === samePath(cwd) &&
                        (o.parent === t.address ||
                            (this.agentOf(o) === 'claude' && !this.claudeSession(o.foreground?.pid ?? o.pid ?? 0) && !this.claudeFound.has(o.address)))
                );
                const pick = recent.find(f => f.id === resumed) ?? (recent.length === 1 && !peerInCwd ? recent[0] : undefined);
                if (pick) {
                    found(t, pick.id);
                    break;
                }
            }
        }

        // By folder: a guess, so only where it can't be anyone else's.
        const rest = missing.filter(t => !this.claudeFound.has(t.address));
        const free = live.filter(([, s]) => !taken.has(s.id) && s.cwd).map(([, s]) => ({ id: s.id, cwd: samePath(s.cwd!) }));
        const fits = new Map(rest.map(t => [t.address, free.filter(s => s.cwd === samePath(t.foreground?.cwd || t.cwd || ''))] as const));
        for (const [address, list] of fits) {
            if (list.length !== 1) continue;
            const id = list[0].id;
            if ([...fits].some(([other, l]) => other !== address && l.some(s => s.id === id))) continue;
            this.claudeFound.set(address, id);
            taken.add(id);
        }

        for (const t of missing) {
            const fg = t.foreground?.pid ?? 0;
            let id = this.claudeFound.get(t.address);
            if (!id) {
                // Kept on the terminal too, so an Alma restarted (an update)
                // while the same Claude runs knows it: what found it may be
                // gone by then, and the chat said Alma couldn't tell which
                // session the pane is in (Discord: tangcuyu).
                const last = this.lastFound.get(t.address) ?? labelledClaude(t);
                if (last && fg && last.fg === fg && !taken.has(last.id)) {
                    found(t, last.id);
                    id = last.id;
                }
            }
            if (!id) continue;
            this.lastFound.set(t.address, { fg, id });
            const value = `claude:id:${id}`;
            if (!fg || (t.labels?.[SESSION_LABEL] === value && t.labels?.[CLAUDE_FG_LABEL] === String(fg))) continue;
            const labels = { [SESSION_LABEL]: value, [CLAUDE_FG_LABEL]: String(fg) };
            t.labels = { ...t.labels, ...labels };
            this.client.call('terminal.label', { terminal: t.address, labels }, 2_000).catch(() => {});
        }
    }

    /**
     * A Claude whose session has no transcript while it writes another: the
     * chat stayed on "no conversation yet" with the agent at work, after
     * Claude was started by hand and a session picked in it (`--resume`'s
     * list, or /resume) where what named the pane's session kept the new,
     * empty one (Discord: tangcuyu). Where exactly one transcript in its
     * folder has been written since that Claude started, and no other live
     * Claude or terminal has it, that is the session it went on in.
     */
    private followWritten(terminals: CoreTerminal[]): void {
        const now = Date.now();
        const claudes = terminals.filter(t => (t.state === 'live' || t.state === undefined) && !machineOf(t.address) && this.agentOf(t) === 'claude');
        const named = new Map<string, string>();
        for (const t of claudes) {
            const file = this.claudeSession(t.foreground?.pid ?? t.pid ?? 0);
            const id = file ? this.claudeShown(t.address, file) : this.claudeFound.get(t.address);
            if (id) named.set(t.address, id);
        }
        for (const address of this.claudeWritten.keys()) if (!named.has(address)) this.claudeWritten.delete(address);
        for (const [id, c] of this.claudeHasTranscript) if (!c.has && c.at < now - 5_000) this.claudeHasTranscript.delete(id);
        const unwritten = claudes.filter(t => {
            const id = named.get(t.address);
            return !!id && !this.hasClaudeTranscript(id, t.foreground?.cwd || t.cwd || undefined, now);
        });
        for (const address of this.claudeWritten.keys()) if (!unwritten.some(t => t.address === address)) this.claudeWritten.delete(address);
        if (!unwritten.length) return;
        void this.refreshProcesses();
        if (!this.processes.size) return;
        const held = new Set([...named.values(), ...[...this.liveClaudes().values()].map(s => s.id)]);
        for (const t of unwritten) {
            const id = named.get(t.address)!;
            const cwd = t.foreground?.cwd || t.cwd;
            const start = this.claudesUnder(t).reduce<number | null>((a, c) => (c.start && (a === null || c.start > a) ? c.start : a), null);
            if (!cwd || start === null) continue;
            // Not one it left: after a /clear the session file names the new
            // session, written after the talk before it.
            const from = Math.max(start, this.claudeSessionWrittenAt(t.foreground?.pid ?? t.pid ?? 0) ?? 0);
            const hasPeerInCwd = terminals.some(o => {
                if (o.address === t.address || machineOf(o.address)) return false;
                if (samePath(o.foreground?.cwd || o.cwd || '') !== samePath(cwd)) return false;
                const isLive = o.state === 'live' || o.state === undefined;
                if (o.parent === t.address) return isLive || !o.created_ms || o.created_ms >= from - 2_000;
                return isLive && this.agentOf(o) === 'claude' && !named.has(o.address);
            });
            if (hasPeerInCwd) {
                this.claudeWritten.delete(t.address);
                continue;
            }
            const since = this.claudeTranscriptsSince(cwd, from - 2_000).filter(
                f => f.id !== id && !held.has(f.id) && ![...this.claudeWritten].some(([a, w]) => a !== t.address && w.id === f.id)
            );
            if (since.length === 1) this.claudeWritten.set(t.address, { from: id, id: since[0].id });
            else this.claudeWritten.delete(t.address);
        }
    }

    /** When a Claude last wrote its session file, as read; null where it has none. */
    private claudeSessionWrittenAt(pid: number): number | null {
        if (!pid) return null;
        for (const dir of this.claudeDirs()) {
            const c = this.claudeFiles.get(path.join(dir, 'sessions', `${pid}.json`));
            if (c?.session) return c.mtime;
        }
        return null;
    }

    private hasClaudeTranscript(id: string, cwd: string | undefined, now: number): boolean {
        const c = this.claudeHasTranscript.get(id);
        if (c && (c.has || c.at > now - 5_000)) return c.has;
        const has = !!findClaudeTranscript(id, cwd, this.home, this.claudeDirs());
        this.claudeHasTranscript.set(id, { at: now, has });
        if (this.claudeHasTranscript.size > 500) this.claudeHasTranscript.clear();
        return has;
    }

    /** Claude transcripts of a folder written to since `since`, newest first. */
    private claudeTranscriptsSince(cwd: string, since: number): { id: string; mtime: number }[] {
        const out: { id: string; mtime: number }[] = [];
        for (const dir of this.claudeDirs()) {
            const folder = path.join(dir, 'projects', cwd.replace(/[^A-Za-z0-9]/g, '-'));
            let names: string[];
            try {
                names = fs.readdirSync(folder).filter(n => n.endsWith('.jsonl'));
            } catch {
                continue;
            }
            for (const name of names) {
                const id = name.slice(0, -6);
                if (!/^[\w-]{8,}$/.test(id)) continue;
                try {
                    const mtime = fs.statSync(path.join(folder, name)).mtimeMs;
                    if (mtime >= since) out.push({ id, mtime });
                } catch {
                    /* gone */
                }
            }
        }
        return out.sort((a, b) => b.mtime - a.mtime);
    }

    /** How many generations below one of `roots` process `pid` is (0: it is one); null when it isn't below any. */
    private depthUnder(pid: number, roots: number[]): number | null {
        let at: number | undefined = pid;
        for (let depth = 0; at && depth < 32; depth++) {
            if (roots.includes(at)) return depth;
            at = this.processes.get(at)?.ppid;
        }
        return null;
    }

    /**
     * Stable fingerprint when every live local terminal is an idle bare
     * Windows shell (no status and no agent detected under it in the last
     * process snapshot).
     */
    private bareIdleShellKey(liveTerminals: CoreTerminal[]): string | null {
        if (liveTerminals.length === 0) return null;
        const parts: string[] = [];
        for (const t of liveTerminals) {
            if (!isShell(t) || coreAgentOf(t) || this.agentUnderShell(t)) return null;
            if (t.status?.state || t.status?.app) return null;
            parts.push(`${t.address}:${t.foreground?.pid ?? t.pid ?? 0}`);
        }
        parts.sort();
        return parts.join('|');
    }

    /**
     * Who started whom, when, and with what (`ps`), and the Claude config
     * folders in use, asked for in the background and used from the next
     * snapshot on: only while some terminal's agent or Claude session is
     * unknown, at most every few seconds.
     */
    private refreshProcesses(force = false, idle = false): Promise<void> {
        const now = Date.now();
        // Windows' process list takes a PowerShell, so it is asked for less often;
        // unchanged bare idle shells back off further until a title or shell changes.
        const every = force ? 750 : idle ? 30_000 : this.shellHidesChildren ? 5_000 : 3_000;
        if (this.processesAsked > now - every) return this.processesLoading ?? Promise.resolve();
        // One list at a time: on Windows a list takes a PowerShell a second
        // or more, longer than a title's forced ask waits (750ms), so they
        // piled up while an agent's spinner turned (X: @soidasoidakenvx).
        if (this.processesInFlight) return this.processesLoading ?? Promise.resolve();
        this.processesAsked = now;
        const list = this.options.processes ?? listProcesses;
        this.processesInFlight = true;
        this.processesLoading = list()
            .then(
                procs => {
                    this.processes = procs;
                    const children = new Map<number, number[]>();
                    for (const [pid, p] of procs) children.set(p.ppid, [...(children.get(p.ppid) ?? []), pid]);
                    this.children = children;
                },
                () => {}
            )
            .finally(() => {
                this.processesInFlight = false;
            });
        if (!this.options.claudeConfigDirs && !this.shellHidesChildren && this.processDirsAsked < now - 30_000) {
            this.processDirsAsked = now;
            claudeProcessConfigDirsAsync().then(dirs => (this.processClaudeDirs = dirs));
        }
        return this.processesLoading;
    }

    /**
     * Codex and pi don't say which session they are in. Codex's rollout and
     * pi's session file name the folder and when they began, which picks the
     * terminal out; the answer is put on the terminal as a label.
     */
    private findSessions(terminals: CoreTerminal[]): void {
        this.findClaudeSessions(terminals);
        this.followWritten(terminals);
        const all = terminals.filter(t => t.state === 'live' || t.state === undefined);
        const paneOf = (t: CoreTerminal) => {
            const agent = this.agentOf(t);
            // On Windows the foreground is the shell whatever runs in it: a
            // pi's pid and command line are its own process's, under it, or
            // its start was the shell's and its `--session` went unseen.
            const under = isPiAgent(agent) && this.shellHidesChildren && isShell(t) ? this.agentUnderShell(t) : null;
            const pid = under?.pid ?? t.foreground?.pid ?? null;
            const unchecked = agent === 'codex' && t.labels?.[FOUND_BY_LABEL] !== FOUND_BY;
            const session = unchecked ? null : this.sessionOf(t, agent);
            return {
                pane_id: t.address,
                pid,
                argv: under?.argv ?? t.foreground?.argv,
                cwd: t.foreground?.cwd || t.cwd || null,
                agent,
                agent_session: session,
                agent_status: t.status?.state ?? null,
                launched: isPiAgent(agent) ? this.piLaunchedAs(t.address, pid, session?.value) : null,
                ext: this.piExtSession(t, agent, pid),
                terminal: t,
            };
        };
        // Each machine's terminals are matched with its own processes and
        // files: matched here, a remote Codex never found its thread, or
        // took one of this machine's in a folder of the same name.
        for (const id of this.piLaunched.keys()) if (!all.some(t => t.address === id)) this.piLaunched.delete(id);
        const live = all.filter(t => !machineOf(t.address));
        const localAll = terminals.filter(t => !machineOf(t.address));
        const panes = live.map(paneOf);
        // A Codex thread a terminal shows stays its own while its Codex is not
        // seen for a look, or after its terminal finishes, so a folder-mate is
        // never moved onto it.
        const held = (ts: CoreTerminal[]) =>
            new Set(
                ts
                    .filter(t => !(t.state === 'live' || t.state === undefined) || this.agentOf(t) !== 'codex')
                    .map(t => /^codex:id:(.+)$/.exec(t.labels?.[SESSION_LABEL] ?? '')?.[1])
                    .filter((id): id is string => !!id)
            );
        for (const t of terminals) {
            if (t.state === 'live' || t.state === undefined) continue;
            const m = /^(pi|omp):id:(.+)$/.exec(t.labels?.[SESSION_LABEL] ?? '');
            if (m) this.piHolders.set(`${machineOf(t.address) ?? ''}|${m[1]}:${m[2]}`, t.address);
        }
        for (const t of all) {
            const m = /^(pi|omp):id:(.+)$/.exec(t.labels?.[SESSION_LABEL] ?? '');
            if (m) this.piHolders.set(`${machineOf(t.address) ?? ''}|${m[1]}:${m[2]}`, t.address);
        }
        const heldBy = (machine: string, kind: string, id: string) => this.piHolders.get(`${machine}|${kind}:${id}`);
        const found: { address: string; value: string; by?: string }[] = this.codex
            .find(panes, undefined, undefined, held(localAll))
            .map(f => ({ address: f.paneId, value: `codex:id:${f.sessionId}`, by: FOUND_BY }));
        for (const [name, machine] of this.machines) {
            if (!machine.looked) continue;
            const mine = all.filter(t => machineOf(t.address) === name);
            const mineAll = terminals.filter(t => machineOf(t.address) === name);
            const theirs = mine.map(paneOf);
            for (const f of machine.codex.find(theirs, undefined, undefined, held(mineAll))) found.push({ address: f.paneId, value: `codex:id:${f.sessionId}`, by: FOUND_BY });
            // A pi's or omp's, from that machine's session files (and alma-live.ts when present).
            const remoteUpdated = new Set<string>();
            for (const f of machine.piFind(theirs, (kind, id) => heldBy(name, kind, id))) {
                found.push({ address: f.paneId, value: f.value, ...(f.by ? { by: f.by } : {}) });
                remoteUpdated.add(f.paneId);
            }
            for (const p of theirs) {
                if (!p.ext || !p.pid || remoteUpdated.has(p.pane_id)) continue;
                const value = `${p.agent === 'omp' ? 'omp' : 'pi'}:id:${p.ext}`;
                const by = piExtLabel(p.pid);
                if (p.terminal.labels?.[SESSION_LABEL] !== value || p.terminal.labels?.[FOUND_BY_LABEL] !== by) {
                    found.push({ address: p.pane_id, value, by });
                }
            }
        }

        const now = Date.now();
        // A pi's label is only Alma's guess unless alma-live.ts reported it for
        // the foreground pid, so unverified labels are looked at again.
        const piPanes = panes.filter(p => isPiAgent(p.agent) && p.cwd);
        if (this.piWatchFrom === null) this.piWatchFrom = now;
        for (const id of this.pi.keys()) if (!piPanes.some(p => p.pane_id === id)) this.pi.delete(id);
        for (const pid of this.piStarts.keys()) {
            if (!piPanes.some(p => p.pid === pid)) {
                this.piStarts.delete(pid);
                this.piStartsPending.delete(pid);
            }
        }
        for (const id of this.piScreens.keys()) if (!piPanes.some(p => p.pane_id === id)) this.piScreens.delete(id);
        for (const id of this.piLeft.keys()) if (!piPanes.some(p => p.pane_id === id)) this.piLeft.delete(id);
        for (const id of this.piPrev.keys()) if (!piPanes.some(p => p.pane_id === id)) this.piPrev.delete(id);
        for (const p of piPanes) {
            if (!this.pi.has(p.pane_id)) this.pi.set(p.pane_id, now);
            if (p.pid && !this.piStarts.has(p.pid)) this.askStart(p.pid);
        }
        const extByPane = new Map<string, string>();
        for (const p of piPanes) {
            if (!p.ext || !p.pid) continue;
            extByPane.set(p.pane_id, p.ext);
            const value = `${p.agent === 'omp' ? 'omp' : 'pi'}:id:${p.ext}`;
            const by = piExtLabel(p.pid);
            if (p.terminal.labels?.[SESSION_LABEL] !== value || p.terminal.labels?.[FOUND_BY_LABEL] !== by) {
                found.push({ address: p.pane_id, value, by });
            }
            this.piPrev.delete(p.pane_id);
        }
        const claimed = new Set(panes.map(p => extByPane.get(p.pane_id) ?? p.agent_session?.value).filter(Boolean));
        const startOf = (p: (typeof piPanes)[number]) => (p.pid && this.piStarts.get(p.pid)) || null;
        // Authoritative sessions known from the extension, `--session`/`--resume`, or launch.
        const authByPane = new Map<string, string>(extByPane);
        for (const p of piPanes) {
            if (authByPane.has(p.pane_id)) continue;
            const kind = p.agent === 'omp' ? 'omp' : 'pi';
            const namedId = piArgvSession(p.argv)?.id ?? piArgvResumeId(kind, p.argv) ?? p.launched;
            if (namedId) authByPane.set(p.pane_id, namedId);
        }
        // Deterministic match by initial CLI prompt when multiple children
        // start simultaneously in one folder (`hc run --bg omp/pi "<task>"`).
        const promptByPane = new Map<string, string>();
        const asksByPane = new Map<string, string>();
        for (const p of piPanes) {
            if (authByPane.has(p.pane_id)) continue;
            const ask = piArgvPrompt(p.argv) ?? piArgvPrompt(p.terminal.argv);
            if (ask) asksByPane.set(p.pane_id, ask);
        }
        const authClaimed = new Set(authByPane.values());
        for (const p of piPanes) {
            const ask = asksByPane.get(p.pane_id);
            if (!ask) continue;
            const kind = p.agent === 'omp' ? 'omp' : 'pi';
            const began = startOf(p) ?? this.pi.get(p.pane_id)!;
            const hits = piSessionsIn(this.home, p.cwd!, kind).filter(
                f =>
                    f.at >= began - 60_000 &&
                    !authClaimed.has(f.id) &&
                    samePiAsk(piFirstAsk(this.home, p.cwd!, f.id, kind), ask)
            );
            if (hits.length !== 1) continue;
            const hit = hits[0];
            const firstAsk = piFirstAsk(this.home, p.cwd!, hit.id, kind);
            const contested = piPanes.some(
                q =>
                    q.pane_id !== p.pane_id &&
                    q.cwd === p.cwd &&
                    (q.agent === 'omp' ? 'omp' : 'pi') === kind &&
                    !authByPane.has(q.pane_id) &&
                    asksByPane.has(q.pane_id) &&
                    samePiAsk(firstAsk, asksByPane.get(q.pane_id)!)
            );
            if (contested) continue;
            promptByPane.set(p.pane_id, hit.id);
            authByPane.set(p.pane_id, hit.id);
            authClaimed.add(hit.id);
            claimed.add(hit.id);
            if (p.agent_session?.value !== hit.id) {
                found.push({ address: p.pane_id, value: `${kind}:id:${hit.id}` });
            }
            this.piPrev.delete(p.pane_id);
        }
        // With two pis in a folder, a session begun as one of them started
        // is that one's: the other, seen first, took it, so one chat showed
        // the other's talk and the other's stayed empty (X: Anthony25794594).
        // When several start within PI_START_SLACK_MS of each other (e.g. a
        // main agent spawning 4 subagents together), start time alone is tied.
        const ownerOf = (cwd: string, kind: string, at: number, sessionId?: string) => {
            const cands: { pane_id: string; start: number }[] = [];
            for (const q of piPanes) {
                const start = startOf(q);
                if (q.cwd !== cwd || (q.agent === 'omp' ? 'omp' : 'pi') !== kind || start === null) continue;
                const auth = authByPane.get(q.pane_id);
                if (sessionId && auth && auth !== sessionId) continue;
                if (start - PI_START_SLACK_MS <= at && at <= start + PI_BOOT_MS) cands.push({ pane_id: q.pane_id, start });
            }
            if (cands.length === 0) return null;
            let best = cands[0];
            for (const c of cands) if (c.start > best.start) best = c;
            if (cands.some(c => c.pane_id !== best.pane_id && best.start - c.start <= PI_START_SLACK_MS)) return null;
            return best.pane_id;
        };
        // Whether pane q's pi was running when a session was begun at `at`,
        // so the session may be its `/new`: from its process's start, or a
        // minute before Alma saw one come up; one there before Alma looked,
        // its start not known, may have begun any.
        const ranAt = (q: (typeof piPanes)[number], at: number) => {
            const start = startOf(q);
            if (start !== null) return at >= start - PI_START_SLACK_MS;
            const seen = this.pi.get(q.pane_id)!;
            return seen <= this.piWatchFrom! || at >= seen - 60_000;
        };
        // Pre-pass: yield any guessed label whose session file began right as
        // another live pi pane booted (e.g. stolen during a boot tick before
        // that peer appeared or its `ps` start returned), or was matched to
        // another pane by CLI prompt, so the real owner can reclaim it now.
        const stolen = new Set<string>();
        for (const p of piPanes) {
            if (extByPane.has(p.pane_id) || promptByPane.has(p.pane_id)) continue;
            const kind = p.agent === 'omp' ? 'omp' : 'pi';
            const had = p.agent_session?.value;
            if (!had) continue;
            if (piArgvSession(p.argv) || piArgvResumeId(kind, p.argv) === had || p.launched === had) continue;
            if ([...promptByPane].some(([paneId, sid]) => paneId !== p.pane_id && sid === had)) {
                stolen.add(p.pane_id);
                continue;
            }
            const hadBegan = piSessionBeganAt(this.home, p.cwd!, had, kind);
            if (hadBegan === null) continue;
            const owner = ownerOf(p.cwd!, kind, hadBegan, had);
            if (!owner || owner === p.pane_id) continue;
            const ownerExt = extByPane.get(owner);
            if (ownerExt && ownerExt !== had) continue;
            const myStart = startOf(p);
            const iCouldOwn = myStart !== null && myStart - PI_START_SLACK_MS <= hadBegan && hadBegan <= myStart + PI_BOOT_MS;
            if (!iCouldOwn) {
                stolen.add(p.pane_id);
                claimed.delete(had);
            }
        }
        for (const p of piPanes) {
            if (extByPane.has(p.pane_id) || promptByPane.has(p.pane_id)) continue;
            const kind = p.agent === 'omp' ? 'omp' : 'pi';
            const originalHad = p.agent_session?.value;
            let had = originalHad;
            // pi names its session file for when it began, which is when its
            // process did. Lacking that, when Alma first saw it: right only
            // for a pi Alma was already watching start.
            const start = (p.pid && this.piStarts.get(p.pid)) || null;
            const began = start || this.pi.get(p.pane_id)!;
            const peers = piPanes.filter(q => q.cwd === p.cwd && (q.agent === 'omp' ? 'omp' : 'pi') === kind);
            const bootingPeer = live.some(
                t =>
                    t.address !== p.pane_id &&
                    (t.foreground?.cwd || t.cwd || null) === p.cwd &&
                    (t.parent === p.pane_id || (!isShell(t) && coreAgentOf(t) === null))
            );
            const finishedChildren = localAll.filter(
                t =>
                    t.address !== p.pane_id &&
                    !(t.state === 'live' || t.state === undefined) &&
                    t.parent === p.pane_id &&
                    (t.foreground?.cwd || t.cwd || null) === p.cwd
            );
            const alone = peers.length === 1 && !bootingPeer;
            const childSession = (at: number) =>
                finishedChildren.some(c => {
                    if (!c.created_ms) return false;
                    const end = c.status_ms && c.status_ms > c.created_ms ? c.status_ms : c.created_ms;
                    return c.created_ms - PI_START_SLACK_MS <= at && at <= end + PI_BOOT_MS;
                });
            const hasUnknownFinishedChild = finishedChildren.some(c => !c.created_ms);
            // A pi run with `--session <file>` is in that session, written yet
            // or not, until it begins a later one (`/new`), looked for below.
            // One Alma started on a session is too: its command line reads
            // plain `pi` once it is up, and a woken chat lost its talk every
            // other look, dropped as a pi run anew and found again.
            const launched = p.launched;
            const argvResume = piArgvResumeId(kind, p.argv);
            const named =
                piArgvSession(p.argv) ??
                (argvResume ? { id: argvResume, at: piSessionBeganAt(this.home, p.cwd!, argvResume, kind) ?? Infinity } : null) ??
                (launched ? { id: launched, at: piSessionBeganAt(this.home, p.cwd!, launched, kind) ?? Infinity } : null);
            if (named) {
                const value = `${kind}:id:${named.id}`;
                const hadBegan = had ? piSessionBeganAt(this.home, p.cwd!, had, kind) : null;
                claimed.add(named.id);
                if (had === named.id ? hadBegan === null : hadBegan === null || hadBegan < named.at) {
                    if (had !== named.id) found.push({ address: p.pane_id, value });
                    continue;
                }
            }
            let drop = false;
            if (stolen.has(p.pane_id)) {
                const prev = this.piPrev.get(p.pane_id);
                if (prev && prev.pid === p.pid && prev.id !== had && !claimed.has(prev.id) && piSessionBeganAt(this.home, p.cwd!, prev.id, kind) !== null) {
                    claimed.add(prev.id);
                    found.push({ address: p.pane_id, value: `${kind}:id:${prev.id}` });
                    this.piPrev.delete(p.pane_id);
                    continue;
                }
                had = undefined;
                drop = true;
            }
            // Wait for a peer pi's initial `ps` start time before speculating
            // in a shared folder, so we don't steal a session it just opened.
            if (!alone && peers.some(q => q.pane_id !== p.pane_id && q.pid && this.piStartsPending.has(q.pid))) {
                if (drop) found.push({ address: p.pane_id, value: '' });
                continue;
            }
            // A pi run anew in the pane (not `pi -c`) is in no session begun
            // before it until it writes one: the label an earlier pi left,
            // or Alma's guess, goes, or the chat kept the earlier talk while
            // the terminal showed the new pi empty. Without its process's
            // start (none asked yet, or the ask failed), a pi Alma saw come
            // up began about when it was first seen; only one already there
            // when Alma started may be in a session written before (GitHub:
            // alma-releases#568, where every Windows pi was given its
            // folder's last-written session, and kept it).
            const seen = this.pi.get(p.pane_id)!;
            const known = start ?? (this.piWatchFrom !== null && seen > this.piWatchFrom ? seen - 60_000 : null);
            const ownSince = known && !piResumes(p.argv) && !launched ? known - PI_START_SLACK_MS : null;
            if (had && ownSince !== null && !piSessionTouchedSince(this.home, p.cwd!, had, ownSince, kind)) {
                had = undefined;
                drop = true;
            }
            // A pi that began a new session (`/new`) and has said nothing in it
            // has written no file for it: its screen tells. The session it
            // left, last written before the screen showed that, goes.
            let left = this.piLeft.get(p.pane_id);
            if (left && (left.pid !== p.pid || (had && had !== left.id))) {
                this.piLeft.delete(p.pane_id);
                left = undefined;
            }
            if (had || left) this.readPiScreen(p.pane_id);
            const screen = this.piScreens.get(p.pane_id);
            if (had && screen?.fresh && screen.since !== null && had !== left?.id) {
                const written = piSessionWrittenAt(this.home, p.cwd!, had, kind);
                if (written === null || written < screen.since - PI_START_SLACK_MS) {
                    left = { pid: p.pid, id: had, from: written ?? screen.since };
                    this.piLeft.set(p.pane_id, left);
                    this.piPrev.delete(p.pane_id);
                    had = undefined;
                    drop = true;
                }
            }
            // A labelled pi moves only to another session begun since it
            // started and after the one it is in (`/new`, or the first it
            // wrote), not to whichever file in its folder was written to last,
            // nor back to the one it left: after a `/new` it has two begun
            // since it started. One that left a session moves only to one
            // begun after it.
            let hadBegan = had ? piSessionBeganAt(this.home, p.cwd!, had, kind) : null;
            const aloneForSwitch = alone && !(had && !left && hasUnknownFinishedChild);
            // An omp that took up a session (`/resume`, `--resume`) is in
            // it, though it began before the one it was in: omp writes that
            // it activated it. Alone in its folder, the session it last took
            // up since it started is the one, and one begun before that it
            // left (Discord: SayaGoodBye).
            if (kind === 'omp' && aloneForSwitch && !left) {
                const others = new Set(claimed);
                if (had) others.delete(had);
                for (const f of piSessionsIn(this.home, p.cwd!, kind)) {
                    const holder = heldBy('', kind, f.id);
                    if ((holder !== undefined && holder !== p.pane_id) || childSession(f.at)) others.add(f.id);
                }
                const took = ompActivatedIn(this.home, p.cwd!, began - PI_START_SLACK_MS, others);
                if (took && took.id !== had && (hadBegan === null || took.at > hadBegan)) {
                    claimed.add(took.id);
                    found.push({ address: p.pane_id, value: `${kind}:id:${took.id}` });
                    continue;
                }
                if (took && took.id === had) hadBegan = Math.max(hadBegan ?? -Infinity, took.at);
            }
            // Not its own: a session another pi here began as it started, and,
            // for a pi that has one, any it didn't begin as it started, since
            // with another pi in the folder a session begun later (a `/new`)
            // may be that one's. Its screen shows its own `/new`. A pi with
            // none takes no such session either: the first pi's next one went
            // to an idle second, whose chat showed the first's talk (X: @Orz_C).
            const notOwn = new Set(claimed);
            if (!aloneForSwitch) {
                for (const f of piSessionsIn(this.home, p.cwd!, kind)) {
                    const owner = ownerOf(p.cwd!, kind, f.at, f.id);
                    if ((owner !== null && owner !== p.pane_id) || (had && owner !== p.pane_id)) notOwn.add(f.id);
                    else if (owner === null && !had && !left && peers.some(q => q.pane_id !== p.pane_id && ranAt(q, f.at))) notOwn.add(f.id);
                }
            }
            // A pi that has a session, or left one, moves on only to a session
            // of its own. Not one another pane was in, though that pane has
            // closed or its pi quit: alone in the folder then, a pi that ran
            // all along took the closed one's talk as its `/new`, and its chat
            // showed another pi's. Nor, unless it began as this pi started,
            // one not written to since Alma has been watching: after a restart
            // that is an earlier pi's, not a `/new` of this one. Nor one begun
            // before `had` itself was last written to (this pi was still using `had`).
            if (had || left) {
                const watched = this.piWatchFrom! - PI_START_SLACK_MS;
                const hadWritten = had && !left ? piSessionWrittenAt(this.home, p.cwd!, had, kind) : null;
                for (const f of piSessionsIn(this.home, p.cwd!, kind)) {
                    const holder = heldBy('', kind, f.id);
                    if (holder !== undefined && holder !== p.pane_id) notOwn.add(f.id);
                    else if (childSession(f.at)) notOwn.add(f.id);
                    else if (hadWritten !== null && f.at < hadWritten - 1_000) notOwn.add(f.id);
                    else if (ownerOf(p.cwd!, kind, f.at, f.id) !== p.pane_id && !piSessionTouchedSince(this.home, p.cwd!, f.id, watched, kind)) notOwn.add(f.id);
                }
            }
            const id =
                left && !had
                    ? piSessionIn(this.home, p.cwd!, Math.max(began - 60_000, left.from + 1), notOwn, alone, left.from + 1, kind)
                    : piSessionIn(
                          this.home,
                          p.cwd!,
                          Math.max(began - 60_000, hadBegan === null ? -Infinity : hadBegan + 1),
                          notOwn,
                          alone && !had,
                          ownSince ?? -Infinity,
                          kind
                      );
            if (id) {
                if (originalHad && originalHad !== id && !left && !drop) {
                    const prev = this.piPrev.get(p.pane_id);
                    if (!prev || prev.pid !== p.pid) this.piPrev.set(p.pane_id, { pid: p.pid, id: originalHad });
                }
                claimed.add(id);
                found.push({ address: p.pane_id, value: `${kind}:id:${id}` });
            } else if (drop) {
                found.push({ address: p.pane_id, value: '' });
            }
        }

        for (const { address, value, by } of found) {
            const t = all.find(x => x.address === address);
            const labels: Record<string, string> = by !== undefined ? { [SESSION_LABEL]: value, [FOUND_BY_LABEL]: by } : { [SESSION_LABEL]: value };
            if (by === undefined && t?.labels?.[FOUND_BY_LABEL]?.startsWith('pi-ext:')) labels[FOUND_BY_LABEL] = '';
            if (t) {
                // An empty value takes the label off, in hc as here.
                t.labels = { ...t.labels, ...labels };
                if (!value) delete t.labels[SESSION_LABEL];
                if (labels[FOUND_BY_LABEL] === '') delete t.labels[FOUND_BY_LABEL];
            }
            this.client.call('terminal.label', { terminal: address, labels }, 2_000).catch(() => {});
        }
    }

    // MARK: Status where hc has none

    /**
     * On Windows a program starting or ending in a shell shows only as the
     * terminal's title changing (hc names the shell either way), so a new
     * title asks for the process list at once instead of at the next turn.
     */
    private noticeTitles(terminals: CoreTerminal[]): void {
        let changed = false;
        for (const t of terminals) {
            const title = t.title ?? '';
            const before = this.titles.get(t.address);
            const isLiveLocal = (t.state === 'live' || t.state === undefined) && !machineOf(t.address);
            if (before !== undefined && titleProgramChanged(before, title) && isShell(t) && isLiveLocal) changed = true;
            this.titles.set(t.address, title);
        }
        for (const a of this.titles.keys()) if (!terminals.some(t => t.address === a)) this.titles.delete(a);
        if (changed && this.shellHidesChildren) void this.refreshProcesses(true);
    }

    /**
     * hc keeps the last status an agent reported after the agent exits to
     * its shell (herdrdev/herdr-core#57), which would list a bare shell as an
     * agent. A terminal back at the shell it started with has no agent: hc
     * says so elsewhere; on Windows, where hc names the shell regardless,
     * the process list does.
     */
    private dropLeftStatus(terminals: CoreTerminal[]): void {
        let ask = false;
        for (const t of terminals) {
            if (!t.status?.state && !t.status?.app) continue;
            if (!isShell(t) || !t.foreground?.pid || (t.pid && t.foreground.pid !== t.pid)) continue;
            if (this.shellHidesChildren && (t.state === 'live' || t.state === undefined) && !machineOf(t.address)) {
                ask = true;
                if (!this.processes.size || this.agentUnderShell(t)) continue;
            }
            t.status = null;
        }
        if (ask) void this.refreshProcesses();
    }

    private transcriptFile(agent: string, session: { kind: string; value: string }, cwd: string | undefined): string | null {
        const key = `${agent}:${session.kind}:${session.value}`;
        const known = this.transcripts.get(key);
        // A Codex session resumed after an interrupt goes on in a new file;
        // look again now and then so the chat follows it.
        const fresh = agent !== 'codex' || Date.now() - (known?.at ?? 0) < TRANSCRIPT_RECHECK_MS;
        if (known && fresh && fs.existsSync(known.file)) return known.file;
        const file =
            agent === 'claude'
                ? findClaudeTranscript(session.value, cwd, this.home, this.claudeDirs())
                : agent === 'codex'
                  ? findCodexTranscript(session.value, this.home)
                  : isPiAgent(agent)
                    ? findPiTranscript(session.kind, session.value, this.home)
                    : null;
        if (file) this.transcripts.set(key, { file, at: Date.now() });
        else if (known && fs.existsSync(known.file)) return known.file;
        return file;
    }

    /**
     * Status for agents hc reports none for, from their transcripts (see
     * core-status.ts): working, done, and blocked when a tool waits and the
     * screen asks to allow it. A turn that ended before Alma was watching is
     * idle, as one the person has seen.
     */
    private inferStatus(terminals: CoreTerminal[]): void {
        const now = Date.now();
        const kept = new Set<string>();
        for (const t of terminals) {
            if (!(t.state === 'live' || t.state === undefined)) continue;
            // Another machine's transcripts are not on this disk.
            if (machineOf(t.address)) continue;
            // A status hc reports stands, except that a Claude Code question
            // still unanswered in the transcript waits on the person: hc
            // has called such a turn done, and the phone never asked.
            const reported = t.status?.state;
            // pi says it is working while a tool waits to be allowed: its
            // approval is a list on screen ("→ Yes / No", no numbers), and
            // that waits on the person.
            if (reported === 'working' && isPiAgent(this.agentOf(t))) {
                kept.add(t.address);
                this.readScreen(t.address);
                if (!this.asking.get(t.address)) this.screenAskedAt.delete(t.address);
                else {
                    if (!this.screenAskedAt.has(t.address)) this.screenAskedAt.set(t.address, now);
                    t.status = { ...t.status, state: 'blocked' };
                    t.status_ms = this.screenAskedAt.get(t.address)!;
                }
                continue;
            }
            // agy's own dialog after its turn (the quota limit's "Add AI
            // credits / Switch model / Not now") waits on the person, though
            // hc calls the pane done and the transcript ends in their message.
            if ((reported === 'done' || reported === 'error' || reported === 'idle') && this.agentOf(t) === 'agy') {
                kept.add(t.address);
                this.readScreen(t.address, agyDialogAsks);
                if (!this.asking.get(t.address)) this.screenAskedAt.delete(t.address);
                else {
                    if (!this.screenAskedAt.has(t.address)) this.screenAskedAt.set(t.address, now);
                    t.status = { ...t.status, state: 'blocked', kind: 'ask', screen: true };
                    t.status_ms = this.screenAskedAt.get(t.address)!;
                }
                continue;
            }
            if (reported && (reported === 'blocked' || this.agentOf(t) !== 'claude')) continue;
            const agent = this.agentOf(t);
            // Hermes reports nothing to hc and keeps no transcript Alma
            // reads: its message box's mark says what it does.
            if (agent === 'hermes') {
                kept.add(t.address);
                this.screenThen(t.address, text => {
                    const seen = hermesScreen(text);
                    if (seen) this.hermes.set(t.address, seen);
                });
                const seen = this.hermes.get(t.address);
                if (!seen) continue;
                let entry = this.turns.get(t.address);
                if (!entry || entry.file) {
                    entry = { file: '', mtime: 0, size: 0, written: 0, turn: null, state: null, since: 0 };
                    this.turns.set(t.address, entry);
                }
                // Back at its box from a turn Alma saw run: done, until seen.
                const ran = !!entry.state && entry.state !== 'idle';
                const state: string = seen === 'ask' ? 'blocked' : seen === 'idle' && ran ? 'done' : seen;
                if (state !== entry.state) {
                    entry.state = state;
                    entry.since = now;
                }
                t.status = { ...t.status, app: agent, state, ...(seen === 'ask' ? { kind: 'ask' } : {}) };
                t.status_ms = entry.since;
                continue;
            }
            const read = agent ? TURN_READERS[agent] : undefined;
            const session = agent && read ? this.sessionOf(t, agent) : null;
            const file = session && agent ? this.transcriptFile(agent, session, t.foreground?.cwd || t.cwd || undefined) : null;
            const st = file ? statFile(file) : null;
            if (agent && st === null && FIRST_SCREEN_AGENTS.has(agent)) {
                // No turn yet: the agent may be on its first screen, asking
                // whether to trust the folder. That waits on the person, so
                // Chat offers its choices; a task typed at it would answer it.
                kept.add(t.address);
                this.readScreen(t.address);
                if (!this.asking.get(t.address)) this.screenAskedAt.delete(t.address);
                else {
                    if (!this.screenAskedAt.has(t.address)) this.screenAskedAt.set(t.address, now);
                    t.status = { ...t.status, app: agent, state: 'blocked' };
                    t.status_ms = this.screenAskedAt.get(t.address)!;
                }
                continue;
            }
            if (!agent || !read || !file || st === null) continue;
            kept.add(t.address);
            let entry = this.turns.get(t.address);
            if (!entry || entry.file !== file || entry.mtime !== st.mtime || entry.size !== st.size) {
                // Seen to change since the last look: written about now,
                // whatever the mtime says.
                const written = entry?.file === file ? Math.max(st.mtime, now) : st.mtime;
                entry = { file, ...st, written, turn: read(tailLines(file)), state: entry?.file === file ? entry.state : null, since: entry?.since ?? 0 };
                this.turns.set(t.address, entry);
            }
            if (!entry.turn) continue;
            if (reported) {
                if (!entry.turn.asks) {
                    entry.state = null;
                    continue;
                }
                if (entry.state !== 'blocked') {
                    entry.state = 'blocked';
                    entry.since = now;
                }
                t.status = { ...t.status, state: 'blocked', kind: 'ask' };
                t.status_ms = entry.since;
                continue;
            }
            let state: string = entry.turn.state;
            // Claude says in its session file when it is idle. Said after the
            // line the transcript is read as working from, the turn is over
            // however it ended there.
            if (state === 'working' && !entry.turn.asks && agent === 'claude' && session) {
                const idleAt = this.claudeIdleAt(t, session.value);
                if (idleAt !== null && entry.turn.at !== undefined && idleAt >= entry.turn.at) state = 'done';
            }
            if (state === 'done' && entry.written < this.startedAt) state = 'idle';
            // A tool that hasn't answered for a moment may be waiting to be allowed.
            if (entry.turn.asks) state = 'blocked';
            else if (state === 'working' && entry.turn.toolPending && now - entry.written > 1_500) {
                this.readScreen(t.address);
                if (this.asking.get(t.address)) state = 'blocked';
            } else this.asking.delete(t.address);
            if (state !== entry.state) {
                entry.state = state;
                entry.since = now;
            }
            t.status = { ...t.status, app: agent, state, ...(entry.turn.asks ? { kind: 'ask' } : {}) };
            t.status_ms = entry.since;
        }
        for (const a of this.turns.keys()) if (!kept.has(a)) this.turns.delete(a);
        for (const a of this.asking.keys()) if (!kept.has(a)) this.asking.delete(a);
        for (const a of this.screenReadAt.keys()) if (!kept.has(a)) this.screenReadAt.delete(a);
        for (const a of this.hermes.keys()) if (!kept.has(a)) this.hermes.delete(a);
        for (const a of this.screenAskedAt.keys()) if (!kept.has(a)) this.screenAskedAt.delete(a);
    }

    /**
     * When the Claude in a terminal last said it was idle, in its session
     * file, if it is idle now in `sessionId`: the terminal's own process
     * elsewhere, a Claude under its shell on Windows.
     */
    private claudeIdleAt(t: CoreTerminal, sessionId: string): number | null {
        const pids = [t.foreground?.pid, t.pid, ...this.claudesUnder(t).map(c => c.pid)].filter((p): p is number => !!p);
        for (const pid of new Set(pids)) {
            const s = this.claudeSession(pid);
            if (!s || s.id !== sessionId || s.parkedJobId) continue;
            return (s.status === 'idle' || s.status === 'shell') && s.statusAt ? s.statusAt : null;
        }
        return null;
    }

    /** Reads a terminal's screen in the background, at most every 2 s, for `asking`. */
    /**
     * Claude Code's usage-limit menu left open ("What do you want to do?
     * 1. Stop and wait for limit to reset…") refused every message with
     * "t4g is blocked (waiting)": Resume now, the resume Alma schedules for
     * the reset, Switch model's /model. Esc closes it, as Stop and wait does.
     * The screen after; the same screen when no such menu is open.
     */
    private async closeLimitMenu(address: string, screen: string, size: { cols: number; rows: number } | null, timeoutMs: number): Promise<string> {
        for (let i = 0; i < 3 && limitMenuOpen(screen); i++) {
            if (!size) {
                const t = await this.terminal(address).catch(() => null);
                size = t ? { cols: t.cols ?? 80, rows: t.rows ?? 24 } : { cols: 80, rows: 24 };
            }
            try {
                await this.client.type(address, '\x1b', size);
            } catch {
                return screen;
            }
            await sleep(200);
            const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                text?: string;
            } | null;
            if (!r || typeof r.text !== 'string') return screen;
            screen = r.text;
        }
        return screen;
    }

    /** How long after a start with `args` Codex may still ask whether to resume the thread's goal. */
    private goalAskFor(pane: string, args: string[]): number {
        const at = args.indexOf('resume');
        if (at < 0) return 0;
        if (machineOf(pane)) return GOAL_ASK_FAR_MS;
        const thread = args.slice(at + 1).find(a => !a.startsWith('-')) ?? '';
        for (const home of codexHomes(this.home)) {
            const goal = codexGoalStatus(home, thread);
            if (goal) return ['paused', 'blocked', 'usage_limited'].includes(goal.status) ? GOAL_ASK_MS : 0;
        }
        return 0;
    }

    /**
     * Codex's "Resume paused goal?" closed with Esc (Leave paused) before a
     * message goes in: the message would be lost to it, and its Enter picked
     * "Resume goal". A goal stays as the person left it; Resume on its card,
     * or /goal resume, starts it. A Codex just resumed is given its moment to
     * ask. The screen after.
     */
    private async closeGoalPrompt(address: string, screen: string, size: { cols: number; rows: number }, timeoutMs: number): Promise<string> {
        const until = this.goalAsk.get(address) ?? 0;
        this.goalAsk.delete(address);
        const read = async () => {
            const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as { text?: string } | null;
            return r ? (r.text ?? '') : null;
        };
        while (!goalPromptOpen(screen)) {
            if (Date.now() >= until) return screen;
            await sleep(200);
            const after = await read();
            if (after === null) return screen;
            screen = after;
        }
        // One Esc: a second, the popup gone, would open Codex's list of
        // earlier messages to edit.
        try {
            await this.client.type(address, '\x1b', size);
        } catch {
            return screen;
        }
        for (let i = 0; i < 5 && goalPromptOpen(screen); i++) {
            await sleep(200);
            const after = await read();
            if (after === null) break;
            screen = after;
        }
        return screen;
    }

    private readScreen(address: string, asks: (screen: string) => boolean = waitsOnPerson): void {
        this.screenThen(address, text => this.asking.set(address, asks(text)));
    }

    /** Reads a terminal's screen in the background, at most every 2 s. */
    private screenThen(address: string, use: (text: string) => void): void {
        const now = Date.now();
        if ((this.screenReadAt.get(address) ?? 0) > now - 2_000) return;
        this.screenReadAt.set(address, now);
        (this.client.call('terminal.read', { terminal: address, lines: 0 }, 3_000) as Promise<{ text?: string }>).then(
            r => use(r?.text ?? ''),
            () => {}
        );
    }

    /** Reads a pi's screen in the background, at most every 2 s, for `piScreens`. */
    private readPiScreen(address: string): void {
        const now = Date.now();
        const entry = this.piScreens.get(address);
        if (entry && entry.at > now - 2_000) return;
        this.piScreens.set(address, { at: now, fresh: entry?.fresh ?? false, since: entry?.since ?? null });
        (this.client.call('terminal.read', { terminal: address, lines: 0 }, 3_000) as Promise<{ text?: string }>).then(
            r => {
                const e = this.piScreens.get(address);
                if (!e) return;
                e.fresh = piScreenShowsNewSession(r?.text ?? '');
                e.since = e.fresh ? (e.since ?? Date.now()) : null;
            },
            () => {}
        );
    }

    private askStart(pid: number): void {
        // No `ps` on Windows: without a start every pi there was taken for
        // one Alma found already running, and given its folder's
        // last-written session (GitHub: alma-releases#568). The process
        // list has it, or else PowerShell is asked.
        const listed = this.processes.get(pid)?.start;
        this.piStarts.set(pid, listed || null);
        if (listed) return;
        this.piStartsPending.add(pid);
        if (this.shellHidesChildren) {
            const script = `[int64]((Get-Date) - (Get-Process -Id ${pid} -ErrorAction Stop).StartTime).TotalMilliseconds`;
            execFile('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', script], { timeout: 10_000, windowsHide: true }, (err, out) => {
                this.piStartsPending.delete(pid);
                const age = err ? NaN : Number(String(out).trim());
                if (this.piStarts.has(pid)) this.piStarts.set(pid, Number.isFinite(age) && age >= 0 ? Date.now() - age : null);
            });
            return;
        }
        execFile('ps', ['-o', 'etime=', '-p', String(pid)], { timeout: 2_000 }, (err, out) => {
            this.piStartsPending.delete(pid);
            const age = err ? null : parseEtime(String(out));
            if (this.piStarts.has(pid)) this.piStarts.set(pid, age === null ? null : Date.now() - age);
        });
    }

    // MARK: The layout doc

    private layout(): Promise<{ value: HerdrAppLayout | null; version: number }> {
        return this.client.call('doc.get', { name: LAYOUT_DOC }, 5_000) as Promise<{ value: HerdrAppLayout | null; version: number }>;
    }

    /**
     * Makes the workspaces sharing a name one (foldSameNamed): a move from
     * the old herdr in Alma 0.4.1324 made a new one each time it was asked,
     * so one project showed several times. Says how many went.
     */
    async foldSameNamed(): Promise<number> {
        const spaces = (await this.layout()).value?.spaces ?? [];
        if (!foldSameNamed(spaces)) return 0;
        return this.editLayout(now => {
            const next = foldSameNamed(now);
            if (!next) return 0;
            const gone = now.length - next.length;
            now.splice(0, now.length, ...next);
            return gone;
        });
    }

    /** Changes the window: read, change, write if nobody wrote meanwhile, else again. */
    private async editLayout<T>(change: (spaces: Layout) => T): Promise<T> {
        for (let attempt = 0; ; attempt++) {
            const doc = await this.layout();
            const value: HerdrAppLayout = doc.value ?? { spaces: [] };
            value.spaces ??= [];
            const result = change(value.spaces);
            try {
                await this.client.call('doc.set', { name: LAYOUT_DOC, value, version: doc.version }, 5_000);
                return result;
            } catch (err) {
                if (attempt >= 4 || !(err instanceof HerdrRpcError) || !/version|conflict|stale/.test(err.code + err.message)) throw err;
            }
        }
    }

    private async findSpace(id: string): Promise<Space> {
        const space = (await this.layout()).value?.spaces?.find(s => s.id === fromCoreId(id));
        if (space) return space;
        // A space only its terminals name, as the snapshot shows it: one in
        // WSL, whose shells run on the distro's hc where Herdr.app doesn't
        // see them, so the window never keeps it. Handing a chat over in it
        // said "no workspace" (Discord: -。-).
        const t = await this.labeledTerminal(fromCoreId(id));
        if (!t) throw new HerdrRpcError('workspace_not_found', `no workspace ${id}`);
        return { id: fromCoreId(id), folder: await this.hostFolder(t), name: null, tabs: [] };
    }

    /** The first live terminal hc started for space `spaceId`. */
    private async labeledTerminal(spaceId: string): Promise<CoreTerminal | undefined> {
        return (await this.spaceTerminals(spaceId))[0];
    }

    private async spaceTerminals(spaceId: string): Promise<CoreTerminal[]> {
        const list = (await this.client.call('terminal.list', {}, 5_000)) as { terminals?: CoreTerminal[] };
        return (list?.terminals ?? []).filter(t => (t.state === undefined || t.state === 'live') && t.labels?.[SPACE_LABEL] === spaceId);
    }

    /**
     * A terminal's folder as a new shell here takes it: one on a WSL
     * distro's hc names it the Linux way, which Windows reads as C:\home…,
     * so it is \\wsl.localhost\<distro>\… then.
     */
    private async hostFolder(t: CoreTerminal): Promise<string | null> {
        const cwd = coreTerminalFolder(t, this.home);
        const machine = machineOf(t.address);
        if (!cwd || !machine) return cwd;
        const listed = (await this.client.call('machine.list', {}, 5_000).catch(() => null)) as { machines?: { name: string; target?: string }[] } | null;
        const via = listed?.machines?.find(m => m.name === machine)?.target ?? '';
        const distro = /^wsl\.exe -d ([\w.-]+) -e sh -c$/.exec(via)?.[1];
        return distro && cwd.startsWith('/') ? `\\\\wsl.localhost\\${distro}${cwd.replace(/\//g, '\\')}` : cwd;
    }

    private async findTab(id: string): Promise<{ space: Space; tab: Tab }> {
        const want = fromCoreId(id);
        for (const space of (await this.layout()).value?.spaces ?? []) {
            const tab = space.tabs?.find(t => t.id === want);
            if (tab) return { space, tab };
        }
        // A tab only its terminals name, as the snapshot shows it (coreSnapshot):
        // herdr.tab on terminals the window doc doesn't hold, such as a WSL
        // distro's, or one terminal's own `new-<address>` tab. Closing or
        // archiving one said "no tab", though it was on screen (Discord: -。-).
        const list = (await this.client.call('terminal.list', {}, 5_000)) as { terminals?: CoreTerminal[] };
        const live = (list?.terminals ?? []).filter(t => t.state === undefined || t.state === 'live');
        const own = want.startsWith('new-') ? want.slice('new-'.length) : null;
        const held = live.filter(t => (own !== null ? t.address === own && !t.labels?.[TAB_LABEL] : t.labels?.[TAB_LABEL] === want));
        if (!held.length) throw new HerdrRpcError('tab_not_found', `no tab ${id}`);
        const spaceId = held[0].labels?.[SPACE_LABEL];
        const space = (spaceId && (await this.findSpace(spaceId).catch(() => null))) || { id: spaceId ?? '', folder: null, name: null, tabs: [] };
        return { space, tab: { id: want, name: null, root: { children: held.map(t => ({ content: { terminal: t.address } })) } } };
    }

    /**
     * Puts the tabs only `space`'s terminals name into the window's spaces, in
     * the order the snapshot shows them, when `want` is one of them. Another
     * computer's terminals are in no window, so the name or the place such a
     * tab was given had nowhere to go: the call said ok and changed nothing
     * (GitHub: #950).
     */
    private async listedTabs(space: Space, want: string): Promise<(spaces: Space[]) => void> {
        const known = space.tabs ?? [];
        if (!space.id || known.some(t => t.id === want)) return () => {};
        const laidOut = new Set(known.flatMap(t => terminalsIn(t.root)));
        const list = (await this.client.call('terminal.list', {}, 5_000)) as { terminals?: CoreTerminal[] };
        const tabs = new Map<string, unknown[]>();
        for (const t of list?.terminals ?? []) {
            if (t.state !== undefined && t.state !== 'live') continue;
            const id = t.labels?.[TAB_LABEL] || `new-${t.address}`;
            if (t.labels?.[SPACE_LABEL] !== space.id || laidOut.has(t.address) || known.some(k => k.id === id)) continue;
            tabs.set(id, [...(tabs.get(id) ?? []), { id: `p${hex()}`, type: 'block', content: { terminal: t.address } }]);
        }
        return spaces => {
            let s = spaces.find(x => x.id === space.id);
            // Herdr.app reads both as strings.
            if (!s) spaces.push((s = { id: space.id, folder: space.folder ?? '', name: space.name ?? '' }));
            const have = new Set((s.tabs ?? []).map(t => t.id));
            const fresh = [...tabs].filter(([id]) => !have.has(id)).map(([id, children]) => ({ id, name: '', root: { id, type: 'row', children } }) as Tab);
            s.tabs = [...(s.tabs ?? []), ...fresh];
        };
    }

    /** Whether Herdr.app is open: it then adds and removes tabs for the terminals itself. */
    private appRunning(): Promise<boolean> {
        return new Promise(resolve => {
            if (!socketPresent(this.appSocket)) return resolve(false);
            const conn = net.createConnection(ipcPath(this.appSocket));
            const done = (ok: boolean) => {
                conn.destroy();
                resolve(ok);
            };
            conn.setTimeout(1_000, () => done(false));
            conn.on('connect', () => done(true));
            conn.on('error', () => done(false));
        });
    }

    // MARK: Terminals

    private async terminal(id: string): Promise<CoreTerminal> {
        return (await this.client.call('terminal.get', { terminal: fromCoreId(id) }, 5_000)) as CoreTerminal;
    }

    /**
     * The other computer a space's terminals run on, reached over ssh, and
     * their folder there. Herdr.app keeps such a space in that machine's
     * own layout, so here only its terminals name it; a new tab opened
     * here took the folder there for one on this computer and failed as
     * "cannot start '/opt/homebrew/bin/fish'" (Discord: GavinSun0921).
     * null for this computer's spaces and a WSL distro's, which openShell
     * reaches by the folder.
     */
    private async tabCreateTarget(space: Space): Promise<{ far: { name: string; cwd: string | null } | null; folder: string | null }> {
        const list = (await this.client.call('terminal.list', {}, 5_000).catch(() => null)) as { terminals?: CoreTerminal[] } | null;
        const live = (list?.terminals ?? []).filter(t => t.state === undefined || t.state === 'live');
        const byAddr = new Map(live.map(t => [t.address, t]));
        const ordered: CoreTerminal[] = [];
        const seen = new Set<string>();
        for (const tab of space.tabs ?? []) {
            for (const a of terminalsIn(tab.root)) {
                const t = byAddr.get(a);
                if (t && !seen.has(a)) {
                    seen.add(a);
                    ordered.push(t);
                }
            }
        }
        let firstLabeled: CoreTerminal | undefined;
        for (const t of live) {
            if (t.labels?.[SPACE_LABEL] !== space.id) continue;
            if (!firstLabeled) firstLabeled = t;
            if (!seen.has(t.address)) {
                seen.add(t.address);
                ordered.push(t);
            }
        }
        let far: { name: string; cwd: string | null } | null = null;
        const name = firstLabeled ? machineOf(firstLabeled.address) : null;
        if (firstLabeled && name) {
            const listed = (await this.client.call('machine.list', {}, 5_000).catch(() => null)) as { machines?: { name: string; target?: string }[] } | null;
            if (!/^wsl\.exe -d /.test(listed?.machines?.find(m => m.name === name)?.target ?? '')) {
                far = { name, cwd: coreTerminalFolder(firstLabeled, this.home) };
            }
        }
        const { folder } = resolveSpaceFolder(space, ordered, this.home);
        return { far, folder };
    }

    /**
     * openShell with `parent` (a Herdr Core pane here, hc:t3) as the new terminal's parent, so the
     * snapshot carries parent_pane_id and every client nests the tab under it, one viewing this
     * computer from another included. It outlives its parent and types no notes into it (a lead
     * follows its threads itself). A parent the core no longer knows opens it without one.
     */
    private async openShellUnder(spaceId: string, cwd: string, parent: unknown): Promise<string> {
        if (isCoreId(parent)) {
            try {
                return await this.openShell(spaceId, cwd, null, { parent: fromCoreId(parent), outlive_parent: true, no_notify: true });
            } catch (err) {
                console.warn(`[herdr-core] open a shell under ${parent}: ${String(err)}; opening it without a parent`);
            }
        }
        return this.openShell(spaceId, cwd);
    }

    /** `~/app` on another machine as an absolute path there: Herdr Core starts a shell in the folder as it is given. */
    private async farFolder(machine: string, dir: string): Promise<string> {
        const line = `cd -- "$HOME"/'${dir.slice(2).replace(/'/g, `'\\''`)}' 2>/dev/null || exit 3\npwd\n`;
        const r = await this.execOn(machine, line, 20);
        const out = r.stdout.toString('utf8').replace(/\n$/, '');
        if (r.code !== 0 || !out.startsWith('/')) throw new HerdrRpcError('no_such_folder', `no folder ${dir} on ${machine}`);
        return out;
    }

    /** A shell in a new tab of `spaceId`, put in the window the way Herdr.app would; on `machine` when given. */
    private async openShell(spaceId: string, cwd: string, machine: string | null = null, more: Record<string, unknown> = {}): Promise<string> {
        const labels = { [SPACE_LABEL]: spaceId };
        if (machine) {
            // That machine's shell, as its user has it set there.
            const at = cwd.startsWith('~/') ? await this.farFolder(machine, cwd) : cwd;
            const far = (await this.client.call(
                'terminal.run',
                // In its home when no folder is given: Herdr Core takes `~` as a folder's name.
                { argv: [], keep: true, labels, on: machine, ...(at && at !== '~' ? { cwd: at } : {}) },
                30_000
            )) as CoreTerminal;
            return far.address;
        }
        const guest = this.shellHidesChildren ? wslGuestFolder(cwd) : null;
        let run: CoreTerminal | null = null;
        if (guest) {
            const on = await this.wslMachine(guest.distro);
            if (!on) {
                throw new HerdrRpcError('wsl_unavailable', `WSL distro ${guest.distro} is not reachable via Herdr Core (make sure hc is installed in WSL)`);
            }
            try {
                run = (await this.client.call('terminal.run', { argv: [], cwd: guest.posix, keep: true, labels, on }, 30_000)) as CoreTerminal;
            } catch (err) {
                this.wslMachines.delete(guest.distro);
                throw err;
            }
        }
        if (!run) {
            await this.options.beforeLocalShell?.();
            run = (await this.client.call('terminal.run', { argv: [], cwd, keep: true, labels, ...more }, 15_000)) as CoreTerminal;
        }
        if (!(await this.appRunning())) {
            await this.editLayout(spaces => {
                const space = spaces.find(s => s.id === spaceId);
                const tabId = `tb${hex()}`;
                space?.tabs?.push({
                    id: tabId,
                    name: '',
                    root: {
                        id: tabId,
                        type: 'row',
                        children: [{ id: `p${hex()}`, type: 'block', content: { terminal: run.address } }],
                    } as unknown as Tab['root'],
                });
            });
        }
        return run.address;
    }

    private wslMachines = new Map<string, { at: number; name: Promise<string | null> }>();

    /**
     * Windows: a WSL distro as one of hc's machines (`wsl-ubuntu`), reached
     * with `wsl.exe -d <distro> -e sh -c`, so a tab in a folder inside WSL is
     * a Linux shell there. Opened as a Windows shell on \\wsl.localhost, it
     * ran the Windows agent, and one started with `wsl` in it was a process
     * Windows' hc can't see into, so Alma never knew an agent was there
     * (Discord: jym). The hc inside the distro sees its agents as on any
     * Linux. null when the distro has no hc, or this hc can't reach
     * machines that way (before 0.1.23); asked again after a minute.
     */
    private wslMachine(distro: string): Promise<string | null> {
        if (!/^[\w.-]+$/.test(distro)) return Promise.resolve(null);
        const seen = this.wslMachines.get(distro);
        if (seen && Date.now() - seen.at < 60_000) return seen.name;
        const via = `wsl.exe -d ${distro} -e sh -c`;
        const listed = async () =>
            ((await this.client.call('machine.list', {}, 5_000)) as { machines?: { name: string; target?: string }[] }).machines?.find(m => m.target === via)?.name ?? null;
        const name = (async () => {
            const have = await listed().catch(() => null);
            if (have) return have;
            const added = (await this.client
                .call('machine.add', { name: `wsl-${distro.toLowerCase().replace(/[^\w-]+/g, '-')}`, via }, 60_000)
                .catch(() => null)) as { name?: string } | null;
            return added?.name ?? (await listed().catch(() => null));
        })();
        const entry = { at: Date.now(), name };
        this.wslMachines.set(distro, entry);
        // Found, it is kept until a run on it fails.
        void name.then(n => {
            if (n) entry.at = Infinity;
        });
        return name;
    }

    /** Ends the terminals and, with Herdr.app closed, takes them out of the window too. */
    private async closeTerminals(addresses: string[], tidy: (spaces: Layout) => void): Promise<void> {
        // Removed too, as Herdr.app does: a closed tab leaves nothing behind.
        // One on a computer that can't be reached runs on there and would be
        // back with it: that is an error.
        const gone = (err: unknown) => err instanceof HerdrRpcError && err.code === 'not_found';
        await Promise.all(
            addresses.map(async a => {
                const kill = await this.client.call('terminal.kill', { terminal: a }, 15_000).then(() => null, err => ({ err }));
                const rm = await this.client.call('terminal.rm', { terminal: a }, 5_000).then(() => null, err => ({ err }));
                if (machineOf(a) && kill && rm && !gone(kill.err) && !gone(rm.err)) throw kill.err;
            })
        );
        if (!(await this.appRunning())) await this.editLayout(tidy);
    }

    // MARK: The old herdr's methods

    async call(method: string, params: Record<string, unknown>, timeoutMs: number): Promise<unknown> {
        try {
            return await this.callCore(method, params, timeoutMs);
        } catch (err) {
            // hc names a gone terminal `not_found`; the clients know the old herdr's word for it.
            if (err instanceof HerdrRpcError && err.code === 'not_found' && (/terminal/i.test(err.message) || /^(pane|agent)\./.test(method)))
                throw new HerdrRpcError('pane_not_found', `pane ${String(params.pane_id ?? '')} is no longer open`);
            throw err;
        }
    }

    private async callCore(method: string, params: Record<string, unknown>, timeoutMs: number): Promise<unknown> {
        const pane = typeof params.pane_id === 'string' ? fromCoreId(params.pane_id) : '';
        switch (method) {
            case 'ping':
                return this.client.call('hello', {}, timeoutMs);

            case 'pane.read': {
                // `lines`: history above the screen, so a viewer can scroll back.
                const lines = typeof params.lines === 'number' && params.lines > 0 ? Math.min(Math.floor(params.lines), 20_000) : 0;
                // `cursor: true` asks where the cursor is too, for the screen only: a
                // terminal read doesn't say, the cursor an attach's redraw leaves does.
                const wantsCursor = params.cursor === true && !lines;
                if (params.format === 'ansi') {
                    // A core with herdrdev/herdr-core#68 reads colors itself, but a
                    // full-screen app's history only in plain text. Its screen read
                    // joins soft-wrapped rows and drops blank ones at the bottom, so
                    // its lines aren't the screen's rows: the cursor, which is in
                    // rows, comes with the text from one redraw instead.
                    if (!wantsCursor && (await this.hasFeature('ansi', timeoutMs))) {
                        const r = (await this.client.call('terminal.read', { terminal: pane, lines, format: 'ansi' }, timeoutMs)) as {
                            text?: string;
                            complete?: boolean;
                        };
                        if (!lines || r?.complete !== false) return { read: { pane_id: params.pane_id, text: (r?.text ?? '').replace(/\n$/, '') } };
                    }
                    // Older cores read text only; the colors are in what an attach draws.
                    const screen = await this.client.observe(pane, lines, timeoutMs);
                    const drawn = renderRepaintScreen(screen.data, screen.cols, lines ? undefined : screen.rows, lines ? screen.rows : undefined);
                    return {
                        read: {
                            pane_id: params.pane_id,
                            text: drawn.text,
                            ...(wantsCursor && drawn.cursor ? { cursor: drawn.cursor } : {}),
                            // The mouse reports the app asked for, so a viewer can send it clicks and drags.
                            ...(wantsCursor && drawn.mouse ? { mouse: drawn.mouse } : {}),
                            // A full-screen app (omp, pi, vim) has the alternate screen: herdr-core
                            // reports no scrollback, so this is how a viewer knows the wheel is the
                            // app's and that no history sits above it (X: @Orz_C).
                            ...(wantsCursor && drawn.alt ? { alt: true } : {}),
                        },
                    };
                }
                const r = (await this.client.call('terminal.read', { terminal: pane, lines }, timeoutMs)) as { text?: string };
                return { read: { pane_id: params.pane_id, text: r?.text ?? '' } };
            }

            case 'pane.layout': {
                const t = await this.terminal(pane);
                return { layout: { panes: [{ pane_id: params.pane_id, rect: { x: 0, y: 0, width: t.cols ?? 80, height: t.rows ?? 24 } }] } };
            }

            case 'pane.send_keys': {
                const recent = Date.now() - (this.typedAt.get(pane) ?? 0) < TYPED_RECENTLY_MS;
                let raw = recent ? rawKeys(params.keys) : null;
                if (recent && raw === null && rawKeys(params.keys, false) !== null) {
                    // Plain arrows: the redraw an attach starts with says the cursor-key mode.
                    const seen = await this.client.observe(pane, 0, Math.min(timeoutMs, 2_000)).catch(() => null);
                    if (seen) raw = rawKeys(params.keys, appCursorKeys(seen.data));
                }
                if (raw === null) return this.client.call('terminal.keys', { terminal: pane, keys: params.keys ?? [] }, timeoutMs);
                const t = await this.terminal(pane);
                await this.client.type(pane, raw, { cols: t.cols ?? 80, rows: t.rows ?? 24 });
                // hc counts these bytes as typing too.
                this.typedAt.set(pane, Date.now());
                return { ok: true };
            }

            case 'pane.send_text': {
                const t = await this.terminal(pane);
                const text = String(params.text ?? '');
                // A paste of lines into Grok Build on a Windows console would
                // send each line as a message: typed as its own line breaks.
                const data = text.includes('\x1b[200~') && this.readsKeys(t) ? consolePastes(text) : text;
                await this.client.type(pane, data, { cols: t.cols ?? 80, rows: t.rows ?? 24 });
                this.typedAt.set(pane, Date.now());
                return { ok: true };
            }

            case 'pane.get': {
                const t = await this.terminal(pane);
                if (t.state && t.state !== 'live') throw new HerdrRpcError('pane_not_found', `pane ${params.pane_id} has ended`);
                const agent = this.agentOf(t);
                const cwd = t.foreground?.cwd || t.cwd || null;
                return { pane: { pane_id: params.pane_id, cwd, foreground_cwd: cwd, agent, agent_session: this.sessionOf(t, agent) } };
            }

            case 'pane.process_info': {
                const t = await this.terminal(pane);
                let fg = t.foreground;
                if (this.shellHidesChildren && isShell(t)) {
                    // The agent under the shell is what runs in front of it.
                    await this.refreshProcesses();
                    const under = this.agentUnderShell(t);
                    if (under) fg = { pid: under.pid, argv: under.argv, cwd: fg?.cwd, name: path.win32.basename(under.argv[0] ?? '') };
                }
                return {
                    process_info: {
                        // The shell the terminal was started with, when it was.
                        shell_pid: !t.argv?.length || SHELLS.has(programName(t.argv[0])) ? (t.pid ?? undefined) : isShell(t) ? fg?.pid : undefined,
                        foreground_process_group_id: fg?.pid,
                        foreground_processes: fg ? [{ pid: fg.pid, argv: fg.argv ?? [], cwd: fg.cwd }] : [],
                    },
                };
            }

            case 'agent.start':
                return this.startAgent(pane, params);

            case 'agent.prompt': {
                const target = String(params.target ?? '');
                const address = this.started.get(target) ?? fromCoreId(target);
                let lastScreen: string | null = null;
                let readAttempted = false;
                // An agent with no turn yet that shows a question (Claude's
                // "Do you trust this folder?") would take the message as the
                // answer: Enter picks the highlighted choice, "No, exit" quits.
                if (!this.turns.has(address) && this.screenAskedAt.has(address)) {
                    readAttempted = true;
                    const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                        text?: string;
                    } | null;
                    if (r && typeof r.text === 'string') r.text = await this.closeLimitMenu(address, r.text, null, timeoutMs);
                    if (typeof r?.text === 'string') lastScreen = r.text;
                    if (r && waitsOnPerson(r.text ?? '') && !pickerOpen(r.text ?? '') && !goalPromptOpen(r.text ?? ''))
                        throw new HerdrRpcError('agent_blocked', 'The agent is waiting on a choice: answer the question on screen first.');
                }
                // A picker of omp's left open (the model chip sends a bare
                // /model) would take the message as its search: close it.
                const term = await this.terminal(address).catch(() => null);
                const agent = term ? this.agentOf(term) : null;
                const size = term ? { cols: term.cols ?? 80, rows: term.rows ?? 24 } : { cols: 80, rows: 24 };
                for (let i = 0; term && isPiAgent(this.agentOf(term)) && i < 3; i++) {
                    readAttempted = true;
                    const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                        text?: string;
                    } | null;
                    if (!r) {
                        lastScreen = null;
                        break;
                    }
                    lastScreen = typeof r.text === 'string' ? r.text : null;
                    if (!pickerOpen(r.text ?? '')) break;
                    await this.client.type(address, '\x1b', size);
                    lastScreen = null;
                    readAttempted = false;
                    await sleep(150);
                }
                if (term && agent === 'codex') {
                    if (!readAttempted) {
                        readAttempted = true;
                        const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                            text?: string;
                        } | null;
                        if (r) lastScreen = r.text ?? '';
                    }
                    if (lastScreen !== null) lastScreen = await this.closeGoalPrompt(address, lastScreen, size, timeoutMs);
                }
                const text = String(params.text ?? '');
                const clearDraft = async (screen: string, skipIfHolds: boolean) => {
                    if (skipIfHolds && composerHolds(screen, text)) return;
                    const draft = composerDraft(agent, screen);
                    if (!draft) return;
                    const piSlash = isPiAgent(agent) && draft.startsWith('/');
                    await this.client.type(address, clearDraftBytes(draft, piSlash), size);
                    await sleep(80);
                };
                // A one-line slash command is typed, not pasted: Claude Code
                // wraps a paste in <pasted_content>, and the command never
                // ran (submit.ts). Exception: pi triggers argument autocomplete
                // on typed "/model …" and "/thinking …" and swallows Enter;
                // pi's handlePaste cancels autocomplete and inserts atomically
                // (Discord: Taichi94).
                if (term && typedSlashCommand(text)) {
                    let screen = lastScreen;
                    if (screen === null && !readAttempted) {
                        const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                            text?: string;
                        } | null;
                        if (r) screen = r.text ?? '';
                    }
                    if (screen !== null) screen = await this.closeLimitMenu(address, screen, size, timeoutMs);
                    if (screen !== null && waitsOnPerson(screen))
                        throw new HerdrRpcError('agent_blocked', 'The agent is waiting on a choice: answer the question on screen first.');
                    if (screen !== null) await clearDraft(screen, false);
                    if (isPiAgent(agent)) {
                        await this.client.type(address, `\x1b[200~${text}\x1b[201~`, size);
                        await sleep(TYPED_SLASH_GAP_MS);
                        await this.client.type(address, '\r', size);
                        this.typedAt.set(address, Date.now());
                        if (hasSlashArg(text)) {
                            for (let attempt = 0; attempt < 2; attempt++) {
                                await sleep(250);
                                const after = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                                    text?: string;
                                } | null;
                                if (!after || !piComposerHolds(after.text ?? '', text)) break;
                                await this.client.type(address, '\r', size);
                                this.typedAt.set(address, Date.now());
                            }
                        }
                        return { typed: true };
                    }
                    await this.client.type(address, text, size);
                    await sleep(TYPED_SLASH_GAP_MS);
                    await this.client.type(address, '\r', size);
                    this.typedAt.set(address, Date.now());
                    if (agent === 'codex') {
                        const cmd = text.trim().toLowerCase();
                        if (cmd === '/new' || cmd === '/clear') {
                            const sid = this.sessionOf(term, 'codex')?.value;
                            if (sid) this.clearCodexSession(address, sid);
                        }
                    }
                    return { typed: true };
                }
                const submitIo = {
                    read: async () =>
                        ((await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs)) as { text?: string } | null)?.text ?? null,
                    enter: async () => {
                        const t = await this.terminal(address);
                        await this.client.type(address, '\r', { cols: t.cols ?? 80, rows: t.rows ?? 24 });
                        this.typedAt.set(address, Date.now());
                    },
                    sleep: async (ms: number) => {
                        await sleep(ms);
                    },
                };
                // Grok Build on a Windows console takes a paste's line breaks
                // as Enter, one message a line (X: @lingran7031): a message of
                // several lines is typed, Alt+Enter between its lines, then
                // Enter (submit.ts consoleLines).
                if (term && this.readsKeys(term) && breaksLine(text) && text.trim()) {
                    let screen = lastScreen;
                    if (screen === null && !readAttempted) {
                        const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                            text?: string;
                        } | null;
                        if (r) screen = r.text ?? '';
                    }
                    if (screen !== null) screen = await this.closeLimitMenu(address, screen, size, timeoutMs);
                    if (screen !== null && waitsOnPerson(screen))
                        throw new HerdrRpcError('agent_blocked', 'The agent is waiting on a choice: answer the question on screen first.');
                    await this.client.type(address, consoleLines(text), size);
                    await sleep(TYPED_SLASH_GAP_MS);
                    await this.client.type(address, '\r', size);
                    this.typedAt.set(address, Date.now());
                    const pressed = await ensureSubmitted(submitIo, text, SUBMIT_SETTLE_MS);
                    return pressed ? { typed: true, started: true } : { typed: true };
                }
                // Clear any partial user-typed CLI draft sitting in the terminal's composer
                // so the incoming GUI message is not concatenated onto it (Discord: inaction).
                if (term && text.trim() && (agent === 'claude' || agent === 'codex' || isPiAgent(agent))) {
                    let screen = lastScreen;
                    if (screen === null && !readAttempted) {
                        const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                            text?: string;
                        } | null;
                        if (typeof r?.text === 'string') screen = r.text;
                    }
                    if (screen !== null) await clearDraft(screen, true);
                }
                let sent: { started?: boolean } | null;
                try {
                    sent = (await this.client.call('terminal.send', { terminal: address, text }, timeoutMs)) as { started?: boolean } | null;
                } catch (err) {
                    // The old herdr's code for an agent waiting on its own question.
                    if (!(err instanceof HerdrRpcError && err.code === 'blocked')) throw err;
                    // hc goes by what the agent last said of itself: Claude
                    // Code says it is blocked when it asks, and may say
                    // nothing more once answered, so every message after was
                    // refused with no question left to answer (Discord: Ray,
                    // 2026-12-10). With no question on its screen it waits
                    // on nobody: typed anyway.
                    const r = (await this.client.call('terminal.read', { terminal: address, lines: 0 }, timeoutMs).catch(() => null)) as {
                        text?: string;
                    } | null;
                    if (r && typeof r.text === 'string') r.text = await this.closeLimitMenu(address, r.text, size, timeoutMs);
                    if (!r || typeof r.text !== 'string' || waitsOnPerson(r.text)) throw new HerdrRpcError('agent_blocked', err.message);
                    sent = (await this.client.call('terminal.send', { terminal: address, text, force: true }, timeoutMs)) as { started?: boolean } | null;
                }
                // The agent never started (hc watched for it), or doesn't
                // say: the Enter after the paste may have been lost while
                // the paste was still going in (images Claude was still
                // reading, a long paste, an Enter turned newline), and the
                // message sits in its input box. Press Enter again while
                // it does; fail if it never goes (submit.ts).
                if (sent?.started !== true) {
                    const pressed = await ensureSubmitted(
                        submitIo,
                        text,
                        // hc gave it a moment already when it says it didn't start.
                        sent?.started === false ? 0 : SUBMIT_SETTLE_MS
                    );
                    if (pressed) return { ...sent, started: true };
                }
                return sent;
            }

            case 'tab.create': {
                const space = await this.findSpace(String(params.workspace_id ?? ''));
                const asked = typeof params.cwd === 'string' && params.cwd ? params.cwd : null;
                const { far, folder } = await this.tabCreateTarget(space);
                const spaceDir = typeof folder === 'string' && /^[/~]/.test(folder) ? folder : null;
                const address = far
                    ? await this.openShell(space.id, (asked && /^[/~]/.test(asked) ? asked : spaceDir || far.cwd) || '~', far.name)
                    : await this.openShellUnder(space.id, asked ?? (folder || this.home), params.parent_pane);
                return { tab: { workspace_id: coreId(space.id) }, root_pane: { pane_id: coreId(address) } };
            }

            case 'workspace.create': {
                const cwd = typeof params.cwd === 'string' && params.cwd ? params.cwd : this.home;
                const id = `sp${hex()}`;
                await this.editLayout(spaces => {
                    spaces.push({ id, folder: cwd, name: typeof params.label === 'string' ? params.label : '', tabs: [] });
                });
                const address = await this.openShellUnder(id, cwd, params.parent_pane);
                return { workspace: { workspace_id: coreId(id) }, root_pane: { pane_id: coreId(address) } };
            }

            case 'tab.rename': {
                const { space } = await this.findTab(String(params.tab_id ?? ''));
                const listed = await this.listedTabs(space, fromCoreId(String(params.tab_id)));
                return this.editLayout(spaces => {
                    listed(spaces);
                    for (const s of spaces) for (const t of s.tabs ?? []) if (t.id === fromCoreId(String(params.tab_id))) t.name = String(params.label ?? '');
                    return { ok: true };
                });
            }

            case 'workspace.rename': {
                const space = await this.findSpace(String(params.workspace_id ?? ''));
                return this.editLayout(spaces => {
                    const name = String(params.label ?? '');
                    const inWindow = spaces.filter(s => s.id === fromCoreId(String(params.workspace_id)));
                    for (const s of inWindow) s.name = name;
                    // One only its terminals name: a workspace of another
                    // computer. The window has no place for its name, so it is
                    // given one; the rename had said ok and changed nothing
                    // (Discord: kars).
                    if (!inWindow.length) spaces.push({ ...space, name });
                    return { ok: true };
                });
            }

            case 'tab.move': {
                const { space } = await this.findTab(String(params.tab_id ?? ''));
                const listed = await this.listedTabs(space, fromCoreId(String(params.tab_id)));
                return this.editLayout(spaces => {
                    listed(spaces);
                    const s = spaces.find(x => x.id === space.id);
                    const from = s?.tabs?.findIndex(t => t.id === fromCoreId(String(params.tab_id))) ?? -1;
                    if (s?.tabs && from >= 0) s.tabs = moveTo(s.tabs, from, Number(params.insert_index) || 0);
                    return { ok: true };
                });
            }

            case 'workspace.move':
                await this.findSpace(String(params.workspace_id ?? ''));
                return this.editLayout(spaces => {
                    const from = spaces.findIndex(s => s.id === fromCoreId(String(params.workspace_id)));
                    const moved = moveTo(spaces, from, Number(params.insert_index) || 0);
                    spaces.splice(0, spaces.length, ...moved);
                    return { ok: true };
                });

            case 'tab.close': {
                const { tab } = await this.findTab(String(params.tab_id ?? ''));
                await this.closeTerminals(terminalsIn(tab.root), spaces => {
                    for (const s of spaces) s.tabs = (s.tabs ?? []).filter(t => t.id !== tab.id);
                    spaces.splice(0, spaces.length, ...spaces.filter(s => s.tabs?.length));
                });
                return { ok: true };
            }

            case 'workspace.close': {
                const space = await this.findSpace(String(params.workspace_id ?? ''));
                const inTabs = (space.tabs ?? []).flatMap(t => terminalsIn(t.root));
                const labeled = (await this.spaceTerminals(space.id)).map(t => t.address).filter(a => !inTabs.includes(a));
                await this.closeTerminals(
                    [...inTabs, ...labeled],
                    spaces => void spaces.splice(0, spaces.length, ...spaces.filter(s => s.id !== space.id))
                );
                return { ok: true };
            }
        }
        throw new HerdrRpcError('method_not_found', `${method} is not available for Herdr.app panes`);
    }

    /**
     * The session the pi in `pane` was started on here, while it is the pi
     * that came up then and still in it: once it moves on (`/new`, or its
     * label moved), the files say where it is.
     */
    private piLaunchedAs(pane: string, pid: number | null, had: string | undefined): string | null {
        const l = this.piLaunched.get(pane);
        if (!l) return null;
        if (l.pid === null) {
            // Never up at all.
            if (Date.now() - l.at > PI_LAUNCH_MS) this.piLaunched.delete(pane);
            if (!pid || pid === l.shell) return null;
            l.pid = pid;
        }
        if (had === l.id) l.held = true;
        if (l.pid !== pid || this.piLeft.get(pane)?.id === l.id || (l.held && had !== l.id)) {
            this.piLaunched.delete(pane);
            return null;
        }
        return l.id;
    }

    /**
     * Types the agent's command at the pane's shell and waits until the
     * agent is up, as herdr's `agent.start` does. The name it is given
     * answers `agent.prompt` afterwards.
     */
    private async startAgent(pane: string, params: Record<string, unknown>): Promise<unknown> {
        const kind = String(params.kind ?? '');
        if (!/^[\w-]+$/.test(kind)) throw new HerdrRpcError('invalid_params', 'kind is required');
        let t = await this.terminal(pane);
        const localMac = (this.options.platform ?? process.platform) === 'darwin' && !machineOf(pane) && t.keep;
        if (localMac) await this.options.beforeLocalShell?.();
        // The words herdr uses, which the phone and the restart wait out.
        if (!isShell(t) || this.agentOf(t)) throw new HerdrRpcError('invalid_state', `pane ${coreId(pane)} is not an available shell${runningWhy(t, this.agentOf(t))}`);
        const args = Array.isArray(params.args) ? params.args.map(String) : [];
        await this.waitForShellPrompt(pane);
        if (localMac) {
            t = await handoffShell(pane, t, {
                client: this.client,
                shell: current => isShell(current) && !this.agentOf(current) && !current.foreground?.argv?.some(a => a.endsWith('/alma-rest.sh')),
                waitForPrompt: () => this.waitForShellPrompt(pane, 8_000),
            });
        }
        const session = isPiAgent(kind) ? launchedPiSession(kind, args) : null;
        if (session) {
            this.piLaunched.set(pane, { id: session, at: Date.now(), shell: t.foreground?.pid ?? t.pid ?? null, pid: null, held: false });
            const labelValue = `${kind}:id:${session}`;
            if (t.labels?.[SESSION_LABEL] !== labelValue) {
                this.client.call('terminal.label', { terminal: pane, labels: { [SESSION_LABEL]: labelValue } }, 2_000).catch(() => {});
            }
        } else this.piLaunched.delete(pane);
        const reqPerm = parsePermissionMode(params.permission_mode);
        if (kind === 'pi') {
            const piPerm = parsePermissionMode(reqPerm ?? (hasExplicitPermissionFlag(kind, args) ? permissionModeFromArgs(kind, args) : undefined));
            if (piPerm) {
                if (!machineOf(pane)) writePiPermissionMode(pane, piPerm, this.home);
                await this.client.call('terminal.label', { terminal: pane, labels: { [PI_PERMISSION_LABEL]: piPerm } }, 1_000).catch(() => {});
            }
        }
        // What the screen said before: a "command not found" already there is an older one.
        const before = (await this.screenText(pane)) ?? '';
        const missingBefore = commandNotFound(before, kind).length;
        const conflictsBefore = argConflict(before).length;
        const goalAsk = kind === 'codex' ? this.goalAskFor(pane, args) : 0;
        await this.client.type(pane, [kind, ...args].map(shellQuote).join(' ') + '\r', { cols: t.cols ?? 80, rows: t.rows ?? 24 });
        if (supportsPermissionMode(kind)) {
            let startedMode: HerdrObservedPermissionMode | undefined =
                reqPerm ?? (kind !== 'pi' || hasExplicitPermissionFlag(kind, args) ? permissionModeFromArgs(kind, args) : undefined);
            if (kind === 'claude' && !machineOf(pane) && (!startedMode || startedMode === 'ask') && !hasExplicitPermissionFlag('claude', args)) {
                const sm = this.claudeSettingsPerm(t.foreground?.cwd || t.cwd || '');
                if (sm) startedMode = sm;
            }
            if (startedMode) this.setStartedPermissionMode(pane, startedMode);
        }
        if (typeof params.name === 'string' && params.name) this.started.set(params.name, pane);
        const deadline = Date.now() + (Number(params.timeout_ms) || 30_000);
        const shellPid = t.foreground?.pid ?? t.pid ?? 0;
        const canFastFail = !this.shellHidesChildren && !isWindowsShell(t);
        let exitedScreen: string | null = null;
        let seenAt = 0;
        for (let round = 1; Date.now() < deadline; round++) {
            await sleep(250);
            if (this.shellHidesChildren) await this.refreshProcesses();
            const now = await this.terminal(pane).catch(() => null);
            if (!now || !this.agentOf(now)) {
                // The shell has no such command (an agent this computer has, asked
                // for on another machine): say so now, in its words, not in 30 s.
                if (round % 4 === 0) {
                    const screen = (await this.screenText(pane)) ?? '';
                    const missing = commandNotFound(screen, kind);
                    if (missing.length > missingBefore) throw new HerdrRpcError('agent_not_found', `${kind} isn't installed there: ${missing[missing.length - 1]}`);
                    const conflicts = argConflict(screen);
                    if (conflicts.length > conflictsBefore) throw new HerdrRpcError('invalid_args', `${kind} rejected launch arguments (check your shell alias or wrapper): ${conflicts[conflicts.length - 1]}`);
                    if (
                        canFastFail &&
                        now &&
                        isShell(now) &&
                        (shellPid === 0 || (now.foreground?.pid ?? now.pid ?? 0) === shellPid) &&
                        startReturnedToShell(before, screen, kind)
                    ) {
                        if (exitedScreen === screen) {
                            const detailScreen = (await this.screenText(pane, 80)) ?? screen;
                            const detail = startFailureDetail(before, detailScreen, kind);
                            throw new HerdrRpcError('timeout', `${kind} didn't start` + (detail ? `: ${detail.slice(0, 200)}` : ''));
                        }
                        exitedScreen = screen;
                    } else {
                        exitedScreen = null;
                    }
                }
                continue;
            }
            // Up once it reports a status, or after a moment if it never does.
            seenAt ||= Date.now();
            if (now.status?.state || Date.now() - seenAt > 2_500) {
                if (goalAsk) this.goalAsk.set(pane, Date.now() + goalAsk);
                else this.goalAsk.delete(pane);
                return { agent: { name: params.name ?? null, pane_id: coreId(pane) } };
            }
        }
        const detailScreen = (await this.screenText(pane, 80)) ?? '';
        const detail = startFailureDetail(before, detailScreen, kind);
        throw new HerdrRpcError('timeout', `${kind} didn't start` + (detail ? `: ${detail.slice(0, 200)}` : ''));
    }

    /** The pane's screen as text; null when it can't be read. */
    private async screenText(pane: string, lines = 0): Promise<string | null> {
        const r = (await this.client.call('terminal.read', { terminal: pane, lines }, 3_000).catch(() => null)) as { text?: string } | null;
        return r ? (r.text ?? '') : null;
    }

    /**
     * Waits, up to a moment, for a new shell to be at its prompt: its screen
     * still for half a second and ending like a prompt (or still for 3 s),
     * and not asking a yes/no question. Typed sooner, the command can go to
     * what the startup reads ("[oh-my-zsh] Would you like to update? [Y/n]"
     * takes its first letter and the shell runs `laude`). Otherwise refused
     * with the words the caller asks again on; a question is the person's to
     * answer, in the terminal.
     */
    private async waitForShellPrompt(pane: string, timeout = 2_000): Promise<void> {
        const until = Date.now() + timeout;
        for (;;) {
            const r = (await this.client.call('terminal.read', { terminal: pane, lines: 0 }, 3_000).catch(() => null)) as { text?: string } | null;
            if (!r) return; // A core that can't read the screen gets the command typed, as before.
            const text = r.text ?? '';
            const now = Date.now();
            const seen = this.shellScreens.get(pane);
            const since = seen && seen.text === text ? seen.since : now;
            this.shellScreens.set(pane, { text, since });
            const question = shellQuestion(text);
            const still = now - since;
            if (!question && text.trim() && (still >= 3_000 || (still >= 500 && looksLikeShellPrompt(text)))) {
                this.shellScreens.delete(pane);
                return;
            }
            if (now >= until) {
                const why = question ? `: the shell asks "${question.slice(0, 120)}"` : !text.trim() ? ': its screen is still blank' : ": its screen hasn't settled at a prompt";
                throw new HerdrRpcError('invalid_state', `pane ${coreId(pane)} is not an available shell${why}`);
            }
            await sleep(150);
        }
    }
}

/** Whether a call is for one of herdr-core's panes, tabs or workspaces. */
export function isCoreCall(params: unknown, started: (name: string) => boolean = () => false): boolean {
    const p = (params ?? {}) as Record<string, unknown>;
    if ([p.pane_id, p.tab_id, p.workspace_id].some(isCoreId)) return true;
    return isCoreId(p.target) || (typeof p.target === 'string' && started(p.target));
}

export { isCoreId };

/** The session id in a pi/omp `agent.start` arg list (`--session`, plus `--resume` for omp), normalizing session file paths to their id. */
function launchedPiSession(kind: PiAgent, args: readonly string[]): string | null {
    const flags = kind === 'omp' ? ['--session', '--resume'] : ['--session'];
    for (let i = 0; i < args.length; i++) {
        const w = args[i];
        const eq = w.indexOf('=');
        const flag = eq >= 0 ? w.slice(0, eq) : w;
        if (!flags.includes(flag)) continue;
        const raw = eq >= 0 ? w.slice(eq + 1) : args[i + 1];
        if (!raw || raw.startsWith('-')) return null;
        const base = raw.split(/[/\\]/).pop() ?? raw;
        return piSessionFileName(base)?.id ?? raw;
    }
    return null;
}

/** The Claude session a terminal's labels keep from an earlier look, with the process it was found under. */
function labelledClaude(t: CoreTerminal): { fg: number; id: string } | null {
    const m = t.labels?.[SESSION_LABEL]?.match(/^claude:id:(.+)$/);
    const fg = Number(t.labels?.[CLAUDE_FG_LABEL]);
    return m && Number.isInteger(fg) && fg > 0 ? { fg, id: m[1] } : null;
}

function pidAlive(pid: number): boolean {
    if (!pid) return false;
    try {
        process.kill(pid, 0);
        return true;
    } catch (err) {
        // EPERM: it runs, as another user.
        return (err as NodeJS.ErrnoException).code === 'EPERM';
    }
}

/**
 * Whether a terminal's title changed in its words, not just a spinner's
 * frame. agy and Claude Code turn a spinner in the title several times a
 * second while they work; on Windows each turn asked for the process list
 * (a PowerShell over WMI) every 750ms, one on top of another, and the
 * computer slowed to a hang (X: @soidasoidakenvx).
 */
export function titleProgramChanged(before: unknown, after: unknown): boolean {
    return titleWords(before) !== titleWords(after);
}

function titleWords(v: unknown): string {
    return (typeof v === 'string' ? v : '')
        .split(/[^\p{L}\p{N}]+/u)
        .filter(Boolean)
        .join(' ');
}
