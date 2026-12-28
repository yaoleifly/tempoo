/**
 * Tool-model calls the reply waits on (tool and skill picks, the memory query
 * rewrite) and the short ones around a send (title, slug, branch name) gain
 * nothing from reasoning but pay for it in latency: a reasoning model left at
 * its provider default (OpenAI and Codex think at medium) blew the 2 s head
 * start and the 1.5 s rewrite budget on every send, so its picks were thrown
 * away after costing quota (X: @Xezn_w, gpt-6-luna as the tool model).
 *
 * This maps a model to the least thinking its provider can be asked for, and
 * adds it to a call's providerOptions without overriding a caller's own
 * reasoning choice. Anthropic models (no thinking unless asked) and providers
 * with no reasoning control get nothing.
 */

import type { JSONObject } from '@ai-sdk/provider';
import { wrapLanguageModel } from 'ai';
import { snapReasoningLevel } from '../shared/lib/reasoningLevelSnap';
import { buildDeepSeekProviderOptions, isOpenCodeGoDeepSeek } from './deepseek-language-model';
import { getForcedResponsesReasoningOptions, parseGeminiVersion, thinkingOffResponses, type ReasoningProviderContext } from './reasoning-provider-options';
import { thinkingOffFields } from './thinking-off';
import { inferReasoningLevels } from './reasoning-levels';

/** o1/o3/o4-mini/gpt-5* (not gpt-5-chat), and gpt-5.6+/gpt-6+ whatever the catalog says. */
export function isOpenAIReasoningModelId(modelId: string): boolean {
    const id = modelId.trim().toLowerCase().replace(/^.*\//, '');
    if (/^(o1|o3|o4-mini)/.test(id)) return true;
    if (id.startsWith('gpt-5') && !id.startsWith('gpt-5-chat')) return true;
    return inferReasoningLevels(id) !== undefined;
}

/** The lowest OpenAI-style effort the model lists; `low` when it lists none. */
export function auxOpenAIEffort(levels: string[] | undefined): string {
    return snapReasoningLevel('low', levels ?? []);
}

/**
 * Gemini's least thinking: 3+ takes `thinkingLevel` (low is the floor every
 * 3.x model accepts), 2.5 Flash / Flash-Lite turn it off with a zero budget,
 * 2.5 Pro cannot turn it off and floors at 128. Older ids don't think.
 */
export function auxGoogleThinkingConfig(modelId: string): JSONObject | undefined {
    const v = parseGeminiVersion(modelId);
    if (!v) return undefined;
    if (v.major >= 3) return { thinkingLevel: 'low', includeThoughts: false };
    if (v.major === 2 && v.minor === 5) return { thinkingBudget: v.variant === 'pro' ? 128 : 0, includeThoughts: false };
    return undefined;
}

/**
 * `openai` options at `effort`. A null summary keeps the SDK from asking for a
 * `detailed` one it adds by default whenever an effort is set.
 */
function auxOpenAIOptions(modelId: string, effort: string, responses: boolean): JSONObject {
    return { reasoningEffort: effort, reasoningSummary: null, ...(responses ? getForcedResponsesReasoningOptions(modelId) : {}) };
}

/**
 * settings.toolModel.thinking, how much a tool-model call may think: `least`
 * (the default) the minimum the provider can be asked for, `medium` / `high`
 * that effort where the provider takes one, `model` the model's own default.
 * A provider that only turns thinking on or off (Gemini 2.5, DeepSeek) keeps
 * it off at `least` only (Discord: tangcuyu), and so does a model with an off
 * switch (thinking-off.ts) behind a gateway.
 */
export type AuxThinking = 'least' | 'medium' | 'high' | 'model';

export function normalizeAuxThinking(value: unknown): AuxThinking {
    return value === 'medium' || value === 'high' || value === 'model' ? value : 'least';
}

/** providerOptions that hold a tool-model call's reasoning to `thinking`, or undefined when nothing applies. */
export function buildAuxReasoningProviderOptions(ctx: ReasoningProviderContext, thinking: AuxThinking = 'least'): Record<string, JSONObject> | undefined {
    if (thinking === 'model') return undefined;
    const openAIId = isOpenAIReasoningModelId(ctx.modelId);
    if (!ctx.modelSupportsReasoning && !openAIId) return undefined;
    const least = thinking === 'least';
    const effort = least ? auxOpenAIEffort(ctx.reasoningLevels) : snapReasoningLevel(thinking, ctx.reasoningLevels ?? []);
    const off = least && ctx.modelSupportsReasoning ? thinkingOffFields(ctx.modelId) : undefined;
    const options: Record<string, JSONObject> = {};
    const isPlugin = ctx.pluginSdkType !== null;

    if (ctx.providerType === 'google' || ctx.pluginSdkType === 'google' || ctx.openCodeGoFormat === 'google') {
        // Claude behind a Google-SDK plugin only thinks when asked.
        const claudeOnGoogle = ctx.pluginSdkType === 'google' && ctx.modelId.toLowerCase().includes('claude');
        const thinkingConfig = claudeOnGoogle || !least ? undefined : auxGoogleThinkingConfig(ctx.modelId);
        if (thinkingConfig) options.google = { thinkingConfig };
    }

    // OpenRouter's effort would switch thinking ON for a Claude/Gemini model;
    // only an OpenAI reasoning model (which always thinks) is turned down.
    if (ctx.providerType === 'openrouter' && openAIId) {
        options.openrouter = { reasoning: { effort, exclude: true } };
    }

    if (ctx.providerType === 'deepseek' && least) {
        const deepseek = buildDeepSeekProviderOptions('off');
        if (deepseek) options.deepseek = deepseek as unknown as JSONObject;
    }

    const isCustomOpenAI = ctx.providerType === 'custom' && (ctx.customApiFormat === 'openai-chat' || ctx.customApiFormat === 'openai-responses');
    const isOpenAI = ctx.providerType === 'openai' || ctx.providerType === 'copilot' || ctx.pluginSdkType === 'openai' || isCustomOpenAI;
    if (isOpenAI) {
        // @ai-sdk/openai drops reasoningEffort for an id it doesn't know as a
        // reasoning model (gpt-6-*), so the Responses transports force it.
        const responses = ctx.providerType === 'openai' || ctx.pluginSdkType === 'openai' || (isCustomOpenAI && ctx.customApiFormat === 'openai-responses');
        options.openai = auxOpenAIOptions(ctx.modelId, effort, responses);
        if (ctx.providerType === 'copilot') options.copilot = { reasoningEffort: effort };
        if (off && (ctx.providerType === 'openai' || isCustomOpenAI)) options.openai = thinkingOffResponses(ctx.modelId) ?? options.openai;
        if (isCustomOpenAI && ctx.customOptionsKey) options[ctx.customOptionsKey] = off ?? { reasoningEffort: effort };
    }

    if (isPlugin && ctx.pluginSdkType === 'openai-compatible') {
        options[`plugin-${ctx.providerId}`] = off ?? { reasoningEffort: effort };
    }

    if (ctx.providerType === 'opencode-go') {
        if (ctx.openCodeGoFormat === 'openai-responses') {
            options.openai = auxOpenAIOptions(ctx.modelId, effort, true);
        } else if (ctx.openCodeGoFormat !== 'anthropic' && ctx.openCodeGoFormat !== 'google') {
            if (!isOpenCodeGoDeepSeek(ctx.modelId)) options['opencode-go'] = { reasoningEffort: effort };
            else if (least) options['opencode-go'] = buildDeepSeekProviderOptions('off') as unknown as JSONObject;
        }
    }

    return Object.keys(options).length > 0 ? options : undefined;
}

type Params = { providerOptions?: Record<string, Record<string, unknown> | undefined> };

const REASONING_FIELDS = ['reasoningEffort', 'reasoning', 'thinking', 'thinkingConfig'];

/** Adds `aux` under each key the caller left without a reasoning choice; the caller's own fields win. */
export function addAuxReasoning<P extends Params>(params: P, aux: Record<string, JSONObject> | undefined): P {
    if (!aux) return params;
    const providerOptions: Record<string, Record<string, unknown> | undefined> = { ...(params.providerOptions || {}) };
    let changed = false;
    for (const [key, value] of Object.entries(aux)) {
        const own = providerOptions[key];
        if (own && REASONING_FIELDS.some(f => own[f] !== undefined)) continue;
        providerOptions[key] = { ...value, ...(own || {}) };
        changed = true;
    }
    return changed ? { ...params, providerOptions } : params;
}

export function withAuxReasoning<T>(model: T, aux: Record<string, JSONObject> | undefined): T {
    if (!aux || !model || typeof model !== 'object') return model;
    const { specificationVersion } = model as { specificationVersion?: string };
    if (specificationVersion !== 'v3' && specificationVersion !== 'v4') return model;
    const transformParams = async ({ params }: { params: Params }) => addAuxReasoning(params, aux);
    return wrapLanguageModel({ model: model as never, middleware: { specificationVersion, transformParams } as never }) as unknown as T;
}

/** settings.toolModel.thinking; `least` when unset or unreadable. */
export async function toolModelThinking(): Promise<AuxThinking> {
    try {
        const { databaseService } = await import('./database-sqlite');
        const settings = databaseService.getSettings();
        return normalizeAuxThinking(settings ? JSON.parse(settings.settingsData)?.toolModel?.thinking : undefined);
    } catch {
        return 'least';
    }
}

/** Resolves the provider and wraps `model`; any failure leaves the model as it was. */
export async function applyAuxReasoning<T>(model: T, providerId: string, modelId: string): Promise<T> {
    try {
        const { resolveReasoningProviderContext } = await import('./reasoning-provider-options');
        const ctx = await resolveReasoningProviderContext(`${providerId}:${modelId}`);
        if (!ctx) return model;
        return withAuxReasoning(model, buildAuxReasoningProviderOptions(ctx, await toolModelThinking()));
    } catch (error) {
        console.warn('[AuxReasoning] Could not resolve the tool model, leaving its reasoning as is:', error);
        return model;
    }
}
