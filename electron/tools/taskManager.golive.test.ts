import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';

// G32a: a Node woken while the Go server runs a task alone is told the run's
// id; its startup cleanup leaves that record running.
describe("taskManager's startup cleanup", () => {
    let home = '';
    afterEach(() => {
        vi.doUnmock('node:os');
        vi.unstubAllEnvs();
        vi.resetModules();
        if (home) rmSync(home, { recursive: true, force: true });
    });

    it("skips Go's live runs (ALMA_GO_LIVE_TASKS)", async () => {
        home = mkdtempSync(join(tmpdir(), 'alma-golive-'));
        const dir = join(home, '.config', 'alma', 'tasks');
        mkdirSync(dir, { recursive: true });
        const at = new Date().toISOString();
        writeFileSync(
            join(dir, 'tasks.json'),
            JSON.stringify([
                { id: 'go1', status: 'running', updatedAt: at },
                { id: 'cut', status: 'running', updatedAt: at },
                { id: 'go2', status: 'resumed', updatedAt: at },
            ])
        );
        vi.doMock('node:os', async orig => ({ ...(await orig<typeof import('node:os')>()), homedir: () => home }));
        vi.stubEnv('ALMA_GO_LIVE_TASKS', 'go1,go2');
        vi.resetModules();
        const tm = await import('./taskManager');
        tm.setTaskPersistence({ persist() {}, log() {} });
        expect(tm.getTask('go1')?.status).toBe('running');
        expect(tm.getTask('go2')?.status).toBe('resumed');
        expect(tm.getTask('cut')?.status).toBe('failed');
        expect(tm.getTask('cut')?.result?.error).toBe('Process terminated on app restart');
    });
});
