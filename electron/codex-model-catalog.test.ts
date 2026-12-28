import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { codexCatalogPath, codexFastModelIds, isCodexAcpCommand, readCodexCatalog, withCodexCatalog, withCodexCatalogFast } from './codex-model-catalog';

function catalog(models: unknown): string {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'codex-cat-'));
    const file = path.join(dir, 'models_cache.json');
    fs.writeFileSync(file, JSON.stringify({ fetched_at: '2026-12-06T00:00:00Z', models }));
    return file;
}

describe('codex model catalog', () => {
    it('reads the models Codex gives a fast tier', () => {
        const file = catalog([
            { slug: 'gpt-6.2-sol', additional_speed_tiers: ['fast', 'ultrafast'], service_tiers: [{ id: 'priority' }, { id: 'ultrafast' }] },
            { slug: 'gpt-6.2-astra', service_tiers: [{ id: 'priority' }] },
            { slug: 'codex-mini', additional_speed_tiers: [] },
            { display_name: 'no slug', additional_speed_tiers: ['fast'] },
        ]);
        expect([...codexFastModelIds(file)].sort()).toEqual(['gpt-6.2-astra', 'gpt-6.2-sol']);
    });

    it('is empty without a readable catalog', () => {
        expect(codexFastModelIds('/nonexistent/models_cache.json').size).toBe(0);
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'codex-cat-'));
        fs.writeFileSync(path.join(dir, 'bad.json'), '{');
        expect(codexFastModelIds(path.join(dir, 'bad.json')).size).toBe(0);
    });

    it('follows CODEX_HOME and config.toml model_catalog_json (Discord: bang)', () => {
        expect(codexCatalogPath({ CODEX_HOME: '/x/codex' })).toBe(path.join('/x/codex', 'models_cache.json'));
        const fakeHome = fs.mkdtempSync(path.join(os.tmpdir(), 'codex-home-'));
        expect(codexCatalogPath({}, fakeHome)).toBe(path.join(fakeHome, '.codex', 'models_cache.json'));

        const codexDir = path.join(fakeHome, '.codex');
        fs.mkdirSync(codexDir, { recursive: true });
        const custom = path.join(fakeHome, 'magpie-models.json');
        fs.writeFileSync(custom, JSON.stringify({ models: [{ slug: 'magpie/gpt-6.3', service_tiers: [{ id: 'priority' }] }] }));
        fs.writeFileSync(path.join(codexDir, 'config.toml'), `model_catalog_json = "~/magpie-models.json"\n`);
        expect(codexCatalogPath({}, fakeHome)).toBe(custom);

        // Profile override + relative path resolution against config.toml directory.
        const relCatalog = path.join(codexDir, 'custom', 'models.json');
        fs.mkdirSync(path.dirname(relCatalog), { recursive: true });
        fs.writeFileSync(relCatalog, JSON.stringify({ models: [{ slug: 'prof/model' }] }));
        fs.writeFileSync(
            path.join(codexDir, 'config.toml'),
            `profile = "work"\nmodel_catalog_json = "~/magpie-models.json"\n\n[profiles.work]\nmodel_catalog_json = "custom/models.json"\n`
        );
        expect(codexCatalogPath({}, fakeHome)).toBe(relCatalog);

        // Missing custom catalog falls back to models_cache.json when present.
        const cacheFile = path.join(codexDir, 'models_cache.json');
        fs.writeFileSync(cacheFile, JSON.stringify({ models: [{ slug: 'fallback-model' }] }));
        fs.writeFileSync(path.join(codexDir, 'config.toml'), `model_catalog_json = "/no/such/catalog.json"\n`);
        expect(codexCatalogPath({}, fakeHome)).toBe(cacheFile);
    });

    it('knows a Codex adapter', () => {
        expect(isCodexAcpCommand('codex-acp')).toBe(true);
        expect(isCodexAcpCommand('npx', ['-y', '@agentclientprotocol/codex-acp@latest'])).toBe(true);
        expect(isCodexAcpCommand('claude-code-acp')).toBe(false);
        expect(isCodexAcpCommand(undefined)).toBe(false);
    });

    it('marks Fast only where nothing is known yet', () => {
        const fast = new Set(['gpt-6.2-sol', 'gpt-6.1-sol', 'gpt-6-sol']);
        const models = [
            { id: 'gpt-6.2-sol', capabilities: { streaming: true } },
            // ran a turn: the live session's answer stands, even without Fast
            { id: 'gpt-6.1-sol', capabilities: { acpEffortLevels: ['low', 'high'] } },
            { id: 'gpt-6-sol', capabilities: { acpFastMode: true } },
            { id: 'other', capabilities: {} },
        ];
        const next = withCodexCatalogFast(models, fast)!;
        expect(next[0].capabilities).toEqual({ streaming: true, acpFastMode: true });
        expect(next[1]).toBe(models[1]);
        expect(next[2]).toBe(models[2]);
        expect(next[3]).toBe(models[3]);
        expect(withCodexCatalogFast(next, fast)).toBeNull();
        expect(withCodexCatalogFast(models, new Set())).toBeNull();
    });

    it('reads the thinking depths each model takes', () => {
        const file = catalog([
            {
                slug: 'gpt-6.2-sol',
                supported_reasoning_levels: [{ effort: 'low', description: 'x' }, { effort: 'medium' }, { effort: 'high' }, { effort: 'xhigh' }, { effort: 'max' }, { effort: 'ultra' }],
            },
            { slug: 'plain', supported_reasoning_levels: ['low', 'high'] },
            { slug: 'none', supported_reasoning_levels: [] },
        ]);
        const cat = readCodexCatalog(file);
        expect(cat.effort.get('gpt-6.2-sol')).toEqual(['low', 'medium', 'high', 'xhigh', 'max', 'ultra']);
        expect(cat.effort.get('plain')).toEqual(['low', 'high']);
        expect(cat.effort.has('none')).toBe(false);
    });

    // Discord: jimmy — no Ultrafast in the speed menu.
    it('says which models have Ultrafast, and leaves a session that had none alone', () => {
        const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'codex-ultra-')), 'models_cache.json');
        fs.writeFileSync(
            file,
            JSON.stringify({
                models: [
                    { slug: 'sol', additional_speed_tiers: ['fast', 'ultrafast'] },
                    { slug: 'tier', service_tiers: [{ id: 'priority' }, { id: 'ultrafast' }] },
                    { slug: 'plain', additional_speed_tiers: ['fast'] },
                ],
            }),
        );
        const cat = readCodexCatalog(file);
        expect([...cat.ultra].sort()).toEqual(['sol', 'tier']);
        const next = withCodexCatalog(
            [
                { id: 'sol', capabilities: {} },
                { id: 'tier', capabilities: { acpEffortLevels: ['low'], reasoningLevels: ['low'], reasoning: true, acpFastMode: true } },
                { id: 'tier', capabilities: { acpEffortLevels: ['low'], reasoningLevels: ['low'], reasoning: true, acpFastMode: true, acpUltrafast: false } },
                { id: 'plain', capabilities: {} },
            ],
            cat,
        )!;
        expect(next.map(m => (m.capabilities as { acpUltrafast?: boolean }).acpUltrafast)).toEqual([true, true, false, undefined]);
        expect(withCodexCatalog(next, cat)).toBeNull();
    });

    // X: @wzseng — gpt-6.2-sol had no Reasoning picker before its first turn.
    it('gives a model not run yet its thinking depths and Fast', () => {
        const cat = {
            fast: new Set(['gpt-6.2-sol', 'gpt-6-sol']),
            ultra: new Set<string>(),
            effort: new Map([
                ['gpt-6.2-sol', ['low', 'medium', 'high', 'xhigh', 'max', 'ultra']],
                ['gpt-6.1-sol', ['low', 'medium', 'high']],
                ['gpt-6-sol', ['low', 'high']],
            ]),
        };
        const models = [
            { id: 'gpt-6.2-sol', capabilities: { streaming: true } },
            // ran a turn: the live session's answer stands
            { id: 'gpt-6.1-sol', capabilities: { reasoning: true, reasoningLevels: ['low'], acpEffortLevels: ['low'] } },
            // Fast already backfilled by an older version: the depths still come
            { id: 'gpt-6-sol', capabilities: { acpFastMode: true } },
            { id: 'other', capabilities: {} },
        ];
        const next = withCodexCatalog(models, cat)!;
        expect(next[0].capabilities).toEqual({
            streaming: true,
            acpFastMode: true,
            reasoning: true,
            reasoningLevels: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'],
            acpEffortLevels: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'],
        });
        expect(next[1]).toBe(models[1]);
        expect(next[2].capabilities).toEqual({ acpFastMode: true, reasoning: true, reasoningLevels: ['low', 'high'], acpEffortLevels: ['low', 'high'] });
        expect(next[3]).toBe(models[3]);
        expect(withCodexCatalog(next, cat)).toBeNull();
    });

    it('preserves persistent for gpt-6.3-astra and refreshes stale reasoningLevels from existing acpEffortLevels', () => {
        const astraLevels = ['low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'];
        const file = catalog([
            {
                slug: 'gpt-6.3-astra',
                service_tiers: [{ id: 'priority' }],
                supported_reasoning_levels: astraLevels.map(effort => ({ effort })),
            },
        ]);
        const cat = readCodexCatalog(file);
        expect(cat.effort.get('gpt-6.3-astra')).toEqual(astraLevels);
        const fresh = withCodexCatalog([{ id: 'gpt-6.3-astra', capabilities: { streaming: true } }], cat)!;
        expect(fresh[0].capabilities).toEqual({
            streaming: true,
            acpFastMode: true,
            reasoning: true,
            reasoningLevels: astraLevels,
            acpEffortLevels: astraLevels,
        });
        // Previously stored by an older Alma where acpEffortLevels held persistent but reasoningLevels filtered it out.
        const stale = [
            {
                id: 'gpt-6.3-astra',
                capabilities: {
                    reasoning: true,
                    reasoningLevels: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'],
                    acpEffortLevels: astraLevels,
                },
            },
        ];
        const healed = withCodexCatalog(stale, cat)!;
        expect(healed[0].capabilities).toEqual({
            reasoning: true,
            reasoningLevels: astraLevels,
            acpEffortLevels: astraLevels,
        });
        expect(withCodexCatalog(healed, cat)).toBeNull();
    });
});
