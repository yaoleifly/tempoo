import { describe, expect, it } from 'vitest';
import { applyGatewayModelHints, firstOfEachId, gatewayListHeaders, gatewayModelApiFormat, gatewayModelName, resolveCustomApiFormat } from './gateway-model-hints';

describe('applyGatewayModelHints', () => {
    it('takes magpie-style reasoning levels and limits from the gateway', () => {
        const caps = applyGatewayModelHints(
            { streaming: true, functionCalling: true },
            {
                id: 'deepseek-v4-pro',
                reasoning: true,
                supported_reasoning_levels: [{ effort: 'high' }, { effort: 'low' }, { effort: 'max' }],
                context_window: 1_000_000,
                max_output_tokens: 64_000,
            }
        );
        expect(caps).toMatchObject({ reasoning: true, reasoningLevels: ['low', 'high', 'max'], contextWindow: 1_000_000, maxOutputTokens: 64_000 });
    });

    it('accepts plain string levels, dropping ones the composer does not know', () => {
        const caps = applyGatewayModelHints({}, { id: 'x', supported_reasoning_levels: ['minimal', 'low', 'medium', 'ultra', 'none'] });
        expect(caps.reasoning).toBe(true);
        expect(caps.reasoningLevels).toEqual(['low', 'medium']);
    });

    it('keeps persistent when a gateway advertises it (e.g. gpt-6.3-astra)', () => {
        const caps = applyGatewayModelHints(
            {},
            {
                id: 'gpt-6.3-astra',
                supported_reasoning_levels: [
                    { effort: 'low' },
                    { effort: 'medium' },
                    { effort: 'high' },
                    { effort: 'xhigh' },
                    { effort: 'max' },
                    { effort: 'persistent' },
                ],
            }
        );
        expect(caps.reasoning).toBe(true);
        expect(caps.reasoningLevels).toEqual(['low', 'medium', 'high', 'xhigh', 'max', 'persistent']);
    });

    it('a missing or false hint never takes a capability away', () => {
        const base = { reasoning: true, contextWindow: 128_000 };
        expect(applyGatewayModelHints(base, { id: 'x', reasoning: false, supported_reasoning_levels: [] })).toEqual(base);
        expect(applyGatewayModelHints(base, { id: 'x' })).toEqual(base);
        expect(applyGatewayModelHints({}, { id: 'x', reasoning: false })).toEqual({});
    });

    it('reads supports_reasoning and context_length', () => {
        expect(applyGatewayModelHints({}, { id: 'x', supports_reasoning: true, context_length: 200_000 })).toEqual({ reasoning: true, contextWindow: 200_000 });
    });

    it('takes a gateway\'s service tiers, as ids or Codex-style objects (Fast)', () => {
        expect(applyGatewayModelHints({}, { id: 'auto/gpt-6.2-astra', service_tiers: [{ id: 'priority', name: 'Fast' }, 'priority', 'flex'] })).toEqual({
            serviceTiers: ['priority', 'flex'],
        });
        expect(applyGatewayModelHints({}, { id: 'x', service_tiers: [] })).toEqual({});
    });

    it('marks a gateway image model (magpie kind: image, output modalities) as image output', () => {
        expect(applyGatewayModelHints({}, { id: 'aihubmix/gpt-image-2', kind: 'image', modalities: { input: ['text', 'image'], output: ['image'] } })).toEqual({
            imageOutput: true,
        });
        expect(applyGatewayModelHints({}, { id: 'x', output_modalities: ['text', 'image'] })).toEqual({ imageOutput: true });
        expect(applyGatewayModelHints({}, { id: 'auto/gpt-6-sol', modalities: { input: ['text', 'image'] } })).toEqual({});
    });
});

describe('applyGatewayModelHints on Magpie', () => {
    const stub = { streaming: true, functionCallingViaXml: true };
    const group = {
        id: 'group/hydrogen',
        magpie_by: 'routing group',
        tool_call: true,
        supported_parameters: ['tools', 'tool_choice', 'reasoning'],
        modalities: { input: ['text', 'image', 'pdf'], output: ['text'] },
    };

    it('a routing group Magpie says takes tools and images gets native tools and vision (X: @iamforu_)', () => {
        expect(applyGatewayModelHints(stub, group, { magpie: true })).toEqual({ streaming: true, functionCalling: true, vision: true });
        // Magpie's own label fields say it is Magpie, wherever it runs.
        expect(applyGatewayModelHints(stub, group)).toEqual({ streaming: true, functionCalling: true, vision: true });
    });

    it('an older Magpie that lists no tool_call still gets native tools; vision only from its modalities', () => {
        expect(applyGatewayModelHints(stub, { id: 'group/hydrogen' }, { magpie: true })).toEqual({ streaming: true, functionCalling: true });
        expect(applyGatewayModelHints(stub, { id: 'group/t', modalities: { input: ['text'] } }, { magpie: true })).toEqual({
            streaming: true,
            functionCalling: true,
        });
    });

    it('an explicit tool_call: false, a known false with no claim, or an image model keep what they had', () => {
        expect(applyGatewayModelHints(stub, { id: 'x', tool_call: false }, { magpie: true })).toEqual(stub);
        expect(applyGatewayModelHints({ functionCalling: false }, { id: 'x' }, { magpie: true })).toEqual({ functionCalling: false });
        expect(applyGatewayModelHints({}, { id: 'aihubmix/gpt-image-2', kind: 'image', modalities: { input: ['text', 'image'], output: ['image'] } }, { magpie: true })).toEqual({
            imageOutput: true,
        });
    });

    it('another gateway\'s item is unchanged', () => {
        const { magpie_by: _, ...plain } = group;
        expect(applyGatewayModelHints(stub, plain)).toEqual(stub);
        expect(applyGatewayModelHints(stub, { id: 'my-model' }, { magpie: false })).toEqual(stub);
    });
});

describe('gatewayListHeaders', () => {
    it('asks Magpie for its image models, and no one else', () => {
        expect(gatewayListHeaders({ id: 'magpie' })).toEqual({ 'X-Magpie-Drawers': '1' });
        expect(gatewayListHeaders({ id: 'p1', baseURL: 'http://127.0.0.1:3425/v1' })).toEqual({ 'X-Magpie-Drawers': '1' });
        expect(gatewayListHeaders({ id: 'p2', baseURL: 'https://mac.lan:3425/v1', apiKey: 'sk-magpie-abc' })).toEqual({ 'X-Magpie-Drawers': '1' });
        expect(gatewayListHeaders({ id: 'openai', baseURL: 'https://api.openai.com/v1', apiKey: 'sk-proj-x' })).toEqual({});
    });
});

// X: @NotForPenny — Magpie's Responses-native models went through chat.
describe('gatewayModelApiFormat', () => {
    it('picks Responses for a model the gateway passes /v1/responses through for', () => {
        expect(gatewayModelApiFormat({ id: 'gpt-5.5', native_endpoints: ['/v1/responses'] })).toBe('openai-responses');
        expect(gatewayModelApiFormat({ id: 'openai/gpt-5.5', native_endpoints: ['/v1/chat/completions', '/v1/responses/'] })).toBe('openai-responses');
        expect(gatewayModelApiFormat({ id: 'o3', native_endpoints: ['/v1/chat/completions', '/v1/responses'] })).toBe('openai-responses');
    });
    it('leaves chat models, open-weight ones behind both APIs, and routing groups alone', () => {
        expect(gatewayModelApiFormat({ id: 'gpt-oss-120b', native_endpoints: ['/v1/chat/completions', '/v1/responses'] })).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'deepseek-v4', native_endpoints: ['/v1/chat/completions', '/v1/responses'] })).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'claude-opus-4-7', native_endpoints: ['/v1/messages'] })).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'auto/coding' })).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'x', native_endpoints: '/v1/responses' })).toBeUndefined();
        expect(gatewayModelApiFormat(null)).toBeUndefined();
    });
    // X: @fuer9981 — a routing group, and any model told to a gateway key, carry no native_endpoints.
    it("goes by the name for a Magpie model that doesn't say", () => {
        const magpie = { magpie: true };
        expect(gatewayModelApiFormat({ id: 'auto/gpt-6.1-sol', magpie_label: 'GPT-6.1 Sol · routing group' })).toBe('openai-responses');
        expect(gatewayModelApiFormat({ id: 'auto/gpt-6.1-sol', display_name: 'GPT-6.1 Sol' }, magpie)).toBe('openai-responses');
        expect(gatewayModelApiFormat({ id: 'openai/o3', kind: 'chat' }, magpie)).toBe('openai-responses');
        expect(gatewayModelApiFormat({ id: 'auto/coding', magpie_label: 'Coding · routing group' }, magpie)).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'auto/deepseek-v4' }, magpie)).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'auto/gpt-oss-120b' }, magpie)).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'openai/gpt-image-2' }, magpie)).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'openai/gpt-5.5', kind: 'image' }, magpie)).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'cursor/gpt-6.1-sol', native_endpoints: ['/v1/chat/completions'] }, magpie)).toBeUndefined();
        expect(gatewayModelApiFormat({ id: 'openai/gpt-6.1-sol' })).toBeUndefined();
    });
});

describe('resolveCustomApiFormat', () => {
    const availableModels = [{ id: 'r', apiFormat: 'openai-responses' }, { id: 'c' }, { id: 'a', apiFormat: 'anthropic' }];
    it('raises a chat provider to Responses only for a model stored on Responses', () => {
        expect(resolveCustomApiFormat({ apiFormat: 'openai-chat', availableModels }, 'r')).toBe('openai-responses');
        expect(resolveCustomApiFormat({ availableModels }, 'r')).toBe('openai-responses');
        expect(resolveCustomApiFormat({ apiFormat: 'openai-chat', availableModels }, 'c')).toBe('openai-chat');
        expect(resolveCustomApiFormat({ apiFormat: 'openai-chat', availableModels }, 'a')).toBe('openai-chat');
        expect(resolveCustomApiFormat({ apiFormat: 'openai-chat', availableModels }, 'missing')).toBe('openai-chat');
    });
    it('keeps the provider-wide format otherwise', () => {
        expect(resolveCustomApiFormat({ isResponseAPI: true, availableModels }, 'c')).toBe('openai-responses');
        expect(resolveCustomApiFormat({ apiFormat: 'anthropic', availableModels }, 'r')).toBe('anthropic');
        expect(resolveCustomApiFormat({ apiFormat: 'openai-chat', availableModels: null }, 'r')).toBe('openai-chat');
    });
});

describe('firstOfEachId', () => {
    it('keeps one model per id, the first (Magpie lists a chat-and-draw model twice)', () => {
        const chat = { id: 'ai-studio/gemini-3.1-flash-image', name: 'chat' };
        const sol = { id: 'auto/gpt-6-sol', name: 'sol' };
        const image = { id: 'ai-studio/gemini-3.1-flash-image', name: 'image' };
        expect(firstOfEachId([chat, sol, image])).toEqual([chat, sol]);
        expect(firstOfEachId([])).toEqual([]);
    });
});

// Discord: xinmm — Magpie /v1/models carries magpie_label and display_name; custom fetch used to overwrite name with id.
describe('gatewayModelName', () => {
    it('prefers magpie_label, then human name/display_name/displayName, falling back to id', () => {
        expect(
            gatewayModelName(
                {
                    id: 'siliconflow/Qwen/Qwen3.5-35B-A3B',
                    display_name: 'Qwen3.5 35B-A3B',
                    magpie_label: 'Qwen3.5 35B-A3B · SiliconFlow',
                },
                'siliconflow/Qwen/Qwen3.5-35B-A3B'
            )
        ).toBe('Qwen3.5 35B-A3B · SiliconFlow');
        expect(gatewayModelName({ id: 'm1', name: 'm1', display_name: 'Model One' }, 'm1')).toBe('Model One');
        expect(gatewayModelName({ id: 'm2', displayName: 'Model Two' }, 'm2')).toBe('Model Two');
        expect(gatewayModelName({ id: 'm3', name: 'Model Three' }, 'm3')).toBe('Model Three');
        expect(gatewayModelName({ id: 'm4', magpie_label: '   ' }, 'm4')).toBe('m4');
        expect(gatewayModelName(null, 'm5')).toBe('m5');
    });
});
