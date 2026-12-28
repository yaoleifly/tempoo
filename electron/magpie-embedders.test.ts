import { beforeEach, describe, expect, it, vi } from 'vitest';

const { getAllProviders, updateProviderAvailableModels, networkFetch } = vi.hoisted(() => ({
    getAllProviders: vi.fn(),
    updateProviderAvailableModels: vi.fn(),
    networkFetch: vi.fn(),
}));

vi.mock('./database-sqlite', () => ({ databaseService: { getAllProviders, updateProviderAvailableModels } }));
vi.mock('./network', () => ({ networkFetch }));

import type { StoredProviderModel } from './database-schema';
import { dropGoneMagpieModels, refreshGatewayLimits } from './gateway-limits-refresh';
import { applyGatewayModelHints } from './gateway-model-hints';
import { addMagpieEmbedders, embedderOf, embeddingItems, fetchMagpieEmbedders, storedEmbeds } from './magpie-embedders';
import { withGatewayToolCalling } from './model-capabilities';

const small = {
    id: 'openai/text-embedding-3-small',
    kind: 'embedding',
    magpie_label: 'text-embedding-3-small · OpenAI',
    context_window: 8191,
};
const gemini = { id: 'google/gemini-embedding-001', kind: 'embedding', magpie_label: 'Gemini Embedding · Google' };
const image = { id: 'openai/gpt-image-3', kind: 'image', magpie_label: 'GPT Image 3' };
const chat = { id: 'codex/gpt-6.2-sol', magpie_label: 'GPT-6.2 Sol' };
const answer = (data: unknown, ok = true) => ({ ok, json: async () => ({ data }) });
const url = 'http://127.0.0.1:3425/v1/models';
const caps = async () => ({ streaming: true });

beforeEach(() => vi.clearAllMocks());

// Memory had no embedding model to pick through Magpie (X: @OoopsHh).
describe('fetchMagpieEmbedders', () => {
    it('asks Magpie for the models it embeds with, and nobody else', async () => {
        networkFetch.mockResolvedValue(answer([image, small, gemini]));
        const got = await fetchMagpieEmbedders({ id: 'magpie' }, [chat], url, { a: 'b' }, caps);
        expect(networkFetch).toHaveBeenCalledWith(`${url}?kind=embedding`, { headers: { a: 'b' } });
        expect(got).toEqual([
            { id: small.id, name: small.magpie_label, capabilities: { streaming: true, embedding: true, contextWindow: 8191 } },
            { id: gemini.id, name: gemini.magpie_label, capabilities: { streaming: true, embedding: true } },
        ]);
        // another computer's Magpie shows in what it lists
        expect(await fetchMagpieEmbedders({ id: 'x', baseURL: 'http://mac1.local:3425/v1' }, [chat], url, {}, caps)).toHaveLength(2);
        networkFetch.mockClear();
        expect(await fetchMagpieEmbedders({ id: 'x', baseURL: 'https://api.example.com/v1' }, [{ id: 'm' }], url, {}, caps)).toEqual([]);
        expect(networkFetch).not.toHaveBeenCalled();
    });

    it('keeps the ones known from before when Magpie does not say', async () => {
        const availableModels = [
            { id: small.id, name: 'Small', capabilities: { embedding: true } },
            { id: gemini.id, name: 'Gemini', capabilityOverrides: { embedding: true } },
            { id: 'off', name: 'Off', capabilities: { embedding: true }, capabilityOverrides: { embedding: false } },
            { id: chat.id, name: 'Chat' },
        ];
        for (const say of [
            () => Promise.reject(new Error('offline')),
            () => Promise.resolve(answer([], false)),
            () => Promise.resolve(answer([])),
            () => Promise.resolve(answer([chat])), // an older Magpie answers with its chat models
        ]) {
            networkFetch.mockImplementation(say);
            const got = await fetchMagpieEmbedders({ id: 'magpie', availableModels }, [chat], url, {}, caps);
            expect(got.map(m => [m.id, m.name, m.capabilities.embedding])).toEqual([
                [small.id, 'Small', true],
                [gemini.id, 'Gemini', true],
            ]);
        }
    });
});

describe('embedding models', () => {
    it('are never given tools', () => {
        expect(applyGatewayModelHints({}, gemini, { magpie: true })).toEqual({ embedding: true });
        expect(withGatewayToolCalling({ embedding: true })).toEqual({ embedding: true });
        expect(embeddingItems([chat, image, small, { kind: 'embedding' }, null])).toEqual([small]);
        expect(embeddingItems(undefined)).toEqual([]);
        expect(storedEmbeds({ id: 'a', name: 'a' })).toBe(false);
    });

    it('stay when their list did not come, and go when it leaves them out', () => {
        const stored = [
            { id: chat.id, name: 'Chat' },
            { id: small.id, name: 'Small', capabilities: { embedding: true } },
            { id: 'gone', name: 'Gone' },
        ];
        expect(dropGoneMagpieModels(stored, [chat])?.map(m => m.id)).toEqual([chat.id, small.id]);
        expect(dropGoneMagpieModels(stored, [chat], [gemini])?.map(m => m.id)).toEqual([chat.id]);
        expect(dropGoneMagpieModels(stored, [], [gemini])).toBeNull();
    });

    it('are added to a list that says of none whether it embeds', () => {
        const stored = [
            { id: chat.id, name: 'Chat', capabilities: { contextWindow: 1 } },
            { id: gemini.id, name: 'Mine', isManual: true },
        ];
        const items = embeddingItems([small, gemini]);
        expect(addMagpieEmbedders(stored, items)).toEqual([
            stored[0],
            { id: gemini.id, name: 'Mine', isManual: true, capabilities: { embedding: true } },
            { id: small.id, name: small.magpie_label, capabilities: { embedding: true, contextWindow: 8191 } },
        ]);
        expect(addMagpieEmbedders(stored, [])).toBeNull();
        for (const said of [{ capabilities: { embedding: true } }, { capabilityOverrides: { embedding: false } }]) {
            expect(addMagpieEmbedders([{ id: 'a', name: 'a', ...said }] as StoredProviderModel[], items)).toBeNull();
        }
    });

    it('go by the listed name when a bare one was saved', () => {
        const caps = { capabilities: { embedding: true } };
        const stored = [
            { id: 'other/text-embedding-3-small', name: 'x' },
            { id: small.id, name: 'Small', ...caps },
            { id: 'large', name: 'Large', ...caps },
            { id: 'openai/large', name: 'Large', ...caps },
        ] as StoredProviderModel[];
        expect(embedderOf(stored, 'text-embedding-3-small')).toBe(small.id);
        expect(embedderOf(stored, small.id)).toBe(small.id);
        expect(embedderOf(stored, 'large')).toBe('large');
        expect(embedderOf(stored, 'gone')).toBe('gone');
        expect(embedderOf(null, 'gone')).toBe('gone');
    });

    it('come with the refresh, once', async () => {
        const provider = { id: 'magpie', type: 'custom', enabled: true, baseURL: 'http://127.0.0.1:3425/v1' };
        networkFetch.mockImplementation(async (u: string) => answer(u.endsWith('?kind=embedding') ? [image, small] : [chat, image]));
        getAllProviders.mockReturnValue([{ ...provider, availableModels: [{ id: chat.id, name: 'Chat' }] }]);
        await refreshGatewayLimits(true);
        expect(updateProviderAvailableModels).toHaveBeenCalledTimes(1);
        const [, next] = updateProviderAvailableModels.mock.calls[0];
        expect(next.map((m: StoredProviderModel) => m.id)).toEqual([chat.id, small.id]);
        getAllProviders.mockReturnValue([{ ...provider, availableModels: next }]);
        await refreshGatewayLimits(true);
        expect(updateProviderAvailableModels).toHaveBeenCalledTimes(1);
    });
});
