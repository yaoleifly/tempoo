import type { UIMessage } from 'ai';
import { describe, expect, it } from 'vitest';
import { messagesSinceAgentCompaction } from './agent-compaction';

const compact = (extra: object = {}) => ({ type: 'tool-Compact conversation', toolCallId: 'c', state: 'output-available', input: {}, output: '', ...extra });
const text = (t: string) => ({ type: 'text', text: t });
const msg = (id: string, role: string, parts: unknown[]) => ({ id, role, parts }) as unknown as UIMessage;
const words = (messages: UIMessage[]) => messages.map(m => m.parts.map(p => (p as { text?: string }).text ?? p.type));

describe('messagesSinceAgentCompaction', () => {
    it('keeps only what followed the last compaction', () => {
        const messages = [
            msg('u1', 'user', [text('q')]),
            msg('a1', 'assistant', [text('a'), compact(), text('b'), compact(), text('c')]),
            msg('u2', 'user', [text('d')]),
        ];
        expect(words(messagesSinceAgentCompaction(messages))).toEqual([['c'], ['d']]);
        expect(messages[1].parts).toHaveLength(5);
    });

    it('leaves the messages alone without a finished compaction of the agent itself', () => {
        const messages = [
            msg('a1', 'assistant', [text('a'), compact({ state: 'input-available' }), compact({ parentToolCallId: 'task' }), text('b')]),
            msg('u2', 'user', [compact()]),
        ];
        expect(messagesSinceAgentCompaction(messages)).toBe(messages);
    });
});
