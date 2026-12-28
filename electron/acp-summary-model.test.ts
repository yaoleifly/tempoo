import type { LanguageModelV3, LanguageModelV3StreamPart } from '@ai-sdk/provider';
import { streamText } from 'ai';
import { describe, expect, it } from 'vitest';
import { acpSummaryLanguageModelV3 } from './acp-summary-model';

function agentModel(text: string, fail?: Error): LanguageModelV3 {
    const parts: LanguageModelV3StreamPart[] = [
        { type: 'stream-start', warnings: [] },
        { type: 'text-start', id: 't' },
        { type: 'text-delta', id: 't', delta: text },
        { type: 'text-end', id: 't' },
        {
            type: 'finish',
            finishReason: { unified: 'stop', raw: 'stop' },
            usage: {
                inputTokens: { total: 1, noCache: 1, cacheRead: 0, cacheWrite: 0 },
                outputTokens: { total: 1, text: 1, reasoning: 0 },
            },
        } as LanguageModelV3StreamPart,
    ];
    return {
        specificationVersion: 'v3',
        provider: 'acp',
        modelId: 'opus',
        supportedUrls: {},
        doGenerate: async () => {
            throw new Error('unused');
        },
        doStream: async () => {
            if (fail) throw fail;
            return {
                stream: new ReadableStream<LanguageModelV3StreamPart>({
                    start(c) {
                        for (const p of parts) c.enqueue(p);
                        c.close();
                    },
                }),
            };
        },
    };
}

describe('acpSummaryLanguageModelV3', () => {
    it('makes each summary call in a session of its own, never the thread’s, and stops it after', async () => {
        const built: string[] = [];
        const originalThreads: string[] = [];
        const stopped: string[] = [];
        const model = acpSummaryLanguageModelV3(
            { provider: 'acp', modelId: 'opus', threadId: 'th1' },
            async (key, requestThreadId) => {
                built.push(key);
                originalThreads.push(requestThreadId);
                return agentModel(`summary ${built.length}`);
            },
            async key => {
                stopped.push(key);
            }
        );
        expect(built).toEqual([]);

        const first = await streamText({ model, prompt: 'summarise' }).text;
        const second = await streamText({ model, prompt: 'summarise again' }).text;

        expect(first).toBe('summary 1');
        expect(second).toBe('summary 2');
        expect(built).toHaveLength(2);
        expect(built[0]).not.toBe('th1');
        expect(built[0].startsWith('th1')).toBe(true);
        expect(built[1]).not.toBe(built[0]);
        expect(originalThreads).toEqual(['th1', 'th1']);
        expect(stopped).toEqual(built);
    });

    it('stops the session when the agent fails to answer', async () => {
        const stopped: string[] = [];
        const model = acpSummaryLanguageModelV3(
            { provider: 'acp', modelId: 'opus', threadId: 'th2' },
            async () => agentModel('', new Error('agent down')),
            async key => {
                stopped.push(key);
            }
        );
        await expect(model.doStream({ prompt: [] } as never)).rejects.toThrow('agent down');
        expect(stopped).toHaveLength(1);
    });

    it('stops the session when the reader gives up', async () => {
        const stopped: string[] = [];
        const model = acpSummaryLanguageModelV3(
            { provider: 'acp', modelId: 'opus', threadId: 'th3' },
            async () => agentModel('x'),
            async key => {
                stopped.push(key);
            }
        );
        const { stream } = await model.doStream({ prompt: [] } as never);
        await stream.cancel();
        expect(stopped).toHaveLength(1);
    });
});
