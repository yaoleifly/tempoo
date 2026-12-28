// A desktop that the relay replaced (close 4000) must not dial back in on its
// own: two desktops sharing one pairing would otherwise replace each other
// every second and the phone would land on a different database each time.

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

const { sockets, FakeSocket } = await vi.hoisted(async () => {
    const { EventEmitter } = await import('node:events');
    const sockets: FakeSocket[] = [];
    class FakeSocket extends EventEmitter {
        static OPEN = 1;
        readyState = 1;
        bufferedAmount = 0;
        sent: Array<string | Buffer> = [];
        closed: Array<[number | undefined, string | undefined]> = [];
        pings = 0;
        terminated = false;
        constructor(public url: string) {
            super();
            sockets.push(this);
        }
        send(data: string | Buffer) {
            this.sent.push(data);
        }
        close(code?: number, reason?: string) {
            this.closed.push([code, reason]);
        }
        ping() {
            this.pings++;
        }
        paused = false;
        pause() {
            this.paused = true;
        }
        resume() {
            this.paused = false;
        }
        terminate() {
            this.terminated = true;
            this.readyState = 3;
            this.emit('close', 1006, Buffer.from(''));
        }
    }
    return { sockets, FakeSocket };
});
type FakeSocket = InstanceType<typeof FakeSocket>;

vi.mock('ws', () => ({ default: FakeSocket }));
vi.mock('./network', () => ({ getProxyNodeAgent: () => undefined }));

import {
    decodeRelayBinaryFrame,
    E2E_ONLY_MESSAGE,
    encodeRelayBinaryFrame,
    importedRelay,
    MobileRelayClient,
    REGISTER_TIMEOUT_MESSAGE,
    RELAY_CLOSE_REPLACED,
    REPLACED_MESSAGE,
} from './mobile-relay-client';

const flush = async () => {
    for (let i = 0; i < 5; i++) await Promise.resolve();
};

async function connectedClient(onStateChange?: (s: { state: string }) => void) {
    const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false, onStateChange });
    client.start();
    await flush();
    const ws = sockets[sockets.length - 1];
    ws.emit('open');
    ws.emit('message', JSON.stringify({ t: 'registered' }));
    expect(client.getStatus().state).toBe('connected');
    return { client, ws };
}

describe('MobileRelayClient replaced by another desktop', () => {
    beforeEach(() => {
        sockets.length = 0;
        vi.useFakeTimers();
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        vi.spyOn(console, 'log').mockImplementation(() => {});
    });
    afterEach(() => {
        vi.useRealTimers();
        vi.restoreAllMocks();
    });

    it('stands down on close 4000 instead of reconnecting', async () => {
        const states: string[] = [];
        const { client, ws } = await connectedClient(s => states.push(s.state));
        ws.emit('close', RELAY_CLOSE_REPLACED, Buffer.from('Replaced by a newer connection'));
        expect(client.getStatus()).toMatchObject({ state: 'replaced', lastError: REPLACED_MESSAGE, connectedAt: null });
        expect(states).toEqual(['connecting', 'connected', 'replaced']);

        // No backoff timer ever fires a new dial.
        await vi.advanceTimersByTimeAsync(10 * 60_000);
        await flush();
        expect(sockets).toHaveLength(1);
        expect(client.getStatus().state).toBe('replaced');
    });

    it('reconnect() takes the pairing back deliberately', async () => {
        const { client, ws } = await connectedClient();
        ws.emit('close', RELAY_CLOSE_REPLACED, Buffer.from('Replaced by a newer connection'));
        client.reconnect();
        await flush();
        expect(sockets).toHaveLength(2);
        expect(client.getStatus().state).toBe('connecting');
        const next = sockets[1];
        next.emit('open');
        expect(JSON.parse(next.sent[0]).t).toBe('register');
        next.emit('message', JSON.stringify({ t: 'registered' }));
        expect(client.getStatus().state).toBe('connected');
        expect(client.getStatus().lastError).toBeNull();
    });

    it('still auto-reconnects after an ordinary drop', async () => {
        const { client, ws } = await connectedClient();
        ws.emit('close', 1006, Buffer.from(''));
        expect(client.getStatus().state).toBe('error');
        await vi.advanceTimersByTimeAsync(1_000);
        await flush();
        expect(sockets).toHaveLength(2);
    });

    it('a replaced client that is then stopped reports stopped', async () => {
        const { client, ws } = await connectedClient();
        ws.emit('close', RELAY_CLOSE_REPLACED, Buffer.from(''));
        client.stop();
        expect(client.getStatus().state).toBe('stopped');
        await vi.advanceTimersByTimeAsync(60_000);
        expect(sockets).toHaveLength(1);
    });

    it('push() sends the frame only while registered and routes the answer to onPushResult', async () => {
        const results: unknown[] = [];
        const client = new MobileRelayClient({
            serverUrl: 'https://relay.test',
            connectCode: 'code',
            localPort: 1,
            e2eEncryption: false,
            onPushResult: frame => results.push(frame),
        });
        const frame = { t: 'push' as const, id: 'p1', notifications: [] };
        expect(client.push(frame)).toBe(false);
        client.start();
        await flush();
        const ws = sockets[sockets.length - 1];
        ws.emit('open');
        expect(client.push(frame)).toBe(false);
        ws.emit('message', JSON.stringify({ t: 'registered' }));
        expect(client.push(frame)).toBe(true);
        expect(JSON.parse(ws.sent[ws.sent.length - 1])).toEqual(frame);
        ws.emit('message', JSON.stringify({ t: 'pushed', id: 'p1', results: [{ token: 'a'.repeat(64), status: 200 }] }));
        expect(results).toEqual([{ t: 'pushed', id: 'p1', results: [{ token: 'a'.repeat(64), status: 200 }] }]);
        client.stop();
    });

    it('keeps a live connection while the relay answers pings', async () => {
        const { client, ws } = await connectedClient();
        for (let i = 0; i < 4; i++) {
            await vi.advanceTimersByTimeAsync(15_000);
            ws.emit('pong');
        }
        expect(ws.pings).toBe(4);
        expect(ws.terminated).toBe(false);
        expect(client.getStatus().state).toBe('connected');
        client.stop();
    });

    it('drops and redials a connection that stopped answering pings', async () => {
        const { client, ws } = await connectedClient();
        await vi.advanceTimersByTimeAsync(15_000);
        expect(ws.pings).toBe(1);
        // No pong: the next beat gives up on the socket.
        await vi.advanceTimersByTimeAsync(15_000);
        expect(ws.terminated).toBe(true);
        expect(client.getStatus().state).toBe('error');
        await vi.advanceTimersByTimeAsync(1_000);
        await flush();
        expect(sockets).toHaveLength(2);
        // The dead socket's timer is gone; only the new one pings.
        const next = sockets[1];
        next.emit('open');
        next.emit('message', JSON.stringify({ t: 'registered' }));
        await vi.advanceTimersByTimeAsync(15_000);
        expect(ws.pings).toBe(1);
        expect(next.pings).toBe(1);
        client.stop();
    });

    it('holds on to a relay that stops reading while our sends are stuck, then gives up', async () => {
        const { client, ws } = await connectedClient();
        // The relay paused this socket for a slow phone: no pongs, and our bytes wait.
        ws.bufferedAmount = 9 * 1024 * 1024;
        await vi.advanceTimersByTimeAsync(15_000 * 5);
        expect(ws.terminated).toBe(false);
        expect(client.getStatus().state).toBe('connected');
        // It reads again: the next pong clears the count.
        ws.emit('pong');
        // One beat pings again, then five go unanswered.
        await vi.advanceTimersByTimeAsync(15_000 * 6);
        expect(ws.terminated).toBe(false);
        // Stuck past the relay's own stall timeout: gone after all.
        await vi.advanceTimersByTimeAsync(15_000);
        expect(ws.terminated).toBe(true);
        client.stop();
    });

    it('counts any frame from the relay as an answer', async () => {
        const { client, ws } = await connectedClient();
        await vi.advanceTimersByTimeAsync(15_000);
        ws.emit('message', JSON.stringify({ t: 'pushed', id: 'x', results: [] }));
        await vi.advanceTimersByTimeAsync(15_000);
        expect(ws.terminated).toBe(false);
        client.stop();
    });

    it('stops reading a bridged local socket while the relay socket is backed up', async () => {
        const { client, ws } = await connectedClient();
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w1', path: '/ws/herdr/screen?pane=p' }));
        const local = sockets[sockets.length - 1];
        expect(local).not.toBe(ws);
        local.emit('message', Buffer.from('frame 1'), false);
        expect(local.paused).toBe(false);
        ws.bufferedAmount = 2 * 1024 * 1024;
        local.emit('message', Buffer.from('frame 2'), false);
        expect(local.paused).toBe(true);
        await vi.advanceTimersByTimeAsync(500);
        expect(local.paused).toBe(true);
        ws.bufferedAmount = 100 * 1024;
        await vi.advanceTimersByTimeAsync(100);
        expect(local.paused).toBe(false);
        client.stop();
    });

    it('drops a socket the relay never registers, says why, and keeps saying it while redialing', async () => {
        const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
        client.start();
        await flush();
        const ws = sockets[0];
        expect(client.getStatus().state).toBe('connecting');
        // Neither 'open' nor 'error' ever comes: a proxy that swallows the connection.
        // At 3.5 s a hedged second socket joins; at 20 s both time out before registering.
        await vi.advanceTimersByTimeAsync(20_000);
        expect(ws.terminated).toBe(true);
        expect(sockets).toHaveLength(2);
        expect(sockets[1].terminated).toBe(true);
        expect(client.getStatus()).toMatchObject({ state: 'error', lastError: REGISTER_TIMEOUT_MESSAGE });
        await vi.advanceTimersByTimeAsync(1_000);
        await flush();
        expect(sockets).toHaveLength(3);
        expect(client.getStatus()).toMatchObject({ state: 'error', lastError: REGISTER_TIMEOUT_MESSAGE });
        sockets[2].emit('open');
        sockets[2].emit('message', JSON.stringify({ t: 'registered' }));
        expect(client.getStatus()).toMatchObject({ state: 'connected', lastError: null });
        // A registered socket is not timed out later.
        await vi.advanceTimersByTimeAsync(20_000);
        expect(sockets[2].terminated).toBe(false);
        client.stop();
    });

    it("keeps the relay's own rejection instead of the timeout's guess", async () => {
        const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
        vi.spyOn(console, 'error').mockImplementation(() => {});
        client.start();
        await flush();
        sockets[0].emit('open');
        sockets[0].emit('message', JSON.stringify({ t: 'error', message: 'Invalid relay token' }));
        await vi.advanceTimersByTimeAsync(20_000);
        expect(sockets[0].terminated).toBe(false);
        expect(client.getStatus()).toMatchObject({ state: 'error', lastError: 'Invalid relay token' });
        client.stop();
    });

    it('a dial that never settles is thrown away and redialed by the watchdog', async () => {
        const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
        client.start();
        await flush();
        // Lose the register timer: neither 'open', 'error' nor the timeout ever fires.
        // Primary + 3.5 s hedge = 2 sockets until the watchdog redials at 75 s.
        (client as unknown as { clearRegisterTimer(): void }).clearRegisterTimer();
        await vi.advanceTimersByTimeAsync(60_000);
        expect(sockets).toHaveLength(2);
        expect(client.getStatus().state).toBe('connecting');
        await vi.advanceTimersByTimeAsync(15_000);
        await flush();
        expect(sockets).toHaveLength(3);
        sockets[2].ping = () => sockets[2].emit('pong');
        sockets[2].emit('open');
        sockets[2].emit('message', JSON.stringify({ t: 'registered' }));
        expect(client.getStatus().state).toBe('connected');
        // A registered connection is left alone.
        await vi.advanceTimersByTimeAsync(120_000);
        expect(sockets).toHaveLength(3);
        client.stop();
    });

    it('hedges a stalled dial after 3.5s, drops loser before register, and honors ALMA_NO_RELAY_DIAL_HEDGE=1', async () => {
        const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
        client.start();
        await flush();
        expect(sockets).toHaveLength(1);
        await vi.advanceTimersByTimeAsync(3_500);
        expect(sockets).toHaveLength(2);
        // Second (hedged) socket wins before first opens; primary is terminated without registering.
        sockets[1].emit('open');
        expect(sockets[0].terminated).toBe(true);
        expect(sockets[0].sent).toHaveLength(0);
        expect(sockets[1].sent.some(s => String(s).includes('"register"'))).toBe(true);
        sockets[1].emit('message', JSON.stringify({ t: 'registered' }));
        expect(client.getStatus().state).toBe('connected');
        client.stop();

        // Rollback knob disables hedged dial.
        const prev = process.env.ALMA_NO_RELAY_DIAL_HEDGE;
        process.env.ALMA_NO_RELAY_DIAL_HEDGE = '1';
        try {
            const before = sockets.length;
            const c2 = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
            c2.start();
            await flush();
            await vi.advanceTimersByTimeAsync(10_000);
            expect(sockets.length - before).toBe(1);
            c2.stop();
        } finally {
            if (prev === undefined) delete process.env.ALMA_NO_RELAY_DIAL_HEDGE;
            else process.env.ALMA_NO_RELAY_DIAL_HEDGE = prev;
        }
    });

    it('reconnects in 75ms when a healthy session drops with active phone tunnels', async () => {
        const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
        client.start();
        await flush();
        sockets[0].ping = () => sockets[0].emit('pong');
        sockets[0].emit('open');
        sockets[0].emit('message', JSON.stringify({ t: 'registered' }));
        // Stay healthy for >= 5 s with an active E2E responder map entry.
        await vi.advanceTimersByTimeAsync(6_000);
        const responders = (client as unknown as { e2eResponders: Map<string, { destroy(): void }> }).e2eResponders;
        responders.set('phone-1', { destroy() {} });
        const before = sockets.length;
        sockets[0].emit('close', 1006, Buffer.from(''));
        await vi.advanceTimersByTimeAsync(75);
        await flush();
        expect(sockets.length).toBe(before + 1);
        client.stop();
    });

    it('the watchdog never cuts into ordinary backoff', async () => {
        const client = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'code', localPort: 1, e2eEncryption: false });
        client.start();
        await flush();
        // Each dial times out after 20 s; backoff grows to 30 s. Every redial comes from the backoff, never a reconnect().
        const reconnect = vi.spyOn(client, 'reconnect');
        await vi.advanceTimersByTimeAsync(10 * 60_000);
        expect(reconnect).not.toHaveBeenCalled();
        expect(sockets.length).toBeGreaterThan(5);
        client.stop();
    });
});

// With E2E on, the relay holds the agent socket and knows the routing token but
// not the code. Plaintext frames can therefore only come from the relay itself;
// serving them would give whoever runs the relay the local API in the clear.
describe('MobileRelayClient E2E pairing refuses plaintext traffic', () => {
    const fetchSpy = vi.fn(async () => new Response('secret', { status: 200 }));
    beforeEach(() => {
        sockets.length = 0;
        fetchSpy.mockClear();
        vi.stubGlobal('fetch', fetchSpy);
    });
    afterEach(() => {
        vi.unstubAllGlobals();
    });

    async function client(e2eEncryption: boolean) {
        const c = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'c'.repeat(43), localPort: 1, e2eEncryption });
        c.start();
        await vi.waitFor(() => expect(sockets.length).toBe(1));
        const ws = sockets[0];
        ws.emit('open');
        ws.emit('message', JSON.stringify({ t: 'registered' }));
        expect(c.getStatus().state).toBe('connected');
        return { c, ws };
    }
    const frames = (ws: FakeSocket) => ws.sent.filter((s): s is string => typeof s === 'string').map(s => JSON.parse(s));

    it('answers a plaintext HTTP request with 403 without touching the local API', async () => {
        const { c, ws } = await client(true);
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h1', method: 'GET', path: '/api/threads', headers: {} }));
        await flush();
        expect(fetchSpy).not.toHaveBeenCalled();
        const out = frames(ws).filter(f => f.id === 'h1');
        expect(out.map(f => f.t)).toEqual(['hres', 'hchunk', 'hend']);
        expect(out[0].status).toBe(403);
        expect(Buffer.from(out[1].b, 'base64').toString()).toBe(E2E_ONLY_MESSAGE);
        c.stop();
    });

    it('refuses a plaintext WebSocket without dialing the local API', async () => {
        const { c, ws } = await client(true);
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w1', path: '/ws/threads' }));
        await flush();
        expect(sockets.length).toBe(1);
        expect(frames(ws).find(f => f.id === 'w1')).toEqual({ t: 'werr', id: 'w1', message: E2E_ONLY_MESSAGE });
        c.stop();
    });

    it('stays on the local server: a path that does not begin with a slash is refused', async () => {
        const { c, ws } = await client(false);
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h3', method: 'GET', path: '@other.test/x', headers: {} }));
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w3', path: '@other.test/x' }));
        await flush();
        expect(fetchSpy).not.toHaveBeenCalled();
        expect(sockets.length).toBe(1);
        expect(frames(ws).find(f => f.id === 'h3')).toEqual({ t: 'herr', id: 'h3', message: 'Bad path' });
        expect(frames(ws).find(f => f.id === 'w3')).toEqual({ t: 'werr', id: 'w3', message: 'Bad path' });
        c.stop();
    });

    it('still opens the encrypted tunnel', async () => {
        const { c, ws } = await client(true);
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w2', path: '/__alma_e2e__' }));
        await flush();
        expect(frames(ws).find(f => f.id === 'w2')).toEqual({ t: 'wopened', id: 'w2' });
        c.stop();
    });

    it('a pairing with E2E off keeps proxying plaintext as before', async () => {
        const { c, ws } = await client(false);
        // A page opened through the relay has the relay's origin, which the
        // local API refuses (origin-guard.ts).
        const headers = { Origin: 'https://relay.test', 'sec-fetch-site': 'same-origin', 'x-keep': '1' };
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h2', method: 'GET', path: '/api/threads', headers }));
        await vi.waitFor(() => expect(frames(ws).some(f => f.id === 'h2' && f.t === 'hend')).toBe(true));
        expect(fetchSpy).toHaveBeenCalledWith('http://127.0.0.1:1/api/threads', expect.anything());
        const [, init] = fetchSpy.mock.calls[0] as unknown as [string, { headers: Record<string, string> }];
        const sent = Object.keys(init.headers).map(h => h.toLowerCase());
        expect(sent).toContain('x-keep');
        expect(sent.filter(h => h === 'origin' || h === 'sec-fetch-site')).toEqual([]);
        expect(frames(ws).find(f => f.id === 'h2' && f.t === 'hres')?.status).toBe(200);
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w3', path: '/ws/threads' }));
        await flush();
        expect(sockets[sockets.length - 1].url).toBe('ws://127.0.0.1:1/ws/threads');
        c.stop();
    });
});

describe('MobileRelayClient relay protocol 2', () => {
    beforeEach(() => {
        sockets.length = 0;
        vi.spyOn(console, 'log').mockImplementation(() => {});
    });
    afterEach(() => {
        vi.unstubAllGlobals();
        vi.restoreAllMocks();
    });

    async function client(registered: Record<string, unknown>) {
        const c = new MobileRelayClient({ serverUrl: 'https://relay.test', connectCode: 'c'.repeat(43), localPort: 1, e2eEncryption: false });
        c.start();
        await vi.waitFor(() => expect(sockets.length).toBe(1));
        const ws = sockets[0];
        ws.emit('open');
        ws.emit('message', JSON.stringify({ t: 'registered', ...registered }));
        return { c, ws };
    }
    const json = (ws: FakeSocket) => ws.sent.filter((s): s is string => typeof s === 'string').map(s => JSON.parse(s));
    const binary = (ws: FakeSocket) => ws.sent.filter((s): s is Buffer => Buffer.isBuffer(s)).map(b => decodeRelayBinaryFrame(b)!);

    it('offers protocol 3 when it registers', async () => {
        const { c, ws } = await client({});
        expect(json(ws)[0]).toMatchObject({ t: 'register', proto: 3 });
        c.stop();
    });

    it('protocol 3: a response body stops at its stream window and goes on as the relay acks', async () => {
        const body = Buffer.alloc(200 * 1024, 7);
        vi.stubGlobal(
            'fetch',
            vi.fn(async () => new Response(body))
        );
        const { c, ws } = await client({ proto: 3, window: 64 * 1024 });
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h1', method: 'GET', path: '/big', headers: {} }));
        const sent = () =>
            binary(ws)
                .filter(f => f.id === 'h1')
                .reduce((n, f) => n + f.data.length, 0);
        await vi.waitFor(() => expect(sent()).toBe(64 * 1024));
        for (let i = 0; i < 20; i++) await flush();
        expect(sent()).toBe(64 * 1024);
        ws.emit('message', JSON.stringify({ t: 'ack', id: 'h1', n: 32 * 1024 }));
        await vi.waitFor(() => expect(sent()).toBe(96 * 1024));
        await vi.waitFor(() => {
            ws.emit('message', JSON.stringify({ t: 'ack', id: 'h1', n: 64 * 1024 }));
            expect(json(ws).some(f => f.t === 'hend' && f.id === 'h1')).toBe(true);
        });
        expect(sent()).toBe(body.length);
        c.stop();
    });

    it('protocol 3: a cancelled response waiting for credit stops', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(async () => new Response(Buffer.alloc(200 * 1024)))
        );
        const { c, ws } = await client({ proto: 3, window: 64 * 1024 });
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h1', method: 'GET', path: '/big', headers: {} }));
        await vi.waitFor(() => expect(binary(ws).length).toBe(2));
        ws.emit('message', JSON.stringify({ t: 'hcancel', id: 'h1' }));
        for (let i = 0; i < 20; i++) await flush();
        expect(binary(ws).length).toBe(2);
        expect(json(ws).some(f => f.t === 'hend' || f.t === 'herr')).toBe(false);
        c.stop();
    });

    it('protocol 3: a bridged socket is held on its window, and only both acks and a drained relay socket resume it', async () => {
        const { c, ws } = await client({ proto: 3, window: 64 * 1024 });
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w1', path: '/ws/herdr/screen?pane=p' }));
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w2', path: '/ws/herdr/screen?pane=q' }));
        const [w1, w2] = sockets.slice(-2);
        w1.emit('message', Buffer.alloc(40 * 1024), true);
        expect(w1.paused).toBe(false);
        w1.emit('message', Buffer.alloc(40 * 1024), true);
        expect(w1.paused).toBe(true);
        // The other stream keeps flowing.
        w2.emit('message', Buffer.alloc(40 * 1024), true);
        expect(w2.paused).toBe(false);
        // Backed up as well: an ack alone does not resume it.
        ws.bufferedAmount = 2 * 1024 * 1024;
        w1.emit('message', Buffer.alloc(1), true);
        ws.emit('message', JSON.stringify({ t: 'ack', id: 'w1', n: 80 * 1024 + 1 }));
        await flush();
        expect(w1.paused).toBe(true);
        ws.bufferedAmount = 0;
        await vi.waitFor(() => expect(w1.paused).toBe(false));
        // Held on the window again; closing the stream lets it go.
        w1.emit('message', Buffer.alloc(64 * 1024), true);
        expect(w1.paused).toBe(true);
        ws.emit('message', JSON.stringify({ t: 'wclose', id: 'w1' }));
        await flush();
        expect(w1.paused).toBe(false);
        c.stop();
    });

    it('stays on protocol 2 with a relay that offers 2: no window', async () => {
        const { c, ws } = await client({ proto: 2 });
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w1', path: '/ws/x' }));
        const w1 = sockets[sockets.length - 1];
        for (let i = 0; i < 40; i++) w1.emit('message', Buffer.alloc(64 * 1024), true);
        expect(w1.paused).toBe(false);
        c.stop();
    });

    it('binary frames round-trip, including multi-byte ids and text', () => {
        const frame = decodeRelayBinaryFrame(encodeRelayBinaryFrame(4, 'w-é1', 'héllo'));
        expect(frame).toMatchObject({ kind: 4, id: 'w-é1' });
        expect(frame!.data.toString('utf8')).toBe('héllo');
        expect(decodeRelayBinaryFrame(Buffer.from([1, 9, 65]))).toBeNull();
    });

    it('stays on protocol 1 with a relay that does not answer with one', async () => {
        vi.stubGlobal(
            'fetch',
            vi.fn(async () => new Response('ok'))
        );
        const { c, ws } = await client({});
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h1', method: 'GET', path: '/x', headers: {} }));
        await vi.waitFor(() => expect(json(ws).some(f => f.t === 'hend')).toBe(true));
        expect(binary(ws)).toEqual([]);
        expect(Buffer.from(json(ws).find(f => f.t === 'hchunk').b, 'base64').toString()).toBe('ok');
        c.stop();
    });

    it('streams a request body to the local API and acknowledges what it reads', async () => {
        let received = Buffer.alloc(0);
        const fetchSpy = vi.fn(async (_url: string, init: RequestInit & { duplex?: string }) => {
            expect(init.duplex).toBe('half');
            const reader = (init.body as ReadableStream<Uint8Array>).getReader();
            for (;;) {
                const { done, value } = await reader.read();
                if (done) break;
                received = Buffer.concat([received, value]);
            }
            return new Response(`got ${received.length}`);
        });
        vi.stubGlobal('fetch', fetchSpy);
        const { c, ws } = await client({ proto: 2 });
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h1', method: 'POST', path: '/api/upload', headers: {}, stream: true }));
        const a = Buffer.alloc(300 * 1024, 1);
        const b = Buffer.alloc(1000, 2);
        ws.emit('message', encodeRelayBinaryFrame(2, 'h1', a), true);
        await flush();
        ws.emit('message', encodeRelayBinaryFrame(2, 'h1', b), true);
        ws.emit('message', JSON.stringify({ t: 'hreqend', id: 'h1' }));
        await vi.waitFor(() => expect(json(ws).some(f => f.t === 'hend')).toBe(true));
        expect(received.equals(Buffer.concat([a, b]))).toBe(true);
        const acked = json(ws)
            .filter(f => f.t === 'hack' && f.id === 'h1')
            .reduce((n, f) => n + f.n, 0);
        expect(acked).toBe(a.length + b.length);
        // The response body goes back as a binary frame, not base64.
        const chunk = binary(ws).find(f => f.id === 'h1');
        expect(chunk?.kind).toBe(1);
        expect(chunk?.data.toString()).toBe(`got ${a.length + b.length}`);
        expect(json(ws).some(f => f.t === 'hchunk')).toBe(false);
        c.stop();
    });

    it('a cancelled upload fails the local request instead of hanging it', async () => {
        let failure: unknown = null;
        vi.stubGlobal(
            'fetch',
            vi.fn(async (_url: string, init: RequestInit) => {
                const reader = (init.body as ReadableStream<Uint8Array>).getReader();
                try {
                    for (;;) if ((await reader.read()).done) break;
                } catch (error) {
                    failure = error;
                    throw error;
                }
                return new Response('unreachable');
            })
        );
        const { c, ws } = await client({ proto: 2 });
        ws.emit('message', JSON.stringify({ t: 'hreq', id: 'h1', method: 'PUT', path: '/api/upload', headers: {}, stream: true }));
        ws.emit('message', encodeRelayBinaryFrame(2, 'h1', Buffer.alloc(10)), true);
        await flush();
        ws.emit('message', JSON.stringify({ t: 'hcancel', id: 'h1' }));
        await vi.waitFor(() => expect(failure).toBeInstanceOf(Error));
        expect(json(ws).some(f => f.t === 'hres' || f.t === 'herr')).toBe(false);
        c.stop();
    });

    it('bridges phone WebSocket messages as binary frames both ways', async () => {
        const { c, ws } = await client({ proto: 2 });
        ws.emit('message', JSON.stringify({ t: 'wopen', id: 'w1', path: '/ws/threads' }));
        await flush();
        const local = sockets[sockets.length - 1];
        local.emit('open');
        ws.emit('message', encodeRelayBinaryFrame(4, 'w1', 'hi'), true);
        ws.emit('message', encodeRelayBinaryFrame(3, 'w1', Buffer.from([7, 8])), true);
        expect(local.sent[0]).toBe('hi');
        expect(Buffer.from(local.sent[1] as unknown as Uint8Array)).toEqual(Buffer.from([7, 8]));
        local.emit('message', Buffer.from('from desktop'), false);
        local.emit('message', Buffer.from([1, 2, 3]), true);
        const out = binary(ws).filter(f => f.id === 'w1');
        expect(out.map(f => f.kind)).toEqual([4, 3]);
        expect(out[0].data.toString()).toBe('from desktop');
        expect([...out[1].data]).toEqual([1, 2, 3]);
        c.stop();
    });

    it('a reconnect falls back to whatever the new relay speaks', async () => {
        const { c, ws } = await client({ proto: 2 });
        ws.emit('close', 1006, Buffer.from(''));
        await vi.waitFor(() => expect(sockets.length).toBe(2), { timeout: 3000 });
        const next = sockets[sockets.length - 1];
        next.emit('open');
        next.emit('message', JSON.stringify({ t: 'registered' }));
        next.emit('message', JSON.stringify({ t: 'wopen', id: 'w9', path: '/ws/x' }));
        await flush();
        const local = sockets[sockets.length - 1];
        local.emit('open');
        local.emit('message', Buffer.from('plain'), false);
        expect(binary(next)).toEqual([]);
        expect(json(next).find(f => f.t === 'wmsg')).toEqual({ t: 'wmsg', id: 'w9', s: 'plain' });
        c.stop();
    });
});

describe('importedRelay', () => {
    it('keeps this computer’s pairing and takes the backup’s other relay settings', () => {
        const out = importedRelay(
            { enabled: true, connectCode: 'mine', retiredCodes: ['old-mine'] },
            { enabled: true, serverUrl: 'https://relay.example', connectCode: 'theirs', retiredCodes: ['old-theirs'] }
        ) as Record<string, unknown>;
        expect(out).toEqual({ enabled: true, serverUrl: 'https://relay.example', connectCode: 'mine', retiredCodes: ['old-mine'] });
    });
    it('gives a fresh code when this computer has none', () => {
        const out = importedRelay(undefined, { enabled: true, connectCode: 'theirs', retiredCodes: ['x'] }) as Record<string, unknown>;
        expect(out.connectCode).toMatch(/^[A-Za-z0-9_-]{43}$/);
        expect(out.connectCode).not.toBe('theirs');
        expect(out.retiredCodes).toBeUndefined();
        expect(out.enabled).toBe(true);
    });
});
