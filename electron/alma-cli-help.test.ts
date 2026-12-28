import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

// `alma help` is how people (and the model) find commands. Every top-level
// command bin/alma handles must be listed there under at least one of its names,
// so a new command cannot ship without a help line.
const src = readFileSync(path.resolve(process.cwd(), 'bin/alma'), 'utf8');
const help = src.slice(src.indexOf('const MAIN_HELP = `'), src.indexOf('`;', src.indexOf('const MAIN_HELP = `')));
const listed = new Set([...help.matchAll(/^ {2}alma ([a-z][a-z0-9-]*)/gm)].map(m => m[1]));
for (const m of help.matchAll(/^ {2}alma [a-z-]+(?: \| [a-z-]+)+/gm)) for (const w of m[0].trim().split(/ \| | /).slice(1)) listed.add(w);
for (const m of help.matchAll(/\(alias: (?:alma )?([a-z-]+)\)/g)) listed.add(m[1]);

describe('alma help', () => {
    it('lists every top-level command', () => {
        const groups = [...src.matchAll(/^ {4}(?:\} else )?if \((cmd === '[^']+'(?: \|\| cmd === '[^']+')*)\)/gm)].map(m => [...m[1].matchAll(/'([^']+)'/g)].map(x => x[1]));
        expect(groups.length).toBeGreaterThan(40);
        const missing = groups.filter(names => !names.some(n => listed.has(n) || n.startsWith('-') || n === 'help' || !/^[a-z]/.test(n)));
        expect(missing.map(g => g.join('|'))).toEqual([]);
    });
});
