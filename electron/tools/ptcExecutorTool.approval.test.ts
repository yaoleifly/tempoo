/**
 * run_script's approval request carries isSubagent like Bash's: a
 * subagent's script is approved without a card (Decide /
 * approvalWithoutAsking skip metadata.isSubagent), so it cannot leave a
 * thread waiting on a card no row shows (issue #118).
 */
import { afterEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
    approval: vi.fn(),
    sandbox: vi.fn(),
}));
vi.mock('../tool-approval', () => ({ requestToolApproval: mocks.approval }));
vi.mock('../bunSandbox', () => ({ bunSandbox: { executeAndWait: mocks.sandbox } }));
vi.mock('../database-sqlite', () => ({ databaseService: { getSettings: () => null } }));

const { createPtcExecutorTool } = await import('./ptcExecutorTool');
const { toolHooksContext } = await import('./toolHooks');

type RunScript = { execute: (input: unknown, options: unknown) => Promise<unknown> };

function denied() {
    mocks.approval.mockResolvedValue({ requestId: 'r', approved: false, reason: 'denied', action: 'deny' });
}

afterEach(() => vi.clearAllMocks());

describe('run_script approval metadata', () => {
    it('marks a subagent run so its approval is skipped like its Bash calls', async () => {
        denied();
        const t = createPtcExecutorTool({}) as RunScript;
        await expect(
            toolHooksContext.runWithContext({ threadId: 'th', messageId: 'm', sessionId: 'subagent:run-1' }, () =>
                t.execute({ description: 'say hi', code: 'console.log(1)' }, { toolCallId: 'call-1' })
            )
        ).rejects.toThrow();
        expect(mocks.approval.mock.calls[0][0]).toMatchObject({
            source: 'ptc',
            threadId: 'th',
            metadata: { toolCallId: 'call-1', isSubagent: true },
        });
        expect(mocks.sandbox).not.toHaveBeenCalled();
    });

    it('marks a main-thread run as not a subagent so its card still asks', async () => {
        denied();
        const t = createPtcExecutorTool({}) as RunScript;
        await expect(
            toolHooksContext.runWithContext({ threadId: 'th', messageId: 'm' }, () =>
                t.execute({ description: 'say hi', code: 'console.log(1)' }, { toolCallId: 'call-2' })
            )
        ).rejects.toThrow();
        expect(mocks.approval.mock.calls[0][0].metadata).toMatchObject({ toolCallId: 'call-2', isSubagent: false });
    });
});
