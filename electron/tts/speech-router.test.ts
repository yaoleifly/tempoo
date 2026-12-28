import { describe, expect, it, vi } from 'vitest';
import { SpeechRouter, speechStatus, type MlxBackend } from './speech-router';
import type { MlxEngineId, SpeechEngineId } from './mlx/engines';

const clip = (rate: number, n = 100) => ({ sampleRate: rate, samples: new Float32Array(n).fill(0.1) });

function backend(over: Partial<MlxBackend> = {}): MlxBackend & { synthCalls: string[] } {
    const synthCalls: string[] = [];
    let running = false;
    return {
        synthCalls,
        installed: () => true,
        running: () => running,
        start: async () => {
            running = true;
        },
        synth: async text => {
            synthCalls.push(text);
            return clip(24000);
        },
        ...over,
    };
}

function setup(preferred: SpeechEngineId, backs: Partial<Record<MlxEngineId, MlxBackend>> = {}, opts: { now?: () => number; loadWaitMs?: number } = {}) {
    const sherpa = vi.fn(async () => clip(44100));
    const onFallback = vi.fn();
    const backends = {
        cosyvoice2: backend(),
        cosyvoice3: backend(),
        qwen3: backend(),
        ...backs,
    } as Record<MlxEngineId, MlxBackend>;
    const router = new SpeechRouter({ preferred: () => preferred, backends, sherpa, onFallback, cooldownMs: 1000, ...opts });
    return { router, sherpa, onFallback, backends };
}

describe('SpeechRouter engine choice', () => {
    it('reads with the chosen MLX engine when it is installed', async () => {
        const { router, sherpa } = setup('cosyvoice2');
        const r = await router.synth('你好。');
        expect(r.engine).toBe('cosyvoice2');
        expect(r.sampleRate).toBe(24000);
        expect(sherpa).not.toHaveBeenCalled();
    });

    it('switches engine with the setting', async () => {
        const v3 = backend();
        const { router } = setup('cosyvoice3', { cosyvoice3: v3 });
        expect((await router.synth('一。')).engine).toBe('cosyvoice3');
        expect(v3.synthCalls).toEqual(['一。']);
    });

    it('reads with sherpa when the setting says so', async () => {
        const { router, sherpa } = setup('sherpa');
        expect((await router.synth('hi')).engine).toBe('sherpa');
        expect(sherpa).toHaveBeenCalledWith('hi');
        expect(router.activeMlxEngine()).toBeNull();
    });

    it('reads with sherpa while the chosen engine is not installed', async () => {
        const { router, sherpa, onFallback } = setup('cosyvoice2', { cosyvoice2: backend({ installed: () => false }) });
        expect((await router.synth('你好。')).engine).toBe('sherpa');
        expect(sherpa).toHaveBeenCalledOnce();
        expect(onFallback).not.toHaveBeenCalled();
    });
});

describe('SpeechRouter fallback', () => {
    it('falls back to sherpa when the engine fails to load, and skips it during the cooldown', async () => {
        let t = 0;
        const start = vi.fn(async () => {
            throw new Error('ModuleNotFoundError: mlx');
        });
        const { router, sherpa, onFallback } = setup('cosyvoice2', { cosyvoice2: backend({ start }) }, { now: () => t });
        expect((await router.synth('一。')).engine).toBe('sherpa');
        expect(onFallback).toHaveBeenCalledOnce();
        expect(onFallback).toHaveBeenCalledWith('cosyvoice2', expect.stringContaining('mlx'));
        expect((await router.synth('二。')).engine).toBe('sherpa');
        expect(start).toHaveBeenCalledOnce();
        expect(sherpa).toHaveBeenCalledTimes(2);
        t = 5000; // cooldown over: try again
        await router.synth('三。');
        expect(start).toHaveBeenCalledTimes(2);
    });

    it('falls back to sherpa when a sentence fails', async () => {
        const synth = vi.fn(async () => {
            throw new Error('speech synthesis timed out');
        });
        const { router, sherpa } = setup('cosyvoice2', { cosyvoice2: backend({ synth }) });
        const r = await router.synth('你好。');
        expect(r.engine).toBe('sherpa');
        expect(r.sampleRate).toBe(44100);
        expect(sherpa).toHaveBeenCalledWith('你好。');
        expect(router.activeMlxEngine()).toBeNull();
    });

    it('treats empty audio as a failure', async () => {
        const { router } = setup('cosyvoice2', { cosyvoice2: backend({ synth: async () => clip(24000, 0) }) });
        expect((await router.synth('你好。')).engine).toBe('sherpa');
    });

    it('reads a sentence with sherpa while the engine is still loading, without a cooldown', async () => {
        let finishLoad!: () => void;
        let running = false;
        const v2 = backend({
            running: () => running,
            start: () =>
                new Promise<void>(resolve => {
                    finishLoad = () => {
                        running = true;
                        resolve();
                    };
                }),
        });
        const { router, onFallback } = setup('cosyvoice2', { cosyvoice2: v2 }, { loadWaitMs: 10 });
        expect((await router.synth('一。')).engine).toBe('sherpa');
        expect(onFallback).toHaveBeenCalledWith('cosyvoice2', expect.stringContaining('loading'));
        expect(router.activeMlxEngine()).toBe('cosyvoice2');
        finishLoad();
        expect((await router.synth('二。')).engine).toBe('cosyvoice2');
    });

    it('shares one load between prewarm and the first sentence', async () => {
        const start = vi.fn(async () => {});
        const { router } = setup('cosyvoice2', { cosyvoice2: backend({ start, running: () => false }) });
        router.prewarm();
        await router.synth('一。');
        expect(start).toHaveBeenCalledOnce();
    });

    it('reports prewarm load failure once even when synth joins the same load', async () => {
        let rejectLoad!: (err: Error) => void;
        const start = vi.fn(
            () =>
                new Promise<void>((_resolve, reject) => {
                    rejectLoad = reject;
                })
        );
        const { router, onFallback } = setup('cosyvoice2', { cosyvoice2: backend({ start, running: () => false }) });
        router.prewarm();
        const pending = router.synth('一。');
        rejectLoad(new Error('mlx failed'));
        expect((await pending).engine).toBe('sherpa');
        expect(onFallback).toHaveBeenCalledOnce();
        expect(onFallback).toHaveBeenCalledWith('cosyvoice2', 'mlx failed');
    });

    it('reset clears a cooldown', async () => {
        const { router } = setup('cosyvoice2', {
            cosyvoice2: backend({
                synth: async () => {
                    throw new Error('boom');
                },
            }),
        });
        await router.synth('一。');
        expect(router.activeMlxEngine()).toBeNull();
        router.reset('cosyvoice2');
        expect(router.activeMlxEngine()).toBe('cosyvoice2');
    });
});

describe('speechStatus (GET /api/tts/speech/model-status)', () => {
    it('is available with both voices while an MLX engine reads, even where sherpa cannot run', () => {
        // The native app on Apple Silicon: no sherpa-onnx-node in the bundle, CosyVoice installed.
        expect(speechStatus({ sherpaAvailable: false, sherpaModels: { zh: true, en: false }, activeEngine: 'cosyvoice2' })).toEqual({
            zh: true,
            en: true,
            available: true,
            engine: 'cosyvoice2',
        });
    });

    it('reports sherpa models and availability when no MLX engine is active', () => {
        expect(speechStatus({ sherpaAvailable: true, sherpaModels: { zh: false, en: true }, activeEngine: null })).toEqual({
            zh: false,
            en: true,
            available: true,
            engine: 'sherpa',
        });
    });

    it('is unavailable when neither an MLX engine nor sherpa can read', () => {
        expect(speechStatus({ sherpaAvailable: false, sherpaModels: { zh: true, en: false }, activeEngine: null })).toMatchObject({
            available: false,
            engine: 'sherpa',
        });
    });

    it('follows the router: an engine in its failure cooldown no longer counts', async () => {
        const { router } = setup('cosyvoice2', { cosyvoice2: backend({ start: async () => Promise.reject(new Error('boom')) }) });
        expect(speechStatus({ sherpaAvailable: false, sherpaModels: { zh: false, en: false }, activeEngine: router.activeMlxEngine() }).available).toBe(true);
        await router.synth('hi');
        expect(speechStatus({ sherpaAvailable: false, sherpaModels: { zh: false, en: false }, activeEngine: router.activeMlxEngine() }).available).toBe(false);
    });
});
