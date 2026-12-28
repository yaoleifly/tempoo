import { describe, expect, it, vi } from 'vitest';
import type { ModelMessage, UIMessage } from 'ai';
import { buildEffectiveMessages } from './compaction-view';
import {
    clearingMark,
    applyToolOutputsCleared,
    clearedToolOutputNote,
    clearOldModelToolOutputs,
    clearOldUIToolOutputs,
    planToolOutputClearing,
    toolOutputProtectTokens,
} from './tool-output-clearing';

const big = (n: number, ch = 'x') => ch.repeat(n);

function toolPart(id: string, output: unknown) {
    return { type: 'tool-Bash', toolCallId: id, state: 'output-available', input: { command: 'ls' }, output };
}

/** One assistant row with `n` tool calls, each returning `size` chars. */
function agentTurn(n: number, size: number): UIMessage[] {
    const parts: unknown[] = [];
    for (let i = 0; i < n; i++) parts.push({ type: 'step-start' }, toolPart(`c${i}`, big(size, String.fromCharCode(97 + (i % 26)))));
    parts.push({ type: 'text', text: 'done' });
    return [
        { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'go' }] },
        { id: 'a1', role: 'assistant', parts } as UIMessage,
    ];
}

describe('planToolOutputClearing', () => {
    const entries = (n: number, tokens: number) => Array.from({ length: n }, (_, i) => ({ toolCallId: `c${i}`, tokens, chars: tokens * 4 }));

    it('clears everything older than the newest outputs it protects', () => {
        const plan = planToolOutputClearing(entries(10, 2_000), 5_000);
        expect(plan?.through).toBe('c6');
        expect([...(plan?.cleared ?? [])].sort()).toEqual(['c0', 'c1', 'c2', 'c3', 'c4', 'c5', 'c6']);
    });

    it('keeps the last three whole however big they are', () => {
        expect(planToolOutputClearing(entries(3, 50_000), 1)).toBeNull();
        expect(planToolOutputClearing(entries(4, 50_000), 1)?.through).toBe('c0');
    });

    it('does nothing when the saving is small', () => {
        expect(planToolOutputClearing(entries(6, 500), 1)).toBeNull();
    });

    it('steps over outputs that may not be cleared', () => {
        const e = entries(8, 5_000);
        e[4].chars = null as unknown as number;
        expect(planToolOutputClearing(e, 1)?.through).toBe('c3');
    });

    it('protects nothing extra without a budget, and clears nothing', () => {
        expect(toolOutputProtectTokens(undefined)).toBe(Infinity);
        expect(planToolOutputClearing(entries(50, 5_000), toolOutputProtectTokens(undefined))).toBeNull();
        expect(toolOutputProtectTokens(1_000_000)).toBe(40_000);
    });
});

describe('clearOldUIToolOutputs', () => {
    it('turns old outputs into notes, returns their originals, and leaves the newest and small ones alone', () => {
        const msgs = agentTurn(12, 20_000);
        const assistant = msgs[1];
        (assistant.parts as unknown[]).splice(1, 0, toolPart('small', 'ok'));
        const out = clearOldUIToolOutputs(msgs, 10_000);
        expect(out.through).toBe('c8');
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const outputs = Object.fromEntries((out.messages[1].parts as any[]).filter(p => p.toolCallId).map(p => [p.toolCallId, p.output]));
        expect(outputs.small).toBe('ok');
        expect(outputs.c0).toBe(clearedToolOutputNote(20_000, 'c0'));
        expect(outputs.c8).toBe(clearedToolOutputNote(20_000, 'c8'));
        expect(outputs.c9).toBe(big(20_000, 'j'));
        // The originals, whole, for the archive; the input is not touched.
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        expect((out.originals[0].parts as any[]).map(p => p.toolCallId)).toEqual(['c0', 'c1', 'c2', 'c3', 'c4', 'c5', 'c6', 'c7', 'c8']);
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        expect((out.originals[0].parts[0] as any).output).toBe(big(20_000, 'a'));
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        expect((msgs[1].parts[2] as any).output).toBe(big(20_000, 'a'));
    });

    it('never clears an output that carries an image', () => {
        const msgs = agentTurn(10, 20_000);
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        (msgs[1].parts[1] as any).output = { content: big(20_000), image_base64: 'AAAA' };
        const out = clearOldUIToolOutputs(msgs, 10_000);
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        expect((out.messages[1].parts[1] as any).output.image_base64).toBe('AAAA');
    });

    it('is what the view makes of the persisted boundary', () => {
        const msgs = agentTurn(12, 20_000);
        const out = clearOldUIToolOutputs(msgs, 10_000);
        expect(applyToolOutputsCleared(msgs, out.through)).toEqual(out.messages);
        expect(applyToolOutputsCleared(msgs, 'gone')).toBe(msgs);
        expect(applyToolOutputsCleared(msgs, null)).toBe(msgs);
    });
});

describe('clearOldModelToolOutputs', () => {
    it('clears old tool results in a running turn', () => {
        const msgs: ModelMessage[] = [{ role: 'user', content: 'go' }];
        for (let i = 0; i < 10; i++) {
            msgs.push({ role: 'assistant', content: [{ type: 'tool-call', toolCallId: `c${i}`, toolName: 'Bash', input: {} }] });
            msgs.push({ role: 'tool', content: [{ type: 'tool-result', toolCallId: `c${i}`, toolName: 'Bash', output: { type: 'text', value: big(20_000) } }] });
        }
        const out = clearOldModelToolOutputs(msgs, 10_000);
        expect(out.through).toBe('c6');
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const result = (i: number) => (out.messages[2 + 2 * i] as any).content[0];
        expect(result(0).output).toEqual({ type: 'text', value: clearedToolOutputNote(20_000, 'c0') });
        expect(result(7).output.value).toBe(big(20_000));
        expect(out.originals).toHaveLength(7);
    });
});

describe('buildEffectiveMessages with a clearing boundary', () => {
    it('applies the boundary the newest indicator row carries', () => {
        const [u, a] = agentTurn(6, 20_000);
        const rows = [
            { id: 't--u1', message: u, metadata: null },
            { id: 't--a1', message: a, metadata: null },
            {
                id: 't--compaction-1',
                message: { id: 'compaction-1', role: 'assistant', parts: [{ type: 'text', text: 'Compacted' }] } as UIMessage,
                metadata: { isCompactionIndicator: true, compactionSummary: 'earlier', toolOutputsClearedThrough: 'c2' },
            },
        ];
        const out = buildEffectiveMessages(rows);
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const tools = out.flatMap(m => m.parts as any[]).filter(p => p.toolCallId);
        expect(tools.map(p => p.output.startsWith('[Output cleared'))).toEqual([true, true, true, false, false, false]);

        // A newer boundary whose call is gone leaves the older one in force (GitHub #670).
        const gone = { id: 't--a2', message: { id: 'a2', role: 'assistant', parts: [{ type: 'text', text: 'on' }] } as UIMessage, metadata: { toolOutputsClearedThrough: 'c1_dup_4' } };
        const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
        const again = () =>
            buildEffectiveMessages([...rows, gone])
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                .flatMap(m => m.parts as any[])
                .filter(p => p.toolCallId)
                .map(p => p.output.startsWith('[Output cleared'));
        expect(again()).toEqual([true, true, true, false, false, false]);
        expect(again()).toEqual([true, true, true, false, false, false]);
        expect(warn).toHaveBeenCalledTimes(1);
        warn.mockRestore();
    });

    it('says nothing when a later summary folded the call', () => {
        const [u] = agentTurn(1, 10);
        const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
        expect(clearingMark([u], [{ toolOutputsClearedThrough: 'c2' }, { isCompactionIndicator: true, compactionSummary: 's' }])).toBeNull();
        expect(warn).not.toHaveBeenCalled();
        expect(clearingMark([u], [{ isCompactionIndicator: true, toolOutputsClearedThrough: 'c3' }])).toBeNull();
        expect(warn).toHaveBeenCalledTimes(1);
        warn.mockRestore();
    });
});
