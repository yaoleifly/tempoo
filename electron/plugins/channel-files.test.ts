import { existsSync } from 'node:fs';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { describeFiles, dropFiles, fetchFiles } from './channel-files';
import { registerPluginChannel, sendToPluginChannel, setChannelBridge, type ChannelOutgoing, type PluginChannel } from './channels';

const message = { id: 7, chatId: 10001, kind: 'group' as const, sender: { id: 42 }, mentioned: true };
const bytes = (s: string) => new Uint8Array(Buffer.from(s));

let home = '';
const open: PluginChannel[] = [];
beforeEach(async () => {
    home = await mkdtemp(path.join(os.tmpdir(), 'channel-files-'));
});
afterEach(async () => {
    for (const c of open.splice(0)) c.dispose();
    setChannelBridge(null);
    await rm(home, { recursive: true, force: true });
});

function channel(answers: (message: any) => unknown, send: (m: ChannelOutgoing) => unknown = () => {}, id = 'qq') {
    const seen: any[] = [];
    setChannelBridge(async body => {
        if (body.op !== 'receive') return { ok: true };
        seen.push(body.message);
        return { result: await answers(body.message) };
    });
    const c = registerPluginChannel('qq', { id, name: 'QQ', accepts: ['image'], maxBytes: 9, send: async m => void (await send(m)) });
    open.push(c);
    return { c, seen };
}

describe('files of a plugin chat', () => {
    it('are loaded only when the message is taken', async () => {
        const read = vi.fn(async () => bytes('pic'));
        const { c, seen } = channel(() => 'waiting');
        expect(await c.receive({ ...message, attachments: [{ kind: 'image', name: 'a.png', read }] })).toBe('waiting');
        expect(read).not.toHaveBeenCalled();
        expect(seen).toHaveLength(1);
        expect(seen[0]).toMatchObject({ text: '', attachments: [{ kind: 'image', name: 'a.png', mime: '', size: 0 }] });
    });

    it('stay with a queued message, and go with any other', async () => {
        for (const result of ['queued', 'busy']) {
            let there = '';
            const { c, seen } = channel(async m => {
                if (!m.ready) return 'fetch';
                there = await readFile(m.attachments[0].path, 'utf8');
                return result;
            }, undefined, result);
            expect(await c.receive({ ...message, attachments: [{ kind: 'image', data: bytes('pic') }] })).toBe(result);
            expect(there).toBe('pic');
            expect(path.dirname(seen[1].attachments[0].path)).toBe(seen[1].dir);
            expect(existsSync(seen[1].dir)).toBe(result === 'queued');
            await dropFiles(seen[1].dir);
        }
    });

    it('keep their place: a question waits for the picture before it', async () => {
        const order: string[] = [];
        const { c } = channel(m => {
            if (m.attachments && !m.ready) return 'fetch';
            order.push(m.id);
            return 'queued';
        });
        let loaded = (_: Uint8Array) => {};
        const slow = c.receive({ ...message, id: 1, attachments: [{ kind: 'image', read: () => new Promise(r => (loaded = r)) }] });
        const next = c.receive({ ...message, id: 2, text: 'what is this?' });
        const elsewhere = c.receive({ ...message, id: 3, chatId: 5, text: 'hi' });
        await elsewhere;
        expect(order).toEqual(['3']);
        await vi.waitFor(() => {
            loaded(bytes('pic'));
            expect(order).toEqual(['3', '1', '2']);
        });
        await Promise.all([slow, next]);
    });

    it('come as bytes, base64, a function or a path, and say why they do not', async () => {
        const own = path.join(home, 'Notes.TXT');
        await writeFile(own, 'mine');
        const got = await fetchFiles([
            { kind: 'image', data: bytes('one') },
            { kind: 'image', data: `base64://${Buffer.from('two').toString('base64')}` },
            { kind: 'file', name: 'c.pdf', read: () => bytes('three') },
            { kind: 'file', path: own },
            { kind: 'voice', data: bytes('OggS…') },
            { kind: 'file', path: path.join(home, 'none') },
            { kind: 'file' },
            { kind: 'file', read: () => Promise.reject(new Error('expired')) },
            { kind: 'file', data: new Uint8Array(25 * 1024 * 1024 + 1) },
        ]);
        const read = await Promise.all(got.files.map(async f => (f.path ? await readFile(String(f.path), 'utf8') : String(f.error))));
        expect(read.slice(0, 5)).toEqual(['one', 'two', 'three', 'mine', 'OggS…']);
        expect(read[5]).toContain('ENOENT');
        expect(read.slice(6)).toEqual(['it came without content', 'expired', 'it is larger than 25 MB']);
        expect(got.files.slice(0, 5).map(f => path.basename(String(f.path)))).toEqual(['0', '1', '2.pdf', '3.txt', '4.ogg']);
        expect(got.files[3].name).toBe('Notes.TXT');
        await dropFiles(got.dir);
        expect(existsSync(own)).toBe(true);
    });

    it('never come from this computer or its network by address', async () => {
        const at = (ip: string) => async () => [ip];
        for (const [url, ip] of [
            ['http://127.0.0.1:23001/api/settings', '127.0.0.1'],
            ['http://router.example/', '192.168.1.1'],
            ['http://169.254.169.254/latest/meta-data', '169.254.169.254'],
            ['file:///etc/passwd', ''],
        ]) {
            const got = await fetchFiles([{ kind: 'file', url }], at(ip));
            expect(got.files[0]).toMatchObject({ error: expect.stringMatching(/^its address is not/) });
            await dropFiles(got.dir);
        }
    });

    it('are refused when the plugin describes them wrongly', () => {
        expect(() => describeFiles([{ kind: 'sticker' }])).toThrow('kind');
        expect(() => describeFiles({})).toThrow('list');
        expect(() => describeFiles(Array(11).fill({ kind: 'file' }))).toThrow('10');
        expect(describeFiles([{ kind: 'file', url: 'https://example.com/a/%E6%8A%A5.pdf?x=1' }])[0].name).toBe('报.pdf');
    });

    it('go out through send() with their content', async () => {
        const file = path.join(home, 'chart.png');
        await writeFile(file, 'pic');
        let sent = '';
        channel(
            () => 'queued',
            async m => {
                const a = m.attachments![0];
                sent = `${m.text} ${a.kind} ${a.name} ${a.size} ${Buffer.from(await a.read())}`;
            }
        );
        const body = { channel: 'plugin:qq:qq', chatId: '1', kind: 'group', text: 'look', attachments: [{ kind: 'image', name: 'chart.png', size: 3, path: file }] };
        expect(await sendToPluginChannel(body)).toEqual({ ok: true });
        expect(sent).toBe('look image chart.png 3 pic');
    });
});
