import { describe, expect, it } from 'vitest';
import { modelMightStillAnswer, noTeamModelNotice, pickAutomatedTurnModel, type AutomatedTurnModelInputs } from './automated-turn-model';

const ENABLED = ['openai:gpt-5', 'openai:dall-e-3', 'anthropic:claude-opus-4-6'];

function inputs(over: Partial<AutomatedTurnModelInputs> = {}): AutomatedTurnModelInputs {
    return {
        threadModel: null,
        defaultModel: null,
        recentThreadModels: () => [],
        enabledModels: () => ENABLED,
        resolveUnprefixed: id => (id === 'claude-opus-4-6' ? 'anthropic:claude-opus-4-6' : null),
        ...over,
    };
}

describe('pickAutomatedTurnModel', () => {
    it('uses the thread model first', async () => {
        expect(await pickAutomatedTurnModel(inputs({ threadModel: 'openai:gpt-5', defaultModel: 'anthropic:claude-opus-4-6' }))).toEqual({
            model: 'openai:gpt-5',
            source: 'thread',
        });
    });

    it('falls back to the default model, resolving an unprefixed id', async () => {
        expect(await pickAutomatedTurnModel(inputs({ defaultModel: 'claude-opus-4-6' }))).toEqual({
            model: 'anthropic:claude-opus-4-6',
            source: 'default',
        });
    });

    it('skips a thread/default model whose provider is gone', async () => {
        const pick = await pickAutomatedTurnModel(inputs({ threadModel: 'deleted:x', defaultModel: 'openai:gpt-5' }));
        expect(pick).toEqual({ model: 'openai:gpt-5', source: 'default' });
    });

    it('uses the most recent other thread whose model still exists (team channel with no model, no default)', async () => {
        let read = 0;
        const pick = await pickAutomatedTurnModel(
            inputs({
                recentThreadModels: () => {
                    read++;
                    return [null, 'gone:model', 'openai:dall-e-3', 'claude-opus-4-6', 'openai:gpt-5'];
                },
            })
        );
        expect(pick).toEqual({ model: 'anthropic:claude-opus-4-6', source: 'recent-thread' });
        expect(read).toBe(1);
    });

    it('does not read recent threads when the thread model is usable', async () => {
        let read = 0;
        await pickAutomatedTurnModel(
            inputs({
                threadModel: 'openai:gpt-5',
                recentThreadModels: () => {
                    read++;
                    return [];
                },
            })
        );
        expect(read).toBe(0);
    });

    it('takes the first enabled text model when nothing else is set', async () => {
        const pick = await pickAutomatedTurnModel(inputs({ enabledModels: async () => ['openai:dall-e-3', 'anthropic:claude-opus-4-6'] }));
        expect(pick).toEqual({ model: 'anthropic:claude-opus-4-6', source: 'first-enabled' });
    });

    it('respects isAllowed (project boundary) on every tier', async () => {
        const pick = await pickAutomatedTurnModel(
            inputs({ threadModel: 'openai:gpt-5', recentThreadModels: () => ['openai:gpt-5'], isAllowed: m => m.startsWith('anthropic:') })
        );
        expect(pick).toEqual({ model: 'anthropic:claude-opus-4-6', source: 'first-enabled' });
    });

    it('keeps an unverifiable thread model as a last resort instead of reporting no model', async () => {
        const pick = await pickAutomatedTurnModel(inputs({ threadModel: 'exotic:model', enabledModels: () => [] }));
        expect(pick).toEqual({ model: 'exotic:model', source: 'unverified' });
    });

    it('keeps the thread model, then the default, when only the list lacks it', async () => {
        const mightStillAnswer = (m: string) => m === 'openai:late';
        const both = { threadModel: 'openai:late', defaultModel: 'openai:gpt-5', mightStillAnswer };
        expect(await pickAutomatedTurnModel(inputs(both))).toEqual({ model: 'openai:late', source: 'thread-unlisted' });
        expect(await pickAutomatedTurnModel(inputs({ ...both, threadModel: 'openai:off' }))).toEqual({ model: 'openai:gpt-5', source: 'default' });
        expect(await pickAutomatedTurnModel(inputs({ ...both, threadModel: 'openai:off', defaultModel: 'openai:late' }))).toEqual({
            model: 'openai:late',
            source: 'default-unlisted',
        });
        expect(await pickAutomatedTurnModel(inputs({ ...both, isAllowed: m => m !== 'openai:late' }))).toEqual({ model: 'openai:gpt-5', source: 'default' });
    });

    it('tells a model switched off from one the provider did not list', () => {
        const provider = { enabled: true, availableModels: ['a', { id: 'b' }] };
        expect(modelMightStillAnswer(provider, 'late')).toBe(true);
        expect(modelMightStillAnswer({ enabled: true }, 'late')).toBe(true);
        expect(modelMightStillAnswer(provider, 'a')).toBe(false);
        expect(modelMightStillAnswer(provider, 'b')).toBe(false);
        expect(modelMightStillAnswer({ ...provider, enabled: false }, 'late')).toBe(false);
        expect(modelMightStillAnswer(undefined, 'late')).toBe(false);
    });

    it('returns null when this computer has no model at all', async () => {
        expect(await pickAutomatedTurnModel(inputs({ enabledModels: () => [] }))).toBeNull();
        expect(await pickAutomatedTurnModel(inputs({ enabledModels: () => ['openai:dall-e-3'] }))).toBeNull();
    });
});

describe('noTeamModelNotice', () => {
    it('names the computer and where to fix it', () => {
        const text = noTeamModelNotice("yetone's Mac mini");
        expect(text).toContain("“yetone's Mac mini”");
        expect(text).toContain('Settings → Providers');
        expect(text).toContain('default model');
    });

    it('has a fallback name', () => {
        expect(noTeamModelNotice('  ')).toContain('the organizer’s computer');
    });
});
