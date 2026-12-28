import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'fs';
import { get } from 'http';
import { tmpdir } from 'os';
import { dirname, join } from 'path';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { PreviewServerManager } from './previewServerManager';

// The Go server's cases (previewserver_test.go: TestPreviewStaysInItsFolder,
// TestPreviewWhoMayRead): both must answer them alike.
describe('the built-in preview server', () => {
    const base = mkdtempSync(join(tmpdir(), 'alma-preview-'));
    const root = join(base, 'site');
    const out = join(base, 'private');
    const manager = new PreviewServerManager();
    const ports: Record<string, number> = {};

    const write = (p: string, s: string) => {
        mkdirSync(dirname(p), { recursive: true });
        writeFileSync(p, s);
    };
    const link = (to: string, at: string) => {
        mkdirSync(dirname(at), { recursive: true });
        symlinkSync(to, at);
    };
    const ask = (entry: string, path: string, headers: Record<string, string> = {}) =>
        new Promise<{ code?: number; body: string; cors?: string }>((done, fail) => {
            get({ host: '127.0.0.1', port: ports[entry], path, headers }, res => {
                let body = '';
                res.on('data', d => (body += d));
                res.on('end', () => done({ code: res.statusCode, body, cors: res.headers['access-control-allow-origin'] }));
            }).on('error', fail);
        });

    beforeAll(async () => {
        write(join(root, 'index.html'), 'home');
        write(join(root, 'store/lib/a.js'), 'lib');
        write(join(out, 'key.txt'), 'secret');
        write(join(out, 'index.html'), 'secret page');
        link(join(out, 'key.txt'), join(root, 'file.txt'));
        link(out, join(root, 'dir'));
        link('../../private/key.txt', join(root, 'sub/rel.txt'));
        link(join(out, 'index.html'), join(root, 'out.html'));
        link(join(root, 'store/lib'), join(root, 'node_modules/lib'));
        link('store/lib/a.js', join(root, 'a.js'));
        link(join(root, 'nowhere'), join(root, 'dangling.js'));
        for (const entry of ['', 'out.html']) {
            const info = await manager.startServer(`w${entry}`, root, entry || undefined, { staticOnly: true });
            ports[entry] = info.port;
        }
    });
    afterAll(async () => {
        await manager.stopAll();
        rmSync(base, { recursive: true, force: true });
    });

    it.each([
        ['', '/file.txt', 403, 'Forbidden'],
        ['', '/dir/key.txt', 403, 'Forbidden'],
        ['', '/dir/nothing.txt', 403, 'Forbidden'],
        ['', '/dir', 403, 'Forbidden'],
        ['', '/sub/rel.txt', 403, 'Forbidden'],
        ['out.html', '/', 403, 'Forbidden'],
        ['out.html', '/some/route', 403, 'Forbidden'],
        ['', '/a.js', 200, 'lib'],
        ['', '/node_modules/lib/a.js', 200, 'lib'],
    ])('entry %j, %s: %d', async (entry, path, code, body) => {
        expect(await ask(entry, path)).toMatchObject({ code, body });
    });

    it.each(['/', '/some/route', '/dangling.js', '/store'])('answers %s with the page', async path => {
        const res = await ask('', path);
        expect(res.code).toBe(200);
        expect(res.body).toContain('home');
    });

    it.each([
        ['localhost:3000', undefined, 200, undefined],
        ['127.0.0.1:3000', 'http://localhost:5173', 200, 'http://localhost:5173'],
        ['localhost:3000', 'http://127.0.0.1:8080', 200, 'http://127.0.0.1:8080'],
        ['localhost:3000', 'https://evil.example', 200, undefined],
        ['localhost:3000', 'null', 200, undefined],
        ['evil.example:3000', undefined, 403, undefined],
    ])('%s from %s: %d', async (host, origin, code, cors) => {
        const res = await ask('', '/a.js', origin ? { host, origin } : { host });
        expect([res.code, res.cors]).toEqual([code, cors]);
    });
});
