import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import jpegJs from 'jpeg-js';
import { afterEach, describe, expect, it, vi } from 'vitest';


const { ActivityRotator, DEFAULT_ROTATOR_CONFIG, fitWithin, nativeImageRecompressor, sipsRecompressor } = await import('./activityRotator');

type Snap = { id: string; timestamp: number; filePath: string; sizeBytes: number; tier: string; width?: number; height?: number };

function fakeStore(snaps: Snap[]) {
    return {
        snaps,
        listSnapshotsForTier: (tier: string, limit: number) => snaps.filter(s => s.tier === tier).slice(0, limit),
        setSnapshotTier: (id: string, tier: string) => {
            snaps.find(s => s.id === id)!.tier = tier;
        },
        updateSnapshotAfterRecompress: (id: string, p: Partial<Snap>) => Object.assign(snaps.find(s => s.id === id)!, p),
        deleteSnapshot: () => {},
        totalStorageBytes: () => 0,
        ensureEventPruneIndex: () => {},
        pruneInputEvents: () => 0,
        pruneOcrFtsOrphans: () => 0,
        pageStats: () => ({ autoVacuum: 2, freelistPages: 0, pageSize: 4096, pageCount: 1 }),
        incrementalVacuum: () => {},
        databasePath: () => '',
    };
}

/** A noisy screenshot-sized JPEG, so re-encoding it smaller is a real saving. */
function screenshot(file: string, width = 2560, height = 1600) {
    const data = Buffer.alloc(width * height * 4);
    for (let i = 0; i < data.length; i += 4) {
        const v = (i * 2654435761) >>> 24;
        data[i] = v;
        data[i + 1] = (v * 3) & 255;
        data[i + 2] = (v * 7) & 255;
        data[i + 3] = 255;
    }
    fs.writeFileSync(file, jpegJs.encode({ data, width, height }, 90).data);
}

const dirs: string[] = [];
afterEach(() => {
    for (const d of dirs.splice(0)) fs.rmSync(d, { recursive: true, force: true });
});

describe('ActivityRotator recompression', () => {
    it('fits within the box and keeps the aspect ratio', () => {
        expect(fitWithin(2560, 1440, 1280, 720)).toEqual({ width: 1280, height: 720 });
        expect(fitWithin(2560, 1600, 1280, 720)).toEqual({ width: 1152, height: 720 });
        expect(fitWithin(800, 600, 1280, 720)).toEqual({ width: 800, height: 600 });
    });

    const encoders = [['nativeImage', nativeImageRecompressor] as const];
    if (process.platform === 'darwin' && fs.existsSync('/usr/bin/sips')) encoders.push(['sips', sipsRecompressor] as const);

    for (const [name, encoder] of encoders) {
        it(`demotes a day-old snapshot to warm at the warm size (${name})`, async () => {
            const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rotator-'));
            dirs.push(dir);
            const file = path.join(dir, 'a.jpg');
            screenshot(file);
            const size = fs.statSync(file).size;
            const store = fakeStore([{ id: 'a', timestamp: Date.now() - 25 * 3600_000, filePath: file, sizeBytes: size, tier: 'hot' }]);
            const r = new ActivityRotator(store as any, DEFAULT_ROTATOR_CONFIG, encoder);
            const out = await r.runOnce();
            expect(out.recompressed).toBe(1);
            const snap = store.snaps[0];
            expect(snap.tier).toBe('warm');
            expect(snap).toMatchObject({ width: 1152, height: 720 });
            expect(snap.sizeBytes).toBeLessThan(size);
            expect(fs.statSync(file).size).toBe(snap.sizeBytes);
            const decoded = jpegJs.decode(fs.readFileSync(file));
            expect([decoded.width, decoded.height]).toEqual([1152, 720]);
        });
    }

    it('re-encodes a bounded number per pass and leaves the rest for the next', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rotator-'));
        dirs.push(dir);
        const old = Date.now() - 25 * 3600_000;
        const snaps = Array.from({ length: 100 }, (_, i) => {
            const filePath = path.join(dir, `${i}.jpg`);
            fs.writeFileSync(filePath, Buffer.alloc(1000));
            return { id: `s${i}`, timestamp: old + i, filePath, sizeBytes: 1000, tier: 'hot' };
        });
        const store = fakeStore(snaps);
        let calls = 0;
        const encoder = async () => {
            calls++;
            return { jpeg: Buffer.alloc(10), width: 1, height: 1 };
        };
        const r = new ActivityRotator(store as any, DEFAULT_ROTATOR_CONFIG, encoder);
        await r.runOnce();
        expect(calls).toBe(60);
        expect(snaps.filter(s => s.tier === 'hot')).toHaveLength(40);
        await r.runOnce();
        expect(snaps.filter(s => s.tier === 'hot')).toHaveLength(0);
    });
});

describe('ActivityRotator storage cap', () => {
    const MB = 1024 * 1024;

    // A cap below the fixed 7.5 GB target used to delete nothing.
    it.each([
        ['over a small cap', 100 * MB, 10 * MB, 12, 7],
        ['under a small cap', 100 * MB, 10 * MB, 9, 9],
        ['over the default cap', DEFAULT_ROTATOR_CONFIG.maxTotalBytes, 1024 * MB, 11, 7],
        ['no positive cap', 0, 10 * MB, 12, 12],
    ])('keeps the newest snapshots: %s', async (_name, maxTotalBytes, sizeBytes, stored, kept) => {
        const now = Date.now();
        const snaps: Snap[] = Array.from({ length: stored }, (_, i) => ({
            id: `s${i}`,
            timestamp: now - (stored - i) * 60_000,
            filePath: '',
            sizeBytes,
            tier: 'hot',
        }));
        const ids = snaps.map(s => s.id);
        const store = {
            ...fakeStore(snaps),
            totalStorageBytes: () => snaps.reduce((sum, s) => sum + s.sizeBytes, 0),
            deleteSnapshot: (id: string) => {
                const i = snaps.findIndex(s => s.id === id);
                snaps.splice(i, 1);
            },
        };
        const r = new ActivityRotator(store as never, { ...DEFAULT_ROTATOR_CONFIG, maxTotalBytes });
        const out = await r.runOnce();
        expect(out.deleted).toBe(stored - kept);
        expect(snaps.map(s => s.id)).toEqual(ids.slice(stored - kept));
    });
});
