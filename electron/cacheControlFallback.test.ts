import { beforeEach, describe, expect, it } from 'vitest';
import { resetCacheControlRefusals, wrapFetchWithCacheControlFallback } from './cacheControlFallback';

const URL_ = 'https://gw.example/v1/chat/completions';

function body(model = 'deepseek-v4-1-flash-1017') {
    return JSON.stringify({
        model,
        messages: [
            { role: 'system', content: 'You are Alma.', cache_control: { type: 'ephemeral' } },
            { role: 'user', content: [{ type: 'text', text: 'hi', cache_control: { type: 'ephemeral' } }] },
        ],
    });
}

/** A Mistral-like upstream: 422 on any cache_control; records what it was sent. */
function strict() {
    const sent: string[] = [];
    const f = (async (_input: unknown, init?: RequestInit) => {
        const b = String(init?.body);
        sent.push(b);
        if (b.includes('cache_control')) {
            return new Response(JSON.stringify({ detail: [{ loc: ['messages', 0, 'system', 'cache_control'], msg: 'Extra inputs are not permitted' }] }), { status: 422 });
        }
        return new Response('{}', { status: 200 });
    }) as typeof fetch;
    return { f, sent };
}

describe('cache_control fallback (Discord: dalek, Mistral through Magpie)', () => {
    beforeEach(() => resetCacheControlRefusals());

    it.each(['gpt-6.3-astra', 'openai/gpt-5.4'])('keeps the %s Chat prefix unchanged across tool steps', async model => {
        const sent: string[] = [];
        const send = wrapFetchWithCacheControlFallback(async (_input, init) => {
            sent.push(String(init?.body));
            return new Response('{}');
        });
        const marker = { cache_control: { type: 'ephemeral' } };
        const tools = [{ type: 'function', function: { name: 'echo' } }];
        const user = { role: 'user', content: [{ type: 'text', text: 'hi' }] };
        const pair = (id: string, marked = false) => {
            const fn = { name: 'echo', arguments: '{"cache_control":1}' };
            return [
                { role: 'assistant', tool_calls: [{ id, type: 'function', function: fn, ...(marked && marker) }] },
                { role: 'tool', tool_call_id: id, content: '{"cache_control":"data"}', ...(marked && marker) },
            ];
        };
        await send(URL_, { body: JSON.stringify({ ...JSON.parse(body(model)), tools }) });
        const system = { role: 'system', content: 'You are Alma.' };
        for (const tail of [pair('a', true), [...pair('a'), ...pair('b', true)]]) {
            await send(URL_, { body: JSON.stringify({ model, tools, messages: [{ ...system, ...marker }, user, ...tail] }) });
        }
        expect(sent.map(raw => JSON.parse(raw).messages)).toEqual([
            [system, user],
            [system, user, ...pair('a')],
            [system, user, ...pair('a'), ...pair('b')],
        ]);
    });

    it('leaves markers on other models and on GPT requests without tools', async () => {
        const send = wrapFetchWithCacheControlFallback(async (_input, init) => new Response(init?.body));
        for (const model of ['claude-sonnet', 'gpt-oss-120b', 'gpt-5.4']) {
            const tools = model === 'gpt-5.4' ? [] : [{ type: 'function', function: { name: 'echo' } }];
            const raw = JSON.stringify({ ...JSON.parse(body(model)), tools });
            expect(await (await send(URL_, { body: raw })).text()).toBe(raw);
        }
    });

    it('resends without the marker when the error names it, and sends none to that endpoint after', async () => {
        const { f, sent } = strict();
        const wrapped = wrapFetchWithCacheControlFallback(f);
        const res = await wrapped(URL_, { method: 'POST', body: body() });
        expect(res.status).toBe(200);
        expect(sent).toHaveLength(2);
        expect(sent[1]).not.toContain('cache_control');
        expect(JSON.parse(sent[1]).messages[1].content[0].text).toBe('hi');

        const again = await wrapped(URL_, { method: 'POST', body: body() });
        expect(again.status).toBe(200);
        expect(sent).toHaveLength(3);
        expect(sent[2]).not.toContain('cache_control');
    });

    it('keeps the marker for an endpoint that takes it, and for another model', async () => {
        const sent: string[] = [];
        const ok = (async (_i: unknown, init?: RequestInit) => {
            sent.push(String(init?.body));
            return new Response('{}', { status: 200 });
        }) as typeof fetch;
        await wrapFetchWithCacheControlFallback(ok)(URL_, { method: 'POST', body: body() });
        expect(sent[0]).toContain('cache_control');

        const { f, sent: strictSent } = strict();
        const wrapped = wrapFetchWithCacheControlFallback(f);
        await wrapped(URL_, { method: 'POST', body: body() });
        await wrapped(URL_, { method: 'POST', body: body('claude-sonnet') });
        expect(strictSent[2]).toContain('cache_control');
    });

    it('leaves other errors alone', async () => {
        let calls = 0;
        const bad = (async () => {
            calls++;
            return new Response('{"error":"invalid api key"}', { status: 401 });
        }) as typeof fetch;
        const res = await wrapFetchWithCacheControlFallback(bad)(URL_, { method: 'POST', body: body() });
        expect(res.status).toBe(401);
        expect(calls).toBe(1);
    });
});

describe('cache_control refused inside a stream (Discord: dalek, Magpie keeping the connection alive)', () => {
    beforeEach(() => resetCacheControlRefusals());

    const sse = (text: string) =>
        new Response(
            new ReadableStream({
                start(c) {
                    const enc = new TextEncoder();
                    // a keep-alive comment first, then the event split across chunks
                    c.enqueue(enc.encode(': keep-alive\n\n'));
                    c.enqueue(enc.encode(text.slice(0, 7)));
                    c.enqueue(enc.encode(text.slice(7)));
                    c.close();
                },
            }),
            { status: 200, headers: { 'content-type': 'text/event-stream' } }
        );

    it('resends without the marker when the first event is an error naming it', async () => {
        const sent: string[] = [];
        const f = (async (_i: unknown, init?: RequestInit) => {
            const b = String(init?.body);
            sent.push(b);
            if (b.includes('cache_control')) {
                return sse(
                    'data: {"error":{"message":"Remote magpie: Mistral: {\\"detail\\":[{\\"loc\\":[\\"body\\",\\"messages\\",0,\\"system\\",\\"cache_control\\"],\\"msg\\":\\"Extra inputs are not permitted\\"}]} (HTTP 422)","type":"api_error"}}\n\n'
                );
            }
            return sse('data: {"choices":[{"delta":{"content":"hi"}}]}\n\ndata: [DONE]\n\n');
        }) as typeof fetch;
        const res = await wrapFetchWithCacheControlFallback(f)(URL_, { method: 'POST', body: body() });
        expect(sent).toHaveLength(2);
        expect(sent[1]).not.toContain('cache_control');
        expect(await res.text()).toContain('"content":"hi"');
    });

    it('hands a stream that answers back whole, marker kept', async () => {
        const sent: string[] = [];
        const text = 'data: {"choices":[{"delta":{"content":"cache_control is fine"}}]}\n\ndata: [DONE]\n\n';
        const f = (async (_i: unknown, init?: RequestInit) => {
            sent.push(String(init?.body));
            return sse(text);
        }) as typeof fetch;
        const res = await wrapFetchWithCacheControlFallback(f)(URL_, { method: 'POST', body: body() });
        expect(sent).toHaveLength(1);
        expect(await res.text()).toBe(': keep-alive\n\n' + text);
    });
});
