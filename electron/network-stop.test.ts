// @vitest-environment node
import { getEventListeners } from 'node:events';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { setFlagsFromString } from 'node:v8';
import { runInNewContext } from 'node:vm';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { networkFetch } from './network';

/** A model that starts its answer and then keeps writing for as long as somebody listens. */
describe('a caller that stops in the middle of an answer', () => {
    let server: http.Server;
    let url: string;
    let gone: Promise<void>;
    let hold = true;

    beforeEach(async () => {
        hold = true;
        let left = () => {};
        gone = new Promise(resolve => (left = resolve));
        server = http.createServer((_req, res) => {
            res.writeHead(200, { 'content-type': 'text/event-stream' });
            res.write('data: one\n\n');
            if (!hold) res.end();
            res.on('close', () => left());
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        url = `http://127.0.0.1:${(server.address() as AddressInfo).port}/v1/chat/completions`;
    });

    afterEach(() => {
        server.closeAllConnections();
        server.close();
    });

    it('ends the request, with nobody reading on', async () => {
        const stop = new AbortController();
        const response = await networkFetch(url, { method: 'POST', body: '{}', signal: stop.signal });
        const reader = response.body!.getReader();
        await reader.read();
        stop.abort();
        await gone;
        await expect(reader.read()).rejects.toMatchObject({ name: 'AbortError' });
    });

    it('ends one whose answer is no success, too', async () => {
        server.removeAllListeners('request');
        let left = () => {};
        gone = new Promise(resolve => (left = resolve));
        server.on('request', (_req, res) => {
            res.writeHead(400);
            res.write('half a rea');
            res.on('close', () => left());
        });
        const stop = new AbortController();
        const response = await networkFetch(url, { signal: stop.signal });
        expect(response.status).toBe(400);
        stop.abort();
        await gone;
    });

    it('lets go of the caller once the answer is read', async () => {
        hold = false;
        setFlagsFromString('--expose-gc');
        const gc = runInNewContext('gc') as () => void;
        const stop = new AbortController();
        const ask = async () => {
            const response = await networkFetch(url, { signal: stop.signal });
            expect(await response.text()).toBe('data: one\n\n');
        };
        for (let i = 0; i < 20; i++) await ask();
        await expect
            .poll(
                () => {
                    gc();
                    return getEventListeners(stop.signal, 'abort').length;
                },
                { timeout: 10_000 }
            )
            .toBeLessThan(3);
    });
});
