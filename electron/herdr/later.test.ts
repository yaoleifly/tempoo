import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it, vi } from 'vitest';
import { HerdrLater } from './later';

const tmp = () => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-later-')), 'sub', 'later-tabs.json');

describe('HerdrLater', () => {
    it('persists, reloads, prunes expired entries, and cancels', () => {
        const file = tmp();
        let now = 1_700_000_000_000;
        const a = new HerdrLater(file, () => now);
        expect(a.list()).toEqual({});
        expect(a.set('t1', now + 60_000)).toEqual({ t1: now + 60_000 });
        expect(a.set('t2', now + 120_000)).toEqual({ t1: now + 60_000, t2: now + 120_000 });
        a.stop();

        // Reload after restart.
        const b = new HerdrLater(file, () => now);
        expect(b.list()).toEqual({ t1: now + 60_000, t2: now + 120_000 });

        // Advance past t1 expiry.
        now += 70_000;
        expect(b.list()).toEqual({ t2: 1_700_000_120_000 });

        // Cancel t2.
        expect(b.set('t2', null)).toEqual({});
        b.stop();

        const c = new HerdrLater(file, () => now);
        expect(c.list()).toEqual({});
        c.stop();
    });

    it('fires expiry callback automatically when timer elapses', () => {
        vi.useFakeTimers();
        try {
            const file = tmp();
            let now = 1_700_000_000_000;
            vi.setSystemTime(now);
            const onExpire = vi.fn();
            const l = new HerdrLater(file, () => now, onExpire);
            l.set('t1', now + 1_000);
            now += 1_100;
            vi.advanceTimersByTime(1_100);
            expect(onExpire).toHaveBeenCalledWith({});
            expect(l.list()).toEqual({});
            l.stop();
        } finally {
            vi.useRealTimers();
        }
    });
});
