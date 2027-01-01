/**
 * Keeps the limits a gateway reports for its models (context window, reply
 * limit) current on the models a provider already has.
 *
 * A model's capabilities are stored once, when it is added from the provider's
 * /models list, and nothing read the list again. A gateway such as magpie can
 * change a model's window afterwards (a group given `context=500000`, a
 * catalog that first carried models.dev's 1.05M for a new model), and Alma
 * kept budgeting against the old number: a codex/gpt-6.1-sol thread grew to
 * 622K against a 500K window before compaction ever started, and every turn
 * after that crawled.
 *
 * Only the two numbers change, and only when the gateway states them; the
 * user's own overrides live in `capabilityOverrides` and are never touched.
 * A custom provider's models also keep the API the gateway passes through
 * for them (gatewayModelApiFormat), so a Magpie model that speaks only
 * Responses goes on Responses without the models being fetched again.
 */
import { databaseService } from './database-sqlite';
import type { StoredProviderModel } from './database-schema';
import { gatewayListHeaders, gatewayModelApiFormat, isMagpieProvider, levelsOf, tiersOf } from './gateway-model-hints';
import { addMagpieEmbedders, embeddingItems, embeddingListUrl, listedByMagpie, storedEmbeds } from './magpie-embedders';
import { networkFetch } from './network';

function positive(...values: unknown[]): number | undefined {
    for (const v of values) if (typeof v === 'number' && Number.isFinite(v) && v > 0) return v;
    return undefined;
}

/**
 * The stored models with the gateway's current limits applied, or null when
 * nothing changed. apiFormats (a custom provider in an OpenAI format) also
 * sets each model's apiFormat to gatewayModelApiFormat's, or drops a
 * Responses one the gateway no longer passes through. magpie: the provider
 * is Magpie, for a list that doesn't say so.
 */
export function applyGatewayLimits(stored: StoredProviderModel[], items: unknown[], apiFormats = false, magpie = false): StoredProviderModel[] | null {
    const byId = new Map<string, Record<string, unknown>>();
    for (const item of items) {
        if (item && typeof item === 'object' && typeof (item as { id?: unknown }).id === 'string') {
            const id = (item as { id: string }).id;
            // Magpie with X-Magpie-Drawers lists a dual-mode chat+image model twice
            // (chat item first, kind: "image" second); keep the first item so the
            // bare image entry does not clobber limits, service_tiers, or apiFormat.
            if (!byId.has(id)) byId.set(id, item as Record<string, unknown>);
        }
    }
    let changed = false;
    const next = stored.map(model => {
        const item = model && typeof model.id === 'string' ? byId.get(model.id) : undefined;
        if (!item) return model;
        const contextWindow = positive(item.context_window, item.context_length, item.max_input_tokens, item.max_context_length);
        const maxOutputTokens = positive(item.max_output_tokens, item.max_completion_tokens);
        const caps = { ...(model.capabilities || {}) };
        let modelChanged = false;
        if (contextWindow && caps.contextWindow !== contextWindow) {
            caps.contextWindow = contextWindow;
            modelChanged = true;
        }
        if (maxOutputTokens && caps.maxOutputTokens !== maxOutputTokens) {
            caps.maxOutputTokens = maxOutputTokens;
            modelChanged = true;
        }
        // Fast: a model added before Alma read service_tiers had none stored,
        // so the composer offered no Fast for it and /fast said it had none (Discord: Sloan).
        const serviceTiers = tiersOf(item.service_tiers);
        if (serviceTiers.length > 0 && JSON.stringify(caps.serviceTiers ?? null) !== JSON.stringify(serviceTiers)) {
            caps.serviceTiers = serviceTiers;
            modelChanged = true;
        }
        // Thinking levels: a model added before the gateway or Alma knew a level
        // kept the list it was added with, so GPT-6.3 Astra never offered
        // Persistent until its models were fetched again by hand (Discord: BakaFT).
        const levels = levelsOf(item.supported_reasoning_levels ?? item.reasoning_levels);
        if (levels.length > 0 && JSON.stringify(caps.reasoningLevels ?? null) !== JSON.stringify(levels)) {
            caps.reasoningLevels = levels;
            caps.reasoning = true;
            modelChanged = true;
        }
        let out: StoredProviderModel = model;
        if (apiFormats) {
            const want = gatewayModelApiFormat(item, { magpie });
            if (want && model.apiFormat !== want) {
                out = { ...model, apiFormat: want };
            } else if (!want && model.apiFormat === 'openai-responses') {
                out = { ...model };
                delete out.apiFormat;
            }
        }
        if (!modelChanged && out === model) return model;
        changed = true;
        return modelChanged ? { ...out, capabilities: caps } : out;
    });
    return changed ? next : null;
}

/**
 * The stored models without those Magpie no longer lists, or null when every
 * one is still there. A provider removed or changed in Magpie left its models
 * in Alma's list, and each had to be switched off by hand (Discord:
 * xiaoyumuxi). A model added by hand stays, and an empty list proves nothing
 * (Magpie starting, or not signed in), so it drops nothing. Nor does a short
 * list, right after a start, say a model is gone for good, and what the user
 * set on one (its context window) went with it: a model with settings of its
 * own stays (Discord: Blues). `items` are its chat models, `embedding` the
 * ones it embeds with, asked for apart: when none came back, the stored ones
 * that embed stay.
 */
export function dropGoneMagpieModels(
    stored: StoredProviderModel[],
    items: unknown[],
    embedding: unknown[] = []
): StoredProviderModel[] | null {
    if (items.length === 0) return null;
    const listed = new Set<string>();
    for (const item of [...items, ...embedding]) {
        const id = item && typeof item === 'object' ? (item as { id?: unknown }).id : undefined;
        if (typeof id === 'string') listed.add(id);
    }
    if (listed.size === 0) return null;
    const next = stored.filter(
        m =>
            !m ||
            m.isManual === true ||
            typeof m.id !== 'string' ||
            listed.has(m.id) ||
            hasOwnSettings(m) ||
            (embedding.length === 0 && storedEmbeds(m))
    );
    return next.length === stored.length || next.length === 0 ? null : next;
}

/** The user set something on this model itself, which a fetch never does. */
function hasOwnSettings(model: StoredProviderModel): boolean {
    const m = model as unknown as Record<string, unknown>;
    return ['capabilityOverrides', 'providerOptions', 'customHeaders', 'extraBody', 'imageGenerationMode'].some(key => {
        const value = m[key];
        return value && typeof value === 'object' ? Object.keys(value).length > 0 : Boolean(value);
    });
}

type ProviderRow = {
    id: string;
    type: string;
    enabled?: boolean | null;
    baseURL?: string | null;
    apiKey?: string | null;
    apiFormat?: string | null;
    customHeaders?: string | null;
    availableModels?: unknown;
};

/** The /models URLs to try for an OpenAI-style gateway, as the Fetch button does. */
export function gatewayModelsUrls(provider: Pick<ProviderRow, 'type' | 'baseURL'>): string[] {
    const base = provider.baseURL?.trim().replace(/\/+$/, '');
    if (!base) return [];
    const urls = [`${base}/models`];
    if (provider.type === 'custom' && !/\/v\d+[a-z]*$/i.test(base)) urls.push(`${base}/v1/models`);
    return urls;
}

/** The models Magpie embeds with; none when it does not say. */
async function listEmbedders(listUrl: string, headers: Record<string, string>): Promise<ReturnType<typeof embeddingItems>> {
    try {
        const response = await networkFetch(embeddingListUrl(listUrl), { headers, signal: AbortSignal.timeout(15_000) });
        return response.ok ? embeddingItems(((await response.json()) as { data?: unknown } | null)?.data) : [];
    } catch {
        return [];
    }
}

async function refreshProvider(provider: ProviderRow): Promise<void> {
    const stored = (Array.isArray(provider.availableModels) ? provider.availableModels : []) as StoredProviderModel[];
    if (stored.length === 0) return;
    let headers: Record<string, string> = { ...gatewayListHeaders(provider) };
    if (provider.customHeaders) {
        try {
            headers = { ...headers, ...JSON.parse(provider.customHeaders) };
        } catch {
            // the Fetch button reports a bad header block; here it is just left out
        }
    }
    if (provider.apiKey) headers.Authorization = `Bearer ${provider.apiKey}`;
    for (const url of gatewayModelsUrls(provider)) {
        const controller = new AbortController();
        const timer = setTimeout(() => controller.abort(), 15_000);
        try {
            const response = await networkFetch(url, { headers, signal: controller.signal });
            if (!response.ok) continue;
            const data = (await response.json()) as { data?: unknown };
            const items = Array.isArray(data?.data) ? data.data : [];
            let next = applyGatewayLimits(stored, items, provider.type === 'custom', isMagpieProvider(provider));
            const embedding = listedByMagpie(provider, items) ? await listEmbedders(url, headers) : [];
            if (isMagpieProvider(provider)) next = dropGoneMagpieModels(next ?? stored, items, embedding) ?? next;
            next = addMagpieEmbedders(next ?? stored, embedding) ?? next;
            if (next) {
                databaseService.updateProviderAvailableModels(provider.id, next);
                console.log(`[GatewayLimits] ${provider.id}: limits updated from ${url}`);
            }
            return;
        } catch {
            // offline, or the gateway lists nothing here: keep what is stored
        } finally {
            clearTimeout(timer);
        }
    }
}

/** Every enabled OpenAI-style provider with its own base URL (a gateway, not api.openai.com). */
export async function refreshGatewayLimits(magpieOnly = false): Promise<void> {
    let providers: ProviderRow[];
    try {
        providers = databaseService.getAllProviders() as unknown as ProviderRow[];
    } catch {
        return;
    }
    for (const provider of providers) {
        if (provider.enabled === false || (magpieOnly && !isMagpieProvider(provider))) continue;
        const openAIStyle = provider.type === 'openai' || (provider.type === 'custom' && provider.apiFormat !== 'anthropic');
        if (!openAIStyle || !provider.baseURL) continue;
        await refreshProvider(provider);
    }
}

const REFRESH_EVERY_MS = 3 * 60 * 60 * 1000;
/** Magpie's list is read more often, so a provider changed in Magpie shows in Alma soon after. */
const MAGPIE_EVERY_MS = 10 * 60 * 1000;
/** Adding a provider writes it two or three times: one read after the last. */
const MAGPIE_CHANGED_MS = 1000;
let started = false;
let changed: ReturnType<typeof setTimeout> | undefined;

/**
 * A Magpie provider was added or its models were written: read its list right
 * away, so what only the list says (Fast, the API a model takes) is there from
 * the first message, not at the next round (X: @T_t__biu).
 */
export function magpieProviderChanged(provider: Parameters<typeof isMagpieProvider>[0]): void {
    if (!started || !isMagpieProvider(provider)) return;
    clearTimeout(changed);
    changed = setTimeout(() => {
        refreshGatewayLimits(true).catch(error => console.error('[GatewayLimits] Magpie refresh failed:', error));
    }, MAGPIE_CHANGED_MS);
    changed.unref?.();
}

/** At startup (after a short delay, off the launch path) and every three hours. */
export function startGatewayLimitsRefresh(): void {
    if (started) return;
    started = true;
    const run = () => {
        refreshGatewayLimits().catch(error => console.error('[GatewayLimits] refresh failed:', error));
    };
    setTimeout(run, 20_000).unref?.();
    setInterval(run, REFRESH_EVERY_MS).unref?.();
    setInterval(() => {
        refreshGatewayLimits(true).catch(error => console.error('[GatewayLimits] Magpie refresh failed:', error));
    }, MAGPIE_EVERY_MS).unref?.();
}
