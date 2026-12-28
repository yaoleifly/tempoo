/**
 * The differential golden for the Go port of computeTurnProviderOptions
 * (server-go/internal/turns provideropts.go): each request and Node's
 * answer. `TURN_PROMPT_GOLDEN_UPDATE=1` writes provider_options_golden.json;
 * otherwise the output must equal it. A case marked `fallback` is one Go
 * hands back to Node.
 */
import fs from 'fs';
import path from 'path';
import { describe, expect, it } from 'vitest';

import { computeTurnProviderOptions, turnProviderOptionsGoExact, type TurnProviderOptionsRequest } from './turn-provider-options';

const GOLDEN = path.join(__dirname, '..', 'server-go', 'internal', 'turns', 'testdata', 'provider_options_golden.json');

type Prov = Pick<TurnProviderOptionsRequest, 'providerId' | 'isPluginProvider' | 'pluginSdkType' | 'pluginUsesResponsesAPI' | 'provider'>;

const db = (type: string, extra: Partial<NonNullable<TurnProviderOptionsRequest['provider']>> = {}): Prov => ({
    providerId: `p-${type}`,
    isPluginProvider: false,
    pluginSdkType: null,
    pluginUsesResponsesAPI: false,
    provider: { type, baseURL: null, apiFormat: null, isResponseAPI: false, name: null, availableModels: null, ...extra },
});
const plugin = (sdk: string | null, responses = false): Prov => ({
    providerId: `plug-${sdk}`,
    isPluginProvider: true,
    pluginSdkType: sdk,
    pluginUsesResponsesAPI: responses,
    provider: null,
});

const PROVIDERS: Record<string, Prov> = {
    openai: db('openai'),
    'openai-gateway': db('openai', { baseURL: 'https://gw.example.com/v1' }),
    'openai-official-url': db('openai', { baseURL: 'https://api.openai.com/v1' }),
    anthropic: db('anthropic'),
    'anthropic-proxy': db('anthropic', { baseURL: 'https://proxy.example.com' }),
    google: db('google'),
    openrouter: db('openrouter'),
    deepseek: db('deepseek'),
    copilot: db('copilot'),
    volcengine: db('volcengine'),
    'kimi-coding-plan': db('kimi-coding-plan'),
    'custom-chat': db('custom', { name: ' My.Proxy ' }),
    'custom-responses': db('custom', { apiFormat: 'openai-responses', name: 'relay' }),
    'custom-isresponse': db('custom', { isResponseAPI: true, name: 'x.y.z' }),
    'custom-anthropic': db('custom', { apiFormat: 'anthropic', name: 'claude-proxy' }),
    'custom-google': db('custom', { apiFormat: 'google', name: 'g' }),
    'custom-noname': db('custom', { name: ' \ufeff. ' }),
    'opencode-go': db('opencode-go', { baseURL: 'https://opencode.ai/zen/go/v1' }),
    'opencode-go-stored': db('opencode-go', {
        availableModels: [
            { id: 'gpt-5.2', apiFormat: 'openai-chat' },
            { id: 'claude-opus-4-6', apiFormat: 'openai-chat' },
            { id: 'qwen3-coder', apiFormat: 'openai-chat' },
            { id: 'glm-5', apiFormat: 'anthropic' },
            { id: 'kimi-k2', apiFormat: 'openai-responses' },
            { id: 'gemini-3-pro-preview', apiFormat: 'bogus' },
            7,
            'str',
            [],
        ],
    }),
    'plugin-openai': plugin('openai'),
    'plugin-openai-responses': plugin('openai', true),
    'plugin-compatible': plugin('openai-compatible'),
    'plugin-google': plugin('google'),
    'plugin-anthropic': plugin('anthropic'),
    'plugin-none': plugin(null),
};

const MODELS = [
    'gpt-5.2',
    'gpt-5-chat-latest',
    'gpt-5-2025-08-07',
    'gpt-6',
    'gpt-4o',
    'o3-mini',
    'o5',
    'claude-sonnet-4-5-20250929',
    'claude-opus-4-6',
    'claude-opus-4.7',
    'claude-haiku-4-6',
    'claude-sonnet-4-123',
    'claude-fable-5',
    'claude-sonnet-4-5-thinking',
    'gemini-3-pro-preview',
    'gemini-3.0-pro',
    'gemini-2.5-flash',
    'models/gemini-3.1-flash-image',
    'deepseek-v4',
    'deepseek-v4-pro',
    ' DeepSeek-V4-Flash\t',
    'deepseek-chat',
    'qwen3-coder',
    'glm-5',
    'kimi-k2',
];

type Reasoning = TurnProviderOptionsRequest['reasoning'];
const EFFORTS: Record<string, { supports: boolean; reasoning: Reasoning }> = {
    default: { supports: true, reasoning: { requested: null, threadEffort: null, projectDefault: null, levels: null } },
    off: { supports: true, reasoning: { requested: 'off', threadEffort: 'high', projectDefault: null, levels: null } },
    xhigh: { supports: true, reasoning: { requested: 'xhigh', threadEffort: null, projectDefault: null, levels: [] } },
    ultra: { supports: true, reasoning: { requested: null, threadEffort: 'ultra', projectDefault: 'low', levels: null } },
    snapped: { supports: true, reasoning: { requested: 'medium', threadEffort: null, projectDefault: null, levels: ['low', 'high', 'max'] } },
    // Not marked as a reasoning model: off was picked, or nothing was.
    unmarkedOff: { supports: false, reasoning: { requested: null, threadEffort: 'off', projectDefault: 'high', levels: null } },
    unmarkedNone: { supports: false, reasoning: { requested: null, threadEffort: null, projectDefault: null, levels: null } },
    none: { supports: false, reasoning: { requested: 'high', threadEffort: null, projectDefault: null, levels: null } },
};

const AUTO_OFF = { enabled: false, thresholdPercent: 80, contextWindow: 200000, maxOutputTokens: 64000 };
const AUTO_ON = { enabled: true, thresholdPercent: 80, contextWindow: 400000, maxOutputTokens: 128000 };

function req(prov: Prov, modelId: string, effort: keyof typeof EFFORTS, extra: Partial<TurnProviderOptionsRequest> = {}): TurnProviderOptionsRequest {
    return {
        threadId: 'thread-1',
        modelId,
        ...prov,
        modelSupportsReasoning: EFFORTS[effort].supports,
        modelSupportsImageOutput: false,
        reasoning: EFFORTS[effort].reasoning,
        autoCompact: AUTO_OFF,
        imageAspectRatio: null,
        userProviderOptions: null,
        ...extra,
    };
}

interface Case {
    name: string;
    fallback?: boolean;
    req: TurnProviderOptionsRequest;
}

function cases(): Case[] {
    const out: Case[] = [];
    // Every provider × model, at an effort that rotates through EFFORTS (so
    // each pair of them meets each effort somewhere), and with auto-compact
    // on where native context management can apply.
    const effortNames = Object.keys(EFFORTS);
    for (const [i, [pname, prov]] of Object.entries(PROVIDERS).entries()) {
        for (const [j, model] of MODELS.entries()) {
            const effort = effortNames[(i + j) % effortNames.length];
            out.push({ name: `${pname}/${model}/${effort}`, req: req(prov, model, effort) });
            if (/^(openai|anthropic|kimi|opencode|custom-anthropic)/.test(pname)) {
                out.push({ name: `${pname}/${model}/autocompact`, req: req(prov, model, 'default', { autoCompact: AUTO_ON }) });
            }
        }
    }
    const P = PROVIDERS;
    const add = (name: string, r: TurnProviderOptionsRequest, fallback = false) => out.push({ name, req: r, ...(fallback ? { fallback } : {}) });

    // Native context management thresholds.
    for (const [i, ac] of [
        { enabled: true, thresholdPercent: 0, contextWindow: 200000, maxOutputTokens: null },
        { enabled: true, thresholdPercent: 99, contextWindow: 1000000, maxOutputTokens: 0 },
        { enabled: true, thresholdPercent: 0.5, contextWindow: 33000, maxOutputTokens: 40000 },
        { enabled: true, thresholdPercent: 50, contextWindow: 10, maxOutputTokens: 8000 },
        { enabled: true, thresholdPercent: 75, contextWindow: 272000.5, maxOutputTokens: 1234.5 },
        { enabled: true, thresholdPercent: 80, contextWindow: null, maxOutputTokens: null },
        { enabled: true, thresholdPercent: 80, contextWindow: 0, maxOutputTokens: null },
        { enabled: true, thresholdPercent: 80, contextWindow: -5, maxOutputTokens: null },
        { enabled: true, thresholdPercent: -20, contextWindow: 128000, maxOutputTokens: null },
    ].entries()) {
        add(`ncm-openai-${i}`, req(P.openai, 'gpt-5.4-mini', 'default', { autoCompact: ac }));
        add(`ncm-anthropic-${i}`, req(P.anthropic, 'claude-opus-4-8', 'default', { autoCompact: ac }));
    }
    for (const m of [
        'GPT-5.10',
        'gpt-5.1',
        'gpt-5.2x',
        'gpt-7-pro',
        'o9',
        'o4-mini',
        'xgpt-6',
        'CLAUDE-SONNET-5',
        'claude-mythos-5',
        'claude-opus-4-60',
        'claude-opus-4.6_x',
        'anthropic/claude-opus-4-6',
    ]) {
        add(`ncm-model-${m}-openai`, req(P.openai, m, 'default', { autoCompact: AUTO_ON }));
        add(`ncm-model-${m}-anthropic`, req(P.anthropic, m, 'default', { autoCompact: AUTO_ON }));
    }
    add('ncm-anthropic-official-url', req(db('anthropic', { baseURL: 'https://api.anthropic.com' }), 'claude-sonnet-5', 'default', { autoCompact: AUTO_ON }));

    // Images.
    for (const [i, aspect] of ['16:9', 'auto', '', null, 0, 3, true, { w: 1 }, ['a']].entries()) {
        add(`image-google-${i}`, req(P.google, 'gemini-3-pro-image-preview', 'default', { modelSupportsImageOutput: true, imageAspectRatio: aspect }));
        add(`image-plugin-google-${i}`, req(P['plugin-google'], 'gemini-2.5-flash-image', 'off', { modelSupportsImageOutput: true, imageAspectRatio: aspect }));
    }

    // Effort resolution and snapping.
    const efforts: Reasoning[] = [
        { requested: 'low', threadEffort: null, projectDefault: null, levels: ['high', 'max'] },
        { requested: 'xhigh', threadEffort: null, projectDefault: null, levels: ['high', 'ultra'] },
        { requested: 'high', threadEffort: null, projectDefault: null, levels: ['low', 'max', 'bogus'] },
        { requested: 'minimal', threadEffort: null, projectDefault: null, levels: ['low'] },
        { requested: 'none', threadEffort: null, projectDefault: null, levels: null },
        { requested: '', threadEffort: 'high', projectDefault: null, levels: null },
        { requested: null, threadEffort: null, projectDefault: 'max', levels: ['bogus'] },
        { requested: 'ultra', threadEffort: null, projectDefault: null, levels: ['low', 'medium', 'high'] },
        { requested: 'off', threadEffort: null, projectDefault: null, levels: ['low'] },
    ];
    for (const [i, reasoning] of efforts.entries()) {
        for (const p of ['openai', 'anthropic', 'deepseek', 'openrouter', 'google', 'copilot', 'custom-chat', 'opencode-go']) {
            add(`effort-${i}-${p}`, { ...req(P[p], p === 'google' ? 'gemini-3-flash' : 'claude-opus-4-7', 'default'), reasoning });
        }
    }

    // Off, for models that think unless told not to and for some that cannot stop.
    for (const m of ['deepseek-v4.1-flash', 'glm-5.2', 'glm-5.4', 'doubao-seed-2-1-pro-260715', 'qwen3.8-plus', 'kimi-k3', 'gpt-5.2']) {
        for (const p of ['openai', 'copilot', 'custom-chat', 'custom-responses', 'custom-anthropic', 'custom-noname', 'plugin-compatible', 'openrouter']) {
            add(`off-${m}-${p}`, req(P[p], m, 'off'));
        }
    }
    for (const m of ['deepseek-v4.1-flash', 'gpt-4o']) {
        for (const p of ['openai', 'custom-chat', 'custom-responses', 'plugin-compatible']) {
            add(`unmarked-off-${m}-${p}`, req(P[p], m, 'unmarkedOff'));
            add(`unmarked-none-${m}-${p}`, req(P[p], m, 'unmarkedNone'));
            add(`unmarked-high-${m}-${p}`, req(P[p], m, 'none'));
        }
    }
    add('off-user-custom-chat', req(P['custom-chat'], 'deepseek-v4.1-flash', 'off', { userProviderOptions: { thinking: { type: 'enabled' } } }));
    add('off-user-openai', req(P.openai, 'deepseek-v4.1-flash', 'off', { userProviderOptions: { openai: { reasoningEffort: 'high' } } }));

    // User providerOptions.
    const users: unknown[] = [
        { openai: { store: true, reasoningEffort: 'low' }, foo: 1 },
        { anthropic: { thinking: { type: 'disabled' } }, custom: 'x', arr: [1] },
        { store: true, temperature: 0.2 },
        { openai: 7, google: [1, 2], deepseek: null },
        { '10': { a: 1 }, b: { c: 2 }, '2': 3 },
        { openai: { contextManagement: null } },
        { anthropic: { contextManagement: false } },
        { openai: { contextManagement: 0 }, deepseek: { x: 1 } },
        {},
        [],
        '',
        5,
        true,
        { constructor: { a: 1 }, toString: 2 },
        { nested: { __proto__x: 1 } },
    ];
    for (const [i, user] of users.entries()) {
        for (const p of [
            'openai',
            'anthropic',
            'deepseek',
            'custom-chat',
            'custom-anthropic',
            'plugin-compatible',
            'plugin-none',
            'plugin-anthropic',
            'volcengine',
            'google',
        ]) {
            const model = p === 'deepseek' ? 'deepseek-v4-pro' : p === 'anthropic' ? 'claude-opus-4-6' : 'gpt-5.2';
            add(`user-${i}-${p}`, req(P[p], model, 'default', { userProviderOptions: user, autoCompact: AUTO_ON }));
        }
    }

    // Providers whose SDK reads the options under a key of its own.
    const ownKeyed: Record<string, Prov> = {
        'custom-chat': P['custom-chat'],
        'custom-chat-openai-name': db('custom', { name: 'openai' }),
        'custom-responses': P['custom-responses'],
        'custom-google': P['custom-google'],
        'custom-anthropic': P['custom-anthropic'],
        'custom-noname': P['custom-noname'],
        moonshot: db('moonshot'),
        volcengine: P.volcengine,
        'zai-coding-plan': db('zai-coding-plan'),
        ollama: db('ollama'),
        'kimi-coding-plan': P['kimi-coding-plan'],
        'plugin-compatible': P['plugin-compatible'],
    };
    const ownUsers: unknown[] = [
        { thinking: { type: 'disabled' }, enable_thinking: false, store: false },
        { openai: { enable_thinking: false, store: false, reasoningSummary: 'auto' } },
        { My: { thinking_budget: 1 }, volcengine: { a: 1 }, 'zai-coding-plan': { b: 2 } },
        { openai: { x: 1, y: 1 }, My: { y: 2 }, moonshot: { y: 3 } },
    ];
    for (const [i, user] of ownUsers.entries()) {
        for (const [p, prov] of Object.entries(ownKeyed)) {
            add(`user-own-${i}-${p}`, req(prov, 'gpt-5.2', 'xhigh', { userProviderOptions: user }));
        }
        for (const model of ['gpt-5.2', 'glm-5', 'kimi-k2', 'gemini-3-pro-preview']) {
            add(`user-own-${i}-opencode-go-${model}`, req(P['opencode-go-stored'], model, 'xhigh', { userProviderOptions: user }));
        }
    }

    // What Go hands back to Node.
    add('fallback-nonascii-model', req(P.openai, 'gpt-5.2-ü', 'default'), true);
    add('fallback-user-string', req(P.openai, 'gpt-5.2', 'default', { userProviderOptions: 'abc' }), true);
    add('fallback-user-array', req(P.openai, 'gpt-5.2', 'default', { userProviderOptions: [{ a: 1 }] }), true);
    add('fallback-user-proto', req(P.openai, 'gpt-5.2', 'default', { userProviderOptions: JSON.parse('{"openai":{},"__proto__":{"x":1}}') }), true);
    add('fallback-custom-proto-key', req(db('custom', { name: '__proto__.x' }), 'gpt-5.2', 'xhigh'), true);
    add('fallback-opencode-object-models', req(db('opencode-go', { availableModels: { id: 'x' } }), 'glm-5', 'default'), true);
    add('fallback-opencode-null-model', req(db('opencode-go', { availableModels: [null] }), 'glm-5', 'default'), true);
    add('fallback-spread-string', req(P.deepseek, 'deepseek-v4-pro', 'default', { userProviderOptions: { openai: 'abc' } }), true);
    return out;
}

describe('computeTurnProviderOptions golden', () => {
    it('matches provider_options_golden.json', () => {
        const rows = cases().map(c => {
            let result: unknown;
            try {
                result = computeTurnProviderOptions(c.req);
            } catch (err) {
                result = { throws: err instanceof Error ? err.constructor.name : String(err) };
            }
            return JSON.stringify({ name: c.name, ...(c.fallback ? { fallback: true } : {}), req: c.req, result });
        });
        const got = '[\n' + rows.join(',\n') + '\n]\n';
        if (process.env.TURN_PROMPT_GOLDEN_UPDATE === '1') fs.writeFileSync(GOLDEN, got);
        expect(got).toBe(fs.readFileSync(GOLDEN, 'utf8'));
    });
});

describe('turnProviderOptionsGoExact (request build R3)', () => {
    // A request Node leaves to Go's runner has no fallback: Go's runner
    // cannot hand it back, so every case Go hands back must stay Node's.
    it('keeps every Go fallback in Node', () => {
        const leaked = cases()
            .filter(c => c.fallback && turnProviderOptionsGoExact(c.req))
            .map(c => c.name);
        expect(leaked).toEqual([]);
    });
    it('defers the plain requests', () => {
        const all = cases().filter(c => !c.fallback);
        const deferred = all.filter(c => turnProviderOptionsGoExact(c.req));
        expect(deferred.length).toBeGreaterThan(all.length / 2);
    });
    it('keeps a lone surrogate and the user options in Node', () => {
        const base = cases().find(c => !c.fallback && turnProviderOptionsGoExact(c.req))!.req;
        expect(turnProviderOptionsGoExact({ ...base, threadId: 't-\uD800' })).toBe(false);
        expect(turnProviderOptionsGoExact({ ...base, userProviderOptions: { openai: { store: true } } })).toBe(false);
        expect(turnProviderOptionsGoExact({ ...base, userProviderOptions: {} })).toBe(true);
    });
});
