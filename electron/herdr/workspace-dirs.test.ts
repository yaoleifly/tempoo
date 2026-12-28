import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';
import { HerdrWorkspaceDirs, normalizeWorkspaceDirs, withAddDirs } from './workspace-dirs';

describe('withAddDirs', () => {
    it("adds Claude Code's after its other words, once each", () => {
        expect(withAddDirs('claude', ['--model', 'opus'], ['/a', '/b'])).toEqual(['--model', 'opus', '--add-dir', '/a', '--add-dir', '/b']);
        // A restart keeps --add-dir: not added twice.
        expect(withAddDirs('claude', ['--add-dir', '/a', '--resume', 's1'], ['/a', '/b'])).toEqual(['--add-dir', '/a', '--resume', 's1', '--add-dir', '/b']);
    });
    it('adds extra folders on a fresh Codex launch, but lets resume restore the saved workspace', () => {
        expect(withAddDirs('codex', ['--profile', 'resume'], ['/a'])).toEqual(['--add-dir', '/a', '--profile', 'resume']);
        const args = ['--no-daemon', 'resume', 'id1'];
        expect(withAddDirs('codex', args, ['/a', '/b'])).toBe(args);
    });
    it('leaves an agent without --add-dir alone', () => {
        const args = ['--x'];
        expect(withAddDirs('pi', args, ['/a'])).toBe(args);
        expect(withAddDirs('claude', args, [])).toBe(args);
    });
});

describe('normalizeWorkspaceDirs', () => {
    const home = path.resolve('/home/u');
    it('expands ~ and drops blanks, repeats and the main folder', () => {
        expect(normalizeWorkspaceDirs(['~/lib', '', path.resolve('/w/app'), path.resolve('/w/api'), path.resolve('/w/api') + path.sep], path.resolve('/w/app'), home)).toEqual([
            path.join(home, 'lib'),
            path.resolve('/w/api'),
        ]);
    });
    it('refuses a relative path or a non-list', () => {
        expect(() => normalizeWorkspaceDirs(['lib'], null, home)).toThrow(/absolute/);
        expect(() => normalizeWorkspaceDirs('/a', null, home)).toThrow();
    });
});

describe('HerdrWorkspaceDirs', () => {
    it('keeps each workspace’s folders across a restart and forgets an emptied one', () => {
        const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'wsdirs-')), 'workspace-dirs.json');
        const a = new HerdrWorkspaceDirs(file);
        expect(a.any()).toBe(false);
        a.set('w1', ['/a']);
        a.set('w2', ['/b']);
        a.set('w2', []);
        const b = new HerdrWorkspaceDirs(file);
        expect(b.all()).toEqual({ w1: ['/a'] });
        expect(b.get('w2')).toEqual([]);
    });
});
