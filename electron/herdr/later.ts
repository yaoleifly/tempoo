import fs from 'fs';
import path from 'path';

/**
 * Chats put off until later on this computer: tabId -> unix ms timestamp when
 * the chat returns to the list. Persisted in <dataDir>/herdr/later-tabs.json,
 * shared across desktop, iOS, and Android via GET/PUT /api/herdr/later and
 * /ws/herdr {"type":"later","tabs":{...}}.
 */
export class HerdrLater {
    private tabs: Record<string, number>;
    private timer: NodeJS.Timeout | null = null;

    constructor(
        private readonly file: string,
        private readonly now: () => number = () => Date.now(),
        private readonly onExpire?: (tabs: Record<string, number>) => void
    ) {
        const { map, changed } = HerdrLater.read(file, this.now());
        this.tabs = map;
        if (changed) this.writeDisk(this.tabs);
        this.armTimer();
    }

    list(): Record<string, number> {
        if (this.pruneExpired()) {
            this.writeDisk(this.tabs);
            this.armTimer();
        }
        return { ...this.tabs };
    }

    /** Sets tabId's Later expiry (unix ms > now), or clears it when until is null/false/<=now. */
    set(tabId: string, until: number | null | false | undefined): Record<string, number> {
        const id = tabId.trim();
        if (!id) return this.list();
        const nowMs = this.now();
        this.pruneExpired(nowMs);
        const next = { ...this.tabs };
        if (typeof until === 'number' && Number.isFinite(until) && Math.round(until) > nowMs) {
            next[id] = Math.round(until);
        } else {
            delete next[id];
        }
        return this.save(next, nowMs);
    }

    /** Replaces the entire Later map with cleaned future entries. */
    setAll(raw: unknown): Record<string, number> {
        const nowMs = this.now();
        return this.save(HerdrLater.clean(raw, nowMs), nowMs);
    }

    /** go-bridge: map the Go server just wrote to disk. */
    replace(raw: unknown): void {
        const nowMs = this.now();
        this.tabs = HerdrLater.clean(raw, nowMs);
        this.armTimer(nowMs);
    }

    stop(): void {
        if (this.timer) {
            clearTimeout(this.timer);
            this.timer = null;
        }
    }

    private pruneExpired(nowMs = this.now()): boolean {
        let pruned = false;
        for (const [k, v] of Object.entries(this.tabs)) {
            if (!(v > nowMs)) {
                delete this.tabs[k];
                pruned = true;
            }
        }
        return pruned;
    }

    private armTimer(nowMs = this.now()): void {
        if (this.timer) {
            clearTimeout(this.timer);
            this.timer = null;
        }
        let soonest = 0;
        for (const v of Object.values(this.tabs)) {
            if (v > nowMs && (soonest === 0 || v < soonest)) soonest = v;
        }
        if (soonest === 0) return;
        const delay = Math.min(Math.max(25, soonest - nowMs + 25), 2_147_483_647);
        this.timer = setTimeout(() => {
            this.timer = null;
            const cur = this.now();
            const pruned = this.pruneExpired(cur);
            this.armTimer(cur);
            if (!pruned) return;
            const snap = { ...this.tabs };
            this.writeDisk(snap);
            this.onExpire?.(snap);
        }, delay);
        this.timer.unref?.();
    }

    private save(next: Record<string, number>, nowMs = this.now()): Record<string, number> {
        this.tabs = next;
        this.writeDisk(next);
        this.armTimer(nowMs);
        return { ...this.tabs };
    }

    private writeDisk(map: Record<string, number>): void {
        const sorted: Record<string, number> = {};
        for (const k of Object.keys(map).sort()) sorted[k] = map[k];
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            const tmp = `${this.file}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(sorted));
            fs.renameSync(tmp, this.file);
        } catch {
            // Keep in memory for this run if disk write fails.
        }
    }

    static clean(raw: unknown, nowMs = Date.now()): Record<string, number> {
        const out: Record<string, number> = {};
        if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return out;
        for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
            const id = k.trim();
            if (!id || typeof v !== 'number' || !Number.isFinite(v)) continue;
            const ms = Math.round(v);
            if (ms > nowMs) out[id] = ms;
        }
        return out;
    }

    private static read(file: string, nowMs: number): { map: Record<string, number>; changed: boolean } {
        try {
            const v = JSON.parse(fs.readFileSync(file, 'utf8'));
            if (!v || typeof v !== 'object' || Array.isArray(v)) return { map: {}, changed: false };
            const rawCount = Object.keys(v as Record<string, unknown>).length;
            const map = HerdrLater.clean(v, nowMs);
            return { map, changed: Object.keys(map).length !== rawCount };
        } catch {
            return { map: {}, changed: false };
        }
    }
}
