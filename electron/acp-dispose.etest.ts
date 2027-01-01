/**
 * The leak these tests exist for: on Windows, ACP left "多个线程和 nodes 存活,
 * 内存爆炸" — agent processes accumulating until the machine ran out of memory.
 *
 * Two causes, both covered here. Alma sets `persistSession: true`, and the
 * provider's `cleanup()` starts with `if (persistSession) return;` — so every
 * teardown path was a no-op. And even a real `.kill()` only reaches the direct
 * child, which on Windows is the `npx` / `.cmd` wrapper, not the node process
 * doing the work.
 */
import { describe, it, expect, vi } from 'vitest';
import { planAcpKill, disposeAcpProvider, descendantsOf, parsePsTable, acpAgentPid } from './acp-dispose';

const noTable = () => [];

describe('planAcpKill', () => {
    it('takes the whole tree on Windows — the wrapper is not the agent', () => {
        expect(planAcpKill('win32', 4321)).toEqual({ command: 'taskkill', args: ['/pid', '4321', '/T', '/F'] });
    });

    it('leaves POSIX to the provider signal', () => {
        expect(planAcpKill('darwin', 4321)).toBeNull();
        expect(planAcpKill('linux', 4321)).toBeNull();
    });

    it('plans nothing without a usable pid', () => {
        expect(planAcpKill('win32', undefined)).toBeNull();
        expect(planAcpKill('win32', null)).toBeNull();
        expect(planAcpKill('win32', 0)).toBeNull();
        expect(planAcpKill('win32', -1)).toBeNull();
    });
});

describe('disposeAcpProvider', () => {
    function fakeProvider(pid?: number) {
        const calls: string[] = [];
        return {
            calls,
            provider: {
                agentProcess: pid === undefined ? null : { pid },
                cleanup: () => calls.push('cleanup'),
                forceCleanup: () => calls.push('forceCleanup'),
            },
        };
    }

    it('uses forceCleanup — cleanup() is the one that respects persistSession and does nothing', () => {
        const { calls, provider } = fakeProvider(11);
        disposeAcpProvider(provider, { platform: 'darwin', graceMs: 0, listProcesses: noTable });
        expect(calls).toEqual(['forceCleanup']);
        expect(calls).not.toContain('cleanup');
    });

    it('falls back to cleanup only when forceCleanup is absent', () => {
        const calls: string[] = [];
        disposeAcpProvider({ cleanup: () => calls.push('cleanup') }, { platform: 'darwin', graceMs: 0, listProcesses: noTable });
        expect(calls).toEqual(['cleanup']);
    });

    it('reads the pid BEFORE forceCleanup, which nulls agentProcess', () => {
        const run = vi.fn();
        const provider = {
            agentProcess: { pid: 4321 } as { pid: number } | null,
            forceCleanup() {
                provider.agentProcess = null;
            },
        };
        disposeAcpProvider(provider, { platform: 'win32', run, graceMs: 0 });
        expect(run).toHaveBeenCalledWith({ command: 'taskkill', args: ['/pid', '4321', '/T', '/F'] });
    });

    it('Windows: taskkill goes before forceCleanup, which ends the wrapper it starts from', () => {
        const order: string[] = [];
        const provider = { agentProcess: { pid: 4321 }, forceCleanup: () => order.push('cleanup') };
        disposeAcpProvider(provider, { platform: 'win32', run: () => order.push('taskkill'), graceMs: 0 });
        expect(order).toEqual(['taskkill', 'cleanup']);
    });

    it('still kills the tree when forceCleanup throws — teardown runs on quit paths', () => {
        const run = vi.fn();
        const provider = {
            agentProcess: { pid: 99 },
            forceCleanup() {
                throw new Error('connection already closed');
            },
        };
        expect(() => disposeAcpProvider(provider, { platform: 'win32', run, graceMs: 0 })).not.toThrow();
        expect(run).toHaveBeenCalledOnce();
    });

    it('survives a provider that is null or has no teardown at all', () => {
        expect(() => disposeAcpProvider(null, { graceMs: 0 })).not.toThrow();
        expect(() => disposeAcpProvider({}, { graceMs: 0 })).not.toThrow();
    });

    it('escalates to SIGKILL on POSIX only after the grace period', async () => {
        vi.useFakeTimers();
        try {
            const signal = vi.fn();
            disposeAcpProvider({ agentProcess: { pid: 77 }, forceCleanup: () => {} }, { platform: 'darwin', signal, graceMs: 2000, listProcesses: noTable });
            expect(signal).not.toHaveBeenCalled();
            vi.advanceTimersByTime(2000);
            expect(signal).toHaveBeenCalledWith(77, 'SIGKILL');
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not SIGKILL a process that has already gone', () => {
        vi.useFakeTimers();
        try {
            const signal = vi.fn(() => {
                const err = new Error('no such process') as NodeJS.ErrnoException;
                err.code = 'ESRCH';
                throw err;
            });
            disposeAcpProvider({ agentProcess: { pid: 78 }, forceCleanup: () => {} }, { platform: 'darwin', signal, graceMs: 10, listProcesses: noTable });
            expect(() => vi.advanceTimersByTime(10)).not.toThrow();
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not double-kill on Windows: the tree kill replaces the SIGKILL follow-up', () => {
        vi.useFakeTimers();
        try {
            const signal = vi.fn();
            const run = vi.fn();
            disposeAcpProvider({ agentProcess: { pid: 5 }, forceCleanup: () => {} }, { platform: 'win32', run, signal, graceMs: 2000 });
            vi.advanceTimersByTime(5000);
            expect(run).toHaveBeenCalledOnce();
            expect(signal).not.toHaveBeenCalled();
        } finally {
            vi.useRealTimers();
        }
    });
});

/**
 * codex-acp (Discord: jplay0647): `npm exec codex-acp` → `codex-acp` →
 * `codex app-server` → 4×node_repl + code-mode-host survived every teardown and
 * were orphaned on quit. The pid lived on provider.model, where nothing looked,
 * and SIGTERM to the npm wrapper never reached the rest of the tree.
 */
describe('POSIX tree kill', () => {
    // 1 (launchd) → 500 (Alma) → 600 npm exec → 601 codex-acp → 602 codex app-server → 603..606 node_repl, 607 code-mode-host
    const table = [
        { pid: 500, ppid: 1 },
        { pid: 600, ppid: 500 },
        { pid: 601, ppid: 600 },
        { pid: 602, ppid: 601 },
        { pid: 603, ppid: 602 },
        { pid: 604, ppid: 602 },
        { pid: 605, ppid: 602 },
        { pid: 606, ppid: 602 },
        { pid: 607, ppid: 602 },
        { pid: 700, ppid: 500 }, // a sibling (another agent): untouched
    ];

    /** The real shape: ACPProvider → model (ACPLanguageModel) → agentProcess. */
    function realShapedProvider(pid: number) {
        const model = {
            agentProcess: { pid } as { pid: number } | null,
            forceCleanup: vi.fn(() => {
                model.agentProcess = null;
            }),
            cleanup: vi.fn(), // persistSession no-op — must not be the one called
        };
        return { model, cleanup: vi.fn(() => model.forceCleanup()) };
    }

    it('parses ps output and walks only the agent subtree', () => {
        expect(parsePsTable('  600   500\n  601 600\nPID PPID\n\n')).toEqual([
            { pid: 600, ppid: 500 },
            { pid: 601, ppid: 600 },
        ]);
        expect(descendantsOf(600, table)).toEqual([601, 602, 603, 604, 605, 606, 607]);
        expect(descendantsOf(999, table)).toEqual([]);
    });

    it('finds the pid on provider.model, where acp-ai-provider keeps it', () => {
        expect(acpAgentPid(realShapedProvider(600))).toBe(600);
        expect(acpAgentPid({ agentProcess: { pid: 9 } })).toBe(9);
        expect(acpAgentPid({ model: { agentProcess: null } })).toBeUndefined();
    });

    it('SIGTERMs every descendant, read before the wrapper dies, then SIGKILLs the survivors', () => {
        vi.useFakeTimers();
        try {
            const provider = realShapedProvider(600);
            const signal = vi.fn();
            const listProcesses = vi.fn(() => {
                // Read while the wrapper is still alive.
                expect(provider.model.forceCleanup).not.toHaveBeenCalled();
                return table;
            });
            disposeAcpProvider(provider, { platform: 'darwin', signal, listProcesses, graceMs: 2000 });
            expect(provider.model.forceCleanup).toHaveBeenCalledOnce();
            expect(provider.model.cleanup).not.toHaveBeenCalled();
            const termed = signal.mock.calls.filter(c => c[1] === 'SIGTERM').map(c => c[0]);
            expect(termed).toEqual([601, 602, 603, 604, 605, 606, 607]);
            vi.advanceTimersByTime(2000);
            const killed = signal.mock.calls.filter(c => c[1] === 'SIGKILL').map(c => c[0]);
            expect(killed).toEqual([600, 601, 602, 603, 604, 605, 606, 607]);
            expect(signal.mock.calls.map(c => c[0])).not.toContain(700);
            expect(signal.mock.calls.map(c => c[0])).not.toContain(500);
        } finally {
            vi.useRealTimers();
        }
    });

    it('on quit (immediate) SIGKILLs the whole tree at once — no later tick is coming', () => {
        vi.useFakeTimers();
        try {
            const signal = vi.fn();
            disposeAcpProvider(realShapedProvider(600), { platform: 'darwin', signal, listProcesses: () => table, immediate: true });
            expect(signal.mock.calls).toEqual([600, 601, 602, 603, 604, 605, 606, 607].map(pid => [pid, 'SIGKILL']));
            vi.advanceTimersByTime(10_000);
            expect(signal).toHaveBeenCalledTimes(8);
        } finally {
            vi.useRealTimers();
        }
    });

    it('Windows gets the taskkill /T for the pid found on provider.model', () => {
        const run = vi.fn();
        disposeAcpProvider(realShapedProvider(4321), { platform: 'win32', run, graceMs: 0 });
        expect(run).toHaveBeenCalledWith({ command: 'taskkill', args: ['/pid', '4321', '/T', '/F'] });
    });
});
