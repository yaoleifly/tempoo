import type { LanguageModelV3, LanguageModelV3StreamPart } from '@ai-sdk/provider';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { acpSummaryLanguageModelV3 } from './acp-summary-model';

const info = { provider: 'acp', modelId: 'test-model', threadId: 'conversation' };
const tick = () => new Promise(resolve => setImmediate(resolve));
const pending = Symbol('pending');
const outcome = <T>(promise: PromiseLike<T>) =>
    Promise.race([
        Promise.resolve(promise).then(
            () => 'resolved',
            error => error
        ),
        tick().then(() => pending),
    ]);

function hangingAgent(onOptions?: (options: unknown) => void): LanguageModelV3 {
    return {
        specificationVersion: 'v3',
        provider: 'acp',
        modelId: 'test-model',
        supportedUrls: {},
        doGenerate: async () => new Promise(() => {}),
        doStream: async options => {
            onOptions?.(options);
            return { stream: new ReadableStream<LanguageModelV3StreamPart>() };
        },
    };
}

afterEach(() => vi.useRealTimers());

describe('ACP summary cancellation', () => {
    it('ends an already opened summary when the parent chat stops', async () => {
        const parent = new AbortController();
        const dispose = vi.fn(async () => {});
        const model = acpSummaryLanguageModelV3(info, async () => hangingAgent(), dispose, { abortSignal: parent.signal });
        const { stream } = await model.doStream({ prompt: [] } as never);
        const read = stream.getReader().read();
        parent.abort(new Error('chat stopped'));
        expect(await outcome(read)).toMatchObject({ message: 'chat stopped' });
        expect(dispose).toHaveBeenCalledOnce();
    });

    it('ends a summary that never returns its stream', async () => {
        const parent = new AbortController();
        const dispose = vi.fn(async () => {});
        const agent = hangingAgent();
        agent.doStream = async () => new Promise(() => {});
        const model = acpSummaryLanguageModelV3(info, async () => agent, dispose, { abortSignal: parent.signal });
        const request = model.doStream({ prompt: [] } as never);
        await tick();
        parent.abort(new Error('chat stopped during initialization'));
        expect(await outcome(request)).toMatchObject({ message: 'chat stopped during initialization' });
        expect(dispose).toHaveBeenCalledOnce();
    });

    it('enforces a real deadline when the ACP adapter ignores timeout headers', async () => {
        vi.useFakeTimers();
        const dispose = vi.fn(async () => {});
        const model = acpSummaryLanguageModelV3(info, async () => hangingAgent(), dispose, { timeoutMs: 25 });
        const { stream } = await model.doStream({ prompt: [] } as never);
        const read = stream
            .getReader()
            .read()
            .catch(error => error);
        await vi.advanceTimersByTimeAsync(25);
        expect(await Promise.race([read, Promise.resolve(pending)])).toMatchObject({ name: 'TimeoutError' });
        expect(dispose).toHaveBeenCalledOnce();
    });

    it('does not start a summary after the caller was already stopped', async () => {
        const parent = new AbortController();
        parent.abort(new Error('already stopped'));
        const build = vi.fn(async () => hangingAgent());
        const model = acpSummaryLanguageModelV3(
            info,
            build,
            vi.fn(async () => {}),
            { abortSignal: parent.signal }
        );
        expect(await outcome(model.doStream({ prompt: [] } as never))).toMatchObject({ message: 'already stopped' });
        expect(build).not.toHaveBeenCalled();
    });

    it('cleans up a late model build instead of starting another prompt', async () => {
        const parent = new AbortController();
        let release!: (model: LanguageModelV3) => void;
        const agent = hangingAgent();
        const send = vi.spyOn(agent, 'doStream');
        const dispose = vi.fn(async () => {});
        const model = acpSummaryLanguageModelV3(
            info,
            async () =>
                new Promise(resolve => {
                    release = resolve;
                }),
            dispose,
            { abortSignal: parent.signal }
        );
        const request = model.doStream({ prompt: [] } as never);
        await tick();
        parent.abort(new Error('stopped while building'));
        expect(await outcome(request)).toMatchObject({ message: 'stopped while building' });
        release(agent);
        await tick();
        expect(send).not.toHaveBeenCalled();
        expect(dispose).toHaveBeenCalled();
    });
});
