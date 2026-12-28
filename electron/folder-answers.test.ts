import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FolderAnswers, guardedPlaces, silentFolderText } from './folder-answers';

let root: string;
let guarded: string;
let opens: string[];
let free: (() => void)[];

/** An open that returns only when the test lets it, like one macOS holds back. */
const held = (dir: string) => {
    opens.push(path.basename(dir));
    return new Promise<void>(r => free.push(r));
};
const atOnce = async (dir: string) => void opens.push(path.basename(dir));
const make = (name: string) => {
    const dir = path.join(guarded, name);
    fs.mkdirSync(dir, { recursive: true });
    return dir;
};

beforeEach(() => {
    root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'answers-')));
    guarded = path.join(root, 'Documents');
    fs.mkdirSync(guarded);
    opens = [];
    free = [];
    vi.spyOn(console, 'warn').mockImplementation(() => {});
    vi.spyOn(console, 'log').mockImplementation(() => {});
});

afterEach(() => {
    vi.restoreAllMocks();
    fs.rmSync(root, { recursive: true, force: true });
});

describe('folder-answers', () => {
    it('asks nothing about folders outside the guarded places', async () => {
        const f = new FolderAnswers([guarded], held);
        expect(await f.answers(root, 20)).toBe(true);
        expect(await f.answers(path.join(guarded, 'missing'), 20)).toBe(true);
        expect(await f.answers('', 20)).toBe(true);
        expect(opens).toEqual([]);
        expect(guardedPlaces('linux')).toEqual([]);
        expect(guardedPlaces('darwin', '/Users/me')).toContain('/Users/me/Documents');
    });

    it('opens an answering folder once, also behind a link', async () => {
        const f = new FolderAnswers([guarded], atOnce);
        const dir = make('skill');
        const link = path.join(root, 'link');
        fs.symlinkSync(dir, link);
        expect(await f.answers(link, 1000)).toBe(true);
        expect(await f.answers(dir, 1000)).toBe(true);
        expect(opens).toEqual(['skill']);
    });

    it('waits once for a silent folder and reads it again after the answer', async () => {
        const f = new FolderAnswers([guarded], held);
        const dir = make('chat');
        expect(await f.answers(dir, 30)).toBe(false);
        const t = Date.now();
        expect(await f.answers(dir, 60_000)).toBe(false);
        expect(Date.now() - t).toBeLessThan(5000);
        expect(opens).toEqual(['chat']);
        free[0]();
        await new Promise(r => setTimeout(r, 0));
        expect(await f.answers(dir, 30)).toBe(true);
        expect(opens).toEqual(['chat']);
    });

    it('keeps the number of stuck opens small', async () => {
        const f = new FolderAnswers([guarded], held);
        for (let i = 0; i < 12; i++) expect(await f.answers(make(`s${i}`), 5)).toBe(false);
        expect(opens.length).toBe(8);
    });

    it('says what to do', () => {
        expect(silentFolderText('/Users/me/Documents/Alma/x')).toContain('/Users/me/Documents/Alma/x');
    });
});
