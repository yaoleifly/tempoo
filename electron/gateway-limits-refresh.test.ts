import { afterEach, describe, expect, it, vi } from 'vitest';

const { getAllProviders, updateProviderAvailableModels, networkFetch } = vi.hoisted(() => ({
    getAllProviders: vi.fn(),
    updateProviderAvailableModels: vi.fn(),
    networkFetch: vi.fn(),
}));

vi.mock('./database-sqlite', () => ({ databaseService: { getAllProviders, updateProviderAvailableModels } }));
vi.mock('./network', () => ({ networkFetch }));

import type { StoredProviderModel } from './database-schema';
import {
    applyGatewayLimits,
    dropGoneMagpieModels,
    gatewayModelsUrls,
    magpieProviderChanged,
    refreshGatewayLimits,
    startGatewayLimitsRefresh,
} from './gateway-limits-refresh';

describe('applyGatewayLimits', () => {
    it('moves a stored window to what the gateway reports now', () => {
        const stored = [
            {
                id: 'codex/gpt-6.1-sol',
                name: 'codex/gpt-6.1-sol',
                capabilities: { contextWindow: 1_050_000, reasoning: true },
                capabilityOverrides: { vision: true },
            },
        ];
        const next = applyGatewayLimits(stored, [{ id: 'codex/gpt-6.1-sol', context_window: 500_000, max_output_tokens: 128_000 }]);
        expect(next?.[0].capabilities).toEqual({ contextWindow: 500_000, maxOutputTokens: 128_000, reasoning: true });
        // the user's own settings stay as they are
        expect(next?.[0].capabilityOverrides).toEqual({ vision: true });
    });

    it('changes nothing when the gateway agrees or says nothing', () => {
        const stored = [
            { id: 'a', name: 'a', capabilities: { contextWindow: 272_000 } },
            { id: 'b', name: 'b', capabilities: { contextWindow: 200_000 } },
        ];
        expect(applyGatewayLimits(stored, [{ id: 'a', context_window: 272_000 }, { id: 'b' }, { id: 'c', context_window: 1 }])).toBeNull();
    });

    it('stores the Fast tier a gateway now lists for a model added before tiers were read', () => {
        const stored = [{ id: 'codex/gpt-6.2-sol', name: 'GPT-6.2 Sol', capabilities: { contextWindow: 272_000, reasoning: true } }];
        const item = { id: 'codex/gpt-6.2-sol', context_window: 272_000, service_tiers: [{ id: 'priority', name: 'Fast' }] };
        const next = applyGatewayLimits(stored, [item]);
        expect(next?.[0].capabilities).toEqual({ contextWindow: 272_000, reasoning: true, serviceTiers: ['priority'] });
        // once stored, the same list changes nothing
        expect(applyGatewayLimits(next!, [item])).toBeNull();
    });

    it('stores the thinking levels a gateway now lists for a model added before them (Discord: BakaFT)', () => {
        const stored = [
            { id: 'auto/gpt-6.3-astra', name: 'GPT-6.3 Astra', capabilities: { contextWindow: 1_000_000, reasoning: true, reasoningLevels: ['low', 'medium', 'high', 'xhigh', 'max'] } },
        ];
        const item = { id: 'auto/gpt-6.3-astra', context_window: 1_000_000, reasoning_levels: ['low', 'high', 'max', 'ultra', 'persistent'], supported_reasoning_levels: [{ effort: 'low' }, { effort: 'high' }, { effort: 'max' }, { effort: 'ultra' }, { effort: 'persistent' }] };
        const next = applyGatewayLimits(stored, [item]);
        expect(next?.[0].capabilities).toEqual({ contextWindow: 1_000_000, reasoning: true, reasoningLevels: ['low', 'high', 'max', 'persistent'] });
        expect(applyGatewayLimits(next!, [item])).toBeNull();
        // a gateway that lists no levels leaves the stored ones alone
        expect(applyGatewayLimits(next!, [{ id: 'auto/gpt-6.3-astra', context_window: 1_000_000 }])).toBeNull();
    });

    it('fills in a window a model was stored without', () => {
        const next = applyGatewayLimits([{ id: 'm', name: 'm' }], [{ id: 'm', context_length: 400_000 }]);
        expect(next?.[0].capabilities).toEqual({ contextWindow: 400_000 });
    });

    it('ignores nonsense values', () => {
        const stored = [{ id: 'm', name: 'm', capabilities: { contextWindow: 128_000 } }];
        expect(applyGatewayLimits(stored, [{ id: 'm', context_window: 0, max_output_tokens: -1 }, null, 'x'])).toBeNull();
    });
});

describe('applyGatewayLimits apiFormats', () => {
    // X: @NotForPenny — a custom gateway's models follow the API it passes through for them.
    const stored: StoredProviderModel[] = [
        { id: 'r', name: 'R', capabilities: { contextWindow: 1000 } },
        { id: 'gone', name: 'gone', apiFormat: 'openai-responses', capabilities: {} },
        { id: 'a', name: 'A', apiFormat: 'anthropic' },
        { id: 'c', name: 'C', capabilities: { contextWindow: 5 } },
    ];
    const items = [
        { id: 'r', native_endpoints: ['/v1/responses'] },
        { id: 'gone', native_endpoints: ['/v1/chat/completions'] },
        { id: 'a' },
        { id: 'c', context_window: 9, native_endpoints: ['/v1/chat/completions', '/v1/responses'] },
    ];
    it('leaves apiFormat alone unless asked', () => {
        expect(applyGatewayLimits(stored, items.slice(0, 3))).toBeNull();
    });
    it('sets Responses where the gateway passes it through and drops it where it no longer does', () => {
        const next = applyGatewayLimits(stored, items, true);
        expect(next).toEqual([
            { id: 'r', name: 'R', capabilities: { contextWindow: 1000 }, apiFormat: 'openai-responses' },
            { id: 'gone', name: 'gone', capabilities: {} },
            { id: 'a', name: 'A', apiFormat: 'anthropic' },
            { id: 'c', name: 'C', capabilities: { contextWindow: 9 } },
        ]);
        expect(applyGatewayLimits(next!, items, true)).toBeNull();
    });
    // X: @fuer9981
    it("moves a stored routing group's GPT to Responses at a Magpie provider", () => {
        const group: StoredProviderModel[] = [{ id: 'auto/gpt-6.1-sol', name: 'G' }];
        const next = applyGatewayLimits(group, [{ id: 'auto/gpt-6.1-sol' }], true, true);
        expect(next).toEqual([{ id: 'auto/gpt-6.1-sol', name: 'G', apiFormat: 'openai-responses' }]);
        expect(applyGatewayLimits(next!, [{ id: 'auto/gpt-6.1-sol' }], true, true)).toBeNull();
        expect(applyGatewayLimits(group, [{ id: 'auto/gpt-6.1-sol' }], true)).toBeNull();
    });
});

describe('gatewayModelsUrls', () => {
    it('tries /v1/models for a custom provider without a version prefix', () => {
        expect(gatewayModelsUrls({ type: 'custom', baseURL: 'http://127.0.0.1:3425/' })).toEqual([
            'http://127.0.0.1:3425/models',
            'http://127.0.0.1:3425/v1/models',
        ]);
        expect(gatewayModelsUrls({ type: 'openai', baseURL: 'http://127.0.0.1:3425/v1' })).toEqual(['http://127.0.0.1:3425/v1/models']);
        expect(gatewayModelsUrls({ type: 'openai', baseURL: '' })).toEqual([]);
    });
});

describe('dropGoneMagpieModels', () => {
    const stored = [
        { id: 'm1', name: 'M1' },
        { id: 'gone', name: 'Gone' },
        { id: 'mine', name: 'Mine', isManual: true },
    ] as StoredProviderModel[];

    it('drops the models Magpie stopped listing, keeping those added by hand (Discord: xiaoyumuxi)', () => {
        expect(dropGoneMagpieModels(stored, [{ id: 'm1' }])?.map(m => m.id)).toEqual(['m1', 'mine']);
    });

    it('drops nothing on an empty list, or when every model is still listed', () => {
        expect(dropGoneMagpieModels(stored, [])).toBeNull();
        expect(dropGoneMagpieModels(stored, [{ id: 'm1' }, { id: 'gone' }])).toBeNull();
    });

    it('keeps a model with settings of its own when the list is short (Discord: Blues)', () => {
        const own = [
            { id: 'm1', name: 'M1' },
            { id: 'window', name: 'Window', capabilityOverrides: { contextWindow: 400_000 } },
            { id: 'body', name: 'Body', extraBody: { a: 1 } },
            { id: 'image', name: 'Image', imageGenerationMode: 'images' },
            { id: 'empty', name: 'Empty', capabilityOverrides: {} },
        ] as StoredProviderModel[];
        expect(dropGoneMagpieModels(own, [{ id: 'm1' }])?.map(m => m.id)).toEqual(['m1', 'window', 'body', 'image']);
    });
});

describe('applyGatewayLimits duplicate IDs (Magpie chat + image)', () => {
    it('keeps the first (chat) entry when X-Magpie-Drawers lists a dual-mode model twice', () => {
        const stored: StoredProviderModel[] = [
            { id: 'openai/gpt-image-chat', name: 'Dual', apiFormat: 'openai-responses', capabilities: { contextWindow: 100_000 } },
        ];
        const items = [
            { id: 'openai/gpt-image-chat', context_window: 200_000, max_output_tokens: 32_000, service_tiers: ['priority'], native_endpoints: ['/v1/responses'] },
            { id: 'openai/gpt-image-chat', kind: 'image' },
        ];
        const next = applyGatewayLimits(stored, items, true);
        expect(next).toEqual([
            {
                id: 'openai/gpt-image-chat',
                name: 'Dual',
                apiFormat: 'openai-responses',
                capabilities: { contextWindow: 200_000, maxOutputTokens: 32_000, serviceTiers: ['priority'] },
            },
        ]);
    });
});

describe('refreshGatewayLimits X-Magpie-Drawers header (Discord: xinmm)', () => {
    it('sends X-Magpie-Drawers: 1 for Magpie providers so image models are kept, and omits it for other gateways', async () => {
        getAllProviders.mockReset();
        updateProviderAvailableModels.mockReset();
        networkFetch.mockReset();

        const magpieStored: StoredProviderModel[] = [
            { id: 'chat/m1', name: 'M1', capabilities: { contextWindow: 128_000 } },
            { id: 'siliconflow/Qwen/Qwen-Image', name: 'Qwen-Image', capabilities: { imageOutput: true } },
            { id: 'gone/model', name: 'Gone' },
        ];
        const otherStored: StoredProviderModel[] = [{ id: 'o1', name: 'O1', capabilities: { contextWindow: 64_000 } }];

        getAllProviders.mockReturnValue([
            { id: 'magpie', type: 'custom', enabled: true, baseURL: 'http://127.0.0.1:3425/v1', apiKey: 'sk-test', availableModels: magpieStored },
            { id: 'other', type: 'custom', enabled: true, baseURL: 'https://gw.example/v1', apiKey: 'sk-other', availableModels: otherStored },
        ]);

        const seenHeaders: Record<string, Record<string, string>> = {};
        networkFetch.mockImplementation(async (url: string, init?: { headers?: Record<string, string> }) => {
            const headers = init?.headers ?? {};
            seenHeaders[url] = headers;
            if (url.startsWith('http://127.0.0.1:3425/')) {
                const data =
                    headers['X-Magpie-Drawers'] === '1'
                        ? [{ id: 'chat/m1', context_window: 128_000 }, { id: 'siliconflow/Qwen/Qwen-Image', kind: 'image' }]
                        : [{ id: 'chat/m1', context_window: 128_000 }];
                return { ok: true, json: async () => ({ data }) };
            }
            return { ok: true, json: async () => ({ data: [{ id: 'o1', context_window: 64_000 }] }) };
        });

        await refreshGatewayLimits(false);

        expect(seenHeaders['http://127.0.0.1:3425/v1/models']?.['X-Magpie-Drawers']).toBe('1');
        expect(seenHeaders['https://gw.example/v1/models']?.['X-Magpie-Drawers']).toBeUndefined();
        expect(updateProviderAvailableModels).toHaveBeenCalledTimes(1);
        expect(updateProviderAvailableModels).toHaveBeenCalledWith('magpie', [
            { id: 'chat/m1', name: 'M1', capabilities: { contextWindow: 128_000 } },
            { id: 'siliconflow/Qwen/Qwen-Image', name: 'Qwen-Image', capabilities: { imageOutput: true } },
        ]);
    });
});

describe('magpieProviderChanged (X: @T_t__biu)', () => {
    afterEach(() => {
        vi.useRealTimers();
    });

    it('reads a written Magpie provider at once, and once for several writes; others wait for their round', async () => {
        vi.useFakeTimers();
        getAllProviders.mockReset();
        updateProviderAvailableModels.mockReset();
        networkFetch.mockReset();
        const magpie = {
            id: 'magpie',
            type: 'custom',
            enabled: true,
            baseURL: 'http://127.0.0.1:3425/v1',
            apiKey: 'sk-test',
            availableModels: [{ id: 'gpt-5.5', name: 'GPT-5.5' }],
        };
        const other = { ...magpie, id: 'other', baseURL: 'https://gw.example/v1' };
        getAllProviders.mockReturnValue([magpie, other]);
        networkFetch.mockResolvedValue({
            ok: true,
            json: async () => ({ data: [{ id: 'gpt-5.5', service_tiers: ['priority'] }] }),
        });
        startGatewayLimitsRefresh();

        magpieProviderChanged(other);
        await vi.advanceTimersByTimeAsync(5000);
        expect(networkFetch).not.toHaveBeenCalled();

        magpieProviderChanged(magpie);
        magpieProviderChanged(magpie);
        await vi.advanceTimersByTimeAsync(5000);
        // One read: the list and, beside it, the models it embeds with.
        expect(networkFetch.mock.calls.map(call => call[0]).sort()).toEqual([
            'http://127.0.0.1:3425/v1/models',
            'http://127.0.0.1:3425/v1/models?kind=embedding',
        ]);
        expect(updateProviderAvailableModels).toHaveBeenCalledWith('magpie', [
            expect.objectContaining({ capabilities: expect.objectContaining({ serviceTiers: ['priority'] }) }),
        ]);
    });
});
