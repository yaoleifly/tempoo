import { afterEach, describe, expect, it, vi } from 'vitest';
import { closePluginChannels, registerPluginChannel, sendToPluginChannel, setChannelBridge, type ChannelOutgoing, type PluginChannel } from './channels';

const open: PluginChannel[] = [];
const make = (id: string, send: (m: ChannelOutgoing) => void = () => {}, plugin = 'qq-bridge') => {
    const c = registerPluginChannel(plugin, { id, name: 'QQ', send });
    open.push(c);
    return c;
};
const message = { id: 7, chatId: 10001, kind: 'group' as const, sender: { id: 42, name: 'Lin' }, text: 'hi', mentioned: true };

afterEach(() => {
    for (const c of open.splice(0)) c.dispose();
    setChannelBridge(null);
});

describe('plugin channels', () => {
    it('hands a message over with its ids as strings', async () => {
        const seen: any[] = [];
        setChannelBridge(async body => (seen.push(body), { ok: true, result: 'waiting' }));
        expect(await make('qq').receive(message)).toBe('waiting');
        expect(seen.map(b => b.op)).toEqual(['register', 'receive']);
        expect(seen[0]).toMatchObject({ channel: 'plugin:qq-bridge:qq', name: 'QQ', plugin: 'qq-bridge' });
        expect(seen[1].message).toEqual({
            id: '7', account: '', chatId: '10001', chatName: '', kind: 'group',
            sender: { id: '42', name: 'Lin' }, text: 'hi', mentioned: true,
        });
    });

    it('registers again with a server that forgot it, once', async () => {
        const ops: string[] = [];
        let known = false;
        setChannelBridge(async body => {
            ops.push(String(body.op));
            if (body.op === 'receive' && !known) throw Object.assign(new Error('gone'), { status: 410 });
            if (ops.length > 1) known = true;
            return { result: 'queued' };
        });
        const c = make('qq');
        expect(await c.receive(message)).toBe('queued');
        expect(ops).toEqual(['register', 'receive', 'register', 'receive']);
    });

    it('sends through its own plugin, and says why it could not', async () => {
        const sent: ChannelOutgoing[] = [];
        make('qq', m => void sent.push(m));
        make('bad', () => {
            throw new Error('offline');
        });
        const body = { channel: 'plugin:qq-bridge:qq', account: '', chatId: '10001', kind: 'group', text: 'hello', replyTo: '7' };
        expect(await sendToPluginChannel(body)).toEqual({ ok: true });
        expect(sent).toEqual([{ account: undefined, chatId: '10001', kind: 'group', text: 'hello', replyTo: '7' }]);
        expect(await sendToPluginChannel({ ...body, channel: 'plugin:qq-bridge:bad' })).toEqual({ ok: false, error: 'offline' });
        expect(await sendToPluginChannel({ ...body, channel: 'plugin:other:qq' })).toMatchObject({ ok: false });
    });

    it('is closed for good once disposed; the same id can open again', async () => {
        const ops: string[] = [];
        setChannelBridge(async body => (ops.push(String(body.op)), { result: 'queued' }));
        const old = make('qq');
        expect(() => make('qq')).toThrow('already registered');
        await old.receive(message);
        old.dispose();
        await vi.waitFor(() => expect(ops).toEqual(['register', 'receive', 'unregister']));
        const now = make('qq');
        await expect(old.receive(message)).rejects.toThrow('closed');
        expect(await now.receive(message)).toBe('queued');
        old.dispose(); // must not close the new one
        expect(await now.receive(message)).toBe('queued');
        expect(ops.filter(o => o !== 'receive').at(-1)).toBe('register');
    });

    it('closes with its plugin, and only with its own', async () => {
        const ops: string[] = [];
        setChannelBridge(async body => (ops.push(`${body.op} ${body.channel}`), { result: 'queued' }));
        const gone = make('qq');
        const kept = make('qq', () => {}, 'other');
        closePluginChannels('qq-bridge');
        await expect(gone.receive(message)).rejects.toThrow('closed');
        expect(await kept.receive(message)).toBe('queued');
        expect(ops).toContain('unregister plugin:qq-bridge:qq');
        expect(ops).not.toContain('unregister plugin:other:qq');
    });

    it('refuses a bad id', () => {
        expect(() => make('a:b')).toThrow('channel id');
    });
});
