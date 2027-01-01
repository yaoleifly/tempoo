/**
 * Capability hints an OpenAI-compatible gateway puts on its own /models list.
 *
 * Custom providers used to keep only each item's `id` and look the rest up on
 * models.dev, which does not know a gateway's own model names — so a gateway
 * such as magpie (`reasoning: true`, `supported_reasoning_levels`) or LiteLLM
 * served models with no thinking-effort control and a guessed context window.
 * The gateway describes the endpoint Alma actually talks to, so what it says
 * wins over the lookup. A hint that is absent (or a `reasoning: false`, which
 * many gateways emit when they simply do not know) never takes a capability away.
 */
import type { ModelCapabilities } from './model-capabilities';
import { atMagpieGateway } from './provider-icon';

/**
 * Magpie lists the image models it draws with (gpt-image-*, seedream, …) only
 * to a client that asks for them with this header, as `kind: "image"` items;
 * without it the list holds chat models alone, so a search for "gpt image" in
 * the Magpie provider found nothing.
 */
export const MAGPIE_DRAWERS_HEADER = 'X-Magpie-Drawers';

/** A provider that is Magpie: its card (id "magpie"), its local gateway, or a Magpie gateway key. */
export function isMagpieProvider(p: { id?: string | null; baseURL?: string | null; apiKey?: string | null } | null | undefined): boolean {
    if (!p) return false;
    return p.id === 'magpie' || atMagpieGateway(p.baseURL) || (typeof p.apiKey === 'string' && p.apiKey.trim().startsWith('sk-magpie-'));
}

/** The extra headers a /models fetch sends to a provider that is Magpie (here, or another one's gateway key). */
export function gatewayListHeaders(p: { id?: string | null; baseURL?: string | null; apiKey?: string | null }): Record<string, string> {
    return isMagpieProvider(p) ? { [MAGPIE_DRAWERS_HEADER]: '1' } : {};
}

/** An item from Magpie's /v1/models, wherever it runs: every one carries Magpie's own label fields. */
export function isMagpieItem(item: unknown): boolean {
    if (!item || typeof item !== 'object') return false;
    const m = item as Record<string, unknown>;
    return typeof m.magpie_by === 'string' || typeof m.magpie_label === 'string';
}

/**
 * Display name a gateway attaches to a /models item (Magpie's `magpie_label`,
 * or `name` / `display_name` / `displayName`), falling back to `fallbackId`.
 * Prefers a human label that differs from the raw ID when available.
 */
export function gatewayModelName(item: unknown, fallbackId: string): string {
    if (!item || typeof item !== 'object') return fallbackId;
    const m = item as Record<string, unknown>;
    const label = typeof m.magpie_label === 'string' ? m.magpie_label.trim() : '';
    if (label) return label;
    for (const key of ['name', 'display_name', 'displayName'] as const) {
        const v = m[key];
        if (typeof v === 'string') {
            const trimmed = v.trim();
            if (trimmed && trimmed !== fallbackId) return trimmed;
        }
    }
    return fallbackId;
}

/** The kinds of input a gateway item takes: `modalities.input` (Magpie, models.dev) or OpenRouter's `input_modalities`. */
function inputModalities(m: Record<string, unknown>): unknown[] | undefined {
    const raw = (m.modalities as { input?: unknown } | undefined)?.input ?? m.input_modalities;
    return Array.isArray(raw) ? raw : undefined;
}

/** The item says the model takes tools: models.dev's `tool_call` or OpenRouter's `supported_parameters`. */
function saysTakesTools(m: Record<string, unknown>): boolean {
    return m.tool_call === true || (Array.isArray(m.supported_parameters) && m.supported_parameters.includes('tools'));
}

/**
 * The first model of each id. Magpie asked with X-Magpie-Drawers lists a model
 * that both chats and draws (Nano Banana) twice under one id — a chat item,
 * then a `kind: "image"` one — so it was stored twice: two rows of one name in
 * the provider's list, and only one of them toggled (X: @iamforu_).
 */
export function firstOfEachId<T extends { id: string }>(models: T[]): T[] {
    const seen = new Set<string>();
    return models.filter(m => !seen.has(m.id) && !!seen.add(m.id));
}

/** A gateway item that draws: Magpie's `kind: "image"`, or output modalities holding image. */
function drawsImages(m: Record<string, unknown>): boolean {
    if (m.kind === 'image') return true;
    const out = (m.modalities as { output?: unknown } | undefined)?.output ?? m.output_modalities;
    return Array.isArray(out) && out.includes('image');
}

/** A gateway item that embeds, for /embeddings and not chat: Magpie's `kind: "embedding"`. */
export function embeds(m: object): boolean {
    return (m as { kind?: unknown }).kind === 'embedding';
}

/** The levels the composer knows, low → high; anything else a gateway lists is dropped. */
const KNOWN_LEVELS = ['low', 'medium', 'high', 'xhigh', 'max', 'persistent'];

function positive(...values: unknown[]): number | undefined {
    for (const v of values) if (typeof v === 'number' && Number.isFinite(v) && v > 0) return v;
    return undefined;
}

/** `["low","high"]` or Codex-style `[{ effort: "low" }, …]`. */
export function levelsOf(raw: unknown): string[] {
    if (!Array.isArray(raw)) return [];
    const listed = new Set(
        raw
            .map(l => (typeof l === 'string' ? l : l && typeof l === 'object' ? (l as { effort?: unknown }).effort : undefined))
            .filter((l): l is string => typeof l === 'string')
    );
    return KNOWN_LEVELS.filter(l => listed.has(l));
}

/** `["priority"]` or Codex-style `[{ id: "priority" }, …]` (magpie's `service_tiers`). */
export function tiersOf(raw: unknown): string[] {
    if (!Array.isArray(raw)) return [];
    const out: string[] = [];
    for (const t of raw) {
        const id = typeof t === 'string' ? t : t && typeof t === 'object' ? (t as { id?: unknown }).id : undefined;
        if (typeof id === 'string' && id && !out.includes(id)) out.push(id);
    }
    return out;
}

/**
 * What Magpie says of a chat model's tools and image input. A routing group
 * (`group/hydrogen`) is named by the user, so neither models.dev nor the name
 * inference knows it: it fell back to no native tools — Alma wrapped it in the
 * XML tool middleware and never sent Magpie `tools` — and to no vision, while
 * Magpie listed it with `tool_call: true`, `supported_parameters: ["tools", …]`
 * and image input (X: @iamforu_). Magpie takes tools for every chat model it
 * lists (a call written as text is read back as one), so a Magpie chat model
 * whose tool support nothing stated (an older Magpie lists no `tool_call`)
 * takes them too; only an explicit `tool_call: false` or a known `false` keeps
 * the middleware. Vision follows the item's own input modalities.
 */
function magpieToolAndVisionHints(base: ModelCapabilities, m: Record<string, unknown>): ModelCapabilities {
    if (drawsImages(m) || embeds(m) || base.imageOutput === true) return base;
    let next = base;
    const toolsSaid = saysTakesTools(m);
    if (toolsSaid || (m.tool_call !== false && base.functionCalling === undefined)) {
        next = { ...next, functionCalling: true };
        delete next.functionCallingViaXml;
    }
    if (inputModalities(m)?.includes('image')) next = { ...next, vision: true };
    return next;
}

export function applyGatewayModelHints(base: ModelCapabilities, item: unknown, opts?: { magpie?: boolean }): ModelCapabilities {
    if (!item || typeof item !== 'object') return base;
    const m = item as Record<string, unknown>;
    if (opts?.magpie || isMagpieItem(m)) base = magpieToolAndVisionHints(base, m);
    const levels = levelsOf(m.supported_reasoning_levels ?? m.reasoning_levels);
    const reasoning = base.reasoning === true || m.reasoning === true || m.supports_reasoning === true || levels.length > 0;
    const contextWindow = positive(m.context_window, m.context_length, m.max_input_tokens, m.max_context_length);
    const maxOutputTokens = positive(m.max_output_tokens, m.max_completion_tokens);
    // 'priority' puts Fast in the composer (Discord: Lifesign).
    const serviceTiers = tiersOf(m.service_tiers);
    // An image model is sent to /images/generations, not chat.
    const imageOutput = drawsImages(m);
    return {
        ...base,
        ...(reasoning ? { reasoning: true } : {}),
        ...(levels.length > 0 ? { reasoningLevels: levels } : {}),
        ...(contextWindow ? { contextWindow } : {}),
        ...(maxOutputTokens ? { maxOutputTokens } : {}),
        ...(serviceTiers.length > 0 ? { serviceTiers } : {}),
        ...(imageOutput ? { imageOutput: true } : {}),
        // One that embeds is sent to /embeddings: memory picks from these.
        ...(embeds(m) ? { embedding: true } : {}),
    };
}

/**
 * The API a custom provider's model is best sent on, as a gateway's /models
 * item tells it, or undefined for the provider's own format.
 *
 * Magpie lists `native_endpoints` per model: the APIs a request for it passes
 * straight through on (any other is translated). The Magpie preset is a
 * Chat Completions provider, so a Codex, Grok or Copilot GPT model that
 * speaks only Responses had every request turned from chat into Responses
 * and back by Magpie (X: @NotForPenny). Such a model goes on Responses; so
 * does an OpenAI model that takes both, as Alma's OpenAI provider always
 * sends Responses. A model that takes chat as it is otherwise (DeepSeek,
 * Kimi …) stays on chat.
 *
 * Magpie tells no native_endpoints of a routing group (auto/gpt-6.1), nor of
 * anything to a caller with a gateway key. Such a model goes by its name:
 * an OpenAI one on Responses, which Magpie takes for every chat model and
 * translates for a provider that has only chat (X: @fuer9981). `magpie` is
 * whether the provider is Magpie; an item with its label fields says so too.
 */
export function gatewayModelApiFormat(item: unknown, opts?: { magpie?: boolean }): 'openai-responses' | undefined {
    if (!item || typeof item !== 'object') return undefined;
    const m = item as Record<string, unknown>;
    const bare = typeof m.id === 'string' ? m.id.slice(m.id.lastIndexOf('/') + 1).toLowerCase() : '';
    const openAIs = OPENAI_OWN_MODEL.test(bare) && !bare.startsWith('gpt-oss');
    if (m.native_endpoints === undefined && (opts?.magpie || isMagpieItem(m))) {
        const chats = m.kind === undefined || m.kind === 'chat';
        return openAIs && chats && !drawsOnly(bare) ? 'openai-responses' : undefined;
    }
    const native = Array.isArray(m.native_endpoints) ? m.native_endpoints.filter((e): e is string => typeof e === 'string') : [];
    const takes = (path: string) => native.some(e => e.replace(/\/+$/, '').endsWith(path));
    if (!takes('/responses')) return undefined;
    if (!takes('/chat/completions')) return 'openai-responses';
    return openAIs ? 'openai-responses' : undefined;
}

/** OpenAI's own model names (gpt-5.5, o3, chatgpt-4o-latest, codex-mini …). */
const OPENAI_OWN_MODEL = /^(gpt-|o\d|chatgpt-|chat-latest|codex-)/;

/** An OpenAI model that has the images API alone (gpt-image-2, chatgpt-image-latest). */
const drawsOnly = (bare: string) => /^(gpt|chatgpt)-image/.test(bare);

/**
 * A custom provider's API for one model: the provider's format (apiFormat,
 * else isResponseAPI's), raised to Responses for a model its gateway passes
 * Responses through for (gatewayModelApiFormat, stored on the model). Only
 * chat is raised: an Anthropic or Responses provider stays as the user set it.
 */
export function resolveCustomApiFormat(
    provider: { apiFormat?: string | null; isResponseAPI?: boolean | null; availableModels?: unknown },
    modelId: string
): string {
    const format = provider.apiFormat || (provider.isResponseAPI ? 'openai-responses' : 'openai-chat');
    if (format !== 'openai-chat' || !Array.isArray(provider.availableModels)) return format;
    const model = provider.availableModels.find(m => m && typeof m === 'object' && (m as { id?: unknown }).id === modelId) as { apiFormat?: unknown } | undefined;
    return model?.apiFormat === 'openai-responses' ? 'openai-responses' : format;
}
