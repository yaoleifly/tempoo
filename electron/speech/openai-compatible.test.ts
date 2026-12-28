import { describe, expect, it } from 'vitest';
import { sttProviderFrom, synthesizeCloudWav, testSpeechInput, transcribeCloud } from './index';
import { openaiCompatibleEndpoint, openaiCompatibleTranscribe } from './openai-compatible';
import { bodyJson, jsonReply, mockFetch, wavFixture } from './testutil';
import { parseWav } from './wav';

// X: @Oxidane1 — speech input through any OpenAI-compatible
// /audio/transcriptions endpoint, cloud or self-hosted, with or without a key.

const audio = Buffer.from('RIFF-voice');
const req = { audio, mimeType: 'audio/wav', fileName: 'speech.wav' };

describe('openai-compatible', () => {
    it('posts the recording and model as multipart to <baseUrl>/audio/transcriptions, keyless', async () => {
        const f = mockFetch([jsonReply({ text: ' 你好，世界 ' })]);
        const out = await openaiCompatibleTranscribe({ baseUrl: 'http://localhost:8000/v1/', sttModel: 'large-v3' }, req, f);
        expect(out).toEqual({ text: '你好，世界', language: null });
        const [c] = f.calls;
        expect(c.method).toBe('POST');
        expect(c.url).toBe('http://localhost:8000/v1/audio/transcriptions');
        expect(c.headers.authorization).toBeUndefined();
        const form = c.body as FormData;
        expect(form.get('model')).toBe('large-v3');
        expect(form.has('language')).toBe(false);
        const file = form.get('file') as File;
        expect(file.name).toBe('speech.wav');
        expect(file.type).toBe('audio/wav');
        expect(Buffer.from(await file.arrayBuffer()).equals(audio)).toBe(true);
    });

    it('sends the key as a bearer token, the language when known, and whisper-1 by default', async () => {
        const f = mockFetch([jsonReply({ text: 'hello', language: 'en' })]);
        const out = await openaiCompatibleTranscribe({ baseUrl: 'https://api.example.com/v1', apiKey: 'sk-x' }, { ...req, language: 'en' }, f);
        expect(out).toEqual({ text: 'hello', language: 'en' });
        const [c] = f.calls;
        expect(c.headers.authorization).toBe('Bearer sk-x');
        const form = c.body as FormData;
        expect(form.get('model')).toBe('whisper-1');
        expect(form.get('language')).toBe('en');
    });

    it('reads a plain-text answer, and a verbose_json language only when it is a code', async () => {
        const f = mockFetch([
            new Response(' plain words \n', { headers: { 'Content-Type': 'text/plain' } }),
            jsonReply({ text: 'bonjour', language: 'french' }),
            jsonReply({ text: '你好', language: 'zh-CN' }),
        ]);
        expect(await openaiCompatibleTranscribe({ baseUrl: 'http://h/v1' }, req, f)).toEqual({ text: 'plain words', language: null });
        expect(await openaiCompatibleTranscribe({ baseUrl: 'http://h/v1' }, { ...req, language: 'fr' }, f)).toEqual({ text: 'bonjour', language: 'fr' });
        expect(await openaiCompatibleTranscribe({ baseUrl: 'http://h/v1' }, req, f)).toEqual({ text: '你好', language: 'zh' });
    });

    it('takes a full endpoint as itself and refuses a base URL that is not http(s)', async () => {
        expect(openaiCompatibleEndpoint(' http://10.0.0.2:9000/v1/audio/transcriptions/ ')).toBe('http://10.0.0.2:9000/v1/audio/transcriptions');
        expect(openaiCompatibleEndpoint('https://x.dev')).toBe('https://x.dev/audio/transcriptions');
        expect(openaiCompatibleEndpoint('localhost:8000/v1')).toBeNull();
        expect(openaiCompatibleEndpoint('')).toBeNull();
        const f = mockFetch([]);
        await expect(openaiCompatibleTranscribe({ baseUrl: 'localhost:8000/v1' }, req, f)).rejects.toThrow('OpenAI Compatible: the Base URL must start with http:// or https://');
        expect(f.calls).toHaveLength(0);
    });

    it('throws the server’s own error message with the status', async () => {
        const f = mockFetch([
            jsonReply({ error: { message: 'Incorrect API key provided', type: 'invalid_request_error' } }, 401),
            new Response('Internal Server Error', { status: 500 }),
            jsonReply({ detail: 'Model large-v9 not found' }, 404),
        ]);
        const cfg = { baseUrl: 'http://h/v1' };
        await expect(openaiCompatibleTranscribe(cfg, req, f)).rejects.toThrow('OpenAI Compatible: HTTP 401 Incorrect API key provided');
        await expect(openaiCompatibleTranscribe(cfg, req, f)).rejects.toThrow('OpenAI Compatible: HTTP 500 Internal Server Error');
        await expect(openaiCompatibleTranscribe(cfg, req, f)).rejects.toThrow('OpenAI Compatible: HTTP 404 Model large-v9 not found');
    });

    it('is picked once its base URL is set, with no key needed', async () => {
        expect(sttProviderFrom({ whisper: { provider: 'openai-compatible' }, speechProviders: { 'openai-compatible': { apiKey: 'k' } } })).toBeNull();
        expect(sttProviderFrom({ whisper: { provider: 'openai-compatible' }, speechProviders: { 'openai-compatible': { baseUrl: '  ' } } })).toBeNull();
        expect(sttProviderFrom({ whisper: { provider: 'openai-compatible' }, speechProviders: { 'openai-compatible': { baseUrl: ' http://h/v1 ' } } })?.config).toMatchObject({
            apiKey: '',
            baseUrl: 'http://h/v1',
        });
        const settings = () => ({ whisper: { provider: 'openai-compatible', language: 'zh' }, speechProviders: { 'openai-compatible': { baseUrl: 'http://h/v1', sttModel: 'sense-voice' } } });
        const f = mockFetch([jsonReply({ text: '希望你以后能够做得比我还好' })]);
        expect(await transcribeCloud(audio, { mimeType: 'audio/wav', fileName: 'speech.wav' }, { settings, fetch: f })).toEqual({ text: '希望你以后能够做得比我还好', language: 'zh' });
        expect(f.calls[0].url).toBe('http://h/v1/audio/transcriptions');
        expect((f.calls[0].body as FormData).get('language')).toBe('zh');
    });

    it('tests recognition with the fields as typed', async () => {
        const f = mockFetch([jsonReply({ text: ' 测试 ' })]);
        const deps = { settings: () => ({ whisper: { provider: 'local' } }), fetch: f };
        expect(await testSpeechInput('openai-compatible', { baseUrl: 'http://h/v1' }, deps, { audio, language: 'zh' })).toEqual({ ok: true, text: '测试' });
        expect(f.calls[0].headers.authorization).toBeUndefined();
        expect(await testSpeechInput('openai-compatible', { apiKey: 'k' }, deps)).toEqual({ ok: false, error: 'No Base URL' });
    });
});

// Discord: fan — reading aloud through any OpenAI-compatible /audio/speech.
describe('openai-compatible reads aloud', () => {
    const wav = () => new Response(new Uint8Array(wavFixture(4)));
    const speak = (cfg: object, f: ReturnType<typeof mockFetch>) =>
        synthesizeCloudWav('你好', { settings: () => ({ tts: { provider: 'openai-compatible' }, speechProviders: { 'openai-compatible': cfg } }), fetch: f });

    it('asks its own service, else the speech-input one, whose key it never sends elsewhere', async () => {
        const cases: Array<[object, string, string | undefined, object]> = [
            [{ ttsBaseUrl: ' http://localhost:8880/v1/ ', ttsModel: 'kokoro', ttsVoice: 'zf_xiaoxiao' }, 'http://localhost:8880/v1/audio/speech', undefined, { model: 'kokoro', voice: 'zf_xiaoxiao' }],
            [{ ttsBaseUrl: 'https://tts.example.invalid/v1/audio/speech', ttsApiKey: ' tk ' }, 'https://tts.example.invalid/v1/audio/speech', 'Bearer tk', { model: 'tts-1', voice: 'alloy' }],
            [{ baseUrl: 'https://api.example.invalid/v1/audio/transcriptions', apiKey: 'sk' }, 'https://api.example.invalid/v1/audio/speech', 'Bearer sk', {}],
            [{ baseUrl: 'https://api.example.invalid/v1', apiKey: 'sk', ttsApiKey: 'tk' }, 'https://api.example.invalid/v1/audio/speech', 'Bearer tk', {}],
            [{ baseUrl: 'https://api.example.invalid/v1', apiKey: 'sk', ttsBaseUrl: 'http://localhost:8880/v1' }, 'http://localhost:8880/v1/audio/speech', undefined, {}],
        ];
        for (const [cfg, url, auth, body] of cases) {
            const f = mockFetch([wav()]);
            expect(parseWav((await speak(cfg, f))!).data.length).toBe(8);
            expect(f.calls[0].url).toBe(url);
            expect(f.calls[0].headers.authorization).toBe(auth);
            expect(bodyJson(f.calls[0])).toMatchObject({ input: '你好', response_format: 'wav', ...body });
        }
        expect(await speak({ ttsApiKey: 'tk' }, mockFetch([]))).toBeNull();
    });

    it('says what went wrong', async () => {
        const base = { ttsBaseUrl: 'http://localhost:8880/v1' };
        await expect(speak(base, mockFetch([jsonReply({ error: { message: 'Voice alloy not found' } }, 400)]))).rejects.toThrow('OpenAI Compatible: HTTP 400 Voice alloy not found');
        await expect(speak(base, mockFetch([new Response('ID3rest')]))).rejects.toThrow('OpenAI Compatible: asked for WAV audio, the service answered with MP3');
        await expect(speak(base, mockFetch([new Response('<html>')]))).rejects.toThrow('the service answered with something else');
        await expect(speak({ ttsBaseUrl: 'localhost:8880' }, mockFetch([]))).rejects.toThrow('the Base URL must start with http:// or https://');
    });
});
