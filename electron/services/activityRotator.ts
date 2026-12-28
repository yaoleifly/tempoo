/**
 * Activity Rotator — storage tiering + quota enforcement.
 *
 * Policy:
 *   - Snapshots age from hot → warm → cold based on session start time.
 *   - Cold snapshots are deleted from disk (row + file).
 *   - If total bytes exceeds `maxTotalBytes`, oldest snapshots are deleted
 *     regardless of age until we drop under `targetTotalBytes`, or 75% of
 *     the cap when that is lower.
 *   - Sessions with zero remaining snapshots AND analysis_status in
 *     ('analyzed','not_worth','skipped') older than cold threshold are purged entirely.
 *   - Raw input events (click / keypress) older than `inputEventRetentionMs`
 *     are deleted in batches, and the pages they held go back to the file
 *     system (alma-releases#620). This and the one-time switch of an old
 *     database to incremental auto-vacuum run only while the user is idle.
 */

import { execFile } from 'child_process';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { nativeImage } from '../headless/electron-shim';
import type { ActivityStore, StorageTier } from './activityStore';

export interface RecompressTarget {
    maxWidth: number;
    maxHeight: number;
    jpegQuality: number;
}

/** A snapshot re-encoded as JPEG; null when it couldn't be read. */
export type Recompressor = (file: string, target: RecompressTarget) => Promise<{ jpeg: Buffer; width: number; height: number } | null>;

/** The largest size within the target box that keeps the aspect ratio, never upscaled. */
export function fitWithin(width: number, height: number, maxWidth: number, maxHeight: number): { width: number; height: number } {
    const scale = Math.min(1, maxWidth / width, maxHeight / height);
    return { width: Math.max(1, Math.round(width * scale)), height: Math.max(1, Math.round(height * scale)) };
}

function run(file: string, args: string[]): Promise<string> {
    return new Promise((resolve, reject) => {
        execFile(file, args, { timeout: 30_000, maxBuffer: 1024 * 1024 }, (err, stdout) => (err ? reject(err) : resolve(String(stdout))));
    });
}

/**
 * macOS: ImageIO in a `sips` child process. The full-size bitmap is decoded
 * and freed in that process, so a pass over hundreds of screenshots leaves
 * nothing behind in the server (alma-releases#552: decoding them in-process
 * took the server to 5 GB in seconds, ~1 GB of it never returned).
 */
export const sipsRecompressor: Recompressor = async (file, target) => {
    const info = await run('/usr/bin/sips', ['-g', 'pixelWidth', '-g', 'pixelHeight', file]);
    const w = Number(/pixelWidth:\s*(\d+)/.exec(info)?.[1]);
    const h = Number(/pixelHeight:\s*(\d+)/.exec(info)?.[1]);
    if (!(w > 0 && h > 0)) return null;
    const size = fitWithin(w, h, target.maxWidth, target.maxHeight);
    const out = path.join(os.tmpdir(), `alma-rotator-${process.pid}-${Date.now()}-${Math.random().toString(36).slice(2)}.jpg`);
    const args = ['-s', 'format', 'jpeg', '-s', 'formatOptions', String(Math.max(1, Math.min(100, target.jpegQuality)))];
    if (size.width !== w || size.height !== h) args.push('-z', String(size.height), String(size.width));
    try {
        await run('/usr/bin/sips', [...args, file, '--out', out]);
        const jpeg = await fs.promises.readFile(out);
        return jpeg.length ? { jpeg, ...size } : null;
    } finally {
        fs.promises.unlink(out).catch(() => {});
    }
};

/** Elsewhere: nativeImage in-process, one image at a time. */
export const nativeImageRecompressor: Recompressor = async (file, target) => {
    const img = nativeImage.createFromPath(file);
    if (img.isEmpty()) return null;
    const { width, height } = img.getSize();
    const size = fitWithin(width, height, target.maxWidth, target.maxHeight);
    const resized = size.width !== width || size.height !== height ? img.resize({ ...size, quality: 'good' }) : img;
    const jpeg = resized.toJPEG(target.jpegQuality);
    return jpeg.length ? { jpeg, ...resized.getSize() } : null;
};

export const defaultRecompressor: Recompressor =
    process.platform === 'darwin' && fs.existsSync('/usr/bin/sips') ? sipsRecompressor : nativeImageRecompressor;

/** Snapshots one pass re-encodes at most; the rest wait for the next pass. */
const MAX_RECOMPRESS_PER_PASS = 60;

/** Lets the event loop (and GC) run between images. */
const breathe = () => new Promise<void>(resolve => setImmediate(resolve));

export interface RotatorConfig {
    hotRetentionMs: number;
    warmRetentionMs: number;
    coldRetentionMs: number;
    maxTotalBytes: number;
    targetTotalBytes: number;
    checkIntervalMs: number;

    /** On demotion hot → warm, recompress snapshots to save space. */
    warmRecompress: { enabled: boolean; maxWidth: number; maxHeight: number; jpegQuality: number };
    /** On demotion warm → cold, recompress further. */
    coldRecompress: { enabled: boolean; maxWidth: number; maxHeight: number; jpegQuality: number };

    /** Click / keypress rows older than this are deleted; the session keeps its summary. */
    inputEventRetentionMs: number;
    /** Rows one DELETE removes; the event loop runs between batches. */
    eventPruneBatch: number;
    /** Rows one pass removes at most; the rest wait for the next pass. */
    maxEventPrunePerPass: number;
    /** Orphan activity_ocr_fts rows removed per batch while idle. */
    ocrFtsPruneBatch: number;
    /** Orphan activity_ocr_fts rows removed at most per idle pass. */
    maxOcrFtsPrunePerPass: number;
    /** Stale turn_contexts rows for threads inactive longer than this are pruned while idle. */
    turnContextRetentionMs?: number;
    /** Free pages one incremental_vacuum slice returns. */
    vacuumPagesPerSlice: number;
    /** Slices one pass runs at most. */
    maxVacuumSlicesPerPass: number;
    /** An auto_vacuum = NONE database is switched (one full VACUUM) once this much of it is free pages. */
    autoVacuumMigrateMinFreeBytes: number;
}

export const DEFAULT_ROTATOR_CONFIG: RotatorConfig = {
    hotRetentionMs: 24 * 60 * 60 * 1000, // 24h
    warmRetentionMs: 7 * 24 * 60 * 60 * 1000, // 7d
    coldRetentionMs: 30 * 24 * 60 * 60 * 1000, // 30d (beyond this → deleted)
    maxTotalBytes: 10 * 1024 * 1024 * 1024, // 10 GB hard cap
    targetTotalBytes: Math.floor(7.5 * 1024 * 1024 * 1024), // 7.5 GB after cleanup
    checkIntervalMs: 30 * 60 * 1000, // every 30 min

    // Warm: ~1280x720 @ q40 — typically ~70% smaller than quality-55 full-res
    warmRecompress: { enabled: true, maxWidth: 1280, maxHeight: 720, jpegQuality: 40 },
    // Cold: ~640x360 @ q30 — ~90% smaller than original, still readable for OCR context
    coldRecompress: { enabled: true, maxWidth: 640, maxHeight: 360, jpegQuality: 30 },

    inputEventRetentionMs: 14 * 24 * 60 * 60 * 1000, // 14d
    eventPruneBatch: 5000,
    maxEventPrunePerPass: 200_000,
    ocrFtsPruneBatch: 500,
    maxOcrFtsPrunePerPass: 5000,
    turnContextRetentionMs: 14 * 24 * 60 * 60 * 1000, // 14d (provider prompt caches expire in minutes to hours)
    vacuumPagesPerSlice: 1024, // 4 MB at the default page size
    maxVacuumSlicesPerPass: 256,
    autoVacuumMigrateMinFreeBytes: 64 * 1024 * 1024,
};

/** What a pass over the cap cleans down to: `targetTotalBytes`, or 75% of the cap when that is lower. */
function quotaTarget({ maxTotalBytes, targetTotalBytes }: RotatorConfig): number {
    if (maxTotalBytes <= 0) return targetTotalBytes;
    return Math.min(targetTotalBytes, maxTotalBytes * 0.75);
}

export interface EventMaintenance {
    eventsPruned: number;
    ocrFramesPruned: number;
    ocrFtsPruned: number;
    turnContextsPruned: number;
    traceStepsPruned: number;
    modelCapsPruned: number;
    auxUsagePruned: number;
    diffStatsPruned: number;
    pagesReclaimed: number;
    /** The database was switched from auto_vacuum = NONE this pass. */
    migratedAutoVacuum: boolean;
}

export class ActivityRotator {
    private timer: NodeJS.Timeout | null = null;
    private running = false;
    /** The auto-vacuum switch is tried once per launch; a failure (busy, no disk) waits for the next one. */
    private autoVacuumTried = false;

    constructor(
        private readonly store: ActivityStore,
        private readonly config: RotatorConfig = DEFAULT_ROTATOR_CONFIG,
        private readonly recompressor: Recompressor = defaultRecompressor,
        /** True while the user has been away long enough for database maintenance. */
        private readonly isIdle: () => boolean = () => true
    ) {}

    start(): void {
        if (this.timer) return;
        // kick off an initial pass (non-blocking)
        setTimeout(() => this.runOnce().catch(err => console.error('[ActivityRotator] first pass error:', err)), 60_000);
        this.timer = setInterval(() => {
            this.runOnce().catch(err => console.error('[ActivityRotator] periodic error:', err));
        }, this.config.checkIntervalMs);
    }

    stop(): void {
        if (this.timer) {
            clearInterval(this.timer);
            this.timer = null;
        }
    }

    async runOnce(): Promise<{ demoted: number; deleted: number; bytesFreed: number; recompressed: number }> {
        if (this.running) {
            return { demoted: 0, deleted: 0, bytesFreed: 0, recompressed: 0 };
        }
        this.running = true;
        try {
            const t = Date.now();
            let demoted = 0;
            let deleted = 0;
            let bytesFreed = 0;
            let recompressed = 0;
            let encodes = 0;

            // Tier demotion (with optional recompression)
            for (const stage of [
                {
                    tier: 'hot' as StorageTier,
                    nextTier: 'warm' as StorageTier,
                    threshold: this.config.hotRetentionMs,
                    recompress: this.config.warmRecompress,
                },
                {
                    tier: 'warm' as StorageTier,
                    nextTier: 'cold' as StorageTier,
                    threshold: this.config.warmRetentionMs,
                    recompress: this.config.coldRecompress,
                },
            ]) {
                const batch = this.store.listSnapshotsForTier(stage.tier, 500);
                for (const snap of batch) {
                    if (t - snap.timestamp <= stage.threshold) continue;
                    let freed = 0;
                    if (stage.recompress.enabled && snap.filePath) {
                        // Out of budget for this pass: leave it in its tier, so
                        // the next pass recompresses it instead of skipping it.
                        if (encodes >= MAX_RECOMPRESS_PER_PASS) continue;
                        encodes++;
                        await breathe();
                        freed = await this.recompressSnapshot(snap.id, snap.filePath, snap.sizeBytes, stage.recompress, stage.nextTier);
                        if (freed > 0) {
                            recompressed++;
                            bytesFreed += freed;
                            continue; // recompress also sets tier
                        }
                    }
                    // Either recompression is disabled or failed — just flip the tier.
                    this.store.setSnapshotTier(snap.id, stage.nextTier);
                    demoted++;
                }
            }

            // Cold deletion
            const cold = this.store.listSnapshotsForTier('cold', 1000);
            for (const snap of cold) {
                if (t - snap.timestamp > this.config.coldRetentionMs) {
                    const freed = await this.deleteSnapshotFile(snap.filePath);
                    this.store.deleteSnapshot(snap.id);
                    deleted++;
                    bytesFreed += freed;
                }
            }

            // Quota enforcement — delete oldest snapshots until under target
            const total = this.store.totalStorageBytes();
            if (total > this.config.maxTotalBytes) {
                const target = quotaTarget(this.config);
                // Delete oldest snapshots (any tier) until we're under target
                let runningTotal = total;
                // Grab a large page of oldest snapshots across all tiers
                const oldest = [
                    ...this.store.listSnapshotsForTier('cold', 2000),
                    ...this.store.listSnapshotsForTier('warm', 2000),
                    ...this.store.listSnapshotsForTier('hot', 2000),
                ].sort((a, b) => a.timestamp - b.timestamp);

                for (const snap of oldest) {
                    if (runningTotal <= target) break;
                    const freed = await this.deleteSnapshotFile(snap.filePath);
                    this.store.deleteSnapshot(snap.id);
                    deleted++;
                    bytesFreed += freed;
                    runningTotal -= snap.sizeBytes || freed;
                }
            }

            if (demoted || deleted || recompressed) {
                console.log(`[ActivityRotator] demoted=${demoted} recompressed=${recompressed} deleted=${deleted} bytesFreed=${bytesFreed}`);
            }
            if (this.isIdle()) {
                try {
                    await this.maintainEvents(t);
                } catch (err) {
                    console.warn('[ActivityRotator] event maintenance failed:', err);
                }
            }
            return { demoted, deleted, bytesFreed, recompressed };
        } finally {
            this.running = false;
        }
    }

    /**
     * Deletes old click / keypress rows in batches, then gives the freed pages
     * back: incremental_vacuum slices on an INCREMENTAL database, or — once,
     * when an old NONE database has enough free pages to be worth it and the
     * disk has room for the copy — the full VACUUM that switches it.
     */
    async maintainEvents(at = Date.now()): Promise<EventMaintenance> {
        const c = this.config;
        const out: EventMaintenance = {
            eventsPruned: 0,
            ocrFramesPruned: 0,
            ocrFtsPruned: 0,
            turnContextsPruned: 0,
            traceStepsPruned: 0,
            modelCapsPruned: 0,
            auxUsagePruned: 0,
            diffStatsPruned: 0,
            pagesReclaimed: 0,
            migratedAutoVacuum: false,
        };
        this.store.ensureEventPruneIndex();
        const cutoff = at - c.inputEventRetentionMs;
        while (out.eventsPruned < c.maxEventPrunePerPass) {
            const n = this.store.pruneInputEvents(cutoff, Math.min(c.eventPruneBatch, c.maxEventPrunePerPass - out.eventsPruned));
            out.eventsPruned += n;
            if (n < c.eventPruneBatch) break;
            await breathe();
            if (!this.isIdle()) break;
        }
        const ocrBatch = c.ocrFtsPruneBatch > 0 ? c.ocrFtsPruneBatch : 500;
        const ocrMax = c.maxOcrFtsPrunePerPass > 0 ? c.maxOcrFtsPrunePerPass : 5000;
        if (typeof this.store.pruneOrphanOcrFrames === 'function') {
            while (out.ocrFramesPruned < ocrMax && this.isIdle()) {
                const limit = Math.min(ocrBatch, ocrMax - out.ocrFramesPruned);
                const n = this.store.pruneOrphanOcrFrames(limit);
                out.ocrFramesPruned += n;
                if (n < limit) break;
                await breathe();
            }
        }
        if (typeof this.store.pruneOcrFtsOrphans === 'function') {
            while (out.ocrFtsPruned < ocrMax && this.isIdle()) {
                const limit = Math.min(ocrBatch, ocrMax - out.ocrFtsPruned);
                const n = this.store.pruneOcrFtsOrphans(limit);
                out.ocrFtsPruned += n;
                if (n < limit) break;
                await breathe();
            }
        }
        if (process.env.ALMA_NO_TURN_CONTEXT_PRUNE !== '1' && typeof this.store.pruneStaleTurnContexts === 'function') {
            let retentionMs = c.turnContextRetentionMs ?? 14 * 24 * 60 * 60 * 1000;
            const envDays = process.env.ALMA_TURN_CONTEXT_RETENTION_DAYS?.trim();
            if (envDays) {
                const parsed = Number.parseInt(envDays, 10);
                if (Number.isFinite(parsed)) {
                    retentionMs = parsed <= 0 ? 0 : parsed * 24 * 60 * 60 * 1000;
                }
            }
            if (retentionMs > 0) {
                const tcCutoffIso = new Date(at - retentionMs).toISOString();
                while (out.turnContextsPruned < ocrMax && this.isIdle()) {
                    const limit = Math.min(ocrBatch, ocrMax - out.turnContextsPruned);
                    const n = this.store.pruneStaleTurnContexts(tcCutoffIso, limit);
                    out.turnContextsPruned += n;
                    if (n < limit) break;
                    await breathe();
                }
            }
        }
        if (typeof this.store.pruneStaleByIso === 'function') {
            const pruneTable = async (
                table: 'agent_op_trace_steps' | 'model_capabilities_cache' | 'aux_usage_records',
                col: 'created_at' | 'updated_at',
                disableEnv: string,
                daysEnv: string,
                defaultDays: number
            ): Promise<number> => {
                if (process.env[disableEnv] === '1') return 0;
                let days = defaultDays;
                const raw = process.env[daysEnv]?.trim();
                if (raw) {
                    const parsed = Number.parseInt(raw, 10);
                    if (Number.isFinite(parsed)) days = parsed;
                }
                if (days <= 0) return 0;
                const cutoffIso = new Date(at - days * 24 * 60 * 60 * 1000).toISOString();
                let removed = 0;
                while (removed < ocrMax && this.isIdle()) {
                    const limit = Math.min(ocrBatch, ocrMax - removed);
                    const n = this.store.pruneStaleByIso(table, col, cutoffIso, limit);
                    removed += n;
                    if (n < limit) break;
                    await breathe();
                }
                return removed;
            };
            out.traceStepsPruned = await pruneTable('agent_op_trace_steps', 'created_at', 'ALMA_NO_TRACE_STEPS_PRUNE', 'ALMA_TRACE_STEPS_RETENTION_DAYS', 30);
            out.modelCapsPruned = await pruneTable('model_capabilities_cache', 'updated_at', 'ALMA_NO_MODEL_CAPS_PRUNE', 'ALMA_MODEL_CAPS_RETENTION_DAYS', 30);
            out.auxUsagePruned = await pruneTable('aux_usage_records', 'created_at', 'ALMA_NO_AUX_USAGE_PRUNE', 'ALMA_AUX_USAGE_RETENTION_DAYS', 90);
        }
        if (process.env.ALMA_NO_DIFF_STATS_PRUNE !== '1' && typeof this.store.pruneOrphanDiffStats === 'function') {
            let removed = 0;
            while (removed < ocrMax && this.isIdle()) {
                const limit = Math.min(ocrBatch, ocrMax - removed);
                const n = this.store.pruneOrphanDiffStats(limit);
                removed += n;
                if (n < limit) break;
                await breathe();
            }
            out.diffStatsPruned = removed;
        }

        let stats = this.store.pageStats();
        if (stats.autoVacuum === 0 && !this.autoVacuumTried && this.isIdle()) {
            const freeBytes = stats.freelistPages * stats.pageSize;
            if (freeBytes >= c.autoVacuumMigrateMinFreeBytes && this.hasRoomForVacuum((stats.pageCount - stats.freelistPages) * stats.pageSize)) {
                this.autoVacuumTried = true;
                const started = Date.now();
                try {
                    this.store.enableIncrementalAutoVacuum();
                    out.migratedAutoVacuum = true;
                    out.pagesReclaimed += stats.freelistPages;
                    console.log(`[ActivityRotator] switched the database to incremental auto-vacuum, ${freeBytes} bytes back, in ${Date.now() - started}ms`);
                } catch (err) {
                    console.warn('[ActivityRotator] auto-vacuum switch failed:', err);
                }
                stats = this.store.pageStats();
            }
        }
        if (stats.autoVacuum === 2) {
            for (let i = 0; i < c.maxVacuumSlicesPerPass && stats.freelistPages > 0; i++) {
                if (i > 0) {
                    await breathe();
                    if (!this.isIdle()) break;
                }
                this.store.incrementalVacuum(c.vacuumPagesPerSlice);
                const next = this.store.pageStats();
                out.pagesReclaimed += Math.max(0, stats.freelistPages - next.freelistPages);
                if (next.freelistPages >= stats.freelistPages) break;
                stats = next;
            }
        }
        if (
            out.eventsPruned ||
            out.ocrFramesPruned ||
            out.ocrFtsPruned ||
            out.turnContextsPruned ||
            out.traceStepsPruned ||
            out.modelCapsPruned ||
            out.auxUsagePruned ||
            out.diffStatsPruned ||
            out.pagesReclaimed
        ) {
            console.log(
                `[ActivityRotator] eventsPruned=${out.eventsPruned} ocrFramesPruned=${out.ocrFramesPruned} ocrFtsPruned=${out.ocrFtsPruned} turnContextsPruned=${out.turnContextsPruned} traceStepsPruned=${out.traceStepsPruned} modelCapsPruned=${out.modelCapsPruned} auxUsagePruned=${out.auxUsagePruned} diffStatsPruned=${out.diffStatsPruned} pagesReclaimed=${out.pagesReclaimed}`
            );
        }
        return out;
    }

    /** VACUUM writes a full copy (into the WAL); it runs only with that much free disk and a margin. */
    private hasRoomForVacuum(liveBytes: number): boolean {
        const file = this.store.databasePath();
        if (!file) return false;
        try {
            const st = fs.statfsSync(path.dirname(file));
            return st.bavail * st.bsize > liveBytes * 1.2 + 512 * 1024 * 1024;
        } catch {
            return false;
        }
    }

    /**
     * Re-encode a snapshot at a lower resolution + lower JPEG quality to save
     * disk space. Updates the DB (size_bytes, width/height, file_path, tier)
     * and returns bytes freed. Returns 0 if no-op / failed.
     */
    private async recompressSnapshot(id: string, filePath: string, currentBytes: number, target: RecompressTarget, nextTier: StorageTier): Promise<number> {
        try {
            const abs = path.isAbsolute(filePath) ? filePath : path.resolve(filePath);
            if (!fs.existsSync(abs)) return 0;

            const out = await this.recompressor(abs, target);
            if (!out) return 0;
            const { jpeg } = out;
            if (jpeg.length >= currentBytes) {
                // No benefit — leave the file alone, just flip the tier.
                this.store.setSnapshotTier(id, nextTier);
                return 0;
            }

            // Rewrite the file in place. If the source was .png, move to a .jpg
            // sibling so the extension reflects the new encoding.
            let newPath = abs;
            if (abs.toLowerCase().endsWith('.png')) {
                newPath = abs.replace(/\.png$/i, '.jpg');
            }
            fs.writeFileSync(newPath, jpeg);
            if (newPath !== abs) {
                try {
                    fs.unlinkSync(abs);
                } catch {
                    /* ignore */
                }
            }
            this.store.updateSnapshotAfterRecompress(id, {
                sizeBytes: jpeg.length,
                width: out.width,
                height: out.height,
                filePath: newPath,
                tier: nextTier,
            });
            return Math.max(0, currentBytes - jpeg.length);
        } catch (err) {
            console.error('[ActivityRotator] recompress failed for', id, err);
            return 0;
        }
    }

    private async deleteSnapshotFile(filePath: string): Promise<number> {
        if (!filePath) return 0;
        try {
            const abs = path.isAbsolute(filePath) ? filePath : path.resolve(filePath);
            if (fs.existsSync(abs)) {
                const size = fs.statSync(abs).size;
                fs.unlinkSync(abs);
                // Also try to clean up an empty parent day-dir
                const dir = path.dirname(abs);
                try {
                    const entries = fs.readdirSync(dir);
                    if (entries.length === 0) fs.rmdirSync(dir);
                } catch {
                    /* ignore */
                }
                return size;
            }
        } catch (err) {
            console.error('[ActivityRotator] file delete error for', filePath, err);
        }
        return 0;
    }
}
