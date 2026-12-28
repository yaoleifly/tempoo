import fs from 'fs';
import http from 'http';
import os from 'os';
import path from 'path';
import zlib from 'zlib';
import express from 'express';
import type { AddressInfo } from 'net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { WEB_PACKED, webFileHeaders, webWasmHandler } from './web-wasm';

const wasm = Buffer.from(Array.from({ length: 50_000 }, (_, i) => i % 251));
let dir = '';
let server: http.Server;
let base = '';

function get(p: string, encoding?: string): Promise<{ status: number; headers: http.IncomingHttpHeaders; body: Buffer }> {
    return new Promise((resolve, reject) => {
        http.get(base + p, { headers: encoding ? { 'Accept-Encoding': encoding } : {} }, res => {
            const parts: Buffer[] = [];
            res.on('data', c => parts.push(c));
            res.on('end', () => resolve({ status: res.statusCode ?? 0, headers: res.headers, body: Buffer.concat(parts) }));
        }).on('error', reject);
    });
}

beforeAll(async () => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), 'web-wasm-'));
    fs.writeFileSync(path.join(dir, 'alma.abc.wasm.gz'), zlib.gzipSync(wasm));
    fs.writeFileSync(path.join(dir, 'both.wasm.gz'), zlib.gzipSync(wasm));
    fs.writeFileSync(path.join(dir, 'both.wasm'), wasm);
    fs.writeFileSync(path.join(dir, 'mono.0123456789ab.ttf.gz'), zlib.gzipSync(wasm));
    fs.writeFileSync(path.join(dir, 'twemoji.0123456789ab.bin'), wasm);
    fs.writeFileSync(path.join(dir, 'index.html'), '<!doctype html>');
    const app = express();
    app.get(WEB_PACKED, webWasmHandler(dir));
    app.use(express.static(dir, { maxAge: '7d', setHeaders: webFileHeaders }));
    server = app.listen(0, '127.0.0.1');
    await new Promise(r => server.once('listening', r));
    base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});

afterAll(() => {
    server.close();
    fs.rmSync(dir, { recursive: true, force: true });
});

describe('webWasmHandler', () => {
    it('sends the gzipped copy as is to a browser that takes gzip', async () => {
        const r = await get('/alma.abc.wasm', 'gzip, deflate, br');
        expect(r.status).toBe(200);
        expect(r.headers['content-encoding']).toBe('gzip');
        expect(r.headers['content-type']).toBe('application/wasm');
        expect(zlib.gunzipSync(r.body).equals(wasm)).toBe(true);
    });

    it('unzips it for one that takes no gzip, with no plain copy shipped', async () => {
        const r = await get('/alma.abc.wasm', 'identity');
        expect(r.status).toBe(200);
        expect(r.headers['content-encoding']).toBeUndefined();
        expect(r.headers['content-type']).toBe('application/wasm');
        expect(r.body.equals(wasm)).toBe(true);
    });

    it('leaves a plain copy, where there is one, to the static files', async () => {
        const r = await get('/both.wasm', 'identity');
        expect(r.status).toBe(200);
        expect(r.body.equals(wasm)).toBe(true);
    });

    it('sends fonts the same way, as fonts', async () => {
        const r = await get('/mono.0123456789ab.ttf', 'gzip');
        expect(r.status).toBe(200);
        expect(r.headers['content-encoding']).toBe('gzip');
        expect(r.headers['content-type']).toBe('font/ttf');
        expect(r.headers['cache-control']).toContain('immutable');
        expect(zlib.gunzipSync(r.body).equals(wasm)).toBe(true);
    });

    it('has browsers keep the files named by their content, and ask for the page', async () => {
        const file = await get('/twemoji.0123456789ab.bin', 'gzip');
        expect(file.status).toBe(200);
        expect(file.headers['cache-control']).toContain('immutable');
        expect(file.body.equals(wasm)).toBe(true);
        expect((await get('/', 'gzip')).headers['cache-control']).toBe('no-cache');
        expect((await get('/both.wasm', 'identity')).headers['cache-control']).toBe('public, max-age=604800');
    });

    it('sends the gzipped copy as it is for ?packed', async () => {
        const r = await get('/alma.abc.wasm?packed', 'gzip');
        expect(r.status).toBe(200);
        expect(r.headers['content-type']).toBe('application/octet-stream');
        expect(r.headers['content-encoding']).toBeUndefined();
        expect(r.headers['cache-control']).toContain('immutable');
        expect(r.headers['content-length']).toBe(String(r.body.length));
        expect(zlib.gunzipSync(r.body).equals(wasm)).toBe(true);
    });

    it('falls through when there is nothing', async () => {
        expect((await get('/missing.wasm', 'gzip')).status).toBe(404);
    });
});
