import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { buildCommitMessageInstructions } from './commitMessagePrompt';
import { gitPrefs, gitSettingsError } from './gitPrefs';
import {
    branchRemote,
    commit,
    createBranch,
    createWorktree,
    fetchAndGetLatestRef,
    generatedBranch,
    getStatus,
    push,
    renameBranch,
    withoutCredentials,
} from './gitService';
import { hasUnpushedCommits, pushBranch } from './githubService';

const prefs = gitPrefs({ git: { defaultRemote: ' fork ', defaultBaseBranch: 'release', branchPrefix: 'team/', pushAfterCommit: true } });

describe('Git workflow settings', () => {
    it('rejects malformed updates and ignores unsafe stored values', () => {
        expect(gitSettingsError({ git: null })).toBeTruthy();
        for (const git of [
            { defaultRemote: [] },
            { defaultBaseBranch: false },
            { branchPrefix: null },
            { pushAfterCommit: 'true' },
            { commitInstructions: 1 },
        ]) {
            expect(gitSettingsError({ git })).toBeTruthy();
            expect(gitPrefs({ git })).toEqual(gitPrefs({}));
        }
        for (const name of ['--force', '-x', 'a..b', '.bad', 'bad.lock/x', 'x//y', 'a:b', 'a@{b', 'a\\b', 'a\x00b', 'a\x7fb', 'a\x85b', '界'.repeat(34)]) {
            const settings = { git: { defaultRemote: name, defaultBaseBranch: name, branchPrefix: name } };
            expect(gitSettingsError(settings)).toBeTruthy();
            expect(gitPrefs(settings)).toEqual(gitPrefs({}));
        }
        expect(gitSettingsError({ git: { defaultRemote: '', defaultBaseBranch: ' HEAD ', branchPrefix: '界'.repeat(33) } })).toBeUndefined();
        expect(gitSettingsError({ git: { branchPrefix: 'x'.repeat(100) } })).toBeTruthy();
    });

    it('keeps the language rules and appends up to 4000 Unicode characters of instructions', () => {
        const original = buildCommitMessageInstructions('ja');
        expect(buildCommitMessageInstructions('ja', gitPrefs({ git: { commitInstructions: '  ' } }).commitInstructions)).toBe(original);
        const own = '🦊'.repeat(4000);
        expect(gitSettingsError({ git: { commitInstructions: own } })).toBeUndefined();
        const settings = { git: { commitInstructions: `  ${own}extra` } };
        expect(gitSettingsError(settings)).toContain('4000');
        const prompt = buildCommitMessageInstructions('ja', gitPrefs(settings).commitInstructions);
        expect(prompt.startsWith(original + '\n\n')).toBe(true);
        expect(prompt.endsWith('\n' + own)).toBe(true);
    });
});

describe('local Git workflows', () => {
    let root: string;
    let repo: string;
    const git = (cwd: string, ...args: string[]) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim();
    const remote = (name: string) => {
        const dir = path.join(root, name + ' remote.git');
        git(root, 'init', '-q', '--bare', '-b', 'main', dir);
        git(repo, 'remote', 'add', name, dir);
        return dir;
    };
    const stage = (text: string) => {
        fs.writeFileSync(path.join(repo, 'file'), text);
        git(repo, 'add', 'file');
    };

    beforeEach(() => {
        vi.stubEnv('GIT_CONFIG_GLOBAL', os.devNull);
        vi.stubEnv('GIT_CONFIG_NOSYSTEM', '1');
        vi.stubEnv('GIT_ALLOW_PROTOCOL', 'file');
        root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'alma-git-workflow-')));
        repo = path.join(root, 'app');
        git(root, 'init', '-q', '-b', 'main', repo);
        git(repo, 'config', 'user.name', 'Test');
        git(repo, 'config', 'user.email', 'test@example.invalid');
        stage('base');
        git(repo, 'commit', '-qm', 'base');
    });

    afterEach(() => {
        vi.unstubAllEnvs();
        fs.rmSync(root, { recursive: true, force: true });
    });

    it('uses the preferred remote and base only where they exist, after the project base', async () => {
        git(repo, 'branch', 'release');
        expect(await fetchAndGetLatestRef(repo, null, prefs)).toBe('release');
        remote('origin');
        remote('fork');
        git(repo, 'push', '-q', 'origin', 'main');
        stage('release');
        git(repo, 'commit', '-qm', 'release');
        git(repo, 'push', '-q', 'fork', 'main:release', 'main');
        expect(await fetchAndGetLatestRef(repo, 'main', prefs)).toBe('fork/main');
        expect(await fetchAndGetLatestRef(repo, 'HEAD', prefs)).toBeNull();
        expect(await fetchAndGetLatestRef(repo, null, prefs)).toBe('fork/release');
        expect(await getStatus(repo, prefs.defaultRemote)).toMatchObject({ ahead: 0 });
        expect(await getStatus(repo)).toMatchObject({ ahead: 1 });
        git(repo, 'remote', 'remove', 'fork');
        git(repo, 'branch', '-d', 'release');
        expect(await fetchAndGetLatestRef(repo, null, prefs)).toBe('origin/main');
    });

    it('prefixes generated branches once without changing folders or names the user typed', async () => {
        const branch = await generatedBranch(repo, 'quick-fox', prefs.branchPrefix);
        const wt = await createWorktree(repo, branch, path.join(root, 'quick-fox'));
        expect(git(wt.path, 'branch', '--show-current')).toBe('team/quick-fox');
        const renamed = await generatedBranch(wt.path, 'team/add-tests', prefs.branchPrefix);
        await renameBranch(wt.path, branch, renamed);
        expect(git(wt.path, 'branch', '--show-current')).toBe('team/add-tests');
        await createBranch(repo, 'manual');
        expect(git(repo, 'branch', '--show-current')).toBe('manual');
        expect(await generatedBranch(repo, 'quick-fox', 'manual/sub/')).toBe('quick-fox');
    });

    it('does not publish unless both the client and the saved setting opt in with boolean true', async () => {
        const fork = remote('fork');
        for (const [i, optIn] of [undefined, false, 'true', 1, true].entries()) {
            stage(String(i));
            const result = await commit(repo, `local-${i}`, optIn === true ? gitPrefs({}) : prefs, optIn);
            expect(result).not.toHaveProperty('pushed');
            expect(result).not.toHaveProperty('pushError');
            expect(git(fork, 'branch', '--list')).toBe('');
        }
    });

    it('publishes the same branch, not its upstream base, and respects subsequent Git and explicit choices', async () => {
        const origin = remote('origin');
        const fork = remote('fork');
        git(repo, 'push', '-q', 'origin', 'main');
        git(repo, 'checkout', '-qb', 'topic', 'origin/main');
        git(repo, 'config', 'push.default', 'upstream');
        stage('first');
        const first = await commit(repo, 'first', prefs, true);
        expect(first.pushed).toBe(true);
        expect(git(fork, 'rev-parse', 'topic')).toBe(first.hash);
        expect(git(origin, 'rev-parse', 'main')).toBe(first.parentHashes[0]);
        expect(git(repo, 'rev-parse', '--abbrev-ref', '@{u}')).toBe('fork/topic');
        git(repo, 'config', 'branch.topic.pushRemote', 'origin');
        stage('second');
        const second = await commit(repo, 'second', prefs, true);
        expect(git(origin, 'rev-parse', 'topic')).toBe(second.hash);
        expect(git(fork, 'rev-parse', 'topic')).toBe(first.hash);
        await push(repo, 'fork', 'topic', false, prefs);
        expect(git(fork, 'rev-parse', 'topic')).toBe(second.hash);
    });

    it.each(['remote.pushDefault', 'branch.main.pushRemote'])('sets the upstream only when asked to with %s set', async key => {
        remote('origin');
        const fork = remote('fork');
        git(repo, 'config', key, 'fork');
        const settings = gitPrefs({ git: { defaultRemote: 'origin', pushAfterCommit: true } });
        const upstream = () => git(repo, 'for-each-ref', '--format=%(upstream:short)', 'refs/heads/main');
        stage('new');
        const saved = await commit(repo, 'save', settings, true);
        expect(saved.pushed).toBe(true);
        await push(repo, undefined, undefined, false, settings);
        expect(upstream()).toBe('');
        await push(repo, undefined, undefined, true, settings);
        expect(upstream()).toBe('fork/main');
        expect(git(fork, 'rev-parse', 'main')).toBe(saved.hash);
    });

    it('keeps the single local commit on rejection, hides credentials and retries only the push', async () => {
        const fork = remote('fork');
        const hook = path.join(repo, '.git', 'hooks', 'pre-push');
        fs.writeFileSync(hook, '#!/bin/sh\necho https://user:secret@example.invalid/repo >&2\nexit 1\n', { mode: 0o755 });
        stage('new');
        const result = await commit(repo, 'save', prefs, true);
        expect(result).toMatchObject({ hash: git(repo, 'rev-parse', 'HEAD'), pushed: false, pushError: expect.stringContaining('failed') });
        expect(JSON.stringify(result)).not.toContain('example.invalid/repo');
        expect(git(fork, 'branch', '--list')).toBe('');
        fs.unlinkSync(hook);
        await push(repo, undefined, undefined, false, prefs);
        expect(git(fork, 'rev-parse', 'main')).toBe(result.hash);
        expect(git(repo, 'rev-list', '--count', 'HEAD')).toBe('2');
    });

    // Commits with a pre-push hook and lets the 45 seconds for the push pass once
    // the hook has made the file `ready`. Only the clock is fake: git, the hook
    // and the pipes they hold are real. The hook writes its process ids to `pids`.
    const commitPastTheLimit = async (hook: string) => {
        const realTimeout = setTimeout;
        const sleep = (ms: number) => new Promise<void>(done => realTimeout(done, ms));
        const running = () =>
            fs
                .readFileSync(path.join(root, 'pids'), 'utf8')
                .trim()
                .split(/\s+/)
                .filter(pid => {
                    try {
                        return process.kill(Number(pid), 0);
                    } catch {
                        return false;
                    }
                });
        fs.writeFileSync(path.join(repo, '.git', 'hooks', 'pre-push'), `#!/bin/sh\ncd "${root}"\n${hook}`, { mode: 0o755 });
        stage('new');
        vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
        try {
            const saved = commit(repo, 'save', prefs, true);
            while (!fs.existsSync(path.join(root, 'ready'))) await sleep(20);
            expect(running()).not.toEqual([]);
            vi.advanceTimersByTime(45_000);
            const result = await Promise.race([saved, sleep(1500).then(() => 'still waiting for git')]);
            await sleep(100);
            return { result, running: running() };
        } finally {
            vi.useRealTimers();
            for (const pid of running()) process.kill(Number(pid), 'SIGKILL');
        }
    };

    it('stops a push whose hook hangs at 45 seconds, and what the hook started', async () => {
        const fork = remote('fork');
        const { result, running } = await commitPastTheLimit('sleep 30 &\necho $$ $! > pids\ntouch ready\nwait\n');
        expect(result).toMatchObject({ hash: git(repo, 'rev-parse', 'HEAD'), pushed: false, pushError: expect.stringContaining('failed') });
        expect(running).toEqual([]);
        expect(git(fork, 'branch', '--list')).toBe('');
    });

    it('reports a push that landed although a process of its hook still holds the output', async () => {
        const fork = remote('fork');
        const afterGit = '(while kill -0 $PPID; do sleep 0.05; done 2>/dev/null; touch ready; exec sleep 30) &\necho $! > pids\n';
        const { result } = await commitPastTheLimit(afterGit);
        expect(result).toMatchObject({ pushed: true });
        expect(git(fork, 'rev-parse', 'main')).toBe(git(repo, 'rev-parse', 'HEAD'));
    });

    it('never overwrites a divergent remote branch', async () => {
        const fork = remote('fork');
        git(repo, 'checkout', '-qb', 'other');
        stage('theirs');
        git(repo, 'commit', '-qm', 'theirs');
        git(repo, 'push', '-q', 'fork', 'other:main');
        git(repo, 'checkout', '-q', 'main');
        stage('ours');
        expect(await commit(repo, 'ours', prefs, true)).toMatchObject({ pushed: false, pushError: expect.any(String) });
        expect(git(fork, 'rev-parse', 'main')).toBe(git(repo, 'rev-parse', 'other'));
        expect(git(repo, 'log', '-1', '--format=%s')).toBe('ours');
    });

    it('does not push a different branch checked out by a post-commit hook', async () => {
        const fork = remote('fork');
        git(repo, 'branch', 'other');
        fs.writeFileSync(path.join(repo, '.git', 'hooks', 'post-commit'), '#!/bin/sh\ngit symbolic-ref HEAD refs/heads/other\n', { mode: 0o755 });
        stage('new');
        const result = await commit(repo, 'save', prefs, true);
        expect(git(repo, 'branch', '--show-current')).toBe('other');
        expect(result).toMatchObject({ hash: git(repo, 'rev-parse', 'main'), pushed: false, pushError: expect.any(String) });
        expect(git(fork, 'branch', '--list')).toBe('');
    });

    it('distinguishes no remote from detached HEAD and rejects option-like inputs', async () => {
        stage('local');
        const saved = await commit(repo, 'local', prefs, true);
        expect(saved.pushed).toBe(false);
        expect(saved).not.toHaveProperty('pushError');
        git(repo, 'checkout', '-q', '--detach');
        stage('detached');
        expect(await commit(repo, 'detached', prefs, true)).toMatchObject({ pushed: false, pushError: expect.any(String) });
        await expect(push(repo, '--force')).rejects.toThrow('Invalid git argument');
        await expect(push(repo, 'origin', '+main')).rejects.toThrow('Force push');
        await expect(fetchAndGetLatestRef(repo, '--orphan', prefs)).rejects.toThrow('Invalid base');
    });

    it('does not report a pruned upstream as pushed', async () => {
        const origin = remote('origin');
        git(repo, 'checkout', '-qb', 'topic');
        git(repo, 'push', '-q', '-u', 'origin', 'topic', 'main');
        stage('change');
        git(repo, 'commit', '-qm', 'change');
        git(origin, 'branch', '-D', 'topic');
        git(repo, 'fetch', '-q', '--prune', 'origin');
        expect(await getStatus(repo)).toMatchObject({ branch: 'topic', upstream: null, ahead: 0 });
        git(repo, 'push', '-q', 'origin', 'topic');
        expect(await getStatus(repo)).toMatchObject({ branch: 'topic', upstream: 'origin/topic', ahead: 0 });
        // A clone of an empty repository can pull before its first commit.
        git(repo, 'symbolic-ref', 'HEAD', 'refs/heads/new');
        git(repo, 'config', 'branch.new.remote', 'origin');
        git(repo, 'config', 'branch.new.merge', 'refs/heads/main');
        expect(await getStatus(repo)).toMatchObject({ branch: 'new', upstream: 'origin/main', ahead: 0 });
    });

    it('compares with, and opens a PR from, the remote push takes the branch to', async () => {
        remote('origin');
        const fork = remote('fork');
        git(repo, 'push', '-q', '-u', 'origin', 'main');
        git(repo, 'push', '-q', 'fork', 'main');
        stage('change');
        const saved = await commit(repo, 'save', prefs, true);
        expect(saved.pushed).toBe(true);
        expect(git(fork, 'rev-parse', 'main')).toBe(saved.parentHashes[0]);
        expect(await getStatus(repo, 'fork')).toMatchObject({ upstream: 'origin/main', ahead: 0 });
        expect(await branchRemote(repo, 'main', 'fork')).toBe('origin');
        expect(await branchRemote(repo, 'topic', 'fork')).toBe('fork');
        expect(await branchRemote(repo, 'main', '')).toBeNull();
    });

    it('takes the settings of this very branch in the order git push does', async () => {
        remote('origin');
        remote('fork');
        const name = 'Fix.a+(b)|{c}$]界';
        const key = `branch.${name}`;
        for (const other of ['fix.a+(b)|{c}$]界', 'FixXa+(b)|{c}$]界', 'Fix.a', `${name}.merge`]) {
            git(repo, 'config', `branch.${other}.pushRemote`, 'other');
        }
        const steps: [string[], string][] = [
            [[`${key}.remote`, 'origin'], 'fork'],
            [[`${key}.merge`, 'refs/heads/main'], 'fork'], // a worktree's base
            [[`${key}.merge`, `refs/heads/${name}`], 'origin'],
            [[`${key}.remote`, '.'], 'fork'],
            [['remote.pushDefault', 'mine'], 'mine'],
            [['--add', `${key}.pushRemote`, 'first'], 'first'],
            [['--add', `${key}.pushRemote`, ' last '], 'last'],
            [['--add', `${key}.pushRemote`, ''], 'mine'],
        ];
        expect(await branchRemote(repo, name, 'fork')).toBe('fork');
        for (const [config, want] of steps) {
            git(repo, 'config', ...config);
            expect(await branchRemote(repo, name, 'fork'), config.join(' ')).toBe(want);
        }
    });

    // The Git panel asks for the status every five seconds.
    it('reads the push settings for a status in one git process', async () => {
        remote('origin');
        git(repo, 'push', '-q', '-u', 'origin', 'main');
        const trace = path.join(root, 'trace');
        vi.stubEnv('GIT_TRACE2_EVENT', trace);
        await getStatus(repo, 'origin');
        const started = fs
            .readFileSync(trace, 'utf8')
            .split('\n')
            .filter(line => line.includes('"event":"start"'));
        expect(started.filter(line => line.includes('"config",'))).toHaveLength(1);
    });

    it('checks and pushes the PR branch on the same remote', async () => {
        remote('origin');
        remote('fork');
        git(repo, 'push', '-q', 'origin', 'main');
        expect(await hasUnpushedCommits(repo, 'main', 'fork')).toBe(true);
        expect(await pushBranch(repo, 'main', false, 'fork')).toEqual({ success: true });
        expect(await hasUnpushedCommits(repo, 'main', 'fork')).toBe(false);
    });

    it('never turns a branch prefix into a force push of another branch', async () => {
        const origin = remote('origin');
        const branch = await generatedBranch(repo, 'x', gitPrefs({ git: { branchPrefix: '+team/' } }).branchPrefix);
        expect(branch).toBe('+team/x');
        git(repo, 'checkout', '-qb', 'theirs');
        stage('theirs');
        git(repo, 'commit', '-qm', 'theirs');
        git(repo, 'push', '-q', 'origin', 'theirs:refs/heads/team/x');
        git(repo, 'checkout', '-q', 'main');
        git(repo, 'branch', 'team/x');
        git(repo, 'branch', branch);
        expect(await pushBranch(repo, branch)).toEqual({ success: true });
        expect(git(origin, 'rev-parse', 'refs/heads/team/x')).toBe(git(repo, 'rev-parse', 'theirs'));
        expect(git(origin, 'rev-parse', 'refs/heads/+team/x')).toBe(git(repo, 'rev-parse', 'main'));
    });

    it('still explains a refused push without the credentials of the remote', async () => {
        remote('origin');
        const hook = path.join(repo, '.git', 'hooks', 'pre-push');
        fs.writeFileSync(hook, '#!/bin/sh\necho "cannot reach https://someone:hunter2@example.invalid/repo" >&2\nexit 1\n', { mode: 0o755 });
        for (const refused of [() => push(repo, 'origin', 'main'), () => pushBranch(repo, 'main')]) {
            const message = await refused().then(
                () => '',
                (e: Error) => withoutCredentials(e.message)
            );
            expect(message).toContain('cannot reach https://example.invalid/repo');
            expect(message).not.toContain('hunter2');
        }
        expect(withoutCredentials('fatal: https://someone:p@ss@example.invalid/repo')).toBe('fatal: https://example.invalid/repo');
    });

    it('says the commit exists when it cannot be read back, so nobody commits twice', async () => {
        const broken = '#!/bin/sh\ngit symbolic-ref HEAD refs/heads/unborn\n';
        fs.writeFileSync(path.join(repo, '.git', 'hooks', 'post-commit'), broken, { mode: 0o755 });
        stage('new');
        await expect(commit(repo, 'save')).rejects.toThrow('The commit was saved locally');
        expect(git(repo, 'log', '-1', '--format=%s', 'main')).toBe('save');
        expect(git(repo, 'rev-list', '--count', 'main')).toBe('2');
    });

    it('keeps the PR push defaults: origin, no force, and git’s own message when it is refused', async () => {
        const origin = remote('origin');
        git(repo, 'checkout', '-qb', 'other');
        stage('theirs');
        git(repo, 'commit', '-qm', 'theirs');
        git(repo, 'push', '-q', 'origin', 'other:main');
        git(repo, 'checkout', '-q', 'main');
        stage('ours');
        git(repo, 'commit', '-qm', 'ours');
        await expect(pushBranch(repo, 'main')).rejects.toThrow(/rejected/);
        expect(git(origin, 'rev-parse', 'main')).toBe(git(repo, 'rev-parse', 'other'));
        git(repo, 'checkout', '-q', 'other');
        stage('more');
        git(repo, 'commit', '-qm', 'more');
        expect(await pushBranch(repo, 'other')).toEqual({ success: true });
        expect(git(origin, 'rev-parse', 'other')).toBe(git(repo, 'rev-parse', 'other'));
    });
});
