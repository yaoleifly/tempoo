/**
 * Shared AI model creation utilities.
 * This module provides a unified way to create AI models for different providers.
 */

import { createOpenAI } from '@ai-sdk/openai';
import type { SharedV4ProviderOptions, JSONObject } from '@ai-sdk/provider';
import { createAnthropic } from '@ai-sdk/anthropic';
import { createGoogleGenerativeAI } from '@ai-sdk/google';
import { createOpenAICompatible } from '@ai-sdk/openai-compatible';
import { withCustomUserAgent } from './services/customUserAgent';
import { createOpenRouter } from '@openrouter/ai-sdk-provider';
import { createAzure } from '@ai-sdk/azure';
import { type Provider } from './database-sqlite';
import { networkFetch, withLLMRequestDefaults, wrapFetchWithProxy, wrapFetchWithOpenAIStreamFix } from './network';
import { authEndpoint } from './auth-endpoint';
import { copilotService, COPILOT_REQUEST_HEADERS, createCopilotFetch } from './copilot-service';
import { claudeSubscriptionService } from './claude-subscription-service';
import { providerRegistry } from './plugins/providerRegistry';
import { createOpenCodeGoLanguageModel, getOpenCodeGoModelApiFormat } from './opencode-go-provider';
import { createAihubmixChatLanguageModel, createAihubmixResponsesLanguageModel } from './aihubmix-language-model';
import { getAihubmixModelMetadata } from './aihubmix-model-catalog';
import { createDeepSeekLanguageModel, isOpenCodeGoDeepSeek, supportsDeepSeekResponsesApi } from './deepseek-language-model';
import { withUniversalMultimodalInput } from './multimodal-input';
import { withStreamingFallback } from './streaming-fallback';
import { withLlmSession, withUsageTracking, type UsagePurpose } from './usage-tracking';
import { wrapFetchWithStreamUsageFallback } from './streamUsageOption';
import { wrapFetchWithCacheControlFallback } from './cacheControlFallback';
import { wrapFetchWithRefusedParams } from './refusedParamsFallback';
import { wrapFetchWithGoogleThinkingLevelFallback } from './reasoning-provider-options';
import { applyAuxReasoning, toolModelThinking } from './aux-reasoning';
import { withThinkingDisabled } from './aux-thinking-off';
import { providerForModel } from './provider-key-routes';
import { withResponsesMessageType } from './responses-message-type';
import { withSessionHeaders } from './custom-session-headers';
import { withModelExtraBody, withModelHeaders } from './model-overrides';

// Every provider below talks to a model: LLM timeout and retries unless the
// call names its own (withLLMRequestDefaults).
const openaiNetworkFetch = wrapFetchWithOpenAIStreamFix(withLLMRequestDefaults(networkFetch));

// Cached Copilot SDK instances keyed by "providerId:accountId:baseURL"
// Token is refreshed per-request inside the fetch wrapper, so the SDK can be long-lived.
const copilotSdkCache = new Map<string, ReturnType<typeof createOpenAI>>();

/**
 * Create an AI model instance for the given provider and model ID.
 * This is a shared utility used by tool-analysis, bash-analyzer, and other modules.
 */
async function getRawAIModel(provider: Provider, modelId: string, options?: { sessionId?: string }) {
    // A per-model key (alma-releases#894) stands in for the provider's own.
    provider = providerForModel(provider, modelId);
    switch (provider.type) {
        case 'openai': {
            const openai = createOpenAI({
                apiKey: provider.apiKey,
                baseURL: provider.baseURL || undefined,
                fetch: withResponsesMessageType(wrapFetchWithRefusedParams(modelId, openaiNetworkFetch)),
            });
            return openai(modelId);
        }
        case 'anthropic': {
            const anthropic = createAnthropic({
                apiKey: provider.apiKey,
                baseURL: provider.baseURL || undefined,
                fetch: openaiNetworkFetch,
            });
            return anthropic(modelId);
        }
        case 'google': {
            const google = createGoogleGenerativeAI({
                apiKey: provider.apiKey,
                baseURL: provider.baseURL || undefined,
                fetch: wrapFetchWithGoogleThinkingLevelFallback(openaiNetworkFetch),
            });
            return google(modelId);
        }
        case 'openrouter': {
            const openrouter = createOpenRouter({
                apiKey: provider.apiKey,
                baseURL: provider.baseURL || undefined,
                fetch: openaiNetworkFetch,
            });
            return openrouter(modelId);
        }
        case 'deepseek': {
            return createDeepSeekLanguageModel({
                provider,
                modelId,
                fetch: openaiNetworkFetch,
            });
        }
        case 'aihubmix': {
            // Custom fetch wrapper to add APP-Code header
            const aihubmixFetch: typeof fetch = (input, init) => {
                const headers = new Headers(init?.headers);
                headers.set('APP-Code', 'OJQA1051');
                return openaiNetworkFetch(input, { ...init, headers });
            };
            const metadata = await getAihubmixModelMetadata(modelId);
            const createModel =
                provider.isResponseAPI || metadata?.endpoints.includes('responses') ? createAihubmixResponsesLanguageModel : createAihubmixChatLanguageModel;
            return createModel({
                apiKey: provider.apiKey,
                baseURL: provider.baseURL,
                modelId,
                fetch: aihubmixFetch,
            });
        }
        case 'azure': {
            if (!provider.baseURL) {
                throw new Error('Base URL (Azure resource endpoint) is required for Azure provider');
            }
            const azure = createAzure({
                resourceName: provider.baseURL.replace(/^https?:\/\//, '').replace(/\.openai\.azure\.com.*$/, ''),
                apiKey: provider.apiKey,
                // Responses API uses the /openai/v1 data plane and should NOT send api-version.
                apiVersion: provider.isResponseAPI ? undefined : provider.apiVersion || '2024-08-01-preview',
                useDeploymentBasedUrls: !provider.isResponseAPI,
                fetch: withResponsesMessageType(wrapFetchWithRefusedParams(modelId, openaiNetworkFetch)),
            });
            return provider.isResponseAPI ? azure.responses(modelId) : azure.chat(modelId);
        }
        case 'copilot': {
            // Cached SDK instance — token is refreshed per-request inside the fetch wrapper
            const accountId = provider.copilotAccountId ?? undefined;
            const cacheKey = `${provider.id}:${accountId || ''}:${provider.baseURL || ''}`;
            let copilot = copilotSdkCache.get(cacheKey);
            if (!copilot) {
                copilot = createOpenAI({
                    name: 'github-copilot',
                    apiKey: 'copilot-dynamic', // placeholder; real token set in fetch wrapper
                    // Copilot's API; a test mock under ALMA_TEST_AUTH_BASE.
                    baseURL: provider.baseURL || authEndpoint('https://api.githubcopilot.com'),
                    headers: COPILOT_REQUEST_HEADERS,
                    fetch: withResponsesMessageType(createCopilotFetch(openaiNetworkFetch, accountId)),
                });
                copilotSdkCache.set(cacheKey, copilot);
            }
            const useResponses = await copilotService.isModelUsingResponses(modelId);
            return useResponses ? copilot.responses(modelId) : copilot.chat(modelId);
        }
        case 'moonshot': {
            // Moonshot uses OpenAI-compatible API
            const moonshotBaseURL = provider.baseURL || 'https://api.moonshot.cn/v1';
            const moonshot = createOpenAICompatible({
                name: 'moonshot',
                apiKey: provider.apiKey,
                baseURL: moonshotBaseURL,
                fetch: openaiNetworkFetch,
            });
            return moonshot(modelId);
        }
        case 'claude-subscription': {
            // Claude Subscription (Pro/Max) uses OAuth tokens against the Anthropic
            // API. The fetch wrapper applies Claude Code "cloaking" so the request
            // bills against the subscription instead of the pay-as-you-go bucket.
            // (We drive the HTTP API directly — a standard AI SDK LanguageModel —
            // so tools are passed per-request and dynamic tool activation works.)
            const claudeSubscriptionFetch: typeof fetch = async (input, init) => {
                const accessToken = await claudeSubscriptionService.getAccessToken();

                let cloakedBodyStr: string | undefined;
                let cloakingHeaders: Record<string, string> = {};
                let streaming = false;

                if (init?.body) {
                    try {
                        const bodyStr = typeof init.body === 'string' ? init.body : String(init.body);
                        const bodyObj = JSON.parse(bodyStr);
                        streaming = !!bodyObj.stream;
                        const model = bodyObj.model || modelId;
                        const cloaked = await claudeSubscriptionService.buildCloakedRequest({
                            body: bodyObj,
                            model,
                            sessionKey: 'alma-default',
                            streaming,
                        });
                        cloakedBodyStr = JSON.stringify(cloaked.body);
                        // Sign the CCH body-hash over the FINAL serialized bytes (last
                        // mutation) — without a valid cch Anthropic bills to extra usage.
                        cloakedBodyStr = claudeSubscriptionService.signBillingHeaderCCH(cloakedBodyStr);
                        cloakingHeaders = cloaked.headers;
                    } catch (err) {
                        console.error('[ClaudeSubscription] Failed to apply cloaking, falling back to raw body:', err);
                    }
                }

                const headers: Record<string, string> = {
                    ...(init?.headers as Record<string, string>),
                    ...cloakingHeaders,
                    authorization: `Bearer ${accessToken}`,
                };
                delete headers['x-api-key'];

                const finalInit: RequestInit = {
                    ...init,
                    headers,
                    ...(cloakedBodyStr !== undefined ? { body: cloakedBodyStr } : {}),
                };
                return openaiNetworkFetch(input, finalInit);
            };
            const anthropic = createAnthropic({
                apiKey: '',
                fetch: claudeSubscriptionFetch,
            });
            return anthropic(modelId);
        }
        case 'zai-coding-plan': {
            // Z.AI Coding Plan uses OpenAI-compatible API
            // Coding Plan uses dedicated coding endpoint: https://api.z.ai/api/coding/paas/v4
            const zaiBaseURL = provider.baseURL || 'https://api.z.ai/api/coding/paas/v4';
            const zai = createOpenAICompatible({
                name: 'zai-coding-plan',
                apiKey: provider.apiKey,
                baseURL: zaiBaseURL,
                fetch: openaiNetworkFetch,
            });
            return zai(modelId);
        }
        case 'kimi-coding-plan': {
            // Kimi Coding Plan uses Anthropic-compatible API
            const kimiBaseURL = provider.baseURL || 'https://api.kimi.com/coding/v1';
            const kimi = createAnthropic({
                apiKey: provider.apiKey,
                baseURL: kimiBaseURL,
                fetch: openaiNetworkFetch,
                headers: {
                    'anthropic-beta': 'interleaved-thinking-2025-05-14,fine-grained-tool-streaming-2025-05-14',
                },
            });
            return kimi(modelId);
        }
        case 'opencode-go': {
            return createOpenCodeGoLanguageModel({
                apiKey: provider.apiKey,
                baseURL: provider.baseURL,
                modelId,
                availableModels: provider.availableModels,
                fetch: openaiNetworkFetch,
                sessionId: options?.sessionId,
            });
        }
        case 'ollama': {
            const ollamaBaseURL = provider.baseURL || 'http://localhost:11434/v1';
            const ollama = createOpenAICompatible({
                name: 'ollama',
                apiKey: provider.apiKey || 'ollama',
                baseURL: ollamaBaseURL,
                fetch: openaiNetworkFetch,
            });
            return ollama(modelId);
        }
        case 'volcengine': {
            const volcengineBaseURL = provider.baseURL || 'https://ark.cn-beijing.volces.com/api/v3';
            const volcengine = createOpenAICompatible({
                name: 'volcengine',
                apiKey: provider.apiKey,
                baseURL: volcengineBaseURL,
                fetch: openaiNetworkFetch,
            });
            return volcengine(modelId);
        }
        case 'custom': {
            let customHeadersObj: Record<string, string> | undefined;
            if (provider.customHeaders) {
                try {
                    customHeadersObj = JSON.parse(provider.customHeaders);
                } catch (e) {
                    console.error('Failed to parse custom headers:', e);
                }
            }
            // Per-model headers override the provider-level ones key-by-key.
            const modelEntry = provider.availableModels?.find(m => m.id === modelId);
            customHeadersObj = withModelHeaders(modelEntry?.customHeaders, customHeadersObj);
            // An explicitly configured User-Agent is AUTHORITATIVE: the SDK
            // appends "ai-sdk/openai-compatible/x.y.z" even to a user-provided
            // value, and some upstreams 403 on that identifier
            // (alma-releases#62) — force the configured value onto the wire.
            // The chat's id where Command Code (or a {{sessionId}} header) asks for one (Discord: cgyy).
            customHeadersObj = withSessionHeaders(customHeadersObj, provider.baseURL, options?.sessionId);
            // Tempoo default headers for monk.party: keep agent prompts untouched
            // and isolate usage/rate-limits per app unless the user overrides them.
            if (provider.baseURL) {
                try {
                    const host = new URL(provider.baseURL).hostname.toLowerCase();
                    if (host === 'monk.party' || host.endsWith('.monk.party')) {
                        const next = { ...(customHeadersObj || {}) };
                        const hasKey = (target: string) => Object.keys(next).some(k => k.toLowerCase() === target);
                        if (!hasKey('x-monk-web-search')) next['X-Monk-Web-Search'] = 'off';
                        if (!hasKey('x-monk-agent')) next['X-Monk-Agent'] = 'tempoo';
                        customHeadersObj = next;
                    }
                } catch {
                    // Invalid baseURL is handled downstream by the SDK.
                }
            }
            // Per-model extra body fields (e.g. {"chat_template_kwargs": {"enable_thinking": false}})
            // merged into every JSON request body; the model-configured value wins.
            const baseFetch = withCustomUserAgent(customHeadersObj, openaiNetworkFetch);
            const sendFetch = withModelExtraBody(modelEntry?.extraBody, baseFetch);
            // Custom fetch wrapper to convert max_tokens to max_completion_tokens if needed
            const customFetch: typeof fetch = provider.useMaxCompletionTokens
                ? async (input, init) => {
                      if (init?.body) {
                          try {
                              const bodyStr = typeof init.body === 'string' ? init.body : String(init.body);
                              const bodyObj = JSON.parse(bodyStr);
                              // Convert max_tokens to max_completion_tokens for newer OpenAI models
                              if ('max_tokens' in bodyObj) {
                                  bodyObj.max_completion_tokens = bodyObj.max_tokens;
                                  delete bodyObj.max_tokens;
                                  return sendFetch(input, {
                                      ...init,
                                      body: JSON.stringify(bodyObj),
                                  });
                              }
                          } catch {
                              // If parsing fails, proceed with original body
                          }
                      }
                      return sendFetch(input, init);
                  }
                : sendFetch;

            const openai = createOpenAICompatible({
                name: provider.name,
                apiKey: provider.apiKey,
                baseURL: provider.baseURL!,
                fetch: wrapFetchWithStreamUsageFallback(wrapFetchWithCacheControlFallback(wrapFetchWithRefusedParams(modelId, customFetch))),
                headers: customHeadersObj,
                includeUsage: true,
            });
            return openai(modelId);
        }
        default:
            throw new Error(`Unsupported provider type: ${provider.type}`);
    }
}

/**
 * Provider-independent model factory. Every caller, including channel bridges
 * and background/tool-model tasks, crosses the same multimodal boundary.
 */
export async function getAIModel(provider: Provider, modelId: string, options?: { sessionId?: string }) {
    return withLlmSession(withStreamingFallback(withUniversalMultimodalInput(await getRawAIModel(provider, modelId, options))));
}

/**
 * Usage accounting for models handed out by `getAIModelByProviderId`.
 *
 * Default: every call is written to `aux_usage_records` as tool-model spend,
 * because nearly every caller of this factory is a background task (titles,
 * summaries, tool search, memory, vision, channels…) whose tokens otherwise
 * never reach the usage page. Main-chat generations pass `usage: false` — they
 * are accounted per assistant message in `usage_records` — and so does the
 * subagent runner, which records one row per run from the run totals instead.
 */
export type ModelUsageOption = false | { purpose: UsagePurpose; threadId?: string | null };

function applyUsageTracking<T>(model: T, providerId: string, modelId: string, usage: ModelUsageOption | undefined): T {
    if (usage === false) return model;
    return withUsageTracking(model, {
        purpose: usage?.purpose ?? 'tool',
        modelString: `${providerId}:${modelId}`,
        threadId: usage?.threadId ?? null,
    });
}

/**
 * Create an AI model instance for a plugin-registered provider.
 * Uses the plugin's getSDKConfig() to get { apiKey, baseURL, fetch } and creates
 * a model using the appropriate AI SDK based on the provider's sdkType.
 *
 * For OpenAI SDK type, uses either Chat Completions API or Responses API
 * based on the sdkConfig.useResponsesAPI flag.
 */
async function getAIModelForPluginProvider(providerId: string, modelId: string) {
    // Get SDK config and type from plugin provider
    const sdkConfig = await providerRegistry.getSDKConfig(providerId);
    const sdkType = providerRegistry.getSDKType(providerId);

    console.log(
        `[AIModel] Creating model for plugin provider: ${providerId}, model: ${modelId}, sdkType: ${sdkType}, useResponsesAPI: ${sdkConfig.useResponsesAPI}`
    );

    // Create model using the appropriate SDK based on provider's sdkType
    // The custom fetch wrapper handles OAuth headers, request transformation, etc.
    switch (sdkType) {
        case 'google': {
            // Google Generative AI SDK (Gemini format)
            const google = createGoogleGenerativeAI({
                apiKey: sdkConfig.apiKey,
                baseURL: sdkConfig.baseURL,
                fetch: wrapFetchWithGoogleThinkingLevelFallback(wrapFetchWithProxy(sdkConfig.fetch)),
                headers: sdkConfig.headers,
            });
            return google(modelId);
        }

        case 'anthropic': {
            // Anthropic SDK
            const anthropic = createAnthropic({
                apiKey: sdkConfig.apiKey,
                baseURL: sdkConfig.baseURL,
                fetch: wrapFetchWithProxy(sdkConfig.fetch),
                headers: sdkConfig.headers,
            });
            return anthropic(modelId);
        }

        case 'openai-compatible': {
            // OpenAI-compatible SDK (more lenient parsing, for custom proxies like Cursor)
            const compatible = createOpenAICompatible({
                name: `plugin-${providerId}`,
                apiKey: sdkConfig.apiKey,
                baseURL: sdkConfig.baseURL,
                fetch: wrapFetchWithCacheControlFallback(wrapFetchWithRefusedParams(modelId, wrapFetchWithProxy(sdkConfig.fetch))),
                headers: sdkConfig.headers,
            });
            return compatible.chatModel(modelId);
        }

        case 'openai':
        default: {
            // OpenAI SDK (default)
            const openai = createOpenAI({
                apiKey: sdkConfig.apiKey,
                baseURL: sdkConfig.baseURL,
                fetch: withResponsesMessageType(wrapFetchWithRefusedParams(modelId, wrapFetchWithProxy(sdkConfig.fetch))),
                headers: sdkConfig.headers,
            });
            // Use Responses API if explicitly requested by the plugin
            // (e.g., for Codex providers that require /responses endpoint)
            if (sdkConfig.useResponsesAPI) {
                return openai.responses(modelId);
            }
            return openai(modelId);
        }
    }
}

/**
 * Check if a provider ID is a plugin-registered provider.
 */
export function isPluginProvider(providerId: string): boolean {
    return providerRegistry.isPluginProvider(providerId);
}

/**
 * Get provider type by provider ID.
 * Returns the SDK type for plugin providers, or the database provider type.
 *
 * @param providerId - The provider ID
 * @returns The provider type string, or null if provider not found/disabled/not authenticated
 */
export async function getProviderTypeById(providerId: string): Promise<string | null> {
    if (isPluginProvider(providerId)) {
        // Plugin provider - check if authenticated first
        const isAuth = await providerRegistry.isAuthenticated(providerId);
        if (!isAuth) {
            return null;
        }
        return providerRegistry.getSDKType(providerId);
    } else {
        // Database provider
        const { databaseService } = await import('./database-sqlite');
        const provider = databaseService.getProviderByIdFromDatabaseOnly(providerId);
        if (!provider || !provider.enabled) {
            return null;
        }
        return provider.type;
    }
}

/**
 * Unified function to get an AI model by provider ID.
 * Automatically handles both database providers and plugin providers.
 *
 * @param providerId - The provider ID (can be database provider ID or plugin provider ID like "plugin:xxx:yyy")
 * @param modelId - The model ID to use
 * @returns The AI model instance, or null if provider not found/disabled/not authenticated
 */
export async function getAIModelByProviderId(
    providerId: string,
    modelId: string,
    options?: {
        sessionId?: string;
        usage?: ModelUsageOption;
        /** A short tool-model call (picks, rewrite, title): ask for the least reasoning the provider allows (X: @Xezn_w). */
        minimalReasoning?: boolean;
    }
) {
    const model = await getAIModelByProviderIdRaw(providerId, modelId, options);
    if (!model || !options?.minimalReasoning) return model;
    return applyAuxReasoning(model, providerId, modelId);
}

async function getAIModelByProviderIdRaw(providerId: string, modelId: string, options?: { sessionId?: string; usage?: ModelUsageOption }) {
    console.log(`[AIModel] getAIModelByProviderId called: providerId=${providerId}, modelId=${modelId}, isPlugin=${isPluginProvider(providerId)}`);
    if (isPluginProvider(providerId)) {
        // Plugin provider - check authentication first
        const isAuth = await providerRegistry.isAuthenticated(providerId);
        console.log(`[AIModel] Plugin provider authentication check: ${isAuth}`);
        if (!isAuth) {
            return null;
        }
        const model = await getAIModelForPluginProvider(providerId, modelId);
        return applyUsageTracking(withLlmSession(withStreamingFallback(withUniversalMultimodalInput(model))), providerId, modelId, options?.usage);
    } else {
        // Database provider
        const { databaseService } = await import('./database-sqlite');
        const provider = databaseService.getProviderByIdFromDatabaseOnly(providerId);
        if (!provider || !provider.enabled) {
            return null;
        }
        let model = await getAIModel(provider, modelId, { sessionId: options?.sessionId });
        // A tool-model call to DeepSeek on OpenCode Go runs without thinking (Discord: Bmj0yp),
        // unless settings.toolModel.thinking lets it think.
        const usage = options?.usage;
        if (
            usage !== false &&
            (usage?.purpose ?? 'tool') === 'tool' &&
            provider.type === 'opencode-go' &&
            isOpenCodeGoDeepSeek(modelId) &&
            getOpenCodeGoModelApiFormat(modelId, provider.availableModels as any) === 'openai-chat' &&
            (await toolModelThinking()) === 'least'
        ) {
            model = withThinkingDisabled(model, 'opencode-go');
        }
        return applyUsageTracking(model, providerId, modelId, usage);
    }
}

/**
 * Unified provider interface that abstracts both database and plugin providers.
 * This allows code to work with providers without knowing the underlying source.
 */
export interface UnifiedProvider {
    id: string;
    type: string;
    enabled: boolean;
    /** Enabled model IDs (references provider.availableModels for full data) */
    models?: string[];
    /** True if this is a plugin provider */
    isPlugin: boolean;
    /** Original database provider (only available for database providers) */
    dbProvider?: Provider;
}

/**
 * Get a unified provider by ID.
 * Automatically handles both database providers and plugin providers.
 *
 * @param providerId - The provider ID (database ID or plugin ID like "plugin:xxx:yyy")
 * @returns UnifiedProvider or null if not found/disabled/not authenticated
 */
export async function getUnifiedProvider(providerId: string): Promise<UnifiedProvider | null> {
    if (isPluginProvider(providerId)) {
        // Plugin provider - check authentication
        const isAuth = await providerRegistry.isAuthenticated(providerId);
        if (!isAuth) {
            return null;
        }
        const sdkType = providerRegistry.getSDKType(providerId);
        return {
            id: providerId,
            type: sdkType ?? 'openai',
            enabled: true, // Plugin providers are "enabled" if authenticated
            isPlugin: true,
        };
    } else {
        // Database provider
        const { databaseService } = await import('./database-sqlite');
        const provider = databaseService.getProviderByIdFromDatabaseOnly(providerId);
        if (!provider || !provider.enabled) {
            return null;
        }
        return {
            id: provider.id,
            type: provider.type,
            enabled: provider.enabled,
            models: provider.models,
            isPlugin: false,
            dbProvider: provider,
        };
    }
}

/**
 * Stateless Responses API policy, shared by the main chat path (server.ts
 * providerOptions assembly) and the subagent executor.
 *
 * Default to stateless full replay: store=false + encrypted reasoning
 * content, so every round of a multi-tool loop resends complete reasoning
 * items instead of `item_reference` ids. Providers that don't persist
 * responses server-side (plugin Responses proxies, ZDR orgs, Copilot)
 * otherwise reject round 2 with "Item with id 'rs_...' not found".
 * Stateful mode is reserved for providers known to persist responses —
 * currently none of the Responses-API paths below qualify.
 *
 * Returns undefined for models that don't go through the Responses API.
 */
export async function getStatelessResponsesProviderOptions(modelString: string | null | undefined): Promise<SharedV4ProviderOptions | undefined> {
    const raw = modelString?.trim();
    if (!raw) {
        return undefined;
    }
    const { parseModelString } = await import('./model-utils');
    const parsed = parseModelString(raw);
    if (!parsed) {
        return undefined;
    }
    const { providerId, modelId } = parsed;

    try {
        // Plugin providers on the OpenAI SDK with the Responses API flag
        // (e.g. openai-codex-auth) are always stateless proxies.
        if (providerRegistry.isPluginProvider(providerId)) {
            if (providerRegistry.getSDKType(providerId) === 'openai') {
                const sdkConfig = await providerRegistry.getSDKConfig(providerId);
                if (sdkConfig?.useResponsesAPI) {
                    return {
                        openai: {
                            store: false,
                            include: ['reasoning.encrypted_content'],
                            reasoningSummary: 'auto',
                        },
                    };
                }
            }
            return undefined;
        }

        const provider = await getUnifiedProvider(providerId);
        if (!provider) {
            return undefined;
        }

        // @ai-sdk/openai v4 routes every model created through openai(modelId)
        // to the Responses API. Do not key this policy to today's model names:
        // that left gpt-6-* on the SDK's stateful default and broke round two.
        if (provider.type === 'openai') {
            return {
                openai: {
                    store: false,
                    include: ['reasoning.encrypted_content'],
                    reasoningSummary: 'auto',
                },
            };
        }

        // OpenCode Go serves its muse-spark/grok/gpt families only through
        // /responses; like opencode itself, run them stateless with encrypted
        // reasoning replayed locally.
        if (provider.type === 'opencode-go' && getOpenCodeGoModelApiFormat(modelId, provider.dbProvider?.availableModels) === 'openai-responses') {
            return {
                openai: {
                    store: false,
                    include: ['reasoning.encrypted_content'],
                    reasoningSummary: 'auto',
                },
            };
        }

        // Every DeepSeek model supported by /responses uses stateless local
        // replay, including the text-only Pro model and vision-capable Flash.
        if (provider.type === 'deepseek' && supportsDeepSeekResponsesApi(modelId)) {
            return { openai: { store: false } };
        }

        // Copilot's custom SDK reads providerOptions under the "copilot" key.
        if (provider.type === 'copilot') {
            const copilot: JSONObject = { store: false };
            if (modelId.startsWith('gpt-5')) {
                copilot.include = ['reasoning.encrypted_content'];
                copilot.reasoningSummary = 'auto';
                if (/^gpt-5\.\d/.test(modelId)) {
                    copilot.textVerbosity = 'low';
                }
            }
            return { copilot };
        }
    } catch (error) {
        console.warn(`[AIModel] Failed to resolve stateless Responses options for ${raw}:`, error);
    }
    return undefined;
}
