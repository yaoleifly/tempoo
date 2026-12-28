import { describe, it, expect } from 'vitest';
import { pickCustomUserAgent, forceCustomUserAgent, withCustomUserAgent } from './customUserAgent';

describe('custom provider User-Agent authority (alma-releases#62)', () => {
    it('picks an explicitly configured User-Agent case-insensitively', () => {
        expect(pickCustomUserAgent({ 'User-Agent': 'MyClient/1.0' })).toBe('MyClient/1.0');
        expect(pickCustomUserAgent({ 'user-agent': 'MyClient/1.0' })).toBe('MyClient/1.0');
        expect(pickCustomUserAgent({ 'USER-AGENT': 'MyClient/1.0' })).toBe('MyClient/1.0');
        expect(pickCustomUserAgent({ Authorization: 'Bearer x' })).toBeUndefined();
        expect(pickCustomUserAgent(undefined)).toBeUndefined();
        expect(pickCustomUserAgent({ 'User-Agent': '   ' })).toBeUndefined();
    });

    it('REPLACES the SDK-suffixed User-Agent with the configured one', () => {
        // What the AI SDK produces via withUserAgentSuffix — the exact shape
        // upstream WAFs 403 on.
        const init: RequestInit = {
            headers: { 'user-agent': 'MyClient/1.0 ai-sdk/openai-compatible/3.0.11', authorization: 'Bearer k' },
        };
        const out = forceCustomUserAgent(init, 'MyClient/1.0');
        const headers = new Headers(out!.headers as HeadersInit);
        expect(headers.get('user-agent')).toBe('MyClient/1.0');
        expect(headers.get('user-agent')).not.toContain('ai-sdk');
        expect(headers.get('authorization')).toBe('Bearer k'); // other headers survive
    });

    it('is a no-op when the provider has no explicit User-Agent', () => {
        const init: RequestInit = { headers: { 'user-agent': 'ai-sdk/openai-compatible/3.0.11' } };
        expect(forceCustomUserAgent(init, undefined)).toBe(init);
        expect(forceCustomUserAgent(undefined, undefined)).toBeUndefined();
    });

    it('sets the header even when the init had none', () => {
        const out = forceCustomUserAgent({}, 'MyClient/2.0');
        expect(new Headers(out!.headers as HeadersInit).get('user-agent')).toBe('MyClient/2.0');
    });

    it('wraps a fetch so what is sent carries only the configured value, and leaves fetch alone without one', async () => {
        const sent: Headers[] = [];
        const next = (async (_input: unknown, init?: RequestInit) => {
            sent.push(new Headers(init?.headers as HeadersInit));
            return new Response('ok');
        }) as typeof fetch;
        const wrapped = withCustomUserAgent({ 'user-AGENT': 'my-client/1.2.3 (external, cli)' }, next);
        await wrapped('https://relay.example.com/v1/responses', {
            headers: { 'user-agent': 'my-client/1.2.3 (external, cli) ai-sdk/openai/3.0.11', authorization: 'Bearer k' },
        });
        expect(sent[0].get('user-agent')).toBe('my-client/1.2.3 (external, cli)');
        expect(sent[0].get('authorization')).toBe('Bearer k');
        expect(withCustomUserAgent({ 'X-A': '1' }, next)).toBe(next);
        expect(withCustomUserAgent(undefined, next)).toBe(next);
    });
});
