/**
 * Keeps web pages out of the local API: Node's copy of
 * server-go/internal/originguard, which says why and how. The Go server
 * checks what comes in on Alma's port; this covers Node's own port behind it,
 * and a server that runs without Go. Both answer testdata/cases.json alike.
 */
import type { IncomingHttpHeaders, IncomingMessage } from 'http';
import type { NextFunction, Request, Response } from 'express';
import { isIP } from 'net';
import { posix } from 'path';

export const ALLOWED_ORIGINS_ENV = 'ALMA_ALLOWED_ORIGINS';
export const ORIGIN_REFUSED = `This page may not use Alma's local API. To allow its address, set ${ALLOWED_ORIGINS_ENV} on the server.`;

/** What Alma's browser extension uses: the socket's token, and the socket, which checks it. */
const EXTENSION_PATHS = new Set(['/api/browser-relay/config', '/ws/browser-relay']);

/** The one answer under /api that is a page: the relay sign-in's way back. */
const CALLBACK_PATH = '/api/mobile-relay/oauth-callback';

/** The first segments that are the server's own; anything else is the web client or a callback page. */
const SERVER_PATHS = new Set(['api', 'ws', 'v1', 'proxy', 'anthropic-proxy', 'iab-rtc-bridge', '__alma_go']);

/** An API answer is data: no other type than the one it names, and as a page no script, no request and no origin. */
const SEALED_CSP = "default-src 'none'; style-src 'unsafe-inline'; sandbox";

interface Place {
    scheme: string;
    host: string;
    port: string;
}

/** A Host header's name (lowercase, no brackets or last dot) and port ('' for a scheme's own). */
function splitHost(value: string): Place {
    const m = /^(\[[^\]]*\]|[^:]*):(\d*)$/.exec(value);
    const host = (m ? m[1] : value).replace(/^\[+|\]+$/g, '').toLowerCase().replace(/\.$/, '');
    const port = m ? m[2] : '';
    return { scheme: '', host, port: port === '80' || port === '443' ? '' : port };
}

function splitOrigin(origin: string): Place | null {
    const m = /^(https?):\/\/([^/?#@\s]+)\/?$/i.exec(origin);
    if (!m) return null;
    const place = splitHost(m[2]);
    return place.host ? { ...place, scheme: m[1].toLowerCase() } : null;
}

export function parseAllowedOrigins(value: string | undefined): Place[] {
    return (value ?? '')
        .split(/[,\s]+/)
        .filter(Boolean)
        .map(e => splitOrigin(e) ?? (e.includes('://') ? null : splitHost(e)))
        .filter((p): p is Place => !!p?.host);
}

const listed = (allowed: Place[], p: Place) =>
    allowed.some(a => a.host === p.host && a.port === p.port && (!a.scheme || !p.scheme || a.scheme === p.scheme));

function isLoopback(host: string): boolean {
    if (host === 'localhost' || host.endsWith('.localhost')) return true;
    const v4 = host.replace(/^::ffff:/, '');
    return host === '::1' || (isIP(v4) === 4 && v4.startsWith('127.'));
}

/** A Host no web page can have made its own: an address, or a name public DNS does not hand out. */
function hostOk(host: string): boolean {
    return !host || !!isIP(host) || !host.includes('.') || ['.localhost', '.local', '.internal'].some(s => host.endsWith(s));
}

const one = (v: string | string[] | undefined) => (Array.isArray(v) ? v[0] : (v ?? '')).toLowerCase();

/** A path as every router here could read it: one slash between segments, no dots, lowercase. */
function cleanPath(path: string): string {
    let p = path;
    try {
        p = decodeURIComponent(path);
    } catch {
        // Not a path anything answers; read as sent.
    }
    return posix.normalize(`/${p}`).replace(/(.)\/$/, '$1').toLowerCase();
}

const firstSegment = (path: string) => cleanPath(path).split('/')[1];

const isSealed = (path: string) => cleanPath(path) !== CALLBACK_PATH && firstSegment(path) === 'api';

/** What a page of another site may do: open a page (the web client, a sign-in's way back), show media. */
function passive(method: string, path: string, headers: IncomingHttpHeaders): boolean {
    if (method !== 'GET' && method !== 'HEAD') return false;
    const dest = one(headers['sec-fetch-dest']);
    if (dest === 'document') {
        return one(headers['sec-fetch-mode']) === 'navigate' && (cleanPath(path) === CALLBACK_PATH || !SERVER_PATHS.has(firstSegment(path)));
    }
    return dest === 'image' || dest === 'audio' || dest === 'video';
}

/** Whether a request may use the API, and the origin its CORS header names. */
export function checkOrigin(
    req: { method: string; path: string; headers: IncomingHttpHeaders; origins?: string[] },
    allowed: Place[],
): { ok: boolean; cors?: string } {
    const at = splitHost(req.headers.host ?? '');
    if (!hostOk(at.host) && !listed(allowed, at)) return { ok: false };
    const origins = (req.origins ?? [req.headers.origin ?? '']).filter(Boolean);
    let cors: string | undefined;
    for (const origin of origins) {
        if (origin.startsWith('chrome-extension://')) {
            if (!EXTENSION_PATHS.has(req.path)) return { ok: false };
            continue;
        }
        const from = splitOrigin(origin);
        if (!from) return { ok: false }; // null, file://, an app's own scheme
        const same = from.host === at.host || (isLoopback(from.host) && isLoopback(at.host));
        if (same && from.port === at.port) continue;
        if (!listed(allowed, from)) return { ok: false };
        cors = origin;
    }
    if (origins.length) return { ok: true, cors };
    const site = one(req.headers['sec-fetch-site']);
    return { ok: (site !== 'cross-site' && site !== 'same-site') || passive(req.method, req.path, req.headers) };
}

let allowedFromEnv: Place[] | undefined;

export function checkRequest(req: IncomingMessage): { ok: boolean; cors?: string } {
    allowedFromEnv ??= parseAllowedOrigins(process.env[ALLOWED_ORIGINS_ENV]);
    const origins = req.rawHeaders.filter((_, i, all) => i % 2 === 1 && all[i - 1].toLowerCase() === 'origin');
    const path = (req.url ?? '').split('?')[0];
    return checkOrigin({ method: req.method ?? 'GET', path, headers: req.headers, origins }, allowedFromEnv);
}

/**
 * The check for a page's own preview server, which serves one folder to
 * whatever browser opens it: no Host someone else can have made its own, and
 * a CORS header only for a page on this computer (another dev server).
 */
export function previewRequest(headers: IncomingHttpHeaders): { ok: boolean; cors?: string } {
    if (!hostOk(splitHost(headers.host ?? '').host)) return { ok: false };
    const from = splitOrigin(headers.origin ?? '');
    return { ok: true, cors: from && isLoopback(from.host) ? headers.origin : undefined };
}

/** In place of cors(): refuses other pages, marks the API's answers as data, answers OPTIONS as cors() did. */
export function originGuard(req: Request, res: Response, next: NextFunction) {
    const { ok, cors } = checkRequest(req);
    if (!ok) return void res.status(403).json({ error: ORIGIN_REFUSED });
    if (cors) {
        res.setHeader('Access-Control-Allow-Origin', cors);
        res.vary('Origin');
    }
    if (isSealed(req.path)) {
        res.setHeader('X-Content-Type-Options', 'nosniff');
        res.setHeader('Content-Security-Policy', SEALED_CSP);
    }
    if (req.method !== 'OPTIONS') return next();
    res.setHeader('Access-Control-Allow-Methods', 'GET,HEAD,PUT,PATCH,POST,DELETE');
    res.vary('Access-Control-Request-Headers');
    const headers = req.headers['access-control-request-headers'];
    if (headers) res.setHeader('Access-Control-Allow-Headers', headers);
    res.setHeader('Content-Length', '0');
    res.status(204).end();
}
