import { validMessageTimeZone } from '../shared/lib/conversationTime';

export interface MemoryOriginAnchor {
    messageId: string;
    sentAt: string;
    timeZone: string;
}

export const MEMORY_TIME_RULES = `Preserve original message sent-at timestamps and known timezones. Resolve relative dates against the ORIGINAL message, never memory creation/access/update time or today's date. Store absolute event, planned deadline and actual completion dates separately in the memory content. For time-sensitive memories, also include the original source sent-at and timezone in the content so the anchor survives independent retrieval. A promise is not completion; importing an old record does not make its event recent. Preserve these distinctions through deduplication and synthesis. Unknown source dates/timezones must remain unknown; do not infer them from memory saved-at.`;

export function validatedMemoryAnchors(value: unknown): MemoryOriginAnchor[] {
    if (!Array.isArray(value)) return [];
    const unique = new Map<string, MemoryOriginAnchor>();
    for (const entry of value) {
        if (!entry || typeof entry !== 'object') continue;
        const row = entry as Record<string, unknown>;
        if (typeof row.messageId !== 'string' || typeof row.sentAt !== 'string' || !Number.isFinite(Date.parse(row.sentAt))) continue;
        const anchor = { messageId: row.messageId, sentAt: new Date(row.sentAt).toISOString(), timeZone: validMessageTimeZone(row.timeZone) || 'unknown' };
        unique.set(JSON.stringify(anchor), anchor);
    }
    return [...unique.values()];
}

export function memoryAnchorsFromMessages(messages: Array<{ id: string; role: string; metadata?: unknown }>): MemoryOriginAnchor[] {
    return validatedMemoryAnchors(
        messages.flatMap(message => {
            if (message.role !== 'user' || !message.metadata || typeof message.metadata !== 'object') return [];
            const metadata = message.metadata as Record<string, unknown>;
            if (metadata.isCompactionSummary) return [];
            return [{ messageId: message.id, sentAt: metadata.sentAt, timeZone: metadata.sentAtTimeZone }];
        })
    );
}

/** A merged memory keeps this many sources at most. */
export const MAX_MEMORY_ANCHORS = 24;

/**
 * The sources a merge keeps: all of a few, else the earliest and the latest
 * ones, which carry the span the memory covers. Every nightly tidy joined
 * the lists and nothing cut them, so some memories held hundreds (Discord:
 * LagunAPaTa).
 */
export function cappedMemoryAnchors(anchors: MemoryOriginAnchor[]): MemoryOriginAnchor[] {
    if (anchors.length <= MAX_MEMORY_ANCHORS) return anchors;
    // ISO strings: their order is the time's.
    const byTime = [...anchors].sort((a, b) => (a.sentAt < b.sentAt ? -1 : a.sentAt > b.sentAt ? 1 : 0));
    const half = MAX_MEMORY_ANCHORS / 2;
    return [...byTime.slice(0, half), ...byTime.slice(-half)];
}

/**
 * What the model reads of a memory's sources: when they were sent and in
 * which time zones. Not their ids, which say nothing to it.
 */
function sourceSpan(anchors: MemoryOriginAnchor[]): string {
    let first = anchors[0].sentAt;
    let last = first;
    for (const { sentAt } of anchors) {
        if (sentAt < first) first = sentAt;
        if (sentAt > last) last = sentAt;
    }
    const zones = [...new Set(anchors.map(anchor => anchor.timeZone))];
    const zone = zones.length > 3 ? `${zones.slice(0, 3).join(', ')} and ${zones.length - 3} more` : zones.join(', ');
    if (anchors.length === 1) return `source message sent-at: ${first}, timezone: ${zone}`;
    return `${anchors.length} source messages sent-at: ${first === last ? first : `${first} to ${last}`}, timezone: ${zone}`;
}

export function memoryTemporalContext(memory: { createdAt: string; metadata: unknown }): string {
    const metadata = memory.metadata && typeof memory.metadata === 'object' ? (memory.metadata as Record<string, unknown>) : {};
    const anchors = validatedMemoryAnchors(metadata.originAnchors);
    const savedAt = Number.isFinite(Date.parse(memory.createdAt)) ? new Date(memory.createdAt).toISOString() : 'unknown';
    return `[Memory saved-at: ${savedAt}; ${anchors.length ? sourceSpan(anchors) : 'original message time/timezone unknown'}; saved-at is NOT event/due/completion time.]`;
}

/** Equal wording with different original dates may describe different events. */
export function temporalDuplicateIdentity(memory: { id: string; metadata: unknown }): string {
    const metadata = memory.metadata && typeof memory.metadata === 'object' ? (memory.metadata as Record<string, unknown>) : {};
    const anchors = validatedMemoryAnchors(metadata.originAnchors);
    if (anchors.length) return JSON.stringify(anchors.map(anchor => JSON.stringify(anchor)).sort());
    return metadata.durability === 'temporary' ? `unknown-source:${memory.id}` : '';
}

export function requiresTemporalMediation(memories: Array<{ metadata: unknown }>): boolean {
    return memories.some(memory => {
        const metadata = memory.metadata && typeof memory.metadata === 'object' ? (memory.metadata as Record<string, unknown>) : {};
        return metadata.durability === 'temporary' || validatedMemoryAnchors(metadata.originAnchors).length > 0;
    });
}
