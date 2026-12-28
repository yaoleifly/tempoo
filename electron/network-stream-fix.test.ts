import { describe, expect, it } from 'vitest';
import { createParser } from 'eventsource-parser';
import { createOpenAI } from '@ai-sdk/openai';
import { streamText } from 'ai';
import { createOpenaiCompatible } from './copilot-sdk';
import {
    ALMA_ACTIVITY_KEY_HEADER,
    addSSEActivityListener,
    addSSEKeepaliveListener,
    createOpenAIStreamFixTransform,
    fixSSELine,
    isKeepaliveSSELine,
    isNonObjectDataLine,
    setOnFunctionCallDone,
    wrapFetchWithOpenAIStreamFix,
} from './network';

async function runTransform(input: string): Promise<string> {
    const encoder = new TextEncoder();
    const source = new ReadableStream<Uint8Array>({
        start(controller) {
            controller.enqueue(encoder.encode(input));
            controller.close();
        },
    });
    return new Response(source.pipeThrough(createOpenAIStreamFixTransform())).text();
}

function parseEvents(text: string): string[] {
    const events: string[] = [];
    const parser = createParser({ onEvent: e => events.push(e.data) });
    parser.feed(text);
    return events;
}

describe('isNonObjectDataLine', () => {
    it('flags bare JSON values', () => {
        expect(isNonObjectDataLine('data: null')).toBe(true);
        expect(isNonObjectDataLine('data:null')).toBe(true);
        expect(isNonObjectDataLine('data: 42')).toBe(true);
        expect(isNonObjectDataLine('data: "ping"')).toBe(true);
    });

    it('keeps objects, [DONE], empty and non-JSON data', () => {
        expect(isNonObjectDataLine('data: {"a":1}')).toBe(false);
        expect(isNonObjectDataLine('data: [DONE]')).toBe(false);
        expect(isNonObjectDataLine('data: ')).toBe(false);
        expect(isNonObjectDataLine('data: not json')).toBe(false);
        expect(isNonObjectDataLine(': keepalive')).toBe(false);
    });
});

describe('createOpenAIStreamFixTransform', () => {
    it('drops a `data: null` event between chunks without breaking the stream', async () => {
        const chunk = (content: string) =>
            `data: ${JSON.stringify({ id: 'x', object: 'chat.completion.chunk', created: 1, model: 'm', choices: [{ index: 0, delta: { content } }] })}\n\n`;
        const out = await runTransform(chunk('Hel') + 'data: null\n\n' + chunk('lo') + 'data: [DONE]\n\n');
        const events = parseEvents(out);
        expect(events).toHaveLength(3);
        expect(events.map(e => (e === '[DONE]' ? e : JSON.parse(e).choices[0].delta.content))).toEqual(['Hel', 'lo', '[DONE]']);
    });

    it('recovers Responses SSE text deltas missing item_id and response.created missing created_at through @ai-sdk/openai', async () => {
        const sse = [
            {
                type: 'response.created',
                response: {
                    id: 'resp_openkodo_1',
                    model: 'deepseek-v4.1-flash-1214',
                    object: 'response',
                    output: [],
                    status: 'in_progress',
                    store: false,
                },
            },
            {
                type: 'response.output_item.added',
                output_index: 0,
                item: { type: 'reasoning', id: 'rs_1', encrypted_content: null },
            },
            {
                type: 'response.reasoning_summary_text.delta',
                item_id: 'rs_1',
                summary_index: 0,
                delta: 'Compute 2+2 in English first.',
            },
            {
                type: 'response.output_item.done',
                output_index: 0,
                item: { type: 'reasoning', id: 'rs_1', encrypted_content: null },
            },
            {
                type: 'response.output_item.added',
                output_index: 1,
                item: { type: 'message', id: 'msg_1', role: 'assistant', status: 'in_progress', content: [] },
            },
            // Missing item_id AND gateway hardcoding output_index: 0 instead of 1
            {
                type: 'response.output_text.delta',
                output_index: 0,
                content_index: 0,
                delta: '2+2',
            },
            // Empty-string item_id and omitted output_index
            {
                type: 'response.output_text.delta',
                item_id: '',
                content_index: 0,
                delta: '等于4。',
            },
            {
                type: 'response.output_text.done',
                output_index: 1,
                content_index: 0,
                text: '2+2等于4。',
            },
            {
                type: 'response.output_item.done',
                output_index: 1,
                item: {
                    type: 'message',
                    id: 'msg_1',
                    role: 'assistant',
                    status: 'completed',
                    content: [{ type: 'output_text', text: '2+2等于4。', annotations: [] }],
                },
            },
            {
                type: 'response.completed',
                response: {
                    id: 'resp_openkodo_1',
                    incomplete_details: null,
                    output: [
                        {
                            type: 'message',
                            id: 'msg_1',
                            role: 'assistant',
                            content: [{ type: 'output_text', text: '2+2等于4。', annotations: [] }],
                        },
                    ],
                    usage: {
                        input_tokens: 12,
                        output_tokens: 30,
                        output_tokens_details: { reasoning_tokens: 18 },
                    },
                },
            },
        ]
            .map(ev => `data: ${JSON.stringify(ev)}\r\n\r\n`)
            .join('');

        // Feed in small multi-byte-splitting chunks to exercise UTF-8 + CRLF streaming boundaries
        const encoded = new TextEncoder().encode(sse);
        const chunkedBody = new ReadableStream<Uint8Array>({
            start(controller) {
                for (let i = 0; i < encoded.length; i += 17) {
                    controller.enqueue(encoded.slice(i, i + 17));
                }
                controller.close();
            },
        });

        const fetchFn = wrapFetchWithOpenAIStreamFix(
            (async () => new Response(chunkedBody, { headers: { 'content-type': 'text/event-stream; charset=utf-8' } })) as typeof fetch
        );
        const openai = createOpenAI({ apiKey: 'test-key', baseURL: 'https://api.example.test/v1', fetch: fetchFn });
        const result = streamText({ model: openai.responses('deepseek-v4.1-flash-1214'), prompt: '2+2=?' });

        expect(await result.text).toBe('2+2等于4。');
        expect(await result.reasoningText).toBe('Compute 2+2 in English first.');
        expect(await result.finishReason).toBe('stop');
        expect((await result.response).id).toBe('resp_openkodo_1');
    });

    it('backfills missing item_id and reconciles hardcoded-0 or omitted output_index on reasoning and function_call chunks', async () => {
        const doneIds: string[] = [];
        setOnFunctionCallDone(id => doneIds.push(id));
        try {
            const sse = [
                { type: 'response.created', response: { id: 'resp_fc' } },
                { type: 'response.output_item.added', output_index: 0, item: { type: 'reasoning', id: 'rs_9' } },
                // Omitted item_id AND omitted summary_index
                { type: 'response.reasoning_summary_text.delta', output_index: 0, delta: 'Calling weather tool.' },
                { type: 'response.output_item.done', output_index: 0, item: { type: 'reasoning', id: 'rs_9' } },
                {
                    type: 'response.output_item.added',
                    output_index: 1,
                    item: { type: 'function_call', id: 'fc_9', call_id: 'call_9', name: 'get_weather', arguments: '' },
                },
                // Hardcoded output_index: 0 after reasoning at 0, plus omitted output_index on second delta and done
                { type: 'response.function_call_arguments.delta', output_index: 0, delta: '{"city":' },
                { type: 'response.function_call_arguments.delta', delta: '"Shanghai"}' },
                { type: 'response.function_call_arguments.done', arguments: '{"city":"Shanghai"}' },
                {
                    type: 'response.output_item.done',
                    output_index: 0,
                    item: {
                        type: 'function_call',
                        call_id: 'call_9',
                        name: 'get_weather',
                        arguments: '{"city":"Shanghai"}',
                        status: 'completed',
                    },
                },
                {
                    type: 'response.completed',
                    response: { incomplete_details: null, usage: { input_tokens: 8, output_tokens: 16 } },
                },
            ]
                .map(ev => `data:${JSON.stringify(ev)}\n\n`)
                .join('');

            const fetchFn = wrapFetchWithOpenAIStreamFix((async () => new Response(sse, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch);
            const openai = createOpenAI({ apiKey: 'test-key', baseURL: 'https://api.example.test/v1', fetch: fetchFn });
            const model = openai.responses('deepseek-v4.1-flash-1214');
            const { stream } = await model.doStream({
                prompt: [{ role: 'user', content: [{ type: 'text', text: 'Weather?' }] }],
            });
            const parts: Array<{ type: string; [k: string]: unknown }> = [];
            const reader = stream.getReader();
            for (;;) {
                const { done, value } = await reader.read();
                if (done) break;
                parts.push(value as { type: string; [k: string]: unknown });
            }

            expect(doneIds).toEqual(['fc_9']);
            expect(parts.filter(p => p.type === 'reasoning-delta').map(p => p.delta)).toEqual(['Calling weather tool.']);
            expect(parts.filter(p => p.type === 'tool-input-delta').map(p => p.delta)).toEqual(['{"city":', '"Shanghai"}']);
            expect(parts.find(p => p.type === 'tool-call')).toMatchObject({
                toolCallId: 'call_9',
                toolName: 'get_weather',
                input: '{"city":"Shanghai"}',
            });
            expect(parts.find(p => p.type === 'response-metadata')).toMatchObject({ id: 'resp_fc', modelId: '' });
        } finally {
            setOnFunctionCallDone(null);
        }
    });

    it('does not let closed explicit item_ids hijack sibling open parallel tool calls', async () => {
        const sse = [
            { type: 'response.created', response: { id: 'resp_par' } },
            {
                type: 'response.output_item.added',
                output_index: 0,
                item: { type: 'function_call', id: 'fc_1', call_id: 'call_1', name: 'tool_a', arguments: '' },
            },
            {
                type: 'response.output_item.added',
                output_index: 1,
                item: { type: 'function_call', id: 'fc_2', call_id: 'call_2', name: 'tool_b', arguments: '' },
            },
            { type: 'response.function_call_arguments.delta', item_id: 'fc_1', output_index: 0, delta: '{"a":1}' },
            {
                type: 'response.output_item.done',
                output_index: 0,
                item: { type: 'function_call', id: 'fc_1', call_id: 'call_1', name: 'tool_a', arguments: '{"a":1}', status: 'completed' },
            },
            // Late function_call_arguments.done and duplicate output_item.done for closed fc_1 must not hijack open fc_2 at output_index: 1
            { type: 'response.function_call_arguments.done', item_id: 'fc_1', output_index: 0, arguments: '{"a":1}' },
            {
                type: 'response.output_item.done',
                output_index: 0,
                item: { type: 'function_call', id: 'fc_1', call_id: 'call_1', name: 'tool_a', arguments: '{"a":1}', status: 'completed' },
            },
            { type: 'response.function_call_arguments.delta', delta: '{"b":2}' },
            {
                type: 'response.output_item.done',
                output_index: 1,
                item: { type: 'function_call', id: 'fc_2', call_id: 'call_2', name: 'tool_b', arguments: '{"b":2}', status: 'completed' },
            },
            { type: 'response.completed', response: { incomplete_details: null, usage: { input_tokens: 8, output_tokens: 16 } } },
        ]
            .map(ev => `data:${JSON.stringify(ev)}\n\n`)
            .join('');

        const fetchFn = wrapFetchWithOpenAIStreamFix((async () => new Response(sse, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch);
        const openai = createOpenAI({ apiKey: 'test-key', baseURL: 'https://api.example.test/v1', fetch: fetchFn });
        const { stream } = await openai.responses('deepseek-v4.1-flash-1214').doStream({
            prompt: [{ role: 'user', content: [{ type: 'text', text: 'Run both' }] }],
        });
        const parts: Array<{ type: string; [k: string]: unknown }> = [];
        const reader = stream.getReader();
        for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            parts.push(value as { type: string; [k: string]: unknown });
        }
        expect(parts.filter(p => p.type === 'tool-input-delta').map(p => p.delta)).toEqual(['{"a":1}', '{"b":2}']);
        expect(parts.find(p => p.type === 'tool-call' && p.toolCallId === 'call_2')).toMatchObject({
            toolCallId: 'call_2',
            toolName: 'tool_b',
            input: '{"b":2}',
        });
    });

    it('recovers visible text from output_text.done, output_item.done, or response.completed when deltas were omitted, without duplicating spec-compliant streams', async () => {
        const runResponsesText = async (events: unknown[]) => {
            const sse = events.map(ev => `data: ${JSON.stringify(ev)}\n\n`).join('');
            const fetchFn = wrapFetchWithOpenAIStreamFix((async () => new Response(sse, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch);
            const openai = createOpenAI({ apiKey: 'test-key', baseURL: 'https://api.example.test/v1', fetch: fetchFn });
            const result = streamText({ model: openai.responses('gpt-5'), prompt: 'hi' });
            return await result.text;
        };

        const usage = { input_tokens: 5, output_tokens: 5 };

        // 1. Text only in response.output_text.done
        expect(
            await runResponsesText([
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_done_only' } },
                { type: 'response.output_text.done', output_index: 0, content_index: 0, text: 'from text.done' },
                {
                    type: 'response.output_item.done',
                    output_index: 0,
                    item: { type: 'message', id: 'msg_done_only', content: [{ type: 'output_text', text: 'from text.done' }] },
                },
                { type: 'response.completed', response: { incomplete_details: null, usage } },
            ])
        ).toBe('from text.done');

        // 2. Text only in response.output_item.done
        expect(
            await runResponsesText([
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_item_done' } },
                {
                    type: 'response.output_item.done',
                    output_index: 0,
                    item: { type: 'message', id: 'msg_item_done', content: [{ type: 'output_text', text: 'from item.done' }] },
                },
                { type: 'response.completed', response: { incomplete_details: null, usage } },
            ])
        ).toBe('from item.done');

        // 3. Text only in response.completed.response.output
        expect(
            await runResponsesText([
                {
                    type: 'response.completed',
                    response: {
                        incomplete_details: null,
                        output: [{ type: 'message', id: 'msg_completed', role: 'assistant', content: [{ type: 'output_text', text: 'from completed' }] }],
                        usage,
                    },
                },
            ])
        ).toBe('from completed');

        // 4. output_item.added -> output_item.done (no content) -> response.completed with output_text, using event: headers
        const runNamedSSE = async (events: Array<{ type: string; [k: string]: unknown }>) => {
            const sse = events.map(ev => `event: ${ev.type}\ndata: ${JSON.stringify(ev)}\n\n`).join('');
            const fetchFn = wrapFetchWithOpenAIStreamFix((async () => new Response(sse, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch);
            const rawRes = await fetchFn('https://api.example.test/v1/responses');
            const wire = await rawRes.text();
            const parsed: Array<{ event?: string; type?: string }> = [];
            const parser = createParser({
                onEvent(e) {
                    parsed.push({ event: e.event, type: (JSON.parse(e.data) as { type?: string }).type });
                },
            });
            parser.feed(wire);
            for (const p of parsed) {
                expect(p.event).toBe(p.type);
            }
            const fetchFn2 = wrapFetchWithOpenAIStreamFix(
                (async () => new Response(sse, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch
            );
            const openai = createOpenAI({ apiKey: 'test-key', baseURL: 'https://api.example.test/v1', fetch: fetchFn2 });
            return await streamText({ model: openai.responses('gpt-5'), prompt: 'hi' }).text;
        };
        expect(
            await runNamedSSE([
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_no_content_done' } },
                { type: 'response.output_item.done', output_index: 0, item: { type: 'message', id: 'msg_no_content_done' } },
                {
                    type: 'response.completed',
                    response: {
                        incomplete_details: null,
                        output: [
                            {
                                type: 'message',
                                id: 'msg_no_content_done',
                                role: 'assistant',
                                content: [{ type: 'output_text', text: 'from completed after bare done' }],
                            },
                        ],
                        usage,
                    },
                },
            ])
        ).toBe('from completed after bare done');

        // 5. Multi-message stream (commentary with deltas + final_answer without deltas) & re-added/unindexed delta non-duplication
        expect(
            await runResponsesText([
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_c', phase: 'commentary' } },
                { type: 'response.output_text.delta', output_index: 0, delta: 'step1 ' },
                // Duplicate output_item.added and output_text.done at content_index: 1 after unindexed delta must not duplicate step1
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_c', phase: 'commentary' } },
                { type: 'response.output_text.done', output_index: 0, content_index: 1, text: 'step1 ' },
                {
                    type: 'response.output_item.done',
                    output_index: 0,
                    item: { type: 'message', id: 'msg_c', phase: 'commentary', content: [{ type: 'output_text', text: 'step1 ' }] },
                },
                {
                    type: 'response.completed',
                    response: {
                        incomplete_details: null,
                        output: [
                            { type: 'message', id: 'msg_c', role: 'assistant', phase: 'commentary', content: [{ type: 'output_text', text: 'step1 ' }] },
                            { type: 'message', id: 'msg_f', role: 'assistant', phase: 'final_answer', content: [{ type: 'output_text', text: 'final2' }] },
                        ],
                        usage,
                    },
                },
            ])
        ).toBe('step1 final2');

        // 6. Closed commentary message + already-open final_answer message with omitted deltas must not cross-alias in response.completed
        expect(
            await runResponsesText([
                { type: 'response.output_item.added', output_index: 1, item: { type: 'message', id: 'msg_c2', phase: 'commentary' } },
                { type: 'response.output_text.delta', item_id: 'msg_c2', output_index: 1, content_index: 0, delta: 'Checking files... ' },
                {
                    type: 'response.output_item.done',
                    output_index: 1,
                    item: { type: 'message', id: 'msg_c2', phase: 'commentary', content: [{ type: 'output_text', text: 'Checking files... ' }] },
                },
                { type: 'response.output_item.added', output_index: 2, item: { type: 'message', id: 'msg_f2', phase: 'final_answer' } },
                {
                    type: 'response.completed',
                    response: {
                        incomplete_details: null,
                        output: [
                            {
                                type: 'message',
                                id: 'msg_c2',
                                role: 'assistant',
                                phase: 'commentary',
                                content: [{ type: 'output_text', text: 'Checking files... ' }],
                            },
                            { type: 'message', id: 'msg_f2', role: 'assistant', phase: 'final_answer', content: [{ type: 'output_text', text: 'Done: 42.' }] },
                        ],
                        usage,
                    },
                },
            ])
        ).toBe('Checking files... Done: 42.');

        // 7. Spec-compliant stream with delta + text.done + item.done + completed emits text ONCE, and ignores orphan delta before output_item.added
        expect(
            await runResponsesText([
                { type: 'response.output_text.delta', delta: 'orphan before item added' },
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'msg_spec' } },
                { type: 'response.output_text.delta', item_id: 'msg_spec', output_index: 0, content_index: 0, delta: 'spec ' },
                { type: 'response.output_text.delta', item_id: 'msg_spec', output_index: 0, content_index: 0, delta: 'ok' },
                { type: 'response.output_text.done', item_id: 'msg_spec', output_index: 0, content_index: 0, text: 'spec ok' },
                {
                    type: 'response.output_item.done',
                    output_index: 0,
                    item: { type: 'message', id: 'msg_spec', content: [{ type: 'output_text', text: 'spec ok' }] },
                },
                {
                    type: 'response.completed',
                    response: {
                        incomplete_details: null,
                        output: [{ type: 'message', id: 'msg_spec', role: 'assistant', content: [{ type: 'output_text', text: 'spec ok' }] }],
                        usage,
                    },
                },
            ])
        ).toBe('spec ok');

        // 8. Copilot puts another id on every event: its reader still shows the text once
        const runCopilotText = async (events: unknown[]) => {
            const sse = events.map(ev => `data: ${JSON.stringify(ev)}\n\n`).join('');
            const fetchFn = wrapFetchWithOpenAIStreamFix((async () => new Response(sse, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch);
            const copilot = createOpenaiCompatible({ apiKey: 'test-key', baseURL: 'https://api.example.test/v1', fetch: fetchFn });
            return await streamText({ model: copilot.responses('gpt-5'), prompt: 'hi' }).text;
        };
        expect(
            await runCopilotText([
                { type: 'response.created', response: { id: 'resp_c', created_at: 1, model: 'gpt-5' } },
                { type: 'response.output_item.added', output_index: 0, item: { type: 'message', id: 'A' } },
                { type: 'response.output_text.delta', item_id: 'B', output_index: 0, content_index: 0, delta: 'once ' },
                { type: 'response.output_text.delta', item_id: 'C', output_index: 0, content_index: 0, delta: 'only' },
                { type: 'response.output_text.done', item_id: 'D', output_index: 0, content_index: 0, text: 'once only' },
                {
                    type: 'response.output_item.done',
                    output_index: 0,
                    item: { type: 'message', id: 'E', content: [{ type: 'output_text', text: 'once only' }] },
                },
                {
                    type: 'response.completed',
                    response: {
                        incomplete_details: null,
                        output: [{ type: 'message', id: 'F', role: 'assistant', content: [{ type: 'output_text', text: 'once only' }] }],
                        usage,
                    },
                },
            ])
        ).toBe('once only');
    });

    it('stateless fixSSELine populates missing created_at on response.created with an id while leaving empty stubs untouched', () => {
        const untouched = 'data: {"type":"response.created","response":{}}';
        expect(fixSSELine(untouched)).toBe(untouched);

        const fixed = JSON.parse(fixSSELine('data: {"type":"response.created","response":{"id":"resp_1","model":"m"}}').slice(6));
        expect(fixed.response.id).toBe('resp_1');
        expect(fixed.response.model).toBe('m');
        expect(typeof fixed.response.created_at).toBe('number');
    });
});

describe('SSE activity keepalive is scoped to its own generation', () => {
    const sseResponse = () => new Response('data: {"a":1}\n\n: ping\n\n', { headers: { 'content-type': 'text/event-stream' } });

    async function stream(headers?: Record<string, string>) {
        const fetchFn = wrapFetchWithOpenAIStreamFix((async () => sseResponse()) as typeof fetch);
        const res = await fetchFn('https://example.test/v1/chat/completions', headers ? { headers } : undefined);
        await res.text();
    }

    it('wakes only the listener whose key the request carries', async () => {
        let mine = 0;
        let other = 0;
        const offMine = addSSEActivityListener('turn-a', () => mine++);
        const offOther = addSSEActivityListener('turn-b', () => other++);
        try {
            await stream({ [ALMA_ACTIVITY_KEY_HEADER]: 'turn-a' });
            expect(mine).toBeGreaterThan(0);
            expect(other).toBe(0);
        } finally {
            offMine();
            offOther();
        }
    });

    it('untagged SSE traffic (title generation, memory) keeps no turn alive', async () => {
        let calls = 0;
        const off = addSSEActivityListener('stuck-turn', () => calls++);
        try {
            await stream();
            await stream({ 'x-other': '1' });
            expect(calls).toBe(0);
        } finally {
            off();
        }
    });

    it('unsubscribing one listener leaves the others on the same key', async () => {
        let a = 0;
        let b = 0;
        const offA = addSSEActivityListener('turn-c', () => a++);
        const offB = addSSEActivityListener('turn-c', () => b++);
        offA();
        try {
            await stream({ [ALMA_ACTIVITY_KEY_HEADER]: 'turn-c' });
            expect(a).toBe(0);
            expect(b).toBeGreaterThan(0);
        } finally {
            offB();
        }
    });
});

describe('gateway keepalives are not activity', () => {
    it('tells keepalive lines from output', () => {
        expect(isKeepaliveSSELine(': keepalive')).toBe(true);
        expect(isKeepaliveSSELine('event: ping')).toBe(true);
        expect(isKeepaliveSSELine('data: {"type":"ping"}')).toBe(true);
        expect(isKeepaliveSSELine('event: response.in_progress')).toBe(true);
        expect(isKeepaliveSSELine('data: {"type":"response.in_progress","response":{"id":"r","status":"in_progress","output":[{"type":"message"}]}}')).toBe(
            true
        );
        expect(isKeepaliveSSELine('data: {"type":"response.output_text.delta","delta":"hi"}')).toBe(false);
        expect(isKeepaliveSSELine('event: response.reasoning_summary_text.delta')).toBe(false);
        expect(isKeepaliveSSELine('data: {"choices":[{"delta":{"content":"\\"type\\":\\"ping\\""}}]}')).toBe(false);
        expect(isKeepaliveSSELine('data: [DONE]')).toBe(false);
    });

    it('a stream of only keepalives (upstream hung behind Magpie) wakes no watchdog', async () => {
        let calls = 0;
        let keepalives = 0;
        const off = addSSEActivityListener('hung-turn', () => calls++);
        const offKa = addSSEKeepaliveListener('hung-turn', () => keepalives++);
        const body =
            'event: response.created\ndata: {"type":"response.created","response":{}}\n\n' +
            ': keepalive\n\n'.repeat(3) +
            'event: response.in_progress\ndata: {"type":"response.in_progress","response":{}}\n\n'.repeat(3);
        try {
            const fetchFn = wrapFetchWithOpenAIStreamFix(
                (async () => new Response(body, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch
            );
            await (await fetchFn('https://example.test/v1/responses', { headers: { [ALMA_ACTIVITY_KEY_HEADER]: 'hung-turn' } })).text();
            expect(calls).toBe(0);
            expect(keepalives).toBeGreaterThan(0);
        } finally {
            off();
            offKa();
        }
    });

    it('separates normal data lines, one-shot opening lifecycle events, and explicit keepalives', async () => {
        async function runStream(key: string, body: string) {
            let activity = 0;
            let keepalive = 0;
            const offAct = addSSEActivityListener(key, () => activity++);
            const offKa = addSSEKeepaliveListener(key, () => keepalive++);
            try {
                const fetchFn = wrapFetchWithOpenAIStreamFix(
                    (async () => new Response(body, { headers: { 'content-type': 'text/event-stream' } })) as typeof fetch
                );
                await (await fetchFn('https://example.test/v1/responses', { headers: { [ALMA_ACTIVITY_KEY_HEADER]: key } })).text();
                return { activity, keepalive };
            } finally {
                offAct();
                offKa();
            }
        }

        // Normal data token wakes activity ONLY, never keepalive.
        expect(await runStream('k-data', 'data: {"choices":[{"delta":{"content":"正在生成 Excel..."}}]}\n\n')).toEqual({ activity: 1, keepalive: 0 });
        // Opening response.created + single response.in_progress wake neither (silent reasoning keeps full streamMs).
        expect(
            await runStream(
                'k-open',
                'event: response.created\ndata: {"type":"response.created","response":{}}\n\nevent: response.in_progress\ndata: {"type":"response.in_progress","response":{}}\n\n'
            )
        ).toEqual({ activity: 0, keepalive: 0 });
        // Repeated response.in_progress wakes keepalive ONLY.
        const rep = await runStream(
            'k-rep',
            'event: response.in_progress\ndata: {"type":"response.in_progress","response":{}}\n\nevent: response.in_progress\ndata: {"type":"response.in_progress","response":{}}\n\n'
        );
        expect(rep.activity).toBe(0);
        expect(rep.keepalive).toBeGreaterThan(0);
        // Magpie `: keepalive` and Anthropic `ping` wake keepalive ONLY.
        expect(await runStream('k-ka', ': keepalive\n\nevent: ping\ndata: {"type":"ping"}\n\n')).toEqual({ activity: 0, keepalive: 3 });
    });
});
