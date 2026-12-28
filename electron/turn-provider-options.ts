/**
 * The providerOptions a chat turn sends, with the reasoning effort it runs at
 * and whether the provider's native context management is on: the
 * "Build provider options based on provider type" block of
 * prepareTurnRequest, as a pure function of what that block read.
 *
 * go-bridge(turnprovideropts): the Go server computes the same result; POST
 * /__alma_go/turn/provider-options answers {"result": TurnProviderOptions}
 * or {"fallback": reason}, and on a fallback (or a failed request) this
 * file's own computeTurnProviderOptions runs. Both sides are pinned to one
 * golden (server-go/internal/turns/testdata/provider_options_golden.json).
 */
import type { ReasoningEffort } from './database-schema';
import { buildDeepSeekProviderOptions, isOpenCodeGoDeepSeek, supportsDeepSeekResponsesApi } from './deepseek-language-model';
import { resolveReasoningEffort, saidOff } from './effective-reasoning-effort';
import { resolveNativeContextManagement } from './native-context-management';
import { getOpenCodeGoModelApiFormat } from './opencode-go-provider';
import {
    getAnthropicThinkingOptions,
    getForcedResponsesReasoningOptions,
    getGoogleThinkingConfig,
    getOpenAICompatibleOptionsKey,
    getOpenAIReasoningEffort,
    getThinkingBudget,
    shouldSendOpenAIPromptCacheKey,
    thinkingOffResponses,
} from './reasoning-provider-options';
import { thinkingOffFields } from './thinking-off';

export interface TurnProviderOptionsRequest {
    threadId: string;
    /**
     * The prompt cache key, when not the thread's own id: a branch's is the
     * thread it was forked from at the root, so the history it copied stays
     * on that thread's cache (Discord: Kayphoon).
     */
    promptCacheKey?: string;
    providerId: string;
    modelId: string;
    isPluginProvider: boolean;
    /** providerRegistry.getSDKType for a plugin provider, else null. */
    pluginSdkType: string | null;
    /** A plugin on the openai SDK whose SDK config sets useResponsesAPI. */
    pluginUsesResponsesAPI: boolean;
    /** The database provider; null for a plugin provider. */
    provider: {
        type: string;
        baseURL: string | null;
        apiFormat: string | null;
        isResponseAPI: boolean;
        name: string | null;
        /** Only an opencode-go provider's. */
        availableModels: unknown;
    } | null;
    modelSupportsReasoning: boolean;
    modelSupportsImageOutput: boolean;
    reasoning: {
        requested: string | null;
        threadEffort: string | null;
        projectDefault: string | null;
        levels: string[] | null;
    };
    autoCompact: {
        enabled: boolean;
        /** autoCompactSettings.threshold || 80 */
        thresholdPercent: number;
        contextWindow: number | null;
        maxOutputTokens: number | null;
    };
    /** settings.imageGen.aspectRatio (read only for a Google image-output model). */
    imageAspectRatio: unknown;
    /** The enabled model's providerOptions. */
    userProviderOptions: unknown;
}

export interface TurnProviderOptionsLog {
    msg: string;
    /** console.log the user's providerOptions after msg. */
    userOptions?: boolean;
}

export interface TurnProviderOptions {
    effort: string;
    providerOptions: Record<string, any>;
    usesNativeContextManagement: boolean;
    logs: TurnProviderOptionsLog[];
}

let goServer: { base: string; secret: string } | null = null;

export function useGoTurnProviderOptions(base: string, secret: string): void {
    goServer = base && secret ? { base, secret } : null;
}

/** Whether the request survives JSON as it is (otherwise Go never sees it). */
function wireExact(req: TurnProviderOptionsRequest): boolean {
    const num = (v: unknown) => v === null || (typeof v === 'number' && Number.isFinite(v));
    const str = (v: unknown) => v === null || typeof v === 'string';
    const r = req.reasoning;
    return (
        typeof req.autoCompact.thresholdPercent === 'number' &&
        Number.isFinite(req.autoCompact.thresholdPercent) &&
        num(req.autoCompact.contextWindow) &&
        num(req.autoCompact.maxOutputTokens) &&
        str(r.requested) &&
        str(r.threadEffort) &&
        str(r.projectDefault) &&
        (r.levels === null || (Array.isArray(r.levels) && r.levels.every(l => typeof l === 'string')))
    );
}

/**
 * Request build R3: a request Go's runner works out without a fallback — the
 * bridge's wire-exact inputs, minus every case Go hands back to Node (a
 * non-ASCII model id, a lone surrogate, the user's own providerOptions, an
 * opencode-go catalog Go does not read, a `__proto__` provider key).
 */
export function turnProviderOptionsGoExact(req: TurnProviderOptionsRequest): boolean {
    const user = req.userProviderOptions;
    const available = req.provider?.availableModels;
    return (
        wireExact(req) &&
        /^[\x00-\x7f]*$/.test(req.modelId) &&
        !/\\u[dD][89a-fA-F][0-9a-fA-F]{2}/.test(JSON.stringify(req)) &&
        (user === null || user === undefined || (typeof user === 'object' && !Array.isArray(user) && Object.keys(user).length === 0)) &&
        (req.provider?.type !== 'opencode-go' || available === null || available === undefined || (Array.isArray(available) && available.every(m => m !== null))) &&
        (req.provider?.name ?? '').split('.')[0].trim() !== '__proto__'
    );
}

export async function buildTurnProviderOptions(req: TurnProviderOptionsRequest): Promise<TurnProviderOptions> {
    let out: TurnProviderOptions | null = null;
    const server = goServer;
    if (server && wireExact(req)) {
        try {
            const res = await fetch(server.base + '/__alma_go/turn/provider-options', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body: JSON.stringify(req),
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const body = (await res.json()) as { result?: TurnProviderOptions; fallback?: string };
            if (body.result) out = body.result;
            else console.warn('[GoTurnProviderOptions] fallback:', body.fallback);
        } catch (err) {
            console.warn('[GoTurnProviderOptions] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    if (!out) out = computeTurnProviderOptions(req);
    for (const l of out.logs) {
        if (l.userOptions) console.log(l.msg, req.userProviderOptions);
        else console.log(l.msg);
    }
    return out;
}

/**
 * Options only the Responses API has. On a chat-completions body they are
 * unknown fields, which strict gateways answer with a 400; a user who wants
 * one there has the model's Extra Body.
 */
const RESPONSES_ONLY_OPTIONS = ['store', 'include', 'reasoningSummary', 'promptCacheKey', 'contextManagement'];

function withoutResponsesOnlyOptions(options: Record<string, any>): Record<string, any> {
    return Object.fromEntries(Object.entries(options).filter(([key]) => !RESPONSES_ONLY_OPTIONS.includes(key)));
}

function isOptionsObject(value: unknown): value is Record<string, any> {
    return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/** The options key of a provider served by @ai-sdk/openai-compatible (its `name`), else null. */
function getUserOptionsOwnKey(req: TurnProviderOptionsRequest, provider: TurnProviderOptionsRequest['provider']): string | null {
    if (req.isPluginProvider) return req.pluginSdkType === 'openai-compatible' ? `plugin-${req.providerId}` : null;
    switch (provider?.type) {
        case 'custom': {
            const key = provider.apiFormat === 'anthropic' ? null : getOpenAICompatibleOptionsKey(provider.name);
            return key === '__proto__' ? null : key;
        }
        case 'moonshot':
        case 'volcengine':
        case 'zai-coding-plan':
        case 'ollama':
            return provider.type;
        case 'opencode-go':
            return getOpenCodeGoModelApiFormat(req.modelId, provider.availableModels as any) === 'openai-chat' ? 'opencode-go' : null;
        default:
            return null;
    }
}

/** Node's own computation (moved verbatim from prepareTurnRequest). */
export function computeTurnProviderOptions(req: TurnProviderOptionsRequest): TurnProviderOptions {
    const { threadId, providerId, modelId, isPluginProvider, modelSupportsReasoning, modelSupportsImageOutput } = req;
    const provider = req.provider;
    const pluginSdkType = req.pluginSdkType;
    const logs: TurnProviderOptionsLog[] = [];

    let databaseProviderModelType = provider?.type || '';
    if (provider?.type === 'opencode-go') {
        databaseProviderModelType = getOpenCodeGoModelApiFormat(modelId, provider.availableModels as any) === 'anthropic' ? 'anthropic' : 'custom';
    } else if (provider?.type === 'kimi-coding-plan') {
        databaseProviderModelType = 'anthropic';
    }
    const effectiveProviderType = pluginSdkType || databaseProviderModelType;
    const isCustomAnthropicFormat = !isPluginProvider && provider?.type === 'custom' && provider?.apiFormat === 'anthropic';
    const deepSeekResponsesEnabled = provider?.type === 'deepseek' && supportsDeepSeekResponsesApi(modelId);

    const effectiveReasoningEffort = resolveReasoningEffort({
        supportsReasoning: modelSupportsReasoning,
        requested: req.reasoning.requested as ReasoningEffort | null,
        threadEffort: req.reasoning.threadEffort as ReasoningEffort | null,
        projectDefault: req.reasoning.projectDefault as ReasoningEffort | null,
        levels: req.reasoning.levels,
    });
    const reasoningEnabled = effectiveReasoningEffort !== 'off';
    const thinkingOff = saidOff(
        modelSupportsReasoning,
        effectiveReasoningEffort,
        req.reasoning.requested as ReasoningEffort | null,
        req.reasoning.threadEffort as ReasoningEffort | null,
        req.reasoning.projectDefault as ReasoningEffort | null
    );

    // Build provider options based on provider type
    const providerOptions: Record<string, any> = {};
    let usesNativeContextManagement = false;
    const nativeContextManagement = resolveNativeContextManagement({
        providerType: effectiveProviderType,
        modelId,
        baseURL: provider?.baseURL,
        isPluginProvider,
        enabled: req.autoCompact.enabled === true,
        contextWindow: req.autoCompact.contextWindow ?? undefined,
        thresholdPercent: req.autoCompact.thresholdPercent,
        maxOutputTokens: req.autoCompact.maxOutputTokens ?? undefined,
    });

    // Google provider options (for both database providers and plugin providers with google SDK type)
    if (provider?.type === 'google' || pluginSdkType === 'google') {
        const googleOptions: Record<string, any> = {
            // Safety settings: disable all harm categories
            safetySettings: [
                { category: 'HARM_CATEGORY_HATE_SPEECH', threshold: 'OFF' },
                { category: 'HARM_CATEGORY_DANGEROUS_CONTENT', threshold: 'OFF' },
                { category: 'HARM_CATEGORY_HARASSMENT', threshold: 'OFF' },
                { category: 'HARM_CATEGORY_SEXUALLY_EXPLICIT', threshold: 'OFF' },
            ],
        };
        if (modelSupportsImageOutput) {
            googleOptions.responseModalities = ['TEXT', 'IMAGE'];
            // Apply the user's aspect-ratio choice (composer control → settings.imageGen.aspectRatio).
            const imgAspect: any = req.imageAspectRatio || '';
            googleOptions.imageConfig = {
                imageSize: '4K',
                ...(imgAspect && imgAspect !== 'auto' ? { aspectRatio: imgAspect } : {}),
            };
        }
        // For plugin providers with Google SDK type (e.g., antigravity-auth),
        // determine if the model supports thinking based on:
        // - Claude models: require "thinking" in model name (claude-sonnet-4-5-thinking vs claude-sonnet-4-5)
        // - Other models (Gemini, image models): use the reasoning capability from plugin
        const modelNameHasThinking = modelId.toLowerCase().includes('thinking');
        const isClaudeModel = modelId.toLowerCase().includes('claude');
        const isThinkingModel = pluginSdkType === 'google' ? (isClaudeModel ? modelNameHasThinking : modelSupportsReasoning) : modelSupportsReasoning;
        if (isThinkingModel && reasoningEnabled) {
            googleOptions.thinkingConfig = getGoogleThinkingConfig(modelId, effectiveReasoningEffort);
        }
        providerOptions.google = googleOptions;
    }

    // Anthropic provider options (extended thinking) - skip for plugin providers
    if (!isPluginProvider && (effectiveProviderType === 'anthropic' || isCustomAnthropicFormat) && modelSupportsReasoning && reasoningEnabled) {
        providerOptions.anthropic = getAnthropicThinkingOptions(modelId, effectiveReasoningEffort);
    }

    if (nativeContextManagement?.providerKey === 'anthropic') {
        providerOptions.anthropic = {
            ...(providerOptions.anthropic || {}),
            ...nativeContextManagement.options,
        };
        usesNativeContextManagement = true;
        logs.push({ msg: `[AutoCompact:native] Enabled Anthropic context management at ${nativeContextManagement.thresholdTokens} tokens` });
    }

    // OpenRouter provider options (reasoning) - skip for plugin providers
    if (provider?.type === 'openrouter' && modelSupportsReasoning) {
        if (reasoningEnabled) {
            providerOptions.openrouter = {
                reasoning: {
                    max_tokens: getThinkingBudget(effectiveReasoningEffort),
                },
            };
        } else {
            // Explicitly disable reasoning when turned off
            providerOptions.openrouter = {
                reasoning: {
                    exclude: true,
                },
            };
        }
    }

    // DeepSeek (database provider): both transports read this one object
    // (see deepseek-language-model.ts).
    if (provider?.type === 'deepseek' && modelSupportsReasoning) {
        const deepseekOptions = buildDeepSeekProviderOptions(effectiveReasoningEffort);
        if (deepseekOptions) {
            providerOptions.deepseek = { ...(providerOptions.deepseek || {}), ...deepseekOptions };
        }
    }

    // OpenAI provider options
    // Reference: opencode's implementation in transform.ts
    const customProviderFormat = provider?.type === 'custom' ? provider?.apiFormat || (provider?.isResponseAPI ? 'openai-responses' : 'openai-chat') : null;
    const isCustomOpenAIProvider = provider?.type === 'custom' && (customProviderFormat === 'openai-chat' || customProviderFormat === 'openai-responses');
    const isOpenAIProvider = provider?.type === 'openai' || provider?.type === 'copilot' || pluginSdkType === 'openai' || isCustomOpenAIProvider;
    if (isOpenAIProvider) {
        const openaiReasoningEffort = getOpenAIReasoningEffort(effectiveReasoningEffort);

        // Responses transports send the thread id as prompt_cache_key behind
        // any base URL (relays route on it too); Chat-format compatible APIs
        // like Volcengine Doubao reject it as an unknown field.
        const shouldSendPromptCacheKey = shouldSendOpenAIPromptCacheKey({
            providerType: provider?.type ?? null,
            pluginSdkType: pluginSdkType ?? null,
            customApiFormat: customProviderFormat,
        });

        providerOptions.openai = {
            ...(providerOptions.openai || {}),
            ...(shouldSendPromptCacheKey ? { promptCacheKey: req.promptCacheKey || threadId } : {}),
            ...(openaiReasoningEffort ? { reasoningEffort: openaiReasoningEffort } : {}),
        };

        // Additional options for plugin providers using Responses API (e.g., openai-codex-auth)
        if (isPluginProvider && pluginSdkType === 'openai') {
            if (req.pluginUsesResponsesAPI) {
                providerOptions.openai = {
                    ...providerOptions.openai,
                    // store=false: Prevent AI SDK from generating item_reference for stateless mode
                    store: false,
                    // include: Request encrypted reasoning content for stateless operation
                    include: ['reasoning.encrypted_content'],
                    // reasoningSummary: Auto-generate reasoning summaries
                    reasoningSummary: 'auto',
                };
                logs.push({ msg: `[ProviderOptions] Set OpenAI Responses API options for plugin: ${providerId}` });
            }
        }

        // @ai-sdk/openai v4 uses the Responses API for every model
        // returned by openai(modelId), not only gpt-5*. Keep all
        // official OpenAI models on Alma's stateless replay policy.
        if (provider?.type === 'openai') {
            providerOptions.openai = {
                ...providerOptions.openai,
                store: false,
                include: ['reasoning.encrypted_content'],
                reasoningSummary: 'auto',
            };
            // AI SDK forwards this to Responses API as
            // context_management. Keep custom base URLs out: an
            // OpenAI-compatible API may silently ignore the field
            // (DeepSeek currently documents it as unsupported).
            if (nativeContextManagement?.providerKey === 'openai') {
                Object.assign(providerOptions.openai, nativeContextManagement.options);
                usesNativeContextManagement = true;
                logs.push({ msg: `[AutoCompact:native] Enabled OpenAI Responses context management at ${nativeContextManagement.thresholdTokens} tokens` });
            }
            logs.push({ msg: `[ProviderOptions] Set stateless OpenAI Responses API options for model: ${modelId}` });
        }

        // Copilot uses a custom SDK with providerOptions key "copilot"
        // (matching opencode's transform.ts sdkKey mapping)
        if (provider?.type === 'copilot') {
            providerOptions.copilot = {
                ...(providerOptions.copilot || {}),
                store: false,
                ...(openaiReasoningEffort ? { reasoningEffort: openaiReasoningEffort } : {}),
            };
            // GPT-5+ models use Responses API and need reasoning options
            const isGpt5Model = modelId.startsWith('gpt-5');
            if (isGpt5Model) {
                providerOptions.copilot = {
                    ...providerOptions.copilot,
                    include: ['reasoning.encrypted_content'],
                    reasoningSummary: 'auto',
                };
                // GPT-5.x models get textVerbosity: "low"
                if (/^gpt-5\.\d/.test(modelId)) {
                    providerOptions.copilot.textVerbosity = 'low';
                }
            }
            logs.push({ msg: `[ProviderOptions] Set Copilot SDK options for model: ${modelId}` });
        }
    }

    // OpenAI-compatible plugin providers (e.g. cursor-auth): the SDK instance is
    // created with name `plugin-${providerId}`, and @ai-sdk/openai-compatible only
    // reads providerOptions under that exact key.
    if (isPluginProvider && pluginSdkType === 'openai-compatible' && (modelSupportsReasoning || thinkingOff)) {
        const compatibleReasoningEffort = getOpenAIReasoningEffort(effectiveReasoningEffort);
        if (compatibleReasoningEffort) {
            const pluginOptionsKey = `plugin-${providerId}`;
            providerOptions[pluginOptionsKey] = {
                ...(providerOptions[pluginOptionsKey] || {}),
                reasoningEffort: compatibleReasoningEffort,
            };
        } else if (thinkingOff) {
            const off = thinkingOffFields(modelId);
            const pluginOptionsKey = `plugin-${providerId}`;
            if (off) providerOptions[pluginOptionsKey] = { ...(providerOptions[pluginOptionsKey] || {}), ...off };
        }
    }

    // Custom (user-added) providers go through the same SDK, created
    // with `name: provider.name` (see ai-model.ts), so the `openai` key
    // set above is never read for them: key the effort by the name
    // @ai-sdk/openai-compatible derives (first dot-segment, trimmed).
    if (isCustomOpenAIProvider && provider) {
        const customOptionsKey = getOpenAICompatibleOptionsKey(provider.name);
        const compatibleReasoningEffort = getOpenAIReasoningEffort(effectiveReasoningEffort);
        if (customOptionsKey && compatibleReasoningEffort) {
            providerOptions[customOptionsKey] = {
                ...(providerOptions[customOptionsKey] || {}),
                reasoningEffort: compatibleReasoningEffort,
            };
        } else if (customOptionsKey && thinkingOff && customProviderFormat === 'openai-chat') {
            // Off has to be said: these models think unless told not to.
            const off = thinkingOffFields(modelId);
            if (off) providerOptions[customOptionsKey] = { ...(providerOptions[customOptionsKey] || {}), ...off };
        }
    }

    // OpenCode Go's OpenAI-compatible SDK is registered under the
    // `opencode-go` options key, its Responses-only families
    // (muse-spark/grok/gpt) go through @ai-sdk/openai and read the
    // `openai` key, Gemini goes through @ai-sdk/google and reads the
    // `google` key, and its Anthropic models use the standard
    // Anthropic options assembled above.
    if (provider?.type === 'opencode-go' && effectiveProviderType === 'custom') {
        const openCodeGoFormat = getOpenCodeGoModelApiFormat(modelId, provider.availableModels as any);
        const compatibleReasoningEffort = modelSupportsReasoning ? getOpenAIReasoningEffort(effectiveReasoningEffort) : undefined;
        if (openCodeGoFormat === 'google') {
            if (modelSupportsReasoning && reasoningEnabled) {
                providerOptions.google = {
                    ...(providerOptions.google || {}),
                    thinkingConfig: getGoogleThinkingConfig(modelId, effectiveReasoningEffort),
                };
            }
        } else if (openCodeGoFormat === 'openai-responses') {
            // Mirrors opencode's transform.ts for opencode-* providers on
            // @ai-sdk/openai: stateless replay with encrypted reasoning,
            // session-keyed prompt cache.
            providerOptions.openai = {
                ...(providerOptions.openai || {}),
                store: false,
                include: ['reasoning.encrypted_content'],
                reasoningSummary: 'auto',
                promptCacheKey: req.promptCacheKey || threadId,
                ...(compatibleReasoningEffort ? { reasoningEffort: compatibleReasoningEffort } : {}),
            };
        } else if (modelSupportsReasoning && isOpenCodeGoDeepSeek(modelId)) {
            // DeepSeek behind OpenCode Go reads `thinking` like DeepSeek's own
            // API: without it Off still thought and a level only nudged the
            // provider's default. Map and clamp to low/high/max as the deepseek
            // provider does (Discord: Bmj0yp, #860).
            const deepseekOptions = buildDeepSeekProviderOptions(effectiveReasoningEffort);
            if (deepseekOptions) {
                providerOptions['opencode-go'] = { ...(providerOptions['opencode-go'] || {}), ...deepseekOptions };
            }
        } else if (compatibleReasoningEffort) {
            providerOptions['opencode-go'] = {
                ...(providerOptions['opencode-go'] || {}),
                reasoningEffort: compatibleReasoningEffort,
            };
        }
    }

    // Additional options for custom providers using Responses API (api_format=openai-responses)
    if (provider?.type === 'custom' && (provider?.apiFormat === 'openai-responses' || provider?.isResponseAPI)) {
        providerOptions.openai = {
            ...(providerOptions.openai || {}),
            store: false,
            // Without this the SDK drops reasoningEffort for any id it
            // doesn't know as an OpenAI reasoning model.
            ...(modelSupportsReasoning && getOpenAIReasoningEffort(effectiveReasoningEffort) ? getForcedResponsesReasoningOptions(modelId) : {}),
        };
        logs.push({ msg: `[ProviderOptions] Set store=false for custom openai-responses provider: ${providerId}` });
    }

    // An OpenAI-type provider always talks Responses (see getAIModel), so a
    // gateway serving deepseek/qwen/… under it hit the same SDK gate.
    if (provider?.type === 'openai' && modelSupportsReasoning && getOpenAIReasoningEffort(effectiveReasoningEffort)) {
        providerOptions.openai = { ...(providerOptions.openai || {}), ...getForcedResponsesReasoningOptions(modelId) };
    }

    // Off over the Responses API is effort "none" (thinking-off.ts).
    if (thinkingOff && (provider?.type === 'openai' || customProviderFormat === 'openai-responses')) {
        const off = thinkingOffResponses(modelId);
        if (off) providerOptions.openai = { ...(providerOptions.openai || {}), ...off };
    }

    // Merge user-configured providerOptions from model settings
    // User options override auto-generated options (deep merge)
    const userOptions = req.userProviderOptions as Record<string, any> | null | undefined;
    if (userOptions && Object.keys(userOptions).length > 0) {
        // Known provider keys that indicate user is using nested format
        const knownProviderKeys = ['openai', 'anthropic', 'google', 'openrouter', 'deepseek', 'azure'];
        // The key this provider's own SDK instance reads its options under.
        const ownKey = getUserOptionsOwnKey(req, provider);
        const hasProviderKey =
            Object.keys(userOptions).some(key => knownProviderKeys.includes(key)) || (ownKey !== null && isOptionsObject(userOptions[ownKey]));

        if (hasProviderKey) {
            // User already using nested format like {"openai": {"store": false}}
            for (const [key, value] of Object.entries(userOptions)) {
                if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
                    providerOptions[key] = {
                        ...(providerOptions[key] || {}),
                        ...value,
                    };
                } else {
                    providerOptions[key] = value;
                }
            }
            // `{"openai": {...}}` on a provider whose SDK reads another key.
            if (ownKey !== null && ownKey !== 'openai' && isOptionsObject(userOptions.openai)) {
                providerOptions[ownKey] = {
                    ...(providerOptions[ownKey] || {}),
                    ...withoutResponsesOnlyOptions(userOptions.openai),
                    ...(isOptionsObject(userOptions[ownKey]) ? userOptions[ownKey] : {}),
                };
            }
            logs.push({ msg: `[ProviderOptions] Merged user-configured options (nested format) for model ${modelId}:`, userOptions: true });
        } else {
            // User using flat format like {"store": false}
            // Auto-wrap into the appropriate provider key based on provider type
            const providerKey = pluginSdkType || provider?.type;
            let targetKey: string | undefined = providerKey;
            if (providerKey === 'custom') {
                targetKey = isCustomAnthropicFormat ? 'anthropic' : 'openai';
            } else if (providerKey === 'kimi-coding-plan') {
                targetKey = 'anthropic';
            } else if (providerKey === 'opencode-go') {
                const format = getOpenCodeGoModelApiFormat(modelId, provider?.availableModels as any);
                targetKey = format === 'openai-responses' ? 'openai' : format;
            }
            const targets: string[] = [];
            if (targetKey && knownProviderKeys.includes(targetKey)) {
                targets.push(targetKey);
                providerOptions[targetKey] = {
                    ...(providerOptions[targetKey] || {}),
                    ...userOptions,
                };
            }
            // An OpenAI-compatible SDK reads its options under the name it was
            // created with, never under `openai`: `{"thinking": …}` on a custom
            // provider never reached the request (Discord: 小布haly).
            if (ownKey !== null && !targets.includes(ownKey)) {
                targets.push(ownKey);
                providerOptions[ownKey] = {
                    ...(providerOptions[ownKey] || {}),
                    ...withoutResponsesOnlyOptions(userOptions),
                };
            }
            if (targets.length > 0) {
                logs.push({
                    msg: `[ProviderOptions] Auto-wrapped user options into ${targets.map(t => `"${t}"`).join(' and ')} for model ${modelId}:`,
                    userOptions: true,
                });
            } else {
                // Unknown provider type, merge at top level as fallback
                for (const [key, value] of Object.entries(userOptions)) {
                    if (typeof value === 'object' && value !== null && !Array.isArray(value)) {
                        providerOptions[key] = {
                            ...(providerOptions[key] || {}),
                            ...value,
                        };
                    } else {
                        providerOptions[key] = value;
                    }
                }
                logs.push({ msg: `[ProviderOptions] Merged user-configured options (fallback) for model ${modelId}:`, userOptions: true });
            }
        }
    }

    if (nativeContextManagement) {
        usesNativeContextManagement = Boolean((providerOptions[nativeContextManagement.providerKey] as Record<string, unknown> | undefined)?.contextManagement);
    }

    // All officially supported DeepSeek models run through the
    // Responses endpoint. It is stateless, so force local replay
    // after user options are merged and prevent store=true from
    // reintroducing upstream item references.
    if (deepSeekResponsesEnabled) {
        providerOptions.openai = {
            ...(providerOptions.openai || {}),
            store: false,
        };
    }

    return { effort: effectiveReasoningEffort, providerOptions, usesNativeContextManagement, logs };
}
