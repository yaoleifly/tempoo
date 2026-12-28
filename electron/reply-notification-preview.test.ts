import { describe, expect, it } from 'vitest';
import { isSilentReply, isWholeNoOutputSentinel } from '../shared/lib/noOutputReply';
import {
    buildReplyNotificationPreview,
    clampReplyPreview,
    extractFinalReplyNotificationText,
    stripInlineThinkTags,
} from './reply-notification-preview';

describe('buildReplyNotificationPreview', () => {
    it('extracts a single-paragraph reply and collapses whitespace', () => {
        const parts = [
            { type: 'step-start' },
            { type: 'reasoning', text: 'internal reasoning' },
            { type: 'text', text: '  Booked the\ttrain.\nfor 9:00.  ' },
        ];
        expect(buildReplyNotificationPreview(parts)).toBe('Booked the train. for 9:00.');
    });

    it('keeps the first paragraph of a conclusion-first reply (before lists or code blocks)', () => {
        const parts = [
            { type: 'text', text: 'Fixed the login crash in 3 files.\n\n```ts\nconst ok = true;\n```\n\n- a.ts\n- b.ts' },
        ];
        expect(buildReplyNotificationPreview(parts)).toBe('Fixed the login crash in 3 files.');
    });

    it('skips narration emitted before tool calls and only previews the final reply phase', () => {
        const parts = [
            { type: 'step-start' },
            { type: 'text', text: 'Let me check the logs first.' },
            { type: 'tool-Bash', toolCallId: 'c1', state: 'output-available', input: { command: 'ls' }, output: 'ok' },
            { type: 'step-start' },
            { type: 'text', text: 'Found it, patching now.' },
            { type: 'dynamic-tool', toolName: 'Edit', toolCallId: 'c2', state: 'output-available', input: {}, output: 'ok' },
            { type: 'step-start' },
            { type: 'reasoning', text: 'double-checking result' },
            { type: 'text', text: 'Login crash is fixed and all tests pass.\n\nChanged files:\n- auth.ts' },
        ];
        expect(buildReplyNotificationPreview(parts)).toBe('Login crash is fixed and all tests pass.');
    });

    it('gives the last text before the tool call a turn ends on, and nothing without text', () => {
        expect(buildReplyNotificationPreview([{ type: 'tool-Bash', input: {} }])).toBe('');
        expect(
            buildReplyNotificationPreview([
                { type: 'step-start' },
                { type: 'text', text: 'Running the migration script now...' },
                { type: 'tool-Bash', state: 'output-available', input: {}, output: 'done' },
            ])
        ).toBe('Running the migration script now...');
        expect(
            buildReplyNotificationPreview([
                { type: 'text', text: 'Checking status...' },
                { type: 'dynamic-tool', toolName: 'mcp_check', state: 'output-available', input: {}, output: 'ok' },
                { type: 'text', text: 'All 4 services are up.\n\nThe chart:' },
                { type: 'dynamic-tool', toolName: 'widgetRenderer', state: 'output-available', input: {}, output: 'ok' },
                { type: 'tool-TodoWrite', state: 'output-available', input: {}, output: 'ok' },
            ])
        ).toBe('All 4 services are up.');
    });

    it('uses tool-AttemptCompletion result as the final reply when present', () => {
        const parts = [
            { type: 'text', text: 'Inspecting files first.' },
            { type: 'tool-Read', state: 'output-available', input: {}, output: 'data' },
            {
                type: 'tool-AttemptCompletion',
                state: 'output-available',
                input: { result: 'Input fallback' },
                output: { result: 'Done: updated 2 configs.\n\nDetails below.' },
            },
        ];
        expect(buildReplyNotificationPreview(parts)).toBe('Done: updated 2 configs.');

        const inputOnly = [
            { type: 'text', text: 'Working on it.' },
            { type: 'tool-AttemptCompletion', state: 'input-available', input: { result: 'All set.' } },
        ];
        expect(buildReplyNotificationPreview(inputOnly)).toBe('All set.');

        // An empty AttemptCompletion says nothing itself: the text before it.
        const emptyCompletion = [
            { type: 'text', text: 'Working on it.' },
            { type: 'tool-AttemptCompletion', state: 'output-available', input: {}, output: {} },
        ];
        expect(buildReplyNotificationPreview(emptyCompletion)).toBe('Working on it.');
    });

    it('prefers model-authored overview over reply parts', () => {
        const parts = [
            { type: 'text', text: 'Let me check first.' },
            { type: 'tool-Bash', input: {} },
            { type: 'text', text: 'Detailed final answer.' },
        ];
        expect(buildReplyNotificationPreview(parts, '  Overview\n  of the turn  ')).toBe('Overview of the turn');
    });

    it('preserves silent reply and no-output sentinel handling', () => {
        const silentMessage = {
            role: 'assistant',
            parts: [{ type: 'step-start' }, { type: 'text', text: '(no output)' }],
        };
        expect(isSilentReply(silentMessage, null)).toBe(true);
        expect(isWholeNoOutputSentinel(buildReplyNotificationPreview(silentMessage.parts))).toBe(true);
        expect(isWholeNoOutputSentinel(buildReplyNotificationPreview([{ type: 'text', text: 'Deployed.' }], '  (no output) '))).toBe(true);

        // The sentinel before a last tool call is still the sentinel: the
        // caller notifies nobody.
        expect(
            isWholeNoOutputSentinel(
                buildReplyNotificationPreview([
                    { type: 'text', text: '(no output)' },
                    { type: 'tool-Bash', input: {} },
                ])
            )
        ).toBe(true);
    });

    it('strips Christmas markers from final reply text', () => {
        expect(
            buildReplyNotificationPreview([
                { type: 'text', text: '<span christmas></span>\n\nMerry Christmas!' },
            ])
        ).toBe('Merry Christmas!');
        expect(
            buildReplyNotificationPreview([
                { type: 'text', text: '<--Christmas-->' },
                { type: 'text', text: 'Happy holidays!' },
            ])
        ).toBe('Happy holidays!');
    });

    it('clamps to 110 UTF-16 code units without splitting surrogate pairs', () => {
        const exact = 'a'.repeat(110);
        expect(clampReplyPreview(exact)).toBe(exact);

        const over = 'ab '.repeat(50);
        expect(clampReplyPreview(over)).toBe('ab '.repeat(37).slice(0, 110).trimEnd() + '…');

        // 109 BMP chars + 1 astral emoji (2 UTF-16 units) -> index 110 falls inside the pair.
        const withPair = 'a'.repeat(109) + '🎉' + 'tail';
        const clamped = clampReplyPreview(withPair);
        expect(clamped).toBe('a'.repeat(109) + '…');
        // No lone high surrogate left behind.
        expect(clamped.charCodeAt(clamped.length - 2)).toBe('a'.charCodeAt(0));

        // 108 BMP chars + 1 astral emoji (ends right at 110) + more text -> emoji fits cleanly.
        const pairFits = 'a'.repeat(108) + '🎉' + 'tail';
        expect(clampReplyPreview(pairFits)).toBe('a'.repeat(108) + '🎉…');
    });
});

describe('stripInlineThinkTags', () => {
    it('strips line-leading <think>, <thinking>, and <thought> blocks', () => {
        expect(stripInlineThinkTags('<think>plan</think>\n\nFinal answer.')).toBe('Final answer.');
        expect(stripInlineThinkTags('<thinking>step 1\nstep 2</thinking>\nFixed 3 bugs.')).toBe('Fixed 3 bugs.');
        expect(stripInlineThinkTags('<thought>checking</thought>Done.')).toBe('Done.');
        expect(stripInlineThinkTags('  <THINK>upper</THINK>\r\nResult: OK')).toBe('Result: OK');
        expect(stripInlineThinkTags('<think>İstanbul plan</think>\nİstanbul ready.')).toBe('İstanbul ready.');
        expect(stripInlineThinkTags('<think>a</think> <thought>b</thought>Answer.')).toBe('Answer.');
    });

    it('drops unclosed line-leading think blocks to end of text part without affecting later parts', () => {
        expect(stripInlineThinkTags('<think>still reasoning...')).toBe('');
        expect(
            extractFinalReplyNotificationText([
                { type: 'text', text: '<think>unclosed draft' },
                { type: 'text', text: 'Actual conclusion.' },
            ])
        ).toBe('Actual conclusion.');
    });

    it('preserves inline prose mentions and fenced code block examples', () => {
        const prose = 'Use `<think>` tags or <thought> blocks when documenting reasoning.';
        expect(stripInlineThinkTags(prose)).toBe(prose);

        const fenced = '```xml\n<think>example</think>\n```\n\nSummary.';
        expect(stripInlineThinkTags(fenced)).toBe(fenced);

        const tildeFenced = '~~~\n<thought>sample</thought>\n~~~';
        expect(stripInlineThinkTags(tildeFenced)).toBe(tildeFenced);
    });

    it('does not leak think blocks from final text into notification previews', () => {
        const parts = [
            { type: 'text', text: 'Checking repo...' },
            { type: 'tool-Read', state: 'output-available', input: {}, output: 'ok' },
            { type: 'text', text: '<thought>Let me summarize concisely.</thought>\n\nDeployed v1.2 successfully.\n\n- Build green' },
        ];
        expect(buildReplyNotificationPreview(parts)).toBe('Deployed v1.2 successfully.');
    });
});
