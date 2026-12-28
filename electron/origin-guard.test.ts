import { readFileSync } from 'fs';
import { createServer, type Server } from 'http';
import type { AddressInfo } from 'net';
import { join } from 'path';
import express from 'express';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { WebSocket, WebSocketServer } from 'ws';
import { ORIGIN_REFUSED, checkOrigin, checkRequest, originGuard, parseAllowedOrigins } from './origin-guard';

interface Case {
    name: string;
    method?: string;
    path?: string;
    host?: string;
    allowed?: string;
    headers?: Record<string, string | string[]>;
    ok: boolean;
    cors?: string;
}

// The Go server's table (originguard_test.go): both must answer it alike.
const cases: Case[] = JSON.parse(readFileSync(join(__dirname, '../server-go/internal/originguard/testdata/cases.json'), 'utf8'));

describe('origin guard', () => {
    it.each(cases.map(c => [c.name, c] as const))('%s', (_, c) => {
        const headers: Record<string, string> = { host: c.host ?? '127.0.0.1:23001' };
        let origins: string[] = [];
        for (const [k, v] of Object.entries(c.headers ?? {})) {
            if (k === 'Origin') origins = [v].flat();
            else headers[k.toLowerCase()] = String(v);
        }
        const req = { method: c.method ?? 'GET', path: c.path ?? '/api/threads', headers, origins };
        const got = checkOrigin(req, parseAllowedOrigins(c.allowed));
        expect({ ok: got.ok, cors: got.cors }).toEqual({ ok: c.ok, cors: c.cors });
    });
});

describe('on a server', () => {
    let server: Server;
    let base = '';
    let ran = 0;

    beforeAll(async () => {
        const app = express();
        app.use(originGuard);
        app.post('/api/terminal/exec', (_req, res) => void res.json({ ran: ++ran }));
        app.get('/api/file', (_req, res) => void res.type('html').send('<script>1</script>'));
        app.get(['/page', '/api/mobile-relay/oauth-callback'], (_req, res) => void res.type('html').send('<p>hi</p>'));
        server = createServer(app);
        const wss = new WebSocketServer({ server, verifyClient: ({ req }, done) => done(checkRequest(req).ok, 403, ORIGIN_REFUSED) });
        wss.on('connection', ws => ws.send('hello'));
        await new Promise<void>(r => server.listen(0, '127.0.0.1', r));
        base = `127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => void server.close());

    const post = (headers: Record<string, string>) => fetch(`http://${base}/api/terminal/exec`, { method: 'POST', headers });
    const dial = (origin?: string) =>
        new Promise<string>(resolve => {
            const ws = new WebSocket(`ws://${base}/ws/threads`, { origin });
            ws.on('message', m => (resolve(String(m)), ws.close()));
            ws.on('unexpected-response', (_req, res) => resolve(String(res.statusCode)));
            ws.on('error', () => {});
        });

    it('runs nothing for another page, and runs for a program', async () => {
        const evil = await post({ origin: 'https://evil.example', 'content-type': 'text/plain' });
        expect([evil.status, ran]).toEqual([403, 0]);
        expect(evil.headers.get('access-control-allow-origin')).toBeNull();
        const own = await post({});
        expect([own.status, ran]).toEqual([200, 1]);
        expect(own.headers.get('access-control-allow-origin')).toBeNull();
    });

    it('refuses another page its socket', async () => {
        expect(await dial('https://evil.example')).toBe('403');
        expect(await dial()).toBe('hello');
        expect(await dial(`http://${base}`)).toBe('hello');
    });

    it("marks the API's answers as data, and no page", async () => {
        const seal = async (path: string) => {
            const { headers } = await fetch(`http://${base}${path}`);
            return [headers.get('x-content-type-options'), headers.get('content-security-policy')];
        };
        expect(await seal('/api/file')).toEqual(['nosniff', "default-src 'none'; style-src 'unsafe-inline'; sandbox"]);
        expect(await seal('/page')).toEqual([null, null]);
        expect(await seal('/api/mobile-relay/oauth-callback')).toEqual([null, null]);
    });

    it('answers OPTIONS as cors() did', async () => {
        const res = await fetch(`http://${base}/api/terminal/exec`, { method: 'OPTIONS' });
        expect([res.status, res.headers.get('access-control-allow-methods')]).toEqual([204, 'GET,HEAD,PUT,PATCH,POST,DELETE']);
    });
});
