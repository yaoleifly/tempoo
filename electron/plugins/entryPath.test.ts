import path from 'node:path';
import JSZip from 'jszip';
import { describe, expect, it } from 'vitest';
import { pluginEntryPath } from './entryPath';
import { PluginManifestSchema } from './types';

describe('pluginEntryPath', () => {
    it('keeps ordinary names under the folder', () => {
        expect(pluginEntryPath('/tmp/p', 'dist/main.js', path.posix)).toBe('/tmp/p/dist/main.js');
        expect(pluginEntryPath('C:\\tmp\\p', 'dist/main.js', path.win32)).toBe('C:\\tmp\\p\\dist\\main.js');
        expect(pluginEntryPath('/tmp/p', '..notes/a..b.md', path.posix)).toBe('/tmp/p/..notes/a..b.md');
    });

    it('refuses names that leave it', () => {
        for (const p of [path.posix, path.win32]) {
            const dir = p === path.win32 ? 'C:\\tmp\\p' : '/tmp/p';
            for (const name of ['../x', 'a/../../x', '..\\x', '..\\..\\x', 'a\\..\\..\\x', 'a\\b']) {
                expect(() => pluginEntryPath(dir, name, p), `${name} in ${dir}`).toThrow('not allowed');
            }
        }
    });

    it('sees the backslash names an archive can hold', async () => {
        const made = new JSZip();
        made.file('repo-main/..\\..\\x.txt', 'x');
        const read = await JSZip.loadAsync(await made.generateAsync({ type: 'nodebuffer' }));
        const names = Object.keys(read.files).filter(n => !read.files[n].dir);
        expect(names).toEqual(['repo-main/..\\..\\x.txt']);
        expect(path.win32.join('C:\\tmp\\p', '..\\..\\x.txt')).toBe('C:\\x.txt');
        expect(() => pluginEntryPath('C:\\tmp\\p', names[0].slice('repo-main/'.length), path.win32)).toThrow('not allowed');
    });
});

describe('a plugin id', () => {
    it('is no folder above the plugins', () => {
        const ok = (id: string) => PluginManifestSchema.shape.id.safeParse(id).success;
        expect(['.', '..', '...'].filter(ok)).toEqual([]);
        expect(['a', 'a.b', '@s/p', '.hidden'].every(ok)).toBe(true);
    });
});
