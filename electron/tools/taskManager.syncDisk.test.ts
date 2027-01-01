import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';

// Regression tests for Go-vs-Node task record synchronization via tasks.json:
// when a subagent runs in a Go Node-less turn while Node is already up or wakes
// mid-run (ALMA_GO_LIVE_TASKS), Go updates tasks.json without pushing into
// Node's in-memory tasks Map. syncTaskFromDisk ensures resumeSubagentTaskById
// sees the settled record instead of returning 404 or stale 409.
describe('taskManager.syncTaskFromDisk', () => {
    let home = '';

    afterEach(() => {
        vi.doUnmock('node:os');
        vi.unstubAllEnvs();
        vi.resetModules();
        if (home) {
            rmSync(home, { recursive: true, force: true });
            home = '';
        }
    });

    async function loadFreshTaskManager(initialDiskRecords: unknown[], env?: Record<string, string>) {
        home = mkdtempSync(join(tmpdir(), 'alma-syncdisk-'));
        const dir = join(home, '.config', 'alma', 'tasks');
        mkdirSync(dir, { recursive: true });
        const file = join(dir, 'tasks.json');
        writeFileSync(file, JSON.stringify(initialDiskRecords, null, 2));
        vi.doMock('node:os', async orig => ({ ...(await orig<typeof import('node:os')>()), homedir: () => home }));
        if (env) {
            for (const [k, v] of Object.entries(env)) vi.stubEnv(k, v);
        }
        vi.resetModules();
        const tm = await import('./taskManager');
        tm.setTaskPersistence({ persist() {}, log() {} });
        return { tm, file };
    }

    it('loads a Go-written task that did not exist when Node booted', async () => {
        const { tm, file } = await loadFreshTaskManager([]);
        expect(tm.getTask('go-new-1')).toBeUndefined();

        writeFileSync(
            file,
            JSON.stringify([
                {
                    id: 'go-new-1',
                    description: 'Explore repo',
                    prompt: 'inspect files',
                    subagentType: 'Explore',
                    parentThreadId: 'th-1',
                    parentMessageId: 'th-1--msg-1',
                    parentToolCallId: 'call-1',
                    status: 'failed',
                    result: { success: false, result: '', error: 'Generation stopped', completedAt: '2026-12-15T01:00:00.000Z' },
                    createdAt: '2026-12-15T00:55:00.000Z',
                    updatedAt: '2026-12-15T01:00:00.000Z',
                },
            ])
        );

        const synced = tm.syncTaskFromDisk('go-new-1');
        expect(synced?.status).toBe('failed');
        expect(synced?.result?.error).toBe('Generation stopped');
        expect(synced?.parentThreadId).toBe('th-1');
        expect(tm.getTask('go-new-1')?.status).toBe('failed');
    });

    it('updates a stale ALMA_GO_LIVE_TASKS running task once Go settles it on disk', async () => {
        const { tm, file } = await loadFreshTaskManager(
            [
                {
                    id: 'go-live-1',
                    description: 'Run 23 tools',
                    prompt: 'do work',
                    subagentType: 'general-purpose',
                    parentThreadId: 'th-1',
                    parentMessageId: 'th-1--msg-1',
                    parentToolCallId: 'call-1',
                    status: 'running',
                    createdAt: '2026-12-15T00:50:00.000Z',
                    updatedAt: '2026-12-15T00:51:00.000Z',
                    messages: [{ role: 'tool', content: 'step 1', timestamp: '2026-12-15T00:50:30.000Z' }],
                },
            ],
            { ALMA_GO_LIVE_TASKS: 'go-live-1' }
        );

        // Node loaded it as running and skipped startup cleanup because Go owned it.
        expect(tm.getTask('go-live-1')?.status).toBe('running');

        // Go aborts the subagent with Generation stopped and writes tasks.json.
        writeFileSync(
            file,
            JSON.stringify([
                {
                    id: 'go-live-1',
                    description: 'Run 23 tools',
                    prompt: 'do work',
                    subagentType: 'general-purpose',
                    parentThreadId: 'th-1',
                    parentMessageId: 'th-1--msg-1',
                    parentToolCallId: 'call-1',
                    status: 'failed',
                    result: { success: false, result: '', error: 'Generation stopped', completedAt: '2026-12-15T00:55:00.000Z' },
                    createdAt: '2026-12-15T00:50:00.000Z',
                    updatedAt: '2026-12-15T00:55:00.000Z',
                },
            ])
        );

        const synced = tm.syncTaskFromDisk('go-live-1');
        expect(synced?.status).toBe('failed');
        expect(synced?.result?.error).toBe('Generation stopped');
        // In-memory messages preserved when disk record omitted them.
        expect(synced?.messages).toHaveLength(1);
    });

    it('does not overwrite an actively running Node task with an older disk record', async () => {
        const { tm, file } = await loadFreshTaskManager([]);
        const task = tm.createTask('node task', 'work', 'general-purpose', undefined, undefined, true, {
            parentThreadId: 'th-1',
        });
        tm.updateTaskStatus(task.id, 'running');
        tm.noteTaskAgentRunning(task.id, true);

        writeFileSync(
            file,
            JSON.stringify([
                {
                    ...task,
                    status: 'failed',
                    updatedAt: '2020-01-01T00:00:00.000Z',
                },
            ])
        );

        const synced = tm.syncTaskFromDisk(task.id);
        expect(synced?.status).toBe('running');
        tm.noteTaskAgentRunning(task.id, false);
    });

    it('does not regress a startup-cleaned task back to resumed from stale disk state', async () => {
        const { tm } = await loadFreshTaskManager([
            {
                id: 'cut-1',
                description: 'Cut off',
                prompt: 'p',
                subagentType: 'Explore',
                status: 'resumed',
                createdAt: '2026-01-01T00:00:00.000Z',
                updatedAt: '2026-01-01T00:05:00.000Z',
            },
        ]);

        // Startup cleanup marked it failed in memory without changing updatedAt.
        expect(tm.getTask('cut-1')?.status).toBe('failed');
        // Disk still has the old resumed record (persistence mocked to noop).
        const synced = tm.syncTaskFromDisk('cut-1');
        expect(synced?.status).toBe('failed');
        expect(synced?.result?.error).toBe('Process terminated on app restart');
    });
});
