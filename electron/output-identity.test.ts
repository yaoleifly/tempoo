import { describe, expect, it } from 'vitest';
import { OutputIdentity } from './output-identity';

describe('OutputIdentity', () => {
    it('a string output is the one last sent as long as it reads the same (#581)', () => {
        const outputs = new OutputIdentity();
        const mark = outputs.mark('a file of text');
        expect(outputs.same(mark, 'a file of text')).toBe(true);
        expect(outputs.same(mark, ['a file', 'of text'].join(' '))).toBe(true);
        expect(outputs.same(mark, 'a file of text, and more')).toBe(false);
        expect(outputs.same(mark, undefined)).toBe(false);
        expect(outputs.same(mark, { text: 'a file of text' })).toBe(false);
    });

    it('an object output is the one last sent only when it is the same object', () => {
        const outputs = new OutputIdentity();
        const output = { stdout: 'x' };
        const mark = outputs.mark(output);
        expect(outputs.same(mark, output)).toBe(true);
        expect(outputs.same(mark, { stdout: 'x' })).toBe(false);
        expect(outputs.same(outputs.mark({ stdout: 'y' }), output)).toBe(false);
        expect(mark.value).toBeUndefined(); // the mark keeps no object alive
    });

    it('no output, numbers and booleans', () => {
        const outputs = new OutputIdentity();
        const none = outputs.mark(undefined);
        expect(outputs.same(none, null)).toBe(true);
        expect(outputs.same(none, '')).toBe(false);
        expect(outputs.same(none, 0)).toBe(false);
        expect(outputs.same(outputs.mark(''), '')).toBe(true);
        expect(outputs.same(outputs.mark(''), undefined)).toBe(false);
        expect(outputs.same(outputs.mark(false), false)).toBe(true);
        expect(outputs.same(outputs.mark(1), 2)).toBe(false);
        expect(outputs.same(outputs.mark(Number.NaN), Number.NaN)).toBe(true);
    });
});
