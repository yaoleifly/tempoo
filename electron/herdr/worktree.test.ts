import { execFileSync } from 'child_process';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { gitPrefs } from '../gitPrefs';
import { HerdrWorktreeSettings, makeWorktree, normalizeBase, parseWorktreeOutput, windowsPathOfMsys, WORKTREE_SCRIPT, worktreeNames } from './worktree';

const git = (cwd: string, ...args: string[]) => execFileSync('git', args, { cwd, encoding: 'utf8', env: { ...process.env, GIT_CONFIG_NOSYSTEM: '1' } }).trim();

describe('HerdrWorktreeSettings', () => {
    let dir: string;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'wt-settings-'));
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    it('remembers each workspace’s choice across restarts', () => {
        const file = path.join(dir, 'worktree-settings.json');
        const s = new HerdrWorktreeSettings(file);
        expect(s.get('w1')).toBeNull();
        expect(s.set('w1', { on: true }, '/r/app')).toEqual({ on: true, base: null });
        expect(s.set('w1', { base: 'develop' })).toEqual({ on: true, base: 'develop' });
        expect(s.set('w2', { on: false }, '/r/other')).toEqual({ on: false, base: null });
        const again = new HerdrWorktreeSettings(file);
        expect(again.get('w1')).toEqual({ on: true, base: 'develop' });
        expect(again.get('w2')).toEqual({ on: false, base: null });
    });

    it('a new workspace in a folder takes the newest choice made there', () => {
        const s = new HerdrWorktreeSettings(path.join(dir, 'f.json'));
        s.set('old', { on: true, base: 'main' }, '/r/app/');
        expect(s.get('new', '/r/app')).toEqual({ on: true, base: 'main' });
        expect(s.get('new', '/r/elsewhere')).toBeNull();
        s.set('new', { on: false }, '/r/app');
        expect(s.get('newer', '/r/app')).toEqual({ on: false, base: 'main' });
    });

    it('a base of "" goes back to the default branch; option-like names are refused', () => {
        const s = new HerdrWorktreeSettings(path.join(dir, 'f.json'));
        s.set('w', { base: 'release/1.2' });
        expect(s.set('w', { base: '' })).toEqual({ on: false, base: null });
        expect(() => normalizeBase('--upload-pack=x')).toThrow();
        expect(() => normalizeBase('a..b')).toThrow();
        expect(normalizeBase('  HEAD ')).toBe('HEAD');
    });
});

describe('parseWorktreeOutput', () => {
    it('reads the OK line and the errors', () => {
        expect(parseWorktreeOutput('noise\nOK\t/h/alma/worktrees/app/brave-otter\tbrave-otter\tsrc/\n', null)).toEqual({
            path: '/h/alma/worktrees/app/brave-otter',
            branch: 'brave-otter',
            prefix: 'src/',
        });
        expect(() => parseWorktreeOutput('ERR\tnot_git\t/tmp\n', null)).toThrow(/isn’t in a git repository/);
        expect(() => parseWorktreeOutput('ERR\tbad_base\tnope\n', 'nope')).toThrow(/no branch “nope”/);
        expect(() => parseWorktreeOutput('', null)).toThrow();
    });

    it('names are adjective-animal and distinct', () => {
        const names = worktreeNames(8);
        expect(new Set(names).size).toBe(8);
        for (const n of names) expect(n).toMatch(/^[a-z0-9]+(-[a-z0-9]+)+$/);
    });

    it('MSYS paths become Windows ones', () => {
        expect(windowsPathOfMsys('/c/Users/x/alma/worktrees/app/a-b')).toBe('C:\\Users\\x\\alma\\worktrees\\app\\a-b');
    });
});

describe.skipIf(process.platform === 'win32')('makeWorktree (sh + git)', () => {
    let root: string;
    let home: string;
    let origin: string;
    let repo: string;
    const env = { ...process.env };

    beforeEach(() => {
        root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'wt-make-')));
        home = path.join(root, 'home');
        fs.mkdirSync(home);
        process.env.ALMA_WORKTREES_DIR = path.join(home, 'alma', 'worktrees');
        process.env.GIT_AUTHOR_NAME = process.env.GIT_COMMITTER_NAME = 't';
        process.env.GIT_AUTHOR_EMAIL = process.env.GIT_COMMITTER_EMAIL = 't@t';
        origin = path.join(root, 'origin.git');
        git(root, 'init', '--bare', '-b', 'main', origin);
        repo = path.join(root, 'app');
        git(root, 'clone', '-q', origin, repo);
        fs.mkdirSync(path.join(repo, 'src'));
        fs.writeFileSync(path.join(repo, 'src', 'a.txt'), 'one');
        git(repo, 'add', '.');
        git(repo, 'commit', '-qm', 'one');
        git(repo, 'push', '-q', 'origin', 'main');
        git(repo, 'checkout', '-qb', 'feature');
        fs.writeFileSync(path.join(repo, 'src', 'a.txt'), 'feature');
        git(repo, 'commit', '-qam', 'feature');
    });
    afterEach(() => {
        process.env = { ...env };
        fs.rmSync(root, { recursive: true, force: true });
    });

    it('starts from the remote default branch, opens in the same subfolder', async () => {
        // origin/main moves on after the clone: the worktree takes the fetched one.
        const other = path.join(root, 'other');
        git(root, 'clone', '-q', origin, other);
        fs.writeFileSync(path.join(other, 'src', 'a.txt'), 'two');
        git(other, 'commit', '-qam', 'two');
        git(other, 'push', '-q', 'origin', 'main');

        const made = await makeWorktree({ cwd: path.join(repo, 'src'), base: null, names: ['brave-otter'] });
        expect(made.branch).toBe('brave-otter');
        expect(made.path).toBe(path.join(home, 'alma', 'worktrees', 'app', 'brave-otter'));
        expect(made.cwd).toBe(path.join(made.path, 'src'));
        expect(fs.readFileSync(path.join(made.cwd, 'a.txt'), 'utf8')).toBe('two');
        expect(git(made.path, 'rev-parse', '--abbrev-ref', 'HEAD')).toBe('brave-otter');
    });

    it('fetches once a minute at most: a tab right after another skips the round trip', async () => {
        const other = path.join(root, 'other');
        git(root, 'clone', '-q', origin, other);
        const push = (text: string) => {
            fs.writeFileSync(path.join(other, 'src', 'a.txt'), text);
            git(other, 'commit', '-qam', text);
            git(other, 'push', '-q', 'origin', 'main');
        };
        push('two');
        const first = await makeWorktree({ cwd: repo, base: null, names: ['first-one'] });
        expect(fs.readFileSync(path.join(first.path, 'src', 'a.txt'), 'utf8')).toBe('two');
        push('three');
        const second = await makeWorktree({ cwd: repo, base: 'main', names: ['second-one'] });
        expect(fs.readFileSync(path.join(second.path, 'src', 'a.txt'), 'utf8')).toBe('two');
        // A minute on, it fetches again.
        const fetchHead = path.join(repo, '.git', 'FETCH_HEAD');
        const old = new Date(Date.now() - 2 * 60_000);
        fs.utimesSync(fetchHead, old, old);
        const third = await makeWorktree({ cwd: repo, base: null, names: ['third-one'] });
        expect(fs.readFileSync(path.join(third.path, 'src', 'a.txt'), 'utf8')).toBe('three');
    });

    it('HEAD starts from the branch checked out; a taken name is skipped', async () => {
        git(repo, 'branch', 'taken-name');
        const made = await makeWorktree({ cwd: repo, base: 'HEAD', names: ['taken-name', 'calm-fox'] });
        expect(made.branch).toBe('calm-fox');
        expect(fs.readFileSync(path.join(made.path, 'src', 'a.txt'), 'utf8')).toBe('feature');
        // From inside that worktree, the next one is still filed under the repo's name.
        const next = await makeWorktree({ cwd: made.path, base: 'feature', names: ['quick-owl'] });
        expect(next.path).toBe(path.join(home, 'alma', 'worktrees', 'app', 'quick-owl'));
        expect(fs.readFileSync(path.join(next.path, 'src', 'a.txt'), 'utf8')).toBe('feature');
    });

    it('quotes preferences on a remote shell and keeps the prefix out of the folder name', async () => {
        const fork = path.join(root, 'fork.git');
        git(root, 'init', '--bare', '-b', 'main', fork);
        git(repo, 'remote', 'add', 'fork', fork);
        git(repo, 'push', '-q', 'fork', 'feature:release', 'main');
        const prefs = gitPrefs({ git: { defaultRemote: 'fork', defaultBaseBranch: 'release', branchPrefix: "dev's/$USER/" } });
        git(repo, 'branch', "dev's/$USER/taken");
        const made = await makeWorktree({
            cwd: repo,
            base: null,
            machine: 'box',
            git: prefs,
            names: ['taken', 'new'],
            exec: async (_, line) => ({ code: 0, stdout: execFileSync('sh', ['-c', line]) }),
        });
        expect(git(made.path, 'branch', '--show-current')).toBe("dev's/$USER/new");
        expect(path.basename(made.path)).toBe('new');
        expect(git(made.path, 'rev-parse', 'HEAD')).toBe(git(repo, 'rev-parse', 'feature'));
        const explicit = await makeWorktree({ cwd: repo, base: 'main', git: prefs, names: ['other'] });
        expect(git(explicit.path, 'rev-parse', 'HEAD')).toBe(git(repo, 'rev-parse', 'main'));
    });

    it('falls back when a preferred remote, base and prefix folder are unavailable', async () => {
        const prefs = gitPrefs({ git: { defaultRemote: 'gone', defaultBaseBranch: 'missing', branchPrefix: 'main/team/' } });
        const made = await makeWorktree({ cwd: repo, base: null, git: prefs, names: ['fallback'] });
        expect(made.branch).toBe('fallback');
        expect(git(made.path, 'rev-parse', 'HEAD')).toBe(git(repo, 'rev-parse', 'main'));
    });

    it('a missing base and a folder outside git are errors', async () => {
        await expect(makeWorktree({ cwd: repo, base: 'nope', names: ['x-y'] })).rejects.toThrow(/no branch “nope”/);
        await expect(makeWorktree({ cwd: home, base: null, names: ['x-y'] })).rejects.toThrow(/isn’t in a git repository/);
    });

    it('runs on another machine through its exec, as one shell line', async () => {
        const lines: string[] = [];
        const made = await makeWorktree({
            cwd: repo,
            base: 'main',
            machine: 'box',
            names: ["it's-fine"],
            exec: async (machine, line) => {
                expect(machine).toBe('box');
                lines.push(line);
                return { code: 0, stdout: execFileSync('sh', ['-c', line], { encoding: 'buffer' }) };
            },
        });
        expect(lines).toHaveLength(1);
        expect(made.branch).toBe("it's-fine");
        expect(fs.readFileSync(path.join(made.path, 'src', 'a.txt'), 'utf8')).toBe('one');
    });

    it('puts it in the Worktree folder setting’s folder', async () => {
        const big = path.join(root, 'big drive', 'wt');
        const made = await makeWorktree({ cwd: repo, base: 'main', worktreesDir: big, names: ['wide-elk'] });
        expect(made.path).toBe(path.join(big, 'app', 'wide-elk'));
        expect(fs.readFileSync(path.join(made.path, 'src', 'a.txt'), 'utf8')).toBe('one');
    });

    it('the script is POSIX sh', () => {
        execFileSync('sh', ['-n', '-c', WORKTREE_SCRIPT]);
    });
});
