/**
 * Model Capabilities System
 *
 * This module provides a system for tracking and determining model capabilities
 * across different providers. Capabilities are fetched from models.dev API
 * and cached in the database for persistence across app restarts.
 * Memory cache is used for fast access with 10 minute TTL, but database
 * provides instant access on cold start.
 */

import { readFileSync } from 'node:fs';
import { authTesting } from './auth-endpoint';
import { databaseService } from './database-sqlite';
import { networkFetch } from './network';
import { fetchJsonWithDeadline } from './fetch-json-deadline';
import { StoredModelCapabilities } from './database-schema';
import { getAihubmixModelMetadata, getCachedAihubmixModelMetadata } from './aihubmix-model-catalog';

/** Pricing information for a model (costs are per million tokens) */
export interface ModelPricing {
    /** Cost per million input tokens in USD */
    input?: number;
    /** Cost per million output tokens in USD */
    output?: number;
    /** Cost per million cached input tokens in USD */
    cacheRead?: number;
    /** Cost per million cache write tokens in USD */
    cacheWrite?: number;
}

export interface ModelCapabilities {
    /** Model supports vision/image input */
    vision?: boolean;
    /** Model can generate images as output */
    imageOutput?: boolean;
    /** Model turns text into vectors (/embeddings) and does not chat */
    embedding?: boolean;
    /** Model natively supports function/tool calling */
    functionCalling?: boolean;
    /** Model supports function calling via XML middleware (when native functionCalling is false) */
    functionCallingViaXml?: boolean;
    /** Model supports JSON mode / structured output */
    jsonMode?: boolean;
    /** Model supports streaming responses */
    streaming?: boolean;
    /** Model supports extended thinking / reasoning */
    reasoning?: boolean;
    /**
     * Thinking levels this model actually offers (e.g. gpt-5.6-* add max/ultra,
     * DeepSeek folds to low/high/max). Absent = the standard low…xhigh scale.
     */
    reasoningLevels?: string[];
    /** ACP: the values of the agent's thinking-depth config option; set = the agent takes Alma's level */
    acpEffortLevels?: string[];
    /** ACP: the agent offers a Fast switch for the model (codex-acp "fast-mode"); the chat's Fast goes to it */
    acpFastMode?: boolean;
    /** ACP: it offers Ultrafast above Fast; false: a session had none, whatever Codex's catalog says */
    acpUltrafast?: boolean;
    /** Service tiers offered beyond the default; 'priority' = Fast mode */
    serviceTiers?: string[];
    /** The tier used when a chat makes no choice (e.g. the plugin's own Fast setting). */
    defaultServiceTier?: string;
    /** Context window size in tokens */
    contextWindow?: number;
    /** Maximum output tokens */
    maxOutputTokens?: number;
    /** Pricing information (costs per million tokens in USD) */
    pricing?: ModelPricing;
}

export interface ModelInfo {
    id: string;
    name: string;
    capabilities: ModelCapabilities;
}

/**
 * API response types from models.dev
 */
interface ModelsDevApiModel {
    id: string;
    name: string;
    attachment?: boolean;
    reasoning?: boolean;
    tool_call?: boolean;
    structured_output?: boolean;
    temperature?: boolean;
    modalities?: {
        input?: string[];
        output?: string[];
    };
    limit?: {
        context?: number;
        output?: number;
    };
    cost?: {
        input?: number;
        output?: number;
        cache_read?: number;
        cache_write?: number;
    };
}

interface ModelsDevApiProvider {
    id: string;
    name: string;
    models: Record<string, ModelsDevApiModel>;
}

type ModelsDevApiResponse = Record<string, ModelsDevApiProvider>;

/**
 * Cache for model capabilities from API (in-memory for fast access)
 */
interface CapabilitiesCache {
    data: Record<string, ModelCapabilities>;
    /** Unparsed JSON payloads retained from SQLite when lazy loading is active. */
    raw?: Map<string, string>;
    /** Insertion-order keys recorded while `raw` is active (includes on-demand inserts). */
    rawKeys?: string[];
    /** Lazily built compact Aho-Corasick matcher for extractKnownModelId. */
    ac?: KnownModelAC | null;
    /** Lowercased modelId -> best matching key (capped at AC_MAX_MEMO). */
    acMemo?: Map<string, string | undefined>;
    fetchedAt: number;
}

const AC_MAX_MEMO = 4096;

interface KnownModelAC {
    keys: string[];
    rootAscii: Int32Array;
    edgeStart: Int32Array;
    edgeEnd: Int32Array;
    fail: Int32Array;
    bestIdx: Int32Array;
    bestLen: Int32Array;
    edgeCh: Uint16Array;
    edgeTo: Int32Array;
}

function isArrayIndexKey(k: string): boolean {
    if (k.length === 0 || k.length > 10) return false;
    if (k.length > 1 && k.charCodeAt(0) === 48) return false;
    for (let i = 0; i < k.length; i++) {
        const c = k.charCodeAt(i);
        if (c < 48 || c > 57) return false;
    }
    const n = Number(k);
    return n >= 0 && n <= 0xfffffffe;
}

/** Matches JS `Object.keys()` ordering: ascending canonical array indices first, then insertion order. */
function jsObjectKeyOrder(keys: string[]): string[] {
    let hasIdx = false;
    for (let i = 0; i < keys.length; i++) {
        if (isArrayIndexKey(keys[i])) {
            hasIdx = true;
            break;
        }
    }
    if (!hasIdx) return keys;
    const idxs: string[] = [];
    const rest: string[] = [];
    for (let i = 0; i < keys.length; i++) {
        const k = keys[i];
        if (isArrayIndexKey(k)) idxs.push(k);
        else rest.push(k);
    }
    idxs.sort((a, b) => Number(a) - Number(b));
    return idxs.concat(rest);
}

/**
 * Compact typed-array CSR Aho-Corasick automaton over lowercased UTF-16 code units.
 * Returns the exact same match as scanning `keys` with
 * `if (modelIdLower.includes(kl) && kl.length > bestLen)`:
 * longest UTF-16 `.length`, earliest index in `keys` on ties.
 */
export function buildKnownModelAC(keys: string[]): KnownModelAC | null {
    if (keys.length === 0) return null;
    const bCh: number[][] = [[]];
    const bTo: number[][] = [[]];
    const bBestIdx: number[] = [-1];
    const bBestLen: number[] = [0];
    let totalEdges = 0;

    for (let i = 0; i < keys.length; i++) {
        const kl = keys[i].toLowerCase();
        if (kl.length === 0) continue;
        let cur = 0;
        for (let p = 0; p < kl.length; p++) {
            const ch = kl.charCodeAt(p);
            const ecs = bCh[cur];
            let next = -1;
            for (let e = 0; e < ecs.length; e++) {
                if (ecs[e] === ch) {
                    next = bTo[cur][e];
                    break;
                }
            }
            if (next < 0) {
                next = bCh.length;
                bCh.push([]);
                bTo.push([]);
                bBestIdx.push(-1);
                bBestLen.push(0);
                ecs.push(ch);
                bTo[cur].push(next);
                totalEdges++;
            }
            cur = next;
        }
        if (bBestIdx[cur] < 0) {
            bBestIdx[cur] = i;
            bBestLen[cur] = kl.length;
        }
    }
    if (totalEdges === 0) return null;

    const nodeCount = bCh.length;
    const rootAscii = new Int32Array(128);
    rootAscii.fill(-1);
    const edgeStart = new Int32Array(nodeCount);
    const edgeEnd = new Int32Array(nodeCount);
    const fail = new Int32Array(nodeCount);
    const bestIdx = new Int32Array(nodeCount);
    const bestLen = new Int32Array(nodeCount);
    const edgeCh = new Uint16Array(totalEdges);
    const edgeTo = new Int32Array(totalEdges);

    let cursor = 0;
    for (let i = 0; i < nodeCount; i++) {
        const ecs = bCh[i];
        const eto = bTo[i];
        const len = ecs.length;
        edgeStart[i] = cursor;
        if (len === 1) {
            edgeCh[cursor] = ecs[0];
            edgeTo[cursor] = eto[0];
            if (i === 0 && ecs[0] < 128) rootAscii[ecs[0]] = eto[0];
            cursor++;
        } else if (len > 1) {
            // Insertion sort tiny per-node edge list in-place by UTF-16 code unit.
            for (let a = 1; a < len; a++) {
                const c = ecs[a];
                const t = eto[a];
                let b = a - 1;
                while (b >= 0 && ecs[b] > c) {
                    ecs[b + 1] = ecs[b];
                    eto[b + 1] = eto[b];
                    b--;
                }
                ecs[b + 1] = c;
                eto[b + 1] = t;
            }
            for (let e = 0; e < len; e++) {
                const c = ecs[e];
                const t = eto[e];
                edgeCh[cursor] = c;
                edgeTo[cursor] = t;
                if (i === 0 && c < 128) rootAscii[c] = t;
                cursor++;
            }
        }
        edgeEnd[i] = cursor;
        bestIdx[i] = bBestIdx[i];
        bestLen[i] = bBestLen[i];
    }

    const ac: KnownModelAC = { keys, rootAscii, edgeStart, edgeEnd, fail, bestIdx, bestLen, edgeCh, edgeTo };
    const queue = new Int32Array(nodeCount);
    let qHead = 0;
    let qTail = 0;
    for (let e = edgeStart[0]; e < edgeEnd[0]; e++) {
        const v = edgeTo[e];
        fail[v] = 0;
        queue[qTail++] = v;
    }
    while (qHead < qTail) {
        const u = queue[qHead++];
        const uFail = fail[u];
        for (let e = edgeStart[u]; e < edgeEnd[u]; e++) {
            const ch = edgeCh[e];
            const v = edgeTo[e];
            let f = uFail;
            let nxt = -1;
            while (f !== 0) {
                nxt = stepKnownModelAC(ac, f, ch);
                if (nxt >= 0) break;
                f = fail[f];
            }
            if (nxt < 0) nxt = stepKnownModelAC(ac, 0, ch);
            const fv = nxt >= 0 ? nxt : 0;
            fail[v] = fv;
            const fbIdx = bestIdx[fv];
            if (fbIdx >= 0) {
                const fbLen = bestLen[fv];
                const vbLen = bestLen[v];
                const vbIdx = bestIdx[v];
                if (fbLen > vbLen || (fbLen === vbLen && (vbIdx < 0 || fbIdx < vbIdx))) {
                    bestLen[v] = fbLen;
                    bestIdx[v] = fbIdx;
                }
            }
            queue[qTail++] = v;
        }
    }
    return ac;
}

function stepKnownModelAC(ac: KnownModelAC, state: number, ch: number): number {
    if (state === 0 && ch < 128) return ac.rootAscii[ch];
    let lo = ac.edgeStart[state];
    let hi = ac.edgeEnd[state];
    const edgeCh = ac.edgeCh;
    if (hi - lo <= 8) {
        for (let i = lo; i < hi; i++) {
            const c = edgeCh[i];
            if (c === ch) return ac.edgeTo[i];
            if (c > ch) return -1;
        }
        return -1;
    }
    while (lo < hi) {
        const mid = (lo + hi) >>> 1;
        const c = edgeCh[mid];
        if (c === ch) return ac.edgeTo[mid];
        if (c < ch) lo = mid + 1;
        else hi = mid;
    }
    return -1;
}

export function matchKnownModelAC(ac: KnownModelAC | null, lower: string): string | undefined {
    if (!ac || lower.length === 0) return undefined;
    let state = 0;
    let bLen = 0;
    let bIdx = -1;
    const { rootAscii, fail, bestIdx, bestLen } = ac;
    for (let i = 0; i < lower.length; i++) {
        const ch = lower.charCodeAt(i);
        let nxt = -1;
        while (state !== 0) {
            nxt = stepKnownModelAC(ac, state, ch);
            if (nxt >= 0) break;
            state = fail[state];
        }
        if (nxt < 0) nxt = ch < 128 ? rootAscii[ch] : stepKnownModelAC(ac, 0, ch);
        state = nxt >= 0 ? nxt : 0;
        const si = bestIdx[state];
        if (si >= 0) {
            const sl = bestLen[state];
            if (sl > bLen || (sl === bLen && (bIdx < 0 || si < bIdx))) {
                bLen = sl;
                bIdx = si;
            }
        }
    }
    return bIdx >= 0 ? ac.keys[bIdx] : undefined;
}

function readCacheEntry(cache: CapabilitiesCache | null, key: string): ModelCapabilities | undefined {
    if (!cache) return undefined;
    if (Object.prototype.hasOwnProperty.call(cache.data, key)) {
        return cache.data[key];
    }
    const raw = cache.raw?.get(key);
    if (raw === undefined) return undefined;
    cache.raw!.delete(key);
    try {
        const parsed = JSON.parse(raw) as ModelCapabilities;
        cache.data[key] = parsed;
        return parsed;
    } catch {
        return undefined;
    }
}

function insertCacheEntry(cache: CapabilitiesCache | null, key: string, value: ModelCapabilities): void {
    if (!cache) return;
    const known = Object.prototype.hasOwnProperty.call(cache.data, key) || (cache.raw?.has(key) ?? false);
    cache.raw?.delete(key);
    cache.data[key] = value;
    if (!known) {
        if (cache.rawKeys) cache.rawKeys.push(key);
        cache.ac = undefined;
        cache.acMemo = undefined;
    }
}

const CACHE_TTL_MS = 10 * 60 * 1000; // 10 minutes for memory cache refresh
const MODELS_DEV_API_URL = 'https://models.dev/api.json';
// ONE deadline for the whole refresh: headers + ~6 MB body + parse. A timer
// that only covers the headers (what networkFetch's own timeout does) let a
// body that stalled after the headers — e.g. a TUN proxy coming up right
// after login — keep the refresh pending forever.
const REFRESH_TIMEOUT_MS = 30_000;
// With no cache at all (fresh install, empty DB) callers wait for the first
// refresh, but never longer than this; past it they get the heuristics and the
// refresh keeps going in the background.
const NO_CACHE_WAIT_MS = 10_000;

// Backoff after a failed models.dev fetch. Without this, a failure leaves
// `capabilitiesCache` null, so `ensureCacheLoaded()` takes its "no cache at all,
// must wait for fetch" branch on EVERY subsequent call and blocks on another
// doomed request. On an air-gapped or allowlisted host that is not theoretical:
// one 30-task benchmark run logged 1,424 identical
// "Failed to fetch capabilities from API" failures, each one an awaited network
// round trip on the turn's critical path. Capabilities are also consulted per
// turn to decide whether images may be sent, so the stall is paid where the user
// feels it. Retry on a schedule instead, and let callers fall back to the
// heuristics immediately in between.
const FETCH_RETRY_BACKOFF_MS = 5 * 60 * 1000; // 5 minutes between failed attempts

let capabilitiesCache: CapabilitiesCache | null = null;
let fetchPromise: Promise<void> | null = null;
let dbCacheLoaded = false;
let lastFetchFailureAt = 0;

/**
 * Transform API model data to our ModelCapabilities format
 */
function transformApiModelToCapabilities(apiModel: ModelsDevApiModel): ModelCapabilities {
    const inputModalities = apiModel.modalities?.input ?? [];
    const outputModalities = apiModel.modalities?.output ?? [];

    // Build pricing object only if cost data exists
    let pricing: ModelPricing | undefined;
    if (apiModel.cost) {
        pricing = {};
        if (apiModel.cost.input !== undefined) pricing.input = apiModel.cost.input;
        if (apiModel.cost.output !== undefined) pricing.output = apiModel.cost.output;
        if (apiModel.cost.cache_read !== undefined) pricing.cacheRead = apiModel.cost.cache_read;
        if (apiModel.cost.cache_write !== undefined) pricing.cacheWrite = apiModel.cost.cache_write;
        // Only include pricing if it has at least one value
        if (Object.keys(pricing).length === 0) pricing = undefined;
    }

    return {
        vision: inputModalities.includes('image') || inputModalities.includes('video') || apiModel.attachment === true,
        imageOutput: outputModalities.includes('image'),
        functionCalling: apiModel.tool_call === true,
        jsonMode: apiModel.structured_output === true,
        streaming: true, // Most modern models support streaming
        reasoning: apiModel.reasoning === true,
        contextWindow: apiModel.limit?.context,
        maxOutputTokens: apiModel.limit?.output,
        pricing,
    };
}

/**
 * Load capabilities from database into memory cache
 */
function loadCapabilitiesFromDatabase(): void {
    if (dbCacheLoaded) return;

    try {
        const eager = process.env.ALMA_EAGER_MODELCAPS_PARSE === '1';
        const rawFn = !eager
            ? (databaseService as { getAllModelCapabilitiesCacheRaw?: () => Array<{ id: string; capabilities: string; fetchedAt: string }> })
                  .getAllModelCapabilitiesCacheRaw
            : undefined;
        const now = Date.now();
        let newestFetchedAt = 0;
        let lastFetchedStr = '';
        let lastFetchedMs = NaN;
        const noteFetchedAt = (s: string) => {
            if (s !== lastFetchedStr) {
                lastFetchedStr = s;
                lastFetchedMs = new Date(s).getTime();
            }
            if (Number.isFinite(lastFetchedMs) && lastFetchedMs > newestFetchedAt) {
                newestFetchedAt = lastFetchedMs;
            }
        };

        if (typeof rawFn === 'function') {
            const rows = rawFn.call(databaseService);
            if (rows.length > 0) {
                const raw = new Map<string, string>();
                const rawKeys: string[] = [];
                for (let i = 0; i < rows.length; i++) {
                    const entry = rows[i];
                    if (!raw.has(entry.id)) rawKeys.push(entry.id);
                    raw.set(entry.id, entry.capabilities);
                    noteFetchedAt(entry.fetchedAt);
                }
                capabilitiesCache = {
                    data: {},
                    raw,
                    rawKeys,
                    fetchedAt: Math.min(newestFetchedAt, now),
                };
                console.log(`[ModelCapabilities] Loaded ${rows.length} model capabilities from database cache`);
            }
        } else {
            const dbEntries = databaseService.getAllModelCapabilitiesCache();
            if (dbEntries.length > 0) {
                const data: Record<string, ModelCapabilities> = {};
                // The cache's age is the time of the LAST refresh, i.e. the newest
                // row. Every refresh rewrites all current rows with one timestamp, but
                // rows for models models.dev has since dropped are never deleted and
                // keep their old timestamp — taking the oldest row made the cache
                // look stale forever after any restart. Clamp future timestamps
                // (clock changes) to now so a bad row cannot pin the cache "fresh".
                for (const entry of dbEntries) {
                    data[entry.id] = entry.capabilities as ModelCapabilities;
                    noteFetchedAt(entry.fetchedAt);
                }

                capabilitiesCache = {
                    data,
                    fetchedAt: Math.min(newestFetchedAt, now),
                };

                console.log(`[ModelCapabilities] Loaded ${dbEntries.length} model capabilities from database cache`);
            }
        }
        dbCacheLoaded = true;
    } catch (error) {
        console.error('[ModelCapabilities] Failed to load capabilities from database:', error);
        dbCacheLoaded = true; // Mark as loaded to prevent repeated attempts
    }
}

/**
 * models.dev providers that publish a model's own capabilities rather than
 * whatever subset a gateway happens to expose.
 */
const FIRST_PARTY_MODELS_DEV_PROVIDERS = new Set([
    'openai',
    'anthropic',
    'google',
    'deepseek',
    'xai',
    'mistral',
    'moonshotai',
    'zai',
    'alibaba',
    'minimax',
    'meta',
    'cohere',
    'perplexity',
]);

/**
 * Decide what the bare (unprefixed) model id maps to when several models.dev
 * providers list the same model. Whichever provider came LAST in the feed
 * used to win, so `gemini-3-pro-preview` carried `reasoning: false` copied
 * from a third-party gateway and a Google-typed provider never asked Gemini
 * for its thoughts — while the same model behind an OpenAI-compatible
 * endpoint showed them, because that path never consults the flag.
 *
 * The vendor's own listing wins outright; otherwise the entries are unioned,
 * since a model that any provider can drive with tools or reasoning has that
 * ability in itself.
 */
export function mergeUnprefixedCapabilities(
    existing: ModelCapabilities | undefined,
    existingProviderId: string | undefined,
    incoming: ModelCapabilities,
    incomingProviderId: string
): ModelCapabilities {
    if (!existing) return incoming;
    const existingFirstParty = existingProviderId !== undefined && FIRST_PARTY_MODELS_DEV_PROVIDERS.has(existingProviderId);
    if (existingFirstParty) return existing;
    if (FIRST_PARTY_MODELS_DEV_PROVIDERS.has(incomingProviderId)) return incoming;
    const max = (a?: number, b?: number) => (a === undefined ? b : b === undefined ? a : Math.max(a, b));
    return {
        ...existing,
        vision: existing.vision || incoming.vision,
        imageOutput: existing.imageOutput || incoming.imageOutput,
        functionCalling: existing.functionCalling || incoming.functionCalling,
        jsonMode: existing.jsonMode || incoming.jsonMode,
        streaming: existing.streaming || incoming.streaming,
        reasoning: existing.reasoning || incoming.reasoning,
        contextWindow: max(existing.contextWindow, incoming.contextWindow),
        maxOutputTokens: max(existing.maxOutputTokens, incoming.maxOutputTokens),
        pricing: existing.pricing ?? incoming.pricing,
    };
}

/**
 * Fetch capabilities from models.dev API and update cache
 */
async function fetchCapabilitiesFromApi(): Promise<void> {
    try {
        // networkFetch so proxy settings (and the custom user agent) apply here too.
        // Under the contract suite (ALMA_TEST_AUTH_BASE) the catalog is its
        // fixture (ALMA_TEST_MODELS_DEV), or empty: no test reaches models.dev.
        const apiData = authTesting()
            ? (JSON.parse(process.env.ALMA_TEST_MODELS_DEV ? readFileSync(process.env.ALMA_TEST_MODELS_DEV, 'utf8') : '{}') as ModelsDevApiResponse)
            : await fetchJsonWithDeadline<ModelsDevApiResponse>(networkFetch, MODELS_DEV_API_URL, {}, REFRESH_TIMEOUT_MS, 'models.dev');
        const capabilities: Record<string, ModelCapabilities> = {};
        const dbEntries: Array<{ modelId: string; capabilities: StoredModelCapabilities }> = [];
        // Which provider currently backs each unprefixed entry — see mergeUnprefixed.
        const unprefixedSource: Record<string, string> = {};

        // Process each provider and its models
        for (const provider of Object.values(apiData)) {
            if (!provider.models) continue;

            for (const model of Object.values(provider.models)) {
                const caps = transformApiModelToCapabilities(model);

                // Store with provider prefix for disambiguation
                const prefixedId = `${provider.id}:${model.id}`;
                capabilities[prefixedId] = caps;
                dbEntries.push({ modelId: prefixedId, capabilities: caps });

                // The bare model id is shared by every provider that resells the
                // model, so it has to be merged rather than overwritten.
                capabilities[model.id] = mergeUnprefixedCapabilities(capabilities[model.id], unprefixedSource[model.id], caps, provider.id);
                if (capabilities[model.id] === caps) unprefixedSource[model.id] = provider.id;
            }
        }
        for (const [modelId, caps] of Object.entries(capabilities)) {
            if (!modelId.includes(':')) dbEntries.push({ modelId, capabilities: caps });
        }

        const now = Date.now();
        const fetchedAtIso = new Date(now).toISOString();

        capabilitiesCache = {
            data: capabilities,
            fetchedAt: now,
        };

        // Persist to database
        try {
            // Several thousand upserts as one transaction held the main thread
            // ~250 ms right after launch; write in slices with a macrotask
            // between them (each row is an independent cache upsert).
            const SLICE = 300;
            for (let i = 0; i < dbEntries.length; i += SLICE) {
                databaseService.bulkSetModelCapabilitiesCache(dbEntries.slice(i, i + SLICE), fetchedAtIso);
                if (i + SLICE < dbEntries.length) await new Promise(resolve => setImmediate(resolve));
            }
            console.log(`[ModelCapabilities] Persisted ${dbEntries.length} model capabilities to database`);
        } catch (dbError) {
            console.error('[ModelCapabilities] Failed to persist capabilities to database:', dbError);
        }

        lastFetchFailureAt = 0;
        console.log(`[ModelCapabilities] Cached ${Object.keys(capabilities).length} model capabilities from API`);
    } catch (error) {
        // Record the failure so ensureCacheLoaded() stops awaiting a fetch that is
        // currently guaranteed to fail. Keep any existing cache.
        const firstFailure = lastFetchFailureAt === 0;
        lastFetchFailureAt = Date.now();
        if (firstFailure) {
            console.error('[ModelCapabilities] Failed to fetch capabilities from API:', error);
            console.warn(`[ModelCapabilities] Falling back to heuristics; will not retry for ${FETCH_RETRY_BACKOFF_MS / 1000}s.`);
        } else {
            console.warn('[ModelCapabilities] models.dev still unreachable; still using heuristics.');
        }
    }
}

/**
 * Start a models.dev refresh unless one is already running. The inflight
 * promise is ALWAYS cleared when the refresh settles, and the refresh itself
 * always settles (fetchCapabilitiesFromApi never rejects and its network part
 * is bounded by REFRESH_TIMEOUT_MS), so a stuck refresh can never pin it.
 */
function startRefresh(): Promise<void> {
    if (!fetchPromise) {
        const refresh = fetchCapabilitiesFromApi().finally(() => {
            if (fetchPromise === refresh) fetchPromise = null;
        });
        fetchPromise = refresh;
    }
    return fetchPromise;
}

/**
 * Ensure capabilities cache is loaded and fresh.
 *
 * This sits on the chat path (resolveModelCapabilities → contextWindow for
 * AutoCompact), so it must not make a turn wait on the network when there is
 * anything to serve: with a cache (DB or memory) a stale entry is served and
 * the refresh runs purely in the background — no caller awaits it, not even
 * one that arrives while it is inflight.
 */
async function ensureCacheLoaded(): Promise<void> {
    // First, try to load from database if not loaded yet
    if (!dbCacheLoaded) {
        loadCapabilitiesFromDatabase();
    }

    const now = Date.now();

    // Check if cache is fresh
    if (capabilitiesCache && now - capabilitiesCache.fetchedAt < CACHE_TTL_MS) {
        return;
    }

    // A recent fetch failed: do not pay for another one yet. Callers get whatever
    // cache exists (possibly none, which means heuristics) and move on.
    const inBackoff = lastFetchFailureAt !== 0 && now - lastFetchFailureAt < FETCH_RETRY_BACKOFF_MS;

    if (capabilitiesCache) {
        // Stale cache: serve it, refresh in the background.
        if (!inBackoff) void startRefresh();
        return;
    }

    if (!fetchPromise && inBackoff) return;

    // No cache at all: wait for the (bounded) first refresh, but only up to
    // NO_CACHE_WAIT_MS — past that the heuristics answer and the refresh keeps
    // going in the background.
    let waitTimer: ReturnType<typeof setTimeout> | undefined;
    try {
        await Promise.race([startRefresh(), new Promise<void>(resolve => (waitTimer = setTimeout(resolve, NO_CACHE_WAIT_MS)))]);
    } finally {
        if (waitTimer) clearTimeout(waitTimer);
    }
}

/**
 * Initialize capabilities cache (call this at app startup)
 */
export async function initializeCapabilitiesCache(): Promise<void> {
    await ensureCacheLoaded();
}

/**
 * Check if capabilities cache is loaded (sync check to avoid unnecessary async calls)
 */
export function isCapabilitiesCacheReady(): boolean {
    return dbCacheLoaded && capabilitiesCache !== null;
}

/**
 * Get capabilities from cache (memory first, then database)
 */
function getCachedCapabilities(modelId: string, providerType?: string): ModelCapabilities | undefined {
    // Try memory cache first (fast path). The provider's own listing is more
    // specific than the shared bare id, so it is consulted first.
    if (capabilitiesCache) {
        if (providerType) {
            const prefixed = readCacheEntry(capabilitiesCache, `${providerType}:${modelId}`);
            if (prefixed) return prefixed;
        }
        const bare = readCacheEntry(capabilitiesCache, modelId);
        if (bare) return bare;
    }

    // Fall back to database lookup for individual model (handles cases where
    // model wasn't in the bulk load, e.g., newly added models)
    try {
        // Provider-prefixed entry first, as above
        if (providerType) {
            const prefixedId = `${providerType}:${modelId}`;
            const dbEntryPrefixed = databaseService.getModelCapabilitiesFromCache(prefixedId);
            if (dbEntryPrefixed) {
                insertCacheEntry(capabilitiesCache, prefixedId, dbEntryPrefixed.capabilities as ModelCapabilities);
                return dbEntryPrefixed.capabilities as ModelCapabilities;
            }
        }

        const dbEntry = databaseService.getModelCapabilitiesFromCache(modelId);
        if (dbEntry) {
            // Add to memory cache for future lookups
            insertCacheEntry(capabilitiesCache, modelId, dbEntry.capabilities as ModelCapabilities);
            return dbEntry.capabilities as ModelCapabilities;
        }
    } catch (error) {
        // Database not available, ignore
    }

    return undefined;
}

/**
 * Try to extract a known model ID from a custom/proxy model name by substring matching.
 * Dynamically uses all model IDs from the capabilities cache.
 * For example: "gemini-claude-opus-4-5-thinking" -> "claude-opus-4-5"
 *
 * @param modelId The custom model name to search in
 * @returns The longest matching known model ID, or undefined if no match
 */
function extractKnownModelId(modelId: string): string | undefined {
    const cache = capabilitiesCache;
    if (!cache) {
        return undefined;
    }

    const modelIdLower = modelId.toLowerCase();
    if (!modelIdLower) return undefined;
    if (cache.acMemo?.has(modelIdLower)) {
        return cache.acMemo.get(modelIdLower);
    }
    if (cache.ac === undefined) {
        const keys = cache.rawKeys ? jsObjectKeyOrder(cache.rawKeys) : Object.keys(cache.data);
        cache.ac = buildKnownModelAC(keys);
    }
    const bestMatch = matchKnownModelAC(cache.ac, modelIdLower);
    if (!cache.acMemo) {
        cache.acMemo = new Map();
    } else if (cache.acMemo.size >= AC_MAX_MEMO) {
        cache.acMemo.clear();
    }
    cache.acMemo.set(modelIdLower, bestMatch);
    return bestMatch;
}

/** Default capabilities for unknown models */
const DEFAULT_CAPABILITIES: ModelCapabilities = {
    streaming: true,
};

/**
 * Last-resort vision detection by model name, used only when nothing
 * authoritative answered: no hardcoded entry, no models.dev cache, no DB cache.
 *
 * This matters because `vision` is now a gate, not a hint — a tool that can
 * return an image refuses to inline one unless capabilities say the model can
 * see it (see `modelCanSeeImages` in tools/toolHooks.ts). Without a name-based
 * fallback, ANY host that cannot reach models.dev — offline, air-gapped, behind
 * an egress allowlist — silently loses image reading on GPT-4o, Claude and
 * Gemini alike, because DEFAULT_CAPABILITIES leaves `vision` undefined and the
 * gate reads undefined as "cannot see".
 *
 * Match only families that are vision-capable across the board and leave the
 * rest undefined. DeepSeek's flash models see images, its pro ones don't
 * (models.dev; Discord: cheer, alma-releases#68) — a host in China often
 * cannot reach models.dev, so the name has to say it. Undefined keeps tool-result images (Read / screenshots) off,
 * but the user's own attached images still go to the model (visionImagePolicy.ts);
 * only an explicit `vision: false` withholds those. A user whose model is
 * missing here can turn it on with a per-model capability override.
 */
const VISION_MODEL_NAME_PATTERN =
    /(?:gpt-4o|gpt-4\.1|gpt-4\.5|gpt-4-turbo|gpt-4-vision|gpt-5|(?:^|\/)o3(?:-pro)?(?:-\d{4}-\d{2}-\d{2})?$|(?:^|\/)o4-mini|claude-3|claude-4|claude-opus|claude-sonnet|claude-haiku|gemini-|grok-4|llama-?4|vision|pixtral|qwen[\w.-]*-?vl|qwen3\.5|qwen[\w.-]*omni|(?:^|[-_\/])omni(?:[-_.]|$)|glm-\d+(?:\.\d+)?v|kimi-k2\.5|doubao[\w.-]*seed|minimax-vl|(?:^|\/)step-(?:[\d.]+[a-z]?v|r1-v|3(?:$|[-.]))|(?:^|[-_\/])vl(?:[-_.]|$)|internvl|llava|minicpm-v|mistral-(?:small|medium)-3|deepseek-(?:v[\d.]+-)?flash)/i;

function inferVisionFromModelId(modelId: string): boolean | undefined {
    return VISION_MODEL_NAME_PATTERN.test(modelId) ? true : undefined;
}

/**
 * Fill in `vision` from the model name when no authoritative source supplied it.
 * Never overrides a source that did answer -- an explicit `false` stays false.
 */
function withInferredVision(modelId: string, capabilities: ModelCapabilities): ModelCapabilities {
    if (capabilities.vision !== undefined) return capabilities;
    const inferred = inferVisionFromModelId(modelId);
    return inferred === undefined ? capabilities : { ...capabilities, vision: inferred };
}

/**
 * Last-resort native function-calling detection by model name when no
 * authoritative source answered (no hardcoded entry, no models.dev cache, no
 * DB cache). Without this, hosts that cannot reach models.dev (e.g. in China,
 * offline, or custom gateways / Ollama tags) silently drop native `tools` and
 * route DeepSeek, Qwen, GPT, Claude, Gemini, etc. through Hermes XML prompt
 * middleware, degrading long-horizon tool calling (X: @Paidaixinbao).
 *
 * Excludes non-tool modalities (embedding, rerank, TTS/ASR/audio, OCR, guard,
 * image/video generation, base/math/translation, distilled R1) and legacy
 * bare `deepseek-r1`.
 */
const NON_FUNCTION_CALLING_MODEL_NAME_PATTERN =
    /(?:^|[-_/:])(?:embed|embedding|rerank|reranker|tts|asr|whisper|audio|realtime|transcribe|moderation|guard|ocr|imagen|image|dall[-.]?e|diffusion|sdxl|flux|veo|wan|seedream|seedance|cogview|base|math|voice|mt|distill|captioner)(?:$|[-_/:.])|(?:^|[-_/:])o1-(?:preview|mini)(?:$|[-_/:.])|^chatgpt-4o-latest$/i;

const FUNCTION_CALLING_MODEL_NAME_PATTERN =
    /(?:gpt-4o|gpt-4\.1|gpt-4\.5|gpt-4-turbo|gpt-5|(?:^|[/:])o[34](?:$|[-_.:/])|claude-3|claude-4|claude-opus|claude-sonnet|claude-haiku|gemini-|grok-[234]|deepseek[-_](?:chat|reasoner|flash|v?[34](?:[._-]\d+)?|r1-0528)|qwen(?:-?2\.5|-?[34](?:\.\d+)?|-(?:plus|max|turbo|flash|coder|long|vl-max|vl-plus))|qwq(?:-32b|-plus|$)|glm-[45]|kimi-k2|moonshot-v1|minimax-m[12]|doubao-(?:seed|1\.5)|mistral-(?:small|medium|large)|devstral|codestral|llama-?3\.[1-9]|llama-?4)/i;

function inferFunctionCallingFromModelId(modelId: string): boolean | undefined {
    if (NON_FUNCTION_CALLING_MODEL_NAME_PATTERN.test(modelId)) return undefined;
    return FUNCTION_CALLING_MODEL_NAME_PATTERN.test(modelId) ? true : undefined;
}

/**
 * Fill in `functionCalling` from the model name when no authoritative source
 * supplied it. Never overrides an explicit `false`, nor an image-output model.
 */
function withInferredFunctionCalling(modelId: string, capabilities: ModelCapabilities): ModelCapabilities {
    if (capabilities.functionCalling !== undefined || capabilities.imageOutput === true) return capabilities;
    const inferred = inferFunctionCallingFromModelId(modelId);
    return inferred === undefined ? capabilities : { ...capabilities, functionCalling: inferred };
}

/** Hardcoded capability overrides for specific models (pattern -> partial capabilities) */
const HARDCODED_CAPABILITY_OVERRIDES: Array<{ pattern: RegExp; overrides: Partial<ModelCapabilities> }> = [
    {
        // chatgpt-4o-latest does not actually support function calling despite API reporting it does
        pattern: /^chatgpt-4o-latest$/i,
        overrides: {
            functionCalling: false,
        },
    },
    {
        // Image-generation models are routinely mis-fetched (they aren't in chat-model metadata, so
        // a provider /models fetch stores them WITHOUT imageOutput — e.g. gpt-image-2). Force it on
        // authoritatively so image features (the aspect control, image routing) recognize them.
        pattern:
            /(?:^(?:chatgpt-image|gpt-image))|mai-image|seedream|nano-banana|gemini-[\w.-]*image|grok.*imag(?:e|ine)|(?<![a-z])imagen(?![a-z])|dall[-.\s]?e|stable[-\s]?diffusion|\bsdxl\b|\bflux\b/i,
        overrides: {
            imageOutput: true,
        },
    },
];

const ACP_EFFORT_SUFFIX = /\/(?:none|minimal|low|medium|high|xhigh|max|ultra|persistent)$/i;
const CLAUDE_FAMILY_IN_DESCRIPTION = /^(opus|sonnet|haiku|fable)\s+(\d+(?:\.\d+)?)\b/i;

function isAcpProviderType(providerType: string | undefined): boolean {
    return providerType?.trim().toLowerCase() === 'acp';
}

/**
 * The catalog id of the model behind an ACP agent's model entry. Agents list
 * models under their own ids: Codex bakes the effort in (`gpt-5.2/high`),
 * Claude Code tags long context (`opus[1m]`) or only names the family and puts
 * the version in the description (`default` · "Opus 4.8 with 1M context") or,
 * from Claude Code 2.1.3xx, in the name (`haiku` · "Haiku 5.5", with the
 * description only "Fastest for quick answers"; Discord: Kotori0629).
 */
export function acpCatalogModelId(modelId: string, description?: string, name?: string): string {
    const id = modelId
        .trim()
        .replace(/\[1m\]$/i, '')
        .replace(ACP_EFFORT_SUFFIX, '');
    if (/^claude-/i.test(id)) return id;
    const family = description?.trim().match(CLAUDE_FAMILY_IN_DESCRIPTION) ?? name?.trim().match(CLAUDE_FAMILY_IN_DESCRIPTION);
    if (family) return `claude-${family[1].toLowerCase()}-${family[2].replace('.', '-')}`;
    return id;
}

/**
 * What the catalog knows about the model behind an ACP entry. The agent reports
 * nothing about vision, thinking or context, so without this every ACP model
 * looked text-only with no context size. Only facts about the model are taken:
 * the agent decides billing (no pricing) and how it is called (no imageOutput,
 * which would send the chat down the image-generation path).
 */
export function acpCatalogCapabilities(modelId: string, description?: string, name?: string): ModelCapabilities {
    // A malformed stored row must not take down every caller (GET /api/providers maps all models at once).
    if (typeof modelId !== 'string') return {};
    const catalog = readCacheEntry(
        capabilitiesCache,
        acpCatalogModelId(modelId, typeof description === 'string' ? description : undefined, typeof name === 'string' ? name : undefined)
    );
    if (!catalog) return {};
    const facts: ModelCapabilities = {};
    if (catalog.vision !== undefined) facts.vision = catalog.vision;
    if (catalog.reasoning !== undefined) facts.reasoning = catalog.reasoning;
    if (catalog.contextWindow) facts.contextWindow = catalog.contextWindow;
    if (catalog.maxOutputTokens) facts.maxOutputTokens = catalog.maxOutputTokens;
    return facts;
}

// Stored ACP capabilities predate the catalog lookup ({ streaming, functionCalling }
// only), so the catalog fills what they lack and never overrides what they carry.
function withAcpCatalogCapabilities(modelId: string, capabilities: ModelCapabilities): ModelCapabilities {
    return { ...acpCatalogCapabilities(modelId), ...capabilities };
}

async function applyProviderCatalogCapabilities(
    providerType: string | undefined,
    modelId: string,
    capabilities: ModelCapabilities
): Promise<ModelCapabilities> {
    if (isAcpProviderType(providerType)) {
        await ensureCacheLoaded();
        return withAcpCatalogCapabilities(modelId, capabilities);
    }
    if (providerType?.trim().toLowerCase() !== 'aihubmix') return capabilities;
    const metadata = await getAihubmixModelMetadata(modelId);
    return metadata ? { ...capabilities, ...metadata.capabilities } : capabilities;
}

function applyCachedProviderCatalogCapabilities(providerType: string | undefined, modelId: string, capabilities: ModelCapabilities): ModelCapabilities {
    if (isAcpProviderType(providerType)) return withAcpCatalogCapabilities(modelId, capabilities);
    if (providerType?.trim().toLowerCase() !== 'aihubmix') return capabilities;
    const metadata = getCachedAihubmixModelMetadata(modelId);
    return metadata ? { ...capabilities, ...metadata.capabilities } : capabilities;
}

/** Hardcoded capabilities for specific models (pattern -> capabilities) */
const HARDCODED_CAPABILITIES: Array<{ pattern: RegExp; capabilities: ModelCapabilities }> = [
    {
        pattern: /nano-banana/i,
        capabilities: {
            reasoning: true,
            imageOutput: true,
            streaming: true,
            functionCalling: false,
        },
    },
    {
        // Gemini image generation models (e.g., gemini-3-pro-image-preview, gemini-2.5-flash-image)
        // These models support image output and require thought signatures injection
        pattern: /gemini-.*image/i,
        capabilities: {
            vision: true,
            imageOutput: true,
            reasoning: true,
            streaming: true,
            functionCalling: false, // Image generation models typically don't support function calling
        },
    },
    {
        // xAI image generation models (e.g., grok-imagine-image, grok-2-image)
        // These are dedicated image generation models that use /v1/images/generations endpoint
        pattern: /grok.*imag(e|ine)/i,
        capabilities: {
            imageOutput: true,
            streaming: false,
            functionCalling: false,
        },
    },
    {
        // OpenAI image generation models (gpt-image-1, gpt-image-1-mini, gpt-image-1.5,
        // gpt-image-2, gpt-image-2-2026-04-21, chatgpt-image-latest, ...).
        // OpenAI's /v1/models lists these alongside chat models, but they are only valid
        // against /v1/images/generations — using them with /v1/chat/completions yields
        // a misleading "model not found" error. Marking imageOutput: true routes them
        // through handleImageGenerationRequest instead.
        pattern: /^(?:chatgpt-image|gpt-image)/i,
        capabilities: {
            vision: true,
            imageOutput: true,
            streaming: false,
            functionCalling: false,
        },
    },
    {
        // Azure model-router: a smart routing model that picks the best model for the task
        // Supports function calling, vision, and agentic scenarios
        pattern: /^model-router$/i,
        capabilities: {
            vision: true,
            functionCalling: true,
            streaming: true,
        },
    },
];

/**
 * Apply hardcoded capability overrides to a capabilities object
 */
function applyCapabilityOverrides(modelId: string, capabilities: ModelCapabilities): ModelCapabilities {
    for (const { pattern, overrides } of HARDCODED_CAPABILITY_OVERRIDES) {
        if (pattern.test(modelId)) {
            return { ...capabilities, ...overrides };
        }
    }
    return capabilities;
}

/**
 * Get AUTO-DETECTED capabilities for a model (async).
 * Ensures cache is loaded, then looks up capabilities from hardcoded/cache/default.
 *
 * ⚠️ This does NOT apply the user's per-model `capabilityOverrides` (Context Window,
 * Max Output Tokens, Tool Calling, Reasoning, …). If you have a providerId, call
 * `resolveModelCapabilities(providerId, modelId)` from `./resolve-model-capabilities`
 * instead — otherwise a user's overrides are silently dropped. An ESLint rule enforces
 * this. Only reach for this directly when there is genuinely no provider context.
 */
export async function getModelCapabilities(modelId: string, providerType?: string): Promise<ModelCapabilities> {
    // Defensive check for invalid modelId
    if (!modelId || typeof modelId !== 'string') {
        return DEFAULT_CAPABILITIES;
    }

    // Check hardcoded capabilities first (regex matching)
    for (const { pattern, capabilities } of HARDCODED_CAPABILITIES) {
        if (pattern.test(modelId)) {
            return applyProviderCatalogCapabilities(providerType, modelId, applyCapabilityOverrides(modelId, capabilities));
        }
    }

    // Ensure cache is loaded
    await ensureCacheLoaded();

    // Look up from cache with exact model ID
    const cachedCaps = getCachedCapabilities(modelId, providerType);
    if (cachedCaps) {
        return applyProviderCatalogCapabilities(providerType, modelId, applyCapabilityOverrides(modelId, cachedCaps));
    }

    // Try to extract a known model ID from custom/proxy model names
    // (e.g., "gemini-claude-opus-4-5-thinking" -> "claude-opus-4-5")
    const extractedModelId = extractKnownModelId(modelId);
    if (extractedModelId && extractedModelId.toLowerCase() !== modelId.toLowerCase()) {
        const extractedCaps = readCacheEntry(capabilitiesCache, extractedModelId);
        if (extractedCaps) {
            return applyProviderCatalogCapabilities(providerType, modelId, applyCapabilityOverrides(modelId, extractedCaps));
        }
    }

    // Return default for unknown models (also apply overrides in case default needs modification)
    return applyProviderCatalogCapabilities(
        providerType,
        modelId,
        withInferredFunctionCalling(modelId, withInferredVision(modelId, applyCapabilityOverrides(modelId, DEFAULT_CAPABILITIES)))
    );
}

/**
 * Get capabilities for a model (sync version)
 * Only use this after ensureCacheLoaded() has been called
 * Skips database lookups and expensive extractKnownModelId for better performance
 */
export function getModelCapabilitiesSync(modelId: string, providerType?: string): ModelCapabilities {
    // Defensive check for invalid modelId
    if (!modelId || typeof modelId !== 'string') {
        return DEFAULT_CAPABILITIES;
    }

    // Check hardcoded capabilities first (regex matching)
    for (const { pattern, capabilities } of HARDCODED_CAPABILITIES) {
        if (pattern.test(modelId)) {
            return applyCachedProviderCatalogCapabilities(providerType, modelId, applyCapabilityOverrides(modelId, capabilities));
        }
    }

    // Look up from memory cache only (no database lookup for performance).
    // Provider-prefixed entry first, same as getCachedCapabilities.
    if (capabilitiesCache) {
        if (providerType) {
            const prefixed = readCacheEntry(capabilitiesCache, `${providerType}:${modelId}`);
            if (prefixed) {
                return applyCachedProviderCatalogCapabilities(providerType, modelId, applyCapabilityOverrides(modelId, prefixed));
            }
        }
        const bare = readCacheEntry(capabilitiesCache, modelId);
        if (bare) {
            return applyCachedProviderCatalogCapabilities(providerType, modelId, applyCapabilityOverrides(modelId, bare));
        }
    }

    // Skip extractKnownModelId for sync version - it's O(n) per call and causes performance issues
    // For unknown models, just return defaults
    return applyCachedProviderCatalogCapabilities(
        providerType,
        modelId,
        withInferredFunctionCalling(modelId, withInferredVision(modelId, applyCapabilityOverrides(modelId, DEFAULT_CAPABILITIES)))
    );
}

/**
 * Get capabilities for API response (sync version)
 * Only use this after ensureCacheLoaded() has been called
 */
export function getModelCapabilitiesForApiSync(modelId: string, providerType?: string): ModelCapabilities {
    const capabilities = getModelCapabilitiesSync(modelId, providerType);
    if (!capabilities.functionCalling) {
        return {
            ...capabilities,
            functionCallingViaXml: true,
        };
    }
    return capabilities;
}

/**
 * Get AUTO-DETECTED capabilities for a model for API response (async).
 * Sets functionCallingViaXml: true when model doesn't natively support function calling,
 * since we have middleware that enables tool support for all models via XML.
 *
 * ⚠️ Like {@link getModelCapabilities}, this does NOT apply the user's per-model
 * `capabilityOverrides`. When you have a providerId, prefer
 * `resolveModelCapabilities(providerId, modelId, { forApiResponse: true })`.
 */
export async function getModelCapabilitiesForApi(modelId: string, providerType?: string): Promise<ModelCapabilities> {
    const capabilities = await getModelCapabilities(modelId, providerType);
    // If model doesn't natively support function calling, mark it as supported via XML middleware
    if (!capabilities.functionCalling) {
        return {
            ...capabilities,
            functionCallingViaXml: true,
        };
    }
    return capabilities;
}

/**
 * Check if a model supports image output generation
 */
export async function supportsImageOutput(modelId: string, providerType?: string): Promise<boolean> {
    const capabilities = await getModelCapabilities(modelId, providerType);
    return capabilities.imageOutput === true;
}

/**
 * Check if a model supports vision/image input
 */
export async function supportsVision(modelId: string, providerType?: string): Promise<boolean> {
    const capabilities = await getModelCapabilities(modelId, providerType);
    return capabilities.vision === true;
}

/**
 * Check if a model supports function calling
 */
export async function supportsFunctionCalling(modelId: string, providerType?: string): Promise<boolean> {
    const capabilities = await getModelCapabilities(modelId, providerType);
    return capabilities.functionCalling === true;
}

/**
 * Check if a model supports reasoning/extended thinking
 */
export async function supportsReasoning(modelId: string, providerType?: string): Promise<boolean> {
    const capabilities = await getModelCapabilities(modelId, providerType);
    return capabilities.reasoning === true;
}

/**
 * Options for getting model capabilities with user overrides
 */
export interface GetCapabilitiesOptions {
    /** User-customized capabilities from provider.models */
    userCapabilities?: StoredModelCapabilities;
    /** Whether to include functionCallingViaXml for API responses */
    forApiResponse?: boolean;
    /**
     * Pre-computed auto-detected capabilities (e.g. from a provider's /models endpoint).
     * When provided, the registry lookup (getModelCapabilitiesForApi) is skipped and these
     * are used as the merge base — letting providers with authoritative capability info
     * (Kimi Coding Plan returning supports_reasoning/supports_image_in/etc.) win over models.dev.
     */
    autoCapabilities?: ModelCapabilities;
    /**
     * The provider is a gateway that takes tools for every chat model it serves
     * (Magpie: see isMagpieProvider). A model whose native tool calling nothing
     * stated — a routing group stored before Alma read Magpie's `tool_call` —
     * gets it, instead of the XML tool middleware. A known `false` and the
     * user's own Tool Calling setting still win.
     */
    gatewayTakesTools?: boolean;
}

/** {@link GetCapabilitiesOptions.gatewayTakesTools}: an unknown `functionCalling` on a chat model becomes `true`. */
export function withGatewayToolCalling(capabilities: ModelCapabilities): ModelCapabilities {
    if (capabilities.functionCalling !== undefined || capabilities.imageOutput === true || capabilities.embedding === true) return capabilities;
    const next: ModelCapabilities = { ...capabilities, functionCalling: true };
    delete next.functionCallingViaXml;
    return next;
}

/**
 * Saved capabilities (a provider /models fetch) often carry no `vision` or
 * `functionCalling` at all — e.g. just {streaming, functionCallingViaXml} when
 * models.dev was unreachable at fetch time. That says nothing authoritative,
 * so it must not hide what models.dev or the model name knows: backfill
 * missing `vision` / `functionCalling` from the lookup (clearing the stale
 * `functionCallingViaXml` stub when native `functionCalling: true` is
 * resolved). An explicit saved boolean (`true` or `false`) stays untouched.
 */
function savedCapsNeedLookup(saved: unknown): saved is ModelCapabilities {
    if (!saved || typeof saved !== 'object' || Array.isArray(saved)) return false;
    const c = saved as ModelCapabilities;
    return c.vision === undefined || c.functionCalling === undefined;
}

function withLookedUpMissing(saved: ModelCapabilities, looked: ModelCapabilities): ModelCapabilities {
    let next: ModelCapabilities | undefined;
    if (saved.vision === undefined && looked.vision !== undefined) {
        next = { ...saved, vision: looked.vision };
    }
    if (saved.functionCalling === undefined && looked.functionCalling !== undefined) {
        next = { ...(next ?? saved), functionCalling: looked.functionCalling };
        if (looked.functionCalling === true) {
            delete next.functionCallingViaXml;
        }
    }
    return next ?? saved;
}

/**
 * Get capabilities for a model with optional user customizations merged in.
 * This is the unified function that should be used throughout the backend
 * to ensure user customizations are always respected.
 *
 * @param modelId - The model ID
 * @param providerType - The provider type (e.g., 'openai', 'anthropic')
 * @param options - Optional settings including user customizations
 * @returns Merged capabilities with user overrides applied
 */
export async function getModelCapabilitiesWithOverrides(modelId: string, providerType?: string, options?: GetCapabilitiesOptions): Promise<ModelCapabilities> {
    const { userCapabilities, forApiResponse = true, autoCapabilities: injectedAuto, gatewayTakesTools } = options || {};

    // Use injected capabilities if the caller already has authoritative values; otherwise look them up.
    const resolvedAutoCapabilities =
        injectedAuto == null
            ? forApiResponse
                ? await getModelCapabilitiesForApi(modelId, providerType)
                : await getModelCapabilities(modelId, providerType)
            : savedCapsNeedLookup(injectedAuto)
              ? withLookedUpMissing(injectedAuto, await getModelCapabilities(modelId, providerType))
              : injectedAuto;
    let autoCapabilities = await applyProviderCatalogCapabilities(providerType, modelId, resolvedAutoCapabilities);
    if (gatewayTakesTools && userCapabilities?.imageOutput !== true && userCapabilities?.embedding !== true)
        autoCapabilities = withGatewayToolCalling(autoCapabilities);

    // If no user customizations, return auto capabilities
    if (!userCapabilities || Object.keys(userCapabilities).length === 0) {
        return autoCapabilities;
    }

    // Check if user explicitly set functionCalling
    const userSetFunctionCalling = 'functionCalling' in userCapabilities;

    // Merge capabilities: auto first, then user customizations
    const mergedCapabilities: ModelCapabilities = {
        ...autoCapabilities,
        ...userCapabilities,
        ...mergePricingOverride(autoCapabilities.pricing, userCapabilities.pricing),
    };

    // Special handling for functionCalling/functionCallingViaXml
    if (userSetFunctionCalling) {
        mergedCapabilities.functionCalling = userCapabilities.functionCalling;
        // Recompute functionCallingViaXml based on user's functionCalling value
        if (forApiResponse) {
            mergedCapabilities.functionCallingViaXml = !userCapabilities.functionCalling ? true : undefined;
        }
    } else {
        // Use auto capabilities for functionCalling/functionCallingViaXml
        mergedCapabilities.functionCalling = autoCapabilities.functionCalling;
        mergedCapabilities.functionCallingViaXml = autoCapabilities.functionCallingViaXml;
    }

    // Clean up: remove functionCallingViaXml if it's falsy
    if (!mergedCapabilities.functionCallingViaXml) {
        delete mergedCapabilities.functionCallingViaXml;
    }

    return mergedCapabilities;
}

/**
 * Sync version of getModelCapabilitiesWithOverrides.
 * Only use this after ensureCacheLoaded() has been called.
 */
export function getModelCapabilitiesWithOverridesSync(modelId: string, providerType?: string, options?: GetCapabilitiesOptions): ModelCapabilities {
    const { userCapabilities, forApiResponse = true, autoCapabilities: injectedAuto, gatewayTakesTools } = options || {};

    let autoCapabilities = applyCachedProviderCatalogCapabilities(
        providerType,
        modelId,
        injectedAuto == null
            ? forApiResponse
                ? getModelCapabilitiesForApiSync(modelId, providerType)
                : getModelCapabilitiesSync(modelId, providerType)
            : savedCapsNeedLookup(injectedAuto)
              ? withLookedUpMissing(injectedAuto, getModelCapabilitiesSync(modelId, providerType))
              : injectedAuto
    );

    // Apply authoritative hardcoded overrides (e.g. force imageOutput on image-gen models) on top
    // of auto/stored caps — stored caps may be stale or mis-fetched, but these we know for certain.
    for (const { pattern, overrides } of HARDCODED_CAPABILITY_OVERRIDES) {
        if (pattern.test(modelId)) autoCapabilities = { ...autoCapabilities, ...overrides };
    }
    if (gatewayTakesTools && userCapabilities?.imageOutput !== true && userCapabilities?.embedding !== true)
        autoCapabilities = withGatewayToolCalling(autoCapabilities);

    // If no user customizations, return auto capabilities
    if (!userCapabilities || Object.keys(userCapabilities).length === 0) {
        return autoCapabilities;
    }

    // Check if user explicitly set functionCalling
    const userSetFunctionCalling = 'functionCalling' in userCapabilities;

    // Merge capabilities: auto first, then user customizations
    const mergedCapabilities: ModelCapabilities = {
        ...autoCapabilities,
        ...userCapabilities,
        ...mergePricingOverride(autoCapabilities.pricing, userCapabilities.pricing),
    };

    // Special handling for functionCalling/functionCallingViaXml
    if (userSetFunctionCalling) {
        mergedCapabilities.functionCalling = userCapabilities.functionCalling;
        // Recompute functionCallingViaXml based on user's functionCalling value
        if (forApiResponse) {
            mergedCapabilities.functionCallingViaXml = !userCapabilities.functionCalling ? true : undefined;
        }
    } else {
        // Use auto capabilities for functionCalling/functionCallingViaXml
        mergedCapabilities.functionCalling = autoCapabilities.functionCalling;
        mergedCapabilities.functionCallingViaXml = autoCapabilities.functionCallingViaXml;
    }

    // Clean up: remove functionCallingViaXml if it's falsy
    if (!mergedCapabilities.functionCallingViaXml) {
        delete mergedCapabilities.functionCallingViaXml;
    }

    return mergedCapabilities;
}

/**
 * A user's pricing override is per field: setting only the output price in
 * Model Options must keep the auto-detected input / cache prices, so the
 * pricing object is merged rather than replaced like the scalar capabilities.
 */
function mergePricingOverride(auto: ModelPricing | undefined, user: ModelPricing | undefined): { pricing?: ModelPricing } {
    if (!user || Object.keys(user).length === 0) return {};
    return { pricing: { ...auto, ...user } };
}

/**
 * Helper to find user capability overrides for a model from a provider's availableModels array.
 * Returns only the user-customized overrides, not the full auto-detected capabilities.
 */
export function findUserCapabilities(
    modelId: string,
    providerModels?: Array<{ id: string; capabilityOverrides?: StoredModelCapabilities }>
): StoredModelCapabilities | undefined {
    if (!providerModels) return undefined;
    const model = providerModels.find(m => m.id === modelId);
    return model?.capabilityOverrides && Object.keys(model.capabilityOverrides).length > 0 ? model.capabilityOverrides : undefined;
}

/**
 * Get pricing information for a model
 */
export async function getModelPricing(modelId: string, providerType?: string): Promise<ModelPricing | undefined> {
    const capabilities = await getModelCapabilities(modelId, providerType);
    return capabilities.pricing;
}

/**
 * Get pricing information for a model (sync version)
 * Only use this after initializeCapabilitiesCache() has been called
 */
export function getModelPricingSync(modelId: string, providerType?: string): ModelPricing | undefined {
    const capabilities = getModelCapabilitiesSync(modelId, providerType);
    return capabilities.pricing;
}

/**
 * Token usage for cost calculation
 */
export interface TokenUsage {
    inputTokens: number;
    outputTokens: number;
    cachedInputTokens?: number; // Cache read tokens
    cacheWriteInputTokens?: number; // Cache write tokens
}

/**
 * Calculate cost based on token usage and model pricing
 * @param usage Token usage counts
 * @param pricing Model pricing (costs per million tokens)
 * @returns Cost breakdown in USD
 */
export function calculateCost(
    usage: TokenUsage,
    pricing: ModelPricing | undefined
): { inputCost: number; outputCost: number; cacheReadCost: number; cacheWriteCost: number; totalCost: number } {
    if (!pricing) {
        return { inputCost: 0, outputCost: 0, cacheReadCost: 0, cacheWriteCost: 0, totalCost: 0 };
    }

    const inputCost = pricing.input ? (usage.inputTokens / 1_000_000) * pricing.input : 0;
    const outputCost = pricing.output ? (usage.outputTokens / 1_000_000) * pricing.output : 0;
    const cacheReadCost = pricing.cacheRead && usage.cachedInputTokens ? (usage.cachedInputTokens / 1_000_000) * pricing.cacheRead : 0;
    const cacheWriteCost = pricing.cacheWrite && usage.cacheWriteInputTokens ? (usage.cacheWriteInputTokens / 1_000_000) * pricing.cacheWrite : 0;
    const totalCost = inputCost + outputCost + cacheReadCost + cacheWriteCost;

    return { inputCost, outputCost, cacheReadCost, cacheWriteCost, totalCost };
}

/**
 * calculateCost for a usage as Alma records it (usage_records, a message's
 * metadata.usage): its inputTokens count every token sent, cached ones too.
 * Those are taken out first, so that each is paid for once. A model without a
 * cache price of its own pays the input price for them.
 */
export function calculateCostOfTotals(usage: TokenUsage, pricing: ModelPricing | undefined): ReturnType<typeof calculateCost> {
    const read = usage.cachedInputTokens || 0;
    const write = usage.cacheWriteInputTokens || 0;
    return calculateCost(
        { ...usage, inputTokens: Math.max(0, usage.inputTokens - read - write) },
        pricing && { ...pricing, cacheRead: pricing.cacheRead || pricing.input, cacheWrite: pricing.cacheWrite || pricing.input }
    );
}

/**
 * Calculate cost for a model given token usage
 * Convenience function that combines getModelPricing and calculateCost
 */
export async function calculateModelCost(
    modelId: string,
    usage: TokenUsage,
    providerType?: string
): Promise<{ inputCost: number; outputCost: number; cacheReadCost: number; cacheWriteCost: number; totalCost: number; pricing: ModelPricing | undefined }> {
    const pricing = await getModelPricing(modelId, providerType);
    const costs = calculateCost(usage, pricing);
    return { ...costs, pricing };
}
