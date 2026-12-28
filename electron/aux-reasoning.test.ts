import { createOpenAI } from '@ai-sdk/openai';
import { generateText } from 'ai';
import { describe, expect, it } from 'vitest';
import { addAuxReasoning, auxGoogleThinkingConfig, buildAuxReasoningProviderOptions, isOpenAIReasoningModelId, normalizeAuxThinking, withAuxReasoning } from './aux-reasoning';
import type { ReasoningProviderContext } from './reasoning-provider-options';

function ctx(over: Partial<ReasoningProviderContext>): ReasoningProviderContext {
    return {
        providerId: 'p',
        modelId: 'm',
        providerType: null,
        pluginSdkType: null,
        customApiFormat: null,
        customOptionsKey: null,
        openCodeGoFormat: null,
        modelSupportsReasoning: true,
        ...over,
    };
}

const GPT6_LEVELS = ['low', 'medium', 'high', 'xhigh', 'max'];

describe('tool-model reasoning floor (X: @Xezn_w)', () => {
    it('knows the OpenAI reasoning ids, gpt-6-luna included', () => {
        for (const id of ['gpt-6-luna', 'gpt-5.6-luna', 'openai/gpt-6-luna', 'gpt-5-mini', 'o4-mini', 'o3']) expect(isOpenAIReasoningModelId(id)).toBe(true);
        for (const id of ['gpt-4o-mini', 'gpt-5-chat-latest', 'claude-haiku-4-5', 'gemini-2.5-flash']) expect(isOpenAIReasoningModelId(id)).toBe(false);
    });

    it('turns gpt-6-luna down to low and forces the effort past the SDK gate', () => {
        const forced = { reasoningEffort: 'low', reasoningSummary: null, forceReasoning: true, systemMessageMode: 'system' };
        // OpenAI provider, even when the catalog does not flag it as reasoning.
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-6-luna', modelSupportsReasoning: false }))).toEqual({ openai: forced });
        // The Codex plugin (openai SDK, Responses).
        expect(buildAuxReasoningProviderOptions(ctx({ providerId: 'plugin:codex', pluginSdkType: 'openai', modelId: 'gpt-6-luna', reasoningLevels: GPT6_LEVELS }))).toEqual({
            openai: forced,
        });
        // An id the SDK already knows needs no forcing.
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-5.5' }))).toEqual({ openai: { reasoningEffort: 'low', reasoningSummary: null } });
    });

    it('snaps to the lowest level the model lists', () => {
        expect(buildAuxReasoningProviderOptions(ctx({ pluginSdkType: 'openai', modelId: 'gpt-5.1-codex-mini', reasoningLevels: ['medium', 'high'] }))?.openai).toMatchObject({
            reasoningEffort: 'medium',
        });
    });

    it('leaves non-reasoning models and Anthropic alone', () => {
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-4o-mini', modelSupportsReasoning: false }))).toBeUndefined();
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'anthropic', modelId: 'claude-sonnet-4-5' }))).toBeUndefined();
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'custom', customApiFormat: 'anthropic', modelId: 'claude-opus-4-1' }))).toBeUndefined();
    });

    it('gives Gemini its least thinking', () => {
        expect(auxGoogleThinkingConfig('gemini-2.5-flash')).toEqual({ thinkingBudget: 0, includeThoughts: false });
        expect(auxGoogleThinkingConfig('gemini-2.5-flash-lite')).toEqual({ thinkingBudget: 0, includeThoughts: false });
        expect(auxGoogleThinkingConfig('gemini-2.5-pro')).toEqual({ thinkingBudget: 128, includeThoughts: false });
        expect(auxGoogleThinkingConfig('gemini-3-pro-preview')).toEqual({ thinkingLevel: 'low', includeThoughts: false });
        expect(auxGoogleThinkingConfig('gemini-2.0-flash')).toBeUndefined();
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'google', modelId: 'gemini-2.5-flash' }))).toEqual({
            google: { thinkingConfig: { thinkingBudget: 0, includeThoughts: false } },
        });
        expect(buildAuxReasoningProviderOptions(ctx({ pluginSdkType: 'google', modelId: 'claude-sonnet-4-5-thinking' }))).toBeUndefined();
    });

    it('turns DeepSeek thinking off, direct and on OpenCode Go', () => {
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'deepseek', modelId: 'deepseek-v4-pro' }))).toEqual({ deepseek: { thinking: { type: 'disabled' } } });
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'opencode-go', openCodeGoFormat: 'openai-chat', modelId: 'deepseek-v4-flash' }))).toEqual({
            'opencode-go': { thinking: { type: 'disabled' } },
        });
    });

    it('covers OpenRouter, Copilot, custom and compatible plugins', () => {
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openrouter', modelId: 'openai/gpt-6-luna' }))).toEqual({ openrouter: { reasoning: { effort: 'low', exclude: true } } });
        // Low effort would switch thinking ON for Claude on OpenRouter.
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openrouter', modelId: 'anthropic/claude-sonnet-4.5' }))).toBeUndefined();
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'copilot', modelId: 'gpt-5-mini' }))).toEqual({
            openai: { reasoningEffort: 'low', reasoningSummary: null },
            copilot: { reasoningEffort: 'low' },
        });
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'custom', customApiFormat: 'openai-chat', customOptionsKey: 'relay', modelId: 'kimi-k3' }))).toEqual({
            openai: { reasoningEffort: 'low', reasoningSummary: null },
            relay: { reasoningEffort: 'low' },
        });
        // A model with an off switch of its own does not think for a title.
        const none = { reasoningEffort: 'none', reasoningSummary: null, forceReasoning: true, systemMessageMode: 'system' };
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'custom', customApiFormat: 'openai-chat', customOptionsKey: 'relay', modelId: 'qwen3-max' }))).toEqual({
            openai: none,
            relay: { enable_thinking: false },
        });
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'deepseek-v4.1-flash' }))).toEqual({ openai: none });
        expect(buildAuxReasoningProviderOptions(ctx({ providerId: 'plugin:cursor', pluginSdkType: 'openai-compatible', modelId: 'gpt-5' }))).toEqual({
            'plugin-plugin:cursor': { reasoningEffort: 'low' },
        });
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'opencode-go', openCodeGoFormat: 'openai-responses', modelId: 'gpt-6-luna' }))?.openai).toMatchObject({
            reasoningEffort: 'low',
            forceReasoning: true,
        });
    });

    it("keeps a caller's own reasoning choice and merges under other keys", () => {
        const aux = { openai: { reasoningEffort: 'low', forceReasoning: true } };
        const own = { providerOptions: { openai: { reasoningEffort: 'high' } } };
        expect(addAuxReasoning(own, aux)).toBe(own);
        expect(addAuxReasoning({ providerOptions: { openai: { store: false } } }, aux)).toEqual({
            providerOptions: { openai: { reasoningEffort: 'low', forceReasoning: true, store: false } },
        });
        expect(addAuxReasoning({}, undefined)).toEqual({});
    });

    it('sends reasoning.effort low for gpt-6-luna on the wire, with no summary', async () => {
        let body: Record<string, unknown> | undefined;
        const openai = createOpenAI({
            apiKey: 'test',
            fetch: (async (_url: string, init: RequestInit) => {
                body = JSON.parse(String(init.body));
                return new Response(JSON.stringify({ error: { message: 'stop here' } }), { status: 400, headers: { 'content-type': 'application/json' } });
            }) as typeof fetch,
        });
        const aux = buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-6-luna' }));
        await generateText({ model: withAuxReasoning(openai.responses('gpt-6-luna'), aux), prompt: 'hi', maxRetries: 0 }).catch(() => undefined);
        expect(body?.reasoning).toEqual({ effort: 'low' });

        // Without the floor the SDK sends no effort at all (the provider default, medium).
        body = undefined;
        await generateText({ model: openai.responses('gpt-6-luna'), prompt: 'hi', maxRetries: 0 }).catch(() => undefined);
        expect((body as Record<string, unknown> | undefined)?.reasoning).toBeUndefined();
    });
});

describe('settings.toolModel.thinking (Discord: tangcuyu)', () => {
    it('reads anything unknown as least', () => {
        expect(normalizeAuxThinking(undefined)).toBe('least');
        expect(normalizeAuxThinking('max')).toBe('least');
        expect(normalizeAuxThinking('high')).toBe('high');
        expect(normalizeAuxThinking('model')).toBe('model');
    });

    it('sends the chosen effort, snapped to what the model lists', () => {
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-5.5' }), 'high')).toEqual({ openai: { reasoningEffort: 'high', reasoningSummary: null } });
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-5.5', reasoningLevels: ['low', 'high'] }), 'medium')?.openai).toMatchObject({ reasoningEffort: 'high' });
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openrouter', modelId: 'openai/gpt-6-luna' }), 'medium')).toEqual({ openrouter: { reasoning: { effort: 'medium', exclude: true } } });
    });

    it('leaves on/off providers at their default above least, and everything at model', () => {
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'deepseek', modelId: 'deepseek-v4-pro' }), 'medium')).toBeUndefined();
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'google', modelId: 'gemini-2.5-flash' }), 'high')).toBeUndefined();
        expect(buildAuxReasoningProviderOptions(ctx({ providerType: 'openai', modelId: 'gpt-6-luna' }), 'model')).toBeUndefined();
    });
});
