import { describe, expect, it } from 'vitest';
import { autoStreamIdleTimeoutMs } from './stream-idle-timeout';

describe('autoStreamIdleTimeoutMs', () => {
    const base = 60_000;
    it('waits as long for every model, known to think or not (X: @Fghvayxs)', () => {
        expect(autoStreamIdleTimeoutMs(base, { cron: false })).toBe(240_000);
    });
    it('waits longer for a cron job', () => {
        expect(autoStreamIdleTimeoutMs(base, { cron: true })).toBe(300_000);
    });
});
