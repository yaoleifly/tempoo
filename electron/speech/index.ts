/**
 * Cloud speech providers for speech input (whisper.provider) and read
 * aloud / voice replies (tts.provider): Deepgram, Soniox, Qwen (DashScope),
 * Doubao (Volcengine) and Xiaomi MiMo both ways, AssemblyAI, Gladia and any
 * OpenAI-compatible /audio/transcriptions endpoint for speech input only,
 * Murf for read aloud only. Their keys live once in
 * settings.speechProviders, shared by both directions:
 *
 *   whisper.provider: 'local' (default, on-device Whisper) | an STT provider id
 *   tts.provider:     a TTS provider id, or anything else for the on-device voice
 *   speechProviders.<id>: { apiKey, appId? (doubao), region? ('cn' | 'intl', dashscope;
 *                           'cn' | 'sgp' | 'ams', a MiMo Token Plan key's cluster;
 *                           'us' | 'eu', assemblyai), baseUrl? (openai-compatible),
 *                           sttModel?, ttsModel?, ttsVoice?, ttsResource? (doubao),
 *                           ttsInstructions? (a speaking style, for the models
 *                           that take one), ttsAutoInstructions? (derive it
 *                           from what is read, style.ts) }
 *
 * A provider is used only when picked and its key is set (OpenAI Compatible:
 * its base URL; the key is optional there); otherwise every
 * caller keeps the path it had (transcribeCloud / synthesizeCloudWav answer
 * null).
 */

import { dominantSpeechLang } from '../tts/sherpa/text-clean';
import { assemblyaiTranscribe } from './assemblyai';
import { dashscopeSynthesize, dashscopeTranscribe, dashscopeTtsTakesInstructions, DASHSCOPE_TTS_MAX_CHARS, DASHSCOPE_TTS_MODEL } from './dashscope';
import { deepgramSynthesize, deepgramTranscribe, DEEPGRAM_TTS_MAX_CHARS } from './deepgram';
import { doubaoSynthesize, doubaoTranscribe, DOUBAO_TTS_MAX_CHARS } from './doubao';
import { mimoSynthesize, mimoTranscribe, MIMO_TTS_MAX_CHARS } from './mimo';
import { gladiaTranscribe } from './gladia';
import { OPENAI_COMPATIBLE_TTS_MAX_CHARS, openaiCompatibleSynthesize, openaiCompatibleTranscribe } from './openai-compatible';
import { murfSynthesize, MURF_TTS_MAX_CHARS } from './murf';
import { deriveSpeechStyle, type SpeechStyleSmallText } from './style';
import type { DashscopeSocketOpener } from './dashscope-ws';
import type { DoubaoSocketOpener } from './doubao-stream';
import { sonioxSynthesize, sonioxTranscribe, SONIOX_TTS_MAX_CHARS } from './soniox';
import { primaryLanguage, type FetchFn, type SttResult } from './types';
import { concatWavs, pcm16ToWav } from './wav';

export type { SttResult } from './types';

export const SPEECH_PROVIDER_IDS = ['deepgram', 'soniox', 'dashscope', 'doubao', 'mimo', 'assemblyai', 'gladia', 'openai-compatible', 'murf'] as const;
export type SpeechProviderId = (typeof SPEECH_PROVIDER_IDS)[number];

/** The providers that transcribe (speech input). */
export const STT_PROVIDER_IDS = ['deepgram', 'soniox', 'dashscope', 'doubao', 'mimo', 'assemblyai', 'gladia', 'openai-compatible'] as const satisfies readonly SpeechProviderId[];
export type SttProviderId = (typeof STT_PROVIDER_IDS)[number];
/** The providers that speak (read aloud). */
export const TTS_PROVIDER_IDS = ['deepgram', 'soniox', 'dashscope', 'doubao', 'mimo', 'murf', 'openai-compatible'] as const satisfies readonly SpeechProviderId[];
export type TtsProviderId = (typeof TTS_PROVIDER_IDS)[number];

export function isSpeechProviderId(v: unknown): v is SpeechProviderId {
    return typeof v === 'string' && (SPEECH_PROVIDER_IDS as readonly string[]).includes(v);
}

export function isSttProviderId(v: unknown): v is SttProviderId {
    return typeof v === 'string' && (STT_PROVIDER_IDS as readonly string[]).includes(v);
}

export function isTtsProviderId(v: unknown): v is TtsProviderId {
    return typeof v === 'string' && (TTS_PROVIDER_IDS as readonly string[]).includes(v);
}

export interface SpeechProviderSettings {
    apiKey?: string;
    /** openai-compatible: the API root its /audio/transcriptions is under. */
    baseUrl?: string;
    appId?: string;
    region?: string;
    sttModel?: string;
    ttsModel?: string;
    ttsVoice?: string;
    ttsResource?: string;
    ttsInstructions?: string;
    ttsAutoInstructions?: boolean;
    /** openai-compatible: the read-aloud service's own API root and key, when it is not the speech-input one. */
    ttsBaseUrl?: string;
    ttsApiKey?: string;
}

export interface ResolvedProvider<Id extends SpeechProviderId = SpeechProviderId> {
    id: Id;
    config: SpeechProviderSettings & { apiKey: string };
}

type SettingsLike = {
    whisper?: { provider?: unknown; language?: unknown };
    tts?: { provider?: unknown };
    speechProviders?: Record<string, SpeechProviderSettings | undefined>;
} | null;

/**
 * The provider's settings when it can be used: its key set, or, for
 * OpenAI Compatible, its base URL (a self-hosted endpoint may take no key).
 */
function resolve<Id extends SpeechProviderId>(settings: SettingsLike, provider: Id): ResolvedProvider<Id> | null {
    const raw = settings?.speechProviders?.[provider];
    const apiKey = typeof raw?.apiKey === 'string' ? raw.apiKey.trim() : '';
    const str = (v: unknown) => (typeof v === 'string' && v.trim() !== '' ? v.trim() : undefined);
    const baseUrl = provider === 'openai-compatible' ? str(raw?.baseUrl) : undefined;
    if (provider === 'openai-compatible' ? !baseUrl : !apiKey) return null;
    return {
        id: provider,
        config: {
            apiKey,
            ...(baseUrl ? { baseUrl } : {}),
            appId: str(raw?.appId),
            region: str(raw?.region),
            sttModel: str(raw?.sttModel),
            ttsModel: str(raw?.ttsModel),
            ttsVoice: str(raw?.ttsVoice),
            ttsResource: str(raw?.ttsResource),
            ttsInstructions: str(raw?.ttsInstructions),
            ttsAutoInstructions: raw?.ttsAutoInstructions === true ? true : undefined,
        },
    };
}

/** The speech-input provider picked and keyed, or null for on-device Whisper. */
export function sttProviderFrom(settings: SettingsLike): ResolvedProvider<SttProviderId> | null {
    const id = settings?.whisper?.provider;
    return isSttProviderId(id) ? resolve(settings, id) : null;
}

/**
 * The settings with OpenAI Compatible as the service that reads aloud: its
 * own, else the speech-input one. The speech-input key only ever goes to the
 * speech-input service.
 */
function openaiCompatibleSpeech(settings: SettingsLike): SettingsLike {
    const raw = settings?.speechProviders?.['openai-compatible'];
    const str = (v: unknown) => (typeof v === 'string' ? v.trim() : '');
    const base = str(raw?.ttsBaseUrl);
    const key = str(raw?.ttsApiKey);
    const own = { ...raw, baseUrl: base || raw?.baseUrl, apiKey: base ? key : key || raw?.apiKey };
    return { ...settings, speechProviders: { ...settings?.speechProviders, 'openai-compatible': own } };
}

/** The read-aloud provider picked and keyed, or null for the on-device voice. */
export function ttsProviderFrom(settings: SettingsLike): ResolvedProvider<TtsProviderId> | null {
    const id = settings?.tts?.provider;
    if (!isTtsProviderId(id)) return null;
    return resolve(id === 'openai-compatible' ? openaiCompatibleSpeech(settings) : settings, id);
}

export interface SpeechDeps {
    settings?: () => SettingsLike | Promise<SettingsLike>;
    fetch?: FetchFn;
    /** The status poll gap of Soniox, AssemblyAI, Gladia and DashScope file transcription (tests). */
    pollMs?: number;
    /** Doubao's streaming WebSocket (tests). */
    doubaoOpen?: DoubaoSocketOpener;
    /** DashScope's WebSockets (tests). */
    dashscopeOpen?: DashscopeSocketOpener;
    /** The small model a speaking style is derived with (tests; else the registered one). */
    styleText?: SpeechStyleSmallText;
}

async function loadSettings(): Promise<SettingsLike> {
    const { databaseService } = await import('../database-sqlite');
    const row = databaseService.getSettings();
    if (!row) return null;
    try {
        return JSON.parse(row.settingsData) as SettingsLike;
    } catch {
        return null;
    }
}

async function appFetch(): Promise<FetchFn> {
    const { networkFetch } = await import('../network');
    return networkFetch as FetchFn;
}

/** The settings, or null when they cannot be read (no database here: nothing is picked). */
async function settingsOf(deps: SpeechDeps): Promise<SettingsLike> {
    try {
        return await (deps.settings ?? loadSettings)();
    } catch {
        return null;
    }
}

async function fetchOf(deps: SpeechDeps): Promise<FetchFn> {
    return deps.fetch ?? (await appFetch());
}

export interface TranscribeOptions {
    mimeType: string;
    fileName: string;
    /** A language code; undefined uses whisper.language ('auto' = detect). */
    language?: string | null;
}

/**
 * Transcribe with the speech-input provider. null when none is picked and
 * keyed (the caller goes on as before); a provider failure throws.
 */
export async function transcribeCloud(audio: Buffer, opts: TranscribeOptions, deps: SpeechDeps = {}): Promise<SttResult | null> {
    const settings = await settingsOf(deps);
    const p = sttProviderFrom(settings);
    if (!p) return null;
    const fetch = await fetchOf(deps);
    let language = opts.language === undefined ? settings?.whisper?.language : opts.language;
    if (typeof language !== 'string' || language === '' || language === 'auto') language = undefined;
    const req = { audio, mimeType: opts.mimeType, fileName: opts.fileName, language: primaryLanguage(language) ?? undefined };
    const cfg = p.config;
    let out: SttResult;
    switch (p.id) {
        case 'deepgram':
            out = await deepgramTranscribe(cfg, req, fetch);
            break;
        case 'soniox':
            out = await sonioxTranscribe(cfg, req, fetch, { pollMs: deps.pollMs });
            break;
        case 'dashscope':
            out = await dashscopeTranscribe(cfg, req, fetch, { open: deps.dashscopeOpen, pollMs: deps.pollMs });
            break;
        case 'doubao':
            out = await doubaoTranscribe(cfg, req, fetch, { open: deps.doubaoOpen });
            break;
        case 'mimo':
            out = await mimoTranscribe(cfg, req, fetch);
            break;
        case 'assemblyai':
            out = await assemblyaiTranscribe(cfg, req, fetch, { pollMs: deps.pollMs });
            break;
        case 'gladia':
            out = await gladiaTranscribe(cfg, req, fetch, { pollMs: deps.pollMs });
            break;
        case 'openai-compatible':
            out = await openaiCompatibleTranscribe(cfg, req, fetch);
            break;
    }
    return { text: out.text, language: primaryLanguage(out.language) };
}

export type SpeechTestResult = { ok: true; text?: string } | { ok: false; error: string };

/** A recording to test recognition with: what the provider hears instead of silence. */
export type SpeechTestSample = { audio: Buffer; mimeType?: string; language?: string | null };

/**
 * Settings' Test connection for speech input: half a second of silence
 * through the provider, with the keys as typed (config) or as saved. A
 * silent answer is a pass; anything the provider refuses comes back as its
 * error. A Doubao refusal names the service its key must have opened,
 * which differs from the streaming one the phones use (Discord: Kong).
 */
/**
 * testSpeechInput sends half a second of silence through the provider with
 * the keys as typed, or, given a sample, the sample, answering what was
 * heard (Settings → Voice's Test recognition).
 */
export async function testSpeechInput(provider: unknown, config: SpeechProviderSettings | undefined, deps: SpeechDeps = {}, sample?: SpeechTestSample): Promise<SpeechTestResult> {
    const saved = await settingsOf(deps);
    const id = isSttProviderId(provider) ? provider : isSpeechProviderId(provider) ? null : saved?.whisper?.provider;
    if (!isSttProviderId(id)) return { ok: false, error: 'No speech provider is picked' };
    const settings: SettingsLike = {
        ...saved,
        whisper: { ...saved?.whisper, provider: id },
        speechProviders: config ? { ...saved?.speechProviders, [id]: config } : saved?.speechProviders,
    };
    if (!sttProviderFrom(settings)) return { ok: false, error: id === 'openai-compatible' ? 'No Base URL' : 'No API key' };
    try {
        if (sample) {
            const out = await transcribeCloud(sample.audio, { mimeType: sample.mimeType ?? 'audio/wav', fileName: 'test.wav', language: sample.language ?? null }, { ...deps, settings: () => settings });
            return { ok: true, text: out?.text ?? '' };
        }
        await transcribeCloud(pcm16ToWav(Buffer.alloc(16000), 16000), { mimeType: 'audio/wav', fileName: 'test.wav', language: null }, { ...deps, settings: () => settings });
        return { ok: true };
    } catch (e) {
        let error = e instanceof Error ? e.message : String(e);
        if (id === 'doubao') error += ' (Doubao speech input uses Volcengine 录音文件识别极速版 (volc.bigasr.auc_turbo), or else 大模型流式语音识别 (volc.seedasr.sauc.duration or volc.bigasr.sauc.duration): open one of them for this key in the console)';
        return { ok: false, error };
    }
}

/** The audio type of a voice file by its extension (chat voice notes are mostly ogg/opus). */
export function audioMimeType(fileName: string): string {
    const ext = fileName.toLowerCase().split('.').pop() ?? '';
    switch (ext) {
        case 'wav':
            return 'audio/wav';
        case 'mp3':
            return 'audio/mpeg';
        case 'm4a':
        case 'mp4':
        case 'aac':
            return 'audio/mp4';
        case 'webm':
            return 'audio/webm';
        case 'flac':
            return 'audio/flac';
        case 'amr':
            return 'audio/amr';
        default:
            return 'audio/ogg';
    }
}

/** transcribeCloud of a file on disk. */
export async function transcribeCloudFile(filePath: string, deps: SpeechDeps = {}): Promise<SttResult | null> {
    const fs = await import('fs');
    const path = await import('path');
    const name = path.basename(filePath);
    return transcribeCloud(await fs.promises.readFile(filePath), { mimeType: audioMimeType(name), fileName: name }, deps);
}

/** True when read aloud goes to a cloud provider. */
export async function cloudTtsReady(deps: SpeechDeps = {}): Promise<boolean> {
    return ttsProviderFrom(await settingsOf(deps)) !== null;
}

/** text cut at sentence ends (or anywhere, for a sentence too long) into pieces of at most max characters. */
export function splitForProvider(text: string, max: number): string[] {
    const chars = Array.from(text.trim());
    if (chars.length <= max) return chars.length ? [chars.join('')] : [];
    const out: string[] = [];
    let cur: string[] = [];
    let lastBreak = -1;
    for (const ch of chars) {
        cur.push(ch);
        if (/[.!?。！？；;\n]/.test(ch)) lastBreak = cur.length;
        if (cur.length >= max) {
            const cut = lastBreak > 0 ? lastBreak : cur.length;
            out.push(cur.slice(0, cut).join('').trim());
            cur = cur.slice(cut);
            lastBreak = -1;
        }
    }
    if (cur.join('').trim()) out.push(cur.join('').trim());
    return out.filter(s => s !== '');
}

const MAX_CHARS: Record<TtsProviderId, number> = {
    deepgram: DEEPGRAM_TTS_MAX_CHARS,
    soniox: SONIOX_TTS_MAX_CHARS,
    dashscope: DASHSCOPE_TTS_MAX_CHARS,
    doubao: DOUBAO_TTS_MAX_CHARS,
    mimo: MIMO_TTS_MAX_CHARS,
    murf: MURF_TTS_MAX_CHARS,
    'openai-compatible': OPENAI_COMPATIBLE_TTS_MAX_CHARS,
};

/** Whether the provider's read-aloud model takes a style instruction. */
export function ttsTakesInstructions(p: ResolvedProvider): boolean {
    if (p.id === 'mimo') return true;
    if (p.id === 'dashscope') return dashscopeTtsTakesInstructions(p.config.ttsModel || DASHSCOPE_TTS_MODEL);
    return false;
}

export interface SynthesizeOptions {
    /** What the text is part of (the whole message), for a derived speaking style. */
    context?: string;
}

/**
 * The style instruction to read with: derived from the context when the
 * provider is set to (and a small model answers), else the one configured.
 */
async function instructionsFor(p: ResolvedProvider<TtsProviderId>, text: string, opts: SynthesizeOptions, deps: SpeechDeps): Promise<string | undefined> {
    if (!ttsTakesInstructions(p)) return undefined;
    if (p.config.ttsAutoInstructions) {
        const derived = await deriveSpeechStyle(opts.context?.trim() || text, deps.styleText);
        if (derived) return derived;
    }
    return p.config.ttsInstructions;
}

/**
 * Speak text (already cleaned of markdown) with the read-aloud provider, as
 * one WAV. null when none is picked and keyed; a provider failure throws.
 */
export async function synthesizeCloudWav(text: string, deps: SpeechDeps = {}, opts: SynthesizeOptions = {}): Promise<Buffer | null> {
    const resolved = ttsProviderFrom(await settingsOf(deps));
    if (!resolved) return null;
    const fetch = await fetchOf(deps);
    const parts = splitForProvider(text, MAX_CHARS[resolved.id]);
    if (parts.length === 0) throw new Error('no speakable text');
    const p: ResolvedProvider<TtsProviderId> = { ...resolved, config: { ...resolved.config, ttsInstructions: await instructionsFor(resolved, text, opts, deps) } };
    const wavs: Buffer[] = [];
    for (const part of parts) {
        switch (p.id) {
            case 'deepgram':
                wavs.push(await deepgramSynthesize(p.config, part, fetch));
                break;
            case 'soniox':
                wavs.push(await sonioxSynthesize(p.config, part, dominantSpeechLang(part), fetch));
                break;
            case 'dashscope':
                wavs.push(await dashscopeSynthesize(p.config, part, fetch, { open: deps.dashscopeOpen }));
                break;
            case 'doubao':
                wavs.push(await doubaoSynthesize(p.config, part, fetch));
                break;
            case 'mimo':
                wavs.push(await mimoSynthesize(p.config, part, fetch));
                break;
            case 'murf':
                wavs.push(await murfSynthesize(p.config, part, fetch));
                break;
            case 'openai-compatible':
                wavs.push(await openaiCompatibleSynthesize(p.config, part, fetch));
                break;
        }
    }
    return concatWavs(wavs);
}
