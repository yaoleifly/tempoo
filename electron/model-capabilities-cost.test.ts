import { describe, expect, it } from 'vitest';

import { calculateCost, calculateCostOfTotals } from './model-capabilities';

// The Go server's twin: server-go/internal/legion/cost_totals_test.go.
describe('calculateCostOfTotals', () => {
    const own = { input: 2, output: 10, cacheRead: 0.2, cacheWrite: 2.5 };
    const micro = (usage: Parameters<typeof calculateCost>[0], pricing: Parameters<typeof calculateCost>[1]) =>
        calculateCostOfTotals(usage, pricing).totalCost * 1_000_000;

    it('pays for each token once', () => {
        expect(micro({ inputTokens: 1000, outputTokens: 100 }, own)).toBeCloseTo(1000 * 2 + 100 * 10, 6);
        expect(micro({ inputTokens: 1000, outputTokens: 100, cachedInputTokens: 900 }, own)).toBeCloseTo(100 * 2 + 900 * 0.2 + 100 * 10, 6);
        expect(micro({ inputTokens: 1000, outputTokens: 0, cachedInputTokens: 600, cacheWriteInputTokens: 300 }, own)).toBeCloseTo(100 * 2 + 600 * 0.2 + 300 * 2.5, 6);
    });

    it('takes the input price where the model has no cache price', () => {
        expect(micro({ inputTokens: 1000, outputTokens: 0, cachedInputTokens: 600, cacheWriteInputTokens: 300 }, { input: 2 })).toBeCloseTo(2000, 6);
    });

    it('never goes below nothing', () => {
        expect(micro({ inputTokens: 100, outputTokens: 0, cachedInputTokens: 900 }, own)).toBeCloseTo(180, 6);
        expect(micro({ inputTokens: 1000, outputTokens: 5, cachedInputTokens: 900 }, { input: 0, output: 0 })).toBe(0);
        expect(micro({ inputTokens: 1000, outputTokens: 5 }, undefined)).toBe(0);
    });

    it('leaves calculateCost to usages that hold the cached tokens apart', () => {
        expect(calculateCost({ inputTokens: 100, outputTokens: 0, cachedInputTokens: 900 }, own).totalCost * 1_000_000).toBeCloseTo(380, 6);
    });
});
