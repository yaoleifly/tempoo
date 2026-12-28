import { app, session } from './headless/electron-shim';
import { withMultiKeyRotation } from './multi-key-fetch';
import { databaseService } from './database-sqlite';
import { Agent, Dispatcher, getGlobalDispatcher, setGlobalDispatcher } from 'undici';
import * as dns from 'dns';
import type { Agent as HttpAgent } from 'http';
import * as https from 'node:https';
import type * as tlsTypes from 'node:tls';
import { resolveCaCertPath, loadCaBundle } from './services/customCa';
import { createProxyNodeAgent } from './nodeProxyAgent';
import { createProxyDispatcher } from './proxy-dispatcher';
import { buildChildNoProxy, describeProxyServer, isLoopbackHost, resolveEnvProxy, shouldBypassProxy } from './proxy-bypass';
import { magpieAgentUserAgent } from './magpie-agent';
import { ALMA_ACTIVITY_KEY_HEADER, ALMA_RETRY_ATTEMPTS_HEADER, ALMA_TIMEOUT_HEADER, applyServiceTierHint } from './network-hints';
export { ALMA_ACTIVITY_KEY_HEADER, ALMA_RETRY_ATTEMPTS_HEADER, ALMA_TIMEOUT_HEADER } from './network-hints';

/**
 * The session partition shared by every web-facing surface: the artifact
 * sidebar's preview <webview> (PREVIEW_BROWSER_PARTITION), the imported Chrome
 * profile cookies (chromeProfileImporter), and the headless WebFetch/WebSearch/
 * BrowserManager tool windows. Sharing one persistent jar means a fetch returns
 * the same logged-in result whether it runs headless or visibly in a sidebar
 * tab — and keeps tool traffic off the main app's defaultSession, which must
 * never be UA-spoofed. UA spoofing is applied per-webContents (setUserAgent),
 * never as a session-level onBeforeSendHeaders handler (only one such handler
 * is allowed per session, so registering one clobbers the sidebar's).
 */
export const TOOL_BROWSER_PARTITION = 'persist:alma-browser';

/**
 * Chrome UA used by the headless scraping tools to dodge bot detection. Built
 * from the actual bundled Chromium major so the UA never mismatches the engine
 * (a mismatch is itself a bot signal).
 */
export const TOOL_BROWSER_USER_AGENT = `Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/${
    (process.versions.chrome || '124').split('.')[0]
}.0.0.0 Safari/537.36`;

/**
 * `system` follows whatever proxy the OS (or a PAC script) hands out for each
 * host, the way Chrome does. Alma's model traffic leaves from the main process
 * through undici, which — unlike the app's web views — reads nothing from the
 * system's network settings, so without this a desktop proxy only catches Alma
 * when it runs in TUN/"enhanced" mode.
 */
export type ProxyType = 'http' | 'https' | 'socks5' | 'system';

export interface ProxySettings {
    enabled: boolean;
    type: ProxyType;
    host: string;
    port: number;
    username?: string;
    password?: string;
    /** Comma/newline/semicolon-separated hosts, domains, wildcards, or CIDRs that bypass the proxy. */
    bypass?: string;
}

export interface NetworkSettings {
    proxy: ProxySettings;
    /** Internal: true when `proxy.enabled` was explicitly configured in stored settings. */
    proxyExplicit?: boolean;
    timeout: number;
    retryAttempts: number;
    /**
     * Header (first-byte) timeout for LLM generation requests, in ms. Separate
     * from `timeout` because a reasoning model behind a buffering gateway can
     * legitimately take minutes before the first byte, while every other
     * request Alma makes should still fail fast. 0 disables the timer.
     */
    llmTimeout: number;
    /**
     * Stream idle timeout for LLM generation, in ms: how long the turn may go
     * without a chunk before the stream is declared dead. 0 = automatic tiers
     * (60s text / 240s reasoning / 180s image generation / 300s cron).
     */
    streamIdleTimeout: number;
    /**
     * Limit of one background call to the tool model (summaries, command
     * checks, ...), in ms. 0 = each call's own limit (10-45s).
     */
    toolModelTimeout: number;
    /** Append one line per HTTP attempt to <userData>/network-requests.log. */
    requestLog: boolean;
    userAgent?: string;
    preferIpv4?: boolean;
    /** Path to a PEM CA bundle for corporate TLS-intercepting proxies (Zscaler etc.). */
    caCertPath?: string;
}

/** Five minutes: the header timeout opencode/codex users are used to for reasoning models. */
export const DEFAULT_LLM_TIMEOUT_MS = 300_000;
/** Upper bound for the LLM timers; beyond an hour a hang is not "still thinking". */
const MAX_LLM_TIMER_MS = 3_600_000;

/** 0 stays 0 (off/auto); anything else is clamped into [10s, 1h]. NaN falls back. */
const normalizeLlmTimer = (value: unknown, fallback: number): number => {
    const n = typeof value === 'number' ? value : Number(value);
    if (!Number.isFinite(n)) return fallback;
    if (n <= 0) return 0;
    return clamp(n, 10_000, MAX_LLM_TIMER_MS);
};

/** Range of the general request timeout (`network.timeout`) — the wait for response headers. */
export const REQUEST_TIMEOUT_MIN_MS = 5_000;
export const REQUEST_TIMEOUT_MAX_MS = 120_000;

// A missing or non-numeric value falls back to the default (clamp alone would
// turn NaN into the 5s minimum).
const normalizeRequestTimeout = (value: unknown): number => {
    const n = typeof value === 'number' ? value : Number(value);
    if (!Number.isFinite(n) || n <= 0) return defaultNetworkSettings.timeout;
    return clamp(n, REQUEST_TIMEOUT_MIN_MS, REQUEST_TIMEOUT_MAX_MS);
};

/**
 * Store the timeouts as they will actually be applied, so reading settings
 * back shows the effective value instead of a number that was silently
 * clamped at use time (a saved 300000 used to read back as 300000 while
 * requests gave up at 120s). Mutates and returns `network`.
 */
export function normalizeStoredNetworkTimeouts<T extends Record<string, unknown>>(network: T): T {
    const target = network as Record<string, unknown>;
    if ('timeout' in target) target.timeout = normalizeRequestTimeout(target.timeout);
    if ('llmTimeout' in target) target.llmTimeout = normalizeLlmTimer(target.llmTimeout, defaultNetworkSettings.llmTimeout);
    if ('streamIdleTimeout' in target) target.streamIdleTimeout = normalizeLlmTimer(target.streamIdleTimeout, defaultNetworkSettings.streamIdleTimeout);
    if ('toolModelTimeout' in target) target.toolModelTimeout = normalizeLlmTimer(target.toolModelTimeout, defaultNetworkSettings.toolModelTimeout);
    return network;
}

const defaultNetworkSettings: NetworkSettings = {
    proxy: {
        enabled: false,
        type: 'http',
        host: '',
        port: 8080,
    },
    proxyExplicit: false,
    timeout: 30_000,
    retryAttempts: 3,
    llmTimeout: DEFAULT_LLM_TIMEOUT_MS,
    streamIdleTimeout: 0,
    toolModelTimeout: 0,
    requestLog: false,
    userAgent: undefined,
    preferIpv4: false,
    caCertPath: undefined,
};

const clamp = (value: number, min: number, max: number): number => {
    if (!Number.isFinite(value)) return min;
    return Math.min(max, Math.max(min, value));
};

let cachedSettings: NetworkSettings = defaultNetworkSettings;
let lastLoadedAt = 0;
let cachedProxyDispatcher: Dispatcher | undefined;
let cachedDispatcherKey: string | undefined;
let cachedIpv4Agent: Agent | undefined;
let cachedIpv4AgentKey: string | undefined;
let cachedCaAgent: Agent | undefined;
let cachedCaAgentKey: string | undefined;
let cachedCa: { path: string; ca: string[] | undefined } | undefined;

/**
 * Resolve + load the custom CA bundle for the current settings (cached per
 * path; invalidated with the rest of the network cache). Also mirrors the
 * bundle onto node's https.globalAgent so non-fetch consumers (ws, https)
 * trust the corporate proxy too. Returns undefined when none configured or
 * the file is unreadable (warned; default trust applies).
 */
function getCustomCa(settings: NetworkSettings): string[] | undefined {
    const path = resolveCaCertPath(settings.caCertPath);
    if (!path) {
        if (cachedCa) {
            cachedCa = undefined;
            try {
                delete (https.globalAgent.options as tlsTypes.ConnectionOptions).ca;
            } catch {
                /* best-effort */
            }
        }
        return undefined;
    }
    if (cachedCa && cachedCa.path === path) return cachedCa.ca;
    try {
        const ca = loadCaBundle(path);
        cachedCa = { path, ca };
        try {
            (https.globalAgent.options as tlsTypes.ConnectionOptions).ca = ca;
        } catch {
            /* best-effort */
        }
        console.log(`[Network] custom CA bundle loaded from ${path} (${ca.length} certs incl. built-in roots)`);
        return ca;
    } catch (error) {
        console.warn(`[Network] failed to load custom CA bundle from ${path}; using default trust:`, error);
        cachedCa = { path, ca: undefined };
        return undefined;
    }
}

export function normalizeProxySettings(proxy: unknown): ProxySettings {
    if (!proxy || typeof proxy !== 'object') {
        return { ...defaultNetworkSettings.proxy };
    }

    const raw = proxy as Partial<ProxySettings> & { noProxy?: unknown };
    const { enabled, type, host, port, username, password } = raw;
    const bypassRaw = typeof raw.bypass === 'string' ? raw.bypass : typeof raw.noProxy === 'string' ? raw.noProxy : undefined;
    const bypass = bypassRaw && bypassRaw.trim().length > 0 ? bypassRaw.trim() : undefined;
    return {
        enabled: Boolean(enabled),
        type: type === 'https' || type === 'socks5' || type === 'system' ? type : 'http',
        host: typeof host === 'string' ? host : '',
        port: clamp(typeof port === 'number' ? port : Number(port), 1, 65535) || defaultNetworkSettings.proxy.port,
        username: typeof username === 'string' && username.length > 0 ? username : undefined,
        password: typeof password === 'string' && password.length > 0 ? password : undefined,
        ...(bypass ? { bypass } : {}),
    };
}

function hasExplicitProxyEnabled(proxy: unknown): boolean {
    if (!proxy || typeof proxy !== 'object' || Array.isArray(proxy)) return false;
    const raw = proxy as Record<string, unknown>;
    return Object.prototype.hasOwnProperty.call(raw, 'enabled') && raw.enabled !== undefined && raw.enabled !== null;
}

function hasEnvProxy(env: Record<string, string | undefined> = process.env): boolean {
    return Boolean(
        env.all_proxy ||
            env.ALL_PROXY ||
            env.https_proxy ||
            env.HTTPS_PROXY ||
            env.http_proxy ||
            env.HTTP_PROXY ||
            env.SOCKS_SERVER,
    );
}

function normalizeNetworkSettings(raw: unknown): NetworkSettings {
    if (!raw || typeof raw !== 'object') {
        return { ...defaultNetworkSettings };
    }

    const source = raw as Partial<NetworkSettings>;
    const rawProxy = (source as Record<string, unknown>).proxy;

    return {
        proxy: normalizeProxySettings(rawProxy),
        proxyExplicit: hasExplicitProxyEnabled(rawProxy),
        timeout: normalizeRequestTimeout(source.timeout),
        retryAttempts: clamp(typeof source.retryAttempts === 'number' ? source.retryAttempts : Number(source.retryAttempts), 0, 10) || 0,
        llmTimeout: normalizeLlmTimer(source.llmTimeout, defaultNetworkSettings.llmTimeout),
        streamIdleTimeout: normalizeLlmTimer(source.streamIdleTimeout, defaultNetworkSettings.streamIdleTimeout),
        toolModelTimeout: normalizeLlmTimer(source.toolModelTimeout, defaultNetworkSettings.toolModelTimeout),
        requestLog: (source as Record<string, unknown>).requestLog === true,
        userAgent: typeof source.userAgent === 'string' && source.userAgent.trim().length > 0 ? source.userAgent.trim() : undefined,
        preferIpv4: typeof source.preferIpv4 === 'boolean' ? source.preferIpv4 : defaultNetworkSettings.preferIpv4,
        caCertPath:
            typeof (source as Record<string, unknown>).caCertPath === 'string' && ((source as Record<string, unknown>).caCertPath as string).trim().length > 0
                ? ((source as Record<string, unknown>).caCertPath as string).trim()
                : undefined,
    };
}

function loadSettingsFromStore(): NetworkSettings {
    try {
        const stored = databaseService.getSettings();
        if (!stored) {
            return { ...defaultNetworkSettings };
        }
        const parsed = JSON.parse(stored.settingsData);
        const network = (parsed && typeof parsed === 'object' ? parsed.network : undefined) as unknown;
        return normalizeNetworkSettings(network);
    } catch (error) {
        console.warn('Failed to read network settings, falling back to defaults:', error);
        return { ...defaultNetworkSettings };
    }
}

export function getNetworkSettings(): NetworkSettings {
    const now = Date.now();
    if (now - lastLoadedAt > 5_000) {
        cachedSettings = loadSettingsFromStore();
        lastLoadedAt = now;
    }
    return cachedSettings;
}

/** How long one background tool-model call may take: the user's limit, else the call's own (server-go toolmodel.CallTimeout). */
export function toolModelTimeoutMs(own: number): number {
    return getNetworkSettings().toolModelTimeout || own;
}

function disposeCachedDispatcher(): void {
    if (cachedProxyDispatcher) {
        const dispatcher = cachedProxyDispatcher;
        cachedProxyDispatcher = undefined;
        cachedDispatcherKey = undefined;
        dispatcher
            .close()
            .catch(error => {
                console.warn('Failed to close proxy dispatcher', error);
            })
            .finally(() => undefined);
    }

    if (cachedIpv4Agent) {
        const agent = cachedIpv4Agent;
        cachedIpv4Agent = undefined;
        cachedIpv4AgentKey = undefined;
        agent
            .close()
            .catch(error => {
                console.warn('Failed to close IPv4 agent', error);
            })
            .finally(() => undefined);
    }

    if (cachedCaAgent) {
        const agent = cachedCaAgent;
        cachedCaAgent = undefined;
        cachedCaAgentKey = undefined;
        agent
            .close()
            .catch(error => {
                console.warn('Failed to close CA agent', error);
            })
            .finally(() => undefined);
    }

    cachedCa = undefined;
}

type NetworkSettingsChangeListener = () => void;
const networkSettingsChangeListeners = new Set<NetworkSettingsChangeListener>();

/**
 * Register a listener invoked whenever network settings are invalidated
 * (i.e. saved or reset). Used by consumers that push proxy config into
 * long-lived Electron sessions (e.g. the auto-updater's session partition)
 * and need to re-apply it on change.
 */
export function onNetworkSettingsChanged(listener: NetworkSettingsChangeListener): () => void {
    networkSettingsChangeListeners.add(listener);
    return () => networkSettingsChangeListeners.delete(listener);
}

export function invalidateNetworkSettingsCache(): void {
    lastLoadedAt = 0;
    disposeCachedDispatcher();
    for (const listener of networkSettingsChangeListeners) {
        try {
            listener();
        } catch (error) {
            console.warn('Network settings change listener failed:', error);
        }
    }
}

/** How long one host's resolved system proxy is reused before asking Chromium again. */
const SYSTEM_PROXY_TTL_MS = 30_000;

const systemProxyCache = new Map<string, { uri: string | null; at: number }>();
const systemProxyDispatchers = new Map<string, Dispatcher>();
let cachedSystemDispatcher: SystemProxyDispatcher | undefined;
let cachedSystemDispatcherKey: string | null = null;

/**
 * Chromium's PAC answer (`PROXY 127.0.0.1:7890; DIRECT`, `SOCKS5 h:p`, `DIRECT`)
 * to a proxy URL, or null when this host goes out directly. Only the first
 * usable entry is honored — the later ones are fallbacks for a dead proxy,
 * which undici handles by failing the request instead.
 */
export function parseResolvedProxy(resolved: string): string | null {
    for (const part of resolved.split(';')) {
        const [rawScheme, authority] = part.trim().split(/\s+/);
        if (!rawScheme) continue;
        const scheme = rawScheme.toUpperCase();
        if (scheme === 'DIRECT') return null;
        if (!authority) continue;
        if (scheme === 'PROXY' || scheme === 'HTTP') return `http://${authority}`;
        if (scheme === 'HTTPS') return `https://${authority}`;
        if (scheme === 'SOCKS' || scheme === 'SOCKS5') return `socks5://${authority}`;
    }
    return null;
}

/** Turn a resolved proxy URL back into the settings shape the agents take. */
export function proxySettingsFromUri(uri: string): ProxySettings | null {
    try {
        const url = new URL(uri);
        if (!url.hostname) return null;
        const type: ProxyType = url.protocol === 'socks5:' ? 'socks5' : url.protocol === 'https:' ? 'https' : 'http';
        const port = Number(url.port) || (type === 'https' ? 443 : 80);
        return {
            enabled: true,
            type,
            host: url.hostname,
            port,
            username: url.username ? decodeURIComponent(url.username) : undefined,
            password: url.password ? decodeURIComponent(url.password) : undefined,
        };
    } catch {
        // A malformed PAC answer is treated as "go direct".
        return null;
    }
}

let goSystemProxy: ((target: string) => Promise<string | null>) | null = null;

/**
 * G359: the Go server reads the OS proxy settings and answers for them. The
 * headless sidecar has no Chromium: its shim's resolveProxy is "DIRECT" for
 * every URL, so "Follow system proxy" never proxied anything without this.
 */
export function useGoSystemProxy(fn: ((target: string) => Promise<string | null>) | null): void {
    goSystemProxy = fn;
    systemProxyCache.clear();
}

async function resolveSystemProxy(target: string): Promise<string | null> {
    try {
        if (goSystemProxy) return await goSystemProxy(target);
        if (app?.isReady?.()) {
            const resolved = await session.defaultSession.resolveProxy(target);
            return parseResolvedProxy(resolved);
        }
        // Headless alma-server (no Electron/Chromium, no Go proxy bridge): fall back
        // to HTTP_PROXY / HTTPS_PROXY / ALL_PROXY / NO_PROXY instead of going direct.
        return resolveEnvProxy(target, process.env, getNetworkSettings().proxy.bypass);
    } catch (error) {
        console.warn('[Network] system proxy lookup failed:', error);
        return null;
    }
}

/**
 * Last known system proxy for a host, without waiting on Chromium. Callers that
 * must hand back an agent synchronously (ws, the updater) use this; it is warm
 * because the same host was already fetched through the dispatcher below.
 */
/** Chromium resolves proxies for http(s) URLs; a ws:// address is the same hop. */
function httpEquivalent(target: string): URL | undefined {
    try {
        const url = new URL(target);
        if (url.protocol === 'ws:') url.protocol = 'http:';
        else if (url.protocol === 'wss:') url.protocol = 'https:';
        return url.hostname ? url : undefined;
    } catch {
        return undefined;
    }
}

export async function warmSystemProxy(target: string): Promise<void> {
    try {
        const url = httpEquivalent(target);
        if (!url || shouldBypassProxy(url, getNetworkSettings().proxy.bypass)) return;
        const uri = await resolveSystemProxy(url.href);
        systemProxyCache.set(url.hostname, { uri, at: Date.now() });
    } catch {
        // Warming is best-effort; a failure just means the next call goes direct.
    }
}

/**
 * go-bridge(turns) B10: the system proxy SystemProxyDispatcher would route a
 * request to `target` through (a proxy URL, or null to go direct), from the
 * same per-host cache. A Go turn's provider fetch asks this through
 * /__alma_go/turn/resolve-proxy, so both processes pick the same hop.
 */
export async function resolveSystemProxyFor(target: string): Promise<string | null> {
    const url = httpEquivalent(target);
    if (!url || shouldBypassProxy(url, getNetworkSettings().proxy.bypass)) return null;
    const cached = systemProxyCache.get(url.hostname);
    if (cached && Date.now() - cached.at < SYSTEM_PROXY_TTL_MS) return cached.uri;
    const uri = await resolveSystemProxy(url.origin);
    systemProxyCache.set(url.hostname, { uri, at: Date.now() });
    return uri;
}

/** What a worker thread needs to reach a host the way this thread would. */
export interface WorkerNetwork {
    /** The hop for that host, or null to go direct. */
    proxy: ProxySettings | null;
    /** The custom CA bundle, when one is set. */
    ca?: string[];
}

/**
 * The proxy and CA a worker thread should fetch `target` through. Its fetch
 * has its own global dispatcher, so the main thread's
 * installGlobalProxyDispatcher never reaches it: a local embedding model
 * downloaded from the embedding worker went straight to huggingface.co,
 * past network.proxy, and failed at once where only the proxy gets out
 * (Discord: xiangri1124).
 */
export async function workerNetworkFor(target: string): Promise<WorkerNetwork> {
    const settings = getNetworkSettings();
    const ca = getCustomCa(settings);
    const p = settings.proxy;
    let proxy: ProxySettings | null = null;
    if (!shouldBypassProxy(target, p.bypass)) {
        if (p.enabled && p.type === 'system') {
            const uri = await resolveSystemProxyFor(target).catch(() => null);
            proxy = uri ? proxySettingsFromUri(uri) : null;
        } else if (p.enabled && p.host && p.port) {
            proxy = p;
        }
    }
    return { proxy, ...(ca ? { ca } : {}) };
}

export function getCachedSystemProxy(host: string): ProxySettings | undefined {
    const entry = systemProxyCache.get(host);
    // Answered from the old entry, refreshed for the next call: a socket-only
    // host (the herdr relay) would otherwise keep a proxy app's old answer
    // until relaunch.
    if (entry && Date.now() - entry.at >= SYSTEM_PROXY_TTL_MS) void warmSystemProxy(`https://${host}/`);
    if (!entry || !entry.uri) return undefined;
    return proxySettingsFromUri(entry.uri) ?? undefined;
}

/**
 * Routes each request through whatever proxy the OS reports for its host, so a
 * desktop proxy app catches Alma's model traffic without TUN/"enhanced" mode.
 * A host whose answer is not cached yet is resolved first and dispatched on the
 * next tick — the alternative, going direct while the lookup runs, would send
 * exactly the first request (the one the user is waiting on) past the proxy.
 */
class SystemProxyDispatcher extends Dispatcher {
    private readonly direct: Dispatcher;
    private readonly ca: string[] | undefined;

    constructor(direct: Dispatcher, ca: string[] | undefined) {
        super();
        this.direct = direct;
        this.ca = ca;
    }

    private forUri(uri: string | null): Dispatcher {
        if (!uri) return this.direct;
        const existing = systemProxyDispatchers.get(uri);
        if (existing) return existing;
        const proxy = proxySettingsFromUri(uri);
        if (!proxy) return this.direct;
        const created = createProxyDispatcher(proxy, this.ca);
        systemProxyDispatchers.set(uri, created);
        return created;
    }

    dispatch(options: Dispatcher.DispatchOptions, handler: Dispatcher.DispatchHandler): boolean {
        const origin = typeof options.origin === 'string' ? options.origin : options.origin?.origin;
        let host: string | undefined;
        try {
            host = origin ? new URL(origin).hostname : undefined;
        } catch {
            // Unparseable origin: undici will fail it anyway, just go direct.
            host = undefined;
        }
        if (!origin || !host || shouldBypassProxy(origin, getNetworkSettings().proxy.bypass)) {
            return this.direct.dispatch(options, handler);
        }
        const cached = systemProxyCache.get(host);
        if (cached && Date.now() - cached.at < SYSTEM_PROXY_TTL_MS) {
            return this.forUri(cached.uri).dispatch(options, handler);
        }
        void resolveSystemProxy(origin)
            .then(uri => {
                systemProxyCache.set(host, { uri, at: Date.now() });
                this.forUri(uri).dispatch(options, handler);
            })
            .catch(() => {
                this.direct.dispatch(options, handler);
            });
        return true;
    }

    close(): Promise<void>;
    close(callback: () => void): void;
    close(callback?: () => void): Promise<void> | void {
        return callback ? this.direct.close(callback) : this.direct.close();
    }

    destroy(): Promise<void>;
    destroy(err: Error | null): Promise<void>;
    destroy(callback: () => void): void;
    destroy(err: Error | null, callback: () => void): void;
    destroy(errOrCallback?: Error | null | (() => void), callback?: () => void): Promise<void> | void {
        if (typeof errOrCallback === 'function') {
            return this.direct.destroy(errOrCallback);
        }
        if (callback) {
            return this.direct.destroy(errOrCallback ?? null, callback);
        }
        return this.direct.destroy(errOrCallback ?? null);
    }
}

function getSystemProxyDispatcher(settings: NetworkSettings): Dispatcher {
    const ca = getCustomCa(settings);
    const key = JSON.stringify([settings.preferIpv4, cachedCa?.path ?? null]);
    if (cachedSystemDispatcher && cachedSystemDispatcherKey === key) {
        return cachedSystemDispatcher;
    }
    cachedSystemDispatcherKey = key;
    const direct = settings.preferIpv4 ? getIpv4Agent(ca, cachedCa?.path ?? null) : ca ? getCaAgent(ca, cachedCa?.path ?? '') : new Agent();
    cachedSystemDispatcher = new SystemProxyDispatcher(direct, ca);
    return cachedSystemDispatcher;
}

const envProxyDispatchers = new Map<string, Dispatcher>();
let cachedEnvDispatcher: EnvProxyDispatcher | undefined;
let cachedEnvDispatcherKey: string | null = null;

/**
 * Fallback dispatcher when `network.proxy.enabled` is not explicitly set:
 * reads `all_proxy` / `https_proxy` / `http_proxy` / `SOCKS_SERVER` dynamically
 * via `resolveEnvProxy` while honoring `NO_PROXY`, private/LAN bypass rules,
 * and any configured `network.proxy.bypass` list.
 */
class EnvProxyDispatcher extends Dispatcher {
    private readonly direct: Dispatcher;
    private readonly ca: string[] | undefined;
    private readonly caKey: string | null;

    constructor(direct: Dispatcher, ca: string[] | undefined, caKey: string | null) {
        super();
        this.direct = direct;
        this.ca = ca;
        this.caKey = caKey;
    }

    private forUri(uri: string | null): Dispatcher {
        if (!uri) return this.direct;
        const key = `${this.caKey ?? ''}\0${uri}`;
        const existing = envProxyDispatchers.get(key);
        if (existing) return existing;
        const proxy = proxySettingsFromUri(uri);
        if (!proxy) return this.direct;
        const created = createProxyDispatcher(proxy, this.ca);
        envProxyDispatchers.set(key, created);
        return created;
    }

    dispatch(options: Dispatcher.DispatchOptions, handler: Dispatcher.DispatchHandler): boolean {
        const origin = typeof options.origin === 'string' ? options.origin : options.origin?.origin;
        if (!origin) {
            return this.direct.dispatch(options, handler);
        }
        // A name without a dot (http://ollama:11434 beside Alma in Docker,
        // http://nas) is on the user's own network: direct.
        const host = new URL(origin).hostname;
        if (!host.includes('.') && !host.startsWith('[')) return this.direct.dispatch(options, handler);
        const uri = resolveEnvProxy(origin, process.env, getNetworkSettings().proxy.bypass);
        return this.forUri(uri).dispatch(options, handler);
    }

    close(): Promise<void>;
    close(callback: () => void): void;
    close(callback?: () => void): Promise<void> | void {
        return callback ? this.direct.close(callback) : this.direct.close();
    }

    destroy(): Promise<void>;
    destroy(err: Error | null): Promise<void>;
    destroy(callback: () => void): void;
    destroy(err: Error | null, callback: () => void): void;
    destroy(errOrCallback?: Error | null | (() => void), callback?: () => void): Promise<void> | void {
        if (typeof errOrCallback === 'function') {
            return this.direct.destroy(errOrCallback);
        }
        if (callback) {
            return this.direct.destroy(errOrCallback ?? null, callback);
        }
        return this.direct.destroy(errOrCallback ?? null);
    }
}

function getEnvProxyDispatcher(settings: NetworkSettings): Dispatcher {
    const ca = getCustomCa(settings);
    const caKey = cachedCa?.path ?? null;
    const key = JSON.stringify([settings.preferIpv4, caKey]);
    if (cachedEnvDispatcher && cachedEnvDispatcherKey === key) {
        return cachedEnvDispatcher;
    }
    cachedEnvDispatcherKey = key;
    const direct = settings.preferIpv4 ? getIpv4Agent(ca, caKey) : ca && caKey ? getCaAgent(ca, caKey) : new Agent();
    cachedEnvDispatcher = new EnvProxyDispatcher(direct, ca, caKey);
    return cachedEnvDispatcher;
}

function getProxyDispatcher(settings: NetworkSettings): Dispatcher | undefined {
    const proxy = settings.proxy;
    if (!proxy.enabled) {
        if (!settings.proxyExplicit && hasEnvProxy()) {
            return getEnvProxyDispatcher(settings);
        }
        return undefined;
    }
    if (proxy.type === 'system') {
        return getSystemProxyDispatcher(settings);
    }
    if (!proxy.host || !proxy.port) {
        return undefined;
    }

    const ca = getCustomCa(settings);
    const key = JSON.stringify([proxy.type, proxy.host, proxy.port, proxy.username, proxy.password, settings.preferIpv4, cachedCa?.path ?? null]);
    if (cachedProxyDispatcher && cachedDispatcherKey === key) {
        return cachedProxyDispatcher;
    }

    disposeCachedDispatcher();

    cachedDispatcherKey = key;
    cachedProxyDispatcher = createProxyDispatcher(proxy, ca);

    return cachedProxyDispatcher;
}

/**
 * Get or create a plain undici Agent that forces IPv4 DNS resolution.
 * Used when preferIpv4 is enabled but no proxy is configured.
 * The dns option on fetch() is not supported by globalThis.fetch (Chromium/Node native),
 * so we must use an undici Agent with a custom connect.lookup to force IPv4.
 */
function getIpv4Agent(ca: string[] | undefined, caKey: string | null): Agent {
    const key = JSON.stringify([caKey]);
    if (!cachedIpv4Agent || cachedIpv4AgentKey !== key) {
        if (cachedIpv4Agent) {
            cachedIpv4Agent.close().catch(() => undefined);
        }
        cachedIpv4AgentKey = key;
        cachedIpv4Agent = new Agent({
            connect: {
                ...(ca ? { ca } : {}),
                lookup: (hostname, options, callback) => {
                    dns.lookup(hostname, { ...options, family: 4, verbatim: true }, callback);
                },
            },
        });
    }
    return cachedIpv4Agent;
}

/** Plain agent whose only job is carrying the custom CA (no proxy, no IPv4 pin). */
function getCaAgent(ca: string[], caKey: string): Agent {
    if (!cachedCaAgent || cachedCaAgentKey !== caKey) {
        if (cachedCaAgent) {
            cachedCaAgent.close().catch(() => undefined);
        }
        cachedCaAgentKey = caKey;
        cachedCaAgent = new Agent({ connect: { ca } });
    }
    return cachedCaAgent;
}

/** Direct dispatcher without proxy (retains preferIpv4 and custom CA for intranet/bypassed hosts). */
function getDirectDispatcher(settings: NetworkSettings): Dispatcher | undefined {
    const ca = getCustomCa(settings);
    const caKey = cachedCa?.path ?? null;
    if (settings.preferIpv4) {
        return getIpv4Agent(ca, caKey);
    }
    if (ca && caKey) {
        return getCaAgent(ca, caKey);
    }
    return undefined;
}

/**
 * Get the appropriate undici Dispatcher for the current network settings.
 * Returns a proxy dispatcher if proxy is enabled, an IPv4-only agent if
 * preferIpv4 is enabled, or undefined to use the default fetch behavior.
 */
function getDispatcher(settings: NetworkSettings): Dispatcher | undefined {
    const proxyDispatcher = getProxyDispatcher(settings);
    if (proxyDispatcher) {
        return proxyDispatcher;
    }
    return getDirectDispatcher(settings);
}

function getDispatcherForTarget(settings: NetworkSettings, target: RequestInfo | URL): { dispatcher: Dispatcher | undefined; proxied: boolean } {
    if (isLoopbackTarget(target)) {
        return { dispatcher: undefined, proxied: false };
    }
    if (shouldBypassProxy(target, settings.proxy.bypass)) {
        return { dispatcher: getDirectDispatcher(settings), proxied: false };
    }
    const proxyDispatcher = getProxyDispatcher(settings);
    if (proxyDispatcher) {
        return { dispatcher: proxyDispatcher, proxied: true };
    }
    return { dispatcher: getDirectDispatcher(settings), proxied: false };
}

/**
 * Get the undici proxy Dispatcher for use with discord.js REST client.
 * Returns undefined if proxy is not enabled.
 */
export function getProxyUndiciDispatcher(): Dispatcher | undefined {
    const settings = getNetworkSettings();
    return getProxyDispatcher(settings);
}

/**
 * Create a Node.js http.Agent for the configured proxy.
 * Used by libraries (like ws) that need a standard Node.js agent for proxy support.
 * Returns undefined if proxy is not enabled.
 */
export function getProxyNodeAgent(target?: string): HttpAgent | undefined {
    const settings = getNetworkSettings();
    if (target && shouldBypassProxy(target, settings.proxy.bypass)) {
        return undefined;
    }
    const ca = getCustomCa(settings);
    if (settings.proxy.enabled && settings.proxy.type === 'system') {
        // These callers cannot await, so they use the answer the dispatcher
        // already cached for this host and warm it for the next attempt (ws
        // reconnects, the updater retries) when it is missing.
        const url = target ? httpEquivalent(target) : undefined;
        if (!url) return undefined;
        const cached = getCachedSystemProxy(url.hostname);
        if (cached) return createProxyNodeAgent(cached, ca);
        void warmSystemProxy(url.href);
        return undefined;
    }
    return createProxyNodeAgent(settings.proxy, ca);
}

const baseFetch: typeof fetch = globalThis.fetch.bind(globalThis);

type InternalRequestInit = RequestInit & { dispatcher?: Dispatcher };

const delay = (ms: number) => new Promise(resolve => setTimeout(resolve, ms));

/**
 * Takes a caller's abort listener off again once nobody can read the body it
 * was kept for. By collection, as undici does for its own: watching the body
 * for its end would put a step in the way of every streamed chunk.
 */
const bodyFollowers = new FinalizationRegistry<() => void>(stopFollowing => stopFollowing());

function createAbortController(signal: AbortSignal | null | undefined, timeoutMs: number, timeoutSource: string) {
    const controller = new AbortController();
    let timedOut = false;
    let abortedExternally = false;
    // The timer covers the wait for RESPONSE HEADERS only — it is cleared as soon
    // as fetch resolves, so a long streaming body is never cut by it. Say so in
    // the error: "Request timeout" alone left users guessing which layer fired.
    const timeoutId =
        timeoutMs > 0
            ? setTimeout(() => {
                  timedOut = true;
                  controller.abort(new Error(`Request timeout: no response headers within ${Math.round(timeoutMs / 1000)}s (${timeoutSource})`));
              }, timeoutMs)
            : null;

    const onAbort = () => {
        abortedExternally = true;
        if (!controller.signal.aborted) {
            controller.abort(signal?.reason);
        }
    };

    if (signal) {
        if (signal.aborted) {
            onAbort();
        } else {
            signal.addEventListener('abort', onAbort);
        }
    }

    const stopFollowing = () => signal?.removeEventListener('abort', onAbort);
    let bodyHandedOver = false;

    return {
        signal: controller.signal,
        timedOut: () => timedOut,
        abortedExternally: () => abortedExternally,
        /**
         * The caller gets this response: its abort goes on ending the request
         * while the body is read. Without it a Stop in the middle of an answer
         * left the request open, and the model wrote (and billed) to the end.
         */
        handOver: (response: Response): Response => {
            if (signal && response.body) {
                bodyHandedOver = true;
                bodyFollowers.register(response.body, stopFollowing);
            }
            return response;
        },
        cleanup: () => {
            if (timeoutId) clearTimeout(timeoutId);
            if (!bodyHandedOver) stopFollowing();
        },
    };
}

function shouldRetryResponse(response: Response): boolean {
    if (response.ok) return false;
    const status = response.status;
    return status === 408 || status === 425 || status === 429 || status >= 500;
}

/** A Retry-After longer than this is a quota, not a window: the response goes back instead of waiting it out. */
export const MAX_RETRY_AFTER_MS = 5 * 60_000;

/**
 * How long the server asked to wait (`retry-after-ms`, or `Retry-After` as
 * seconds or an HTTP date), null when it did not say.
 */
export function retryAfterMs(headers: Headers | null | undefined, now = Date.now()): number | null {
    if (!headers) return null;
    const ms = headers.get('retry-after-ms')?.trim();
    if (ms && /^\d+(\.\d+)?$/.test(ms)) return Number(ms);
    const v = headers.get('retry-after')?.trim();
    if (!v) return null;
    if (/^\d+(\.\d+)?$/.test(v)) return Number(v) * 1000;
    const at = Date.parse(v);
    return Number.isNaN(at) ? null : Math.max(0, at - now);
}

/**
 * The wait before retry `attempt + 1`, or null to give up and return the
 * response. A 429 backs off from 1s to 30s (250ms to 5s ended ten retries
 * inside one 60s rate-limit window), anything else from 250ms to 5s; a
 * Retry-After the server sends is waited out when it is longer
 * (GitHub alma-releases#919, Discord: ziop).
 */
export function retryDelayMs(attempt: number, status: number | null, headers?: Headers | null, now = Date.now()): number | null {
    const backoff = status === 429 ? clamp(1_000 * 2 ** attempt, 1_000, 30_000) : clamp(250 * 2 ** attempt, 250, 5_000);
    const after = retryAfterMs(headers, now);
    if (after === null) return backoff;
    if (after > MAX_RETRY_AFTER_MS) return null;
    return Math.max(backoff, after);
}

/** Waits `ms`, or rejects with an AbortError as soon as `signal` aborts. */
function waitForRetry(ms: number, signal: AbortSignal | null | undefined): Promise<void> {
    if (!signal) return delay(ms).then(() => undefined);
    if (signal.aborted) return Promise.reject(new DOMException('This operation was aborted', 'AbortError'));
    return new Promise((resolve, reject) => {
        const onAbort = () => {
            clearTimeout(timer);
            reject(new DOMException('This operation was aborted', 'AbortError'));
        };
        const timer = setTimeout(() => {
            signal.removeEventListener('abort', onAbort);
            resolve();
        }, ms);
        signal.addEventListener('abort', onAbort, { once: true });
    });
}

function isAbortError(error: unknown): boolean {
    return Boolean(error && typeof error === 'object' && 'name' in error && (error as { name: string }).name === 'AbortError');
}

function isLoopbackTarget(input: RequestInfo | URL): boolean {
    let host: string | undefined;
    try {
        if (typeof input === 'string') {
            host = new URL(input).hostname;
        } else if (input instanceof URL) {
            host = input.hostname;
        } else if (input instanceof Request) {
            host = new URL(input.url).hostname;
        }
    } catch {
        return false;
    }
    if (!host) return false;
    return isLoopbackHost(host);
}

// Per-request timeout/retry hints (see network-hints.ts): consumed and STRIPPED here,
// never sent upstream. Callers that construct their own RequestInit can set
// `almaTimeoutMs` / `almaRetryAttempts` directly instead.
// `almaWatchedStream`: the request is a generation whose silence the turn's
// inactivity watchdog judges (it carries an activity key).
type FetchOverrides = { almaTimeoutMs?: number; almaRetryAttempts?: number; almaWatchedStream?: boolean };

function takeFetchHintHeaders(headers: Headers, init: FetchOverrides): FetchOverrides {
    const overrides: FetchOverrides = { ...init };
    // Consumed by wrapFetchWithOpenAIStreamFix before this point; never sent upstream.
    if (headers.has(ALMA_ACTIVITY_KEY_HEADER)) overrides.almaWatchedStream = true;
    headers.delete(ALMA_ACTIVITY_KEY_HEADER);
    const timeout = headers.get(ALMA_TIMEOUT_HEADER);
    if (timeout !== null) {
        headers.delete(ALMA_TIMEOUT_HEADER);
        const parsed = Number(timeout);
        if (Number.isFinite(parsed) && overrides.almaTimeoutMs === undefined) overrides.almaTimeoutMs = parsed;
    }
    const retries = headers.get(ALMA_RETRY_ATTEMPTS_HEADER);
    if (retries !== null) {
        headers.delete(ALMA_RETRY_ATTEMPTS_HEADER);
        const parsed = Number(retries);
        if (Number.isFinite(parsed) && overrides.almaRetryAttempts === undefined) overrides.almaRetryAttempts = parsed;
    }
    return overrides;
}

/**
 * A model provider's fetch: a request that names no timeout or retry count of
 * its own gets the LLM ones (Settings → Network → LLM timeout, no transport
 * retries), as chat turns already ask for with their hint headers.
 *
 * Without it every other model call — the activity analyzer, suggestions,
 * titles, summaries — ran under the general 30s header timer with 3 retries.
 * A reasoning model answering a non-streaming call sends no header until it
 * is done, so each attempt was cancelled at 30s (a 499 at the provider) and
 * sent again, four times a call, every call (X: @AnderLu29).
 */
export function withLLMRequestDefaults(fetchImpl: typeof fetch): typeof fetch {
    return (input, init = {}) => {
        const own = init as FetchOverrides;
        const headers = new Headers(init.headers ?? undefined);
        const next: RequestInit & FetchOverrides = { ...init };
        // Fast on a provider row's model: service_tier on the body, the hint
        // never sent upstream.
        const body = applyServiceTierHint(headers, init.body);
        if (body !== init.body || init.headers !== undefined) {
            next.headers = headers;
            next.body = body as BodyInit | null | undefined;
        }
        if (own.almaTimeoutMs === undefined && !headers.has(ALMA_TIMEOUT_HEADER)) next.almaTimeoutMs = getNetworkSettings().llmTimeout;
        if (own.almaRetryAttempts === undefined && !headers.has(ALMA_RETRY_ATTEMPTS_HEADER)) next.almaRetryAttempts = 0;
        return fetchImpl(input, next);
    };
}

export type TransportTimeouts = { headersTimeout?: number; bodyTimeout?: number };

/**
 * undici's own timeouts for one request, when a limit Alma exposes has to be
 * the one in force.
 *
 * Every fetch also runs under undici's built-in 300s headersTimeout and
 * bodyTimeout, which no setting reached, so they quietly capped the settings
 * that did. A generation's silence is judged by the turn's inactivity watchdog
 * (Settings → Network → Stream idle timeout, up to an hour), yet a stream
 * silent for 300s died with `BodyTimeoutError` whatever that said. Silence that
 * long is ordinary: gateways that buffer a tool call send nothing while the
 * model writes the arguments (a 10KB file was 96s of dead air on one), so a
 * large Write never arrived, and every retry regenerated it into the same wall.
 * Likewise a header timer of more than 300s (network.llmTimeout) was cut at 300s.
 *
 *  - watched stream → no body timeout: the watchdog owns silence, aborts the
 *    request itself, and the 4h generation watchdog backs it up;
 *  - a caller's own positive header timer → no undici header timeout: the
 *    caller's timer is the limit. Without a timer (0 = none) undici's stays as
 *    the backstop, as before.
 */
export function transportTimeoutsFor(callerHeaderTimerMs: number | null, watchedStream: boolean): TransportTimeouts | null {
    const timeouts: TransportTimeouts = {};
    if (callerHeaderTimerMs !== null && callerHeaderTimerMs > 0) timeouts.headersTimeout = 0;
    if (watchedStream) timeouts.bodyTimeout = 0;
    return Object.keys(timeouts).length > 0 ? timeouts : null;
}

/**
 * One request's undici timeouts, set on its dispatch. It wraps a SHARED
 * dispatcher (proxy agent, IPv4 agent, the global one), so it never closes it.
 */
export class TransportTimeoutDispatcher extends Dispatcher {
    constructor(
        private readonly inner: Dispatcher,
        private readonly timeouts: TransportTimeouts
    ) {
        super();
    }

    dispatch(options: Dispatcher.DispatchOptions, handler: Dispatcher.DispatchHandler): boolean {
        return this.inner.dispatch({ ...options, ...this.timeouts }, handler);
    }

    close(): Promise<void>;
    close(callback: () => void): void;
    close(callback?: () => void): Promise<void> | void {
        if (callback) return void queueMicrotask(callback);
        return Promise.resolve();
    }

    destroy(): Promise<void>;
    destroy(err: Error | null): Promise<void>;
    destroy(callback: () => void): void;
    destroy(err: Error | null, callback: () => void): void;
    destroy(errOrCallback?: Error | null | (() => void), callback?: () => void): Promise<void> | void {
        const cb = typeof errOrCallback === 'function' ? errOrCallback : callback;
        if (cb) return void queueMicrotask(cb);
        return Promise.resolve();
    }
}

function withTransportTimeouts(dispatcher: Dispatcher | undefined, timeouts: TransportTimeouts | null): Dispatcher | undefined {
    if (!timeouts) return dispatcher;
    // No dispatcher of its own (loopback): fetch would use the global one.
    return new TransportTimeoutDispatcher(dispatcher ?? getGlobalDispatcher(), timeouts);
}

/**
 * Which setting the header timer came from, for the timeout error: users
 * raised the wrong knob (or one past its cap) because the old text only said
 * "adjustable in Settings → Network".
 */
export function describeTimeoutSource(overrides: FetchOverrides): string {
    if (typeof overrides.almaTimeoutMs === 'number') {
        return `per-request timeout; AI generation uses network.llmTimeout — Settings → Network → AI Generation Timeouts, 10s–${MAX_LLM_TIMER_MS / 3_600_000}h, 0 = no limit`;
    }
    return `network.timeout — Settings → Network → Request Timeout, ${REQUEST_TIMEOUT_MIN_MS / 1000}–${REQUEST_TIMEOUT_MAX_MS / 1000}s`;
}

/** "POST api.example.com/v1/chat/completions" — host and path only, never the query string. */
function describeRequest(input: RequestInfo | URL, method: string | undefined): string {
    try {
        const url = typeof input === 'string' ? new URL(input) : input instanceof URL ? input : new URL((input as Request).url);
        return `${(method ?? 'GET').toUpperCase()} ${url.host}${url.pathname}`;
    } catch {
        return `${(method ?? 'GET').toUpperCase()} <unparseable url>`;
    }
}

const REQUEST_LOG_FILE = 'network-requests.log';
const REQUEST_LOG_MAX_BYTES = 5 * 1024 * 1024;
let requestLogPath: string | null = null;

/** Where the request log lives; null before the app is ready. */
export function getRequestLogPath(): string | null {
    if (requestLogPath) return requestLogPath;
    try {
        const dir = app?.getPath?.('userData');
        if (!dir) return null;
        requestLogPath = path.join(dir, REQUEST_LOG_FILE);
        return requestLogPath;
    } catch {
        return null;
    }
}

/**
 * The request-lifecycle log a user turns on to see which layer failed: one
 * line per attempt with the timeout in force, the time to headers, and the
 * outcome. Rotates once (.1) at 5MB so it can be left on.
 */
function logRequest(line: string): void {
    const stamped = `${new Date().toISOString()} ${line}`;
    console.log(`[net] ${line}`);
    emitSSEDebug(stamped, 'api');
    const file = getRequestLogPath();
    if (!file) return;
    try {
        try {
            if (fs.statSync(file).size > REQUEST_LOG_MAX_BYTES) fs.renameSync(file, `${file}.1`);
        } catch {
            /* no file yet */
        }
        fs.appendFileSync(file, `${stamped}\n`);
    } catch (error) {
        console.warn('[net] request log write failed:', error instanceof Error ? error.message : String(error));
    }
}

const networkFetchOnce: typeof fetch = async (input, init = {}) => {
    if (input instanceof Request) {
        console.warn('networkFetch received a Request object; falling back to native fetch without overrides.');
        return baseFetch(input, init);
    }

    const settings = getNetworkSettings();
    const loopback = isLoopbackTarget(input);
    const headers = new Headers(init.headers ?? undefined);
    if (settings.userAgent && !loopback) {
        headers.set('User-Agent', settings.userAgent);
    } else {
        const magpieUA = magpieAgentUserAgent(headers, app.getVersion());
        if (magpieUA) headers.set('User-Agent', magpieUA);
    }

    const { dispatcher, proxied } = getDispatcherForTarget(settings, input);
    const proxyDesc = proxied ? describeProxyServer(settings.proxy) : null;
    // Allow callers (e.g. long-running image generation, the compaction summarizer)
    // to override the global network timeout / retry count via non-standard fields
    // on RequestInit or the x-alma-* hint headers (stripped above).
    const overrides = takeFetchHintHeaders(headers, init as FetchOverrides);
    const retryOverride = overrides.almaRetryAttempts;
    const retries = clamp(typeof retryOverride === 'number' ? retryOverride : settings.retryAttempts, 0, 10);
    const timeoutOverride = overrides.almaTimeoutMs;
    // A caller's own timeout may be 0 (no header timer — the caller has its own
    // stream watchdog) or up to an hour; the global default keeps its old range.
    const timeoutMs =
        typeof timeoutOverride === 'number'
            ? timeoutOverride <= 0
                ? 0
                : clamp(timeoutOverride, 1_000, MAX_LLM_TIMER_MS)
            : clamp(settings.timeout, 1_000, 300_000);
    const baseTimeoutSource = describeTimeoutSource(overrides);
    const timeoutSource = proxyDesc ? `${baseTimeoutSource}; via proxy ${proxyDesc}` : baseTimeoutSource;
    const requestDispatcher = withTransportTimeouts(
        dispatcher,
        transportTimeoutsFor(typeof timeoutOverride === 'number' ? timeoutMs : null, overrides.almaWatchedStream === true)
    );
    const log = settings.requestLog ? `${describeRequest(input, init.method)}${proxyDesc ? ` [via ${proxyDesc}]` : ''}` : null;

    let attempt = 0;
    let lastError: unknown;

    while (attempt <= retries) {
        const abortController = createAbortController(init.signal, timeoutMs, timeoutSource);
        let wait = retryDelayMs(attempt, null) ?? 0;
        const startedAt = Date.now();
        try {
            const response = await baseFetch(input, {
                ...init,
                headers,
                dispatcher: requestDispatcher,
                signal: abortController.signal,
            } as InternalRequestInit);
            if (log)
                logRequest(
                    `${log} attempt ${attempt + 1}/${retries + 1} timeout=${timeoutMs}ms -> HTTP ${response.status} headers in ${Date.now() - startedAt}ms`
                );

            if (!shouldRetryResponse(response) || attempt === retries) {
                return abortController.handOver(response);
            }
            const after = retryDelayMs(attempt, response.status, response.headers);
            if (after === null) {
                return abortController.handOver(response);
            }
            wait = after;

            lastError = new Error(`HTTP ${response.status}`);
            await response.arrayBuffer().catch(() => undefined);
        } catch (error) {
            lastError = error;
            const abortTriggered = isAbortError(error);
            if (log) {
                const why = abortController.timedOut()
                    ? 'header timeout'
                    : abortController.abortedExternally()
                      ? 'aborted by caller'
                      : error instanceof Error
                        ? error.message
                        : String(error);
                logRequest(`${log} attempt ${attempt + 1}/${retries + 1} timeout=${timeoutMs}ms -> FAILED after ${Date.now() - startedAt}ms: ${why}`);
            }
            if (abortController.abortedExternally() || (abortTriggered && !abortController.timedOut())) {
                throw error;
            }
            if (attempt === retries) {
                throw error;
            }
        } finally {
            abortController.cleanup();
        }

        await waitForRetry(wait, init.signal);
        attempt += 1;
    }

    throw lastError instanceof Error ? lastError : new Error('Network request failed');
};

/**
 * Every request Alma sends; one carrying several API keys in its auth header
 * (a key field of `sk-a,sk-b`) tries them in turn (multi-key-fetch.ts).
 */
export const networkFetch: typeof fetch = withMultiKeyRotation(networkFetchOnce);

/**
 * Wrap a custom fetch function with proxy support.
 * If customFetch is provided, it will be called with the proxy dispatcher added to the options.
 * If customFetch is not provided, networkFetch will be used.
 *
 * @param customFetch - Optional custom fetch function to wrap
 * @returns A fetch function that applies proxy settings
 */
export function wrapFetchWithProxy(customFetch?: typeof fetch): typeof fetch {
    if (!customFetch) {
        return networkFetch;
    }

    return async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const settings = getNetworkSettings();
        const loopback = isLoopbackTarget(input);
        const { dispatcher } = getDispatcherForTarget(settings, input);

        // Add User-Agent if configured (skip for loopback so plugin proxies see clean headers)
        const headers = new Headers(init?.headers ?? undefined);
        if (settings.userAgent && !loopback) {
            headers.set('User-Agent', settings.userAgent);
        }
        // Never leak the x-alma-* hint headers upstream; forward them as RequestInit
        // fields so a custom fetch that delegates to networkFetch still honors them.
        const overrides = takeFetchHintHeaders(headers, (init ?? {}) as FetchOverrides);

        // Call the custom fetch with the dispatcher (proxy or IPv4 agent).
        // For loopback (plugin local proxies like cursor-auth/codex-auth) we must
        // not tunnel through the user's HTTP/SOCKS proxy or IPv4 agent.
        return customFetch(input, {
            ...init,
            ...overrides,
            headers,
            dispatcher,
        } as InternalRequestInit);
    };
}

/**
 * A global undici Dispatcher that routes *every* main-process `globalThis.fetch`
 * call through the configured network proxy — including plugins' **bare** fetches
 * (e.g. OpenAI Codex Auth's fetchModels / OAuth / quota refresh). Those calls
 * never pass through networkFetch / wrapFetchWithProxy, so without this they would
 * bypass `network.proxy` entirely and hit the upstream directly.
 *
 * Behavior:
 *  - Per-request dispatchers (set explicitly by networkFetch / wrapFetchWithProxy)
 *    take precedence over the global dispatcher, so existing wrapped fetches are
 *    unaffected — this only catches fetches that set no dispatcher of their own.
 *  - Loopback targets (local API server, plugin auth proxies) are never proxied;
 *    they fall through to the original default dispatcher.
 *  - Proxy / IPv4 settings are resolved lazily per dispatch via getDispatcher(),
 *    so toggling the proxy in Settings takes effect immediately (and reuses the
 *    same cached dispatcher as every other fetch path).
 */
class GlobalProxyRoutingDispatcher extends Dispatcher {
    private readonly fallback: Dispatcher;

    constructor(fallback: Dispatcher) {
        super();
        this.fallback = fallback;
    }

    private route(origin: string | URL | undefined): Dispatcher {
        let host: string | undefined;
        try {
            const url = typeof origin === 'string' ? new URL(origin) : origin instanceof URL ? origin : undefined;
            host = url?.hostname;
        } catch {
            host = undefined;
        }
        if (host && isLoopbackHost(host)) {
            return this.fallback;
        }
        const settings = getNetworkSettings();
        if (origin && shouldBypassProxy(origin, settings.proxy.bypass)) {
            return getDirectDispatcher(settings) ?? this.fallback;
        }
        return getDispatcher(settings) ?? this.fallback;
    }

    dispatch(options: Dispatcher.DispatchOptions, handler: Dispatcher.DispatchHandler): boolean {
        return this.route(options.origin).dispatch(options, handler);
    }

    close(): Promise<void>;
    close(callback: () => void): void;
    close(callback?: () => void): Promise<void> | void {
        return callback ? this.fallback.close(callback) : this.fallback.close();
    }

    destroy(): Promise<void>;
    destroy(err: Error | null): Promise<void>;
    destroy(callback: () => void): void;
    destroy(err: Error | null, callback: () => void): void;
    destroy(errOrCallback?: Error | null | (() => void), callback?: () => void): Promise<void> | void {
        if (typeof errOrCallback === 'function') {
            return this.fallback.destroy(errOrCallback);
        }
        if (callback) {
            return this.fallback.destroy(errOrCallback ?? null, callback);
        }
        return this.fallback.destroy(errOrCallback ?? null);
    }
}

let globalDispatcherInstalled = false;

/**
 * Install the global proxy routing dispatcher so that *all* main-process fetches
 * — including plugin-internal bare `globalThis.fetch` calls — honor the configured
 * network proxy. Idempotent; call once during startup before plugins activate.
 */
export function installGlobalProxyDispatcher(): void {
    if (globalDispatcherInstalled) return;
    globalDispatcherInstalled = true;
    try {
        const fallback = getGlobalDispatcher();
        setGlobalDispatcher(new GlobalProxyRoutingDispatcher(fallback));
        console.log('[Network] Global proxy routing dispatcher installed — plugin fetches now honor network.proxy');
    } catch (error) {
        globalDispatcherInstalled = false;
        console.warn('[Network] Failed to install global proxy routing dispatcher:', error);
    }
}

export interface ProxyTestResult {
    ok: boolean;
    status?: number;
    latencyMs?: number;
    ip?: string;
    countryCode?: string;
    countryFlag?: string;
    error?: string;
}

const DEFAULT_PROXY_TEST_URL = 'https://icanhazip.com';

/**
 * Build Electron session proxy configuration from network settings.
 * Returns proxy config for use with session.setProxy().
 */
export function buildElectronProxyConfig(): Electron.ProxyConfig {
    const settings = getNetworkSettings();
    const proxy = settings.proxy;

    if (!proxy.enabled) {
        return { mode: 'direct' as const };
    }

    // Chromium reads the OS settings itself; this is the one case where the
    // web views and the main process were never out of step.
    if (proxy.type === 'system') {
        return { mode: 'system' as const };
    }

    if (!proxy.host || !proxy.port) {
        return { mode: 'direct' as const };
    }

    // Build proxy rules string
    // Format: [<scheme>=]<uri>[;<uri>...]
    // For SOCKS5: socks5://host:port
    // For HTTP/HTTPS: http://host:port (works for both http and https targets)
    let proxyUrl: string;
    if (proxy.type === 'socks5') {
        proxyUrl = `socks5://${proxy.host}:${proxy.port}`;
    } else {
        // HTTP and HTTPS proxies use the same format
        proxyUrl = `http://${proxy.host}:${proxy.port}`;
    }

    return {
        mode: 'fixed_servers' as const,
        proxyRules: proxyUrl,
        proxyBypassRules: buildChildNoProxy(proxy.bypass),
    };
}

/**
 * Apply proxy settings to an Electron session.
 * Call this after creating a BrowserWindow to route its traffic through the configured proxy.
 */
export async function applyProxyToSession(session: Electron.Session): Promise<void> {
    const proxyConfig = buildElectronProxyConfig();
    await session.setProxy(proxyConfig);
}

/**
 * Set up proxy authentication for a webContents.
 * Call this after creating a BrowserWindow to handle proxy authentication.
 */
export function setupProxyAuth(webContents: Electron.WebContents): void {
    const settings = getNetworkSettings();
    const proxy = settings.proxy;

    if (proxy.enabled && proxy.username) {
        webContents.on('login', (event, _details, authInfo, callback) => {
            // Only respond to proxy authentication requests
            if (authInfo.isProxy) {
                event.preventDefault();
                callback(proxy.username!, proxy.password || '');
            }
        });
    }
}

export async function testProxyConnection(proxy: ProxySettings, testUrl: string = DEFAULT_PROXY_TEST_URL, timeoutMs = 8_000): Promise<ProxyTestResult> {
    const normalized = normalizeProxySettings(proxy);
    if (!normalized.enabled) {
        return { ok: false, error: 'Proxy disabled' };
    }
    if (normalized.type !== 'system' && (!normalized.host || !normalized.port)) {
        return { ok: false, error: 'Proxy host/port required' };
    }

    // `system` has no fixed server to test: run the request through the same
    // per-host resolution the app uses, so the result is what Alma will do.
    const dispatcher =
        normalized.type === 'system'
            ? getSystemProxyDispatcher({ ...getNetworkSettings(), proxy: normalized })
            : createProxyDispatcher(normalized, getCustomCa(getNetworkSettings()));
    const controller = new AbortController();
    const timeoutId = setTimeout(() => controller.abort(new Error('Proxy test timeout')), timeoutMs);
    const started = Date.now();

    try {
        const response = await baseFetch(testUrl, {
            dispatcher,
            signal: controller.signal,
        } as InternalRequestInit);

        const latencyMs = Date.now() - started;
        if (response.ok) {
            let ip: string | undefined;
            try {
                ip = (await response.text()).trim();
            } catch {
                ip = undefined;
            }
            let countryCode: string | undefined;
            if (ip) {
                try {
                    const countryRes = await baseFetch(`https://api.country.is/${encodeURIComponent(ip)}`, {
                        dispatcher,
                        signal: controller.signal,
                    } as InternalRequestInit);
                    if (countryRes.ok) {
                        const json = (await countryRes.json()) as { country?: string };
                        countryCode = json.country;
                    }
                } catch {
                    // ignore country lookup errors
                }
            }
            const countryFlag =
                countryCode && countryCode.length === 2
                    ? String.fromCodePoint(
                          ...countryCode
                              .toUpperCase()
                              .split('')
                              .map(c => 0x1f1e6 - 65 + c.charCodeAt(0))
                      )
                    : undefined;
            return { ok: true, status: response.status, latencyMs, ip, countryCode, countryFlag };
        }
        return { ok: false, status: response.status, latencyMs, error: `HTTP ${response.status}` };
    } catch (error) {
        return { ok: false, error: error instanceof Error ? error.message : String(error) };
    } finally {
        clearTimeout(timeoutId);
        // Ensure we don't leak sockets
        if (typeof dispatcher.close === 'function') {
            await dispatcher.close().catch(() => undefined);
        }
    }
}

// ============================================================================
// Stream Chunk Timeout Utilities
// ============================================================================

/**
 * Error thrown when no data is received from a stream within the timeout period.
 * This typically happens when the API provider runs out of quota or encounters
 * an internal error after the connection has been established.
 */
export class StreamChunkTimeoutError extends Error {
    constructor(timeoutMs: number) {
        super(
            `Stream stalled: no data received for ${Math.round(timeoutMs / 1000)}s. This may indicate the API provider has run out of quota or encountered an internal error.`
        );
        this.name = 'StreamChunkTimeoutError';
    }
}

/** Default timeout (in ms) to wait for each stream chunk before considering the stream stalled. */
const DEFAULT_STREAM_CHUNK_TIMEOUT_MS = 90_000; // 90 seconds — generous for slow models / thinking

/**
 * Wraps an async iterable (e.g. OpenAI SDK stream) with a per-chunk timeout.
 * If no new chunk arrives within `timeoutMs`, a `StreamChunkTimeoutError` is thrown.
 *
 * Usage:
 * ```ts
 * const stream = await client.chat.completions.create(payload);
 * for await (const chunk of withStreamChunkTimeout(stream)) { ... }
 * ```
 */
export async function* withStreamChunkTimeout<T>(source: AsyncIterable<T>, timeoutMs: number = DEFAULT_STREAM_CHUNK_TIMEOUT_MS): AsyncGenerator<T> {
    const iterator = source[Symbol.asyncIterator]();

    while (true) {
        let timeoutId: ReturnType<typeof setTimeout> | undefined;
        try {
            const result = await Promise.race([
                iterator.next(),
                new Promise<never>((_, reject) => {
                    timeoutId = setTimeout(() => reject(new StreamChunkTimeoutError(timeoutMs)), timeoutMs);
                    // Allow the timer to not keep the process alive
                    if (typeof timeoutId === 'object' && 'unref' in timeoutId) {
                        (timeoutId as NodeJS.Timeout).unref();
                    }
                }),
            ]);

            if (result.done) {
                return;
            }

            yield result.value;
        } finally {
            if (timeoutId !== undefined) {
                clearTimeout(timeoutId);
            }
        }
    }
}

/**
 * Same as `withStreamChunkTimeout` but for ReadableStreamDefaultReader.
 * Wraps `reader.read()` calls with a per-read timeout.
 */
export async function readWithTimeout(
    reader: ReadableStreamDefaultReader<Uint8Array>,
    timeoutMs: number = DEFAULT_STREAM_CHUNK_TIMEOUT_MS
): Promise<ReadableStreamReadResult<Uint8Array>> {
    let timeoutId: ReturnType<typeof setTimeout> | undefined;
    try {
        return await Promise.race([
            reader.read(),
            new Promise<never>((_, reject) => {
                timeoutId = setTimeout(() => reject(new StreamChunkTimeoutError(timeoutMs)), timeoutMs);
                if (typeof timeoutId === 'object' && 'unref' in timeoutId) {
                    (timeoutId as NodeJS.Timeout).unref();
                }
            }),
        ]);
    } finally {
        if (timeoutId !== undefined) {
            clearTimeout(timeoutId);
        }
    }
}

// ============================================================================
// SSE Debug Event Emitter — streams raw SSE lines to debug UI
// ============================================================================

export interface SSEDebugEvent {
    line: string;
    source: 'api' | 'injected' | 'delta';
}

type SSEDebugListener = (event: SSEDebugEvent) => void;
const _sseDebugListeners = new Set<SSEDebugListener>();

// File logging — only active when debug panel is open (listener connected)
import * as fs from 'fs';
import * as path from 'path';

let _sseDebugLogStream: fs.WriteStream | null = null;
let _sseDebugLogStartTime: number | null = null;

function startDebugLog() {
    if (_sseDebugLogStream) return;
    const logDir = app?.getPath?.('userData') ?? '/tmp';
    const logPath = path.join(logDir, 'sse-debug.log');
    _sseDebugLogStream = fs.createWriteStream(logPath, { flags: 'w' });
    _sseDebugLogStartTime = Date.now();
    _sseDebugLogStream.write(`# SSE Debug Log — started ${new Date().toISOString()}\n`);
    console.log(`[SSE Debug] Logging to ${logPath}`);
}

function stopDebugLog() {
    if (_sseDebugLogStream) {
        _sseDebugLogStream.end();
        _sseDebugLogStream = null;
        _sseDebugLogStartTime = null;
    }
}

// go-bridge(turns): B4 — a Go-driven turn reads its provider's SSE in the Go
// process; it sends the raw lines here (emitSSEDebug) only while someone is
// listening, so it is told when that changes.
const _sseDebugActiveHooks = new Set<(active: boolean) => void>();

/** Whether emitSSEDebug currently goes anywhere (the debug panel is open). */
export function isSSEDebugActive(): boolean {
    return _sseDebugLogStream !== null || _sseDebugListeners.size > 0;
}

/** Called with isSSEDebugActive() whenever it may have changed; returns the unsubscribe. */
export function onSSEDebugActiveChange(hook: (active: boolean) => void): () => void {
    _sseDebugActiveHooks.add(hook);
    return () => {
        _sseDebugActiveHooks.delete(hook);
    };
}

function notifySSEDebugActive() {
    const active = isSSEDebugActive();
    for (const hook of _sseDebugActiveHooks) {
        try {
            hook(active);
        } catch {
            /* one hook must not stop the others */
        }
    }
}

export function onSSEDebugEvent(listener: SSEDebugListener): () => void {
    _sseDebugListeners.add(listener);
    startDebugLog();
    notifySSEDebugActive();
    return () => {
        _sseDebugListeners.delete(listener);
        // Stop file logging when no listeners remain (debug panel closed)
        if (_sseDebugListeners.size === 0) {
            stopDebugLog();
        }
        notifySSEDebugActive();
    };
}

export function emitSSEDebug(line: string, source: SSEDebugEvent['source'] = 'api') {
    // Only log/emit when debug panel is open (has listeners or log stream active)
    if (!_sseDebugLogStream && _sseDebugListeners.size === 0) return;

    if (_sseDebugLogStream) {
        const elapsed = _sseDebugLogStartTime ? ((Date.now() - _sseDebugLogStartTime) / 1000).toFixed(2) : '0.00';
        _sseDebugLogStream.write(`${elapsed}s [${source}] ${line}\n`);
    }

    if (_sseDebugListeners.size > 0) {
        const event: SSEDebugEvent = { line, source };
        for (const listener of _sseDebugListeners) {
            listener(event);
        }
    }
}

/** Emit delta tracker output to the debug stream so it appears alongside SSE events */
export function emitDebugDelta(deltas: ReadonlyArray<{ type: string; partIndex?: number }>) {
    if ((_sseDebugListeners.size === 0 && !_sseDebugLogStream) || deltas.length === 0) return;
    for (const d of deltas) {
        emitSSEDebug(JSON.stringify(d), 'delta');
    }
}

/** Emit a snapshot of current streaming parts for diagnostic purposes */
export function emitDebugPartsSnapshot(label: string, parts: Array<{ type?: string; state?: string; toolCallId?: string }>) {
    if (!_sseDebugLogStream) return;
    const summary = parts.map((p, i) => `[${i}]${p.type || '?'}(${p.state || '-'}${p.toolCallId ? ',' + p.toolCallId.slice(-8) : ''})`).join(' ');
    emitSSEDebug(`PARTS_SNAPSHOT ${label}: ${parts.length} parts — ${summary}`, 'delta');
}

// ============================================================================
// OpenAI Stream Fix Utilities
// ============================================================================

function isPlainRecord(value: unknown): value is Record<string, unknown> {
    return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isNonEmptyString(value: unknown): value is string {
    return typeof value === 'string' && value.length > 0;
}

function asNonNegIndex(value: unknown): number | undefined {
    return typeof value === 'number' && Number.isInteger(value) && value >= 0 ? value : undefined;
}

function fixStatelessSSEObject(data: Record<string, unknown>): boolean {
    let modified = false;
    if (data.object === 'chat.completion.chunk' && !data.choices) {
        data.choices = [];
        modified = true;
    }
    if (data.type === 'response.created' && isPlainRecord(data.response) && isNonEmptyString(data.response.id)) {
        if (typeof data.response.created_at !== 'number' || !Number.isFinite(data.response.created_at)) {
            data.response.created_at = Math.floor(Date.now() / 1000);
            modified = true;
        }
        if (typeof data.response.model !== 'string') {
            data.response.model = '';
            modified = true;
        }
    }
    return modified;
}

const RESPONSES_CHUNK_EXPECTED_ITEM_TYPE: Record<string, string> = {
    'response.output_text.delta': 'message',
    'response.reasoning_summary_part.added': 'reasoning',
    'response.reasoning_summary_text.delta': 'reasoning',
    'response.reasoning_summary_part.done': 'reasoning',
    'response.function_call_arguments.delta': 'function_call',
    'response.function_call_arguments.done': 'function_call',
    'response.custom_tool_call_input.delta': 'custom_tool_call',
    'response.image_generation_call.partial_image': 'image_generation_call',
    'response.code_interpreter_call_code.delta': 'code_interpreter_call',
    'response.code_interpreter_call_code.done': 'code_interpreter_call',
    'response.apply_patch_call_operation_diff.delta': 'apply_patch_call',
    'response.apply_patch_call_operation_diff.done': 'apply_patch_call',
};

interface OpenResponsesItem {
    outputIndex: number | undefined;
    id: string;
    type: string;
    textDeltaParts: Set<number>;
    sawUnindexedDelta: boolean;
}

function createResponsesSSEFixer() {
    const openItems: OpenResponsesItem[] = [];
    const emittedTextItemIds = new Set<string>();

    const resolveOpenItem = (outputIndex: unknown, expectedType?: string): OpenResponsesItem | undefined => {
        const idx = asNonNegIndex(outputIndex);
        if (idx !== undefined) {
            for (let i = openItems.length - 1; i >= 0; i--) {
                if (openItems[i].outputIndex === idx && (!expectedType || openItems[i].type === expectedType)) return openItems[i];
            }
        }
        if (expectedType) {
            for (let i = openItems.length - 1; i >= 0; i--) {
                if (openItems[i].type === expectedType) return openItems[i];
            }
        }
        return undefined;
    };

    const findOpenItem = (itemId: unknown, outputIndex: unknown, expectedType?: string): OpenResponsesItem | undefined => {
        if (isNonEmptyString(itemId)) {
            for (let i = openItems.length - 1; i >= 0; i--) {
                if (openItems[i].id === itemId && (!expectedType || openItems[i].type === expectedType)) return openItems[i];
            }
            return undefined;
        }
        return resolveOpenItem(outputIndex, expectedType);
    };

    const removeOpenItem = (target: OpenResponsesItem): void => {
        const pos = openItems.lastIndexOf(target);
        if (pos >= 0) openItems.splice(pos, 1);
    };

    return (data: Record<string, unknown>): { modified: boolean; prepend: Array<Record<string, unknown>> } => {
        let modified = fixStatelessSSEObject(data);
        const prepend: Array<Record<string, unknown>> = [];
        const type = typeof data.type === 'string' ? data.type : '';
        if (!type) return { modified, prepend };

        if (type === 'response.created') {
            openItems.length = 0;
            emittedTextItemIds.clear();
            return { modified, prepend };
        }

        if (type === 'response.output_item.added') {
            if (isPlainRecord(data.item) && isNonEmptyString(data.item.id) && isNonEmptyString(data.item.type)) {
                const idx = asNonNegIndex(data.output_index);
                let prevParts: Set<number> | undefined;
                let prevSawUnindexed = false;
                for (let i = openItems.length - 1; i >= 0; i--) {
                    if (openItems[i].id === data.item.id && !prevParts) {
                        prevParts = openItems[i].textDeltaParts;
                        prevSawUnindexed = openItems[i].sawUnindexedDelta;
                    }
                    if ((idx !== undefined && openItems[i].outputIndex === idx) || openItems[i].id === data.item.id) {
                        openItems.splice(i, 1);
                    }
                }
                openItems.push({
                    outputIndex: idx,
                    id: data.item.id,
                    type: data.item.type,
                    textDeltaParts: prevParts ?? new Set(),
                    sawUnindexedDelta: prevSawUnindexed,
                });
            }
            return { modified, prepend };
        }

        const expectedItemType = RESPONSES_CHUNK_EXPECTED_ITEM_TYPE[type];
        if (expectedItemType) {
            const entry = findOpenItem(data.item_id, data.output_index, expectedItemType);
            if (entry) {
                if (!isNonEmptyString(data.item_id)) {
                    data.item_id = entry.id;
                    modified = true;
                }
                if (type.startsWith('response.reasoning_summary_')) {
                    if (asNonNegIndex(data.summary_index) === undefined) {
                        data.summary_index = 0;
                        modified = true;
                    }
                    if (entry.outputIndex !== undefined && data.output_index !== undefined && asNonNegIndex(data.output_index) !== entry.outputIndex) {
                        data.output_index = entry.outputIndex;
                        modified = true;
                    }
                } else if (entry.outputIndex !== undefined && asNonNegIndex(data.output_index) !== entry.outputIndex) {
                    data.output_index = entry.outputIndex;
                    modified = true;
                }
            }
            if (type === 'response.output_text.delta' && isNonEmptyString(data.delta)) {
                const rawCIdx = asNonNegIndex(data.content_index);
                if (entry) {
                    if (rawCIdx === undefined) {
                        entry.sawUnindexedDelta = true;
                        entry.textDeltaParts.add(0);
                    } else {
                        entry.textDeltaParts.add(rawCIdx);
                    }
                    emittedTextItemIds.add(entry.id);
                } else if (isNonEmptyString(data.item_id)) {
                    emittedTextItemIds.add(data.item_id);
                    // Copilot gives every event another id: the text still belongs to
                    // the open message, whose done events must not repeat it.
                    const open = resolveOpenItem(data.output_index, 'message');
                    if (open) {
                        open.textDeltaParts.add(rawCIdx ?? 0);
                        if (rawCIdx === undefined) open.sawUnindexedDelta = true;
                    }
                }
            }
            return { modified, prepend };
        }

        if (type === 'response.output_text.done') {
            const entry = findOpenItem(data.item_id, data.output_index, 'message');
            const cIdx = asNonNegIndex(data.content_index) ?? 0;
            if (entry) {
                if (!isNonEmptyString(data.item_id)) {
                    data.item_id = entry.id;
                    modified = true;
                }
                if (entry.outputIndex !== undefined && asNonNegIndex(data.output_index) !== entry.outputIndex) {
                    data.output_index = entry.outputIndex;
                    modified = true;
                }
                if (!entry.sawUnindexedDelta && !entry.textDeltaParts.has(cIdx) && isNonEmptyString(data.text)) {
                    entry.textDeltaParts.add(cIdx);
                    emittedTextItemIds.add(entry.id);
                    const outIdx = entry.outputIndex ?? asNonNegIndex(data.output_index);
                    prepend.push({
                        type: 'response.output_text.delta',
                        item_id: entry.id,
                        ...(outIdx !== undefined ? { output_index: outIdx } : {}),
                        content_index: cIdx,
                        delta: data.text,
                    });
                }
            }
            return { modified, prepend };
        }

        if (type === 'response.output_item.done') {
            const idx = asNonNegIndex(data.output_index);
            const item = isPlainRecord(data.item) ? data.item : undefined;
            const itemId = item && isNonEmptyString(item.id) ? item.id : undefined;
            const itemType = item && isNonEmptyString(item.type) ? item.type : undefined;
            const entry = findOpenItem(itemId, idx, itemType);
            if (entry) {
                if (item && !isNonEmptyString(item.id)) {
                    item.id = entry.id;
                    modified = true;
                }
                if (entry.outputIndex !== undefined && idx !== entry.outputIndex) {
                    data.output_index = entry.outputIndex;
                    modified = true;
                }
                if (entry.type === 'message' && !entry.sawUnindexedDelta && item && Array.isArray(item.content)) {
                    const outIdx = entry.outputIndex ?? idx;
                    for (let cIdx = 0; cIdx < item.content.length; cIdx++) {
                        const part = item.content[cIdx];
                        if (isPlainRecord(part) && part.type === 'output_text' && isNonEmptyString(part.text) && !entry.textDeltaParts.has(cIdx)) {
                            entry.textDeltaParts.add(cIdx);
                            emittedTextItemIds.add(entry.id);
                            prepend.push({
                                type: 'response.output_text.delta',
                                item_id: entry.id,
                                ...(outIdx !== undefined ? { output_index: outIdx } : {}),
                                content_index: cIdx,
                                delta: part.text,
                            });
                        }
                    }
                }
                removeOpenItem(entry);
            }
            return { modified, prepend };
        }

        if ((type === 'response.completed' || type === 'response.incomplete') && isPlainRecord(data.response) && Array.isArray(data.response.output)) {
            // Text went out under an id the final output does not have: ids are not
            // stable here (Copilot), and nothing says which item was shown.
            const finalIds = new Set(data.response.output.map(it => (isPlainRecord(it) ? it.id : undefined)));
            if ([...emittedTextItemIds].some(id => !finalIds.has(id))) return { modified, prepend };
            for (let outIdx = 0; outIdx < data.response.output.length; outIdx++) {
                const item = data.response.output[outIdx];
                if (!isPlainRecord(item) || item.type !== 'message' || !Array.isArray(item.content)) continue;
                const parts: Array<{ cIdx: number; text: string }> = [];
                for (let cIdx = 0; cIdx < item.content.length; cIdx++) {
                    const part = item.content[cIdx];
                    if (isPlainRecord(part) && part.type === 'output_text' && isNonEmptyString(part.text)) {
                        parts.push({ cIdx, text: part.text });
                    }
                }
                if (parts.length === 0) continue;
                const openEntry = findOpenItem(item.id, outIdx, 'message');
                const msgId = openEntry ? openEntry.id : isNonEmptyString(item.id) ? item.id : `msg_${outIdx}`;
                if (emittedTextItemIds.has(msgId)) {
                    if (openEntry) removeOpenItem(openEntry);
                    continue;
                }
                const synthIdx = openEntry?.outputIndex ?? outIdx;
                const phase = item.phase === 'commentary' || item.phase === 'final_answer' ? item.phase : undefined;
                if (!openEntry) {
                    prepend.push({
                        type: 'response.output_item.added',
                        output_index: synthIdx,
                        item: { type: 'message', id: msgId, ...(phase ? { phase } : {}) },
                    });
                }
                for (const { cIdx, text } of parts) {
                    prepend.push({
                        type: 'response.output_text.delta',
                        item_id: msgId,
                        output_index: synthIdx,
                        content_index: cIdx,
                        delta: text,
                    });
                }
                prepend.push({
                    type: 'response.output_item.done',
                    output_index: synthIdx,
                    item: { type: 'message', id: msgId, ...(phase ? { phase } : {}) },
                });
                if (openEntry) removeOpenItem(openEntry);
                emittedTextItemIds.add(msgId);
            }
        }

        return { modified, prepend };
    };
}

export function fixSSELine(line: string): string {
    const hasCR = line.endsWith('\r');
    const clean = hasCR ? line.slice(0, -1) : line;
    if (!clean.startsWith('data:')) return line;
    const dataStr = clean.slice(5).trim();
    if (!dataStr || dataStr === '[DONE]') return line;
    try {
        const data: unknown = JSON.parse(dataStr);
        if (isPlainRecord(data) && fixStatelessSSEObject(data)) {
            return `data: ${JSON.stringify(data)}${hasCR ? '\r' : ''}`;
        }
    } catch {
        // ignore JSON parse errors
    }
    return line;
}

/** A `data:` line whose payload is valid JSON but not an object/array (e.g. `data: null`). */
export function isNonObjectDataLine(line: string): boolean {
    if (!line.startsWith('data:')) return false;
    const dataStr = line.slice(5).trim();
    if (!dataStr || dataStr === '[DONE]') return false;
    try {
        const data: unknown = JSON.parse(dataStr);
        return data === null || typeof data !== 'object';
    } catch {
        return false;
    }
}

/** Event types that only say the connection is open, never that the model produced anything. */
const KEEPALIVE_SSE_TYPES = new Set(['ping', 'keepalive', 'keep-alive', 'heartbeat', 'response.created', 'response.in_progress']);
/** Explicit periodic transport keepalive event types. */
const TRANSPORT_KEEPALIVE_SSE_TYPES = new Set(['ping', 'keepalive', 'keep-alive', 'heartbeat']);
const KEEPALIVE_TYPE_RE = /"type"\s*:\s*"(?:ping|keepalive|keep-alive|heartbeat|response\.created|response\.in_progress)"/;

function readKeepaliveSSEEventType(line: string): { type: string; isData: boolean } | null {
    if (line.startsWith('event:')) {
        const type = line.slice(6).trim();
        return KEEPALIVE_SSE_TYPES.has(type) ? { type, isData: false } : null;
    }
    if (!line.startsWith('data:')) return null;
    const dataStr = line.slice(5).trim();
    // Cheap prefilter: every Responses delta has a "type", so parse only lines that name a keepalive one.
    if (!dataStr.startsWith('{') || !KEEPALIVE_TYPE_RE.test(dataStr)) return null;
    try {
        const data = JSON.parse(dataStr) as { type?: unknown };
        if (typeof data.type === 'string' && KEEPALIVE_SSE_TYPES.has(data.type)) {
            return { type: data.type, isData: true };
        }
        return null;
    } catch {
        return null;
    }
}

/**
 * An SSE line that carries no model output: a comment (`: keepalive`, the
 * OpenAI-compatible keepalive), or the `event:`/`data:` line of a ping
 * (Anthropic's `ping`, the Responses API's repeated `response.in_progress`).
 */
export function isKeepaliveSSELine(line: string): boolean {
    if (line.startsWith(':')) return true;
    return readKeepaliveSSEEventType(line) !== null;
}

export function createOpenAIStreamFixTransform(activityKey?: string): TransformStream<Uint8Array, Uint8Array> {
    let buffer = '';
    let pendingEventLine = '';
    let inProgressDataSeen = 0;
    const decoder = new TextDecoder();
    const encoder = new TextEncoder();
    const fixResponses = createResponsesSSEFixer();

    const classifySSELine = (line: string): 'data' | 'keepalive' | 'lifecycle' => {
        const trimmed = line.replace(/\r$/, '');
        if (trimmed.startsWith(':')) return 'keepalive';
        const ka = readKeepaliveSSEEventType(trimmed);
        if (!ka) return 'data';
        if (TRANSPORT_KEEPALIVE_SSE_TYPES.has(ka.type)) return 'keepalive';
        if (ka.type === 'response.in_progress') {
            if (ka.isData) {
                if (inProgressDataSeen > 0) {
                    inProgressDataSeen++;
                    return 'keepalive';
                }
                inProgressDataSeen++;
                return 'lifecycle';
            }
            if (inProgressDataSeen > 0) return 'keepalive';
        }
        return 'lifecycle';
    };

    const transformLine = (line: string, hasLF: boolean): string => {
        const hasCR = line.endsWith('\r');
        const clean = hasCR ? line.slice(0, -1) : line;
        const ending = `${hasCR ? '\r' : ''}${hasLF ? '\n' : ''}`;

        if (clean.startsWith('event:')) {
            const flushed = pendingEventLine;
            pendingEventLine = clean + ending;
            return flushed;
        }

        const evHeader = pendingEventLine;
        pendingEventLine = '';

        if (isNonObjectDataLine(clean)) {
            // Some relay gateways interleave `data: null` (or other bare JSON
            // values) into the stream. The SDK's chunk schema rejects them and
            // the whole reply fails, so drop the event: a comment line keeps
            // the SSE framing and the parser never dispatches an empty event.
            return `: dropped non-object data${ending}`;
        }

        if (!clean.startsWith('data:')) {
            return evHeader + clean + ending;
        }

        const dataStr = clean.slice(5).trim();
        if (!dataStr || dataStr === '[DONE]') {
            return evHeader + clean + ending;
        }

        try {
            const data: unknown = JSON.parse(dataStr);
            if (isPlainRecord(data)) {
                const { modified, prepend } = fixResponses(data);

                // Notify when function_call_arguments are done (tool call complete)
                if (data.type === 'response.function_call_arguments.done' && isNonEmptyString(data.item_id) && _onFunctionCallDone) {
                    try {
                        _onFunctionCallDone(data.item_id);
                    } catch {
                        // ignore
                    }
                }

                if (prepend.length > 0 || modified) {
                    const lineSep = hasCR ? '\r\n' : '\n';
                    const eventSep = hasCR ? '\r\n\r\n' : '\n\n';
                    let prefix = '';
                    for (const ev of prepend) {
                        if (evHeader && isNonEmptyString(ev.type)) {
                            prefix += `event: ${ev.type}${lineSep}`;
                        }
                        prefix += `data: ${JSON.stringify(ev)}${eventSep}`;
                    }
                    const current = modified ? `data: ${JSON.stringify(data)}${ending}` : clean + ending;
                    return prefix + evHeader + current;
                }
            }
        } catch {
            // Ignore JSON parse errors
        }

        return evHeader + clean + ending;
    };

    return new TransformStream({
        transform(chunk, controller) {
            buffer += decoder.decode(chunk, { stream: true });
            const lines = buffer.split('\n');
            buffer = lines.pop() || '';
            for (const line of lines) {
                // Emit every raw SSE line to debug listeners (before any transformation)
                if (line.length > 0) {
                    emitSSEDebug(line, 'api');
                    // Notify model output activity vs transport keepalive separately:
                    // keepalives never reset the main inactivity timer (0140dcd95),
                    // and normal data lines never arm the dead-socket keepalive tier.
                    if (activityKey && line.trim().length > 0) {
                        const kind = classifySSELine(line);
                        if (kind === 'data') notifySSEActivity(activityKey);
                        else if (kind === 'keepalive') notifySSEKeepalive(activityKey);
                    }
                }
                const out = transformLine(line, true);
                if (out) controller.enqueue(encoder.encode(out));
            }
        },
        flush(controller) {
            if (buffer) {
                const out = transformLine(buffer, false);
                if (out) controller.enqueue(encoder.encode(out));
            }
            if (pendingEventLine) {
                controller.enqueue(encoder.encode(pendingEventLine));
                pendingEventLine = '';
            }
        },
    });
}

/** Callback set for notifying when function call arguments are done (for flushing) */
type FunctionCallDoneCallback = (itemId: string) => void;
let _onFunctionCallDone: FunctionCallDoneCallback | null = null;

export function setOnFunctionCallDone(cb: FunctionCallDoneCallback | null) {
    _onFunctionCallDone = cb;
}

/**
 * Callbacks notified that raw SSE data is arriving — the signal that keeps a
 * turn's inactivity watchdog alive while readUIMessageStream is busy buffering
 * tool arguments and yielding nothing.
 *
 * A SET, not a single slot. It used to be one global callback, so a second
 * concurrent generation replaced the first one's keepalive, and when the second
 * finished it set the slot to null — leaving the first turn with no keepalive at
 * all. Two threads working at once is exactly when this matters, and exactly
 * when it broke.
 */
const _sseActivityListeners = new Map<string, Set<() => void>>();
const _sseKeepaliveListeners = new Map<string, Set<() => void>>();

/**
 * Keyed by generation. The feed used to be global: every listener heard every
 * request's bytes, so a turn whose provider stream had died was kept "alive"
 * for hours by unrelated traffic (title generation, memory, a plugin proxy's
 * other requests) and only the 4h watchdog ended it.
 */
function notifySSEActivity(key: string) {
    const listeners = _sseActivityListeners.get(key);
    if (!listeners) return;
    for (const cb of listeners) {
        try {
            cb();
        } catch {
            /* one listener must not stop the others */
        }
    }
}

function notifySSEKeepalive(key: string) {
    const listeners = _sseKeepaliveListeners.get(key);
    if (!listeners) return;
    for (const cb of listeners) {
        try {
            cb();
        } catch {
            /* one listener must not stop the others */
        }
    }
}

/**
 * Register a model-output activity listener for requests tagged with `key`
 * (the ALMA_ACTIVITY_KEY_HEADER value); returns the unsubscribe for that listener only.
 */
export function addSSEActivityListener(key: string, cb: () => void): () => void {
    let listeners = _sseActivityListeners.get(key);
    if (!listeners) {
        listeners = new Set();
        _sseActivityListeners.set(key, listeners);
    }
    listeners.add(cb);
    return () => {
        const current = _sseActivityListeners.get(key);
        if (!current) return;
        current.delete(cb);
        if (current.size === 0) _sseActivityListeners.delete(key);
    };
}

/**
 * Register a transport-keepalive listener for requests tagged with `key`
 * (explicit `: keepalive`, `ping`, `keepalive`, `heartbeat`, or repeated
 * `response.in_progress` lines). Never invoked on normal model output lines.
 */
export function addSSEKeepaliveListener(key: string, cb: () => void): () => void {
    let listeners = _sseKeepaliveListeners.get(key);
    if (!listeners) {
        listeners = new Set();
        _sseKeepaliveListeners.set(key, listeners);
    }
    listeners.add(cb);
    return () => {
        const current = _sseKeepaliveListeners.get(key);
        if (!current) return;
        current.delete(cb);
        if (current.size === 0) _sseKeepaliveListeners.delete(key);
    };
}

function readActivityKey(init: RequestInit | undefined): string | undefined {
    if (!init?.headers) return undefined;
    try {
        return new Headers(init.headers).get(ALMA_ACTIVITY_KEY_HEADER) ?? undefined;
    } catch {
        return undefined;
    }
}

export function wrapFetchWithOpenAIStreamFix(originalFetch: typeof fetch): typeof fetch {
    return async (input, init) => {
        const response = await originalFetch(input, init);
        if (!response.body) return response;

        const contentType = response.headers.get('content-type') || '';
        if (contentType.includes('text/event-stream')) {
            const transform = createOpenAIStreamFixTransform(readActivityKey(init));
            const newBody = response.body.pipeThrough(transform);
            return new Response(newBody, {
                status: response.status,
                statusText: response.statusText,
                headers: response.headers,
            });
        }
        return response;
    };
}
