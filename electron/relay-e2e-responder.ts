// Desktop-side (responder) of the relay E2E channel.
//
// One responder per encrypted tunnel socket. It completes the authenticated
// handshake, then decrypts the phone's inner frames and proxies them to the
// local Express API on 127.0.0.1:<port> — the same request/response and
// WebSocket multiplexing the relay does in the clear, but here it happens
// end-to-end so the relay only ever sees ciphertext.
//
// Transport: `send`/`onMessage` carry Uint8Array (AEAD data) or string
// (handshake JSON). MobileRelayClient wraps these into the relay's `wmsg`
// frames on the bridged tunnel socket.

import WebSocket from 'ws';
import { createHash } from 'node:crypto';
import { promisify } from 'node:util';
import { constants as zlibConstants, gzip } from 'node:zlib';
import { ResponseWindow } from './relay-response-window';
import { relayErrorMessage } from './relay-error-chain';
import { relayLog } from './mobile-relay-log';
import { E2ESession } from '../shared/lib/relayE2E/session';
import { HANDOFF_APPROVAL_PATH, HANDOFF_APPROVAL_WS_PATH } from '../shared/lib/handoffApprovals';
import { handleHandoffApprovalRequest } from './handoffApprovalEndpoint';
import { goToolApprovalBase, subscribeToolApprovals } from './tool-approval';
import { HANDOFF_QUESTION_PATH, HANDOFF_QUESTION_WS_PATH } from '../shared/lib/handoffQuestions';
import { handleHandoffQuestionRequest } from './handoffQuestionEndpoint';
import { goUserQuestionBase, subscribeUserQuestions } from './user-question';

/**
 * Refuses a tunneled path that does not begin with a slash: joined to the
 * local server's address, it can name another one.
 */
export function mustBeLocalPath(path: unknown): void {
    if (typeof path !== 'string' || !path.startsWith('/')) throw new Error('Bad path');
}

/**
 * The server that holds what a handoff path lists and answers, when it is not
 * this process: with ALMA_GO_TOOL_APPROVAL_URL / ALMA_GO_QUESTIONS_URL the Go
 * server owns those cards and serves the routes and sockets itself, and this
 * process's lists stay empty. null: answer in-process (Node owns them), or not
 * a handoff path.
 */
function handoffOwner(path: string): string | null {
    if (path === HANDOFF_APPROVAL_PATH || path === HANDOFF_APPROVAL_WS_PATH) return goToolApprovalBase();
    if (path === HANDOFF_QUESTION_PATH || path === HANDOFF_QUESTION_WS_PATH) return goUserQuestionBase();
    return null;
}

/**
 * Response bodies go to the phone in frames this big. The phone tears the
 * tunnel down when no frame arrives within 10 s of a heartbeat ping, and a
 * frame only counts once it has fully arrived, so a 256 KB frame (~350 KB
 * sealed) on a slow cellular downlink killed the tunnel halfway through a long
 * thread's history (Discord report). Small frames keep proving progress.
 */
const CHUNK_SIZE = 32 * 1024;
/** Answered here, not proxied: the LAN-direct candidates ({ port, hosts } or null). See lan-direct-server.ts. */
const LAN_INFO_PATH = '/__alma_lan__';
/** A streamed body is acknowledged once this much has been taken in (or the queue runs dry). */
const BODY_ACK_BYTES = 256 * 1024;
/** Answered in-process from a whole body; a streamed body for them is gathered first, up to this. */
const SMALL_BODY_LIMIT = 64 * 1024;

const gzipAsync = promisify(gzip);
/** The request header a phone sends to take a whole answer gzipped. */
export const GZIP_REQUEST_HEADER = 'x-alma-gzip';
/** Opts a GET/HEAD response into weak-ETag 304 short-circuiting. */
export const ETAG_REQUEST_HEADER = 'x-alma-etag';
/** Below this an answer goes as it is: the saving wouldn't pay for the work. */
const GZIP_MIN_BYTES = 2 * 1024;
/** Above this it goes as it is too: it is read whole before it is packed. */
const GZIP_MAX_BYTES = 64 * 1024 * 1024;
const ETAG_MIN_BYTES = 512;
const ETAG_MAX_BYTES = 8 * 1024 * 1024;
const DELTA_COALESCE_WINDOW_MS = 32;
const DELTA_COALESCE_MAX_BYTES = 16 * 1024;

function supportsWeakETag(headers: Record<string, string>): boolean {
    if (headers['etag'] || headers['content-encoding']) return false;
    const length = Number(headers['content-length']);
    if (!Number.isFinite(length) || length < ETAG_MIN_BYTES || length > ETAG_MAX_BYTES) return false;
    const type = (headers['content-type'] ?? '').toLowerCase();
    if (type.startsWith('text/event-stream')) return false;
    return type.startsWith('application/json') || type.startsWith('text/');
}

function weakETag(raw: Buffer): string {
    return `W/"${createHash('sha256').update(raw).digest('hex').slice(0, 24)}"`;
}

function etagMatches(ifNoneMatch: string | undefined, tag: string): boolean {
    if (!ifNoneMatch) return false;
    const bare = tag.startsWith('W/') ? tag.slice(2) : tag;
    for (const part of ifNoneMatch.split(',')) {
        const p = part.trim();
        if (p === '*' || p === tag || (p.startsWith('W/') ? p.slice(2) : p) === bare) return true;
    }
    return false;
}

class ThreadDeltaCoalescer {
    private threadId = '';
    private messageId = '';
    private timestamp = '';
    private deltas: unknown[] = [];
    private firstRaw: string | null = null;
    private approxLen = 0;
    private timer: ReturnType<typeof setTimeout> | null = null;
    private closed = false;

    constructor(private readonly emit: (text: string) => void) {}

    push(text: string): void {
        if (this.closed) return;
        if (!text.startsWith('{"type":"message_delta"')) {
            this.flush();
            this.emit(text);
            return;
        }
        let parsed: { type?: string; timestamp?: string; data?: { threadId?: string; messageId?: string; deltas?: unknown[] } };
        try {
            parsed = JSON.parse(text);
        } catch {
            this.flush();
            this.emit(text);
            return;
        }
        const tid = parsed.data?.threadId;
        const mid = parsed.data?.messageId;
        const ds = parsed.data?.deltas;
        if (parsed.type !== 'message_delta' || !tid || !mid || !Array.isArray(ds) || ds.length === 0) {
            this.flush();
            this.emit(text);
            return;
        }
        if (this.deltas.length > 0 && (this.threadId !== tid || this.messageId !== mid)) {
            this.flush();
        }
        if (this.deltas.length === 0) this.firstRaw = text;
        else this.firstRaw = null;
        this.threadId = tid;
        this.messageId = mid;
        if (parsed.timestamp) this.timestamp = parsed.timestamp;
        for (const d of ds) this.deltas.push(d);
        this.approxLen += text.length;
        if (this.approxLen >= DELTA_COALESCE_MAX_BYTES) {
            this.flush();
        } else if (!this.timer) {
            this.timer = setTimeout(() => this.flush(), DELTA_COALESCE_WINDOW_MS);
        }
    }

    flush(): void {
        if (this.timer) {
            clearTimeout(this.timer);
            this.timer = null;
        }
        if (this.deltas.length === 0) return;
        const out =
            this.firstRaw ??
            JSON.stringify({
                type: 'message_delta',
                data: { threadId: this.threadId, messageId: this.messageId, deltas: this.deltas },
                ...(this.timestamp ? { timestamp: this.timestamp } : {}),
            });
        this.threadId = '';
        this.messageId = '';
        this.timestamp = '';
        this.deltas = [];
        this.firstRaw = null;
        this.approxLen = 0;
        this.emit(out);
    }

    close(): void {
        this.closed = true;
        this.flush();
    }
}

/**
 * Whether an answer is packed for a phone that asked (`x-alma-gzip: 1`):
 * nothing goes through the tunnel compressed, and a Herdr chat page of 60
 * turns is 0.5 MB of JSON that gzip makes a fifth of — on a slow network the
 * phone waited for all of it, and a big tab timed out (Discord: Sloan). Only
 * an answer with a known length, JSON or text, and not already encoded: a
 * stream (events, a live body) has to arrive as it is written.
 */
export function gzipsAnswer(asked: boolean, headers: Record<string, string>): boolean {
    if (!asked || headers['content-encoding']) return false;
    const length = Number(headers['content-length']);
    if (!Number.isFinite(length) || length < GZIP_MIN_BYTES || length > GZIP_MAX_BYTES) return false;
    const type = (headers['content-type'] ?? '').toLowerCase();
    if (type.startsWith('text/event-stream')) return false;
    return type.startsWith('application/json') || type.startsWith('text/');
}
/**
 * With a phone that acknowledges what it has received (`rw: 1`), at most this
 * much response body is on its way at once, over every request together.
 * `drain` only sees this desktop's own socket, which a good uplink empties at
 * once: the bytes then pile up at the relay in front of the phone's slow
 * downlink, and every answer sent after them (a 200-byte `hres`, the heartbeat
 * pong) waits behind them. A cellular phone saw its thread take 52 s, every
 * other request time out after 45 s and pongs come back over 10 s late, and
 * an `hcancel` came too late to stop bytes the relay already held.
 *
 * This is where the window starts and its floor; {@link ResponseWindow} widens
 * it on a far link that does not queue.
 */
export const RESPONSE_WINDOW_BYTES = ResponseWindow.MIN;

/** An inner `hreq`; the session has already turned a base64 body into bytes. */
interface HttpRequestFrame {
    id: string;
    method: string;
    path: string;
    headers: Record<string, string>;
    b?: Uint8Array;
    /** The body follows as `hbody` frames up to `hreqend` (streamed bodies, negotiated as `sb: 1`). */
    stream?: boolean;
}

/** A streamed request body: what the phone has sent that fetch has not taken yet. */
interface StreamedBody {
    queue: Array<Uint8Array | undefined>;
    head: number;
    ended: boolean;
    failed: Error | null;
    wake: (() => void) | null;
    unacked: number;
}

export class RelayE2EResponder {
    private session: E2ESession;
    private localPort: number;
    private httpAborts = new Map<string, AbortController>();
    private localSockets = new Map<string, WebSocket>();
    private approvalSockets = new Map<string, () => void>();
    private streamedBodies = new Map<string, StreamedBody>();
    /** Response body bytes sent that the phone has not acknowledged (see RESPONSE_WINDOW_BYTES). */
    private window = new ResponseWindow();
    private windowWaiters: (() => void)[] = [];
    private destroyed = false;
    private drain: () => Promise<void>;
    private hold: (socket: WebSocket) => void;
    private lan: (() => { port: number; hosts: string[] } | null) | undefined;
    private phoneProof: string | undefined;

    constructor(opts: {
        code: string;
        localPort: number;
        send: (data: Uint8Array | string) => void;
        /** Resolves once the relay socket has room; body chunks wait on it. */
        drain?: () => Promise<void>;
        /** Called after each message a localhost socket hands over; may pause it while the relay socket is backed up. */
        hold?: (socket: WebSocket) => void;
        onError?: (message: string) => void;
        /** Where the phone can reach this desktop directly on the LAN (served at GET /__alma_lan__). */
        lan?: () => { port: number; hosts: string[] } | null;
        /** The code was replaced: only tell the phone so (see PAIRING_REPLACED), never serve it. */
        retired?: boolean;
        /**
         * Sent as x-alma-phone-proof on every request: the Go server's bridge
         * secret, so it knows a paired phone asked (a restart to update needs
         * no click at the desktop then). Unset: the header is dropped.
         */
        phoneProof?: string;
    }) {
        this.localPort = opts.localPort;
        this.phoneProof = opts.phoneProof || undefined;
        this.drain = opts.drain ?? (() => Promise.resolve());
        this.hold = opts.hold ?? (() => {});
        this.lan = opts.lan;
        this.session = new E2ESession({
            role: 'responder',
            code: opts.code,
            send: opts.send,
            streamedBodies: true,
            responseWindow: true,
            compressFrames: process.env.ALMA_NO_RELAY_WS_COMPRESS !== '1',
            retired: opts.retired,
            onReady: () => {},
            onFrame: frame => this.onInnerFrame(frame),
            onError: message => {
                opts.onError?.(message);
                this.destroy();
            },
        });
    }

    onMessage(data: Uint8Array | string): void {
        void this.session.onMessage(data);
    }

    destroy(): void {
        if (this.destroyed) return;
        this.destroyed = true;
        for (const controller of this.httpAborts.values()) controller.abort();
        this.httpAborts.clear();
        for (const body of this.streamedBodies.values()) this.failStreamedBody(body, 'Tunnel closed');
        this.streamedBodies.clear();
        for (const socket of this.localSockets.values()) {
            try {
                socket.close();
            } catch {
                /* ignore */
            }
        }
        this.localSockets.clear();
        for (const unsubscribe of this.approvalSockets.values()) unsubscribe();
        this.approvalSockets.clear();
        this.wakeWindow();
    }

    private wakeWindow(): void {
        const waiters = this.windowWaiters;
        this.windowWaiters = [];
        for (const wake of waiters) wake();
    }

    /** Until the phone has room for another chunk (always, with a phone that doesn't acknowledge). */
    private async waitForWindow(id: string): Promise<void> {
        while (this.session.usesResponseWindow() && !this.window.hasRoom() && !this.destroyed && this.httpAborts.has(id)) {
            await new Promise<void>(resolve => this.windowWaiters.push(resolve));
        }
    }

    private send(frame: Record<string, unknown>): void {
        if (!this.destroyed) void this.session.sendFrame(frame);
    }

    private onInnerFrame(frame: { t?: string } & Record<string, unknown>): void {
        switch (frame.t) {
            case 'hreq':
                void this.proxyHttp(frame as unknown as HttpRequestFrame);
                break;
            case 'hbody': {
                const body = this.streamedBodies.get(String(frame.id));
                // A body the response already finished without is dropped.
                if (!body || body.ended || body.failed || !(frame.b instanceof Uint8Array)) break;
                body.queue.push(frame.b);
                body.wake?.();
                break;
            }
            case 'hreqend': {
                const body = this.streamedBodies.get(String(frame.id));
                if (body && !body.failed) {
                    body.ended = true;
                    body.wake?.();
                }
                break;
            }
            case 'hrack': {
                const n = Number(frame.n);
                if (!(n > 0)) break;
                this.window.onAck(n);
                this.wakeWindow();
                break;
            }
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
                    // A body waiting for room stops now, not at the next ack.
                    this.wakeWindow();
                }
                break;
            }
            case 'wopen':
                this.proxyWsOpen(String(frame.id), String(frame.path || '/'));
                break;
            case 'wmsg': {
                const socket = this.localSockets.get(String(frame.id));
                if (!socket || socket.readyState !== WebSocket.OPEN) return;
                if (typeof frame.s === 'string') socket.send(frame.s);
                else if (frame.b instanceof Uint8Array) socket.send(frame.b);
                break;
            }
            case 'wclose': {
                const unsubscribe = this.approvalSockets.get(String(frame.id));
                if (unsubscribe) {
                    unsubscribe();
                    this.approvalSockets.delete(String(frame.id));
                    break;
                }
                const socket = this.localSockets.get(String(frame.id));
                if (!socket) return;
                this.localSockets.delete(String(frame.id));
                try {
                    socket.close();
                } catch {
                    /* ignore */
                }
                break;
            }
        }
    }

    private failStreamedBody(body: StreamedBody, message: string): void {
        if (body.ended || body.failed) return;
        body.failed = new Error(message);
        body.wake?.();
    }

    /**
     * A streamed body as a stream the local fetch pulls from. Bytes are
     * acknowledged as fetch takes them, so the phone keeps only a window in
     * flight and a slow handler slows the upload instead of filling memory.
     */
    private openStreamedBody(id: string): ReadableStream<Uint8Array> {
        const body: StreamedBody = { queue: [], head: 0, ended: false, failed: null, wake: null, unacked: 0 };
        this.streamedBodies.set(id, body);
        const ack = () => {
            if (body.unacked > 0 && this.streamedBodies.get(id) === body) this.send({ t: 'hack', id, n: body.unacked });
            body.unacked = 0;
        };
        return new ReadableStream<Uint8Array>({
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
                    controller.enqueue(chunk);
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
                this.streamedBodies.delete(id);
            },
        });
    }

    /** Sends a piece of a response body; false once it has no reader. */
    private async sendBody(id: string, value: Uint8Array): Promise<boolean> {
        if (!this.httpAborts.has(id)) return false;
        for (let offset = 0; offset < value.length; offset += CHUNK_SIZE) {
            // Wait for room before each chunk: the sealed frames
            // of other responses (a snapshot, a screen read) then
            // queue behind at most a few chunks of this body, not
            // all of it, and a slow uplink can't buffer megabytes.
            await this.waitForWindow(id);
            await this.drain();
            if (this.destroyed || !this.httpAborts.has(id)) return false;
            const chunk = value.subarray(offset, offset + CHUNK_SIZE);
            if (this.session.usesResponseWindow()) this.window.onSent(chunk.byteLength);
            await this.session.sendFrame({ t: 'hchunk', id, b: chunk });
        }
        return true;
    }

    private async proxyHttp(req: HttpRequestFrame): Promise<void> {
        const { id } = req;
        const controller = new AbortController();
        this.httpAborts.set(id, controller);
        const method = (req.method || 'GET').toUpperCase();
        const hasBody = method !== 'GET' && method !== 'HEAD';
        // Opened before anything awaits: the body frames follow `hreq` at once.
        const streamed = req.stream && hasBody ? this.openStreamedBody(id) : null;
        try {
            mustBeLocalPath(req.path);
            const headers: Record<string, string> = {};
            let wantsGzip = false;
            let wantsETagHeader = false;
            for (const [key, value] of Object.entries(req.headers || {})) {
                const k = key.toLowerCase();
                if (k === GZIP_REQUEST_HEADER) {
                    wantsGzip = value === '1';
                    continue;
                }
                if (k === ETAG_REQUEST_HEADER) {
                    wantsETagHeader = value === '1';
                    continue;
                }
                if (k === 'host' || k === 'connection' || k === 'content-length' || k === 'accept-encoding' || k === 'x-alma-phone-proof') continue;
                if (typeof value === 'string') headers[k] = value;
            }
            const ifNoneMatch = headers['if-none-match'];
            const wantsETag =
                process.env.ALMA_NO_RELAY_ETAG !== '1' && (method === 'GET' || method === 'HEAD') && (wantsETagHeader || Boolean(ifNoneMatch));
            headers['accept-encoding'] = 'identity';
            // A conditional GET must reach the server as sent. Node's fetch,
            // like a browser's, turns a request that carries If-None-Match
            // into a no-store fetch and adds `Cache-Control: no-cache`, which
            // makes Express answer every revalidation with the full body — so
            // no client's ETag ever saved a byte through the tunnel. An
            // explicit Cache-Control stops fetch from adding its own.
            if ((headers['if-none-match'] || headers['if-modified-since']) && !headers['cache-control']) headers['cache-control'] = 'max-age=0';
            if (this.phoneProof) headers['x-alma-phone-proof'] = this.phoneProof;

            const owner = handoffOwner(req.path);
            const inProcess = !owner && (req.path === HANDOFF_APPROVAL_PATH || req.path === HANDOFF_QUESTION_PATH);
            const whole = !hasBody
                ? undefined
                : streamed && inProcess
                  ? await gather(streamed, SMALL_BODY_LIMIT)
                  : req.b instanceof Uint8Array
                    ? Buffer.from(req.b)
                    : undefined;
            const body = whole ?? (streamed && !inProcess ? streamed : undefined);

            const isLanQuery = method === 'GET' && (req.path || '').split('?')[0] === LAN_INFO_PATH;
            const response =
                (isLanQuery ? new Response(JSON.stringify(this.lan?.() ?? null), { headers: { 'content-type': 'application/json' } }) : undefined) ??
                (inProcess ? (handleHandoffApprovalRequest(req.path, method, whole) ?? handleHandoffQuestionRequest(req.path, method, whole)) : undefined) ??
                (await fetch(`${owner ?? `http://127.0.0.1:${this.localPort}`}${req.path}`, {
                    method,
                    headers,
                    body,
                    signal: controller.signal,
                    redirect: 'manual',
                    // A stream body needs half duplex (Node's fetch insists).
                    ...(body instanceof ReadableStream ? { duplex: 'half' } : {}),
                } as RequestInit));

            const resHeaders: Record<string, string> = {};
            response.headers.forEach((value, key) => {
                const k = key.toLowerCase();
                if (k === 'connection' || k === 'keep-alive' || k === 'transfer-encoding') return;
                resHeaders[k] = value;
            });
            const doETag = Boolean(response.body) && wantsETag && response.status === 200 && supportsWeakETag(resHeaders);
            const doGzip = Boolean(response.body) && gzipsAnswer(wantsGzip, resHeaders);
            if (response.body && (doETag || doGzip)) {
                let raw: Buffer = Buffer.from(await response.arrayBuffer());
                if (!this.httpAborts.has(id)) return;
                if (doETag && raw.byteLength >= ETAG_MIN_BYTES && raw.byteLength <= ETAG_MAX_BYTES) {
                    const tag = weakETag(raw);
                    resHeaders['etag'] = tag;
                    if (etagMatches(ifNoneMatch, tag)) {
                        delete resHeaders['content-length'];
                        delete resHeaders['content-encoding'];
                        this.send({ t: 'hres', id, status: 304, headers: resHeaders });
                        this.send({ t: 'hend', id });
                        return;
                    }
                }
                if (doGzip) {
                    const packed = await gzipAsync(raw, { level: zlibConstants.Z_BEST_SPEED });
                    if (!this.httpAborts.has(id)) return;
                    if (packed.byteLength < raw.byteLength) {
                        resHeaders['content-encoding'] = 'gzip';
                        resHeaders['content-length'] = String(packed.byteLength);
                        raw = packed;
                    }
                }
                this.send({ t: 'hres', id, status: response.status, headers: resHeaders });
                if (!(await this.sendBody(id, raw))) return;
            } else {
                this.send({ t: 'hres', id, status: response.status, headers: resHeaders });
                if (response.body) {
                    const reader = response.body.getReader();
                    for (;;) {
                        const { done, value } = await reader.read();
                        if (done) break;
                        if (!(await this.sendBody(id, value))) return;
                    }
                }
            }
            this.send({ t: 'hend', id });
        } catch (error) {
            if (!controller.signal.aborted) {
                const message = relayErrorMessage(error);
                relayLog('warn', `e2e request ${id} failed: ${message}`);
                this.send({ t: 'herr', id, message });
            }
        } finally {
            this.httpAborts.delete(id);
            // Answered before the body ended: the rest of it has no reader.
            const body = this.streamedBodies.get(id);
            if (body) {
                this.streamedBodies.delete(id);
                this.failStreamedBody(body, 'Response already sent');
            }
        }
    }

    private proxyWsOpen(id: string, path: string): void {
        const owner = handoffOwner(path);
        if (!owner && (path === HANDOFF_APPROVAL_WS_PATH || path === HANDOFF_QUESTION_WS_PATH)) {
            this.approvalSockets.get(id)?.();
            const notify = (event: unknown) => this.send({ t: 'wmsg', id, s: JSON.stringify(event) });
            this.approvalSockets.set(id, path === HANDOFF_APPROVAL_WS_PATH ? subscribeToolApprovals(notify) : subscribeUserQuestions(notify));
            this.send({ t: 'wopened', id });
            return;
        }
        let socket: WebSocket;
        try {
            mustBeLocalPath(path);
            socket = new WebSocket(owner ? `${owner.replace(/^http/, 'ws')}${path}` : `ws://127.0.0.1:${this.localPort}${path}`);
        } catch (error) {
            this.send({ t: 'werr', id, message: error instanceof Error ? error.message : String(error) });
            return;
        }
        this.localSockets.set(id, socket);

        const coalescer =
            path === '/ws/threads' && process.env.ALMA_NO_RELAY_DELTA_COALESCE !== '1'
                ? new ThreadDeltaCoalescer(text => this.send({ t: 'wmsg', id, s: text }))
                : null;
        socket.on('open', () => this.send({ t: 'wopened', id }));
        socket.on('message', (data, isBinary) => {
            if (isBinary) {
                coalescer?.flush();
                const bytes = Array.isArray(data) ? Buffer.concat(data) : Buffer.isBuffer(data) ? data : Buffer.from(data);
                this.send({ t: 'wmsg', id, b: bytes });
            } else if (coalescer) {
                coalescer.push(data.toString());
            } else {
                this.send({ t: 'wmsg', id, s: data.toString() });
            }
            this.hold(socket);
        });
        socket.on('close', (code, reason) => {
            coalescer?.close();
            if (this.localSockets.has(id)) {
                this.localSockets.delete(id);
                this.send({ t: 'wclose', id, code, reason: reason?.toString() });
            }
        });
        socket.on('error', error => {
            coalescer?.close();
            if (this.localSockets.has(id) && socket.readyState === WebSocket.CONNECTING) {
                this.localSockets.delete(id);
                this.send({ t: 'werr', id, message: error instanceof Error ? error.message : String(error) });
            }
        });
    }
}

/** Read a small stream whole; past `limit` the rest is dropped and the result is too big to pass the handler's own check. */
async function gather(stream: ReadableStream<Uint8Array>, limit: number): Promise<Buffer> {
    const parts: Uint8Array[] = [];
    let size = 0;
    const reader = stream.getReader();
    for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        parts.push(value);
        size += value.byteLength;
        if (size > limit) {
            await reader.cancel();
            break;
        }
    }
    return Buffer.concat(parts);
}
