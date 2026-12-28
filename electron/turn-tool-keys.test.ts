import { describe, expect, it, vi } from 'vitest';

vi.mock('ai', () => ({ generateText: vi.fn() }));
vi.mock('./tool-model', () => ({ getEffectiveToolModel: vi.fn() }));
vi.mock('./ai-model', () => ({ getAIModelByProviderId: vi.fn() }));
vi.mock('./tools/chromeRelayManager', () => ({ chromeRelayManager: { isConnected: () => false } }));

import { laterToolsBlock, turnToolKeys, type TurnToolKeysRequest } from './turn-tool-keys';

// A catalog with a plugin tool and an MCP tool none of the analysis picks name.
const CATALOG = ['Bash', 'BashOutput', 'KillShell', 'Read', 'Write', 'Edit', 'Glob', 'Grep', 'Skill', 'ToolSearch', 'WebFetch', 'AskUserQuestion', 'plugin_deploy', 'srv__echo', 'run_script'];

function req(over: Partial<TurnToolKeysRequest> & { metadata?: unknown[] } = {}): TurnToolKeysRequest {
    const { metadata = [], ...rest } = over;
    return {
        threadId: 't1',
        toolKeys: ['__auto__'],
        auto: true,
        analysisTools: [],
        analysisMcpTools: [],
        enabledMCPServerIds: [],
        mcpToolsForAnalysis: [],
        mcpSeq: -1,
        threadMessages: () => metadata.map(m => ({ metadata: m })),
        toDnsFormat: s => s,
        messages: [],
        acp: false,
        artifacts: false,
        noTools: false,
        headless: false,
        skillRequiredTools: [],
        catalog: CATALOG,
        ptc: () => false,
        ...rest,
    };
}

describe('turnToolKeys: tools loaded on earlier turns stay active (prompt cache)', () => {
    it('keeps what turn 1 loaded (a direct call, ToolSearch, the overflow Read) on turn 2', () => {
        const turn1 = turnToolKeys(req());
        expect(turn1.initialActiveTools).not.toContain('WebFetch');
        expect(turn1.initialActiveTools).not.toContain('Read');
        // Turn 1 ended with WebFetch (direct call), plugin_deploy (ToolSearch)
        // and Read (overflow archive) active: finalize stored loadedTools.
        const loadedTools = [...turn1.initialActiveTools!, 'WebFetch', 'plugin_deploy', 'Read'];
        const turn2 = turnToolKeys(req({ metadata: [{}, { loadedTools }] }));
        for (const t of turn1.initialActiveTools!) expect(turn2.initialActiveTools).toContain(t);
        for (const t of ['WebFetch', 'plugin_deploy', 'Read']) expect(turn2.initialActiveTools).toContain(t);
        // The selections stay as they were (autoSelectedTools is byte-compared).
        expect(turn2.effectiveToolKeys).toEqual(turn1.effectiveToolKeys);
    });

    it('reads the rows, not turn.messages: a compacted history (no ToolSearch parts) keeps them', () => {
        const res = turnToolKeys(req({ messages: [{ parts: [{ type: 'text' }] }], metadata: [{ loadedTools: ['plugin_deploy', 'srv__echo', 'Bash'] }] }));
        expect(res.initialActiveTools).toEqual(expect.arrayContaining(['plugin_deploy', 'srv__echo', 'Bash', 'BashOutput', 'KillShell']));
    });

    it('drops what left the catalog and ignores malformed metadata', () => {
        const res = turnToolKeys(req({ metadata: [{ loadedTools: ['gone__tool', 7, 'Grep'] }, { loadedTools: 'Read' }, null, 'x'] }));
        expect(res.initialActiveTools).toContain('Grep');
        expect(res.initialActiveTools).not.toContain('gone__tool');
        expect(res.initialActiveTools).not.toContain('Read');
    });

    it('leaves hand-picked (non-auto) turns alone', () => {
        const metadata = [{ loadedTools: ['WebFetch', 'plugin_deploy'] }];
        const res = turnToolKeys(req({ auto: false, toolKeys: ['Read'], metadata }));
        expect(res.effectiveToolKeys).toEqual(['Read']);
        expect(res.initialActiveTools).not.toContain('WebFetch');
        expect(res.initialActiveTools).not.toContain('plugin_deploy');
    });
});

describe('turnToolKeys: a large MCP server sends only its picked tools (Discord: kenton)', () => {
    const big = Array.from({ length: 150 }, (_, i) => ({ id: `big__t${i}`, serverName: 'big' }));
    const small = Array.from({ length: 5 }, (_, i) => ({ id: `small__s${i}`, serverName: 'small' }));
    const catalog = [...CATALOG, ...big.map(t => t.id), ...small.map(t => t.id)];
    const base = { enabledMCPServerIds: ['big', 'small'], mcpToolsForAnalysis: [...big, ...small], catalog };

    it('brings the picked tool of a large server and the whole of a small one', () => {
        const res = turnToolKeys(req({ ...base, analysisMcpTools: ['big__t7', 'small__s1'] }));
        expect(res.effectiveToolKeys.filter(t => t.startsWith('big__'))).toEqual(['big__t7']);
        expect(res.effectiveToolKeys.filter(t => t.startsWith('small__'))).toHaveLength(5);
        expect(res.initialActiveTools!.filter(t => t.startsWith('big__'))).toEqual(['big__t7']);
    });

    it('keeps earlier picks of a large server on later turns', () => {
        const res = turnToolKeys(req({ ...base, analysisMcpTools: ['big__t2'], metadata: [{ autoSelectedTools: ['Bash', 'big__t7'], loadedTools: ['Bash', 'big__t7'] }] }));
        expect(res.effectiveToolKeys.filter(t => t.startsWith('big__'))).toEqual(['big__t2', 'big__t7']);
        expect(res.initialActiveTools!.filter(t => t.startsWith('big__')).sort()).toEqual(['big__t2', 'big__t7']);
    });

    it('drops a large server a row named whole under the old rule', () => {
        const all = big.map(t => t.id);
        const res = turnToolKeys(req({ ...base, metadata: [{ autoSelectedTools: ['Bash', ...all], loadedTools: ['Bash', 'ToolSearch', ...all] }] }));
        expect(res.effectiveToolKeys.some(t => t.startsWith('big__'))).toBe(false);
        expect(res.initialActiveTools!.some(t => t.startsWith('big__'))).toBe(false);
        expect(res.initialActiveTools).toContain('Bash');
    });
});

// The same cases as TestKeysLongThreadHoldsNewPicks (server-go/internal/turnkeys).
describe('turnToolKeys: a long thread names new picks instead of loading them (GitHub #670)', () => {
    const big = Array.from({ length: 20 }, (_, i) => ({ id: `big__t${i}`, serverName: 'big' }));
    const small = ['a', 'b'].map(n => ({ id: `small__${n}`, serverName: 'small' }));
    const catalog = [...CATALOG, 'BrowserOpen', ...big.map(t => t.id), ...small.map(t => t.id)];
    const base = {
        catalog,
        enabledMCPServerIds: ['big', 'small'],
        mcpToolsForAnalysis: [...big, ...small],
        analysisTools: ['Glob', 'BrowserOpen', 'Grep', 'Bash'],
        analysisMcpTools: ['big__t3', 'big__t5', 'small__a', 'big__t4'],
    };
    const long = { usage: { inputTokens: 40_000 }, loadedTools: ['Bash', 'ToolSearch', 'Glob', 'big__t3'], autoSelectedTools: ['Grep', 'big__t4'] };

    it('keeps the tool list as it was and hands the new picks over', () => {
        const res = turnToolKeys(req({ ...base, metadata: [long, {}] }));
        expect(res.laterTools).toEqual(['BrowserOpen', 'big__t5', 'small__a']);
        const quiet = turnToolKeys(req({ ...base, analysisTools: [], analysisMcpTools: [], metadata: [long, {}] }));
        expect([...res.initialActiveTools!].sort()).toEqual([...quiet.initialActiveTools!].sort());
        expect(quiet.laterTools).toBeUndefined();
    });

    it.each([
        ['a short thread', [{ ...long, usage: { inputTokens: 31_999 } }], catalog],
        ['a new thread', [], catalog],
        ['compacted since', [{ ...long, isCompacted: true }], catalog],
        ['last ran on an agent', [long, { usage: { inputTokens: 90_000 } }], catalog],
        ['no ToolSearch to use', [long], catalog.filter(n => n !== 'ToolSearch')],
    ])('loads them at once: %s', (_name, metadata, names) => {
        const res = turnToolKeys(req({ ...base, catalog: names, metadata }));
        expect(res.laterTools).toBeUndefined();
        expect(res.initialActiveTools).toContain('BrowserOpen');
    });

    it('names them in one block', () => {
        expect(laterToolsBlock(undefined)).toBe('');
        expect(laterToolsBlock(['BrowserOpen', 'big__t5'])).toBe(
            '<tools_to_load>\nThese tools may fit this message and are not loaded yet: BrowserOpen, big__t5.\nIf you need one, load it with ToolSearch.\n</tools_to_load>'
        );
        expect(laterToolsBlock(big.map(t => t.id))).toContain('big__t11.');
    });

    it('holds back auto-selected skill allowed-tools on a long thread while keeping eager and already-loaded tools', () => {
        const extCatalog = [...CATALOG, 'PresentationCreate'];
        const longRow = {
            usage: { inputTokens: 40_000 },
            loadedTools: ['Bash', 'BashOutput', 'KillShell', 'Skill', 'ToolSearch', 'AskUserQuestion'],
            autoSelectedTools: ['Bash', 'Skill'],
        };
        const res = turnToolKeys(
            req({
                catalog: extCatalog,
                analysisTools: ['Read'],
                skillRequiredTools: ['Bash', 'Skill', 'Write', 'Read', 'WebFetch', 'PresentationCreate'],
                skillAutoTools: ['Write', 'Read', 'WebFetch'],
                skillPickedTools: ['Read', 'WebFetch'],
                metadata: [longRow],
            })
        );
        for (const held of ['Read', 'Write', 'WebFetch']) {
            expect(res.initialActiveTools).not.toContain(held);
            expect(res.effectiveToolKeys).not.toContain(held);
        }
        expect(res.initialActiveTools).toContain('PresentationCreate');
        expect(res.laterTools).toEqual(['Read', 'WebFetch']);

        // Once WebFetch was loaded mid-turn, it stays active and out of laterTools.
        const afterLoad = turnToolKeys(
            req({
                catalog: extCatalog,
                analysisTools: [],
                skillRequiredTools: ['Bash', 'Skill', 'Write', 'WebFetch'],
                skillAutoTools: ['Write', 'WebFetch'],
                skillPickedTools: ['WebFetch'],
                metadata: [longRow, { ...longRow, usage: { inputTokens: 45_000 }, loadedTools: [...longRow.loadedTools, 'WebFetch'] }],
            })
        );
        expect(afterLoad.initialActiveTools).toContain('WebFetch');
        expect(afterLoad.initialActiveTools).not.toContain('Write');
        expect(afterLoad.laterTools).toBeUndefined();

        // Short thread (< 32k) still loads auto skill tools eagerly.
        const shortRes = turnToolKeys(
            req({
                catalog: extCatalog,
                analysisTools: [],
                skillRequiredTools: ['Bash', 'Skill', 'Read', 'WebFetch'],
                skillAutoTools: ['Read', 'WebFetch'],
                skillPickedTools: ['Read', 'WebFetch'],
                metadata: [{ ...longRow, usage: { inputTokens: 31_999 } }],
            })
        );
        expect(shortRes.initialActiveTools).toEqual(expect.arrayContaining(['Read', 'WebFetch']));
        expect(shortRes.laterTools).toBeUndefined();
    });
});
