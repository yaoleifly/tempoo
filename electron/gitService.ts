import { execFile, spawn, type ChildProcess } from 'child_process';
import * as fs from 'fs';
import * as path from 'path';
import { resolveHostIdForPath, buildRemoteGitArgs } from './remote/remoteHostService';
import { realPathWithin } from './pathContainment';
import { wslGitEnv } from './workspaceResolvePath';
import type { GitPrefs } from './gitPrefs';

// Types
export type GitFileStatus = 'modified' | 'added' | 'deleted' | 'renamed' | 'copied' | 'untracked' | 'ignored' | 'conflicted';

export interface GitFileChange {
    path: string;
    status: GitFileStatus;
    staged: boolean;
    originalPath?: string; // For renames
}

export interface GitStatus {
    isGitRepo: boolean;
    branch: string | null;
    upstream: string | null;
    ahead: number;
    behind: number;
    staged: GitFileChange[];
    unstaged: GitFileChange[];
    conflicted: GitFileChange[];
}

export interface GitCommit {
    hash: string;
    shortHash: string;
    message: string;
    author: string;
    authorEmail: string;
    date: string;
    parentHashes: string[];
}

export interface GitBranch {
    name: string;
    current: boolean;
    remote: boolean;
    upstream?: string;
}

export interface GitStash {
    index: number;
    message: string;
    date: string;
}

export interface GitRemote {
    name: string;
    fetchUrl: string;
    pushUrl: string;
}

export interface GitDiff {
    path: string;
    hunks: GitDiffHunk[];
    isBinary: boolean;
    additions: number;
    deletions: number;
}

export interface GitDiffHunk {
    oldStart: number;
    oldLines: number;
    newStart: number;
    newLines: number;
    content: string;
}

// Ends git with the hooks and transports it started.
function killGit(git: ChildProcess): void {
    if (process.platform === 'win32') {
        // taskkill finds the others through git, so git must still be there.
        execFile('taskkill', ['/pid', String(git.pid), '/f', '/t'], { windowsHide: true }, () => git.kill('SIGKILL'));
        return;
    }
    try {
        process.kill(-git.pid!, 'SIGTERM');
    } catch {
        /* already gone */
    }
    git.kill('SIGKILL');
}

// Helper to run git commands with optional allowed exit codes.
// Some commands (e.g. `git diff --no-index`) return exit code 1 when differences exist.
async function runGitWithAllowedExitCodes(cwd: string, args: string[], allowedExitCodes: number[] = [0], timeoutMs?: number): Promise<string> {
    // A cwd that is a registered remote workspace routes git through ssh — the
    // command runs on the host, inside the remote cwd, with identical args.
    const remoteHostId = resolveHostIdForPath(cwd);
    return new Promise((resolve, reject) => {
        const spawnPlan = remoteHostId ? buildRemoteGitArgs(remoteHostId, cwd, args) : { file: 'git', args };
        const hasTimeout = typeof timeoutMs === 'number' && timeoutMs > 0;
        const gitProcess = spawn(spawnPlan.file, spawnPlan.args, {
            // A process group of its own, which killGit ends as a whole.
            detached: hasTimeout && process.platform !== 'win32',
            cwd: remoteHostId ? undefined : cwd,
            env: remoteHostId ? { ...process.env, GIT_TERMINAL_PROMPT: '0' } : wslGitEnv(cwd, { ...process.env, GIT_TERMINAL_PROMPT: '0' }),
        });

        let stdout = '';
        let stderr = '';

        gitProcess.stdout.on('data', data => {
            stdout += data.toString();
        });

        gitProcess.stderr.on('data', data => {
            stderr += data.toString();
        });

        let timeoutHandle: NodeJS.Timeout | null = null;
        if (hasTimeout) {
            timeoutHandle = setTimeout(() => {
                // A process that git's hook left behind can hold these open, and
                // 'close' waits for them. If git itself has ended, it comes now
                // with git's own exit code.
                gitProcess.stdout.destroy();
                gitProcess.stderr.destroy();
                if (gitProcess.exitCode !== null) return;
                killGit(gitProcess);
                reject(new Error(`Git command timed out after ${timeoutMs}ms: git ${args.join(' ')}`));
            }, timeoutMs);
        }

        gitProcess.on('close', code => {
            if (timeoutHandle) {
                clearTimeout(timeoutHandle);
            }

            const exitCode = code ?? -1;
            if (allowedExitCodes.includes(exitCode)) {
                resolve(stdout);
            } else {
                // Some failures (`git commit` with nothing staged) explain
                // themselves on stdout only; keep that over a bare exit code.
                reject(new Error(stderr.trim() || stdout.trim() || `Git command failed with code ${exitCode}`));
            }
        });

        gitProcess.on('error', err => {
            if (timeoutHandle) {
                clearTimeout(timeoutHandle);
            }
            reject(err);
        });
    });
}

async function runGit(cwd: string, args: string[], timeoutMs?: number): Promise<string> {
    return runGitWithAllowedExitCodes(cwd, args, [0], timeoutMs);
}

// Check if directory is a git repository
export async function isGitRepo(workspacePath: string): Promise<boolean> {
    try {
        await runGit(workspacePath, ['rev-parse', '--git-dir']);
        return true;
    } catch {
        return false;
    }
}

// Common gitignore patterns
const DEFAULT_GITIGNORE = `# Alma
.alma-attachments/
.alma-snapshots/

# Dependencies
node_modules/
.pnpm-store/
.yarn/

# Build outputs
dist/
build/
out/
.next/
.nuxt/
.output/
.svelte-kit/
.vite/
.turbo/

# IDE and editors
.idea/
.vscode/
*.swp
*.swo
*~

# OS files
.DS_Store
Thumbs.db

# Environment files
.env
.env.local
.env.*.local

# Logs
*.log
npm-debug.log*
yarn-debug.log*
yarn-error.log*
pnpm-debug.log*

# Cache
.cache/
.parcel-cache/
.eslintcache
.prettiercache

# Test coverage
coverage/

# Python
__pycache__/
*.py[cod]
.venv/
venv/
*.egg-info/
.pytest_cache/
.mypy_cache/
.ruff_cache/

# Rust / Java build
target/

# Temporary files
tmp/
temp/
*.tmp
`;

// The individual pattern lines of DEFAULT_GITIGNORE (comments/blanks stripped).
// Used to backfill a .gitignore that already exists when `git init` runs — e.g.
// the one Alma's snapshot service seeds with just `.alma-snapshots` during normal
// use — so the common defaults (node_modules/, dist/, …) don't get left out.
const DEFAULT_GITIGNORE_ENTRIES = DEFAULT_GITIGNORE.split('\n')
    .map(line => line.trim())
    .filter(line => line.length > 0 && !line.startsWith('#'));

// Append the given entries to a workspace's .gitignore when they are not already
// present (creating the file if needed). Entries are matched ignoring a trailing
// slash, so ".alma-attachments" and ".alma-attachments/" are treated as the same.
export function ensureGitignoreEntries(workspacePath: string, entries: string[], header = '# Alma'): void {
    const gitignorePath = path.join(workspacePath, '.gitignore');
    let content = '';
    try {
        content = fs.readFileSync(gitignorePath, 'utf-8');
    } catch {
        // .gitignore doesn't exist yet
    }

    const existing = new Set<string>();
    for (const line of content.split('\n')) {
        const normalized = line.trim().replace(/\/+$/, '');
        if (normalized) existing.add(normalized);
    }

    const missing = entries.filter(entry => !existing.has(entry.trim().replace(/\/+$/, '')));
    if (missing.length === 0) return;

    const separator = content.length === 0 ? '' : content.endsWith('\n') ? '\n' : '\n\n';
    fs.writeFileSync(gitignorePath, `${content}${separator}${header}\n${missing.join('\n')}\n`, 'utf-8');
}

// Initialize a new git repository
export async function initRepo(workspacePath: string): Promise<void> {
    await runGit(workspacePath, ['init']);

    // Seed a sensible .gitignore. A .gitignore often already exists by the time
    // "Init Git Repo" runs — Alma's snapshot service creates one containing just
    // `.alma-snapshots` on the first snapshot. In that case don't clobber the
    // user's file, but do backfill the common defaults (node_modules/, dist/, …)
    // so they aren't left tracked.
    const gitignorePath = path.join(workspacePath, '.gitignore');
    if (!fs.existsSync(gitignorePath)) {
        fs.writeFileSync(gitignorePath, DEFAULT_GITIGNORE, 'utf-8');
    } else {
        ensureGitignoreEntries(workspacePath, DEFAULT_GITIGNORE_ENTRIES, '# Added by Alma');
    }
}

// Parse porcelain v2 status output. Paths are the fields after the fixed ones, so a path
// with spaces stays whole (getStatus passes core.quotepath=false, so it is never C-quoted).
export function parseStatusLine(line: string): { staged: GitFileChange | null; unstaged: GitFileChange | null } {
    if (!line || line.startsWith('#')) {
        return { staged: null, unstaged: null };
    }

    // Ordinary changed entries: 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
    // Renamed/copied entries: 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path><tab><origPath>
    // Unmerged entries: u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
    // Untracked entries: ? <path>
    // Ignored entries: ! <path>

    const parts = line.split(' ');
    const type = parts[0];

    if (type === '?') {
        // Untracked file
        const filePath = line.substring(2);
        return {
            staged: null,
            unstaged: { path: filePath, status: 'untracked', staged: false },
        };
    }

    if (type === '!') {
        // Ignored file
        const filePath = line.substring(2);
        return {
            staged: null,
            unstaged: { path: filePath, status: 'ignored', staged: false },
        };
    }

    if (type === 'u') {
        // Unmerged (conflict)
        const filePath = parts.slice(10).join(' ');
        return {
            staged: null,
            unstaged: { path: filePath, status: 'conflicted', staged: false },
        };
    }

    if (type === '1') {
        // Ordinary changed entry
        const xy = parts[1];
        const filePath = parts.slice(8).join(' ');
        const stagedStatus = xy[0];
        const unstagedStatus = xy[1];

        let staged: GitFileChange | null = null;
        let unstaged: GitFileChange | null = null;

        if (stagedStatus !== '.') {
            staged = {
                path: filePath,
                status: parseStatusChar(stagedStatus),
                staged: true,
            };
        }

        if (unstagedStatus !== '.') {
            unstaged = {
                path: filePath,
                status: parseStatusChar(unstagedStatus),
                staged: false,
            };
        }

        return { staged, unstaged };
    }

    if (type === '2') {
        // Renamed/copied entry
        const xy = parts[1];
        const scoreField = parts[8]; // X<score>
        const restOfLine = line.substring(line.indexOf(scoreField) + scoreField.length + 1);
        const [newPath, origPath] = restOfLine.split('\t');

        const stagedStatus = xy[0];
        const unstagedStatus = xy[1];
        const isRename = scoreField.startsWith('R');
        const isCopy = scoreField.startsWith('C');

        let staged: GitFileChange | null = null;
        let unstaged: GitFileChange | null = null;

        if (stagedStatus !== '.') {
            staged = {
                path: newPath,
                status: isRename ? 'renamed' : isCopy ? 'copied' : parseStatusChar(stagedStatus),
                staged: true,
                originalPath: origPath,
            };
        }

        if (unstagedStatus !== '.') {
            unstaged = {
                path: newPath,
                status: parseStatusChar(unstagedStatus),
                staged: false,
            };
        }

        return { staged, unstaged };
    }

    return { staged: null, unstaged: null };
}

function parseStatusChar(char: string): GitFileStatus {
    switch (char) {
        case 'M':
            return 'modified';
        case 'A':
            return 'added';
        case 'D':
            return 'deleted';
        case 'R':
            return 'renamed';
        case 'C':
            return 'copied';
        case 'U':
            return 'conflicted';
        default:
            return 'modified';
    }
}

// Get git status
export async function getStatus(workspacePath: string, remoteSetting?: string): Promise<GitStatus> {
    const isRepo = await isGitRepo(workspacePath);
    if (!isRepo) {
        return {
            isGitRepo: false,
            branch: null,
            upstream: null,
            ahead: 0,
            behind: 0,
            staged: [],
            unstaged: [],
            conflicted: [],
        };
    }

    try {
        const output = await runGit(workspacePath, ['-c', 'core.quotepath=false', 'status', '--porcelain=v2', '--branch', '-u'], 8000);
        const lines = output.split('\n').filter(line => line.length > 0);

        let branch: string | null = null;
        let upstream: string | null = null;
        let ahead = 0;
        let behind = 0;
        // Git names an upstream whose tracking ref is gone too, but has no counts
        // for it: 0 ahead would read as pushed. A branch without commits has no
        // counts either, and can still pull.
        let tracked = false;
        const staged: GitFileChange[] = [];
        const unstaged: GitFileChange[] = [];
        const conflicted: GitFileChange[] = [];

        for (const line of lines) {
            if (line === '# branch.oid (initial)') {
                tracked = true;
            } else if (line.startsWith('# branch.head ')) {
                branch = line.substring('# branch.head '.length);
                if (branch === '(detached)') {
                    branch = 'HEAD (detached)';
                }
            } else if (line.startsWith('# branch.upstream ')) {
                upstream = line.substring('# branch.upstream '.length);
            } else if (line.startsWith('# branch.ab ')) {
                tracked = true;
                const match = line.match(/# branch\.ab \+(\d+) -(\d+)/);
                if (match) {
                    ahead = parseInt(match[1], 10);
                    behind = parseInt(match[2], 10);
                }
            } else {
                const { staged: s, unstaged: u } = parseStatusLine(line);
                if (s) {
                    if (s.status === 'conflicted') {
                        conflicted.push(s);
                    } else {
                        staged.push(s);
                    }
                }
                if (u) {
                    if (u.status === 'conflicted') {
                        conflicted.push(u);
                    } else {
                        unstaged.push(u);
                    }
                }
            }
        }

        if (!tracked) upstream = null;

        // Recalculate ahead/behind using rev-list for accuracy
        // For PR workflows, we want to track commits not yet pushed to the PR branch (origin/<branch>)
        // Not the distance from the base branch (upstream, which might be origin/main)
        // Priority: 1) origin/<branch> if it exists (for PR push status)
        //           2) upstream as fallback (for non-pushed branches)
        let remoteRef: string | null = null;
        // With the remote setting on, compare with where push takes the branch.
        const defaultRemote = branch
            ? ((await branchRemote(workspacePath, branch, remoteSetting).catch(() => null)) ?? (await getDefaultRemote(workspacePath, remoteSetting)))
            : null;

        // First, try to use origin/<branch> - this is what we care about for push status
        if (branch && defaultRemote) {
            const branchRef = `${defaultRemote}/${branch}`;
            try {
                await runGit(workspacePath, ['rev-parse', '--verify', branchRef], 3000);
                remoteRef = branchRef;
                console.log('[GitService] getStatus: using branch remote ref:', remoteRef);
            } catch {
                // Remote branch doesn't exist yet, fall back to upstream
                remoteRef = upstream;
                console.log('[GitService] getStatus: branch remote ref not found, using upstream:', remoteRef);
            }
        } else {
            remoteRef = upstream;
        }

        console.log('[GitService] getStatus: branch=', branch, 'upstream=', upstream, 'remoteRef=', remoteRef, 'initial ahead=', ahead);
        if (remoteRef && branch) {
            try {
                const aheadOutput = await runGit(workspacePath, ['rev-list', '--count', `${remoteRef}..HEAD`], 3000);
                const behindOutput = await runGit(workspacePath, ['rev-list', '--count', `HEAD..${remoteRef}`], 3000);
                const newAhead = parseInt(aheadOutput.trim(), 10) || 0;
                const newBehind = parseInt(behindOutput.trim(), 10) || 0;
                console.log('[GitService] getStatus: rev-list result ahead=', newAhead, 'behind=', newBehind);
                ahead = newAhead;
                behind = newBehind;
            } catch (err) {
                console.error('[GitService] getStatus: rev-list failed:', err);
                // rev-list failed, keep values from git status
            }
        }

        return {
            isGitRepo: true,
            branch,
            upstream,
            ahead,
            behind,
            staged,
            unstaged,
            conflicted,
        };
    } catch (error) {
        console.error('Error getting git status:', error);
        return {
            isGitRepo: true,
            branch: null,
            upstream: null,
            ahead: 0,
            behind: 0,
            staged: [],
            unstaged: [],
            conflicted: [],
        };
    }
}

// Stage files
export async function stageFiles(workspacePath: string, paths: string[]): Promise<void> {
    if (paths.length === 0) return;
    await runGit(workspacePath, ['add', '--', ...paths]);
}

// Stage all files
export async function stageAll(workspacePath: string): Promise<void> {
    await runGit(workspacePath, ['add', '-A']);
}

// Unstage files
export async function unstageFiles(workspacePath: string, paths: string[]): Promise<void> {
    if (paths.length === 0) return;
    // Check if HEAD exists (repo has at least one commit)
    const hasHead = await getHead(workspacePath);
    if (hasHead) {
        await runGit(workspacePath, ['reset', 'HEAD', '--', ...paths]);
    } else {
        // For repos with no commits, use rm --cached
        await runGit(workspacePath, ['rm', '--cached', '--', ...paths]);
    }
}

// Unstage all files
export async function unstageAll(workspacePath: string): Promise<void> {
    // Check if HEAD exists (repo has at least one commit)
    const hasHead = await getHead(workspacePath);
    if (hasHead) {
        await runGit(workspacePath, ['reset', 'HEAD']);
    } else {
        // For repos with no commits, use rm --cached
        await runGit(workspacePath, ['rm', '--cached', '-r', '.']);
    }
}

// Discard changes in working directory
export async function discardChanges(workspacePath: string, paths: string[]): Promise<void> {
    if (paths.length === 0) return;
    await runGit(workspacePath, ['checkout', '--', ...paths]);
}

// Discard all changes
export async function discardAll(workspacePath: string): Promise<void> {
    await runGit(workspacePath, ['checkout', '--', '.']);
}

// Commit changes
export async function commit(
    workspacePath: string,
    message: string,
    prefs?: GitPrefs,
    usePushAfterCommitSetting?: unknown
): Promise<GitCommit & { pushed?: boolean; pushError?: string }> {
    // Older clients cannot display a push failure and only asked for a commit.
    const shouldPush = usePushAfterCommitSetting === true && prefs?.pushAfterCommit === true;
    const deadline = Date.now() + 45_000;
    // null: the branch could not be read, which is not a detached HEAD.
    const ref = shouldPush ? await currentBranchRef(workspacePath).catch(() => null) : '';
    await runGit(workspacePath, ['commit', '-m', message]);

    // A post-commit hook (or another checkout) can move HEAD. Read the original
    // branch and never let a failed push turn this into a retry of the commit.
    const [result] = await getLog(workspacePath, 1, 0, ref ?? '').catch(() => []);
    if (!result) throw new Error('The commit was saved locally, but Git could not read it back.');
    if (!shouldPush) return result;
    try {
        if (ref === null) throw new Error('Could not read the current branch');
        if (!ref || ref !== (await currentBranchRef(workspacePath))) {
            return { ...result, pushed: false, pushError: 'No branch is checked out or the branch changed during the commit.' };
        }
        const args = await pushArgs(workspacePath, ref, prefs.defaultRemote);
        if (args) {
            const remaining = deadline - Date.now();
            if (remaining <= 0) throw new Error('Push timed out');
            await runGit(workspacePath, args, remaining);
        }
        return { ...result, pushed: !!args };
    } catch {
        // Git's stderr can include credentials in the remote URL.
        return { ...result, pushed: false, pushError: 'The commit was saved locally. Push failed.' };
    }
}

// Get commit log
export async function getLog(workspacePath: string, limit: number = 50, skip: number = 0, ref?: string): Promise<GitCommit[]> {
    const format = '%H%x00%h%x00%s%x00%an%x00%ae%x00%aI%x00%P';
    const output = await runGit(workspacePath, ['log', `--format=${format}`, `-${limit}`, `--skip=${skip}`, ...(ref ? [ref] : [])]);

    const lines = output.split('\n').filter(line => line.length > 0);
    const commits: GitCommit[] = [];

    for (const line of lines) {
        const [hash, shortHash, message, author, authorEmail, date, parents] = line.split('\x00');
        commits.push({
            hash,
            shortHash,
            message,
            author,
            authorEmail,
            date,
            parentHashes: parents ? parents.split(' ') : [],
        });
    }

    return commits;
}

// Get diff
export async function getDiff(workspacePath: string, filePath?: string, staged: boolean = false): Promise<string> {
    const args = ['diff'];
    if (staged) {
        args.push('--cached');
    }
    if (filePath) {
        args.push('--', filePath);
    }
    const diff = await runGit(workspacePath, args);

    // `git diff -- <file>` returns empty output for untracked files.
    // For commit panel preview, synthesize a patch by comparing against /dev/null.
    if (!filePath || staged || diff.trim().length > 0) {
        return diff;
    }

    const untrackedOutput = await runGit(workspacePath, ['ls-files', '--others', '--exclude-standard', '--', filePath]);
    if (untrackedOutput.trim().length === 0) {
        return diff;
    }

    return runGitWithAllowedExitCodes(workspacePath, ['diff', '--no-index', '--', '/dev/null', filePath], [0, 1]);
}

// Get diff stats (additions and deletions count)
export interface DiffStats {
    additions: number;
    deletions: number;
    filesChanged: number;
}

export async function getDiffStats(workspacePath: string): Promise<DiffStats> {
    try {
        // First check if this is a git repo to avoid spamming errors
        const isRepo = await isGitRepo(workspacePath);
        if (!isRepo) {
            return { additions: 0, deletions: 0, filesChanged: 0 };
        }

        let additions = 0;
        let deletions = 0;
        const filesSet = new Set<string>();

        const parseNumstat = (output: string) => {
            const lines = output.split('\n').filter(line => line.trim());
            for (const line of lines) {
                const parts = line.split('\t');
                if (parts.length >= 3) {
                    const add = parts[0] === '-' ? 0 : parseInt(parts[0], 10) || 0;
                    const del = parts[1] === '-' ? 0 : parseInt(parts[1], 10) || 0;
                    const file = parts[2];
                    additions += add;
                    deletions += del;
                    filesSet.add(file);
                }
            }
        };

        // Get uncommitted changes only (staged + unstaged)
        try {
            const stagedOutput = await runGit(workspacePath, ['diff', '--cached', '--numstat']);
            parseNumstat(stagedOutput);
        } catch {
            // Ignore errors for staged diff
        }

        try {
            const unstagedOutput = await runGit(workspacePath, ['diff', '--numstat']);
            parseNumstat(unstagedOutput);
        } catch {
            // Ignore errors for unstaged diff
        }

        return {
            additions,
            deletions,
            filesChanged: filesSet.size,
        };
    } catch {
        // Silently return empty stats on error
        return { additions: 0, deletions: 0, filesChanged: 0 };
    }
}

// Get branches
export async function getBranches(workspacePath: string): Promise<GitBranch[]> {
    const output = await runGit(workspacePath, ['branch', '-a', '--format=%(HEAD)%(refname:short)%00%(upstream:short)%00%(refname:rstrip=-2)']);
    const lines = output.split('\n').filter(line => line.length > 0);
    const branches: GitBranch[] = [];

    for (const line of lines) {
        const [nameWithHead, upstream, remoteInfo] = line.split('\x00');
        const current = nameWithHead.startsWith('*');
        // %(HEAD) outputs '*' for current branch and ' ' for others, so always remove the first char
        const name = nameWithHead.substring(1);
        // rstrip=-2 keeps the first two components: "refs/remotes" or "refs/heads".
        const isRemote = remoteInfo === 'refs/remotes';

        branches.push({
            name,
            current,
            remote: isRemote,
            upstream: upstream || undefined,
        });
    }

    return branches;
}

// Checkout branch
export async function checkout(workspacePath: string, branch: string): Promise<void> {
    await runGit(workspacePath, ['checkout', branch]);
}

// Create and optionally checkout a new branch
export async function createBranch(workspacePath: string, name: string, checkoutAfter: boolean = true): Promise<void> {
    if (checkoutAfter) {
        await runGit(workspacePath, ['checkout', '-b', name]);
    } else {
        await runGit(workspacePath, ['branch', name]);
    }
}

// Delete a branch
export async function deleteBranch(workspacePath: string, name: string, force: boolean = false): Promise<void> {
    await runGit(workspacePath, ['branch', force ? '-D' : '-d', name]);
}

// Rename a branch
export async function renameBranch(workspacePath: string, oldName: string, newName: string): Promise<void> {
    checkGitArgs(oldName, newName);
    await runGit(workspacePath, ['branch', '-m', oldName, newName]);
}

// Get remotes
export async function getRemotes(workspacePath: string): Promise<GitRemote[]> {
    const output = await runGit(workspacePath, ['remote', '-v'], 3000);
    const lines = output.split('\n').filter(line => line.length > 0);
    const remoteMap = new Map<string, GitRemote>();

    for (const line of lines) {
        const match = line.match(/^(\S+)\s+(.+?)\s+\((fetch|push)\)$/);
        if (match) {
            const [, name, url, type] = match;
            if (!remoteMap.has(name)) {
                remoteMap.set(name, { name, fetchUrl: '', pushUrl: '' });
            }
            const remote = remoteMap.get(name)!;
            if (type === 'fetch') {
                remote.fetchUrl = url;
            } else {
                remote.pushUrl = url;
            }
        }
    }

    return Array.from(remoteMap.values());
}

// Git's messages can quote a remote URL with the password or token in it.
export function withoutCredentials(message: string): string {
    return message.replace(/(:\/\/)[^\s/]+@/g, '$1');
}

function checkGitArgs(...values: (string | undefined)[]): void {
    for (const value of values) {
        if (value != null && (typeof value !== 'string' || value.startsWith('-'))) throw new Error('Invalid git argument');
    }
}

// '' on a detached HEAD (exit 1). A lookup that failed throws: the branch may
// well be there.
async function currentBranchRef(cwd: string): Promise<string> {
    const ref = await runGitWithAllowedExitCodes(cwd, ['symbolic-ref', '--quiet', 'HEAD'], [0, 1], 3000);
    return ref.startsWith('refs/heads/') ? ref.replace(/\r?\n$/, '') : '';
}

// The branch's own remote; '' without one. One git process reads all of it: the
// Git panel asks for the status every few seconds. Git prints the keys in
// lowercase except for the branch name, and of several values the last one
// counts.
async function pushRemote(cwd: string, ref: string): Promise<string> {
    const branch = `branch.${ref.slice('refs/heads/'.length)}`;
    const pattern = `^(remote\\.pushdefault|${branch.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\.(pushremote|merge|remote))$`;
    const output = await runGitWithAllowedExitCodes(cwd, ['config', '-z', '--get-regexp', pattern], [0, 1], 3000);
    const config = new Map<string, string>();
    for (const entry of output.split('\0')) {
        const [key, ...value] = entry.split('\n');
        config.set(key, value.join('\n').trim());
    }
    const remote = config.get(`${branch}.pushremote`) || config.get('remote.pushdefault');
    if (remote || config.get(`${branch}.merge`) !== ref) return remote || '';
    const upstream = config.get(`${branch}.remote`) ?? '';
    return upstream === '.' ? '' : upstream;
}

// Where push takes the branch with the remote setting on: the branch's own
// remote, else the setting's. null is the setting off, or a repository
// without that remote.
export async function branchRemote(cwd: string, branch: string, preferred?: string): Promise<string | null> {
    const remote = await preferredRemote(cwd, preferred);
    return remote && ((await pushRemote(cwd, `refs/heads/${branch}`)) || remote);
}

// A worktree can track origin/main. Even with push.default=upstream, push
// its own branch, never the base. Explicit repository settings take priority.
// A branch without a remote of its own always gets its upstream set.
async function pushArgs(cwd: string, ref: string, preferred?: string, setUpstream = false): Promise<string[] | null> {
    if (!ref) throw new Error('No branch is checked out, so there is nothing to push.');
    const remote = await pushRemote(cwd, ref);
    const target = remote || (await selectRemote(cwd, preferred));
    if (!target) return null;
    checkGitArgs(target);
    return ['push', ...(remote && !setUpstream ? [] : ['-u']), '--', target, `${ref}:${ref}`];
}

// Push to remote
export async function push(workspacePath: string, remote?: string, branch?: string, setUpstream: boolean = false, prefs?: GitPrefs): Promise<void> {
    checkGitArgs(remote, branch);
    if (branch?.startsWith('+')) throw new Error('Force push is not supported.');
    if (!remote && !branch && (prefs?.pushAfterCommit || (await preferredRemote(workspacePath, prefs?.defaultRemote)))) {
        const args = await pushArgs(workspacePath, await currentBranchRef(workspacePath), prefs?.defaultRemote, setUpstream);
        if (args) {
            await runGit(workspacePath, args);
            return;
        }
    }
    const args = ['push'];
    if (setUpstream) {
        args.push('-u');
    }
    if (remote) {
        args.push(remote);
    }
    if (branch) {
        args.push(branch);
    }
    await runGit(workspacePath, args);
}

// Pull from remote
export async function pull(workspacePath: string, remote?: string, branch?: string): Promise<void> {
    checkGitArgs(remote, branch);
    const args = ['pull'];
    if (remote) {
        args.push(remote);
    }
    if (branch) {
        args.push(branch);
    }
    await runGit(workspacePath, args);
}

// Fetch from remote
export async function fetch(workspacePath: string, remote?: string, prune: boolean = false): Promise<void> {
    checkGitArgs(remote);
    const args = ['fetch'];
    if (prune) {
        args.push('--prune');
    }
    if (remote) {
        args.push(remote);
    } else {
        args.push('--all');
    }
    await runGit(workspacePath, args);
}

// Get stash list
export async function getStashes(workspacePath: string): Promise<GitStash[]> {
    try {
        const output = await runGit(workspacePath, ['stash', 'list', '--format=%gd%x00%s%x00%aI']);
        const lines = output.split('\n').filter(line => line.length > 0);
        const stashes: GitStash[] = [];

        for (const line of lines) {
            const [ref, message, date] = line.split('\x00');
            const indexMatch = ref.match(/stash@\{(\d+)\}/);
            if (indexMatch) {
                stashes.push({
                    index: parseInt(indexMatch[1], 10),
                    message,
                    date,
                });
            }
        }

        return stashes;
    } catch {
        return [];
    }
}

// Push to stash
export async function stashPush(workspacePath: string, message?: string): Promise<void> {
    const args = ['stash', 'push'];
    if (message) {
        args.push('-m', message);
    }
    await runGit(workspacePath, args);
}

// Pop from stash
export async function stashPop(workspacePath: string, index?: number): Promise<void> {
    const args = ['stash', 'pop'];
    if (index !== undefined) {
        args.push(`stash@{${index}}`);
    }
    await runGit(workspacePath, args);
}

// Apply stash (without removing)
export async function stashApply(workspacePath: string, index?: number): Promise<void> {
    const args = ['stash', 'apply'];
    if (index !== undefined) {
        args.push(`stash@{${index}}`);
    }
    await runGit(workspacePath, args);
}

// Drop stash entry
export async function stashDrop(workspacePath: string, index?: number): Promise<void> {
    const args = ['stash', 'drop'];
    if (index !== undefined) {
        args.push(`stash@{${index}}`);
    }
    await runGit(workspacePath, args);
}

// Clear all stashes
export async function stashClear(workspacePath: string): Promise<void> {
    await runGit(workspacePath, ['stash', 'clear']);
}

// Get current HEAD commit hash
export async function getHead(workspacePath: string): Promise<string | null> {
    try {
        const output = await runGit(workspacePath, ['rev-parse', 'HEAD']);
        return output.trim();
    } catch {
        return null;
    }
}

// Check if there are any staged changes
export async function hasStagedChanges(workspacePath: string): Promise<boolean> {
    try {
        await runGit(workspacePath, ['diff', '--cached', '--quiet']);
        return false;
    } catch {
        return true;
    }
}

// Check if working directory is clean
export async function isClean(workspacePath: string): Promise<boolean> {
    const status = await getStatus(workspacePath);
    return status.staged.length === 0 && status.unstaged.length === 0 && status.conflicted.length === 0;
}

export interface GitCommitDetail {
    hash: string;
    shortHash: string;
    message: string;
    body: string; // Full commit body (multi-line message)
    author: string;
    authorEmail: string;
    date: string;
    parentHashes: string[];
    diff: string;
    stats: {
        filesChanged: number;
        additions: number;
        deletions: number;
    };
}

// Worktree types
export interface GitWorktree {
    path: string;
    head: string;
    branch: string | null;
    isMain: boolean;
    isLocked: boolean;
}

// Get detailed commit information including diff
export async function getCommitDetail(workspacePath: string, hash: string): Promise<GitCommitDetail> {
    // Get commit metadata
    const format = '%H%x00%h%x00%s%x00%b%x00%an%x00%ae%x00%aI%x00%P';
    const commitOutput = await runGit(workspacePath, ['log', '-1', `--format=${format}`, hash]);
    const [fullHash, shortHash, subject, body, author, authorEmail, date, parents] = commitOutput.split('\x00');

    // Check if this is the initial commit (no parents)
    const isInitialCommit = !parents || parents.trim() === '';

    // Get diff for this commit
    // Use --root flag for initial commits (no parent to diff against)
    const diffArgs = ['diff-tree', '-p', '--stat'];
    if (isInitialCommit) {
        diffArgs.push('--root');
    }
    diffArgs.push(hash);
    const diffOutput = await runGit(workspacePath, diffArgs);

    // Parse stats from the diff output
    const statsMatch = diffOutput.match(/(\d+) files? changed(?:, (\d+) insertions?\(\+\))?(?:, (\d+) deletions?\(-\))?/);
    const stats = {
        filesChanged: statsMatch ? parseInt(statsMatch[1], 10) : 0,
        additions: statsMatch && statsMatch[2] ? parseInt(statsMatch[2], 10) : 0,
        deletions: statsMatch && statsMatch[3] ? parseInt(statsMatch[3], 10) : 0,
    };

    // Get just the diff without stats
    const patchArgs = ['diff-tree', '-p'];
    if (isInitialCommit) {
        patchArgs.push('--root');
    }
    patchArgs.push(hash);
    const patchOutput = await runGit(workspacePath, patchArgs);

    return {
        hash: fullHash.trim(),
        shortHash: shortHash.trim(),
        message: subject.trim(),
        body: body.trim(),
        author: author.trim(),
        authorEmail: authorEmail.trim(),
        date: date.trim(),
        parentHashes: parents ? parents.trim().split(' ').filter(Boolean) : [],
        diff: patchOutput,
        stats,
    };
}

// ============================================================================
// Worktree Operations
// ============================================================================

// Get all worktrees for a repository
export async function getWorktrees(workspacePath: string): Promise<GitWorktree[]> {
    try {
        // git worktree list --porcelain gives machine-readable output
        const output = await runGit(workspacePath, ['worktree', 'list', '--porcelain']);
        const worktrees: GitWorktree[] = [];

        // Parse porcelain output - each worktree is separated by a blank line
        // Format:
        // worktree /path/to/worktree
        // HEAD <commit-hash>
        // branch refs/heads/<branch-name>  (or "detached" if detached HEAD)
        // [locked [reason]]  (optional)
        // (blank line)
        const blocks = output.split('\n\n').filter(block => block.trim());

        for (const block of blocks) {
            const lines = block.split('\n').filter(line => line.trim());
            let worktreePath = '';
            let head = '';
            let branch: string | null = null;
            let isLocked = false;
            let isMain = false;

            for (const line of lines) {
                if (line.startsWith('worktree ')) {
                    worktreePath = line.substring('worktree '.length);
                    // The first worktree in the list is typically the main one
                    if (worktrees.length === 0) {
                        isMain = true;
                    }
                } else if (line.startsWith('HEAD ')) {
                    head = line.substring('HEAD '.length);
                } else if (line.startsWith('branch ')) {
                    // Extract branch name from refs/heads/<branch-name>
                    const refPath = line.substring('branch '.length);
                    branch = refPath.startsWith('refs/heads/') ? refPath.substring('refs/heads/'.length) : refPath;
                } else if (line === 'detached') {
                    branch = null;
                } else if (line.startsWith('locked')) {
                    isLocked = true;
                } else if (line === 'bare') {
                    // Skip bare worktrees
                    continue;
                }
            }

            if (worktreePath && head) {
                worktrees.push({
                    path: worktreePath,
                    head,
                    branch,
                    isMain,
                    isLocked,
                });
            }
        }

        return worktrees;
    } catch (error) {
        // If the command fails, the repo might not have worktree support or isn't a git repo
        console.error('Error getting worktrees:', error);
        return [];
    }
}

// Create a new worktree
// startPoint: optional ref to base the new branch on (e.g., "origin/main")
export async function createWorktree(
    workspacePath: string,
    branch: string,
    targetPath?: string,
    createBranch: boolean = true,
    startPoint?: string
): Promise<{ path: string; branch: string }> {
    // Default target path is sibling directory named after the branch
    const finalPath = targetPath || path.join(path.dirname(workspacePath), branch.replace(/\//g, '-'));

    checkGitArgs(branch, finalPath, startPoint);
    const args = ['worktree', 'add'];

    if (createBranch) {
        // Create new branch with -b flag
        // git worktree add -b <branch> <path> [<start-point>]
        args.push('-b', branch, finalPath);
        if (startPoint) {
            args.push(startPoint);
        }
    } else {
        // Checkout existing branch
        args.push(finalPath, branch);
    }

    await runGit(workspacePath, args);

    return {
        path: finalPath,
        branch,
    };
}

// Create a worktree at HEAD with no branch of its own (a PR checkout
// then puts its branch there).
export async function createDetachedWorktree(workspacePath: string, targetPath: string): Promise<string> {
    await runGit(workspacePath, ['worktree', 'add', '--detach', targetPath]);
    return targetPath;
}

// Delete a worktree
export async function deleteWorktree(workspacePath: string, worktreePath: string, force: boolean = false): Promise<void> {
    const args = ['worktree', 'remove'];

    if (force) {
        args.push('--force');
    }

    args.push(worktreePath);

    await runGit(workspacePath, args);

    // Prune any stale worktree entries
    await runGit(workspacePath, ['worktree', 'prune']);
}

// Check if a path is a git worktree (not the main repo)
export async function isWorktree(workspacePath: string): Promise<boolean> {
    try {
        // Check if .git is a file (worktrees have .git as a file pointing to the main repo)
        const gitPath = path.join(workspacePath, '.git');
        const stats = fs.statSync(gitPath);
        return stats.isFile();
    } catch {
        return false;
    }
}

// Get the main repository path from a worktree
export async function getMainRepoPath(workspacePath: string): Promise<string | null> {
    try {
        const isWt = await isWorktree(workspacePath);
        if (!isWt) {
            return null;
        }

        // Read .git file which contains: gitdir: /path/to/main/.git/worktrees/<name>
        const gitFilePath = path.join(workspacePath, '.git');
        const gitFileContent = fs.readFileSync(gitFilePath, 'utf-8').trim();

        if (gitFileContent.startsWith('gitdir: ')) {
            const gitDir = gitFileContent.substring('gitdir: '.length);
            // gitDir is like /path/to/main/.git/worktrees/<name>
            // We need to go up to get the main .git directory
            const mainGitDir = path.resolve(gitDir, '..', '..');
            // Then get the parent to get the repo root
            const mainRepoPath = path.dirname(mainGitDir);
            return mainRepoPath;
        }

        return null;
    } catch (error) {
        console.error('Error getting main repo path:', error);
        return null;
    }
}

// Lock a worktree to prevent it from being pruned
export async function lockWorktree(workspacePath: string, worktreePath: string, reason?: string): Promise<void> {
    const args = ['worktree', 'lock'];
    if (reason) {
        args.push('--reason', reason);
    }
    args.push(worktreePath);
    await runGit(workspacePath, args);
}

// Unlock a worktree
export async function unlockWorktree(workspacePath: string, worktreePath: string): Promise<void> {
    await runGit(workspacePath, ['worktree', 'unlock', worktreePath]);
}

// A failed lookup must not look like a repository without remotes during a push.
async function selectRemote(workspacePath: string, preferred?: string): Promise<string | null> {
    const remotes = (await getRemotes(workspacePath)).filter(r => !r.name.startsWith('-'));
    return remotes.find(r => r.name === preferred)?.name ?? remotes.find(r => r.name === 'origin')?.name ?? remotes[0]?.name ?? null;
}

export async function getDefaultRemote(workspacePath: string, preferred?: string): Promise<string | null> {
    return selectRemote(workspacePath, preferred).catch(() => null);
}

// A missing preference must not change the caller's fallback (e.g. PRs use origin).
export async function preferredRemote(workspacePath: string, preferred?: string): Promise<string | null> {
    return preferred && (await getDefaultRemote(workspacePath, preferred)) === preferred ? preferred : null;
}

// Get the default branch for a remote (main, master, etc.)
export async function getRemoteDefaultBranch(workspacePath: string, remote: string): Promise<string | null> {
    try {
        // Try to get the default branch from remote HEAD
        const output = await runGit(workspacePath, ['symbolic-ref', `refs/remotes/${remote}/HEAD`]);
        // Output is like: refs/remotes/origin/main
        const ref = output.trim();
        const prefix = `refs/remotes/${remote}/`;
        if (ref.startsWith(prefix)) return ref.slice(prefix.length);
    } catch {
        // symbolic-ref might fail if remote HEAD is not set
    }

    try {
        // Fallback: check if main or master exists
        const branches = await getBranches(workspacePath);
        const remoteBranches = branches.filter(b => b.remote && b.name.startsWith(`${remote}/`));

        // Check for common default branch names
        for (const defaultName of ['main', 'master', 'develop', 'dev']) {
            const found = remoteBranches.find(b => b.name === `${remote}/${defaultName}`);
            if (found) {
                return defaultName;
            }
        }

        // Return the first remote branch if any
        if (remoteBranches.length > 0) {
            return remoteBranches[0].name.substring(`${remote}/`.length);
        }
    } catch {
        // Ignore errors
    }

    return null;
}

// refExists: does `ref` name a commit in the repository?
async function refExists(workspacePath: string, ref: string): Promise<boolean> {
    try {
        await runGit(workspacePath, ['rev-parse', '--verify', '--quiet', `${ref}^{commit}`]);
        return true;
    } catch {
        return false;
    }
}

// A missing global base leaves the repository's automatic choice in effect.
export async function baseRef(workspacePath: string, remote: string | null, base?: string): Promise<string | null> {
    if (!base || base.toUpperCase() === 'HEAD' || base.startsWith('-')) return null;
    if (remote && (await refExists(workspacePath, `refs/remotes/${remote}/${base}`))) return `${remote}/${base}`;
    return (await refExists(workspacePath, base)) ? base : null;
}

// Only for names Alma generates. A branch named "team" blocks "team/topic".
export async function generatedBranch(workspacePath: string, name: string, prefix: string): Promise<string> {
    if (!prefix || name.startsWith(prefix)) return name;
    for (let i = prefix.indexOf('/'); i !== -1; i = prefix.indexOf('/', i + 1)) {
        if (await refExists(workspacePath, 'refs/heads/' + prefix.slice(0, i))) return name;
    }
    return prefix + name;
}

// Fetch and get the latest ref for creating a worktree
// Returns the ref to use as the starting point (e.g., "origin/main")
// A custom base branch may also be "HEAD" (the project's current checkout,
// committed work included, no fetch) or a branch, tag or commit that exists
// only on this computer (Discord: humorce).
export async function fetchAndGetLatestRef(workspacePath: string, baseBranch?: string | null, prefs?: GitPrefs): Promise<string | null> {
    baseBranch = baseBranch?.trim() || null;
    if (baseBranch?.startsWith('-')) throw new Error('Invalid base branch');
    if ((baseBranch || prefs?.defaultBaseBranch)?.toUpperCase() === 'HEAD') {
        console.log('[Git] Base branch is HEAD, will create worktree from current HEAD');
        return null;
    }
    try {
        const remote = await getDefaultRemote(workspacePath, prefs?.defaultRemote);
        if (!remote) {
            console.log('[Git] No remote found, will create worktree from current HEAD');
            // If a baseBranch is specified but there's no remote, return the local branch name
            if (baseBranch) {
                console.log(`[Git] Using local base branch: ${baseBranch}`);
                return baseBranch;
            }
            return baseRef(workspacePath, remote, prefs?.defaultBaseBranch);
        }

        // Fetch latest from remote
        console.log(`[Git] Fetching latest from remote: ${remote}`);
        await fetch(workspacePath, remote);

        // If a custom base branch is specified, use it instead of auto-detecting
        if (baseBranch) {
            const ref = `${remote}/${baseBranch}`;
            if (!(await refExists(workspacePath, `refs/remotes/${ref}`)) && (await refExists(workspacePath, baseBranch))) {
                console.log(`[Git] Will create worktree based on local base: ${baseBranch}`);
                return baseBranch;
            }
            console.log(`[Git] Will create worktree based on custom base branch: ${ref}`);
            return ref;
        }

        const preferred = await baseRef(workspacePath, remote, prefs?.defaultBaseBranch);
        if (preferred) return preferred;

        // Update remote HEAD reference (this ensures refs/remotes/origin/HEAD is set correctly)
        // git fetch doesn't update this ref, but git remote set-head --auto does
        try {
            console.log(`[Git] Updating remote HEAD reference for: ${remote}`);
            await runGit(workspacePath, ['remote', 'set-head', remote, '--auto']);
        } catch (setHeadError) {
            // This can fail if remote doesn't support it, but we can continue with fallback logic
            console.log('[Git] Could not auto-set remote HEAD, will use fallback detection');
        }

        const defaultBranch = await getRemoteDefaultBranch(workspacePath, remote);
        if (!defaultBranch) {
            console.log('[Git] Could not determine default branch, will create worktree from current HEAD');
            return null;
        }

        const ref = `${remote}/${defaultBranch}`;
        console.log(`[Git] Will create worktree based on: ${ref}`);
        return ref;
    } catch (error) {
        console.error('[Git] Error fetching latest ref:', error);
        return null;
    }
}

// ============================================================================
// Rebase and Conflict Resolution Operations
// ============================================================================

export interface ConflictedFile {
    path: string;
    oursContent: string;
    theirsContent: string;
    baseContent?: string;
    conflictMarkers: string;
}

// Start a rebase operation
export async function rebase(workspacePath: string, onto: string): Promise<{ success: boolean; hasConflicts: boolean; error?: string }> {
    try {
        checkGitArgs(onto);
        await runGit(workspacePath, ['rebase', onto]);
        return { success: true, hasConflicts: false };
    } catch (error) {
        const errorMsg = error instanceof Error ? error.message : '';
        // Check if error is due to conflicts
        if (errorMsg.includes('CONFLICT') || errorMsg.includes('could not apply')) {
            return { success: false, hasConflicts: true };
        }
        return { success: false, hasConflicts: false, error: errorMsg };
    }
}

// Check if a rebase is in progress
export async function isRebaseInProgress(workspacePath: string): Promise<boolean> {
    try {
        // Check for rebase directory
        const rebaseMergeExists = fs.existsSync(path.join(workspacePath, '.git', 'rebase-merge'));
        const rebaseApplyExists = fs.existsSync(path.join(workspacePath, '.git', 'rebase-apply'));
        return rebaseMergeExists || rebaseApplyExists;
    } catch {
        return false;
    }
}

// Get list of conflicted files
export async function getConflictedFiles(workspacePath: string): Promise<ConflictedFile[]> {
    try {
        // Get list of unmerged files
        const output = await runGit(workspacePath, ['diff', '--name-only', '--diff-filter=U']);
        const filePaths = output
            .trim()
            .split('\n')
            .filter(p => p.length > 0);

        const conflictedFiles: ConflictedFile[] = [];

        for (const filePath of filePaths) {
            const fullPath = path.join(workspacePath, filePath);

            // Read the file with conflict markers
            let conflictMarkers = '';
            try {
                conflictMarkers = fs.readFileSync(fullPath, 'utf-8');
            } catch {
                continue;
            }

            // Get ours version (HEAD)
            let oursContent = '';
            try {
                oursContent = await runGit(workspacePath, ['show', `:2:${filePath}`]);
            } catch {
                // File might not exist in ours
            }

            // Get theirs version (the branch being rebased onto)
            let theirsContent = '';
            try {
                theirsContent = await runGit(workspacePath, ['show', `:3:${filePath}`]);
            } catch {
                // File might not exist in theirs
            }

            // Get base version (common ancestor)
            let baseContent: string | undefined;
            try {
                baseContent = await runGit(workspacePath, ['show', `:1:${filePath}`]);
            } catch {
                // Base might not exist
            }

            conflictedFiles.push({
                path: filePath,
                oursContent,
                theirsContent,
                baseContent,
                conflictMarkers,
            });
        }

        return conflictedFiles;
    } catch (error) {
        console.error('[Git] Error getting conflicted files:', error);
        return [];
    }
}

// Resolve a conflict by writing the resolved content
export async function resolveConflict(workspacePath: string, filePath: string, resolvedContent: string): Promise<void> {
    // Never write outside the repository, including through a symlink the
    // checkout carries.
    const fullPath = realPathWithin(workspacePath, filePath);
    if (!fullPath || fullPath === path.resolve(workspacePath)) {
        throw new Error('Access denied: path traversal detected');
    }

    // Write the resolved content
    fs.writeFileSync(fullPath, resolvedContent, 'utf-8');

    // Stage the resolved file
    await runGit(workspacePath, ['add', '--', filePath]);
}

// Continue the rebase after resolving conflicts
export async function continueRebase(workspacePath: string): Promise<{ success: boolean; hasMoreConflicts: boolean; error?: string }> {
    try {
        await runGit(workspacePath, ['rebase', '--continue']);
        return { success: true, hasMoreConflicts: false };
    } catch (error) {
        const errorMsg = error instanceof Error ? error.message : '';
        if (errorMsg.includes('CONFLICT') || errorMsg.includes('could not apply')) {
            return { success: false, hasMoreConflicts: true };
        }
        return { success: false, hasMoreConflicts: false, error: errorMsg };
    }
}

// Abort the current rebase
export async function abortRebase(workspacePath: string): Promise<void> {
    await runGit(workspacePath, ['rebase', '--abort']);
}

// Skip the current commit in rebase
export async function skipRebaseCommit(workspacePath: string): Promise<void> {
    await runGit(workspacePath, ['rebase', '--skip']);
}

// Get the current rebase progress
export async function getRebaseProgress(workspacePath: string): Promise<{ current: number; total: number } | null> {
    try {
        const rebaseMergePath = path.join(workspacePath, '.git', 'rebase-merge');
        const rebaseApplyPath = path.join(workspacePath, '.git', 'rebase-apply');

        let basePath = '';
        if (fs.existsSync(rebaseMergePath)) {
            basePath = rebaseMergePath;
        } else if (fs.existsSync(rebaseApplyPath)) {
            basePath = rebaseApplyPath;
        } else {
            return null;
        }

        const msgNumPath = path.join(basePath, 'msgnum');
        const endPath = path.join(basePath, 'end');

        if (fs.existsSync(msgNumPath) && fs.existsSync(endPath)) {
            const current = parseInt(fs.readFileSync(msgNumPath, 'utf-8').trim(), 10);
            const total = parseInt(fs.readFileSync(endPath, 'utf-8').trim(), 10);
            return { current, total };
        }

        return null;
    } catch {
        return null;
    }
}

// Check if there are uncommitted changes
export async function hasUncommittedChanges(workspacePath: string): Promise<boolean> {
    try {
        const output = await runGit(workspacePath, ['status', '--porcelain']);
        return output.trim().length > 0;
    } catch {
        return false;
    }
}
