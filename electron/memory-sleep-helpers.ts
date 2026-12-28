// Pure helpers for the memory sleep system. Kept dependency-free so unit
// tests don't need to load better-sqlite3 / electron. Anything that touches
// those belongs in memory-sleep-service.ts instead.

import type { Memory, MemoryDurability, MemoryMetadata, MemorySleepRun } from './database-schema';
import { cappedMemoryAnchors, validatedMemoryAnchors } from './memory-chronology';

// Calendar day key in the user's local timezone — used to detect
// "did sleep already run today?" without timezone surprises.
export function localDateKey(date: Date): string {
    const y = date.getFullYear();
    const m = String(date.getMonth() + 1).padStart(2, '0');
    const d = String(date.getDate()).padStart(2, '0');
    return `${y}-${m}-${d}`;
}

// Parse "HH:MM" → { hour, minute }. Returns null on malformed input so
// callers can fall back to the default. Accepts 1- or 2-digit hours but
// requires a 2-digit minute (matches what <input type="time"> emits).
export function parseDailyTime(value: string): { hour: number; minute: number } | null {
    const m = /^(\d{1,2}):(\d{2})$/.exec(value.trim());
    if (!m) return null;
    const hour = parseInt(m[1], 10);
    const minute = parseInt(m[2], 10);
    if (hour < 0 || hour > 23 || minute < 0 || minute > 59) return null;
    return { hour, minute };
}

// True when the recent run history shows ≥ threshold failed runs in a row,
// AND those failures all happened today. Once a new calendar day begins the
// chain resets so users get a fresh attempt without manual intervention.
export function shouldBackOff(recent: Pick<MemorySleepRun, 'status' | 'startedAt'>[], today: string, threshold: number): boolean {
    let consecutiveFailedToday = 0;
    for (const r of recent) {
        if (r.status !== 'failed') break;
        if (localDateKey(new Date(r.startedAt)) !== today) break;
        consecutiveFailedToday++;
        if (consecutiveFailedToday >= threshold) return true;
    }
    return false;
}

// Layer 3 LLM merge response shape.
export interface MergeResponse {
    deleteIds: string[];
    synthesize: Array<{ content: string; durability: MemoryDurability }>;
}

// Parse the LLM's merge response text into a strict shape, dropping ids
// that don't belong to the current cluster, normalizing durability, and
// returning empty on malformed JSON / missing fields.
export function parseMergeResponse(text: string, cluster: Array<{ id: string }>): MergeResponse {
    const valid = new Set(cluster.map(m => m.id));
    const empty: MergeResponse = { deleteIds: [], synthesize: [] };

    // Pull the first JSON object out of the response — handles markdown
    // code fences and surrounding prose without choking.
    const objMatch = text.match(/\{[\s\S]*\}/);
    if (!objMatch) return empty;

    let parsed: unknown;
    try {
        parsed = JSON.parse(objMatch[0]);
    } catch {
        return empty;
    }
    if (!parsed || typeof parsed !== 'object') return empty;

    const obj = parsed as Record<string, unknown>;
    const rawDelete = Array.isArray(obj.delete) ? obj.delete : [];
    const rawSynth = Array.isArray(obj.synthesize) ? obj.synthesize : [];

    const deleteIds = rawDelete.filter((x: unknown): x is string => typeof x === 'string' && valid.has(x));

    const synthesize: Array<{ content: string; durability: MemoryDurability }> = [];
    for (const entry of rawSynth) {
        if (!entry || typeof entry !== 'object') continue;
        const e = entry as Record<string, unknown>;
        const content = typeof e.content === 'string' ? e.content.trim() : '';
        if (!content) continue;
        const durability: MemoryDurability = e.durability === 'temporary' ? 'temporary' : 'permanent';
        synthesize.push({ content, durability });
    }

    return { deleteIds, synthesize };
}

// Normalize memory content for exact-duplicate comparison.
// Catches trivial differences (NFC vs NFD, mixed whitespace, trailing
// newlines) that would otherwise make two semantically identical entries
// miss each other. Mirrors the in-DB function in memory-service.ts.
export function normalizeMemoryContent(s: string): string {
    return s.normalize('NFC').replace(/\s+/g, ' ').trim();
}

// Score a memory's worth-keeping. Higher is better. Used to pick the
// survivor of an exact-duplicate group and the representative of a
// near-duplicate cluster. Ordering: permanent > importance > access >
// recency.
export function survivorRank(m: Memory): number {
    const meta = m.metadata as MemoryMetadata;
    const permanentBonus = meta.durability === 'permanent' ? 1_000_000 : 0;
    const importance = (meta.importance ?? 0) * 1000;
    const access = Math.min(meta.accessCount ?? 0, 10_000);
    const recency = Math.floor(Date.parse(m.updatedAt) / 1000);
    return permanentBonus + importance + access + recency / 1e9;
}

// The "most representative" member of a cluster — the one whose provenance
// (importance, thread/message link, accumulated access count) best deserves
// to carry forward into the synthesized memory.
export function pickRepresentative(cluster: Memory[]): Memory {
    return [...cluster].sort((a, b) => survivorRank(b) - survivorRank(a))[0];
}

// Build metadata for a synthesized memory. Inherits importance from the
// representative source, takes the max accumulated access count across the
// cluster (so frequently-recalled facts don't lose their "hotness" after
// merging), unions tags, and always stamps "sleep-merged" so the record is
// identifiable in the UI.
export function buildSynthesisMetadata(cluster: Memory[], representative: Memory, durability: MemoryDurability): MemoryMetadata {
    const repMeta = representative.metadata as MemoryMetadata;
    const tagSet = new Set<string>(['sleep-merged']);
    let maxAccess = 0;
    for (const m of cluster) {
        const meta = m.metadata as MemoryMetadata;
        for (const t of meta.tags ?? []) tagSet.add(t);
        if ((meta.accessCount ?? 0) > maxAccess) maxAccess = meta.accessCount ?? 0;
    }
    return {
        source: 'auto',
        durability,
        tags: [...tagSet],
        importance: repMeta.importance,
        accessCount: maxAccess,
        originAnchors: cappedMemoryAnchors(validatedMemoryAnchors(cluster.flatMap(m => validatedMemoryAnchors((m.metadata as MemoryMetadata).originAnchors)))),
        ...(repMeta.botId ? { botId: repMeta.botId } : {}),
        ...(repMeta.activitySource === 'activity_session' ? { activitySource: 'activity_session' } : {}),
    };
}

// Cosine similarity for two equal-length embedding vectors.
export function cosineSimilarity(a: Float32Array, b: Float32Array): number {
    if (a.length !== b.length) return 0;
    let dot = 0;
    let na = 0;
    let nb = 0;
    for (let i = 0; i < a.length; i++) {
        dot += a[i] * b[i];
        na += a[i] * a[i];
        nb += b[i] * b[i];
    }
    if (na === 0 || nb === 0) return 0;
    return dot / Math.sqrt(na * nb);
}

// Picks what a cluster may merge without the model. The cluster is joined
// at the LLM's low bound, so two of its members can be near-identical while
// the rest only share a subject: a memory is dropped only for one it is
// itself a near-duplicate of, never because others in the cluster are.
// `rest` is what stays, in the cluster's own order. Same rules as
// nearDuplicates in server-go/internal/memories/sleephelpers.go.
export function nearDuplicates<T extends Memory>(
    cluster: T[],
    isDup: (a: string, b: string) => boolean
): { merges: Array<{ keep: T; losers: T[] }>; rest: T[] } {
    const ranked = [...cluster].sort((a, b) => survivorRank(b) - survivorRank(a));
    const gone = new Set<string>();
    const merges: Array<{ keep: T; losers: T[] }> = [];
    ranked.forEach((keep, i) => {
        if (gone.has(keep.id)) return;
        const losers = ranked.slice(i + 1).filter(m => !gone.has(m.id) && isDup(keep.id, m.id));
        if (losers.length === 0) return;
        for (const m of losers) gone.add(m.id);
        merges.push({ keep, losers });
    });
    return { merges, rest: cluster.filter(m => !gone.has(m.id)) };
}

// Breaks up a cluster of more than `limit` memories. How close two unrelated
// memories score depends on the embedding model: with multilingual-e5-small
// every pair of a Chinese memory store is above 0.7, so the default bound
// joins the whole store into one cluster (Discord: SongRenShuo). The closest
// pairs are joined first, down to the pair that would make a group larger
// than `limit`; `bound` is the lowest similarity that joined any.
export function splitCluster(pairs: Array<{ a: string; b: string; sim: number }>, limit: number): { groups: string[][]; bound: number } {
    const sorted = [...pairs].sort((x, y) => y.sim - x.sim);
    const parent = new Map<string, string>();
    const size = new Map<string, number>();
    const find = (x: string): string => {
        if (!parent.has(x)) {
            parent.set(x, x);
            size.set(x, 1);
        }
        while (parent.get(x) !== x) {
            parent.set(x, parent.get(parent.get(x)!)!);
            x = parent.get(x)!;
        }
        return x;
    };
    const joined = new Set<string>();
    let bound = 0;
    for (const p of sorted) {
        const ra = find(p.a);
        const rb = find(p.b);
        if (ra !== rb) {
            const total = size.get(ra)! + size.get(rb)!;
            if (total > limit) break;
            parent.set(ra, rb);
            size.set(rb, total);
        }
        bound = p.sim;
        joined.add(p.a).add(p.b);
    }
    const groups = new Map<string, string[]>();
    for (const id of joined) {
        const root = find(id);
        const g = groups.get(root);
        if (g) g.push(id);
        else groups.set(root, [id]);
    }
    return { groups: [...groups.values()], bound };
}
