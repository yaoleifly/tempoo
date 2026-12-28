import { spawn } from 'child_process';

// Types
export interface GitHubStatus {
    isInstalled: boolean;
    isAuthenticated: boolean;
    username?: string;
    error?: string;
}

export interface PRInfo {
    number: number;
    url: string;
    title: string;
    body: string;
    state: 'OPEN' | 'MERGED' | 'CLOSED';
    isDraft: boolean;
    mergeable: 'MERGEABLE' | 'CONFLICTING' | 'UNKNOWN';
    headRefName: string;
    baseRefName: string;
    additions: number;
    deletions: number;
    changedFiles: number;
    reviewDecision?: 'APPROVED' | 'CHANGES_REQUESTED' | 'REVIEW_REQUIRED' | null;
    checksStatus?: 'PENDING' | 'SUCCESS' | 'FAILURE' | null;
}

export interface CreatePRInput {
    title: string;
    body?: string;
    baseBranch?: string;
    draft?: boolean;
}

export interface RemoteInfo {
    owner: string;
    repo: string;
}

// Hard cap on a single gh invocation's stdout. PR data is JSON, normally
// 10-100KB; even a PR with hundreds of CI checks doesn't break a few MB.
// We saw an OOM where the main process jumped from 157MB to 4GB in <2s
// during a `gh pr view` call — pathological gh output (or a runaway
// allocation in the streaming concatenation path below) was the culprit.
// Capping it kills that runaway before it kills the process.
const GH_MAX_OUTPUT_BYTES = 8 * 1024 * 1024; // 8 MB — generous for any sane PR JSON

// Helper to run gh commands
async function runGh(cwd: string, args: string[]): Promise<string> {
    return new Promise((resolve, reject) => {
        const ghProcess = spawn('gh', args, {
            cwd,
            env: { ...process.env },
            shell: false,
        });

        // Push chunks into an array and concat once at the end. Repeated
        // `string += chunk` in V8 falls into a slow path / allocates a
        // fresh full-size string on every append once the rope optimisation
        // collapses; for multi-MB outputs that's O(n²) heap pressure.
        const stdoutChunks: Buffer[] = [];
        const stderrChunks: Buffer[] = [];
        let stdoutLen = 0;
        let aborted = false;

        ghProcess.stdout.on('data', (data: Buffer) => {
            if (aborted) return;
            stdoutLen += data.length;
            if (stdoutLen > GH_MAX_OUTPUT_BYTES) {
                aborted = true;
                try {
                    ghProcess.kill('SIGKILL');
                } catch {
                    /* tolerate */
                }
                reject(
                    new Error(`gh ${args[0] ?? '?'} output exceeded ${(GH_MAX_OUTPUT_BYTES / 1024 / 1024).toFixed(0)}MB — aborted to avoid OOM (cwd=${cwd})`)
                );
                return;
            }
            stdoutChunks.push(data);
        });

        ghProcess.stderr.on('data', (data: Buffer) => {
            if (stderrChunks.length < 256) stderrChunks.push(data);
        });

        ghProcess.on('close', code => {
            if (aborted) return;
            if (code === 0) {
                const result = Buffer.concat(stdoutChunks).toString('utf8');
                resolve(result);
            } else {
                const stderr = Buffer.concat(stderrChunks).toString('utf8');
                reject(new Error(stderr || `gh command failed with code ${code}`));
            }
        });

        ghProcess.on('error', err => {
            if ((err as NodeJS.ErrnoException).code === 'ENOENT') {
                reject(new Error('GH_NOT_INSTALLED'));
            } else {
                reject(err);
            }
        });
    });
}

// Check if gh CLI is installed and authenticated
export async function checkGitHubStatus(cwd: string): Promise<GitHubStatus> {
    try {
        // Check if gh is installed by running gh --version
        await runGh(cwd, ['--version']);
    } catch (error) {
        if (error instanceof Error && error.message === 'GH_NOT_INSTALLED') {
            return {
                isInstalled: false,
                isAuthenticated: false,
                error: 'GitHub CLI (gh) is not installed',
            };
        }
        return {
            isInstalled: false,
            isAuthenticated: false,
            error: error instanceof Error ? error.message : 'Unknown error',
        };
    }

    try {
        // Check authentication status
        const output = await runGh(cwd, ['auth', 'status']);
        // Parse username from output like "Logged in to github.com account username (keyring)"
        const match = output.match(/Logged in to [^ ]+ account ([^ ]+)/);
        const username = match ? match[1] : undefined;

        return {
            isInstalled: true,
            isAuthenticated: true,
            username,
        };
    } catch (error) {
        return {
            isInstalled: true,
            isAuthenticated: false,
            error: 'Not authenticated. Run "gh auth login" to authenticate.',
        };
    }
}

// Get remote info (owner/repo) from git remote
export async function getRemoteInfo(cwd: string): Promise<RemoteInfo | null> {
    try {
        const output = await runGh(cwd, ['repo', 'view', '--json', 'owner,name']);
        const data = JSON.parse(output);
        return {
            owner: data.owner.login,
            repo: data.name,
        };
    } catch {
        return null;
    }
}

// Create a pull request
export async function createPR(cwd: string, input: CreatePRInput): Promise<PRInfo> {
    const args = ['pr', 'create', '--title', input.title];

    if (input.body) {
        args.push('--body', input.body);
    } else {
        args.push('--body', '');
    }

    if (input.baseBranch) {
        args.push('--base', input.baseBranch);
    }

    if (input.draft) {
        args.push('--draft');
    }

    // Create the PR and get the URL
    const createOutput = await runGh(cwd, args);
    const prUrl = createOutput.trim();

    // Extract PR number from URL
    const prNumberMatch = prUrl.match(/\/pull\/(\d+)$/);
    if (!prNumberMatch) {
        throw new Error('Failed to parse PR URL');
    }
    const prNumber = parseInt(prNumberMatch[1], 10);

    // Get full PR info
    return getPRStatus(cwd, prNumber);
}

// Get PR for the current branch
export async function getPRForBranch(cwd: string, branch: string): Promise<PRInfo | null> {
    try {
        const output = await runGh(cwd, [
            'pr',
            'view',
            branch,
            '--json',
            'number,url,title,body,state,isDraft,mergeable,headRefName,baseRefName,additions,deletions,changedFiles,reviewDecision,statusCheckRollup',
        ]);
        return parsePRJson(output);
    } catch {
        return null;
    }
}

// Check out a PR's branch in cwd (gh pr checkout), forks included.
export async function checkoutPR(cwd: string, prNumber: number): Promise<void> {
    await runGh(cwd, ['pr', 'checkout', prNumber.toString()]);
}

// Get PR status by number
export async function getPRStatus(cwd: string, prNumber: number): Promise<PRInfo> {
    const output = await runGh(cwd, [
        'pr',
        'view',
        prNumber.toString(),
        '--json',
        'number,url,title,body,state,isDraft,mergeable,headRefName,baseRefName,additions,deletions,changedFiles,reviewDecision,statusCheckRollup',
    ]);
    return parsePRJson(output);
}

// Parse PR JSON output
function parsePRJson(output: string): PRInfo {
    const data = JSON.parse(output);

    // Parse checks status from statusCheckRollup
    let checksStatus: PRInfo['checksStatus'] = null;
    if (data.statusCheckRollup && data.statusCheckRollup.length > 0) {
        const statuses = data.statusCheckRollup.map((check: { status: string; conclusion: string }) => {
            if (check.status === 'COMPLETED') {
                return check.conclusion === 'SUCCESS' ? 'SUCCESS' : 'FAILURE';
            }
            return 'PENDING';
        });

        if (statuses.every((s: string) => s === 'SUCCESS')) {
            checksStatus = 'SUCCESS';
        } else if (statuses.some((s: string) => s === 'FAILURE')) {
            checksStatus = 'FAILURE';
        } else {
            checksStatus = 'PENDING';
        }
    }

    return {
        number: data.number,
        url: data.url,
        title: data.title,
        body: data.body || '',
        state: data.state,
        isDraft: data.isDraft,
        mergeable: data.mergeable || 'UNKNOWN',
        headRefName: data.headRefName,
        baseRefName: data.baseRefName,
        additions: data.additions,
        deletions: data.deletions,
        changedFiles: data.changedFiles,
        reviewDecision: data.reviewDecision || null,
        checksStatus,
    };
}

// Merge a pull request
// Note: We don't use --delete-branch because in worktree setups, main is often checked out
// in another worktree and git will fail. The PostMergeDialog handles worktree cleanup instead.
export async function mergePR(cwd: string, prNumber: number, method: 'merge' | 'squash' | 'rebase' = 'squash'): Promise<{ success: boolean; error?: string }> {
    try {
        const args = ['pr', 'merge', prNumber.toString(), `--${method}`];
        await runGh(cwd, args);
        return { success: true };
    } catch (error) {
        return {
            success: false,
            error: error instanceof Error ? error.message : 'Unknown error',
        };
    }
}

// Close a pull request without merging
export async function closePR(cwd: string, prNumber: number): Promise<{ success: boolean; error?: string }> {
    try {
        await runGh(cwd, ['pr', 'close', prNumber.toString()]);
        return { success: true };
    } catch (error) {
        return {
            success: false,
            error: error instanceof Error ? error.message : 'Unknown error',
        };
    }
}

// Push current branch to remote (needed before creating PR)
export async function pushBranch(cwd: string, branch: string, force: boolean = false, remote = 'origin'): Promise<{ success: boolean; error?: string }> {
    try {
        // Git reads a bare branch named "+x" as "force-push x", so name both sides.
        const args = ['push', remote, force ? branch : `refs/heads/${branch}:refs/heads/${branch}`];
        if (force) {
            args.splice(1, 0, '--force');
        }
        // Use git push directly since gh doesn't have a push command
        return new Promise((resolve, reject) => {
            const gitProcess = spawn('git', args, {
                cwd,
                env: { ...process.env, GIT_TERMINAL_PROMPT: '0' },
            });

            let stderr = '';
            gitProcess.stderr.on('data', data => {
                stderr += data.toString();
            });

            gitProcess.on('close', code => {
                if (code === 0) {
                    resolve({ success: true });
                } else {
                    reject(new Error(stderr || `git push failed with code ${code}`));
                }
            });

            gitProcess.on('error', reject);
        });
    } catch (error) {
        return {
            success: false,
            error: error instanceof Error ? error.message : 'Unknown error',
        };
    }
}

// Run gh command and capture both stdout and stderr
async function runGhWithStderr(cwd: string, args: string[]): Promise<{ stdout: string; stderr: string }> {
    return new Promise((resolve, reject) => {
        const ghProcess = spawn('gh', args, {
            cwd,
            env: { ...process.env },
            shell: false,
        });

        // Same cap defence as `runGh` above — pathological gh output was
        // tipping the main process into OOM when streamed concat went bad.
        const stdoutChunks: Buffer[] = [];
        const stderrChunks: Buffer[] = [];
        let stdoutLen = 0;
        let aborted = false;

        ghProcess.stdout.on('data', (data: Buffer) => {
            if (aborted) return;
            stdoutLen += data.length;
            if (stdoutLen > GH_MAX_OUTPUT_BYTES) {
                aborted = true;
                try {
                    ghProcess.kill('SIGKILL');
                } catch {
                    /* tolerate */
                }
                reject(
                    new Error(`gh ${args[0] ?? '?'} output exceeded ${(GH_MAX_OUTPUT_BYTES / 1024 / 1024).toFixed(0)}MB — aborted to avoid OOM (cwd=${cwd})`)
                );
                return;
            }
            stdoutChunks.push(data);
        });

        ghProcess.stderr.on('data', (data: Buffer) => {
            if (stderrChunks.length < 256) stderrChunks.push(data);
        });

        ghProcess.on('close', code => {
            if (aborted) return;
            const stdout = Buffer.concat(stdoutChunks).toString('utf8');
            const stderr = Buffer.concat(stderrChunks).toString('utf8');
            // For log commands, we want to capture output even on non-zero exit
            if (code === 0 || stdout || stderr) {
                resolve({ stdout, stderr });
            } else {
                reject(new Error(`gh command failed with code ${code}`));
            }
        });

        ghProcess.on('error', err => {
            reject(err);
        });
    });
}

// Get failed CI run logs for a PR
export async function getFailedCILogs(cwd: string, prNumber: number): Promise<{ logs: string; runId?: number; error?: string }> {
    try {
        // First, get the list of runs for this PR's head branch
        const prInfo = await getPRStatus(cwd, prNumber);
        const branch = prInfo.headRefName;

        // Get the latest failed run
        const runsOutput = await runGh(cwd, [
            'run',
            'list',
            '--branch',
            branch,
            '--status',
            'failure',
            '--limit',
            '1',
            '--json',
            'databaseId,name,conclusion,updatedAt',
        ]);

        const runs = JSON.parse(runsOutput);
        if (!runs || runs.length === 0) {
            return { logs: 'No failed CI runs found.' };
        }

        const failedRun = runs[0];
        const runId = failedRun.databaseId;

        // Get the logs for this run - try --log-failed first
        const { stdout, stderr } = await runGhWithStderr(cwd, ['run', 'view', runId.toString(), '--log-failed']);

        // Combine stdout and stderr as gh may output to either
        let logs = stdout.trim();
        if (!logs && stderr.trim()) {
            // Some versions of gh output logs to stderr
            logs = stderr.trim();
        }

        // If still no logs, try getting the full log
        if (!logs) {
            const fullResult = await runGhWithStderr(cwd, ['run', 'view', runId.toString(), '--log']);
            logs = fullResult.stdout.trim() || fullResult.stderr.trim();
        }

        // If still no logs, get the run details as fallback
        if (!logs) {
            const detailsResult = await runGhWithStderr(cwd, ['run', 'view', runId.toString()]);
            logs = detailsResult.stdout.trim() || detailsResult.stderr.trim() || 'No logs available for this run.';
        }

        return {
            logs,
            runId,
        };
    } catch (error) {
        return {
            logs: '',
            error: error instanceof Error ? error.message : 'Failed to get CI logs',
        };
    }
}

// Check if branch has unpushed commits
export async function hasUnpushedCommits(cwd: string, branch: string, remote = 'origin'): Promise<boolean> {
    try {
        const output = await new Promise<string>((resolve, reject) => {
            const gitProcess = spawn('git', ['rev-list', '--count', `${remote}/${branch}..${branch}`], {
                cwd,
                env: { ...process.env },
            });

            let stdout = '';
            gitProcess.stdout.on('data', data => {
                stdout += data.toString();
            });

            gitProcess.on('close', code => {
                if (code === 0) {
                    resolve(stdout.trim());
                } else {
                    // If origin/branch doesn't exist, all commits are unpushed
                    resolve('1');
                }
            });

            gitProcess.on('error', reject);
        });

        return parseInt(output, 10) > 0;
    } catch {
        return true;
    }
}
