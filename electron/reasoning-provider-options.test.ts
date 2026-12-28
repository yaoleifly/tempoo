import { createGoogleGenerativeAI } from '@ai-sdk/google';
import { generateText } from 'ai';
import { describe, expect, it } from 'vitest';
import {
    buildReasoningProviderOptions,
    geminiUsesThinkingLevel,
    getGoogleThinkingConfig,
    getOpenAICompatibleOptionsKey,
    wrapFetchWithGoogleThinkingLevelFallback,
    mergeProviderOptions,
    shouldSendOpenAIPromptCacheKey,
    type ReasoningProviderContext,
} from './reasoning-provider-options';

const base: ReasoningProviderContext = {
    providerId: 'p1',
    modelId: 'm1',
    providerType: null,
    pluginSdkType: null,
    customApiFormat: null,
    customOptionsKey: null,
    openCodeGoFormat: null,
    modelSupportsReasoning: true,
};

describe('buildReasoningProviderOptions', () => {
    it('sends nothing for a model without reasoning', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openai', modelSupportsReasoning: false }, 'high')).toBeUndefined();
    });

    it('maps OpenAI-style providers to reasoningEffort and omits it when off', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openai', modelId: 'o3' }, 'xhigh')).toEqual({ openai: { reasoningEffort: 'xhigh' } });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openai', modelId: 'gpt-6.3-astra' }, 'persistent')).toEqual({
            openai: { reasoningEffort: 'persistent', forceReasoning: true, systemMessageMode: 'system' },
        });
        expect(buildReasoningProviderOptions({ ...base, pluginSdkType: 'openai', modelId: 'gpt-6.3-astra' }, 'persistent')).toEqual({
            openai: { reasoningEffort: 'persistent' },
        });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic', modelId: 'claude-opus-4-7' }, 'persistent')).toEqual({
            anthropic: { thinking: { type: 'adaptive', display: 'summarized' }, effort: 'max' },
        });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'deepseek', modelId: 'deepseek-v4' }, 'persistent')).toEqual({
            deepseek: { thinking: { type: 'enabled' }, reasoningEffort: 'max' },
        });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openai' }, 'off')).toBeUndefined();
        expect(buildReasoningProviderOptions({ ...base, providerType: 'custom', customApiFormat: 'openai-chat' }, 'low')).toEqual({
            openai: { reasoningEffort: 'low' },
        });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'custom', customApiFormat: 'anthropic' }, 'low')).not.toHaveProperty('openai');
    });

    it('forces the effort through @ai-sdk/openai for non-OpenAI ids on a custom Responses provider', () => {
        const responses = { ...base, providerType: 'custom', customApiFormat: 'openai-responses' };
        expect(buildReasoningProviderOptions({ ...responses, modelId: 'workbuddy-ai/deepseek-v4.1-flash' }, 'high')).toEqual({
            openai: { reasoningEffort: 'high', forceReasoning: true, systemMessageMode: 'system' },
        });
        // Ids the SDK already treats as reasoning models keep its defaults.
        expect(buildReasoningProviderOptions({ ...responses, modelId: 'gpt-5.2' }, 'high')).toEqual({ openai: { reasoningEffort: 'high' } });
        expect(buildReasoningProviderOptions({ ...responses, modelId: 'kimi-k3' }, 'off')).toBeUndefined();
    });

    it('says Off to a model that thinks unless told not to (X: @wonderfulvvorld)', () => {
        const none = { openai: { reasoningEffort: 'none', reasoningSummary: null, forceReasoning: true, systemMessageMode: 'system' } };
        const ds = { ...base, modelId: 'deepseek-v4.1-flash' };
        expect(buildReasoningProviderOptions({ ...ds, providerType: 'openai' }, 'off')).toEqual(none);
        expect(buildReasoningProviderOptions({ ...ds, providerType: 'custom', customApiFormat: 'openai-responses', customOptionsKey: 'gw' }, 'off')).toEqual(none);
        const chat = { ...ds, providerType: 'custom', customApiFormat: 'openai-chat', customOptionsKey: 'gw' };
        expect(buildReasoningProviderOptions(chat, 'off')).toEqual({ gw: { thinking: { type: 'disabled' } } });
        expect(buildReasoningProviderOptions({ ...chat, modelId: 'gpt-5.2' }, 'off')).toBeUndefined();
        expect(buildReasoningProviderOptions({ ...ds, providerId: 'p', pluginSdkType: 'openai-compatible' }, 'off')).toEqual({
            'plugin-p': { thinking: { type: 'disabled' } },
        });
    });

    it('forces the effort for non-OpenAI ids on an OpenAI-type provider (always Responses)', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openai', modelId: 'workbuddy-ai/deepseek-v4.1-flash' }, 'low')).toEqual({
            openai: { reasoningEffort: 'low', forceReasoning: true, systemMessageMode: 'system' },
        });
    });

    it('keys a custom provider under the name @ai-sdk/openai-compatible reads', () => {
        expect(getOpenAICompatibleOptionsKey('My Proxy.v2')).toBe('My Proxy');
        expect(getOpenAICompatibleOptionsKey('  ')).toBeNull();
        expect(
            buildReasoningProviderOptions({ ...base, providerType: 'custom', customApiFormat: 'openai-chat', customOptionsKey: 'MockLLM' }, 'xhigh')
        ).toEqual({ openai: { reasoningEffort: 'xhigh' }, MockLLM: { reasoningEffort: 'xhigh' } });
    });

    it('mirrors the effort onto the copilot key', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'copilot' }, 'medium')).toEqual({
            openai: { reasoningEffort: 'medium' },
            copilot: { reasoningEffort: 'medium' },
        });
    });

    it('maps Anthropic and Google to token budgets', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic' }, 'high')).toEqual({
            anthropic: { thinking: { type: 'enabled', budgetTokens: 32768 } },
        });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic' }, 'off')).toBeUndefined();
        expect(buildReasoningProviderOptions({ ...base, providerType: 'google' }, 'low')).toEqual({
            google: { thinkingConfig: { thinkingBudget: 4096, includeThoughts: true } },
        });
    });

    it('gives a custom provider in Anthropic format the Anthropic thinking budget', () => {
        // Discord (Margma): custom + anthropic ignored the selected thinking level.
        const ctx = { ...base, providerType: 'custom', customApiFormat: 'anthropic', customOptionsKey: 'my-gateway' };
        expect(buildReasoningProviderOptions(ctx, 'low')).toEqual({ anthropic: { thinking: { type: 'enabled', budgetTokens: 4096 } } });
        expect(buildReasoningProviderOptions(ctx, 'off')).toBeUndefined();
    });

    it('sends adaptive thinking + effort to Claude 4.6+ instead of a token budget', () => {
        // Discord (Margma): gateways that turn `enabled` into `adaptive` drop budget_tokens,
        // so the selected level never reached Claude 5.x.
        const ctx = { ...base, providerType: 'custom', customApiFormat: 'anthropic', customOptionsKey: 'gw' };
        const adaptive = (effort: string) => ({ anthropic: { thinking: { type: 'adaptive', display: 'summarized' }, effort } });
        expect(buildReasoningProviderOptions({ ...ctx, modelId: 'claude-opus-5-5' }, 'low')).toEqual(adaptive('low'));
        expect(buildReasoningProviderOptions({ ...ctx, modelId: 'claude-haiku-5-5' }, 'xhigh')).toEqual(adaptive('xhigh'));
        expect(buildReasoningProviderOptions({ ...ctx, modelId: 'anthropic/claude-sonnet-5.5' }, 'ultra')).toEqual(adaptive('max'));
        expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic', modelId: 'claude-fable-5-1' }, 'max')).toEqual(adaptive('max'));
        expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic', modelId: 'claude-opus-4-7' }, 'xhigh')).toEqual(adaptive('xhigh'));
        // 4.6 has adaptive thinking but no xhigh effort.
        expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic', modelId: 'claude-sonnet-4-6' }, 'xhigh')).toEqual(adaptive('max'));
        expect(buildReasoningProviderOptions({ ...ctx, modelId: 'claude-opus-5-5' }, 'off')).toBeUndefined();
        // Older models keep the budget.
        for (const modelId of ['claude-sonnet-4-5', 'claude-haiku-4-5', 'claude-opus-4-1-20250805', 'claude-sonnet-4-20250514', 'claude-3-7-sonnet']) {
            expect(buildReasoningProviderOptions({ ...base, providerType: 'anthropic', modelId }, 'high')).toEqual({
                anthropic: { thinking: { type: 'enabled', budgetTokens: 32768 } },
            });
        }
    });

    it('only lets Google-SDK plugin Claude models think when their id says so', () => {
        const plugin = { ...base, pluginSdkType: 'google' };
        expect(buildReasoningProviderOptions({ ...plugin, modelId: 'claude-sonnet-4-5' }, 'medium')).toBeUndefined();
        expect(buildReasoningProviderOptions({ ...plugin, modelId: 'claude-sonnet-4-5-thinking' }, 'medium')).toEqual({
            google: { thinkingConfig: { thinkingBudget: 16384, includeThoughts: true } },
        });
    });

    it('explicitly disables OpenRouter reasoning when off', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openrouter' }, 'off')).toEqual({ openrouter: { reasoning: { exclude: true } } });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'openrouter' }, 'max')).toEqual({
            openrouter: { reasoning: { max_tokens: 196608 } },
        });
    });

    it('routes DeepSeek through its own options object', () => {
        expect(buildReasoningProviderOptions({ ...base, providerType: 'deepseek' }, 'off')).toEqual({ deepseek: { thinking: { type: 'disabled' } } });
        expect(buildReasoningProviderOptions({ ...base, providerType: 'deepseek' }, 'high')).toEqual({
            deepseek: { thinking: { type: 'enabled' }, reasoningEffort: 'high' },
        });
    });

    it('uses the plugin-scoped key for openai-compatible plugins', () => {
        expect(buildReasoningProviderOptions({ ...base, providerId: 'plugin:cursor-auth', pluginSdkType: 'openai-compatible' }, 'high')).toEqual({
            'plugin-plugin:cursor-auth': { reasoningEffort: 'high' },
        });
        expect(buildReasoningProviderOptions({ ...base, providerId: 'plugin:cursor-auth', pluginSdkType: 'openai-compatible' }, 'off')).toBeUndefined();
    });

    it('follows OpenCode Go per-model transport', () => {
        const go = { ...base, providerType: 'opencode-go' };
        expect(buildReasoningProviderOptions({ ...go, openCodeGoFormat: 'openai-responses' }, 'low')).toEqual({ openai: { reasoningEffort: 'low' } });
        expect(buildReasoningProviderOptions({ ...go, openCodeGoFormat: 'openai-chat' }, 'low')).toEqual({ 'opencode-go': { reasoningEffort: 'low' } });
        expect(buildReasoningProviderOptions({ ...go, openCodeGoFormat: 'anthropic' }, 'low')).toEqual({
            anthropic: { thinking: { type: 'enabled', budgetTokens: 4096 } },
        });
    });

    it('sends DeepSeek thinking on OpenCode Go, so Off turns it off (Discord: Bmj0yp)', () => {
        const ds = { ...base, providerType: 'opencode-go', openCodeGoFormat: 'openai-chat', modelId: 'deepseek-v4.1-flash' };
        expect(buildReasoningProviderOptions(ds, 'off')).toEqual({ 'opencode-go': { thinking: { type: 'disabled' } } });
        expect(buildReasoningProviderOptions(ds, 'medium')).toEqual({ 'opencode-go': { thinking: { type: 'enabled' }, reasoningEffort: 'high' } });
        expect(buildReasoningProviderOptions(ds, 'max')).toEqual({ 'opencode-go': { thinking: { type: 'enabled' }, reasoningEffort: 'max' } });
    });
});

describe('mergeProviderOptions', () => {
    it('merges per-provider objects instead of replacing them', () => {
        expect(mergeProviderOptions({ openai: { store: false, include: ['reasoning.encrypted_content'] } }, { openai: { reasoningEffort: 'high' } })).toEqual({
            openai: { store: false, include: ['reasoning.encrypted_content'], reasoningEffort: 'high' },
        });
        expect(mergeProviderOptions(undefined, { openai: { reasoningEffort: 'high' } })).toEqual({ openai: { reasoningEffort: 'high' } });
        expect(mergeProviderOptions({ openai: { store: false } }, undefined)).toEqual({ openai: { store: false } });
    });
});

describe('Gemini thinkingConfig', () => {
    it('uses thinkingLevel for Gemini 3+ and thinkingBudget for 2.x / unknown ids', () => {
        for (const id of ['gemini-3-pro-preview', 'gemini-3-flash', 'gemini-3.1-pro-preview', 'gemini-4-argon', 'models/gemini-4-pro', 'google/gemini-3-flash', 'gemini-10-x']) {
            expect(geminiUsesThinkingLevel(id), id).toBe(true);
        }
        for (const id of ['gemini-2.5-pro', 'gemini-2.5-flash-lite', 'gemini-2.0-flash-thinking-exp', 'gemini-exp-1206', 'claude-sonnet-4-5-thinking', 'm1']) {
            expect(geminiUsesThinkingLevel(id), id).toBe(false);
        }
    });

    it('maps Alma levels onto Google thinkingLevel values', () => {
        const level = (id: string, effort: string) => getGoogleThinkingConfig(id, effort).thinkingLevel;
        expect(level('gemini-4-argon', 'low')).toBe('low');
        expect(level('gemini-4-argon', 'medium')).toBe('medium');
        for (const effort of ['high', 'xhigh', 'max', 'ultra']) expect(level('gemini-4-argon', effort)).toBe('high');
        // Gemini 3.0 Pro only accepts low/high.
        expect(level('gemini-3-pro-preview', 'medium')).toBe('high');
        expect(level('gemini-3.1-pro-preview', 'medium')).toBe('medium');
        expect(level('gemini-3-flash-preview', 'medium')).toBe('medium');
        expect(getGoogleThinkingConfig('gemini-4-argon', 'xhigh')).toEqual({ thinkingLevel: 'high', includeThoughts: true });
        expect(getGoogleThinkingConfig('gemini-2.5-pro', 'xhigh')).toEqual({ thinkingBudget: 131072, includeThoughts: true });
    });

    it('OpenCode Go Gemini 4 (Discord) sends thinkingLevel, never thinkingBudget', () => {
        for (const effort of ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'] as const) {
            const opts = buildReasoningProviderOptions({ ...base, providerType: 'opencode-go', openCodeGoFormat: 'google', modelId: 'gemini-4-argon' }, effort);
            expect(opts?.google?.thinkingConfig).toHaveProperty('thinkingLevel');
            expect(opts?.google?.thinkingConfig).not.toHaveProperty('thinkingBudget');
        }
        expect(buildReasoningProviderOptions({ ...base, providerType: 'google', modelId: 'gemini-3-flash' }, 'low')).toEqual({
            google: { thinkingConfig: { thinkingLevel: 'low', includeThoughts: true } },
        });
    });
});

function okGeminiResponse(): Response {
    return new Response(
        JSON.stringify({
            candidates: [{ content: { role: 'model', parts: [{ text: 'ok' }] }, finishReason: 'STOP', index: 0 }],
            usageMetadata: { promptTokenCount: 1, candidatesTokenCount: 1, totalTokenCount: 2 },
        }),
        { status: 200, headers: { 'content-type': 'application/json' } }
    );
}

const budgetRejected = () =>
    new Response(
        JSON.stringify({ error: { code: 400, message: 'Thinking budget is not supported for this model. Use thinking level instead.', status: 'INVALID_ARGUMENT' } }),
        { status: 400, headers: { 'content-type': 'application/json' } }
    );

describe('wrapFetchWithGoogleThinkingLevelFallback', () => {
    it('puts thinkingLevel on the wire through @ai-sdk/google', async () => {
        const bodies: any[] = [];
        const fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
            bodies.push(JSON.parse(String(init?.body)));
            return okGeminiResponse();
        }) as typeof globalThis.fetch;
        const google = createGoogleGenerativeAI({ apiKey: 'k', baseURL: 'https://example.test/v1beta', fetch });
        await generateText({
            model: google('gemini-4-argon'),
            prompt: 'hi',
            providerOptions: { google: { thinkingConfig: getGoogleThinkingConfig('gemini-4-argon', 'high') } },
        });
        expect(bodies[0].generationConfig.thinkingConfig).toEqual({ thinkingLevel: 'high', includeThoughts: true });
    });

    it('retries once with thinkingLevel when upstream rejects thinkingBudget', async () => {
        const bodies: any[] = [];
        const fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
            const body = JSON.parse(String(init?.body));
            bodies.push(body);
            return 'thinkingBudget' in (body.generationConfig?.thinkingConfig ?? {}) ? budgetRejected() : okGeminiResponse();
        }) as typeof globalThis.fetch;
        const google = createGoogleGenerativeAI({ apiKey: 'k', baseURL: 'https://example.test/v1beta', fetch: wrapFetchWithGoogleThinkingLevelFallback(fetch) });
        const result = await generateText({
            model: google('some-renamed-gemini'),
            prompt: 'hi',
            maxRetries: 0,
            providerOptions: { google: { thinkingConfig: { thinkingBudget: 16384, includeThoughts: true } } },
        });
        expect(result.text).toBe('ok');
        expect(bodies).toHaveLength(2);
        expect(bodies[1].generationConfig.thinkingConfig).toEqual({ thinkingLevel: 'medium', includeThoughts: true });
    });

    it('passes other 400s through untouched and retries a budget rejection only once', async () => {
        let calls = 0;
        const other400 = (async () => {
            calls++;
            return new Response('{"error":{"message":"bad"}}', { status: 400 });
        }) as typeof globalThis.fetch;
        const res = await wrapFetchWithGoogleThinkingLevelFallback(other400)('https://x', {
            method: 'POST',
            body: JSON.stringify({ generationConfig: { thinkingConfig: { thinkingBudget: 4096 } } }),
        });
        expect(res.status).toBe(400);
        expect(await res.text()).toContain('bad');
        expect(calls).toBe(1);

        calls = 0;
        const rejecting = (async () => {
            calls++;
            return budgetRejected();
        }) as typeof globalThis.fetch;
        const res2 = await wrapFetchWithGoogleThinkingLevelFallback(rejecting)('https://x', {
            method: 'POST',
            body: JSON.stringify({ generationConfig: { thinkingConfig: { thinkingBudget: 4096 } } }),
        });
        expect(res2.status).toBe(400);
        expect(calls).toBe(2);
    });
});

describe('shouldSendOpenAIPromptCacheKey', () => {
    const ctx = (providerType: string | null, customApiFormat: string | null = null, pluginSdkType: string | null = null) => ({
        providerType,
        customApiFormat,
        pluginSdkType,
    });

    it('sends the key on every Responses transport, relays included', () => {
        // An OpenAI provider pointed at a relay base URL is still Responses:
        // without the key the relay spreads a thread over upstream accounts.
        expect(shouldSendOpenAIPromptCacheKey(ctx('openai'))).toBe(true);
        expect(shouldSendOpenAIPromptCacheKey(ctx('custom', 'openai-responses'))).toBe(true);
        expect(shouldSendOpenAIPromptCacheKey(ctx(null, null, 'openai'))).toBe(true);
    });

    it('keeps it off Chat-format compatible APIs that reject unknown fields', () => {
        expect(shouldSendOpenAIPromptCacheKey(ctx('custom', 'openai-chat'))).toBe(false);
        expect(shouldSendOpenAIPromptCacheKey(ctx('volcengine'))).toBe(false);
        expect(shouldSendOpenAIPromptCacheKey(ctx(null, null, 'openai-compatible'))).toBe(false);
    });
});
