import { readFileSync } from 'fs';
import { createServer, type RequestListener, type Server } from 'http';
import type { AddressInfo } from 'net';
import { join } from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('../network', () => ({ networkFetch: (url: string, init?: RequestInit) => fetch(url, init) }));

import { WEB_META, WEB_OWN, WEB_REDIRECT, isPublicPage, webRefusal, webToolFetch } from './webGuard';

// The Go server's table (webguard_test.go): both must answer it alike.
const cases: { name: string; from?: string; url: string; refuse: '' | 'own' | 'meta' | 'redirect' }[] = JSON.parse(
    readFileSync(join(__dirname, '../../server-go/internal/providers/testdata/web_guard.json'), 'utf8'),
);
const names: Record<string, string[]> = {
    'example.com': ['93.184.216.34'],
    'www.example.com': ['93.184.216.34'],
    'nas.test': ['192.168.1.20'],
    'loop.test': ['127.0.0.1'],
    'meta.test': ['169.254.169.254'],
    'fakeip.test': ['fdfe:dcba:9876::5', '198.18.0.5'],
};
const resolve = async (host: string) => names[host] ?? [];
const why = { '': null, own: WEB_OWN, meta: WEB_META, redirect: WEB_REDIRECT };

afterEach(() => vi.unstubAllEnvs());

describe('the web tools and local addresses', () => {
    beforeEach(() => {
        vi.stubEnv('ALMA_PORT', '23001');
        vi.stubEnv('ALMA_LISTEN_PORT', undefined);
        vi.stubEnv('ALMA_API_URL', undefined);
    });
    it.each(cases.map(c => [c.name, c] as const))('%s', async (_, c) => {
        const fromPublic = !!c.from && (await isPublicPage(new URL(c.from), resolve));
        expect(await webRefusal(new URL(c.url), fromPublic, resolve)).toBe(why[c.refuse]);
    });
});

describe('webToolFetch', () => {
    const servers: Server[] = [];
    const serve = async (handler: RequestListener) => {
        const s = createServer(handler);
        servers.push(s);
        await new Promise<void>(done => s.listen(0, '127.0.0.1', done));
        return `http://127.0.0.1:${(s.address() as AddressInfo).port}`;
    };
    afterEach(async () => {
        await Promise.all(servers.splice(0).map(s => new Promise(done => s.close(done))));
    });

    it('follows redirects between local pages, and stops at Alma', async () => {
        const api = await serve((_, res) => res.end('api key'));
        vi.stubEnv('ALMA_PORT', new URL(api).port);
        const seen: string[] = [];
        const dev: string = await serve((req, res) => {
            seen.push(`${req.url} ${req.headers.referer ?? ''}`);
            const to = { '/alma': `${api}/api/providers`, '/meta': 'http://169.254.169.254/', '/file': 'file:///etc/passwd', '/on': '/', '/loop': '/loop' }[req.url ?? ''];
            if (to) res.writeHead(302, { location: to });
            res.end('dev page');
        });
        const get = async (url: string) => (await webToolFetch(url, { headers: { Referer: 'http://a.test/' } })).text();
        expect(await get(`${dev}/on`)).toBe('dev page');
        expect(seen).toEqual(['/on http://a.test/', '/ http://a.test/']);
        await expect(get(`${dev}/alma`)).rejects.toThrow(WEB_OWN);
        await expect(get(`${dev}/meta`)).rejects.toThrow(WEB_META);
        await expect(get(`${dev}/file`)).rejects.toThrow('Unsupported redirect');
        await expect(get(`${dev}/loop`)).rejects.toThrow('Too many redirects');
        await expect(get(`${api}/api/providers`)).rejects.toThrow(WEB_OWN);
        await expect(get(`${api.replace('127.0.0.1', 'localhost')}/`)).rejects.toThrow(WEB_OWN);
        const manual = await webToolFetch(`${dev}/on`, { redirect: 'manual' });
        expect([manual.status, manual.headers.get('location')]).toEqual([302, '/']);
    });

    it('keeps cookies on the site they are for', async () => {
        const seen: (string | undefined)[] = [];
        const other = await serve((req, res) => {
            seen.push(req.headers.cookie, req.headers['user-agent']);
            res.end('other');
        });
        const first = await serve((req, res) => {
            seen.push(req.headers.cookie);
            res.writeHead(302, { location: req.url === '/' ? '/two' : other });
            res.end();
        });
        await webToolFetch(first, { headers: { Cookie: 'a=1', 'User-Agent': 'ua' } });
        expect(seen).toEqual(['a=1', 'a=1', undefined, 'ua']);
    });
});
