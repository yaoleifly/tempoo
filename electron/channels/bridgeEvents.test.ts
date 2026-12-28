import { describe, expect, it } from 'vitest';
import {
    DeliveredMessageTracker,
    addBridgeDeltaText,
    addBridgeFrameText,
    bridgeDeltaText,
    extractTopLevelText,
    findTopLevelAssistantRow,
    isBridgeRecord,
    isSubagentRow,
    subagentEventThreadId,
    summarizeBridgeError,
    toBridgeMessageDelta,
    type BridgeReplyText,
} from './bridgeEvents';

describe('bridge delivery event decoding', () => {
    it.each([null, undefined, [], 'text', 42, false])('rejects non-object deltas %s', value => {
        expect(isBridgeRecord(value)).toBe(false);
        expect(toBridgeMessageDelta(value)).toBeNull();
    });
    it('preserves Unicode text, leading characters, quotes and newlines exactly', () => {
        const text = ' 第一字\n"原始回复" 🙂';
        expect(toBridgeMessageDelta({ type: 'text_append', partType: 'text', text })?.text).toBe(text);
        expect(toBridgeMessageDelta({ type: 'part_add', part: { type: 'text', text } })?.part?.text).toBe(text);
    });
    it('does not turn malformed payloads into undefined or object text', () => {
        const delta = toBridgeMessageDelta({ type: 'text_append', text: { secret: 'not chat text' }, part: ['invalid'] });
        expect(delta?.text).toBeUndefined();
        expect(delta?.part).toBeUndefined();
    });
    it('retains both legacy and canonical tool names used for progress', () => {
        expect(
            toBridgeMessageDelta({ type: 'part_add', part: { type: 'tool-invocation', toolInvocation: { toolName: 'Bash' } } })?.part?.toolInvocation?.toolName
        ).toBe('Bash');
        expect(toBridgeMessageDelta({ type: 'part_add', part: { type: 'tool-Bash', toolName: 'Bash' } })?.part?.toolName).toBe('Bash');
    });
});

describe('summarizeBridgeError', () => {
    it('keeps only a short first line of a huge error dump', () => {
        const raw = `Error: AI_RetryError: Failed after 3 attempts\n    at stack\nrequestBody: ${'x'.repeat(145_000)}`;
        expect(summarizeBridgeError(raw)).toBe('AI_RetryError: Failed after 3 attempts');
        expect(summarizeBridgeError('y'.repeat(5000)).length).toBe(301);
    });
    it('falls back when there is no error text', () => {
        expect(summarizeBridgeError(undefined)).toBe('Generation failed');
        expect(summarizeBridgeError('\n  \n')).toBe('Generation failed');
    });
});

// The turn's first row (message_added) carries the first text chunk and the
// deltas follow it: the reply is the frame's text plus the deltas, each once.
describe('bot reply assembly', () => {
    const firstRow = (id: string, ...texts: string[]) => ({
        id,
        threadId: 't1',
        message: { id, role: 'assistant', parts: [{ type: 'step-start' }, ...texts.map(text => ({ type: 'text', text, state: 'streaming' }))] },
    });
    const append = (gen: BridgeReplyText, id: string, text: string) =>
        addBridgeDeltaText(gen, id, toBridgeMessageDelta({ type: 'text_append', partType: 'text', partIndex: 1, text })!);

    it('keeps the first chunk the first row carries', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, firstRow('a1', 'Short '));
        append(gen, 'a1', 'answer from ');
        append(gen, 'a1', 'the mock.');
        expect(gen.accumulatedText).toBe('Short answer from the mock.');
    });
    it('counts text that came both in a frame and as deltas once', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, firstRow('a1', 'Short '));
        append(gen, 'a1', 'answer.');
        // The same message announced again (a retry or continuation re-sends its row).
        addBridgeFrameText(gen, firstRow('a1', 'Short answer.'));
        addBridgeFrameText(gen, firstRow('a1', 'Short answer. More'));
        append(gen, 'a1', ' text.');
        // An older frame for it adds nothing.
        addBridgeFrameText(gen, firstRow('a1', 'Short '));
        expect(gen.accumulatedText).toBe('Short answer. More text.');
    });
    it('a first row with no text yet leaves the deltas to bring it all', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, firstRow('a1', ''));
        addBridgeDeltaText(gen, 'a1', toBridgeMessageDelta({ type: 'part_add', part: { type: 'text', text: 'All ' } })!);
        append(gen, 'a1', 'deltas.');
        expect(gen.accumulatedText).toBe('All deltas.');
    });
    it('joins text parts as deltas would, and reads no reasoning, user rows or malformed frames', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, { id: 'u1', message: { role: 'user', parts: [{ type: 'text', text: 'question' }] } });
        addBridgeFrameText(gen, { id: 'a0', message: { role: 'assistant', parts: [{ type: 'reasoning', text: 'thinking' }] } });
        addBridgeFrameText(gen, { id: 42, message: { role: 'assistant', parts: [{ type: 'text', text: 'bad id' }] } });
        addBridgeFrameText(gen, null);
        addBridgeFrameText(gen, firstRow('a1', 'One.', 'Two.'));
        expect(gen.accumulatedText).toBe('One.Two.');
    });
    it('a second assistant message in the turn adds its own first chunk', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, firstRow('a1', 'Before '));
        append(gen, 'a1', 'the tool.');
        addBridgeFrameText(gen, firstRow('a2', 'After '));
        append(gen, 'a2', 'it.');
        expect(gen.accumulatedText).toBe('Before the tool.After it.');
    });
    it('ignores subagent rows and nested parentToolCallId parts in frames and deltas', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, {
            id: 'sub1',
            threadId: 't1',
            parentToolCallId: 'call_task_1',
            message: { id: 'sub1', role: 'assistant', parts: [{ type: 'text', text: 'Subagent output' }] },
        });
        addBridgeFrameText(gen, {
            id: 'a1',
            threadId: 't1',
            message: {
                id: 'a1',
                role: 'assistant',
                parts: [
                    { type: 'text', text: 'Main ' },
                    { type: 'text', text: 'nested subagent text', parentToolCallId: 'call_task_1' },
                ],
            },
        });
        const nestedDelta = toBridgeMessageDelta({
            type: 'part_add',
            part: { type: 'text', text: 'Nested delta', parentToolCallId: 'call_task_1' },
        })!;
        expect(bridgeDeltaText(nestedDelta)).toBe('');
        addBridgeDeltaText(gen, 'a1', nestedDelta);
        append(gen, 'a1', 'reply.');
        expect(gen.accumulatedText).toBe('Main reply.');
    });
});

// Several NO_REPLY of one turn went to a Telegram group as
// "NO_REPLYNO_REPLYNO_REPLY", and one before an answer went out with it
// (Discord: doraemon).
describe('a part that only says NO_REPLY', () => {
    const part = (gen: BridgeReplyText, id: string, ...chunks: string[]) =>
        chunks.forEach((text, i) =>
            addBridgeDeltaText(
                gen,
                id,
                toBridgeMessageDelta(i === 0 ? { type: 'part_add', part: { type: 'text', text } } : { type: 'text_append', partType: 'text', partIndex: 1, text })!
            )
        );
    const row = (id: string, ...texts: string[]) => ({ id, message: { role: 'assistant', parts: texts.map(text => ({ type: 'text', text })) } });

    it('stays out of the reply, before and after an answer', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        part(gen, 'a1', 'NO', '_REPLY');
        expect(gen.accumulatedText).toBe('NO_REPLY');
        part(gen, 'a1', 'Here ', 'it is.');
        expect(gen.accumulatedText).toBe('Here it is.');
        part(gen, 'a1', 'NO_', 'REPLY');
        expect(gen.accumulatedText).toBe('Here it is.');
        part(gen, 'a2', 'NO_REPLY');
        part(gen, 'a2', ' Bye.');
        expect(gen.accumulatedText).toBe('Here it is. Bye.');
    });

    it('is the reply when there is nothing else', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        part(gen, 'a1', 'NO_REPLY');
        part(gen, 'a2', 'NO_REPLY');
        part(gen, 'a3', 'NO_REPLY');
        expect(gen.accumulatedText).toBe('NO_REPLY');
    });

    it('is left out of whole messages too, and of one the deltas began', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        addBridgeFrameText(gen, row('a1', 'NO_REPLY', 'One.', 'NO_REPLY'));
        expect(gen.accumulatedText).toBe('One.');
        part(gen, 'a2', 'NO_');
        addBridgeFrameText(gen, row('a2', 'NO_REPLY', ' Two.'));
        expect(gen.accumulatedText).toBe('One. Two.');
    });

    it('keeps a sentence that names the word, and a text the bridge put in its place', () => {
        const gen: BridgeReplyText = { accumulatedText: '' };
        part(gen, 'a1', 'NO_REPLY', ' keeps me silent. ');
        expect(gen.accumulatedText).toBe('NO_REPLY keeps me silent. ');
        gen.accumulatedText = gen.accumulatedText.trim();
        part(gen, 'a1', 'NO_REPLY');
        expect(gen.accumulatedText).toBe('NO_REPLY keeps me silent.');
        part(gen, 'a1', ' Yes.');
        expect(gen.accumulatedText).toBe('NO_REPLY keeps me silent. Yes.');
    });
});

describe('subagent row and part helpers', () => {
    it('detects subagent rows by camelCase or snake_case parent tool call id', () => {
        expect(isSubagentRow({ id: 'a1' })).toBe(false);
        expect(isSubagentRow({ id: 's1', parentToolCallId: 'tc_1' })).toBe(true);
        expect(isSubagentRow({ id: 's2', parent_tool_call_id: 'tc_2' })).toBe(true);
    });

    it('finds the top-level assistant row and skips newer subagent rows', () => {
        const rows = [
            { id: 'u1', message: { role: 'user', parts: [{ type: 'text', text: 'hi' }] } },
            { id: 'a1', message: { role: 'assistant', parts: [{ type: 'text', text: 'Main answer' }] } },
            { id: 's1', parentToolCallId: 'tc_1', message: { role: 'assistant', parts: [{ type: 'text', text: 'Researcher 1' }] } },
            { id: 's2', parent_tool_call_id: 'tc_2', message: { role: 'assistant', parts: [{ type: 'text', text: 'Researcher 2' }] } },
        ];
        expect(findTopLevelAssistantRow(rows)?.id).toBe('a1');
        expect(findTopLevelAssistantRow(rows, 'a1')?.id).toBe('a1');
        expect(findTopLevelAssistantRow(rows, 's2')?.id).toBe('a1');
    });

    it('prefers an explicit top-level assistantMessageId over a later top-level assistant row', () => {
        const rows = [
            { id: 'a1', message: { role: 'assistant', parts: [{ type: 'text', text: 'First answer' }] } },
            { id: 'a2', message: { role: 'assistant', parts: [{ type: 'text', text: 'Second answer' }] } },
        ];
        expect(findTopLevelAssistantRow(rows, 'a1')?.id).toBe('a1');
        expect(findTopLevelAssistantRow(rows, 'a2')?.id).toBe('a2');
    });

    it('extracts only top-level text parts', () => {
        const msg = {
            role: 'assistant',
            parts: [
                { type: 'text', text: 'Part 1' },
                { type: 'text', text: 'Subagent note', parentToolCallId: 'tc_1' },
                { type: 'output_text', text: 'Part 2' },
            ],
        };
        expect(extractTopLevelText(msg)).toBe('Part 1');
        expect(extractTopLevelText(msg, true)).toBe('Part 1\nPart 2');
    });

    it('extracts the parent threadId from subagent_message_* events', () => {
        expect(subagentEventThreadId({ context: { threadId: 't1', parentToolCallId: 'tc_1' } })).toBe('t1');
        expect(subagentEventThreadId({ threadId: 't1' })).toBeNull();
    });

    it('tracks delivered assistant messages per thread with bounded eviction', () => {
        const tracker = new DeliveredMessageTracker(2);
        expect(tracker.mark('t1', 'a1')).toBe(true);
        expect(tracker.mark('t1', 'a1')).toBe(false);
        expect(tracker.has('t1', 'a1')).toBe(true);
        expect(tracker.mark('t1', 'a2')).toBe(true);
        expect(tracker.mark('t1', 'a3')).toBe(true);
        expect(tracker.has('t1', 'a1')).toBe(false);
        expect(tracker.has('t1', 'a2')).toBe(true);
        expect(tracker.has('t1', 'a3')).toBe(true);
    });
});
