/**
 * Programmatic Tool Calling (PTC) — the `run_script` executor tool.
 *
 * This is the single, provider-agnostic primitive that brings PTC to EVERY model
 * (OpenAI, Gemini, Anthropic, plugins). The model writes a short JS/TS program;
 * it runs in the Bun sandbox and calls Alma's other tools as functions via the
 * loopback invoke endpoint (skill-first: the same path `alma tool call` uses).
 * Only what the program prints to stdout returns to the model — intermediate
 * tool results stay in the sandbox, so large/iterative tool workflows cost a
 * fraction of the tokens and latency of round-tripping each call through the model.
 *
 * Security: `run_script` requests approval once (showing the code), exactly like
 * the Bash tool, and is auto-approved when `security.autoApproveToolRequests` is
 * on. Nested tool calls still flow through each tool's own `execute` (so e.g. a
 * dangerous Bash call made from inside the sandbox is still gated by Bash).
 */

import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { tool, zodSchema } from 'ai';
import { z } from 'zod';
import { bunSandbox } from '../bunSandbox';
import { ptcSessionManager, type PtcToolCallRecord } from './ptcSession';
import { ptcStats } from './ptcStats';
import { getWorkspaceRoot, getWorkspaceHostId } from './utils';
import { serializeForUiPreview } from './ptcResultShaping';
import { toolHooksContext, wrapToolsWithHooks } from './toolHooks';
import { spillOverflow } from './overflowStore';
import { requestToolApproval } from '../tool-approval';
import { ToolPermissionDeniedError } from './toolErrors';
import { estimateTokensFromText } from '../token-counter';
import { databaseService } from '../database-sqlite';
import { tagNativeTool } from './nativeTool';

// ESM: derive __dirname (electron main is "type": "module")
const __ptcDirname = path.dirname(fileURLToPath(import.meta.url));

// Tools that make no sense to call from inside the sandbox (UI-only, meta, or
// the executor itself). Everything else the conversation has access to is callable.
// Tools that must NOT be callable from inside run_script. Beyond meta/UI tools,
// this excludes tools whose value IS their live observability — Task spawns a
// subagent that must render in the UI tree with its own streaming; wrapping it in
// run_script hides all of that and saves no tokens (a single heavy call has
// nothing to aggregate). The model should call these directly.
const PTC_TOOL_DENYLIST = new Set(['run_script', 'ToolSearch', 'widgetReadme', 'widgetRenderer', 'pieChart', 'barChart', 'Task', 'AttemptCompletion']);

/**
 * Is this tool DELIBERATELY withheld from run_script? Only these tools should get
 * the "call it directly" error — a tool that is merely absent from a session's
 * snapshot (not selected this turn, or registered after the turn started) is a
 * different situation and must not be reported with that message.
 */
export function isPtcDenylisted(name: string): boolean {
    return PTC_TOOL_DENYLIST.has(name);
}

export const runScriptInputSchema = z.object({
    description: z
        .string()
        .min(1)
        .describe(
            'REQUIRED. A short human-readable summary (≤8 words, in the user\'s language) of what this script does, e.g. "统计代码库里各关键词的出现次数". Shown as the tool-call header in the UI — write it FIRST, before `code`. Do NOT paste code here.'
        ),
    code: z
        .string()
        .min(1)
        .describe(
            'A self-contained JS/TS program. Call tools with `await almaTool("toolName", {args})`. console.log ONLY the final result you need — intermediate tool output stays in the sandbox and is not shown to you. Do NOT use this to wrap a SINGLE tool call: that saves no tokens and hides the call from the UI — call that tool directly instead. Use run_script only when you genuinely loop/filter/aggregate/chain multiple calls.'
        ),
    language: z.enum(['typescript', 'javascript']).optional().describe('Defaults to typescript.'),
    timeout_ms: z.number().int().positive().max(600_000).optional().describe('Max run time. Defaults to 120000.'),
});

export interface PtcExecutorOptions {
    apiBaseUrl?: string;
    almaBin?: string;
}

// ---------------------------------------------------------------------------
// Shared PTC wiring — ONE injection path for every tool-set assembler (the
// main conversation in server.ts AND subagents in agentExecutor.ts). Before
// this existed, subagents never received run_script: a subagent that loaded
// the programmatic-tools skill was taught the tool but not given it, and
// improvised nonsense like `alma run_script <file>` through Bash.
// ---------------------------------------------------------------------------

let ptcApiBaseUrl: string | null = null;

/** Called by the API server once its port is known (dev falls back to 23002). */
export function setPtcApiBaseUrl(url: string): void {
    ptcApiBaseUrl = url;
}

export function getPtcApiBaseUrl(): string {
    return ptcApiBaseUrl || process.env.ALMA_API_URL || 'http://localhost:23001';
}

/**
 * Whether Programmatic Tool Calling (the `run_script` executor) is enabled.
 * Controlled by settings.advanced.programmaticToolCalling; defaults to ON.
 */
export function isPtcEnabled(): boolean {
    try {
        const row = databaseService.getSettings();
        if (!row?.settingsData) return true;
        const parsed = JSON.parse(row.settingsData);
        return parsed?.advanced?.programmaticToolCalling !== false;
    } catch {
        return true;
    }
}

/**
 * Inject the `run_script` PTC executor into a resolved tool map (in place),
 * closing over the sibling tools it may call. No-op when PTC is disabled or
 * there are no other tools worth orchestrating.
 */
export function injectPtcExecutor(tools: Record<string, unknown>, apiBaseUrl?: string): void {
    if (!isPtcEnabled()) return;
    if (tools.run_script) return;
    if (Object.keys(tools).length === 0) return;
    try {
        const created = createPtcExecutorTool({ ...tools }, { apiBaseUrl: apiBaseUrl || getPtcApiBaseUrl() });
        // run_script is injected AFTER the tool map has been hook-wrapped, at
        // every call site — so without wrapping here it bypassed toolHooks
        // entirely: no cleanToolResult, no overflow spill, no redaction. That is
        // how a 116M-char stderr sailed VERBATIM into the provider request
        // (OpenAI's 10MB per-field limit rejected it) while storage showed the
        // 50k fallback truncation (user's DB-level trace).
        const wrapped = wrapToolsWithHooks({ run_script: created });
        tools.run_script = wrapped.run_script;
    } catch (err) {
        console.error('[PTC] Failed to create run_script executor:', err);
    }
}

function resolveAlmaBin(explicit?: string): string {
    if (explicit && fs.existsSync(explicit)) return explicit;
    const candidates = [
        explicit,
        process.env.ALMA_BIN,
        path.join(process.cwd(), 'bin', 'alma'),
        path.join(__ptcDirname, '..', '..', 'bin', 'alma'),
        path.join(__ptcDirname, '..', '..', '..', 'bin', 'alma'),
    ].filter(Boolean) as string[];
    for (const c of candidates) {
        try {
            if (fs.existsSync(c)) return c;
        } catch {
            /* ignore */
        }
    }
    return 'alma';
}

/**
 * Build the preamble injected before the model's code. It defines the helpers the
 * sandboxed program uses to reach Alma's tools.
 */
function buildPreamble(): string {
    return `// ===== Alma PTC preamble (injected) =====
import { execSync as __almaExec } from 'node:child_process';
const __ALMA_API = process.env.ALMA_API_URL || 'http://localhost:23001';
const __PTC_SESSION = process.env.ALMA_PTC_SESSION || '';
const __PTC_TOKEN = process.env.ALMA_PTC_TOKEN || '';
const __ALMA_BIN = process.env.ALMA_BIN || 'alma';

/** Call an Alma tool by name. Returns its (already cleaned) result. */
async function almaTool(name, args = {}) {
  const resp = await fetch(__ALMA_API + '/api/tools/invoke', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ name, args, session: __PTC_SESSION, token: __PTC_TOKEN }),
  });
  let data = null;
  try { data = await resp.json(); } catch (_) {}
  if (!resp.ok || !data || data.error) {
    throw new Error('almaTool(' + name + ') failed: ' + ((data && data.error) || ('HTTP ' + resp.status)));
  }
  return data.result;
}

/** Discover the tools you can call. Returns an array of { name, description, inputSchema }. */
async function listTools() {
  const url = __ALMA_API + '/api/tools/list?session=' + encodeURIComponent(__PTC_SESSION) + '&token=' + encodeURIComponent(__PTC_TOKEN);
  const resp = await fetch(url);
  const data = await resp.json();
  if (!resp.ok || (data && data.error)) {
    throw new Error('listTools() failed: ' + ((data && data.error) || ('HTTP ' + resp.status)));
  }
  // The endpoint wraps the list in { tools: [...] }; return the array directly so
  // callers can do listTools().find(...)/.map(...) as the name implies.
  return Array.isArray(data) ? data : (data && data.tools) || [];
}

/** Run a shell command and return its stdout (string). */
function sh(cmd, opts = {}) {
  return __almaExec(cmd, { encoding: 'utf8', env: process.env, maxBuffer: 64 * 1024 * 1024, ...opts });
}

/** Run an \`alma\` CLI subcommand, e.g. alma('tool list'). Returns stdout. */
function alma(subcmd) {
  return sh(__ALMA_BIN + ' ' + subcmd);
}

globalThis.almaTool = almaTool;
globalThis.listTools = listTools;
globalThis.sh = sh;
globalThis.alma = alma;
// ===== end preamble =====
`;
}

function buildDescription(toolNames: string[]): string {
    const names = toolNames.filter(n => !PTC_TOOL_DENYLIST.has(n));
    const preview = names.slice(0, 60).join(', ');
    const more = names.length > 60 ? `, …(+${names.length - 60} more — use await listTools())` : '';
    return [
        'Run a short JS/TS program in a sandbox that can call your other tools as functions. Use this instead of calling tools one-by-one when you need to: loop over many items, filter/aggregate large tool results, chain dependent calls, or stop early — it is far cheaper and faster because intermediate tool results stay in the sandbox and never enter your context.',
        'Do NOT use this to make a single tool call: wrapping one almaTool(...) saves no tokens and hides the call from the UI — call that tool directly. Task and AttemptCompletion are not available here on purpose; call them directly.',
        '',
        'Inside the program you have:',
        '  • await almaTool(name, argsObject) → call any available tool, returns its result',
        '  • await listTools() → array of { name, description, inputSchema } for the tools you can call',
        '  • sh(cmd) → run a shell command, returns stdout',
        '  • alma(subcmd) → run the `alma` CLI, e.g. alma("browser tabs")',
        '',
        'CRITICAL: console.log ONLY the final answer/data you actually need. Everything you print is returned to you; everything else is discarded. Do the filtering/aggregation in code.',
        'stdout returned to you is capped (~16k chars); anything longer is truncated and the FULL text saved to a file whose path appears in the truncation marker (read it with Read/grep). For genuinely large results, write them to a file yourself and print the path instead of dumping the content.',
        "Always pass a short `description` (≤8 words, user's language) of what the script does — it is shown as the tool-call header in the UI.",
        '',
        `Callable tools: ${preview}${more}`,
        '',
        'Example:',
        '  const ids = ["a","b","c"];',
        '  const out = [];',
        '  for (const id of ids) {',
        '    const r = await almaTool("Read", { file_path: `/tmp/${id}.json` });',
        '    if (r.includes("ERROR")) out.push(id);',
        '  }',
        '  console.log(JSON.stringify(out));',
    ].join('\n');
}

/**
 * go-bridge(turns): what a run_script's closure holds, for a Go turn that runs
 * the tool itself (server-go/internal/turns/native_runscript.go). Go asks for
 * approval, runs the sandbox and shapes the result; Node keeps the session the
 * sandbox's almaTool() calls go through (/api/tools/invoke), as below.
 */
export const PTC_EXECUTOR = Symbol.for('alma.ptcExecutor');

export interface PtcExecutorState {
    siblingTools: Record<string, unknown>;
    apiBaseUrl: string;
    almaBin: string;
}

/** The sandbox's setup, read in the tool's context: no side effects. */
export function ptcPrepare(state: PtcExecutorState): { preamble: string; apiBaseUrl: string; almaBin: string; workingDirectory?: string } {
    // A REMOTE workspace path does not exist on this machine — the sandbox
    // falls back to its temp dir (see execute).
    const workingDirectory = getWorkspaceHostId() ? undefined : getWorkspaceRoot();
    return { preamble: buildPreamble(), apiBaseUrl: state.apiBaseUrl, almaBin: state.almaBin, workingDirectory };
}

/** The tools a run's sandbox may invoke: the siblings, less the denylist. */
export function ptcSessionTools(state: PtcExecutorState): Record<string, unknown> {
    const exposedTools: Record<string, unknown> = {};
    for (const [name, t] of Object.entries(state.siblingTools)) {
        if (!PTC_TOOL_DENYLIST.has(name)) exposedTools[name] = t;
    }
    return exposedTools;
}

/** The session scoping which tools the sandbox may invoke (after approval). */
export function ptcOpenSession(state: PtcExecutorState, toolCallId: string): { id: string; token: string } {
    const ctx = toolHooksContext.getContext();
    const exposedTools = ptcSessionTools(state);
    const session = ptcSessionManager.create(exposedTools, {
        threadId: ctx?.threadId || 'ptc',
        messageId: ctx?.messageId || 'ptc',
        source: 'ptc-sandbox',
        parentToolCallId: toolCallId,
    });
    return { id: session.id, token: session.token };
}

/** Ends a session whose run failed, without a record (execute's catch). */
export function ptcDiscardSession(sessionId: string): void {
    ptcSessionManager.destroy(sessionId);
}

/**
 * One inner call as the run_script result's toolCalls lists it. G3c step 4:
 * also what invokePtcTool hands a Go-held session (X-Alma-Go-Ptc-Call).
 */
export function ptcCallDetail(c: PtcToolCallRecord): Record<string, unknown> {
    return {
        name: c.name,
        ok: c.ok,
        durationMs: Math.round(c.durationMs),
        error: c.error,
        args: serializeForUiPreview(c.args, 600),
        resultPreview: typeof c.resultPreview === 'string' ? c.resultPreview : undefined,
        resultTokens: c.resultTokens,
    };
}

/**
 * Ends the session once the sandbox is done: records the savings and returns
 * the result's per-call detail, savedTokens and note.
 */
export function ptcCloseSession(sessionId: string, stdoutTokens: number): { toolCalls: Array<Record<string, unknown>>; savedTokens: number; note: string } {
    const live = ptcSessionManager.destroy(sessionId);
    const calls = live?.calls ?? [];

    // Savings: tool-result tokens consumed in the sandbox vs. the stdout returned to the model.
    const resultTokens = calls.reduce((sum, c) => sum + (c.resultTokens ?? 0), 0);
    const savedTokens = Math.max(0, resultTokens - stdoutTokens);
    ptcStats.recordRun({ toolCalls: calls.length, resultTokens, stdoutTokens });
    return {
        // Rich per-call detail for UI observability. The args/resultPreview
        // are STRIPPED before the model sees this (normalizeMessagesForConversion),
        // so inner results never re-enter the model's context.
        toolCalls: calls.map(ptcCallDetail),
        savedTokens,
        note: `Only stdout is shown to you; ${calls.length} tool result(s) (~${resultTokens} tokens) stayed in the sandbox, saving ~${savedTokens} context tokens.`,
    };
}

/**
 * Create the `run_script` tool, closing over the sibling tools it may call.
 * @param siblingTools the full resolved tool map for this request (run_script is filtered out)
 */
export function createPtcExecutorTool(siblingTools: Record<string, unknown>, opts: PtcExecutorOptions = {}): unknown {
    const apiBaseUrl = opts.apiBaseUrl || process.env.ALMA_API_URL || 'http://localhost:23001';
    const almaBin = resolveAlmaBin(opts.almaBin);
    const toolNames = Object.keys(siblingTools);
    const state: PtcExecutorState = { siblingTools, apiBaseUrl, almaBin };

    const created = tool({
        description: buildDescription(toolNames),
        inputSchema: zodSchema(runScriptInputSchema),
        execute: async (input, options) => {
            const { code, language, timeout_ms } = input as z.infer<typeof runScriptInputSchema>;
            const toolCallId = (options as { toolCallId?: string })?.toolCallId || `run_script-${Date.now()}`;
            const abortSignal = (options as { abortSignal?: AbortSignal })?.abortSignal;
            const ctx = toolHooksContext.getContext();
            const startedAt = Date.now();

            // --- approval (single review point; auto-approved when the setting is on) ---
            const codePreview = code.length > 4000 ? `${code.slice(0, 4000)}\n…(truncated)` : code;
            // Like Bash (bash.ts), a subagent's run_script skips the card:
            // Decide approves metadata.isSubagent without asking.
            const isSubagent = ctx?.sessionId?.startsWith('subagent:') === true;
            const approval = await requestToolApproval({
                source: 'ptc',
                title: 'Allow run_script (programmatic tool calling)?',
                message: ['This will run code that can call your tools:', '', codePreview].join('\n'),
                confirmLabel: 'Allow',
                cancelLabel: 'Deny',
                type: 'warning',
                threadId: ctx?.threadId,
                metadata: { toolCallId, source: ctx?.source, isSubagent },
                abortSignal,
            });
            if (!approval.approved) {
                if (approval.reason === 'aborted') {
                    throw new ToolPermissionDeniedError('[run_script] Generation was stopped while waiting for approval.');
                }
                if (approval.reason === 'timeout') {
                    throw new ToolPermissionDeniedError('[run_script] Approval timed out with no response. Denied automatically.');
                }
                throw new ToolPermissionDeniedError(
                    approval.denyReason ? `[run_script] Denied by user: ${approval.denyReason}` : '[run_script] Denied by user.'
                );
            }
            const approvalMs = Date.now() - startedAt;
            if (approvalMs > 2000) {
                console.log(`[PTC] run_script ${toolCallId} approval took ${approvalMs}ms`);
            }

            // --- session: scope which tools the sandbox may invoke ---
            const session = ptcOpenSession(state, toolCallId);

            try {
                const fullCode = `${buildPreamble()}\n${code}\n`;
                const sandboxStartedAt = Date.now();
                const result = await bunSandbox.executeAndWait(
                    {
                        code: fullCode,
                        language: language || 'typescript',
                        timeout: timeout_ms ?? 120_000,
                        allowNetwork: true,
                        // Run the sandbox in the thread's workspace so sh()/alma() and
                        // relative paths resolve there, not in a throwaway temp dir.
                        // A REMOTE workspace path does not exist on this machine — let the
                        // sandbox fall back to its temp dir; tools invoked through the
                        // loopback still route to the remote host correctly.
                        workingDirectory: getWorkspaceHostId() ? undefined : getWorkspaceRoot(),
                        env: {
                            ALMA_API_URL: apiBaseUrl,
                            ALMA_PTC_SESSION: session.id,
                            ALMA_PTC_TOKEN: session.token,
                            ALMA_BIN: almaBin,
                        },
                    },
                    // Stop must actually stop: kill the sandbox when the generation aborts.
                    { abortSignal }
                );
                if (!result.success && result.error) {
                    console.log(`[PTC] run_script ${toolCallId} sandbox ended after ${Date.now() - sandboxStartedAt}ms: ${result.error}`);
                }

                const closed = ptcCloseSession(session.id, estimateTokensFromText(result.stdout || ''));
                await ptcStats.flush(); // recorded (by the Go server when it runs) before the result

                // Belt under the toolHooks cleaner: hard-cap the raw streams at
                // the source so that even a future assembly path that forgets to
                // hook-wrap this tool can never leak a 100MB string into message
                // flow again (spilled first, so nothing is lost).
                const hardCap = (value: string | undefined, fieldKey: string): string | undefined => {
                    const MAX = 256_000;
                    if (!value || value.length <= MAX) return value;
                    const spill = spillOverflow({ toolName: 'run_script', fieldKey, content: value });
                    const pointer = spill ? `; full output saved to ${spill.path} — read it with Read offset/limit or grep` : '';
                    return `${value.slice(0, MAX)}\n...[run_script ${fieldKey} hard-capped: ${value.length} chars${pointer}]`;
                };

                return {
                    success: result.success,
                    stdout: hardCap(result.stdout, 'stdout'),
                    stderr: hardCap(result.stderr || undefined, 'stderr'),
                    exitCode: result.exitCode,
                    error: result.error,
                    ...closed,
                };
            } catch (err) {
                ptcSessionManager.destroy(session.id);
                throw err;
            }
        },
    });
    (created as unknown as Record<symbol, unknown>)[PTC_EXECUTOR] = state;
    return tagNativeTool(created, 'run_script'); // go-bridge(turns): native_runscript.go
}
