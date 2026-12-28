import { describe, expect, it } from 'vitest';
import { buildEffectiveMessages } from './compaction-view';
import {
    memoryAnchorsFromMessages,
    memoryTemporalContext,
    validatedMemoryAnchors,
    temporalDuplicateIdentity,
    requiresTemporalMediation,
} from './memory-chronology';
import { buildSynthesisMetadata } from './memory-sleep-helpers';
import type { Memory } from './database-schema';

describe('memory original-date provenance', () => {
    it('does not automatically collapse equal wording across different original dates or unknown temporary sources', () => {
        const a = { id: 'a', metadata: { originAnchors: [{ messageId: 'source-a', sentAt: '2026-09-01T02:00:00Z', timeZone: 'Asia/Shanghai' }] } };
        const b = { id: 'b', metadata: { originAnchors: [{ messageId: 'source-b', sentAt: '2026-09-08T02:00:00Z', timeZone: 'Asia/Shanghai' }] } };
        expect(temporalDuplicateIdentity(a)).not.toBe(temporalDuplicateIdentity(b));
        expect(requiresTemporalMediation([a, b])).toBe(true);
        expect(temporalDuplicateIdentity({ id: 'old-a', metadata: { durability: 'temporary' } })).not.toBe(
            temporalDuplicateIdentity({ id: 'old-b', metadata: { durability: 'temporary' } })
        );
        expect(requiresTemporalMediation([{ metadata: { durability: 'temporary' } }])).toBe(true);
        expect(requiresTemporalMediation([{ metadata: { durability: 'permanent' } }])).toBe(false);
    });
    it('carries stored user send time into extraction without re-dating summaries or stored text', () => {
        const original = { id: 'human', role: 'user' as const, parts: [{ type: 'text' as const, text: '明天交付，尚未完成。' }] };
        const messages = buildEffectiveMessages([
            { id: 'human', message: original, createdAt: '2026-09-01T02:00:00Z', metadata: { sentAtTimeZone: 'Asia/Shanghai' } },
            {
                id: 'summary',
                message: { id: 'summary', role: 'assistant', parts: [] },
                createdAt: '2026-09-13T02:00:00Z',
                metadata: { isCompactionIndicator: true, compactionSummary: 'Older plan remains uncompleted.' },
            },
        ]);
        expect(memoryAnchorsFromMessages(messages)).toEqual([{ messageId: 'human', sentAt: '2026-09-01T02:00:00.000Z', timeZone: 'Asia/Shanghai' }]);
        expect(messages[0].parts[0]).toMatchObject({ text: expect.stringContaining('2026-09-01T02:00:00.000Z') });
        expect(original.parts[0].text).toBe('明天交付，尚未完成。');
    });
    it('retains known zones and explicitly unknown provenance instead of substituting memory save time', () => {
        const memory = {
            createdAt: '2026-09-13T02:00:00Z',
            metadata: { originAnchors: [{ messageId: 'past', sentAt: '2026-09-01T02:00:00Z', timeZone: 'Asia/Shanghai' }] },
        };
        expect(memoryTemporalContext(memory)).toContain('2026-09-01T02:00:00.000Z');
        expect(memoryTemporalContext(memory)).toContain('Asia/Shanghai');
        expect(memoryTemporalContext({ createdAt: memory.createdAt, metadata: {} })).toContain('original message time/timezone unknown');
        expect(memoryTemporalContext({ createdAt: 'invalid', metadata: null })).toContain('saved-at: unknown');
        expect(validatedMemoryAnchors([{ messageId: 'old', sentAt: '2026-09-01T02:00:00Z', timeZone: 'fake-zone' }])[0].timeZone).toBe('unknown');
    });
    it('preserves all distinct source anchors across synthesis and drops malformed or duplicate anchors', () => {
        const one = { messageId: 'a', sentAt: '2026-09-01T02:00:00.000Z', timeZone: 'Asia/Shanghai' };
        const two = { messageId: 'b', sentAt: '2026-08-31T23:00:00.000Z', timeZone: 'America/New_York' };
        const base: Omit<Memory, 'metadata'> = {
            id: 'fixture',
            content: 'Planned, not completed',
            createdAt: '2026-09-13T02:00:00Z',
            updatedAt: '2026-09-13T02:00:00Z',
            threadId: null,
            messageId: null,
            userId: null,
        };
        const cluster: Memory[] = [
            { ...base, metadata: { originAnchors: [one, { ...one }, { messageId: 'bad', sentAt: 'invalid' }] } },
            { ...base, id: 'fixture2', metadata: { originAnchors: [two] } },
        ];
        const metadata = buildSynthesisMetadata(cluster, cluster[0], 'temporary');
        expect(metadata.originAnchors).toEqual([one, two]);
        expect(memoryTemporalContext({ createdAt: '2026-09-13T02:00:00Z', metadata })).toContain('America/New_York');
    });
    // Discord: LagunAPaTa. The model read every source's id and time, and a
    // memory merged night after night held hundreds.
    const at = (i: number, timeZone = 'Asia/Shanghai') => ({ messageId: `msg-${i}`, sentAt: new Date(Date.UTC(2026, 0, 1 + i)).toISOString(), timeZone });
    const line = (...originAnchors: object[]) => memoryTemporalContext({ createdAt: '2026-09-13T02:00:00Z', metadata: { originAnchors } });
    it('tells the model when the sources were sent, in one short line, never their ids', () => {
        expect(line(at(0))).toBe(
            '[Memory saved-at: 2026-09-13T02:00:00.000Z; source message sent-at: 2026-01-01T00:00:00.000Z, timezone: Asia/Shanghai; saved-at is NOT event/due/completion time.]'
        );
        expect(line(at(4), at(0), at(2))).toContain('; 3 source messages sent-at: 2026-01-01T00:00:00.000Z to 2026-01-05T00:00:00.000Z, timezone: Asia/Shanghai; ');
        expect(line(at(0), { ...at(0), messageId: 'other' })).toContain('; 2 source messages sent-at: 2026-01-01T00:00:00.000Z, timezone: Asia/Shanghai; ');
        expect(line(at(0, 'Asia/Tokyo'), at(1, 'Asia/Shanghai'), at(2, 'Europe/Paris'), at(3, 'America/New_York'), at(4, 'America/Chicago'))).toContain(
            'timezone: Asia/Tokyo, Asia/Shanghai, Europe/Paris and 2 more; '
        );
        const old = line(...Array.from({ length: 400 }, (_, i) => at(i)));
        expect(old).not.toContain('msg-');
        expect(old.length).toBeLessThan(260);
    });
    it('keeps the earliest and the latest sources of a memory merged from many', () => {
        const base = { id: 'm', content: 'c', createdAt: '2026-09-13T02:00:00Z', updatedAt: '2026-09-13T02:00:00Z', threadId: null, messageId: null, userId: null };
        const all = Array.from({ length: 100 }, (_, i) => at(i));
        const merge = (n: number) =>
            buildSynthesisMetadata([{ ...base, metadata: { originAnchors: all.slice(1, n).reverse() } }, { ...base, id: 'n', metadata: { originAnchors: [all[0]] } }] as Memory[], { ...base, metadata: {} } as Memory, 'temporary')
                .originAnchors as Array<{ messageId: string }>;
        expect(merge(24)).toHaveLength(24);
        expect(merge(24)[0].messageId).toBe('msg-23');
        expect(merge(100).map(a => a.messageId)).toEqual([...all.slice(0, 12), ...all.slice(88)].map(a => a.messageId));
    });
});
