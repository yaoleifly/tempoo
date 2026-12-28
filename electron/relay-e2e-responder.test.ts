import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { E2ESession } from '../shared/lib/relayE2E/session';

vi.mock('./handoffApprovalEndpoint', () => ({ handleHandoffApprovalRequest: () => undefined }));
vi.mock('./handoffQuestionEndpoint', () => ({ handleHandoffQuestionRequest: () => undefined }));
vi.mock('./tool-approval', () => ({ subscribeToolApprovals: () => () => {}, goToolApprovalBase: () => null }));
vi.mock('./user-question', () => ({ subscribeUserQuestions: () => () => {}, goUserQuestionBase: () => null }));

const { RelayE2EResponder, RESPONSE_WINDOW_BYTES } = await import('./relay-e2e-responder');

const BODY_BYTES = 1024 * 1024;
const PAGE = Buffer.from(JSON.stringify({ items: Array.from({ length: 400 }, (_, i) => ({ id: `m${i}`, text: 'tool output line '.repeat(20) })) }));
let server: http.Server;
let lastEtagRequest: http.IncomingHttpHeaders = {};
let port = 0;

beforeAll(async () => {
    server = http.createServer((req, res) => {
        if (req.url === '/etag') {
            // Express's freshness rule (the `fresh` package): a matching
            // If-None-Match is a 304 unless the request says no-cache.
            lastEtagRequest = { ...req.headers };
            const noCache = /(?:^|,)\s*no-cache\s*(?:,|$)/.test(String(req.headers['cache-control'] ?? ''));
            if (req.headers['if-none-match'] === 'W/"v1"' && !noCache) {
                res.writeHead(304, { etag: 'W/"v1"' });
                res.end();
            } else {
                res.writeHead(200, { 'content-type': 'application/json', etag: 'W/"v1"' });
                res.end('{"thread":true}');
            }
        } else if (req.url === '/page') {
            res.writeHead(200, { 'content-type': 'application/json; charset=utf-8', 'content-length': String(PAGE.byteLength) });
            res.end(PAGE);
        } else if (req.url === '/big') {
            res.writeHead(200, { 'content-type': 'application/octet-stream' });
            res.end(Buffer.alloc(BODY_BYTES, 7));
        } else {
            res.writeHead(200, { 'content-type': 'application/json' });
            res.end('{"ok":true}');
        }
    });
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    port = (server.address() as AddressInfo).port;
});

afterAll(() => new Promise<void>(resolve => server.close(() => resolve())));

const code = 'C'.repeat(43);
const until = async (check: () => boolean, ms = 3000) => {
    const end = Date.now() + ms;
    while (!check()) {
        if (Date.now() > end) throw new Error('timed out');
        await new Promise(resolve => setTimeout(resolve, 10));
    }
};
/** A chunk goes out while less than the window is unacknowledged, so one may overshoot it. */
const CHUNK = 32 * 1024;
const settle = () => new Promise(resolve => setTimeout(resolve, 150));

/** A phone (initiator session) wired straight to a responder. */
async function connect(phoneOffersWindow: boolean) {
    const frames: Record<string, unknown>[] = [];
    let ready = false;
    let toPhone: (data: Uint8Array | string) => void = () => {};
    const responder = new RelayE2EResponder({ code, localPort: port, send: data => toPhone(data) });
    const phone = new E2ESession({
        role: 'initiator',
        code,
        send: data => responder.onMessage(data),
        streamedBodies: true,
        responseWindow: phoneOffersWindow,
        onReady: () => {
            ready = true;
        },
        onFrame: frame => frames.push(frame),
        onError: message => {
            throw new Error(message);
        },
    });
    toPhone = data => void phone.onMessage(data);
    await phone.start();
    await until(() => ready);
    const received = (id: string) => frames.filter(f => f.t === 'hchunk' && f.id === id).reduce((n, f) => n + (f.b as Uint8Array).byteLength, 0);
    const ended = (id: string) => frames.some(f => f.t === 'hend' && f.id === id);
    const head = (id: string) => frames.some(f => f.t === 'hres' && f.id === id);
    return { phone, responder, frames, received, ended, head };
}

describe('RelayE2EResponder response window', () => {
    it('keeps at most the window of body unacknowledged, so a later answer is not stuck behind a whole body', async () => {
        const { phone, responder, received, ended, head } = await connect(true);
        expect(phone.usesResponseWindow()).toBe(true);
        await phone.sendFrame({ t: 'hreq', id: 'h1', method: 'GET', path: '/big', headers: {} });
        await until(() => received('h1') >= RESPONSE_WINDOW_BYTES);
        await settle();
        expect(received('h1')).toBeLessThan(RESPONSE_WINDOW_BYTES + CHUNK);
        expect(ended('h1')).toBe(false);

        // Another request's head and body still get through while h1 waits.
        await phone.sendFrame({ t: 'hreq', id: 'h2', method: 'GET', path: '/small', headers: {} });
        await until(() => head('h2'));

        // Acknowledging what arrived lets the rest come, window by window.
        let acked = 0;
        while (!ended('h1')) {
            const have = received('h1');
            if (have > acked) {
                await phone.sendFrame({ t: 'hrack', n: have - acked });
                acked = have;
            }
            await new Promise(resolve => setTimeout(resolve, 10));
        }
        expect(received('h1')).toBe(BODY_BYTES);
        responder.destroy();
    });

    it('stops a cancelled body that is waiting for room', async () => {
        const { phone, responder, received, ended, frames } = await connect(true);
        await phone.sendFrame({ t: 'hreq', id: 'h1', method: 'GET', path: '/big', headers: {} });
        await until(() => received('h1') >= RESPONSE_WINDOW_BYTES);
        await settle();
        const before = received('h1');
        await phone.sendFrame({ t: 'hcancel', id: 'h1' });
        await settle();
        await phone.sendFrame({ t: 'hrack', n: before });
        await settle();
        expect(received('h1')).toBe(before);
        expect(ended('h1')).toBe(false);
        // The window it held is free again for the next request.
        await phone.sendFrame({ t: 'hreq', id: 'h2', method: 'GET', path: '/small', headers: {} });
        await until(() => ended('h2'));
        expect(frames.some(f => f.t === 'herr')).toBe(false);
        responder.destroy();
    });

    it('sends the whole body at once to a phone that does not acknowledge', async () => {
        const { phone, responder, received, ended } = await connect(false);
        expect(phone.usesResponseWindow()).toBe(false);
        await phone.sendFrame({ t: 'hreq', id: 'h1', method: 'GET', path: '/big', headers: {} });
        await until(() => ended('h1'));
        expect(received('h1')).toBe(BODY_BYTES);
        responder.destroy();
    });
});

describe('RelayE2EResponder conditional requests', () => {
    it('lets a revalidation reach the server as sent, so an unchanged body comes back as 304', async () => {
        const { phone, responder, frames, ended } = await connect(true);
        await phone.sendFrame({ t: 'hreq', id: 'h1', method: 'GET', path: '/etag', headers: { 'if-none-match': 'W/"v1"' } });
        await until(() => ended('h1'));
        expect(frames.find(f => f.t === 'hres' && f.id === 'h1')?.status).toBe(304);
        expect(String(lastEtagRequest['cache-control'] ?? '')).not.toMatch(/no-cache/);
        // A caller's own Cache-Control is passed on untouched.
        await phone.sendFrame({ t: 'hreq', id: 'h2', method: 'GET', path: '/etag', headers: { 'if-none-match': 'W/"v1"', 'cache-control': 'no-cache' } });
        await until(() => ended('h2'));
        expect(frames.find(f => f.t === 'hres' && f.id === 'h2')?.status).toBe(200);
        responder.destroy();
    });
});


describe('RelayE2EResponder paths', () => {
    it('stays on the local server: a path that does not begin with a slash is refused', async () => {
        let asked = 0;
        const other = http.createServer((_req, res) => (asked++, res.end()));
        await new Promise<void>(resolve => other.listen(0, '127.0.0.1', resolve));
        const away = `@127.0.0.1:${(other.address() as AddressInfo).port}/x`;
        const { phone, responder, frames } = await connect(false);
        await phone.sendFrame({ t: 'hreq', id: 'h', method: 'GET', path: away, headers: {} });
        await phone.sendFrame({ t: 'wopen', id: 'w', path: away });
        await until(() => frames.length >= 2);
        expect(frames.find(f => f.id === 'h')).toMatchObject({ t: 'herr', message: 'Bad path' });
        expect(frames.find(f => f.id === 'w')).toMatchObject({ t: 'werr', message: 'Bad path' });
        expect(asked).toBe(0);
        responder.destroy();
        other.close();
    });
});

describe('RelayE2EResponder gzip', () => {
    const body = (frames: Record<string, unknown>[], id: string) =>
        Buffer.concat(frames.filter(f => f.t === 'hchunk' && f.id === id).map(f => Buffer.from(f.b as Uint8Array)));
    const head = (frames: Record<string, unknown>[], id: string) =>
        frames.find(f => f.t === 'hres' && f.id === id)?.headers as Record<string, string>;

    it('packs a JSON answer for a phone that asks, and only then', async () => {
        const { gunzipSync } = await import('node:zlib');
        const { phone, responder, frames, ended } = await connect(false);
        await phone.sendFrame({ t: 'hreq', id: 'g1', method: 'GET', path: '/page', headers: { 'x-alma-gzip': '1' } });
        await phone.sendFrame({ t: 'hreq', id: 'g2', method: 'GET', path: '/page', headers: {} });
        await until(() => ended('g1') && ended('g2'));
        expect(head(frames, 'g1')['content-encoding']).toBe('gzip');
        expect(Number(head(frames, 'g1')['content-length'])).toBe(body(frames, 'g1').byteLength);
        expect(body(frames, 'g1').byteLength).toBeLessThan(PAGE.byteLength / 4);
        expect(gunzipSync(body(frames, 'g1')).equals(PAGE)).toBe(true);
        expect(head(frames, 'g2')['content-encoding']).toBeUndefined();
        expect(body(frames, 'g2').equals(PAGE)).toBe(true);
        responder.destroy();
    });

    it('leaves small, unsized and binary answers as they are', async () => {
        const { gzipsAnswer } = await import('./relay-e2e-responder');
        const json = { 'content-type': 'application/json', 'content-length': '100000' };
        expect(gzipsAnswer(true, json)).toBe(true);
        expect(gzipsAnswer(false, json)).toBe(false);
        expect(gzipsAnswer(true, { ...json, 'content-length': '200' })).toBe(false);
        expect(gzipsAnswer(true, { 'content-type': 'application/json' })).toBe(false);
        expect(gzipsAnswer(true, { ...json, 'content-encoding': 'br' })).toBe(false);
        expect(gzipsAnswer(true, { ...json, 'content-type': 'text/event-stream' })).toBe(false);
        expect(gzipsAnswer(true, { ...json, 'content-type': 'image/png' })).toBe(false);
    });
});
