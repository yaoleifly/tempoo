/**
 * On-device speech synthesis runtime (ports `tts_sherpa.go` + `tts_runtime.go`).
 *
 *   - lazy model download (with progress events) on first synthesis
 *   - markdown-stripped text -> sentence chunks -> base64 WAV
 *
 * IMPORTANT: actual sherpa-onnx synthesis runs in a separate **bun** process
 * (see worker-client.ts / tts-worker.cjs), NOT in the Electron main process.
 * Electron's V8 build forbids the external ArrayBuffers sherpa returns
 * ("External buffers are not allowed"), and synthesis is CPU-heavy enough to
 * freeze the main thread. The main process only does cage-safe work here:
 * model download, text cleaning, and WAV encoding on copied sample buffers.
 */

import { EventEmitter } from 'events';
import { dominantSpeechLang, splitSpeechSentences, stripMarkdownForSpeech } from './text-clean';
import { applyEdgeFades, encodeWAV, normalizePeak } from './wav';
import {
    DownloadProgress,
    SpeechLang,
    defaultKokoroPaths,
    defaultMeloPaths,
    ensureKokoroAssets,
    ensureMeloAssets,
    fileExistsAndNonEmpty,
    kokoroModelPresent,
    meloModelPresent,
    removeModelForLang,
    ttsModelPresentForLang,
} from './models';
import { sherpaWorker } from './worker-client';
import { createSpeechRuntime, type SpeechRuntime } from '../mlx/runtime';
import { speechStatus, type SpeechStatus } from '../speech-router';
import type { SynthResult } from '../mlx/worker-client';
import { cloudTtsReady, synthesizeCloudWav } from '../../speech';
import { FailureCooldown } from './failure-cooldown';

/** Build the sherpa OfflineTts config for a language (sent to the worker). */
function configForLang(lang: SpeechLang): unknown {
    if (lang === 'en') {
        const paths = defaultKokoroPaths();
        return {
            model: {
                kokoro: {
                    model: paths.model,
                    voices: paths.voices,
                    tokens: paths.tokens,
                    dataDir: paths.dataDir,
                    lengthScale: 1.0,
                },
                numThreads: 2,
                provider: 'cpu',
            },
            maxNumSentences: 2,
        };
    }
    const paths = defaultMeloPaths();
    const fsts = [paths.phoneFst, paths.dateFst, paths.numberFst].filter(fileExistsAndNonEmpty);
    return {
        model: {
            vits: {
                model: paths.model,
                lexicon: paths.lexicon,
                tokens: paths.tokens,
                noiseScale: 0.667,
                noiseScaleW: 0.8,
                lengthScale: 1.0,
            },
            numThreads: 2,
            provider: 'cpu',
        },
        ruleFsts: fsts.join(','),
        maxNumSentences: 2,
    };
}

export interface TtsModelStatus {
    zh: boolean;
    en: boolean;
}

/** Returns true when on-device synthesis can run (bundled bun + worker + addon). */
export async function isSherpaAvailable(): Promise<boolean> {
    return sherpaWorker.available();
}

/**
 * Events emitted during model download / load. Consumed by the SSE route so
 * the renderer can show download-progress toasts.
 *   - 'download-progress' { lang, fileName, downloaded, total, bytesPerSec }
 *   - 'model-ready'       { lang }
 *   - 'model-error'       { lang, message }
 *   - 'model-cancelled'   { lang }
 */
export const ttsEvents = new EventEmitter();
ttsEvents.setMaxListeners(50);

const ready = new Set<SpeechLang>();
const loading = new Map<SpeechLang, Promise<void>>();
/**
 * A model download that failed isn't retried by Read Aloud itself for this
 * long: each try fetches 100+ MB again, and a mirror that 403s or a checksum
 * that no longer matches fails the same way every time. Asking for the model
 * (`ensureModel`) or deleting it tries again at once.
 */
const downloadFailures = new FailureCooldown<SpeechLang>(10 * 60_000);

function downloadProgress(lang: SpeechLang): DownloadProgress {
    return (fileName, downloaded, total, bytesPerSec) => {
        ttsEvents.emit('download-progress', { lang, fileName, downloaded, total, bytesPerSec });
    };
}

/** Ensure the model for `lang` is downloaded + extracted (serialized first load). */
async function ensureReadyForLang(lang: SpeechLang, signal?: AbortSignal, opts: { retryNow?: boolean } = {}): Promise<void> {
    // Disk is the source of truth — re-check every time so deleting the model
    // files on disk reliably triggers a fresh download (don't trust an
    // in-memory "ready" flag, which would skip the download after the files are
    // removed out from under us).
    if (ttsModelPresentForLang(lang)) {
        ready.add(lang);
        return;
    }
    ready.delete(lang);

    const inFlight = loading.get(lang);
    if (inFlight) {
        return inFlight;
    }
    if (opts.retryNow) downloadFailures.clear(lang);
    const cooling = downloadFailures.active(lang);
    if (cooling !== null) throw new Error(`${cooling} (not retrying the ${lang} voice model download for a few minutes)`);

    const task = (async () => {
        const progress = downloadProgress(lang);
        // The model is absent (checked above) — announce the download is starting
        // so the progress toast appears immediately, before the first byte.
        progress('', 0, 0, 0);
        if (lang === 'en') {
            await ensureKokoroAssets(defaultKokoroPaths(), progress, signal);
        } else {
            await ensureMeloAssets(defaultMeloPaths(), progress, signal);
        }
        ready.add(lang);
        console.log(`[tts] ${lang} model ready`);
        ttsEvents.emit('model-ready', { lang });
    })();

    loading.set(lang, task);
    try {
        await task;
        downloadFailures.clear(lang);
    } catch (err) {
        // A connection that never opened cost nothing: the next try may go through.
        const offline = err instanceof Error && /: fetch failed$/.test(err.message);
        if (!signal?.aborted && !offline) downloadFailures.fail(lang, err);
        throw err;
    } finally {
        loading.delete(lang);
    }
}

/** Sherpa (MeloTTS / Kokoro) on already-cleaned text: the always-available voice. */
async function sherpaSamples(clean: string): Promise<SynthResult> {
    const lang = dominantSpeechLang(clean) as SpeechLang;
    try {
        await ensureReadyForLang(lang);
    } catch (err) {
        ttsEvents.emit('model-error', { lang, message: err instanceof Error ? err.message : String(err) });
        throw err;
    }
    const { sampleRate, samples } = await sherpaWorker.synth(lang, configForLang(lang), clean);
    return { sampleRate, samples };
}

/**
 * The engine router: CosyVoice (or another MLX engine picked in settings) on
 * Apple Silicon when installed, sherpa otherwise and whenever it fails.
 */
let runtime: SpeechRuntime | null = null;
export function speechRuntime(): SpeechRuntime {
    if (!runtime) runtime = createSpeechRuntime(sherpaSamples, ttsEvents);
    return runtime;
}

/**
 * Clean + synthesize text, returning a 16-bit mono WAV buffer. context is
 * what the text is part of (the whole message read sentence by sentence),
 * for a cloud voice's speaking style derived from it.
 */
export async function synthesizeSpeechWav(text: string, context?: string, cloudFailed?: string): Promise<Buffer> {
    const clean = stripMarkdownForSpeech(text);
    if (clean === '') {
        throw new Error('no speakable text');
    }
    // A cloud voice picked in Settings → Read Aloud (electron/speech) reads
    // first; when it fails, the on-device voice takes over if there is one.
    try {
        // The Go server already asked the cloud voice (G196): its failure.
        if (cloudFailed !== undefined) throw new Error(cloudFailed);
        const wav = await synthesizeCloudWav(clean, {}, { context: context ? stripMarkdownForSpeech(context) : undefined });
        if (wav) return wav;
    } catch (err) {
        console.warn('[tts] cloud voice failed:', err instanceof Error ? err.message : err);
        if (!(await canSynthesizeOnDevice())) throw err;
    }
    const rt = speechRuntime();
    rt.autoInstall();
    const { sampleRate, samples } = rt.activeEngine() ? await rt.synthesize(clean) : await sherpaSamples(clean);
    if (!samples || samples.length === 0) {
        throw new Error('tts produced no audio');
    }
    const processed = applyEdgeFades(normalizePeak(samples, 0.95), sampleRate);
    return encodeWAV(processed, sampleRate);
}

/** Clean + synthesize text, returning a base64-encoded WAV (for the renderer/HTTP path). */
export async function synthesizeSpeech(text: string, context?: string, cloudFailed?: string): Promise<string> {
    return (await synthesizeSpeechWav(text, context, cloudFailed)).toString('base64');
}

/** True when a cloud voice is set up, or on-device speech can run with a voice model on disk. */
export async function canSynthesizeNow(): Promise<boolean> {
    if (await cloudTtsReady()) return true;
    return canSynthesizeOnDevice();
}

/** True when on-device speech can run and at least one voice model is on disk. */
async function canSynthesizeOnDevice(): Promise<boolean> {
    if (speechRuntime().activeEngine()) return true;
    return (await isSherpaAvailable()) && anyModelPresent();
}

/** Clean + split text into sentence-sized chunks for streaming synthesis. */
export function splitSpeechText(text: string): string[] {
    return splitSpeechSentences(text);
}

/** Background-download models for the languages present in `text`, but only if already on disk. */
export function prewarm(text: string): void {
    speechRuntime().autoInstall();
    speechRuntime().prewarm();
    const langs = new Set<SpeechLang>();
    for (const chunk of splitSpeechSentences(text)) {
        langs.add(dominantSpeechLang(chunk) as SpeechLang);
    }
    for (const lang of langs) {
        if (!ttsModelPresentForLang(lang)) {
            continue; // let the click trigger the download
        }
        ensureReadyForLang(lang).catch(err => {
            console.warn(`[tts] prewarm ${lang} failed:`, err instanceof Error ? err.message : err);
        });
    }
}

/**
 * Force the model for `lang` to be present, downloading it if needed. Used when
 * the user enables an auto-speak toggle so the first reply isn't blocked on a
 * silent multi-hundred-MB download. Emits a model-error event on failure.
 */
export async function ensureModel(lang: SpeechLang): Promise<void> {
    try {
        await ensureReadyForLang(lang, undefined, { retryNow: true });
    } catch (err) {
        ttsEvents.emit('model-error', { lang, message: err instanceof Error ? err.message : String(err) });
        throw err;
    }
}

/** Delete the on-disk model for a language so it can be re-downloaded. */
export function deleteModel(lang: SpeechLang): void {
    removeModelForLang(lang);
    ready.delete(lang);
    downloadFailures.clear(lang);
}

export function getModelStatus(): TtsModelStatus {
    return {
        zh: ttsModelPresentForLang('zh'),
        en: ttsModelPresentForLang('en'),
    };
}

/**
 * What Read Aloud can do right now: the voices usable per language and
 * whether on-device speech works at all — through the active MLX engine or
 * sherpa. Gating on sherpa alone reported "not available" on Macs where
 * CosyVoice was reading fine (the native bundle ships no sherpa-onnx-node).
 */
export async function getSpeechStatus(): Promise<SpeechStatus> {
    return speechStatus({
        sherpaAvailable: await isSherpaAvailable(),
        sherpaModels: getModelStatus(),
        activeEngine: speechRuntime().activeEngine(),
    });
}

/**
 * True when ensure-model should skip the sherpa download: an MLX engine
 * reads every language and sherpa can't run here, so the files would never
 * be used.
 */
export async function sherpaDownloadUseless(): Promise<boolean> {
    return speechRuntime().activeEngine() !== null && !(await isSherpaAvailable());
}

export function anyModelPresent(): boolean {
    return meloModelPresent(defaultMeloPaths()) || kokoroModelPresent(defaultKokoroPaths());
}
