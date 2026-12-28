import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

const AGENT = pathToFileURL(path.resolve(process.cwd(), 'electron/chrome-extension/agent.js')).href;

describe('chrome-extension agent raceWithDialog', () => {
    const prevChrome = (globalThis as { chrome?: unknown }).chrome;

    beforeAll(() => {
        const noopEvent = () => ({ addListener: () => {}, removeListener: () => {} });
        (globalThis as { chrome?: unknown }).chrome = {
            debugger: { onEvent: noopEvent(), onDetach: noopEvent() },
            tabs: { onRemoved: noopEvent() },
        };
    });

    afterAll(() => {
        if (prevChrome === undefined) delete (globalThis as { chrome?: unknown }).chrome;
        else (globalThis as { chrome?: unknown }).chrome = prevChrome;
    });

    afterEach(() => {
        vi.useRealTimers();
    });

    it('stops polling and clears its timer after a normal action resolves', async () => {
        const { raceWithDialog } = await import(AGENT);
        vi.useFakeTimers();
        const t = { dialog: null as unknown };

        const result = await raceWithDialog(t, async () => 'clicked', 50);
        expect(result).toBe('clicked');
        expect(vi.getTimerCount()).toBe(0);

        vi.advanceTimersByTime(1000);
        await Promise.resolve();
        expect(vi.getTimerCount()).toBe(0);
    });

    it('stops polling and clears its timer when the action rejects', async () => {
        const { raceWithDialog } = await import(AGENT);
        vi.useFakeTimers();
        const t = { dialog: null as unknown };

        await expect(
            raceWithDialog(
                t,
                async () => {
                    throw new Error('detached');
                },
                50
            )
        ).rejects.toThrow('detached');
        expect(vi.getTimerCount()).toBe(0);
    });

    it('resolves early with empty string when a dialog opens mid-action', async () => {
        const { raceWithDialog } = await import(AGENT);
        vi.useFakeTimers();
        const t = { dialog: null as { type: string } | null };

        const pending = raceWithDialog(t, () => new Promise(() => {}), 50);
        vi.advanceTimersByTime(50);
        await Promise.resolve();
        t.dialog = { type: 'alert' };
        vi.advanceTimersByTime(50);
        await Promise.resolve();

        expect(await pending).toBe('');
        expect(vi.getTimerCount()).toBe(0);
    });
});
