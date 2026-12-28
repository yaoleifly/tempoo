import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { parseSearchList } from './searchList';

// The Go server reads the same cases (server-go/internal/searchlist).
const cases = JSON.parse(readFileSync(join(__dirname, '../../server-go/internal/searchlist/testdata/cases.json'), 'utf8')) as Array<{
    name: string;
    text: string;
    pages: Array<[string, string, string]>;
    words: string;
}>;

describe('parseSearchList', () => {
    it.each(cases.map(c => [c.name, c] as const))('%s', (_, c) => {
        const { pages, words } = parseSearchList(c.text);
        expect(pages.map(p => [p.title, p.url, p.text])).toEqual(c.pages);
        expect(words).toBe(c.words);
    });
});
