import { PAIRING_REPLACED_ERROR } from '../../shared/lib/relayE2E/session';
import { describe, expect, it, vi } from 'vitest';

vi.mock('../network', () => ({ getProxyNodeAgent: () => undefined }));

const { HERDR_REMOTE_PREFIX, herdrRemoteToken, parseRemotePath } = await import('./index');
const { HostTunnel, firstReachable, lanTunnelUrl, networkOf, parseLanCandidates } = await import('./tunnel');
type TunnelClient = import('./tunnel').TunnelClient;

const host = '0123456789abcdef';
const at = (rest: string, token = herdrRemoteToken()) => `${HERDR_REMOTE_PREFIX}${token}/${host}${rest}`;

describe('parseRemotePath', () => {
    it("passes herdr's own paths", () => {
        expect(parseRemotePath(at('/api/herdr/rpc'))).toEqual({ host, rest: '/api/herdr/rpc' });
        expect(parseRemotePath(at('/api/herdr/chat?pane=a&limit=5'))).toEqual({ host, rest: '/api/herdr/chat?pane=a&limit=5' });
        expect(parseRemotePath(at('/ws/herdr'))?.rest).toBe('/ws/herdr');
        expect(parseRemotePath(at('/ws/herdr/screen?pane=x'))?.rest).toBe('/ws/herdr/screen?pane=x');
        expect(parseRemotePath(at('/ws/screen?display=2'))?.rest).toBe('/ws/screen?display=2');
        expect(parseRemotePath(at('/api/health'))?.rest).toBe('/api/health');
        expect(parseRemotePath(at('/ws/chrome?tab=12'))?.rest).toBe('/ws/chrome?tab=12');
        const udid = 'AD0FA492-08B1-4077-BF3E-368348E364DD';
        expect(parseRemotePath(at('/api/simulators'))?.rest).toBe('/api/simulators');
        expect(parseRemotePath(at(`/api/simulators/${udid}/boot`))?.rest).toBe(`/api/simulators/${udid}/boot`);
        expect(parseRemotePath(at(`/ws/simulator/${udid}`))?.rest).toBe(`/ws/simulator/${udid}`);
    });

    it('refuses a wrong token', () => {
        expect(parseRemotePath(at('/api/herdr/rpc', 'x'.repeat(herdrRemoteToken().length)))).toBeNull();
        expect(parseRemotePath(at('/api/herdr/rpc', 'short'))).toBeNull();
    });

    it("refuses anything outside herdr's paths", () => {
        expect(parseRemotePath(at('/api/settings'))).toBeNull();
        expect(parseRemotePath(at('/ws/screens'))).toBeNull();
        expect(parseRemotePath(at('/api/herdr/../settings'))).toBeNull();
        expect(parseRemotePath(at('/api/herdr/%2e%2e/settings'))).toBeNull();
        expect(parseRemotePath(at('/api/herdr/%E0%A4%A'))).toBeNull();
        expect(parseRemotePath(at('/ws/threads'))).toBeNull();
        expect(parseRemotePath(at('/api/simulators/x/erase'))).toBeNull();
        expect(parseRemotePath(at('/ws/simulator/../screen'))).toBeNull();
        expect(parseRemotePath(at('/ws/simulator'))).toBeNull();
        expect(parseRemotePath(`${HERDR_REMOTE_PREFIX}${herdrRemoteToken()}/NOTAHOST/api/herdr/rpc`)).toBeNull();
    });
});

describe('LAN candidates', () => {
    it('keeps only a valid port and named hosts', () => {
        expect(parseLanCandidates({ port: 23002, hosts: ['192.168.1.5', '', 3, 'mac.local'] })).toEqual({ port: 23002, hosts: ['192.168.1.5', 'mac.local'] });
        expect(parseLanCandidates({ port: 0, hosts: ['a'] })).toBeNull();
        expect(parseLanCandidates({ port: 80, hosts: [] })).toBeNull();
        expect(parseLanCandidates(null)).toBeNull();
    });

    it('keeps the host\'s tailnet addresses, and loads a cache from before them (alma-releases#551)', () => {
        const lan = parseLanCandidates({ port: 23019, hosts: ['mac.local'], tailnet: ['100.101.7.3', '', 4] });
        expect(lan).toEqual({ port: 23019, hosts: ['mac.local'], tailnet: ['100.101.7.3'] });
        expect(parseLanCandidates(JSON.parse(JSON.stringify(lan)))).toEqual(lan);
        expect(parseLanCandidates({ port: 23019, hosts: ['mac.local'] })).toEqual({ port: 23019, hosts: ['mac.local'] });
    });

    it('counts a tailnet address as a network where the host may answer', () => {
        expect(networkOf(['en0=203.0.113.7', 'utun4=100.88.1.2']).local).toBe(true);
        expect(networkOf(['en0=192.168.1.4']).local).toBe(true);
        expect(networkOf(['en0=203.0.113.7']).local).toBe(false);
        expect(networkOf(['en0=100.128.0.1']).local).toBe(false);
        expect(networkOf([]).key).toBe('offline');
        expect(networkOf(['b=100.88.1.2', 'a=203.0.113.7']).key).toBe(networkOf(['a=203.0.113.7', 'b=100.88.1.2']).key);
    });

    it('tries the tailnet only when no LAN host answers', async () => {
        const net = await import('node:net');
        const server = net.createServer(s => s.destroy());
        await new Promise<void>(r => server.listen(0, '127.0.0.1', r));
        const port = (server.address() as import('node:net').AddressInfo).port;
        try {
            // 127.0.0.2 refuses on this port (nothing listens there): away from home.
            expect(await firstReachable({ port, hosts: ['127.0.0.2'], tailnet: ['127.0.0.1'] }, 300)).toBe('127.0.0.1');
            expect(await firstReachable({ port, hosts: ['127.0.0.1'], tailnet: ['100.101.7.3'] }, 1000)).toBe('127.0.0.1');
            expect(await firstReachable({ port, hosts: ['127.0.0.2'] }, 300)).toBeNull();
        } finally {
            server.close();
        }
    });

    it('brackets an IPv6 address', () => {
        expect(lanTunnelUrl('fe80::1', 8)).toBe('ws://[fe80::1]:8/__alma_e2e__');
        expect(lanTunnelUrl('10.0.0.2', 8)).toBe('ws://10.0.0.2:8/__alma_e2e__');
    });
});

describe('HostTunnel', () => {
    // A relay-only host whose clients connect as `dial` says and whose fetches hang until aborted.
    function tunnel(dial: () => Promise<void>) {
        const clients: { state: string; close: () => void }[] = [];
        const t = new HostTunnel({
            makeClient: ({ onStateChange }) => {
                const c = {
                    state: 'connecting',
                    connect: () => dial().then(() => void (c.state = 'ready')),
                    close: () => {
                        if (c.state === 'closed') return;
                        c.state = 'closed';
                        onStateChange('closed');
                    },
                    getState: () => c.state as ReturnType<TunnelClient['getState']>,
                    inFlight: () => 0,
                    fetch: (_path: string, init?: RequestInit) =>
                        new Promise<Response>((_resolve, reject) => init?.signal?.addEventListener('abort', () => reject(new Error('aborted')))),
                    openWebSocket: () => {
                        throw new Error('unused');
                    },
                };
                clients.push(c);
                return c;
            },
            probe: async () => null,
            network: () => ({ local: false, key: 'offline' }),
            loadCandidates: () => null,
            saveCandidates: () => {},
        });
        return { t, clients };
    }

    it('finds a link that died in sleep as soon as the computer wakes', async () => {
        vi.useFakeTimers();
        try {
            const { t, clients } = tunnel(async () => {});
            await t.connect();
            expect(t.getStatus().state).toBe('ready');
            t.wake();
            await vi.advanceTimersByTimeAsync(5_000);
            expect(clients[0].state).toBe('closed');
            expect(t.getStatus().state).toBe('closed');
            t.close();
        } finally {
            vi.useRealTimers();
        }
    });

    it('gives up on a relay that never answers, then dials afresh on the next use', async () => {
        vi.useFakeTimers();
        try {
            let fail = true;
            const { t, clients } = tunnel(async () => {
                if (fail) throw new Error('Encrypted relay connection timed out');
            });
            const first = t.connect().catch(e => e as Error);
            await vi.advanceTimersByTimeAsync(10_000);
            expect((await first)?.message).toMatch(/timed out/);
            expect(t.getStatus()).toMatchObject({ state: 'error', error: 'Encrypted relay connection timed out' });
            fail = false;
            await t.connect();
            expect(t.getStatus().state).toBe('ready');
            expect(clients.length).toBe(5);
            t.close();
        } finally {
            vi.useRealTimers();
        }
    });

    it('stops dialing once the host says the pairing code was replaced', async () => {
        const { t, clients } = tunnel(async () => {
            throw new Error(PAIRING_REPLACED_ERROR);
        });
        await expect(t.connect()).rejects.toThrow(PAIRING_REPLACED_ERROR);
        expect(t.getStatus()).toMatchObject({ state: 'error', repair: true, error: PAIRING_REPLACED_ERROR });
        await expect(t.connect()).rejects.toThrow(PAIRING_REPLACED_ERROR);
        await expect(t.fetch('/api/herdr/info')).rejects.toThrow(PAIRING_REPLACED_ERROR);
        expect(clients.length).toBe(1);
        t.close();
    });

    it('clears LAN failure memory when relay also fails and falls back to direct when the host returns', async () => {
        vi.useFakeTimers();
        try {
            let lanUp = false;
            const t = new HostTunnel({
                makeClient: ({ directUrl, onStateChange }) => {
                    const c = {
                        state: 'connecting',
                        connect: async () => {
                            if (!directUrl) throw new Error("The computer isn't connected to relay.alma.now.");
                            if (!lanUp) throw new Error('ECONNREFUSED');
                            c.state = 'ready';
                        },
                        close: () => {
                            if (c.state === 'closed') return;
                            c.state = 'closed';
                            onStateChange('closed');
                        },
                        getState: () => c.state as ReturnType<TunnelClient['getState']>,
                        inFlight: () => 0,
                        fetch: async () => new Response('null', { status: 404 }),
                        openWebSocket: () => {
                            throw new Error('unused');
                        },
                    };
                    return c;
                },
                probe: async c => (lanUp ? c.hosts[0] : null),
                network: () => ({ local: true, key: 'en0=10.0.0.10' }),
                loadCandidates: () => ({ port: 23019, hosts: ['10.0.0.244'] }),
                saveCandidates: () => {},
            });

            // Host restarting: both LAN and relay fail.
            const first = t.connect().catch(e => e as Error);
            await vi.advanceTimersByTimeAsync(10_000);
            expect((await first)?.message).toMatch(/relay\.alma\.now/);

            // Host comes back 2 seconds later (well within 180s LAN_FAILURE_MEMORY_MS):
            // next connect must immediately reach it directly without staying trapped on relay.
            lanUp = true;
            await t.connect();
            expect(t.getStatus()).toMatchObject({ state: 'ready', route: 'direct' });
            t.close();
        } finally {
            vi.useRealTimers();
        }
    });
});
