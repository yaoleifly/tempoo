/**
 * The models a Magpie gateway embeds with.
 *
 * Its /v1/models is its chat models (and, asked with X-Magpie-Drawers, the
 * ones that draw). The models that embed are there too, and /v1/embeddings
 * runs them, but only a client that asks for `?kind=embedding` hears of them.
 * Alma never asked, so memory had no embedding model to pick through Magpie
 * (X: @OoopsHh). server-go/internal/providers/embedders.go is the same.
 */
import type { StoredProviderModel } from './database-schema';
import { applyGatewayModelHints, embeds, gatewayModelName, isMagpieItem, isMagpieProvider } from './gateway-model-hints';
import type { ModelCapabilities } from './model-capabilities';
import { networkFetch } from './network';

type GatewayProvider = { id?: string | null; baseURL?: string | null; apiKey?: string | null; availableModels?: unknown };
type EmbeddingItem = { id: string; kind: 'embedding' } & Record<string, unknown>;

export function embeddingListUrl(listUrl: string): string {
    return `${listUrl}?kind=embedding`;
}

/**
 * The items that embed. A Magpie from before `?kind=` answers with its chat
 * models, and with X-Magpie-Drawers the ones that draw come along: neither is one.
 */
export function embeddingItems(items: unknown): EmbeddingItem[] {
    if (!Array.isArray(items)) return [];
    return items.filter(
        (m): m is EmbeddingItem => !!m && typeof m === 'object' && embeds(m) && typeof m.id === 'string' && m.id.length > 0
    );
}

/** A stored model known to embed, by the gateway's word or the user's. */
export function storedEmbeds(model: StoredProviderModel): boolean {
    return (model.capabilityOverrides?.embedding ?? model.capabilities?.embedding) === true;
}

/** The provider is Magpie, or its list came from one, wherever it runs. */
export function listedByMagpie(provider: GatewayProvider, items: unknown[]): boolean {
    return isMagpieProvider(provider) || items.some(isMagpieItem);
}

/**
 * The models to add to the chat ones just read from `listUrl`. They stay out
 * of the chat menu until someone switches them on, like every model fetched.
 * When Magpie does not say (an older one, or it stopped answering), the ones
 * known from before stay.
 */
export async function fetchMagpieEmbedders(
    provider: GatewayProvider,
    chatItems: unknown[],
    listUrl: string,
    headers: Record<string, string>,
    capabilitiesOf: (modelId: string) => Promise<ModelCapabilities>
): Promise<Array<{ id: string; name: string; capabilities: ModelCapabilities }>> {
    if (!listedByMagpie(provider, chatItems)) return [];
    let items: EmbeddingItem[] = [];
    try {
        const response = await networkFetch(embeddingListUrl(listUrl), { headers });
        if (response.ok) items = embeddingItems(((await response.json()) as { data?: unknown } | null)?.data);
    } catch {
        // the chat models are here all the same
    }
    if (items.length > 0) {
        return Promise.all(
            items.map(async item => ({
                id: item.id,
                name: gatewayModelName(item, item.id),
                capabilities: applyGatewayModelHints(await capabilitiesOf(item.id), item, { magpie: true }),
            }))
        );
    }
    const stored = (Array.isArray(provider.availableModels) ? provider.availableModels : []) as StoredProviderModel[];
    return stored
        .filter(m => !!m && typeof m.id === 'string' && m.id.length > 0 && m.isManual !== true && storedEmbeds(m))
        .map(m => ({ id: m.id, name: m.name || m.id, capabilities: (m.capabilities ?? { embedding: true }) as ModelCapabilities }));
}

/**
 * The stored models with the ones Magpie embeds with, or null when it already
 * says of some model whether it embeds. A list read before Alma asked for them
 * says so of none, and nobody would think to fetch it again; past that the
 * list is Magpie's to keep (it writes Alma's own card itself) and the user's.
 */
export function addMagpieEmbedders(stored: StoredProviderModel[], embedding: EmbeddingItem[]): StoredProviderModel[] | null {
    if (embedding.length === 0) return null;
    const said = (caps: unknown) => typeof (caps as { embedding?: unknown } | null | undefined)?.embedding === 'boolean';
    if (stored.some(m => said(m?.capabilityOverrides) || said(m?.capabilities))) return null;
    const next = [...stored];
    for (const item of embedding) {
        const at = next.findIndex(m => m?.id === item.id);
        const model = (at >= 0 ? next[at] : { id: item.id, name: gatewayModelName(item, item.id) }) as StoredProviderModel;
        const window = item.context_window;
        const known = typeof window === 'number' && Number.isFinite(window) && window > 0;
        const withIt = {
            ...model,
            capabilities: { ...model.capabilities, embedding: true, ...(known ? { contextWindow: window } : {}) },
        } as StoredProviderModel;
        if (at >= 0) next[at] = withIt;
        else next.push(withIt);
    }
    return next;
}

/**
 * The name `model` goes by at the provider whose stored list is given. Memory
 * saved OpenAI's own names for a Magpie ("text-embedding-3-small"), which runs
 * it as "openai/text-embedding-3-small".
 */
export function embedderOf(stored: StoredProviderModel[] | null | undefined, model: string): string {
    if (!model || !Array.isArray(stored) || stored.some(m => m?.id === model)) return model;
    return stored.find(m => m?.id?.endsWith(`/${model}`) && storedEmbeds(m))?.id ?? model;
}
