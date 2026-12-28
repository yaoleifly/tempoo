import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { streamText } from 'ai';
import type { ModelMessage, UIMessage } from 'ai';
import { estimateMessageTokens, estimateTokensFromText } from './token-counter';
import { parseActiveWork } from './active-work';
import { MAX_RENDERED_ARCHIVE_REFS, parseArchiveRefs, stripArchiveBlocks } from './compaction-archive';
import {
    checkpointTokenCap,
    MAX_CONSTRAINTS_CHARS,
    MAX_CONSTRAINTS_LINES,
    MAX_HARD_FACTS_CHARS,
    MAX_HARD_FACTS_LINES,
    SUMMARY_SECTIONS,
} from './compaction-checkpoint';

import {
    capSummaryInput,
    compactableKeepTurns,
    compactContext,
    extractLatestUserObjective,
    extractSummaryBody,
    compactModelMessages,
    estimateModelMessagesTokens,
    findWithinTurnPartSplit,
    findCarryOverReplySplit,
    shouldFoldEntireTail,
    compactionTargetTokenLimit,
    wireToEstimateRatio,
    getBudgetAwareKeepIndex,
    getClearingAwareKeepIndex,
    getKeepIndexByTurns,
    getRowsKeepIndex,
    firstToolCallIdOfKeptTail,
    keptAssistantStepCount,
    sendsNativeToolResultImages,
} from './context-compactor';

vi.mock('ai', async importOriginal => {
    const actual = await importOriginal<typeof import('ai')>();
    return {
        ...actual,
        streamText: vi.fn(),
    };
});

const streamTextMock = vi.mocked(streamText);

// The summarizer streams (so header-scoped network timeouts can't abort a long summary)
// and awaits `result.text` after draining the stream via `consumeStream()`.
const mockSummary = (text: string, finishReason = 'stop') =>
    ({ text: Promise.resolve(text), finishReason: Promise.resolve(finishReason), consumeStream: async () => {} }) as unknown as ReturnType<typeof streamText>;
const mockSummaryFailure = (error: Error) => ({ text: Promise.reject(error), consumeStream: async () => {} }) as unknown as ReturnType<typeof streamText>;

const asModelMessage = (message: unknown): ModelMessage => message as ModelMessage;

describe('getKeepIndexByTurns', () => {
    it('returns correct index for multi-message turns', () => {
        const messages = [
            { role: 'user' }, // 0 - turn 1
            { role: 'assistant' }, // 1
            { role: 'tool' }, // 2
            { role: 'assistant' }, // 3
            { role: 'tool' }, // 4
            { role: 'user' }, // 5 - turn 2
            { role: 'assistant' }, // 6
            { role: 'user' }, // 7 - turn 3
            { role: 'assistant' }, // 8
            { role: 'tool' }, // 9
        ];

        expect(getKeepIndexByTurns(messages, 1)).toBe(7);
        expect(getKeepIndexByTurns(messages, 2)).toBe(5);
        expect(getKeepIndexByTurns(messages, 3)).toBe(0);
        // More turns than exist — keep everything
        expect(getKeepIndexByTurns(messages, 10)).toBe(0);
    });

    it('handles empty messages', () => {
        expect(getKeepIndexByTurns([], 1)).toBe(0);
    });

    it('returns messages.length when keepTurns is 0', () => {
        const messages = [{ role: 'user' }, { role: 'assistant' }];
        expect(getKeepIndexByTurns(messages, 0)).toBe(2);
    });

    it('does not count a compaction-summary carrier as a turn start', () => {
        const messages = [
            { role: 'user', content: '<context_from_earlier_conversation>\nold summary\n</context_from_earlier_conversation>' }, // 0 — plumbing
            { role: 'assistant', content: 'Understood. I have reviewed the conversation summary and will continue from here.' }, // 1
            { role: 'user', content: 'real question A' }, // 2 - turn 1
            { role: 'assistant', content: 'answer A' }, // 3
            { role: 'user', content: 'real question B' }, // 4 - turn 2
            { role: 'assistant', content: 'answer B' }, // 5
        ];
        // Keeping 2 turns must land on the REAL turn at index 2 — not park the
        // old summary inside the kept tail (which doubled summary blocks in
        // every request and left the old indicator unmarked forever).
        expect(getKeepIndexByTurns(messages, 2)).toBe(2);
        // Keeping 3 turns: only 2 real turns exist → keep everything.
        expect(getKeepIndexByTurns(messages, 3)).toBe(0);
    });

    it('recognizes carriers by metadata too (UIMessage effective view)', () => {
        const messages = [
            { role: 'user', metadata: { isCompactionSummary: true }, parts: [{ type: 'text', text: 'anything' }] },
            { role: 'user', parts: [{ type: 'text', text: 'real' }] },
            { role: 'assistant', parts: [{ type: 'text', text: 'reply' }] },
        ];
        expect(getKeepIndexByTurns(messages, 1)).toBe(1);
    });

    it('counts a single user message with many tool calls as one turn', () => {
        const messages = [
            { role: 'user' },
            { role: 'assistant' },
            { role: 'tool' },
            { role: 'assistant' },
            { role: 'tool' },
            { role: 'assistant' },
            { role: 'tool' },
            { role: 'assistant' },
        ];

        // All 8 messages are a single turn — keeping 1 turn keeps everything
        expect(getKeepIndexByTurns(messages, 1)).toBe(0);
    });
});

describe('getRowsKeepIndex (Discord: krin)', () => {
    const turns = (n: number, steps = 0) =>
        Array.from({ length: n }, () => [{ role: 'user' }, { role: 'assistant' }, ...Array.from({ length: steps }, () => ({ role: 'tool' }))]).flat();

    it('marks the rows of the turns the request left out, however many messages each took', () => {
        // 5 turns of 5 messages each, split before the 4th; the rows are 2 a turn.
        expect(getRowsKeepIndex([...turns(5), { role: 'user' }], [...turns(5, 3), { role: 'user' }], 15, 26)).toBe(6);
    });

    it('passes over a summary at the front of both lists', () => {
        const summary = { role: 'user', content: '<context_summary>before</context_summary>' };
        const row = { role: 'user', parts: [{ type: 'text', text: '<context_summary>before</context_summary>' }] };
        expect(getRowsKeepIndex([row, ...turns(3)], [summary, ...turns(3)], 3, 7)).toBe(3);
    });

    it('does not count what the running turn added after the history', () => {
        const sent = [...turns(4), { role: 'assistant' }, { role: 'user' }, { role: 'assistant' }];
        expect(getRowsKeepIndex(turns(4), sent, 4, 8)).toBe(4);
    });

    it('marks the fewer rows when the lists do not hold the same turns', () => {
        expect(getRowsKeepIndex(turns(3), turns(4), 4, 8)).toBe(2);
        expect(getRowsKeepIndex(turns(5), turns(4), 4, 8)).toBe(4);
    });
});

describe('compactableKeepTurns', () => {
    it('caps the keep setting by turns, not rows, so a few long turns still compact', () => {
        // Three agentic turns = six rows; "keep 4" used to be capped at 5 rows,
        // which kept all three turns and compacted nothing.
        const messages = [{ role: 'user' }, { role: 'assistant' }, { role: 'user' }, { role: 'assistant' }, { role: 'user' }, { role: 'assistant' }];
        const keep = compactableKeepTurns(messages, 4);
        expect(keep).toBe(2);
        expect(getKeepIndexByTurns(messages, keep)).toBe(2);
    });

    it('keeps the configured count when there are more turns than that', () => {
        const messages = Array.from({ length: 10 }, (_, i) => ({ role: i % 2 === 0 ? 'user' : 'assistant' }));
        expect(compactableKeepTurns(messages, 4)).toBe(4);
    });

    it('never goes below one turn', () => {
        expect(compactableKeepTurns([{ role: 'user' }, { role: 'assistant' }], 4)).toBe(1);
    });
});

describe('compactionTargetTokenLimit', () => {
    it('is 60% of the window when there is no fixed overhead', () => {
        expect(compactionTargetTokenLimit(200_000)).toBe(120_000);
    });

    it('leaves room for the system prompt and tool definitions', () => {
        expect(compactionTargetTokenLimit(200_000, 20_000)).toBe(100_000);
    });

    it('never drops the message budget below 15% of the window', () => {
        // 32k window with ~21k of fixed overhead (live-tested: kept re-summarizing every step)
        expect(compactionTargetTokenLimit(32_000, 21_000)).toBe(4_800);
        expect(compactionTargetTokenLimit(32_000, -5)).toBe(19_200);
    });

    it('sizes the target in estimator units when the wire counts more than the estimate', () => {
        // gpt-5.6-sol, 272k window, wire measured 2x the estimate: 0.6W on the wire
        // is 81,600 estimated tokens, minus the (estimated) fixed overhead.
        expect(compactionTargetTokenLimit(272_000, 10_000, 2)).toBe(71_600);
        // The kept rows plus overhead then land at ~60% of the window on the wire.
        expect((compactionTargetTokenLimit(272_000, 10_000, 2) + 10_000) * 2).toBe(163_200);
    });

    it('ignores ratios below 1 and caps absurd ones', () => {
        expect(compactionTargetTokenLimit(200_000, 0, 0.5)).toBe(120_000);
        expect(compactionTargetTokenLimit(200_000, 0, Number.NaN)).toBe(120_000);
        expect(compactionTargetTokenLimit(300_000, 0, 50)).toBe(60_000);
    });

    it('scales the compaction target below lower user thresholds (Discord: Fragile Heart)', () => {
        // 65% threshold on 272k window: target ratio = 0.65 * 0.75 = 48.75% (leaves real headroom below 65%)
        expect(compactionTargetTokenLimit(272_000, 0, 1, 65)).toBe(132_600);
        expect(compactionTargetTokenLimit(272_000, 10_000, 1, 65)).toBe(122_600);
        expect(compactionTargetTokenLimit(272_000, 10_000, 2, 65)).toBe(56_300);

        // Threshold >= 80% keeps the existing 60% target unchanged
        expect(compactionTargetTokenLimit(200_000, 0, 1, 80)).toBe(120_000);
        expect(compactionTargetTokenLimit(200_000, 0, 1, 90)).toBe(120_000);

        // Very low threshold scales the message floor proportionally (min(0.15, targetRatio * 0.5))
        // 20% threshold -> targetRatio 0.15 -> floorRatio 0.075 (15,000 on 200k)
        expect(compactionTargetTokenLimit(200_000, 40_000, 1, 20)).toBe(15_000);

        // Missing / non-positive / NaN threshold falls back to 80%
        expect(compactionTargetTokenLimit(200_000, 0, 1, 0)).toBe(120_000);
        expect(compactionTargetTokenLimit(200_000, 0, 1, Number.NaN)).toBe(120_000);
    });
});

describe('wireToEstimateRatio', () => {
    it('is the measured count over the estimate of the same request', () => {
        expect(wireToEstimateRatio(255_750, 120_000)).toBeCloseTo(2.13, 2);
    });

    it('never goes below 1 or above 3', () => {
        expect(wireToEstimateRatio(40_000, 50_000)).toBe(1);
        expect(wireToEstimateRatio(900_000, 100_000)).toBe(3);
    });

    it('does not act on tiny or missing samples', () => {
        expect(wireToEstimateRatio(30_000, 5_000)).toBe(1);
        expect(wireToEstimateRatio(0, 50_000)).toBe(1);
    });
});

describe('getBudgetAwareKeepIndex', () => {
    // ~1000 tokens of text per message (estimateTokensFromText ≈ chars / 4)
    const bigText = 'x'.repeat(4000);

    const uiMessage = (id: string, role: 'user' | 'assistant', text: string): UIMessage =>
        ({
            id,
            role,
            parts: [{ type: 'text', text }],
        }) as UIMessage;

    // 3 turns, each ~2020 tokens (user + assistant)
    const messages: UIMessage[] = [
        uiMessage('u1', 'user', bigText), // 0 - turn 1
        uiMessage('a1', 'assistant', bigText), // 1
        uiMessage('u2', 'user', bigText), // 2 - turn 2
        uiMessage('a2', 'assistant', bigText), // 3
        uiMessage('u3', 'user', bigText), // 4 - turn 3
        uiMessage('a3', 'assistant', bigText), // 5
    ];

    it('matches the turn-based split when the kept turns fit the budget', () => {
        expect(getBudgetAwareKeepIndex(messages, 2, 6000)).toBe(getKeepIndexByTurns(messages, 2));
        expect(getBudgetAwareKeepIndex(messages, 2, 6000)).toBe(2);
    });

    it('matches the turn-based split when no budget is given', () => {
        expect(getBudgetAwareKeepIndex(messages, 2, undefined)).toBe(2);
        expect(getBudgetAwareKeepIndex(messages, 2, 0)).toBe(2);
    });

    it('drops whole turns from the kept tail until it fits the budget', () => {
        // 2 turns kept ≈ 4040 tokens > 80% of 2600; dropping turn 2 leaves ~2020
        expect(getBudgetAwareKeepIndex(messages, 2, 2600)).toBe(4);
    });

    it('never drops the final turn even when it alone exceeds the budget', () => {
        expect(getBudgetAwareKeepIndex(messages, 3, 100)).toBe(4);
    });

    it('compacts even when there are fewer turns than keepTurns if they blow the budget', () => {
        // Turn-based split alone would keep everything (index 0)
        expect(getKeepIndexByTurns(messages, 5)).toBe(0);
        expect(getBudgetAwareKeepIndex(messages, 5, 2600)).toBe(4);
    });
});

describe('compactModelMessages', () => {
    beforeEach(() => {
        streamTextMock.mockReset();
        streamTextMock.mockImplementation(() => mockSummary('## Conversation Summary\n\n### Objective\nContinue the active task.'));
    });

    it('keeps complete turns and injects continuation reminder for in-progress tasks', async () => {
        const messages: ModelMessage[] = [
            // Turn 1 (will be compacted)
            asModelMessage({
                role: 'user',
                content: 'Search for review comments',
            }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Grep', toolCallId: 'call-0', input: { pattern: 'old' } }],
            }),
            asModelMessage({
                role: 'tool',
                content: [{ type: 'tool-result', toolCallId: 'call-0', result: 'old search results' }],
            }),
            // Turn 2 (will be kept — keepRecentMessages=1 means 1 turn)
            asModelMessage({
                role: 'user',
                content: 'Please reply to unresolved review comments and resolve them.',
            }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Bash', toolCallId: 'call-2', input: { command: 'gh pr review' } }],
            }),
            asModelMessage({
                role: 'tool',
                content: [{ type: 'tool-result', toolCallId: 'call-2', result: 'review command executed' }],
            }),
        ];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: 10_000,
            keepRecentMessages: 1,
            model: {} as never,
        });

        expect(result).not.toBeNull();
        expect(result?.compactedCount).toBe(3); // Turn 1: user + assistant + tool

        const compacted = result!.messages;
        expect(compacted[0].role).toBe('user');
        expect(String(compacted[0].content)).toContain('<context_summary>');
        expect(compacted[1].role).toBe('user');
        expect(String(compacted[1].content)).toContain('继续未完成项，不要重新开始');
        expect(String(compacted[1].content)).toContain('Please reply to unresolved review comments');

        // The kept turn starts with the user message, preserving full turn integrity
        expect(compacted[2].role).toBe('user');
        expect(compacted[3].role).toBe('assistant');
        expect(compacted[4].role).toBe('tool');
    });

    it('sanitizes structured tool results in kept messages after compaction', async () => {
        const messages: ModelMessage[] = [
            // Turn 1 (will be compacted)
            asModelMessage({ role: 'user', content: 'Please continue the task.' }),
            asModelMessage({ role: 'assistant', content: 'Sure, checking recent results.' }),
            // Turn 2 (will be kept)
            asModelMessage({ role: 'user', content: 'Keep the latest tool output intact.' }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Read', toolCallId: 'call-3', input: { file_path: 'foo.json' } }],
            }),
            asModelMessage({
                role: 'tool',
                content: [{ type: 'tool-result', toolCallId: 'call-3', result: { nested: { ok: true }, items: [1, 2, 3] } }],
            }),
        ];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: 10_000,
            keepRecentMessages: 1,
            model: {} as never,
        });

        expect(result).not.toBeNull();
        const compacted = result!.messages;
        // [0]=summary, [1]=continuation, [2]=kept user, [3]=kept assistant, [4]=kept tool
        expect(compacted[2].role).toBe('user');
        expect(compacted[3].role).toBe('assistant');
        expect(compacted[4].role).toBe('tool');
        expect(Array.isArray(compacted[4].content)).toBe(true);
        const toolResultPart = (compacted[4].content as Array<{ type: string; result?: unknown }>)[0];
        expect(toolResultPart.type).toBe('tool-result');
        expect(typeof toolResultPart.result).toBe('string');
        expect(toolResultPart.result).toContain('nested');
    });

    it('returns null without calling summarization when there are too few turns', async () => {
        // Only 1 turn — nothing to compact when keeping 1 turn
        const messages: ModelMessage[] = [asModelMessage({ role: 'user', content: 'hello' }), asModelMessage({ role: 'assistant', content: 'hi' })];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: 10_000,
            keepRecentMessages: 1,
            model: {} as never,
        });

        expect(result).toBeNull();
        expect(streamTextMock).not.toHaveBeenCalled();
    });

    it('shrinks the kept tail when recent turns alone exceed the token budget', async () => {
        const hugeResult = 'y'.repeat(40_000); // ~10k tokens
        const messages: ModelMessage[] = [
            // Turn 1
            asModelMessage({ role: 'user', content: 'First task' }),
            asModelMessage({ role: 'assistant', content: 'Done.' }),
            // Turn 2 — giant tool result
            asModelMessage({ role: 'user', content: 'Second task' }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Read', toolCallId: 'c1', input: {} }],
            }),
            asModelMessage({
                role: 'tool',
                content: [{ type: 'tool-result', toolCallId: 'c1', result: hugeResult }],
            }),
            // Turn 3 — small
            asModelMessage({ role: 'user', content: 'Third task' }),
            asModelMessage({ role: 'assistant', content: 'On it.' }),
        ];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: 5000,
            keepRecentMessages: 2,
            model: {} as never,
        });

        // A fixed 2-turn keep would retain the huge turn 2; the budget pushes the
        // boundary to turn 3 so the compaction actually frees tokens.
        expect(result).not.toBeNull();
        expect(result?.compactedCount).toBe(5);
        const compacted = result!.messages;
        // summary + continuation + 2 kept messages from turn 3
        expect(compacted).toHaveLength(4);
        expect(String(compacted[2].content)).toContain('Third task');
    });

    it('retains all tool calls within a turn even when there are many', async () => {
        const messages: ModelMessage[] = [
            // Turn 1 (will be compacted)
            asModelMessage({ role: 'user', content: 'First task' }),
            asModelMessage({ role: 'assistant', content: 'Done with first task.' }),
            // Turn 2 (will be kept — has 6 messages but is a single turn)
            asModelMessage({ role: 'user', content: 'Second task with many tool calls' }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Read', toolCallId: 'c1', input: {} }],
            }),
            asModelMessage({
                role: 'tool',
                content: [{ type: 'tool-result', toolCallId: 'c1', result: 'file content' }],
            }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Edit', toolCallId: 'c2', input: {} }],
            }),
            asModelMessage({
                role: 'tool',
                content: [{ type: 'tool-result', toolCallId: 'c2', result: 'edit done' }],
            }),
            asModelMessage({ role: 'assistant', content: 'All done!' }),
        ];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: 10_000,
            keepRecentMessages: 1,
            model: {} as never,
        });

        expect(result).not.toBeNull();
        expect(result?.compactedCount).toBe(2); // Turn 1 only

        const compacted = result!.messages;
        // summary + continuation + 6 kept messages from turn 2
        expect(compacted).toHaveLength(8);
        expect(compacted[2].role).toBe('user');
        expect(compacted[7].role).toBe('assistant');
    });

    it('compacts completed tool steps inside one active turn before inline images overflow the next request', async () => {
        const imageOutput = (char: string, rawBytes: number) => ({
            type: 'content',
            value: [
                { type: 'text', text: 'Rendered slide preview.' },
                {
                    type: 'file',
                    data: { type: 'data', data: char.repeat(Math.ceil(rawBytes / 3) * 4) },
                    // Images are promoted to native image parts on every wire and
                    // priced per image; binary that stays inline is the case that
                    // can still overflow a request.
                    mediaType: 'application/pdf',
                },
            ],
        });
        // Raw PNG sizes from the reported PPT session: six initial slide reads,
        // followed by two re-reads after edits. All eight happened after one
        // user message, so a turn-only compactor previously kept every byte.
        const rawImageBytes = [80_400, 162_200, 106_600, 173_400, 173_100, 159_600, 155_000, 104_100];
        const messages: ModelMessage[] = [asModelMessage({ role: 'user', content: 'Create and visually review the presentation.' })];
        rawImageBytes.forEach((rawBytes, index) => {
            const id = `image-${index + 1}`;
            messages.push(
                asModelMessage({
                    role: 'assistant',
                    content: [{ type: 'tool-call', toolName: 'Read', toolCallId: id, input: { file_path: `slide-${index + 1}.png` } }],
                }),
                asModelMessage({
                    role: 'tool',
                    content: [
                        {
                            type: 'tool-result',
                            toolCallId: id,
                            toolName: 'Read',
                            output: imageOutput(String.fromCharCode(65 + index), rawBytes),
                        },
                    ],
                })
            );
        });

        expect(estimateModelMessagesTokens(messages, true)).toBeGreaterThan(1_100_255);

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: Math.floor(1_048_576 * 0.6),
            keepRecentMessages: 1,
            wireSafeBinary: true,
            model: {} as never,
        });

        expect(result).not.toBeNull();
        expect(result?.splitWithinTurn).toBe(true);
        expect(result?.compactedCount).toBe(13);
        expect(result!.compactedTokenCount).toBeLessThan(result!.originalTokenCount);
        expect(result!.messages).toHaveLength(6);
        expect(result!.messages[2].role).toBe('assistant');
        expect(result!.messages[3].role).toBe('tool');
        const keptOutput = (result!.messages[5].content as Array<{ output?: unknown }>)[0].output as { type?: string };
        expect(keptOutput.type).toBe('content');
    });

    it('omits an atomic latest Read image when it alone exceeds the post-compaction budget', async () => {
        const oversizedBase64 = 'A'.repeat(1_253_200); // reported 939.9 KiB PNG, encoded for the provider
        const messages: ModelMessage[] = [
            asModelMessage({ role: 'user', content: 'Build and review the deck.' }),
            asModelMessage({
                role: 'assistant',
                content: [{ type: 'tool-call', toolName: 'Read', toolCallId: 'sheet', input: { file_path: 'sheet1.png' } }],
            }),
            asModelMessage({
                role: 'tool',
                content: [
                    {
                        type: 'tool-result',
                        toolCallId: 'sheet',
                        toolName: 'Read',
                        output: {
                            type: 'content',
                            value: [
                                { type: 'text', text: 'Rendered slide sheet.' },
                                { type: 'file', data: { type: 'data', data: oversizedBase64 }, mediaType: 'application/pdf' },
                            ],
                        },
                    },
                ],
            }),
        ];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: Math.floor(1_048_576 * 0.6),
            keepRecentMessages: 1,
            wireSafeBinary: true,
            model: {} as never,
        });

        expect(result).not.toBeNull();
        expect(result?.splitWithinTurn).toBe(true);
        expect(result!.compactedTokenCount).toBeLessThan(Math.floor(1_048_576 * 0.6));
        expect(JSON.stringify(result!.messages)).not.toContain(oversizedBase64);
        expect(JSON.stringify(result!.messages)).toContain('Inline image omitted by automatic context compaction');
    });

    it('uses a deterministic reduced-context fallback when the summary model fails', async () => {
        streamTextMock.mockImplementationOnce(() => mockSummaryFailure(new Error('summary provider unavailable')));
        const messages: ModelMessage[] = [
            asModelMessage({ role: 'user', content: `Old objective ${'x'.repeat(20_000)}` }),
            asModelMessage({ role: 'assistant', content: `Old result ${'y'.repeat(20_000)}` }),
            asModelMessage({ role: 'user', content: 'Continue the current build.' }),
            asModelMessage({ role: 'assistant', content: `Current work ${'z'.repeat(2_000)}` }),
        ];

        const result = await compactModelMessages(messages, '', {
            targetTokenLimit: 2_000,
            keepRecentMessages: 1,
            model: {} as never,
        });

        expect(result).not.toBeNull();
        expect(result?.compactedCount).toBe(2);
        expect(result?.summary).toContain('summarization failed');
        expect(result!.messages.some(message => JSON.stringify(message).includes('Continue the current build.'))).toBe(true);
        expect(result!.compactedTokenCount).toBeLessThan(result!.originalTokenCount);
    });
});

// --- Giant single agentic turn (513% incident) -------------------------------------------

const asUIMessage = (message: unknown): UIMessage => message as UIMessage;
const toolStep = (n: number, size = 400) => [
    { type: 'step-start' },
    { type: 'tool-bash', toolCallId: `call-${n}`, state: 'output-available', input: { cmd: `cmd ${n}` }, output: `result ${n} ${'r'.repeat(size)}` },
];
const giantAssistant = (id: string, steps: number, size = 400) =>
    asUIMessage({
        id,
        role: 'assistant',
        parts: [...Array.from({ length: steps }, (_, n) => toolStep(n, size)).flat(), { type: 'text', text: 'final answer' }],
    });
const userMsg = (id: string, text: string) => asUIMessage({ id, role: 'user', parts: [{ type: 'text', text }] });

describe('findWithinTurnPartSplit', () => {
    it('returns null when the kept tail already fits', () => {
        const messages = [userMsg('u1', 'hi'), giantAssistant('a1', 2)];
        expect(findWithinTurnPartSplit(messages, 0, 100_000)).toBeNull();
    });

    it('splits one oversized turn at a step boundary so the tail fits 80% of the target', () => {
        const messages = [
            userMsg('u0', 'earlier'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }),
            userMsg('u1', 'go'),
            giantAssistant('a1', 40),
        ];
        const target = 1_500;
        const split = findWithinTurnPartSplit(messages, 2, target);
        expect(split).not.toBeNull();
        expect(split!.messageIndex).toBe(3);
        expect(split!.turnStartIndex).toBe(2);
        expect(messages[3].parts[split!.partIndex].type).toBe('step-start');
        expect(split!.partIndex).toBeGreaterThan(0);
    });
});

describe('findCarryOverReplySplit', () => {
    // 2026-11-29 report: the assistant ended a long agentic turn with options
    // "1 / 2", the user answered "先测试 1", and the pre-send compaction folded
    // the whole previous turn — the model had to search the archive for "1".
    const options = asUIMessage({
        id: 'a1',
        role: 'assistant',
        parts: [
            ...Array.from({ length: 40 }, (_, n) => toolStep(n)).flat(),
            { type: 'step-start' },
            { type: 'text', text: '1. OTA unpack 2. fastboot. I lean to 1 — which one?' },
        ],
    });
    const history = [
        userMsg('u0', 'earlier'),
        asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }),
        userMsg('u1', 'investigate'),
        options,
        userMsg('u2', '先测试 1'),
    ];

    it('keeps the final step of the reply the new message answers', () => {
        const keep = getBudgetAwareKeepIndex(history, 2, 1_500);
        expect(keep).toBe(4);
        expect(findWithinTurnPartSplit(history, keep, 1_500)).toBeNull();
        const split = findCarryOverReplySplit(history, keep, 1_500, estimateMessageTokens);
        expect(split).not.toBeNull();
        expect(split!.messageIndex).toBe(3);
        expect(split!.turnStartIndex).toBe(3);
        expect(history[3].parts[split!.partIndex].type).toBe('step-start');
        expect(history[3].parts.slice(split!.partIndex).some(p => p.type === 'text')).toBe(true);
        expect(history[3].parts.slice(split!.partIndex).some(p => p.type.startsWith('tool-'))).toBe(false);
    });

    it('does nothing when the previous turn is still kept, or after a complete turn', () => {
        expect(findCarryOverReplySplit(history, 2, 100_000, estimateMessageTokens)).toBeNull();
        expect(findCarryOverReplySplit(history.slice(0, 4), 2, 1_500, estimateMessageTokens)).toBeNull();
    });

    it('compactContext keeps that reply live, head folded, without keeping its turn user', async () => {
        streamTextMock.mockImplementation(() => mockSummary('## Conversation Summary'));
        const result = await compactContext(history, '', { keepRecentMessages: 2, targetTokenLimit: 1_500, model: {} as never });
        expect(result.success).toBe(true);
        const ids = result.compactedMessages.map(m => m.id);
        expect(ids.slice(-2)).toEqual(['a1', 'u2']);
        expect(result.compactedMessageIds).toEqual(['u0', 'a0', 'u1']);
        expect(result.partialCompactions?.[0]?.messageId).toBe('a1');
        const kept = result.compactedMessages.find(m => m.id === 'a1')!;
        expect(kept.parts.some(p => p.type === 'text' && (p as { text: string }).text.includes('which one'))).toBe(true);
    });
});

describe('findWithinTurnPartSplit — summary-headed list', () => {
    const carrier = (id: string) =>
        asUIMessage({
            id,
            role: 'user',
            parts: [{ type: 'text', text: '<context_from_earlier_conversation>\nOLD SUMMARY\n</context_from_earlier_conversation>' }],
            metadata: { isCompactionSummary: true },
        });

    it('treats a leading summary carrier as the turn slot when there is no real turn start', () => {
        // The stored state after a turn-end persist: [summary, partial bubble].
        const messages = [carrier('ind1'), giantAssistant('a1', 40)];
        const split = findWithinTurnPartSplit(messages, 0, 1_500);
        expect(split).not.toBeNull();
        expect(split!.turnStartIndex).toBe(0);
        expect(split!.messageIndex).toBe(1);
    });

    it('still refuses a list with no user message at all', () => {
        const messages = [giantAssistant('a1', 40)];
        expect(findWithinTurnPartSplit(messages, 0, 1_500)).toBeNull();
    });
});

describe('compactContext — giant single turn', () => {
    beforeEach(() => {
        streamTextMock.mockReset();
        streamTextMock.mockImplementation(() => mockSummary('## Conversation Summary\n\n### 1. Primary Request and Intent\nInspect the repo.'));
    });

    it('splits the final turn per step, persists the offset and keeps the summarizer input within budget', async () => {
        const messages = [
            userMsg('u0', 'earlier question'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'earlier answer' }] }),
            userMsg('u1', 'inspect the repo'),
            giantAssistant('a1', 300),
        ];
        const targetTokenLimit = 19_200; // 60% of a 32k window, as compactThread computes
        const result = await compactContext(messages, 'system', { targetTokenLimit, keepRecentMessages: 1, model: {} as never });

        expect(result.success).toBe(true);
        expect(result.partialCompactions).toEqual([{ messageId: 'a1', keepFromPart: expect.any(Number) }]);
        expect(result.compactedMessageIds).toEqual(['u0', 'a0']);
        // Kept tail: summary + ack + turn user + sliced assistant.
        const kept = result.compactedMessages;
        expect(kept.map(m => m.id).slice(-2)).toEqual(['u1', 'a1']);
        const keptA1 = kept[kept.length - 1];
        expect(keptA1.parts[0].type).toBe('step-start');
        expect(keptA1.parts.length).toBeLessThan(messages[3].parts.length);
        expect(result.compactedTokenCount).toBeLessThan(targetTokenLimit);

        // The summarizer saw per-step entries, dropped the oldest ones to fit the window,
        // and its prompt is bounded by the target instead of the 1.2M-char ceiling.
        const call = streamTextMock.mock.calls[0][0] as { prompt: string; headers: Record<string, string>; maxRetries?: number };
        expect(call.prompt).toContain('ASSISTANT (continued):');
        expect(call.prompt).toContain('omitted to fit the summarizer');
        expect(call.prompt.length).toBeLessThan(targetTokenLimit * 4 + 2_000);
        expect(call.headers['x-alma-timeout-ms']).toBe('300000');
        expect(call.headers['x-alma-retry-attempts']).toBe('0');
        expect(call.maxRetries).toBe(0);
    });

    it('folds a leading summary carrier into the new summary instead of keeping it twice', async () => {
        const carrier = asUIMessage({
            id: 'ind1',
            role: 'user',
            parts: [{ type: 'text', text: '<context_from_earlier_conversation>\nOLD SUMMARY\n</context_from_earlier_conversation>' }],
            metadata: { isCompactionSummary: true },
        });
        const messages = [carrier, giantAssistant('a1', 300)];
        const result = await compactContext(messages, 'system', { targetTokenLimit: 19_200, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.compactedMessageCount).toBeGreaterThan(0);
        // The old indicator is marked compacted so its summary is not re-materialized ...
        expect(result.compactedMessageIds).toEqual(['ind1']);
        expect(result.partialCompactions?.[0].messageId).toBe('a1');
        // ... and the kept list carries exactly one summary block, followed by the sliced bubble.
        const kept = result.compactedMessages;
        expect(kept.map(m => m.id)).toEqual([kept[0].id, kept[1].id, 'a1']);
        expect(kept.filter(m => m.role === 'user').map(m => m.id)).toEqual([kept[0].id]);
        expect(JSON.stringify(kept)).not.toContain('OLD SUMMARY');
        // The summarizer was asked to MERGE the previous summary, not re-summarize it.
        const call = streamTextMock.mock.calls[0][0] as { prompt: string };
        expect(call.prompt).toContain('OLD SUMMARY');
    });

    it('accumulates the offset when a previously split row is split again', async () => {
        const already = asUIMessage({ ...giantAssistant('a1', 200), metadata: { compactedPartsBefore: 100 } });
        const messages = [userMsg('u1', 'inspect the repo'), already];
        const result = await compactContext(messages, 'system', { targetTokenLimit: 19_200, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.partialCompactions?.[0].messageId).toBe('a1');
        expect(result.partialCompactions?.[0].keepFromPart).toBeGreaterThan(100);
    });
});

describe('compactContext — final turn too big to keep (whole-tail fold)', () => {
    // One reply of ~64k tokens with no tool steps: nothing to cut at.
    const essay = (id: string, chars = 260_000) =>
        asUIMessage({
            id,
            role: 'assistant',
            parts: [{ type: 'step-start' }, { type: 'text', text: 'lorem ipsum '.repeat(Math.ceil(chars / 12)).slice(0, chars) }],
        });
    const target = compactionTargetTokenLimit(80_000, 18_800); // the repro: 80k window, 18.8k fixed overhead

    beforeEach(() => {
        streamTextMock.mockReset();
        streamTextMock.mockImplementation(() => mockSummary('## Summary\nThe user asked for essays; the assistant wrote them.'));
    });

    it('detects a complete final turn whose reply alone outgrows the budget', () => {
        const messages = [userMsg('u1', 'write essay 9'), essay('a1')];
        expect(shouldFoldEntireTail(messages, 0, null, target)).toBe(true);
        // A short reply fits; an unanswered ask is never folded away.
        expect(shouldFoldEntireTail([userMsg('u1', 'hi'), essay('a1', 200)], 0, null, target)).toBe(false);
        expect(shouldFoldEntireTail([essay('a0', 200), userMsg('u2', 'x'.repeat(400_000))], 1, null, target)).toBe(false);
        // A step split that still leaves the tail over budget defers to the fold.
        expect(shouldFoldEntireTail(messages, 0, { messageIndex: 1, partIndex: 1, turnStartIndex: 0, fits: false }, target)).toBe(true);
        expect(shouldFoldEntireTail(messages, 0, { messageIndex: 1, partIndex: 1, turnStartIndex: 0, fits: true }, target)).toBe(false);
    });

    it('folds the whole conversation into the summary instead of "succeeding" while still over the window', async () => {
        const messages = [
            userMsg('u0', 'write essay 8'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'short essay' }] }),
            userMsg('u1', 'write essay 9'),
            essay('a1'),
        ];
        const result = await compactContext(messages, 'system', { targetTokenLimit: target, keepRecentMessages: 4, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.compactedMessageIds).toEqual(['u0', 'a0', 'u1', 'a1']);
        expect(result.compactedMessageCount).toBe(4);
        expect(result.partialCompactions).toBeUndefined();
        // Only the summary (+ its ack) survives, and it fits with room to spare.
        expect(result.compactedMessages.map(m => m.role)).toEqual(['user', 'assistant']);
        expect(result.compactedTokenCount).toBeLessThan(target);
        // The summarizer read the essay (bounded), so the summary can cover it.
        const call = streamTextMock.mock.calls[0][0] as { prompt: string };
        expect(call.prompt).toContain('write essay 9');
        expect(call.prompt).toContain('lorem ipsum');
    });

    it('second compaction on [summary carrier, giant reply] folds the carrier and the reply together', async () => {
        const carrier = asUIMessage({
            id: 'ind1',
            role: 'user',
            parts: [{ type: 'text', text: '<context_from_earlier_conversation>\nOLD SUMMARY\n</context_from_earlier_conversation>' }],
            metadata: { isCompactionSummary: true },
        });
        const messages = [carrier, userMsg('u1', 'write essay 9'), essay('a1')];
        const result = await compactContext(messages, 'system', { targetTokenLimit: target, keepRecentMessages: 4, model: {} as never });
        expect(result.compactedMessageIds).toEqual(['ind1', 'u1', 'a1']);
        expect(result.compactedMessages).toHaveLength(2);
        expect(result.compactedTokenCount).toBeLessThan(target);
        // Merged, not re-summarized: the old summary rides along as context.
        const call = streamTextMock.mock.calls[0][0] as { prompt: string };
        expect(call.prompt).toContain('OLD SUMMARY');
    });

    it('leaves the pre-send shape alone: a new user message at the end keeps the normal split', async () => {
        const messages = [userMsg('u1', 'write essay 9'), essay('a1'), userMsg('u2', 'summarize it')];
        const result = await compactContext(messages, 'system', { targetTokenLimit: target, keepRecentMessages: 1, model: {} as never });
        expect(result.compactedMessageIds).toEqual(['u1', 'a1']);
        expect(result.compactedMessages.map(m => m.id).slice(-1)).toEqual(['u2']);
    });
});

describe('extractSummaryBody', () => {
    it('drops the analysis scratch block and keeps the structured summary', () => {
        const out = extractSummaryBody('<analysis>\nthinking...\n</analysis>\n\n## Conversation Summary\n\n### 1. Primary Request and Intent\nX');
        expect(out.summary.startsWith('## Conversation Summary')).toBe(true);
        expect(out.summary).not.toContain('thinking...');
        expect(out.truncatedInAnalysis).toBe(false);
    });

    it('passes a summary without an analysis block through unchanged', () => {
        expect(extractSummaryBody('  ## Conversation Summary\nX ')).toEqual({ summary: '## Conversation Summary\nX', truncatedInAnalysis: false });
    });

    it('recovers a summary whose analysis close tag was lost, and flags one cut off inside the analysis', () => {
        expect(extractSummaryBody('<analysis>\nlong\n## Conversation Summary\nY').summary).toBe('## Conversation Summary\nY');
        expect(extractSummaryBody('<analysis>\n1. walking the messages... 2. more...')).toEqual({ summary: '', truncatedInAnalysis: true });
    });
});

describe('compactContext — summarizer output limit', () => {
    beforeEach(() => streamTextMock.mockReset());

    it('stores the summary without the analysis block', async () => {
        streamTextMock.mockImplementation(() =>
            mockSummary('<analysis>\nscratch\n</analysis>\n\n## Conversation Summary\n\n### 1. Primary Request and Intent\nInspect.')
        );
        const messages = [
            userMsg('u0', 'a'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'b' }] }),
            userMsg('u1', 'c'),
            giantAssistant('a1', 3),
        ];
        const result = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        // The Active work block comes first (active-work.ts), then the summary itself.
        expect(result.summary.startsWith('## Active work\n')).toBe(true);
        expect(result.summary).toContain('\n\n## Conversation Summary\n\n### 1. Primary Request and Intent\nInspect.');
        expect(result.summary).not.toContain('scratch');
        expect(JSON.stringify(result.summaryMessage)).not.toContain('scratch');
    });

    it('retries once without the analysis pass when the output limit was spent inside the analysis', async () => {
        streamTextMock
            .mockImplementationOnce(() => mockSummary('<analysis>\n1. walking... 2. still walking...', 'length'))
            .mockImplementationOnce(() => mockSummary('## Conversation Summary\n\n### 1. Primary Request and Intent\nRecovered.'));
        const messages = [
            userMsg('u0', 'a'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'b' }] }),
            userMsg('u1', 'c'),
            giantAssistant('a1', 3),
        ];
        const result = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.summary).toContain('Recovered.');
        expect(streamTextMock).toHaveBeenCalledTimes(2);
        const retry = streamTextMock.mock.calls[1][0] as { instructions: string; prompt: string };
        expect(retry.instructions).toContain('Skip the <analysis> block');
        expect(retry.prompt).toContain('Skip the <analysis> block and produce only the');
        expect(retry.prompt).not.toContain('Produce the <analysis>');
    });

    it('retries with a hard length cap when the summary itself was cut off, and keeps the cut-off one only if the retry fails too', async () => {
        streamTextMock
            .mockImplementationOnce(() => mockSummary('## Conversation Summary\n\n### 1. Primary Request and Intent\nCut off here', 'length'))
            .mockImplementationOnce(() => mockSummary('## Conversation Summary\n\n### 1. Primary Request and Intent\nShort.\n\n### 9. Next Step\nGo.'));
        const messages = [
            userMsg('u0', 'a'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'b' }] }),
            userMsg('u1', 'c'),
            giantAssistant('a1', 3),
        ];
        const result = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        expect(result.summary).toContain('### 9. Next Step');
        expect(streamTextMock).toHaveBeenCalledTimes(2);
        expect((streamTextMock.mock.calls[1][0] as { instructions: string }).instructions).toContain('HARD LIMIT');

        streamTextMock.mockReset();
        streamTextMock
            .mockImplementationOnce(() => mockSummary('## Conversation Summary\n\nFirst partial', 'length'))
            .mockImplementationOnce(() => mockSummary('<analysis>\nstill rambling', 'length'));
        const fallback = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        expect(fallback.summary.startsWith('## Active work\n')).toBe(true);
        expect(fallback.summary.endsWith('\n\n## Conversation Summary\n\nFirst partial')).toBe(true);
    });

    it('feeds only the summary body of an older stored summary into the merge', async () => {
        streamTextMock.mockImplementation(() => mockSummary('## Conversation Summary\n\n### 1. Primary Request and Intent\nMerged.'));
        const carrier = asUIMessage({
            id: 'ind1',
            role: 'user',
            parts: [
                {
                    type: 'text',
                    text: '<context_from_earlier_conversation>\n<analysis>\nold scratch\n</analysis>\n\n## Conversation Summary\nOLD BODY\n</context_from_earlier_conversation>',
                },
            ],
            metadata: { isCompactionSummary: true },
        });
        const messages = [
            carrier,
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }),
            userMsg('u1', 'go'),
            giantAssistant('a1', 3),
        ];
        await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        const call = streamTextMock.mock.calls[0][0] as { prompt: string };
        expect(call.prompt).toContain('OLD BODY');
        expect(call.prompt).not.toContain('old scratch');
    });

    it('ends the request with the identifier checklist of the transcript', async () => {
        streamTextMock.mockImplementation(() => mockSummary('## Active work\nNone'));
        const messages = [userMsg('u1', 'worktree `~/dev/wt/alma-fold-fill`, pane `w3:p2K`'), giantAssistant('a1', 3), userMsg('u2', 'next')];
        await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        const prompt = (streamTextMock.mock.calls[0][0] as { prompt: string }).prompt;
        const block = prompt.slice(prompt.lastIndexOf('</conversation>'));
        expect(block).toMatch(/^<\/conversation>\n\n<identifiers>\n[\s\S]*\n<\/identifiers>$/);
        expect(block).toContain('- `~/dev/wt/alma-fold-fill` — ');
        expect(block).toContain('- `w3:p2K` — ');
    });

    it('asks for the checkpoint skeleton, every heading in order, in both prompts', async () => {
        streamTextMock.mockImplementation(() => mockSummary('## Goal\nX'));
        const messages = [userMsg('u1', 'go'), giantAssistant('a1', 3), userMsg('u2', 'next')];
        await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        const carrier = asUIMessage({
            id: 'ind1',
            role: 'user',
            parts: [{ type: 'text', text: '<context_from_earlier_conversation>\n## Goal\nY\n</context_from_earlier_conversation>' }],
            metadata: { isCompactionSummary: true },
        });
        await compactContext([carrier, asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }), ...messages], '', {
            targetTokenLimit: 100_000,
            keepRecentMessages: 1,
            model: {} as never,
        });
        const systems = streamTextMock.mock.calls.map(c => (c[0] as { instructions: string }).instructions);
        expect(systems[0]).toContain('You are writing a context checkpoint');
        expect(systems[1]).toContain('You are updating a context checkpoint');
        for (const system of systems) {
            let at = 0;
            for (const name of SUMMARY_SECTIONS) {
                const i = system.indexOf(`\n## ${name}\n`, at);
                expect(i, name).toBeGreaterThanOrEqual(0);
                at = i + 1;
            }
        }
    });

    it('puts back a standing rule or fact a merge dropped, and keeps the skeleton', async () => {
        streamTextMock.mockImplementation(() =>
            mockSummary(
                '## Context\n- tests pass\n\n## Active work\n- **Original request:** Ship it.\n- **First next action:** `go test ./...`\n- **Hard facts (verbatim):**\n  - iOS build: `202611300101`'
            )
        );
        const previous =
            '## Active work\n- **Original request:** Ship it.\n- **Hard facts (verbatim):**\n  - iOS build: `202611291738`\n  - Worktree: `~/dev/wt/alma-compaction-quality`\n\n## Constraints\n- "直接部署到 main 分支" (2026-11-20)';
        const carrier = asUIMessage({
            id: 'ind1',
            role: 'user',
            parts: [{ type: 'text', text: `<context_from_earlier_conversation>\n${previous}\n</context_from_earlier_conversation>` }],
            metadata: { isCompactionSummary: true },
        });
        const messages = [
            carrier,
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }),
            userMsg('u1', 'go'),
            giantAssistant('a1', 3),
        ];
        const result = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        const headings = result.summary
            .split('\n')
            .filter(l => l.startsWith('## '))
            .map(l => l.slice(3));
        expect(headings.slice(0, SUMMARY_SECTIONS.length)).toEqual([...SUMMARY_SECTIONS]);
        expect(result.summary).toContain('- "直接部署到 main 分支" (2026-11-20)');
        expect(result.summary).toContain('  - Worktree: `~/dev/wt/alma-compaction-quality`');
        // Updated under the same label: the new value wins, the old one is not put back.
        expect(result.summary).toContain('`202611300101`');
        expect(result.summary).not.toContain('`202611291738`');
    });

    it('closes the gaps the summary left: kept identifiers under Hard facts, kept user lines under Constraints', async () => {
        streamTextMock
            .mockImplementationOnce(() =>
                mockSummary('## Active work\n- **Original request:** Ship it.\n\n## Constraints\nNone\n\n## Decisions\nNone\n\n## Context\nNone')
            )
            .mockImplementationOnce(options => {
                // Keep the port and the release rule, drop everything else.
                const items = [...String((options as { prompt: string }).prompt).matchAll(/^\[(\d+)\] (.*)$/gm)];
                const answer = items.map(([, n, item]) =>
                    item.startsWith('identifier `23017`')
                        ? `${n}: keep — e2e-only port \`23017\`, in use`
                        : item.includes('mac2')
                          ? `${n}: keep —`
                          : `${n}: drop — an example, not work`
                );
                return mockSummary(answer.join('\n'));
            });
        const messages = [
            userMsg('u1', '端口 `23017` 给 e2e 专用，分支 `x-v2`\n发版之前先在 mac2 上跑一遍 e2e\n好的继续'),
            giantAssistant('a1', 3),
            userMsg('u2', 'next'),
        ];
        const result = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        expect(streamTextMock).toHaveBeenCalledTimes(2);
        const gap = streamTextMock.mock.calls[1][0] as { instructions: string; prompt: string };
        expect(gap.instructions).toContain('You audit a handoff note.');
        expect(gap.prompt).toMatch(/^\[\d+\] identifier `23017` — /m);
        expect(gap.prompt).toMatch(/^\[\d+\] user line: 好的继续$/m);
        expect(result.summary).toContain('- **Hard facts (verbatim):**\n  - e2e-only port `23017`, in use');
        expect(result.summary).not.toContain('x-v2');
        expect(result.summary).toContain('## Constraints\n- "发版之前先在 mac2 上跑一遍 e2e"');
        expect(result.summary).not.toContain('好的继续');
    });

    it('keeps the summary and the pattern-found facts when the gap answer is not one or the gap call fails', async () => {
        const note = '## Active work\n- **Original request:** Ship it.\n\n## Constraints\nNone\n\n## Decisions\nNone\n\n## Context\nNone';
        const messages = [
            userMsg('u1', '端口 `23017` 给 e2e 专用，分支 `x-v2`\nTestFlight build 202611291530 等审核'),
            giantAssistant('a1', 3),
            userMsg('u2', 'next'),
        ];
        streamTextMock.mockImplementationOnce(() => mockSummary(note)).mockImplementationOnce(() => mockSummary('K1 D'));
        const unusable = (await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never })).summary;
        streamTextMock.mockReset();
        streamTextMock.mockImplementationOnce(() => mockSummary(note)).mockImplementationOnce(() => mockSummaryFailure(new Error('gap down')));
        const failed = await compactContext(messages, '', { targetTokenLimit: 100_000, keepRecentMessages: 1, model: {} as never });
        expect(failed.success).toBe(true);
        for (const summary of [unusable, failed.summary]) {
            expect(summary).toContain('- **Original request:** Ship it.');
            // The build is found by pattern and comes back unjudged; the port is only an identifier.
            expect(summary).toContain('`202611291530` — TestFlight build 202611291530 等审核');
            expect(summary).not.toContain('23017');
        }
        expect(failed.summary).toBe(unusable);
    });
});

describe('capSummaryInput', () => {
    it('drops the oldest entries beyond the token budget', () => {
        const entries = Array.from({ length: 10 }, (_, i) => `USER:\nentry ${i} ${'x'.repeat(4_000)}`); // ~1k tokens each
        const out = capSummaryInput(entries, 3_500);
        expect(out).toContain('entry 9');
        expect(out).toContain('entry 7');
        expect(out).not.toContain('entry 5');
        expect(out).toMatch(/\[\.\.\.\d+ earlier message\(s\)\/step\(s\) omitted/);
    });

    it('clips the BEGINNING of a single oversized newest entry instead of sending it whole', () => {
        const entry = `ASSISTANT:\n${'a'.repeat(40_000)}END-OF-ENTRY`;
        const out = capSummaryInput(['USER:\nold', entry], 2_000);
        expect(out.length).toBeLessThan(9_000);
        expect(out).toContain('END-OF-ENTRY');
        expect(out).toContain('from the beginning of this message omitted');
        expect(out).not.toContain('USER:\nold');
    });

    it('is a no-op under budget', () => {
        expect(capSummaryInput(['USER:\nhi', 'ASSISTANT:\nhello'], 10_000)).toBe('USER:\nhi\n\n---\n\nASSISTANT:\nhello');
    });
});

describe('firstToolCallIdOfKeptTail', () => {
    it('returns the first assistant tool call after the leading summary/continuation', () => {
        const messages: ModelMessage[] = [
            { role: 'user', content: '<context_summary>s</context_summary>' },
            { role: 'user', content: '<system-reminder>continue</system-reminder>' },
            { role: 'assistant', content: [{ type: 'text', text: 'thinking' }] },
            {
                role: 'assistant',
                content: [
                    { type: 'text', text: 'run' },
                    { type: 'tool-call', toolCallId: 'call_7', toolName: 'Bash', input: { command: 'ls' } },
                    { type: 'tool-call', toolCallId: 'call_8', toolName: 'Bash', input: { command: 'pwd' } },
                ],
            },
            { role: 'tool', content: [{ type: 'tool-result', toolCallId: 'call_7', toolName: 'Bash', output: { type: 'text', value: 'ok' } }] },
        ];
        expect(firstToolCallIdOfKeptTail(messages)).toBe('call_7');
    });

    it('returns null when the kept tail has no tool call', () => {
        expect(
            firstToolCallIdOfKeptTail([
                { role: 'user', content: 'x' },
                { role: 'assistant', content: 'plain text' },
            ])
        ).toBeNull();
    });
});

describe('keptAssistantStepCount', () => {
    it('counts assistant messages only: one per completed step, ignoring summary/nudge/tool rows', () => {
        expect(
            keptAssistantStepCount([
                { role: 'user', content: '<context_summary>s</context_summary>' },
                { role: 'user', content: '<system-reminder>continue</system-reminder>' },
                { role: 'assistant', content: 'text-only step' },
                { role: 'assistant', content: [{ type: 'tool-call', toolCallId: 'c1', toolName: 'Bash', input: {} }] },
                { role: 'tool', content: [{ type: 'tool-result', toolCallId: 'c1', toolName: 'Bash', output: { type: 'text', value: 'ok' } }] },
            ])
        ).toBe(2);
        expect(keptAssistantStepCount([{ role: 'user', content: 'x' }])).toBe(0);
    });
});

describe('image tool results on native vs chat-completions wires', () => {
    // A Read of a ~1MB screenshot: ~1.3M base64 chars.
    const base64 = 'A'.repeat(1_300_000);
    const readResult = asModelMessage({
        role: 'tool',
        content: [
            {
                type: 'tool-result',
                toolCallId: 'call_1',
                toolName: 'Read',
                output: {
                    type: 'content',
                    value: [
                        { type: 'text', text: 'Image: screenshot.png (1920x1080)' },
                        { type: 'file', data: { type: 'data', data: base64 }, mediaType: 'image/jpeg' },
                    ],
                },
            },
        ],
    });

    it('prices a natively sent image at a bounded vision cost, not its base64 length', () => {
        const tokens = estimateModelMessagesTokens([readResult], false);
        expect(tokens).toBeGreaterThan(1_000);
        expect(tokens).toBeLessThan(5_000);
    });

    it('prices images at the vision cost on chat-completions wires too, since they are promoted to image_url', () => {
        // multimodal-input.ts moves tool-result images into a user image part before
        // the chat converter stringifies tool output (Discord: Margma, glm via openai-compatible).
        const tokens = estimateModelMessagesTokens([readResult], true);
        expect(tokens).toBeGreaterThan(1_000);
        expect(tokens).toBeLessThan(5_000);
    });

    it('still prices non-image binary as text on chat-completions wires that stringify tool output', () => {
        const pdfResult = JSON.parse(JSON.stringify(readResult).replace('image/jpeg', 'application/pdf')) as ModelMessage;
        expect(estimateModelMessagesTokens([pdfResult], true)).toBeGreaterThan(1_000_000);
    });

    it('prices MCP image blocks, image_url parts, and data:image file parts at vision cost even on wire-safe mode', () => {
        const dataUrl = `data:image/png;base64,${base64}`;
        const msgs: ModelMessage[] = [
            asModelMessage({
                role: 'user',
                content: [
                    { type: 'image_url', image_url: { url: dataUrl } },
                    { type: 'file', data: dataUrl },
                ],
            }),
            asModelMessage({
                role: 'tool',
                content: [
                    {
                        type: 'tool-result',
                        toolCallId: 'mcp_1',
                        toolName: 'mcp__shot',
                        output: {
                            type: 'content',
                            value: [
                                { type: 'text', text: 'Captured' },
                                { type: 'image', data: base64, mimeType: 'image/png' },
                            ],
                        },
                    },
                ],
            }),
        ];
        for (const wireSafe of [false, true]) {
            const tokens = estimateModelMessagesTokens(msgs, wireSafe);
            expect(tokens).toBeGreaterThan(4_000);
            expect(tokens).toBeLessThan(7_000);
        }
    });

    it('detects converters that send tool-result images natively', () => {
        expect(sendsNativeToolResultImages({ provider: 'openai.responses' })).toBe(true);
        expect(sendsNativeToolResultImages({ provider: 'azure.responses' })).toBe(true);
        expect(sendsNativeToolResultImages({ provider: 'anthropic.messages' })).toBe(true);
        expect(sendsNativeToolResultImages({ provider: 'google.generative-ai' })).toBe(true);
        expect(sendsNativeToolResultImages({ provider: 'openai.chat' })).toBe(false);
        expect(sendsNativeToolResultImages({ provider: 'deepseek.chat' })).toBe(false);
        expect(sendsNativeToolResultImages({ provider: 'custom-provider.chat' })).toBe(false);
        expect(sendsNativeToolResultImages('openai:gpt-5')).toBe(false);
    });
});

describe('compaction never leaves a hollow assistant tail', () => {
    it('does not cut at a final step that holds only reasoning', () => {
        const parts = [
            ...Array.from({ length: 20 }, (_, n) => toolStep(n, 2_000)).flat(),
            { type: 'step-start' },
            { type: 'reasoning', text: 'about to answer' },
        ];
        const messages = [userMsg('u1', 'go'), asUIMessage({ id: 'a1', role: 'assistant', parts })];
        // Nothing fits: the split falls back to the LAST boundary, which must still carry a tool step.
        const split = findWithinTurnPartSplit(messages, 0, 100);
        expect(split).not.toBeNull();
        const tail = messages[1].parts.slice(split!.partIndex);
        expect(tail.some(p => p.type.startsWith('tool-'))).toBe(true);
    });
});

describe('compactContext — one turn of several single-step rows', () => {
    const reply = (id: string, chars: number) =>
        asUIMessage({ id, role: 'assistant', parts: [{ type: 'step-start' }, { type: 'text', text: 'w'.repeat(chars) }] });

    beforeEach(() => {
        streamTextMock.mockReset();
        streamTextMock.mockImplementation(() => mockSummary('## Summary\nTwo long replies.'));
    });

    it('cuts between rows of the final turn instead of folding the whole turn', async () => {
        const messages = [userMsg('u1', 'keep going'), reply('a1', 40_000), reply('a2', 40_000), reply('a3', 400)];
        const split = findWithinTurnPartSplit(messages, 0, 10_000);
        expect(split).toMatchObject({ messageIndex: 3, partIndex: 0, turnStartIndex: 0, fits: true });

        const result = await compactContext(messages, 'system', { targetTokenLimit: 10_000, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.compactedMessageIds).toEqual(['a1', 'a2']);
        expect(result.partialCompactions).toBeUndefined();
        expect(result.compactedMessages.map(m => m.id).slice(-2)).toEqual(['u1', 'a3']);
        expect(result.compactedTokenCount).toBeLessThan(10_000);
    });
});

describe('compactContext — summarizer failure', () => {
    beforeEach(() => {
        streamTextMock.mockReset();
    });

    it('retries once on a smaller transcript instead of failing the compaction', async () => {
        streamTextMock
            .mockImplementationOnce(() => mockSummaryFailure(new Error('too_few_groups')))
            .mockImplementation(() => mockSummary('## Summary\nInspected the repo.'));
        const messages = [
            userMsg('u0', 'earlier'),
            asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }),
            userMsg('u1', 'inspect'),
            giantAssistant('a1', 300),
        ];
        const result = await compactContext(messages, 'system', { targetTokenLimit: 19_200, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.summary).toContain('Inspected the repo');
        expect(streamTextMock).toHaveBeenCalledTimes(2);
        const [first, second] = streamTextMock.mock.calls.map(c => (c[0] as { prompt: string }).prompt);
        expect(second.length).toBeLessThan(first.length);
    });

    it('reports the error only when the retry fails too', async () => {
        streamTextMock.mockImplementation(() => mockSummaryFailure(new Error('upstream down')));
        const messages = [userMsg('u0', 'earlier'), asUIMessage({ id: 'a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }), userMsg('u1', 'now')];
        const result = await compactContext(messages, 'system', { targetTokenLimit: 19_200, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(false);
        expect(result.error).toBe('upstream down');
        expect(result.compactedMessages).toBe(messages);
        expect(streamTextMock).toHaveBeenCalledTimes(2);
    });

    it('progressively shrinks transcript on Prompt exceeds max length across 3+ failures until it fits', async () => {
        let attempts = 0;
        streamTextMock.mockImplementation(() => {
            attempts++;
            if (attempts <= 3) {
                const err = Object.assign(new Error('Bad Request'), {
                    responseBody: '{"error":{"code":"1261","message":"Prompt exceeds max length"}}',
                });
                return mockSummaryFailure(err);
            }
            return mockSummary('## Summary\nShrunk transcript summary.');
        });
        const messages: UIMessage[] = [];
        for (let i = 0; i < 20; i++) {
            messages.push(
                userMsg(`u${i}`, `turn ${i} ${'alpha beta gamma delta '.repeat(160)}`),
                asUIMessage({ id: `a${i}`, role: 'assistant', parts: [{ type: 'text', text: `reply ${i} ${'epsilon zeta eta theta '.repeat(160)}` }] })
            );
        }
        messages.push(userMsg('u-last', 'continue'), asUIMessage({ id: 'a-last', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] }));

        const result = await compactContext(messages, 'system', { targetTokenLimit: 40_000, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.summary).toContain('Shrunk transcript summary.');
        expect(streamTextMock).toHaveBeenCalledTimes(4);
        const calls = streamTextMock.mock.calls.map(c => c[0] as { prompt: string; maxRetries?: number });
        const promptLens = calls.map(c => c.prompt.length);
        for (let i = 1; i < promptLens.length; i++) {
            expect(promptLens[i]).toBeLessThan(promptLens[i - 1]);
        }
        for (const call of calls) {
            expect(call.maxRetries).toBe(0);
        }
    });

    it('trims huge previousSummary once transcript budget hits 2000 on prompt-too-long', async () => {
        streamTextMock.mockImplementation(opts => {
            const prompt = typeof opts.prompt === 'string' ? opts.prompt : '';
            if (prompt.length > 18_000) {
                return mockSummaryFailure(new Error('Prompt exceeds max length · HTTP 400 · 1261'));
            }
            return mockSummary('## Summary\nMerged with trimmed previous summary.');
        });
        const hugePrev = `## Active work\n- **Original request:** "keep going"\n\n## Context\n${'old background fact line\n'.repeat(1500)}`;
        const messages: UIMessage[] = [
            asUIMessage({
                id: 'ind1',
                role: 'user',
                metadata: { isCompactionSummary: true },
                parts: [{ type: 'text', text: `<context_summary>\n${hugePrev}\n</context_summary>` }],
            }),
            userMsg('u1', `new work ${'transcript detail '.repeat(600)}`),
            asUIMessage({ id: 'a1', role: 'assistant', parts: [{ type: 'text', text: `new reply ${'assistant output '.repeat(600)}` }] }),
            userMsg('u2', 'latest'),
        ];

        const result = await compactContext(messages, 'system', { targetTokenLimit: 10_000, keepRecentMessages: 1, model: {} as never });
        expect(result.success).toBe(true);
        expect(result.summary).toContain('Merged with trimmed previous summary.');
        const prompts = streamTextMock.mock.calls.map(c => (typeof c[0].prompt === 'string' ? c[0].prompt : ''));
        expect(prompts.length).toBeGreaterThanOrEqual(3);
        for (let i = 1; i < prompts.length; i++) {
            expect(prompts[i].length).toBeLessThan(prompts[i - 1].length);
        }
        expect(prompts[prompts.length - 1]).toContain('...[clipped ');
    });
});

describe('getClearingAwareKeepIndex (Discord: Chicring)', () => {
    /** Turn i: a short ask, then an agent row with three ~10k-token tool outputs. */
    function toolHeavyThread(turns: number): UIMessage[] {
        const out: UIMessage[] = [];
        for (let t = 0; t < turns; t++) {
            const parts: unknown[] = [];
            for (let k = 0; k < 3; k++) {
                parts.push(
                    { type: 'step-start' },
                    {
                        type: 'tool-Bash',
                        toolCallId: `t${t}c${k}`,
                        state: 'output-available',
                        input: { command: 'cat' },
                        output: String.fromCharCode(97 + k).repeat(40_000),
                    }
                );
            }
            parts.push({ type: 'text', text: `done ${t}` });
            out.push({ id: `u${t}`, role: 'user', parts: [{ type: 'text', text: `ask ${t}` }] }, { id: `a${t}`, role: 'assistant', parts } as UIMessage);
        }
        return out;
    }

    it('keeps the recent turns the clearing makes room for, instead of summarizing them', () => {
        const msgs = toolHeavyThread(6);
        const target = 100_000;
        const raw = getBudgetAwareKeepIndex(msgs, 4, target);
        // Priced raw, the last four turns do not fit: older ones go to the summary.
        expect(raw).toBeGreaterThan(getKeepIndexByTurns(msgs, 4));
        const keep = getClearingAwareKeepIndex(msgs, 4, target, 'thread-1');
        expect(keep).toEqual({ index: getKeepIndexByTurns(msgs, 4), cleared: true });
    });

    it('is the raw boundary when nothing is cleared (no archive thread) or nothing was dropped', () => {
        const msgs = toolHeavyThread(6);
        expect(getClearingAwareKeepIndex(msgs, 4, 100_000, undefined)).toEqual({ index: getBudgetAwareKeepIndex(msgs, 4, 100_000), cleared: false });
        expect(getClearingAwareKeepIndex(msgs, 4, 1_000_000, 'thread-1')).toEqual({ index: getKeepIndexByTurns(msgs, 4), cleared: false });
    });
});

describe('bounded compaction growth and budget trimming (Discord: iamguantik)', () => {
    let prevHome: string | undefined;
    let tempHome: string | null = null;

    beforeEach(() => {
        streamTextMock.mockReset();
        prevHome = process.env.HOME;
        tempHome = null;
    });

    afterEach(() => {
        if (tempHome) {
            process.env.HOME = prevHome;
            fs.rmSync(tempHome, { recursive: true, force: true });
            tempHome = null;
        }
    });

    const bloatedCheckpoint = (opts?: { activeBranch?: string; constraint?: string }) => {
        const branch = opts?.activeBranch ?? 'feat/compact-budget';
        const constraint = opts?.constraint ?? '"始终用中文回复，不要省略硬事实"';
        const contextTopics = Array.from(
            { length: 45 },
            (_, i) => `### Topic ${i}\n- Detailed background note ${i}: ${'verbose architectural context '.repeat(35)}`
        ).join('\n\n');
        const decisions = Array.from({ length: 25 }, (_, i) => `- Decision ${i} — historical rationale ${'explained in length '.repeat(12)}`).join('\n');
        return [
            '## Active work',
            '- **Original request:** "fix compaction growth"',
            '- **Done:**',
            '  - Verified initial reproduction',
            `- **In progress:** validating branch \`${branch}\``,
            '- **Not done (priority order):**',
            '  1. P0 finish Go parity tests',
            '- **Promised, not yet delivered:** None',
            '- **Waiting on:** None',
            '- **First next action:** `pnpm exec vitest run electron/context-compactor.test.ts`',
            '- **Hard facts (verbatim):**',
            `  - Branch: \`${branch}\``,
            '  - Worktree: `~/dev/wt/alma-compact-growth`',
            '',
            '## Constraints',
            `- ${constraint}`,
            '',
            '## Decisions',
            decisions,
            '',
            '## Context',
            contextTopics,
        ].join('\n');
    };

    it('trims an oversized checkpoint in compactContext so compaction shrinks tokens while keeping Active work and Constraints', async () => {
        streamTextMock.mockImplementation(() => mockSummary(bloatedCheckpoint()));
        const messages: UIMessage[] = [
            userMsg('u1', `Old context turn 1: ${'long debugging output '.repeat(260)}`),
            asUIMessage({ id: 'a1', role: 'assistant', parts: [{ type: 'text', text: `Reply 1: ${'analysis details '.repeat(260)}` }] }),
            userMsg('u2', `Old context turn 2: ${'more logs '.repeat(260)}`),
            asUIMessage({ id: 'a2', role: 'assistant', parts: [{ type: 'text', text: `Reply 2: ${'findings '.repeat(260)}` }] }),
            userMsg('u3', 'Continue verifying feat/compact-budget'),
            asUIMessage({ id: 'a3', role: 'assistant', parts: [{ type: 'text', text: 'On it.' }] }),
        ];
        const target = 12_000;
        const result = await compactContext(messages, 'system', { targetTokenLimit: target, keepRecentMessages: 1, model: {} as never });

        expect(result.success).toBe(true);
        expect(result.compactedTokenCount).toBeLessThan(result.originalTokenCount);
        expect(estimateTokensFromText(stripArchiveBlocks(result.summary))).toBeLessThanOrEqual(checkpointTokenCap(target));
        expect(result.summary).toContain('feat/compact-budget');
        expect(result.summary).toContain('~/dev/wt/alma-compact-growth');
        expect(result.summary).toContain('"始终用中文回复，不要省略硬事实"');
        expect(result.summary).not.toContain('### Topic 0');
    });

    it('trims an oversized checkpoint in compactModelMessages so mid-turn compaction stays bounded', async () => {
        streamTextMock.mockImplementation(() => mockSummary(bloatedCheckpoint()));
        const messages: ModelMessage[] = [
            { role: 'user', content: `Old ask 1: ${'long log payload '.repeat(260)}` },
            { role: 'assistant', content: `Old reply 1: ${'investigation '.repeat(260)}` },
            { role: 'user', content: `Old ask 2: ${'trace output '.repeat(260)}` },
            { role: 'assistant', content: `Old reply 2: ${'summary notes '.repeat(260)}` },
            { role: 'user', content: 'Keep going on feat/compact-budget' },
            { role: 'assistant', content: 'Checking tests.' },
        ];
        const target = 12_000;
        const result = await compactModelMessages(messages, 'system', { targetTokenLimit: target, keepRecentMessages: 1, model: {} as never });

        expect(result).not.toBeNull();
        expect(result!.compactedTokenCount).toBeLessThan(result!.originalTokenCount);
        expect(estimateTokensFromText(stripArchiveBlocks(result!.summary))).toBeLessThanOrEqual(checkpointTokenCap(target));
        expect(result!.summary).toContain('feat/compact-budget');
        expect(result!.summary).toContain('"始终用中文回复，不要省略硬事实"');
        expect(result!.summary).not.toContain('### Topic 0');
    });

    it('keeps Hard facts, Constraints, archive refs, and total size bounded across 14 repeated compactions', async () => {
        tempHome = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-growth-test-'));
        process.env.HOME = tempHome;
        const threadId = 'thread-growth-14';
        const target = 16_000;
        let currentMessages: UIMessage[] = [];
        let lastSummary = '';

        for (let round = 1; round <= 14; round++) {
            const retiredBranch = round > 1 ? `feat/round-${String(round - 1).padStart(2, '0')}` : null;
            const liveBranch = `feat/round-${String(round).padStart(2, '0')}`;
            const roundFacts = Array.from({ length: 4 }, (_, k) => `  - R${round} handle ${k}: \`id-r${String(round).padStart(2, '0')}-k${k}\``);
            const roundConstraints = Array.from({ length: 3 }, (_, k) => `- "必须遵守第 ${round} 轮规则 ${k}，不得跳过检查"`);
            const summaryBody = [
                '## Active work',
                '- **Original request:** "keep long threads bounded"',
                retiredBranch ? `- **Done:** Merged and retired \`${retiredBranch}\`` : '- **Done:** None',
                `- **In progress:** testing \`${liveBranch}\``,
                '- **Not done (priority order):**',
                `  1. P0 finish \`${liveBranch}\``,
                '- **Promised, not yet delivered:** None',
                '- **Waiting on:** None',
                `- **First next action:** run tests for \`${liveBranch}\``,
                '- **Hard facts (verbatim):**',
                `  - Active branch: \`${liveBranch}\``,
                ...roundFacts,
                '',
                '## Constraints',
                ...roundConstraints,
                '',
                '## Decisions',
                `- Decision round ${round} — keep summary concise`,
                '',
                '## Context',
                `### Round ${round}`,
                `- Notes for round ${round}: ${'context detail '.repeat(25)}`,
            ].join('\n');

            // First call returns the summary; any gap-pass call drops all extra candidates cleanly.
            let callCount = 0;
            streamTextMock.mockImplementation(() => {
                callCount++;
                if (callCount === 1) return mockSummary(summaryBody);
                return mockSummary('1: drop — already covered');
            });

            const newTurns: UIMessage[] = [
                userMsg(`u-${round}-a`, `Round ${round} work on ${liveBranch}: ${'transcript padding '.repeat(120)}`),
                asUIMessage({ id: `a-${round}-a`, role: 'assistant', parts: [{ type: 'text', text: `Completed step ${round}: ${'output '.repeat(120)}` }] }),
                userMsg(`u-${round}-b`, `Keep working on ${liveBranch}`),
                asUIMessage({ id: `a-${round}-b`, role: 'assistant', parts: [{ type: 'text', text: `Still on ${liveBranch}.` }] }),
            ];
            const input = currentMessages.length ? [...currentMessages, ...newTurns] : newTurns;
            const res = await compactContext(input, 'system', {
                targetTokenLimit: target,
                keepRecentMessages: 1,
                model: {} as never,
                archiveThreadId: threadId,
            });
            expect(res.success).toBe(true);
            lastSummary = res.summary;
            currentMessages = res.compactedMessages;

            const refs = parseArchiveRefs(lastSummary);
            expect(refs.length).toBe(Math.min(round, MAX_RENDERED_ARCHIVE_REFS));

            const body = stripArchiveBlocks(lastSummary);
            expect(estimateTokensFromText(body)).toBeLessThanOrEqual(checkpointTokenCap(target));

            const aw = parseActiveWork(body);
            expect(aw).not.toBeNull();
            const factLines = (aw!.fields.facts ?? '').split('\n').filter(Boolean);
            expect(factLines.length).toBeLessThanOrEqual(MAX_HARD_FACTS_LINES);
            expect((aw!.fields.facts ?? '').length).toBeLessThanOrEqual(MAX_HARD_FACTS_CHARS);
            expect(aw!.fields.facts).toContain(liveBranch);
            if (retiredBranch) expect(aw!.fields.facts).not.toContain(retiredBranch);

            const constraintsMatch = body.match(/## Constraints\n([\s\S]*?)\n\n## Decisions/);
            expect(constraintsMatch).not.toBeNull();
            const constraintLines = constraintsMatch![1].split('\n').filter(l => l.trim() !== '');
            expect(constraintLines.length).toBeLessThanOrEqual(MAX_CONSTRAINTS_LINES);
            expect(constraintsMatch![1].length).toBeLessThanOrEqual(MAX_CONSTRAINTS_CHARS);
        }

        // After 14 rounds, archive block shows the latest 10 with pointer to earlier files.
        expect(lastSummary).toContain(`showing the latest ${MAX_RENDERED_ARCHIVE_REFS} files, oldest first`);
    });
});

describe('extractLatestUserObjective', () => {
    const context = `[Context: EMOTION SYSTEM — ${'rule '.repeat(500)}]\n\n`;
    const sentAt = '[Message sent-at: 2026-12-28 03:00:00 Mon]';
    const user = (...texts: string[]): ModelMessage => ({ role: 'user', content: texts.map(text => ({ type: 'text', text })) });

    it('is what the user wrote, not the context in front of it', () => {
        const messages = [user(`${context}${sentAt}`, 'an older ask'), user(`${context}${sentAt}`, '把第三章改完')];
        expect(extractLatestUserObjective(messages)).toBe('把第三章改完');
    });

    it('is nothing for a message of pictures alone', () => {
        expect(extractLatestUserObjective([user(`${context}${sentAt}`, 'an older ask'), user(`${context}${sentAt}`)])).toBeNull();
    });

    it('keeps the first 1,200 characters of a long ask', () => {
        const got = extractLatestUserObjective([user(`${context}${sentAt}`, `改${'长'.repeat(3000)}`)]);
        expect(got).toBe(`改${'长'.repeat(1199)}...`);
    });
});
