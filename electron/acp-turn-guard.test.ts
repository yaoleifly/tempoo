/**
 * Stop must reach the agent (Discord: jplay0647). acp-ai-provider ignores the
 * abort signal and its stream cancel is a no-op under persistSession, so a
 * stopped codex turn kept running for ~30 minutes. The guard sends
 * session/cancel on abort and reports an agent that ignores it.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MockLanguageModelV3, convertArrayToReadableStream } from 'ai/test';
import { streamText } from 'ai';
import { REPLY_END_GRACE_MS, cancelAcpPrompt, guardAcpModel, hasInflightAcpPrompt, noteAcpSessionUpdate, softCancelAcpPrompt } from './acp-turn-guard';
import { acpSpentUsage } from './acp-usage';

function deferred<T = unknown>() {
    let resolve!: (v: T) => void;
    let reject!: (e: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
        resolve = res;
        reject = rej;
    });
    return { promise, resolve, reject };
}

/** Mimics ACPLanguageModel: lazy connectClient, doStream that calls connection.prompt synchronously. */
function fakeModel() {
    const prompts: Array<ReturnType<typeof deferred>> = [];
    const returned: Array<Promise<unknown>> = [];
    const cancel = vi.fn(async (_params: { sessionId: string }) => {});
    const makeConnection = () => ({
        prompt: vi.fn((_params: { sessionId?: string | null }) => {
            const d = deferred();
            prompts.push(d);
            return d.promise;
        }),
        cancel,
    });
    const model = {
        connection: null as ReturnType<typeof makeConnection> | null,
        sessionId: null as string | null,
        connects: 0,
        async connectClient() {
            if (this.connection) return;
            this.connects++;
            this.connection = makeConnection();
            this.sessionId = `s${this.connects}`;
        },
        async doStream(_options: { abortSignal?: AbortSignal }) {
            await this.connectClient();
            const connection = this.connection!;
            const promptPromise = connection.prompt({ sessionId: this.sessionId });
            promptPromise.catch(() => {});
            returned.push(promptPromise);
            return { stream: 'stream' };
        },
        forceCleanup() {
            this.connection = null;
            this.sessionId = null;
        },
    };
    return { model, prompts, cancel, returned };
}

afterEach(() => {
    vi.useRealTimers();
});

describe('guardAcpModel', () => {
    it('sends session/cancel for the in-flight prompt when the turn is aborted', async () => {
        const { model, cancel } = fakeModel();
        guardAcpModel(model, {});
        const ac = new AbortController();
        await model.doStream({ abortSignal: ac.signal });
        expect(hasInflightAcpPrompt(model)).toBe(true);
        ac.abort();
        expect(cancel).toHaveBeenCalledWith({ sessionId: 's1' });
    });

    it('reports prompt start and settle (the idle clock)', async () => {
        const { model, prompts } = fakeModel();
        const onPromptStart = vi.fn();
        const onPromptSettled = vi.fn();
        guardAcpModel(model, { onPromptStart, onPromptSettled });
        await model.doStream({});
        expect(onPromptStart).toHaveBeenCalledOnce();
        expect(onPromptSettled).not.toHaveBeenCalled();
        prompts[0].resolve({ stopReason: 'end_turn' });
        await Promise.resolve();
        await Promise.resolve();
        expect(onPromptSettled).toHaveBeenCalledOnce();
        expect(hasInflightAcpPrompt(model)).toBe(false);
    });

    it('settles on a rejected prompt too', async () => {
        const { model, prompts } = fakeModel();
        const onPromptSettled = vi.fn();
        guardAcpModel(model, { onPromptSettled });
        await model.doStream({});
        prompts[0].reject(new Error('agent died'));
        await new Promise(r => setTimeout(r, 0));
        expect(onPromptSettled).toHaveBeenCalledOnce();
    });

    it('calls onCancelIgnored when the agent keeps the cancelled prompt open past the grace', async () => {
        vi.useFakeTimers();
        const { model } = fakeModel();
        const onCancelIgnored = vi.fn();
        guardAcpModel(model, { onCancelIgnored }, { cancelGraceMs: 5000 });
        const ac = new AbortController();
        await model.doStream({ abortSignal: ac.signal });
        ac.abort();
        vi.advanceTimersByTime(4999);
        expect(onCancelIgnored).not.toHaveBeenCalled();
        vi.advanceTimersByTime(1);
        expect(onCancelIgnored).toHaveBeenCalledOnce();
    });

    it('does not kill an agent that honoured session/cancel', async () => {
        vi.useFakeTimers();
        const { model, prompts } = fakeModel();
        const onCancelIgnored = vi.fn();
        guardAcpModel(model, { onCancelIgnored }, { cancelGraceMs: 5000 });
        const ac = new AbortController();
        await model.doStream({ abortSignal: ac.signal });
        ac.abort();
        prompts[0].resolve({ stopReason: 'cancelled' });
        await vi.advanceTimersByTimeAsync(10_000);
        expect(onCancelIgnored).not.toHaveBeenCalled();
    });

    it('an abort after the turn ended does nothing — it must not cancel a later turn', async () => {
        const { model, prompts, cancel } = fakeModel();
        guardAcpModel(model, {});
        const first = new AbortController();
        await model.doStream({ abortSignal: first.signal });
        prompts[0].resolve({ stopReason: 'end_turn' });
        await new Promise(r => setTimeout(r, 0));
        await model.doStream({ abortSignal: new AbortController().signal });
        first.abort();
        expect(cancel).not.toHaveBeenCalled();
        expect(hasInflightAcpPrompt(model)).toBe(true);
    });

    it('a signal already aborted when the prompt goes out still cancels it', async () => {
        const { model, cancel } = fakeModel();
        guardAcpModel(model, {});
        const ac = new AbortController();
        ac.abort();
        await model.doStream({ abortSignal: ac.signal });
        await Promise.resolve();
        expect(cancel).toHaveBeenCalledWith({ sessionId: 's1' });
    });

    it('re-patches the new connection after forceCleanup reconnects', async () => {
        const { model, cancel } = fakeModel();
        guardAcpModel(model, {});
        await model.doStream({});
        model.forceCleanup();
        const ac = new AbortController();
        await model.doStream({ abortSignal: ac.signal });
        ac.abort();
        expect(cancel).toHaveBeenCalledWith({ sessionId: 's2' });
    });

    it('wraps a model once', async () => {
        const { model } = fakeModel();
        const onPromptStart = vi.fn();
        expect(guardAcpModel(model, {})).toBe(true);
        expect(guardAcpModel(model, { onPromptStart })).toBe(true);
        await model.doStream({});
        expect(onPromptStart).toHaveBeenCalledOnce();
    });

    it('tells the owner on Stop, after session/cancel, so the running command is killed too', async () => {
        const { model, cancel } = fakeModel();
        const order: string[] = [];
        cancel.mockImplementation(async () => {
            order.push('cancel');
        });
        const onCancel = vi.fn(() => order.push('onCancel'));
        guardAcpModel(model, { onCancel });
        const ac = new AbortController();
        await model.doStream({ abortSignal: ac.signal });
        ac.abort();
        expect(onCancel).toHaveBeenCalledOnce();
        expect(order).toEqual(['cancel', 'onCancel']);
    });

    it('a throwing onCancel does not undo the cancel', async () => {
        vi.useFakeTimers();
        const { model } = fakeModel();
        const onCancelIgnored = vi.fn();
        guardAcpModel(
            model,
            {
                onCancel: () => {
                    throw new Error('ps failed');
                },
                onCancelIgnored,
            },
            { cancelGraceMs: 1000 }
        );
        const ac = new AbortController();
        await model.doStream({ abortSignal: ac.signal });
        expect(() => ac.abort()).not.toThrow();
        vi.advanceTimersByTime(1000);
        expect(onCancelIgnored).toHaveBeenCalledOnce();
    });

    it('no onCancel without a prompt in flight', async () => {
        const { model } = fakeModel();
        const onCancel = vi.fn();
        guardAcpModel(model, { onCancel });
        cancelAcpPrompt(model);
        expect(onCancel).not.toHaveBeenCalled();
    });

    it('cancelAcpPrompt is false with nothing in flight, and ignores non-models', () => {
        const { model } = fakeModel();
        guardAcpModel(model, {});
        expect(cancelAcpPrompt(model)).toBe(false);
        expect(cancelAcpPrompt(null)).toBe(false);
        expect(guardAcpModel({}, {})).toBe(false);
    });
});

describe('softCancelAcpPrompt', () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it('sends session/cancel once without firing onCancel or arming onCancelIgnored', async () => {
        const { model, prompts, cancel } = fakeModel();
        const onCancel = vi.fn();
        const onCancelIgnored = vi.fn();
        guardAcpModel(model, { onCancel, onCancelIgnored }, { cancelGraceMs: 500 });

        expect(softCancelAcpPrompt(model)).toBe(false);
        await model.doStream({});
        expect(softCancelAcpPrompt(model)).toBe(true);
        // Duplicate soft-cancel on the same inflight prompt is a no-op.
        expect(softCancelAcpPrompt(model)).toBe(false);
        expect(cancel).toHaveBeenCalledTimes(1);
        expect(cancel).toHaveBeenCalledWith({ sessionId: 's1' });

        vi.advanceTimersByTime(1000);
        expect(onCancel).not.toHaveBeenCalled();
        expect(onCancelIgnored).not.toHaveBeenCalled();
        prompts[0].resolve({ stopReason: 'cancelled' });
    });
});

/** A model whose stream ends the way acp-ai-provider's does: a finish with every count undefined, after prompt() resolves. */
function streamingModel(response: unknown) {
    const emptyUsage = {
        inputTokens: { total: undefined, noCache: undefined, cacheRead: undefined, cacheWrite: undefined },
        outputTokens: { total: undefined, text: undefined, reasoning: undefined },
    };
    const model = {
        connection: null as { prompt: (p: unknown) => Promise<unknown> } | null,
        async connectClient() {
            this.connection ??= { prompt: async () => response };
        },
        async doStream(_options: { abortSignal?: AbortSignal }) {
            await this.connectClient();
            const connection = this.connection!;
            const stream = new ReadableStream({
                start: async controller => {
                    controller.enqueue({ type: 'stream-start', warnings: [] });
                    const r = (await connection.prompt({ sessionId: 's' })) as { stopReason?: string };
                    controller.enqueue({ type: 'text-delta', id: 't', delta: 'hi' });
                    controller.enqueue({ type: 'finish', finishReason: { unified: r?.stopReason === 'end_turn' ? 'stop' : 'other' }, usage: emptyUsage });
                    controller.close();
                },
            });
            return { stream };
        },
    };
    return model;
}

async function finishOf(model: { doStream: (o: object) => Promise<unknown> }) {
    const { stream } = (await model.doStream({})) as { stream: ReadableStream<{ type: string; usage?: unknown }> };
    const parts: Array<{ type: string; usage?: unknown }> = [];
    const reader = stream.getReader();
    for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        parts.push(value);
    }
    return parts.find(p => p.type === 'finish');
}

describe('ACP turn usage (Discord: Xmegz — Claude Code at 0 tokens)', () => {
    it('fills the finish with the usage of the agent’s PromptResponse (claude-agent-acp: caches outside inputTokens)', async () => {
        const model = streamingModel({
            stopReason: 'end_turn',
            usage: { inputTokens: 12, outputTokens: 340, cachedReadTokens: 20_000, cachedWriteTokens: 1_500, totalTokens: 21_852 },
        });
        guardAcpModel(model, {});
        const finish = await finishOf(model);
        expect(finish?.usage).toEqual({
            inputTokens: { total: 21_512, noCache: 12, cacheRead: 20_000, cacheWrite: 1_500 },
            outputTokens: { total: 340, text: undefined, reasoning: undefined },
        });
    });

    it('an agent whose inputTokens already holds the cache is not counted twice', async () => {
        const model = streamingModel({
            stopReason: 'end_turn',
            usage: { inputTokens: 1_000, outputTokens: 50, cachedReadTokens: 800, totalTokens: 1_050, thoughtTokens: 20 },
        });
        guardAcpModel(model, {});
        const finish = await finishOf(model);
        expect(finish?.usage).toEqual({
            inputTokens: { total: 1_000, noCache: 200, cacheRead: 800, cacheWrite: 0 },
            outputTokens: { total: 50, text: 30, reasoning: 20 },
        });
    });

    it('leaves the finish alone when the agent reports no usage', async () => {
        const model = streamingModel({ stopReason: 'end_turn' });
        guardAcpModel(model, {});
        const finish = await finishOf(model);
        expect((finish?.usage as { inputTokens: { total?: number } }).inputTokens.total).toBeUndefined();
    });

    it('each turn gets its own usage', async () => {
        let n = 0;
        const model = streamingModel(null);
        model.connection = { prompt: async () => ({ stopReason: 'end_turn', usage: { inputTokens: ++n, outputTokens: n, totalTokens: 2 * n } }) };
        guardAcpModel(model, {});
        expect((await finishOf(model))?.usage).toMatchObject({ inputTokens: { total: 1 }, outputTokens: { total: 1 } });
        expect((await finishOf(model))?.usage).toMatchObject({ inputTokens: { total: 2 }, outputTokens: { total: 2 } });
    });
});

describe('ACP turn usage is the context the agent holds (Discord: tangcuyu — agy at 199%)', () => {
    /** agy: usage_updates during the prompt, then a PromptResponse summing every request of the turn. */
    function agyModel(updates: Array<{ sessionId: string; used: number }>, usage: Record<string, number>) {
        const model = streamingModel(null);
        model.connection = {
            prompt: async () => {
                await Promise.resolve();
                for (const u of updates)
                    noteAcpSessionUpdate(model, { sessionId: u.sessionId, update: { sessionUpdate: 'usage_update', used: u.used, size: 1_048_576 } });
                return { stopReason: 'end_turn', usage };
            },
        };
        guardAcpModel(model, {});
        return model;
    }

    it('a turn of many requests measures the latest used, not their sum', async () => {
        const model = agyModel(
            [
                { sessionId: 's', used: 150_000 },
                { sessionId: 's', used: 174_000 },
            ],
            { inputTokens: 2_086_358, outputTokens: 9_000, cachedReadTokens: 1_600_000, totalTokens: 2_095_358 }
        );
        const finish = await finishOf(model);
        const usage = finish?.usage as { inputTokens: { total: number; noCache: number; cacheRead: number }; outputTokens: { total: number } };
        expect(usage.inputTokens.total).toBe(174_000);
        expect(usage.inputTokens.cacheRead).toBe(Math.round(1_600_000 * (174_000 / 2_086_358)));
        expect(usage.inputTokens.noCache + usage.inputTokens.cacheRead).toBe(174_000);
        expect(usage.outputTokens.total).toBe(9_000);
    });

    // X: @Karmiator — a Codex turn of many tool calls was recorded at its last request's size.
    it('the turn’s real sum goes along for the usage records', async () => {
        const model = agyModel([{ sessionId: 's', used: 174_000 }], {
            inputTokens: 480_000,
            cachedReadTokens: 1_600_000,
            cachedWriteTokens: 6_358,
            outputTokens: 9_000,
            thoughtTokens: 4_000,
            totalTokens: 2_095_358,
        });
        const usage = (await finishOf(model))?.usage;
        const stream = [{ type: 'stream-start', warnings: [] }, { type: 'finish', finishReason: { unified: 'stop', raw: 'stop' }, usage }] as never[];
        const result = streamText({
            model: new MockLanguageModelV3({ doStream: async () => ({ stream: convertArrayToReadableStream(stream) }) }),
            prompt: 'x',
        });
        await result.consumeStream();
        expect((await result.totalUsage).inputTokens).toBe(174_000);
        expect(acpSpentUsage(await result.steps)).toEqual({
            inputTokens: 2_086_358,
            outputTokens: 9_000,
            cachedInputTokens: 1_600_000,
            cacheWriteInputTokens: 6_358,
            reasoningTokens: 4_000,
            totalTokens: 2_095_358,
        });
        expect(acpSpentUsage([{ usage: { inputTokens: 5, outputTokens: 1 } }, {}])).toBeUndefined();
    });

    it('a subagent session’s usage_update is not the turn’s context', async () => {
        const model = agyModel(
            [
                { sessionId: 's', used: 120_000 },
                { sessionId: 'sub-1', used: 30_000 },
            ],
            { inputTokens: 500_000, outputTokens: 2_000, totalTokens: 502_000 }
        );
        expect((await finishOf(model))?.usage).toMatchObject({ inputTokens: { total: 120_000 } });
    });

    it('a one-request turn already at its context keeps the response’s counts', async () => {
        const model = agyModel([{ sessionId: 's', used: 90_000 }], { inputTokens: 80_000, outputTokens: 500, totalTokens: 80_500 });
        expect((await finishOf(model))?.usage).toMatchObject({ inputTokens: { total: 80_000 }, outputTokens: { total: 500 } });
    });

    it('used alone, with no usage in the response, still measures the context', async () => {
        const model = agyModel([{ sessionId: 's', used: 42_000 }], {});
        expect((await finishOf(model))?.usage).toMatchObject({ inputTokens: { total: 42_000 }, outputTokens: { total: 0 } });
    });

    it('an update with no prompt in flight is dropped', async () => {
        const model = agyModel([], { inputTokens: 1_000, outputTokens: 10, totalTokens: 1_010 });
        noteAcpSessionUpdate(model, { sessionId: 's', update: { sessionUpdate: 'usage_update', used: 5 } });
        expect((await finishOf(model))?.usage).toMatchObject({ inputTokens: { total: 1_000 } });
    });
});

describe('a personal run ends at Claude Code’s reply (Discord: Kotori0629)', () => {
    const reply = { sessionId: 's1', update: { sessionUpdate: 'usage_update', used: 100, size: 200000, cost: { amount: 0.01, currency: 'USD' } } };
    const followUp = {
        sessionId: 's1',
        update: { ...reply.update, _meta: { '_claude/origin': { kind: 'task-notification' } } },
    };
    const midTurn = { sessionId: 's1', update: { sessionUpdate: 'usage_update', used: 50, size: 200000 } };

    function settledYet(p: Promise<unknown>) {
        let state: unknown = 'pending';
        p.then(
            v => (state = v),
            () => (state = 'rejected')
        );
        return () => state;
    }

    it('ends the turn once the reply is in and the agent keeps holding the prompt for its background tasks', async () => {
        vi.useFakeTimers();
        const { model, returned } = fakeModel();
        const onPromptSettled = vi.fn();
        guardAcpModel(model, { endAtReply: () => true, onPromptSettled });
        await model.doStream({});
        const state = settledYet(returned[0]);
        noteAcpSessionUpdate(model, midTurn);
        await vi.advanceTimersByTimeAsync(REPLY_END_GRACE_MS * 2);
        expect(state()).toBe('pending');
        noteAcpSessionUpdate(model, reply);
        await vi.advanceTimersByTimeAsync(REPLY_END_GRACE_MS);
        expect(state()).toEqual({ stopReason: 'end_turn' });
        expect(onPromptSettled).toHaveBeenCalledOnce();
        expect(hasInflightAcpPrompt(model)).toBe(false);
    });

    it('a turn that ends by itself at its reply keeps the agent’s response', async () => {
        vi.useFakeTimers();
        const { model, prompts, returned } = fakeModel();
        guardAcpModel(model, { endAtReply: () => true });
        await model.doStream({});
        const state = settledYet(returned[0]);
        noteAcpSessionUpdate(model, reply);
        prompts[0].resolve({ stopReason: 'max_tokens' });
        await vi.advanceTimersByTimeAsync(REPLY_END_GRACE_MS * 2);
        expect(state()).toEqual({ stopReason: 'max_tokens' });
    });

    it('a task-notification follow-up is not the reply', async () => {
        vi.useFakeTimers();
        const { model, returned } = fakeModel();
        guardAcpModel(model, { endAtReply: () => true });
        await model.doStream({});
        const state = settledYet(returned[0]);
        noteAcpSessionUpdate(model, followUp);
        await vi.advanceTimersByTimeAsync(REPLY_END_GRACE_MS * 2);
        expect(state()).toBe('pending');
    });

    it('a chat turn still waits for the agent', async () => {
        vi.useFakeTimers();
        const { model, returned } = fakeModel();
        guardAcpModel(model, { endAtReply: () => false });
        await model.doStream({});
        const state = settledYet(returned[0]);
        noteAcpSessionUpdate(model, reply);
        await vi.advanceTimersByTimeAsync(REPLY_END_GRACE_MS * 2);
        expect(state()).toBe('pending');
    });
});
