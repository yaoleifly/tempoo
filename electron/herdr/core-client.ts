import fs from 'fs';
import net from 'net';
import os from 'os';
import path from 'path';
import { HerdrRpcError, ipcPath, socketPresent } from './client';

/**
 * herdr-core's socket API, which the new Herdr.app runs on (`hc`): JSON-RPC
 * 2.0, one message per line, or binary frames after `hello` asks for them.
 * Like the old herdr client, every call dials afresh and an event
 * subscription keeps its connection open.
 */

/**
 * Where a herdr-core session listens, the way `hc` works it out:
 * `HC_SOCKET`, the `socket` in herdr-core's config.toml, then
 * `$XDG_RUNTIME_DIR/herdr-core` (`/run/user/<uid>` on a Linux where it isn't
 * set), then the state directory (`XDG_STATE_HOME`,
 * else `~/.local/state`), each holding a folder per session with
 * `<session>.sock` in it. A session Alma has no name for (Herdr.app started
 * with its own `HC_SESSION`) is found by looking in those folders, after the
 * named ones.
 */
export function herdrCoreSocketCandidates(
    envs: NodeJS.ProcessEnv[],
    platform: NodeJS.Platform = process.platform,
    listPipes: () => string[] = windowsPipes,
    runtimeDir: () => string | undefined = userRuntimeDir
): string[] {
    const out: string[] = [];
    const roots: string[] = [];
    if (platform === 'win32') {
        // hc on Windows listens on \\.\pipe\herdr-core-<user>-<session>.sock
        // and keeps its state in %LOCALAPPDATA%\herdr-core\<session>.
        const pipes = listPipes().filter(name => /^herdr-core-.+\.sock$/i.test(name) && !/\.holder\./i.test(name));
        const sessions: string[] = [];
        for (const env of envs) {
            if (env.HC_SOCKET) out.push(env.HC_SOCKET);
            const configured = configuredSocket(env);
            if (configured) out.push(configured);
            const user = env.USERNAME || safeUsername();
            const session = env.HC_SESSION && /^[\w.-]+$/.test(env.HC_SESSION) ? env.HC_SESSION : 'default';
            sessions.push(session);
            if (user) out.push(`\\\\.\\pipe\\herdr-core-${corePipeUser(user)}-${session}.sock`);
        }
        const rank = (name: string) => {
            const i = sessions.findIndex(session => name.toLowerCase().endsWith(`-${session.toLowerCase()}.sock`));
            return i >= 0 ? i : name.toLowerCase().endsWith('-default.sock') ? sessions.length : sessions.length + 1;
        };
        out.push(...[...pipes].sort((a, b) => rank(a) - rank(b)).map(name => `\\\\.\\pipe\\${name}`));
        return [...new Set(out)];
    }
    for (const env of envs) {
        if (env.HC_SOCKET) out.push(env.HC_SOCKET);
        const configured = configuredSocket(env);
        if (configured) out.push(configured);
        const session = env.HC_SESSION && /^[\w.-]+$/.test(env.HC_SESSION) ? env.HC_SESSION : 'default';
        const run = env.XDG_RUNTIME_DIR || (platform === 'linux' ? runtimeDir() : undefined);
        for (const base of [run, env.XDG_STATE_HOME]) {
            if (!base) continue;
            roots.push(path.join(base, 'herdr-core'));
            out.push(path.join(base, 'herdr-core', session, `${session}.sock`));
            // hc on Linux (0.1.19) listens in the runtime dir itself: $XDG_RUNTIME_DIR/herdr-core/<session>.sock.
            out.push(path.join(base, 'herdr-core', `${session}.sock`));
        }
    }
    const stateRoot = path.join(os.homedir(), '.local', 'state', 'herdr-core');
    roots.push(stateRoot);
    out.push(path.join(stateRoot, 'default', 'default.sock'));
    for (const root of roots) out.push(...sessionSockets(root));
    return [...new Set(out)];
}

/** systemd's folder for this user, where herdr-core listens when it is started without XDG_RUNTIME_DIR. */
function userRuntimeDir(): string | undefined {
    const dir = `/run/user/${process.getuid?.()}`;
    try {
        return fs.statSync(dir).isDirectory() ? dir : undefined;
    } catch {
        return undefined;
    }
}

/** The named pipes open on this Windows machine. */
function windowsPipes(): string[] {
    try {
        return fs.readdirSync('\\\\.\\pipe\\');
    } catch {
        return [];
    }
}

/**
 * The user part of hc's pipe name: hc keeps only the ASCII letters and
 * digits of USERNAME, so "first.last" listens as herdr-core-firstlast-…
 * (Discord: Ray).
 */
export function corePipeUser(user: string): string {
    return user.replace(/[^A-Za-z0-9]/g, '');
}

function safeUsername(): string {
    try {
        return os.userInfo().username;
    } catch {
        return '';
    }
}

/** `socket = "…"` from herdr-core's config.toml, if it sets one. */
function configuredSocket(env: NodeJS.ProcessEnv): string | null {
    const dir = env.XDG_CONFIG_HOME ? path.join(env.XDG_CONFIG_HOME, 'herdr-core') : path.join(os.homedir(), '.config', 'herdr-core');
    let text: string;
    try {
        text = fs.readFileSync(path.join(dir, 'config.toml'), 'utf8');
    } catch {
        return null;
    }
    const m = /^\s*socket\s*=\s*["']([^"']+)["']/m.exec(text);
    if (!m) return null;
    return m[1].startsWith('~/') ? path.join(os.homedir(), m[1].slice(2)) : m[1];
}

/** `<root>/<session>/<session>.sock` for every session folder that has one. */
function sessionSockets(root: string): string[] {
    try {
        const entries = fs.readdirSync(root, { withFileTypes: true });
        return [
            ...entries.filter(d => d.isDirectory()).map(d => path.join(root, d.name, `${d.name}.sock`)),
            // <root>/<session>.sock, as hc lays out $XDG_RUNTIME_DIR on Linux.
            ...entries.filter(d => !d.isDirectory() && d.name.endsWith('.sock') && !d.name.includes('.holder.')).map(d => path.join(root, d.name)),
        ].filter(p => socketPresent(p));
    } catch {
        return [];
    }
}

const MAX_LINE = 64 * 1024 * 1024;

/** A frame: channel (u32 LE), type, payload length (u32 LE), payload. */
const FRAME_DATA = 0;
const FRAME_CREDIT = 1;
const FRAME_CLOSE = 2;
const FRAME_RESIZE = 3;
const HEADER = 9;
/** What herdr-core writes right after an attach's redraw (its win32-input-mode report, `h` or `l`). */
const PAINT_END = Buffer.from('\x1b[?9001');
/** How long a redraw without that marker may run once it has started. */
const PAINT_CAP_MS = 150;
/** With history above it the redraw is many writes, sent as fast as the credit for them comes back. */
const HISTORY_CAP_MS = 2_000;
const HISTORY_QUIET_MS = 120;

export function encodeFrame(channel: number, type: number, payload: Buffer): Buffer {
    const head = Buffer.alloc(HEADER);
    head.writeUInt32LE(channel, 0);
    head.writeUInt8(type, 4);
    head.writeUInt32LE(payload.length, 5);
    return Buffer.concat([head, payload]);
}

/** Splits whole frames off the front of `buf`; the rest waits for more bytes. */
export function decodeFrames(buf: Buffer): { frames: { channel: number; type: number; payload: Buffer }[]; rest: Buffer } {
    const frames: { channel: number; type: number; payload: Buffer }[] = [];
    let at = 0;
    while (buf.length - at >= HEADER) {
        const len = buf.readUInt32LE(at + 5);
        if (buf.length - at - HEADER < len) break;
        frames.push({ channel: buf.readUInt32LE(at), type: buf.readUInt8(at + 4), payload: buf.subarray(at + HEADER, at + HEADER + len) });
        at += HEADER + len;
    }
    return { frames, rest: buf.subarray(at) };
}

function rpcError(error: { message?: string; data?: { kind?: string } }): HerdrRpcError {
    return new HerdrRpcError(error.data?.kind ?? 'error', error.message ?? 'herdr-core error');
}

export class HerdrCoreClient {
    private seq = 0;

    /** The socket in use: the first candidate herdr-core answered on. */
    socket: string;

    constructor(readonly sockets: () => string[]) {
        this.socket = sockets()[0] ?? herdrCoreSocketCandidates([process.env])[0];
    }

    /** One request, one answer. `timeoutMs` bounds the whole exchange. */
    call(method: string, params: unknown = {}, timeoutMs = 10_000): Promise<unknown> {
        return new Promise((resolve, reject) => {
            const conn = net.createConnection(ipcPath(this.socket));
            let buf = '';
            let settled = false;
            const finish = (err: Error | null, value?: unknown) => {
                if (settled) return;
                settled = true;
                clearTimeout(timer);
                conn.destroy();
                if (err) reject(err);
                else resolve(value);
            };
            // The check phase runs after the poll phase: an answer that came in
            // while Node was busy past the deadline is read before this gives up.
            const timer = setTimeout(() => setImmediate(() => finish(new HerdrRpcError('timeout', `${method} timed out`))), timeoutMs);
            conn.setEncoding('utf8');
            conn.on('connect', () => conn.write(JSON.stringify({ jsonrpc: '2.0', id: ++this.seq, method, params: params ?? {} }) + '\n'));
            conn.on('data', chunk => {
                buf += chunk;
                if (buf.length > MAX_LINE) return finish(new HerdrRpcError('too_large', 'herdr-core answer too large'));
                const nl = buf.indexOf('\n');
                if (nl < 0) return;
                try {
                    const resp = JSON.parse(buf.slice(0, nl));
                    if (resp.error) finish(rpcError(resp.error));
                    else finish(null, resp.result);
                } catch (e) {
                    finish(e as Error);
                }
            });
            conn.on('error', err => finish(new HerdrRpcError('herdr_unavailable', err.message)));
            conn.on('close', () => finish(new HerdrRpcError('herdr_unavailable', 'herdr-core closed the connection')));
        });
    }

    /**
     * Calls `onEvent` for every fact change (a terminal created, its status,
     * title or labels, a doc written) until the returned function is called
     * or the connection drops (`onClose`), with the event's params (its
     * `terminal`, its `data`). The snapshot that opens the stream and the
     * heartbeats are not events.
     */
    subscribe(onEvent: (event: string, params?: Record<string, unknown>) => void, onClose: (err: Error) => void): () => void {
        const conn = net.createConnection(ipcPath(this.socket));
        let buf = '';
        let first = true;
        let closed = false;
        const close = (err: Error) => {
            if (closed) return;
            closed = true;
            conn.destroy();
            onClose(err);
        };
        conn.setEncoding('utf8');
        conn.on('connect', () => conn.write(JSON.stringify({ jsonrpc: '2.0', id: ++this.seq, method: 'events.subscribe', params: {} }) + '\n'));
        conn.on('data', chunk => {
            buf += chunk;
            let nl: number;
            while ((nl = buf.indexOf('\n')) >= 0) {
                const line = buf.slice(0, nl);
                buf = buf.slice(nl + 1);
                try {
                    const msg = JSON.parse(line);
                    if (first) {
                        first = false;
                        if (msg.error) return close(rpcError(msg.error));
                        continue;
                    }
                    const kind = typeof msg.params?.type === 'string' ? msg.params.type : typeof msg.method === 'string' ? msg.method : '';
                    if (kind && kind !== 'heartbeat') onEvent(kind, msg.params && typeof msg.params === 'object' ? msg.params : undefined);
                } catch {
                    /* a malformed line is skipped */
                }
            }
            if (buf.length > MAX_LINE) close(new Error('event line too large'));
        });
        conn.on('error', err => close(err));
        conn.on('close', () => close(new Error('herdr-core closed the event stream')));
        return () => {
            closed = true;
            conn.destroy();
        };
    }

    /**
     * The terminal's screen as it is drawn, colors and all: what a watch-only
     * attach sends first (the screen redrawn, with `history` lines of
     * scrollback above it), and the terminal's size. `terminal.read` gives
     * the text alone.
     */
    observe(terminal: string, history = 0, timeoutMs = 3_000): Promise<{ data: string; cols: number; rows: number }> {
        return new Promise((resolve, reject) => {
            const conn = net.createConnection(ipcPath(this.socket));
            let stage: 'hello' | 'attach' | 'screen' = 'hello';
            let lines = '';
            let frames: Buffer = Buffer.alloc(0);
            let channel = 0;
            let size = { cols: 80, rows: 24 };
            const screen: Buffer[] = [];
            let quiet: ReturnType<typeof setTimeout> | null = null;
            let cap: ReturnType<typeof setTimeout> | null = null;
            let seen = 0;
            let settled = false;
            const finish = (err: Error | null) => {
                if (settled) return;
                settled = true;
                clearTimeout(timer);
                if (quiet) clearTimeout(quiet);
                if (cap) clearTimeout(cap);
                if (channel) conn.write(encodeFrame(channel, FRAME_CLOSE, Buffer.alloc(0)));
                conn.destroy();
                if (err) reject(err);
                else resolve({ data: Buffer.concat(screen).toString('utf8'), ...size });
            };
            const timer = setTimeout(() => (screen.length ? finish(null) : finish(new HerdrRpcError('timeout', 'reading the screen timed out'))), timeoutMs);
            conn.on('connect', () => conn.write(JSON.stringify({ jsonrpc: '2.0', id: 0, method: 'hello', params: { framed: true, generation: 1 } }) + '\n'));
            conn.on('data', (chunk: Buffer) => {
                if (stage === 'hello') {
                    lines += chunk.toString('latin1');
                    const nl = lines.indexOf('\n');
                    if (nl < 0) return;
                    const reply = JSON.parse(Buffer.from(lines.slice(0, nl), 'latin1').toString('utf8'));
                    if (reply.error || !reply.result?.framed) return finish(rpcError(reply.error ?? { message: 'herdr-core would not frame' }));
                    frames = Buffer.from(lines.slice(nl + 1), 'latin1');
                    stage = 'attach';
                    // Watch only: never types or resizes, so the size asked for doesn't matter.
                    const attach = { jsonrpc: '2.0', id: 1, method: 'terminal.attach', params: { terminal, cols: 80, rows: 24, history, observe: true } };
                    conn.write(encodeFrame(0, FRAME_DATA, Buffer.from(JSON.stringify(attach))));
                } else {
                    frames = Buffer.concat([frames, chunk]);
                }
                const { frames: got, rest } = decodeFrames(frames);
                frames = rest;
                for (const f of got) {
                    if (stage === 'attach' && f.channel === 0 && f.type === FRAME_DATA) {
                        const reply = JSON.parse(f.payload.toString('utf8'));
                        if (reply.id !== 1) continue;
                        if (reply.error) return finish(rpcError(reply.error));
                        channel = Number(reply.result?.channel);
                        if (!channel) return finish(new HerdrRpcError('error', 'herdr-core gave no channel'));
                        const t = reply.result?.terminal as { cols?: number; rows?: number } | undefined;
                        size = { cols: t?.cols || 80, rows: t?.rows || 24 };
                        stage = 'screen';
                    } else if (stage === 'screen' && f.channel === channel) {
                        if (f.type === FRAME_CLOSE) return finish(null);
                        if (f.type !== FRAME_DATA) continue;
                        const before = seen;
                        screen.push(f.payload);
                        seen += f.payload.length;
                        // The core sends 256 KB and then waits for credit:
                        // without it a long history stopped there, its
                        // newest lines missing.
                        if (f.payload.length) {
                            const credit = Buffer.alloc(4);
                            credit.writeUInt32LE(f.payload.length, 0);
                            conn.write(encodeFrame(channel, FRAME_CREDIT, credit));
                        }
                        // herdr-core ends the redraw with a ?9001 mode report;
                        // what comes after it is the program drawing on, so
                        // stop there rather than wait for it to go quiet (a
                        // TUI that never does would hold the read to the
                        // timeout and cut it mid-frame).
                        const all = Buffer.concat(screen);
                        const end = all.indexOf(PAINT_END, Math.max(0, before - PAINT_END.length));
                        if (end >= 0 && all.length > end + PAINT_END.length) {
                            screen.length = 0;
                            screen.push(all.subarray(0, end + PAINT_END.length + 1));
                            return finish(null);
                        }
                        // Cores without the marker: the redraw is one write;
                        // whatever follows closely is the program drawing on.
                        if (quiet) clearTimeout(quiet);
                        quiet = setTimeout(() => finish(null), history > 0 ? HISTORY_QUIET_MS : 15);
                        if (!cap) cap = setTimeout(() => finish(null), history > 0 ? HISTORY_CAP_MS : PAINT_CAP_MS);
                    }
                }
            });
            conn.on('error', err => finish(new HerdrRpcError('herdr_unavailable', err.message)));
            conn.on('close', () => finish(screen.length ? null : new HerdrRpcError('herdr_unavailable', 'herdr-core closed the connection')));
        });
    }

    /**
     * Types `data` into a terminal as a person at a keyboard would: raw
     * bytes, no Enter added, any script. hc's own `terminal.send` always
     * presses Enter and `terminal.keys` takes key names only, so this
     * attaches for a moment at the terminal's own size (so nothing resizes)
     * and writes on the stream.
     */
    type(terminal: string, data: string, size: { cols: number; rows: number }, timeoutMs = 5_000): Promise<void> {
        return new Promise((resolve, reject) => {
            const conn = net.createConnection(ipcPath(this.socket));
            let stage: 'hello' | 'attach' | 'closing' = 'hello';
            let lines = '';
            let frames: Buffer = Buffer.alloc(0);
            let channel = 0;
            let settled = false;
            const finish = (err: Error | null) => {
                if (settled) return;
                settled = true;
                clearTimeout(timer);
                conn.destroy();
                if (err) reject(err);
                else resolve();
            };
            const timer = setTimeout(
                () => (stage === 'closing' ? finish(null) : finish(new HerdrRpcError('timeout', 'typing into the terminal timed out'))),
                timeoutMs
            );
            conn.on('connect', () => conn.write(JSON.stringify({ jsonrpc: '2.0', id: 0, method: 'hello', params: { framed: true, generation: 1 } }) + '\n'));
            conn.on('data', (chunk: Buffer) => {
                if (stage === 'hello') {
                    lines += chunk.toString('latin1');
                    const nl = lines.indexOf('\n');
                    if (nl < 0) return;
                    const reply = JSON.parse(Buffer.from(lines.slice(0, nl), 'latin1').toString('utf8'));
                    if (reply.error || !reply.result?.framed) return finish(rpcError(reply.error ?? { message: 'herdr-core would not frame' }));
                    frames = Buffer.from(lines.slice(nl + 1), 'latin1');
                    stage = 'attach';
                    const attach = {
                        jsonrpc: '2.0',
                        id: 1,
                        method: 'terminal.attach',
                        params: { terminal, cols: size.cols, rows: size.rows, history: 0, observe: false },
                    };
                    conn.write(encodeFrame(0, FRAME_DATA, Buffer.from(JSON.stringify(attach))));
                } else {
                    frames = Buffer.concat([frames, chunk]);
                }
                const { frames: got, rest } = decodeFrames(frames);
                frames = rest;
                for (const f of got) {
                    if (stage === 'attach' && f.channel === 0 && f.type === FRAME_DATA) {
                        const reply = JSON.parse(f.payload.toString('utf8'));
                        if (reply.id !== 1) continue;
                        if (reply.error) return finish(rpcError(reply.error));
                        channel = Number(reply.result?.channel);
                        if (!channel) return finish(new HerdrRpcError('error', 'herdr-core gave no channel'));
                        stage = 'closing';
                        conn.write(encodeFrame(channel, FRAME_DATA, Buffer.from(data, 'utf8')));
                        conn.write(encodeFrame(channel, FRAME_CLOSE, Buffer.alloc(0)));
                    } else if (stage === 'closing' && f.channel === channel && f.type === FRAME_CLOSE) {
                        return finish(null);
                    }
                }
            });
            conn.on('error', err => finish(new HerdrRpcError('herdr_unavailable', err.message)));
            conn.on('close', () => finish(stage === 'closing' ? null : new HerdrRpcError('herdr_unavailable', 'herdr-core closed the connection')));
        });
    }

    /**
     * Holds a terminal at a viewer's size: an attach that is not watch-only,
     * so herdr-core sizes the terminal to `size` (the last active viewer sets
     * it), and keeps it there while held. With no viewer at all a terminal is
     * 200×120, taller than any view, and a full-screen program draws its
     * bottom rows (Claude Code's input box) out of sight (菜汤Andy).
     * `resize` changes the size and claims it back from another viewer;
     * `close` lets go, and the terminal goes back to the size of the viewer
     * before. The stream's bytes are read and dropped (the screen is read
     * elsewhere), with credit so the core keeps sending. `onEnd` runs once
     * when the hold ends without `close`: the terminal ended, or the core went.
     */
    hold(terminal: string, size: { cols: number; rows: number }, onEnd: (err: Error | null) => void = () => {}): HerdrCoreHold {
        const conn = net.createConnection(ipcPath(this.socket));
        let stage: 'hello' | 'attach' | 'held' | 'over' = 'hello';
        let lines = '';
        let frames: Buffer = Buffer.alloc(0);
        let channel = 0;
        let want = { cols: size.cols, rows: size.rows };
        let sent = { cols: 0, rows: 0 };
        const resizeFrame = () => {
            const b = Buffer.alloc(4);
            b.writeUInt16LE(want.cols, 0);
            b.writeUInt16LE(want.rows, 2);
            sent = { ...want };
            return encodeFrame(channel, FRAME_RESIZE, b);
        };
        const end = (err: Error | null, tell: boolean) => {
            if (stage === 'over') return;
            stage = 'over';
            if (tell) {
                conn.destroy();
                onEnd(err);
            } else {
                if (channel && !conn.destroyed) conn.write(encodeFrame(channel, FRAME_CLOSE, Buffer.alloc(0)));
                conn.end();
                setTimeout(() => conn.destroy(), 1_000).unref?.();
            }
        };
        conn.on('connect', () => conn.write(JSON.stringify({ jsonrpc: '2.0', id: 0, method: 'hello', params: { framed: true, generation: 1 } }) + '\n'));
        conn.on('data', (chunk: Buffer) => {
            if (stage === 'over') return;
            if (stage === 'hello') {
                lines += chunk.toString('latin1');
                const nl = lines.indexOf('\n');
                if (nl < 0) return;
                let reply: { error?: { message?: string; data?: { kind?: string } }; result?: { framed?: boolean } };
                try {
                    reply = JSON.parse(Buffer.from(lines.slice(0, nl), 'latin1').toString('utf8'));
                } catch (e) {
                    return end(e as Error, true);
                }
                if (reply.error || !reply.result?.framed) return end(rpcError(reply.error ?? { message: 'herdr-core would not frame' }), true);
                frames = Buffer.from(lines.slice(nl + 1), 'latin1');
                stage = 'attach';
                sent = { ...want };
                const attach = { jsonrpc: '2.0', id: 1, method: 'terminal.attach', params: { terminal, cols: want.cols, rows: want.rows, history: 0, observe: false } };
                conn.write(encodeFrame(0, FRAME_DATA, Buffer.from(JSON.stringify(attach))));
            } else {
                frames = Buffer.concat([frames, chunk]);
            }
            const { frames: got, rest } = decodeFrames(frames);
            frames = rest;
            for (const f of got) {
                if (stage === 'attach' && f.channel === 0 && f.type === FRAME_DATA) {
                    let reply: { id?: number; error?: { message?: string; data?: { kind?: string } }; result?: { channel?: unknown } };
                    try {
                        reply = JSON.parse(f.payload.toString('utf8'));
                    } catch {
                        continue;
                    }
                    if (reply.id !== 1) continue;
                    if (reply.error) return end(rpcError(reply.error), true);
                    channel = Number(reply.result?.channel);
                    if (!channel) return end(new HerdrRpcError('error', 'herdr-core gave no channel'), true);
                    stage = 'held';
                    // Resized while the attach was on its way.
                    if (want.cols !== sent.cols || want.rows !== sent.rows) conn.write(resizeFrame());
                } else if (channel && f.channel === channel) {
                    if (f.type === FRAME_CLOSE) return end(null, true);
                    if (f.type === FRAME_DATA && f.payload.length) {
                        const credit = Buffer.alloc(4);
                        credit.writeUInt32LE(f.payload.length, 0);
                        conn.write(encodeFrame(channel, FRAME_CREDIT, credit));
                    }
                }
            }
        });
        conn.on('error', err => end(new HerdrRpcError('herdr_unavailable', err.message), true));
        conn.on('close', () => end(new HerdrRpcError('herdr_unavailable', 'herdr-core closed the connection'), true));
        return {
            resize(cols: number, rows: number) {
                if (stage === 'over') return;
                want = { cols, rows };
                // Sent even when unchanged: a resize makes this the active viewer again.
                if (stage === 'held') conn.write(resizeFrame());
            },
            close() {
                end(null, false);
            },
            get ended() {
                return stage === 'over';
            },
            get size() {
                return { ...want };
            },
        };
    }
}

/** A terminal held at a viewer's size (HerdrCoreClient.hold). */
export interface HerdrCoreHold {
    resize(cols: number, rows: number): void;
    close(): void;
    readonly ended: boolean;
    /** The size it holds the terminal at. */
    readonly size: { cols: number; rows: number };
}
