// Generates server-go/internal/turns/testdata/compact_decide_fixture.json:
// Node's decideTurnStartCompactionInNode (electron/turn-compact-decide.ts)
// on the scenarios Go's TestCompactDecideMatchesNode replays. To regenerate,
// copy this file to electron/compact-decide-fixture.gen.test.ts, run
// `CD_FIXTURE_OUT=/abs/path.json npx vitest run electron/compact-decide-fixture.gen.test.ts`
// (or take the JSON line between the CDFIXTURE markers).
import { describe, it } from 'vitest';
import type { UIMessage } from 'ai';
import * as fs from 'node:fs';
import { decideTurnStartCompactionInNode, type TurnCompactDecideInput, type TurnCompactDecideRow } from './turn-compact-decide';

const big = (n: number) => 'lorem ipsum dolor sit amet '.repeat(n);

const turns = (n: number, prefix: string, size = 2): UIMessage[] =>
    Array.from({ length: n }, (_, i) => [
        { id: `${prefix}-u${i}`, role: 'user', parts: [{ type: 'text', text: `${prefix} question ${i} ${big(size)}` }] },
        {
            id: `${prefix}-a${i}`,
            role: 'assistant',
            parts: [{ type: 'step-start' }, { type: 'text', text: `${prefix} answer ${i} ${big(size)}` }],
        },
    ]).flat() as UIMessage[];

const userMsg = (id: string, size = 2): UIMessage => ({ id, role: 'user', parts: [{ type: 'text', text: `${id} ${big(size)}` }] }) as UIMessage;

// One agentic assistant row: many steps of tool calls.
const agentic = (id: string, steps: number): UIMessage =>
    ({
        id,
        role: 'assistant',
        parts: Array.from({ length: steps }, (_, i) => [
            { type: 'step-start' },
            { type: 'tool-bash', toolCallId: `${id}-c${i}`, state: 'output-available', input: { command: `ls ${i}` }, output: big(400) },
        ]).flat(),
    }) as unknown as UIMessage;

// One assistant row of Read calls on images (G215): half inline, half cached.
const readImages = (id: string, n: number): UIMessage =>
    ({
        id,
        role: 'assistant',
        parts: Array.from({ length: n }, (_, i) => [
            { type: 'step-start' },
            {
                type: 'tool-Read',
                toolCallId: `${id}-r${i}`,
                state: 'output-available',
                input: { file_path: `/x/shot${i}.png` },
                output:
                    i % 2 === 0
                        ? { is_image: true, mime_type: 'image/png', content: 'Image', image_base64: 'iVBORw0KGgo'.repeat(3000) }
                        : { is_image: true, mime_type: 'image/png', content: 'Image', image_cache_file: `shot${i}.png` },
            },
        ]).flat(),
    }) as unknown as UIMessage;

// One assistant row of MCP calls whose results carry images (G216).
const mcpImages = (id: string, n: number): UIMessage =>
    ({
        id,
        role: 'assistant',
        parts: Array.from({ length: n }, (_, i) => [
            { type: 'step-start' },
            {
                type: 'dynamic-tool',
                toolName: 'mcp__shots__capture',
                toolCallId: `${id}-m${i}`,
                state: 'output-available',
                input: { page: i },
                output: { content: [{ type: 'text', text: `page ${i}` }, { type: 'image', data: 'iVBORw0KGgo'.repeat(2000), mimeType: 'image/png' }] },
            },
        ]).flat(),
    }) as unknown as UIMessage;

const rowsOf = (messages: UIMessage[], meta: Record<string, TurnCompactDecideRow['metadata']> = {}): TurnCompactDecideRow[] =>
    messages.map(m => ({ id: `row-${m.id}`, uiId: m.id, role: m.role, metadata: meta[m.id] ?? {} }));

const indicator = (id: string, extra: TurnCompactDecideRow['metadata'] = {}): TurnCompactDecideRow => ({
    id,
    uiId: id,
    role: 'assistant',
    metadata: { isCompactionIndicator: true, ...extra },
});

const base = (over: Partial<TurnCompactDecideInput>): TurnCompactDecideInput => ({
    threadId: 'thread-cd',
    rows: [],
    messages: [],
    systemPrompt: 'You are Alma. ' + big(10),
    toolDefinitionTokens: 1200,
    fixedOverheadTokens: 1500,
    contextWindow: 200000,
    threshold: 80,
    configuredKeepRecentMessages: 4,
    wireRatio: 1,
    thrash: null,
    ...over,
});

const usage = (inputTokens: number, outputTokens?: number, cachedInputTokens?: number) => ({ inputTokens, outputTokens, cachedInputTokens });

function scenarios(): Array<{ name: string; input: TurnCompactDecideInput }> {
    const out: Array<{ name: string; input: TurnCompactDecideInput }> = [];
    const add = (name: string, input: TurnCompactDecideInput) => out.push({ name, input });

    const small = [...turns(2, 's'), userMsg('s-now')];
    add('heuristic-below', base({ rows: rowsOf(small), messages: small }));
    add('heuristic-empty', base({ rows: [], messages: [] }));
    const fat = [...turns(6, 'f', 400), userMsg('f-now')];
    add('heuristic-above', base({ rows: rowsOf(fat), messages: fat, contextWindow: 20000 }));
    const lone = [userMsg('l-now', 3000)];
    add('heuristic-above-churn-guard', base({ rows: rowsOf(lone), messages: lone, contextWindow: 20000 }));

    const anchored = [...turns(5, 'a', 50), userMsg('a-now')];
    add('usage-below', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(12000, 300) } }), messages: anchored }));
    add('usage-above', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(190000, 300) } }), messages: anchored, wireRatio: 1.17 }));
    add('usage-cache-read', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(2000, 100, 170000) } }), messages: anchored }));
    add('usage-no-output', base({ rows: rowsOf(anchored, { 'a-a4': { usage: { inputTokens: 150000 } } }), messages: anchored, threshold: 75.5 }));
    add(
        'usage-agent-context',
        base({ rows: rowsOf(anchored, { 'a-a4': { usage: { ...usage(100000, 90000, 60000), contextTokens: 100000 } } }), messages: anchored })
    );
    add('usage-zero-input', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(0, 300) } }), messages: anchored }));
    // The measured row is not in the request (memory-rewritten history).
    const unanchored = anchored.filter(m => m.id !== 'a-a4');
    add('usage-no-anchor', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(165000, 300) } }), messages: unanchored }));
    // The last assistant has no usage: an earlier one does not count.
    add('usage-last-assistant-unmeasured', base({ rows: rowsOf(anchored, { 'a-a3': { usage: usage(190000, 300) } }), messages: anchored }));

    const thrashRows = rowsOf(anchored, { 'a-a4': { usage: usage(170000, 300) } });
    add('thrash-verify-still-over', base({ rows: thrashRows, messages: anchored, thrash: 'verify' }));
    add('thrash-verify-under', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(9000, 300) } }), messages: anchored, thrash: 'verify' }));
    add('thrash-suspended-high', base({ rows: thrashRows, messages: anchored, thrash: 'suspended' }));
    add('thrash-suspended-recovered', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(9000, 300) } }), messages: anchored, thrash: 'suspended' }));

    // A summary with nothing measured after it.
    const summarized = [...turns(1, 'p'), userMsg('p-now')];
    const summaryRows = [
        ...rowsOf(turns(3, 'old'), Object.fromEntries(turns(3, 'old').map(m => [m.id, { isCompacted: true, usage: usage(100000) }]))),
        indicator('compaction-1'),
        ...rowsOf(summarized),
    ].filter(r => r.uiId !== 'p-a0');
    const afterSummary = summarized.filter(m => m.id !== 'p-a0');
    add('after-summary-skip', base({ rows: summaryRows, messages: afterSummary }));
    const hugeNow = [userMsg('h-now', 4000)];
    add('after-summary-over', base({ rows: [indicator('compaction-2'), ...rowsOf(hugeNow)], messages: hugeNow, contextWindow: 30000, wireRatio: 1.3 }));
    // A turn-end compaction: the bubble it compacted ran on the new context.
    const live = [...turns(4, 'v', 50), userMsg('v-now')];
    const liveRows = rowsOf(live, {
        'v-u0': { isCompacted: true },
        'v-a0': { isCompacted: true },
        'v-a3': { usage: usage(185000, 200) },
    });
    liveRows.splice(liveRows.length - 1, 0, indicator('compaction-3', { liveTurnMessageId: 'row-v-a3' }));
    add('live-turn-indicator', base({ rows: liveRows, messages: live }));
    // The indicator names another bubble: earlier usage is stale.
    const staleRows = rowsOf(live, { 'v-a3': { usage: usage(185000, 200) } });
    staleRows.splice(staleRows.length - 1, 0, indicator('compaction-4', { liveTurnMessageId: 'row-v-a1' }));
    add('stale-usage-before-indicator', base({ rows: staleRows, messages: live }));
    // An older indicator, a measured bubble after it.
    const afterRows = rowsOf(live, { 'v-a3': { usage: usage(185000, 200) } });
    afterRows.splice(2, 0, indicator('compaction-5'));
    add('usage-after-indicator', base({ rows: afterRows, messages: live }));

    // Over, with one agentic first turn (compactable within the row: PM-248).
    const agent = [userMsg('g-u0'), agentic('g-a0', 30), userMsg('g-now')];
    add('churn-guard-within-turn', base({ rows: rowsOf(agent, { 'g-a0': { usage: usage(30000, 200) } }), messages: agent, contextWindow: 32000 }));
    const short = [userMsg('k-u0'), { id: 'k-a0', role: 'assistant', parts: [{ type: 'text', text: 'ok' }] } as UIMessage, userMsg('k-now')];
    add('churn-guard-skip', base({ rows: rowsOf(short, { 'k-a0': { usage: usage(195000, 200) } }), messages: short }));
    add('keep-zero', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(190000, 300) } }), messages: anchored, configuredKeepRecentMessages: 1 }));
    add('fractional-window', base({ rows: rowsOf(anchored, { 'a-a4': { usage: usage(99999, 1) } }), messages: anchored, contextWindow: 123456.5, toolDefinitionTokens: 0.5 }));
    // Estimates big enough for a measured wire/estimate ratio.
    const wide = [...turns(5, 'w', 300), userMsg('w-now', 40)];
    add('wire-ratio-measured', base({ rows: rowsOf(wide, { 'w-a4': { usage: usage(27345, 120) } }), messages: wide, contextWindow: 40000 }));
    add('wire-ratio-clamped', base({ rows: rowsOf(wide, { 'w-a4': { usage: usage(150000, 120) } }), messages: wide, contextWindow: 400000 }));
    add('wire-ratio-below-one', base({ rows: rowsOf(wide, { 'w-a4': { usage: usage(9000, 120) } }), messages: wide, contextWindow: 40000, wireRatio: 1.4 }));
    // G215: Read results that carry images (inline and from the gallery cache).
    const reads = [...turns(3, 'rt', 50), userMsg('r-u0'), readImages('r-a0', 6), userMsg('r-now')];
    add('read-images-heuristic', base({ rows: rowsOf(reads), messages: reads, contextWindow: 9000 }));
    add('read-images-usage', base({ rows: rowsOf(reads, { 'r-a0': { usage: usage(18000, 200) } }), messages: reads, contextWindow: 20000 }));
    // G216: an MCP tool's image results (dynamic-tool parts).
    const mcp = [...turns(3, 'mt', 50), userMsg('m-u0'), mcpImages('m-a0', 4), userMsg('m-now')];
    add('mcp-images-heuristic', base({ rows: rowsOf(mcp), messages: mcp, contextWindow: 9000 }));
    add('mcp-images-usage', base({ rows: rowsOf(mcp, { 'm-a0': { usage: usage(17000, 200) } }), messages: mcp, contextWindow: 20000 }));
    // Discord: tangcuyu — 4 base64 PNG screenshots in user attachments
    // and tool outputs must NOT explode heuristic/appended token counts or trigger compaction.
    const bigPng = 'iVBORw0KGgoAAAANSUhEUg'.repeat(250); // 5,500 chars (> 4,000 binary threshold)
    const userWith4Shots: UIMessage = {
        id: 'tc-u0',
        role: 'user',
        parts: [
            { type: 'text', text: 'Check these 4 screenshots' },
            { type: 'file', mediaType: 'image/png', url: `data:image/png;base64,${bigPng}` } as never,
            { type: 'file', mediaType: 'image/png', url: `data:image/png;base64,${bigPng}` } as never,
            { type: 'file', mediaType: 'image/png', url: '/api/gallery/cache/shot3.png' } as never,
            { type: 'file', mediaType: 'image/png', data: `data:image/png;base64,${bigPng}` } as never,
        ],
    } as UIMessage;
    const toolWithDataUrl: UIMessage = {
        id: 'tc-a0',
        role: 'assistant',
        parts: [
            {
                type: 'tool-BrowserScreenshot',
                toolCallId: 'tc-s1',
                state: 'output-available',
                input: {},
                output: { success: true, url: `data:image/png;base64,${bigPng}` },
            } as never,
        ],
    } as UIMessage;
    const tangcuyuMsgs = [userWith4Shots, toolWithDataUrl, userMsg('tc-now')];
    add('tangcuyu-4-screenshots-heuristic', base({ rows: rowsOf(tangcuyuMsgs), messages: tangcuyuMsgs, contextWindow: 272000 }));
    add(
        'tangcuyu-4-screenshots-excluded-delta',
        base({
            rows: rowsOf(tangcuyuMsgs, { 'tc-a0': { usage: usage(220000, 500) } }),
            messages: tangcuyuMsgs,
            contextWindow: 272000,
            excludedImageTokenDelta: -4800,
        })
    );
    // Discord: Fragile Heart — 65% auto-compact threshold on 272k window:
    // suspension records baseline, stays quiet while flat, re-arms on +10%
    // growth, high-baseline 95% ceiling, baseline-less 90% safety valve,
    // cross-model switch, or a huge prompt appended during verify.
    const fhMsgs = [...turns(5, 'fh', 50), userMsg('fh-now')];
    add(
        'fragileheart-65pct-verify-suspends',
        base({
            rows: rowsOf(fhMsgs, { 'fh-a4': { usage: usage(179500, 500) } }),
            messages: fhMsgs,
            contextWindow: 272000,
            threshold: 65,
            thrash: 'verify',
        })
    );
    add(
        'fragileheart-65pct-suspended-flat',
        base({
            rows: rowsOf(fhMsgs, { 'fh-a4': { usage: usage(194500, 500) } }),
            messages: fhMsgs,
            contextWindow: 272000,
            threshold: 65,
            thrash: 'suspended',
            thrashSuspendedAtTokens: 180000,
        })
    );
    add(
        'fragileheart-65pct-suspended-grew-rearm',
        base({
            rows: rowsOf(fhMsgs, { 'fh-a4': { usage: usage(209500, 500) } }),
            messages: fhMsgs,
            contextWindow: 272000,
            threshold: 65,
            thrash: 'suspended',
            thrashSuspendedAtTokens: 180000,
        })
    );
    add(
        'fragileheart-suspended-high-baseline-ceiling',
        base({
            rows: rowsOf(fhMsgs, { 'fh-a4': { usage: usage(258500, 500) } }),
            messages: fhMsgs,
            contextWindow: 272000,
            threshold: 80,
            thrash: 'suspended',
            thrashSuspendedAtTokens: 245000,
        })
    );
    add(
        'fragileheart-65pct-suspended-no-baseline-safety',
        base({
            rows: rowsOf(fhMsgs, { 'fh-a4': { usage: usage(264433, 500) } }),
            messages: fhMsgs,
            contextWindow: 272000,
            threshold: 65,
            thrash: 'suspended',
        })
    );
    add(
        'fragileheart-suspended-cross-model-rearm',
        base({
            rows: rowsOf(fhMsgs, { 'fh-a4': { usage: usage(184500, 500) } }),
            messages: fhMsgs,
            contextWindow: 272000,
            threshold: 65,
            thrash: 'suspended',
            thrashSuspendedAtTokens: 180000,
            crossModelFamily: true,
        })
    );
    const fhHugeAppend = [...turns(5, 'fhv', 50), userMsg('fhv-now', 5000)];
    add(
        'fragileheart-verify-huge-append-bypasses',
        base({
            rows: rowsOf(fhHugeAppend, { 'fhv-a4': { usage: usage(179500, 500) } }),
            messages: fhHugeAppend,
            contextWindow: 272000,
            threshold: 65,
            thrash: 'verify',
        })
    );
    return out;
}

describe('compact-decide fixture', () => {
    it('records', () => {
        const out = scenarios().map(({ name, input }) => ({ name, input, output: JSON.stringify(decideTurnStartCompactionInNode(input)) }));
        if (process.env.CD_FIXTURE_OUT) fs.writeFileSync(process.env.CD_FIXTURE_OUT, JSON.stringify(out, null, 1));
        console.log('CDFIXTURE-BEGIN');
        console.log(JSON.stringify(out));
        console.log('CDFIXTURE-END');
    });
});
