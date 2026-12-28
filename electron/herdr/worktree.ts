import { execFile, execFileSync } from 'child_process';
import fs from 'fs';
import path from 'path';
import { adjectives, animals, uniqueNamesGenerator } from 'unique-names-generator';
import type { GitPrefs } from '../gitPrefs';
import type { MachineExec } from './core-machine';
import { wslGuestFolder } from './files';

/**
 * Herdr chats in a git worktree of their own: a new tab or workspace asked
 * for with `worktree: true` gets a fresh branch checked out under
 * ~/alma/worktrees/<repo>/<name> (as Alma's own chats do, server.ts), and
 * opens there. herdr's worktree.create isn't in Herdr Core, which takes the
 * new workspaces when it runs, so git is run here, on the computer the
 * workspace is on: this one, a WSL distro of it, or another machine of hc.
 */

/** What a workspace remembers: whether new chats in it get a worktree, and the branch they start from. */
export interface WorktreeSetting {
    on: boolean;
    /** null: the remote's default branch, else this computer's HEAD. "HEAD": the branch checked out. */
    base: string | null;
}

interface Kept extends WorktreeSetting {
    /** The workspace's folder when it was set: a workspace opened again in it starts with the same choice. */
    folder?: string;
    at: number;
}

const MAX_KEPT = 500;

export class HerdrWorktreeSettings {
    private kept: Record<string, Kept>;

    constructor(private readonly file: string) {
        this.kept = HerdrWorktreeSettings.read(file);
    }

    /** The workspace's setting, else the newest one kept for its folder. */
    get(workspaceId: string | null | undefined, folder?: string | null): WorktreeSetting | null {
        const own = workspaceId ? this.kept[workspaceId] : undefined;
        if (own) return { on: own.on, base: own.base };
        if (!folder) return null;
        const key = folderKey(folder);
        let best: Kept | null = null;
        for (const k of Object.values(this.kept)) if (k.folder && folderKey(k.folder) === key && (!best || k.at > best.at)) best = k;
        return best ? { on: best.on, base: best.base } : null;
    }

    set(workspaceId: string, patch: Partial<WorktreeSetting>, folder?: string | null): WorktreeSetting {
        const was = this.get(workspaceId, folder) ?? { on: false, base: null };
        const next: Kept = {
            on: typeof patch.on === 'boolean' ? patch.on : was.on,
            base: patch.base === undefined ? was.base : normalizeBase(patch.base),
            folder: folder || this.kept[workspaceId]?.folder,
            // Strictly newer than any kept, so the folder's newest choice is this one.
            at: Math.max(Date.now(), ...Object.values(this.kept).map(k => k.at + 1)),
        };
        if (!next.folder) delete next.folder;
        this.kept[workspaceId] = next;
        const ids = Object.keys(this.kept);
        if (ids.length > MAX_KEPT) {
            ids.sort((a, b) => this.kept[a].at - this.kept[b].at);
            for (const id of ids.slice(0, ids.length - MAX_KEPT)) delete this.kept[id];
        }
        this.save();
        return { on: next.on, base: next.base };
    }

    /** A closed workspace's own entry goes; its folder's choice stays with the newest workspace there. */
    forget(workspaceId: string): void {
        if (!this.kept[workspaceId]) return;
        delete this.kept[workspaceId];
        this.save();
    }

    private save(): void {
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            fs.writeFileSync(this.file, JSON.stringify(this.kept));
        } catch {
            /* kept for this run only */
        }
    }

    private static read(file: string): Record<string, Kept> {
        try {
            const v: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
            const out: Record<string, Kept> = {};
            if (v && typeof v === 'object' && !Array.isArray(v)) {
                for (const [id, raw] of Object.entries(v as Record<string, Record<string, unknown>>)) {
                    if (!raw || typeof raw !== 'object') continue;
                    out[id] = {
                        on: raw.on === true,
                        base: normalizeBase(raw.base),
                        ...(typeof raw.folder === 'string' && raw.folder ? { folder: raw.folder } : {}),
                        at: typeof raw.at === 'number' ? raw.at : 0,
                    };
                }
            }
            return out;
        } catch {
            return {};
        }
    }
}

function folderKey(f: string): string {
    const t = f.length > 1 ? f.replace(/[\\/]+$/, '') : f;
    return process.platform === 'win32' || process.platform === 'darwin' ? t.toLowerCase() : t;
}

/** A base branch as given: trimmed, empty → null; refuses what git could read as an option. */
export function normalizeBase(v: unknown): string | null {
    if (typeof v !== 'string') return null;
    const t = v.trim();
    if (!t) return null;
    if (t.startsWith('-') || /[\s~^:?*[\\\0]|\.\.|@\{/.test(t)) throw new WorktreeError('invalid_params', `“${t}” isn’t a branch name.`);
    return t;
}

export class WorktreeError extends Error {
    constructor(
        readonly code: 'invalid_params' | 'not_git' | 'no_folder' | 'bad_base' | 'git_failed' | 'unsupported',
        message: string
    ) {
        super(message);
    }
}

/**
 * The script that makes the worktree, run with sh on the computer the
 * folder is on: `sh -c SCRIPT sh <cwd> <base> <names…>`. The start point is
 * found as fetchAndGetLatestRef (gitService.ts) finds it, without a second
 * fetch within a minute of the last or asking the remote for a default
 * branch it already named (each a round trip of seconds); the first name
 * free as both a folder and a branch is taken. It prints
 * `OK\t<path>\t<branch>\t<prefix>`, prefix being where cwd is in the repo,
 * or `ERR\t<code>\t<detail>`; before that, `STEP\t<step>\t<detail>` as it
 * goes (WorktreeStep), for the page that waits on it.
 */
export const WORKTREE_SCRIPT = `
export GIT_TERMINAL_PROMPT=0 GIT_ASKPASS=true SSH_ASKPASS=true GCM_INTERACTIVE=never
cd "$1" 2>/dev/null || { printf 'ERR\\tno_folder\\t%s\\n' "$1"; exit 0; }
git rev-parse --show-toplevel >/dev/null 2>&1 || { printf 'ERR\\tnot_git\\t%s\\n' "$1"; exit 0; }
prefix=$(git rev-parse --show-prefix 2>/dev/null)
cd "$(git rev-parse --show-toplevel)" || exit 0
common=$(cd "$(git rev-parse --git-common-dir)" && pwd -P)
case "$common" in */.git) repo=$(basename "$(dirname "$common")") ;; *) repo=$(basename "$common" .git) ;; esac
printf 'STEP\\trepo\\t%s\\n' "$repo"
base=$2
shift 2
remote=$({ [ -n "$ALMA_GIT_REMOTE" ] && git remote 2>/dev/null | grep -Fx -e "$ALMA_GIT_REMOTE"; } || git remote 2>/dev/null | grep -x origin || git remote 2>/dev/null | head -n 1)
want=
if [ -z "$base" ]; then
  if [ "$ALMA_GIT_BASE" = HEAD ]; then base=HEAD; else want=$ALMA_GIT_BASE; fi
fi
start=HEAD
if [ "$base" = HEAD ] || [ "$base" = head ]; then
  start=HEAD
elif [ -n "$remote" ]; then
  fh=$(git rev-parse --git-path FETCH_HEAD 2>/dev/null)
  if [ -z "$fh" ] || [ -z "$(find "$fh" -mmin -1 2>/dev/null)" ]; then
    printf 'STEP\\tfetch\\t%s\\n' "$remote"
    git fetch --quiet "$remote" >/dev/null 2>&1 </dev/null
  fi
  if [ -n "$base" ]; then
    if git rev-parse --verify --quiet "refs/remotes/$remote/$base" >/dev/null; then start="$remote/$base"
    elif git rev-parse --verify --quiet "$base^{commit}" >/dev/null; then start=$base
    else printf 'ERR\\tbad_base\\t%s\\n' "$base"; exit 0; fi
  elif [ -n "$want" ] && git rev-parse --verify --quiet "refs/remotes/$remote/$want" >/dev/null; then start="$remote/$want"
  elif [ -n "$want" ] && git rev-parse --verify --quiet "$want^{commit}" >/dev/null; then start=$want
  else
    def=$(git symbolic-ref --quiet --short "refs/remotes/$remote/HEAD" 2>/dev/null)
    if [ -z "$def" ]; then
      git remote set-head "$remote" --auto >/dev/null 2>&1 </dev/null
      def=$(git symbolic-ref --quiet --short "refs/remotes/$remote/HEAD" 2>/dev/null)
    fi
    if [ -n "$def" ]; then start=$def
    else
      for b in main master; do
        if git rev-parse --verify --quiet "refs/remotes/$remote/$b" >/dev/null; then start="$remote/$b"; break; fi
      done
    fi
  fi
elif [ -n "$base" ]; then
  git rev-parse --verify --quiet "$base^{commit}" >/dev/null || { printf 'ERR\\tbad_base\\t%s\\n' "$base"; exit 0; }
  start=$base
elif [ -n "$want" ] && git rev-parse --verify --quiet "$want^{commit}" >/dev/null; then start=$want
fi
printf 'STEP\\tbase\\t%s\\n' "$start"
dir="\${ALMA_WORKTREES_DIR:-$HOME/alma/worktrees}/$repo"
pre=$ALMA_GIT_BRANCH_PREFIX
up=$pre
while [ "$up" != "\${up%/*}" ]; do
  up=\${up%/*}
  git show-ref --verify --quiet "refs/heads/$up" && pre=
done
for name in "$@"; do
  [ -e "$dir/$name" ] && continue
  case "$name" in "$pre"*) branch=$name ;; *) branch=$pre$name ;; esac
  git show-ref --verify --quiet "refs/heads/$branch" && continue
  show="$dir/$name"
  if [ -n "$HOME" ]; then case "$show" in "$HOME"/*) show="~\${show#"$HOME"}" ;; esac; fi
  printf 'STEP\\tdir\\t%s\\n' "$show"
  mkdir -p "$dir" || { printf 'ERR\\tgit_failed\\tcannot make %s\\n' "$dir"; exit 0; }
  printf 'STEP\\tbranch\\t%s\\n' "$branch"
  if out=$(git worktree add --quiet -b "$branch" "$dir/$name" "$start" 2>&1 </dev/null); then
    printf 'OK\\t%s\\t%s\\t%s\\n' "$dir/$name" "$branch" "$prefix"
  else
    printf 'ERR\\tgit_failed\\t%s\\n' "$(printf '%s' "$out" | tr '\\n\\t' '  ')"
  fi
  exit 0
done
printf 'ERR\\tgit_failed\\tno free name\\n'
`;

/** A few names to try, adjective-animal as Alma's own worktrees are named. */
export function worktreeNames(n = 8): string[] {
    const out = new Set<string>();
    while (out.size < n) out.add(uniqueNamesGenerator({ dictionaries: [adjectives, animals], separator: '-', length: 2, style: 'lowerCase' }).replace(/[^a-z0-9-]/g, ''));
    return [...out];
}

export interface MadeWorktree {
    /** The checkout, as the computer that opens the tab names it. */
    path: string;
    branch: string;
    /** Where to open the tab: the same folder of the repo the chat was asked for in. */
    cwd: string;
}

const shq = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;

/** Reads the script's answer. */
export function parseWorktreeOutput(stdout: string, base: string | null): { path: string; branch: string; prefix: string } {
    const line =
        stdout
            .split(/\r?\n/)
            .reverse()
            .find(l => l.startsWith('OK\t') || l.startsWith('ERR\t')) ?? '';
    const [kind, a = '', b = '', c = ''] = line.split('\t');
    if (kind === 'OK' && a && b) return { path: a, branch: b, prefix: c };
    if (kind === 'ERR') {
        if (a === 'not_git') throw new WorktreeError('not_git', 'This folder isn’t in a git repository, so it can’t have a worktree.');
        if (a === 'no_folder') throw new WorktreeError('no_folder', `The folder ${b} isn’t there.`);
        if (a === 'bad_base') throw new WorktreeError('bad_base', `The repository has no branch “${base ?? b}” to start the worktree from.`);
        throw new WorktreeError('git_failed', `git couldn’t make the worktree: ${b || 'unknown error'}`.trim());
    }
    throw new WorktreeError('git_failed', 'git couldn’t make the worktree.');
}

/** `<root>/<prefix>` in the path style of root (posix, or Windows for a UNC/drive root). */
function joinPrefix(root: string, prefix: string): string {
    const parts = prefix.split('/').filter(Boolean);
    if (!parts.length) return root;
    const sep = /^[A-Za-z]:|^\\\\/.test(root) ? '\\' : '/';
    return root.replace(/[\\/]+$/, '') + sep + parts.join(sep);
}

export interface WorktreeRunner {
    /** Runs the script with its arguments; stdout. onLine, when given, hears each line as it comes. */
    (args: string[], timeoutMs: number, onLine?: (line: string) => void): Promise<string>;
}

/**
 * Where making a worktree is, as the script says: `repo` (the repository's
 * name), `fetch` (the remote being fetched), `base` (the start point),
 * `dir` (the folder being made, ~ for home) and `branch` (the new one).
 */
export interface WorktreeStep {
    step: 'repo' | 'fetch' | 'base' | 'dir' | 'branch';
    detail: string;
}

const STEPS = new Set(['repo', 'fetch', 'base', 'dir', 'branch']);

/** A `STEP` line of the script, else null. */
export function parseWorktreeStep(line: string): WorktreeStep | null {
    const [kind, step = '', detail = ''] = line.replace(/\r$/, '').split('\t');
    if (kind !== 'STEP' || !STEPS.has(step)) return null;
    return { step: step as WorktreeStep['step'], detail };
}

/**
 * Makes a worktree for a chat asked for in `cwd`, on the computer that
 * folder is on: `machine` (another one of hc's), else this one, where a
 * \\wsl.localhost folder is made inside its distro. Windows' own folders
 * need Git for Windows' sh.
 */
export async function makeWorktree(opts: {
    cwd: string;
    base: string | null;
    machine?: string | null;
    exec?: MachineExec | null;
    names?: string[];
    platform?: NodeJS.Platform;
    run?: WorktreeRunner;
    /** Hears each step as the script takes it (not from another machine, whose output comes at the end). */
    onStep?: (step: WorktreeStep) => void;
    /**
     * Where this computer's worktrees go (Settings → "Worktree folder",
     * worktrees-dir.ts), handed to the script as ALMA_WORKTREES_DIR; empty
     * leaves the script its own. Not for another machine or a WSL distro,
     * whose folders this computer's path doesn't name.
     */
    worktreesDir?: string | null;
    git?: GitPrefs;
}): Promise<MadeWorktree> {
    const names = opts.names ?? worktreeNames();
    const platform = opts.platform ?? process.platform;
    const timeoutMs = 90_000;
    let cwd = opts.cwd;
    let toHost = (p: string) => p;
    let run = opts.run;
    if (!run) {
        // SSH and WSL do not inherit this process's environment. Quote each
        // value for the inner shell, then quote the whole script for SSH.
        const { defaultRemote = '', defaultBaseBranch = '', branchPrefix = '' } = opts.git ?? {};
        const vars =
            defaultRemote || defaultBaseBranch || branchPrefix
                ? `ALMA_GIT_REMOTE=${shq(defaultRemote)} ALMA_GIT_BASE=${shq(defaultBaseBranch)} ALMA_GIT_BRANCH_PREFIX=${shq(branchPrefix)}`
                : '';
        const script = vars + WORKTREE_SCRIPT;
        if (opts.machine) {
            if (!opts.exec) throw new WorktreeError('unsupported', 'That computer can’t be reached to make a worktree.');
            const exec = opts.exec;
            const machine = opts.machine;
            run = async (args, ms) => {
                const line = `sh -c ${shq(script)} sh ${args.map(shq).join(' ')}`;
                const r = await exec(machine, line, Math.ceil(ms / 1000));
                return r.stdout.toString('utf8');
            };
        } else if (platform === 'win32') {
            const guest = wslGuestFolder(cwd);
            if (guest) {
                cwd = guest.posix;
                const distro = guest.distro;
                toHost = p => `\\\\wsl.localhost\\${distro}${p.replace(/\//g, '\\')}`;
                run = (args, ms, onLine) => runFile('wsl.exe', ['-d', distro, '-e', 'sh', '-c', script, 'sh', ...args], ms, onLine);
            } else {
                const sh = gitForWindowsSh();
                if (!sh) throw new WorktreeError('unsupported', 'Worktrees on Windows need Git for Windows (its sh.exe).');
                toHost = p => windowsPathOfMsys(p);
                // Forward slashes for Git for Windows' sh: D:/x.
                const env = worktreesDirEnv(opts.worktreesDir?.replace(/\\/g, '/'));
                run = (args, ms, onLine) => runFile(sh, ['-c', script, 'sh', ...args], ms, onLine, env);
            }
        } else {
            const env = worktreesDirEnv(opts.worktreesDir);
            run = (args, ms, onLine) => runFile('sh', ['-c', script, 'sh', ...args], ms, onLine, env);
        }
    }
    const onStep = opts.onStep;
    const onLine = onStep
        ? (line: string) => {
              const s = parseWorktreeStep(line);
              if (!s) return;
              try {
                  onStep(s);
              } catch {
                  /* a listener's trouble isn't the worktree's */
              }
          }
        : undefined;
    const out = await run([cwd, opts.base ?? '', ...names], timeoutMs, onLine);
    const made = parseWorktreeOutput(out, opts.base);
    const p = toHost(made.path);
    return { path: p, branch: made.branch, cwd: joinPrefix(p, made.prefix) };
}

/** ALMA_WORKTREES_DIR=dir over this process's environment, undefined (inherit it) for none. */
export function worktreesDirEnv(dir: string | null | undefined): NodeJS.ProcessEnv | undefined {
    return dir ? { ...process.env, ALMA_WORKTREES_DIR: dir } : undefined;
}

function runFile(file: string, args: string[], timeoutMs: number, onLine?: (line: string) => void, env?: NodeJS.ProcessEnv): Promise<string> {
    return new Promise((resolve, reject) => {
        const child = execFile(file, args, { timeout: timeoutMs, windowsHide: true, maxBuffer: 1 << 20, ...(env ? { env } : {}) }, (err, stdout) => {
            if (err && !stdout) reject(new WorktreeError('git_failed', `git couldn’t make the worktree: ${err.message}`));
            else resolve(String(stdout));
        });
        if (onLine && child.stdout) {
            let held = '';
            child.stdout.on('data', (chunk: Buffer | string) => {
                held += String(chunk);
                let nl: number;
                while ((nl = held.indexOf('\n')) >= 0) {
                    onLine(held.slice(0, nl));
                    held = held.slice(nl + 1);
                }
            });
        }
    });
}

let shSeen: { sh: string | null } | null = null;

/** Git for Windows' sh.exe, next to the git.exe on PATH. */
function gitForWindowsSh(): string | null {
    if (shSeen) return shSeen.sh;
    let sh: string | null = null;
    try {
        const gits = execFileSync('where.exe', ['git'], { timeout: 5000, windowsHide: true, encoding: 'utf8' })
            .split(/\r?\n/)
            .map(s => s.trim())
            .filter(Boolean);
        for (const g of gits) {
            // <Git>\cmd\git.exe or <Git>\bin\git.exe or <Git>\mingw64\bin\git.exe
            let dir = path.win32.dirname(g);
            for (let i = 0; i < 3 && !sh; i++) {
                const c = path.win32.join(dir, 'bin', 'sh.exe');
                if (fs.existsSync(c)) sh = c;
                dir = path.win32.dirname(dir);
            }
            if (sh) break;
        }
    } catch {
        /* no git */
    }
    shSeen = { sh };
    return sh;
}

/** /c/Users/x (MSYS) → C:\Users\x. */
export function windowsPathOfMsys(p: string): string {
    const m = /^\/([a-zA-Z])(\/.*)?$/.exec(p);
    if (m) return `${m[1].toUpperCase()}:${(m[2] ?? '\\').replace(/\//g, '\\')}`;
    return p.replace(/\//g, '\\');
}

/**
 * Whether folders are in a git repository, for the clients' worktree switch:
 * a folder on this computer is looked at once a minute at most (a .git up
 * its path); one on another machine is asked about through hc, and the
 * answer comes later (onChange).
 */
export class GitRepoCache {
    private seen = new Map<string, { at: number; repo: boolean | null }>();

    constructor(
        private readonly onChange: () => void,
        private readonly exec: () => MachineExec | null,
        private readonly ttlMs = 60_000
    ) {}

    isRepo(cwd: string, machine?: string | null): boolean {
        const key = `${machine ?? ''}\0${cwd}`;
        const now = Date.now();
        const s = this.seen.get(key);
        if (s && now - s.at < (s.repo === null ? 5 * 60_000 : machine ? 10 * this.ttlMs : this.ttlMs)) return s.repo === true;
        if (!machine) {
            const repo = hasGitUp(cwd);
            this.seen.set(key, { at: now, repo });
            return repo;
        }
        const exec = this.exec();
        if (!exec) return s?.repo === true;
        // Asked once at a time; the old answer stands meanwhile.
        this.seen.set(key, { at: now, repo: s?.repo ?? null });
        void exec(machine, `git -C ${shq(cwd)} rev-parse --is-inside-work-tree`, 10)
            .then(r => {
                const repo = r.code === 0 && r.stdout.toString().trim() === 'true';
                const was = this.seen.get(key)?.repo;
                this.seen.set(key, { at: Date.now(), repo });
                if (was !== repo) this.onChange();
            })
            .catch(() => {});
        return s?.repo === true;
    }
}

/** A .git (folder or file) in cwd or a folder above it. */
export function hasGitUp(cwd: string): boolean {
    let dir = cwd;
    for (let i = 0; i < 64; i++) {
        try {
            if (fs.existsSync(path.join(dir, '.git'))) return true;
        } catch {
            return false;
        }
        const up = path.dirname(dir);
        if (up === dir) return false;
        dir = up;
    }
    return false;
}
