// Mobile Relay client — the desktop side of the Alma mobile relay tunnel.
//
// Dials OUT to a relay server (alma-relay, github.com/yetone/alma-relay) over
// WebSocket and registers with sha256(connectCode). The relay then forwards
// HTTP requests, SSE streams, and WebSocket connections from the mobile app
// to the local Express API server (127.0.0.1:<port>) through this socket, so
// the desktop needs no open inbound ports.
//
// Wire protocol: see docs/PROTOCOL.md in alma-relay — this file is its mirror image.

import { createHash, randomBytes } from 'crypto';
import WebSocket from 'ws';
import { getProxyNodeAgent } from './network';
import { relayLog } from './mobile-relay-log';
import { deriveRoutingToken } from '../shared/lib/relayE2E/crypto';
import { RelayE2EResponder, mustBeLocalPath } from './relay-e2e-responder';
import type { MobilePushFrame, MobilePushResultFrame } from './mobile-push';
import { relayErrorMessage } from './relay-error-chain';

/** Path of the single bridged socket the phone uses for the E2E tunnel. */
const E2E_TUNNEL_PATH = '/__alma_e2e__';
/** Refusal for plaintext traffic on an E2E pairing. */
export const E2E_ONLY_MESSAGE = 'This desktop only accepts end-to-end encrypted connections';

export interface MobileRelayConfig {
    /** Relay server base URL, e.g. https://relay.example.com */
    serverUrl: string;
    /** The 256-bit base64url secret the phone embeds in its base URL */
    connectCode: string;
    /** Optional shared secret required by the relay to register */
    registrationKey?: string;
    /** Local Express API port to proxy to */
    localPort: number;
    /** Shown in relay logs */
    deviceName?: string;
    /**
     * When true, register under a code-derived routing token (not sha256 of
     * the code) and only accept the encrypted E2E tunnel — the relay never
     * sees the code or any plaintext. When false, behave as a plain relay.
     */
    e2eEncryption?: boolean;
    /** LAN-direct candidates, served to the phone at GET /__alma_lan__ inside the E2E tunnel. */
    lan?: () => { port: number; hosts: string[] } | null;
    /** Fired whenever `getStatus().state` changes — the UI is told, not polled. */
    onStateChange?: (status: MobileRelayStatus) => void;
    /**
     * The relay's answer to a `push()` (APNs results per token, or
     * `unsupported` when the relay holds no APNs key). See mobile-push.ts.
     */
    onPushResult?: (frame: MobilePushResultFrame) => void;
    /**
     * A code the user replaced. Registered only so a phone still holding it
     * hears "pairing replaced, pair again" instead of dialing an empty relay
     * slot forever. Needs e2eEncryption (the answer is signed with the code).
     */
    retired?: boolean;
}

/**
 * `replaced`: the relay closed this socket with code 4000 because another
 * desktop registered the same pairing. The client stays down instead of
 * dialing back in — two desktops that both auto-reconnect replace each other
 * every second, the phone lands on a different machine (and a different
 * database) each time, and every thread it opens 404s. Whoever registered
 * last keeps the session; `reconnect()` takes it back on purpose.
 */
export type MobileRelayState = 'stopped' | 'connecting' | 'connected' | 'error' | 'replaced';

export interface MobileRelayStatus {
    state: MobileRelayState;
    lastError: string | null;
    connectedAt: number | null;
    /** Open tunnels from phones right now (E2E responders + plaintext sockets). */
    activeTunnels: number;
    /** Wall-clock ms of the last frame a phone sent through the relay, if any. */
    lastPhoneActivityAt: number | null;
}

const RECONNECT_MIN_MS = 1_000;
const RECONNECT_MAX_MS = 30_000;
/** First redial delay when a previously healthy session (>= HEALTHY_SESSION_MS) drops with active phone tunnels. */
const FAST_PARKED_RECONNECT_MS = 75;
const HEALTHY_SESSION_MS = 5_000;
/** Start a second staggered WS dial before `register` if the first hasn't opened yet (mirrors Go mobilerelay dialHedge). */
const DIAL_HEDGE_MS = 3_500;
/**
 * Nothing on the Cloudflare relay pings the agent, so a connection that died
 * silently (sleep, a network switch, a proxy or NAT dropping it while idle)
 * stayed "connected" here while the relay had no agent — every phone request
 * then got a 502 until something happened to reset the socket. The agent
 * pings on this interval (the runtime answers without waking the DO) and
 * drops the socket when a ping goes unanswered for a whole interval.
 */
const HEARTBEAT_INTERVAL_MS = 15_000;
/**
 * The Node relay stops reading this socket while one of its phones can't take
 * what we send it (its flow control), so it can't answer a ping either; it cuts
 * that phone off after a minute of no progress and reads again. While our own
 * sends are stuck too, a missing pong means "pushing back", not "gone": this
 * many beats pass before the socket is given up. Dropping it after one beat
 * looped — the redial resent every herdr screen, the relay paused again, and a
 * desktop watching another one's herdr lost the relay every 30 s.
 */
const BACKED_UP_MISSED_BEATS = 6;
/**
 * Bridged localhost sockets (herdr's screen and event streams, …) are not read
 * while this much is waiting to go out on the relay socket, until it is down to
 * BRIDGE_RELEASE_BYTES. Their server then sees its own socket back up and skips
 * frames (each herdr frame is whole), instead of everything piling up in the
 * relay in front of a slow viewer.
 */
const BRIDGE_HOLD_BYTES = 1024 * 1024;
const BRIDGE_RELEASE_BYTES = 256 * 1024;
const BRIDGE_POLL_MS = 50;
/**
 * A route that swallows the connection (a proxy or VPS that accepts it and
 * never answers, a blackholed address) neither opened nor failed the socket,
 * so the desktop said "Connecting…" forever with no error and no retry
 * (Discord #bug-report: bigCat). A socket the relay has not registered within
 * this long is dropped with a readable error and redialed.
 */
const REGISTER_TIMEOUT_MS = 20_000;
export const REGISTER_TIMEOUT_MESSAGE = `The relay did not answer within ${REGISTER_TIMEOUT_MS / 1000} s; check this computer's network or proxy`;
/**
 * Last line of defense against any other way to hang on "Connecting…": every
 * dial either registers or fails within REGISTER_TIMEOUT_MS and the next one
 * starts within RECONNECT_MAX_MS, so a dial older than both that still has not
 * registered is stuck (a lost timer, a promise that never settled). The
 * watchdog throws it away and dials fresh.
 */
const DIAL_STUCK_MS = REGISTER_TIMEOUT_MS + RECONNECT_MAX_MS + 15_000;
const WATCHDOG_INTERVAL_MS = 15_000;
/** Relay close code: another agent registered the same pairing. */
export const RELAY_CLOSE_REPLACED = 4000;
export const REPLACED_MESSAGE = 'Another Alma desktop took over this pairing';
/** Kept small for the same reason as in relay-e2e-responder.ts: slow links must see frames arrive often. */
const CHUNK_SIZE = 32 * 1024;
const BACKPRESSURE_LIMIT = 16 * 1024 * 1024;
/**
 * E2E responses share one relay socket, first in first out: a photo queued
 * whole ahead of a 3 KB snapshot made the snapshot wait for the photo. Body
 * chunks wait until this little is buffered, so others' frames slip between.
 */
const E2E_BACKPRESSURE_LIMIT = 256 * 1024;
/** Close code for a phone socket this connection does not know (in the 3000–4999 range the relay forwards). */
const UNKNOWN_TUNNEL_CLOSE = 4404;

/**
 * Relay protocol 2 (alma-relay ≥ 1.2.0): payloads travel in binary frames
 * instead of base64 inside JSON, and request bodies stream in after `hreq`
 * instead of arriving whole inside it. Offered in `register`; the relay's
 * `registered` says what this socket speaks. An older relay never mentions
 * `proto`, and that means protocol 1.
 */
const RELAY_PROTOCOL = 3;
/**
 * Relay protocol 3 (alma-relay ≥ 1.4.0): per-stream credit. The relay's
 * `registered` carries `window`, and it answers what it has passed on to the
 * phone with `{t:'ack', id, n}`. Response bodies and socket messages to the
 * phone stop at the window on their own stream, so one phone that stops
 * reading holds back only its stream — not the agent socket every other
 * phone, viewer and tunnel shares.
 */
const MIN_STREAM_WINDOW = 64 * 1024;
/** Binary frame kinds: `[kind: u8][idLen: u8][id][payload]`. */
const BIN = { HCHUNK: 1, HBODY: 2, WBIN: 3, WTEXT: 4 } as const;
/** Acknowledge streamed request body bytes in batches of about this much. */
const BODY_ACK_BYTES = 256 * 1024;

export function encodeRelayBinaryFrame(kind: number, id: string, payload: string | Uint8Array): Buffer {
    const idBytes = Buffer.from(id, 'utf8');
    if (idBytes.length > 255) throw new Error('Relay frame id too long');
    const body = typeof payload === 'string' ? Buffer.from(payload, 'utf8') : payload;
    const frame = Buffer.allocUnsafe(2 + idBytes.length + body.byteLength);
    frame[0] = kind;
    frame[1] = idBytes.length;
    idBytes.copy(frame, 2);
    frame.set(body, 2 + idBytes.length);
    return frame;
}

export function decodeRelayBinaryFrame(bytes: Buffer): { kind: number; id: string; data: Buffer } | null {
    if (bytes.length < 2 || bytes.length < 2 + bytes[1]) return null;
    const idEnd = 2 + bytes[1];
    return { kind: bytes[0], id: bytes.toString('utf8', 2, idEnd), data: bytes.subarray(idEnd) };
}

/**
 * A request body the relay is still streaming in (protocol 2). The local
 * fetch pulls from it; what it pulls is acknowledged so the relay sends more.
 */
interface StreamedBody {
    queue: Array<Buffer | undefined>;
    head: number;
    ended: boolean;
    failed: Error | null;
    wake: (() => void) | null;
    unacked: number;
}

interface TunneledRequest {
    id: string;
    method: string;
    path: string;
    headers: Record<string, string>;
    /** Protocol 1: the whole body, base64. */
    b?: string;
    /** Protocol 2: the body follows as HBODY frames, then `hreqend`. */
    stream?: boolean;
}

export class MobileRelayClient {
    private config: MobileRelayConfig;
    private ws: WebSocket | null = null;
    private state: MobileRelayState = 'stopped';
    private lastError: string | null = null;
    private connectedAt: number | null = null;
    private lastPhoneActivityAt: number | null = null;
    private stopped = true;
    private reconnectTimer: NodeJS.Timeout | null = null;
    private registerTimer: NodeJS.Timeout | null = null;
    private hedgeTimer: NodeJS.Timeout | null = null;
    private hedgeWs: WebSocket | null = null;
    private dialGen = 0;
    private reconnectDelay = RECONNECT_MIN_MS;
    private heartbeatTimer: NodeJS.Timeout | null = null;
    private watchdogTimer: NodeJS.Timeout | null = null;
    /** When the dial now in flight started; null once registered. */
    private dialStartedAt: number | null = null;
    private httpAborts = new Map<string, AbortController>();
    private localSockets = new Map<string, WebSocket>();
    /** Bridged localhost sockets not read while the relay socket is backed up (BRIDGE_HOLD_BYTES). */
    /** Bridged localhost sockets not being read, and why: 'relay' (socket backed up) and/or 'window' (stream out of credit). */
    private heldSockets = new Map<WebSocket, Set<'relay' | 'window'>>();
    private holdTimer: NodeJS.Timeout | null = null;
    /** Protocol 3: the relay's per-stream window (Infinity below 3). */
    private streamWindow = Infinity;
    /** Protocol 3: payload bytes sent per stream and not yet acknowledged. */
    private unacked = new Map<string, number>();
    /** Protocol 3: who waits for credit on a stream. */
    private creditWaiters = new Map<string, Array<() => void>>();
    private e2eResponders = new Map<string, RelayE2EResponder>();
    /** When each phone's E2E tunnel opened, for its lifetime in the log. */
    private tunnelOpenedAt = new Map<string, number>();
    private streamedBodies = new Map<string, StreamedBody>();
    /** Protocol of the current relay socket; 1 until `registered` says otherwise. */
    private proto = 1;

    constructor(config: MobileRelayConfig) {
        this.config = config;
    }

    getStatus(): MobileRelayStatus {
        return {
            state: this.state,
            lastError: this.lastError,
            connectedAt: this.connectedAt,
            activeTunnels: this.e2eResponders.size + this.localSockets.size,
            lastPhoneActivityAt: this.lastPhoneActivityAt,
        };
    }

    /** Relay protocol the current socket speaks (1 until registered). */
    getProtocol(): number {
        return this.proto;
    }

    private setState(state: MobileRelayState): void {
        if (this.state === state) return;
        this.state = state;
        // The retired codes' clients would only repeat the main one's story.
        if (!this.config.retired) relayLog(state === 'error' ? 'warn' : 'log', `state ${state}${this.lastError ? ` (${this.lastError})` : ''}`);
        try {
            this.config.onStateChange?.(this.getStatus());
        } catch (error) {
            relayLog('warn', 'onStateChange threw:', error);
        }
    }

    start(): void {
        this.stopped = false;
        this.startWatchdog();
        this.connect();
    }

    private startWatchdog(): void {
        if (this.watchdogTimer) return;
        this.watchdogTimer = setInterval(() => {
            if (this.stopped || this.state === 'connected' || this.state === 'replaced') return;
            if (this.dialStartedAt === null || Date.now() - this.dialStartedAt < DIAL_STUCK_MS) return;
            relayLog('warn', `Still not registered after ${Math.round((Date.now() - this.dialStartedAt) / 1000)} s; dialing again`);
            this.reconnect();
        }, WATCHDOG_INTERVAL_MS);
        this.watchdogTimer.unref?.();
    }

    /**
     * Dial in again now — the only way out of `replaced`, and a manual retry
     * for `error`. Any pending backoff timer is dropped; the reconnect is
     * deliberate, so the relay gives this desktop the session.
     */
    reconnect(): void {
        if (this.reconnectTimer) {
            clearTimeout(this.reconnectTimer);
            this.reconnectTimer = null;
        }
        this.reconnectDelay = RECONNECT_MIN_MS;
        this.stopped = false;
        this.startWatchdog();
        this.stopHeartbeat();
        this.clearDialHedge();
        this.dialGen++;
        if (this.ws) {
            const ws = this.ws;
            this.ws = null;
            try {
                ws.close(1000, 'Reconnecting');
            } catch {
                /* ignore */
            }
        }
        this.teardownTunnels();
        this.connectedAt = null;
        this.connect();
    }

    stop(): void {
        this.stopped = true;
        this.stopHeartbeat();
        this.clearRegisterTimer();
        this.clearDialHedge();
        this.dialGen++;
        if (this.watchdogTimer) {
            clearInterval(this.watchdogTimer);
            this.watchdogTimer = null;
        }
        this.dialStartedAt = null;
        if (this.reconnectTimer) {
            clearTimeout(this.reconnectTimer);
            this.reconnectTimer = null;
        }
        this.teardownTunnels();
        if (this.ws) {
            try {
                this.ws.close(1000, 'Relay disabled');
            } catch {
                /* ignore */
            }
            this.ws = null;
        }
        this.setState('stopped');
        this.connectedAt = null;
    }

    private connect(): void {
        if (this.stopped) return;
        this.dialStartedAt = Date.now();
        // A retry after a failure keeps showing that failure until the relay
        // registers us; flipping back to "Connecting…" hid why it kept failing.
        if (this.state !== 'error') this.setState('connecting');

        void this.computeTokenHash()
            .then(tokenHash => this.openSocket(tokenHash))
            .catch(error => this.onDisconnect(error instanceof Error ? error.message : String(error)));
    }

    /**
     * The DO/relay routing key. In E2E mode it is derived one-way from the
     * code (the relay can't recover the code); otherwise it stays sha256(code)
     * for backward compatibility with plain pairings.
     */
    private async computeTokenHash(): Promise<string> {
        if (this.config.e2eEncryption) {
            const routingToken = await deriveRoutingToken(this.config.connectCode);
            return createHash('sha256').update(routingToken).digest('hex');
        }
        return createHash('sha256').update(this.config.connectCode).digest('hex');
    }

    private clearDialHedge(): void {
        if (this.hedgeTimer) {
            clearTimeout(this.hedgeTimer);
            this.hedgeTimer = null;
        }
        if (this.hedgeWs) {
            const stale = this.hedgeWs;
            this.hedgeWs = null;
            try {
                stale.terminate();
            } catch {
                /* ignore */
            }
        }
    }

    private openSocket(tokenHash: string): void {
        if (this.stopped) return;
        this.clearDialHedge();
        const gen = ++this.dialGen;
        const base = this.config.serverUrl.replace(/\/+$/, '').replace(/^http/, 'ws');
        const target = `${base}/agent?th=${tokenHash}`;
        const createSocket = (): WebSocket => {
            // ?th= lets path-routed relays (the Cloudflare Workers edition)
            // pick the right tunnel before the register frame arrives. The
            // Node edition ignores it.
            // The relay is a public host — go through the configured proxy
            // like every other outbound request, or a proxied machine never
            // connects.
            const agent = getProxyNodeAgent(`${base}/agent`);
            return new WebSocket(target, { maxPayload: 256 * 1024 * 1024, ...(agent ? { agent } : {}) });
        };

        let primary: WebSocket;
        try {
            primary = createSocket();
        } catch (error) {
            this.onDisconnect(error instanceof Error ? error.message : String(error));
            return;
        }
        this.ws = primary;
        this.proto = 1;
        this.streamWindow = Infinity;
        let timedOut = false;
        let opened = false;
        const inFlight = new Set<WebSocket>([primary]);
        this.clearRegisterTimer();
        this.registerTimer = setTimeout(() => {
            this.registerTimer = null;
            if (this.dialGen !== gen) return;
            timedOut = true;
            relayLog('warn', REGISTER_TIMEOUT_MESSAGE);
            this.clearDialHedge();
            // terminate() fires 'close', which schedules the reconnect.
            for (const s of [...inFlight]) {
                try {
                    s.terminate();
                } catch {
                    /* ignore */
                }
            }
            if (this.ws && !inFlight.has(this.ws)) {
                try {
                    this.ws.terminate();
                } catch {
                    /* ignore */
                }
            }
        }, REGISTER_TIMEOUT_MS);
        this.registerTimer.unref?.();

        const attach = (ws: WebSocket, isHedge: boolean) => {
            ws.on('open', () => {
                if (this.stopped || this.dialGen !== gen || opened) {
                    inFlight.delete(ws);
                    try {
                        ws.close(1000, 'Hedge lost');
                    } catch {
                        /* ignore */
                    }
                    return;
                }
                opened = true;
                this.hedgeWs = null;
                this.ws = ws;
                if (this.hedgeTimer) {
                    clearTimeout(this.hedgeTimer);
                    this.hedgeTimer = null;
                }
                for (const other of [...inFlight]) {
                    if (other !== ws) {
                        inFlight.delete(other);
                        try {
                            other.terminate();
                        } catch {
                            /* ignore */
                        }
                    }
                }
                if (isHedge) {
                    relayLog('log', 'hedged relay dial opened first; using second socket');
                }
                this.startHeartbeat(ws);
                this.send({
                    t: 'register',
                    tokenHash,
                    name: this.config.deviceName || 'Alma Desktop',
                    key: this.config.registrationKey || undefined,
                    proto: RELAY_PROTOCOL,
                });
            });

            ws.on('message', (data, isBinary) => {
                if (this.ws !== ws) return;
                if (isBinary) {
                    const bytes = Buffer.isBuffer(data) ? data : Array.isArray(data) ? Buffer.concat(data) : Buffer.from(data);
                    this.handleBinaryFrame(bytes);
                    return;
                }
                let frame: Record<string, unknown>;
                try {
                    frame = JSON.parse(data.toString());
                } catch {
                    return;
                }
                this.handleFrame(frame as { t: string } & Record<string, unknown>);
            });

            ws.on('close', (code, reason) => {
                inFlight.delete(ws);
                if (this.hedgeWs === ws) this.hedgeWs = null;
                if (this.dialGen !== gen) return;
                if (!opened) {
                    if (inFlight.size > 0) return; // sibling dial still attempting
                    if (this.hedgeTimer) {
                        clearTimeout(this.hedgeTimer);
                        this.hedgeTimer = null;
                    }
                    this.ws = null;
                    this.stopHeartbeat();
                    this.clearRegisterTimer();
                    if (timedOut) {
                        this.onDisconnect(REGISTER_TIMEOUT_MESSAGE);
                        return;
                    }
                    this.onDisconnect(code === 1000 ? null : `Relay connection closed (${code}${reason?.length ? `: ${reason}` : ''})`);
                    return;
                }
                if (this.ws !== ws) return;
                this.ws = null;
                this.stopHeartbeat();
                this.clearRegisterTimer();
                if (code === RELAY_CLOSE_REPLACED) {
                    this.onReplaced();
                    return;
                }
                if (timedOut) {
                    this.onDisconnect(REGISTER_TIMEOUT_MESSAGE);
                    return;
                }
                this.onDisconnect(code === 1000 ? null : `Relay connection closed (${code}${reason?.length ? `: ${reason}` : ''})`);
            });

            ws.on('error', error => {
                if (this.dialGen !== gen) return;
                if (opened && this.ws !== ws) return;
                this.lastError = error instanceof Error ? error.message : String(error);
            });
        };

        attach(primary, false);

        if (process.env.ALMA_NO_RELAY_DIAL_HEDGE !== '1') {
            this.hedgeTimer = setTimeout(() => {
                this.hedgeTimer = null;
                if (this.stopped || this.dialGen !== gen || opened || timedOut) return;
                try {
                    const second = createSocket();
                    this.hedgeWs = second;
                    inFlight.add(second);
                    attach(second, true);
                } catch {
                    /* keep waiting on primary */
                }
            }, DIAL_HEDGE_MS);
            this.hedgeTimer.unref?.();
        }
    }

    private startHeartbeat(ws: WebSocket): void {
        this.stopHeartbeat();
        let missed = -1; // beats since the last ping went out unanswered; -1 = none pending
        const alive = () => {
            missed = -1;
        };
        // Anything from the relay shows it is there.
        ws.on('pong', alive);
        ws.on('message', alive);
        this.heartbeatTimer = setInterval(() => {
            if (this.ws !== ws || ws.readyState !== WebSocket.OPEN) return;
            if (missed >= 0) {
                missed++;
                const backedUp = ws.bufferedAmount > 0;
                if (!backedUp || missed >= BACKED_UP_MISSED_BEATS) {
                    relayLog('warn', `Relay stopped answering pings${backedUp ? ` with ${ws.bufferedAmount} bytes stuck` : ''}; reconnecting`);
                    // terminate() fires 'close' (1006), which schedules the reconnect.
                    ws.terminate();
                } else if (missed === 1) {
                    relayLog('warn', `Relay is not reading (${ws.bufferedAmount} bytes waiting); holding on`);
                }
                return;
            }
            missed = 0;
            try {
                ws.ping();
            } catch (error) {
                // The socket is already failing; its 'close' drives the reconnect.
                this.lastError = error instanceof Error ? error.message : String(error);
            }
        }, HEARTBEAT_INTERVAL_MS);
        this.heartbeatTimer.unref?.();
    }

    private clearRegisterTimer(): void {
        if (this.registerTimer) {
            clearTimeout(this.registerTimer);
            this.registerTimer = null;
        }
    }

    private stopHeartbeat(): void {
        if (this.heartbeatTimer) {
            clearInterval(this.heartbeatTimer);
            this.heartbeatTimer = null;
        }
    }

    /** Another desktop registered this pairing: stand down, don't fight back. */
    private onReplaced(): void {
        this.teardownTunnels();
        this.connectedAt = null;
        if (this.stopped) {
            this.setState('stopped');
            return;
        }
        this.lastError = REPLACED_MESSAGE;
        relayLog('warn', `${REPLACED_MESSAGE}; staying disconnected until reconnect()`);
        this.setState('replaced');
    }

    private onDisconnect(error: string | null): void {
        const hadActiveTunnels = this.e2eResponders.size > 0;
        const wasHealthy = this.connectedAt !== null && Date.now() - this.connectedAt >= HEALTHY_SESSION_MS;
        this.clearDialHedge();
        this.teardownTunnels();
        this.connectedAt = null;
        if (error) {
            this.lastError = error;
            this.setState('error');
        }
        if (this.stopped) {
            this.setState('stopped');
            return;
        }
        if (this.state !== 'error') this.setState('connecting');
        const fast = hadActiveTunnels && wasHealthy && process.env.ALMA_NO_RELAY_FAST_RECONNECT !== '1';
        const delay = fast ? Math.min(this.reconnectDelay, FAST_PARKED_RECONNECT_MS) : this.reconnectDelay;
        this.reconnectTimer = setTimeout(() => {
            this.reconnectTimer = null;
            this.connect();
        }, delay);
        this.reconnectDelay = fast
            ? Math.max(FAST_PARKED_RECONNECT_MS * 2, RECONNECT_MIN_MS / 2)
            : Math.min(this.reconnectDelay * 2, RECONNECT_MAX_MS);
    }

    private tunnelAge(id: string): string {
        const at = this.tunnelOpenedAt.get(id);
        return at === undefined ? '?' : `${Math.round((Date.now() - at) / 1000)}s`;
    }

    private tunnelAges(): string {
        return [...this.e2eResponders.keys()].map(id => `${id.slice(0, 8)} ${this.tunnelAge(id)}`).sort().join(', ');
    }

    private teardownTunnels(): void {
        for (const controller of this.httpAborts.values()) controller.abort();
        this.httpAborts.clear();
        for (const socket of this.localSockets.values()) {
            try {
                socket.close();
            } catch {
                /* ignore */
            }
        }
        this.localSockets.clear();
        this.releaseHeld(true);
        this.unacked.clear();
        for (const waiters of this.creditWaiters.values()) for (const wake of waiters) wake();
        this.creditWaiters.clear();
        for (const socket of [...this.heldSockets.keys()]) this.releaseSocket(socket, 'window');
        if (this.e2eResponders.size > 0) {
            relayLog('warn', `relay: ${this.e2eResponders.size} phone tunnel(s) end with this relay link (${this.tunnelAges()})`);
        }
        for (const responder of this.e2eResponders.values()) responder.destroy();
        this.e2eResponders.clear();
        this.tunnelOpenedAt.clear();
        for (const body of this.streamedBodies.values()) this.failStreamedBody(body, 'Relay connection lost');
        this.streamedBodies.clear();
    }

    private send(frame: Record<string, unknown>): void {
        if (this.ws && this.ws.readyState === WebSocket.OPEN) {
            this.ws.send(JSON.stringify(frame));
        }
    }

    /** Response body bytes for one tunneled HTTP request. */
    private sendHttpChunk(id: string, bytes: Uint8Array): void {
        this.spend(id, bytes.byteLength);
        if (this.proto >= 2) this.sendBinary(BIN.HCHUNK, id, bytes);
        else this.send({ t: 'hchunk', id, b: Buffer.from(bytes.buffer, bytes.byteOffset, bytes.byteLength).toString('base64') });
    }

    /** One WebSocket message to the phone on bridged socket `id`. */
    private sendSocketMessage(id: string, data: string | Uint8Array): void {
        this.spend(id, typeof data === 'string' ? Buffer.byteLength(data) : data.byteLength);
        if (this.proto >= 2) this.sendBinary(typeof data === 'string' ? BIN.WTEXT : BIN.WBIN, id, data);
        else if (typeof data === 'string') this.send({ t: 'wmsg', id, s: data });
        else this.send({ t: 'wmsg', id, b: Buffer.from(data.buffer, data.byteOffset, data.byteLength).toString('base64') });
    }

    private sendBinary(kind: number, id: string, payload: string | Uint8Array): void {
        if (this.ws && this.ws.readyState === WebSocket.OPEN) {
            this.ws.send(encodeRelayBinaryFrame(kind, id, payload), { binary: true });
        }
    }

    private handleBinaryFrame(bytes: Buffer): void {
        const frame = decodeRelayBinaryFrame(bytes);
        if (!frame) return;
        switch (frame.kind) {
            case BIN.HBODY: {
                const body = this.streamedBodies.get(frame.id);
                if (!body || body.ended || body.failed) return;
                this.lastPhoneActivityAt = Date.now();
                body.queue.push(frame.data);
                body.wake?.();
                break;
            }
            case BIN.WBIN:
                this.onPhoneSocketMessage(frame.id, new Uint8Array(frame.data));
                break;
            case BIN.WTEXT:
                this.onPhoneSocketMessage(frame.id, frame.data.toString('utf8'));
                break;
        }
    }

    private failStreamedBody(body: StreamedBody, message: string): void {
        if (body.ended || body.failed) return;
        body.failed = new Error(message);
        body.wake?.();
    }

    /**
     * The body of a protocol-2 request as a stream the local fetch pulls
     * from. Bytes are acknowledged as fetch takes them, so a slow local
     * handler slows the phone's upload instead of piling up in memory.
     */
    private openStreamedBody(id: string): ReadableStream<Uint8Array> {
        const body: StreamedBody = { queue: [], head: 0, ended: false, failed: null, wake: null, unacked: 0 };
        this.streamedBodies.set(id, body);
        const ack = () => {
            if (body.unacked > 0 && this.streamedBodies.get(id) === body) this.send({ t: 'hack', id, n: body.unacked });
            body.unacked = 0;
        };
        return new ReadableStream<Uint8Array>(
            {
                pull: async controller => {
                    while (body.head >= body.queue.length && !body.ended && !body.failed) {
                        await new Promise<void>(resolve => {
                            body.wake = resolve;
                        });
                        body.wake = null;
                    }
                    if (body.failed) {
                        controller.error(body.failed);
                        return;
                    }
                    if (body.head < body.queue.length) {
                        const chunk = body.queue[body.head]!;
                        body.queue[body.head++] = undefined;
                        if (body.head === body.queue.length) {
                            body.queue.length = 0;
                            body.head = 0;
                        } else if (body.head >= 64 && body.head * 2 >= body.queue.length) {
                            body.queue = body.queue.slice(body.head);
                            body.head = 0;
                        }
                        controller.enqueue(new Uint8Array(chunk.buffer, chunk.byteOffset, chunk.byteLength));
                        body.unacked += chunk.byteLength;
                        if (body.unacked >= BODY_ACK_BYTES || body.head >= body.queue.length) ack();
                        return;
                    }
                    controller.close();
                },
                cancel: () => {
                    body.failed = new Error('Request body cancelled');
                    body.queue.length = 0;
                    body.head = 0;
                },
            },
            { highWaterMark: 0 }
        );
    }

    /**
     * Ask the relay to deliver APNs notifications to the phone(s) paired
     * with this desktop. The relay, not the desktop, talks to Apple: the
     * signing key lives there. Returns false when the tunnel is down —
     * the caller must not queue; a stale "reply finished" push delivered an
     * hour later is worse than none.
     */
    push(frame: MobilePushFrame): boolean {
        if (this.state !== 'connected' || !this.ws || this.ws.readyState !== WebSocket.OPEN) return false;
        this.ws.send(JSON.stringify(frame));
        return true;
    }

    /** Protocol 3: `n` payload bytes went out on stream `id`. */
    private spend(id: string, n: number): void {
        if (this.streamWindow === Infinity || n <= 0) return;
        this.unacked.set(id, (this.unacked.get(id) ?? 0) + n);
    }

    /** Protocol 3: whether stream `id` may send more (always below 3). */
    private hasCredit(id: string): boolean {
        return (this.unacked.get(id) ?? 0) < this.streamWindow;
    }

    /** Resolves once stream `id` may send more, or the stream or connection is gone. */
    private waitForCredit(id: string): Promise<void> {
        if (this.hasCredit(id)) return Promise.resolve();
        return new Promise(resolve => {
            const waiters = this.creditWaiters.get(id) ?? [];
            waiters.push(resolve);
            this.creditWaiters.set(id, waiters);
        });
    }

    private onAck(id: string, n: number): void {
        const unacked = this.unacked.get(id);
        if (unacked === undefined || !(n > 0)) return;
        this.unacked.set(id, Math.max(0, unacked - n));
        if (!this.hasCredit(id)) return;
        const waiters = this.creditWaiters.get(id);
        this.creditWaiters.delete(id);
        for (const wake of waiters ?? []) wake();
    }

    /** A stream ended: forget its credit and let whoever waits on it go. */
    private forgetStream(id: string): void {
        this.unacked.delete(id);
        const waiters = this.creditWaiters.get(id);
        this.creditWaiters.delete(id);
        for (const wake of waiters ?? []) wake();
    }

    /**
     * After a bridged localhost socket's message went to the phone on stream
     * `id`: stop reading it while the relay socket is backed up, or (protocol
     * 3) while that stream is out of credit.
     */
    private holdBridged(socket: WebSocket, id: string): void {
        const ws = this.ws;
        if (ws && ws.readyState === WebSocket.OPEN && ws.bufferedAmount > BRIDGE_HOLD_BYTES && this.holdSocket(socket, 'relay')) {
            this.holdTimer ??= setInterval(() => this.releaseHeld(false), BRIDGE_POLL_MS);
        }
        if (!this.hasCredit(id) && this.holdSocket(socket, 'window')) {
            void this.waitForCredit(id).then(() => this.releaseSocket(socket, 'window'));
        }
    }

    /** Pause `socket` for `why`; false if it was already held for that. */
    private holdSocket(socket: WebSocket, why: 'relay' | 'window'): boolean {
        let reasons = this.heldSockets.get(socket);
        if (reasons?.has(why)) return false;
        if (!reasons) {
            reasons = new Set();
            this.heldSockets.set(socket, reasons);
            socket.pause();
        }
        reasons.add(why);
        return true;
    }

    /** Drop one reason to hold `socket`; it is read again when none is left. */
    private releaseSocket(socket: WebSocket, why: 'relay' | 'window'): void {
        const reasons = this.heldSockets.get(socket);
        if (!reasons?.delete(why) || reasons.size) return;
        this.heldSockets.delete(socket);
        try {
            socket.resume();
        } catch {
            /* closed */
        }
    }

    /** Release what the relay socket's backlog held, once it is down to BRIDGE_RELEASE_BYTES (or `force`). */
    private releaseHeld(force: boolean): void {
        const ws = this.ws;
        if (!force && ws && ws.readyState === WebSocket.OPEN && ws.bufferedAmount > BRIDGE_RELEASE_BYTES) return;
        for (const socket of [...this.heldSockets.keys()]) this.releaseSocket(socket, 'relay');
        if (this.holdTimer) {
            clearInterval(this.holdTimer);
            this.holdTimer = null;
        }
    }

    private async waitForDrain(limit = BACKPRESSURE_LIMIT): Promise<void> {
        while (this.ws && this.ws.readyState === WebSocket.OPEN && this.ws.bufferedAmount > limit) {
            await new Promise(resolve => setTimeout(resolve, 50));
        }
    }

    private handleFrame(frame: { t: string } & Record<string, unknown>): void {
        switch (frame.t) {
            case 'registered': {
                const proto = Math.floor(Number(frame.proto));
                this.proto = proto >= 2 ? Math.min(proto, RELAY_PROTOCOL) : 1;
                const window = Number(frame.window);
                this.streamWindow = this.proto >= 3 && Number.isFinite(window) && window > 0 ? Math.max(MIN_STREAM_WINDOW, window) : Infinity;
                this.clearRegisterTimer();
                this.dialStartedAt = null;
                this.lastError = null;
                this.connectedAt = Date.now();
                this.setState('connected');
                this.reconnectDelay = RECONNECT_MIN_MS;
                relayLog('log', 'Connected to relay server');
                break;
            }
            case 'ack':
                this.onAck(String(frame.id), Number(frame.n));
                break;
            case 'error':
                // The relay's own reason outranks the timeout's guess.
                this.clearRegisterTimer();
                this.lastError = String(frame.message || 'Relay error');
                this.setState('error');
                relayLog('error', 'Relay rejected connection:', this.lastError);
                break;
            case 'hreq':
                // In E2E mode every phone request travels inside the encrypted
                // tunnel. A plaintext request can only come from the relay
                // itself (it holds this socket and knows the routing token, not
                // the code), so serving it would hand the relay operator the
                // local API and defeat the encryption.
                if (this.config.e2eEncryption) {
                    const id = String(frame.id);
                    // (A streamed body that follows is dropped: no reader for it.)
                    this.send({ t: 'hres', id, status: 403, headers: { 'content-type': 'text/plain; charset=utf-8' } });
                    this.sendHttpChunk(id, Buffer.from(E2E_ONLY_MESSAGE));
                    this.send({ t: 'hend', id });
                    this.forgetStream(id);
                    break;
                }
                this.lastPhoneActivityAt = Date.now();
                void this.handleHttpRequest(frame as unknown as TunneledRequest);
                break;
            case 'hreqend': {
                const body = this.streamedBodies.get(String(frame.id));
                if (body && !body.failed) {
                    body.ended = true;
                    body.wake?.();
                }
                break;
            }
            case 'pushed':
                this.config.onPushResult?.(frame as unknown as MobilePushResultFrame);
                break;
            case 'hcancel': {
                const body = this.streamedBodies.get(String(frame.id));
                if (body) {
                    this.streamedBodies.delete(String(frame.id));
                    this.failStreamedBody(body, 'Request cancelled by the phone');
                }
                const controller = this.httpAborts.get(String(frame.id));
                if (controller) {
                    this.httpAborts.delete(String(frame.id));
                    controller.abort();
                }
                this.forgetStream(String(frame.id));
                break;
            }
            case 'wopen': {
                this.lastPhoneActivityAt = Date.now();
                const id = String(frame.id);
                const path = String(frame.path || '/');
                if (path === E2E_TUNNEL_PATH || path.startsWith(`${E2E_TUNNEL_PATH}?`)) {
                    this.openE2EResponder(id);
                } else if (this.config.e2eEncryption) {
                    // Same rule as plaintext hreq above: only the E2E tunnel.
                    this.send({ t: 'werr', id, message: E2E_ONLY_MESSAGE });
                } else {
                    this.handleSocketOpen(id, path);
                }
                break;
            }
            case 'wmsg': {
                const id = String(frame.id);
                if (typeof frame.s === 'string') this.onPhoneSocketMessage(id, frame.s);
                else if (typeof frame.b === 'string') this.onPhoneSocketMessage(id, new Uint8Array(Buffer.from(frame.b, 'base64')));
                break;
            }
            case 'wclose': {
                const id = String(frame.id);
                this.forgetStream(id);
                const responder = this.e2eResponders.get(id);
                if (responder) {
                    this.e2eResponders.delete(id);
                    // The phone's side of a drop is in its own report
                    // (link-drops.ts); this is when the relay told the Mac.
                    const reason = typeof frame.reason === 'string' && frame.reason ? ` ${frame.reason}` : '';
                    relayLog('log', `relay: phone tunnel ${id.slice(0, 8)} closed after ${this.tunnelAge(id)} (code ${Number(frame.code) || 0}${reason}); ${this.e2eResponders.size} open`);
                    this.tunnelOpenedAt.delete(id);
                    responder.destroy();
                    return;
                }
                const socket = this.localSockets.get(id);
                if (!socket) return;
                this.localSockets.delete(id);
                try {
                    socket.close();
                } catch {
                    /* ignore */
                }
                break;
            }
        }
    }

    /** A phone's WebSocket message, from a JSON `wmsg` or a binary frame. */
    private onPhoneSocketMessage(id: string, data: string | Uint8Array): void {
        this.lastPhoneActivityAt = Date.now();
        const responder = this.e2eResponders.get(id);
        if (responder) {
            // Preserve the text/binary split so the responder can tell
            // handshake JSON (string) from AEAD frames (bytes).
            responder.onMessage(data);
            return;
        }
        const socket = this.localSockets.get(id);
        if (!socket) {
            // A phone socket bridged to an earlier connection of ours
            // (we reconnected; its responder is gone). Dropping its
            // frames left the phone waiting out a 45 s timeout on
            // every request while its pings to the edge kept the
            // tunnel "alive". Closing it makes the phone redial now.
            this.send({ t: 'wclose', id, code: UNKNOWN_TUNNEL_CLOSE, reason: 'Unknown tunnel; reconnect' });
            return;
        }
        if (socket.readyState !== WebSocket.OPEN) return;
        socket.send(data);
    }

    private openE2EResponder(id: string): void {
        if (!this.config.e2eEncryption) {
            // A plain pairing must never expose a decrypting endpoint.
            this.send({ t: 'werr', id, message: 'E2E not enabled on this desktop' });
            return;
        }
        const responder = new RelayE2EResponder({
            code: this.config.connectCode,
            localPort: this.config.localPort,
            send: data => this.sendSocketMessage(id, data),
            drain: async () => {
                await this.waitForDrain(E2E_BACKPRESSURE_LIMIT);
                await this.waitForCredit(id);
            },
            hold: socket => this.holdBridged(socket, id),
            lan: this.config.lan,
            retired: this.config.retired,
            onError: message => relayLog('error', 'E2E tunnel error:', message),
        });
        this.e2eResponders.set(id, responder);
        this.tunnelOpenedAt.set(id, Date.now());
        relayLog('log', `relay: phone tunnel ${id.slice(0, 8)} opened; ${this.e2eResponders.size} open`);
        // The tunnel "socket" is ready immediately (there's no localhost WS to
        // wait on). Tell the relay so it flushes the phone's queued handshake.
        this.send({ t: 'wopened', id });
    }

    private async handleHttpRequest(req: TunneledRequest): Promise<void> {
        const { id } = req;
        const controller = new AbortController();
        this.httpAborts.set(id, controller);
        const method = (req.method || 'GET').toUpperCase();
        const hasBody = method !== 'GET' && method !== 'HEAD';
        // Open the stream before anything awaits: body frames follow `hreq` at once.
        const streamed = req.stream && hasBody ? this.openStreamedBody(id) : null;

        try {
            mustBeLocalPath(req.path);
            const headers: Record<string, string> = {};
            for (const [key, value] of Object.entries(req.headers || {})) {
                const k = key.toLowerCase();
                if (k === 'host' || k === 'connection' || k === 'content-length' || k === 'accept-encoding') continue;
                // A page's origin is the relay's here, which the local API refuses
                // (origin-guard.ts); the tunnel is what lets it in.
                if (k === 'origin' || k === 'sec-fetch-site') continue;
                if (typeof value === 'string') headers[k] = value;
            }
            // Identity keeps the backend's content-length valid end-to-end.
            headers['accept-encoding'] = 'identity';

            const body = !hasBody ? undefined : (streamed ?? (req.b ? Buffer.from(req.b, 'base64') : undefined));

            const response = await fetch(`http://127.0.0.1:${this.config.localPort}${req.path}`, {
                method,
                headers,
                body,
                signal: controller.signal,
                redirect: 'manual',
                // A stream body needs half duplex (Node's fetch insists).
                ...(streamed ? { duplex: 'half' } : {}),
            } as RequestInit);

            const resHeaders: Record<string, string> = {};
            response.headers.forEach((value, key) => {
                const k = key.toLowerCase();
                if (k === 'connection' || k === 'keep-alive' || k === 'transfer-encoding') return;
                resHeaders[k] = value;
            });

            this.send({ t: 'hres', id, status: response.status, headers: resHeaders });

            if (response.body) {
                const reader = response.body.getReader();
                for (;;) {
                    const { done, value } = await reader.read();
                    if (done) break;
                    if (!this.httpAborts.has(id)) return; // cancelled mid-stream
                    for (let offset = 0; offset < value.length; offset += CHUNK_SIZE) {
                        await this.waitForDrain();
                        await this.waitForCredit(id);
                        if (!this.httpAborts.has(id)) return;
                        this.sendHttpChunk(id, value.subarray(offset, offset + CHUNK_SIZE));
                    }
                }
            }
            this.send({ t: 'hend', id });
        } catch (error) {
            if (!controller.signal.aborted) {
                const message = relayErrorMessage(error);
                relayLog('warn', `request ${id} failed: ${message}`);
                this.send({ t: 'herr', id, message });
            }
        } finally {
            this.httpAborts.delete(id);
            this.forgetStream(id);
            if (streamed) {
                const body = this.streamedBodies.get(id);
                this.streamedBodies.delete(id);
                // Answered before reading it all: the relay discards the rest.
                if (body) this.failStreamedBody(body, 'Request finished');
            }
        }
    }

    private handleSocketOpen(id: string, path: string): void {
        let socket: WebSocket;
        try {
            mustBeLocalPath(path);
            socket = new WebSocket(`ws://127.0.0.1:${this.config.localPort}${path}`);
        } catch (error) {
            this.send({ t: 'werr', id, message: error instanceof Error ? error.message : String(error) });
            return;
        }
        this.localSockets.set(id, socket);

        socket.on('open', () => {
            this.send({ t: 'wopened', id });
        });

        socket.on('message', (data, isBinary) => {
            const bytes = Buffer.isBuffer(data) ? data : Array.isArray(data) ? Buffer.concat(data) : Buffer.from(data);
            this.sendSocketMessage(id, isBinary ? bytes : bytes.toString('utf8'));
            this.holdBridged(socket, id);
        });

        socket.on('close', (code, reason) => {
            this.forgetStream(id);
            if (this.localSockets.has(id)) {
                this.localSockets.delete(id);
                this.send({ t: 'wclose', id, code, reason: reason?.toString() });
            }
        });

        socket.on('error', error => {
            if (this.localSockets.has(id) && socket.readyState === WebSocket.CONNECTING) {
                this.localSockets.delete(id);
                this.send({ t: 'werr', id, message: error instanceof Error ? error.message : String(error) });
            }
        });
    }
}

/** Generate a new 256-bit connect code (base64url, 43 chars). */
export function generateConnectCode(): string {
    return randomBytes(32).toString('base64url');
}

/**
 * The mobileRelay settings a backup import leaves: the backup's relay settings, never its pairing.
 * The relay serves one computer per code, so a code carried over from the backup's computer made
 * the two take the phone from each other (Discord: Freedom). This computer keeps its own code and
 * retired codes; with none, a backup's code is replaced by a fresh one.
 */
export function importedRelay(stored: unknown, imported: unknown): unknown {
    if (!imported || typeof imported !== 'object' || Array.isArray(imported)) return imported;
    const out: Record<string, unknown> = { ...(imported as Record<string, unknown>) };
    const cur = stored && typeof stored === 'object' ? (stored as Record<string, unknown>) : null;
    if (cur && typeof cur.connectCode === 'string' && cur.connectCode) {
        for (const k of ['connectCode', 'retiredCodes']) {
            if (k in cur) out[k] = cur[k];
            else delete out[k];
        }
        return out;
    }
    delete out.retiredCodes;
    if (typeof out.connectCode === 'string' && out.connectCode) out.connectCode = generateConnectCode();
    return out;
}
