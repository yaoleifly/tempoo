/**
 * Reasoning-effort → providerOptions mapping for paths OUTSIDE the main chat
 * turn (subagents today). The main turn assembles its providerOptions inline
 * in server.ts together with image output, native context management and the
 * user's per-model overrides; this module carries only the reasoning slice so
 * a Task with its own model can honor its own effort instead of silently
 * running at the provider default.
 *
 * Keep the per-provider shapes here in sync with the server.ts block
 * ("Build provider options based on provider type"). The budgets and the
 * effort strings are the same values the composer sends.
 */

import type { JSONObject } from '@ai-sdk/provider';
import { buildDeepSeekProviderOptions, isOpenCodeGoDeepSeek } from './deepseek-language-model';
import type { ReasoningEffort } from './database-schema';
import { thinkingOffFields } from './thinking-off';

export const REASONING_EFFORT_VALUES: readonly ReasoningEffort[] = ['off', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'];

export function isReasoningEffort(value: unknown): value is ReasoningEffort {
    return typeof value === 'string' && (REASONING_EFFORT_VALUES as readonly string[]).includes(value);
}

/** Thinking-token budget for budget-style providers (Anthropic, Google, OpenRouter). */
export function getThinkingBudget(effort: string): number {
    switch (effort) {
        case 'low':
            return 4096;
        case 'medium':
            return 16384;
        case 'high':
            return 32768;
        case 'xhigh':
            return 131072;
        case 'max':
            return 196608;
        case 'ultra':
        case 'persistent':
            return 262144;
        default:
            return 0;
    }
}

/**
 * Gemini 3+ (gemini-3*, gemini-3.1*, gemini-4*, …) take `thinkingConfig.thinkingLevel`;
 * a `thinkingBudget` is rejected upstream with 400 "Thinking budget is not
 * supported for this model. Use thinking level instead." (Discord: OpenCode Go
 * gemini-4-argon). Gemini 2.x and unrecognized ids keep the budget.
 */
export function parseGeminiVersion(modelId: string): { major: number; minor: number; variant: string } | null {
    const m = /(?:^|[/:_-])gemini-(\d+)(?:\.(\d+))?(?:-([a-z]+))?/i.exec(modelId);
    if (!m) return null;
    return { major: Number(m[1]), minor: m[2] ? Number(m[2]) : 0, variant: (m[3] || '').toLowerCase() };
}

export function geminiUsesThinkingLevel(modelId: string): boolean {
    const v = parseGeminiVersion(modelId);
    return !!v && v.major >= 3;
}

export type GoogleThinkingLevel = 'minimal' | 'low' | 'medium' | 'high';

/**
 * Alma effort → Google `thinkingLevel` (@ai-sdk/google accepts
 * 'minimal' | 'low' | 'medium' | 'high'). Everything above high saturates at
 * high. Gemini 3.0 Pro only accepts low/high, so its medium rounds up.
 */
export function getGoogleThinkingLevel(modelId: string, effort: string): GoogleThinkingLevel {
    switch (effort) {
        case 'low':
            return 'low';
        case 'medium': {
            const v = parseGeminiVersion(modelId);
            return v && v.major === 3 && v.minor === 0 && v.variant === 'pro' ? 'high' : 'medium';
        }
        default:
            return 'high';
    }
}

/** `google.thinkingConfig` that makes a Gemini model think at `effort` (caller ensures effort !== 'off'). */
export function getGoogleThinkingConfig(modelId: string, effort: string): JSONObject {
    if (geminiUsesThinkingLevel(modelId)) {
        return { thinkingLevel: getGoogleThinkingLevel(modelId, effort), includeThoughts: true };
    }
    return { thinkingBudget: getThinkingBudget(effort), includeThoughts: true };
}

function thinkingLevelForBudget(budget: number): GoogleThinkingLevel {
    if (budget <= 4096) return 'low';
    if (budget <= 16384) return 'medium';
    return 'high';
}

const THINKING_BUDGET_UNSUPPORTED = /thinking budget is not supported/i;

/**
 * Safety net for Gemini ids the version check doesn't recognize (aliases,
 * proxies' renamed models): when a generateContent request carrying
 * `thinkingConfig.thinkingBudget` comes back 400 "Thinking budget is not
 * supported", resend it once with the equivalent `thinkingLevel`.
 */
export function wrapFetchWithGoogleThinkingLevelFallback(baseFetch: typeof globalThis.fetch): typeof globalThis.fetch {
    return (async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const response = await baseFetch(input, init);
        if (response.status !== 400 || typeof init?.body !== 'string' || !init.body.includes('thinkingBudget')) return response;
        let errorText: string;
        try {
            errorText = await response.clone().text();
        } catch {
            return response;
        }
        if (!THINKING_BUDGET_UNSUPPORTED.test(errorText)) return response;
        let body: any;
        try {
            body = JSON.parse(init.body);
        } catch {
            return response;
        }
        const thinkingConfig = body?.generationConfig?.thinkingConfig;
        if (!thinkingConfig || typeof thinkingConfig.thinkingBudget !== 'number') return response;
        const { thinkingBudget, ...rest } = thinkingConfig;
        body.generationConfig.thinkingConfig = { ...rest, thinkingLevel: thinkingLevelForBudget(thinkingBudget) };
        console.warn(`[Google] thinkingBudget rejected upstream; retrying with thinkingLevel=${body.generationConfig.thinkingConfig.thinkingLevel}`);
        return baseFetch(input, { ...init, body: JSON.stringify(body) });
    }) as typeof globalThis.fetch;
}

/**
 * Claude 4.6+ (Opus/Sonnet 4.6, Opus 4.7+, every 5.x) think adaptively: the
 * level travels as `output_config.effort`, and `budget_tokens` is deprecated.
 * Gateways that rewrite `enabled` → `adaptive` drop the budget, so sending only
 * a budget lost the selected level entirely (Discord: Margma).
 */
function parseClaudeVersion(modelId: string): { family: string; major: number; minor: number } | null {
    const m = /claude-(opus|sonnet|haiku|fable)-(\d+)(?:[-.](\d{1,2})(?!\d))?/i.exec(modelId);
    if (!m) return null;
    return { family: m[1].toLowerCase(), major: Number(m[2]), minor: m[3] ? Number(m[3]) : 0 };
}

export function claudeSupportsAdaptiveThinking(modelId: string): boolean {
    const v = parseClaudeVersion(modelId);
    if (!v) return false;
    return v.major >= 5 || (v.major === 4 && v.minor >= 6 && v.family !== 'haiku');
}

function claudeSupportsXhighEffort(modelId: string): boolean {
    const v = parseClaudeVersion(modelId);
    return !!v && (v.major >= 5 || (v.major === 4 && v.minor >= 7));
}

/** `anthropic` providerOptions that make a Claude model think at `effort` (caller ensures effort !== 'off'). */
export function getAnthropicThinkingOptions(modelId: string, effort: string): JSONObject {
    if (!claudeSupportsAdaptiveThinking(modelId)) {
        return { thinking: { type: 'enabled', budgetTokens: getThinkingBudget(effort) } };
    }
    let anthropicEffort: string;
    switch (effort) {
        case 'low':
        case 'medium':
        case 'high':
        case 'max':
            anthropicEffort = effort;
            break;
        case 'xhigh':
            anthropicEffort = claudeSupportsXhighEffort(modelId) ? 'xhigh' : 'max';
            break;
        case 'ultra':
        case 'persistent':
            anthropicEffort = 'max';
            break;
        default:
            anthropicEffort = 'medium';
    }
    // Opus 4.7+ omits thinking text unless asked; keep the reasoning visible.
    return { thinking: { type: 'adaptive', display: 'summarized' }, effort: anthropicEffort };
}

/** Effort string for OpenAI-style `reasoning_effort`; undefined means "don't send". */
export function getOpenAIReasoningEffort(effort: string): string | undefined {
    switch (effort) {
        case 'low':
        case 'medium':
        case 'high':
        case 'xhigh':
        case 'max':
        case 'ultra':
        case 'persistent':
            return effort;
        default:
            return undefined;
    }
}

/**
 * The providerOptions key @ai-sdk/openai-compatible derives from the `name`
 * it was created with (`OpenAICompatibleChatLanguageModel.providerOptionsName`).
 */
export function getOpenAICompatibleOptionsKey(providerName: string | null | undefined): string | null {
    const key = providerName?.split('.')[0].trim();
    return key ? key : null;
}

/**
 * Extra `openai` options a custom `openai-responses` provider needs for the
 * effort to reach the wire. @ai-sdk/openai's Responses model only emits
 * `reasoning.effort` for ids it recognizes as OpenAI reasoning models
 * (o1/o3/o4-mini/gpt-5*) and silently drops it for everything else — so a
 * deepseek/qwen/… model behind a Responses-format proxy always ran at the
 * upstream default. `forceReasoning` lifts that gate; `systemMessageMode`
 * keeps the system prompt role the SDK would otherwise have used.
 */
export function getForcedResponsesReasoningOptions(modelId: string): JSONObject {
    const sdkKnowsReasoning = /^(o1|o3|o4-mini)/.test(modelId) || (modelId.startsWith('gpt-5') && !modelId.startsWith('gpt-5-chat'));
    return sdkKnowsReasoning ? {} : { forceReasoning: true, systemMessageMode: 'system' };
}

/**
 * thinkingOffFields over the Responses API (`openai` options), whose word for
 * it is effort "none". A null summary: there is nothing to sum up.
 */
export function thinkingOffResponses(modelId: string): JSONObject | undefined {
    if (!thinkingOffFields(modelId)) return undefined;
    return { reasoningEffort: 'none', reasoningSummary: null, ...getForcedResponsesReasoningOptions(modelId) };
}

/**
 * Whether the `openai` options may carry `promptCacheKey` (sent as
 * `prompt_cache_key`). OpenAI only reuses a cached prefix on the machine the
 * request lands on; the key keeps a thread's turns together, and relays that
 * pool several upstream accounts use it to stick a session to one account.
 * Codex always sends its conversation id here.
 *
 * Every Responses transport takes the field, behind any base URL: the
 * `openai` provider type (always Responses) and custom `openai-responses`
 * providers. Only Chat Completions-format compatible APIs are left out —
 * strict ones (Volcengine Doubao) reject it as an unknown field.
 */
export function shouldSendOpenAIPromptCacheKey(ctx: { providerType: string | null; pluginSdkType: string | null; customApiFormat: string | null }): boolean {
    if (ctx.providerType === 'openai' || ctx.providerType === 'copilot') return true;
    if (ctx.providerType === 'custom') return ctx.customApiFormat === 'openai-responses';
    if (ctx.providerType === 'volcengine') return false;
    return ctx.pluginSdkType === 'openai';
}

export type ReasoningProviderContext = {
    providerId: string;
    modelId: string;
    /** Database provider type ('openai', 'anthropic', 'deepseek', …) or null for plugin providers. */
    providerType: string | null;
    /** Plugin SDK type ('openai' | 'openai-compatible' | 'google' | 'anthropic' …) or null for DB providers. */
    pluginSdkType: string | null;
    /** For `custom` providers: 'openai-chat' | 'openai-responses' | 'anthropic' …; null otherwise. */
    customApiFormat: string | null;
    /**
     * providerOptions key of a `custom` provider. @ai-sdk/openai-compatible is
     * created with `name: provider.name` and only reads options under that
     * name (first dot-segment, trimmed) — not under `openai`.
     */
    customOptionsKey: string | null;
    /** OpenCode Go per-model transport; null for other providers. */
    openCodeGoFormat: string | null;
    modelSupportsReasoning: boolean;
    /** Thinking levels the model lists, when known (the tool model's least effort snaps to them). */
    reasoningLevels?: string[];
};

/**
 * Pure mapping: given the resolved provider context and an effort, return the
 * providerOptions fragment(s) that make the model think at that level, or
 * undefined when nothing needs to be sent (model has no reasoning, effort is
 * `off` on a model with no off switch of its own, unknown provider).
 */
export function buildReasoningProviderOptions(ctx: ReasoningProviderContext, effort: ReasoningEffort): Record<string, JSONObject> | undefined {
    if (!ctx.modelSupportsReasoning) return undefined;
    const enabled = effort !== 'off';
    const options: Record<string, JSONObject> = {};
    const isPlugin = ctx.pluginSdkType !== null;
    const openaiEffort = getOpenAIReasoningEffort(effort);

    if (ctx.providerType === 'google' || ctx.pluginSdkType === 'google' || ctx.openCodeGoFormat === 'google') {
        // Antigravity-style plugins on the Google SDK only think for Claude
        // models whose id says so (see server.ts).
        const lowerId = ctx.modelId.toLowerCase();
        const isThinkingModel = ctx.pluginSdkType === 'google' && lowerId.includes('claude') ? lowerId.includes('thinking') : true;
        if (isThinkingModel && enabled) {
            options.google = { thinkingConfig: getGoogleThinkingConfig(ctx.modelId, effort) };
        }
    }

    // A custom provider in Anthropic format runs on the Anthropic SDK too.
    const dbAnthropic =
        ctx.providerType === 'anthropic' ||
        ctx.providerType === 'kimi-coding-plan' ||
        ctx.openCodeGoFormat === 'anthropic' ||
        (ctx.providerType === 'custom' && ctx.customApiFormat === 'anthropic');
    if (!isPlugin && dbAnthropic && enabled) {
        options.anthropic = getAnthropicThinkingOptions(ctx.modelId, effort);
    }

    if (ctx.providerType === 'openrouter') {
        options.openrouter = enabled ? { reasoning: { max_tokens: getThinkingBudget(effort) } } : { reasoning: { exclude: true } };
    }

    if (ctx.providerType === 'deepseek') {
        const deepseek = buildDeepSeekProviderOptions(effort);
        if (deepseek) options.deepseek = deepseek as unknown as JSONObject;
    }

    const isCustomOpenAI = ctx.providerType === 'custom' && (ctx.customApiFormat === 'openai-chat' || ctx.customApiFormat === 'openai-responses');
    const isOpenAI = ctx.providerType === 'openai' || ctx.providerType === 'copilot' || ctx.pluginSdkType === 'openai' || isCustomOpenAI;
    if (isOpenAI && openaiEffort) {
        options.openai = { reasoningEffort: openaiEffort };
        if ((isCustomOpenAI && ctx.customApiFormat === 'openai-responses') || ctx.providerType === 'openai') {
            Object.assign(options.openai, getForcedResponsesReasoningOptions(ctx.modelId));
        }
        if (ctx.providerType === 'copilot') {
            options.copilot = { reasoningEffort: openaiEffort };
        }
        if (isCustomOpenAI && ctx.customOptionsKey) {
            options[ctx.customOptionsKey] = { reasoningEffort: openaiEffort };
        }
    }

    if (isPlugin && ctx.pluginSdkType === 'openai-compatible' && openaiEffort) {
        options[`plugin-${ctx.providerId}`] = { reasoningEffort: openaiEffort };
    }

    // Off has to be said to a model that thinks unless told not to.
    if (!enabled) {
        if (ctx.providerType === 'openai' || (isCustomOpenAI && ctx.customApiFormat === 'openai-responses')) {
            const off = thinkingOffResponses(ctx.modelId);
            if (off) options.openai = off;
        }
        const chatKey =
            isCustomOpenAI && ctx.customApiFormat === 'openai-chat'
                ? ctx.customOptionsKey
                : isPlugin && ctx.pluginSdkType === 'openai-compatible'
                  ? `plugin-${ctx.providerId}`
                  : undefined;
        const off = chatKey ? thinkingOffFields(ctx.modelId) : undefined;
        if (chatKey && off) options[chatKey] = off;
    }

    if (ctx.providerType === 'opencode-go' && openaiEffort) {
        if (ctx.openCodeGoFormat === 'openai-responses') {
            options.openai = { ...(options.openai || {}), reasoningEffort: openaiEffort };
        } else if (ctx.openCodeGoFormat !== 'anthropic' && ctx.openCodeGoFormat !== 'google' && !isOpenCodeGoDeepSeek(ctx.modelId)) {
            options['opencode-go'] = { reasoningEffort: openaiEffort };
        }
    }
    // DeepSeek on OpenCode Go: `thinking` plus a low/high/max effort, so Off turns it off (Discord: Bmj0yp).
    if (ctx.providerType === 'opencode-go' && ctx.openCodeGoFormat !== 'anthropic' && ctx.openCodeGoFormat !== 'google' && ctx.openCodeGoFormat !== 'openai-responses' && isOpenCodeGoDeepSeek(ctx.modelId)) {
        const deepseek = buildDeepSeekProviderOptions(effort);
        if (deepseek) options['opencode-go'] = deepseek as unknown as JSONObject;
    }

    return Object.keys(options).length > 0 ? options : undefined;
}

/**
 * Resolve the provider context for a `"providerId:modelId"` string. Returns
 * null when the string can't be parsed or the provider is unknown.
 */
export async function resolveReasoningProviderContext(modelString: string | null | undefined): Promise<ReasoningProviderContext | null> {
    const raw = modelString?.trim();
    if (!raw) return null;
    // Lazy: these pull in the database and Electron `app`; the pure mapping
    // above must stay importable from unit tests.
    const [{ parseModelString }, { providerRegistry }, { resolveModelCapabilities }, { getUnifiedProvider }, { getOpenCodeGoModelApiFormat }, { resolveCustomApiFormat }] =
        await Promise.all([
            import('./model-utils'),
            import('./plugins/providerRegistry'),
            import('./resolve-model-capabilities'),
            import('./ai-model'),
            import('./opencode-go-provider'),
            import('./gateway-model-hints'),
        ]);
    const parsed = parseModelString(raw);
    if (!parsed) return null;
    const { providerId, modelId } = parsed;

    const capabilities = await resolveModelCapabilities(providerId, modelId);
    const modelSupportsReasoning = capabilities.reasoning === true;
    const reasoningLevels = Array.isArray(capabilities.reasoningLevels) && capabilities.reasoningLevels.length > 0 ? [...capabilities.reasoningLevels] : undefined;

    if (providerRegistry.isPluginProvider(providerId)) {
        return {
            providerId,
            modelId,
            providerType: null,
            pluginSdkType: providerRegistry.getSDKType(providerId) ?? null,
            customApiFormat: null,
            customOptionsKey: null,
            openCodeGoFormat: null,
            modelSupportsReasoning,
            ...(reasoningLevels ? { reasoningLevels } : {}),
        };
    }

    const provider = await getUnifiedProvider(providerId);
    if (!provider) return null;
    const db = provider.dbProvider;
    return {
        providerId,
        modelId,
        providerType: provider.type,
        pluginSdkType: null,
        customApiFormat: provider.type === 'custom' ? resolveCustomApiFormat(db ?? {}, modelId) : null,
        customOptionsKey: provider.type === 'custom' ? getOpenAICompatibleOptionsKey(db?.name) : null,
        openCodeGoFormat: provider.type === 'opencode-go' ? getOpenCodeGoModelApiFormat(modelId, db?.availableModels) : null,
        modelSupportsReasoning,
        ...(reasoningLevels ? { reasoningLevels } : {}),
    };
}

/**
 * One-call form for callers that hold a model string and an effort: resolve
 * the provider, map the effort, return the providerOptions fragment.
 */
export async function getReasoningProviderOptions(
    modelString: string | null | undefined,
    effort: ReasoningEffort | null | undefined
): Promise<Record<string, JSONObject> | undefined> {
    if (!effort) return undefined;
    const ctx = await resolveReasoningProviderContext(modelString);
    if (!ctx) return undefined;
    return buildReasoningProviderOptions(ctx, effort);
}

/** Deep-merge two providerOptions maps (one level: per-provider-key objects). */
export function mergeProviderOptions(
    base: Record<string, JSONObject> | undefined,
    extra: Record<string, JSONObject> | undefined
): Record<string, JSONObject> | undefined {
    if (!base) return extra;
    if (!extra) return base;
    const merged: Record<string, JSONObject> = { ...base };
    for (const [key, value] of Object.entries(extra)) {
        merged[key] = { ...(merged[key] || {}), ...value };
    }
    return merged;
}
