// The OneBot plugin in the docs works as it is printed: it is taken from the
// page and talks to a small OneBot 11 server.
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

import { afterEach, describe, expect, it, vi } from 'vitest';
import { WebSocketServer, type WebSocket as Peer } from 'ws';

const page = join(__dirname, '../../website/docs-src/plugins/api-reference.md');
const undo: Array<() => unknown> = [];
afterEach(async () => {
    for (const f of undo.splice(0).reverse()) await f();
});

describe('the OneBot plugin in the docs', () => {
    it('hands messages over and sends answers', async () => {
        const part = (await readFile(page, 'utf8')).split('### Usage: QQ through OneBot')[1];
        const manifest = JSON.parse(/```json\n([\s\S]*?)```/.exec(part)![1]);
        expect(manifest.permissions).toEqual(['channels:register']);
        const dir = await mkdtemp(join(tmpdir(), 'alma-onebot-'));
        undo.push(() => rm(dir, { recursive: true, force: true }));
        await writeFile(join(dir, 'main.mjs'), /```javascript\n([\s\S]*?)```/.exec(part)![1]);

        const server = new WebSocketServer({ port: 0, host: '127.0.0.1' });
        undo.push(() => new Promise(done => server.close(done)));
        const got: any[] = [];
        let fail = false;
        const urls: string[] = [];
        const connected = new Promise<{ peer: Peer; url: string }>(done =>
            server.on('connection', (peer, req) => {
                urls.push(req.url ?? '');
                peer.on('message', raw => {
                    const m = JSON.parse(String(raw));
                    got.push(m);
                    const data = { get_record: { file: '/there/a.mp3', base64: 'bXAz' }, get_file: { file: join(dir, 'main.mjs') } }[m.action as string];
                    peer.send(JSON.stringify({ status: fail ? 'failed' : 'ok', retcode: fail ? 1400 : 0, wording: fail ? 'not in the group' : '', data, echo: m.echo }));
                });
                done({ peer, url: req.url ?? '' });
            })
        );
        await new Promise(done => server.on('listening', done));

        const receive = vi.fn(async () => 'queued');
        let definition: any;
        let token = 's';
        let changed = () => {};
        const { activate } = await import(/* @vite-ignore */ pathToFileURL(join(dir, 'main.mjs')).href);
        const plugin = await activate({
            channels: { register: (d: any) => ((definition = d), { receive, dispose() {} }) },
            settings: {
                get: (key: string) => ({ url: `ws://127.0.0.1:${(server.address() as any).port}`, token })[key],
                onDidChange: (listener: () => void) => ((changed = listener), { dispose() {} }),
            },
            logger: { warn: vi.fn() },
        });
        undo.push(() => plugin.dispose());
        const { peer, url } = await connected;
        expect(url).toBe('/?access_token=s');

        const from = { post_type: 'message', self_id: 10001, user_id: 7, sender: { nickname: 'ann', card: 'Ann' } };
        peer.send(JSON.stringify({ post_type: 'meta_event', meta_event_type: 'heartbeat', self_id: 10001 }));
        peer.send(
            JSON.stringify({
                ...from,
                message_type: 'group',
                message_id: 5,
                group_id: 42,
                message: [
                    { type: 'at', data: { qq: '10001' } },
                    { type: 'text', data: { text: ' hello' } },
                ],
            })
        );
        peer.send(JSON.stringify({ ...from, message_type: 'private', message_id: 6, message: [{ type: 'text', data: { text: 'hi' } }] }));
        await vi.waitFor(() => expect(receive).toHaveBeenCalledTimes(2), { timeout: 10_000 });
        expect(receive.mock.calls).toEqual([
            [{ id: 5, account: 10001, chatId: 42, chatName: undefined, kind: 'group', sender: { id: 7, name: 'Ann' }, text: 'hello', attachments: [], mentioned: true }],
            [{ id: 6, account: 10001, chatId: 7, chatName: undefined, kind: 'private', sender: { id: 7, name: 'Ann' }, text: 'hi', attachments: [], mentioned: false }],
        ]);

        await definition.send({ account: '10001', chatId: '42', kind: 'group', text: 'Hello Ann', replyTo: '5' });
        await definition.send({ account: '10001', chatId: '7', kind: 'private', text: 'Hi', replyTo: '6' });
        expect(got.map(m => [m.action, m.params])).toEqual([
            [
                'send_msg',
                {
                    message_type: 'group',
                    group_id: '42',
                    message: [
                        { type: 'reply', data: { id: '5' } },
                        { type: 'text', data: { text: 'Hello Ann' } },
                    ],
                },
            ],
            ['send_msg', { message_type: 'private', user_id: '7', message: [{ type: 'text', data: { text: 'Hi' } }] }],
        ]);

        // Files, both ways: what lies elsewhere is fetched when Alma reads it.
        peer.send(
            JSON.stringify({
                ...from,
                message_type: 'private',
                message_id: 7,
                message: [
                    { type: 'image', data: { file: 'a.png', url: 'https://example.com/a', file_size: '12' } },
                    { type: 'record', data: { file: 'v.amr' } },
                    { type: 'file', data: { file: 'plan.pdf', file_id: 'f1' } },
                    { type: 'face', data: { id: '1' } },
                ],
            })
        );
        await vi.waitFor(() => expect(receive).toHaveBeenCalledTimes(3), { timeout: 10_000 });
        const [{ text, attachments }] = receive.mock.calls[2] as any[];
        expect(text).toBe('');
        expect(attachments).toEqual([
            { kind: 'image', name: 'a.png', size: 12, url: 'https://example.com/a' },
            { kind: 'voice', read: expect.any(Function) },
            { kind: 'file', name: 'plan.pdf', size: undefined, read: expect.any(Function) },
        ]);
        expect(await attachments[1].read()).toBe('bXAz');
        expect(String(await attachments[2].read())).toContain('export async function activate');
        expect(got.slice(2).map(m => [m.action, m.params])).toEqual([
            ['get_record', { file: 'v.amr', out_format: 'mp3' }],
            ['get_file', { file_id: 'f1' }],
        ]);
        got.length = 0;
        const file = (kind: string, name: string) => ({ kind, name, read: async () => new Uint8Array([1, 2]) });
        await definition.send({ chatId: '7', kind: 'private', text: 'Here', attachments: [file('image', 'a.png')] });
        await definition.send({ chatId: '7', kind: 'private', text: 'And', attachments: [file('voice', 'v.mp3')] });
        await definition.send({ chatId: '7', kind: 'private', text: '', attachments: [file('file', 'a.pdf')] });
        expect(got.map(m => m.params.message)).toEqual([
            [
                { type: 'text', data: { text: 'Here' } },
                { type: 'image', data: { file: 'base64://AQI=', name: 'a.png' } },
            ],
            [{ type: 'text', data: { text: 'And' } }],
            [{ type: 'record', data: { file: 'base64://AQI=', name: 'v.mp3' } }],
            [{ type: 'file', data: { file: 'base64://AQI=', name: 'a.pdf' } }],
        ]);
        fail = true;
        await expect(definition.send({ chatId: '42', kind: 'group', text: 'x' })).rejects.toThrow('not in the group');

        token = 'new';
        changed();
        await vi.waitFor(() => expect(urls).toEqual(['/?access_token=s', '/?access_token=new']), 15_000);
    }, 30_000);
});
