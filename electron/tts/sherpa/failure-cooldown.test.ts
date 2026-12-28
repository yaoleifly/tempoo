import { describe, expect, it } from 'vitest';
import { FailureCooldown } from './failure-cooldown';

describe('FailureCooldown', () => {
    it('holds a failure for the window, per key, then lets a retry through', () => {
        let t = 1000;
        const c = new FailureCooldown<string>(60_000, () => t);
        expect(c.active('zh')).toBeNull();
        c.fail('zh', new Error('sha256 mismatch'));
        expect(c.active('zh')).toBe('sha256 mismatch');
        expect(c.active('en')).toBeNull();
        t += 59_999;
        expect(c.active('zh')).toBe('sha256 mismatch');
        t += 1;
        expect(c.active('zh')).toBeNull();
    });

    it('clear lifts it at once', () => {
        const c = new FailureCooldown<string>(60_000, () => 0);
        c.fail('zh', 'HTTP 403');
        expect(c.active('zh')).toBe('HTTP 403');
        c.clear('zh');
        expect(c.active('zh')).toBeNull();
    });
});
