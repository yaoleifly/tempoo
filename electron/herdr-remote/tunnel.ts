// One encrypted tunnel from this desktop to another computer's Alma, for
// using that computer's herdr agents here. The desktop mirror of the phone's
// RelayTunnel (ios-native/Alma/Relay): straight to the host on the LAN when
// it is there and answers, else through the relay, and it keeps looking for
// the host nearby while on the relay. Same E2E handshake on either road, so
// the pairing code authenticates both.

import { createHash } from 'node:crypto';
import net from 'node:net';
import os from 'node:os';
import { RelayE2EClient, type E2EClientState } from '../../shared/lib/relayE2E/client';
import { PAIRING_REPLACED_ERROR } from '../../shared/lib/relayE2E/session';

export type HostRoute = 'direct' | 'relay';

export interface HostTunnelStatus {
    state: 'idle' | 'connecting' | 'ready' | 'closed' | 'error';
    route: HostRoute | null;
    error?: string;
    /** The tunnel closed on purpose to change roads; it is back in a moment. */
    switching: boolean;
    /** The host replaced this pairing code: nothing reaches it until it is paired again. */
    repair?: boolean;
}

/** Where the host's LAN-direct server listens, as GET /__alma_lan__ says. */
export interface LanCandidates {
    port: number;
    hosts: string[];
    /** The host's Tailscale addresses, tried only when no `hosts` entry answers. */
    tailnet?: string[];
}

export function parseLanCandidates(json: unknown): LanCandidates | null {
    if (!json || typeof json !== 'object') return null;
    const { port, hosts, tailnet } = json as { port?: unknown; hosts?: unknown; tailnet?: unknown };
    if (typeof port !== 'number' || !Number.isInteger(port) || port < 1 || port > 65535 || !Array.isArray(hosts)) return null;
    const strings = (list: unknown[]) => list.filter((h): h is string => typeof h === 'string' && h.length > 0);
    const clean = strings(hosts);
    if (!clean.length) return null;
    const tail = Array.isArray(tailnet) ? strings(tailnet) : [];
    return tail.length ? { port, hosts: clean, tailnet: tail } : { port, hosts: clean };
}

export function lanTunnelUrl(host: string, port: number): string {
    const name = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host;
    return `ws://${name}:${port}/__alma_e2e__`;
}

/** This computer's network, as far as LAN-direct cares. */
export interface NetworkSnapshot {
    /** On a network where the host may be: a private IPv4 address, or a tailnet one. */
    local: boolean;
    /** Tells one network from another. */
    key: string;
}

function isPrivateIPv4(address: string): boolean {
    const [a, b] = address.split('.').map(Number);
    return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168);
}

/** Tailscale's 100.64.0.0/10. */
function isTailnetIPv4(address: string): boolean {
    const [a, b] = address.split('.').map(Number);
    return a === 100 && b >= 64 && b <= 127;
}

export function currentNetwork(): NetworkSnapshot {
    const parts: string[] = [];
    for (const [name, addresses] of Object.entries(os.networkInterfaces())) {
        for (const info of addresses ?? []) {
            if (info.internal || info.family !== 'IPv4') continue;
            parts.push(`${name}=${info.address}`);
        }
    }
    parts.sort();
    return networkOf(parts);
}

/** The network `name=address` parts make: local when one is private or on a tailnet. */
export function networkOf(parts: string[]): NetworkSnapshot {
    const sorted = [...parts].sort();
    const local = sorted.some(p => {
        const address = p.slice(p.indexOf('=') + 1);
        return isPrivateIPv4(address) || isTailnetIPv4(address);
    });
    return { local, key: sorted.join(',') || 'offline' };
}

/**
 * The first candidate that accepts a TCP connection within `timeoutMs`, all
 * tried at once: the LAN hosts first, the tailnet ones only when none of
 * them answers (a proxy answers TCP for any address; mixed in, a 100.x could
 * beat the LAN), and on at least TAILNET_PROBE_MS, since a Tailscale link
 * that is only now waking can take longer than a LAN host to answer.
 */
export async function firstReachable(c: LanCandidates, timeoutMs: number): Promise<string | null> {
    const host = await anyReachable(c.hosts, c.port, timeoutMs);
    if (host || !c.tailnet?.length) return host;
    return anyReachable(c.tailnet, c.port, Math.max(timeoutMs, TAILNET_PROBE_MS));
}

function anyReachable(hosts: string[], port: number, timeoutMs: number): Promise<string | null> {
    const c = { hosts, port };
    return new Promise(resolve => {
        if (!c.hosts.length) return resolve(null);
        let pending = c.hosts.length;
        let done = false;
        const sockets: net.Socket[] = [];
        const finish = (host: string | null) => {
            if (done) return;
            done = true;
            clearTimeout(timer);
            for (const s of sockets) s.destroy();
            resolve(host);
        };
        const timer = setTimeout(() => finish(null), timeoutMs);
        for (const host of c.hosts) {
            const socket = net.connect({ host, port: c.port });
            sockets.push(socket);
            socket.once('connect', () => finish(host));
            socket.once('error', () => {
                if (--pending === 0) finish(null);
            });
        }
    });
}

/** The client surface the tunnel needs; RelayE2EClient in the app. */
export interface TunnelClient {
    connect(): Promise<void>;
    close(): void;
    getState(): E2EClientState;
    inFlight(): number;
    fetch(path: string, init?: RequestInit): Promise<Response>;
    openWebSocket(path: string): ReturnType<RelayE2EClient['openWebSocket']>;
}

export interface HostTunnelDeps {
    makeClient(opts: { directUrl?: string; connectTimeoutMs: number; onStateChange: (state: E2EClientState, error?: string) => void }): TunnelClient;
    probe(c: LanCandidates, timeoutMs: number): Promise<string | null>;
    network(): NetworkSnapshot;
    loadCandidates(): LanCandidates | null;
    saveCandidates(c: LanCandidates | null): void;
    log?(message: string): void;
}

const LAN_PROBE_MS = 700;
/** The tailnet candidates' probe, once no LAN host answered. */
export const TAILNET_PROBE_MS = 2_000;
const LAN_HANDSHAKE_MS = 3_000;
const RELAY_HANDSHAKE_MS = 20_000;
const LAN_UPGRADE_MS = 60_000;
/** A network where the direct road just failed is not tried again on connect for this long. */
const LAN_FAILURE_MEMORY_MS = 180_000;
const HEARTBEAT_MS = 20_000;
const HEARTBEAT_TIMEOUT_MS = 15_000;
/** After sleep the socket is usually dead; prove it quickly instead of on the next beat. */
const WAKE_CHECK_MS = 5_000;
const NETWORK_POLL_MS = 3_000;
const ROUTE_SWITCH_WINDOW_MS = 8_000;
/** The host dials back into the relay within seconds of a drop; try again briefly. */
const RELAY_RETRY_MS = [1_000, 2_000, 3_000];

export const ROUTE_SWITCH_REASON = 'Switching connection route';

export class HostTunnel {
    private client: TunnelClient | null = null;
    private route: HostRoute | null = null;
    private dialing: Promise<void> | null = null;
    private epoch = 0;
    private status: HostTunnelStatus = { state: 'idle', route: null, switching: false };
    private lanFailures = new Map<string, number>();
    private timers: ReturnType<typeof setInterval>[] = [];
    private lastNetwork: NetworkSnapshot | null = null;
    private tryingDirect = false;
    private switchingUntil = 0;
    /** Set once the host proved this code was replaced; no more dialing (see PAIRING_REPLACED). */
    private replaced = false;
    private listeners = new Set<(status: HostTunnelStatus) => void>();
    /** Last time anything used the tunnel; the registry closes idle ones. */
    lastUsed = Date.now();
    openSockets = 0;

    constructor(private readonly deps: HostTunnelDeps) {}

    getStatus(): HostTunnelStatus {
        return { ...this.status, switching: Date.now() < this.switchingUntil };
    }

    onStatus(listener: (status: HostTunnelStatus) => void): () => void {
        this.listeners.add(listener);
        return () => this.listeners.delete(listener);
    }

    async fetch(path: string, init?: RequestInit): Promise<Response> {
        this.lastUsed = Date.now();
        return (await this.ready()).fetch(path, init);
    }

    async openWebSocket(path: string): Promise<ReturnType<TunnelClient['openWebSocket']>> {
        this.lastUsed = Date.now();
        return (await this.ready()).openWebSocket(path);
    }

    /** A ready client, dialling one first when there is none. */
    private async ready(): Promise<TunnelClient> {
        for (let i = 0; i < 2; i++) {
            if (this.client && this.client.getState() === 'ready') return this.client;
            await this.connect();
        }
        if (this.client) return this.client;
        throw new Error(this.status.error || 'Not connected to the computer');
    }

    connect(): Promise<void> {
        if (this.replaced) return Promise.reject(new Error(PAIRING_REPLACED_ERROR));
        if (this.client?.getState() === 'ready') return Promise.resolve();
        if (this.dialing) return this.dialing;
        const epoch = ++this.epoch;
        this.watchNetwork();
        this.setStatus({ state: 'connecting', route: null });
        const dial = (async () => {
            const direct = await this.dialDirect(epoch, false);
            if (epoch !== this.epoch) {
                direct.client?.close();
                throw new Error('Disconnected');
            }
            if (direct.client) return this.install(direct.client, 'direct', epoch);
            let relay: TunnelClient;
            let relayRetried = false;
            try {
                const res = await this.dialRelay(epoch);
                relay = res.client;
                relayRetried = res.retried;
            } catch (error) {
                if (epoch !== this.epoch) throw error;
                const message = error instanceof Error ? error.message : String(error);
                if (message === PAIRING_REPLACED_ERROR) throw error;
                // Both roads are down (or the relay failed after direct was held
                // back): clear direct failure memory so a brief host restart never
                // traps the tunnel on a dead relay for LAN_FAILURE_MEMORY_MS.
                this.lanFailures.delete(this.deps.network().key);
                const retried = (error as { retried?: boolean })?.retried === true;
                if (direct.skipped || retried) {
                    const fb = await this.dialDirect(epoch, true);
                    if (epoch !== this.epoch) {
                        fb.client?.close();
                        throw new Error('Disconnected');
                    }
                    if (fb.client) return this.install(fb.client, 'direct', epoch);
                    this.lanFailures.delete(this.deps.network().key);
                }
                this.setStatus({ state: 'error', route: null, error: message });
                throw error;
            }
            void relayRetried;
            if (epoch !== this.epoch) {
                relay.close();
                throw new Error('Disconnected');
            }
            this.install(relay, 'relay', epoch);
        })();
        this.dialing = dial.finally(() => {
            if (this.dialing === tracked) this.dialing = null;
        });
        const tracked = this.dialing;
        return tracked;
    }

    close(): void {
        this.epoch++;
        for (const t of this.timers) clearInterval(t);
        this.timers = [];
        if (this.networkTimer) clearInterval(this.networkTimer);
        this.networkTimer = null;
        this.lastNetwork = null;
        const client = this.client;
        this.client = null;
        client?.close();
        this.setStatus({ state: 'closed', route: null });
    }

    private dialClient(directUrl: string | undefined, timeoutMs: number): Promise<TunnelClient> {
        const client = this.deps.makeClient({
            directUrl,
            connectTimeoutMs: timeoutMs,
            onStateChange: (state, error) => this.clientChanged(client, state, error),
        });
        return client.connect().then(
            () => client,
            error => {
                client.close();
                throw error;
            }
        );
    }

    private async dialDirect(epoch: number, fallback: boolean): Promise<{ client: TunnelClient | null; skipped: boolean }> {
        const candidates = this.deps.loadCandidates();
        if (!candidates) return { client: null, skipped: false };
        const net = this.deps.network();
        if (!net.local) {
            if (!fallback) this.log('route: relay (not on a local network)');
            return { client: null, skipped: false };
        }
        if (!fallback) {
            const failed = this.lanFailures.get(net.key);
            if (failed && Date.now() - failed < LAN_FAILURE_MEMORY_MS) {
                this.log('route: relay (direct failed on this network recently)');
                return { client: null, skipped: true };
            }
        } else {
            this.log(`route: the relay failed; trying direct (${[...candidates.hosts, ...(candidates.tailnet ?? [])].join(', ')}:${candidates.port})`);
        }
        const host = await this.deps.probe(candidates, LAN_PROBE_MS);
        if (!host) {
            if (!fallback) {
                this.log(`route: relay (host not reachable on the LAN: ${[...candidates.hosts, ...(candidates.tailnet ?? [])].join(', ')}:${candidates.port})`);
                this.lanFailures.set(net.key, Date.now());
            } else {
                this.log('route: no direct answer after relay failure');
            }
            return { client: null, skipped: false };
        }
        if (epoch !== this.epoch) return { client: null, skipped: false };
        try {
            const client = await this.dialClient(lanTunnelUrl(host, candidates.port), LAN_HANDSHAKE_MS);
            this.lanFailures.delete(net.key);
            this.log(`route: direct via ${host}:${candidates.port}${fallback ? ' after relay failure' : ''}`);
            return { client, skipped: false };
        } catch (error) {
            if (!fallback) {
                this.log(`route: relay (direct handshake with ${host} failed: ${error instanceof Error ? error.message : String(error)})`);
                this.lanFailures.set(net.key, Date.now());
            } else {
                this.log(`route: direct handshake with ${host} failed after relay failure: ${error instanceof Error ? error.message : String(error)}`);
            }
            return { client: null, skipped: false };
        }
    }

    private async dialRelay(epoch: number): Promise<{ client: TunnelClient; retried: boolean }> {
        for (let attempt = 0; ; attempt++) {
            try {
                return { client: await this.dialClient(undefined, RELAY_HANDSHAKE_MS), retried: attempt > 0 };
            } catch (error) {
                if (epoch !== this.epoch) throw error;
                const message = error instanceof Error ? error.message : String(error);
                this.log(`relay dial ${attempt + 1} failed: ${message}`);
                if (message === PAIRING_REPLACED_ERROR) {
                    this.replaced = true;
                    this.setStatus({ state: 'error', route: null, error: message, repair: true });
                    throw error;
                }
                if (attempt >= RELAY_RETRY_MS.length) {
                    if (attempt > 0 && error && typeof error === 'object') {
                        (error as { retried?: boolean }).retried = true;
                    }
                    throw error;
                }
                await new Promise(resolve => setTimeout(resolve, RELAY_RETRY_MS[attempt]));
                if (epoch !== this.epoch) throw error;
            }
        }
    }

    private install(client: TunnelClient, route: HostRoute, epoch: number): void {
        const previous = this.client;
        this.client = client;
        this.route = route;
        if (previous && previous !== client) previous.close();
        this.setStatus({ state: 'ready', route });
        this.startTimers(epoch);
        void this.afterReady(epoch);
    }

    private clientChanged(client: TunnelClient, state: E2EClientState, error?: string): void {
        if (client !== this.client || state === 'ready' || state === 'connecting') return;
        // The live client went away (heartbeat, host restart, network). The
        // next use dials again; the sockets on it have already been closed.
        this.client = null;
        this.route = null;
        this.epoch++;
        for (const t of this.timers) clearInterval(t);
        this.timers = [];
        this.setStatus({ state: state === 'error' ? 'error' : 'closed', route: null, error });
    }

    private startTimers(epoch: number): void {
        for (const t of this.timers) clearInterval(t);
        this.timers = [
            // Nothing on the relay pings us; prove the whole path to the host
            // ourselves, or a dead link after sleep looks ready for minutes.
            setInterval(() => void this.heartbeat(epoch), HEARTBEAT_MS),
            setInterval(() => void this.tryDirect(epoch, 'periodic'), LAN_UPGRADE_MS),
        ];
        for (const t of this.timers) t.unref?.();
    }

    /** The computer woke: a link that died during sleep is found and redialled now. */
    wake(): void {
        this.lanFailures.clear();
        if (this.client) void this.heartbeat(this.epoch, WAKE_CHECK_MS);
    }

    private async heartbeat(epoch: number, timeoutMs = HEARTBEAT_TIMEOUT_MS): Promise<void> {
        const client = this.client;
        if (!client || epoch !== this.epoch) return;
        const alive = await this.refreshCandidates(client, timeoutMs);
        if (alive || epoch !== this.epoch || client !== this.client) return;
        this.log('heartbeat: host did not answer; closing the tunnel');
        client.close();
    }

    /** GET /__alma_lan__ through the tunnel; false when the host did not answer at all. */
    private async refreshCandidates(client: TunnelClient, timeoutMs: number): Promise<boolean> {
        const abort = new AbortController();
        const timer = setTimeout(() => abort.abort(), timeoutMs);
        try {
            const res = await client.fetch('/__alma_lan__', { signal: abort.signal });
            const text = await res.text();
            // A failed request keeps what we knew; an answer without a server forgets it.
            if (res.status === 200 || res.status === 404) {
                let json: unknown = null;
                try {
                    json = res.status === 200 ? JSON.parse(text) : null;
                } catch {
                    /* an older Alma's web page */
                }
                this.deps.saveCandidates(parseLanCandidates(json));
            }
            return true;
        } catch {
            return false;
        } finally {
            clearTimeout(timer);
        }
    }

    private async afterReady(epoch: number): Promise<void> {
        const client = this.client;
        if (!client) return;
        await this.refreshCandidates(client, HEARTBEAT_TIMEOUT_MS);
        if (epoch !== this.epoch || this.route !== 'relay') return;
        // Let the sockets that just (re)dialled land so the first look isn't skipped as busy.
        for (let i = 0; i < 5 && (this.client?.inFlight() ?? 0) > 0; i++) {
            await new Promise(resolve => setTimeout(resolve, 1_000));
            if (epoch !== this.epoch) return;
        }
        await this.tryDirect(epoch, 'ready');
    }

    /**
     * On the relay and on a local network: if the host answers directly,
     * move onto the direct road. Built before the relay is let go, and only
     * while no request is in flight, so the switch loses nothing; open
     * sockets close and their owners redial.
     */
    private async tryDirect(epoch: number, trigger: string): Promise<void> {
        if (epoch !== this.epoch || this.route !== 'relay' || this.tryingDirect || !this.client) return;
        const net = this.deps.network();
        const candidates = this.deps.loadCandidates();
        if (!net.local || !candidates || this.client.inFlight() > 0) return;
        this.tryingDirect = true;
        try {
            const host = await this.deps.probe(candidates, LAN_PROBE_MS);
            if (!host) {
                this.lanFailures.set(net.key, Date.now());
                return;
            }
            if (epoch !== this.epoch) return;
            let direct: TunnelClient;
            try {
                direct = await this.dialClient(lanTunnelUrl(host, candidates.port), LAN_HANDSHAKE_MS);
            } catch (error) {
                this.log(`direct check (${trigger}): handshake with ${host} failed: ${error instanceof Error ? error.message : String(error)}`);
                this.lanFailures.set(net.key, Date.now());
                return;
            }
            this.lanFailures.delete(net.key);
            if (epoch !== this.epoch || this.route !== 'relay' || (this.client?.inFlight() ?? 1) > 0) {
                this.log(`direct check (${trigger}): reachable via ${host}, but the tunnel got busy; staying on the relay`);
                direct.close();
                return;
            }
            this.log(`route: relay → direct via ${host}:${candidates.port} (${trigger})`);
            this.switchingUntil = Date.now() + ROUTE_SWITCH_WINDOW_MS;
            const old = this.client;
            this.client = null;
            this.epoch++;
            old?.close();
            this.install(direct, 'direct', this.epoch);
        } finally {
            this.tryingDirect = false;
        }
    }

    private watchNetwork(): void {
        if (this.lastNetwork) return;
        this.lastNetwork = this.deps.network();
        const timer = setInterval(() => void this.networkTick(), NETWORK_POLL_MS);
        timer.unref?.();
        // Kept apart from the per-connection timers: it outlives a dropped client.
        if (this.networkTimer) clearInterval(this.networkTimer);
        this.networkTimer = timer;
    }

    private networkTimer: ReturnType<typeof setInterval> | null = null;

    private async networkTick(): Promise<void> {
        if (this.status.state === 'closed' && !this.client && !this.dialing && this.openSockets === 0) {
            if (this.networkTimer) clearInterval(this.networkTimer);
            this.networkTimer = null;
            this.lastNetwork = null;
            return;
        }
        const snap = this.deps.network();
        const previous = this.lastNetwork;
        this.lastNetwork = snap;
        if (!previous || previous.key === snap.key) return;
        this.lanFailures.clear();
        if (!this.client) return;
        this.log(`network changed: ${previous.key} → ${snap.key}`);
        if (this.route === 'direct') {
            // Off the network the direct road ran on, that socket is dead or about to be.
            this.log('route: leaving direct (network changed); redialing');
            this.switchingUntil = Date.now() + ROUTE_SWITCH_WINDOW_MS;
            const old = this.client;
            this.client = null;
            this.epoch++;
            old.close();
            void this.connect().catch(() => {});
        } else if (this.route === 'relay' && snap.local) {
            // A just-joined network may still be settling its routes.
            const epoch = this.epoch;
            await new Promise(resolve => setTimeout(resolve, 1_000));
            await this.tryDirect(epoch, 'network change');
        }
    }

    private setStatus(next: Omit<HostTunnelStatus, 'switching'>): void {
        if (next.state !== this.status.state || next.route !== this.status.route) {
            this.log(`status: ${next.state}${next.route ? ` (${next.route})` : ''}${next.error ? `: ${next.error}` : ''}`);
        }
        this.status = { ...next, switching: false };
        const status = this.getStatus();
        for (const l of this.listeners) l(status);
    }

    private log(message: string): void {
        this.deps.log?.(message);
    }
}

/** Key for a host's remembered LAN candidates, never derived 1:1 from the code. */
export function candidateKey(code: string): string {
    return createHash('sha256').update(`herdr-remote-lan:${code}`).digest('hex').slice(0, 16);
}
