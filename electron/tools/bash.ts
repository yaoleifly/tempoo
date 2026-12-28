import { tool, zodSchema } from 'ai';
import { z } from 'zod';
import { startBackgroundCommand, runForegroundCommand, type StreamCallback } from './shellManager';
import { clipOutputForModel } from './outputBudget';
import { getWorkspaceRoot, getWorkspaceHostId, coercedBoolean } from './utils';
import { bashCallEnv } from './bashCallEnv';
import { bashInput, BASH_MIN_TIMEOUT_MESSAGE, BASH_MIN_TIMEOUT_MS } from './bashInput';
import { getBashStreamingInfo } from './bashStreamingContext';
import { analyzeBashCommand, askOnlyForHighRisk, quickLocalAnalysis, skipsCardForRisk } from './bash-analyzer';
import { databaseService } from '../database-sqlite';
import { toolHooksContext } from './toolHooks';
import { decideWithoutAsking, requestToolApproval } from '../tool-approval';
import { ToolPermissionDeniedError } from './toolErrors';
import * as githubService from '../githubService';
import { applyRtkAsync, isRtkPrefixed, getRtkDbPath } from './rtkBridge';
import { tagNativeTool } from './nativeTool';
import { leadBashGate } from '../lead/gate';
import { additionalPathsForWorkspacePath } from '../projectFolders';

/**
 * Detect GitHub PR URLs in bash command output and auto-persist PR info to workspace.
 *
 * When the AI runs `gh pr create` via bash, the output contains a PR URL like:
 *   https://github.com/owner/repo/pull/123
 *
 * This function detects that URL, extracts the PR number, fetches the full PR info
 * from GitHub, and persists it to the workspace database — so the PR Panel can
 * immediately detect the PR without relying on polling or branch-based discovery.
 */
export async function detectAndPersistPRFromOutput(stdout: string, stderr: string, cwd: string, threadId?: string): Promise<void> {
    try {
        // Match GitHub PR URLs in both stdout and stderr
        // gh pr create outputs the URL to stdout on success
        const combinedOutput = `${stdout}\n${stderr}`;
        const prUrlPattern = /https:\/\/github\.com\/[^/]+\/[^/]+\/pull\/(\d+)/;
        const match = combinedOutput.match(prUrlPattern);

        if (!match) return;

        const prNumber = parseInt(match[1], 10);
        if (isNaN(prNumber)) return;

        // Get the thread context to find the workspace (a Go turn's native
        // Bash names its thread: it runs outside Node's tool context).
        const contextThreadId = threadId ?? toolHooksContext.getContext()?.threadId;
        if (!contextThreadId) {
            console.log('[Bash PR Detection] No thread context, skipping PR persistence');
            return;
        }

        const thread = databaseService.getThreadById(contextThreadId);
        if (!thread?.workspaceId) {
            console.log('[Bash PR Detection] No workspace for thread, skipping PR persistence');
            return;
        }

        const workspace = databaseService.getWorkspaceById(thread.workspaceId);
        if (!workspace?.isWorktree || !workspace.worktreeBranch) {
            console.log('[Bash PR Detection] Workspace is not a worktree, skipping PR persistence');
            return;
        }

        // Already has this PR stored
        if (workspace.prNumber === prNumber) {
            console.log(`[Bash PR Detection] PR #${prNumber} already stored for workspace ${workspace.id}`);
            return;
        }

        console.log(`[Bash PR Detection] Detected PR #${prNumber} in bash output, fetching PR info...`);

        // Fetch full PR info from GitHub
        const prInfo = await githubService.getPRStatus(cwd, prNumber);

        // Persist to workspace database
        databaseService.updateWorkspace(workspace.id, {
            prNumber: prInfo.number,
            prUrl: prInfo.url,
            prState: prInfo.state,
            prBaseBranch: prInfo.baseRefName,
        });

        console.log(`[Bash PR Detection] Successfully persisted PR #${prNumber} (${prInfo.state}) for workspace ${workspace.id}`);
    } catch (error) {
        // Non-critical: log and continue, don't break the bash tool
        console.error('[Bash PR Detection] Failed to detect/persist PR:', error);
    }
}

// The limit's name says its unit (postmortem 491). It was `timeout`, which
// models wrote in seconds as often as in milliseconds; bashInput still reads
// that name. A limit under a second is a slip of the unit, so it is refused
// with the unit spelled out instead of guessed at.
const bashInputSchema = z.preprocess(
    bashInput,
    z.object({
        command: z.string().min(1),
        description: z.string().min(1),
        timeout_ms: z
            .number()
            .int()
            .min(BASH_MIN_TIMEOUT_MS, BASH_MIN_TIMEOUT_MESSAGE)
            .max(600_000)
            .optional()
            .describe('Time limit in milliseconds, from 1000 (one second) to 600000 (ten minutes): two minutes is 120000.'),
        run_in_background: coercedBoolean().optional().default(false),
    })
);

const backgroundOutputSchema = z.object({
    bash_id: z.string(),
    command: z.string(),
    description: z.string().optional(),
    background: z.literal(true),
    startedAt: z.string(),
});

const foregroundOutputSchema = z.object({
    stdout: z.string(),
    stderr: z.string(),
    // Whether what the model just read is the whole of that stream. A clipped
    // output that claims to be complete is a false receipt — see outputBudget.ts.
    stdoutComplete: z.boolean(),
    stderrComplete: z.boolean(),
    exitCode: z.number(),
    durationMs: z.number(),
    timedOut: z.boolean(),
    cwd: z.string(),
    background: z.literal(false),
});

const bashOutputSchema = z.union([backgroundOutputSchema, foregroundOutputSchema]);

type PersistedApprovalDecision = {
    action: 'allow_once' | 'allow_always' | 'deny' | 'deny_with_reason';
    reason?: string;
    decidedAt: number;
};

function toPersistedApprovalDecision(approval: { action: PersistedApprovalDecision['action']; denyReason?: string }): PersistedApprovalDecision {
    return {
        action: approval.action,
        reason: approval.denyReason,
        decidedAt: Date.now(),
    };
}

/**
 * The Bash permission step: analyze the command and, when it needs it, ask the
 * user. Throws ToolPermissionDeniedError on a denial. Runs inside the tool's
 * context (thread, streaming); a Go turn's native Bash calls it through
 * /__alma_go/turn/bash (go-bridge(turns): native_bash.go). abortSignal is the
 * turn's: a Stop while the card waits takes the card down.
 */
export async function bashApprovalGate(command: string, cwd: string, toolCallId: string, abortSignal?: AbortSignal): Promise<void> {
    const streamingInfo = getBashStreamingInfo();
    const context = toolHooksContext.getContext();
    const isSubagentExecution = context?.sessionId?.startsWith('subagent:') === true;
    const approvalScope = {
        source: 'bash' as const,
        threadId: context?.threadId,
        metadata: { toolCallId, command, isSubagent: isSubagentExecution, source: context?.source },
    };
    // The analysis only decides whether to ask and how to phrase the question.
    // When nobody would be asked (auto-approve, a headless or channel run, an
    // Always Allow), it was a model call per command for nothing — and with a
    // slow tool model each one waited out its 10s timeout before the command ran.
    if ((await decideWithoutAsking({ ...approvalScope, title: '', message: '' }))?.approved) return;
    const bashAnalysis = await analyzeBashCommand(command, cwd, cwd ? additionalPathsForWorkspacePath(cwd) : []);
    console.log(`[Bash] Analysis complete: needsPermission=${bashAnalysis.needsPermission}, riskLevel=${bashAnalysis.riskLevel}`);
    if (bashAnalysis.needsPermission && !skipsCardForRisk(bashAnalysis, askOnlyForHighRisk())) {
        streamingInfo?.onPartUpdate(toolCallId, -1, {
            state: 'approval-requested',
        });

        const riskLabel = bashAnalysis.riskLevel.toUpperCase();
        const approvalMessage = [
            bashAnalysis.description || 'This Bash command may have side effects.',
            '',
            'Command:',
            command,
            '',
            `Risk level: ${riskLabel}`,
            bashAnalysis.mightModifyFiles ? 'This command may modify files.' : undefined,
        ]
            .filter(Boolean)
            .join('\n');

        const approval = await requestToolApproval({
            source: 'bash',
            title: 'Allow Bash Command?',
            message: approvalMessage,
            confirmLabel: 'Allow',
            cancelLabel: 'Deny',
            type: bashAnalysis.riskLevel === 'high' ? 'danger' : 'warning',
            threadId: approvalScope.threadId,
            // Why the card asks, for clients that show it apart from the
            // command: the tool model's description ('model'), a local rule
            // for risky commands ('rule'), or no check at all ('unchecked':
            // no tool model, or its analysis failed).
            metadata: {
                ...approvalScope.metadata,
                riskLevel: bashAnalysis.riskLevel,
                description: bashAnalysis.description,
                mightModifyFiles: bashAnalysis.mightModifyFiles,
                basis: bashAnalysis.byModel ? 'model' : quickLocalAnalysis(command, cwd) ? 'rule' : 'unchecked',
            },
            abortSignal,
        });

        if (!approval.approved) {
            const approvalDecision = toPersistedApprovalDecision(approval);
            const denialMessage =
                approval.reason === 'timeout'
                    ? '[Bash Permission] Approval timed out. Command denied automatically.'
                    : approval.reason === 'no-window'
                      ? '[Bash Permission] No active window available for approval. Command denied automatically.'
                      : approval.denyReason
                        ? `[Bash Permission] Command denied by user: ${approval.denyReason}`
                        : '[Bash Permission] Command denied by user.';

            streamingInfo?.onPartUpdate(toolCallId, -1, {
                state: 'permission-denied',
                errorText: denialMessage,
                approvalDecision,
            });
            streamingInfo?.onStream(toolCallId, -1, {
                stderr: `${denialMessage}\n`,
            });

            throw new ToolPermissionDeniedError(denialMessage);
        }

        const approvalDecision = toPersistedApprovalDecision(approval);
        streamingInfo?.onPartUpdate(toolCallId, -1, {
            state: 'approval-responded',
            approvalDecision,
        });
    }
}

/**
 * Auto-promote foreground commands to background after this many ms.
 *
 * This is a rescue for a command that turned out to be long-running when
 * nobody said it would be — it applies ONLY when the caller left `timeout_ms`
 * unset. An explicit `timeout_ms` is the caller stating how long it is willing to
 * block, so promoting at 60s contradicts the request it just made: the command
 * comes back "still running" after 60s of a 150s budget, the caller polls a
 * shell that is no longer doing the waiting for it, and a deliberate wait
 * becomes a no-op that costs a turn. (Observed: an agent trying to wait out its
 * own long search with `sleep 90`/`sleep 120` got each one promoted at 60s and
 * spent the rest of its budget polling sleeps.)
 */
const AUTO_PROMOTE_MS = 60_000;

/**
 * How long an auto-promoted command may run in all. Nobody asked for it to
 * run in the background, so it keeps the longest foreground budget (600s)
 * instead of running unbounded: a `grep -r` over a OneDrive folder, promoted
 * by a scheduled task that then finished its turn, went on for 10+ minutes
 * pulling online-only files down (Discord: 烟尘锁清秋). Long work asks for
 * run_in_background, which stays unbounded.
 */
const AUTO_PROMOTED_MAX_MS = 600_000;

/** Default deadline for FOREGROUND commands only (background shells are unbounded unless told otherwise). */
const DEFAULT_FOREGROUND_TIMEOUT_MS = 120_000;

export const bashTool = tagNativeTool(
    tool({
        description:
            'Execute bash commands inside the workspace. Supports foreground execution and background shells retrievable via BashOutput. ' +
            'A foreground command with an explicit `timeout_ms` blocks for up to that many milliseconds (max 600000) and comes back `timedOut: true` if it ' +
            'overruns — so pass `timeout_ms` when you want to keep a command in the foreground for that duration. ' +
            'With no `timeout_ms` it gets a 120s deadline but is moved to a background shell if it is still running after 60s, and you then ' +
            'wait using BashOutput (default blocking read, bounded to 30s), not rapid polling or TaskOutput. Background shells (run_in_background) have NO default timeout — pass `timeout_ms` only to bound them. ' +
            'To create or change a file, use Write or Edit, not a python/sed/perl/echo/heredoc command: only their changes reach the thread\'s diff, file history and review.',
        inputSchema: zodSchema(bashInputSchema),
        outputSchema: zodSchema(bashOutputSchema),
        execute: async ({ command, description, timeout_ms, run_in_background = false }, options) => {
            // Foreground keeps the 120s default; a BACKGROUND shell exists precisely
            // because the work is long, so it gets no implicit deadline — the old
            // shared default marked every >120s background task timedOut/failed even
            // though it kept running to success (user report, 0.4.13 Windows).
            const explicitTimeout = typeof timeout_ms === 'number' && timeout_ms > 0 ? timeout_ms : undefined;
            const foregroundTimeout = explicitTimeout ?? DEFAULT_FOREGROUND_TIMEOUT_MS;
            // Get the tool call ID from options
            const toolCallId = (options as { toolCallId?: string })?.toolCallId || `bash-${Date.now()}`;
            // Abort = the caller is gone (Stop, or the run_script sandbox that issued
            // this nested call was killed at its timeout). MUST kill the process tree —
            // ignoring it leaks side effects that land after the UI reported failure.
            const abortSignal = (options as { abortSignal?: AbortSignal })?.abortSignal;

            // Get the current workspace root (from AsyncLocalStorage context)
            const cwd = getWorkspaceRoot();
            console.log('[Bash] cwd:', cwd, 'command:', command.substring(0, 200));

            const streamingInfo = getBashStreamingInfo();
            if (!streamingInfo) {
                console.warn(`[Bash] No streaming context available for toolCallId=${toolCallId} — stdout/stderr will not be streamed to frontend`);
            }
            const context = toolHooksContext.getContext();
            const isSubagentExecution = context?.sessionId?.startsWith('subagent:') === true;

            console.log(
                `[Bash] Execute started: toolCallId=${toolCallId}, hasStreamingInfo=${!!streamingInfo}, hasContext=${!!context}, timeout=${explicitTimeout ?? '(default)'}`
            );

            // A lead chat directs threads; its own shell only runs `alma` and text filters (docs/lead.md).
            if (!isSubagentExecution) {
                const leadDenial = leadBashGate(context?.threadId, command);
                if (leadDenial) throw new ToolPermissionDeniedError(leadDenial);
            }

            await bashApprovalGate(command, cwd, toolCallId, abortSignal);

            // Only top-level (non-subagent) shells resume their thread on completion; a
            // subagent's background shell is transient and surfaced via TaskOutput instead.
            const resumeThreadId = isSubagentExecution ? undefined : context?.threadId;

            if (run_in_background) {
                const snapshot = await startBackgroundCommand(command, description, explicitTimeout, resumeThreadId, bashCallEnv());
                return {
                    bash_id: snapshot.id,
                    command: snapshot.command,
                    description: snapshot.description,
                    background: true,
                    startedAt: snapshot.startedAt,
                    status: 'running',
                    completed: false,
                    notice:
                        `Started in the background — it is RUNNING and has NOT finished. ` +
                        `Do not report it as complete; use BashOutput with bash_id="${snapshot.id}" to wait for its output and confirm it has exited. ` +
                        `BashOutput waits up to 30s by default; use block=false only for progress checks. Do not rapidly poll or use TaskOutput for a shell. ` +
                        `If no other work remains, you may end the turn; completion will resume this thread.`,
                };
            }

            // Create throttled streaming callback (50ms interval) to avoid WebSocket overload
            let throttleBuffer = { stdout: '', stderr: '' };
            let throttleTimeout: NodeJS.Timeout | null = null;
            const THROTTLE_INTERVAL = 50; // ms

            const flushBuffer = () => {
                if (throttleBuffer.stdout || throttleBuffer.stderr) {
                    // Get current parts count to determine partIndex
                    // Since we don't have direct access to parts array, we pass -1 and let server handle it
                    streamingInfo?.onStream(toolCallId, -1, {
                        stdout: throttleBuffer.stdout || undefined,
                        stderr: throttleBuffer.stderr || undefined,
                    });
                    throttleBuffer = { stdout: '', stderr: '' };
                }
                throttleTimeout = null;
            };

            const onStream: StreamCallback | undefined = streamingInfo
                ? chunk => {
                      if (chunk.stdout) throttleBuffer.stdout += chunk.stdout;
                      if (chunk.stderr) throttleBuffer.stderr += chunk.stderr;

                      // Set up throttled flush if not already scheduled
                      if (!throttleTimeout) {
                          throttleTimeout = setTimeout(flushBuffer, THROTTLE_INTERVAL);
                      }
                  }
                : undefined;

            try {
                const envExtra: Record<string, string> = { ...bashCallEnv() };
                if (context?.threadId) {
                    envExtra.ALMA_THREAD_ID = context.threadId;
                    // Expose the in-flight assistant message + this tool call so
                    // `alma send photo` can splice the image INTO the current message
                    // (as an inline part right after this bash call) instead of
                    // appending a brand-new assistant bubble after it.
                    if (context.messageId) envExtra.ALMA_MESSAGE_ID = context.messageId;
                    if (toolCallId) envExtra.ALMA_TOOL_CALL_ID = toolCallId;
                    // Inject chat ID so skills can send files/photos to the current chat.
                    // Not when the user sent the turn in the app (it names no source):
                    // the thread may be a channel's all the same, and what the turn
                    // sends belongs in the conversation (Discord: fan).
                    if (context.source) try {
                        const { channelMappingService } = await import('../channels/channel-mapping');
                        const mapping = channelMappingService.getMappingByThreadId(context.threadId);
                        // A plugin's chat by its whole address, as `alma send` takes it (#512).
                        if (mapping?.chatId) envExtra.ALMA_CHAT_ID = mapping.platform.startsWith('plugin:') ? `${mapping.platform}/${mapping.chatId}` : mapping.chatId;
                    } catch {
                        /* ignore mapping lookup errors */
                    }
                }
                const effectiveCommand = await applyRtkAsync(command);
                // Tell RTK to use Alma's own tracking database so stats stay separate
                if (effectiveCommand !== command || isRtkPrefixed(effectiveCommand)) {
                    envExtra.RTK_DB_PATH = getRtkDbPath();
                }
                console.log(`[Bash] Starting foreground command: toolCallId=${toolCallId}, hasOnStream=${!!onStream}, timeout=${foregroundTimeout}`);
                const result = await runForegroundCommand(effectiveCommand, foregroundTimeout, onStream, {
                    env: envExtra,
                    // Only rescue commands nobody bounded; an explicit timeout is a
                    // deadline the caller chose and gets honoured in the foreground.
                    autoPromoteMs: explicitTimeout === undefined ? AUTO_PROMOTE_MS : undefined,
                    originThreadId: resumeThreadId,
                    steerThreadId: resumeThreadId,
                    abortSignal,
                    // Drop the implicit 120s foreground deadline when promoting an
                    // unbounded command; an explicit timeout keeps its remaining budget.
                    dropTimeoutOnPromote: explicitTimeout === undefined,
                    promotedMaxMs: explicitTimeout === undefined ? AUTO_PROMOTED_MAX_MS : undefined,
                    // (a solver, a sleep, a quiet build) as an interactive hang.
                    disableStallGuard: explicitTimeout !== undefined,
                });
                const exitInfo = 'exitCode' in result ? `exitCode=${result.exitCode}` : 'promoted';
                const durInfo = 'durationMs' in result ? `${result.durationMs}ms` : 'N/A';
                console.log(`[Bash] Command completed: toolCallId=${toolCallId}, ${exitInfo}, duration=${durInfo}`);

                // Flush any remaining buffered output
                if (throttleTimeout) {
                    clearTimeout(throttleTimeout);
                    flushBuffer();
                }

                // If the command was auto-promoted to background, return background result.
                // CRITICAL: the command is STILL RUNNING — say so explicitly, otherwise the
                // model reads `background: true` and prematurely tells the user it finished
                // (the process then exits later and fires a redundant "background task finished"
                // system-note). The status/notice below make the not-done state unmissable.
                if ('promoted' in result) {
                    const notice = result.promotedBySteer
                        ? `The user sent a new message while this command was running, so it was moved to the background to let you read and respond to the user now. ` +
                          `It is STILL RUNNING (bash_id="${result.snapshot.id}") and has NOT finished — do NOT tell the user it completed. ` +
                          `Read the user's new message first; if you need to stop this command call KillShell(shell_id="${result.snapshot.id}"), or call BashOutput(bash_id="${result.snapshot.id}") later to check its output.`
                        : `This command was not given a \`timeout_ms\`, exceeded ${Math.round(AUTO_PROMOTE_MS / 1000)}s, and was automatically moved to the background. ` +
                          `It is STILL RUNNING and has NOT finished — do NOT tell the user it completed. ` +
                          `It is stopped once it has run ${Math.round(AUTO_PROMOTED_MAX_MS / 60_000)} minutes in all; work that needs longer belongs in run_in_background. ` +
                          `Wait using BashOutput with bash_id="${result.snapshot.id}" (default bounded blocking read, not rapid polling or TaskOutput) to read its output and confirm it has exited; ` +
                          `only report completion once BashOutput shows the process has actually exited. ` +
                          `To block until it is done instead of polling, run a waiting command WITH an explicit \`timeout_ms\` — an explicit limit is honoured in the foreground and is not promoted.`;
                    return {
                        bash_id: result.snapshot.id,
                        command: result.snapshot.command,
                        description: result.snapshot.description,
                        background: true,
                        startedAt: result.snapshot.startedAt,
                        status: 'running',
                        completed: false,
                        notice,
                    };
                }

                // Detect and persist PR info if the command created a GitHub PR
                // This runs asynchronously in the background — fire and forget
                // (skipped for remote workspaces: gh runs locally against a local cwd)
                if (result.exitCode === 0 && !getWorkspaceHostId()) {
                    detectAndPersistPRFromOutput(result.stdout, result.stderr, cwd).catch(() => {
                        // Silently ignore — PR detection is non-critical
                    });
                }

                // The foreground buffer is unbounded: whatever the command printed is
                // all here, and before this clip all of it went straight into the
                // prompt. One `cargo test` or one accidental binary cat could add
                // 100k+ tokens to every subsequent turn of the thread. Clip to a
                // budget, keep head and tail, and say so -- a clipped output that
                // reports itself complete is a false receipt. See outputBudget.ts.
                const stdout = clipOutputForModel(result.stdout);
                const stderr = clipOutputForModel(result.stderr);

                return {
                    stdout: stdout.text,
                    stderr: stderr.text,
                    stdoutComplete: stdout.elided === 0,
                    stderrComplete: stderr.elided === 0,
                    exitCode: result.exitCode,
                    durationMs: result.durationMs,
                    timedOut: result.timedOut,
                    cwd,
                    background: false,
                };
            } finally {
                // Ensure timeout is cleared on any exit path
                if (throttleTimeout) {
                    clearTimeout(throttleTimeout);
                }
            }
        },
    }),
    'Bash'
); // go-bridge(turns): native_bash.go (local workspaces, bash shell, no stored secrets)
