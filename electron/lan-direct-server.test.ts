import { createHash } from 'crypto';
import fs from 'fs';
import http from 'http';
import type { AddressInfo } from 'net';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import WebSocket from 'ws';
import { E2ESession } from '../shared/lib/relayE2E/session';
import {
    farHosts,
    LanDirectServer,
    lanHosts,
    manualTailnetHosts,
    resetStaleRuleUpgradeForTests,
    tailnetHosts,
    ufwEnabled,
    upgradeStaleWindowsRule,
    windowsFirewallAllowScript,
    windowsFirewallCheckScript,
} from './lan-direct-server';

const CODE = 'A'.repeat(43);

/** Drives the phone side (initiator) of the tunnel over a real socket. */
function connectClient(port: number, code: string, opts: { streamedBodies?: boolean } = {}) {
    const ws = new WebSocket(`ws://127.0.0.1:${port}/__alma_e2e__?v=1`);
    const frames: Record<string, unknown>[] = [];
    let readyResolve!: () => void;
    const ready = new Promise<void>(resolve => (readyResolve = resolve));
    const closed = new Promise<number>(resolve => ws.on('close', code => resolve(code)));
    const errors: string[] = [];
    const session = new E2ESession({
        role: 'initiator',
        code,
        streamedBodies: opts.streamedBodies,
        send: data => ws.send(data, { binary: typeof data !== 'string' }),
        onReady: () => readyResolve(),
        onFrame: frame => frames.push(frame),
        onError: message => errors.push(message),
    });
    ws.on('open', () => void session.start());
    ws.on('message', (data: WebSocket.RawData, isBinary: boolean) => {
        void session.onMessage(isBinary ? new Uint8Array(data as Buffer) : data.toString());
    });
    return { ws, session, frames, ready, closed, errors };
}

async function waitFor(predicate: () => boolean, timeoutMs = 5000): Promise<void> {
    const deadline = Date.now() + timeoutMs;
    while (!predicate()) {
        if (Date.now() > deadline) throw new Error('timed out');
        await new Promise(resolve => setTimeout(resolve, 10));
    }
}

describe('LanDirectServer', () => {
    let local: http.Server;
    let server: LanDirectServer;

    beforeEach(async () => {
        local = http.createServer((req, res) => {
            if (req.url !== '/upload') return void res.end('local');
            // Answers with what arrived, so a test can check the body byte for byte.
            const hash = createHash('sha256');
            let size = 0;
            req.on('data', (chunk: Buffer) => {
                hash.update(chunk);
                size += chunk.length;
            });
            req.on('end', () => res.end(JSON.stringify({ size, sha: hash.digest('hex') })));
        });
        await new Promise<void>(resolve => local.listen(0, '127.0.0.1', resolve));
        server = new LanDirectServer({ code: CODE, localPort: (local.address() as AddressInfo).port });
        await server.start();
    });

    afterEach(() => {
        server.stop();
        local.close();
    });

    it('completes the handshake with the right code and serves the LAN candidates', async () => {
        expect(server.port).toBeGreaterThan(0);
        const client = connectClient(server.port!, CODE);
        await client.ready;
        expect(client.session.usesBinaryFrames()).toBe(true);
        await client.session.sendFrame({ t: 'hreq', id: '1', method: 'GET', path: '/__alma_lan__?x=1', headers: {} });
        await waitFor(() => client.frames.some(frame => frame.t === 'hend'));

        const res = client.frames.find(frame => frame.t === 'hres') as { status: number; headers: Record<string, string> };
        expect(res.status).toBe(200);
        expect(res.headers['content-type']).toContain('application/json');
        const body = client.frames
            .filter(frame => frame.t === 'hchunk')
            .map(frame => Buffer.from(frame.b as Uint8Array).toString())
            .join('');
        const parsed = JSON.parse(body) as { port: number; hosts: string[] };
        expect(parsed.port).toBe(server.port);
        expect(parsed.hosts[0]).toMatch(/\.local$/);
        expect(parsed.hosts).toEqual(lanHosts());

        // Other requests still reach the local API.
        await client.session.sendFrame({ t: 'hreq', id: '2', method: 'GET', path: '/api/x', headers: {} });
        await waitFor(() => client.frames.some(frame => frame.t === 'hend' && frame.id === '2'));
        const chunk = client.frames.find(frame => frame.t === 'hchunk' && frame.id === '2');
        expect(Buffer.from(chunk?.b as Uint8Array).toString()).toBe('local');
        client.ws.close();
    });

    it('streams a request body in hbody frames and acknowledges all of it', async () => {
        const client = connectClient(server.port!, CODE, { streamedBodies: true });
        await client.ready;
        expect(client.session.usesStreamedBodies()).toBe(true);
        const body = new Uint8Array(3 * 1024 * 1024 + 123);
        for (let i = 0; i < body.length; i++) body[i] = (i * 31 + 7) & 0xff;
        await client.session.sendFrame({
            t: 'hreq',
            id: 'u',
            method: 'POST',
            path: '/upload',
            headers: { 'content-type': 'application/octet-stream' },
            stream: true,
        });
        for (let offset = 0; offset < body.length; offset += 64 * 1024) {
            await client.session.sendFrame({ t: 'hbody', id: 'u', b: body.subarray(offset, offset + 64 * 1024) });
        }
        await client.session.sendFrame({ t: 'hreqend', id: 'u' });
        await waitFor(() => client.frames.some(frame => frame.t === 'hend' && frame.id === 'u'));

        const text = client.frames
            .filter(frame => frame.t === 'hchunk' && frame.id === 'u')
            .map(frame => Buffer.from(frame.b as Uint8Array).toString())
            .join('');
        expect(JSON.parse(text)).toEqual({ size: body.length, sha: createHash('sha256').update(body).digest('hex') });
        const acked = client.frames.filter(frame => frame.t === 'hack' && frame.id === 'u').reduce((n, frame) => n + Number(frame.n), 0);
        expect(acked).toBe(body.length);
        client.ws.close();
    });

    it('agrees on streamed bodies only when the phone offers them', async () => {
        const client = connectClient(server.port!, CODE);
        await client.ready;
        expect(client.session.usesStreamedBodies()).toBe(false);
        // The inline body an older phone sends still arrives whole.
        await client.session.sendFrame({ t: 'hreq', id: 'i', method: 'POST', path: '/upload', headers: {}, b: new Uint8Array([1, 2, 3]) });
        await waitFor(() => client.frames.some(frame => frame.t === 'hend' && frame.id === 'i'));
        const chunk = client.frames.find(frame => frame.t === 'hchunk' && frame.id === 'i');
        expect(JSON.parse(Buffer.from(chunk?.b as Uint8Array).toString()).size).toBe(3);
        client.ws.close();
    });

    it('never readies a session with the wrong code and closes it', async () => {
        const client = connectClient(server.port!, 'B'.repeat(43));
        let ready = false;
        void client.ready.then(() => (ready = true));
        await client.closed;
        expect(ready).toBe(false);
        expect(client.session.isReady()).toBe(false);
        expect(client.errors.join(' ')).toMatch(/authentication failed/);
    });

    it('says when the phone reset the link, which a bare 1006 hid', async () => {
        const logged = vi.spyOn(console, 'log').mockImplementation(() => {});
        try {
            const ws = new WebSocket(`ws://127.0.0.1:${server.port}/__alma_e2e__`);
            ws.on('error', () => {});
            await new Promise(resolve => ws.on('open', resolve));
            (ws as unknown as { _socket: import('net').Socket })._socket.resetAndDestroy();
            await waitFor(() => logged.mock.calls.some(call => String(call[1]).includes('(code 1006')));
            const left = logged.mock.calls.map(call => String(call[1])).find(line => line.includes('(code 1006'));
            expect(left).toMatch(/left after \d+s \(code 1006, reset by the phone\)/);
        } finally {
            logged.mockRestore();
        }
    });

    it('refuses other upgrade paths and answers plain HTTP with an empty 404', async () => {
        const refused = await new Promise<string>(resolve => {
            const ws = new WebSocket(`ws://127.0.0.1:${server.port}/other`);
            ws.on('open', () => resolve('open'));
            ws.on('error', () => resolve('error'));
        });
        expect(refused).toBe('error');

        const res = await fetch(`http://127.0.0.1:${server.port}/__alma_e2e__`);
        expect(res.status).toBe(404);
        expect(await res.text()).toBe('');
    });

    it('lists only private IPv4 addresses after the .local hostname', () => {
        const hosts = lanHosts();
        expect(hosts[0]).toMatch(/^[^.]+\.local$/);
        for (const host of hosts.slice(1)) expect(host).toMatch(/^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)/);
    });
});

describe('lanHosts', () => {
    const v4 = (address: string) => ({
        address,
        netmask: '255.255.255.0',
        family: 'IPv4' as const,
        mac: '00:00:00:00:00:00',
        internal: false,
        cidr: `${address}/24`,
    });

    it('leaves out VM, VPN and proxy adapters a phone cannot reach (Discord: ethanhome)', () => {
        const hosts = lanHosts('HOME-PC', {
            Mihomo: [v4('198.18.0.1')],
            Tailscale: [v4('169.254.83.107')],
            'VMware Network Adapter VMnet1': [v4('192.168.127.1')],
            'VMware Network Adapter VMnet8': [v4('192.168.128.1')],
            WLAN: [v4('192.168.0.108')],
            'vEthernet (WSL)': [v4('172.20.32.1')],
        });
        expect(hosts).toEqual(['HOME-PC.local', '192.168.0.108']);
    });

    it('keeps en0 first and falls back to virtual adapters when nothing else is private', () => {
        expect(lanHosts('mac.local', { en1: [v4('10.0.0.5')], en0: [v4('192.168.1.9')], bridge100: [v4('192.168.64.1')] })).toEqual([
            'mac.local',
            '192.168.1.9',
            '10.0.0.5',
        ]);
        expect(lanHosts('vm', { 'VMware Network Adapter VMnet8': [v4('192.168.128.1')] })).toEqual(['vm.local', '192.168.128.1']);
    });
});

describe('tailnetHosts', () => {
    const v4 = (address: string) => ({
        address,
        netmask: '255.255.255.255',
        family: 'IPv4' as const,
        mac: '00:00:00:00:00:00',
        internal: false,
        cidr: `${address}/32`,
    });

    it('lists the tailnet addresses, which lanHosts leaves out', () => {
        const ifs = { en0: [v4('192.168.1.9')], utun4: [v4('100.101.7.3')], tailscale0: [v4('100.64.0.1'), v4('100.101.7.3')], wan: [v4('100.128.0.1')] };
        expect(tailnetHosts(ifs)).toEqual(['100.101.7.3', '100.64.0.1']);
        expect(lanHosts('mac', ifs)).toEqual(['mac.local', '192.168.1.9']);
        expect(tailnetHosts({ en0: [v4('192.168.1.9')] })).toEqual([]);
    });
});

// The cases of server-go/internal/mobilerelay TestMeshHostsMatchesNode.
describe('farHosts', () => {
    const net4 = (bits: number, ...addresses: string[]) =>
        addresses.map(address => ({
            address,
            netmask: '',
            family: 'IPv4' as const,
            mac: '00:00:00:00:00:00',
            internal: false,
            cidr: `${address}/${bits}`,
        }));
    const WLAN = net4(24, '192.168.0.108');

    it("lists the user's own virtual networks apart from the LAN (X: databottle)", () => {
        expect(farHosts({ WLAN, et_1: net4(24, '10.126.126.3') })).toEqual(['10.126.126.3']);
        expect(lanHosts('pc', { WLAN, et_1: net4(24, '10.126.126.3') })).toEqual(['pc.local', '192.168.0.108']);
        expect(farHosts({ en0: net4(24, '192.168.1.9'), utun6: net4(24, '10.126.126.3') })).toEqual(['10.126.126.3']);
        expect(farHosts({ eth0: net4(24, '192.168.1.9'), tun0: net4(16, '10.144.0.2') })).toEqual(['10.144.0.2']);
        expect(farHosts({ WLAN, 'ZeroTier One [8056c2e21c000001]': net4(16, '10.147.17.5') })).toEqual(['10.147.17.5']);
        expect(farHosts({ WLAN, ztabcdefgh: net4(24, '10.147.17.5'), feth4823: net4(24, '10.147.18.5') })).toEqual(['10.147.17.5', '10.147.18.5']);
        expect(farHosts({ WLAN, nebula1: net4(32, '10.42.0.7') })).toEqual(['10.42.0.7']);
        expect(farHosts({ WLAN, wg0: net4(24, '10.8.0.2') })).toEqual(['10.8.0.2']);
        expect(farHosts({ WLAN, utun6: net4(24, '10.126.126.3'), utun4: net4(32, '100.101.7.3') })).toEqual(['100.101.7.3', '10.126.126.3']);
    });

    it("leaves out a proxy's TUN, a VPN to the internet, VMs and containers", () => {
        expect(
            farHosts({
                WLAN,
                tun0: net4(30, '172.19.0.1'),
                utun5: net4(28, '172.18.0.1'),
                utun7: net4(32, '10.2.0.2'),
                Mihomo: net4(16, '198.18.0.1'),
                clash: net4(16, '172.20.0.1'),
                docker0: net4(16, '172.17.0.1'),
                'vEthernet (WSL)': net4(20, '172.20.32.1'),
                bridge100: net4(24, '192.168.64.1'),
            })
        ).toEqual([]);
    });

    it('adds nothing the LAN list already has', () => {
        const alone = { et_1: net4(24, '10.126.126.3') };
        expect(lanHosts('pc', alone)).toEqual(['pc.local', '10.126.126.3']);
        expect(farHosts(alone)).toEqual([]);
    });
});

describe('manualTailnetHosts', () => {
    it('reads the typed tailnet addresses as the Go server does (Discord: Wakkana)', () => {
        expect(manualTailnetHosts(undefined)).toEqual([]);
        expect(manualTailnetHosts('')).toEqual([]);
        expect(manualTailnetHosts(' 100.88.1.2 ,mac.tail12ab.ts.net.  ')).toEqual(['100.88.1.2', 'mac.tail12ab.ts.net']);
        expect(manualTailnetHosts('100.88.1.2，100.88.1.3;100.88.1.2\n')).toEqual(['100.88.1.2', '100.88.1.3']);
        expect(manualTailnetHosts('http://100.88.1.2 100.88.1.2:23001')).toEqual([]);
        expect(manualTailnetHosts('fd7a:115c:a1e0::1 [100.88.1.4]')).toEqual(['100.88.1.4']);
    });
});

describe('ufwEnabled', () => {
    it('reads ENABLED from ufw.conf', () => {
        expect(ufwEnabled('# comment\nENABLED=yes\nLOGLEVEL=low\n')).toBe(true);
        expect(ufwEnabled('ENABLED="yes"')).toBe(true);
        expect(ufwEnabled('ENABLED=no\n')).toBe(false);
        expect(ufwEnabled('#ENABLED=yes\n')).toBe(false);
    });
});

describe('Windows firewall scripts', () => {
    it('quotes the exe path and carries the port', () => {
        const exe = "C:\\Users\\o'neil\\AppData\\Local\\Programs\\Alma\\Alma.exe";
        const check = windowsFirewallCheckScript(exe, 23019);
        expect(check).toContain("$exe = 'C:\\Users\\o''neil\\AppData\\Local\\Programs\\Alma\\Alma.exe'");
        expect(check).toContain("$port = '23019'");
        expect(check).toContain("catch { 'unknown'; exit 0 }");
        const allow = windowsFirewallAllowScript(exe, 23019);
        expect(allow).toContain('-LocalPort 23019 -Program $exe -Profile Any -RemoteAddress LocalSubnet,100.64.0.0/10');
        expect(allow).toContain("-DisplayName 'Alma LAN direct'");
    });

    it('tells our LocalSubnet-only rule apart once this machine is on a tailnet', () => {
        const check = windowsFirewallCheckScript('C:\\Alma\\Alma.exe', 23019);
        expect(check).toContain(`"$($_.DisplayName)" -eq 'Alma LAN direct'`);
        expect(check).toContain("'stale'; exit 0");
        // stale only after every needed profile let the LAN through
        expect(check.indexOf("'stale'")).toBeGreaterThan(check.indexOf("'blocked'; exit 0"));
        expect(check).toContain("'^100[.](6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])[.]'");
        const re = new RegExp('^100[.](6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])[.]');
        for (const ip of ['100.64.0.1', '100.101.7.3', '100.127.255.254']) expect(re.test(ip)).toBe(true);
        for (const ip of ['100.63.0.1', '100.128.0.1', '10.0.0.1', '192.168.1.9']) expect(re.test(ip)).toBe(false);
    });
});

describe('upgradeStaleWindowsRule', () => {
    let dir: string;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lan-fw-'));
        resetStaleRuleUpgradeForTests();
    });
    afterEach(() => {
        fs.rmSync(dir, { recursive: true, force: true });
        resetStaleRuleUpgradeForTests();
    });

    it('rewrites the rule once per process', async () => {
        const allow = vi.fn(async () => {});
        expect(await upgradeStaleWindowsRule('C:\\Alma.exe', 23019, path.join(dir, 'declined'), allow)).toBe(true);
        expect(allow).toHaveBeenCalledWith('C:\\Alma.exe', 23019);
        expect(await upgradeStaleWindowsRule('C:\\Alma.exe', 23019, path.join(dir, 'declined'), allow)).toBe(false);
        expect(allow).toHaveBeenCalledTimes(1);
    });

    it('remembers a declined UAC prompt and never asks again', async () => {
        const declined = path.join(dir, 'declined');
        const cancel = vi.fn(async () => {
            throw new Error('cancelled');
        });
        expect(await upgradeStaleWindowsRule('C:\\Alma.exe', 23019, declined, cancel)).toBe(false);
        expect(fs.existsSync(declined)).toBe(true);
        resetStaleRuleUpgradeForTests(); // the next launch
        const allow = vi.fn(async () => {});
        expect(await upgradeStaleWindowsRule('C:\\Alma.exe', 23019, declined, allow)).toBe(false);
        expect(allow).not.toHaveBeenCalled();
    });

    it('asks again next launch after a failure that was not a decline', async () => {
        const declined = path.join(dir, 'declined');
        const fail = vi.fn(async () => {
            throw new Error('Could not add the Windows Firewall rule');
        });
        expect(await upgradeStaleWindowsRule('C:\\Alma.exe', 23019, declined, fail)).toBe(false);
        expect(fs.existsSync(declined)).toBe(false);
    });
});
