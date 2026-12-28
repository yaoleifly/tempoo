import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { answersOthers, isOthersWords, OTHERS_HINT, othersMessageIds, type OthersRow } from './othersWords';

const row = (id: string, role: string, text: string, metadata: Record<string, unknown> = {}): OthersRow => ({
    message: { id, role, parts: [{ type: 'text', text }] },
    metadata,
});
const routed = row('r', 'user', '[Incoming notification from WeChat — Ski club]\n\nBo: I moved to Oslo', { personalRunId: 'run1' });
const said = row('u', 'user', 'I keep bees');
const reply = row('a', 'assistant', 'Noted');

describe('othersWords', () => {
    it('tells a forwarded message from what the owner said', () => {
        expect(isOthersWords(routed)).toBe(true);
        expect(isOthersWords(row('w', 'user', 'disk is full', { webhook: 'nas' }))).toBe(true);
        expect(isOthersWords(row('n', 'assistant', '**WeChat:** Bo moved', { personal: { type: 'inbound', kind: 'inbound' } }))).toBe(true);
        expect(isOthersWords(said)).toBe(false);
        expect(isOthersWords(reply)).toBe(false);
        // Typed by the owner, or a task the owner handed out.
        expect(isOthersWords(row('t', 'user', '[Incoming notification from WeChat]'))).toBe(false);
        expect(isOthersWords(row('d', 'user', 'Find a hotel in Oslo', { personalRunId: 'run2' }))).toBe(false);
        expect(isOthersWords(row('m', 'assistant', 'Done', { personal: { type: 'report', kind: 'dispatch' } }))).toBe(false);
        expect(isOthersWords({ message: null, metadata: null })).toBe(false);
    });

    it('looks at the message the turn answered', () => {
        expect(answersOthers([said, reply, routed, reply])).toBe(true);
        expect(answersOthers([routed, reply, said, reply])).toBe(false);
        expect(answersOthers([])).toBe(false);
        expect([...othersMessageIds([routed, reply, said])]).toEqual(['r']);
    });

    it("has the same hint as Go's", () => {
        const go = readFileSync('server-go/internal/memories/extract.go', 'utf8').match(/const othersHint = (".*")/)?.[1];
        expect(JSON.parse(go ?? '""')).toBe(OTHERS_HINT);
    });
});
