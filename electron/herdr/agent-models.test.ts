import { describe, expect, it } from 'vitest';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { _setAgentModelsTestHooks, agentCurrent, agentLaunch, agyListedModels, claudeModels, codexCatalogModels, enrichPiModelEfforts, grokCatalogModels, grokConfigModels, ompListedModels, orderEfforts, piListedModels, tomlStrings } from './agent-models';

describe('agent models', () => {
    it("lists the models Codex's catalog shows, not the hidden ones, with their levels", () => {
        const text = JSON.stringify({
            models: [
                {
                    slug: 'gpt-6.2-sol',
                    display_name: 'GPT-6.2-Sol',
                    visibility: 'list',
                    description: 'Fast, go-to model.',
                    default_reasoning_level: 'low',
                    supported_reasoning_levels: [{ effort: 'low' }, { effort: 'high' }, null],
                },
                { slug: 'gpt-reserve', display_name: 'GPT-Reserve', visibility: 'hide' },
                { slug: 'gpt-6-luna', display_name: 'gpt-6-luna', visibility: 'list' },
            ],
        });
        expect(codexCatalogModels(text)).toEqual([
            { id: 'gpt-6.2-sol', label: 'GPT-6.2-Sol', description: 'Fast, go-to model.', efforts: ['low', 'high'], defaultEffort: 'low' },
            { id: 'gpt-6-luna' },
        ]);
        expect(codexCatalogModels('not json')).toEqual([]);
        expect(orderEfforts(['persistent', 'high', 'ultra', 'low'])).toEqual(['low', 'high', 'ultra', 'persistent']);
    });

    it("reads pi's model table as provider/model, and the ones that don't think", () => {
        const text = [
            'provider      model                 context  max-out  thinking  images',
            'anthropic     claude-opus-5-5       1M       128K     yes       yes',
            'openrouter    z-ai/glm-5            200K     64K      no        no',
            '',
        ].join('\n');
        expect(piListedModels(text)).toEqual([
            { id: 'anthropic/claude-opus-5-5', label: 'claude-opus-5-5', group: 'anthropic' },
            { id: 'openrouter/z-ai/glm-5', label: 'z-ai/glm-5', group: 'openrouter', efforts: [] },
        ]);
    });

    it("reads omp's JSON list by selector", () => {
        const text = JSON.stringify({
            models: [
                { provider: 'magpie', kind: 'chat', id: 'agy-tui/opus', selector: 'magpie/agy-tui/opus', name: 'Opus', reasoning: true, thinking: ['low', 'high'] },
                { provider: 'magpie', kind: 'chat', id: 'orch', selector: 'magpie/orch', name: 'Orchestrator', reasoning: false, thinking: [] },
                { provider: 'magpie', kind: 'image', id: 'img', selector: 'magpie/img' },
            ],
        });
        expect(ompListedModels(text)).toEqual([
            { id: 'magpie/agy-tui/opus', label: 'Opus', group: 'magpie', efforts: ['low', 'high'] },
            { id: 'magpie/orch', label: 'Orchestrator', group: 'magpie', efforts: [] },
        ]);
        expect(ompListedModels('nope')).toEqual([]);
    });

    it("reads agy's id<TAB>name lines", () => {
        expect(agyListedModels('Fetching available models...\ngemini-4-neon-high\tGemini 4 Neon (High)\nbad line\nx\tx\n')).toEqual([
            { id: 'gemini-4-neon-high', label: 'Gemini 4 Neon (High)' },
            { id: 'x' },
        ]);
    });

    it("reads Grok Build's catalog in its order, without hidden models", () => {
        const text = JSON.stringify({
            models: {
                'grok-4.7': {
                    info: {
                        id: 'grok-4.7',
                        name: 'Grok 4.7',
                        description: 'Latest',
                        supports_reasoning_effort: true,
                        reasoning_efforts: [
                            { value: 'high', default: true },
                            { value: 'low', default: false },
                        ],
                    },
                },
                hidden: { info: { id: 'hidden', hidden: true } },
                fast: { info: { id: 'grok-fast', name: 'grok-fast', supports_reasoning_effort: false } },
            },
        });
        expect(grokCatalogModels(text)).toEqual([
            { id: 'grok-4.7', label: 'Grok 4.7', description: 'Latest', efforts: ['low', 'high'], defaultEffort: 'high' },
            { id: 'grok-fast', efforts: [] },
        ]);
        const merged = grokConfigModels(
            grokCatalogModels(text),
            [
                '[models]',
                'hidden_models = ["grok-fast"]',
                '[model."magpie/auto/deepseek-v4.1-flash"]',
                'name = "DeepSeek v4.1 Flash"',
                'reasoning_efforts = ["max", "low", "high"]',
                '[model."magpie/hidden-one"]',
                'hidden = true',
                '[model."magpie/plain"]',
                'supports_reasoning_effort = false',
            ].join('\n')
        );
        expect(merged).toEqual([
            { id: 'grok-4.7', label: 'Grok 4.7', description: 'Latest', efforts: ['low', 'high'], defaultEffort: 'high' },
            { id: 'magpie/auto/deepseek-v4.1-flash', label: 'DeepSeek v4.1 Flash', efforts: ['low', 'high', 'max'] },
            { id: 'magpie/plain', efforts: [] },
        ]);
    });

    it('says how each agent starts on a model and a level', async () => {
        const claude = await agentLaunch('claude', { env: {}, home: fs.mkdtempSync(path.join(os.tmpdir(), 'agent-launch-')), managed: null });
        expect(claude.models[0]).toEqual({ id: 'opus', label: 'Opus' });
        expect(claude.efforts).toEqual(['low', 'medium', 'high', 'xhigh', 'max']);
        expect(claude.launch).toEqual({ model: ['--model', '{model}'], effort: ['--effort', '{effort}'] });
        expect((await agentLaunch('devin')).launch).toBeUndefined();
        expect((await agentLaunch('opencode')).launch).toBeUndefined();
    });

    it("labels Claude's aliases with the models a gateway points them at (Discord: jym)", async () => {
        const home = fs.mkdtempSync(path.join(os.tmpdir(), 'claude-models-'));
        fs.mkdirSync(path.join(home, '.claude'), { recursive: true });
        fs.writeFileSync(
            path.join(home, '.claude', 'settings.json'),
            JSON.stringify({
                env: {
                    ANTHROPIC_BASE_URL: 'http://127.0.0.1:38517',
                    ANTHROPIC_DEFAULT_OPUS_MODEL: 'magpie/auto/gpt-6.3-astra',
                    ANTHROPIC_DEFAULT_OPUS_MODEL_NAME: 'GPT-6.3 Astra',
                    ANTHROPIC_DEFAULT_SONNET_MODEL: 'deepseek-v4.1',
                    ANTHROPIC_SMALL_FAST_MODEL: 'kimi-k3',
                },
            })
        );
        const models = (await agentLaunch('claude', { env: {}, home, managed: null })).models;
        expect(models.find(m => m.id === 'opus')?.label).toBe('Opus · GPT-6.3 Astra');
        expect(models.find(m => m.id === 'opus[1m]')?.label).toBe('Opus (1M context) · GPT-6.3 Astra');
        expect(models.find(m => m.id === 'sonnet')?.label).toBe('Sonnet · deepseek-v4.1');
        expect(models.find(m => m.id === 'haiku')?.label).toBe('Haiku');
        expect(models.at(-1)).toEqual({ id: 'kimi-k3' });
    });

    it('names what an agent starts on with no flags, from its own config', async () => {
        const home = fs.mkdtempSync(path.join(os.tmpdir(), 'agent-current-'));
        const project = path.join(home, 'proj');
        const write = (f: string, s: string) => {
            fs.mkdirSync(path.dirname(f), { recursive: true });
            fs.writeFileSync(f, s);
        };
        const roots = { env: {}, home, managed: null };
        // Nothing set: nothing named, and the answer has no current.
        expect(agentCurrent('claude', roots)).toEqual({});
        expect(agentCurrent('codex', roots)).toEqual({});
        expect((await agentLaunch('claude', roots)).current).toBeUndefined();

        write(path.join(home, '.claude', 'settings.json'), JSON.stringify({ model: 'opus', effortLevel: 'High' }));
        expect(agentCurrent('claude', roots)).toEqual({ model: 'opus', effort: 'high' });
        expect((await agentLaunch('claude', roots)).current).toEqual({ model: 'opus', effort: 'high' });
        // The folder's settings over the user's; the environment over both; an alias mapped elsewhere is that model.
        write(path.join(project, '.claude', 'settings.local.json'), JSON.stringify({ model: 'sonnet' }));
        expect(agentCurrent('claude', { ...roots, cwd: project })).toEqual({ model: 'sonnet', effort: 'high' });
        expect(agentCurrent('claude', { ...roots, cwd: project, env: { ANTHROPIC_DEFAULT_SONNET_MODEL: 'glm-4.6', CLAUDE_CODE_EFFORT_LEVEL: 'low' } })).toEqual({
            model: 'glm-4.6',
            effort: 'low',
        });
        expect(agentCurrent('claude', { ...roots, env: { ANTHROPIC_MODEL: 'default', CLAUDE_CODE_EFFORT_LEVEL: 'unset' } })).toEqual({ effort: 'high' });

        write(
            path.join(home, '.codex', 'config.toml'),
            ['# Codex', 'model = "gpt-5.5-codex"', "model_reasoning_effort = 'High'", '', '[profiles.fast]', 'model = "gpt-5.5-mini"', '[mcp_servers.x]', 'model = "nope"'].join('\n')
        );
        expect(agentCurrent('codex', roots)).toEqual({ model: 'gpt-5.5-codex', effort: 'high' });
        // A profile picks its own; the folder's file over the user's; CODEX_HOME moves it.
        write(path.join(project, '.codex', 'config.toml'), 'profile = "fast"\n');
        expect(agentCurrent('codex', { ...roots, cwd: project })).toEqual({ model: 'gpt-5.5-mini', effort: 'high' });
        expect(agentCurrent('codex', { ...roots, env: { CODEX_HOME: path.join(home, 'none') } })).toEqual({});

        // pi: ~/.pi/agent/settings.json, then <cwd>/.pi/settings.json; modelThinkingLevels["provider/model"] wins over defaultThinkingLevel; PI_CODING_AGENT_DIR moves global settings.
        expect(agentCurrent('pi', roots)).toEqual({});
        write(
            path.join(home, '.pi', 'agent', 'settings.json'),
            '\uFEFF' + JSON.stringify({ defaultProvider: 'magpie', defaultModel: 'auto/gemini-4-neon', defaultThinkingLevel: 'XHigh' })
        );
        expect(agentCurrent('pi', roots)).toEqual({ model: 'magpie/auto/gemini-4-neon', effort: 'xhigh' });
        expect((await agentLaunch('pi', roots)).current).toEqual({ model: 'magpie/auto/gemini-4-neon', effort: 'xhigh' });
        write(
            path.join(project, '.pi', 'settings.json'),
            JSON.stringify({ defaultModel: 'auto/claude-opus-5-5', modelThinkingLevels: { 'magpie/auto/claude-opus-5-5': 'Low' } })
        );
        expect(agentCurrent('pi', { ...roots, cwd: project })).toEqual({ model: 'magpie/auto/claude-opus-5-5', effort: 'low' });
        // Per-model thinking maps deep-merge across global and project settings; a broken project file leaves global intact.
        write(
            path.join(home, '.pi', 'agent', 'settings.json'),
            JSON.stringify({
                defaultProvider: 'magpie',
                defaultModel: 'auto/gemini-4-neon',
                defaultThinkingLevel: 'medium',
                modelThinkingLevels: { 'magpie/auto/gemini-4-neon': 'high', 'magpie/auto/claude-opus-5-5': 'max' },
            })
        );
        write(path.join(project, '.pi', 'settings.json'), JSON.stringify({ defaultModel: 'auto/claude-opus-5-5', modelThinkingLevels: { 'magpie/auto/gemini-4-neon': 'off' } }));
        expect(agentCurrent('pi', { ...roots, cwd: project })).toEqual({ model: 'magpie/auto/claude-opus-5-5', effort: 'max' });
        write(path.join(project, '.pi', 'settings.json'), '{not json');
        expect(agentCurrent('pi', { ...roots, cwd: project })).toEqual({ model: 'magpie/auto/gemini-4-neon', effort: 'high' });
        // PI_CODING_AGENT_DIR (including leading ~) moves global settings; defaultModel without defaultProvider names no model; model without thinking level defaults to medium.
        write(path.join(home, 'custom-pi', 'settings.json'), JSON.stringify({ defaultModel: 'auto/gemini-4-neon', defaultThinkingLevel: 'off' }));
        expect(agentCurrent('pi', { ...roots, env: { PI_CODING_AGENT_DIR: '~/custom-pi' } })).toEqual({ effort: 'off' });
        write(path.join(home, 'pi-default-think', 'settings.json'), JSON.stringify({ defaultProvider: 'magpie', defaultModel: 'auto/gemini-4-neon' }));
        expect(agentCurrent('pi', { ...roots, env: { PI_CODING_AGENT_DIR: '~/pi-default-think' } })).toEqual({ model: 'magpie/auto/gemini-4-neon', effort: 'medium' });
        expect(agentCurrent('pi', { ...roots, env: { PI_CODING_AGENT_DIR: path.join(home, 'none') } })).toEqual({});

        // Claude fallback: ANTHROPIC_DEFAULT_MODEL, ~/.claude.json account default & orgModelDefaultCache, and modelSettings[model].effortLevel.
        const claudeHome = path.join(home, 'claude-sub');
        write(path.join(claudeHome, '.claude', 'settings.json'), JSON.stringify({ effortLevel: 'high' }));
        write(path.join(claudeHome, '.claude.json'), JSON.stringify({ oauthAccount: { organizationType: 'claude_max', billingType: 'stripe_subscription' } }));
        expect(agentCurrent('claude', { ...roots, home: claudeHome })).toEqual({ model: 'opus', effort: 'high' });
        expect(agentCurrent('claude', { ...roots, home: claudeHome, env: { ANTHROPIC_DEFAULT_OPUS_MODEL: 'claude-opus-5-5' } })).toEqual({
            model: 'claude-opus-5-5',
            effort: 'high',
        });
        expect(agentCurrent('claude', { ...roots, home: claudeHome, env: { ANTHROPIC_DEFAULT_MODEL: 'sonnet' } })).toEqual({ model: 'sonnet', effort: 'high' });
        write(path.join(claudeHome, '.claude', 'settings.json'), JSON.stringify({ modelSettings: { 'claude-opus-5-5': { effortLevel: 'xhigh' } } }));
        write(path.join(claudeHome, '.claude.json'), JSON.stringify({ orgModelDefaultCache: 'claude-opus-5-5' }));
        expect(agentCurrent('claude', { ...roots, home: claudeHome })).toEqual({ model: 'claude-opus-5-5', effort: 'xhigh' });

        // Codex fallback: when config.toml omits model, picks the lowest-priority visible model from models_cache.json.
        const codexHome = path.join(home, 'codex-cache');
        write(path.join(codexHome, 'config.toml'), 'model_reasoning_effort = "high"\n');
        write(
            path.join(codexHome, 'models_cache.json'),
            JSON.stringify({
                models: [
                    { slug: 'gpt-hidden', visibility: 'hide', priority: 0 },
                    { slug: 'gpt-6.2-sol', visibility: 'list', priority: 2 },
                    { slug: 'gpt-6.3-astra', visibility: 'list', priority: 1 },
                ],
            })
        );
        expect(agentCurrent('codex', { ...roots, env: { CODEX_HOME: codexHome } })).toEqual({ model: 'gpt-6.3-astra', effort: 'high' });

        // omp: ~/.omp/agent/config.yml + <cwd>/.omp/config.yml; modelRoles.default[:thinking] + defaultThinkingLevel (schema default: high).
        expect(agentCurrent('omp', roots)).toEqual({});
        write(path.join(home, '.omp', 'agent', 'config.yml'), 'setupVersion: 3\nmodelRoles:\n  default: magpie/auto/gemini-4-neon\n');
        expect(agentCurrent('omp', roots)).toEqual({ model: 'magpie/auto/gemini-4-neon', effort: 'high' });
        write(path.join(project, '.omp', 'config.yml'), 'defaultThinkingLevel: xhigh\n');
        expect(agentCurrent('omp', { ...roots, cwd: project })).toEqual({ model: 'magpie/auto/gemini-4-neon', effort: 'xhigh' });
        write(path.join(project, '.omp', 'config.yml'), 'modelRoles:\n  default: "magpie/auto/claude-opus-5-5:low"\n');
        expect(agentCurrent('omp', { ...roots, cwd: project })).toEqual({ model: 'magpie/auto/claude-opus-5-5', effort: 'low' });
        write(path.join(home, '.omp', 'profiles', 'work', 'agent', 'config.yaml'), 'modelRoles: { default: "anthropic/opus" }\ndefaultThinkingLevel: medium\n');
        expect(agentCurrent('omp', { ...roots, env: { OMP_PROFILE: 'work' } })).toEqual({ model: 'anthropic/opus', effort: 'medium' });

        // agy: ~/.gemini/antigravity-cli/settings.json matched against `agy models`.
        expect(agentCurrent('agy', roots)).toEqual({});
        const agyCatalog = [
            { id: 'gemini-4-neon-high', label: 'Gemini 4 Neon (High)' },
            { id: 'gemini-4-neon-xhigh', label: 'Gemini 4 Neon (XHigh)' },
            { id: 'gemini-pro-orchestrator-neon', label: 'Orchestrator (Neon)' },
        ];
        write(path.join(home, '.gemini', 'antigravity-cli', 'settings.json'), JSON.stringify({ model: 'Gemini 4 Neon (XHigh)' }));
        expect(agentCurrent('agy', roots, agyCatalog)).toEqual({ model: 'gemini-4-neon-xhigh', effort: 'xhigh' });
        expect(agentCurrent('agy', roots)).toEqual({ model: 'Gemini 4 Neon', effort: 'xhigh' });
        write(path.join(home, 'custom-agy', 'settings.json'), JSON.stringify({ model: 'Orchestrator (Neon)' }));
        expect(agentCurrent('agy', { ...roots, env: { ANTIGRAVITY_APP_DATA_DIR: '~/custom-agy' } }, agyCatalog)).toEqual({
            model: 'gemini-pro-orchestrator-neon',
        });

        // grok: $GROK_HOME/config.toml + <cwd>/.grok/config.toml + GROK_CONFIG + settings_cache.json fallback when default is unknown.
        expect(agentCurrent('grok', roots)).toEqual({});
        const grokHome = path.join(home, '.grok');
        write(
            path.join(grokHome, 'models_cache.json'),
            JSON.stringify({
                models: {
                    'grok-4.7': { info: { id: 'grok-4.7', name: 'Grok 4.7', supports_reasoning_effort: true, reasoning_efforts: [{ value: 'high', default: true }, { value: 'low' }] } },
                },
            })
        );
        write(
            path.join(grokHome, 'settings_cache.json'),
            JSON.stringify({ payload: JSON.stringify({ settings: { default_model: 'grok-4.7' } }), signature: [1, 2] })
        );
        write(
            path.join(grokHome, 'config.toml'),
            [
                '[models]',
                'default = "magpie/missing"',
                'default_reasoning_effort = "max"',
                '[model."magpie/auto/claude-opus-5-5"]',
                'name = "Claude Opus 5.5"',
                'reasoning_efforts = ["low", "high", "max"]',
            ].join('\n')
        );
        const grokLaunched = await agentLaunch('grok', roots);
        expect(grokLaunched.models.map(m => m.id)).toEqual(['grok-4.7', 'magpie/auto/claude-opus-5-5']);
        expect(grokLaunched.current).toEqual({ model: 'grok-4.7', effort: 'max' });
        write(path.join(project, '.grok', 'config.toml'), '[models]\ndefault = "magpie/auto/claude-opus-5-5"\n');
        expect((await agentLaunch('grok', { ...roots, cwd: project })).current).toEqual({ model: 'magpie/auto/claude-opus-5-5', effort: 'max' });
        expect(
            agentCurrent('grok', { ...roots, env: { GROK_CONFIG: JSON.stringify({ models: { default: 'grok-4.7', default_reasoning_effort: 'low' } }) } }, grokLaunched.models)
        ).toEqual({ model: 'grok-4.7', effort: 'low' });

        // opencode: opencode.json[c] layers + ~/.local/state/opencode/model.json recent/variant.
        expect(agentCurrent('opencode', roots)).toEqual({});
        write(
            path.join(home, '.local', 'state', 'opencode', 'model.json'),
            JSON.stringify({ recent: [{ providerID: 'magpie', modelID: 'deepseek/deepseek-flash' }], variant: { 'magpie/deepseek/deepseek-flash': 'high' } })
        );
        expect(agentCurrent('opencode', roots)).toEqual({ model: 'magpie/deepseek/deepseek-flash', effort: 'high' });
        write(path.join(home, '.config', 'opencode', 'opencode.jsonc'), '// comment\n{"model": "magpie/auto/deepseek-v4.1-flash",}\n');
        expect(agentCurrent('opencode', roots)).toEqual({ model: 'magpie/auto/deepseek-v4.1-flash' });
        write(path.join(project, 'opencode.json'), JSON.stringify({ model: 'magpie/deepseek/deepseek-flash' }));
        expect((await agentLaunch('opencode', { ...roots, cwd: project })).current).toEqual({ model: 'magpie/deepseek/deepseek-flash', effort: 'high' });
        expect(agentCurrent('devin', roots)).toEqual({});
        expect(agentCurrent('hermes', roots)).toEqual({});
    });

    it('reads the strings of a TOML file by table', () => {
        const t = tomlStrings('a = "x" # c\n[t]\nb = \'y\'\n[[arr]]\nc = "z"\n["q"]\nd = "w\\"v"');
        expect(t.get('')!.get('a')).toBe('x');
        expect(t.get('t')!.get('b')).toBe('y');
        expect([...t.keys()]).toEqual(['', 't', 'q']);
        expect(t.get('q')!.get('d')).toBe('w"v');
    });

    it('uses fast=1 cold path, disk cache across restarts, and stale-while-revalidate for slow CLIs like agy', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-agy-cache-'));
        const home = path.join(dir, 'home');
        const cacheFile = path.join(dir, 'herdr', 'agent-models-cache.json');
        fs.mkdirSync(path.join(home, '.gemini', 'antigravity-cli'), { recursive: true });
        fs.writeFileSync(path.join(home, '.gemini', 'antigravity-cli', 'settings.json'), JSON.stringify({ model: 'Gemini 4 Neon (XHigh)' }));

        let clock = 1_700_000_000_000;
        let calls = 0;
        let release!: () => void;
        let gate = new Promise<void>(r => {
            release = r;
        });
        let reply = 'gemini-4-neon-xhigh\tGemini 4 Neon (XHigh)\ngemini-4-neon-high\tGemini 4 Neon (High)\n';

        _setAgentModelsTestHooks({
            reset: true,
            now: () => clock,
            runner: async () => {
                calls++;
                await gate;
                return reply;
            },
        });
        try {
            const roots = { env: {}, home, managed: null, cacheFile };
            // 1. Cold fast=1 returns immediately with settings.json current + loading: true.
            const fast = await agentLaunch('agy', { ...roots, fast: true });
            expect(fast.models).toEqual([]);
            expect(fast.current).toEqual({ model: 'Gemini 4 Neon', effort: 'xhigh' });
            expect(fast.loading).toBe(true);

            // 2. Follow-up full call shares the single-flight run and resolves full catalog.
            const fullP = agentLaunch('agy', roots);
            release();
            const full = await fullP;
            expect(calls).toBe(1);
            expect(full.loading).toBeUndefined();
            expect(full.models.map(m => m.id)).toEqual(['gemini-4-neon-xhigh', 'gemini-4-neon-high']);
            expect(full.current).toEqual({ model: 'gemini-4-neon-xhigh', effort: 'xhigh' });
            expect(fs.existsSync(cacheFile)).toBe(true);

            // 3. Simulated restart loads from disk cache immediately with zero CLI calls.
            gate = new Promise<void>(r => {
                release = r;
            });
            _setAgentModelsTestHooks({ reset: true });
            const fromDisk = await agentLaunch('agy', { ...roots, fast: true });
            expect(calls).toBe(1);
            expect(fromDisk.loading).toBeUndefined();
            expect(fromDisk.models.map(m => m.id)).toEqual(['gemini-4-neon-xhigh', 'gemini-4-neon-high']);
            expect(fromDisk.current).toEqual({ model: 'gemini-4-neon-xhigh', effort: 'xhigh' });

            // 4. Stale (>5m) returns immediately while refreshing in background; failed refresh keeps good cache.
            clock += 6 * 60_000;
            reply = '';
            const stale = await agentLaunch('agy', { ...roots, fast: true });
            expect(stale.loading).toBeUndefined();
            expect(stale.models.map(m => m.id)).toEqual(['gemini-4-neon-xhigh', 'gemini-4-neon-high']);
            release();
            await new Promise(r => setTimeout(r, 10));
            expect(calls).toBe(2);
            const afterFail = await agentLaunch('agy', roots);
            expect(afterFail.models.map(m => m.id)).toEqual(['gemini-4-neon-xhigh', 'gemini-4-neon-high']);
        } finally {
            _setAgentModelsTestHooks({ runner: null, now: null, reset: true });
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('honors Codex config.toml model_catalog_json (user, profile, project) with models_cache.json fallback (Discord: bang)', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-codex-cat-'));
        try {
            const home = path.join(dir, 'home');
            const codexHome = path.join(home, '.codex');
            const project = path.join(dir, 'proj');
            fs.mkdirSync(codexHome, { recursive: true });
            fs.mkdirSync(path.join(project, '.codex'), { recursive: true });
            const magpieCatalog = path.join(home, 'magpie', 'codex-models.json');
            fs.mkdirSync(path.dirname(magpieCatalog), { recursive: true });
            fs.writeFileSync(
                magpieCatalog,
                JSON.stringify({
                    models: [
                        { slug: 'magpie/gpt-6.3', display_name: 'GPT-6.3 via Magpie', visibility: 'list', priority: 1, supported_reasoning_levels: [{ effort: 'medium' }, { effort: 'high' }] },
                        { slug: 'magpie/gpt-6.2', display_name: 'GPT-6.2 via Magpie', visibility: 'list', priority: 2 },
                    ],
                })
            );
            // No models_cache.json exists at all, only model_catalog_json in config.toml.
            fs.writeFileSync(path.join(codexHome, 'config.toml'), `model_provider = "magpie"\nmodel_catalog_json = "~/magpie/codex-models.json"\n`);
            const roots = { env: {}, home, managed: null };
            const launched = await agentLaunch('codex', roots);
            expect(launched.models.map(m => m.id)).toEqual(['magpie/gpt-6.3', 'magpie/gpt-6.2']);
            expect(launched.current).toEqual({ model: 'magpie/gpt-6.3' });

            // Project .codex/config.toml relative model_catalog_json overrides user config.
            const projCatalog = path.join(project, '.codex', 'proj-models.json');
            fs.writeFileSync(projCatalog, JSON.stringify({ models: [{ slug: 'proj/custom', visibility: 'list', priority: 0 }] }));
            fs.writeFileSync(path.join(project, '.codex', 'config.toml'), `model_catalog_json = "proj-models.json"\n`);
            const projLaunched = await agentLaunch('codex', { ...roots, cwd: project });
            expect(projLaunched.models.map(m => m.id)).toEqual(['proj/custom']);
            expect(projLaunched.current).toEqual({ model: 'proj/custom' });

            // Unreadable model_catalog_json falls back to models_cache.json when available.
            fs.writeFileSync(path.join(codexHome, 'models_cache.json'), JSON.stringify({ models: [{ slug: 'cached-default', visibility: 'list', priority: 1 }] }));
            fs.writeFileSync(path.join(codexHome, 'config.toml'), `model_catalog_json = "/does/not/exist.json"\n`);
            const fbLaunched = await agentLaunch('codex', roots);
            expect(fbLaunched.models.map(m => m.id)).toEqual(['cached-default']);
            expect(fbLaunched.current).toEqual({ model: 'cached-default' });
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('enriches pi model thinking levels from models-store.json and models.json thinkingLevelMap (Discord: Taichi94)', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-pi-efforts-'));
        try {
            const agentDir = path.join(dir, '.pi', 'agent');
            fs.mkdirSync(agentDir, { recursive: true });
            fs.writeFileSync(
                path.join(agentDir, 'models-store.json'),
                JSON.stringify({
                    anthropic: { models: [{ id: 'claude-fable-5', reasoning: true, thinkingLevelMap: { xhigh: 'xhigh', max: 'max', off: null } }] },
                    openai: { models: [{ id: 'chat-latest', reasoning: true }, { id: 'gpt-4.1', reasoning: false }] },
                })
            );
            fs.writeFileSync(
                path.join(agentDir, 'models.json'),
                JSON.stringify({
                    providers: {
                        magpie: {
                            models: [
                                {
                                    id: 'workbuddy-ai/deepseek-v4.1-flash',
                                    reasoning: true,
                                    thinkingLevelMap: { off: 'none', minimal: null, low: 'low', medium: null, high: 'high', xhigh: null, max: 'max' },
                                },
                            ],
                        },
                    },
                })
            );
            const listed = piListedModels(
                [
                    'provider  model                             context  max-out  thinking  images',
                    'magpie    workbuddy-ai/deepseek-v4.1-flash  1M       128K     yes       yes',
                    'anthropic claude-fable-5                    1M       128K     yes       yes',
                    'openai    chat-latest                       200K     64K      yes       yes',
                    'openai    gpt-4.1                           200K     64K      no        yes',
                ].join('\n')
            );
            const got = enrichPiModelEfforts(listed, { home: dir, env: {} });
            const byId = new Map(got.map(m => [m.id, m.efforts]));
            expect(byId.get('magpie/workbuddy-ai/deepseek-v4.1-flash')).toEqual(['off', 'low', 'high', 'max']);
            expect(byId.get('anthropic/claude-fable-5')).toEqual(['minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
            expect(byId.get('openai/chat-latest')).toEqual(['off', 'minimal', 'low', 'medium', 'high']);
            expect(byId.get('openai/gpt-4.1')).toEqual([]);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });
});

// The rows of a `modelPicker` setting (Discord: runtu).
describe('claudeModels with a modelPicker', () => {
    const list = (files: { user?: unknown; project?: unknown; managed?: unknown }) => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-picker-'));
        const write = (file: string, value: unknown) => {
            if (value === undefined) return;
            fs.mkdirSync(path.dirname(file), { recursive: true });
            fs.writeFileSync(file, JSON.stringify(value));
        };
        const managed = path.join(dir, 'managed-settings.json');
        write(path.join(dir, 'home/.claude/settings.json'), files.user);
        write(path.join(dir, 'project/.claude/settings.json'), files.project);
        write(managed, files.managed);
        try {
            return claudeModels({ home: path.join(dir, 'home'), cwd: path.join(dir, 'project'), env: {}, managed });
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    };
    const builtIn = list({});
    const glm = { model: 'glm-5.2', label: 'GLM 5.2', description: 'Everyday work' };
    const glmRow = { id: 'glm-5.2', label: 'GLM 5.2', description: 'Everyday work' };

    it('lists its rows after the built-in ones, each model once', () => {
        expect(list({ user: { modelPicker: { options: [glm, { model: ' qwen-4 ' }, { model: 'OPUS' }, { label: 'no model' }, 'text'] } } })).toEqual([...builtIn, glmRow, { id: 'qwen-4' }]);
        expect(list({ user: { model: 'kimi-k3', availableModels: ['glm-5.2'], modelPicker: { options: [glm] } } })).toEqual([...builtIn, glmRow, { id: 'kimi-k3' }]);
    });

    it('lists only its rows when they replace the built-in ones', () => {
        expect(list({ user: { model: 'kimi-k3', modelPicker: { replaceBuiltInOptions: true, options: [glm] } } })).toEqual([glmRow]);
        expect(list({ user: { modelPicker: { replaceBuiltInOptions: true, options: [{}] } } })).toEqual(builtIn);
    });

    it("takes the managed setting over the user's, and none from a project", () => {
        const only = { modelPicker: { replaceBuiltInOptions: true, options: [glm] } };
        expect(list({ user: only, managed: { modelPicker: { options: [{ model: 'qwen-4' }] } } })).toEqual([...builtIn, { id: 'qwen-4' }]);
        expect(list({ project: only })).toEqual(builtIn);
    });
});
