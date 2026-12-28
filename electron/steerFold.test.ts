import { stepCountIs, streamText, tool, zodSchema, type ModelMessage } from 'ai';
import { MockLanguageModelV3 } from 'ai/test';
import { describe, expect, it } from 'vitest';
import { z } from 'zod';
import { continuationBase, steeredPrompt, type SentStep } from './steerFold';

const prior: ModelMessage[] = [{ role: 'user', content: 'fix the build' }];
const response: ModelMessage[] = [{ role: 'assistant', content: [{ type: 'tool-call', toolCallId: 'call_1', toolName: 'Bash', input: { command: 'ls' } }] }];
const steer: ModelMessage[] = [{ role: 'user', content: 'also run the tests' }];

describe('steering a turn (Discord: ferock)', () => {
    it('keeps the model output so far before the user message', () => {
        expect(steeredPrompt(prior, [...prior, ...response], steer, false)).toEqual([...prior, ...response, ...steer]);
    });

    it('sends an ACP agent only the user message: its session has the output and its tool calls have no results', () => {
        expect(steeredPrompt(prior, [...prior, ...response], steer, true)).toEqual([...prior, ...steer]);
    });
});

describe('what a continuation starts from (Discord: Swann)', () => {
    const says = (content: string): ModelMessage => ({ role: 'assistant', content });
    const summary: ModelMessage = { role: 'user', content: 'summary of the work so far' };
    const steps = ['one', 'two', 'three'].map(text => ({ response: { messages: [says(text)] } }));
    const everything = [...prior, says('one'), says('two'), says('three')];
    const response = everything.slice(1);

    it('is the compacted request of the last step and its answer', () => {
        const sent: SentStep = { step: 2, messages: [summary, says('two')] };
        expect(continuationBase(prior, response, sent, steps)).toEqual([summary, says('two'), says('three')]);
    });

    it('adds nothing to the request of a step that never finished', () => {
        const sent: SentStep = { step: 3, messages: [summary, says('three')] };
        expect(continuationBase(prior, response, sent, steps)).toEqual([summary, says('three')]);
    });

    it('is the whole turn when no request or no answer is known', () => {
        expect(continuationBase(prior, response, undefined, steps)).toEqual(everything);
        expect(continuationBase(prior, response, { step: 0, messages: prior }, [])).toEqual(everything);
        expect(continuationBase(prior, response, { step: 2, messages: [summary] }, [steps[0], steps[1], {}])).toEqual(everything);
    });

    it('leaves the history from before a mid-turn compaction out of the next call', async () => {
        const HISTORY = 'the long history';
        const SUMMARY = 'the short summary';
        const prompts: string[] = [];
        const finish = (reason: 'tool-calls' | 'stop') => ({
            type: 'finish' as const,
            finishReason: { unified: reason, raw: reason },
            usage: {
                inputTokens: { total: 1, noCache: 1, cacheRead: undefined, cacheWrite: undefined },
                outputTokens: { total: 1, text: 1, reasoning: undefined },
            },
        });
        const model = new MockLanguageModelV3({
            doStream: async options => {
                prompts.push(JSON.stringify(options.prompt));
                const call = prompts.length;
                return {
                    stream: new ReadableStream({
                        start(controller) {
                            controller.enqueue({ type: 'stream-start', warnings: [] });
                            controller.enqueue({ type: 'tool-call', toolCallId: `c${call}`, toolName: 'Look', input: '{}' });
                            controller.enqueue(finish('tool-calls'));
                            controller.close();
                        },
                    }),
                };
            },
        });
        const look = tool({ description: 'Looks.', inputSchema: zodSchema(z.object({})), execute: async () => 'seen' });

        // As streamTurn runs it: the third step's request is compacted, then the user steers.
        const current: ModelMessage[] = [{ role: 'user', content: HISTORY }];
        const run = async (messages: ModelMessage[], compactAt: number) => {
            let sent: SentStep | undefined;
            const result = streamText({
                model,
                messages,
                tools: { Look: look },
                stopWhen: stepCountIs(4),
                prepareStep: ({ stepNumber, messages: input }) => {
                    const out = stepNumber === compactAt ? [{ role: 'user' as const, content: SUMMARY }, ...input.slice(-2)] : input;
                    sent = { step: stepNumber, messages: out };
                    return { messages: out };
                },
            });
            await result.consumeStream();
            const steps = await result.steps;
            return { sent, steps, response: steps.flatMap(step => step.response.messages) };
        };
        const first = await run(current, 2);
        const base = continuationBase(current, first.response, first.sent, first.steps);
        await run(steeredPrompt(current, base, steer, false), -1);

        expect(prompts[1]).toContain(HISTORY);
        expect(prompts[2]).not.toContain(HISTORY);
        const steered = prompts[4];
        expect(steered).toContain(SUMMARY);
        expect(steered).toContain('also run the tests');
        expect(steered).not.toContain(HISTORY);
        // Every call the model still sees once, with its result.
        for (const id of ['c2', 'c3', 'c4']) expect(steered.split(`"toolCallId":"${id}"`)).toHaveLength(3);
        expect(steered).not.toContain('"toolCallId":"c1"');
    });
});
