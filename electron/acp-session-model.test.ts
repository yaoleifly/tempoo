import { describe, expect, it, vi } from 'vitest';
import {
    acpAlmaEffortLevels,
    acpEffortCapabilities,
    acpSupportsFast,
    applyAcpSessionEffort,
    applyAcpSessionFast,
    applyAcpSessionModel,
    findFastConfigOption,
    findModelConfigOption,
    findThoughtLevelConfigOption,
    getAcpCurrentModel,
    getAcpEffortValues,
    probeAcpModelCapabilities,
    resolveAcpEffortValue,
    sameAcpEffortLevels,
    syncAcpSessionEffort,
    syncAcpSessionFast,
    syncAcpSessionModel,
    syncAcpSubagentSession,
    type AcpConfigOption,
    type AcpLanguageModelLike,
} from './acp-session-model';

/** session/new response of current Claude Code adapters: configOptions only, no `models`. */
function claudeConfigOptions(currentValue = 'default') {
    return [
        { id: 'mode', name: 'Mode', category: 'mode', type: 'select', currentValue: 'default', options: [{ value: 'default' }, { value: 'plan' }] },
        {
            id: 'model',
            name: 'Model',
            category: 'model',
            type: 'select',
            currentValue,
            options: [{ value: 'default' }, { value: 'opus[1m]' }, { value: 'sonnet' }, { value: 'haiku' }],
        },
    ];
}

/** Mimics acp-ai-provider's ACPLanguageModel against an agent without session/set_model. */
function fakeClaudeModel() {
    let sessionCounter = 0;
    const setSessionConfigOption = vi.fn(async ({ value }: { sessionId: string; configId: string; value: string }) => ({
        configOptions: claudeConfigOptions(value),
    }));
    const unstable_setSessionModel = vi.fn(async () => {
        throw new Error('Method not found: session/set_model');
    });
    const model: AcpLanguageModelLike & { newSession: () => void } = {
        sessionId: null,
        sessionResponse: null,
        currentModelId: null,
        connection: { setSessionConfigOption },
        async setModel() {
            await unstable_setSessionModel();
        },
        newSession() {
            sessionCounter++;
            this.sessionId = `s${sessionCounter}`;
            this.sessionResponse = { sessionId: this.sessionId, configOptions: claudeConfigOptions() };
        },
        async startSession(...args: unknown[]) {
            // Like the provider: open a session when none exists, or a fresh one when tools arrive.
            if (!this.sessionId || args[0] === 'tools-added') this.newSession();
        },
    };
    return { model, setSessionConfigOption, unstable_setSessionModel };
}

describe('acp-session-model', () => {
    it('finds the model selector by category', () => {
        expect(findModelConfigOption({ configOptions: claudeConfigOptions() })?.id).toBe('model');
        expect(findModelConfigOption({ models: { availableModels: [{ modelId: 'gpt-5' }] } })).toBeUndefined();
    });

    it('switches a Claude Code session through session/set_config_option, not session/set_model', async () => {
        const { model, setSessionConfigOption, unstable_setSessionModel } = fakeClaudeModel();
        await model.startSession!();

        expect(await applyAcpSessionModel(model, 'opus[1m]')).toBe('config_option');
        expect(setSessionConfigOption).toHaveBeenCalledWith({ sessionId: 's1', configId: 'model', value: 'opus[1m]' });
        expect(unstable_setSessionModel).not.toHaveBeenCalled();
        expect(getAcpCurrentModel(model)).toBe('opus[1m]');

        // Switching mid-thread on the same, reused session.
        await applyAcpSessionModel(model, 'haiku');
        expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'model', value: 'haiku' });
        expect(getAcpCurrentModel(model)).toBe('haiku');
    });

    it('sends "default" when the agent lists it, so switching back to the default works', async () => {
        const { model, setSessionConfigOption } = fakeClaudeModel();
        await model.startSession!();
        await applyAcpSessionModel(model, 'sonnet');
        expect(await applyAcpSessionModel(model, 'default')).toBe('config_option');
        expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'model', value: 'default' });
    });

    it('switches a DSH session with grouped provider options via session/set_config_option', async () => {
        const tuple = '["magpie","claude-opus-4-6"]';
        const setSessionConfigOption = vi.fn(async ({ value }: { sessionId: string; configId: string; value: string }) => ({
            configOptions: [
                {
                    id: 'model',
                    category: 'model',
                    type: 'select',
                    currentValue: value,
                    options: [
                        {
                            group: 'magpie',
                            name: 'Magpie',
                            options: [{ value: '["magpie","gpt-5.4"]' }, { value: tuple }],
                        },
                    ],
                },
            ],
        }));
        const model: AcpLanguageModelLike = {
            sessionId: 'dsh-1',
            sessionResponse: {
                sessionId: 'dsh-1',
                configOptions: [
                    {
                        id: 'model',
                        category: 'model',
                        type: 'select',
                        currentValue: '["magpie","gpt-5.4"]',
                        options: [
                            {
                                options: [{ value: '["magpie","gpt-5.4"]' }, { value: tuple }],
                            },
                        ],
                    },
                ],
            },
            connection: { setSessionConfigOption },
        };
        expect(await applyAcpSessionModel(model, tuple)).toBe('config_option');
        expect(setSessionConfigOption).toHaveBeenCalledWith({ sessionId: 'dsh-1', configId: 'model', value: tuple });
        expect(getAcpCurrentModel(model)).toBe(tuple);
        expect(await applyAcpSessionModel(model, 'default')).toBe('skipped');
    });

    it('falls back to session/set_model for agents that advertise the legacy models block', async () => {
        const setModel = vi.fn(async () => {});
        const model: AcpLanguageModelLike = {
            sessionId: 'c1',
            sessionResponse: { sessionId: 'c1', models: { currentModelId: 'gpt-5', availableModels: [{ modelId: 'gpt-5' }, { modelId: 'gpt-5-codex' }] } },
            setModel,
        };
        expect(await applyAcpSessionModel(model, 'gpt-5-codex')).toBe('set_model');
        expect(setModel).toHaveBeenCalledWith('gpt-5-codex');
        // No agent "default" option: leave the agent's own choice alone.
        expect(await applyAcpSessionModel(model, 'default')).toBe('skipped');
        expect(setModel).toHaveBeenCalledTimes(1);
    });

    it('re-applies the pinned model to a session the provider opens later', async () => {
        const { model, setSessionConfigOption } = fakeClaudeModel();
        await model.startSession!();
        await syncAcpSessionModel(model, 'opus[1m]');
        expect(setSessionConfigOption).toHaveBeenCalledTimes(1);

        // Same session on the next prompt: nothing re-sent by the hook.
        await model.startSession!();
        expect(setSessionConfigOption).toHaveBeenCalledTimes(1);

        // The provider opens a fresh session (e.g. client MCP tools attached on first prompt).
        await model.startSession!('tools-added');
        expect(model.sessionId).toBe('s2');
        expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's2', configId: 'model', value: 'opus[1m]' });
        expect(getAcpCurrentModel(model)).toBe('opus[1m]');

        // A later switch updates the pin for future sessions too.
        await syncAcpSessionModel(model, 'sonnet');
        await model.startSession!('tools-added');
        expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's3', configId: 'model', value: 'sonnet' });
    });

    it('applies the pin once the session exists when it was requested before connecting', async () => {
        const { model, setSessionConfigOption } = fakeClaudeModel();
        await expect(syncAcpSessionModel(model, 'haiku')).rejects.toThrow();
        await model.startSession!();
        expect(setSessionConfigOption).toHaveBeenCalledWith({ sessionId: 's1', configId: 'model', value: 'haiku' });
    });

    describe('thinking depth', () => {
        const CLAUDE_EFFORTS = ['default', 'low', 'medium', 'high', 'xhigh', 'max'];
        const CODEX_EFFORTS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh'];

        /** Claude Code's options: the "effort" select belongs to the model (haiku has none). */
        function claudeEffortOptions(model: string, effort: string) {
            const options: AcpConfigOption[] = claudeConfigOptions(model);
            if (model !== 'haiku') {
                options.push({
                    id: 'effort',
                    name: 'Effort',
                    category: 'thought_level',
                    type: 'select',
                    currentValue: effort,
                    options: CLAUDE_EFFORTS.map(value => ({ value, name: value })),
                });
            }
            return options;
        }

        function fakeClaudeEffortModel() {
            let sessionCounter = 0;
            const state = { model: 'default', effort: 'default' };
            const setSessionConfigOption = vi.fn(async ({ configId, value }: { sessionId: string; configId: string; value: string }) => {
                if (configId === 'model') state.model = value;
                else state.effort = value;
                return { configOptions: claudeEffortOptions(state.model, state.effort) };
            });
            const model: AcpLanguageModelLike = {
                sessionId: null,
                sessionResponse: null,
                currentModelId: null,
                connection: { setSessionConfigOption },
                async startSession(...args: unknown[]) {
                    if (!this.sessionId || args[0] === 'tools-added') {
                        sessionCounter++;
                        state.model = 'default';
                        state.effort = 'default';
                        this.sessionId = `s${sessionCounter}`;
                        this.sessionResponse = { sessionId: this.sessionId, configOptions: claudeEffortOptions('default', 'default') };
                    }
                },
            };
            return { model, setSessionConfigOption, state };
        }

        it('finds the Claude Code and codex-acp selectors', () => {
            const claude = { configOptions: claudeEffortOptions('opus[1m]', 'default') };
            expect(findThoughtLevelConfigOption(claude)?.id).toBe('effort');
            expect(getAcpEffortValues(claude)).toEqual(CLAUDE_EFFORTS);
            const codex = {
                configOptions: [
                    {
                        id: 'reasoning_effort',
                        name: 'Reasoning Effort',
                        category: 'thought_level',
                        type: 'select',
                        currentValue: 'medium',
                        options: CODEX_EFFORTS.map(value => ({ value })),
                    },
                ],
            };
            expect(findThoughtLevelConfigOption(codex)?.id).toBe('reasoning_effort');
            expect(acpAlmaEffortLevels(getAcpEffortValues(codex))).toEqual(['low', 'medium', 'high', 'xhigh']);
            expect(findThoughtLevelConfigOption({ configOptions: claudeConfigOptions() })).toBeUndefined();
            expect(getAcpEffortValues({ configOptions: claudeEffortOptions('haiku', 'default') })).toEqual([]);
        });

        it("maps Alma's levels onto the agent's values", () => {
            expect(resolveAcpEffortValue('high', CLAUDE_EFFORTS)).toBe('high');
            expect(resolveAcpEffortValue('off', CLAUDE_EFFORTS)).toBe('default');
            expect(resolveAcpEffortValue('off', CODEX_EFFORTS)).toBe('none');
            expect(resolveAcpEffortValue('max', CODEX_EFFORTS)).toBe('xhigh');
            expect(resolveAcpEffortValue('ultra', CLAUDE_EFFORTS)).toBe('max');
            expect(resolveAcpEffortValue('persistent', [...CODEX_EFFORTS, 'max', 'ultra', 'persistent'])).toBe('persistent');
            expect(resolveAcpEffortValue('persistent', CLAUDE_EFFORTS)).toBe('max');
            expect(resolveAcpEffortValue('low', ['medium', 'high'])).toBe('medium');
            expect(resolveAcpEffortValue('off', ['low', 'high'])).toBeUndefined();
            expect(resolveAcpEffortValue('high', ['fast', 'slow'])).toBeUndefined();
        });

        it('stores the levels the picker offers', () => {
            expect(acpEffortCapabilities(CLAUDE_EFFORTS)).toEqual({
                reasoning: true,
                reasoningLevels: ['low', 'medium', 'high', 'xhigh', 'max'],
                acpEffortLevels: CLAUDE_EFFORTS,
            });
            const astraEfforts = ['low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'persistent'];
            expect(acpEffortCapabilities(astraEfforts)).toEqual({
                reasoning: true,
                reasoningLevels: astraEfforts,
                acpEffortLevels: astraEfforts,
            });
            expect(acpEffortCapabilities([])).toEqual({});
            expect(sameAcpEffortLevels(undefined, [])).toBe(true);
            expect(sameAcpEffortLevels(['low'], ['low', 'high'])).toBe(false);
        });

        it("sets a sub-agent's session up with its model and the effort its Task asked for", async () => {
            const { model, setSessionConfigOption, state } = fakeClaudeEffortModel();
            await model.startSession!();
            expect(await syncAcpSubagentSession(model, { modelId: 'opus[1m]', effort: 'xhigh' })).toEqual({ effort: 'xhigh', notes: [] });
            expect(setSessionConfigOption.mock.calls.map(([c]) => [c.configId, c.value])).toEqual([
                ['model', 'opus[1m]'],
                ['effort', 'xhigh'],
            ]);
            // Attaching Alma's tools opens a fresh session: both are set there again.
            await model.startSession!('tools-added');
            expect(model.sessionId).toBe('s2');
            expect(state).toEqual({ model: 'opus[1m]', effort: 'xhigh' });
        });

        it("leaves a sub-agent on the agent's own effort when none was asked for", async () => {
            const { model, state } = fakeClaudeEffortModel();
            await model.startSession!();
            expect(await syncAcpSubagentSession(model, { modelId: 'default', effort: undefined })).toEqual({ notes: [] });
            expect(state).toEqual({ model: 'default', effort: 'default' });
        });

        it("says what a sub-agent's agent did not take, and goes on", async () => {
            const { model, setSessionConfigOption } = fakeClaudeEffortModel();
            await model.startSession!();
            const none = await syncAcpSubagentSession(model, { modelId: 'haiku', effort: 'high' });
            expect(none.effort).toBeUndefined();
            expect(none.notes).toEqual(['This agent has no reasoning effort "high" for this model']);

            setSessionConfigOption.mockRejectedValueOnce(new Error('unknown model'));
            const refused = await syncAcpSubagentSession(model, { modelId: 'gone' });
            expect(refused.notes).toEqual(['Could not set model "gone": unknown model']);
        });

        it("keeps a sub-agent's choice for a session that opens later", async () => {
            const { model, state } = fakeClaudeEffortModel();
            expect(await syncAcpSubagentSession(model, { modelId: 'opus[1m]', effort: 'low' })).toEqual({ notes: [] });
            await model.startSession!();
            expect(state).toEqual({ model: 'opus[1m]', effort: 'low' });
        });

        it('applies the effort after the model and skips a reused session already on it', async () => {
            const { model, setSessionConfigOption } = fakeClaudeEffortModel();
            await model.startSession!();
            await syncAcpSessionModel(model, 'opus[1m]');
            expect(await syncAcpSessionEffort(model, 'high')).toBe('config_option');
            expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'effort', value: 'high' });
            expect(setSessionConfigOption).toHaveBeenCalledTimes(2);

            // The next turn on the same session: the model is re-sent, the effort is not.
            await syncAcpSessionModel(model, 'opus[1m]');
            expect(await syncAcpSessionEffort(model, 'high')).toBe('unchanged');
            expect(setSessionConfigOption).toHaveBeenCalledTimes(3);

            // Off: the agent's own default.
            await syncAcpSessionEffort(model, 'off');
            expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'effort', value: 'default' });
        });

        it('re-applies the model, then the effort, to a session the provider opens later', async () => {
            const { model, setSessionConfigOption, state } = fakeClaudeEffortModel();
            await model.startSession!();
            await syncAcpSessionModel(model, 'opus[1m]');
            await syncAcpSessionEffort(model, 'xhigh');
            setSessionConfigOption.mockClear();

            await model.startSession!('tools-added');
            expect(setSessionConfigOption.mock.calls.map(([p]) => `${p.sessionId}:${p.configId}=${p.value}`)).toEqual(['s2:model=opus[1m]', 's2:effort=xhigh']);
            expect(state).toEqual({ model: 'opus[1m]', effort: 'xhigh' });
        });

        it('sends nothing to a model without an effort option, or when Alma gives no level', async () => {
            const { model, setSessionConfigOption } = fakeClaudeEffortModel();
            await model.startSession!();
            await syncAcpSessionModel(model, 'haiku');
            expect(await syncAcpSessionEffort(model, 'high')).toBe('unsupported');
            await syncAcpSessionModel(model, 'sonnet');
            expect(await syncAcpSessionEffort(model, undefined)).toBe('unsupported');
            expect(setSessionConfigOption.mock.calls.every(([p]) => p.configId === 'model')).toBe(true);
            // Without a live session it throws, like the model apply.
            const { model: idle } = fakeClaudeEffortModel();
            idle.sessionResponse = { configOptions: claudeEffortOptions('opus[1m]', 'default') };
            await expect(applyAcpSessionEffort(idle, 'high')).rejects.toThrow();
        });
    });

    describe('Fast', () => {
        /** codex-acp's options: "fast-mode" (category "speed") only for a model with a fast tier. */
        function codexOptions(model: string, effort: string, fast: string): AcpConfigOption[] {
            const options: AcpConfigOption[] = [
                {
                    id: 'model',
                    name: 'Model',
                    category: 'model',
                    type: 'select',
                    currentValue: model,
                    options: [{ value: 'gpt-5.5' }, { value: 'gpt-5.4-mini' }],
                },
                {
                    id: 'reasoning_effort',
                    category: 'thought_level',
                    type: 'select',
                    currentValue: effort,
                    options: ['low', 'medium', 'high'].map(value => ({ value })),
                },
            ];
            if (model === 'gpt-5.5') {
                options.push({
                    id: 'fast-mode',
                    name: 'Fast mode',
                    category: 'speed',
                    type: 'select',
                    currentValue: fast,
                    options: [{ value: 'off' }, { value: 'on' }],
                });
            }
            return options;
        }

        function fakeCodexModel() {
            let sessionCounter = 0;
            const state = { model: 'gpt-5.5', effort: 'medium', fast: 'off' };
            const setSessionConfigOption = vi.fn(async ({ configId, value }: { sessionId: string; configId: string; value: string }) => {
                if (configId === 'model') state.model = value;
                else if (configId === 'fast-mode') state.fast = value;
                else state.effort = value;
                return { configOptions: codexOptions(state.model, state.effort, state.fast) };
            });
            const model: AcpLanguageModelLike = {
                sessionId: null,
                sessionResponse: null,
                currentModelId: null,
                connection: { setSessionConfigOption },
                async startSession(...args: unknown[]) {
                    if (!this.sessionId || args[0] === 'tools-added') {
                        sessionCounter++;
                        Object.assign(state, { model: 'gpt-5.5', effort: 'medium', fast: 'off' });
                        this.sessionId = `s${sessionCounter}`;
                        this.sessionResponse = { sessionId: this.sessionId, configOptions: codexOptions('gpt-5.5', 'medium', 'off') };
                    }
                },
            };
            return { model, setSessionConfigOption, state };
        }

        it("finds codex-acp's fast-mode switch, and only that kind", () => {
            expect(findFastConfigOption({ configOptions: codexOptions('gpt-5.5', 'medium', 'off') })?.id).toBe('fast-mode');
            expect(acpSupportsFast({ configOptions: codexOptions('gpt-5.4-mini', 'medium', 'off') })).toBe(false);
            expect(acpSupportsFast({ configOptions: claudeConfigOptions() })).toBe(false);
            expect(
                acpSupportsFast({ configOptions: [{ id: 'speed', category: 'speed', type: 'select', options: [{ value: 'slow' }, { value: 'quick' }] }] })
            ).toBe(false);
            expect(acpSupportsFast({ configOptions: [{ id: 'fast-mode', category: 'speed', type: 'boolean', currentValue: false }] })).toBe(false);
        });

        it('turns Fast on and off after the effort, skipping a session already on it', async () => {
            const { model, setSessionConfigOption, state } = fakeCodexModel();
            await model.startSession!();
            await syncAcpSessionModel(model, 'gpt-5.5');
            await syncAcpSessionEffort(model, 'high');
            expect(await syncAcpSessionFast(model, true)).toBe('config_option');
            expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'fast-mode', value: 'on' });
            expect(await syncAcpSessionFast(model, true)).toBe('unchanged');
            expect(await syncAcpSessionFast(model, undefined)).toBe('unsupported');
            expect(state.fast).toBe('on');
            await syncAcpSessionFast(model, false);
            expect(state.fast).toBe('off');
        });

        // codex-acp 2.16 renamed the option's values: off, fast and, for some models, ultrafast.
        it('knows the off/fast/ultrafast select too', async () => {
            const speeds = (currentValue: string): AcpConfigOption[] => [
                { id: 'fast-mode', name: 'Speed', category: 'speed', type: 'select', currentValue, options: [{ value: 'off' }, { value: 'fast' }, { value: 'ultrafast' }] },
            ];
            const setSessionConfigOption = vi.fn(async ({ value }: { sessionId: string; configId: string; value: string }) => ({ configOptions: speeds(value) }));
            const model: AcpLanguageModelLike = {
                sessionId: 's1',
                sessionResponse: { sessionId: 's1', configOptions: speeds('off') },
                currentModelId: null,
                connection: { setSessionConfigOption },
            };
            expect(acpSupportsFast(model.sessionResponse)).toBe(true);
            await applyAcpSessionFast(model, true);
            expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'fast-mode', value: 'fast' });
            await applyAcpSessionFast(model, false);
            expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'fast-mode', value: 'off' });
            await syncAcpSessionFast(model, true, true);
            expect(setSessionConfigOption).toHaveBeenLastCalledWith({ sessionId: 's1', configId: 'fast-mode', value: 'ultrafast' });
        });

        it('re-applies the model, the effort, then Fast to a session the provider opens later', async () => {
            const { model, setSessionConfigOption } = fakeCodexModel();
            await model.startSession!();
            await syncAcpSessionModel(model, 'gpt-5.5');
            await syncAcpSessionEffort(model, 'high');
            await syncAcpSessionFast(model, true);
            setSessionConfigOption.mockClear();
            await model.startSession!('tools-added');
            expect(setSessionConfigOption.mock.calls.map(([p]) => `${p.sessionId}:${p.configId}=${p.value}`)).toEqual([
                's2:model=gpt-5.5',
                's2:reasoning_effort=high',
                's2:fast-mode=on',
            ]);
        });

        it('sends nothing to a model without a fast tier', async () => {
            const { model, setSessionConfigOption } = fakeCodexModel();
            await model.startSession!();
            await syncAcpSessionModel(model, 'gpt-5.4-mini');
            expect(await applyAcpSessionFast(model, true)).toBe('unsupported');
            expect(setSessionConfigOption.mock.calls.every(([p]) => p.configId === 'model')).toBe(true);
        });
    });

    describe('probeAcpModelCapabilities', () => {
        it('probes non-default models to capture per-model thought_level and fast support (agy acp)', async () => {
            const levelsByModel: Record<string, string[]> = {
                'gemini-4-neon': ['low', 'medium', 'high', 'xhigh'],
                'gemini-4-hydrogen': ['low', 'medium', 'high', 'xhigh'],
                'gemini-4-carbon': ['low', 'medium', 'high'],
                'gemini-pro-orchestrator': [],
            };
            const optsFor = (m: string): AcpConfigOption[] => {
                const opts: AcpConfigOption[] = [
                    {
                        id: 'model',
                        category: 'model',
                        type: 'select',
                        currentValue: m,
                        options: Object.keys(levelsByModel).map(value => ({ value })),
                    },
                    {
                        id: 'thought_level',
                        category: 'thought_level',
                        type: 'select',
                        currentValue: 'high',
                        options: (levelsByModel[m] ?? []).map(value => ({ value })),
                    },
                ];
                if (m === 'gemini-4-hydrogen') {
                    opts.push({ id: 'fast-mode', category: 'speed', type: 'select', currentValue: 'off', options: [{ value: 'off' }, { value: 'on' }] });
                }
                return opts;
            };
            const setSessionConfigOption = vi.fn(async ({ value }: { sessionId: string; configId: string; value: string }) => ({
                configOptions: optsFor(value),
            }));
            const model: AcpLanguageModelLike = {
                sessionId: 's-agy',
                sessionResponse: { sessionId: 's-agy', configOptions: optsFor('gemini-4-neon') },
                connection: { setSessionConfigOption },
            };

            const caps = await probeAcpModelCapabilities(model);
            expect(setSessionConfigOption).toHaveBeenCalledTimes(3);
            expect(caps.get('gemini-4-neon')).toEqual({ effortValues: ['low', 'medium', 'high', 'xhigh'], fast: false, ultrafast: false });
            expect(caps.get('gemini-4-hydrogen')).toEqual({ effortValues: ['low', 'medium', 'high', 'xhigh'], fast: true, ultrafast: false });
            expect(caps.get('gemini-4-carbon')).toEqual({ effortValues: ['low', 'medium', 'high'], fast: false, ultrafast: false });
            expect(caps.get('gemini-pro-orchestrator')).toEqual({ effortValues: [], fast: false, ultrafast: false });
        });

        it('stops probing cleanly on method-not-found (-32601) without failing discovery', async () => {
            const setSessionConfigOption = vi.fn(async () => {
                throw Object.assign(new Error('Method not found'), { code: -32601 });
            });
            const model: AcpLanguageModelLike = {
                sessionId: 's1',
                sessionResponse: {
                    sessionId: 's1',
                    configOptions: [
                        { id: 'model', category: 'model', type: 'select', currentValue: 'a', options: [{ value: 'a' }, { value: 'b' }, { value: 'c' }] },
                        { id: 'thought_level', category: 'thought_level', type: 'select', currentValue: 'high', options: [{ value: 'low' }, { value: 'high' }] },
                    ],
                },
                connection: { setSessionConfigOption },
            };
            const caps = await probeAcpModelCapabilities(model);
            expect(setSessionConfigOption).toHaveBeenCalledTimes(1);
            expect(caps.get('a')).toEqual({ effortValues: ['low', 'high'], fast: false, ultrafast: false });
            expect(caps.has('b')).toBe(false);
        });
    });
});
