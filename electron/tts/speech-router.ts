/**
 * Picks the engine that reads a sentence, and falls back so Read Aloud never
 * goes silent because a model failed.
 *
 *   preferred MLX engine (CosyVoice by default on Apple Silicon)
 *     → not installed / failed / still loading too long → sherpa (MeloTTS/Kokoro)
 *
 * An engine that failed is skipped for a cooldown, so a broken install costs
 * one failure, not a load timeout on every sentence. An engine that is merely
 * still loading is waited on for a short while, then this sentence goes to
 * sherpa while the load carries on in the background.
 */

import type { MlxEngineId, SpeechEngineId } from './mlx/engines';
import type { SynthResult } from './mlx/worker-client';

export interface MlxBackend {
    installed(): boolean;
    /** Loaded and answering (no load wait ahead). */
    running(): boolean;
    /** Start loading without synthesizing. */
    start(): Promise<void>;
    synth(text: string): Promise<SynthResult>;
}

export interface SpeechRouterDeps {
    preferred: () => SpeechEngineId;
    backends: Record<MlxEngineId, MlxBackend>;
    sherpa: (text: string) => Promise<SynthResult>;
    now?: () => number;
    /** How long a failed engine is skipped. */
    cooldownMs?: number;
    /** How long a sentence waits on an engine that is still loading. */
    loadWaitMs?: number;
    onFallback?: (engine: MlxEngineId, reason: string) => void;
}

export interface RoutedSynth extends SynthResult {
    engine: SpeechEngineId;
}

class LoadWaitExceeded extends Error {}
class LoadFailedError extends Error {}

export class SpeechRouter {
    private failedUntil = new Map<MlxEngineId, number>();
    private loading = new Map<MlxEngineId, Promise<void>>();

    constructor(private readonly deps: SpeechRouterDeps) {}

    private now(): number {
        return this.deps.now ? this.deps.now() : Date.now();
    }

    /** The MLX engine that would read now, or null for sherpa. */
    activeMlxEngine(): MlxEngineId | null {
        const id = this.deps.preferred();
        if (id === 'sherpa') return null;
        const backend = this.deps.backends[id];
        if (!backend || !backend.installed()) return null;
        if ((this.failedUntil.get(id) ?? 0) > this.now()) return null;
        return id;
    }

    /** Begin loading the active engine so the first sentence doesn't wait. */
    prewarm(): void {
        const id = this.activeMlxEngine();
        if (!id) return;
        this.load(id).catch(() => {});
    }

    async synth(text: string): Promise<RoutedSynth> {
        const id = this.activeMlxEngine();
        if (id) {
            try {
                const result = await this.synthOn(id, text);
                if (result.samples.length > 0) return { ...result, engine: id };
                throw new Error('engine produced no audio');
            } catch (err) {
                if (!(err instanceof LoadFailedError)) {
                    const reason = err instanceof Error ? err.message : String(err);
                    if (!(err instanceof LoadWaitExceeded)) {
                        this.failedUntil.set(id, this.now() + (this.deps.cooldownMs ?? 120_000));
                    }
                    this.deps.onFallback?.(id, reason);
                }
            }
        }
        return { ...(await this.deps.sherpa(text)), engine: 'sherpa' };
    }

    /** Clear a cooldown (after a reinstall or an engine switch). */
    reset(id?: MlxEngineId): void {
        if (id) this.failedUntil.delete(id);
        else this.failedUntil.clear();
    }

    private load(id: MlxEngineId): Promise<void> {
        const inFlight = this.loading.get(id);
        if (inFlight) return inFlight;
        const p = this.deps.backends[id].start();
        this.loading.set(id, p);
        const clear = () => {
            if (this.loading.get(id) === p) this.loading.delete(id);
        };
        p.then(clear, err => {
            clear();
            this.failedUntil.set(id, this.now() + (this.deps.cooldownMs ?? 120_000));
            this.deps.onFallback?.(id, err instanceof Error ? err.message : String(err));
        });
        return p;
    }

    private async synthOn(id: MlxEngineId, text: string): Promise<SynthResult> {
        const backend = this.deps.backends[id];
        if (!backend.running()) {
            const loaded = this.load(id);
            const waitMs = this.deps.loadWaitMs ?? 15_000;
            let timer: NodeJS.Timeout | undefined;
            const waited = await Promise.race([
                loaded.then(
                    () => true,
                    () => {
                        throw new LoadFailedError();
                    }
                ),
                new Promise<false>(resolve => {
                    timer = setTimeout(() => resolve(false), waitMs);
                }),
            ]).finally(() => clearTimeout(timer));
            if (!waited) throw new LoadWaitExceeded(`${id} is still loading`);
        }
        return backend.synth(text);
    }
}

export interface SpeechStatusInput {
    /** sherpa can run here (bun + worker script + sherpa-onnx-node all present). */
    sherpaAvailable: boolean;
    /** Which sherpa voice models (MeloTTS zh / Kokoro en) are on disk. */
    sherpaModels: { zh: boolean; en: boolean };
    /** The MLX engine that reads right now (SpeechRouter.activeMlxEngine()), or null. */
    activeEngine: MlxEngineId | null;
}

export interface SpeechStatus {
    zh: boolean;
    en: boolean;
    /** On-device speech can read: an MLX engine is active, or sherpa can run. */
    available: boolean;
    /** The engine that reads now. */
    engine: SpeechEngineId;
}

/**
 * GET /api/tts/speech/model-status. Every MLX engine (CosyVoice 2/3, Qwen3)
 * reads Chinese and English, so while one is active both voices are usable
 * whatever sherpa models are on disk — and speech is available even where
 * sherpa can't run (the native app's bundle has no sherpa-onnx-node).
 */
export function speechStatus({ sherpaAvailable, sherpaModels, activeEngine }: SpeechStatusInput): SpeechStatus {
    const mlx = activeEngine !== null;
    return {
        zh: mlx || sherpaModels.zh,
        en: mlx || sherpaModels.en,
        available: mlx || sherpaAvailable,
        engine: activeEngine ?? 'sherpa',
    };
}
