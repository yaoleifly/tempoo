import { describe, expect, it, vi } from 'vitest';
import { convertToModelMessages, type ModelMessage, type UIMessage } from 'ai';
import { mcpToolResultToModelOutput } from './turn-history';
import { sanitizeModelMessages } from './modelMessageSanitizer';

// Real shape captured from a thread wedged on Kimi coding plan (k3.2-flash):
// `nodeRepl.write(Object.keys(browser.tabs).join(","))` on a Proxy tabs object
// printed `{"ok":true,"value":true}` followed by an empty text line.
const RAW_MCP_OUTPUT = {
    content: [
        { type: 'text', text: '{"ok":true,"value":true}' },
        { type: 'text', text: '' },
    ],
    isError: false,
};

function collectEmptyToolResultTexts(messages: ModelMessage[]): string[] {
    const found: string[] = [];
    for (const m of messages) {
        if (m.role !== 'tool' || !Array.isArray(m.content)) continue;
        for (const part of m.content) {
            const output = (part as { output?: { type?: string; value?: unknown } }).output;
            if (output?.type !== 'content' || !Array.isArray(output.value)) continue;
            for (const block of output.value) {
                const b = block as { type?: string; text?: unknown };
                if (b?.type === 'text' && b.text === '') found.push((part as { toolCallId?: string }).toolCallId ?? '');
            }
        }
    }
    return found;
}

describe('mcpToolResultToModelOutput with empty text blocks', () => {
    it('drops empty text blocks while keeping non-empty ones', () => {
        const out = mcpToolResultToModelOutput({ output: RAW_MCP_OUTPUT });
        expect(out).toEqual({
            type: 'content',
            value: [{ type: 'text', text: '{"ok":true,"value":true}' }],
        });
    });

    it('keeps whitespace-only text blocks (providers accept them)', () => {
        const out = mcpToolResultToModelOutput({
            output: { content: [{ type: 'text', text: ' ' }, { type: 'text', text: '\n' }, { type: 'text', text: '' }] },
        });
        expect(out).toEqual({
            type: 'content',
            value: [
                { type: 'text', text: ' ' },
                { type: 'text', text: '\n' },
            ],
        });
    });

    it('falls back to non-empty JSON text when only empty text blocks were returned', () => {
        const raw = { content: [{ type: 'text', text: '' }], isError: false };
        const out = mcpToolResultToModelOutput({ output: raw });
        expect(out).toEqual({ type: 'text', value: JSON.stringify(raw) });
    });

    it('does not emit empty text for an embedded text resource with empty text', () => {
        const out = mcpToolResultToModelOutput({
            output: { content: [{ type: 'resource', resource: { uri: 'file:///x', text: '' } }] },
        });
        expect(out).toEqual({
            type: 'content',
            value: [{ type: 'text', text: '[resource: file:///x]' }],
        });
    });

    it('converts an assistant UI message via convertToModelMessages with zero empty tool-result text blocks', async () => {
        const uiMessages = [
            { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'check tabs' }] },
            {
                id: 'a1',
                role: 'assistant',
                parts: [
                    { type: 'step-start' },
                    {
                        type: 'tool-opencli-mcp__js',
                        toolCallId: 'tool_eF4i7pJcxfwQowe3dhWQvttz',
                        state: 'output-available',
                        input: { code: 'nodeRepl.write(Object.keys(browser.tabs).join(","));' },
                        output: RAW_MCP_OUTPUT,
                    },
                ],
            },
        ] as unknown as UIMessage[];
        const modelMessages = await convertToModelMessages(uiMessages, {
            tools: { 'opencli-mcp__js': { toModelOutput: mcpToolResultToModelOutput } as never },
        });
        expect(modelMessages.filter(m => m.role === 'tool').length).toBeGreaterThan(0);
        expect(collectEmptyToolResultTexts(modelMessages)).toEqual([]);
    });
});

describe('sanitizeModelMessages with empty text blocks in tool results', () => {
    it('removes empty text blocks from replayed tool-result content outputs', () => {
        const messages = [
            {
                role: 'tool',
                content: [
                    {
                        type: 'tool-result',
                        toolCallId: 'call-1',
                        toolName: 'opencli-mcp__js',
                        output: {
                            type: 'content',
                            value: [
                                { type: 'text', text: '{"ok":true,"value":true}' },
                                { type: 'text', text: '' },
                            ],
                        },
                    },
                ],
            },
        ] as unknown as ModelMessage[];
        const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
        try {
            const { messages: out } = sanitizeModelMessages(messages);
            expect(collectEmptyToolResultTexts(out)).toEqual([]);
            const content = (out[0] as unknown as { content: Array<{ output: { value: unknown[] } }> }).content[0].output;
            expect(content.value).toEqual([{ type: 'text', text: '{"ok":true,"value":true}' }]);
        } finally {
            warn.mockRestore();
        }
    });

    it('falls back to a non-empty text output when every item in output.value was an empty text block', () => {
        const messages = [
            {
                role: 'tool',
                content: [
                    {
                        type: 'tool-result',
                        toolCallId: 'call-2',
                        toolName: 'srv__noop',
                        output: { type: 'content', value: [{ type: 'text', text: '' }] },
                    },
                ],
            },
        ] as unknown as ModelMessage[];
        const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
        try {
            const { messages: out } = sanitizeModelMessages(messages);
            const part = (out[0] as unknown as { content: Array<{ output: { type: string; value: unknown } }> }).content[0];
            expect(part.output.type).toBe('text');
            expect(typeof part.output.value).toBe('string');
            expect((part.output.value as string).length).toBeGreaterThan(0);
        } finally {
            warn.mockRestore();
        }
    });

    it('keeps whitespace-only text blocks and leaves clean tool results as the same instance', () => {
        const clean = [
            {
                role: 'tool',
                content: [
                    {
                        type: 'tool-result',
                        toolCallId: 'call-3',
                        toolName: 'srv__ws',
                        output: { type: 'content', value: [{ type: 'text', text: ' ' }] },
                    },
                ],
            },
        ] as unknown as ModelMessage[];
        const { messages: out } = sanitizeModelMessages(clean);
        expect(out).toBe(clean);
    });
});
