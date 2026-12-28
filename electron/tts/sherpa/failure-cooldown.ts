/**
 * Remembers what failed so an automatic retry doesn't redo it at once. A voice
 * model is 100+ MB: when its download fails (mirror 403, checksum mismatch),
 * every Read Aloud request that follows would otherwise download it all again.
 */
export class FailureCooldown<K> {
    private failures = new Map<K, { at: number; message: string }>();

    constructor(
        private readonly ms: number,
        private readonly now: () => number = Date.now
    ) {}

    /** The message of the failure for `key` that is still cooling down, else null. */
    active(key: K): string | null {
        const f = this.failures.get(key);
        if (!f) return null;
        if (this.now() - f.at >= this.ms) {
            this.failures.delete(key);
            return null;
        }
        return f.message;
    }

    fail(key: K, err: unknown): void {
        this.failures.set(key, { at: this.now(), message: err instanceof Error ? err.message : String(err) });
    }

    clear(key: K): void {
        this.failures.delete(key);
    }
}
