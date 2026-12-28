import { describe, expect, it } from 'vitest';
import { liveTailStart, rowsBeforeTail } from './liveTurnTail';

const step = (...calls: string[]) => [{ type: 'step-start' }, ...calls.map(toolCallId => ({ type: 'tool-Bash', toolCallId })), { type: 'text' }];
const bubble = (id: string, ...steps: ReturnType<typeof step>[]) => ({ id, parts: steps.flat() });

describe('where a live compaction kept its tail', () => {
    it('is the step that made the first kept call', () => {
        const only = bubble('b1', step('c1'), step('c2'), step('c3'));
        expect(liveTailStart([only], { anchorToolCallId: 'c2', keepFromStep: 1 })).toEqual({ bubble: 0, part: 3 });
    });

    it('starts at a text-only step before the first kept call', () => {
        const only = bubble('b1', step('c1'), step(), step('c3'));
        expect(liveTailStart([only], { anchorToolCallId: 'c3', keepFromStep: 1 })).toEqual({ bubble: 0, part: 3, toolCallPart: 5 });
    });

    it('is in the bubble from before the steer when the call was made there (Discord: Swann)', () => {
        const before = bubble('b1', step('c1'), step('c2'), step('c3'));
        const after = bubble('b2', step('c4'), step('c5'), step('c6'));
        expect(liveTailStart([before, after], { anchorToolCallId: 'c3', keepFromStep: 2 })).toEqual({ bubble: 0, part: 6 });
        // The bubble after the steer has a step 2 as well; the summary never saw it.
        expect(liveTailStart([before, after], { anchorToolCallId: null, keepFromStep: 2 })).toEqual({ bubble: 0, part: 6 });
    });

    it('counts the steps over the whole turn', () => {
        const before = bubble('b1', step('c1'), step('c2'));
        const after = bubble('b2', step('c3'), step('c4'));
        expect(liveTailStart([before, after], { anchorToolCallId: null, keepFromStep: 3 })).toEqual({ bubble: 1, part: 3 });
    });

    it('is nowhere when neither the call nor the step is stored', () => {
        expect(liveTailStart([bubble('b1', step('c1'))], { anchorToolCallId: 'gone', keepFromStep: 4 })).toBeNull();
    });
});

describe('the rows of a steered turn before the kept bubble', () => {
    const path = ['u0', 'a0', 'u1', 'b1', 'steer1', 'b2', 'steer2', 'b3'];

    it('are its earlier bubbles and the messages between them', () => {
        expect(rowsBeforeTail(path, 'b1', 'b3')).toEqual(['b1', 'steer1', 'b2', 'steer2']);
    });

    it('are none when the tail starts in the first bubble', () => {
        expect(rowsBeforeTail(path, 'b1', 'b1')).toEqual([]);
    });

    it('are none when a bubble is not on the path', () => {
        expect(rowsBeforeTail(path, 'gone', 'b3')).toEqual([]);
        expect(rowsBeforeTail(path, 'b1', 'gone')).toEqual([]);
    });
});
