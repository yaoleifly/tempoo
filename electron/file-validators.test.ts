import { describe, expect, it } from 'vitest';

import { fileTag, notModified, rangeStands, validatorHeaders } from './file-validators';

// 2026-12-30 01:02:03.456789012 UTC; TestFileTagMirrorsNode has the same file.
const file = { size: 10n, mtimeNs: 1_798_592_523_456_789_012n };
const tag = '"a-18f5e25ee850ba14"';

describe('file validators', () => {
    it('tags a file as Go does', () => {
        expect(fileTag(file)).toBe(tag);
        expect(validatorHeaders(file)).toEqual({
            ETag: tag,
            'Last-Modified': 'Wed, 30 Dec 2026 01:02:03 GMT',
            'Cache-Control': 'private, no-cache',
        });
    });

    it('knows a copy that is still the file', () => {
        expect(notModified({}, file)).toBe(false);
        expect(notModified({ 'if-none-match': tag }, file)).toBe(true);
        expect(notModified({ 'if-none-match': `"x", W/${tag}` }, file)).toBe(true);
        expect(notModified({ 'if-none-match': '*' }, file)).toBe(true);
        expect(notModified({ 'if-none-match': tag }, { ...file, size: 11n })).toBe(false);
        expect(notModified({ 'if-modified-since': 'Wed, 30 Dec 2026 01:02:03 GMT' }, file)).toBe(true);
        expect(notModified({ 'if-modified-since': 'Wed, 30 Dec 2026 01:02:02 GMT' }, file)).toBe(false);
        expect(notModified({ 'if-modified-since': 'yesterday' }, file)).toBe(false);
        // A tag that differs is the answer: the date is only for those who send no tag.
        expect(notModified({ 'if-none-match': '"x"', 'if-modified-since': 'Wed, 30 Dec 2026 01:02:03 GMT' }, file)).toBe(false);
    });

    it('sends the rest of a file only while it is the same file', () => {
        expect(rangeStands({}, file)).toBe(true);
        expect(rangeStands({ 'if-range': tag }, file)).toBe(true);
        expect(rangeStands({ 'if-range': `W/${tag}` }, file)).toBe(false);
        expect(rangeStands({ 'if-range': '"x"' }, file)).toBe(false);
        expect(rangeStands({ 'if-range': 'Wed, 30 Dec 2026 01:02:03 GMT' }, file)).toBe(true);
        expect(rangeStands({ 'if-range': 'Wed, 30 Dec 2026 01:02:02 GMT' }, file)).toBe(false);
        expect(rangeStands({ 'if-range': 'yesterday' }, file)).toBe(false);
    });
});
